package main

import (
	"math/big"
	"path/filepath"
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
		{ChannelID: -1003315249355, Wallet: address.MustParseAddr(testOwnerWallet), Price: big.NewInt(100000000), Fixed: true, Verified: true, Username: "vipermessenger"},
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
	if m.mkt.state != mkForm || m.mkt.fields[2].in.Value() != "24" || m.mkt.fields[1].in.Value() != "now" || !m.mkt.fields[3].locked {
		t.Fatal("Enter on a channel opens the form: now and 24 h by default, a fixed rate locked")
	}
	m = typeText(m, "Try @voxelchemybot")
	m, _ = press(m, kEnter, kEnter, kEnter)
	if m.mkt.state != mkConfirm || len(f.sent) != 0 || !strings.Contains(m.mkt.prompt, "for 1 d: 2.4 TON (0.1 TON/h") || !strings.Contains(m.mkt.prompt, "as soon as the channel approves") {
		t.Fatalf("review first, nothing sent: %q", m.mkt.prompt)
	}
	m, cmd = press(m, kY)
	m = drain(m, cmd)
	if strings.Join(f.sent, ",") != "create 0.1,fund 2.4" || f.deals[0].State != 1 || m.mkt.msgErr {
		t.Fatalf("sent %v state %d msg %q", f.sent, f.deals[0].State, m.mkt.msg)
	}
	if v := m.View(); !strings.Contains(v, "#0") || !strings.Contains(v, "funded") || !strings.Contains(v, "@vipermessenger") || !strings.Contains(v, "you: advertiser") {
		t.Fatalf("my deal not listed:\n%s", v)
	}
}

// Campaigns: I post one with a draft kept on disk, a channel offers, I take the offer with the text rewritten;
// and an open-price channel takes my own price.
func TestTUIMarketCampaignOfferAndOwnPrice(t *testing.T) {
	m, _, _, _, _ := walletTUI(t)
	m.wallet.cfgPath = filepath.Join(t.TempDir(), "wallet.json")
	me, _ := m.wallet.myAddress()
	f := &fakeMarket{market: address.MustParseAddr(defaultMarket), me: me}
	m.wallet.mconnect = func(context.Context) (marketChain, error) { return f, nil }
	pub := address.MustParseAddr(testOwnerWallet)
	f.listings = []mkListing{{ChannelID: -5, Wallet: pub, Price: big.NewInt(1000000000), Verified: true, Username: "openchan"}}
	poll := marketPoll
	marketPoll = 0
	t.Cleanup(func() { marketPoll = poll })
	m.focusTo(focusList)
	m, cmd := press(m, runeKey('7'))
	m = drain(m, cmd)

	// a new campaign
	m, _ = press(m, runeKey('n'))
	m = typeText(m, "@voxelchemybot - alchemy bot")
	m, _ = press(m, kEnter)
	m = typeText(m, "Try @voxelchemybot")
	m, _ = press(m, kEnter)
	if m.mkt.state != mkConfirm || len(f.sent) != 0 {
		t.Fatalf("review first: %q", m.mkt.prompt)
	}
	m, cmd = press(m, kY)
	m = drain(m, cmd)
	if strings.Join(f.sent, ",") != "campaign 0.03" || len(f.campaigns) != 1 || loadDrafts(m.draftsPath())["@voxelchemybot - alchemy bot"] != "Try @voxelchemybot" {
		t.Fatalf("sent %v campaigns %v msg %q", f.sent, f.campaigns, m.mkt.msg)
	}
	// a channel offers 0.5 TON for 24 h; Enter on the offer: the draft is filled in, price and hours locked
	f.offers = []mkOffer{{ID: 2, CampaignID: f.campaigns[0].ID, ChannelID: -5, Price: big.NewInt(500000000), Hours: 24}}
	m, cmd = press(m, runeKey('r'))
	m = drain(m, cmd)
	if v := m.View(); !strings.Contains(v, "@voxelchemybot - alchemy bot") || !strings.Contains(v, "offer #2") || !strings.Contains(v, "@openchan") {
		t.Fatalf("campaign and offer not shown:\n%s", v)
	}
	m, _ = press(m, kDown, kDown, kEnter) // channel, campaign, offer
	if m.mkt.state != mkForm || m.mkt.form != formOffer || m.mkt.fields[0].in.Value() != "Try @voxelchemybot" || !m.mkt.fields[2].locked || !m.mkt.fields[3].locked {
		t.Fatalf("offer form: %+v", m.mkt.state)
	}
	m = typeText(m, " today")
	m, _ = press(m, kEnter, kEnter)
	m, cmd = press(m, kY)
	m = drain(m, cmd)
	if len(f.deals) != 1 || f.deals[0].Terms.Text != "Try @voxelchemybot today" || f.deals[0].Price.Int64() != 12000000000 || f.deals[0].Terms.Hours != 24 || len(f.offers) != 0 || m.mkt.msgErr {
		t.Fatalf("deal %+v offers %v msg %q", f.deals, f.offers, m.mkt.msg)
	}
	// the open channel at my own price
	m.mkt.sel = 0
	m, _ = press(m, kEnter)
	if m.mkt.fields[3].locked || m.mkt.fields[3].in.Value() != "1" {
		t.Fatal("an open channel's price is editable, prefilled with its asking price")
	}
	m = typeText(m, "Cheap ad")
	m, _ = press(m, kEnter, kEnter, kEnter)
	m.mkt.fields[3].in.SetValue("0.3")
	m, _ = press(m, kEnter)
	m, cmd = press(m, kY)
	m = drain(m, cmd)
	if len(f.deals) != 2 || f.deals[1].Price.Int64() != 7200000000 || m.mkt.msgErr {
		t.Fatalf("own price: %+v %q", f.deals, m.mkt.msg)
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

func TestMarketHoursFromOneHourToThirtyDays(t *testing.T) {
	for s, want := range map[string]int{"1": 1, "24": 24, "24h": 24, "3d": 72, "3д": 72, "30d": 720, " 6ч ": 6} {
		if h, err := parseHours(s); h != want || err != nil {
			t.Fatalf("%q: %d %v", s, h, err)
		}
	}
	for _, s := range []string{"0", "721", "31d", "forever", "", "-1"} {
		if _, err := parseHours(s); err == nil {
			t.Fatalf("%q must be refused", s)
		}
	}
}

// w on a live deal of my channel withdraws what accrued; nothing is offered before a full hour.
func TestTUIMarketChannelWithdraws(t *testing.T) {
	m, _, _, _, _ := walletTUI(t)
	me, _ := m.wallet.myAddress()
	f := &fakeMarket{market: address.MustParseAddr(defaultMarket), me: me}
	m.wallet.mconnect = func(context.Context) (marketChain, error) { return f, nil }
	poll := marketPoll
	marketPoll = 0
	t.Cleanup(func() { marketPoll = poll })
	f.deals = []*dealInfo{{ID: 0, Addr: address.NewAddress(0, 0, append(make([]byte, 31), 1)), State: 3, Price: big.NewInt(2400000000),
		Paid: big.NewInt(0), Accrued: big.NewInt(0), TermsHash: big.NewInt(1), Advertiser: f.market, Publisher: me, EndsAt: time.Now().Add(20 * time.Hour).Unix()}}
	m.focusTo(focusList)
	m, cmd := press(m, runeKey('7'))
	m = drain(m, cmd)
	m, _ = press(m, runeKey('w'))
	if m.mkt.state != mkList || !strings.Contains(m.mkt.msg, "nothing to withdraw yet") {
		t.Fatalf("no full hour yet: %q", m.mkt.msg)
	}
	f.deals[0].Accrued = big.NewInt(400000000)
	m, cmd = press(m, runeKey('r'))
	m = drain(m, cmd)
	if v := m.View(); !strings.Contains(v, "earned 0.4") || !strings.Contains(v, "you: channel") {
		t.Fatalf("live deal line:\n%s", v)
	}
	m, _ = press(m, runeKey('w'))
	if m.mkt.state != mkConfirm || !strings.Contains(m.mkt.prompt, "Withdraw 0.4 TON accrued on deal #0") {
		t.Fatalf("withdraw prompt: %q", m.mkt.prompt)
	}
}

// Enter on someone's campaign: my listed channel offers a rate for some hours; without a channel of mine, a hint.
func TestTUIMarketMyChannelOffersToACampaign(t *testing.T) {
	m, _, _, _, _ := walletTUI(t)
	me, _ := m.wallet.myAddress()
	f := &fakeMarket{market: address.MustParseAddr(defaultMarket), me: me}
	m.wallet.mconnect = func(context.Context) (marketChain, error) { return f, nil }
	poll := marketPoll
	marketPoll = 0
	t.Cleanup(func() { marketPoll = poll })
	f.campaigns = []mkCampaign{{ID: 1, Advertiser: f.market, About: "@voxelchemybot"}}
	m.focusTo(focusList)
	m, cmd := press(m, runeKey('7'))
	m = drain(m, cmd)
	m, _ = press(m, kEnter)
	if m.mkt.state != mkList || !strings.Contains(m.mkt.msg, "list your channel first") {
		t.Fatalf("no channel of mine: %q", m.mkt.msg)
	}
	f.listings = []mkListing{{ChannelID: -7, Wallet: me, Price: big.NewInt(50000000), Fixed: true, Verified: true, Username: "vipermessenger"}}
	m, cmd = press(m, runeKey('r'))
	m = drain(m, cmd)
	if v := m.View(); !strings.Contains(v, "✓ owner checked") || !strings.Contains(v, "(yours)") {
		t.Fatalf("a listed channel shows the bot's ownership check:\n%s", v)
	}
	m, _ = press(m, kEnter)
	if v := m.View(); !strings.Contains(v, "added by the channel's creator") {
		t.Fatalf("the order form says what was checked:\n%s", v)
	}
	m, _ = press(m, kEsc)
	m, _ = press(m, kDown, kEnter) // my channel, the campaign
	if m.mkt.state != mkForm || m.mkt.form != formMakeOffer || !m.mkt.fields[0].locked || m.mkt.fields[0].in.Value() != "@vipermessenger" {
		t.Fatalf("offer form: %+v", m.mkt.fields)
	}
	m.mkt.fields[1].in.SetValue("1")
	m.mkt.fields[2].in.SetValue("0.01")
	m, _ = press(m, kEnter, kEnter)
	if m.mkt.state != mkConfirm || !strings.Contains(m.mkt.prompt, "0.01 TON/h for 1 h = 0.01 TON") {
		t.Fatalf("prompt: %q", m.mkt.prompt)
	}
	m, cmd = press(m, kY)
	m = drain(m, cmd)
	if strings.Join(f.sent, ",") != "offer 0.03" || len(f.offers) != 1 || f.offers[0] != (mkOffer{ID: 2, CampaignID: 1, ChannelID: -7, Price: f.offers[0].Price, Hours: 1}) ||
		f.offers[0].Price.Int64() != 10000000 || m.mkt.msgErr {
		t.Fatalf("sent %v offers %+v msg %q", f.sent, f.offers, m.mkt.msg)
	}
}
