package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// AI Chat with a local Hindsight server (hindsight.go), against an httptest fake.

func hindsightFake(t *testing.T, n int) (*httptest.Server, *[]map[string]any) {
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/health":
			w.Write([]byte(`{"status":"healthy"}`))
		case r.Method == "POST" && r.URL.Path == "/v1/default/banks/viper-guides-ollama/memories/recall":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			got = append(got, body)
			var res []map[string]string
			for i := 0; i < n; i++ {
				res = append(res, map[string]string{"id": fmt.Sprintf("id%d", i), "text": fmt.Sprintf("memory number %d", i)})
			}
			json.NewEncoder(w).Encode(map[string]any{"results": res})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func askWithHindsight(t *testing.T, h *hindsightClient, q string) ([]chatTurn, tuiModel) {
	old := hindsight
	hindsight = h
	t.Cleanup(func() { hindsight = old })
	m := testTUI(t)
	m.st.openAI(testIdentity)
	var prompt []chatTurn
	m.ai.call = func(msgs []chatTurn) (string, error) { prompt = msgs; return "fine", nil }
	m, _ = press(m, rn('3'))
	m = typeText(m, q)
	m, cmd := press(m, kEnter)
	m = feed(m, cmd())
	return prompt, m
}

func TestHindsightRecallReachesThePrompt(t *testing.T) {
	srv, got := hindsightFake(t, 10)
	prompt, m := askWithHindsight(t, newHindsight(srv.URL, "viper-guides-ollama"), "how do I swap keys offline?")
	if len(*got) != 1 || (*got)[0]["query"] != "how do I swap keys offline?" || (*got)[0]["max_tokens"] != float64(2048) {
		t.Fatalf("recall request %+v", *got)
	}
	sys := prompt[0].Content
	if !strings.HasPrefix(sys, "From Hindsight memory:\n- memory number 0") || !strings.Contains(sys, "memory number 7") ||
		strings.Contains(sys, "memory number 8") || !strings.Contains(sys, "Answer briefly") {
		t.Fatalf("system turn: %q", sys)
	}
	if msgs := m.st.chat(m.current()); msgs[len(msgs)-1].Text != "fine" || strings.Contains(msgs[0].Text, "Hindsight") {
		t.Fatal("the section must not be stored in the chat")
	}
}

func TestHindsightServerDownAnswersWithoutIt(t *testing.T) {
	srv, _ := hindsightFake(t, 3)
	h := newHindsight(srv.URL, "viper-guides-ollama")
	srv.Close()
	prompt, m := askWithHindsight(t, h, "hello")
	if strings.Contains(prompt[0].Content, "Hindsight") || !strings.Contains(prompt[0].Content, "Answer briefly") {
		t.Fatalf("system turn: %q", prompt[0].Content)
	}
	if msgs := m.st.chat(m.current()); msgs[len(msgs)-1].Text != "fine" || m.flash != "" {
		t.Fatalf("a down server must not fail the answer: %q", m.flash)
	}
}

func TestHindsightOffAndStatusCommand(t *testing.T) {
	if newHindsight("  ", "b") != nil {
		t.Fatal("empty url is off")
	}
	prompt, _ := askWithHindsight(t, nil, "hello")
	if strings.Contains(prompt[0].Content, "Hindsight") {
		t.Fatal("section with Hindsight off")
	}

	srv, _ := hindsightFake(t, 2)
	h := newHindsight(srv.URL, "viper-guides-ollama")
	_, m := askWithHindsight(t, h, "question")
	hindsight = h
	m = typeText(m, "/hindsight ")
	m, cmd := press(m, kEnter)
	m = feed(m, cmd())
	msgs := m.st.chat(m.current())
	out := msgs[len(msgs)-1].Text
	if !strings.Contains(out, srv.URL) || !strings.Contains(out, "ok") || !strings.Contains(out, "id0, id1") {
		t.Fatalf("/hindsight: %q", out)
	}
	srv.Close()
	if s := h.status(); !strings.Contains(s, "not reachable") {
		t.Fatalf("status of a stopped server: %q", s)
	}
	if s := (*hindsightClient)(nil).status(); !strings.Contains(s, "off") {
		t.Fatal(s)
	}
}
