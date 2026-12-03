package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"testing"
)

func TestSendTargetKeyOrAddress(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	main := newWalletCtl(nil, "mainnet", walletConfig{})
	test := newWalletCtl(nil, "testnet", walletConfig{})
	key := hex.EncodeToString(pub)

	fromKey, err := main.sendTarget(key)
	if err != nil || fromKey.IsBounceable() {
		t.Fatalf("key -> %v %v", fromKey, err)
	}
	mainAddr := fromKey.Bounce(true).String() // EQ…, mainnet friendly
	got, err := main.sendTarget(" " + mainAddr + " ")
	if err != nil || got.String() != mainAddr {
		t.Fatalf("friendly address -> %v %v", got, err)
	}
	if _, err := test.sendTarget(mainAddr); err == nil || !strings.Contains(err.Error(), "mainnet address") {
		t.Fatalf("mainnet address on testnet must be refused, got %v", err)
	}
	tAddr := fromKey.Testnet(true).String()
	if _, err := main.sendTarget(tAddr); err == nil || !strings.Contains(err.Error(), "testnet address") {
		t.Fatalf("testnet address on mainnet must be refused, got %v", err)
	}
	raw := "0:" + strings.Repeat("ab", 32)
	if a, err := main.sendTarget(raw); err != nil || a.IsBounceable() || a.IsTestnetOnly() {
		t.Fatalf("raw -> %v %v", a, err)
	}
	broken := mainAddr[:len(mainAddr)-1] + map[bool]string{true: "A", false: "B"}[mainAddr[len(mainAddr)-1] != 'A']
	for _, bad := range []string{"hello", broken, "0:zz", key[:62]} {
		if _, err := main.sendTarget(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestWalletArgsSendToAddress(t *testing.T) {
	a, err := parseWalletArgs("/wallet send 0.5 to EQabc")
	if err != nil || a.to != "EQabc" {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestTUIWalletSendToAddress(t *testing.T) {
	m, _, ch, _, _ := walletTUI(t)
	addr := "0:" + strings.Repeat("cd", 32)
	want, _ := m.wallet.sendTarget(addr)
	m = typeText(m, "/wallet send 0.2 to "+addr)
	m, cmd := press(m, kEnter)
	m = exec(m, cmd)
	if m.wal.state != wsConfirm || !strings.Contains(m.wal.prompt, want.String()) || strings.Contains(m.wal.prompt, "Anna") {
		t.Fatalf("the address, not the open chat, must be the recipient: %+v", m.wal)
	}
	m, cmd = press(m, kY)
	m = exec(m, cmd)
	if len(ch.sends) != 1 || ch.sends[0].to.String() != want.String() {
		t.Fatalf("sends %+v", ch.sends)
	}
}
