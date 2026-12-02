package main

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	quicgo "github.com/xssnick/quic-go-ton"
	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/tl"
)

// Review 1: an offer from a held (manually disconnected) peer is declined before any packet goes to it.
func TestHeldOfferDeclinedBeforeAnyPacket(t *testing.T) {
	me, x := newParty(t), newParty(t)
	c := me.client()
	c.p2p.add(x.hex())
	raw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var packets atomic.Int32
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, _, err := raw.ReadFrom(buf); err != nil {
				return
			}
			packets.Add(1)
		}
	}()
	f := &fakeRelay{}
	c.rldp = f
	t.Cleanup(func() { c.closePunched() })
	c.disconnectPunched(x.hex())

	addr := raw.LocalAddr().String()
	offer := P2PConnectOffer{FromPubKey: x.hex(), Endpoint: addr, Candidates: "pq=" + addr, QueryID: make([]byte, 32)}
	if err := c.handleQuery(nil, &rldp.Query{Data: offer}); err != nil {
		t.Fatal(err)
	}
	if ack := f.answers[0].(P2PConnectOfferAck); ack.Success {
		t.Fatal("offer from a held peer was acked")
	}
	time.Sleep(900 * time.Millisecond) // past the reverse-rendezvous delay
	c.p2p.mu.Lock()
	_, punching := c.p2p.attempts[x.hex()]
	c.p2p.mu.Unlock()
	if punching {
		t.Fatal("a punch attempt started for a held peer")
	}
	if len(f.queries) != 0 {
		t.Fatalf("%d relay queries (reverse rendezvous) for a held peer", len(f.queries))
	}
	if n := packets.Load(); n != 0 {
		t.Fatalf("%d packets reached the held peer", n)
	}
}

// Review 2: forget(X) that runs while X's connection is being attached leaves no stored link.
func TestForgetDuringAttachLeavesNoLink(t *testing.T) {
	me, x := newParty(t), newParty(t)
	c := me.client()
	c.p2p.add(x.hex())
	t.Cleanup(func() { c.closePunched() })

	// a real server-side connection from X: our listener accepts it, the test attaches it by hand
	sraw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	st := &quicgo.Transport{Conn: newProbeConn(sraw, me.pub)}
	lis, err := st.Listen(punchedQUICServerTLS(me.priv), punchedQUICConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	defer lis.Close()
	xraw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	xt := &quicgo.Transport{Conn: newProbeConn(xraw, x.pub)}
	defer xt.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go xt.Dial(ctx, sraw.LocalAddr(), punchedQUICClientTLS(x.priv, me.pub), punchedQUICConfig())
	sconn, err := lis.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}

	raced := make(chan struct{})
	attachRaceHook = func() { // runs between the allowlist check and the insert
		go func() {
			c.p2p.forget(x.hex())
			close(raced)
		}()
		select {
		case <-raced:
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Cleanup(func() { attachRaceHook = nil })
	c.attachPunchedPeer(sconn, true)
	<-raced
	if c.punchedPeer(x.hex()) != nil {
		t.Fatal("a link was stored for a peer that was removed during the attach")
	}
	select {
	case <-sconn.Context().Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the connection of a removed peer was kept")
	}
}

// Review 2: a link is not used for a peer that is no longer allowed, or is held.
func TestPunchedPeerRefusesUnlisted(t *testing.T) {
	_, b, ca, _, _ := linkedPair(t)
	if ca.punchedPeer(b.hex()) == nil {
		t.Fatal("no link")
	}
	ca.p2p.mu.Lock()
	delete(ca.p2p.allow, b.hex())
	ca.p2p.mu.Unlock()
	if ca.punchedPeer(b.hex()) != nil {
		t.Fatal("a link to an unlisted peer is still used")
	}
}

// directSendAnswering runs one direct send from b to a whose answer is a ChatResponse of about n bytes, and reports
// whether the send counted it as delivered.
func directSendAnswering(t *testing.T, n int) bool {
	t.Helper()
	a, b := newParty(t), newParty(t)
	cb := b.client()
	cb.p2p.add(a.hex())
	t.Cleanup(func() { cb.closePunched() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sraw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	st := &quicgo.Transport{Conn: newProbeConn(sraw, a.pub)}
	lis, err := st.Listen(punchedQUICServerTLS(a.priv), punchedQUICConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lis.Close(); st.Close() })
	body, err := tl.Serialize(ChatResponse{Success: true, Message: strings.Repeat("x", n)}, true)
	if err != nil {
		t.Fatal(err)
	}
	go func() { // a answers the first query on the first stream
		sconn, err := lis.Accept(ctx)
		if err != nil {
			return
		}
		s, err := sconn.AcceptStream(ctx)
		if err != nil {
			return
		}
		if _, _, err := readPunchedBoxed(s, 0); err != nil {
			return
		}
		writePunchedBoxed(s, idQuicAnswer, body)
	}()

	craw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ct := &quicgo.Transport{Conn: newProbeConn(craw, b.pub)}
	t.Cleanup(func() { ct.Close() })
	conn, err := ct.Dial(ctx, sraw.LocalAddr(), punchedQUICClientTLS(b.priv, a.pub), punchedQUICConfig())
	if err != nil {
		t.Fatal(err)
	}
	cb.p2p.mu.Lock()
	if cb.p2p.peers == nil {
		cb.p2p.peers = map[string]*punchedPeer{}
	}
	cb.p2p.peers[a.hex()] = &punchedPeer{conn: conn, peerHex: a.hex()}
	cb.p2p.mu.Unlock()
	return cb.trySendDirect(a.hex(), "x", strings.Repeat("ab", 32))
}

// Review 3: a direct answer is read up to 4096 bytes (the app's maxAnswer); a larger one is not a delivery.
func TestDirectAnswerOver4096Rejected(t *testing.T) {
	if !directSendAnswering(t, 100) {
		t.Fatal("a small answer was not counted as delivered")
	}
	if directSendAnswering(t, 5000) {
		t.Fatal("a 5000-byte answer was accepted")
	}
}

// p2pDeliver sends one boxed query over pp and waits for the answer (goroutine-safe: no testing calls).
func p2pDeliver(pp *punchedPeer, payload []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := pp.conn.OpenStreamSync(ctx)
	if err != nil {
		return err
	}
	if err := writePunchedBoxed(st, idQuicQuery, payload); err != nil {
		return err
	}
	st.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _, err = readPunchedBoxed(st, 0)
	return err
}

// Review 4: one id, delivered at the same moment over P2P and by relay, is shown exactly once (200 rounds).
func TestShownOnceUnderConcurrentPaths(t *testing.T) {
	a, b, ca, cb, shown := linkedPair(t)
	pb := cb.punchedPeer(a.hex())
	f := &fakeRelay{}
	ca.rldp = f
	const rounds = 200
	for i := 0; i < rounds; i++ {
		id := make([]byte, 32)
		copy(id, fmt.Sprintf("race-%d", i))
		text := fmt.Sprintf("m%d", i)
		payload := quicMsg(t, b, a, text, id)
		relay := &rldp.Query{Data: ChatMessage{From: b.hex(), To: a.hex(), Content: encFor(t, b, a, text), MessageID: id}}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); p2pDeliver(pb, payload) }()
		go func() { defer wg.Done(); ca.handleQuery(nil, relay) }()
		wg.Wait()
	}
	got := shown()
	seen := map[string]int{}
	for _, g := range got {
		seen[g]++
	}
	for i := 0; i < rounds; i++ {
		if n := seen[fmt.Sprintf("m%d", i)]; n != 1 {
			t.Fatalf("round %d shown %d times, want 1 (%d shown in all)", i, n, len(got))
		}
	}
}

// Review 5: hostile inbound frames through the real stream path (servePunchedStream): each is refused or unanswered,
// and nothing is shown.
func TestHostileInboundFramesRejected(t *testing.T) {
	a, b, _, cb, shown := linkedPair(t)
	third := newParty(t)
	pb := cb.punchedPeer(a.hex())
	valid, err := tl.Serialize(ChatMessage{From: b.hex(), To: a.hex(), Content: encFor(t, b, a, "hostile"), Timestamp: 1, MessageID: make([]byte, 32)}, true)
	if err != nil {
		t.Fatal(err)
	}
	trailing := append(append([]byte(nil), mustBoxed(t, idQuicQuery, valid)...), 0, 0, 0, 0)
	wrongKey, err := tl.Serialize(ChatMessage{From: b.hex(), To: a.hex(), Content: encFor(t, b, third, "wrong key"), Timestamp: 1, MessageID: make([]byte, 32)}, true)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		raw    []byte
		accept bool // the control: the same path must accept a well-formed message, or the table proves nothing
	}{
		{"control: well-formed", mustBoxed(t, idQuicQuery, valid), true},
		{"trailing bytes", trailing, false},
		{"3-byte frame", []byte{1, 2, 3}, false},
		{"garbage TL", mustBoxed(t, idQuicQuery, []byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03, 0x04}), false},
		{"over 4 MiB", make([]byte, 4<<20+16), false},
		{"ENC to the wrong key", mustBoxed(t, idQuicQuery, wrongKey), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			st, err := pb.conn.OpenStreamSync(ctx)
			if err != nil {
				t.Fatal(err)
			}
			st.Write(tc.raw) // errors are the server's refusal (stream reset): not a failure here
			st.Close()
			st.SetReadDeadline(time.Now().Add(3 * time.Second))
			ans, body, err := readPunchedBoxed(st, 0)
			acked := err == nil && ans == idQuicAnswer && chatResponse(t, body).Success
			if acked != tc.accept {
				t.Fatalf("accepted=%v, want %v", acked, tc.accept)
			}
		})
	}
	if got := shown(); len(got) != 1 || got[0] != "hostile" { // exactly the control, once
		t.Fatalf("shown %q, want only the control message", got)
	}
}

// mustBoxed is marshalPunchedBoxed for test payloads.
func mustBoxed(t *testing.T, id uint32, payload []byte) []byte {
	t.Helper()
	b, err := marshalPunchedBoxed(id, payload)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Review small: spoofed probes cannot grow the learned map past its cap; the oldest entry goes.
func TestLearnedMapIsBounded(t *testing.T) {
	me := newParty(t)
	raw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pc := newProbeConn(raw, me.pub)
	t.Cleanup(func() { pc.Close() })
	cli, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	const n = 300
	var ids [n][8]byte
	for i := 0; i < n; i++ {
		ids[i][0], ids[i][1] = byte(i), byte(i>>8)
		probe := append([]byte("HP01"+string([]byte{hp01TypeReq})), ids[i][:]...)
		cli.WriteTo(probe, raw.LocalAddr())
	}
	deadline := time.Now().Add(3 * time.Second)
	for pc.learnedAddr(ids[n-1], time.Time{}) == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if pc.learnedAddr(ids[n-1], time.Time{}) == nil {
		t.Fatal("the newest probe was not learned")
	}
	if pc.learnedAddr(ids[0], time.Time{}) != nil {
		t.Fatalf("the oldest of %d spoofed ids is still held: the map is unbounded", n)
	}
}

// Review small: Disconnect ends the P2P session; a later connect or offer does not reopen the punched socket.
func TestNoSocketReopenAfterDisconnect(t *testing.T) {
	me, x := newParty(t), newParty(t)
	c := me.client()
	c.p2p.add(x.hex())
	if _, err := c.probeSocket(); err != nil {
		t.Fatal(err)
	}
	c.Disconnect()
	c.connectPunched(x.hex(), []string{"pq=127.0.0.1:9"})
	c.p2p.mu.Lock()
	conn, attempts := c.p2p.conn, len(c.p2p.attempts)
	c.p2p.mu.Unlock()
	if conn != nil {
		t.Fatal("the punched socket was reopened after Disconnect")
	}
	if attempts != 0 {
		t.Fatalf("%d punch attempts started after Disconnect", attempts)
	}
}
