package main

import (
	"fmt"
	osexec "os/exec"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func click(m tuiModel, x, y int) (tuiModel, tea.Cmd) {
	nm, cmd := m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	return nm.(tuiModel), cmd
}

// find draws the screen and returns the cell of the first occurrence of s (the row is a screen row).
func find(t *testing.T, m tuiModel, s string) (x, y int) {
	t.Helper()
	for row, l := range strings.Split(ansi.Strip(m.View()), "\n") {
		if i := strings.Index(l, s); i >= 0 {
			return len([]rune(l[:i])), row
		}
	}
	t.Fatalf("%q is not on the screen:\n%s", s, ansi.Strip(m.View()))
	return
}

// findRight is find in the chat pane (right of the list), where the list's last-message preview does not count.
func findRight(t *testing.T, m tuiModel, s string) (x, y int) {
	t.Helper()
	for row, l := range strings.Split(ansi.Strip(m.View()), "\n") {
		r := []rune(l)
		if len(r) > 37 {
			if i := strings.Index(string(r[37:]), s); i >= 0 {
				return 37 + len([]rune(string(r[37:])[:i])), row
			}
		}
	}
	t.Fatalf("%q is not in the chat pane:\n%s", s, ansi.Strip(m.View()))
	return
}

func TestMouseTabs(t *testing.T) {
	m := testTUI(t)
	m.View()
	x, y := find(t, m, "AI Chat")
	m, _ = click(m, x+1, y)
	if m.tab != tabAI {
		t.Fatalf("a click on the AI Chat tab: tab=%v", m.tab)
	}
	x, y = find(t, m, "Contacts")
	m, _ = click(m, x, y)
	if m.tab != tabContacts {
		t.Fatalf("tab=%v", m.tab)
	}
	// the gap between tabs and the header are not tabs
	m, _ = click(m, 0, 0)
	if m.tab != tabContacts {
		t.Fatal("the header is not a tab")
	}
}

func TestMouseOpensChatFromListAndContacts(t *testing.T) {
	m := testTUI(t)
	a, b := peerKey(t), peerKey(t)
	m.st.addContact(a, "Anna")
	m.st.addContact(b, "Boris")
	m.st.Messages = append(m.st.Messages, storedMsg{ID: "1", Peer: a, Text: "hello from anna", At: 100}, storedMsg{ID: "2", Peer: b, Text: "hi from boris", At: 200})
	m.sel = 0
	m.View()
	x, y := find(t, m, "Anna")
	m, _ = click(m, x, y)
	if m.current() != a || m.focus != focusInput {
		t.Fatalf("a click on the Anna row must open her chat: current=%s focus=%v", m.current(), m.focus)
	}
	x, y = find(t, m, "Boris")
	m, _ = click(m, x, y+1) // the second line of the row counts too
	if m.current() != b {
		t.Fatalf("current=%s", m.current())
	}
	// Contacts tab: a click opens the chat
	m.gotoTab(tabContacts)
	x, y = find(t, m, "Anna")
	m, _ = click(m, x, y)
	if m.tab != tabChats || m.current() != a {
		t.Fatalf("tab=%v current=%s", m.tab, m.current())
	}
}

func TestMouseClickPlaysAndStopsAVoiceMessage(t *testing.T) {
	m, peer, _ := mediaTUI(t)
	x0, cmd := m.Update(incomingMsg{from: peer, id: "w1", text: appOffer("voice", 23000, "a.m4a"), at: time.Unix(5, 0)})
	m = drain(x0.(tuiModel), cmd)
	m.View()
	x, y := findRight(t, m, "голосовое 0:23")
	m, cmd = click(m, x, y)
	if cmd == nil || !strings.Contains(m.flash, "playing") {
		t.Fatalf("a click on the voice message must play it: flash=%q", m.flash)
	}
	// while it plays, a second click stops it
	sleeper := osexec.Command("sleep", "30")
	if err := sleeper.Start(); err != nil {
		t.Skip("no sleep")
	}
	defer sleeper.Process.Kill()
	player.mu.Lock()
	player.cmd = sleeper
	player.mu.Unlock()
	m.View()
	x, y = findRight(t, m, "голосовое 0:23")
	m, cmd = click(m, x, y)
	if cmd != nil || m.flash != "stopped" || player.playing() {
		t.Fatalf("a second click stops playback: flash=%q playing=%v", m.flash, player.playing())
	}
	// not downloaded yet: a click asks for the file
	m.st.chat(peer)[0].Media.File = ""
	m.mediaMsg(m.st.chat(peer)[0].ID).Media.File = ""
	m.View()
	x, y = findRight(t, m, "голосовое 0:23")
	m, cmd = click(m, x, y)
	if cmd == nil || !strings.Contains(m.flash, "downloading") {
		t.Fatalf("a click on a missing file downloads it: %q", m.flash)
	}
	// a text message is selected by a click
	m.st.Messages = append(m.st.Messages, storedMsg{ID: "t", Peer: peer, Text: "plain words", At: 9})
	m.View()
	x, y = findRight(t, m, "plain words")
	m, _ = click(m, x, y)
	if !m.msel.on || m.st.chat(peer)[m.msel.idx].ID != "t" {
		t.Fatalf("selection %+v", m.msel)
	}
}

func TestMousePaletteMenuAndConfirmButtons(t *testing.T) {
	m, peer, conv, calls := readTUI(t)
	// palette: type "/" in a person's chat, click /nearby... use /voice-free entry that is safe: /contact toggles; /analyze says no media
	m.gotoTab(tabChats)
	m.selectRow(indexOf(m.rows(), peer))
	m.focusTo(focusInput)
	m = typeText(m, "/an")
	m.View()
	x, y := find(t, m, "/analyze")
	m, _ = click(m, x+2, y)
	if m.input.Value() != "" || !strings.Contains(m.flash, "no voice message") {
		t.Fatalf("a click on a palette entry runs it: input=%q flash=%q", m.input.Value(), m.flash)
	}

	// menu: select a message, Space opens the menu, a click on Copy runs it
	m, _ = press(m, kUp)
	m, _ = press(m, tea.KeyMsg{Type: tea.KeySpace})
	if !m.msel.menu {
		t.Fatal("menu not open")
	}
	copied := ""
	m.copy = func(s string) error { copied = s; return nil }
	m.View()
	x, y = find(t, m, "Copy")
	m, _ = click(m, x, y)
	if copied == "" || m.msel.menu {
		t.Fatalf("a click on Copy: copied=%q menu=%v", copied, m.msel.menu)
	}
	m.msel.exit()

	// the read_chat card: a click on [ n ] cancels, on [ y ] reads
	m.gotoTab(tabAI)
	m.selectRow(indexOf(m.aiRows(), conv))
	m.focusTo(focusInput)
	card := []aiToolCall{{Name: "read_chat", Arguments: map[string]string{"contact": "Anna", "last": "3"}}}
	m = feed(m, aiReplyMsg{peer: conv, calls: card})
	m.View()
	x, y = find(t, m, "[ n  Cancel ]")
	m2, _ := click(m, x+2, y)
	if m2.aiRead != nil || len(*calls) != 0 {
		t.Fatal("[ n ] must cancel without reading")
	}
	x, y = find(t, m, "[ y  Read ]")
	m3, cmd := click(m, x+2, y)
	m3 = drain(m3, cmd)
	if len(*calls) != 1 || m3.aiRead != nil {
		t.Fatalf("[ y ] must read: calls=%d", len(*calls))
	}

	// the delete question in the footer
	m.aiRead = nil
	m.delAI = conv
	m.View()
	x, y = find(t, m, "[ n ]")
	m5, _ := click(m, x+1, y)
	if m5.delAI != "" || len(m5.st.chat(conv)) == 0 {
		t.Fatal("[ n ] keeps the conversation")
	}
	x, y = find(t, m, "[ y ]")
	m4, _ := click(m, x+1, y)
	if m4.delAI != "" || len(m4.st.chat(conv)) != 0 {
		t.Fatalf("[ y ] confirms the delete: delAI=%q msgs=%d", m4.delAI, len(m4.st.chat(conv)))
	}
}

func TestMouseWheelAndOff(t *testing.T) {
	m := testTUI(t)
	m.View()
	up := tea.MouseMsg{X: 60, Y: 10, Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress}
	nm, _ := m.Update(up)
	m = nm.(tuiModel)
	if m.scroll != wheelStep {
		t.Fatalf("scroll %d", m.scroll)
	}
	nm, _ = m.Update(tea.MouseMsg{X: 60, Y: 10, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	nm, _ = nm.Update(tea.MouseMsg{X: 60, Y: 10, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if nm.(tuiModel).scroll != 0 {
		t.Fatal("scroll stops at the newest message")
	}
	// release and motion are not clicks
	m.View()
	x, y := find(t, m, "AI Chat")
	nm, _ = m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	if nm.(tuiModel).tab == tabAI {
		t.Fatal("only a press clicks")
	}
	_ = fmt.Sprint
}

func TestNoMouseFlagExists(t *testing.T) {
	if mouseOff {
		t.Fatal("the mouse is on by default")
	}
}
