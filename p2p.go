package main

// P2P phase 1 (signalling): /p2p <key>, answering offers and restart requests. No punching, no QUIC yet.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	quicgo "github.com/xssnick/quic-go-ton"
	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/tl"
)

func init() {
	tagColors["p2p"] = "96"
	register(cmdSpec{"/p2p", "/p2p <public_key>", "ask the relay for a direct link to this person (signalling only for now)", runP2P})
}

// p2pState is per client: the session allowlist (fail-closed: empty denies everyone) and the probe socket.
type p2pState struct {
	mu    sync.Mutex
	allow map[string]bool
	asked map[string]bool // we sent this peer a request that was answered with success
	offer map[string]bool // this peer's offer was accepted
	conn  *probeConn      // the punched socket (p2p_punch.go), opened by the first /p2p
	tr    *quicgo.Transport
	lis   *quicgo.Listener
	peers map[string]*punchedPeer // live punched links by peer key (p2p_link.go)
	// attempts: the one running punch per peer (p2p_punch.go)
	attempts map[string]*pqAttempt
	closed   bool // Disconnect ended the session: no socket is reopened (review, small)
	hold     map[string]bool // manually disconnected peers: their links are refused until the next connect
	direct   map[string]bool // stored message ids delivered over a link (p2p_send.go)
	reflex   string          // our last reflexive endpoint (candidates for the reverse rendezvous)
	lastRev  map[string]time.Time
}

func (p *p2pState) setReflex(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reflex = s
}

func (p *p2pState) reflexiveAddr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reflex
}

// reverseDue reports whether a reverse rendezvous to peer may run now, and books it if so (p2p_signal.go).
func (p *p2pState) reverseDue(peer string, now time.Time, cooldown time.Duration) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if last, ok := p.lastRev[peer]; ok && now.Sub(last) < cooldown {
		return false
	}
	if p.lastRev == nil {
		p.lastRev = map[string]time.Time{}
	}
	p.lastRev[peer] = now
	return true
}

func (p *p2pState) markDirect(storeID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.direct == nil {
		p.direct = map[string]bool{}
	}
	p.direct[storeID] = true
}

func (p *p2pState) isDirect(storeID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.direct[storeID]
}

func normP2PKey(k string) (string, bool) {
	k = strings.ToLower(strings.TrimSpace(k))
	b, err := hex.DecodeString(k)
	return k, err == nil && len(b) == 32
}

// allowCSV adds the well-formed keys of a comma list (-p2p-allow) and returns those it ignored.
func (p *p2pState) allowCSV(csv string) (bad []string) {
	for _, k := range strings.Split(csv, ",") {
		if strings.TrimSpace(k) == "" {
			continue
		}
		if !p.add(k) {
			bad = append(bad, k)
		}
	}
	return bad
}

func (p *p2pState) add(k string) bool {
	k, ok := normP2PKey(k)
	if !ok {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.allow == nil {
		p.allow = map[string]bool{}
	}
	p.allow[k] = true
	return true
}

// mark records a request we sent (offer=false) or an offer we accepted (offer=true).
func (p *p2pState) mark(k string, offer bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	m := &p.asked
	if offer {
		m = &p.offer
	}
	if *m == nil {
		*m = map[string]bool{}
	}
	(*m)[strings.ToLower(k)] = true
}

// forget removes k from the allowlist (its offers are declined again) and drops the session state.
func (p *p2pState) forget(k string) {
	k = strings.ToLower(strings.TrimSpace(k))
	p.mu.Lock()
	delete(p.allow, k)
	delete(p.asked, k)
	delete(p.offer, k)
	link := p.peers[k]
	delete(p.peers, k)
	p.mu.Unlock()
	if link != nil { // allowlist removal closes the link (fail closed)
		link.close()
	}
}

// held reports whether k was disconnected by hand and not yet reconnected.
func (p *p2pState) held(k string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hold[strings.ToLower(k)]
}

// unhold lifts a manual disconnect: the next connect is the person's own.
func (p *p2pState) unhold(k string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.hold, k)
}

// status: "direct", "offer accepted", "requested" or "" (not connected; still allowed).
func (p *p2pState) status(k string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case !p.allow[k]:
		return ""
	case p.peers[k].alive(): // a live punched link (the chat subtitle, tui.go chatView)
		return "direct"
	case p.offer[k]:
		return "offer accepted"
	case p.asked[k]:
		return "requested"
	}
	return ""
}

func (p *p2pState) allowed(k string) bool {
	k = strings.ToLower(strings.TrimSpace(k))
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.allow[k]
}

// p2pLocalIPs: this host's non-loopback, non-link-local IPv4 addresses (the app's LAN candidates).
func p2pLocalIPs() []string {
	addrs, _ := net.InterfaceAddrs()
	var out []string
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if ip := n.IP.To4(); ip != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
				out = append(out, ip.String())
			}
		}
	}
	sort.Strings(out)
	return out
}

// p2pCandidates is the list we send: pq=<reflexive>, then pq=<lan:port> per LAN address. Empty reflexive = omitted.
// Only pq= entries: a plain entry names the app's ADNL socket, and ours is the punched one (app p2p_punched_quic.go:880-884).
func p2pCandidates(reflexive string, lanIPs []string, port int) []string {
	var out []string
	if reflexive != "" {
		out = append(out, p2pCandidatePrefix+reflexive)
	}
	for _, ip := range lanIPs {
		out = append(out, p2pCandidatePrefix+net.JoinHostPort(ip, strconv.Itoa(port)))
	}
	return out
}

func joinCandidates(c []string) string { return strings.Join(c, ",") }

func splitCandidates(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// probeSocket returns the session's probe socket, opening it on first use.
func (c *ClientRelay) probeSocket() (*probeConn, error) {
	c.p2p.mu.Lock()
	defer c.p2p.mu.Unlock()
	if c.p2p.closed {
		return nil, errors.New("P2P is closed: the client disconnected")
	}
	if c.p2p.conn == nil {
		pc, err := net.ListenPacket("udp4", "0.0.0.0:0")
		if err != nil {
			return nil, err
		}
		probe := newProbeConn(pc, c.publicKey)
		tr := &quicgo.Transport{Conn: probe}
		lis, err := tr.Listen(punchedQUICServerTLS(c.privateKey), punchedQUICConfig())
		if err != nil {
			probe.Close()
			return nil, err
		}
		c.p2p.conn, c.p2p.tr, c.p2p.lis = probe, tr, lis
		go c.acceptPunched(lis)
		go c.keepReflexive(probe, p2pReflexRefresh)
	}
	return c.p2p.conn, nil
}

// p2pConnect runs the signalling for one peer: allow it, learn our reflexive endpoint, send the request.
func (c *ClientRelay) p2pConnect(key string) (*P2PConnectAnswer, error) {
	key, ok := normP2PKey(key)
	if !ok {
		return nil, fmt.Errorf("not a public key: %q (want 64 hex chars)", key)
	}
	if key == publicKeyToHex(c.publicKey) {
		return nil, fmt.Errorf("that is your own key")
	}
	c.p2p.add(key)
	pc, err := c.probeSocket()
	if err != nil {
		return nil, fmt.Errorf("probe socket: %v", err)
	}
	reflexive := pc.observeReflexive(c.serverAddr, 3, 1500*time.Millisecond)
	if reflexive == "" {
		fmt.Printf("%s reflexive endpoint: no answer from the relay; sending local candidates only\n", tag("warn"))
	}
	c.p2p.setReflex(reflexive)
	port := pc.LocalAddr().(*net.UDPAddr).Port
	qid := make([]byte, 32)
	rand.Read(qid)
	req := P2PConnectRequest{
		FromPubKey:   publicKeyToHex(c.publicKey),
		TargetPubKey: key,
		Candidates:   joinCandidates(p2pCandidates(reflexive, p2pLocalIPs(), port)),
		QueryID:      qid,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var ans P2PConnectAnswer
	if err := c.rldp.DoQuery(ctx, 8192, req, &ans); err != nil {
		return nil, fmt.Errorf("rendezvous query failed: %v", err)
	}
	log.Printf("%s connect %s reflexive %q candidates %s -> success %v endpoint %s msg %q", tag("p2p"), key, reflexive, req.Candidates, ans.Success, ans.Endpoint, ans.Message)
	if ans.Success {
		c.p2p.mark(key, false)
	}
	return &ans, nil
}

func runP2P(s *session, line string) {
	f := strings.Fields(line)
	if len(f) != 2 {
		fmt.Fprintln(s.w(), tag("warn")+" Usage: /p2p <public_key>")
		return
	}
	key, _ := normP2PKey(f[1])
	if s.c.punchedPeer(key) != nil { // on a linked peer, /p2p is a disconnect (and holds the peer off)
		s.c.disconnectPunched(key)
		fmt.Fprintf(s.w(), "%s %s disconnected; /p2p again connects\n", tag("p2p"), key)
		return
	}
	s.c.p2p.unhold(key)
	ans, err := s.c.p2pConnect(f[1])
	if err != nil {
		fmt.Fprintf(s.w(), "%s %v\n", tag("warn"), err)
		return
	}
	if !ans.Success {
		fmt.Fprintf(s.w(), "%s %s refused: %s\n", tag("p2p"), key, ans.Message)
		return
	}
	fmt.Fprintf(s.w(), "%s %s endpoint %s\n", tag("p2p"), key, ans.Endpoint)
	if ans.Endpoint != "" {
		s.c.connectPunched(key, []string{ans.Endpoint}) // the peer's own candidates arrive by its reverse rendezvous
	}
}

// handleP2P answers the relay-delivered offers and restart requests (fail-closed).
func (c *ClientRelay) handleP2P(transferID []byte, query *rldp.Query) error {
	var ans tl.Serializable
	switch d := query.Data.(type) {
	case P2PConnectOffer:
		from := strings.ToLower(d.FromPubKey)
		ok := c.p2p.allowed(from) && !c.p2p.held(from) // a held peer is declined before any packet (review 1)
		log.Printf("%s offer from %s endpoint %s candidates %s -> ack %v", tag("p2p"), from, d.Endpoint, d.Candidates, ok)
		if ok {
			c.p2p.mark(from, true)
			c.Output(fmt.Sprintf("\n%s offer from %s (endpoint %s, candidates %s)\n", tag("p2p"), from, d.Endpoint, d.Candidates))
			// a live link is kept, never replaced by an offer (only a dead one is punched again)
			if c.punchedPeer(from) == nil {
				c.connectPunched(from, append([]string{d.Endpoint}, splitCandidates(d.Candidates)...))
				go c.reverseRendezvous(from)
			}
		} else {
			c.Output(fmt.Sprintf("\n%s declined offer from %s: not on the allowlist (/p2p <key> or -p2p-allow)\n", tag("p2p"), from))
		}
		ans = P2PConnectOfferAck{Success: ok, QueryID: d.QueryID}
	case P2PRestartRequest:
		log.Printf("%s restart request from %s reason %q -> declined", tag("p2p"), d.RequesterPubKey, d.Reason)
		msg := "restart declined: not evidence of a dead transport" // declined since app build 276
		if !strings.EqualFold(d.TargetPubKey, publicKeyToHex(c.publicKey)) {
			msg = "restart target mismatch"
		}
		ans = P2PRestartAck{Success: false, Message: msg, QueryID: d.QueryID}
	}
	return c.rldp.SendAnswer(context.Background(), query.MaxAnswerSize, query.Timeout, query.ID, transferID, ans)
}
