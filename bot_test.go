package main

// Bot mode with a fake OpenAI-compatible model server (httptest) and the in-memory relay: no model, no network.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLLM answers /v1/chat/completions with "<name> reply N to: <last user message>" and records every request.
type fakeLLM struct {
	mu   sync.Mutex
	reqs []map[string]any
	n    int
}

func (f *fakeLLM) server(t *testing.T, name string, wrap func(string) string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != "POST" {
			http.Error(w, "not found", 404)
			return
		}
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		msgs := req["messages"].([]any)
		last := msgs[len(msgs)-1].(map[string]any)["content"].(string)
		f.mu.Lock()
		f.reqs = append(f.reqs, req)
		f.n++
		answer := fmt.Sprintf("%s reply %d to: %s", name, f.n, last)
		f.mu.Unlock()
		if wrap != nil {
			answer = wrap(answer)
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": answer}}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func writePersona(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "persona.md")
	if err := os.WriteFile(p, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func waitDone(t *testing.T, b *bot) {
	t.Helper()
	select {
	case <-b.done:
	case <-time.After(10 * time.Second):
		t.Fatalf("bot did not reach its turn limit (sent %d)", b.sent)
	}
}

// Two bots talk through the relay: A opens with -first, each stops after -turns messages; every reply answers
// exactly what the other side wrote, and the relay saw only ciphertext.
func TestBotsTalk(t *testing.T) {
	h := newHub()
	ca, cb := h.login(t, newParty(t)), h.login(t, newParty(t))
	ka, kb := publicKeyToHex(ca.publicKey), publicKeyToHex(cb.publicKey)
	la, lb := &fakeLLM{}, &fakeLLM{}
	ba, err := newBot(ca, writePersona(t, "# comment line\nYou are Ana."), "m-a", la.server(t, "A", nil).URL, kb, 3)
	if err != nil {
		t.Fatal(err)
	}
	bb, err := newBot(cb, writePersona(t, "You are Ben."), "m-b", lb.server(t, "B", nil).URL, ka, 3)
	if err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		ba.start(kb, "hi Ben")
		waitDone(t, ba)
		waitDone(t, bb)
		time.Sleep(100 * time.Millisecond)
	})
	for _, want := range []string{
		"[bot] [1] to " + kb + ": hi Ben",
		"[bot] [1] to " + ka + ": B reply 1 to: hi Ben",
		"[bot] [2] to " + kb + ": A reply 1 to: B reply 1 to: hi Ben",
		"[bot] [3] to " + ka + ": B reply 3 to: ",
		"[bot] turn limit (3) reached",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("screen lacks %q:\n%s", want, out)
		}
	}
	if la.n != 2 || lb.n != 3 { // A: -first + 2 replies; B: 3 replies
		t.Fatalf("model calls A=%d B=%d", la.n, lb.n)
	}
	r := la.reqs[1]
	msgs := r["messages"].([]any)
	if r["model"] != "m-a" || msgs[0].(map[string]any)["role"] != "system" || msgs[0].(map[string]any)["content"] != "You are Ana." {
		t.Fatalf("request %v", r)
	}
	if len(msgs) != 5 { // system + hi Ben + B1 + A1 + B2
		t.Fatalf("A's second call carried %d messages, want the whole conversation (5)", len(msgs))
	}
	h.noPlaintext(t, "hi Ben", "reply 1")
}

// -to: a bot ignores everyone else.
func TestBotOnlyTalksToPeer(t *testing.T) {
	h := newHub()
	friend, stranger := newParty(t), newParty(t)
	cb := h.login(t, newParty(t))
	cf, cs := h.login(t, friend), h.login(t, stranger)
	l := &fakeLLM{}
	b, err := newBot(cb, writePersona(t, "x"), "m", l.server(t, "B", nil).URL, friend.hex(), 1)
	if err != nil {
		t.Fatal(err)
	}
	kb := publicKeyToHex(cb.publicKey)
	captureStdout(t, func() {
		cs.SendMessage(kb, "spam")
		h.next(t, kb)
		cf.SendMessage(kb, "hello")
		waitDone(t, b)
	})
	if l.n != 1 || !strings.HasSuffix(l.reqs[0]["messages"].([]any)[1].(map[string]any)["content"].(string), "hello") {
		t.Fatalf("model saw %v", l.reqs)
	}
}

// mlx_lm.server returns gpt-oss Harmony markup raw; only the final channel is sent.
func TestBotHarmonyFinalChannel(t *testing.T) {
	for in, want := range map[string]string{
		"<|channel|>analysis<|message|>think<|end|><|start|>assistant<|channel|>final<|message|>Lake at 3.<|return|>": "Lake at 3.",
		"plain answer\n": "plain answer",
	} {
		if got := finalAnswer(in); got != want {
			t.Errorf("finalAnswer(%q) = %q", in, got)
		}
	}
	h := newHub()
	ca, cb := h.login(t, newParty(t)), h.login(t, newParty(t))
	l := &fakeLLM{}
	srv := l.server(t, "B", func(a string) string {
		return "<|channel|>analysis<|message|>hm<|end|><|channel|>final<|message|>" + a + "<|return|>"
	})
	b, _ := newBot(cb, writePersona(t, "x"), "m", srv.URL, "", 1)
	captureStdout(t, func() {
		ca.SendMessage(publicKeyToHex(cb.publicKey), "q")
		waitDone(t, b)
	})
	got := h.next(t, publicKeyToHex(ca.publicKey))
	if txt := ca.tryDecryptMessage(got.Content, got.From); txt != "B reply 1 to: q (decrypted)" {
		t.Fatalf("A received %q", txt)
	}
}

// The model server down or failing: the bot says so and sends nothing; a persona of only comments is refused.
func TestBotErrors(t *testing.T) {
	h := newHub()
	ca, cb := h.login(t, newParty(t)), h.login(t, newParty(t))
	if _, err := newBot(cb, writePersona(t, "# only a comment\n\n"), "m", "http://127.0.0.1:1", "", 0); err == nil {
		t.Fatal("empty persona accepted")
	}
	if _, err := newBot(cb, filepath.Join(t.TempDir(), "missing.md"), "m", "http://127.0.0.1:1", "", 0); err == nil {
		t.Fatal("missing persona accepted")
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "model not loaded", 500) }))
	defer bad.Close()
	b, err := newBot(cb, writePersona(t, "x"), "m", bad.URL, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		ca.SendMessage(publicKeyToHex(cb.publicKey), "q")
		h.next(t, publicKeyToHex(cb.publicKey))
		time.Sleep(300 * time.Millisecond)
	})
	if !strings.Contains(out, "[warn] bot: model server 500") || b.sent != 0 {
		t.Fatalf("sent %d, screen:\n%s", b.sent, out)
	}
}
