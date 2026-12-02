package main

import (
	"net"
	"sync/atomic"
	"testing"
	"time"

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
