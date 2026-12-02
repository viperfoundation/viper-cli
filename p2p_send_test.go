package main

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/adnl/rldp"
)

// Step 6: a send over a live link is answered Success, is delivered, and never touches the relay.
func TestP2PSendDeliveredOverQUIC(t *testing.T) {
	a, _, _, cb, shown := linkedPair(t)
	f := &fakeRelay{}
	cb.rldp = f
	id := strings.Repeat("ab", 32)
	if err := cb.sendChat(a.hex(), "hi direct", id); err != nil {
		t.Fatal(err)
	}
	if len(f.queries) != 0 {
		t.Fatalf("relay saw %d queries for a direct send", len(f.queries))
	}
	if ok, err := cb.checkDelivered(id); !ok || err != nil || len(f.queries) != 0 {
		t.Fatalf("delivered %v err %v, relay queries %d: want delivered with no relay poll", ok, err, len(f.queries))
	}
	if got := shown(); len(got) != 1 || got[0] != "hi direct" {
		t.Fatalf("receiver shows %q, want the message once", got)
	}
}

// Step 6: no live link: the send goes to the relay under the stored id.
func TestP2PSendNoPeerUsesRelay(t *testing.T) {
	a, me := newParty(t), newParty(t)
	c := me.client()
	f := &fakeRelay{}
	c.rldp = f
	id := strings.Repeat("0c", 32)
	if err := c.sendChat(a.hex(), "hi relay", id); err != nil {
		t.Fatal(err)
	}
	if len(f.queries) != 1 {
		t.Fatalf("relay queries %d, want 1", len(f.queries))
	}
	if got := f.queries[0].query.(ChatMessage); got.From != me.hex() || got.To != a.hex() {
		t.Fatalf("relay message %+v", got)
	}
}

// Step 6: the link dies before the send: the relay gets the SAME id, and the receiver shows it once.
func TestP2PSendFallsBackToRelaySameID(t *testing.T) {
	a, _, ca, cb, shown := linkedPair(t)
	f := &fakeRelay{}
	cb.rldp = f
	cb.punchedPeer(a.hex()).close()
	for i := 0; i < 100 && cb.punchedPeer(a.hex()) != nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	id := strings.Repeat("cd", 32)
	if err := cb.sendChat(a.hex(), "fallback text", id); err != nil {
		t.Fatal(err)
	}
	if len(f.queries) != 1 {
		t.Fatalf("relay queries %d, want 1", len(f.queries))
	}
	relayed := f.queries[0].query.(ChatMessage)
	if hex.EncodeToString(relayed.MessageID) != id {
		t.Fatalf("relay copy has id %x, want the stored id %s", relayed.MessageID, id)
	}
	// the relay delivers it to the receiver twice (a retry), under the same id: one bubble
	f2 := &fakeRelay{}
	ca.rldp = f2
	for i := 0; i < 2; i++ {
		if err := ca.handleQuery(nil, &rldp.Query{Data: relayed}); err != nil {
			t.Fatal(err)
		}
	}
	if got := shown(); len(got) != 1 || got[0] != "fallback text" {
		t.Fatalf("shown %q, want once", got)
	}
}
