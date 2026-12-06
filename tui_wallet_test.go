package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"github.com/xssnick/tonutils-go/tl"
	"github.com/xssnick/tonutils-go/ton/wallet"
	"net"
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
	m.send = func(string, string, string) error { *sent++; return nil }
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
	for _, want := range []string{"/wallet", "/p2p", "/contact [name]"} {
		if !strings.Contains(v, want) {
			t.Fatalf("palette after / lacks %s:\n%s", want, v)
		}
	}
	for _, no := range []string{"/msg", "/history", "/online", "exit"} {
		if strings.Contains(v, no) {
			t.Fatalf("palette lists %s:\n%s", no, v)
		}
	}
	if got := m.palette(); names(got) != "/analyze /contact /nearby /p2p /password /play /transcribe /voice /wallet" {
		t.Fatalf("palette in a chat: %+v", got)
	}
	m.selectRow(0)
	if got := m.palette(); names(got) != "/analyze /nearby /password /play /transcribe /voice /wallet" {
		t.Fatalf("palette in Saved Messages: %+v", got)
	}
	m.gotoTab(tabAI)
	m.focusTo(focusInput)
	if got := m.palette(); len(got) != 3 || got[0].Name != "/knowledge" || got[1].Name != "/model" || got[2].Name != "/voice" {
		t.Fatalf("palette in AI Chat: %+v", got)
	}
	m.gotoTab(tabChats)
	m.focusTo(focusInput)
	m.selectRow(1) // the person's chat (0 Saved Messages)
	m = typeText(m, "w")
	v = ansi.Strip(m.View())
	if !strings.Contains(v, "Wallet window") || strings.Contains(v, "/p2p") {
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
	if m.tab != tabWallet {
		t.Fatal("Ctrl+W opens the wallet")
	}
	m = exec(m, cmd)
	if v := m.View(); !strings.Contains(v, "💎") || m.wal.bal != "1.25" || !strings.Contains(v, "testnet") || !strings.Contains(v, middle(m.walletAddr(), 8, 6)) {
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
	if m.tab != tabWallet || m.wal.state != wsConfirm || !strings.Contains(m.wal.prompt, "Anna · V3R2 · "+usedAddr(t, m, peer)) || !strings.Contains(m.wal.prompt, "0.1 TON") {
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
	m.tab = tabChats
	m = typeText(m, "/nosuch")
	m, _ = press(m, kEnter)
	if !strings.Contains(m.flash, "unknown command") || len(m.st.Messages) != before {
		t.Fatalf("unknown command: flash %q", m.flash)
	}
}

// usedAddr: the address a send to peer really goes to (non-bounceable form of the same V3R2 account).
func usedAddr(t *testing.T, m tuiModel, peer string) string {
	t.Helper()
	a, err := m.wallet.sendTarget(peer)
	if err != nil {
		t.Fatal(err)
	}
	if w := walletAddrOf(t, m, peer); a.Bounce(true).String() != w {
		t.Fatalf("send target %s is not the V3R2 account %s", a, w)
	}
	return a.String()
}

func walletAddrOf(t *testing.T, m tuiModel, peerHex string) string {
	t.Helper()
	raw, _ := hex.DecodeString(peerHex)
	a, err := wallet.AddressFromPubKey(ed25519.PublicKey(raw), wallet.V3R2, wallet.DefaultSubwallet)
	if err != nil {
		t.Fatal(err)
	}
	return a.Testnet(m.wallet.net == "testnet").Bounce(true).String()
}

func TestTUIWalletShowsTheirAddress(t *testing.T) {
	m, peer, _, _, _ := walletTUI(t)
	m, cmd := press(m, kCtrlW)
	m = exec(m, cmd)
	want := walletAddrOf(t, m, peer)
	if m.theirAddr() != want || !strings.Contains(ansi.Strip(m.View()), "Their wallet") || !strings.Contains(ansi.Strip(m.View()), middle(want, 8, 6)) {
		t.Fatalf("their address %q want %q", m.theirAddr(), want)
	}
	var copied string
	m.copy = func(s string) error { copied = s; return nil }
	m, _ = press(m, runeKey('t'))
	if copied != want {
		t.Fatalf("t copied %q", copied)
	}
	m.tab = tabChats
	m.selectRow(0)
	m, _ = press(m, kCtrlW)
	if m.theirAddr() != "" || strings.Contains(ansi.Strip(m.View()), "Their wallet") {
		t.Fatal("Saved Messages shows only our own wallet")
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

// p2pTUI wires the model to a real client with a fake relay (answers every connectRequest with success).
func p2pTUI(t *testing.T) (m tuiModel, peer string, relay *fakeRelay) {
	m, peer, _, _, _ = walletTUI(t)
	me := newParty(t)
	refl, _ := fakeResponder(t, func(*net.UDPAddr) []byte {
		s := "203.0.113.9:4444"
		return append([]byte("HP01\x04"+string(rune(len(s)))), s...)
	})
	c := me.client()
	c.serverAddr = refl
	relay = &fakeRelay{respond: func(q, r tl.Serializable) error {
		*r.(*P2PConnectAnswer) = P2PConnectAnswer{Success: true, Endpoint: "198.51.100.2:777"}
		return nil
	}}
	c.rldp = relay
	t.Cleanup(func() {
		if c.p2p.conn != nil {
			c.p2p.conn.Close()
		}
	})
	m.p2p, m.p2pConnect = &c.p2p, c.p2pConnect
	return m, peer, relay
}

func chatCmd(t *testing.T, m tuiModel, line string) tuiModel {
	t.Helper()
	m = typeText(m, line)
	m, cmd := press(m, kEnter)
	return exec(m, cmd)
}

func TestTUIP2PToggle(t *testing.T) {
	m, peer, relay := p2pTUI(t)
	before := len(m.st.Messages)
	m = chatCmd(t, m, "/p2p")
	if len(relay.queries) != 1 || relay.queries[0].query.(P2PConnectRequest).TargetPubKey != peer || !m.p2p.allowed(peer) {
		t.Fatalf("on: queries %d allowed %v", len(relay.queries), m.p2p.allowed(peer))
	}
	if !strings.Contains(m.flash, "P2P on for Anna") || !strings.Contains(m.flash, "signalling only") || !strings.Contains(ansi.Strip(m.View()), "p2p: requested") {
		t.Fatalf("on: flash %q", m.flash)
	}
	m = chatCmd(t, m, "/p2p")
	if len(relay.queries) != 1 || m.p2p.allowed(peer) || m.flash != "P2P off for Anna" || strings.Contains(ansi.Strip(m.View()), "p2p: requested") {
		t.Fatalf("off: queries %d allowed %v flash %q", len(relay.queries), m.p2p.allowed(peer), m.flash)
	}
	m = chatCmd(t, m, "/p2p")
	if len(relay.queries) != 2 || !m.p2p.allowed(peer) || !strings.Contains(ansi.Strip(m.View()), "p2p: requested") {
		t.Fatal("on again sends a new request")
	}
	m.p2p.mark(peer, true)
	if !strings.Contains(ansi.Strip(m.View()), "p2p: offer accepted") {
		t.Fatal("accepted offer shows in the header")
	}
	if len(m.st.Messages) != before {
		t.Fatal("/p2p must add no chat line")
	}
	// a typed key is never used
	other := peerKey(t)
	m = chatCmd(t, m, "/p2p "+other)
	if len(relay.queries) != 2 || m.p2p.allowed(other) {
		t.Fatal("a typed key must be ignored")
	}
}

func TestTUIP2PRefusedStaysOff(t *testing.T) {
	m, peer, relay := p2pTUI(t)
	relay.respond = func(q, r tl.Serializable) error {
		*r.(*P2PConnectAnswer) = P2PConnectAnswer{Message: "rendezvous unavailable"}
		return nil
	}
	m = chatCmd(t, m, "/p2p")
	if m.p2p.status(peer) != "" || !strings.Contains(m.flash, "refused") {
		t.Fatalf("flash %q status %q", m.flash, m.p2p.status(peer))
	}
}

func TestTUIContactToggle(t *testing.T) {
	m, peer, _, relay, sent := walletTUI(t)
	m.st.removeContact(peer)
	m.st.Messages = append(m.st.Messages, storedMsg{ID: "in-1", Peer: peer, Text: "hi", At: 1})
	if m.st.isContact(peer) || indexOf(m.rows(), peer) == 0 {
		t.Fatal("a chat with messages is listed without being a contact")
	}
	before := len(m.st.Messages)
	m = chatCmd(t, m, "/contact Bobby")
	if c := m.st.contact(peer); c == nil || c.Name != "Bobby" || !m.st.isContact(peer) || !strings.Contains(m.flash, "added") {
		t.Fatalf("add: %+v flash %q", m.st.contact(peer), m.flash)
	}
	m = chatCmd(t, m, "/contact")
	if m.rmPeer != peer || !strings.Contains(ansi.Strip(m.View()), "Remove Bobby from contacts") {
		t.Fatal("remove asks first")
	}
	m, _ = press(m, kN)
	if m.rmPeer != "" || !m.st.isContact(peer) {
		t.Fatal("n cancels")
	}
	m = chatCmd(t, m, "/contact")
	m, _ = press(m, kY)
	if m.st.contact(peer) != nil || len(m.st.Messages) != before || m.rows()[m.sel] != peer {
		t.Fatalf("y removes the contact only, messages stay: %+v", m.st.Contacts)
	}
	// persisted: reload keeps the messages, not the contact
	s2, err := loadStore(m.st.path)
	if err != nil || s2.contact(peer) != nil || len(s2.Messages) != before {
		t.Fatalf("reload: %v %+v", err, s2)
	}
	// no name: opens the naming field for this chat's key
	m = chatCmd(t, m, "/contact")
	if m.ov != ovNewChat || m.newKey.Value() != peer || m.newField != 1 {
		t.Fatal("/contact without a name opens the naming field")
	}
	m.ov = ovNone
	m = chatCmd(t, m, "/contact "+peerKey(t))
	if m.st.isContact(peer) || m.ov != ovNone {
		t.Fatal("a typed key is not a name")
	}
	if len(m.st.Messages) != before || *sent != 0 || len(relay.queries) != 0 {
		t.Fatal("/contact is never a chat message and never reaches the relay")
	}
	m.selectRow(0)
	m = chatCmd(t, m, "/contact Me")
	if !strings.Contains(m.flash, "unknown command") || len(m.st.Contacts) != 0 {
		t.Fatalf("not available in Saved Messages: %q", m.flash)
	}
}

func TestStoreOldFileKeepsContactsAndAutoFlag(t *testing.T) {
	s := &chatStore{}
	s.addIncoming("aa")
	if s.isContact("aa") {
		t.Fatal("sender who wrote first is not a contact")
	}
	s.addContact("aa", "Anna")
	if !s.isContact("aa") {
		t.Fatal("naming makes a contact")
	}
	path := filepath.Join(t.TempDir(), chatsFile)
	os.WriteFile(path, []byte(`{"contacts":[{"key":"aa"}],"messages":[]}`), 0600)
	old, _ := loadStore(path)
	if !old.isContact("aa") {
		t.Fatal("entries of old files stay contacts")
	}
}

func TestTUIProfileShowsWalletAddress(t *testing.T) {
	m, _, _, _, _ := walletTUI(t)
	m, _ = press(m, kCtrlP)
	if v := m.View(); !strings.Contains(v, middle(m.walletAddr(), 8, 6)) || !strings.Contains(v, "w wallet") {
		t.Fatal("profile lacks the wallet address")
	}
	m, _ = press(m, runeKey('w'))
	if m.tab != tabWallet {
		t.Fatal("w in the profile opens the wallet")
	}
	h := ansi.Strip(helpView())
	for _, s := range []string{"Ctrl+W", "/wallet send", "/p2p", "/contact"} {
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
	m.tab = tabChats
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

// A friendly address typed in the Wallet form keeps its case: base64 is case-sensitive, so lowercasing it broke the
// checksum and the address was refused (2026-12-04). An upper-case hex key still names the person.
func TestTUIWalletFormKeepsAddressCase(t *testing.T) {
	m, peer, _, _, _ := walletTUI(t)
	friendly := walletAddrOf(t, m, peerKey(t))
	m, _ = press(m, kCtrlW, runeKey('s'))
	m = typeText(m, "0.1")
	m, _ = press(m, kEnter)
	m.wal.to.SetValue(friendly)
	m, _ = press(m, kEnter)
	if m.wal.state != wsConfirm || !strings.Contains(m.wal.prompt, friendly) {
		t.Fatalf("address %s refused: state %v msg %q", friendly, m.wal.state, m.wal.msg)
	}
	m.wal.state = wsMain
	m, _ = press(m, runeKey('s'))
	m = typeText(m, "0.1")
	m, _ = press(m, kEnter)
	m.wal.to.SetValue(strings.ToUpper(peer))
	m, _ = press(m, kEnter)
	if m.wal.state != wsConfirm || !strings.Contains(m.wal.prompt, "Anna") {
		t.Fatalf("upper-case key must still name the person: %q %q", m.wal.prompt, m.wal.msg)
	}
}

// names lists palette entries as "/a /b".
func names(cs []cmdSpec) string {
	var ns []string
	for _, c := range cs {
		ns = append(ns, c.Name)
	}
	return strings.Join(ns, " ")
}
