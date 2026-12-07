package main

import (
	"math/big"
	"strings"
	"testing"
	"time"

	"context"

	"github.com/xssnick/tonutils-go/address"
)

// The Market tab end to end: the verified listings from the contract, the order form, nothing sent before y, then the deal
// is created and paid from this wallet on a fake chain.
func TestTUIMarketOrdersAPostAfterY(t *testing.T) {
	m, _, _, _, _ := walletTUI(t)
	me, _ := m.wallet.myAddress()
	f := &fakeMarket{market: address.MustParseAddr(defaultMarket), me: me}
	m.wallet.mconnect = func(context.Context) (marketChain, error) { return f, nil }
	f.listings = []mkListing{
		{ChannelID: -1003315249355, Wallet: address.MustParseAddr(testOwnerWallet), Price: big.NewInt(100000000), Verified: true, Username: "vipermessenger"},
		{ChannelID: -7, Wallet: me, Price: big.NewInt(1), Username: "notverified"},
	}
	poll := marketPoll
	marketPoll = 0
	t.Cleanup(func() { marketPoll = poll })

	m.focusTo(focusList)
	m, cmd := press(m, runeKey('7'))
	if m.tab != tabMarket {
		t.Fatal("7 opens the Market tab")
	}
	m = drain(m, cmd)
	if v := m.View(); !strings.Contains(v, "@vipermessenger") || !strings.Contains(v, "0.1 TON") || strings.Contains(v, "notverified") || !strings.Contains(v, "marketplace fee 5%") {
		t.Fatalf("catalogue not shown:\n%s", v)
	}
	m, _ = press(m, kEnter)
	if m.mkt.state != mkForm || m.mkt.keep.Value() != "forever" || m.mkt.when.Value() != "now" {
		t.Fatal("Enter on a channel opens the form: now and permanent by default")
	}
	m = typeText(m, "Try @voxelchemybot")
	m, _ = press(m, kEnter, kEnter, kEnter)
	if m.mkt.state != mkConfirm || len(f.sent) != 0 || !strings.Contains(m.mkt.prompt, "0.1 TON (marketplace fee 5%, the rest to the channel) + 0.1 TON gas") || !strings.Contains(m.mkt.prompt, "as soon as the channel approves") {
		t.Fatalf("review first, nothing sent: %q", m.mkt.prompt)
	}
	m, cmd = press(m, kY)
	m = drain(m, cmd)
	if strings.Join(f.sent, ",") != "create 0.1,fund 0.1" || f.deals[0].State != 1 || m.mkt.msgErr {
		t.Fatalf("sent %v state %d msg %q", f.sent, f.deals[0].State, m.mkt.msg)
	}
	if v := m.View(); !strings.Contains(v, "#0") || !strings.Contains(v, "funded") || !strings.Contains(v, "@vipermessenger") || !strings.Contains(v, "you: advertiser") {
		t.Fatalf("my deal not listed:\n%s", v)
	}
}

// While the tab is open the states are re-read from the contracts; a tick from an older load does nothing.
func TestTUIMarketPollsTheContract(t *testing.T) {
	m, _, _, _, _ := walletTUI(t)
	m.tab = tabMarket
	m.mkt = newMarketWin()
	if cmd := m.marketMsg(mktLoadedMsg{}); cmd == nil {
		t.Fatal("a load schedules the next poll")
	}
	if cmd := m.marketMsg(mktTickMsg(m.mkt.gen - 1)); cmd != nil {
		t.Fatal("a stale tick must not start a second polling chain")
	}
	if cmd := m.marketMsg(mktTickMsg(m.mkt.gen)); cmd == nil || !m.mkt.loading {
		t.Fatal("the current tick re-reads the deals")
	}
	m.tab = tabChats
	m.mkt.loading = false
	if cmd := m.marketMsg(mktTickMsg(m.mkt.gen)); cmd != nil {
		t.Fatal("no polling once the tab is left")
	}
}

func TestMarketWhenIsNowOrAMoscowTime(t *testing.T) {
	for _, s := range []string{"", "now", "Instantly", "сейчас"} {
		if v, err := parseWhen(s); v != 0 || err != nil {
			t.Fatalf("%q: %d %v", s, v, err)
		}
	}
	if v, err := parseWhen("2026-12-07 19:30"); err != nil || v != time.Date(2026, 12, 7, 16, 30, 0, 0, time.UTC).Unix() {
		t.Fatalf("Moscow 19:30 is 16:30 UTC: %d %v", v, err)
	}
	if _, err := parseWhen("tomorrow"); err == nil {
		t.Fatal("anything else is refused")
	}
}
