package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeBotDir(t *testing.T, status string) string {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "data"), 0o755)
	script := "#!/bin/sh\nif [ \"$1\" = status ]; then cat <<'EOF'\n" + status + "\nEOF\nelse echo \"args:$* live:${VIPER_BOT_LIVE:-none}\"; fi\n"
	os.WriteFile(filepath.Join(d, "viper-bot"), []byte(script), 0o755)
	os.WriteFile(filepath.Join(d, "data", "paper.json"), []byte(`{"log":[{"date":"2026-12-15","label":"WAIT","usd":0,"facts":{"price":44306,"week_change_pct":-6.4,"implied_vol_pct":73.6,"realized_vol_pct":87}}]}`), 0o644)
	os.WriteFile(filepath.Join(d, "data", "forward.jsonl"), []byte(`{"decision_day":"2026-12-13","rule":"DCA baseline","carry":{"target_ct":2,"px":44014.2}}`+"\n"), 0o644)
	return d
}

func TestBotPassthroughDropsLive(t *testing.T) {
	d := fakeBotDir(t, "{}")
	t.Setenv("VIPER_BOT_LIVE", "1")
	out, err := botCmd(t.Context(), d, "ton", "peers", "--x").Output()
	if err != nil || strings.TrimSpace(string(out)) != "args:ton peers --x live:none" {
		t.Fatalf("%q %v", out, err)
	}
	t.Setenv("VIPER_BOT_DIR", "")
	if runBotSubcommand([]string{"paper"}) != 2 {
		t.Fatal("no VIPER_BOT_DIR must fail")
	}
}

func TestBotTabRendersFixture(t *testing.T) {
	st := `{"kraken":{"mode":"paper","balances":{"USD":{"total":"10000","available":"10000"}}},
"okx":{"balances":[{"ccy":"BTC","bal":"1.04","usd":"45551.5"},{"ccy":"USDT","bal":"1371.35","usd":"1371.3"}],
"positions":[{"instId":"BTC-USDT-SWAP","posSide":"short","pos":"2","avgPx":"43994.1","markPx":"43980.9","upl":"0.26"}]},
"ton":{"a":{"address":"0QBJsUyFZye5858yJgA9VupJIoXco7zGgf_LLc2fcVByORJS","balance":"1.949","status":"ACTIVE"},"b":{"address":"0QCpafX8ymwMpvpU3k8J2lBexz3Z3efEEgJQc2WbODU770nj","balance":"0.049","status":"ACTIVE"}},
"tracking":{"last_run":"2026-12-17T18:59:43Z","age_min":3.2,"coins":100,"with_ohlcv":58,"gaps":0,"last_error":null,
 "market":{"btc_dom":53.43,"breadth":{"ch24h":{"up":72,"n":75,"share":0.96}},"avg_corr_30d":0.56,"regimes":{"trend-up":0,"range":25,"trend-down":25},"anomalies":0,
  "pinned":[{"symbol":"BTC","price":46151,"ret_24h":0.084,"ret_7d":-0.026,"regime":"trend-down"},{"symbol":"GRAM","price":0.768634,"ret_24h":0.096,"ret_7d":0.009,"regime":"trend-down"}]}},
"signals":{"as_of":"2026-12-16","label":"paper/demo only — not investment advice — no proven edge (0/130)","new_alerts":[],
 "rules":{"DON20-BTC":{"pos":-1,"since":"2026-10-14","sharpe":"0.99","holm":"0.302","survives":"no"}}}}`
	d := fakeBotDir(t, st)
	t.Setenv("VIPER_BOT_DIR", d)
	m := testTUI(t)
	m.w, m.h = 120, 40
	cmd := m.openBot()
	m = feed(m, cmd().(botLoadedMsg))
	v := m.View()
	for _, want := range []string{"WAIT", "44306", "[PAPER]", "[DEMO]", "[TESTNET]", "BTC-USDT-SWAP", "SHORT", "10000", "1.949", "CARRY short 2 ct",
		"[DESCRIPTIVE]", "100 coins, 58 with candles", "BTC dominance 53.4%", "breadth 24h 96% up", "BTC $46,151 +8.4%", "GRAM $0.7686",
		"[PAPER]", "no proven edge (0/130)", "DON20-BTC  short -1", "survives no"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q in:\n%s", want, v)
		}
	}
	m, _ = press(m, runeKey('o'))
	if m.bot.confirm == nil || !strings.Contains(m.View(), "[DEMO] buy $10") {
		t.Fatal("o must ask first")
	}
	m, _ = press(m, runeKey('n'))
	if m.bot.confirm != nil || m.bot.busy != "" {
		t.Fatal("n cancels")
	}
	m, _ = press(m, runeKey('t'), runeKey('y'))
	if m.bot.busy == "" || !strings.Contains(m.View(), "running") {
		t.Fatal("y runs the action with a spinner")
	}
}

func TestBotPrice(t *testing.T) {
	for p, want := range map[float64]string{46151: "46,151", 1486.1: "1,486.10", 0.768634: "0.7686", 57.98: "57.98", 0.00001234: "1.234e-05"} {
		if got := botPrice(p); got != want {
			t.Errorf("%v: %q want %q", p, got, want)
		}
	}
}

func TestBotSummary(t *testing.T) {
	got := botSummary(`{"venue":"okx demo","placed":[{"ordId":"1"}],"order":[{"state":"filled","accFillSz":"0.00022667","avgPx":"44115.4"}]}`)
	if got != "okx demo: filled, 0.00022667 BTC at $44115.4" {
		t.Fatal(got)
	}
	if botSummary("a\nb\nc\nd") != "b | c | d" {
		t.Fatal("tail")
	}
}

func TestBotPeerMode(t *testing.T) {
	st := `{"ton":{"a":{"address":"0QBJsUyFZye5858yJgA9VupJIoXco7zGgf_LLc2fcVByORJS","balance":"0.53","status":"ACTIVE"},"b":{"address":"0QCpafX8ymwMpvpU3k8J2lBexz3Z3efEEgJQc2WbODU770nj","balance":"0.077","status":"ACTIVE"}},
"signals":{"label":"x","rules":{"TSM4-BTC":{"pos":-1,"since":"2026-10-25","sharpe":"0.99","holm":"0.276","survives":"no"}}},
"peers":{"label":"paper/demo — not investment advice — no proven edge (0/130)","limits":{"service":"0QBJsUyFZye5858yJgA9VupJIoXco7zGgf_LLc2fcVByORJS","max_trade_usd":0.05,"daily_cap_usd":0.1,"allow":["BTC","ETH"],"sides":["long"],"confirm":true,"accept_test":true},
 "sent":[{"id":"TEST-1","rule":"TEST","coin":"BTC","side":"long","usd":"0.03","sharpe":"n/a","holm":"n/a","survives":"no","test":"1","link":"https://testnet.tonviewer.com/transaction/450440198531045be4f39c44b93bedc86f978353b7dd9056d01473f4803654a4"}],
 "signals":[{"id":"TSM4-BTC@2026-10-25","coin":"BTC","side":"short","usd":"0.05","sharpe":"0.99","holm":"0.276","survives":"no","test":"0","link":"l1","verdict":"skip: side short is not allowed (this bot: long spot only)"},
  {"id":"TEST-1","coin":"BTC","side":"long","usd":"0.03","sharpe":"n/a","holm":"n/a","survives":"no","test":"1","link":"l2","label":"paper/demo — not investment advice — no proven edge (0/130)","verdict":"waiting for your confirm: viper-bot ton follow --confirm TEST-1"}],
 "orders":[{"order":"o1","sig":"TEST-0","coin":"BTC","usd":0.05,"ton":0.065701,"pay":"p","fill":{"order":"o1","qty":"1.0834006e-06","px":"46151","fee_ton":"0.000650505","demo":"1","receipt":"r"}}],
 "fills":[{"order":"o1","coin":"BTC","paid_ton":0.065701,"fee_ton":0.000650505,"px":46151,"qty":1.0834e-06,"receipt":"https://testnet.tonviewer.com/transaction/c693da70"}],"fee_total_ton":0.000650505}}`
	d := fakeBotDir(t, st)
	t.Setenv("VIPER_BOT_DIR", d)
	open := func(role string) tuiModel {
		t.Setenv("VIPER_BOT_PEER", role)
		m := testTUI(t)
		m.w, m.h = 110, 34
		return feed(m, m.openBot()().(botLoadedMsg))
	}
	b := open("b")
	v := b.View()
	for _, want := range []string{"Peer B · your bot", "[TESTNET]", "max $0.05 a trade · $0.10 a day · BTC, ETH · long only (spot) · manual confirm ON",
		"TEST-1  BTC LONG $0.03", "TEST, not from any rule", "survives no", "no proven edge (0/130)", "→ waiting for your confirm: b = buy through peer A",
		"skip: side short", "filled 1.0834006e-06 BTC @ $46151 (DEMO)"} {
		if !strings.Contains(v, want) {
			t.Errorf("B: missing %q in:\n%s", want, v)
		}
	}
	b, _ = press(b, runeKey('b'))
	if b.bot.confirm == nil || !strings.Contains(b.View(), "[TESTNET] buy $0.03 of BTC through peer A: pay testnet TON for signal TEST-1") ||
		strings.Join(b.bot.confirm.args, " ") != "ton follow --confirm TEST-1" {
		t.Fatal("b must ask first, for the waiting signal")
	}
	b, _ = press(b, runeKey('y'))
	if b.bot.busy == "" {
		t.Fatal("y runs it")
	}
	a := open("a")
	v = a.View()
	for _, want := range []string{"Peer A · Viper signal service", "TSM4-BTC   short -1", "TEST-1  BTC LONG $0.03  TEST signal, not from any rule", "tx 450440…54a4",
		"paid 0.065701 TON → 0.00000108 BTC @ $46,151, fee 0.000651 TON", "fees earned: 0.000651 TON"} {
		if !strings.Contains(v, want) {
			t.Errorf("A: missing %q in:\n%s", want, v)
		}
	}
	a, _ = press(a, runeKey('b'))
	if a.bot.confirm != nil {
		t.Fatal("b is B's key only")
	}
	a, _ = press(a, runeKey('s'))
	if a.bot.confirm == nil || strings.Join(a.bot.confirm.args, " ") != "ton signal --test --usd 0.03" {
		t.Fatal("s asks to send the test signal")
	}
}

func TestBotPeerSummary(t *testing.T) {
	for out, want := range map[string]string{
		`{"signal":{"id":"TEST-9"},"tx":{"hash":"450440198531045be4f39c44b93bedc86f978353b7dd9056d01473f4803654a4"}}`:                          "signal TEST-9 sent on-chain, tx 450440…54a4",
		`{"limits":{},"events":[{"signal":"TEST-9","verdict":"waiting for your confirm: viper-bot ton follow --confirm TEST-9"}],"orders":[]}`: "TEST-9: waiting for your confirm: b = buy through peer A",
		`{"events":[{"fill":{"order":"o5"}}],"fills":1}`: "order o5 filled",
		`{"events":[],"orders":[]}`:                      "nothing new",
	} {
		if got := botSummary(out); got != want {
			t.Errorf("%s: %q", out, got)
		}
	}
}
