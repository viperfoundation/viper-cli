package main

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/tl"
)

// testBroker stands in for the relay's signalling: a connectRequest becomes a connectOffer at the target, and the
// target's answer comes back as the connectAnswer (the relay's job, in-process). Its endpoints are loopback.
type testBroker struct {
	clients map[string]*ClientRelay
	mu      sync.Mutex
	answers []tl.Serializable
}

// endpointOf is the endpoint the relay would report for c: its punched socket's loopback address, one port below
// the socket so the derived-port start (+4 +-2) reaches it.
func endpointOf(c *ClientRelay) string {
	pc, err := c.probeSocket()
	if err != nil {
		return ""
	}
	return "127.0.0.1:" + strconv.Itoa(pc.LocalAddr().(*net.UDPAddr).Port-4)
}

func (b *testBroker) DoQuery(_ context.Context, _ uint64, q, result tl.Serializable) error {
	req, ok := q.(P2PConnectRequest)
	if !ok {
		return fmt.Errorf("unexpected query %T", q)
	}
	ans := P2PConnectAnswer{QueryID: req.QueryID}
	from, target := b.clients[req.FromPubKey], b.clients[req.TargetPubKey]
	if from == nil || target == nil {
		ans.Message = "no such peer"
	} else {
		offer := P2PConnectOffer{FromPubKey: req.FromPubKey, Endpoint: endpointOf(from), Candidates: req.Candidates, QueryID: req.QueryID}
		if err := target.handleQuery(nil, &rldp.Query{Data: offer}); err != nil {
			return err
		}
		ans.Success = target.p2p.allowed(req.FromPubKey)
		ans.Endpoint = endpointOf(target)
	}
	*result.(*P2PConnectAnswer) = ans
	return nil
}

func (b *testBroker) SendAnswer(_ context.Context, _ uint64, _ uint32, _, _ []byte, answer tl.Serializable) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answers = append(b.answers, answer)
	return nil
}

func (b *testBroker) SetOnQuery(func([]byte, *rldp.Query) error) {}

// Step 7: /p2p and an accepted offer bring up the link from either side, through the broker only. A second offer
// does not replace a live link.
func TestP2PSignallingFormsLink(t *testing.T) {
	for _, dir := range []string{"a->b", "b->a"} {
		t.Run(dir, func(t *testing.T) {
			a, b := newParty(t), newParty(t)
			ca, cb := a.client(), b.client()
			ca.p2p.add(b.hex())
			cb.p2p.add(a.hex())
			clients := map[string]*ClientRelay{a.hex(): ca, b.hex(): cb}
			ca.rldp = &testBroker{clients: clients}
			cb.rldp = &testBroker{clients: clients}
			refl, _ := fakeResponder(t, func(from *net.UDPAddr) []byte {
				s := from.String() // the relay sees the probe's source: loopback here
				return append([]byte("HP01\x04"+string(rune(len(s)))), s...)
			})
			ca.serverAddr, cb.serverAddr = refl, refl
			t.Cleanup(func() { ca.closePunched(); cb.closePunched() })

			src, dst, srcKey, dstKey := ca, cb, a.hex(), b.hex()
			if dir == "b->a" {
				src, dst, srcKey, dstKey = cb, ca, b.hex(), a.hex()
			}
			runP2P(&session{c: src}, "/p2p "+dstKey) // prints to stdout: no captureStdout, the link goroutines print too
			deadline := time.Now().Add(6 * time.Second)
			for time.Now().Before(deadline) && (src.punchedPeer(dstKey) == nil || dst.punchedPeer(srcKey) == nil) {
				time.Sleep(20 * time.Millisecond)
			}
			first := src.punchedPeer(dstKey)
			if first == nil || dst.punchedPeer(srcKey) == nil {
				t.Fatal("no link after /p2p")
			}
			// an offer while the link is alive is acked, and the link is kept
			dst.handleQuery(nil, &rldp.Query{Data: P2PConnectOffer{FromPubKey: srcKey, Endpoint: endpointOf(src), Candidates: "pq=127.0.0.1:1", QueryID: make([]byte, 32)}})
			time.Sleep(300 * time.Millisecond)
			if got := src.punchedPeer(dstKey); got != first {
				t.Fatal("a second offer replaced a live link")
			}
		})
	}
}
