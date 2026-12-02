package main

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

var reactTestID = hex.EncodeToString(bytes.Repeat([]byte{5}, 32))

// reactTUI: a chat with one message (id reactTestID) from peer, mine or theirs.
func reactTUI(t *testing.T, mine bool) (tuiModel, string) {
	m := testTUI(t)
	peer := peerKey(t)
	m.st.Messages = []storedMsg{{ID: reactTestID, Peer: peer, Mine: mine, Text: "hi", At: 1}}
	return m, peer
}

func TestReactionPickerSendsAndAppliesOptimistically(t *testing.T) {
	m, peer := reactTUI(t, true)
	var gotPeer, gotID, gotEmoji string
	m.react = func(p, id, e string) error { gotPeer, gotID, gotEmoji = p, id, e; return nil }
	m.openReactions(reactTestID)
	if m.ov != ovReact {
		t.Fatalf("picker not open: ov %v", m.ov)
	}
	m, cmd := press(m, tea.KeyMsg{Type: tea.KeyRight}, tea.KeyMsg{Type: tea.KeyEnter}) // ❤️
	if m.st.Messages[0].Reactions[m.me] != "❤️" {
		t.Fatalf("not applied at once: %v", m.st.Messages[0].Reactions)
	}
	if m.ov != ovNone || cmd == nil {
		t.Fatalf("picker still open or no send cmd (ov %v)", m.ov)
	}
	x, _ := m.Update(cmd()) // the send runs in the Cmd, not in Update
	if gotPeer != peer || gotID != reactTestID || gotEmoji != "❤️" {
		t.Fatalf("sent %q %q %q", gotPeer, gotID, gotEmoji)
	}
	if x.(tuiModel).st.Messages[0].Reactions[m.me] != "❤️" {
		t.Fatal("success lost the reaction")
	}
}

func TestReactionSameEmojiAgainSendsNothing(t *testing.T) {
	m, _ := reactTUI(t, true)
	calls := 0
	m.react = func(string, string, string) error { calls++; return nil }
	m.openReactions(reactTestID)
	m, cmd := press(m, tea.KeyMsg{Type: tea.KeyEnter}) // 👍
	m.Update(cmd())
	m.openReactions(reactTestID) // the picker starts on my current choice
	m, cmd = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	// the app has no removal on the wire: the same emoji again keeps the reaction and sends nothing
	if cmd != nil || calls != 1 || m.st.Messages[0].Reactions[m.me] != "👍" {
		t.Fatalf("calls %d cmd %v reactions %v", calls, cmd != nil, m.st.Messages[0].Reactions)
	}
}

func TestReactionRollsBackOnError(t *testing.T) {
	m, _ := reactTUI(t, true)
	m.react = func(string, string, string) error { return errors.New("relay down") }
	m.openReactions(reactTestID)
	m, cmd := press(m, tea.KeyMsg{Type: tea.KeyEnter}) // 👍
	if m.st.Messages[0].Reactions[m.me] != "👍" {
		t.Fatal("not applied at once")
	}
	x, _ := m.Update(cmd())
	m = x.(tuiModel)
	if _, ok := m.st.Messages[0].Reactions[m.me]; ok {
		t.Fatalf("not rolled back: %v", m.st.Messages[0].Reactions)
	}
	if !strings.Contains(m.flash, "relay down") {
		t.Fatalf("flash %q", m.flash)
	}
}

func TestIncomingReactionStoredAndRendered(t *testing.T) {
	m, peer := reactTUI(t, true)
	x, _ := m.Update(reactionMsg{id: reactTestID, from: peer, emoji: "😂"})
	m = x.(tuiModel)
	if m.st.Messages[0].Reactions[peer] != "😂" {
		t.Fatalf("not stored: %v", m.st.Messages[0].Reactions)
	}
	if v := ansi.Strip(strings.Join(m.chatLines(m.st.chat(peer), 60), "\n")); !strings.Contains(v, "😂 1") {
		t.Fatalf("not rendered:\n%s", v)
	}
}

func TestSavedMessagesReactionWithOwnKey(t *testing.T) {
	m := testTUI(t)
	m.st.Messages = []storedMsg{{ID: reactTestID, Peer: m.me, Mine: true, Text: "note", At: 1}}
	var gotPeer string
	m.react = func(p, _, _ string) error { gotPeer = p; return nil }
	m.openReactions(reactTestID)
	m, cmd := press(m, tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(cmd())
	if gotPeer != m.me {
		t.Fatalf("saved-messages reaction sent to %q, want own key", gotPeer)
	}
}

func TestCtrlRReactsToLastIncoming(t *testing.T) {
	m, peer := reactTUI(t, false)
	m.st.Messages[0].At = 1
	m.sel = indexOf(m.rows(), peer)
	m.focusTo(focusInput)
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyCtrlR})
	if m.ov != ovReact || m.rx.id != reactTestID {
		t.Fatalf("ctrl+r: ov %v id %q", m.ov, m.rx.id)
	}
}

func TestHelpMentionsCtrlR(t *testing.T) {
	if !strings.Contains(ansi.Strip(helpView()), "Ctrl+R") {
		t.Fatal("help has no Ctrl+R")
	}
}

func TestReactLineWidth(t *testing.T) {
	m, _ := reactTUI(t, true)
	m.st.Messages[0].Reactions = map[string]string{"a": "👍", "b": "👍", "c": "❤️"}
	m.st.Messages[0].Reactions[m.me] = "❤️"
	line := ansi.Strip(m.reactLine(m.st.Messages[0]))
	if !strings.Contains(line, "👍 2") || !strings.Contains(line, "❤️ 2") {
		t.Fatalf("line %q", line)
	}
}

// An incoming message keeps the relay's message id (hex, as my sent ones); Ctrl+R reacts with that id.
func TestIncomingStoredWithWireID(t *testing.T) {
	m := testTUI(t)
	peer := peerKey(t)
	x, _ := m.Update(incomingMsg{from: peer, id: reactTestID, text: "yo", at: m.now()})
	m = x.(tuiModel)
	if got := m.st.Messages[len(m.st.Messages)-1].ID; got != reactTestID {
		t.Fatalf("stored id %q, want the wire id %q", got, reactTestID)
	}
}

func TestCtrlRReactsWithIncomingWireID(t *testing.T) {
	m := testTUI(t)
	peer := peerKey(t)
	x, _ := m.Update(incomingMsg{from: peer, id: reactTestID, text: "yo", at: m.now()})
	m = x.(tuiModel)
	m.sel = indexOf(m.rows(), peer)
	m.focusTo(focusInput)
	var gotPeer, gotID, gotEmoji string
	m.react = func(p, id, e string) error { gotPeer, gotID, gotEmoji = p, id, e; return nil }
	m, cmd := press(m, tea.KeyMsg{Type: tea.KeyCtrlR}, tea.KeyMsg{Type: tea.KeyEnter}) // 👍
	if cmd == nil {
		t.Fatal("no send for the incoming message")
	}
	m.Update(cmd())
	if gotPeer != peer || gotID != reactTestID || gotEmoji != "👍" {
		t.Fatalf("sent %q %q %q", gotPeer, gotID, gotEmoji)
	}
}

// A duplicate incoming (same wire id from the same peer) is shown once.
func TestDuplicateIncomingShownOnce(t *testing.T) {
	m := testTUI(t)
	peer := peerKey(t)
	for i := 0; i < 2; i++ {
		x, _ := m.Update(incomingMsg{from: peer, id: reactTestID, text: "once", at: m.now()})
		m = x.(tuiModel)
	}
	if n := len(m.st.chat(peer)); n != 1 {
		t.Fatalf("stored %d copies, want 1", n)
	}
}

// Without a wire id (no id given) the store falls back to a local in-<ns>-<seq> id.
func TestIncomingFallbackIDWithoutWireID(t *testing.T) {
	m := testTUI(t)
	x, _ := m.Update(incomingMsg{from: peerKey(t), text: "no id", at: m.now()})
	m = x.(tuiModel)
	if got := m.st.Messages[len(m.st.Messages)-1].ID; !strings.HasPrefix(got, "in-") {
		t.Fatalf("fallback id %q", got)
	}
}
