package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

var (
	kCtrlW = tea.KeyMsg{Type: tea.KeyCtrlW}
	kY     = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}}
	kN     = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}}
)

func runeKey(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

// walletTUI: a model with a chat open on a peer, a fake chain, a fake relay behind the registry, and counters.
func walletTUI(t *testing.T) (m tuiModel, peer string, ch *fakeChain, relay *fakeRelay, sent *int) {
	t.Helper()
	s, ch, relay, _ := walletSession(t, walletConfig{}, false)
	m = testTUI(t)
	m.me = publicKeyToHex(s.c.publicKey)
	peer = peerKey(t)
	m.st.addContact(peer, "Anna")
	m.selectRow(indexOf(m.rows(), peer))
	m.wallet = s.wallet
	sent = new(int)
	m.send = func(string, string) error { *sent++; return nil }
	m.run = func(line string) string {
		var out strings.Builder
		(&session{c: s.c, out: &out, confirm: func(string) bool { return false }}).dispatch(line)
		return out.String()
	}
	m.focusTo(focusInput)
	return m, peer, ch, relay, sent
}

// exec runs a command returned by Update, feeds its message back (one level), and returns the model.
func exec(m tuiModel, cmd tea.Cmd) tuiModel {
	if cmd == nil {
		return m
	}
	if msg := cmd(); msg != nil {
		if _, batch := msg.(tea.BatchMsg); !batch {
			m = feed(m, msg)
		}
	}
	return m
}

func TestTUIPaletteFilters(t *testing.T) {
	m, _, _, _, _ := walletTUI(t)
	m = typeText(m, "/")
	v := ansi.Strip(m.View())
	for _, want := range []string{"/wallet", "/p2p", "/msg", "/history", "/online"} {
		if !strings.Contains(v, want) {
			t.Fatalf("palette after / lacks %s:\n%s", want, v)
		}
	}
	m = typeText(m, "w")
	v = ansi.Strip(m.View())
	if !strings.Contains(v, "TON wallet") || strings.Contains(v, "send encrypted message") {
		t.Fatalf("/w must leave only /wallet:\n%s", v)
	}
	m, _ = press(m, kEnter) // completes, does not run
	if m.input.Value() != "/wallet " || m.ov != ovNone {
		t.Fatalf("Enter must complete, got %q ov=%v", m.input.Value(), m.ov)
	}
	m.input.SetValue("")
	m = typeText(m, "/p")
	m, _ = press(m, kTab)
	if m.input.Value() != "/p2p " {
		t.Fatalf("Tab completes to %q", m.input.Value())
	}
	if len(m.palette()) != 0 {
		t.Fatal("palette must close once a space is typed")
	}
	m.input.SetValue("")
	m = typeText(m, "hello /")
	if len(m.palette()) != 0 {
		t.Fatal("palette only for a / at the start")
	}
}

func TestTUIWalletWindowNeedsConfirm(t *testing.T) {
	m, peer, ch, _, _ := walletTUI(t)
	m, cmd := press(m, kCtrlW)
	if m.ov != ovWallet {
		t.Fatal("Ctrl+W opens the wallet")
	}
	m = exec(m, cmd)
	if v := m.View(); !strings.Contains(v, "1.25 TON") || !strings.Contains(v, "testnet") || !strings.Contains(v, m.walletAddr()) {
		t.Fatalf("wallet window lacks network/address/balance:\n%s", v)
	}
	m, _ = press(m, runeKey('s'))
	if m.wal.to.Value() != peer {
		t.Fatal("recipient must default to the open chat's peer")
	}
	m = typeText(m, "0.1")
	m, _ = press(m, kEnter, kEnter)
	if m.wal.state != wsConfirm || len(ch.sends) != 0 {
		t.Fatal("review step must come first, nothing sent")
	}
	m, cmd = press(m, kN) // not y: cancel
	if cmd != nil || len(ch.sends) != 0 || !strings.Contains(m.wal.msg, "cancelled") {
		t.Fatal("any key but y cancels")
	}
	m, _ = press(m, runeKey('s'))
	m = typeText(m, "0.1")
	m, _ = press(m, kEnter, kEnter)
	m, cmd = press(m, kEnter) // Enter is not y either
	if cmd != nil || len(ch.sends) != 0 {
		t.Fatal("Enter must not confirm")
	}
	m, _ = press(m, runeKey('s'))
	m = typeText(m, "0.1")
	m, _ = press(m, kEnter, kEnter)
	m, cmd = press(m, kY)
	if len(ch.sends) != 0 || cmd == nil {
		t.Fatal("the send runs as a Cmd (not blocking the UI)")
	}
	m = exec(m, cmd)
	want, _ := m.wallet.sendTarget(peer)
	if len(ch.sends) != 1 || ch.sends[0].to.String() != want.String() || ch.sends[0].amount.String() != "0.1" || ch.sends[0].bounce {
		t.Fatalf("sends %+v", ch.sends)
	}
	if !strings.Contains(m.wal.msg, "tx hash: dead") {
		t.Fatalf("msg %q", m.wal.msg)
	}
}

func TestTUIWalletActivateAndInlineError(t *testing.T) {
	m, _, ch, _, _ := walletTUI(t)
	m, _ = press(m, kCtrlW)
	m, _ = press(m, runeKey('a'))
	if !strings.Contains(m.View(), "no bouncer configured") || len(ch.sends) != 0 {
		t.Fatal("missing bouncer must show inline")
	}
	m.wallet.cfg = walletConfig{Bouncers: []string{"EQBvW8Z5huBkMJYdnfAEM5JqTNkuWX3diqYENkWsIL0XggGG"}}
	m, _ = press(m, runeKey('a'))
	if m.wal.state != wsConfirm || !strings.Contains(m.View(), "Press y") {
		t.Fatal("activate asks first")
	}
	m, cmd := press(m, kY)
	m = exec(m, cmd)
	if len(ch.sends) != 1 || !ch.sends[0].bounce || ch.sends[0].amount.String() != "0.05" {
		t.Fatalf("sends %+v", ch.sends)
	}
}

func TestTUIWalletSendInChatNeverReachesRelay(t *testing.T) {
	m, peer, ch, relay, sent := walletTUI(t)
	before := len(m.st.Messages)
	m = typeText(m, "/wallet send 0.1")
	m, cmd := press(m, kEnter)
	m = exec(m, cmd)
	if m.ov != ovWallet || m.wal.state != wsConfirm || !strings.Contains(m.wal.prompt, shortKey(peer)) || !strings.Contains(m.wal.prompt, "0.1 TON") {
		t.Fatalf("must ask to confirm a send to the chat peer: %+v", m.wal)
	}
	if len(m.st.Messages) != before || *sent != 0 || len(relay.queries) != 0 || len(ch.sends) != 0 {
		t.Fatal("/wallet send must add no chat line, send no message, make no relay query, move no money before y")
	}
	if m.input.Value() != "" {
		t.Fatal("input cleared")
	}
	m, cmd = press(m, kY)
	m = exec(m, cmd)
	if len(ch.sends) != 1 || len(relay.queries) != 0 || len(m.st.Messages) != before {
		t.Fatal("after y: one transfer, still no relay query and no chat line")
	}
	// a registry command that does hit the relay path (here /online) goes through m.run, not the chat
	m.ov = ovNone
	m = typeText(m, "/nosuch")
	m, _ = press(m, kEnter)
	if !strings.Contains(m.flash, "unknown command") || len(m.st.Messages) != before {
		t.Fatalf("unknown command: flash %q", m.flash)
	}
}

func TestTUIWalletSendInSavedMessagesNeedsKey(t *testing.T) {
	m, _, _, relay, _ := walletTUI(t)
	m.selectRow(0)
	m = typeText(m, "/wallet send 1")
	m, _ = press(m, kEnter)
	if !strings.Contains(m.View(), "open a chat with a person") || m.wal.state == wsConfirm || len(relay.queries) != 0 {
		t.Fatal("no peer in Saved Messages: say so inline")
	}
}

func TestTUIP2PWithoutKeyUsesChatPeer(t *testing.T) {
	m, peer, _, _, _ := walletTUI(t)
	var got string
	m.run = func(line string) string { got = line; return "ok" }
	m = typeText(m, "/p2p")
	m, cmd := press(m, kEnter)
	m = exec(m, cmd)
	if got != "/p2p "+peer || m.flash != "ok" {
		t.Fatalf("ran %q flash %q", got, m.flash)
	}
}

func TestTUIProfileShowsWalletAddress(t *testing.T) {
	m, _, _, _, _ := walletTUI(t)
	m, _ = press(m, kCtrlP)
	if v := m.View(); !strings.Contains(v, m.walletAddr()) || !strings.Contains(v, "w wallet") {
		t.Fatal("profile lacks the wallet address")
	}
	m, _ = press(m, runeKey('w'))
	if m.ov != ovWallet {
		t.Fatal("w in the profile opens the wallet")
	}
	h := ansi.Strip(helpView())
	for _, s := range []string{"Ctrl+W", "/wallet send", "/p2p"} {
		if !strings.Contains(h, s) {
			t.Fatalf("help lacks %s", s)
		}
	}
}

// The file format of the old TUI (before the merge): must still load.
func TestStoreLoadsOldFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), chatsFile)
	old := `{"contacts":[{"key":"aa","name":"Anna"},{"key":"bb"}],
"messages":[{"id":"out-1-1","peer":"aa","mine":true,"text":"hi","at":1700000000,"state":"sent"},
{"id":"in-2-2","peer":"aa","mine":false,"text":"hello","at":1700000100}],"unread":{"aa":1}}`
	if err := os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := loadStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Contacts) != 2 || s.Contacts[0].Name != "Anna" || len(s.Messages) != 2 ||
		!s.Messages[0].Mine || s.Messages[0].State != stateSent || s.Messages[1].Text != "hello" || s.Unread["aa"] != 1 {
		t.Fatalf("loaded %+v", s)
	}
}

// Rendered views at 100x30, printed with -v for the report.
func TestTUIRenderWalletAndPalette(t *testing.T) {
	m, _, _, _, _ := walletTUI(t)
	m.w, m.h = 100, 30
	m.wallet.net = "testnet"
	m, cmd := press(m, kCtrlW)
	m = exec(m, cmd)
	t.Log("\n" + ansi.Strip(m.View()))
	m.ov = ovNone
	m = typeText(m, "/")
	t.Log("\n" + ansi.Strip(m.View()))
}

// Ctrl+N in someone's chat names that person: the key is filled in and Enter saves the name.
func TestTUICtrlNInChatNamesThePeer(t *testing.T) {
	m, peer, _, _, _ := walletTUI(t)
	m.st.addContact(peer, "") // keep the contact, clear nothing: the name field starts with the current name
	m, _ = press(m, kCtrlN)
	if m.ov != ovNewChat || m.newKey.Value() != peer || m.newField != 1 || m.newName.Value() != "Anna" {
		t.Fatalf("ctrl+n in a chat: ov=%v key=%q field=%d name=%q", m.ov, m.newKey.Value(), m.newField, m.newName.Value())
	}
	m.newName.SetValue("Anna K")
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if c := m.st.contact(peer); c == nil || c.Name != "Anna K" || m.current() != peer {
		t.Fatal("enter should save the new name for this chat's key and stay in the chat")
	}
	// In Saved Messages, Ctrl+N is a plain new chat with an empty key.
	m.selectRow(indexOf(m.rows(), m.me))
	m, _ = press(m, kCtrlN)
	if m.newKey.Value() != "" || m.newField != 0 {
		t.Fatal("ctrl+n in Saved Messages starts an empty new chat")
	}
}
