package main

// The Market tab: the ad marketplace, all read from the contracts (no server).
//   Channels: Enter opens the order form (post text, time in Moscow time, how long it stays; the price is the
//     channel's, or my own if the channel takes offers).
//   My campaigns: n posts one (what is advertised + a draft post kept on this machine); channels answer with offers
//     (Telegram: /offer). Enter on an offer opens the form with the draft, which I may rewrite; the offer's price
//     and hours are fixed. d closes a campaign of mine.
//   Orders: every recent deal; x cancels one of mine that can still be cancelled.
// `y` is the only key that sends anything; r refreshes.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

const msk = 3 * time.Hour

var campaignGas = tlb.MustFromTON("0.03") // a campaign or its close: gas for one message, the rest comes back

type mktState int

const (
	mkList mktState = iota
	mkForm
	mkConfirm
)

type mkFormKind int

const (
	formOrder    mkFormKind = iota // a channel at its price (or mine, if it takes offers)
	formOffer                      // a channel's offer to my campaign
	formCampaign                   // a new campaign
	formMakeOffer                  // my channel's offer to a campaign
)

type mkField struct {
	label  string
	in     textinput.Model
	locked bool // shown, not editable
}

// One selectable line of the list.
type mkRowKind int

const (
	rowChan mkRowKind = iota
	rowCampaign
	rowOffer
	rowDeal
)

type mkRow struct {
	kind mkRowKind
	i    int
}

type marketWin struct {
	state       mktState
	chans       []mkListing // verified listings only
	campaigns   []mkCampaign
	offers      []mkOffer
	deals       []dealInfo
	feeBps      int // the market's fee for new deals, read from the contract
	sel         int // over rows()
	form        mkFormKind
	fields      []mkField
	field       int
	target      mkRow // what the form is for
	prompt      string
	do          func() tea.Cmd // runs only after `y`
	msg         string
	msgErr      bool
	loading     bool
	busy        bool
	initialised bool
	gen         int // the latest load; only its poll tick refreshes
}

type mktLoadedMsg struct {
	chans     []mkListing
	campaigns []mkCampaign
	offers    []mkOffer
	deals     []dealInfo
	err       error
	feeBps    int
}
type mktDoneMsg struct {
	what string
	err  error
}
type mktStepMsg string
type mktTickMsg int // a poll scheduled by load number gen; older ones are dropped

var marketPoll = 30 * time.Second // 0 = no polling (tests)

func newMarketWin() marketWin { return marketWin{initialised: true} }

func mkInput(ph, val string, n int) textinput.Model {
	t := textinput.New()
	t.Placeholder, t.Prompt, t.CharLimit = ph, "", n
	t.SetValue(val)
	return t
}

func (m *tuiModel) openMarket() tea.Cmd {
	m.tab, m.ov = tabMarket, ovNone
	if !m.mkt.initialised {
		m.mkt = newMarketWin()
	}
	m.mkt.state = mkList
	return m.refreshMarket()
}

func (m *tuiModel) refreshMarket() tea.Cmd {
	if m.wallet == nil {
		return nil
	}
	m.mkt.loading = true
	w := m.wallet
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		mc, err := w.marketChain(ctx)
		if err != nil {
			return mktLoadedMsg{err: err}
		}
		market := address.MustParseAddr(defaultMarket)
		all, cerr := fetchListings(ctx, mc, market)
		if cerr != nil && strings.Contains(cerr.Error(), "not initialized") { // one clear line instead of every getter failing
			return mktLoadedMsg{err: fmt.Errorf(tr("the market contract %s is not deployed yet"), middle(defaultMarket, 6, 4))}
		}
		var chans []mkListing
		for _, l := range all {
			if l.Verified { // the bot checked in Telegram that the wallet's owner runs the channel
				chans = append(chans, l)
			}
		}
		fee, ferr := tonFeeBps(ctx, mc, market)
		cs, os, berr := fetchBoard(ctx, mc, market)
		deals, err := recentDeals(ctx, mc, market, 30)
		return mktLoadedMsg{chans, cs, os, deals, errors.Join(cerr, ferr, berr, err), fee}
	}
}

// rows: channels, then campaigns (mine each followed by its offers), then the orders.
func (w marketWin) rows(me *address.Address) []mkRow {
	var r []mkRow
	for i := range w.chans {
		r = append(r, mkRow{rowChan, i})
	}
	for i, c := range w.campaigns {
		r = append(r, mkRow{rowCampaign, i})
		for j, o := range w.offers {
			if me != nil && c.Advertiser.Equals(me) && o.CampaignID == c.ID {
				r = append(r, mkRow{rowOffer, j})
			}
		}
	}
	for i := range w.deals {
		r = append(r, mkRow{rowDeal, i})
	}
	return r
}

func (m tuiModel) selRow() (mkRow, bool) {
	me, _ := m.wallet.myAddress()
	rs := m.mkt.rows(me)
	if m.mkt.sel < 0 || m.mkt.sel >= len(rs) {
		return mkRow{}, false
	}
	return rs[m.mkt.sel], true
}

// marketMsg applies a Market message; a finished order or deal step refreshes the list.
func (m *tuiModel) marketMsg(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case mktLoadedMsg:
		w := &m.mkt
		w.loading = false
		w.chans, w.campaigns, w.offers, w.deals, w.feeBps = msg.chans, msg.campaigns, msg.offers, msg.deals, msg.feeBps
		if msg.err != nil {
			w.msg, w.msgErr = msg.err.Error(), true
		}
		var me *address.Address
		if m.wallet != nil {
			me, _ = m.wallet.myAddress()
		}
		w.sel = min(w.sel, max(0, len(w.rows(me))-1))
		w.gen++
		gen := w.gen
		if marketPoll == 0 {
			return nil
		}
		return tea.Tick(marketPoll, func(time.Time) tea.Msg { return mktTickMsg(gen) })
	case mktTickMsg: // the states move on-chain: re-read them while the tab is open
		if int(msg) == m.mkt.gen && m.tab == tabMarket && !m.mkt.loading {
			return m.refreshMarket()
		}
	case mktStepMsg:
		m.mkt.msg, m.mkt.msgErr = string(msg), false
	case mktDoneMsg:
		m.mkt.busy = false
		if msg.err != nil {
			m.mkt.msg, m.mkt.msgErr = msg.err.Error(), true
		} else {
			m.mkt.msg, m.mkt.msgErr = msg.what, false
		}
		return m.refreshMarket()
	}
	return nil
}

// parseWhen reads "now" (0: as soon as the channel approves) or "YYYY-MM-DD HH:MM" in Moscow time, as the bot does.
func parseWhen(s string) (int64, error) {
	s = strings.TrimSpace(s)
	switch strings.ToLower(s) {
	case "", "now", "instantly", "сейчас":
		return 0, nil
	}
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		return 0, fmt.Errorf("time: now, or YYYY-MM-DD HH:MM (Moscow)")
	}
	return t.Add(-msk).Unix(), nil
}

// parseHours reads how long the post stays up: "24", "24h", "3d" (also "ч", "д"): 1 hour to 30 days.
func parseHours(s string) (int, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	mul := 1
	for suf, m := range map[string]int{"h": 1, "ч": 1, "d": 24, "д": 24} {
		if strings.HasSuffix(s, suf) {
			s, mul = strings.TrimSpace(strings.TrimSuffix(s, suf)), m
		}
	}
	n, err := strconv.Atoi(s)
	if h := n * mul; err == nil && h >= 1 && h <= 720 {
		return h, nil
	}
	return 0, errors.New(tr("stays up: 1 hour to 30 days, e.g. 24 or 3d"))
}

func hoursText(h int) string {
	if h%24 == 0 {
		return fmt.Sprintf("%d d", h/24)
	}
	return fmt.Sprintf("%d h", h)
}

// rateTimes: the whole price of a rate per hour for h hours.
func rateTimes(rate *big.Int, h int) *big.Int { return new(big.Int).Mul(rate, big.NewInt(int64(h))) }

func nanoTON(n *big.Int) string { return tlb.FromNanoTON(n).String() }

// --- drafts: the post text of a campaign, kept on this machine (by the campaign's "about" line) ---

func (m tuiModel) draftsPath() string {
	if m.wallet == nil || m.wallet.cfgPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(m.wallet.cfgPath), "market-drafts.json")
}

func loadDrafts(path string) map[string]string {
	d := map[string]string{}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &d)
	}
	return d
}

func saveDraft(path, about, text string) error {
	if path == "" {
		return nil
	}
	d := loadDrafts(path)
	d[about] = text
	b, err := json.MarshalIndent(d, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// --- the form ---

func (m *tuiModel) mkField(f int) {
	w := &m.mkt
	w.field = f
	for i := range w.fields {
		if i == f && !w.fields[i].locked {
			w.fields[i].in.Focus()
		} else {
			w.fields[i].in.Blur()
		}
	}
}

// nextField moves to the next editable field; false when there is none after the current one.
func (m *tuiModel) nextField(step int) bool {
	w := &m.mkt
	for f := w.field + step; f >= 0 && f < len(w.fields); f += step {
		if !w.fields[f].locked {
			m.mkField(f)
			return true
		}
	}
	return false
}

func (m *tuiModel) openForm(kind mkFormKind, target mkRow) {
	w := &m.mkt
	w.state, w.form, w.target, w.msg, w.msgErr = mkForm, kind, target, "", false
	switch kind {
	case formOrder:
		ch := w.chans[target.i]
		w.fields = []mkField{
			{label: tr("Post"), in: mkInput(tr("post text, e.g. Try @voxelchemybot"), "", 4096)},
			{label: tr("When (Moscow)"), in: mkInput(tr("now, or YYYY-MM-DD HH:MM"), "now", 16)},
			{label: tr("Stays up"), in: mkInput(tr("hours, or days: 24, 3d (1 h to 30 d)"), "24", 8)},
			{label: tr("Rate, TON per hour"), in: mkInput("", nanoTON(ch.Price), 20), locked: ch.Fixed},
		}
	case formOffer:
		o := w.offers[target.i]
		draft := ""
		for _, c := range w.campaigns {
			if c.ID == o.CampaignID {
				draft = loadDrafts(m.draftsPath())[c.About]
			}
		}
		w.fields = []mkField{
			{label: tr("Post"), in: mkInput(tr("post text"), draft, 4096)},
			{label: tr("When (Moscow)"), in: mkInput(tr("now, or YYYY-MM-DD HH:MM"), "now", 16)},
			{label: tr("Stays up"), in: mkInput("", strconv.Itoa(o.Hours), 8), locked: true},
			{label: tr("Rate, TON per hour"), in: mkInput("", nanoTON(o.Price), 20), locked: true},
		}
	case formMakeOffer:
		mine := w.myChans(m.walletMe())
		w.fields = []mkField{
			{label: tr("Channel"), in: mkInput("@channel", "@"+mine[0].Username, 64), locked: len(mine) == 1},
			{label: tr("Stays up"), in: mkInput(tr("hours, or days: 24, 3d (1 h to 30 d)"), "24", 8)},
			{label: tr("Rate, TON per hour"), in: mkInput("", nanoTON(mine[0].Price), 20)},
		}
	case formCampaign:
		w.fields = []mkField{
			{label: tr("What you advertise"), in: mkInput(tr("e.g. @voxelchemybot - an alchemy game bot"), "", 300)},
			{label: tr("Draft post (kept here)"), in: mkInput(tr("e.g. Try @voxelchemybot"), "", 4096)},
		}
	}
	m.mkField(0)
	if w.fields[0].locked {
		m.nextField(1)
	}
}

func (m tuiModel) marketKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	w := &m.mkt
	if m.wallet == nil {
		if k.String() == "esc" || k.String() == "q" {
			m.tab = tabChats
		}
		return m, nil
	}
	switch w.state {
	case mkConfirm:
		if k.String() == "y" && !w.busy { // only a plain y moves money
			do := w.do
			w.state, w.do, w.busy, w.msg, w.msgErr = mkList, nil, true, tr("sending…"), false
			return m, do()
		}
		w.state, w.do, w.msg, w.msgErr = mkList, nil, tr("cancelled, nothing sent"), false
		return m, nil
	case mkForm:
		switch k.String() {
		case "esc":
			w.state = mkList
		case "tab", "down":
			m.nextField(1)
		case "shift+tab", "up":
			m.nextField(-1)
		case "enter":
			if !m.nextField(1) {
				m.askForm()
			}
		default:
			if f := &w.fields[w.field]; !f.locked {
				var cmd tea.Cmd
				f.in, cmd = f.in.Update(k)
				return m, cmd
			}
		}
		return m, nil
	}
	me, _ := m.wallet.myAddress()
	n := len(w.rows(me))
	switch k.String() {
	case "esc", "q":
		m.tab = tabChats
	case "up":
		w.sel = max(0, w.sel-1)
	case "down":
		w.sel = min(max(0, n-1), w.sel+1)
	case "r":
		return m, m.refreshMarket()
	case "n":
		if !w.busy {
			m.openForm(formCampaign, mkRow{})
		}
	case "enter", "o":
		if r, ok := m.selRow(); ok && !w.busy {
			switch r.kind {
			case rowChan:
				m.openForm(formOrder, r)
			case rowOffer:
				m.openForm(formOffer, r)
			case rowCampaign:
				if len(w.myChans(me)) == 0 {
					w.msg, w.msgErr = tr("to offer, list your channel first: /add in @vipermarketplacebot"), true
					break
				}
				m.openForm(formMakeOffer, r)
			}
		}
	case "w": // the channel takes the pay accrued so far
		if r, ok := m.selRow(); ok && r.kind == rowDeal && !w.busy && me != nil && w.deals[r.i].Publisher.Equals(me) {
			d := w.deals[r.i]
			due := new(big.Int).Sub(d.Accrued, d.Paid)
			if d.State != 3 || due.Sign() <= 0 {
				w.msg, w.msgErr = tr("nothing to withdraw yet: pay accrues per full hour while the post is up"), true
				break
			}
			m.askMarketSend(d.Addr, withdrawValue, dealOpBody(opClaimDeal),
				fmt.Sprintf(tr("Withdraw %s TON accrued on deal #%d (before the marketplace fee; 0.02 TON gas, 0.03 comes back)?"), nanoTON(due), d.ID),
				fmt.Sprintf(tr("Sent to deal #%d. Press r in a few seconds."), d.ID))
		}
	case "x":
		if r, ok := m.selRow(); ok && r.kind == rowDeal && !w.busy && me != nil && w.deals[r.i].Advertiser.Equals(me) {
			d := w.deals[r.i]
			m.askMarketSend(d.Addr, dealCallValue, dealOpBody(opCancelDeal),
				fmt.Sprintf(tr("Cancel deal #%d and get the TON back"), d.ID)+tr(" (0.02 TON gas; the contract refuses it if this step is not allowed now)?"),
				fmt.Sprintf(tr("Sent to deal #%d. Press r in a few seconds."), d.ID))
		}
	case "d":
		if r, ok := m.selRow(); ok && r.kind == rowCampaign && !w.busy && me != nil && w.campaigns[r.i].Advertiser.Equals(me) {
			c := w.campaigns[r.i]
			m.askMarketSend(address.MustParseAddr(defaultMarket), campaignGas, closeCampaignBody(c.ID),
				fmt.Sprintf(tr("Close campaign #%d %q (0.03 TON gas, the rest comes back)?"), c.ID, c.About), tr("Campaign closed. Press r in a few seconds."))
		}
	}
	return m, nil
}

// askForm checks the form and shows what `y` will send.
func (m *tuiModel) askForm() {
	w := &m.mkt
	val := func(i int) string { return strings.TrimSpace(w.fields[i].in.Value()) }
	fail := func(err error) { w.msg, w.msgErr = err.Error(), true }
	if w.form == formCampaign {
		about, draft := val(0), val(1)
		if about == "" {
			fail(errors.New(tr("say what you advertise")))
			return
		}
		path := m.draftsPath()
		w.state, w.msg, w.msgErr = mkConfirm, "", false
		w.prompt = fmt.Sprintf(tr("Post campaign %q from %s (0.03 TON gas, the rest comes back)? Channels will send you offers; the draft stays on this machine."), about, m.walletAddr())
		w.do = m.sendCmd(address.MustParseAddr(defaultMarket), campaignGas, campaignBody(about), tr("Campaign posted. Offers appear under it."), func() error { return saveDraft(path, about, draft) })
		return
	}
	if w.form == formMakeOffer {
		c := w.campaigns[w.target.i]
		var ch *mkListing
		for _, l := range w.myChans(m.walletMe()) {
			if strings.EqualFold("@"+l.Username, val(0)) || strings.EqualFold(l.Username, val(0)) {
				ch = &l
			}
		}
		hours, err := parseHours(val(1))
		rate, rerr := tlb.FromTON(val(2))
		switch {
		case ch == nil:
			err = errors.New(tr("channel: one of yours listed in the market"))
		case err == nil && (rerr != nil || rate.Nano().Sign() <= 0):
			err = errors.New(tr("rate: a positive amount of TON per hour"))
		}
		if err != nil {
			fail(err)
			return
		}
		w.state, w.msg, w.msgErr = mkConfirm, "", false
		w.prompt = fmt.Sprintf(tr("Offer @%s to campaign #%d %q: %s TON/h for %s = %s TON, from %s (0.03 TON gas, the rest comes back)? If the advertiser takes it, the order with his text comes to you to accept."),
			ch.Username, c.ID, c.About, rate.String(), hoursText(hours), nanoTON(rateTimes(rate.Nano(), hours)), m.walletAddr())
		w.do = m.sendCmd(address.MustParseAddr(defaultMarket), campaignGas, makeOfferBody(c.ID, ch.ChannelID, rate.Nano(), hours), tr("Offer sent. The advertiser sees it under the campaign."), nil)
		return
	}
	text := val(0)
	postAt, err := parseWhen(val(1))
	if err == nil && text == "" {
		err = errors.New(tr("write the post text"))
	}
	hours, kerr := parseHours(val(2))
	if err == nil {
		err = kerr
	}
	// The contract takes 10 minutes to 30 days ahead; checked here so a typo costs no gas.
	if now := time.Now().Unix(); err == nil && postAt != 0 && (postAt < now+600 || postAt > now+30*86400) {
		err = errors.New(tr("time: from 10 minutes to 30 days ahead"))
	}
	rate, perr := tlb.FromTON(val(3))
	if err == nil && (perr != nil || rate.Nano().Sign() <= 0) {
		err = errors.New(tr("rate: a positive amount of TON per hour"))
	}
	if err != nil {
		fail(err)
		return
	}
	var channelID int64
	var name string
	var offerID uint32
	if w.form == formOffer {
		o := w.offers[w.target.i]
		channelID, offerID, name = o.ChannelID, o.ID, m.channelName(o.ChannelID)
	} else {
		ch := w.chans[w.target.i]
		channelID, name = ch.ChannelID, "@"+ch.Username
	}
	when := tr("as soon as the channel approves (it has 24 h)")
	if postAt != 0 {
		when = fmt.Sprintf(tr("at %s Moscow"), val(1))
	}
	w.state, w.msg, w.msgErr = mkConfirm, "", false
	nano := rateTimes(rate.Nano(), hours)
	w.prompt = fmt.Sprintf(tr("Order a post in %s for %s: %s TON (%s TON/h; the channel earns it hour by hour, if the post goes down early the rest comes back; marketplace fee %s) + 0.1 TON gas (unused gas comes back), %s, from %s (%s)?"),
		name, hoursText(hours), nanoTON(nano), rate.String(), feeText(w.feeBps), when, m.walletAddr(), m.wallet.net)
	terms := mkTerms{ChannelID: channelID, PostAt: postAt, Hours: hours, Text: text}
	wal := m.wallet
	w.do = func() tea.Cmd {
		steps := make(chan string, 4)
		done := make(chan tea.Msg, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
			defer cancel()
			done <- runOrder(ctx, wal, nano, terms, offerID, func(s string) { steps <- s })
		}()
		var wait func() tea.Msg
		wait = func() tea.Msg {
			select {
			case s := <-steps:
				return mktStepMsg(s)
			case r := <-done:
				return r
			}
		}
		return stepLoop(wait)
	}
}

// stepLoop keeps reading progress until the result arrives.
func stepLoop(wait func() tea.Msg) tea.Cmd {
	return func() tea.Msg {
		msg := wait()
		if s, ok := msg.(mktStepMsg); ok {
			return tea.BatchMsg{func() tea.Msg { return s }, stepLoop(wait)}
		}
		return msg
	}
}

func runOrder(ctx context.Context, wal *walletCtl, price *big.Int, terms mkTerms, offerID uint32, step func(string)) tea.Msg {
	me, err := wal.myAddress()
	if err != nil {
		return mktDoneMsg{err: err}
	}
	mc, err := wal.marketChain(ctx)
	if err != nil {
		return mktDoneMsg{err: err}
	}
	d, err := placeOrder(ctx, mc, address.MustParseAddr(defaultMarket), me, price, terms, offerID, step)
	if err != nil {
		return mktDoneMsg{err: err}
	}
	return mktDoneMsg{what: fmt.Sprintf(tr("Deal #%d paid. The channel approves it, then the bot posts at the time."), d.ID)}
}

// askMarketSend: one message after `y`.
func (m *tuiModel) askMarketSend(to *address.Address, amt tlb.Coins, body *cell.Cell, prompt, done string) {
	w := &m.mkt
	w.state, w.msg, w.msgErr, w.prompt = mkConfirm, "", false, prompt
	w.do = m.sendCmd(to, amt, body, done, nil)
}

func (m *tuiModel) sendCmd(to *address.Address, amt tlb.Coins, body *cell.Cell, done string, after func() error) func() tea.Cmd {
	wal := m.wallet
	return func() tea.Cmd {
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			mc, err := wal.marketChain(ctx)
			if err == nil {
				_, err = mc.SendBody(ctx, to, amt, body)
			}
			if err == nil && after != nil {
				err = after()
			}
			return mktDoneMsg{what: done, err: err}
		}
	}
}

// channelName names a channel from the listings; else its Telegram id.
// myChans: the verified listings whose payout wallet is mine: the channels I can offer.
func (w marketWin) myChans(me *address.Address) []mkListing {
	var r []mkListing
	for _, l := range w.chans {
		if me != nil && l.Wallet.Equals(me) {
			r = append(r, l)
		}
	}
	return r
}

func (m tuiModel) walletMe() *address.Address {
	me, _ := m.wallet.myAddress()
	return me
}

func (m tuiModel) channelName(id int64) string {
	for _, c := range m.mkt.chans {
		if c.ChannelID == id {
			return "@" + c.Username
		}
	}
	return fmt.Sprint(id)
}

func (m tuiModel) marketView(w, h int) string {
	mk := m.mkt
	if m.wallet == nil {
		return fullTab(w, h, tr("Market"), dim.Render(tr("No wallet in this session.")))
	}
	var lines []string
	switch mk.state {
	case mkForm:
		switch mk.form {
		case formOrder:
			ch := mk.chans[mk.target.i]
			head := fmt.Sprintf("@%s  %s TON/h", ch.Username, nanoTON(ch.Price))
			if !ch.Fixed {
				head += "  " + dim.Render(tr("(takes offers: you may set your own price)"))
			}
			lines = append(lines, head,
				green.Render("✓ ")+dim.Render(fmt.Sprintf(tr("@vipermarketplacebot checked in Telegram: the payout wallet %s was added by the channel's creator, and the bot is its admin and posts there itself."), middle(ch.Wallet.String(), 6, 4))),
				dim.Render(tr("If the post does not appear in time or is taken down, the money (or the unearned part) comes back to you.")), "")
		case formOffer:
			o := mk.offers[mk.target.i]
			lines = append(lines, fmt.Sprintf(tr("Offer #%d from %s: %s TON/h for %s = %s TON"), o.ID, m.channelName(o.ChannelID), nanoTON(o.Price), hoursText(o.Hours), nanoTON(rateTimes(o.Price, o.Hours))),
				dim.Render(tr("The draft is filled in: change it or write another; this text goes into the contract.")), "")
		case formCampaign:
			lines = append(lines, tr("New campaign: channels see it and send you offers"), "")
		case formMakeOffer:
			c := mk.campaigns[mk.target.i]
			lines = append(lines, fmt.Sprintf(tr("Offer your channel to campaign #%d: %s"), c.ID, c.About), "")
		}
		for i, f := range mk.fields {
			mark := "  "
			if i == mk.field {
				mark = "▸ "
			}
			v := f.in.View()
			if f.locked {
				v = f.in.Value() + dim.Render("  "+tr("(fixed)"))
			}
			lines = append(lines, mark+f.label+": "+v)
		}
		lines = append(lines, "", dim.Render(tr("Tab: next field · Enter on the last field: review · Esc: back")))
	case mkConfirm:
		lines = append(lines, mk.prompt, "", dim.Render(tr("y: send · any other key: cancel")))
	default:
		me, _ := m.wallet.myAddress()
		rows := mk.rows(me)
		at := func(l string, i int) string {
			if i == mk.sel {
				return selStyle.Render(l)
			}
			return l
		}
		lines = append(lines, tr("Channels")+dim.Render("  ·  "+tr("marketplace fee")+" "+feeText(mk.feeBps)))
		if len(mk.chans) == 0 {
			lines = append(lines, dim.Render("  "+tr("none yet")))
		}
		var campaignsShown, ordersShown bool
		for i, r := range rows {
			switch r.kind {
			case rowChan:
				c := mk.chans[r.i]
				l := fmt.Sprintf("  @%-28s %s TON/h", c.Username, nanoTON(c.Price))
				if !c.Fixed {
					l += "  " + tr("(offers)")
				}
				l += "  " + green.Render("✓ "+tr("owner checked")) // only verified listings get here: see refreshMarket
				if me != nil && c.Wallet.Equals(me) {
					l += "  " + dim.Render(tr("(yours)"))
				}
				lines = append(lines, at(l, i))
			case rowCampaign, rowOffer:
				if !campaignsShown {
					lines, campaignsShown = append(lines, "", tr("Campaigns (Enter: offer your channel · Enter on an offer: take it · d: close mine)")), true
				}
				if r.kind == rowCampaign {
					c := mk.campaigns[r.i]
					l := fmt.Sprintf("  #%-4d %s", c.ID, c.About)
					if me != nil && c.Advertiser.Equals(me) {
						l += "  " + dim.Render(tr("(mine)"))
					}
					lines = append(lines, at(l, i))
				} else {
					o := mk.offers[r.i]
					lines = append(lines, at(fmt.Sprintf("      "+tr("offer")+" #%-4d %-20s %s TON/h  %s", o.ID, m.channelName(o.ChannelID), nanoTON(o.Price), hoursText(o.Hours)), i))
				}
			case rowDeal:
				if !ordersShown {
					lines, ordersShown = append(lines, "", tr("Orders (states read from the contract, every 30 s)")), true
				}
				d := mk.deals[r.i]
				l := fmt.Sprintf("  #%-4d %-9s %-8s TON  %-18s", d.ID, d.stateName(), tlb.FromNanoTON(d.Price).String(), m.channelName(d.Terms.ChannelID))
				switch {
				case me != nil && d.Advertiser.Equals(me):
					l += "  " + tr("you: advertiser")
				case me != nil && d.Publisher.Equals(me):
					l += "  " + tr("you: channel")
				}
				if d.State == 3 { // live: earned hour by hour until EndsAt
					l += "  " + fmt.Sprintf(tr("earned %s, paid %s, ends in %s"), nanoTON(d.Accrued), nanoTON(d.Paid), time.Until(time.Unix(d.EndsAt, 0)).Round(time.Minute))
				} else if d.State >= 5 && d.Paid != nil && d.Paid.Sign() > 0 {
					l += "  " + fmt.Sprintf(tr("paid to the channel %s"), nanoTON(d.Paid))
				}
				if d.Proof != "" {
					l += "  " + d.Proof
				} else if t := []rune(strings.ReplaceAll(d.Terms.Text, "\n", " ")); len(t) > 0 {
					l += "  " + dim.Render(fmt.Sprintf("%q", string(t[:min(len(t), 30)])))
				}
				lines = append(lines, at(l, i))
			}
		}
		if !campaignsShown {
			lines = append(lines, "", tr("Campaigns"), dim.Render("  "+tr("none: n posts one, channels then send you offers")))
		}
		if !ordersShown {
			lines = append(lines, "", tr("Orders (states read from the contract, every 30 s)"), dim.Render("  "+tr("none")))
		}
		lines = append(lines, "", dim.Render(tr("↑↓ select · Enter: order / take an offer · n: new campaign · x: cancel my deal · w: withdraw (channel) · r: refresh · Esc back")))
	}
	if mk.loading {
		lines = append(lines, "", dim.Render(tr("loading…")))
	}
	if mk.msg != "" {
		st := green
		if mk.msgErr {
			st = red
		}
		lines = append(lines, "", st.Render(mk.msg))
	}
	return fullTab(w, h, tr("Market")+" · "+tr("you")+" "+m.walletAddr(), lines...)
}
