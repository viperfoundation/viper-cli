package main

// `viper-cli bot <args>` and the Bot tab: the BTC bot (viper-cli-bot, github.com/viperfoundation/viper-cli-bot) seen from viper-cli.
// The math and every venue stay in Python (viper-bot); this file only execs it and draws what it wrote.
// Venues: Kraken PAPER workspace, OKX DEMO trading, TON TESTNET peers A and B. Nothing here can go live:
// viper-bot refuses live itself, and the child never gets VIPER_BOT_LIVE or a daily cap.
// Tab: k = Kraken paper buy, o = OKX demo buy, f = forward (DCA + CARRY 1000, OKX demo), t = TON ping-pong 0.1 (testnet),
// m = track once (public market data + analytics + signal state), each behind y; r refreshes.
// Market and Signals come from `viper-bot status` (tracking, signals): descriptive numbers and PAPER alert state, never advice.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// botDir: where the viper-bot launcher lives ($VIPER_BOT_DIR).
func botDir() (string, error) {
	d := os.Getenv("VIPER_BOT_DIR")
	if d == "" {
		return "", errors.New("set VIPER_BOT_DIR to the viper-cli-bot folder (the one with ./viper-bot)")
	}
	return d, nil
}

// botCmd builds the viper-bot call. Live trading is not reachable: those variables are dropped from its environment.
func botCmd(ctx context.Context, dir string, args ...string) *osexec.Cmd {
	c := osexec.CommandContext(ctx, filepath.Join(dir, "viper-bot"), args...)
	c.Dir = dir
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "VIPER_BOT_LIVE=") && !strings.HasPrefix(e, "VIPER_BOT_DAILY_CAP_USD=") {
			c.Env = append(c.Env, e)
		}
	}
	return c
}

// runBotSubcommand: `viper-cli bot <args...>`, output passed through; returns the exit code.
func runBotSubcommand(args []string) int {
	dir, err := botDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	c := botCmd(context.Background(), dir, args...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		var ee *osexec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// ---- data ----

type botDecision struct {
	Date  string  `json:"date"`
	Label string  `json:"label"`
	USD   float64 `json:"usd"`
	Facts struct {
		Price float64 `json:"price"`
		Week  float64 `json:"week_change_pct"`
		IVp   float64 `json:"implied_vol_pct"`
		RVp   float64 `json:"realized_vol_pct"`
	} `json:"facts"`
}

type botPaper struct {
	Log   []botDecision `json:"log"`
	Value float64       `json:"value"`
}

type botFwd struct {
	Day   string `json:"decision_day"`
	Rule  string `json:"rule"`
	Carry *struct {
		Target int     `json:"target_ct"`
		Px     float64 `json:"px"`
	} `json:"carry"`
}

type botPos struct {
	InstID, PosSide, Pos, AvgPx, MarkPx, Upl string
}

type botStatus struct {
	Kraken struct {
		Mode     string `json:"mode"`
		Balances map[string]struct {
			Total, Available string
		} `json:"balances"`
		Error string `json:"error"`
	} `json:"kraken"`
	OKX struct {
		Balances []struct{ Ccy, Bal, USD string } `json:"balances"`
		Pos      []botPos                         `json:"positions"`
		Error    string                           `json:"error"`
	} `json:"okx"`
	TON map[string]struct {
		Address, Balance, Status string
	} `json:"ton"`
	Tracking botTracking `json:"tracking"`
	Signals  botSignals  `json:"signals"`
	Peers    botPeers    `json:"peers"`
}

type botTracking struct {
	LastRun   string  `json:"last_run"`
	AgeMin    float64 `json:"age_min"`
	Coins     int     `json:"coins"`
	WithOHLCV int     `json:"with_ohlcv"`
	Gaps      int     `json:"gaps"`
	LastError string  `json:"last_error"`
	Error     string  `json:"error"`
	Market    *struct {
		BtcDom  float64 `json:"btc_dom"`
		Breadth map[string]struct {
			Up, N int
			Share float64
		} `json:"breadth"`
		AvgCorr   float64        `json:"avg_corr_30d"`
		Regimes   map[string]int `json:"regimes"`
		Anomalies int            `json:"anomalies"`
		Pinned    []struct {
			Symbol string  `json:"symbol"`
			Price  float64 `json:"price"`
			Ret24h float64 `json:"ret_24h"`
			Regime string  `json:"regime"`
		} `json:"pinned"`
	} `json:"market"`
}

type botSignals struct {
	AsOf      string   `json:"as_of"`
	Label     string   `json:"label"`
	NewAlerts []string `json:"new_alerts"`
	Rules     map[string]struct {
		Pos                    int
		Since                  string
		Sharpe, Holm, Survives string
	} `json:"rules"`
	Error string `json:"error"`
}

type botData struct {
	Kraken, OKX botPaper
	Fwd         []botFwd
	St          botStatus
	Err         string
}

// botRead: the two decision ledgers and the forward log from files; balances from `viper-bot status` (botStatusFn).
var botStatusFn = func(dir string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	return botCmd(ctx, dir, "status").Output()
}

func botRead(dir string) botData {
	var d botData
	rd := func(name string, v any) {
		if b, err := os.ReadFile(filepath.Join(dir, "data", name)); err == nil {
			json.Unmarshal(b, v)
		}
	}
	rd("paper.json", &d.Kraken)
	rd("paper-okx.json", &d.OKX)
	if f, err := os.Open(filepath.Join(dir, "data", "forward.jsonl")); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			var x botFwd
			if json.Unmarshal(sc.Bytes(), &x) == nil {
				d.Fwd = append(d.Fwd, x)
			}
		}
	}
	if b, err := botStatusFn(dir); err != nil {
		d.Err = "viper-bot status: " + err.Error()
	} else if err := json.Unmarshal(b, &d.St); err != nil {
		d.Err = "viper-bot status: " + err.Error()
	}
	return d
}

// ---- tab ----

type botAction struct {
	key, title, tag string // tag: PAPER / DEMO / TESTNET
	args            []string
}

var botActions = []botAction{
	{"k", "buy $10 BTC in the Kraken paper workspace", "PAPER", []string{"demo-buy", "--venue", "kraken", "--usd", "10"}},
	{"o", "buy $10 BTC on OKX demo trading", "DEMO", []string{"demo-buy", "--venue", "okx", "--usd", "10"}},
	{"f", "run forward: DCA + CARRY 1000 (spot + short swap) on OKX demo", "DEMO", []string{"forward", "--venue", "okx", "--carry", "1000"}},
	{"t", "TON ping-pong 0.1: A to B and back, two transfers", "TESTNET", []string{"ton", "ping-pong", "--amount", "0.1"}},
	{"m", "track once: CoinGecko top 100 + Binance candles, analytics, signal state", "PUBLIC DATA", []string{"track"}},
}

type botWin struct {
	d       botData
	loaded  bool
	loading bool
	busy    string // the running action's title
	confirm *botAction
	msg     string
	msgErr  bool
	frame   int
	dirErr  string
	role    string // "a" / "b": peer mode (VIPER_BOT_PEER), the TON-testnet signal product from one side (tui_bot_peers.go)
}

type botLoadedMsg botData
type botDoneMsg struct {
	title, out string
	err        error
}
type botSpinMsg struct{}

func (m *tuiModel) openBot() tea.Cmd {
	m.tab, m.ov = tabBot, ovNone
	m.bot.role = os.Getenv("VIPER_BOT_PEER")
	return m.refreshBot()
}

func (m *tuiModel) refreshBot() tea.Cmd {
	dir, err := botDir()
	if err != nil {
		m.bot.dirErr = err.Error()
		return nil
	}
	m.bot.dirErr, m.bot.loading = "", true
	return func() tea.Msg { return botLoadedMsg(botRead(dir)) }
}

func botSpin() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return botSpinMsg{} })
}

func (m *tuiModel) botMsg(msg tea.Msg) tea.Cmd {
	w := &m.bot
	switch msg := msg.(type) {
	case botLoadedMsg:
		w.d, w.loaded, w.loading = botData(msg), true, false
		if w.d.Err != "" {
			w.msg, w.msgErr = w.d.Err, true
		}
	case botSpinMsg:
		if w.busy == "" && !w.loading {
			return nil
		}
		w.frame++
		return botSpin()
	case botDoneMsg:
		w.busy = ""
		w.msg, w.msgErr = botSummary(msg.out), msg.err != nil
		if msg.err != nil {
			w.msg = msg.err.Error() + " " + w.msg
		} else {
			w.msg = msg.title + ": done. " + w.msg
		}
		return m.refreshBot()
	}
	return nil
}

// botSummary: a demo-buy answer as "filled 0.00022667 BTC at 44115.4"; anything else its last 3 lines.
func botSummary(out string) string {
	var r struct {
		Venue string `json:"venue"`
		Order []struct{ AccFillSz, AvgPx, State string }
	}
	if json.Unmarshal([]byte(out), &r) == nil && len(r.Order) > 0 && r.Order[0].State != "" {
		return fmt.Sprintf("%s: %s, %s BTC at $%s", r.Venue, r.Order[0].State, r.Order[0].AccFillSz, r.Order[0].AvgPx)
	}
	if s, ok := botPeerSummary(out); ok {
		return s
	}
	return lastLines(out, 3)
}

func lastLines(s string, n int) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return strings.Join(ls, " | ")
}

func (m tuiModel) botKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	w := &m.bot
	if w.confirm != nil {
		a := *w.confirm
		w.confirm = nil
		if k.String() != "y" || w.busy != "" {
			w.msg, w.msgErr = "cancelled, nothing sent", false
			return m, nil
		}
		return m, m.botRun(a)
	}
	switch s := k.String(); s {
	case "r":
		return m, tea.Batch(m.refreshBot(), botSpin())
	case "esc", "q":
		m.tab = tabChats
	default:
		if w.role != "" {
			return m.botPeerKey(s)
		}
		for i := range botActions {
			if botActions[i].key == s && w.busy == "" {
				w.confirm = &botActions[i]
			}
		}
	}
	return m, nil
}

// botRun execs one viper-bot action in the background (spinner while it runs; the answer comes back as botDoneMsg).
func (m *tuiModel) botRun(a botAction) tea.Cmd {
	w := &m.bot
	dir, err := botDir()
	if err != nil || w.busy != "" {
		w.msg, w.msgErr = "nothing sent: busy or no VIPER_BOT_DIR", true
		return nil
	}
	w.busy, w.msg, w.msgErr = a.title, "", false
	return tea.Batch(botSpin(), func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		out, err := botCmd(ctx, dir, a.args...).CombinedOutput()
		return botDoneMsg{a.title, string(out), err}
	})
}

func (m tuiModel) botView(w, h int) string {
	b := m.bot
	if b.role != "" && b.dirErr == "" {
		return m.botPeerView(w, h)
	}
	var ls []string
	add := func(s ...string) { ls = append(ls, s...) }
	spin := "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"
	sp := string([]rune(spin)[b.frame%10])
	if b.dirErr != "" {
		return fullTab(w, h, "Bot", warn.Render(b.dirErr))
	}
	d := b.d
	tagStyle := func(t string) string { return warn.Render("[" + t + "]") }
	add(bold.Render("This week") + dim.Render("   rule decides, no live trading anywhere"))
	if n := len(d.Kraken.Log); n > 0 {
		x := d.Kraken.Log[n-1]
		add(fmt.Sprintf("  %s  %s  buy $%.0f   BTC $%.0f (%+.1f%% on the week)   IV %.1f%% vs realized %.1f%%",
			x.Date, bold.Render(x.Label), x.USD, x.Facts.Price, x.Facts.Week, x.Facts.IVp, x.Facts.RVp))
		if o := len(d.OKX.Log); o > 0 && d.OKX.Log[o-1].Date != x.Date {
			add(dim.Render(fmt.Sprintf("  OKX ledger: last decision %s %s", d.OKX.Log[o-1].Date, d.OKX.Log[o-1].Label)))
		}
	} else {
		add(dim.Render("  no decision yet: viper-cli bot paper"))
	}
	add("", bold.Render("Kraken")+" "+tagStyle("PAPER")+dim.Render("  workspace viper-paper, play money"))
	if b.d.St.Kraken.Error != "" {
		add(red.Render("  " + b.d.St.Kraken.Error))
	}
	for c, v := range d.St.Kraken.Balances {
		add(fmt.Sprintf("  %-5s total %s   available %s", c, v.Total, v.Available))
	}
	add("", bold.Render("OKX")+" "+tagStyle("DEMO")+dim.Render("  simulated trading, profile okx-demo"))
	if d.St.OKX.Error != "" {
		add(red.Render("  " + d.St.OKX.Error))
	}
	for _, c := range d.St.OKX.Balances {
		if c.Ccy == "BTC" || c.Ccy == "USDT" {
			add(fmt.Sprintf("  %-5s %s  ($%s)", c.Ccy, c.Bal, trim2(c.USD)))
		}
	}
	for _, p := range d.St.OKX.Pos {
		add(fmt.Sprintf("  %s %s %s ct  avg %s  mark %s  pnl %s", p.InstID, green.Render(strings.ToUpper(p.PosSide)), p.Pos, trim2(p.AvgPx), trim2(p.MarkPx), trim2(p.Upl)))
	}
	if len(d.St.OKX.Pos) == 0 && d.St.OKX.Error == "" {
		add(dim.Render("  no open swap position"))
	}
	add("", bold.Render("TON peers")+" "+tagStyle("TESTNET")+dim.Render("  no real value"))
	if d.St.TON == nil {
		add(dim.Render("  unavailable"))
	}
	for _, k := range []string{"a", "b"} {
		if p, ok := d.St.TON[k]; ok {
			add(fmt.Sprintf("  %s  %s  %s TON  %s", strings.ToUpper(k), middle(p.Address, 8, 6), p.Balance, dim.Render("testnet.tonviewer.com/"+middle(p.Address, 6, 4))))
		}
	}
	switch t := d.St.Tracking; {
	case t.Error != "":
		add("", bold.Render("Market")+" "+tagStyle("DESCRIPTIVE"), dim.Render("  "+t.Error))
	default:
		add("", bold.Render("Market")+" "+tagStyle("DESCRIPTIVE")+dim.Render(fmt.Sprintf("  CoinGecko + Binance · last run %s (%.0f min ago) · %d coins, %d with candles · gaps %d",
			t.LastRun, t.AgeMin, t.Coins, t.WithOHLCV, t.Gaps)))
		if t.LastError != "" {
			add(red.Render("  " + t.LastError))
		}
		if mk := t.Market; mk != nil {
			add(fmt.Sprintf("  BTC dominance %.1f%%   breadth 24h %.0f%% up (%d of %d)   avg corr 30d %.2f   regimes down %d / range %d / up %d   volume anomalies %d",
				mk.BtcDom, 100*mk.Breadth["ch24h"].Share, mk.Breadth["ch24h"].Up, mk.Breadth["ch24h"].N, mk.AvgCorr,
				mk.Regimes["trend-down"], mk.Regimes["range"], mk.Regimes["trend-up"], mk.Anomalies))
			var ps []string
			for _, c := range mk.Pinned {
				ps = append(ps, fmt.Sprintf("%s $%s %+.1f%%", c.Symbol, botPrice(c.Price), 100*c.Ret24h))
			}
			add("  " + strings.Join(ps, " · ") + dim.Render("  (24h)"))
		}
	}
	add("", bold.Render("Signals")+" "+tagStyle("PAPER")+dim.Render("  PREREG 7, judged only forward from 2026-12-20"))
	switch sg := d.St.Signals; {
	case sg.Error != "":
		add(dim.Render("  " + sg.Error))
	default:
		add(warn.Render("  " + sg.Label))
		names := make([]string, 0, len(sg.Rules))
		for r := range sg.Rules {
			names = append(names, r)
		}
		sort.Strings(names)
		pos := map[int]string{1: "long +1", -1: "short -1", 0: "flat 0"}
		for _, r := range names {
			x := sg.Rules[r]
			add(fmt.Sprintf("  %-10s %-8s since %s   in-sample Sharpe %s, Holm %s, survives %s", r, pos[x.Pos], x.Since, x.Sharpe, x.Holm, x.Survives))
		}
		for _, a := range sg.NewAlerts {
			add(green.Render("  new: " + a))
		}
	}
	add("", bold.Render("Forward log")+dim.Render("  data/forward.jsonl"))
	from := max(0, len(d.Fwd)-3)
	for _, f := range d.Fwd[from:] {
		l := fmt.Sprintf("  %s  %s", f.Day, f.Rule)
		if f.Carry != nil {
			l += fmt.Sprintf("   CARRY short %d ct @ $%.0f", f.Carry.Target, f.Carry.Px)
		}
		add(l)
	}
	if len(d.Fwd) == 0 {
		add(dim.Render("  empty"))
	}
	add("")
	switch {
	case b.confirm != nil:
		add(warn.Render(fmt.Sprintf("[%s] %s: y = run, any other key = cancel", b.confirm.tag, b.confirm.title)))
	case b.busy != "":
		add(green.Render(sp+" running: ") + b.busy)
	case b.loading:
		add(green.Render(sp + " loading balances…"))
	case b.msg != "":
		if b.msgErr {
			add(red.Render(b.msg))
		} else {
			add(green.Render(b.msg))
		}
	default:
		add(dim.Render("k Kraken PAPER buy · o OKX DEMO buy · f forward DEMO · t TON TESTNET ping-pong · m track market · r refresh"))
	}
	return fullTab(w, h, "Bot", ls...)
}

// botPrice: 46,151 / 1,486.10 / 0.7686 (small coins keep 4 significant digits).
func botPrice(p float64) string {
	if p < 1 {
		return strconv.FormatFloat(p, 'g', 4, 64)
	}
	s := strconv.FormatFloat(p, 'f', 2, 64)
	if p >= 10000 {
		s = strconv.FormatFloat(p, 'f', 0, 64)
	}
	i := strings.IndexByte(s, '.')
	if i < 0 {
		i = len(s)
	}
	for j := i - 3; j > 0; j -= 3 {
		s = s[:j] + "," + s[j:]
	}
	return s
}

func trim2(s string) string {
	var f float64
	if _, err := fmt.Sscanf(s, "%g", &f); err != nil {
		return s
	}
	return fmt.Sprintf("%.2f", f)
}
