//go:build integration

package main

// Opt-in tests against a REAL relay. Never run in a plain `go test`.
// They use only the two stored peers agent-a and agent-b (relay_peers_test.go), which message only each other
// and themselves; no new identity is created per run.
//
//	go test -tags integration -run TestMakePeers -v .        # once: create the peers
//	VIPER_RELAY_KEY=<relay pubkey hex> [VIPER_RELAY_ADDR=host:port] go test -tags integration -run Integration -v .
//
// Without VIPER_RELAY_ADDR the address is looked up in the TON DHT (needs config.json and network).

import (
	"context"
	"strings"
	"testing"
	"time"
)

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
		if got := s.to.tryDecryptMessage(m.Content, m.From); got != s.text+" 🔓" {
			t.Fatalf("got %q, want %q", got, s.text)
		}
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
