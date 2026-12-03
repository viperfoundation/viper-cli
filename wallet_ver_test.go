package main

import (
	"crypto/ed25519"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
	"github.com/xssnick/tonutils-go/ton/wallet"
)

// Vectors from tonutils-go seed_test.go TestLedgerCompatibleSeedLoad (Ledger-derived key, addresses computed by
// the Ledger/TON apps, not by this code): the same address per version, compared by account id.
func TestWalletVersionAddressVectors(t *testing.T) {
	seed := strings.Fields("prison fuel story response target drill domain fitness heavy mixed meat lend father kiwi before elite exile fee swing make alcohol journey volcano tobacco")
	w, err := wallet.FromSeedWithOptions(nil, seed, wallet.V3R2, wallet.WithLedger())
	if err != nil {
		t.Fatal(err)
	}
	pub := w.PrivateKey().Public().(ed25519.PublicKey)
	for _, c := range []struct{ ver, net, want string }{
		{"v3r2", "mainnet", "UQAnnVwSCsdM-Tukh4qxzSySbtts9HP3tOgR1oQ_bR9wTy39"},
		{"v4r2", "mainnet", "UQDNrm1gX7-Vn3_dF-CsUcBqxKG-xqnGqEtHv2opLn9kso_F"},
		{"v5r1", "mainnet", "UQA_IG06Eebapl2jBgH_UX64VG8wb0DDmEI9jWhKWBji220F"},
		{"v5r1", "testnet", "UQCa2r5G2qvZkV0UobPVrAwaF1ykeETpJkUVbhtSOJdTd0ZV"}, // network id -3 changes the V5 address
	} {
		got, err := walletAddressVer(pub, c.ver, c.net)
		if err != nil {
			t.Fatal(err)
		}
		if want := address.MustParseAddr(c.want); string(got.Data()) != string(want.Data()) {
			t.Errorf("%s %s: %s, want account of %s", c.ver, c.net, got, c.want)
		}
	}
	if a, _ := walletAddress(pub, "mainnet"); a.String() != mustVer(t, pub, "v3r2", "mainnet") {
		t.Error("walletAddress must stay V3R2")
	}
}

func mustVer(t *testing.T, pub ed25519.PublicKey, v, n string) string {
	a, err := walletAddressVer(pub, v, n)
	if err != nil {
		t.Fatal(err)
	}
	return a.String()
}

func TestInfoFromAccountStatuses(t *testing.T) {
	acc := func(st tlb.AccountStatus) *tlb.Account {
		return &tlb.Account{IsActive: true, LastTxLT: 7, State: &tlb.AccountState{AccountStorage: tlb.AccountStorage{Status: st, Balance: tlb.MustFromTON("1.25")}}}
	}
	for _, c := range []struct {
		acc  *tlb.Account
		want string
		bal  string
	}{
		{acc(tlb.AccountStatusActive), "active", "1.25"},
		{acc(tlb.AccountStatusUninit), "uninit", "1.25"}, // an uninit account holds TON: shown, not 0
		{acc(tlb.AccountStatusFrozen), "frozen", "1.25"},
		{acc(tlb.AccountStatusNonExist), "nonexist", "1.25"},
		{&tlb.Account{IsActive: false}, "nonexist", "0"}, // address absent from the proof
		{nil, "nonexist", "0"},
	} {
		got := infoFromAccount(c.acc)
		if got.Status != c.want || got.Balance.String() != c.bal {
			t.Errorf("%+v: %s %s, want %s %s", c.acc, got.Status, got.Balance.String(), c.want, c.bal)
		}
	}
	if infoFromAccount(acc(tlb.AccountStatusUninit)).LastLT != 7 {
		t.Error("last tx lt lost")
	}
}

// The classic cause: TON sits at the V4R2 address, the V3R2 view is empty. The overview shows where it is.
func TestOverviewShowsWhereTheTONSits(t *testing.T) {
	s, ch, _, _ := walletSession(t, walletConfig{}, false)
	pub := s.wallet.key.Public().(ed25519.PublicKey)
	ch.accts = map[string]acctInfo{mustVer(t, pub, "v4r2", "testnet"): {Status: "uninit", Balance: tlb.MustFromTON("1.25")}}
	out := dispatchOut(t, s, "/wallet")
	mustContain(t, out, "V4R2", mustVer(t, pub, "v4r2", "testnet"), "uninit, 1.25 TON", "V3R2 (selected)", "nonexist, 0 TON")
	if err := s.wallet.setVersion("v4r2"); err != nil {
		t.Fatal(err)
	}
	rows, err := s.wallet.overview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r, err := selectedRow(rows)
	if err != nil || r.Ver != "v4r2" || r.Info.Status != "uninit" || r.Info.Balance.String() != "1.25" {
		t.Fatalf("selected %+v %v", r, err)
	}
	if got := statusLine(r.Info); got != "uninit · 1.25 TON · your first send activates it" {
		t.Error(got)
	}
}

func TestVersionSwitchPersistsAndDrivesTheWallet(t *testing.T) {
	s, _, _, _ := walletSession(t, walletConfig{Bouncers: []string{"EQBvW8Z5huBkMJYdnfAEM5JqTNkuWX3diqYENkWsIL0XggGG"}}, false)
	w := s.wallet
	seen := map[string]bool{}
	for _, v := range walletVersions {
		out := dispatchOut(t, s, "/wallet version "+v)
		a, _ := w.myAddress()
		mustContain(t, out, strings.ToUpper(v), a.String())
		// the tonutils wallet every send/activate goes through is of the selected version, same address
		tw, err := w.tonWallet(nil)
		if err != nil {
			t.Fatal(err)
		}
		if string(tw.WalletAddress().Data()) != string(a.Data()) {
			t.Errorf("%s: send wallet %s != shown %s", v, tw.WalletAddress(), a)
		}
		seen[a.String()] = true
	}
	if len(seen) != 3 {
		t.Errorf("three versions must give three addresses: %v", seen)
	}
	b, _ := os.ReadFile(w.cfgPath)
	var disk walletConfig
	if err := json.Unmarshal(b, &disk); err != nil || disk.Version != "v5r1" || len(disk.Bouncers) != 1 {
		t.Fatalf("saved %s %v", b, err)
	}
	cfg, _ := loadWalletConfig(w.cfgPath)
	if w2 := newWalletCtl(w.key, "testnet", cfg); w2.ver != "v5r1" {
		t.Error("version not restored from wallet.json")
	}
	if out := dispatchOut(t, s, "/wallet version v9"); !strings.Contains(out, "want v3r2, v4r2 or v5r1") || w.ver != "v5r1" {
		t.Errorf("bad version accepted: %s", out)
	}
}

// A send to an EQ… (bounceable) address is still non-bounceable, so it cannot bounce off an uninit recipient.
func TestSendToFriendlyAddressIsNonBounceable(t *testing.T) {
	s, ch, _, _ := walletSession(t, walletConfig{}, true)
	to := address.MustParseAddr(fixedMainnetAddr).Testnet(true).Bounce(true).String()
	dispatchOut(t, s, "/wallet send 0.1 to "+to)
	if len(ch.sends) != 1 || ch.sends[0].bounce {
		t.Fatalf("sends %+v", ch.sends)
	}
}

func TestWalletTabShowsVersionAndStatus(t *testing.T) {
	m, _, ch, _, _ := walletTUI(t)
	pub := m.wallet.key.Public().(ed25519.PublicKey)
	ch.accts = map[string]acctInfo{mustVer(t, pub, "v3r2", "testnet"): {Status: "uninit", Balance: tlb.MustFromTON("1.25")}}
	for _, size := range [][2]int{{60, 16}, {80, 24}} {
		m.w, m.h = size[0], size[1]
		m, cmd := press(m, kCtrlW)
		m = exec(m, cmd)
		v := ansi.Strip(m.View())
		t.Logf("%dx%d\n%s", size[0], size[1], v)
		for _, want := range []string{"V3R2", "uninit", "1.25"} {
			if !strings.Contains(v, want) {
				t.Errorf("%dx%d: no %q", size[0], size[1], want)
			}
		}
		if !strings.Contains(v, "↑↓ ver") && !strings.Contains(v, "↑↓ version") {
			t.Errorf("%dx%d: key hints cut off", size[0], size[1])
		}
		if size[0] == 80 && !strings.Contains(v, "first send activates it") {
			t.Error("no activation hint")
		}
		m, cmd = press(m, runeKey('v'))
		m = exec(m, cmd)
		if m.wallet.ver != "v4r2" || !strings.Contains(ansi.Strip(m.View()), "V4R2") {
			t.Fatalf("v did not switch: %s", m.wallet.ver)
		}
		m.wallet.setVersion("v3r2")
	}
}
