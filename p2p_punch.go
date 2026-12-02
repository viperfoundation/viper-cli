package main

// The punched socket (app: macos/mobile/p2p_punched_quic.go:197-255, 540-600). One socket carries the HP01 punch
// probes and the QUIC link: a pump goroutine owns every read, answers and learns probes, and queues the rest
// for quic-go's ReadFrom.

import (
	"crypto/ed25519"
	"errors"
	"net"
	"strconv"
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
	id        [8]byte
	learned   sync.Map // [8]byte -> learnedEndpoint: the source of the peer's last probe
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
		p.learned.Store(sender, learnedEndpoint{addr: cloneUDPAddr(ua), at: time.Now()})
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
	if v, ok := p.learned.Load(id); ok {
		if e := v.(learnedEndpoint); !e.at.Before(since) {
			return e.addr
		}
	}
	return nil
}

// observeReflexive asks the relay's responder (port+1) what source this socket shows; "" when silent.
func (p *probeConn) observeReflexive(relayAddr string, attempts int, per time.Duration) string {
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
