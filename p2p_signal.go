package main

// Signalling glue for punched links (app: macos/mobile/p2p_rendezvous.go:1018-1053, the reverse rendezvous).

import (
	"context"
	"crypto/rand"
	"log"
	"net"
	"time"
)

var (
	p2pReverseDelay    = 700 * time.Millisecond // the app waits before its connectRequest back (p2p_rendezvous.go:1018)
	p2pReverseCooldown = 20 * time.Second       // per peer
)

// reverseRendezvous asks the peer for a connectRequest back, so the peer's offer carries our candidates: the answer
// we get carries only an endpoint. Skipped while linked, and at most once per cooldown per peer.
func (c *ClientRelay) reverseRendezvous(peerHex string) {
	time.Sleep(p2pReverseDelay)
	if c.punchedPeer(peerHex) != nil || !c.p2p.reverseDue(peerHex, time.Now(), p2pReverseCooldown) {
		return
	}
	c.p2p.mu.Lock()
	pc := c.p2p.conn // never opens a socket: a torn-down client must not come back to life
	c.p2p.mu.Unlock()
	if pc == nil {
		return
	}
	qid := make([]byte, 32)
	rand.Read(qid)
	req := P2PConnectRequest{
		FromPubKey:   publicKeyToHex(c.publicKey),
		TargetPubKey: peerHex,
		Candidates:   joinCandidates(p2pCandidates(c.p2p.reflexiveAddr(), p2pLocalIPs(), pc.LocalAddr().(*net.UDPAddr).Port)),
		QueryID:      qid,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var ans P2PConnectAnswer
	if err := c.query(ctx, 8192, req, &ans); err != nil {
		log.Printf("%s reverse rendezvous to %s: %v", tag("p2p"), peerHex, err)
	}
}
