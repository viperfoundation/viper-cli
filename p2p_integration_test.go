//go:build integration

package main

// Real-relay P2P signalling. Opt-in (integration tag); uses only the stored peers agent-a and agent-b.

import (
	"net"
	"strings"
	"testing"
	"time"
)

// The default relay's reflexive responder on port+1 (deployed relay may be older than the app and not have it).
func TestIntegrationP2PReflexive(t *testing.T) {
	me := newParty(t)
	pc, err := net.ListenPacket("udp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	got, err := reflexQuery(pc, "167.235.52.199:3478", me.pub, 3, 1500*time.Millisecond)
	if err != nil {
		t.Fatalf("no reflexive answer from the default relay port+1: %v", err)
	}
	t.Logf("reflexive endpoint seen by the relay: %s", got)
}

// agent-a asks for a link to agent-b; b allows a, so it acks the offer. Logs what the relay answered.
func TestIntegrationP2PRendezvous(t *testing.T) {
	key, addr := relayTarget(t)
	ca, _ := connectPeer(t, peerNames[0], false, key, addr)
	cb, _ := connectPeer(t, peerNames[1], false, key, addr)
	cb.p2p.add(publicKeyToHex(ca.publicKey))
	var ans *P2PConnectAnswer
	out := captureStdout(t, func() {
		var err error
		if ans, err = ca.p2pConnect(publicKeyToHex(cb.publicKey)); err != nil {
			t.Error(err)
		}
		time.Sleep(2 * time.Second) // b's screen line
	})
	t.Logf("answer: %+v\nscreen: %s", ans, out)
	if ans == nil || !ans.Success {
		t.Fatalf("relay refused or did not answer: %+v", ans)
	}
	if !strings.Contains(out, "[p2p] offer from "+publicKeyToHex(ca.publicKey)) {
		t.Errorf("b did not show the offer")
	}
	if ca.p2p.conn != nil {
		ca.p2p.conn.Close()
	}
}
