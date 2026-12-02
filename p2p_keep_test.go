package main

import (
	"context"
	"net"
	"testing"
	"time"
)

// Step 8: /p2p on a linked peer disconnects it, and a redial is then refused (until the next connect).
func TestP2PCommandDisconnectsLinked(t *testing.T) {
	a, b, ca, cb, _ := linkedPair(t)
	ca.rldp = &fakeRelay{}
	runP2P(&session{c: ca}, "/p2p "+b.hex())
	if ca.punchedPeer(b.hex()) != nil {
		t.Fatal("/p2p on a linked peer left the link up")
	}
	_, tr, err := cb.punchTransport()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: ca.p2p.conn.LocalAddr().(*net.UDPAddr).Port}
	if conn, err := tr.Dial(ctx, addr, punchedQUICClientTLS(cb.privateKey, a.pub), punchedQUICConfig()); err == nil {
		select {
		case <-conn.Context().Done():
		case <-time.After(2 * time.Second):
			t.Fatal("a redial was kept after /p2p disconnected the peer")
		}
	}
	time.Sleep(100 * time.Millisecond)
	if ca.punchedPeer(b.hex()) != nil {
		t.Fatal("redial re-attached after /p2p disconnected the peer")
	}
}

// Step 8: removing a peer from the allowlist closes its link on both sides.
func TestAllowlistRemovalClosesLink(t *testing.T) {
	_, b, ca, _, _ := linkedPair(t)
	if ca.punchedPeer(b.hex()) == nil {
		t.Fatal("no link to remove")
	}
	ca.p2p.forget(b.hex())
	for i := 0; i < 100 && ca.punchedPeer(b.hex()) != nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if ca.punchedPeer(b.hex()) != nil {
		t.Fatal("allowlist removal left the link up")
	}
}

// Step 8: the punched socket's reflexive address is refreshed on a timer (keeps the NAT mapping).
func TestReflexiveRefresh(t *testing.T) {
	old := p2pReflexRefresh
	p2pReflexRefresh = 50 * time.Millisecond
	t.Cleanup(func() { p2pReflexRefresh = old })
	me := newParty(t)
	refl, hits := fakeResponder(t, func(from *net.UDPAddr) []byte {
		s := from.String() // the relay answers with the probe's source, as it does
		return append([]byte("HP01\x04"+string(rune(len(s)))), s...)
	})
	c := me.client()
	c.serverAddr = refl
	t.Cleanup(func() { c.closePunched() })
	if _, err := c.probeSocket(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if n := hits(); n < 3 {
		t.Fatalf("%d reflexive probes in 400 ms, want the refresh to keep sending", n)
	}
}

// Step 8: Disconnect (Ctrl-C, quit, bot exit) closes the punched socket and its links.
func TestDisconnectClosesPunched(t *testing.T) {
	_, _, ca, _, _ := linkedPair(t)
	ca.Disconnect()
	if ca.p2p.conn != nil {
		t.Fatal("Disconnect left the punched socket open")
	}
}
