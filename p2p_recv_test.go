package main

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/tl"
)

// recordShown collects the text of every message the client shows (onMessage fires once per shown message).
// Tests use it instead of captureStdout: the server goroutine would race with the stdout swap.
func recordShown(c *ClientRelay) func() []string {
	var mu sync.Mutex
	var got []string
	c.onMessage = func(_, _, text string) {
		mu.Lock()
		got = append(got, text)
		mu.Unlock()
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
}

// linkedPair brings up a live punched link between two allowlisted clients. shown records what a shows; the hook
// is set before the link starts, as the app does (a hook written later would race with the link's goroutines).
func linkedPair(t *testing.T) (party, party, *ClientRelay, *ClientRelay, func() []string) {
	t.Helper()
	a, b := newParty(t), newParty(t)
	ca, cb := a.client(), b.client()
	shown := recordShown(ca)
	ca.p2p.add(b.hex())
	cb.p2p.add(a.hex())
	t.Cleanup(func() { ca.closePunched(); cb.closePunched() })
	ca.connectPunched(b.hex(), []string{pqAddr(t, cb)})
	cb.connectPunched(a.hex(), []string{pqAddr(t, ca)})
	for i := 0; i < 250 && (ca.punchedPeer(b.hex()) == nil || cb.punchedPeer(a.hex()) == nil); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if ca.punchedPeer(b.hex()) == nil || cb.punchedPeer(a.hex()) == nil {
		t.Fatal("no link")
	}
	return a, b, ca, cb, shown
}

// punchedCall sends one boxed object over a fresh stream of p and returns the answer, as the app's peer would.
func punchedCall(t *testing.T, p *punchedPeer, id uint32, payload []byte) (uint32, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	st, err := p.conn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePunchedBoxed(st, id, payload); err != nil {
		t.Fatal(err)
	}
	if id != idQuicQuery {
		return 0, nil
	}
	st.SetReadDeadline(time.Now().Add(3 * time.Second))
	ans, body, err := readPunchedBoxed(st, 0)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	return ans, body
}

func chatResponse(t *testing.T, body []byte) ChatResponse {
	t.Helper()
	var data any
	if _, err := tl.ParseNoCopy(&data, body, true); err != nil {
		t.Fatal(err)
	}
	resp, ok := data.(ChatResponse)
	if !ok {
		t.Fatalf("answer is %T", data)
	}
	return resp
}

func quicMsg(t *testing.T, from, to party, text string, id []byte) []byte {
	t.Helper()
	b, err := tl.Serialize(ChatMessage{From: from.hex(), To: to.hex(), Content: encFor(t, from, to, text), Timestamp: time.Now().Unix(), MessageID: id}, true)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Step 5: a message over the link is shown once; a resend under the same id is acked and not shown again.
func TestPunchedMessageShownOnce(t *testing.T) {
	a, b, _, cb, shown := linkedPair(t)
	id := make([]byte, 32)
	copy(id, "p2p-once")
	pb := cb.punchedPeer(a.hex())
	for i := 0; i < 2; i++ {
		ans, body := punchedCall(t, pb, idQuicQuery, quicMsg(t, b, a, "hi over quic", id))
		if ans != idQuicAnswer || !chatResponse(t, body).Success {
			t.Fatalf("send %d not acked: %x %+v", i, ans, body)
		}
	}
	if got := shown(); len(got) != 1 || got[0] != "hi over quic" {
		t.Fatalf("shown %q, want once", got)
	}
}

// Step 5: From must be the link key (a forged sender is rejected, even with a valid envelope under its own key).
func TestPunchedForgedFromRejected(t *testing.T) {
	a, _, _, cb, shown := linkedPair(t)
	third := newParty(t)
	pb := cb.punchedPeer(a.hex())
	_, body := punchedCall(t, pb, idQuicQuery, quicMsg(t, third, a, "forged", make([]byte, 32)))
	if chatResponse(t, body).Success {
		t.Fatal("forged From accepted")
	}
	if got := shown(); len(got) != 0 {
		t.Fatalf("forged message shown: %q", got)
	}
}

// Step 5: plaintext (no ENC envelope that decrypts) is rejected, not shown.
func TestPunchedPlaintextRejected(t *testing.T) {
	a, b, _, cb, shown := linkedPair(t)
	pb := cb.punchedPeer(a.hex())
	plain, _ := tl.Serialize(ChatMessage{From: b.hex(), To: a.hex(), Content: "plain words", Timestamp: 1, MessageID: make([]byte, 32)}, true)
	_, body := punchedCall(t, pb, idQuicQuery, plain)
	if chatResponse(t, body).Success {
		t.Fatal("plaintext accepted")
	}
	if got := shown(); len(got) != 0 {
		t.Fatalf("plaintext shown: %q", got)
	}
}

// Step 5: the same id arriving later by relay is acked and not shown (one id set shared by both paths).
func TestPunchedThenRelayDuplicateNotShown(t *testing.T) {
	a, b, ca, cb, shown := linkedPair(t)
	id := make([]byte, 32)
	copy(id, "p2p-dup")
	pb := cb.punchedPeer(a.hex())
	punchedCall(t, pb, idQuicQuery, quicMsg(t, b, a, "dup text", id))
	f := &fakeRelay{}
	ca.rldp = f
	if err := ca.handleQuery(nil, &rldp.Query{Data: ChatMessage{From: b.hex(), To: a.hex(), Content: encFor(t, b, a, "dup text"), MessageID: id}}); err != nil {
		t.Fatal(err)
	}
	if got := shown(); len(got) != 1 {
		t.Fatalf("shown %q, the relay copy must not show again", got)
	}
	if len(f.answers) != 1 || !f.answers[0].(ChatResponse).Success {
		t.Fatalf("relay copy not acked: %+v", f.answers)
	}
}

// Step 4 (test added in step 5): a dialer that is not on the allowlist is closed.
func TestPunchedStrangerClosed(t *testing.T) {
	a, stranger := newParty(t), newParty(t)
	ca := a.client()
	t.Cleanup(func() { ca.closePunched() })
	pa, _, err := ca.punchTransport()
	if err != nil {
		t.Fatal(err)
	}
	cs := stranger.client()
	t.Cleanup(func() { cs.closePunched() })
	_, ts, err := cs.punchTransport()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: pa.LocalAddr().(*net.UDPAddr).Port}
	conn, err := ts.Dial(ctx, addr, punchedQUICClientTLS(stranger.priv, a.pub), punchedQUICConfig())
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	select {
	case <-conn.Context().Done():
	case <-time.After(3 * time.Second):
		t.Fatal("a stranger's link was kept")
	}
	if ca.punchedPeer(stranger.hex()) != nil {
		t.Fatal("stranger registered")
	}
}
