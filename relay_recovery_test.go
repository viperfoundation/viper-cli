package main

// Connection recovery and the send queue: fake peer and fake relay only, no network, no real relay.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/xssnick/tonutils-go/adnl"
	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/tl"
)

// dropPeer is an adnl.Peer whose remote side can drop: drop() fires the disconnect handler like a closed socket.
type dropPeer struct {
	adnl.Peer
	mu     sync.Mutex
	onDrop func(string, ed25519.PublicKey)
}

func (p *dropPeer) Ping(context.Context) (time.Duration, error) { return time.Millisecond, nil }
func (p *dropPeer) Close()                                      {}
func (p *dropPeer) Reinit()                                     {}

func (p *dropPeer) SetDisconnectHandler(h func(string, ed25519.PublicKey)) {
	p.mu.Lock()
	p.onDrop = h
	p.mu.Unlock()
}

func (p *dropPeer) drop() {
	p.mu.Lock()
	h := p.onDrop
	p.mu.Unlock()
	if h != nil {
		h("", nil)
	}
}

type dialed struct {
	p *dropPeer
	f *fakeRelay
}

// recoveryClient is a client whose dial makes a fake connection and reports it on conns.
func recoveryClient(t *testing.T) (*ClientRelay, chan dialed) {
	c := newParty(t).client()
	conns := make(chan dialed, 8)
	c.dial = func(string) (adnl.Peer, relayTransport, error) {
		d := dialed{&dropPeer{}, &fakeRelay{sent: make(chan struct{}, 32)}}
		conns <- d
		return d.p, d.f, nil
	}
	return c, conns
}

func nextDial(t *testing.T, conns chan dialed) dialed {
	t.Helper()
	select {
	case d := <-conns:
		return d
	case <-time.After(2 * time.Second):
		t.Fatal("no new connection within 2 s: the relay was not re-dialled at once")
	}
	return dialed{}
}

// runCmd runs a command and every command of a batch, returning the messages they made.
func runCmd(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if b, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range b {
			out = append(out, runCmd(c)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

func TestRecoveryReconnectsAtOnceWhenPeerCloses(t *testing.T) {
	c, conns := recoveryClient(t)
	if err := c.Connect("relay:1"); err != nil {
		t.Fatal(err)
	}
	first := nextDial(t, conns)
	first.p.drop()
	second := nextDial(t, conns)
	select {
	case <-second.f.sent:
	case <-time.After(2 * time.Second):
		t.Fatal("no /register on the new connection")
	}
	if m := serverCmd(t, second.f, 0); m.Content != "/register" {
		t.Fatalf("query %+v, want /register", m)
	}
}

func TestRecoveryRegisterRetriesThenSucceeds(t *testing.T) {
	c := newParty(t).client()
	n := 0
	f := &fakeRelay{respond: func(_, r tl.Serializable) error {
		n++
		if n < 3 {
			return errors.New("timeout")
		}
		*r.(*ChatResponse) = ChatResponse{Success: true, Message: "Registered"}
		return nil
	}}
	c.rldp = f
	if err := c.registerWithRetry(); err != nil {
		t.Fatalf("registerWithRetry after two failures: %v", err)
	}
	if len(f.queries) != 3 {
		t.Fatalf("%d /register tries, want 3", len(f.queries))
	}
}

func TestQueuedMessageDeliveredAfterReconnect(t *testing.T) {
	old := pingEvery
	pingEvery = time.Millisecond
	defer func() { pingEvery = old }()
	m := testTUI(t)
	friend := peerKey(t)
	m.st.addContact(friend, "Anna")
	up := false
	var delivered []string
	send := func(_, s, _ string) error {
		if !up {
			return fmt.Errorf("%w: connection closed", errTransient)
		}
		delivered = append(delivered, s)
		return nil
	}
	ping := func() error { return nil }
	m = feed(m, relayMsg{status: "online", send: send, ping: ping})
	m, _ = press(m, kDown, kDown, kEnter)
	m = typeText(m, "hello there")
	m, cmd := press(m, kEnter)
	m = feed(m, cmd()) // transport error: the message stays pending
	if st := m.st.chat(friend)[0].State; st != statePending {
		t.Fatalf("after a transport error the state is %s, want pending", st)
	}
	up = true
	m = feed(m, relayMsg{status: "reconnecting", send: send, ping: ping})
	x, cmd := m.Update(relayMsg{status: "online", send: send, ping: ping})
	m = x.(tuiModel)
	for _, msg := range runCmd(cmd) {
		m = feed(m, msg)
	}
	if len(delivered) != 1 || delivered[0] != "hello there" {
		t.Fatalf("delivered %v after reconnect, want the queued message once", delivered)
	}
	if st := m.st.chat(friend)[0].State; st != stateSent {
		t.Fatalf("state %s after reconnect, want sent (not failed)", st)
	}
}

func TestPermanentErrorMarksNotSentAtOnce(t *testing.T) {
	m := testTUI(t)
	friend := peerKey(t)
	m.st.addContact(friend, "Anna")
	send := func(_, _, _ string) error { return errors.New("relay refused: bad key") }
	m = feed(m, relayMsg{status: "online", send: send, ping: func() error { return nil }})
	m, _ = press(m, kDown, kDown, kEnter)
	m = typeText(m, "hi")
	m, cmd := press(m, kEnter)
	x, retry := m.Update(cmd())
	m = x.(tuiModel)
	if retry != nil || m.st.chat(friend)[0].State != stateFailed || !strings.Contains(m.View(), "not sent") {
		t.Fatal("a permanent error must mark the message not sent at once, with no retry")
	}
}

// The relay accepted the first copy but its answer was lost: the resend keeps the MessageID, the receiver shows it once.
func TestResendKeepsMessageIDAndShowsOnce(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	c := me.client()
	f := &fakeRelay{}
	first := true
	f.respond = func(_, r tl.Serializable) error {
		if first {
			first = false
			return errors.New("answer lost") // accepted by the relay, but the sender sees a transport error
		}
		*r.(*ChatResponse) = ChatResponse{Success: true, Message: "ok"}
		return nil
	}
	c.rldp = f
	if err := c.sendChat(peer.hex(), "hi", "out-1"); !errors.Is(err, errTransient) {
		t.Fatalf("first copy: err %v, want a transient error", err)
	}
	if err := c.sendChat(peer.hex(), "hi", "out-1"); err != nil {
		t.Fatalf("resend: %v", err)
	}
	if len(f.queries) != 2 {
		t.Fatalf("%d copies on the wire, want 2", len(f.queries))
	}
	a, b := f.queries[0].query.(ChatMessage), f.queries[1].query.(ChatMessage)
	if !bytes.Equal(a.MessageID, b.MessageID) || len(a.MessageID) != 32 {
		t.Fatalf("resend changed the MessageID: %x vs %x", a.MessageID, b.MessageID)
	}

	// Receiver side: both copies are acknowledged, only the first is shown.
	r := peer.client()
	rf := &fakeRelay{}
	r.rldp = rf
	shown := 0
	r.onMessage = func(string, string, string) { shown++ }
	out := captureStdout(t, func() {
		for _, q := range []ChatMessage{a, b} {
			if err := r.handleQuery(nil, &rldp.Query{Data: q}); err != nil {
				t.Fatal(err)
			}
		}
	})
	if shown != 1 || strings.Count(out, "Message from") != 1 {
		t.Fatalf("shown %d times (%q), want once", shown, out)
	}
	if len(rf.answers) != 2 {
		t.Fatalf("%d acks, want 2 (the duplicate must still be acknowledged)", len(rf.answers))
	}
}

// Cold start: the first message is composed while the client is still connecting; once it registers and goes
// online, the message must reach the relay exactly once (no reconnect involved, this is the very first online).
func TestColdStartFirstMessageDeliveredOnce(t *testing.T) {
	old := pingEvery
	pingEvery = time.Millisecond
	defer func() { pingEvery = old }()
	m := testTUI(t)
	friend := peerKey(t)
	m.st.addContact(friend, "Anna")
	m = feed(m, relayMsg{status: "connecting"}) // no send yet: Connect has not returned
	m, _ = press(m, kDown, kDown, kEnter)
	m = typeText(m, "first ever")
	m, cmd := press(m, kEnter) // composed and sent before the first online
	if cmd != nil {
		t.Fatal("a send before the relay is online must not go on the wire yet")
	}
	var delivered []string
	send := func(_, s, _ string) error {
		delivered = append(delivered, s)
		return nil
	}
	x, cmd := m.Update(relayMsg{status: "online", send: send, ping: func() error { return nil }})
	m = x.(tuiModel)
	for _, msg := range runCmd(cmd) {
		m = feed(m, msg)
	}
	if len(delivered) != 1 || delivered[0] != "first ever" {
		t.Fatalf("delivered %q after the first online, want \"first ever\" exactly once", delivered)
	}
	if st := m.st.chat(friend)[0].State; st != stateSent {
		t.Fatalf("state %s after the first online, want sent", st)
	}
}

// The relay stores the message (accepted = sent) and answers delivery_check with success=false until the recipient
// has it: the card shows single ✓ (delivered) only after that answer, and the payload is never sent twice.
func TestDeliveredOnlyAfterRelayConfirms(t *testing.T) {
	oldPing, oldFirst, oldMax, oldLife := pingEvery, deliveryFirst, deliveryMax, deliveryLifetime
	pingEvery, deliveryFirst, deliveryMax, deliveryLifetime = time.Millisecond, time.Millisecond, time.Millisecond, time.Hour
	defer func() { pingEvery, deliveryFirst, deliveryMax, deliveryLifetime = oldPing, oldFirst, oldMax, oldLife }()

	me, peer := newParty(t), newParty(t)
	c := me.client()
	f := &fakeRelay{}
	polls, chats := 0, 0
	f.respond = func(q, r tl.Serializable) error {
		if dc, ok := q.(DeliveryCheckRequest); ok {
			polls++
			*r.(*DeliveryCheckResponse) = DeliveryCheckResponse{Success: polls > 2, MessageID: dc.MessageID}
			return nil
		}
		chats++
		*r.(*ChatResponse) = ChatResponse{Success: true, Message: "stored"}
		return nil
	}
	c.rldp = f

	m := testTUI(t)
	friend := peer.hex()
	m.st.addContact(friend, "Anna")
	m = feed(m, relayMsg{status: "online", send: c.sendChat, check: c.checkDelivered, ping: func() error { return nil }})
	m, _ = press(m, kDown, kDown, kEnter)
	m = typeText(m, "hello")
	m, sendCmd := press(m, kEnter)

	next := sendCmd
	for i := 0; i < 30 && m.st.chat(friend)[0].State != stateDelivered; i++ {
		var cmds []tea.Cmd
		for _, msg := range runCmd(next) {
			x, c2 := m.Update(msg)
			m = x.(tuiModel)
			cmds = append(cmds, c2)
		}
		next = tea.Batch(cmds...)
		if polls < 3 && m.st.chat(friend)[0].State == stateDelivered {
			t.Fatalf("delivered after %d checks, before the relay said so", polls)
		}
	}
	if st := m.st.chat(friend)[0].State; st != stateDelivered {
		t.Fatalf("state %s after %d checks and %d sends, want delivered", st, polls, chats)
	}
	if polls != 3 {
		t.Fatalf("%d delivery checks, want 3 (no polling after the relay confirmed)", polls)
	}
	if chats != 1 {
		t.Fatalf("payload sent %d times, want once (the poll must not resend it)", chats)
	}
}

// Polling parks once the lifetime is used up, and a reconnect polls the sent message again (the relay may have it now).
func TestDeliveryPollParksThenRepollsOnReconnect(t *testing.T) {
	oldPing, oldFirst, oldMax, oldLife := pingEvery, deliveryFirst, deliveryMax, deliveryLifetime
	pingEvery, deliveryFirst, deliveryMax, deliveryLifetime = time.Millisecond, time.Millisecond, time.Millisecond, 3*time.Millisecond
	defer func() { pingEvery, deliveryFirst, deliveryMax, deliveryLifetime = oldPing, oldFirst, oldMax, oldLife }()

	m := testTUI(t)
	friend := peerKey(t)
	m.st.addContact(friend, "Anna")
	checks := 0
	check := func(string) (bool, error) { checks++; return false, nil }
	send := func(_, _, _ string) error { return nil }
	m = feed(m, relayMsg{status: "online", send: send, check: check, ping: func() error { return nil }})
	m.st.Messages = append(m.st.Messages, storedMsg{ID: "x", Peer: friend, Mine: true, Text: "hi", At: 1, State: stateSent})

	x, next := m.Update(pollMsg{id: "x"})
	m = x.(tuiModel)
	for i := 0; i < 50 && next != nil; i++ {
		var cmds []tea.Cmd
		for _, msg := range runCmd(next) {
			x, c := m.Update(msg)
			m = x.(tuiModel)
			cmds = append(cmds, c)
		}
		next = tea.Batch(cmds...)
	}
	if next != nil {
		t.Fatal("still polling after the lifetime")
	}
	parkedAt := checks
	if parkedAt < 2 {
		t.Fatalf("%d checks before parking, want the backoff to run", parkedAt)
	}

	m = feed(m, relayMsg{status: "reconnecting", send: send, check: check, ping: func() error { return nil }})
	x, rec := m.Update(relayMsg{status: "online", send: send, check: check, ping: func() error { return nil }})
	m = x.(tuiModel)
	for _, msg := range runCmd(rec) {
		m, _ = feed2(m, msg)
	}
	if checks != parkedAt+1 {
		t.Fatalf("%d checks after the reconnect, want one more than the %d before", checks, parkedAt)
	}
}

// feed2 is feed that also returns the next command.
func feed2(m tuiModel, msg tea.Msg) (tuiModel, tea.Cmd) {
	x, c := m.Update(msg)
	return x.(tuiModel), c
}

// The id scheme of the app (viper-private/macos/mobile/chatorder.go:65-106): "VQc", a flag byte ('0' unordered),
// sha256[:6] of the previous two ids to the same peer, then 16 random bytes. The relay keys dedup and delivery on it.
func TestChatMessageIDMatchesApp(t *testing.T) {
	prev, prevPrev := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	id := newChatMessageID(prev, prevPrev)
	if len(id) != 32 || string(id[0:3]) != "VQc" || id[3] != '0' {
		t.Fatalf("id %x: want 32 bytes, magic VQc, flag '0'", id)
	}
	d1, d2 := sha256.Sum256(prev), sha256.Sum256(prevPrev)
	if !bytes.Equal(id[4:10], d1[:6]) || !bytes.Equal(id[10:16], d2[:6]) {
		t.Fatalf("id %x: the previous-id digests are not sha256[:6] of the previous two ids", id)
	}
	first := newChatMessageID(nil, nil)
	if !bytes.Equal(first[4:16], make([]byte, 12)) {
		t.Fatalf("first id %x: no previous ids, so the digests must be zero", first)
	}
}

// The app prefixes every outgoing content with "1|" (viper-private macos/mobile/tonwhisper.go:3604 addVersionPrefix);
// the relay takes only "1|"-prefixed content into the delivery pool (relayServer/main.go:3905, isVersionV1), so we do too.
func TestSentContentCarriesAppVersionPrefix(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	msg, err := me.client().sealedMessage(peer.hex(), "hi")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(msg.Content, "1|ENC|") {
		t.Fatalf("content %.20q: want the app's \"1|\" prefix before ENC|", msg.Content)
	}
}

// A "1|"-prefixed ENC message (as the relay stores it, unstripped in history) decrypts like a plain one.
func TestPrefixedEncryptedContentDecrypts(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	c := me.client()
	got := c.tryDecryptMessage("1|"+encFor(t, peer, me, "hello"), peer.hex())
	if !strings.HasPrefix(got, "hello") {
		t.Fatalf("got %q, want the plaintext hello", got)
	}
}
