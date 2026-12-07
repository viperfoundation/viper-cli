package main

// Marketplace: buy a post in a Telegram channel through the ad escrow on TON (contracts in the viper-coin repo).
// Everything is read from the contracts, there is no server: the channels are the market's verified listings
// (get_listings), and the order's terms (channel, time, hours, text) go into the deal itself. The deal is created
// and paid from this wallet: CreateDeal to the market (0.1 TON, the deal's gas for every step; what is not used
// comes back when it closes), then FundDeal to the new deal (the price). The bot (@vipermarketplacebot) posts the
// deal's text at its time, proves it on-chain and the channel is paid after the 3-day review window.

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"time"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
	"github.com/xssnick/tonutils-go/ton/wallet"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

const (
	defaultMarket    = "EQDQylIfbR1Tcf6OZCcNVfDTSbeL_2Q-7TquELBz_8Z-Ps8b" // mainnet market (listings on-chain), owner packetloss.ton

	opCreateDeal    = 0x56d4e001
	opPostCampaign  = 0x56d4e009
	opCloseCampaign = 0x56d4e00a
	opMakeOffer     = 0x56d4e00b
	opFundDeal    = 0x56d4e01a
	opConfirmDeal = 0x56d4e013
	opClaimDeal   = 0x56d4e014
	opDisputeDeal = 0x56d4e015
	opCancelDeal  = 0x56d4e017
)

var (
	createDealGas = tlb.MustFromTON("0.1")  // the advertiser prepays the deal's gas; the unused part comes back
	dealCallValue = tlb.MustFromTON("0.02") // a confirm / cancel / dispute: gas for that one transaction
	dealStates    = []string{"created", "funded", "accepted", "live", "disputed", "done", "refunded", "cancelled"}
	withdrawValue = tlb.MustFromTON("0.05") // a channel's withdrawal: 0.02 is its gas, the rest comes back
)

// mkListing is a channel on the market: listed by its payout wallet, verified by the bot. Price in nanoTON.
type mkListing struct {
	ChannelID int64
	Wallet    *address.Address
	Price     *big.Int
	Fixed     bool // false: Price is the asking price, I may offer my own (the channel accepts the deal or not)
	Verified  bool
	Username  string
}

// mkCampaign: an advertiser looking for channels; channels answer with offers (Telegram bot: /offer).
type mkCampaign struct {
	ID         uint32
	Advertiser *address.Address
	About      string
}

// mkOffer: a channel's offer to a campaign: Price per hour, for Hours.
type mkOffer struct {
	ID, CampaignID uint32
	ChannelID      int64
	Price          *big.Int
	Hours      int
}

// mkTerms is what the deal is for (struct Terms): the bot posts exactly this. PostAt 0 = as soon as accepted;
// Hours 1..720: the price is a rate per hour times Hours, earned by the channel hour by hour.
type mkTerms struct {
	ChannelID int64
	PostAt    int64
	Hours int
	Text      string
}

type dealInfo struct {
	ID                    uint64
	Addr                  *address.Address
	State                 int
	Price                 *big.Int
	Deadline, ProofAt     int64
	EndsAt                int64    // 0 until posted
	Paid, Accrued         *big.Int // paid out so far; earned by now (Accrued - Paid can be withdrawn)
	TermsHash             *big.Int
	Terms                 mkTerms
	Advertiser, Publisher *address.Address
	Proof                 string // the post's t.me link once the bot proved it
}

func (d dealInfo) stateName() string {
	if d.State >= 0 && d.State < len(dealStates) {
		return dealStates[d.State]
	}
	return fmt.Sprint(d.State)
}

// marketChain: getters and transfers with a body. liteChain (wallet.go) is the real one; tests use a fake.
type marketChain interface {
	SendBody(ctx context.Context, to *address.Address, amount tlb.Coins, body *cell.Cell) ([]byte, error)
	Get(ctx context.Context, addr *address.Address, method string, params ...any) ([]any, error)
}

func (l *liteChain) SendBody(ctx context.Context, to *address.Address, amount tlb.Coins, body *cell.Cell) ([]byte, error) {
	msg := wallet.SimpleMessage(to, amount, body)
	msg.InternalMessage.Bounce = true // a contract that rejects the message returns the TON
	return l.w.SendManyWaitTxHash(ctx, []*wallet.Message{msg})
}

func (l *liteChain) Get(ctx context.Context, addr *address.Address, method string, params ...any) ([]any, error) {
	blk, err := l.api.CurrentMasterchainInfo(ctx)
	if err != nil {
		return nil, err
	}
	res, err := l.api.WaitForBlock(blk.SeqNo).RunGetMethod(ctx, blk, addr, method, params...)
	if err != nil {
		return nil, err
	}
	return res.AsTuple(), nil
}

func (w *walletCtl) marketChain(ctx context.Context) (marketChain, error) {
	if w.mconnect != nil {
		return w.mconnect(ctx)
	}
	ch, err := w.connect(ctx)
	if err != nil {
		return nil, err
	}
	mc, ok := ch.(marketChain)
	if !ok {
		return nil, errors.New("this wallet connection cannot call contracts")
	}
	return mc, nil
}

// --- message bodies (layouts as in contracts/market/common.tolk) ---

func termsCell(t mkTerms) *cell.Cell {
	return cell.BeginCell().MustStoreInt(t.ChannelID, 64).MustStoreUInt(uint64(t.PostAt), 32).MustStoreUInt(uint64(t.Hours), 16).
		MustStoreRef(snake([]byte(t.Text))).EndCell()
}

// snake: 127 bytes a cell, the rest in a ref chain, as the TS wrappers split it (so the terms hash matches).
func snake(b []byte) *cell.Cell {
	n := min(len(b), 127)
	c := cell.BeginCell().MustStoreSlice(b[:n], uint(n*8))
	if n < len(b) {
		c.MustStoreRef(snake(b[n:]))
	}
	return c.EndCell()
}

func readTerms(c *cell.Cell) (mkTerms, error) {
	s, err := c.BeginParse()
	if err != nil {
		return mkTerms{}, err
	}
	var t mkTerms
	if t.ChannelID, err = s.LoadInt(64); err != nil {
		return t, err
	}
	at, _ := s.LoadUInt(32)
	keep, _ := s.LoadUInt(16)
	t.PostAt, t.Hours = int64(at), int(keep)
	ref, err := s.LoadRef()
	if err != nil {
		return t, err
	}
	b, err := ref.LoadBinarySnake()
	t.Text = string(b)
	return t, err
}

// offerID 0: an order at the channel's price (or my price, if the channel is open to offers).
func createDealBody(price *big.Int, t mkTerms, offerID uint32) *cell.Cell {
	return cell.BeginCell().MustStoreUInt(opCreateDeal, 32).MustStoreUInt(0, 64).
		MustStoreAddr(nil). // jetton minter: none = a TON deal
		MustStoreBigCoins(price).MustStoreRef(termsCell(t)).MustStoreUInt(uint64(offerID), 32).EndCell()
}

func campaignBody(about string) *cell.Cell {
	return cell.BeginCell().MustStoreUInt(opPostCampaign, 32).MustStoreUInt(0, 64).MustStoreRef(snake([]byte(about))).EndCell()
}

func closeCampaignBody(id uint32) *cell.Cell {
	return cell.BeginCell().MustStoreUInt(opCloseCampaign, 32).MustStoreUInt(0, 64).MustStoreUInt(uint64(id), 32).EndCell()
}

// makeOfferBody: my channel's offer to a campaign: rate per hour for hours (MakeOffer).
func makeOfferBody(campaignID uint32, channelID int64, rate *big.Int, hours int) *cell.Cell {
	return cell.BeginCell().MustStoreUInt(opMakeOffer, 32).MustStoreUInt(0, 64).MustStoreUInt(uint64(campaignID), 32).
		MustStoreInt(channelID, 64).MustStoreBigCoins(rate).MustStoreUInt(uint64(hours), 16).EndCell()
}

func dealOpBody(op uint64) *cell.Cell {
	return cell.BeginCell().MustStoreUInt(op, 32).MustStoreUInt(0, 64).EndCell()
}

// --- reading deals ---

func asInt(v any) (*big.Int, error) {
	if i, ok := v.(*big.Int); ok {
		return i, nil
	}
	return nil, fmt.Errorf("want an int, got %T", v)
}

func asAddr(v any) (*address.Address, error) {
	s, ok := v.(*cell.Slice)
	if !ok {
		return nil, fmt.Errorf("want an address, got %T", v)
	}
	return s.LoadAddr()
}

func nextDealID(ctx context.Context, mc marketChain, market *address.Address) (uint64, error) {
	t, err := mc.Get(ctx, market, "get_market_data")
	if err != nil {
		return 0, err
	}
	if len(t) < 3 {
		return 0, errors.New("get_market_data: short result")
	}
	n, err := asInt(t[2])
	if err != nil {
		return 0, err
	}
	return n.Uint64(), nil
}

func readDeal(ctx context.Context, mc marketChain, market *address.Address, id uint64) (dealInfo, error) {
	t, err := mc.Get(ctx, market, "get_deal_address", new(big.Int).SetUint64(id))
	if err != nil || len(t) < 1 {
		return dealInfo{}, fmt.Errorf("deal %d address: %v", id, err)
	}
	addr, err := asAddr(t[0])
	if err != nil {
		return dealInfo{}, err
	}
	g, err := mc.Get(ctx, addr, "get_deal")
	if err != nil {
		return dealInfo{}, fmt.Errorf("deal %d: %w", id, err)
	}
	if len(g) < 17 {
		return dealInfo{}, fmt.Errorf("deal %d: short get_deal", id)
	}
	// market, dealId, state, price, feeBps, deadline, proofAt, endsAt, paid, accrued, termsHash, advertiser,
	// publisher, owner, proof, poster, terms
	d := dealInfo{ID: id, Addr: addr}
	var ints [11]*big.Int
	for i := 1; i <= 10; i++ {
		if ints[i], err = asInt(g[i]); err != nil {
			return dealInfo{}, fmt.Errorf("deal %d field %d: %w", id, i, err)
		}
	}
	d.State, d.Price = int(ints[2].Int64()), ints[3]
	d.Deadline, d.ProofAt, d.EndsAt = ints[5].Int64(), ints[6].Int64(), ints[7].Int64()
	d.Paid, d.Accrued, d.TermsHash = ints[8], ints[9], ints[10]
	if d.Advertiser, err = asAddr(g[11]); err != nil {
		return dealInfo{}, err
	}
	if d.Publisher, err = asAddr(g[12]); err != nil {
		return dealInfo{}, err
	}
	if c, ok := g[16].(*cell.Cell); ok {
		if d.Terms, err = readTerms(c); err != nil {
			return dealInfo{}, fmt.Errorf("deal %d terms: %w", id, err)
		}
	}
	if c, ok := g[14].(*cell.Cell); ok {
		if sl, err := c.BeginParse(); err == nil {
			if b, err := sl.LoadBinarySnake(); err == nil {
				d.Proof = string(b)
			}
		}
	}
	return d, nil
}

// fetchListings: the market's channels, verified or not (get_listings: channel id -> Listing).
func fetchListings(ctx context.Context, mc marketChain, market *address.Address) ([]mkListing, error) {
	t, err := mc.Get(ctx, market, "get_listings")
	if err != nil {
		return nil, err
	}
	if len(t) < 1 {
		return nil, errors.New("get_listings: short result")
	}
	c, ok := t[0].(*cell.Cell)
	if !ok {
		return nil, nil // an empty map is a null
	}
	s, err := c.BeginParse()
	if err != nil {
		return nil, err
	}
	kvs, err := s.ToDict(64)
	if err != nil {
		return nil, err
	}
	all, err := kvs.LoadAll()
	if err != nil {
		return nil, err
	}
	var out []mkListing
	for _, kv := range all {
		id, err := kv.Key.LoadInt(64)
		if err != nil {
			return nil, err
		}
		ref, err := kv.Value.LoadRef()
		if err != nil {
			return nil, err
		}
		l := mkListing{ChannelID: id}
		if l.Wallet, err = ref.LoadAddr(); err != nil {
			return nil, err
		}
		if l.Price, err = ref.LoadBigCoins(); err != nil {
			return nil, err
		}
		if l.Fixed, err = ref.LoadBoolBit(); err != nil {
			return nil, err
		}
		if l.Verified, err = ref.LoadBoolBit(); err != nil {
			return nil, err
		}
		u, err := ref.LoadRef()
		if err != nil {
			return nil, err
		}
		b, err := u.LoadBinarySnake()
		if err != nil {
			return nil, err
		}
		l.Username = string(b)
		out = append(out, l)
	}
	return out, nil
}

// fetchBoard: open campaigns and the offers to them (get_board: nextId, campaigns, offers).
func fetchBoard(ctx context.Context, mc marketChain, market *address.Address) ([]mkCampaign, []mkOffer, error) {
	t, err := mc.Get(ctx, market, "get_board")
	if err != nil {
		return nil, nil, err
	}
	if len(t) < 3 {
		return nil, nil, errors.New("get_board: short result")
	}
	entries := func(v any) ([]cell.DictKV, error) {
		c, ok := v.(*cell.Cell)
		if !ok {
			return nil, nil // an empty map is a null
		}
		s, err := c.BeginParse()
		if err != nil {
			return nil, err
		}
		d, err := s.ToDict(32)
		if err != nil {
			return nil, err
		}
		return d.LoadAll()
	}
	var cs []mkCampaign
	var os []mkOffer
	kvs, err := entries(t[1])
	if err != nil {
		return nil, nil, err
	}
	for _, kv := range kvs {
		id, _ := kv.Key.LoadUInt(32)
		r, err := kv.Value.LoadRef()
		if err != nil {
			return nil, nil, err
		}
		c := mkCampaign{ID: uint32(id)}
		if c.Advertiser, err = r.LoadAddr(); err != nil {
			return nil, nil, err
		}
		a, err := r.LoadRef()
		if err != nil {
			return nil, nil, err
		}
		b, err := a.LoadBinarySnake()
		if err != nil {
			return nil, nil, err
		}
		c.About = string(b)
		cs = append(cs, c)
	}
	if kvs, err = entries(t[2]); err != nil {
		return nil, nil, err
	}
	for _, kv := range kvs {
		id, _ := kv.Key.LoadUInt(32)
		r, err := kv.Value.LoadRef()
		if err != nil {
			return nil, nil, err
		}
		o := mkOffer{ID: uint32(id)}
		cid, err := r.LoadUInt(32)
		if err != nil {
			return nil, nil, err
		}
		o.CampaignID = uint32(cid)
		if o.ChannelID, err = r.LoadInt(64); err != nil {
			return nil, nil, err
		}
		if o.Price, err = r.LoadBigCoins(); err != nil {
			return nil, nil, err
		}
		k, err := r.LoadUInt(16)
		if err != nil {
			return nil, nil, err
		}
		o.Hours = int(k)
		os = append(os, o)
	}
	return cs, os, nil
}

// tonFeeBps: the market's current fee for new TON deals, in basis points (500 = 5%); -1 = TON not accepted.
// A running deal keeps the fee it was created with.
func tonFeeBps(ctx context.Context, mc marketChain, market *address.Address) (int, error) {
	t, err := mc.Get(ctx, market, "get_fee_bps", nil) // nil = TON
	if err != nil {
		return 0, err
	}
	if len(t) < 1 {
		return 0, errors.New("get_fee_bps: short result")
	}
	v, err := asInt(t[0])
	if err != nil {
		return 0, err
	}
	return int(v.Int64()), nil
}

func feeText(bps int) string {
	if bps < 0 {
		return "TON not accepted"
	}
	return strconv.FormatFloat(float64(bps)/100, 'f', -1, 64) + "%"
}

// recentDeals: the market's latest `last` deals, read from the contracts. Newest first.
func recentDeals(ctx context.Context, mc marketChain, market *address.Address, last uint64) ([]dealInfo, error) {
	n, err := nextDealID(ctx, mc, market)
	if err != nil {
		return nil, err
	}
	var out []dealInfo
	for id := n; id > 0 && n-id < last; id-- {
		d, err := readDeal(ctx, mc, market, id-1)
		if err != nil {
			return out, err
		}
		out = append(out, d)
	}
	return out, nil
}

// placeOrder creates the deal and pays it: two transactions from this wallet. The new deal is found by its
// terms and advertiser, so a deal someone else created at the same moment is never paid. The market itself
// refuses a channel without a verified listing or a price other than the listed one.
func placeOrder(ctx context.Context, mc marketChain, market, me *address.Address, price *big.Int, terms mkTerms, offerID uint32, step func(string)) (dealInfo, error) {
	n0, err := nextDealID(ctx, mc, market)
	if err != nil {
		return dealInfo{}, err
	}
	step("creating the deal (0.1 TON gas)…")
	if _, err := mc.SendBody(ctx, market, createDealGas, createDealBody(price, terms, offerID)); err != nil {
		return dealInfo{}, fmt.Errorf("create: %w", err)
	}
	want := new(big.Int).SetBytes(termsCell(terms).Hash())
	var deal dealInfo
	for found := false; !found; {
		n, err := nextDealID(ctx, mc, market)
		if err == nil {
			for id := n0; id < n && !found; id++ {
				if d, err := readDeal(ctx, mc, market, id); err == nil && d.TermsHash.Cmp(want) == 0 && d.Advertiser.Equals(me) {
					deal, found = d, true
				}
			}
		}
		if found {
			break
		}
		select {
		case <-ctx.Done():
			return dealInfo{}, errors.New("the deal did not appear on-chain in time; the 0.1 TON is in the market's deal or returned. Refresh the Market tab")
		case <-time.After(3 * time.Second):
		}
	}
	step(fmt.Sprintf("paying deal #%d (%s TON)…", deal.ID, tlb.FromNanoTON(price).String()))
	if _, err := mc.SendBody(ctx, deal.Addr, tlb.FromNanoTON(price), dealOpBody(opFundDeal)); err != nil {
		return deal, fmt.Errorf("pay: %w (the deal exists unpaid; cancel it in the Market tab to get the gas back)", err)
	}
	deal.State = 1
	return deal, nil
}
