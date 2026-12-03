//go:build ble

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"testing"
	"time"
)

// Live radio check, opt-in: VIPER_BLE_LIVE=1 go test -tags ble -run TestBLELive -v. Discovery only (connect, read the
// identity, challenge/proof); never requests a link, never sends a message.
func TestBLELive(t *testing.T) {
	if os.Getenv("VIPER_BLE_LIVE") == "" {
		t.Skip("set VIPER_BLE_LIVE=1 to scan with the real radio")
	}
	radio, err := newBLERadio()
	if err != nil {
		t.Fatal(err)
	}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	e := newBLEEngine(radio, priv)
	e.logf = t.Logf
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	go e.Run(ctx)
	<-ctx.Done()
	for _, n := range e.Nearby() {
		t.Logf("NEARBY %s rssi %d", n.Key, n.RSSI)
	}
}
