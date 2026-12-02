package main

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	quicgo "github.com/xssnick/quic-go-ton"
	"github.com/xssnick/tonutils-go/adnl/rldp"
)

// Review 1: an offer from a held (manually disconnected) peer is declined before any packet goes to it.
func TestHeldOfferDeclinedBeforeAnyPacket(t *testing.T) {
	me, x := newParty(t), newParty(t)
	c := me.client()
	c.p2p.add(x.hex())
	raw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var packets atomic.Int32
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, _, err := raw.ReadFrom(buf); err != nil {
				return
			}
			packets.Add(1)
		}
	}()
	f := &fakeRelay{}
	c.rldp = f
	t.Cleanup(func() { c.closePunched() })
	c.disconnectPunched(x.hex())

	addr := raw.LocalAddr().String()
	offer := P2PConnectOffer{FromPubKey: x.hex(), Endpoint: addr, Candidates: "pq=" + addr, QueryID: make([]byte, 32)}
	if err := c.handleQuery(nil, &rldp.Query{Data: offer}); err != nil {
		t.Fatal(err)
	}
	if ack := f.answers[0].(P2PConnectOfferAck); ack.Success {
		t.Fatal("offer from a held peer was acked")
	}
	time.Sleep(900 * time.Millisecond) // past the reverse-rendezvous delay
	c.p2p.mu.Lock()
	_, punching := c.p2p.attempts[x.hex()]
	c.p2p.mu.Unlock()
	if punching {
		t.Fatal("a punch attempt started for a held peer")
	}
	if len(f.queries) != 0 {
		t.Fatalf("%d relay queries (reverse rendezvous) for a held peer", len(f.queries))
	}
	if n := packets.Load(); n != 0 {
		t.Fatalf("%d packets reached the held peer", n)
	}
}

// Review 2: forget(X) that runs while X's connection is being attached leaves no stored link.
func TestForgetDuringAttachLeavesNoLink(t *testing.T) {
	me, x := newParty(t), newParty(t)
	c := me.client()
	c.p2p.add(x.hex())
	t.Cleanup(func() { c.closePunched() })

	// a real server-side connection from X: our listener accepts it, the test attaches it by hand
	sraw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	st := &quicgo.Transport{Conn: newProbeConn(sraw, me.pub)}
	lis, err := st.Listen(punchedQUICServerTLS(me.priv), punchedQUICConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	defer lis.Close()
	xraw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	xt := &quicgo.Transport{Conn: newProbeConn(xraw, x.pub)}
	defer xt.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go xt.Dial(ctx, sraw.LocalAddr(), punchedQUICClientTLS(x.priv, me.pub), punchedQUICConfig())
	sconn, err := lis.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}

	raced := make(chan struct{})
	attachRaceHook = func() { // runs between the allowlist check and the insert
		go func() {
			c.p2p.forget(x.hex())
			close(raced)
		}()
		select {
		case <-raced:
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Cleanup(func() { attachRaceHook = nil })
	c.attachPunchedPeer(sconn, true)
	<-raced
	if c.punchedPeer(x.hex()) != nil {
		t.Fatal("a link was stored for a peer that was removed during the attach")
	}
	select {
	case <-sconn.Context().Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the connection of a removed peer was kept")
	}
}

// Review 2: a link is not used for a peer that is no longer allowed, or is held.
func TestPunchedPeerRefusesUnlisted(t *testing.T) {
	_, b, ca, _, _ := linkedPair(t)
	if ca.punchedPeer(b.hex()) == nil {
		t.Fatal("no link")
	}
	ca.p2p.mu.Lock()
	delete(ca.p2p.allow, b.hex())
	ca.p2p.mu.Unlock()
	if ca.punchedPeer(b.hex()) != nil {
		t.Fatal("a link to an unlisted peer is still used")
	}
}
