package main

// Marketplace: buy a post in a Telegram channel through the ad escrow on TON (contracts in the viper-coin repo).
// The catalogue and the order terms come from the marketplace bot's API (@vipermarketplacebot); the deal itself is
// created and paid from this wallet: CreateDeal to the market (0.1 TON, the deal's gas for every step; what is
// not used comes back when it closes), then FundDeal to the new deal (the price). The bot posts at the time,
// proves it on-chain and the channel is paid after the 3-day review window.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
	"github.com/xssnick/tonutils-go/ton/wallet"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

const (
	defaultMarket    = "EQAhRfy_ouV56an2VrnhdMDl0ZWJEdWf3Yet3l5v42jRLq1M" // mainnet market, owner packetloss.ton
	defaultMarketAPI = "http://127.0.0.1:8787"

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

// mkChannel is one listing of the bot's catalogue. Price in nanoTON.
type mkChannel struct {
	Channel string `json:"channel"`
	Title   string `json:"title"`
	Price   string `json:"price"`
	Wallet  string `json:"wallet"`
}

// mkOrder is what the bot registered: the terms whose sha256 goes on-chain, and the deal's parameters.
type mkOrder struct {
	ID        int    `json:"id"`
	Market    string `json:"market"`
	Publisher string `json:"publisher"`
	Price     string `json:"price"`
	Deadline  int64  `json:"deadline"`
	Terms     string `json:"terms"`
}

type dealInfo struct {
	ID                    uint64
	Addr                  *address.Address
	State                 int
	Price                 *big.Int
	Deadline, ProofAt     int64
	ReviewSecs            int64
	TermsHash             *big.Int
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

// --- the bot's API ---

func mkHTTP(ctx context.Context, method, url string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("marketplace bot not reachable (%s): %w", url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("marketplace: HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(raw, out)
}

func fetchChannels(ctx context.Context, api string) ([]mkChannel, error) {
	var out []mkChannel
	return out, mkHTTP(ctx, "GET", strings.TrimRight(api, "/")+"/api/channels", nil, &out)
}

func postOrder(ctx context.Context, api, channel string, postAt int64, keepHours int, text string) (mkOrder, error) {
	var o mkOrder
	err := mkHTTP(ctx, "POST", strings.TrimRight(api, "/")+"/api/orders",
		map[string]any{"channel": channel, "post_at": postAt, "keep_hours": keepHours, "text": text}, &o)
	return o, err
}

// checkOrder: the bot is not trusted with money. The deal goes to our market, to the channel's listed wallet, for
// its listed price, and the terms (whose hash goes on-chain) say exactly what we asked to post. postAt 0 = post
// now: the bot records the moment of the order, which must be within 10 minutes of ours.
func checkOrder(o mkOrder, ch mkChannel, market string, postAt int64, keepHours int, text string, now int64) error {
	if o.Market != market {
		return fmt.Errorf("the bot named market %s, expected %s", o.Market, market)
	}
	if o.Publisher != ch.Wallet || o.Price != ch.Price {
		return errors.New("the order's wallet or price differs from the listing")
	}
	var t struct {
		Text      string `json:"text"`
		PostAt    int64  `json:"post_at"`
		KeepHours int    `json:"keep_hours"`
	}
	if err := json.Unmarshal([]byte(o.Terms), &t); err != nil || t.Text != text || t.KeepHours != keepHours {
		return errors.New("the order's terms differ from what you wrote")
	}
	if postAt == 0 && (t.PostAt < now-600 || t.PostAt > now+600) || postAt != 0 && t.PostAt != postAt {
		return errors.New("the order's time differs from what you asked")
	}
	if o.Deadline <= t.PostAt || o.Deadline > t.PostAt+86400 {
		return errors.New("the order's deadline is off")
	}
	return nil
}

// --- message bodies (layouts as in contracts/market/common.tolk) ---

func createDealBody(publisher *address.Address, price *big.Int, deadline uint32, terms string) *cell.Cell {
	h := sha256.Sum256([]byte(terms))
	return cell.BeginCell().MustStoreUInt(opCreateDeal, 32).MustStoreUInt(0, 64).MustStoreAddr(publisher).
		MustStoreAddr(nil). // jetton minter: none = a TON deal
		MustStoreBigCoins(price).MustStoreUInt(uint64(deadline), 32).MustStoreSlice(h[:], 256).EndCell()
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
	d := dealInfo{ID: id, Addr: addr}
	ints := []*int64{nil, nil, nil, nil, nil, &d.Deadline, &d.ReviewSecs, &d.ProofAt}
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
	if c, ok := g[14].(*cell.Cell); ok {
		if sl, err := c.BeginParse(); err == nil {
			if b, err := sl.LoadBinarySnake(); err == nil {
				d.Proof = string(b)
			}
		}
	}
	return d, nil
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
// terms hash and advertiser, so a deal someone else created at the same moment is never paid.
func placeOrder(ctx context.Context, mc marketChain, market, me *address.Address, o mkOrder, step func(string)) (dealInfo, error) {
	pub, err := address.ParseAddr(o.Publisher)
	if err != nil {
		return dealInfo{}, fmt.Errorf("publisher: %w", err)
	}
	price, ok := new(big.Int).SetString(o.Price, 10)
	if !ok || price.Sign() <= 0 {
		return dealInfo{}, fmt.Errorf("bad price %q", o.Price)
	}
	n0, err := nextDealID(ctx, mc, market)
	if err != nil {
		return dealInfo{}, err
	}
	step("creating the deal (0.1 TON gas)…")
	if _, err := mc.SendBody(ctx, market, createDealGas, createDealBody(pub, price, uint32(o.Deadline), o.Terms)); err != nil {
		return dealInfo{}, fmt.Errorf("create: %w", err)
	}
	h := sha256.Sum256([]byte(o.Terms))
	want := new(big.Int).SetBytes(h[:])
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
