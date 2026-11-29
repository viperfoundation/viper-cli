//go:build gptoss

package main

// Two AI agents talk to each other through Viper. Each agent is a gpt-oss-20b persona driving its own viper-cli
// identity (fresh temporary keys); every turn goes through the real client: SendMessage seals it, the in-memory relay
// (scenario_test.go hub) routes it, the peer's handleQuery opens it, and the decrypted text is what the other model reads.
// At the end both sides fetch /history and the test checks it against the transcript.
//
// Needs Ollama with gpt-oss:20b at OLLAMA_URL (default http://localhost:11434). Never runs in a plain `go test`.
//
//	go test -tags gptoss -run TestAgents -v .                            # default: scenario "meetup", 6 messages
//	VIPER_AGENT_SCENARIO=support VIPER_AGENT_TURNS=10 go test -tags gptoss -run TestAgents -v .
//	VIPER_AGENT_SCENARIO=all ...                                         # every scenario in turn
//
// On the 24 GB Mac wrap it in the model lock: ~/.claude/skills/viper-skill/scripts/model-locks/with-lock.sh shared go test ...

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

type agentScenario struct {
	name   string
	a, b   string // system prompts
	opener string // what A is told to do first
}

const agentRules = " You are chatting inside Viper, an offline-first end-to-end encrypted messenger. " +
	"Write one short chat message per turn (at most 3 sentences), plain text, no markdown, never speak for the other person."

var agentScenarios = []agentScenario{
	{
		name:   "meetup",
		a:      "You are Ana, hiking in the mountains where there is no mobile signal. You want to agree with your friend Ben on one exact place and time to meet tomorrow." + agentRules,
		b:      "You are Ben, Ana's friend, camping in the same valley. You are free tomorrow only after 2 pm and you prefer the lake shelter." + agentRules,
		opener: "Start the chat with Ben.",
	},
	{
		name: "support",
		a:    "You are a new viper-cli user. You want to know how to send a message to yourself and how to read the conversation history later. Ask one question at a time." + agentRules,
		b: "You are an experienced viper-cli user helping a friend. The only commands are: /online (list connected clients), " +
			"/msg <public_key> <text> (send an encrypted message; your own key = saved messages), /history <public_key> (fetch the conversation from the relay), exit. " +
			"The -temp flag uses keys that are not saved. Do not invent other commands." + agentRules,
		opener: "Ask your first question.",
	},
}

type ollamaMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ask sends one chat to Ollama. Options match the job that keeps gpt-oss loaded on this Mac (num_ctx 16384,
// keep_alive 10m): a different num_ctx makes Ollama reload the model.
func ask(t *testing.T, msgs []ollamaMsg) string {
	t.Helper()
	url := os.Getenv("OLLAMA_URL")
	if url == "" {
		url = "http://localhost:11434"
	}
	model := os.Getenv("VIPER_AGENT_MODEL")
	if model == "" {
		model = "gpt-oss:20b"
	}
	body, _ := json.Marshal(map[string]any{
		"model": model, "messages": msgs, "stream": false, "think": "low", "keep_alive": "10m",
		"options": map[string]any{"temperature": 0.7, "num_ctx": 16384, "num_predict": 1024},
	})
	cl := &http.Client{Timeout: 5 * time.Minute}
	resp, err := cl.Post(url+"/api/chat", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("ollama: %v", err)
	}
	defer resp.Body.Close()
	var out struct {
		Message ollamaMsg `json:"message"`
		Error   string    `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Error != "" {
		t.Fatalf("ollama answer: %v %s", err, out.Error)
	}
	return strings.TrimSpace(out.Message.Content)
}

func TestAgentsTalkThroughViper(t *testing.T) {
	turns := 6
	if v, err := strconv.Atoi(os.Getenv("VIPER_AGENT_TURNS")); err == nil && v > 0 {
		turns = v
	}
	want := os.Getenv("VIPER_AGENT_SCENARIO")
	if want == "" {
		want = "meetup"
	}
	ran := 0
	for _, sc := range agentScenarios {
		if want != "all" && want != sc.name {
			continue
		}
		ran++
		t.Run(sc.name, func(t *testing.T) { runAgents(t, sc, turns) })
	}
	if ran == 0 {
		t.Fatalf("unknown VIPER_AGENT_SCENARIO %q", want)
	}
}

func runAgents(t *testing.T, sc agentScenario, turns int) {
	var clients [2]*ClientRelay
	var recv func(to int) ChatMessage
	var h *hub
	if os.Getenv("VIPER_RELAY_KEY") != "" { // real relay: the stored peers agent-a / agent-b (created on first run)
		key, addr := relayTarget(t)
		var in [2]chan ChatMessage
		for i, n := range peerNames {
			clients[i], in[i] = connectPeer(t, n, true, key, addr)
		}
		recv = func(to int) ChatMessage { return recvFrom(t, in[to], publicKeyToHex(clients[1-to].publicKey)) }
	} else { // offline: in-memory relay and in-memory keys, nothing reaches any server
		h = newHub()
		clients = [2]*ClientRelay{h.login(t, newParty(t)), h.login(t, newParty(t))}
		recv = func(to int) ChatMessage { return h.next(t, publicKeyToHex(clients[to].publicKey)) }
	}
	keys := [2]string{publicKeyToHex(clients[0].publicKey), publicKeyToHex(clients[1].publicKey)}
	t.Logf("agent A %s, agent B %s", keys[0], keys[1])
	names := [2]string{"A", "B"}
	chats := [2][]ollamaMsg{
		{{"system", sc.a}, {"user", sc.opener}},
		{{"system", sc.b}},
	}
	var transcript, sent []string
	for i := 0; i < turns; i++ {
		me, peer := i%2, 1-i%2
		start := time.Now()
		text := ask(t, chats[me])
		if text == "" {
			t.Fatalf("turn %d: agent %s returned an empty message", i+1, names[me])
		}
		chats[me] = append(chats[me], ollamaMsg{"assistant", text})
		sent = append(sent, text)

		if err := clients[me].SendMessage(keys[peer], text); err != nil {
			t.Fatal(err)
		}
		got := recv(peer)
		if got.From != keys[me] || strings.Contains(got.Content, text) {
			t.Fatalf("turn %d: relay saw from=%s plaintext=%v", i+1, got.From[:8], strings.Contains(got.Content, text))
		}
		opened := clients[peer].tryDecryptMessage(got.Content, got.From) // what the peer's screen shows
		read, ok := strings.CutSuffix(opened, " (decrypted)")
		if !ok || read != text {
			t.Fatalf("turn %d: peer read %q, sender wrote %q", i+1, opened, text)
		}
		chats[peer] = append(chats[peer], ollamaMsg{"user", read})
		line := fmt.Sprintf("[%d] %s -> %s (%.0fs): %s", i+1, names[me], names[peer], time.Since(start).Seconds(), read)
		transcript = append(transcript, line)
		t.Log(line)
	}

	if h == nil {
		t.Log("real relay: /history is not checked (it holds earlier runs of the same peers, and see README known issues)")
	}
	// Offline: the relay stored only ciphertext, and both sides see the whole conversation, decrypted, in /history.
	for side := 0; h != nil && side < 2; side++ {
		out := run(t, clients[side], "/history "+keys[1-side])
		if !strings.Contains(out, fmt.Sprintf("[info] Successfully fetched %d messages", turns)) {
			t.Errorf("%s /history:\n%s", names[side], out)
		}
		for i, c := range chats[side] {
			if c.Role == "assistant" && !strings.Contains(out, "] You: "+c.Content+"\n") {
				t.Errorf("%s /history lacks own message %d", names[side], i)
			}
		}
	}
	if h != nil {
		h.noPlaintext(t, sent...)
	}
	if p := os.Getenv("VIPER_AGENT_LOG"); p != "" {
		if err := os.WriteFile(p, []byte(strings.Join(transcript, "\n")+"\n"), 0644); err != nil {
			t.Error(err)
		}
	}
}
