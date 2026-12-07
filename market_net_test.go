//go:build marketnet

package main

// Live MAINNET read of the marketplace contract: go test -tags marketnet -run MarketNet -v . Getters only, never a send.

import (
	"context"
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/address"
)

func TestMarketNetReadsTheLiveMarket(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(nil) // a throwaway wallet: only its liteserver connection is used
	w := newWalletCtl(key, "mainnet", walletConfig{})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	mc, err := w.marketChain(ctx)
	if err != nil {
		t.Fatal(err)
	}
	market := address.MustParseAddr(defaultMarket)
	n, err := nextDealID(ctx, mc, market)
	if err != nil {
		t.Fatal(err)
	}
	deals, err := recentDeals(ctx, mc, market, 30)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("market %s: nextDealId %d", defaultMarket, n)
	for _, d := range deals {
		t.Logf("#%d %s %s nanoTON adv %s pub %s proof %q", d.ID, d.stateName(), d.Price, d.Advertiser, d.Publisher, d.Proof)
	}
}
