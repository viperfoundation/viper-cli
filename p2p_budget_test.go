package main

import (
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Step 9: an unreachable peer's attempt ends within its budget, and the send falls back to the relay (nothing hangs).
func TestUnreachablePeerBudget(t *testing.T) {
	oldR, oldI, oldG, oldD := punchProbeRounds, punchProbeInterval, punchAcceptGrace, punchedDialWindow
	punchProbeRounds, punchProbeInterval, punchAcceptGrace, punchedDialWindow = 3, 20*time.Millisecond, 100*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() {
		punchProbeRounds, punchProbeInterval, punchAcceptGrace, punchedDialWindow = oldR, oldI, oldG, oldD
	})
	dead := newParty(t)
	ca := newParty(t).client()
	ca.p2p.add(dead.hex())
	t.Cleanup(func() { ca.closePunched() })
	// a port with nothing behind it
	silent, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := silent.LocalAddr().(*net.UDPAddr).Port
	silent.Close()

	start := time.Now()
	ca.connectPunched(dead.hex(), []string{"pq=127.0.0.1:" + strconv.Itoa(port)})
	for i := 0; i < 300; i++ {
		ca.p2p.mu.Lock()
		_, running := ca.p2p.attempts[dead.hex()]
		ca.p2p.mu.Unlock()
		if !running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the attempt outlived its budget: %v", took)
	}
	if ca.punchedPeer(dead.hex()) != nil {
		t.Fatal("a link to nobody")
	}

	f := &fakeRelay{}
	ca.rldp = f
	if err := ca.sendChat(dead.hex(), "unreachable", strings.Repeat("ef", 32)); err != nil {
		t.Fatal(err)
	}
	if len(f.queries) != 1 {
		t.Fatalf("relay queries %d, want the fallback", len(f.queries))
	}
}
