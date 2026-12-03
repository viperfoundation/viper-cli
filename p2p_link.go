package main

// A punched QUIC link: attach rules, the accept loop, and teardown (app: macos/mobile/p2p_punched_quic.go:1140-1330).

import (
	"context"
	"encoding/hex"
	"fmt"
	"log"
	"strings"

	quicgo "github.com/xssnick/quic-go-ton"
)

// punchedPeer is one live direct link. preferred: the connection both sides keep, the one dialled by the smaller key.
type punchedPeer struct {
	conn      *quicgo.Conn
	peerHex   string
	inbound   bool
	preferred bool
}

func (p *punchedPeer) alive() bool { return p != nil && p.conn != nil && p.conn.Context().Err() == nil }

func (p *punchedPeer) close() { _ = p.conn.CloseWithError(0, "") }

// punchedPeer returns the live link to peerHex, or nil.
func (c *ClientRelay) punchedPeer(peerHex string) *punchedPeer {
	k := strings.ToLower(peerHex)
	c.p2p.mu.Lock()
	defer c.p2p.mu.Unlock()
	if !c.p2p.allow[k] || c.p2p.hold[k] { // a link to a removed or held peer is not used (review 2)
		return nil
	}
	if p := c.p2p.peers[k]; p.alive() {
		return p
	}
	return nil
}

// punchTransport returns the punched socket's QUIC transport, opening the socket on first use.
func (c *ClientRelay) punchTransport() (*probeConn, *quicgo.Transport, error) {
	pc, err := c.probeSocket()
	if err != nil {
		return nil, nil, err
	}
	c.p2p.mu.Lock()
	defer c.p2p.mu.Unlock()
	return pc, c.p2p.tr, nil
}

// acceptPunched attaches every connection the listener accepts, until the listener closes.
func (c *ClientRelay) acceptPunched(lis *quicgo.Listener) {
	for {
		conn, err := lis.Accept(context.Background())
		if err != nil {
			return
		}
		go c.attachPunchedPeer(conn, true)
	}
}

// attachRaceHook is a test seam: it runs inside an attach, between the checks and the insert.
var attachRaceHook func()

// attachPunchedPeer registers a live connection and watches it until it ends. Fail closed: no key, not allowlisted, held,
// or not preferred over the one we keep, and the connection is closed. The allowlist, hold and insert are one locked step,
// so a removal cannot land between the check and the store (review 2).
func (c *ClientRelay) attachPunchedPeer(conn *quicgo.Conn, inbound bool) {
	pub := conn.ConnectionState().TLS.PeerRawPublicKey
	if len(pub) != 32 {
		log.Printf("%s link refused: no peer key", tag("p2p"))
		_ = conn.CloseWithError(1, "no peer key")
		return
	}
	peerHex := strings.ToLower(hex.EncodeToString(pub))
	// The smaller key's dial is the one both sides keep; a same-side newer dial wins over its older one.
	preferOutbound := publicKeyToHex(c.publicKey) < peerHex
	peer := &punchedPeer{conn: conn, peerHex: peerHex, inbound: inbound, preferred: (!inbound) == preferOutbound}
	c.p2p.mu.Lock()
	if !c.p2p.allow[peerHex] || c.p2p.hold[peerHex] {
		allowed, held := c.p2p.allow[peerHex], c.p2p.hold[peerHex]
		c.p2p.mu.Unlock()
		log.Printf("%s link refused %s: allowed=%v held=%v inbound=%v", tag("p2p"), peerHex, allowed, held, inbound)
		_ = conn.CloseWithError(1, "not allowed")
		return
	}
	if attachRaceHook != nil { // tests: a removal that races this attach
		attachRaceHook()
	}
	existing := c.p2p.peers[peerHex]
	if existing.alive() && existing.preferred && !peer.preferred {
		c.p2p.mu.Unlock()
		log.Printf("%s link dropped %s: already linked (preferred kept)", tag("p2p"), peerHex)
		_ = conn.CloseWithError(0, "already linked")
		return
	}
	if c.p2p.peers == nil {
		c.p2p.peers = map[string]*punchedPeer{}
	}
	c.p2p.peers[peerHex] = peer
	c.p2p.mu.Unlock()
	if existing.alive() {
		existing.close()
	}
	dir := "dialled"
	if inbound {
		dir = "accepted"
	}
	fmt.Printf("%s direct link %s %s\n", tag("p2p"), dir, peerHex)
	log.Printf("%s direct link %s %s remote %s", tag("p2p"), dir, peerHex, conn.RemoteAddr())
	go func() {
		c.serveAcceptedStreams(peerHex, conn) // returns when the link ends
		log.Printf("%s direct link ended %s: %v", tag("p2p"), peerHex, context.Cause(conn.Context()))
		c.p2p.mu.Lock()
		if c.p2p.peers[peerHex] == peer {
			delete(c.p2p.peers, peerHex)
		}
		c.p2p.mu.Unlock()
	}()
}

// closePunched tears the punched socket down: its listener, transport, and every link on it.
func (c *ClientRelay) closePunched() {
	c.p2p.mu.Lock()
	c.p2p.closed = true
	peers, attempts := c.p2p.peers, c.p2p.attempts
	lis, tr, pc := c.p2p.lis, c.p2p.tr, c.p2p.conn
	c.p2p.peers, c.p2p.attempts, c.p2p.lis, c.p2p.tr, c.p2p.conn = nil, nil, nil, nil, nil
	c.p2p.mu.Unlock()
	for _, a := range attempts { // running punches stop with the socket
		a.cancel()
	}
	for _, p := range peers {
		p.close()
	}
	if lis != nil {
		_ = lis.Close()
	}
	if tr != nil {
		_ = tr.Close()
	}
	if pc != nil {
		_ = pc.Close()
	}
}

// disconnectPunched is a manual disconnect: the link closes and the peer is held off until the next connect (app
// p2p_disconnect.go). Used by /p2p on a linked peer.
func (c *ClientRelay) disconnectPunched(peerHex string) {
	peerHex = strings.ToLower(peerHex)
	c.p2p.mu.Lock()
	p := c.p2p.peers[peerHex]
	delete(c.p2p.peers, peerHex)
	if c.p2p.hold == nil {
		c.p2p.hold = map[string]bool{}
	}
	c.p2p.hold[peerHex] = true
	c.p2p.mu.Unlock()
	if p != nil {
		p.close()
	}
}
