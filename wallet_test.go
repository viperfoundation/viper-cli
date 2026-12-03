package main

import (
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
	"github.com/xssnick/tonutils-go/ton/wallet"
)

// Fixed identity: seed 00 01 02 … 1f. Pinned once from walletAddress (cross-checked against tonutils-go below).
const (
	fixedTestnetAddr = "kQDk-73OzZiv_ffXAbZVEGZOcjbIwBA-6CzHu9U46xUjms3S"
	fixedMainnetAddr = "EQDk-73OzZiv_ffXAbZVEGZOcjbIwBA-6CzHu9U46xUjmnZY"
)

func fixedKey() ed25519.PrivateKey {
	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = byte(i)
	}
	return ed25519.NewKeyFromSeed(seed)
}

func TestWalletAddressMatchesTonutilsAndPin(t *testing.T) {
	k := fixedKey()
	w, err := wallet.FromPrivateKeyWithOptions(k, wallet.V3R2) // what the app builds (DefaultSubwallet)
	if err != nil {
		t.Fatal(err)
	}
	if w.GetSubwalletID() != wallet.DefaultSubwallet {
		t.Fatal("not the default subwallet")
	}
	for net, pin := range map[string]string{"testnet": fixedTestnetAddr, "mainnet": fixedMainnetAddr} {
		got, err := walletAddress(k.Public().(ed25519.PublicKey), net)
		if err != nil {
			t.Fatal(err)
		}
		if got.String() != pin {
			t.Errorf("%s: %s, pinned %s", net, got, pin)
		}
		want := w.WalletAddress().Testnet(net == "testnet").Bounce(true)
		if got.String() != want.String() {
			t.Errorf("%s: %s differs from tonutils-go %s", net, got, want)
		}
	}
}

func TestParseWalletArgs(t *testing.T) {
	pk := strings.Repeat("ab", 32)
	ok := map[string]walletArgs{
		"/wallet":                       {sub: ""},
		"/wallet create":                {sub: "create"},
		"/wallet activate":              {sub: "activate"},
		"/wallet send 1.5":              {sub: "send", amount: tlb.MustFromTON("1.5")},
		"/wallet send 0.1 to " + pk:     {sub: "send", amount: tlb.MustFromTON("0.1"), to: pk},
		"/wallet  send   2   to  " + pk: {sub: "send", amount: tlb.MustFromTON("2"), to: pk},
	}
	for in, want := range ok {
		got, err := parseWalletArgs(in)
		if err != nil || got.sub != want.sub || got.to != want.to || got.amount.Nano().Cmp(want.amount.Nano()) != 0 {
			t.Errorf("%q: %+v %v, want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"/wallet send", "/wallet send abc", "/wallet send 0", "/wallet send -1", "/wallet send 1 to",
		"/wallet send 1 for " + pk, "/wallet create x", "/wallet bogus", "/wallet send 1 to " + pk + " x"} {
		if _, err := parseWalletArgs(in); err == nil {
			t.Errorf("%q must be rejected", in)
		}
	}
}

func TestRegistryListsEveryCommand(t *testing.T) {
	want := []string{"/history", "/msg", "/online", "/p2p", "/password", "/wallet", "exit"}
	got := commandsMatching("")
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("commands %v, want %v", got, want)
	}
	if g := commandsMatching("/"); len(g) != 6 {
		t.Errorf(`"/" lists %v`, g)
	}
	for _, c := range registry {
		if c.Usage == "" || c.Help == "" || c.Run == nil {
			t.Errorf("incomplete command %+v", c)
		}
	}
}

type fakeChain struct {
	bal   tlb.Coins
	sends []sentTx
	accts map[string]acctInfo // by friendly address; nil = every address is active with bal
}
type sentTx struct {
	to     *address.Address
	amount tlb.Coins
	bounce bool
}

func (f *fakeChain) Account(_ context.Context, a *address.Address) (acctInfo, error) {
	if f.accts == nil {
		return acctInfo{Status: "active", Balance: f.bal}, nil
	}
	if i, ok := f.accts[a.String()]; ok {
		return i, nil
	}
	return acctInfo{Status: "nonexist"}, nil
}
func (f *fakeChain) Send(_ context.Context, to *address.Address, a tlb.Coins, b bool) ([]byte, error) {
	f.sends = append(f.sends, sentTx{to, a, b})
	return []byte{0xde, 0xad}, nil
}

// walletSession: identity = fixedKey, a fake chain, a fake relay that records every query, and a scripted answer to y/N.
func walletSession(t *testing.T, cfg walletConfig, answer bool) (*session, *fakeChain, *fakeRelay, *[]string) {
	t.Helper()
	p := party{pub: fixedKey().Public().(ed25519.PublicKey), priv: fixedKey()}
	c := p.client()
	relay := &fakeRelay{}
	c.rldp = relay
	ch := &fakeChain{bal: tlb.MustFromTON("1.25")}
	w := newWalletCtl(p.priv, "testnet", cfg)
	w.cfgPath = filepath.Join(t.TempDir(), walletConfigFile)
	w.connect = func(context.Context) (walletChain, error) { return ch, nil }
	var prompts []string
	s := &session{c: c, wallet: w, confirm: func(q string) bool { prompts = append(prompts, q); return answer }}
	return s, ch, relay, &prompts
}

func dispatchOut(t *testing.T, s *session, line string) string {
	t.Helper()
	return captureStdout(t, func() { s.dispatch(line) })
}

func TestWalletShowsAddressAndBalance(t *testing.T) {
	s, _, relay, _ := walletSession(t, walletConfig{}, false)
	out := dispatchOut(t, s, "/wallet")
	mustContain(t, out, fixedTestnetAddr, "Balance: 1.25 TON")
	mustContain(t, dispatchOut(t, s, "/wallet create"), fixedTestnetAddr)
	if len(relay.queries) != 0 {
		t.Errorf("wallet commands reached the relay: %v", relay.queries)
	}
}

func TestWalletSendIsInternalAndUsesLastPeer(t *testing.T) {
	s, ch, relay, prompts := walletSession(t, walletConfig{}, true)
	peer := newParty(t)

	mustContain(t, dispatchOut(t, s, "/wallet send 0.3"), "no chat partner yet")
	if len(ch.sends) != 0 {
		t.Fatal("sent without a peer")
	}

	s.c.setLastPeer(peer.hex()) // as after /msg or an incoming message
	out := dispatchOut(t, s, "/wallet send 0.3")
	mustContain(t, out, "Sent 0.3 TON. tx hash: dead")
	if len(ch.sends) != 1 || ch.sends[0].bounce {
		t.Fatalf("sends %+v", ch.sends)
	}
	want, _ := walletAddress(peer.pub, "testnet")
	if ch.sends[0].to.StringRaw() != want.StringRaw() || ch.sends[0].amount.Nano().Int64() != 300000000 {
		t.Errorf("sent to %s, want %s", ch.sends[0].to, want)
	}
	if len(*prompts) != 1 || !strings.Contains((*prompts)[0], want.Bounce(false).String()) || !strings.Contains((*prompts)[0], "testnet") {
		t.Errorf("prompt %q", *prompts)
	}

	// explicit `to` wins over the last peer
	other := newParty(t)
	dispatchOut(t, s, "/wallet send 1 to "+other.hex())
	if w2, _ := walletAddress(other.pub, "testnet"); ch.sends[1].to.StringRaw() != w2.StringRaw() {
		t.Error("explicit recipient ignored")
	}
	mustContain(t, dispatchOut(t, s, "/wallet send 1 to nothex"), "not a public key")

	if len(relay.queries) != 0 {
		t.Errorf("an internal command was sent to the relay: %v", relay.queries)
	}
}

func TestWalletSendRefusedSendsNothing(t *testing.T) {
	s, ch, relay, prompts := walletSession(t, walletConfig{}, false)
	s.c.setLastPeer(newParty(t).hex())
	out := dispatchOut(t, s, "/wallet send 5")
	mustContain(t, out, "cancelled, nothing sent")
	if len(ch.sends) != 0 || len(relay.queries) != 0 || len(*prompts) != 1 {
		t.Errorf("sends %v queries %v prompts %v", ch.sends, relay.queries, *prompts)
	}
}

func TestLastPeerTracksSendAndReceive(t *testing.T) {
	a, b, c := newParty(t), newParty(t), newParty(t)
	ca := a.client()
	ca.rldp = &fakeRelay{sent: make(chan struct{}, 4)}
	if err := ca.SendMessage(b.hex(), "hi"); err != nil {
		t.Fatal(err)
	}
	if ca.lastPeerKey() != b.hex() {
		t.Error("send did not set the peer")
	}
	if err := ca.SendMessage("zz", "x"); err == nil || ca.lastPeerKey() != b.hex() {
		t.Error("a failed send must not change the peer")
	}
	_ = c
}

func TestWalletActivate(t *testing.T) {
	// no bouncer: clear warning, nothing asked, nothing sent
	s, ch, _, prompts := walletSession(t, walletConfig{}, true)
	mustContain(t, dispatchOut(t, s, "/wallet activate"), "[warn] no bouncer configured")
	if len(ch.sends) != 0 || len(*prompts) != 0 {
		t.Fatal("activated without a bouncer")
	}

	bouncer := "kQDk-73OzZiv_ffXAbZVEGZOcjbIwBA-6CzHu9U46xUjms3S"
	s, ch, relay, _ := walletSession(t, walletConfig{Bouncers: []string{bouncer, "second"}}, true)
	mustContain(t, dispatchOut(t, s, "/wallet activate"), "tx hash")
	if len(ch.sends) != 1 || ch.sends[0].to.String() != bouncer || ch.sends[0].amount.Nano().Int64() != 50000000 {
		t.Fatalf("sends %+v", ch.sends) // first bouncer only, default 0.05 TON
	}
	s, ch, _, _ = walletSession(t, walletConfig{Bouncers: []string{bouncer}, ActivateAmount: "0.2"}, true)
	dispatchOut(t, s, "/wallet activate")
	if ch.sends[0].amount.Nano().Int64() != 200000000 {
		t.Errorf("configured amount ignored: %+v", ch.sends)
	}
	if len(relay.queries) != 0 {
		t.Error("activate reached the relay")
	}
	s, _, _, _ = walletSession(t, walletConfig{Bouncers: []string{"garbage"}}, true)
	mustContain(t, dispatchOut(t, s, "/wallet activate"), "bad bouncer address")
}

func TestLoadWalletConfig(t *testing.T) {
	dir := t.TempDir()
	if cfg, err := loadWalletConfig(filepath.Join(dir, "none.json")); err != nil || len(cfg.Bouncers) != 0 {
		t.Fatalf("missing file must be an empty config: %v %v", cfg, err)
	}
	p := filepath.Join(dir, "wallet.json")
	os.WriteFile(p, []byte(`{"bouncers":["a","b"],"activate_amount":"0.1"}`), 0o600)
	if cfg, err := loadWalletConfig(p); err != nil || len(cfg.Bouncers) != 2 || cfg.ActivateAmount != "0.1" {
		t.Errorf("%v %v", cfg, err)
	}
	os.WriteFile(p, []byte(`{`), 0o600)
	if _, err := loadWalletConfig(p); err == nil {
		t.Error("broken json accepted")
	}
}

func TestUnknownCommandUnchanged(t *testing.T) {
	s, _, _, _ := walletSession(t, walletConfig{}, false)
	for _, l := range []string{"", "/MSG x y", "/send abcd hi", "/msg", "/wallets"} {
		mustContain(t, dispatchOut(t, s, l), "[warn] Unknown command. Use /msg, /history or /online")
	}
}
