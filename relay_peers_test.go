//go:build integration || gptoss

package main

// The two stored peers that every real-relay test and scenario uses (integration_test.go, the gpt-oss agents).
// They are created once and reused, so runs never add new identities to the relay:
//
//	$VIPER_AGENTS_DIR (default <repo>/peers)/agent-a/{client_key.txt,client_private.key}   dir 0700, private key 0600
//	$VIPER_AGENTS_DIR/agent-b/...      (git ignores everything in peers/ but its README: see .gitignore)
//
// Create them once (prints only the public keys):  go test -tags integration -run TestMakePeers -v .
// Reset: move a peer aside (mv peers/agent-a peers/agent-a.old), never delete; the next make-peers creates a new one.
// The keys are written by the CLI's own code (loadOrGenerateClientKeys).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/adnl/rldp"
)

var peerNames = [2]string{"agent-a", "agent-b"}

func agentsDir(t *testing.T) string {
	if d := os.Getenv("VIPER_AGENTS_DIR"); d != "" {
		return d
	}
	d, err := filepath.Abs("peers") // go test runs in the package dir = repo root
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// inDir runs fn with the working directory set to dir: the CLI keeps its key files in the current directory.
func inDir(t *testing.T, dir string, fn func()) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	fn()
}

// peerDir returns the stored peer's directory. create=false skips the test when the peer does not exist yet.
// An existing but unreadable key file is a hard stop: the CLI would silently replace it with a new identity.
func peerDir(t *testing.T, name string, create bool) string {
	t.Helper()
	dir := filepath.Join(agentsDir(t), name)
	b, err := os.ReadFile(filepath.Join(dir, clientPrivKeyFile))
	switch {
	case err == nil && len(strings.TrimSpace(string(b))) != 128:
		t.Fatalf("%s/%s is not a hex Ed25519 key; not touching it (move the dir aside to reset)", dir, clientPrivKeyFile)
	case err != nil && !create:
		t.Skipf("no stored peer in %s: create the peers once with `go test -tags integration -run TestMakePeers -v .`", dir)
	case err != nil:
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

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

// relayTarget returns the relay key and address, or skips when VIPER_RELAY_KEY is not set.
func relayTarget(t *testing.T) (key, addr string) {
	t.Helper()
	key = os.Getenv("VIPER_RELAY_KEY")
	if key == "" {
		t.Skip("set VIPER_RELAY_KEY (and VIPER_RELAY_ADDR=host:port, or DHT lookup is used) to run against a real relay")
	}
	addr = os.Getenv("VIPER_RELAY_ADDR")
	if addr == "" {
		var err error
		if addr, _, err = findServerAddress(key); err != nil {
			t.Fatalf("DHT lookup: %v", err)
		}
	}
	return key, addr
}

// connectPeer logs the stored peer into the real relay. Every incoming chat message is shown as usual by
// handleQuery and also sent to the returned channel.
func connectPeer(t *testing.T, name string, create bool, key, addr string) (*ClientRelay, chan ChatMessage) {
	t.Helper()
	var c *ClientRelay
	inDir(t, peerDir(t, name, create), func() {
		var err error
		if c, err = NewClientRelay(key, false); err != nil {
			t.Fatal(err)
		}
	})
	if err := c.Connect(addr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Disconnect(); c.gateway.Close() }) // Disconnect leaves the gateway open; a second login with the same key then hangs
	in := make(chan ChatMessage, 100)
	c.rldp.SetOnQuery(func(tid []byte, q *rldp.Query) error {
		err := c.handleQuery(tid, q)
		if m, ok := q.Data.(ChatMessage); ok && m.From != "server" {
			in <- m
		}
		return err
	})
	return c, in
}

// recvFrom waits for the next message from `from` on a stored peer's channel (other senders are skipped).
func recvFrom(t *testing.T, in chan ChatMessage, from string) ChatMessage {
	t.Helper()
	for {
		select {
		case m := <-in:
			if m.From == from {
				return m
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("nothing from %s within 20 s", from[:8])
		}
	}
}
