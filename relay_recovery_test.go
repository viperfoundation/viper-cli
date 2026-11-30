package main

// Connection recovery and the send queue: fake peer and fake relay only, no network, no real relay.

import (
	"bytes"
	"context"
	"crypto/ed25519"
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
	m, _ = press(m, kDown, kEnter)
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
	m, _ = press(m, kDown, kEnter)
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
	r.onMessage = func(string, string) { shown++ }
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
