package main

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// selTUI opens a chat with peer Anna holding texts; even-indexed messages are mine.
func selTUI(t *testing.T, texts ...string) (tuiModel, string) {
	m := testTUI(t)
	peer := peerKey(t)
	m.st.addContact(peer, "Anna")
	for i, s := range texts {
		m.st.Messages = append(m.st.Messages, storedMsg{ID: fmt.Sprint("m", i), Peer: peer, Mine: i%2 == 0, Text: s, At: int64(1000 + i)})
	}
	m.sel = indexOf(m.rows(), peer)
	m.focusTo(focusInput)
	return m, peer
}

func kRune(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

func TestSelEnterAndLeave(t *testing.T) {
	m, _ := selTUI(t, "a", "b")
	m, _ = press(m, kUp)
	if !m.msel.on || m.msel.idx != 1 {
		t.Fatalf("Up on an empty input must select the last message: on=%v idx=%d", m.msel.on, m.msel.idx)
	}
	m, _ = press(m, kEsc)
	if m.msel.on || m.focus != focusInput {
		t.Fatal("Esc must leave selection back to the input")
	}
	m = typeText(m, "x")
	m, _ = press(m, kUp)
	if m.msel.on || m.input.Value() != "x" {
		t.Fatal("Up with text in the input must not select")
	}
}

func TestSelBounds(t *testing.T) {
	m, peer := selTUI(t, "a", "b", "c")
	m, _ = press(m, kUp, kUp, kUp, kUp)
	if m.msel.idx != 0 {
		t.Fatalf("Up stops at the first message, idx=%d", m.msel.idx)
	}
	m, _ = press(m, kDown, kDown, kDown, kDown, kDown)
	if m.msel.idx != 2 {
		t.Fatalf("Down stops at the last message, idx=%d", m.msel.idx)
	}
	if m.current() != peer {
		t.Fatal("moving the selection must not switch the chat")
	}
}

func TestSelMenuItems(t *testing.T) {
	keys := func(items []menuItem) string {
		var ls []string
		for _, it := range items {
			ls = append(ls, it.label)
		}
		return strings.Join(ls, " | ")
	}
	const common = "Reply | Reactions | Copy | Forward | "
	const tail = " | Select | Select up to this message | Delete for me"
	if got, want := keys(selMenuItems(storedMsg{Mine: true})), common+"Edit"+tail; got != want {
		t.Fatalf("my message menu = %q, want %q", got, want)
	}
	if got, want := keys(selMenuItems(storedMsg{Mine: false})), common[:len(common)-3]+tail; got != want {
		t.Fatalf("peer message menu = %q, want %q", got, want)
	}
}

func TestSelCopy(t *testing.T) {
	m, _ := selTUI(t, "hello", "bye")
	var copied string
	m.copy = func(s string) error { copied = s; return nil }
	m, _ = press(m, kUp, kEnter, kRune('c'))
	if copied != "bye" || m.flash != "Copied" || m.msel.menu {
		t.Fatalf("Copy must copy the text and close the menu: copied=%q flash=%q", copied, m.flash)
	}
}

func TestSelDeleteForMe(t *testing.T) {
	m, _ := selTUI(t, "a", "b")
	sent := 0
	m.send = func(string, string, string) error { sent++; return nil }
	m, _ = press(m, kUp, kEnter, kRune('d'))
	if !m.msel.confirm {
		t.Fatal("Delete for me must ask first")
	}
	m, cmd := press(m, kRune('y'))
	if len(m.st.Messages) != 1 || m.st.Messages[0].Text != "a" {
		t.Fatalf("Delete for me must remove the message locally: %+v", m.st.Messages)
	}
	if cmd != nil || sent != 0 {
		t.Fatal("Delete for me must never send anything")
	}
}

func TestSelForwardSends(t *testing.T) {
	m, _ := selTUI(t, "hi")
	peerB := peerKey(t)
	m.st.addContact(peerB, "Ben")
	var to, text string
	m.send = func(peer, txt, id string) error { to, text = peer, txt; return nil }
	m, _ = press(m, kUp, kEnter, kRune('f'))
	for i := 0; m.forwardTargets()[m.msel.pickSel] != peerB && i < 10; i++ {
		m, _ = press(m, kDown)
	}
	m, cmd := press(m, kEnter)
	if cmd == nil {
		t.Fatal("Forward must send")
	}
	cmd()
	if to != peerB || text != forwardEnvelope("hi", myForwardName) || m.flash != "Forwarded" {
		t.Fatalf("Forward sent to %q %q, flash %q", to, text, m.flash)
	}
}

func TestSelMultiCopyJoins(t *testing.T) {
	m, _ := selTUI(t, "a", "b", "c")
	var copied string
	m.copy = func(s string) error { copied = s; return nil }
	m, _ = press(m, kUp, kEnter, kRune('u'))
	if !m.msel.multi || len(m.msel.picked) != 3 {
		t.Fatalf("Select up to this message must pick the messages above it: picked=%v", m.msel.picked)
	}
	m, _ = press(m, kRune(' ')) // space on the selected (last) message toggles it off
	if !strings.Contains(m.View(), "2 selected") {
		t.Fatal("the header must show the selected count")
	}
	m, _ = press(m, kRune('c'))
	if copied != "a\nb" {
		t.Fatalf("multi copy = %q, want %q", copied, "a\nb")
	}
	m, _ = press(m, kEsc)
	if m.msel.multi || m.msel.on {
		t.Fatal("Esc must exit multi-select")
	}
}

func TestSelReplyQuoteAndCancel(t *testing.T) {
	m, _ := selTUI(t, "first line\nsecond", "b")
	var sentText string
	m.send = func(p, txt, id string) error { sentText = txt; return nil }
	m, _ = press(m, kUp, kUp, kEnter, kRune('r'))
	if m.msel.replyTo != "m0" || !strings.Contains(m.View(), "↩ You: first line") {
		t.Fatal("Reply must show the quote bar above the input")
	}
	m, _ = press(m, kEsc)
	if m.msel.replyTo != "" {
		t.Fatal("Esc must cancel the reply")
	}
	m, _ = press(m, kUp, kUp, kUp, kEnter, kRune('r'))
	m = typeText(m, "ok")
	m, cmd := press(m, kEnter)
	if cmd != nil {
		cmd()
	}
	if sentText != "> first line\nok" {
		t.Fatalf("reply sent %q", sentText)
	}
}

func TestSelEditOwnText(t *testing.T) {
	m, _ := selTUI(t, "mine", "theirs")
	sent := 0
	m.send = func(string, string, string) error { sent++; return nil }
	m, _ = press(m, kUp, kUp, kEnter, kRune('e'))
	if m.input.Value() != "mine" || m.msel.editing != "m0" {
		t.Fatalf("Edit must load the text into the input: %q", m.input.Value())
	}
	m = typeText(m, "!")
	m, _ = press(m, kEnter)
	if got := m.st.Messages[0]; got.Text != "mine!" || !got.Edited || len(m.st.Messages) != 2 || sent != 0 {
		t.Fatalf("Edit must replace the stored text locally and mark it: %+v sent=%d", got, sent)
	}
	if !strings.Contains(m.View(), "(edited)") {
		t.Fatal("an edited message must show (edited)")
	}
}

func TestSelReactionsOpensPicker(t *testing.T) {
	m, _ := selTUI(t, "a")
	m, _ = press(m, kUp, kEnter, kRune('a'))
	if m.ov != ovReact {
		t.Fatalf("Reactions in the bubble menu must open the reactions picker (ov=%v, flash %q)", m.ov, m.flash)
	}
}

func TestSelHelpListsKeys(t *testing.T) {
	m, _ := selTUI(t)
	m.focusTo(focusList)
	m, _ = press(m, kHelp)
	if m.ov != ovHelp || !strings.Contains(m.View(), "select a message") {
		t.Fatal("the help overlay must list the selection keys")
	}
}

func TestSelMultiForwardSendsAllPicked(t *testing.T) {
	m, _ := selTUI(t, "a", "b", "c")
	peerB := peerKey(t)
	m.st.addContact(peerB, "Ben")
	m.send = func(peer, txt, id string) error { return nil }
	m, _ = press(m, kUp, kEnter, kRune('s'), kUp, kRune(' ')) // select "c", then pick "b" too
	if !strings.Contains(m.View(), "2 selected") || !strings.Contains(m.View(), "f forward") {
		t.Fatal("multi-select must show the count and the forward key")
	}
	m, _ = press(m, kRune('f'))
	for i := 0; m.forwardTargets()[m.msel.pickSel] != peerB && i < 10; i++ {
		m, _ = press(m, kDown)
	}
	m, cmd := press(m, kEnter)
	if cmd == nil {
		t.Fatal("Forward must send")
	}
	var got []string
	for _, s := range m.st.chat(peerB) {
		_, body, _ := parseForward(s.Text)
		got = append(got, body)
	}
	if strings.Join(got, ",") != "b,c" || m.flash != "Forwarded 2 messages" {
		t.Fatalf("forwarded %v, flash %q; want b,c in chat order", got, m.flash)
	}
}
