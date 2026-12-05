package main

// A local Hindsight server as AI Chat's memory (-hindsight http://127.0.0.1:8888, -hindsight-bank <id>): before each
// answer the question is recalled from the bank and what comes back goes into the prompt as "From Hindsight memory:".
// Nothing else of Hindsight is in the CLI. Any error means the answer is made without it, with one log line.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	hindsightTimeout = 5 * time.Second
	hindsightMax     = 8
)

type hindsightClient struct {
	url, bank string
	http      *http.Client
	mu        sync.Mutex
	lastIDs   []string
}

// hindsight is nil when -hindsight is empty (off).
var hindsight *hindsightClient

func newHindsight(url, bank string) *hindsightClient {
	if url = strings.TrimRight(strings.TrimSpace(url), "/"); url == "" {
		return nil
	}
	return &hindsightClient{url: url, bank: bank, http: &http.Client{Timeout: hindsightTimeout}}
}

// recall asks the bank for q and returns the prompt section ("" = nothing, or the server did not answer).
func (h *hindsightClient) recall(q string) string {
	if h == nil {
		return ""
	}
	body, _ := json.Marshal(map[string]any{"query": q, "max_tokens": 2048})
	resp, err := h.http.Post(h.url+"/v1/default/banks/"+h.bank+"/memories/recall", "application/json", bytes.NewReader(body))
	if err == nil {
		defer resp.Body.Close()
		var raw []byte
		if raw, err = io.ReadAll(io.LimitReader(resp.Body, 4<<20)); err == nil && resp.StatusCode != http.StatusOK {
			err = fmt.Errorf("%s: %.120s", resp.Status, raw)
		}
		if err == nil {
			var out struct {
				Results []struct {
					ID   string `json:"id"`
					Text string `json:"text"`
				} `json:"results"`
			}
			if err = json.Unmarshal(raw, &out); err == nil {
				var texts, ids []string
				for _, r := range out.Results {
					if t := strings.TrimSpace(r.Text); t != "" && len(texts) < hindsightMax {
						texts = append(texts, "- "+t)
						ids = append(ids, r.ID)
					}
				}
				h.mu.Lock()
				h.lastIDs = ids
				h.mu.Unlock()
				if len(texts) == 0 {
					return ""
				}
				return "From Hindsight memory:\n" + strings.Join(texts, "\n")
			}
		}
	}
	log.Printf("%s Hindsight recall failed (%v): answering without it", tag("warn"), err)
	h.mu.Lock()
	h.lastIDs = nil
	h.mu.Unlock()
	return ""
}

// status is the /hindsight text: GET /health and the ids of the last recall.
func (h *hindsightClient) status() string {
	if h == nil {
		return "Hindsight is off: start with -hindsight http://127.0.0.1:8888 [-hindsight-bank <id>]"
	}
	state := "ok"
	resp, err := h.http.Get(h.url + "/health")
	if err != nil {
		state = "not reachable: " + err.Error()
	} else {
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			state = resp.Status
		}
	}
	h.mu.Lock()
	ids := strings.Join(h.lastIDs, ", ")
	h.mu.Unlock()
	if ids == "" {
		ids = "none"
	}
	return fmt.Sprintf("Hindsight %s, bank %s: %s\nLast recall: %s", h.url, h.bank, state, ids)
}

type hindsightStatusMsg struct{ peer, text string }

// hindsightCmd runs /hindsight: the health check waits on the network, so it runs in a Cmd.
func (m tuiModel) hindsightCmd() (tea.Model, tea.Cmd) {
	peer, h := m.current(), hindsight
	return m, func() tea.Msg { return hindsightStatusMsg{peer, h.status()} }
}
