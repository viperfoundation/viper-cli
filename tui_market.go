package main

// The Market tab: channels of the ad marketplace and its deals, all read from the contracts (no server). Enter on a channel opens the
// order form (post text, time in Moscow time, how long it stays); `y` then creates and pays the deal from this
// wallet (market.go). x cancels a deal of mine that can still be cancelled; r refreshes.

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
)

const msk = 3 * time.Hour

type mktState int

const (
	mkList mktState = iota
	mkForm
	mkConfirm
)

type marketWin struct {
	state       mktState
	chans       []mkListing // verified listings only
	deals       []dealInfo
	feeBps      int // the market's fee for new deals, read from the contract
	sel         int // over chans, then deals
	text, when  textinput.Model
	keep        textinput.Model
	field       int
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
	chans  []mkListing
	deals  []dealInfo
	err    error
	feeBps int
}
type mktDoneMsg struct {
	what string
	err  error
}
type mktStepMsg string
type mktTickMsg int // a poll scheduled by load number gen; older ones are dropped

var marketPoll = 30 * time.Second // 0 = no polling (tests)

func newMarketWin() marketWin {
	in := func(ph string, n int) textinput.Model {
		t := textinput.New()
		t.Placeholder, t.Prompt, t.CharLimit = ph, "", n
		return t
	}
	return marketWin{text: in(tr("post text, e.g. Try @voxelchemybot"), 4096), when: in(tr("now, or YYYY-MM-DD HH:MM"), 16),
		keep: in(tr("hours 1-48, or forever"), 8), initialised: true}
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
		deals, err := recentDeals(ctx, mc, market, 30)
		return mktLoadedMsg{chans, deals, errors.Join(cerr, ferr, err), fee}
	}
}

// marketMsg applies a Market message; a finished order or deal step refreshes the list.
func (m *tuiModel) marketMsg(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case mktLoadedMsg:
		m.mkt.loading = false
		m.mkt.chans, m.mkt.deals, m.mkt.feeBps = msg.chans, msg.deals, msg.feeBps
		if msg.err != nil {
			m.mkt.msg, m.mkt.msgErr = msg.err.Error(), true
		}
		m.mkt.sel = min(m.mkt.sel, max(0, len(m.mkt.chans)+len(m.mkt.deals)-1))
		m.mkt.gen++
		gen := m.mkt.gen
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

func parseKeep(s string) (int, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "forever" || s == "навсегда" || s == "0" {
		return 0, nil
	}
	h, err := strconv.Atoi(s)
	if err != nil || h < 1 || h > 48 {
		return 0, fmt.Errorf("stays up: 1-48 hours, or forever")
	}
	return h, nil
}

func keepText(h int) string {
	if h == 0 {
		return tr("forever (watched for the 3-day review)")
	}
	return fmt.Sprintf("%d h", h)
}

func nanoTON(n *big.Int) string { return tlb.FromNanoTON(n).String() }

func (m *tuiModel) mkField(f int) {
	m.mkt.field = f
	for i, t := range []*textinput.Model{&m.mkt.text, &m.mkt.when, &m.mkt.keep} {
		if i == f {
			t.Focus()
		} else {
			t.Blur()
		}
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
			m.mkField((w.field + 1) % 3)
		case "shift+tab", "up":
			m.mkField((w.field + 2) % 3)
		case "enter":
			if w.field < 2 {
				m.mkField(w.field + 1)
				break
			}
			m.askOrder()
		default:
			var cmd tea.Cmd
			t := []*textinput.Model{&w.text, &w.when, &w.keep}[w.field]
			*t, cmd = t.Update(k)
			return m, cmd
		}
		return m, nil
	}
	n := len(w.chans) + len(w.deals)
	switch k.String() {
	case "esc", "q":
		m.tab = tabChats
	case "up":
		w.sel = max(0, w.sel-1)
	case "down":
		w.sel = min(max(0, n-1), w.sel+1)
	case "r":
		return m, m.refreshMarket()
	case "enter", "o":
		if w.sel < len(w.chans) && !w.busy {
			w.state, w.msg, w.msgErr = mkForm, "", false
			if w.when.Value() == "" {
				w.when.SetValue("now")
			}
			if w.keep.Value() == "" {
				w.keep.SetValue("forever")
			}
			m.mkField(0)
		}
	case "x":
		me, _ := m.wallet.myAddress()
		if i := w.sel - len(w.chans); i >= 0 && i < len(w.deals) && !w.busy && me != nil && w.deals[i].Advertiser.Equals(me) {
			m.askDealOp(w.deals[i], opCancelDeal, tr("Cancel deal #%d and get the TON back"))
		}
	}
	return m, nil
}

// askOrder checks the form and shows what `y` will send.
func (m *tuiModel) askOrder() {
	w := &m.mkt
	if w.sel >= len(w.chans) {
		return
	}
	ch := w.chans[w.sel]
	text := strings.TrimSpace(w.text.Value())
	postAt, err := parseWhen(w.when.Value())
	if err == nil && text == "" {
		err = fmt.Errorf("%s", tr("write the post text"))
	}
	keep, kerr := parseKeep(w.keep.Value())
	if err == nil {
		err = kerr
	}
	// The contract takes 10 minutes to 30 days ahead; checked here so a typo costs no gas.
	if now := time.Now().Unix(); err == nil && postAt != 0 && (postAt < now+600 || postAt > now+30*86400) {
		err = fmt.Errorf("%s", tr("time: from 10 minutes to 30 days ahead"))
	}
	if err != nil {
		w.msg, w.msgErr = err.Error(), true
		return
	}
	w.state, w.msg, w.msgErr = mkConfirm, "", false
	when := tr("as soon as the channel approves (it has 24 h)")
	if postAt != 0 {
		when = fmt.Sprintf(tr("at %s Moscow"), strings.TrimSpace(w.when.Value()))
	}
	w.prompt = fmt.Sprintf(tr("Order a post in @%s: %s TON (marketplace fee %s, the rest to the channel) + 0.1 TON gas (unused gas comes back), %s, %s, from %s (%s)?"),
		ch.Username, nanoTON(ch.Price), feeText(w.feeBps), when, keepText(keep), m.walletAddr(), m.wallet.net)
	terms := mkTerms{ChannelID: ch.ChannelID, PostAt: postAt, KeepHours: keep, Text: text}
	wal := m.wallet
	w.do = func() tea.Cmd {
		steps := make(chan string, 4)
		done := make(chan tea.Msg, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
			defer cancel()
			done <- runOrder(ctx, wal, ch.Price, terms, func(s string) { steps <- s })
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

func runOrder(ctx context.Context, wal *walletCtl, price *big.Int, terms mkTerms, step func(string)) tea.Msg {
	me, err := wal.myAddress()
	if err != nil {
		return mktDoneMsg{err: err}
	}
	mc, err := wal.marketChain(ctx)
	if err != nil {
		return mktDoneMsg{err: err}
	}
	d, err := placeOrder(ctx, mc, address.MustParseAddr(defaultMarket), me, price, terms, step)
	if err != nil {
		return mktDoneMsg{err: err}
	}
	return mktDoneMsg{what: fmt.Sprintf(tr("Deal #%d paid. The channel approves it, then the bot posts at the time."), d.ID)}
}

func (m *tuiModel) askDealOp(d dealInfo, op uint64, what string) {
	w := &m.mkt
	w.state, w.msg, w.msgErr = mkConfirm, "", false
	w.prompt = fmt.Sprintf(what, d.ID) + fmt.Sprintf(" (0.02 TON gas; the contract refuses it if this step is not allowed now)?")
	wal, addr := m.wallet, d.Addr
	w.do = func() tea.Cmd {
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			mc, err := wal.marketChain(ctx)
			if err == nil {
				_, err = mc.SendBody(ctx, addr, dealCallValue, dealOpBody(op))
			}
			return mktDoneMsg{what: fmt.Sprintf(tr("Sent to deal #%d. Press r in a few seconds."), d.ID), err: err}
		}
	}
}

// channelOf names a deal's channel from the listings; else its Telegram id.
func (m tuiModel) channelOf(d dealInfo) string {
	for _, c := range m.mkt.chans {
		if c.ChannelID == d.Terms.ChannelID {
			return "@" + c.Username
		}
	}
	return fmt.Sprint(d.Terms.ChannelID)
}

func (m tuiModel) marketView(w, h int) string {
	mk := m.mkt
	if m.wallet == nil {
		return fullTab(w, h, tr("Market"), dim.Render(tr("No wallet in this session.")))
	}
	var lines []string
	switch mk.state {
	case mkForm:
		ch := mk.chans[mk.sel]
		lines = append(lines, fmt.Sprintf("@%s  %s TON", ch.Username, nanoTON(ch.Price)), "")
		for i, f := range []struct {
			label string
			in    textinput.Model
		}{{tr("Post"), mk.text}, {tr("When (Moscow)"), mk.when}, {tr("Stays up"), mk.keep}} {
			mark := "  "
			if i == mk.field {
				mark = "▸ "
			}
			lines = append(lines, mark+f.label+": "+f.in.View())
		}
		lines = append(lines, "", dim.Render(tr("Tab: next field · Enter on the last field: review · Esc: back")))
	case mkConfirm:
		lines = append(lines, mk.prompt, "", dim.Render(tr("y: send · any other key: cancel")))
	default:
		lines = append(lines, tr("Channels")+dim.Render("  ·  "+tr("marketplace fee")+" "+feeText(mk.feeBps)))
		if len(mk.chans) == 0 {
			lines = append(lines, dim.Render("  "+tr("none yet")))
		}
		for i, c := range mk.chans {
			l := fmt.Sprintf("  @%-28s %s TON", c.Username, nanoTON(c.Price))
			if i == mk.sel {
				l = selStyle.Render(l)
			}
			lines = append(lines, l)
		}
		lines = append(lines, "", tr("Orders (states read from the contract, every 30 s)"))
		if len(mk.deals) == 0 {
			lines = append(lines, dim.Render("  "+tr("none")))
		}
		me, _ := m.wallet.myAddress()
		for i, d := range mk.deals {
			l := fmt.Sprintf("  #%-4d %-9s %-8s TON  %-18s", d.ID, d.stateName(), tlb.FromNanoTON(d.Price).String(), m.channelOf(d))
			switch {
			case me != nil && d.Advertiser.Equals(me):
				l += "  " + tr("you: advertiser")
			case me != nil && d.Publisher.Equals(me):
				l += "  " + tr("you: channel")
			}
			if d.State == 3 { // posted: paid to the channel when the review window ends
				l += "  " + fmt.Sprintf(tr("payout in %s"), time.Until(time.Unix(d.ProofAt+d.ReviewSecs, 0)).Round(time.Minute))
			}
			if d.Proof != "" {
				l += "  " + d.Proof
			} else if t := []rune(strings.ReplaceAll(d.Terms.Text, "\n", " ")); len(t) > 0 {
				l += "  " + dim.Render(fmt.Sprintf("%q", string(t[:min(len(t), 30)])))
			}
			if len(mk.chans)+i == mk.sel {
				l = selStyle.Render(l)
			}
			lines = append(lines, l)
		}
		lines = append(lines, "", dim.Render(tr("↑↓ select · Enter: order a post in the channel · x: cancel my deal · r: refresh · Esc back")))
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
	return fullTab(w, h, tr("Market")+" · "+m.walletAddr(), lines...)
}
