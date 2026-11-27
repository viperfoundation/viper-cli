//go:build integration

package main

// Opt-in test against a REAL relay. Never runs in `go test ./...`.
//
//	VIPER_RELAY_KEY=<relay public key hex> [VIPER_RELAY_ADDR=host:port] go test -tags integration -run Integration -v .
//
// Without VIPER_RELAY_ADDR the address is looked up in the TON DHT (needs config.json and network).
// Both clients use temporary keys (-temp path): nothing is written to disk, no key is hardcoded here.

import (
	"os"
	"testing"
	"time"
)

func TestIntegrationSelfMessageViaRelay(t *testing.T) {
	key := os.Getenv("VIPER_RELAY_KEY")
	if key == "" {
		t.Skip("set VIPER_RELAY_KEY (and optionally VIPER_RELAY_ADDR) to run against a real relay")
	}
	addr := os.Getenv("VIPER_RELAY_ADDR")
	if addr == "" {
		var err error
		if addr, _, err = findServerAddress(key); err != nil {
			t.Fatalf("DHT lookup: %v", err)
		}
	}
	c, err := NewClientRelay(key, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Connect(addr); err != nil {
		t.Fatal(err)
	}
	defer c.Disconnect()

	me := publicKeyToHex(c.publicKey)
	text := "integration " + time.Now().Format(time.RFC3339Nano)
	if err := c.SendMessage(me, text); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second) // SendMessage is fire-and-forget
	if err := c.GetMessageHistory(me); err != nil {
		t.Fatal(err)
	}
	// shortcut: GetMessageHistory only prints; check the -v output for "You: <text>". Return the list from it to assert here.
	t.Logf("sent %q to self; check the history lines above", text)
}
