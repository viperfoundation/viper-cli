package main

import (
	"errors"
	"strings"
	"testing"
)

// AI Chat (tui_ai.go): the row, the local model call, and the rule that no AI text reaches the relay.

func TestAIChatRowAfterSavedMessages(t *testing.T) {
	m := testTUI(t)
	if r := m.rows(); len(r) != 2 || r[0] != m.me || r[1] != aiPeer {
		t.Fatalf("rows = %v, want saved messages then AI Chat with no messages", r)
	}
	friend := peerKey(t)
	m.st.addContact(friend, "Anna")
	if r := m.rows(); len(r) != 3 || r[0] != m.me || r[1] != aiPeer || r[2] != friend {
		t.Fatalf("rows = %v, want saved, AI Chat, contact", r)
	}
	if v := m.View(); !strings.Contains(v, "AI Chat") {
		t.Error("view lacks the AI Chat row")
	}
}

func TestAIChatSendUsesModelNotRelay(t *testing.T) {
	m := testTUI(t)
	var prompts [][]chatTurn
	m.ai.call = func(msgs []chatTurn) (string, error) {
		prompts = append(prompts, msgs)
		return "fake answer", nil
	}
	relaySends := 0
	m = feed(m, relayMsg{status: "online", send: func(p, s, _ string) error {
		relaySends++
		return nil
	}, ping: func() error { return nil }})
	m, _ = press(m, kDown, kEnter)
	m = typeText(m, "hi")
	m, cmd := press(m, kEnter)
	if !strings.Contains(m.View(), "thinking…") {
		t.Fatal("no thinking placeholder while the model answers")
	}
	m = feed(m, cmd())

	msgs := m.st.chat(aiPeer)
	if len(msgs) != 2 || !msgs[0].Mine || msgs[0].Text != "hi" || msgs[1].Mine || msgs[1].Text != "fake answer" {
		t.Fatalf("AI chat = %+v, want my turn then the model's", msgs)
	}
	if m.st.Unread[aiPeer] != 0 {
		t.Fatal("AI answer counted as unread")
	}
	if relaySends != 0 {
		t.Fatalf("AI chat text reached the relay %d times", relaySends)
	}
	if len(prompts) != 1 || prompts[0][0].Role != "system" || !strings.Contains(prompts[0][0].Content, "Answer briefly") {
		t.Fatalf("prompt = %+v, want a system turn first", prompts)
	}
	if last := prompts[0][len(prompts[0])-1]; last.Role != "user" || last.Content != "hi" {
		t.Fatalf("last prompt turn = %+v, want the user's message", last)
	}
	reloaded, _ := loadStore(m.st.path)
	if got := reloaded.chat(aiPeer); len(got) != 2 {
		t.Fatalf("AI messages not persisted: %+v", got)
	}
}

func TestAIChatModelErrorIsNotAnAnswer(t *testing.T) {
	m := testTUI(t)
	m.ai.call = func([]chatTurn) (string, error) { return "", errors.New("model server down") }
	m, _ = press(m, kDown, kEnter)
	m = typeText(m, "hi")
	m, cmd := press(m, kEnter)
	m = feed(m, cmd())
	if msgs := m.st.chat(aiPeer); len(msgs) != 1 || !msgs[0].Mine {
		t.Fatalf("AI chat = %+v, want only my message", msgs)
	}
	if !strings.Contains(m.flash, "model server down") {
		t.Fatalf("flash = %q, want the error text", m.flash)
	}
}

func TestAIChatHintNamesModel(t *testing.T) {
	m := testTUI(t)
	m.ai.url, m.ai.model = "http://localhost:11434", "gpt-oss:20b"
	m, _ = press(m, kDown)
	want := "Local model at http://localhost:11434 (gpt-oss:20b). Nothing leaves this computer."
	if !strings.Contains(m.View(), want) {
		t.Fatalf("empty AI chat lacks the hint %q", want)
	}
}

// Forward from the bubble menu into AI Chat must never hit the relay.
func TestAIChatForwardNeverSends(t *testing.T) {
	m := newTUI(&chatStore{}, strings.Repeat("a", 64), "")
	sent := 0
	m.send = func(peer, text, id string) error { sent++; return nil }
	if cmd := m.queue(aiPeer, "hi"); cmd != nil || sent != 0 || len(m.st.chat(aiPeer)) != 0 {
		t.Fatalf("forward to AI Chat queued a relay send: cmd=%v sent=%d", cmd != nil, sent)
	}
}

// Reactions in AI Chat would be addressed to the relay: refused.
func TestAIChatNoReactions(t *testing.T) {
	m := newTUI(&chatStore{}, strings.Repeat("a", 64), "")
	m.addAI("answer", false)
	m.openReactions(m.st.chat(aiPeer)[0].ID)
	if m.ov == ovReact {
		t.Fatal("reaction picker opened in AI Chat")
	}
}
