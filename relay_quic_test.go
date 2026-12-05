package main

// The relay over QUIC against an in-process relay double: tonutils' own QUIC gateway on a loopback socket, as the
// relay server runs it (relayServer quicserver.go), answering /register and /ping and forwarding chat messages.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/adnl/quic"
	"github.com/xssnick/tonutils-go/tl"
)

type quicRelay struct {
	t         *testing.T
	gw        *quic.Gateway
	pub       ed25519.PublicKey
	adnlAddr  string // what the client is given: the QUIC port minus 2
	mu        sync.Mutex
	peer      *quic.Peer
	registers int
	got       []ChatMessage
}

func newQUICRelay(t *testing.T) *quicRelay {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	gw, err := quic.NewGateway(priv)
	if err != nil {
		t.Fatal(err)
	}
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &quicRelay{t: t, gw: gw, pub: pub}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	r.adnlAddr = net.JoinHostPort("127.0.0.1", strconv.Itoa(port-2))
	gw.SetConnectionHandler(func(p *quic.Peer) error {
		r.mu.Lock()
		r.peer = p
		r.mu.Unlock()
		p.SetQueryHandler(r.onQuery)
		return nil
	})
	go gw.Serve(pc)
	t.Cleanup(func() { gw.Close(); pc.Close() })
	return r
}

func (r *quicRelay) onQuery(_ context.Context, payload []byte) ([]byte, error) {
	var obj tl.Serializable
	if _, err := tl.Parse(&obj, payload, true); err != nil {
		return nil, err
	}
	m, ok := obj.(ChatMessage)
	if !ok {
		return nil, errors.New("unexpected query")
	}
	resp := ChatResponse{Success: true, Message: "ok", MessageID: m.MessageID}
	r.mu.Lock()
	switch {
	case m.To == "server" && m.Content == "/register":
		r.registers++
		resp.Message = "registered"
	case m.To == "server" && m.Content == "/ping":
		resp.Message = "pong"
	default:
		r.got = append(r.got, m)
		resp.Message = "Message received"
	}
	r.mu.Unlock()
	return tl.Serialize(resp, true)
}

func (r *quicRelay) state() (registers, sent int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.registers, len(r.got)
}

// push is the relay delivering a chat message to the client over QUIC, as it does to a registered client.
func (r *quicRelay) push(m ChatMessage) (ChatResponse, error) {
	r.mu.Lock()
	p := r.peer
	r.mu.Unlock()
	if p == nil {
		return ChatResponse{}, errors.New("no client")
	}
	payload, _ := tl.Serialize(m, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ans, err := p.Query(ctx, payload, 1<<20)
	var resp ChatResponse
	if err == nil {
		_, err = tl.ParseNoCopy(&resp, ans, true)
	}
	return resp, err
}

func (r *quicRelay) dropClient() {
	r.mu.Lock()
	p := r.peer
	r.mu.Unlock()
	p.Close()
}

func waitQUIC(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out: %s", what)
}

func quicClient(t *testing.T, r *quicRelay, mode string) *ClientRelay {
	c := newParty(t).client()
	c.serverPubKey = r.pub
	c.transportMode = mode
	return c
}

func TestQUICRegisterSendReceivePing(t *testing.T) {
	r := newQUICRelay(t)
	me, friend := newParty(t), newParty(t)
	c := me.client()
	c.serverPubKey, c.transportMode = r.pub, transportQUIC
	c.dialRLDP = func(string) (relayPeer, relayTransport, error) {
		t.Error("RLDP dialled with -transport quic")
		return nil, nil, errors.New("no")
	}
	got := make(chan string, 1)
	c.onMessage = func(from, _, text string) { got <- from + "|" + text }
	if err := c.Connect(r.adnlAddr); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.transport().(*quicLink); !ok {
		t.Fatalf("live transport %T, want the QUIC link", c.transport())
	}
	if n, _ := r.state(); n != 1 {
		t.Fatalf("registers = %d", n)
	}

	if err := c.sendChat(friend.hex(), "hello over quic", hex.EncodeToString(make([]byte, 32))); err != nil {
		t.Fatal(err)
	}
	if _, sent := r.state(); sent != 1 || r.got[0].To != friend.hex() || r.got[0].From != me.hex() {
		t.Fatalf("relay got %+v", r.got)
	}

	resp, err := r.push(ChatMessage{From: friend.hex(), To: me.hex(), Content: encFor(t, friend, me, "hi from the relay"), Timestamp: time.Now().Unix(), MessageID: make([]byte, 32)})
	if err != nil || !resp.Success {
		t.Fatalf("push: %+v %v", resp, err)
	}
	select {
	case s := <-got:
		if s != friend.hex()+"|hi from the relay" {
			t.Fatalf("incoming %q", s)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no incoming message over QUIC")
	}

	if err := c.Ping(); err != nil {
		t.Fatalf("/ping over QUIC: %v", err)
	}
	c.teardown()
}

func TestQUICFallsBackToRLDPWhenRefused(t *testing.T) {
	defer func(a time.Duration) { quicDialTimeout = a }(quicDialTimeout)
	quicDialTimeout = 400 * time.Millisecond
	// nothing listens on the QUIC port: the dial times out
	pc, _ := net.ListenPacket("udp", "127.0.0.1:0")
	port := pc.LocalAddr().(*net.UDPAddr).Port
	pc.Close()
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port-2))

	for _, mode := range []string{transportAuto, transportQUIC} {
		c := newParty(t).client()
		c.serverPubKey, _, _ = ed25519.GenerateKey(rand.Reader)
		c.transportMode = mode
		f := &fakeRelay{sent: make(chan struct{}, 32)}
		c.dialRLDP = func(string) (relayPeer, relayTransport, error) { return &fakePeer{}, f, nil }
		err := c.Connect(addr)
		if mode == transportQUIC {
			if err == nil {
				t.Fatal("-transport quic must not fall back")
			}
			continue
		}
		if err != nil {
			t.Fatalf("auto: %v", err)
		}
		if c.transport() != relayTransport(f) {
			t.Fatalf("auto kept %T after a refused QUIC dial", c.transport())
		}
		if len(f.queries) == 0 || serverCmd(t, f, 0).Content != "/register" {
			t.Fatal("registered over RLDP expected")
		}
		if !time.Now().Before(c.quicSkipUntil) {
			t.Fatal("a failed QUIC dial must not be paid again on the very next reconnect")
		}
		c.teardown()
	}
}

func TestQUICReconnectsAfterTheConnectionDrops(t *testing.T) {
	r := newQUICRelay(t)
	c := quicClient(t, r, transportQUIC)
	if err := c.Connect(r.adnlAddr); err != nil {
		t.Fatal(err)
	}
	if n, _ := r.state(); n != 1 {
		t.Fatalf("registers = %d", n)
	}
	r.dropClient()
	waitQUIC(t, "the client to register again over a new QUIC connection", func() bool { n, _ := r.state(); return n == 2 })
	waitQUIC(t, "a working link after the reconnect", func() bool { return c.Ping() == nil })
	c.teardown()
}

func TestRelayQUICAddrIsPortPlusTwo(t *testing.T) {
	if a, err := relayQUICAddr("167.235.52.199:3478"); err != nil || a != "167.235.52.199:3480" {
		t.Fatal(a, err)
	}
	if _, err := relayQUICAddr("nope"); err == nil {
		t.Fatal("no port")
	}
	if m, err := parseTransportMode("rldp"); err != nil || m != "rldp" {
		t.Fatal(m, err)
	}
	if _, err := parseTransportMode("udp"); err == nil {
		t.Fatal("unknown mode accepted")
	}
}
