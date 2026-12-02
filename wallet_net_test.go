//go:build walletnet

package main

// Live TESTNET checks: go test -tags walletnet -run WalletNet . Never mainnet, never a send:
// funding a testnet wallet is manual (send/activate are not covered here).

import (
	"context"
	"testing"
	"time"
)

func TestWalletNetBalance(t *testing.T) {
	w := newWalletCtl(fixedKey(), "testnet", walletConfig{})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ch, err := w.connect(ctx)
	if err != nil {
		t.Skipf("testnet unreachable: %v", err)
	}
	bal, err := ch.Balance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("balance of %s: %s TON", fixedTestnetAddr, bal.String())
}
