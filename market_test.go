package main

import (
	"context"
	"encoding/hex"
	"math/big"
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
	terms := mkTerms{ChannelID: -1003315249355, PostAt: 1799992800, Hours: 0, Text: "Try @voxelchemybot"}
	for name, c := range map[string]*cell.Cell{
		"89a931a682770594255262cdbec91ffe843a69b65520a596c2f0dfcaf84a1da2": termsCell(terms),
		"d186928b6bd4d2ee27bd3c7f256ab8a0cb094a4f2fc63f5596a03307ecafaf51": createDealBody(big.NewInt(100000000), terms, 0),
		"b5a4d2055764b7f29c123ff948d0dce511a290504899ea39f701ecd72485ef60": createDealBody(big.NewInt(500000000), terms, 2),
		"1c6c4ba5caa4b99a3cdee8ee86c1c40d0ac7bf7a7345457675c0f8867011f6ea": campaignBody("@voxelchemybot - alchemy game bot"),
		"a691b9ad22faa67685f81de62d8ec7ea48dd7ee25fbde27fd433b7b467ee0fe5": closeCampaignBody(1),
		"539134feec6541bea0b77101c4eaafccf1e5d2087ee6f6da25f48e65fdb82978": termsCell(mkTerms{ChannelID: -1003315249355, PostAt: 1799992800, Text: strings.Repeat("x", 300)}),
		"f59d307e061ee5744ad54cb0c4c665be990bec41c5885933b173da617520609b": dealOpBody(opFundDeal),
		"db6d6acf3e7286717a614a6b75f882bc5c4216126f41b21035d57f0e478cbd26": dealOpBody(opCancelDeal),
		"b88faafa6fdb082c5b48090c45526170492fea1b175175d280c84e2918e1a2ec": makeOfferBody(1, -1003315249355, big.NewInt(10000000), 1),
	} {
		if got := hex.EncodeToString(c.Hash()); got != name {
			t.Fatalf("hash %s, want %s", got, name)
		}
	}
	long := mkTerms{ChannelID: -5, PostAt: 7, Hours: 48, Text: strings.Repeat("пост ", 100)}
	if back, err := readTerms(termsCell(long)); err != nil || back != long {
		t.Fatalf("terms round trip: %+v %v", back, err)
	}
}

// fakeMarket: the market and its deals as the getters show them, moved by the bodies placeOrder sends.
type fakeMarket struct {
	market, me *address.Address
	listings   []mkListing
	campaigns  []mkCampaign
	offers     []mkOffer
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
		s.MustLoadAddr()
		price := s.MustLoadBigCoins()
		terms, _ := readTerms(s.MustLoadRef().MustToCell())
		offerID := uint32(s.MustLoadUInt(32))
		var pub *address.Address
		for _, l := range f.listings { // as the market: a verified listing; its price if fixed, or an offer's
			if l.ChannelID != terms.ChannelID || !l.Verified {
				continue
			}
			if offerID != 0 {
				for k, o := range f.offers {
					if o.ID == offerID && o.ChannelID == terms.ChannelID && rateTimes(o.Price, o.Hours).Cmp(price) == 0 && o.Hours == terms.Hours {
						pub, f.offers = l.Wallet, append(f.offers[:k:k], f.offers[k+1:]...)
						break
					}
				}
			} else if !l.Fixed || rateTimes(l.Price, terms.Hours).Cmp(price) == 0 {
				pub = l.Wallet
			}
		}
		if pub == nil {
			f.sent = append(f.sent, "bounced")
			return []byte{1}, nil
		}
		id := uint64(len(f.deals))
		addr := address.NewAddress(0, 0, append(make([]byte, 31), byte(id+1)))
		f.deals = append(f.deals, &dealInfo{ID: id, Addr: addr, Price: price, Terms: terms, TermsHash: new(big.Int).SetBytes(termsCell(terms).Hash()), Advertiser: f.me, Publisher: pub})
		f.sent = append(f.sent, "create "+amt.String())
	case to.Equals(f.market) && op == opPostCampaign:
		b, _ := s.MustLoadRef().LoadBinarySnake()
		f.campaigns = append(f.campaigns, mkCampaign{ID: uint32(len(f.campaigns) + len(f.offers) + 1), Advertiser: f.me, About: string(b)})
		f.sent = append(f.sent, "campaign "+amt.String())
	case to.Equals(f.market) && op == opMakeOffer:
		cid, chID := uint32(s.MustLoadUInt(32)), s.MustLoadInt(64)
		rate, hours := s.MustLoadBigCoins(), int(s.MustLoadUInt(16))
		f.offers = append(f.offers, mkOffer{ID: uint32(len(f.campaigns) + len(f.offers) + 1), CampaignID: cid, ChannelID: chID, Price: rate, Hours: hours})
		f.sent = append(f.sent, "offer "+amt.String())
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
	case "get_fee_bps":
		return []any{big.NewInt(500)}, nil
	case "get_listings":
		if len(f.listings) == 0 {
			return []any{nil}, nil
		}
		d := cell.NewDict(64)
		for _, l := range f.listings {
			v := cell.BeginCell().MustStoreAddr(l.Wallet).MustStoreBigCoins(l.Price).MustStoreBoolBit(l.Fixed).MustStoreBoolBit(l.Verified).
				MustStoreRef(cell.BeginCell().MustStoreBinarySnake([]byte(l.Username)).EndCell()).EndCell()
			d.SetIntKey(big.NewInt(l.ChannelID), cell.BeginCell().MustStoreRef(v).EndCell())
		}
		return []any{d.AsCell()}, nil
	case "get_board":
		dict := func(n int, v func(i int) (uint32, *cell.Cell)) any {
			if n == 0 {
				return nil
			}
			d := cell.NewDict(32)
			for i := 0; i < n; i++ {
				id, c := v(i)
				d.SetIntKey(big.NewInt(int64(id)), cell.BeginCell().MustStoreRef(c).EndCell())
			}
			return d.AsCell()
		}
		return []any{big.NewInt(1), dict(len(f.campaigns), func(i int) (uint32, *cell.Cell) {
			c := f.campaigns[i]
			return c.ID, cell.BeginCell().MustStoreAddr(c.Advertiser).MustStoreRef(snake([]byte(c.About))).EndCell()
		}), dict(len(f.offers), func(i int) (uint32, *cell.Cell) {
			o := f.offers[i]
			return o.ID, cell.BeginCell().MustStoreUInt(uint64(o.CampaignID), 32).MustStoreInt(o.ChannelID, 64).MustStoreBigCoins(o.Price).MustStoreUInt(uint64(o.Hours), 16).EndCell()
		})}, nil
	case "get_deal_address":
		return []any{addrSlice(f.deals[params[0].(*big.Int).Int64()].Addr)}, nil
	case "get_deal":
		for _, d := range f.deals {
			if d.Addr.Equals(addr) {
				i := func(v int64) *big.Int { return big.NewInt(v) }
				z := func(v *big.Int) *big.Int {
					if v == nil {
						return i(0)
					}
					return v
				}
				var proof any
				if d.Proof != "" {
					proof = snake([]byte(d.Proof))
				}
				return []any{addrSlice(f.market), i(int64(d.ID)), i(int64(d.State)), d.Price, i(500), i(d.Deadline), i(d.ProofAt), i(d.EndsAt),
					z(d.Paid), z(d.Accrued), d.TermsHash, addrSlice(d.Advertiser), addrSlice(d.Publisher), addrSlice(f.market), proof, addrSlice(f.me), termsCell(d.Terms)}, nil
			}
		}
	}
	return nil, nil
}

func TestPlaceOrderCreatesThenPaysOnlyItsOwnDeal(t *testing.T) {
	me := address.MustParseAddr(testOwnerWallet)
	f := &fakeMarket{market: address.MustParseAddr(defaultMarket), me: me}
	f.listings = []mkListing{
		{ChannelID: -1, Wallet: me, Price: big.NewInt(100000000), Fixed: true, Verified: true, Username: "vipermessenger"},
		{ChannelID: -2, Wallet: me, Price: big.NewInt(1), Username: "unchecked"},
	}
	// someone else's deal with other terms already sits at id 0
	f.deals = append(f.deals, &dealInfo{ID: 0, Addr: address.NewAddress(0, 0, make([]byte, 32)), Price: big.NewInt(5), TermsHash: big.NewInt(7), Advertiser: f.market, Publisher: f.market})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ls, err := fetchListings(ctx, f, f.market)
	if err != nil || len(ls) != 2 || ls[0].ChannelID != -2 && ls[1].ChannelID != -2 {
		t.Fatalf("listings %+v %v", ls, err)
	}
	terms := mkTerms{ChannelID: -1, PostAt: 0, Hours: 1, Text: "Try @voxelchemybot"}
	var steps []string
	d, err := placeOrder(ctx, f, f.market, me, big.NewInt(100000000), terms, 0, func(s string) { steps = append(steps, s) })
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != 1 || f.deals[1].State != 1 || f.deals[0].State != 0 || !f.deals[1].Publisher.Equals(me) {
		t.Fatalf("deal %d, states %d/%d", d.ID, f.deals[0].State, f.deals[1].State)
	}
	if strings.Join(f.sent, ",") != "create 0.1,fund 0.1" || len(steps) != 2 {
		t.Fatalf("sent %v steps %v", f.sent, steps)
	}
	all, err := recentDeals(ctx, f, f.market, 30)
	f.deals[1].Deadline, f.deals[1].ProofAt = 1800007200, 1800000000
	f.deals[1].EndsAt, f.deals[1].Paid, f.deals[1].Accrued, f.deals[1].Proof = 1800086400, big.NewInt(3), big.NewInt(5), "https://t.me/c/9"
	if d, err := readDeal(ctx, f, f.market, 1); err != nil || d.Deadline != 1800007200 || d.ProofAt != 1800000000 || d.EndsAt != 1800086400 ||
		d.Paid.Int64() != 3 || d.Accrued.Int64() != 5 || d.Proof != "https://t.me/c/9" || d.Terms != terms {
		t.Fatalf("times read off by a field: %+v %v", d, err)
	}
	if err != nil || len(all) != 2 || all[0].ID != 1 || all[0].stateName() != "funded" || all[0].Terms != terms || all[1].stateName() != "created" {
		t.Fatalf("recentDeals %v %v", all, err)
	}
}
