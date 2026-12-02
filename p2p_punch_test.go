package main

import (
	"net"
	"strconv"
	"testing"
	"time"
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
