package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

const testOwnerWallet = "UQAUN4vjW3vbNXQhRWeJ1E1M0EgpwCgkwsUMYcRTk87mYCeb"

// Hashes from the TypeScript wrappers of the contracts (viper-coin wrappers/contracts.ts), so both build the same bytes.
func TestMarketBodiesMatchTheContractWrappers(t *testing.T) {
	pub := address.MustParseAddr(testOwnerWallet)
	terms := `{"channel":-1003315249355,"text":"Try @voxelchemybot","post_at":1799992800,"keep_hours":0}`
	got := hex.EncodeToString(createDealBody(pub, big.NewInt(100000000), 1800000000, terms).Hash())
	if got != "37cd6c4fabecd7bdfb82004c4529808ccb5eb30c565bd10fee9bcd3c68edc341" {
		t.Fatalf("CreateDeal body hash %s", got)
	}
	for op, want := range map[uint64]string{
		opFundDeal:   "f59d307e061ee5744ad54cb0c4c665be990bec41c5885933b173da617520609b",
		opCancelDeal: "db6d6acf3e7286717a614a6b75f882bc5c4216126f41b21035d57f0e478cbd26",
	} {
		if got := hex.EncodeToString(dealOpBody(op).Hash()); got != want {
			t.Fatalf("op %x body hash %s", op, got)
		}
	}
}

func TestCheckOrderRefusesWhatWeDidNotAskFor(t *testing.T) {
	ch := mkChannel{Channel: "@vipermessenger", Price: "100000000", Wallet: "EQ-w"}
	terms := func(text string, at int64, keep int) string {
		b, _ := json.Marshal(map[string]any{"channel": -1, "text": text, "post_at": at, "keep_hours": keep})
		return string(b)
	}
	ok := mkOrder{Market: defaultMarket, Publisher: "EQ-w", Price: "100000000", Deadline: 1000 + 7200, Terms: terms("ad", 1000, 0)}
	if err := checkOrder(ok, ch, defaultMarket, 1000, 0, "ad", 500); err != nil {
		t.Fatal(err)
	}
	now := ok // post now: the bot's moment within 10 minutes of ours, a day to approve
	now.Terms, now.Deadline = terms("ad", 1100, 0), 1100+86400
	if err := checkOrder(now, ch, defaultMarket, 0, 0, "ad", 1000); err != nil {
		t.Fatal(err)
	}
	if checkOrder(now, ch, defaultMarket, 0, 0, "ad", 5000) == nil {
		t.Fatal("a 'now' order dated an hour off must be refused")
	}
	bad := []mkOrder{ok, ok, ok, ok, ok}
	bad[0].Market = "EQ-evil"
	bad[1].Publisher = "EQ-evil"
	bad[2].Price = "999999999"
	bad[3].Terms = terms("something else", 1000, 0)
	bad[4].Deadline = 999
	for i, o := range bad {
		if checkOrder(o, ch, defaultMarket, 1000, 0, "ad", 500) == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
}

// fakeMarket: the market and its deals as the getters show them, moved by the bodies placeOrder sends.
type fakeMarket struct {
	market, me *address.Address
	deals      []*dealInfo
	sent       []string
}

func addrSlice(a *address.Address) *cell.Slice {
	s, _ := cell.BeginCell().MustStoreAddr(a).EndCell().BeginParse()
	return s
}

func (f *fakeMarket) SendBody(_ context.Context, to *address.Address, amt tlb.Coins, body *cell.Cell) ([]byte, error) {
	s, _ := body.BeginParse()
	op := s.MustLoadUInt(32)
	s.MustLoadUInt(64)
	switch {
	case to.Equals(f.market) && op == opCreateDeal:
		pub := s.MustLoadAddr()
		s.MustLoadAddr()
		price := s.MustLoadBigCoins()
		deadline := s.MustLoadUInt(32)
		h := new(big.Int).SetBytes(s.MustLoadSlice(256))
		id := uint64(len(f.deals))
		addr := address.NewAddress(0, 0, append(make([]byte, 31), byte(id+1)))
		f.deals = append(f.deals, &dealInfo{ID: id, Addr: addr, Price: price, Deadline: int64(deadline), TermsHash: h, Advertiser: f.me, Publisher: pub})
		f.sent = append(f.sent, "create "+amt.String())
	case op == opFundDeal:
		for _, d := range f.deals {
			if d.Addr.Equals(to) && amt.Nano().Cmp(d.Price) >= 0 {
				d.State = 1
			}
		}
		f.sent = append(f.sent, "fund "+amt.String())
	}
	return []byte{1}, nil
}

func (f *fakeMarket) Get(_ context.Context, addr *address.Address, method string, params ...any) ([]any, error) {
	switch method {
	case "get_market_data":
		return []any{addrSlice(f.me), addrSlice(f.me), big.NewInt(int64(len(f.deals))), big.NewInt(259200)}, nil
	case "get_deal_address":
		return []any{addrSlice(f.deals[params[0].(*big.Int).Int64()].Addr)}, nil
	case "get_deal":
		for _, d := range f.deals {
			if d.Addr.Equals(addr) {
				i := func(v int64) *big.Int { return big.NewInt(v) }
				return []any{addrSlice(f.market), i(int64(d.ID)), i(int64(d.State)), d.Price, i(500), i(d.Deadline), i(259200), i(0),
					d.TermsHash, addrSlice(d.Advertiser), addrSlice(d.Publisher), addrSlice(f.market), nil, nil, nil, i(0), addrSlice(f.me)}, nil
			}
		}
	}
	return nil, nil
}

func TestPlaceOrderCreatesThenPaysOnlyItsOwnDeal(t *testing.T) {
	me := address.MustParseAddr(testOwnerWallet)
	f := &fakeMarket{market: address.MustParseAddr(defaultMarket), me: me}
	// someone else's deal with other terms already sits at id 0
	f.deals = append(f.deals, &dealInfo{ID: 0, Addr: address.NewAddress(0, 0, make([]byte, 32)), Price: big.NewInt(5), TermsHash: big.NewInt(7), Advertiser: f.market, Publisher: f.market})
	terms := `{"channel":-1,"text":"Try @voxelchemybot","post_at":1000,"keep_hours":0}`
	o := mkOrder{Market: defaultMarket, Publisher: testOwnerWallet, Price: "100000000", Deadline: 8200, Terms: terms}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var steps []string
	d, err := placeOrder(ctx, f, f.market, me, o, func(s string) { steps = append(steps, s) })
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte(terms))
	if d.ID != 1 || f.deals[1].State != 1 || f.deals[1].TermsHash.Cmp(new(big.Int).SetBytes(h[:])) != 0 || f.deals[0].State != 0 {
		t.Fatalf("deal %d, states %d/%d", d.ID, f.deals[0].State, f.deals[1].State)
	}
	if strings.Join(f.sent, ",") != "create 0.1,fund 0.1" || len(steps) != 2 {
		t.Fatalf("sent %v steps %v", f.sent, steps)
	}
	all, err := recentDeals(ctx, f, f.market, 30)
	if err != nil || len(all) != 2 || all[0].ID != 1 || all[0].stateName() != "funded" || all[1].stateName() != "created" {
		t.Fatalf("recentDeals %v %v", all, err)
	}
}

func TestMarketAPIClient(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/channels":
			w.Write([]byte(`[{"channel":"@vipermessenger","title":"viper messenger","price":"100000000","wallet":"EQ-w"}]`))
		case "/api/orders":
			json.NewDecoder(r.Body).Decode(&got)
			if got["post_at"].(float64) < 100 {
				w.WriteHeader(400)
				w.Write([]byte(`{"error":"время публикации: от 10 минут"}`))
				return
			}
			w.Write([]byte(`{"id":3,"market":"M","publisher":"EQ-w","price":"100000000","deadline":8200,"terms":"T"}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	chans, err := fetchChannels(ctx, srv.URL)
	if err != nil || len(chans) != 1 || chans[0].Channel != "@vipermessenger" {
		t.Fatalf("%v %v", chans, err)
	}
	if _, err := postOrder(ctx, srv.URL, "@vipermessenger", 1, 0, "x"); err == nil || !strings.Contains(err.Error(), "10 минут") {
		t.Fatalf("want the bot's error, got %v", err)
	}
	o, err := postOrder(ctx, srv.URL, "@vipermessenger", 1000, 0, "Try @voxelchemybot")
	if err != nil || o.ID != 3 || got["text"] != "Try @voxelchemybot" || got["keep_hours"].(float64) != 0 {
		t.Fatalf("%v %v %v", o, err, got)
	}
}
