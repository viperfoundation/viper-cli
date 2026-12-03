package main

// The punched socket (app: macos/mobile/p2p_punched_quic.go:197-255, 540-600). One socket carries the HP01 punch
// probes and the QUIC link: a pump goroutine owns every read, answers and learns probes, and queues the rest
// for quic-go's ReadFrom.

import (
	"context"
	"crypto/ed25519"
	"errors"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	hp01TypeReq  = byte(1)
	hp01TypeAck  = byte(2)
	probeInQueue = 256
)

type learnedEndpoint struct {
	addr *net.UDPAddr
	at   time.Time
}

type pktIn struct {
	b    []byte
	addr net.Addr
}

// probeConn is the punched socket: HP01 probes are consumed here, everything else goes to quic-go.
// shortcut: no IPv6 learned map, no dead-socket reopen, no birthday hook; upgrade when IPv6 or iOS suspend matter here.
type probeConn struct {
	net.PacketConn
	reflexMu  sync.Mutex // one observeReflexive at a time: the answer channel is shared
	id        [8]byte
	learnedMu sync.Mutex
	learned   map[[8]byte]learnedEndpoint // the source of the peer's last probe, at most learnedCap ids
	learnedQ  [][8]byte                   // first-learned order: the oldest id goes first
	reflexObs chan string
	reflexSrc atomic.Pointer[net.UDPAddr]
	in        chan pktIn
	done      chan struct{}
	closeOnce sync.Once
}

// newProbeConn wraps pc and starts its read pump. The probe id is the first 8 bytes of pub.
func newProbeConn(pc net.PacketConn, pub ed25519.PublicKey) *probeConn {
	p := &probeConn{PacketConn: pc, reflexObs: make(chan string, 4), in: make(chan pktIn, probeInQueue), done: make(chan struct{})}
	copy(p.id[:], pub[:8])
	go p.pump()
	return p
}

func (p *probeConn) pump() {
	buf := make([]byte, 2048)
	for {
		n, addr, err := p.PacketConn.ReadFrom(buf)
		if err != nil {
			p.Close()
			return
		}
		if n >= 5 && string(buf[0:4]) == hp01Magic {
			p.handleProbe(buf[:n], addr)
			continue
		}
		select {
		case p.in <- pktIn{b: append([]byte(nil), buf[:n]...), addr: addr}:
		default: // a full queue is a lost datagram, as on any UDP socket
		}
	}
}

// ReadFrom returns the next non-probe datagram (quic-go's read path).
func (p *probeConn) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case pk := <-p.in:
		return copy(b, pk.b), pk.addr, nil
	case <-p.done:
		return 0, nil, net.ErrClosed
	}
}

func (p *probeConn) Close() error {
	p.closeOnce.Do(func() { close(p.done) })
	return p.PacketConn.Close()
}

// WriteTo turns a send that fails while the route is briefly gone into a lost datagram (app :233-255).
func (p *probeConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	n, err := p.PacketConn.WriteTo(b, addr)
	if err != nil && transientSendError(err) {
		return len(b), nil
	}
	return n, err
}

// transientSendError: the errors a send returns while a route or radio is briefly away (app :233-255).
func transientSendError(err error) bool {
	for _, e := range []syscall.Errno{syscall.EHOSTUNREACH, syscall.ENETUNREACH, syscall.ENETDOWN, syscall.EHOSTDOWN, syscall.ENOBUFS, syscall.EPERM} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

func (p *probeConn) handleProbe(buf []byte, addr net.Addr) {
	ua, _ := addr.(*net.UDPAddr)
	switch buf[4] {
	case hp01TypeReq, hp01TypeAck:
		if len(buf) != hp01Len || ua == nil {
			return
		}
		var sender [8]byte
		copy(sender[:], buf[5:13])
		p.learn(sender, learnedEndpoint{addr: cloneUDPAddr(ua), at: time.Now()})
		if buf[4] == hp01TypeReq {
			p.sendProbe(ua, hp01TypeAck) // always answer, so the peer finds us too
		}
	case hp01ReflexResp:
		// Only from the exact address we asked, and only a routable one (app :600-625).
		exp := p.reflexSrc.Load()
		if exp == nil || ua == nil || !exp.IP.Equal(ua.IP) || exp.Port != ua.Port || len(buf) < 6 {
			return
		}
		n := int(buf[5])
		if n == 0 || n > hp01ReflexAddrMax || len(buf) < 6+n {
			return
		}
		s := string(buf[6 : 6+n])
		if !isRoutableHostPort(s) {
			return
		}
		select {
		case p.reflexObs <- s:
		default:
		}
	}
}

func (p *probeConn) sendProbe(dst *net.UDPAddr, typ byte) {
	pkt := make([]byte, hp01Len)
	copy(pkt[0:4], hp01Magic)
	pkt[4] = typ
	copy(pkt[5:], p.id[:])
	_, _ = p.PacketConn.WriteTo(pkt, dst)
}

// learnedAddr is the source of the peer's last probe, if it was heard at or after since.
func (p *probeConn) learnedAddr(id [8]byte, since time.Time) *net.UDPAddr {
	p.learnedMu.Lock()
	defer p.learnedMu.Unlock()
	if e, ok := p.learned[id]; ok && !e.at.Before(since) {
		return e.addr
	}
	return nil
}

// learnedCap bounds the learned map: a spoofed REQ costs one slot, and the oldest id is dropped (review, small).
const learnedCap = 256

func (p *probeConn) learn(id [8]byte, e learnedEndpoint) {
	p.learnedMu.Lock()
	defer p.learnedMu.Unlock()
	if p.learned == nil {
		p.learned = map[[8]byte]learnedEndpoint{}
	}
	if _, ok := p.learned[id]; !ok {
		p.learnedQ = append(p.learnedQ, id)
		if len(p.learnedQ) > learnedCap {
			delete(p.learned, p.learnedQ[0])
			p.learnedQ = p.learnedQ[1:]
		}
	}
	p.learned[id] = e
}

// observeReflexive asks the relay's responder (port+1) what source this socket shows; "" when silent.
func (p *probeConn) observeReflexive(relayAddr string, attempts int, per time.Duration) string {
	p.reflexMu.Lock()
	defer p.reflexMu.Unlock()
	host, ps, err := net.SplitHostPort(relayAddr)
	if err != nil {
		return ""
	}
	port, err := strconv.Atoi(ps)
	if err != nil {
		return ""
	}
	dst, err := net.ResolveUDPAddr("udp", net.JoinHostPort(host, strconv.Itoa(port+1)))
	if err != nil {
		return ""
	}
	for len(p.reflexObs) > 0 {
		<-p.reflexObs
	}
	req := make([]byte, hp01Len)
	copy(req[0:4], hp01Magic)
	req[4] = hp01ReflexReq
	copy(req[5:], p.id[:])
	p.reflexSrc.Store(dst)
	defer p.reflexSrc.Store(nil)
	for i := 0; i < attempts; i++ {
		_, _ = p.PacketConn.WriteTo(req, dst)
		select {
		case ep := <-p.reflexObs:
			return ep
		case <-time.After(per):
		}
	}
	return ""
}

func cloneUDPAddr(ua *net.UDPAddr) *net.UDPAddr {
	return &net.UDPAddr{IP: append(net.IP(nil), ua.IP...), Port: ua.Port, Zone: ua.Zone}
}

// Timings (app: p2p_punched_quic.go:110-130). Vars, not consts, so tests can shorten the budget (step 9).
var (
	punchProbeInterval = 250 * time.Millisecond
	punchProbeRounds   = 24
	punchAcceptGrace   = 12 * time.Second
	p2pReflexRefresh   = 20 * time.Second // keeps the NAT mapping of the punched socket (app p2p_punched_quic.go)
)

// punchDerivedSpread: ports either side of the derived one to punch (app :115).
const punchDerivedSpread = 2

// keepReflexive refreshes the socket's reflexive address on a timer: the probe keeps the NAT mapping open (app :540-560).
func (c *ClientRelay) keepReflexive(pc *probeConn, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-pc.done:
			return
		case <-t.C:
			c.mu.RLock()
			addr := c.serverAddr
			c.mu.RUnlock()
			if addr == "" {
				continue
			}
			if r := pc.observeReflexive(addr, 1, 1500*time.Millisecond); r != "" {
				c.p2p.setReflex(r)
			}
		}
	}
}

// punchTiming is the timing an attempt runs on, copied when it starts: a test may change the vars meanwhile.
type punchTiming struct {
	interval time.Duration
	rounds   int
	grace    time.Duration
	dial     time.Duration
}

func currentPunchTiming() punchTiming {
	return punchTiming{punchProbeInterval, punchProbeRounds, punchAcceptGrace, punchedDialWindow}
}

// pqAttempt is the one running attempt per peer; a newer one takes the union of endpoints (app :912-944).
type pqAttempt struct {
	cancel context.CancelFunc
	cands  []string
	exact  map[string]bool
	tm     punchTiming
}

func (a *pqAttempt) lacks(exact []string) bool {
	for _, e := range exact {
		if !a.exact[e] {
			return true
		}
	}
	return false
}

// punchExact returns the pq= addresses of a candidate list (the exact endpoints the peer advertised).
func punchExact(cands []string) []string {
	var out []string
	for _, c := range cands {
		if addr, ok := strings.CutPrefix(c, p2pCandidatePrefix); ok && addr != "" {
			out = append(out, addr)
		}
	}
	return out
}

// punchDerived: the ports a peer is probably punched on, from its ADNL endpoint (app :796-819).
// shortcut: IPv4 only, no v6 spread; the app derives from the ADNL punch port + 4, which this client does not bind.
func punchDerived(cands []string) []string {
	var out []string
	for _, c := range cands {
		if c == "" || strings.Contains(c, "=") {
			continue
		}
		ua, err := net.ResolveUDPAddr("udp4", c)
		if err != nil || ua.Port == 0 {
			continue
		}
		for d := -punchDerivedSpread; d <= punchDerivedSpread; d++ {
			if p := ua.Port + 4 + d; p > 0 && p <= 65535 {
				out = append(out, net.JoinHostPort(ua.IP.String(), strconv.Itoa(p)))
			}
		}
	}
	return out
}

// connectPunched punches the socket toward peerHex and dials it, or waits to be dialled. Returns at once.
// The smaller key dials (app :902).
func (c *ClientRelay) connectPunched(peerHex string, cands []string) {
	peerHex = strings.ToLower(peerHex)
	peerPub, err := hexToPublicKey(peerHex)
	if err != nil {
		return
	}
	pc, err := c.probeSocket()
	if err != nil {
		return
	}
	exact := punchExact(cands)
	c.p2p.mu.Lock()
	prev := c.p2p.attempts[peerHex]
	if prev != nil {
		if !prev.lacks(exact) {
			c.p2p.mu.Unlock()
			return // nothing new for the attempt already running
		}
		cands = append(append([]string{}, cands...), prev.cands...)
		prev.cancel()
	}
	tm := currentPunchTiming()
	ctx, cancel := context.WithTimeout(context.Background(), tm.interval*time.Duration(tm.rounds)+tm.grace+tm.dial)
	att := &pqAttempt{cancel: cancel, cands: cands, exact: map[string]bool{}, tm: tm}
	for _, e := range punchExact(cands) {
		att.exact[e] = true
	}
	if c.p2p.attempts == nil {
		c.p2p.attempts = map[string]*pqAttempt{}
	}
	c.p2p.attempts[peerHex] = att
	c.p2p.mu.Unlock()
	go c.runPunch(ctx, pc, peerPub, peerHex, publicKeyToHex(c.publicKey) < peerHex, att)
}

func (c *ClientRelay) runPunch(ctx context.Context, pc *probeConn, peerPub ed25519.PublicKey, peerHex string, dials bool, att *pqAttempt) {
	defer func() {
		c.p2p.mu.Lock()
		if c.p2p.attempts[peerHex] == att {
			delete(c.p2p.attempts, peerHex)
		}
		c.p2p.mu.Unlock()
		att.cancel()
	}()
	_, tr, err := c.punchTransport()
	if err != nil {
		return
	}
	var targets []*net.UDPAddr
	for _, a := range append(punchExact(att.cands), punchDerived(att.cands)...) {
		if ua, err := net.ResolveUDPAddr("udp4", a); err == nil {
			targets = append(targets, ua)
		}
	}
	if len(targets) == 0 {
		log.Printf("%s punch %s: no usable targets in %v", tag("p2p"), peerHex, att.cands)
		return
	}
	log.Printf("%s punch %s: dials=%v targets %v", tag("p2p"), peerHex, dials, targets)
	var peerID [8]byte
	copy(peerID[:], peerPub[:8])
	spray := func() {
		for _, ua := range targets {
			pc.sendProbe(ua, hp01TypeReq)
		}
	}
	// Spray until the peer's own probe shows its source: that address is the one proven to reach us.
	var confirmed *net.UDPAddr
	start := time.Now()
	for i := 0; i < att.tm.rounds && c.punchedPeer(peerHex) == nil; i++ {
		spray()
		if confirmed = pc.learnedAddr(peerID, start); confirmed != nil {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(att.tm.interval):
		}
	}
	if !dials {
		// The smaller key dials; keep the mapping warm and wait for it, then dial anyway.
		until := time.Now().Add(att.tm.grace)
		for time.Now().Before(until) && c.punchedPeer(peerHex) == nil {
			spray()
			if l := pc.learnedAddr(peerID, start); l != nil {
				confirmed = l
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(att.tm.interval):
			}
		}
		if c.punchedPeer(peerHex) != nil {
			return
		}
	}
	order := targets
	if confirmed != nil {
		order = []*net.UDPAddr{confirmed}
	}
	for _, ua := range order {
		if c.punchedPeer(peerHex) != nil {
			return
		}
		stop := make(chan struct{})
		go func(dst *net.UDPAddr) { // keep punching during the handshake
			t := time.NewTicker(att.tm.interval)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					pc.sendProbe(dst, hp01TypeReq)
				}
			}
		}(ua)
		dctx, dcancel := context.WithTimeout(ctx, att.tm.dial)
		conn, err := tr.Dial(dctx, ua, punchedQUICClientTLS(c.privateKey, peerPub), punchedQUICConfigFor(att.tm.dial))
		dcancel()
		close(stop)
		log.Printf("%s punch %s: dial %s (learned %v) -> err %v", tag("p2p"), peerHex, ua, confirmed != nil, err)
		if err == nil {
			c.attachPunchedPeer(conn, false)
			return
		}
		if ctx.Err() != nil {
			return
		}
	}
}
