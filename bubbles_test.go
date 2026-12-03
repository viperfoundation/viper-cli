package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// chatWith opens a chat with Anna holding msgs (Peer is filled in here).
func chatWith(t *testing.T, msgs ...storedMsg) tuiModel {
	m := testTUI(t)
	friend := peerKey(t)
	m.st.addContact(friend, "Anna")
	for i := range msgs {
		msgs[i].Peer = friend
	}
	m.st.Messages = append(m.st.Messages, msgs...)
	m, _ = press(m, kDown, kDown, kEnter) // Saved Messages, AI Chat, then the friend
	return m
}

// history: the plain rows of the chat pane above the composer box (box 3 rows + the pane's bottom edge).
func history(v string) []string {
	rows := strings.Split(ansi.Strip(v), "\n")
	return rows[:len(rows)-4]
}

// bubbleCol: the screen column where the first bubble's top-left corner sits.
func bubbleCol(v string) int {
	for _, row := range history(v) {
		if i := strings.Index(row, "╭"); i >= 0 {
			return lipgloss.Width(row[:i])
		}
	}
	return -1
}

func TestBubbleOwnRightPeerLeft(t *testing.T) {
	m := chatWith(t, storedMsg{ID: "1", Mine: true, Text: "mine", At: m0(t), State: stateSent})
	v := m.chatView(70, 24)
	if col := bubbleCol(v); col <= 70/2 || !strings.Contains(v, "╯") {
		t.Fatalf("own bubble at column %d of 70, want right of centre with rounded corners:\n%s", col, v)
	}
	m = chatWith(t, storedMsg{ID: "2", Text: "theirs", At: m0(t)})
	if col := bubbleCol(m.chatView(70, 24)); col < 0 || col > 70/2 {
		t.Fatalf("peer bubble at column %d of 70, want left", col)
	}
}

func TestBubbleLongMessageWraps(t *testing.T) {
	m := chatWith(t, storedMsg{ID: "1", Text: strings.Repeat("long words without end ", 20), At: m0(t)})
	v := m.chatView(80, 30)
	maxW := (80 - 1) * 7 / 10
	for _, row := range history(v) {
		i, j := strings.Index(row, "╭"), strings.Index(row, "╮")
		if i >= 0 && j > i {
			if w := lipgloss.Width(row[i : j+len("╮")]); w > maxW {
				t.Fatalf("bubble %d cells wide, want ≤ %d:\n%s", w, maxW, v)
			}
		}
	}
	if n := strings.Count(strings.Join(history(v), "\n"), "long"); n < 3 {
		t.Fatalf("long text shows %d times, want it wrapped over several lines:\n%s", n, v)
	}
}

func TestBubbleGroupOneFooter(t *testing.T) {
	m := chatWith(t,
		storedMsg{ID: "1", Mine: true, Text: "first", At: m0(t) - 100, State: stateDelivered},
		storedMsg{ID: "2", Mine: true, Text: "second", At: m0(t) - 30, State: stateDelivered})
	v := m.chatView(70, 24)
	if strings.Count(v, "15:02") != 0 || strings.Count(v, "15:03 ✓") != 1 {
		t.Fatalf("two messages in one group want one footer, the last one's time:\n%s", v)
	}
	rows := history(v)
	first := -1
	for i, r := range rows {
		if strings.Contains(r, "first") {
			first = i
			break
		}
	}
	if first < 0 || first+1 >= len(rows) {
		t.Fatalf("first message not shown:\n%s", v)
	}
	bottom := -1
	for i := first; i < len(rows); i++ {
		if strings.Contains(rows[i], "╰") {
			bottom = i
			break
		}
	}
	if bottom < 0 || bottom+1 >= len(rows) || !strings.Contains(rows[bottom+1], "╭") {
		t.Fatalf("grouped messages must stack with no blank line between them:\n%s", v)
	}
}

// The viewport counts rendered lines: at scroll 0 the newest bubble and its footer are whole on screen.
func TestBubbleScrollBottomShowsLatest(t *testing.T) {
	var msgs []storedMsg
	for i := 0; i < 30; i++ {
		msgs = append(msgs, storedMsg{ID: fmt.Sprint(i), Mine: i%2 == 0, Text: fmt.Sprintf("message %d", i), At: m0(t) - int64(30-i)*300})
	}
	m := chatWith(t, msgs...)
	v := m.chatView(70, 20)
	rows := history(v)
	last := -1
	for i, r := range rows {
		if strings.Contains(r, "message 29") {
			last = i
		}
	}
	if last < 0 {
		t.Fatalf("newest bubble missing at scroll 0:\n%s", v)
	}
	bottom := -1
	for i := last; i < len(rows); i++ {
		if strings.Contains(rows[i], "╰") {
			bottom = i
			break
		}
	}
	if bottom < 0 || bottom+1 >= len(rows) || !strings.Contains(rows[bottom+1], "14:59") {
		t.Fatalf("newest bubble must be followed by its footer on screen:\n%s", v)
	}
}

// m0: the fixed test clock (testTUI's now), as Unix seconds.
func m0(t *testing.T) int64 { return testTUI(t).now().Unix() }

// App control text is never a chat line: READ_UP_TO:<ms> is the one control the app sends inside message text.
// User text that looks like a prefix («NOTE: x», «TODO: x») stays visible.
func TestControlMessagesAreNotChatLines(t *testing.T) {
	m := chatWith(t)
	friend := m.current()
	m = feed(m, incomingMsg{from: friend, text: "READ_UP_TO:1796053041035", at: m.now()})
	if n := len(m.st.chat(friend)); n != 0 {
		t.Fatalf("READ_UP_TO stored as %d chat lines", n)
	}
	if v := m.View(); strings.Contains(v, "READ_UP_TO") {
		t.Fatalf("control text shown:\n%s", v)
	}
	for _, text := range []string{"NOTE: see you at 6", "TODO: buy bread"} {
		m = feed(m, incomingMsg{from: friend, text: text, at: m.now()})
	}
	if n := len(m.st.chat(friend)); n != 2 {
		t.Fatalf("user text with a colon must be shown, got %d lines", n)
	}
}

// READ_UP_TO:<ms> marks my messages sent at or before ms as read (✓✓); later ones stay sent (✓).
func TestReadReceiptMarksOwnMessages(t *testing.T) {
	base := testTUI(t).now().Unix()
	m := chatWith(t,
		storedMsg{ID: "a", Mine: true, Text: "first", At: base - 300, State: stateSent},
		storedMsg{ID: "b", Mine: true, Text: "second", At: base - 100, State: stateSent})
	friend := m.current()
	m = feed(m, incomingMsg{from: friend, text: fmt.Sprintf("READ_UP_TO:%d", (base-200)*1000), at: m.now()})
	msgs := m.st.chat(friend)
	if msgs[0].State != "read" || msgs[1].State != stateSent {
		t.Fatalf("states %s, %s: want read, sent", msgs[0].State, msgs[1].State)
	}
	if v := m.chatView(70, 24); strings.Count(v, "✓✓") != 1 || !strings.Contains(v, "✓") {
		t.Fatalf("footers want one ✓✓ and one ✓:\n%s", v)
	}
}

var (
	kLeft  = tea.KeyMsg{Type: tea.KeyLeft}
	kRight = tea.KeyMsg{Type: tea.KeyRight}
)

// Left at the start of the input goes to the chat list (same chat); elsewhere Left moves the cursor; Right in the list goes to the input.
func TestInputLeftGoesToChats(t *testing.T) {
	m := chatWith(t)
	if m.focus != focusInput {
		t.Fatal("setup: input must be focused")
	}
	sel := m.sel
	m, _ = press(m, kLeft)
	if m.focus != focusList || m.sel != sel {
		t.Fatalf("empty input + Left: focus %v sel %d, want list on chat %d", m.focus, m.sel, sel)
	}
	m.focusTo(focusInput)
	m = typeText(m, "abc")
	m, _ = press(m, kLeft)
	if m.focus != focusInput || m.input.Position() != 2 {
		t.Fatalf("Left inside the text must move the cursor: focus %v pos %d", m.focus, m.input.Position())
	}
	m.focusTo(focusList)
	m, _ = press(m, kRight)
	if m.focus != focusInput {
		t.Fatal("Right in the chat list must focus the input")
	}
}

// The -plain line UI prints nothing for app control text, but still prints user messages.
func TestDeliverChatPrintsNothingForControl(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &ClientRelay{publicKey: pub}
	var got []string
	c.onControl = func(from, text string) { got = append(got, text) }
	out := swapStdout(t, func() {
		c.deliverChat("ab", nil, "READ_UP_TO:1796053041035", "READ_UP_TO:1796053041035 (decrypted)")
	})
	if out != "" || len(got) != 1 || got[0] != "READ_UP_TO:1796053041035" {
		t.Fatalf("control: printed %q, onControl %q", out, got)
	}
	if out := swapStdout(t, func() { c.deliverChat("ab", nil, "ENC|x|y", "hello (decrypted)") }); !strings.Contains(out, "hello") {
		t.Fatalf("user text must print, got %q", out)
	}
}

func swapStdout(t *testing.T, f func()) string {
	file, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = old }()
	f()
	b, _ := os.ReadFile(file.Name())
	return string(b)
}

func TestBubbleBorderP2PGreenRelayGrey(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256) // tests run without a TTY: colours would be dropped and the check vacuous
	defer lipgloss.SetColorProfile(prev)
	m := tuiModel{}
	if green0, grey0 := lipgloss.NewStyle().Foreground(p2pGreen).Render("╭"), lipgloss.NewStyle().Foreground(lipgloss.Color("240")).Render("╭"); green0 == grey0 {
		t.Fatal("colour profile not applied")
	}
	green, grey := "38;5;42m╭", "38;5;240m╭" // the border's colour code right before its corner
	for _, c := range []struct {
		msg  storedMsg
		want string
	}{
		{storedMsg{Mine: true, Text: "a", P2P: true}, green},
		{storedMsg{Mine: false, Text: "b", P2P: true}, green},
		{storedMsg{Mine: true, Text: "c"}, grey},
		{storedMsg{Mine: false, Text: "d"}, grey},
	} {
		if got := m.bubble(c.msg, 60, false)[0]; !strings.Contains(got, c.want) {
			t.Errorf("mine=%v p2p=%v: border %q lacks %q", c.msg.Mine, c.msg.P2P, got, c.want)
		}
	}
}

func TestBubbleP2PNoMarkUntilRead(t *testing.T) {
	m := chatWith(t)
	for _, c := range []struct {
		st   string
		p2p  bool
		mark string
		want bool
	}{
		{statePending, true, "◷", false},
		{stateDelivered, true, "✓", false},
		{stateRead, true, "✓✓", true},
		{statePending, false, "◷", true},
		{stateDelivered, false, "✓", true},
	} {
		ls := m.bubble(storedMsg{Mine: true, Text: "x", State: c.st, P2P: c.p2p}, 60, true)
		if got := strings.Contains(strings.Join(ls, "\n"), c.mark); got != c.want {
			t.Errorf("state %s p2p %v: mark %q shown=%v, want %v", c.st, c.p2p, c.mark, got, c.want)
		}
	}
}

func TestSentDirectIsP2PAndFallbackIsGrey(t *testing.T) {
	m := chatWith(t,
		storedMsg{ID: "d", Mine: true, Text: "a", State: statePending, P2P: true},
		storedMsg{ID: "r", Mine: true, Text: "b", State: statePending, P2P: true})
	m.p2p = &p2pState{}
	m.p2p.markDirect("d")
	for _, id := range []string{"d", "r"} {
		nm, _ := m.Update(sentMsg{id: id})
		m = nm.(tuiModel)
	}
	got := map[string]storedMsg{}
	for _, s := range m.st.Messages {
		got[s.ID] = s
	}
	if d := got["d"]; !d.P2P || d.State != stateDelivered {
		t.Fatalf("direct send: p2p=%v state=%s, want green and delivered at once", d.P2P, d.State)
	}
	if r := got["r"]; r.P2P || r.State != stateSent {
		t.Fatalf("relay fallback: p2p=%v state=%s, want grey and sent", r.P2P, r.State)
	}
}
