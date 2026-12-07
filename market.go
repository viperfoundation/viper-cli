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
	defaultMarket    = "EQA-dPTFjMYtXdRrFLPu5__nIwmek0SlkSUS0e2sTYBzPWix" // mainnet market (listings on-chain), owner packetloss.ton

	opCreateDeal  = 0x56d4e001
	opFundDeal    = 0x56d4e01a
	opConfirmDeal = 0x56d4e013
	opDisputeDeal = 0x56d4e015
	opCancelDeal  = 0x56d4e017
)

var (
	createDealGas = tlb.MustFromTON("0.1")  // the advertiser prepays the deal's gas; the unused part comes back
	dealCallValue = tlb.MustFromTON("0.02") // a confirm / cancel / dispute: gas for that one transaction
	dealStates    = []string{"created", "funded", "accepted", "posted", "disputed", "done", "refunded", "cancelled"}
)

// mkListing is a channel on the market: listed by its payout wallet, verified by the bot. Price in nanoTON.
type mkListing struct {
	ChannelID int64
	Wallet    *address.Address
	Price     *big.Int
	Verified  bool
	Username  string
}

// mkTerms is what the deal is for (struct Terms): the bot posts exactly this. PostAt 0 = as soon as accepted;
// KeepHours 0 = permanent.
type mkTerms struct {
	ChannelID int64
	PostAt    int64
	KeepHours int
	Text      string
}

type dealInfo struct {
	ID                    uint64
	Addr                  *address.Address
	State                 int
	Price                 *big.Int
	Deadline, ProofAt     int64
	ReviewSecs            int64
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
	return cell.BeginCell().MustStoreInt(t.ChannelID, 64).MustStoreUInt(uint64(t.PostAt), 32).MustStoreUInt(uint64(t.KeepHours), 16).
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
	t.PostAt, t.KeepHours = int64(at), int(keep)
	ref, err := s.LoadRef()
	if err != nil {
		return t, err
	}
	b, err := ref.LoadBinarySnake()
	t.Text = string(b)
	return t, err
}

func createDealBody(price *big.Int, t mkTerms) *cell.Cell {
	return cell.BeginCell().MustStoreUInt(opCreateDeal, 32).MustStoreUInt(0, 64).
		MustStoreAddr(nil). // jetton minter: none = a TON deal
		MustStoreBigCoins(price).MustStoreRef(termsCell(t)).EndCell()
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
	if len(g) < 18 {
		return dealInfo{}, fmt.Errorf("deal %d: short get_deal", id)
	}
	d := dealInfo{ID: id, Addr: addr}
	ints := []*int64{nil, nil, nil, nil, &d.Deadline, &d.ReviewSecs, &d.ProofAt} // g[1..7]: dealId, state, price, feeBps, deadline, reviewSecs, proofAt
	for i, p := range ints {
		v, err := asInt(g[i+1])
		if err != nil {
			return dealInfo{}, fmt.Errorf("deal %d field %d: %w", id, i+1, err)
		}
		switch i {
		case 1:
			d.State = int(v.Int64())
		case 2:
			d.Price = v
		}
		if p != nil {
			*p = v.Int64()
		}
	}
	if d.TermsHash, err = asInt(g[8]); err != nil {
		return dealInfo{}, err
	}
	if d.Advertiser, err = asAddr(g[9]); err != nil {
		return dealInfo{}, err
	}
	if d.Publisher, err = asAddr(g[10]); err != nil {
		return dealInfo{}, err
	}
	if c, ok := g[17].(*cell.Cell); ok {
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
func placeOrder(ctx context.Context, mc marketChain, market, me *address.Address, price *big.Int, terms mkTerms, step func(string)) (dealInfo, error) {
	n0, err := nextDealID(ctx, mc, market)
	if err != nil {
		return dealInfo{}, err
	}
	step("creating the deal (0.1 TON gas)…")
	if _, err := mc.SendBody(ctx, market, createDealGas, createDealBody(price, terms)); err != nil {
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
