package main

import "testing"

// The wallet answers in the Russian layout too (м = v), arrows switch the version and Enter opens the send form.
func TestWalletKeysLayoutArrowsEnter(t *testing.T) {
	m, _, _, _, _ := walletTUI(t)
	m, cmd := press(m, kCtrlW)
	m = exec(m, cmd)
	start := m.wallet.ver
	m, cmd = press(m, runeKey('м'))
	m = exec(m, cmd)
	if m.wallet.ver == start {
		t.Fatal("м (v in the Russian layout) must switch the version")
	}
	m, cmd = press(m, kUp)
	m = exec(m, cmd)
	if m.wallet.ver != start {
		t.Fatalf("up must go back to %s, got %s", start, m.wallet.ver)
	}
	m, _ = press(m, kEnter)
	if m.wal.state != wsForm {
		t.Fatal("Enter must open the send form")
	}
}
