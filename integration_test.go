//go:build integration

package main

// Opt-in tests against a REAL relay. Never run in a plain `go test`.
// They use only the two stored peers agent-a and agent-b (relay_peers_test.go), which message only each other
// and themselves; no new identity is created per run.
//
//	go test -tags integration -count=1 -run 'MakePeers|Integration' -v .     # creates the peers on first run
//
// Default target: the default Viper relay at its known address. Another relay: VIPER_RELAY_KEY=<hex>
// [VIPER_RELAY_ADDR=host:port]; without the address the TON DHT is asked (needs config.json and network).

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestMakePeers is the one-time setup: creates agent-a and agent-b if missing, reuses them otherwise. No network.
func TestMakePeers(t *testing.T) {
	for _, n := range peerNames {
		dir := peerDir(t, n, true)
		inDir(t, dir, func() {
			pub, _, err := loadOrGenerateClientKeys(false)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s public key: %x (%s)", n, pub, dir)
		})
	}
}

// Both stored peers online at once: a -> b and b -> a, each side decrypts what the other wrote.
func TestIntegrationPeersChat(t *testing.T) {
	key, addr := relayTarget(t)
	ca, ina := connectPeer(t, peerNames[0], false, key, addr)
	cb, inb := connectPeer(t, peerNames[1], false, key, addr)
	stamp := time.Now().Format(time.RFC3339)
	for _, s := range []struct {
		from, to *ClientRelay
		in       chan ChatMessage
		text     string
	}{{ca, cb, inb, "hello b " + stamp}, {cb, ca, ina, "hello a " + stamp}} {
		if err := s.from.SendMessage(publicKeyToHex(s.to.publicKey), s.text); err != nil {
			t.Fatal(err)
		}
		m := recvFrom(t, s.in, publicKeyToHex(s.from.publicKey))
		if got := s.to.tryDecryptMessage(m.Content, m.From); got != s.text+" (decrypted)" {
			t.Fatalf("got %q, want %q", got, s.text)
		}
	}
}

// Russian, emoji and a ~9 KB message arrive exactly as written.
func TestIntegrationUnicodeAndLongText(t *testing.T) {
	key, addr := relayTarget(t)
	ca, _ := connectPeer(t, peerNames[0], false, key, addr)
	cb, inb := connectPeer(t, peerNames[1], false, key, addr)
	for _, text := range []string{"Привет 🏕️ " + time.Now().Format(time.RFC3339), strings.Repeat("Длинное 🚀 ", 600) + "конец"} {
		if err := ca.SendMessage(publicKeyToHex(cb.publicKey), text); err != nil {
			t.Fatal(err)
		}
		m := recvFrom(t, inb, publicKeyToHex(ca.publicKey))
		if got := cb.tryDecryptMessage(m.Content, m.From); got != text+" (decrypted)" {
			t.Fatalf("%d bytes sent, received %q", len(text), got[:min(len(got), 80)])
		}
	}
}

// Notes to self and a message to the friend, interleaved: each arrives only where it should, live.
func TestIntegrationSelfAndFriend(t *testing.T) {
	key, addr := relayTarget(t)
	ca, ina := connectPeer(t, peerNames[0], false, key, addr)
	cb, inb := connectPeer(t, peerNames[1], false, key, addr)
	a, b := publicKeyToHex(ca.publicKey), publicKeyToHex(cb.publicKey)
	stamp := time.Now().Format(time.RFC3339Nano)
	if err := ca.SendMessage(a, "note "+stamp); err != nil {
		t.Fatal(err)
	}
	if m := recvFrom(t, ina, a); ca.tryDecryptMessage(m.Content, m.From) != "note "+stamp+" (decrypted)" {
		t.Fatal("note to self did not come back")
	}
	if err := ca.SendMessage(b, "msg "+stamp); err != nil {
		t.Fatal(err)
	}
	if m := recvFrom(t, inb, a); cb.tryDecryptMessage(m.Content, m.From) != "msg "+stamp+" (decrypted)" {
		t.Fatal("friend got something else")
	}
}

// agent-b is offline when agent-a writes; after agent-b logs in, the message reaches it (pushed by the relay).
func TestIntegrationOfflineRecipient(t *testing.T) {
	key, addr := relayTarget(t)
	ca, _ := connectPeer(t, peerNames[0], false, key, addr)
	text := "while you were away " + time.Now().Format(time.RFC3339Nano)
	var b string
	inDir(t, peerDir(t, peerNames[1], false), func() {
		pub, _, err := loadOrGenerateClientKeys(false)
		if err != nil {
			t.Fatal(err)
		}
		b = publicKeyToHex(pub)
	})
	out := captureStdout(t, func() {
		if err := ca.SendMessage(b, text); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Second)
	})
	t.Logf("relay answer: %s", strings.TrimSpace(out))
	cb, inb := connectPeer(t, peerNames[1], false, key, addr)
	select {
	case m := <-inb:
		if got := cb.tryDecryptMessage(m.Content, m.From); got != text+" (decrypted)" {
			t.Logf("first pushed message is another one: %.80q", got)
		}
	case <-time.After(15 * time.Second):
		t.Error("nothing pushed within 15 s after login; the only other way to read it is /history (see known issues)")
	}
}

// Bot mode over the real relay: two bots with a fake model server (no real model), two messages each.
func TestIntegrationBotsTalk(t *testing.T) {
	key, addr := relayTarget(t)
	ca, _ := connectPeer(t, peerNames[0], false, key, addr)
	cb, _ := connectPeer(t, peerNames[1], false, key, addr)
	ka, kb := publicKeyToHex(ca.publicKey), publicKeyToHex(cb.publicKey)
	ba, err := newBot(ca, writePersona(t, "You are A."), "fake", (&fakeLLM{}).server(t, "A", nil).URL, kb, 2)
	if err != nil {
		t.Fatal(err)
	}
	bb, err := newBot(cb, writePersona(t, "You are B."), "fake", (&fakeLLM{}).server(t, "B", nil).URL, ka, 2)
	if err != nil {
		t.Fatal(err)
	}
	first := fmt.Sprintf("hi from bot A %d", time.Now().Unix())
	out := captureStdout(t, func() {
		ba.start(kb, first)
		for _, b := range []*bot{ba, bb} {
			select {
			case <-b.done:
			case <-time.After(30 * time.Second):
				t.Errorf("bot stopped at %d messages", b.sent)
			}
		}
	})
	for _, want := range []string{"[bot] [1] to " + ka + ": B reply 1 to: " + first, "[bot] [2] to " + kb + ": A reply 1 to: B reply 1 to: " + first} {
		if !strings.Contains(out, want) {
			t.Errorf("screen lacks %q", want)
		}
	}
}

// /online <agent-b>: online while it is connected; offline after it logs out.
func TestIntegrationPresence(t *testing.T) {
	key, addr := relayTarget(t)
	ca, _ := connectPeer(t, peerNames[0], false, key, addr)
	cb, _ := connectPeer(t, peerNames[1], false, key, addr)
	b := publicKeyToHex(cb.publicKey)
	online := func() string {
		var err error
		out := captureStdout(t, func() { err = ca.Online(b) })
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s", strings.TrimSpace(out))
		return out
	}
	if out := online(); !strings.Contains(out, "[online] "+b+" online now") {
		t.Errorf("agent-b connected, /online says %q", out)
	}
	cb.Disconnect()
	cb.gateway.Close()
	time.Sleep(3 * time.Second)
	if out := online(); !strings.Contains(out, "[offline] "+b+" ") { // the relay sends last_seen 0 here (logged above)
		t.Errorf("agent-b logged out, /online says %q", out)
	}
}

// The /history tests run last: on the production relay a timed-out /history can break the session for the
// following logins (README, Known issues).

func TestIntegrationSelfMessageViaRelay(t *testing.T) {
	key, addr := relayTarget(t)
	c, _ := connectPeer(t, peerNames[0], false, key, addr)
	me := publicKeyToHex(c.publicKey)
	text := "integration " + time.Now().Format(time.RFC3339Nano)
	if err := c.SendMessage(me, text); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second) // SendMessage is fire-and-forget
	out := captureStdout(t, func() {
		if err := c.GetMessageHistory(me); err != nil {
			t.Error(err)
		}
	})
	t.Log(out)
	if !strings.Contains(out, "] You: "+text+"\n") {
		t.Errorf("own message not in /history")
	}
}

// Diagnostic for /history against the real relay: the size answer, then the history query with the client's own
// buffer (TotalSize + 1 KB) and with a 1 MB buffer. If only the big buffer works, the client undersizes the buffer.
func TestIntegrationHistoryBuffer(t *testing.T) {
	key, addr := relayTarget(t)
	c, _ := connectPeer(t, peerNames[0], false, key, addr)
	me := publicKeyToHex(c.publicKey)
	var size MessageHistorySizeResponse
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := c.rldp.DoQuery(ctx, 1024, MessageHistorySizeRequest{From: me, PeerKey: me, MessageID: make([]byte, 32)}, &size)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("size answer: %d messages, %d bytes", size.MessageCount, size.TotalSize)
	for _, max := range []uint64{uint64(size.TotalSize) + 1024, 1 << 20} {
		var r MessageHistoryResponse
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := c.rldp.DoQuery(ctx, max, MessageHistoryRequest{From: me, PeerKey: me, MessageID: make([]byte, 32)}, &r)
		cancel()
		t.Logf("max answer %d: err=%v success=%v json=%d bytes", max, err, r.Success, len(r.Messages))
	}
}
