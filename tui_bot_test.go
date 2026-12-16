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
"ton":{"a":{"address":"0QBJsUyFZye5858yJgA9VupJIoXco7zGgf_LLc2fcVByORJS","balance":"1.949","status":"ACTIVE"},"b":{"address":"0QCpafX8ymwMpvpU3k8J2lBexz3Z3efEEgJQc2WbODU770nj","balance":"0.049","status":"ACTIVE"}}}`
	d := fakeBotDir(t, st)
	t.Setenv("VIPER_BOT_DIR", d)
	m := testTUI(t)
	m.w, m.h = 120, 40
	cmd := m.openBot()
	m = feed(m, cmd().(botLoadedMsg))
	v := m.View()
	for _, want := range []string{"WAIT", "44306", "[PAPER]", "[DEMO]", "[TESTNET]", "BTC-USDT-SWAP", "SHORT", "10000", "1.949", "CARRY short 2 ct"} {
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

func TestBotSummary(t *testing.T) {
	got := botSummary(`{"venue":"okx demo","placed":[{"ordId":"1"}],"order":[{"state":"filled","accFillSz":"0.00022667","avgPx":"44115.4"}]}`)
	if got != "okx demo: filled, 0.00022667 BTC at $44115.4" {
		t.Fatal(got)
	}
	if botSummary("a\nb\nc\nd") != "b | c | d" {
		t.Fatal("tail")
	}
}
