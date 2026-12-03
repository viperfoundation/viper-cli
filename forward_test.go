package main

import (
	"strings"
	"testing"
)

func TestForwardEnvelopeAsTheApp(t *testing.T) {
	got := forwardEnvelope("hello", "Anna")
	if got != "⁣⤳ Forwarded from Anna\nhello" {
		t.Fatalf("envelope %q", got)
	}
	if again := forwardEnvelope(got, "Ben"); again != got { // a forward of a forward keeps the original author
		t.Fatalf("re-forward %q", again)
	}
}

func TestForwardFromAIChat(t *testing.T) {
	ans := storedMsg{Text: "<think>hmm</think>The answer ⁣is 4"}
	q := storedMsg{Mine: true, Text: "2+2?"}
	one := forwardTexts(aiPeer, "AI Chat", []storedMsg{ans})
	if len(one) != 1 || one[0] != forwardEnvelope("The answer is 4", aiAuthor) {
		t.Fatalf("one AI answer: %q", one)
	}
	mine := forwardTexts(aiPeer, "AI Chat", []storedMsg{q})
	if from, _, _ := parseForward(mine[0]); from != myForwardName {
		t.Fatalf("my own AI Chat question is forwarded from me, got %q", from)
	}
	both := forwardTexts(aiPeer, "AI Chat", []storedMsg{q, ans})
	from, body, _ := parseForward(both[0])
	if len(both) != 1 || from != aiAuthor || body != myForwardName+": 2+2?\n\n"+aiAuthor+": The answer is 4" {
		t.Fatalf("several AI Chat messages: one forward with who: lines, got %q", both)
	}
	if forwardTexts(aiPeer, "AI Chat", []storedMsg{{Text: "<think>only thinking"}}) != nil {
		t.Fatal("an answer that is only reasoning is not forwarded")
	}
}

func TestForwardTargetsExcludeAIChat(t *testing.T) {
	m, _ := selTUI(t, "hi")
	for _, k := range m.forwardTargets() {
		if k == aiPeer {
			t.Fatal("AI Chat must not be a forward target")
		}
	}
	if strings.Contains(strings.Join(m.rows(), ","), aiPrefix) {
		t.Fatal("AI conversations must not be Chats rows")
	}
}

func TestForwardedBubbleShowsHeader(t *testing.T) {
	m := chatWith(t)
	v := strings.Join(m.bubble(storedMsg{Text: forwardEnvelope("body text", "Anna")}, 60, false), "\n")
	if !strings.Contains(v, "Forwarded from Anna") || !strings.Contains(v, "body text") || strings.Contains(v, "⤳") {
		t.Fatalf("bubble:\n%s", v)
	}
}

func TestForwardAIAnswerToAPerson(t *testing.T) {
	m, peer := selTUI(t)
	m.gotoTab(tabAI)
	ai := m.current()
	m.addAI(ai, "2+2?", true)
	m.addAI(ai, "<think>x</think>4", false)
	var to, text string
	m.send = func(p, txt, id string) error { to, text = p, txt; return nil }
	m.focusTo(focusInput)
	m, _ = press(m, kUp, kEnter, kRune('f'))
	for i := 0; m.forwardTargets()[m.msel.pickSel] != peer && i < 10; i++ {
		m, _ = press(m, kDown)
	}
	m, cmd := press(m, kEnter)
	if cmd == nil {
		t.Fatal("forward from AI Chat must send")
	}
	feed(m, cmd())
	if to != peer || text != forwardEnvelope("4", aiAuthor) {
		t.Fatalf("sent to %q: %q", to, text)
	}
}

func TestListPreviewHasNoEnvelopeCharacters(t *testing.T) {
	m, peer := selTUI(t)
	m.st.Messages = append(m.st.Messages, storedMsg{ID: "f", Peer: peer, Mine: true, Text: forwardEnvelope("hello", aiAuthor), At: 2000})
	v := m.View()
	if strings.ContainsRune(v, 0x2063) || strings.Contains(v, "⤳") || !strings.Contains(v, "You: Forwarded: hello") {
		t.Fatalf("list preview must show the forward without marker characters:\n%s", v)
	}
}

func TestAISourceLineHidden(t *testing.T) {
	if got := stripSourceLine("Turn on Allow P2P.\nИсточник: settings:2"); got != "Turn on Allow P2P." {
		t.Fatalf("%q", got)
	}
}
