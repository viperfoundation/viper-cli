package main

// The relay over QUIC, as the app does it (macos/mobile relaylink.go, relaypath.go): the relay listens for TON QUIC
// (ALPN "ton", raw Ed25519 keys both ways) on its ADNL port + 2 (relayServer relayQUICPortDelta). A query is one
// stream with the boxed TL object; the relay pushes its own queries (chat messages, presence) on streams to us. We use
// tonutils-go's adnl/quic gateway as a module, as the app did before it dialled itself.
// shortcut: the app's own dial (patient handshake, token store, X25519-only) is for radios on one bar; here tonutils'
// defaults and one dial budget (quicDialTimeout) do. Port relaylink.go's relayQUICDialConfig if a slow link needs it.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/xssnick/tonutils-go/adnl/quic"
	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/tl"
)

// relayPeer is the part of the live link the client calls outside queries: adnl.Peer's, and quicLink's.
type relayPeer interface {
	Ping(ctx context.Context) (time.Duration, error)
	Reinit()
	Close()
	SetDisconnectHandler(handler func(addr string, key ed25519.PublicKey))
}

const (
	transportAuto = "auto"
	transportQUIC = "quic"
	transportRLDP = "rldp"
)

// relayTransportMode is -transport.
var relayTransportMode = transportAuto

// quicDialTimeout bounds one QUIC dial; a var for tests.
var quicDialTimeout = 8 * time.Second

// quicSkipAfterFail: in auto mode a failed QUIC dial sends the next dials straight to RLDP for this long, so a relay
// without QUIC does not cost the dial budget on every reconnect try. A var for tests.
var quicSkipAfterFail = 2 * time.Minute

func parseTransportMode(s string) (string, error) {
	switch s {
	case "", transportAuto:
		return transportAuto, nil
	case transportQUIC, transportRLDP:
		return s, nil
	}
	return "", fmt.Errorf("-transport %q: want quic, rldp or auto", s)
}

// relayQUICAddr is the relay's QUIC address for its ADNL address: port + 2.
func relayQUICAddr(adnlAddr string) (string, error) {
	host, ps, err := net.SplitHostPort(adnlAddr)
	if err != nil {
		return "", err
	}
	p, err := strconv.Atoi(ps)
	if err != nil || p <= 0 || p+2 > 65535 {
		return "", fmt.Errorf("bad relay port in %q", adnlAddr)
	}
	return net.JoinHostPort(host, strconv.Itoa(p+2)), nil
}

// quicLink is one QUIC connection to the relay: the client's relayTransport and relayPeer.
type quicLink struct {
	gw      *quic.Gateway
	peer    *quic.Peer
	key     ed25519.PublicKey // ours, for /ping
	answers sync.Map          // transfer id -> the answer handleQuery gave through SendAnswer
	once    sync.Once
}

func (l *quicLink) DoQuery(ctx context.Context, maxAnswerSize uint64, query, result tl.Serializable) error {
	payload, err := tl.Serialize(query, true)
	if err != nil {
		return err
	}
	ans, err := l.peer.Query(ctx, payload, int64(maxAnswerSize))
	if err != nil {
		return err
	}
	rest, err := tl.ParseNoCopy(result, ans, true)
	if err == nil && len(rest) != 0 {
		err = fmt.Errorf("unexpected %d trailing bytes in the relay's QUIC answer", len(rest))
	}
	return err
}

// SendAnswer parks the answer; the query handler returns it on the stream once handleQuery is done.
func (l *quicLink) SendAnswer(_ context.Context, _ uint64, _ uint32, _, toTransferID []byte, answer tl.Serializable) error {
	l.answers.Store(string(toTransferID), answer)
	return nil
}

func (l *quicLink) SetOnQuery(h func(transferID []byte, q *rldp.Query) error) {
	l.peer.SetQueryHandler(func(_ context.Context, payload []byte) ([]byte, error) {
		var obj tl.Serializable
		if _, err := tl.Parse(&obj, payload, true); err != nil {
			return nil, err
		}
		tid, qid := make([]byte, 32), make([]byte, 32)
		rand.Read(tid)
		rand.Read(qid)
		q := &rldp.Query{ID: qid, MaxAnswerSize: 1 << 20, Timeout: uint32(time.Now().Add(10 * time.Second).Unix()), Data: obj}
		if err := h(tid, q); err != nil {
			l.answers.Delete(string(tid))
			return nil, err
		}
		ans, ok := l.answers.LoadAndDelete(string(tid))
		if !ok {
			return nil, errors.New("no answer to the relay's query")
		}
		return tl.Serialize(ans.(tl.Serializable), true)
	})
}

// Ping is the app's /ping over QUIC; the relay answers "pong".
func (l *quicLink) Ping(ctx context.Context) (time.Duration, error) {
	start := time.Now()
	id := make([]byte, 32)
	rand.Read(id)
	var r ChatResponse
	err := l.DoQuery(ctx, 1024, ChatMessage{From: publicKeyToHex(l.key), To: "server", Content: "/ping", Timestamp: time.Now().Unix(), MessageID: id}, &r)
	if err == nil && !r.Success {
		err = errors.New("relay refused /ping: " + r.Message)
	}
	return time.Since(start), err
}

// Reinit: a UDP socket to repair is an ADNL notion; a QUIC link that fails pings is rebuilt by the reconnect loop.
func (l *quicLink) Reinit() {}

func (l *quicLink) SetDisconnectHandler(h func(string, ed25519.PublicKey)) {
	if h == nil {
		l.peer.SetDisconnectHandler(nil)
		return
	}
	l.peer.SetDisconnectHandler(func(*quic.Peer) { h("", nil) })
}

func (l *quicLink) Close() {
	l.once.Do(func() {
		l.peer.Close()
		l.gw.Close()
	})
}

// dialQUIC opens the QUIC link to the relay whose ADNL address is addr.
func (c *ClientRelay) dialQUIC(addr string) (relayPeer, relayTransport, error) {
	qa, err := relayQUICAddr(addr)
	if err != nil {
		return nil, nil, err
	}
	gw, err := quic.NewGateway(c.privateKey)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), quicDialTimeout)
	defer cancel()
	p, err := gw.DialDefault(ctx, c.serverPubKey, qa)
	if err != nil {
		gw.Close()
		return nil, nil, err
	}
	l := &quicLink{gw: gw, peer: p, key: c.publicKey}
	return l, l, nil
}

// dialAuto is the real dial: -transport quic or rldp, or auto = QUIC first, RLDP only when the QUIC dial fails.
func (c *ClientRelay) dialAuto(addr string) (relayPeer, relayTransport, error) {
	mode := c.transportMode
	if mode == "" {
		mode = transportAuto
	}
	rldpDial := c.dialRLDP
	if rldpDial == nil {
		rldpDial = c.dialRelay
	}
	quicDial := c.dialQUICFn
	if quicDial == nil {
		quicDial = c.dialQUIC
	}
	if mode != transportRLDP {
		c.mu.RLock()
		skip := mode == transportAuto && time.Now().Before(c.quicSkipUntil)
		c.mu.RUnlock()
		if !skip {
			p, t, err := quicDial(addr)
			if err == nil {
				log.Printf("%s relay link: quic", tag("net"))
				return p, t, nil
			}
			if mode == transportQUIC {
				return nil, nil, fmt.Errorf("QUIC to the relay: %w", err)
			}
			log.Printf("%s QUIC to the relay failed (%v); trying RLDP", tag("warn"), err)
			c.mu.Lock()
			c.quicSkipUntil = time.Now().Add(quicSkipAfterFail)
			c.mu.Unlock()
		}
	}
	p, t, err := rldpDial(addr)
	if err != nil {
		return nil, nil, err
	}
	log.Printf("%s relay link: rldp", tag("net"))
	return p, t, nil
}
