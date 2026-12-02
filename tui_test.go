package main

// TUI model tests: Update/View only, no terminal, no network. Wallet and relay are the fakes from wallet_test.go.

import (
	"crypto/ed25519"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/xssnick/tonutils-go/tlb"
)

type tuiH struct {
	t    *testing.T
	m    *tuiModel
	s    *session
	ch   *fakeChain
	rel  *fakeRelay
	msgs chan tea.Msg
	old  *os.File
	done chan []byte
}

func newTUIH(t *testing.T) *tuiH {
	s, ch, rel, _ := walletSession(t, walletConfig{}, false)
	h := &tuiH{t: t, s: s, ch: ch, rel: rel, msgs: make(chan tea.Msg, 16)}
	h.m = newTUIModel(s, func(m tea.Msg) { h.msgs <- m })
	return h
}

func (h *tuiH) key(s string) tea.Cmd {
	var k tea.KeyMsg
	switch s {
	case "enter":
		k = tea.KeyMsg{Type: tea.KeyEnter}
	case "tab":
		k = tea.KeyMsg{Type: tea.KeyTab}
	case "down":
		k = tea.KeyMsg{Type: tea.KeyDown}
	case "esc":
		k = tea.KeyMsg{Type: tea.KeyEsc}
	case "f2":
		k = tea.KeyMsg{Type: tea.KeyF2}
	default:
		k = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
	_, cmd := h.m.Update(k)
	return cmd
}

func (h *tuiH) typ(s string) {
	for _, r := range s {
		h.key(string(r))
	}
}

// run executes a command like the program would (own goroutine, stdout captured) until it asks for a
// confirmation (returns true) or finishes (false).
func (h *tuiH) run(cmd tea.Cmd) (asked bool) {
	h.t.Helper()
	if cmd == nil {
		return false
	}
	r, w, _ := os.Pipe()
	h.old, os.Stdout = os.Stdout, w
	h.done = make(chan []byte)
	go func() { b, _ := io.ReadAll(r); h.done <- b }()
	go func() { h.msgs <- cmd() }()
	return h.wait()
}

func (h *tuiH) wait() bool {
	for {
		select {
		case m := <-h.msgs:
			h.m.Update(m)
			switch m.(type) {
			case confirmAsk:
				return true
			case cmdDone:
				w := os.Stdout
				os.Stdout = h.old
				w.Close()
				for _, l := range strings.Split(string(<-h.done), "\n") {
					h.m.Update(logMsg(l))
				}
				return false
			}
		case <-time.After(5 * time.Second):
			os.Stdout = h.old
			h.t.Fatal("command did not finish")
		}
	}
}

func (h *tuiH) queries() int { h.rel.mu.Lock(); defer h.rel.mu.Unlock(); return len(h.rel.queries) }

func TestTUIPaletteFilterAndComplete(t *testing.T) {
	h := newTUIH(t)
	h.typ("/")
	pal := h.m.palette()
	if len(pal) != len(registry)-1+len(tuiExtra) { // every slash command; "exit" has no slash
		t.Fatalf("palette %d items, registry %d", len(pal), len(registry))
	}
	v := h.m.View()
	for _, c := range registry {
		if strings.HasPrefix(c.Name, "/") && !strings.Contains(v, c.Name) {
			t.Errorf("palette view misses %q", c.Name)
		}
	}
	h.typ("wa")
	if p := h.m.palette(); len(p) != 1 || p[0].name != "/wallet" {
		t.Fatalf("filtered: %+v", p)
	}
	h.key("tab") // completes, does not switch tab
	if h.m.in.Value() != "/wallet " || h.m.tab != tabChats {
		t.Fatalf("after tab: %q tab %d", h.m.in.Value(), h.m.tab)
	}
	if len(h.m.palette()) != 0 {
		t.Fatal("palette stays open after a space")
	}
	h.m.in.SetValue("/h")
	h.key("enter") // Enter completes too
	if h.m.in.Value() != "/history " {
		t.Fatalf("enter completion: %q", h.m.in.Value())
	}
}

func TestTUITabSwitching(t *testing.T) {
	h := newTUIH(t)
	h.key("tab")
	if h.m.tab != tabWallet || !strings.Contains(h.m.View(), "TON wallet") {
		t.Fatal("tab did not open Wallet")
	}
	h.key("tab")
	if h.m.tab != tabChats {
		t.Fatal("tab did not return to Chats")
	}
	h.key("f2")
	if h.m.tab != tabWallet {
		t.Fatal("f2")
	}
}

func TestTUIWalletSendInChatIsNotAMessageAndNeedsConfirmation(t *testing.T) {
	h := newTUIH(t)
	peer := newParty(t).hex()
	h.m.in.SetValue("/chat " + peer)
	h.run(h.key("enter"))
	if h.m.peer() != peer {
		t.Fatal("chat not opened")
	}
	h.m.in.SetValue("/wallet send 0.1")
	if !h.run(h.key("enter")) {
		t.Fatal("no confirmation asked")
	}
	if len(h.ch.sends) != 0 || !strings.Contains(h.m.View(), "CONFIRM") || !strings.Contains(h.m.View(), peer[:8]) {
		t.Fatalf("not waiting for confirmation: sends=%d", len(h.ch.sends))
	}
	h.key("x") // anything but y cancels
	h.wait()
	if len(h.ch.sends) != 0 {
		t.Fatal("sent without a y")
	}
	h.m.in.SetValue("/wallet send 0.1")
	h.run(h.key("enter"))
	h.key("y")
	h.wait()
	if len(h.ch.sends) != 1 {
		t.Fatalf("want one send after y, got %d", len(h.ch.sends))
	}
	to, _ := walletAddress(mustKey(t, peer), "testnet")
	if h.ch.sends[0].to.String() != to.Bounce(false).String() {
		t.Fatal("recipient is not the chat's peer")
	}
	if q := h.queries(); q != 0 {
		t.Fatalf("relay saw %d queries; /wallet send must stay internal", q)
	}
	if n := len(h.m.chatFor(peer).msgs); n != 0 {
		t.Fatalf("command shown as a chat message (%d)", n)
	}
}

func TestTUIPlainTextGoesToRelayAndChat(t *testing.T) {
	h := newTUIH(t)
	h.rel.sent = make(chan struct{}, 1)
	peer := newParty(t).hex()
	h.m.in.SetValue("/chat " + peer)
	h.run(h.key("enter"))
	h.typ("hello")
	h.run(h.key("enter"))
	h.rel.wait(t)
	if h.queries() != 1 || len(h.m.chatFor(peer).msgs) != 1 || h.m.chatFor(peer).msgs[0].text != "hello" {
		t.Fatal("message not sent / shown")
	}
}

func TestTUIIncomingShowsInRightChat(t *testing.T) {
	h := newTUIH(t)
	a, b := newParty(t).hex(), newParty(t).hex()
	h.m.Update(incomingMsg{a, "from a"})
	h.m.Update(incomingMsg{b, "from b"})
	h.m.Update(incomingMsg{h.m.me, "note to self"})
	if got := h.m.chatFor(a).msgs; len(got) != 1 || got[0].text != "from a" {
		t.Fatal("chat a")
	}
	if h.m.chats[0].msgs[0].text != "note to self" {
		t.Fatal("saved messages")
	}
	if strings.Contains(h.m.View(), "from a") { // Saved Messages is open
		t.Fatal("foreign chat leaks into the open one")
	}
	h.m.sel = 1
	if v := h.m.View(); !strings.Contains(v, "from a") || strings.Contains(v, "from b") {
		t.Fatalf("view of chat a:\n%s", v)
	}
}

func TestTUIWalletTabActivateNoBouncerShownInline(t *testing.T) {
	h := newTUIH(t)
	h.key("tab")
	h.run(h.key("a"))
	if v := h.m.View(); !strings.Contains(v, "no bouncer configured") {
		t.Fatalf("error not inline:\n%s", v)
	}
	if len(h.ch.sends) != 0 {
		t.Fatal("sent")
	}
}

func TestTUIWalletSendFormDefaultsToChatPeerAndConfirms(t *testing.T) {
	h := newTUIH(t)
	peer := newParty(t).hex()
	h.m.Update(incomingMsg{peer, "hi"})
	h.m.sel = 1
	h.key("tab")
	h.key("s")
	if h.m.to.Value() != peer {
		t.Fatal("recipient default")
	}
	h.typ("0.2")
	if !h.run(h.key("enter")) || len(h.ch.sends) != 0 {
		t.Fatal("form must lead to a confirmation, not a send")
	}
	h.key("y")
	h.wait()
	if len(h.ch.sends) != 1 || h.ch.sends[0].amount.String() != tlb.MustFromTON("0.2").String() {
		t.Fatalf("sends %+v", h.ch.sends)
	}
}

func TestTUIRefreshShowsBalance(t *testing.T) {
	h := newTUIH(t)
	h.key("tab")
	cmd := h.key("r")
	h.m.Update(cmd())
	if !strings.Contains(h.m.View(), "1.25 TON") {
		t.Fatal("balance not shown")
	}
}

// TestTUIScreens prints both tabs at 100x30 (go test -run Screens -v).
func TestTUIScreens(t *testing.T) {
	h := newTUIH(t)
	peer := newParty(t).hex()
	h.m.Update(incomingMsg{peer, "are you coming tonight?"})
	h.m.Update(incomingMsg{h.m.me, "buy bread"})
	h.m.sel = 1
	h.typ("/w")
	for _, v := range []string{h.m.View()} {
		t.Logf("CHATS (palette open)\n%s", v)
	}
	h.m.in.SetValue("")
	h.m.Update(logMsg("[ok] Message received (encrypted)"))
	h.key("tab")
	h.m.Update(balanceMsg{bal: "1.25 TON", active: "yes"})
	t.Logf("WALLET\n%s", h.m.View())
	for _, v := range strings.Split(h.m.View(), "\n") {
		if len([]rune(v)) > 100+40 { // ansi-free in tests; sanity only
			t.Fatal("line too long")
		}
	}
	if n := strings.Count(h.m.View(), "\n") + 1; n != 30 {
		t.Fatalf("view is %d lines, want 30", n)
	}
}

func mustKey(t *testing.T, hexKey string) ed25519.PublicKey {
	k, err := hexToPublicKey(hexKey)
	if err != nil {
		t.Fatal(err)
	}
	return k
}
