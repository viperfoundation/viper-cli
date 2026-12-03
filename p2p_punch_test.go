package main

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	quicgo "github.com/xssnick/quic-go-ton"
)

// Step 1: a probe from a raw socket is answered by the punched socket, and its source is learned.
func TestProbeConnAcksREQAndLearns(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	raw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pc := newProbeConn(raw, me.pub)
	t.Cleanup(func() { pc.Close() })
	cli, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	if _, err := cli.WriteTo(hp01Probe(hp01TypeReq, peer.pub), raw.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	cli.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := cli.ReadFrom(buf)
	if err != nil || n != hp01Len || string(buf[:4]) != hp01Magic || buf[4] != hp01TypeAck {
		t.Fatalf("no ACK to REQ: n=%d err=%v buf=%x", n, err, buf[:n])
	}
	var id [8]byte
	copy(id[:], peer.pub[:8])
	if got := pc.learnedAddr(id, time.Time{}); got == nil || got.String() != cli.LocalAddr().String() {
		t.Fatalf("learned %v, want %s", got, cli.LocalAddr())
	}
}

// pqAddr is the loopback candidate of a client's punched socket, as its peer would be told it.
func pqAddr(t *testing.T, c *ClientRelay) string {
	t.Helper()
	pc, err := c.probeSocket()
	if err != nil {
		t.Fatal(err)
	}
	return "pq=127.0.0.1:" + strconv.Itoa(pc.LocalAddr().(*net.UDPAddr).Port)
}

// Step 3 (main test): two clients, mutual allowlist, loopback, pq= candidates exchanged directly. Both attach
// within 5 s, the smaller key dialled, and each side keeps exactly one connection.
func TestPunchedPairLinks(t *testing.T) {
	a, b := newParty(t), newParty(t)
	ca, cb := a.client(), b.client()
	ca.p2p.add(b.hex())
	cb.p2p.add(a.hex())
	t.Cleanup(func() { ca.closePunched(); cb.closePunched() })
	ca.connectPunched(b.hex(), []string{pqAddr(t, cb)})
	cb.connectPunched(a.hex(), []string{pqAddr(t, ca)})

	deadline := time.Now().Add(5 * time.Second)
	var pa, pb *punchedPeer
	for time.Now().Before(deadline) && (pa == nil || pb == nil) {
		pa, pb = ca.punchedPeer(b.hex()), cb.punchedPeer(a.hex())
		time.Sleep(20 * time.Millisecond)
	}
	if pa == nil || pb == nil {
		t.Fatalf("no link within 5 s: a->b %v, b->a %v", pa != nil, pb != nil)
	}
	smallerDials := a.hex() < b.hex()
	if pa.inbound == smallerDials || pb.inbound != smallerDials {
		t.Fatalf("smaller key must dial: a inbound=%v b inbound=%v", pa.inbound, pb.inbound)
	}
	time.Sleep(300 * time.Millisecond)
	port := func(a net.Addr) int { return a.(*net.UDPAddr).Port }
	if !pa.alive() || !pb.alive() || port(pa.conn.LocalAddr()) != port(pb.conn.RemoteAddr()) || port(pb.conn.LocalAddr()) != port(pa.conn.RemoteAddr()) {
		t.Fatal("the two sides do not share one connection")
	}
}

// Step 4: a manual disconnect holds the peer off; a redial is closed on attach, until the next connect.
func TestPunchedHoldRefusesRedial(t *testing.T) {
	a, b := newParty(t), newParty(t)
	ca, cb := a.client(), b.client()
	ca.p2p.add(b.hex())
	cb.p2p.add(a.hex())
	t.Cleanup(func() { ca.closePunched(); cb.closePunched() })
	ca.connectPunched(b.hex(), []string{pqAddr(t, cb)})
	cb.connectPunched(a.hex(), []string{pqAddr(t, ca)})
	for i := 0; i < 250 && (ca.punchedPeer(b.hex()) == nil || cb.punchedPeer(a.hex()) == nil); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if cb.punchedPeer(a.hex()) == nil {
		t.Fatal("no link to disconnect")
	}
	cb.disconnectPunched(a.hex())
	if cb.punchedPeer(a.hex()) != nil {
		t.Fatal("disconnect left the link up")
	}
	// the peer's kept link redials our socket: the redial must be refused
	_, tr, err := ca.punchTransport()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := tr.Dial(ctx, cb.p2p.conn.LocalAddr().(*net.UDPAddr), punchedQUICClientTLS(ca.privateKey, b.pub), punchedQUICConfig())
	if err == nil {
		select {
		case <-conn.Context().Done():
		case <-time.After(2 * time.Second):
			t.Fatal("the redial was kept after a manual disconnect")
		}
	}
	time.Sleep(100 * time.Millisecond)
	if cb.punchedPeer(a.hex()) != nil {
		t.Fatal("link re-attached after a manual disconnect")
	}
}

// Step 4: both sides dial at once; each keeps the connection the smaller key dialled.
func TestSimultaneousDialsConverge(t *testing.T) {
	a, b := newParty(t), newParty(t)
	ca, cb := a.client(), b.client()
	ca.p2p.add(b.hex())
	cb.p2p.add(a.hex())
	t.Cleanup(func() { ca.closePunched(); cb.closePunched() })
	pa, ta, err := ca.punchTransport()
	if err != nil {
		t.Fatal(err)
	}
	pb, tb, err := cb.punchTransport()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	loop := func(p *probeConn) net.Addr {
		return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p.LocalAddr().(*net.UDPAddr).Port}
	}
	// both dials in flight at once: each side's listener also gets the other's handshake
	type dialed struct {
		c    *ClientRelay
		conn *quicgo.Conn
		err  error
	}
	out := make(chan dialed, 2)
	go func() {
		conn, err := ta.Dial(ctx, loop(pb), punchedQUICClientTLS(a.priv, b.pub), punchedQUICConfig())
		out <- dialed{ca, conn, err}
	}()
	go func() {
		conn, err := tb.Dial(ctx, loop(pa), punchedQUICClientTLS(b.priv, a.pub), punchedQUICConfig())
		out <- dialed{cb, conn, err}
	}()
	for i := 0; i < 2; i++ {
		d := <-out
		if d.err != nil {
			t.Fatalf("dial: %v", d.err)
		}
		d.c.attachPunchedPeer(d.conn, false) // what connectPunched does with a dial that succeeded
	}
	smaller, larger := ca, cb // the clients, and the keys they see each other by
	sKey, lKey := a.hex(), b.hex()
	if b.hex() < a.hex() {
		smaller, larger = cb, ca
		sKey, lKey = b.hex(), a.hex()
	}
	time.Sleep(500 * time.Millisecond) // the loser is closed within a round trip; read the settled registry
	ps, pl := smaller.punchedPeer(lKey), larger.punchedPeer(sKey)
	if ps == nil || pl == nil {
		t.Fatal("no converged link")
	}
	if ps.inbound || !pl.inbound {
		t.Fatalf("the smaller key's dial must survive: smaller inbound=%v larger inbound=%v", ps.inbound, pl.inbound)
	}
	if ps.conn.LocalAddr().(*net.UDPAddr).Port != pl.conn.RemoteAddr().(*net.UDPAddr).Port {
		t.Fatal("the two sides kept different connections")
	}
}

// Step 4: the status the chat subtitle shows ("p2p: direct") is set by a live link.
func TestPunchedStatusDirect(t *testing.T) {
	a, b := newParty(t), newParty(t)
	ca, cb := a.client(), b.client()
	ca.p2p.add(b.hex())
	cb.p2p.add(a.hex())
	t.Cleanup(func() { ca.closePunched(); cb.closePunched() })
	ca.connectPunched(b.hex(), []string{pqAddr(t, cb)})
	cb.connectPunched(a.hex(), []string{pqAddr(t, ca)})
	for i := 0; i < 250 && ca.punchedPeer(b.hex()) == nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if got := ca.p2p.status(b.hex()); got != "direct" {
		t.Fatalf("status %q, want direct", got)
	}
}
