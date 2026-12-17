package main

// Bot tab in peer mode (VIPER_BOT_PEER=a|b): viper-cli-bot's signal product on TON TESTNET (its quant/peers.py) from one side.
// A = Viper's signal service: s sends peer B a TEST signal, x fills the orders B paid for (DEMO market-maker at the tracked price).
// B = a user's bot: g reads the inbox (signals and receipts, pays nothing), b buys the signal that waits for the user's confirm,
// through A. s, x and b ask y first. Testnet TON has no value; the label travels with every signal and is shown as received.

import (
	"encoding/json"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// botTestSignalUSD: B keeps 0.02 TON for network fees and held ~0.077 testnet TON on 2026-12-17, so a test order stays this small.
const botTestSignalUSD = "0.03"

type botSig struct {
	ID, Rule, Coin, Side, Usd, Sharpe, Holm, Survives, Test, Link, Verdict, Label string
}

type botPeers struct {
	Label  string `json:"label"`
	Limits *struct {
		Service      string
		MaxTrade     float64 `json:"max_trade_usd"`
		DailyCap     float64 `json:"daily_cap_usd"`
		Allow, Sides []string
		Confirm      bool
	} `json:"limits"`
	Sent, Signals []botSig
	Orders        []struct {
		Order, Coin, Pay string
		Usd, Ton         float64
		Fill             *struct {
			Qty, Px, Receipt string
			FeeTon           string `json:"fee_ton"`
		}
	}
	Fills []struct {
		Order, Coin, Receipt string
		PaidTon              float64 `json:"paid_ton"`
		FeeTon               float64 `json:"fee_ton"`
		Px, Qty              float64
	}
	FeeTotal float64 `json:"fee_total_ton"`
	Error    string  `json:"error"`
}

func (m tuiModel) botPeerKey(s string) (tea.Model, tea.Cmd) {
	w := &m.bot
	switch {
	case w.role == "a" && s == "s":
		w.confirm = &botAction{"s", "send peer B a TEST signal: buy $" + botTestSignalUSD + " of BTC (not from any rule)", "TESTNET",
			[]string{"ton", "signal", "--test", "--usd", botTestSignalUSD}}
	case w.role == "a" && s == "x":
		w.confirm = &botAction{"x", "fill the orders peer B paid for: DEMO market-maker at the tracked price, keep the fee, send receipts", "TESTNET",
			[]string{"ton", "fill"}}
	case w.role == "b" && s == "g":
		return m, m.botRun(botAction{"g", "check the inbox (pays nothing)", "TESTNET", []string{"ton", "follow"}})
	case w.role == "b" && s == "b":
		sig := w.d.St.Peers.Signals
		for i := len(sig) - 1; i >= 0; i-- {
			if x := sig[i]; strings.HasPrefix(x.Verdict, "waiting") {
				w.confirm = &botAction{"b", fmt.Sprintf("buy $%s of %s through peer A: pay testnet TON for signal %s", x.Usd, x.Coin, x.ID), "TESTNET",
					[]string{"ton", "follow", "--confirm", x.ID}}
				return m, nil
			}
		}
		w.msg, w.msgErr = "no signal is waiting for your confirm: g checks the inbox", false
	}
	return m, nil
}

// botPeerSummary: one line for the answers of ton signal / follow / fill (JSON); ok=false for anything else.
func botPeerSummary(out string) (string, bool) {
	var p struct {
		Signal *struct{ ID string }   `json:"signal"`
		Tx     *struct{ Hash string } `json:"tx"`
		Events []map[string]any       `json:"events"`
	}
	if json.Unmarshal([]byte(out), &p) != nil {
		return "", false
	}
	if p.Signal != nil && p.Tx != nil {
		return fmt.Sprintf("signal %s sent on-chain, tx %s", p.Signal.ID, botShort(p.Tx.Hash)), true
	}
	if p.Events == nil {
		return "", false
	}
	var s []string
	for _, e := range p.Events {
		if v, ok := e["verdict"].(string); ok {
			s = append(s, fmt.Sprint(e["signal"], ": ", botVerdict(v)))
		} else if f, ok := e["fill"].(map[string]any); ok {
			s = append(s, fmt.Sprint("order ", f["order"], " filled"))
		}
	}
	if len(s) == 0 {
		return "nothing new", true
	}
	return strings.Join(s, " · "), true
}

func botVerdict(v string) string {
	if strings.HasPrefix(v, "waiting") {
		return "waiting for your confirm: b = buy through peer A"
	}
	return v
}

func botShort(s string) string {
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	if len(s) > 14 {
		return s[:6] + "…" + s[len(s)-4:]
	}
	return s
}

func (m tuiModel) botPeerView(w, h int) string {
	b := m.bot
	st, p := b.d.St, b.d.St.Peers
	var ls []string
	add := func(s ...string) { ls = append(ls, s...) }
	tx := func(link string) string { return dim.Render("tx " + botShort(link)) }
	me := st.TON[b.role]
	title := map[string]string{"a": "Peer A · Viper signal service", "b": "Peer B · your bot"}[b.role]
	add(bold.Render(title) + " " + warn.Render("[TESTNET]") + dim.Render(fmt.Sprintf("  %s  %s TON, testnet coins have no value", botShort(me.Address), me.Balance)))
	if p.Error != "" {
		add(red.Render("  " + p.Error))
	}
	add(warn.Render("  every signal: " + p.Label))
	if b.role == "a" {
		add("", bold.Render("Rules now")+dim.Render("  PREREG 7 paper targets, judged only forward from 2026-12-20"))
		for _, r := range []string{"DON20-BTC", "DON20-ETH", "TSM4-BTC", "TSM4-ETH"} {
			if x, ok := st.Signals.Rules[r]; ok {
				add(fmt.Sprintf("  %-10s %-8s since %s   in-sample Sharpe %s, Holm %s, survives %s", r,
					map[int]string{1: "long +1", -1: "short -1", 0: "flat 0"}[x.Pos], x.Since, x.Sharpe, x.Holm, x.Survives))
			}
		}
		add("", bold.Render("Sent to peer B")+dim.Render("  on-chain messages, newest first"))
		for i := len(p.Sent) - 1; i >= max(0, len(p.Sent)-2); i-- {
			x := p.Sent[i]
			kind := dim.Render("from rule " + x.Rule)
			if x.Test == "1" {
				kind = warn.Render("TEST signal, not from any rule")
			}
			add(fmt.Sprintf("  %s  %s %s $%s  %s  %s", x.ID, x.Coin, strings.ToUpper(x.Side), x.Usd, kind, tx(x.Link)))
		}
		add("", bold.Render("Orders filled")+dim.Render("  DEMO market-maker at the tracked price (no testnet DEX lists BTC)"))
		for i := len(p.Fills) - 1; i >= max(0, len(p.Fills)-2); i-- {
			f := p.Fills[i]
			add(fmt.Sprintf("  %s  paid %.6f TON → %.8f %s @ $%s, fee %.6f TON  receipt %s", f.Order, f.PaidTon, f.Qty, f.Coin, botPrice(f.Px), f.FeeTon, tx(f.Receipt)))
		}
		if len(p.Fills) == 0 {
			add(dim.Render("  none yet"))
		}
		add(fmt.Sprintf("  fees earned: %.6f TON (testnet)", p.FeeTotal))
	} else {
		if l := p.Limits; l != nil {
			c := "OFF"
			if l.Confirm {
				c = "ON"
			}
			add("", bold.Render("Your limits")+dim.Render("  data/peer-b-limits.json, applied by this bot"),
				fmt.Sprintf("  max $%.2f a trade · $%.2f a day · %s · %s only (spot) · manual confirm %s", l.MaxTrade, l.DailyCap,
					strings.Join(l.Allow, ", "), strings.Join(l.Sides, ", "), c),
				dim.Render("  trusts only messages sent from "+botShort(l.Service)+" (peer A)"))
		}
		add("", bold.Render("Inbox")+dim.Render("  signals from peer A, newest first"))
		for i := len(p.Signals) - 1; i >= max(0, len(p.Signals)-2); i-- {
			x := p.Signals[i]
			head := fmt.Sprintf("  %s  %s %s $%s", x.ID, x.Coin, strings.ToUpper(x.Side), x.Usd)
			if x.Test == "1" {
				head += "  " + warn.Render("TEST, not from any rule")
			}
			add(head, dim.Render(fmt.Sprintf("    in-sample Sharpe %s, Holm %s, survives %s · ", x.Sharpe, x.Holm, x.Survives))+tx(x.Link))
			if x.Label != "" {
				add(warn.Render("    " + x.Label))
			}
			switch v := botVerdict(x.Verdict); {
			case strings.HasPrefix(x.Verdict, "waiting"):
				add(green.Render("    → " + v))
			case strings.HasPrefix(x.Verdict, "ordered"):
				add(green.Render("    " + v))
			default:
				add(dim.Render("    " + v))
			}
		}
		add("", bold.Render("Orders")+dim.Render("  paid to peer A in testnet TON, newest first"))
		for i := len(p.Orders) - 1; i >= max(0, len(p.Orders)-2); i-- {
			o := p.Orders[i]
			add(fmt.Sprintf("  %s  $%.2f of %s  paid %.6f TON  %s", o.Order, o.Usd, o.Coin, o.Ton, tx(o.Pay)))
			if f := o.Fill; f != nil {
				add(green.Render(fmt.Sprintf("    filled %s %s @ $%s (DEMO), fee %s TON  ", f.Qty, o.Coin, f.Px, f.FeeTon)) + tx(f.Receipt))
			} else {
				add(dim.Render("    waiting for peer A's fill"))
			}
		}
		if len(p.Orders) == 0 {
			add(dim.Render("  none yet"))
		}
	}
	add("")
	sp := string([]rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")[b.frame%10])
	switch {
	case b.confirm != nil:
		add(warn.Render(fmt.Sprintf("[%s] %s: y = run, any other key = cancel", b.confirm.tag, b.confirm.title)))
	case b.busy != "":
		add(green.Render(sp+" running: ") + b.busy)
	case b.loading:
		add(green.Render(sp + " loading…"))
	case b.msg != "" && b.msgErr:
		add(red.Render(b.msg))
	case b.msg != "":
		add(green.Render(b.msg))
	case b.role == "a":
		add(dim.Render("s send a TEST signal · x fill paid orders · r refresh"))
	default:
		add(dim.Render("g check inbox · b buy the waiting signal through peer A · r refresh"))
	}
	return fullTab(w, h, "Bot · TON peers", ls...)
}
