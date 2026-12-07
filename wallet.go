package main

// TON wallet commands (raw mode). The identity key IS the wallet key, as in the app: wallet V3R2 (default; V4R2 and
// V5R1 selectable) with the default subwallet. /wallet commands are internal: they never go to the relay as chat messages.

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/liteclient"
	"github.com/xssnick/tonutils-go/tlb"
	"github.com/xssnick/tonutils-go/ton"
	"github.com/xssnick/tonutils-go/ton/wallet"
)

const (
	walletConfigFile      = "wallet.json"
	defaultActivateAmount = "0.05"
	testnetConfigURL      = "https://ton.org/testnet-global.config.json"
	mainnetConfigURL      = "https://ton.org/global.config.json"
)

// walletConfig is wallet.json next to config.json: {"bouncers": ["EQ…"], "activate_amount": "0.05", "version": "v3r2"}.
type walletConfig struct {
	Bouncers       []string `json:"bouncers"`
	ActivateAmount string   `json:"activate_amount"`
	Version        string   `json:"version,omitempty"` // v3r2 (default) | v4r2 | v5r1; never stored in the key file
}

var walletVersions = []string{"v3r2", "v4r2", "v5r1"}

func parseWalletVersion(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "v3r2", nil
	}
	for _, v := range walletVersions {
		if s == v {
			return v, nil
		}
	}
	return "", fmt.Errorf("wallet version %q: want v3r2, v4r2 or v5r1", s)
}

func saveWalletConfig(path string, cfg walletConfig) error {
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// versionConfig is the tonutils version and subwallet for ver. V5R1 carries the network id (mainnet -239, testnet -3)
// in its data, so the same key has different V5 addresses per network.
func versionConfig(ver, net string) (wallet.VersionConfig, uint32) {
	switch ver {
	case "v4r2":
		return wallet.V4R2, wallet.DefaultSubwallet
	case "v5r1":
		id := int32(wallet.MainnetGlobalID)
		if net == "testnet" {
			id = wallet.TestnetGlobalID
		}
		return wallet.ConfigV5R1Final{NetworkGlobalID: id}, 0
	}
	return wallet.V3R2, wallet.DefaultSubwallet
}

// acctInfo is what the chain says about one address: status active|uninit|frozen|nonexist, balance (an uninit account
// can hold TON), and the last transaction lt.
type acctInfo struct {
	Status  string
	Balance tlb.Coins
	LastLT  uint64
}

// infoFromAccount maps tonutils' account. Its IsActive means "the account exists on chain" (getstate.go:67, false when
// the address is absent from the proof), NOT "the contract is deployed": State.Status says that.
func infoFromAccount(acc *tlb.Account) acctInfo {
	if acc == nil || !acc.IsActive || acc.State == nil {
		return acctInfo{Status: "nonexist"}
	}
	st := map[tlb.AccountStatus]string{tlb.AccountStatusActive: "active", tlb.AccountStatusUninit: "uninit",
		tlb.AccountStatusFrozen: "frozen"}[acc.State.Status]
	if st == "" {
		st = "nonexist"
	}
	return acctInfo{Status: st, Balance: acc.State.Balance, LastLT: acc.LastTxLT}
}

func loadWalletConfig(path string) (walletConfig, error) {
	var cfg walletConfig
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// walletChain is the network part; tests replace it, so only the build-tagged tests touch a network.
type walletChain interface {
	// Account reads any address: status, balance and last tx lt straight from the account state.
	Account(ctx context.Context, addr *address.Address) (acctInfo, error)
	// Send returns the hash of the wallet's transaction. The wallet's stateInit rides along while the account is not active.
	Send(ctx context.Context, to *address.Address, amount tlb.Coins, bounce bool) ([]byte, error)
}

type walletCtl struct {
	key     ed25519.PrivateKey
	net     string // "testnet" or "mainnet"
	cfg     walletConfig
	ver     string // v3r2 | v4r2 | v5r1: every address, send and activate uses it
	cfgPath string // where a version switch is saved
	connect func(ctx context.Context) (walletChain, error)
	// mconnect: the Market tab's chain (getters, transfers with a body); nil = the same liteserver connection.
	mconnect func(ctx context.Context) (marketChain, error)
}

func newWalletCtl(key ed25519.PrivateKey, net string, cfg walletConfig) *walletCtl {
	ver, err := parseWalletVersion(cfg.Version)
	if err != nil {
		ver = "v3r2"
	}
	w := &walletCtl{key: key, net: net, cfg: cfg, ver: ver, cfgPath: walletConfigFile}
	w.connect = w.liteConnect
	return w
}

// walletAddressVer is the address of an Ed25519 public key for one wallet version, in the form the app shows
// (bounceable; testnet flag by network).
func walletAddressVer(pub ed25519.PublicKey, ver, net string) (*address.Address, error) {
	cfg, sub := versionConfig(ver, net)
	a, err := wallet.AddressFromPubKey(pub, cfg, sub)
	if err != nil {
		return nil, err
	}
	return a.Testnet(net == "testnet").Bounce(true), nil
}

// walletAddress is the V3R2 address (the app's wallet, and what a peer's key stands for).
func walletAddress(pub ed25519.PublicKey, net string) (*address.Address, error) {
	return walletAddressVer(pub, "v3r2", net)
}

func (w *walletCtl) myAddress() (*address.Address, error) {
	return walletAddressVer(w.key.Public().(ed25519.PublicKey), w.ver, w.net)
}

// setVersion switches the wallet version and saves it to wallet.json (other settings kept).
func (w *walletCtl) setVersion(v string) error {
	v, err := parseWalletVersion(v)
	if err != nil {
		return err
	}
	cfg := w.cfg
	cfg.Version = v
	if err := saveWalletConfig(w.cfgPath, cfg); err != nil {
		return fmt.Errorf("version not saved: %w", err)
	}
	w.cfg, w.ver = cfg, v
	return nil
}

// verRow is one version's address and chain state, so the user sees where the TON actually sits.
type verRow struct {
	Ver, Addr string
	Info      acctInfo
	Err       error
	Selected  bool
}

func (w *walletCtl) overview(ctx context.Context) ([]verRow, error) {
	ch, err := w.connect(ctx)
	if err != nil {
		return nil, err
	}
	var rows []verRow
	for _, v := range walletVersions {
		a, err := walletAddressVer(w.key.Public().(ed25519.PublicKey), v, w.net)
		if err != nil {
			return nil, err
		}
		r := verRow{Ver: v, Addr: a.String(), Selected: v == w.ver}
		r.Info, r.Err = ch.Account(ctx, a)
		rows = append(rows, r)
	}
	return rows, nil
}

// selected is the row of the chosen version; an error there is the overall error.
func selectedRow(rows []verRow) (verRow, error) {
	for _, r := range rows {
		if r.Selected {
			return r, r.Err
		}
	}
	return verRow{}, errors.New("no wallet version selected")
}

// statusLine words the selected wallet's state for the user.
func statusLine(i acctInfo) string {
	switch i.Status {
	case "uninit":
		return fmt.Sprintf("uninit · %s TON · your first send activates it", i.Balance.String())
	case "nonexist":
		return "not on chain yet · no TON at this address"
	case "frozen":
		return fmt.Sprintf("frozen · %s TON", i.Balance.String())
	}
	return "active"
}

// tonWallet is the tonutils wallet of the selected version; its send attaches the StateInit while the account is not active.
func (w *walletCtl) tonWallet(api wallet.TonAPI) (*wallet.Wallet, error) {
	cfg, _ := versionConfig(w.ver, w.net)
	return wallet.FromPrivateKey(api, w.key, cfg)
}

type liteChain struct {
	w   *wallet.Wallet
	api ton.APIClientWrapped
}

func (w *walletCtl) liteConnect(ctx context.Context) (walletChain, error) {
	url := testnetConfigURL
	if w.net == "mainnet" {
		url = mainnetConfigURL
	}
	pool := liteclient.NewConnectionPool()
	if err := pool.AddConnectionsFromConfigUrl(ctx, url); err != nil {
		return nil, fmt.Errorf("connect to %s liteservers: %w", w.net, err)
	}
	api := ton.NewAPIClient(pool).WithRetry()
	wl, err := w.tonWallet(api)
	if err != nil {
		return nil, err
	}
	return &liteChain{w: wl, api: api}, nil
}

// Account reads the state itself: wallet.GetBalance returns 0 for anything but IsActive and says nothing of the status.
func (l *liteChain) Account(ctx context.Context, addr *address.Address) (acctInfo, error) {
	blk, err := l.api.CurrentMasterchainInfo(ctx)
	if err != nil {
		return acctInfo{}, err
	}
	acc, err := l.api.WaitForBlock(blk.SeqNo).GetAccount(ctx, blk, addr)
	if err != nil {
		return acctInfo{}, err
	}
	return infoFromAccount(acc), nil
}

func (l *liteChain) Send(ctx context.Context, to *address.Address, amount tlb.Coins, bounce bool) ([]byte, error) {
	msg := wallet.SimpleMessage(to, amount, nil)
	msg.InternalMessage.Bounce = bounce
	return l.w.SendManyWaitTxHash(ctx, []*wallet.Message{msg})
}

// parseWalletArgs parses what follows "/wallet": "", "create", "activate", "send <amount> [to <public_key>]".
type walletArgs struct {
	sub    string // "", "create", "send", "activate", "version"
	ver    string // version: the wanted wallet version; "" = show
	amount tlb.Coins
	to     string // peer public key hex; "" = last peer
}

const walletUsage = "/wallet [create | send <amount> [to <public_key | address>] | activate | version [v3r2|v4r2|v5r1]]"

func parseWalletArgs(line string) (walletArgs, error) {
	f := strings.Fields(line)[1:] // f[0] is "/wallet"
	if len(f) == 0 {
		return walletArgs{}, nil
	}
	a := walletArgs{sub: f[0]}
	switch f[0] {
	case "create", "activate":
		if len(f) != 1 {
			return a, errors.New("Usage: " + walletUsage)
		}
	case "version":
		if len(f) > 2 {
			return a, errors.New("Usage: " + walletUsage)
		}
		if len(f) == 2 {
			v, err := parseWalletVersion(f[1])
			if err != nil {
				return a, err
			}
			a.ver = v
		}
	case "send":
		if len(f) != 2 && !(len(f) == 4 && f[2] == "to") {
			return a, errors.New("Usage: /wallet send <amount> [to <public_key | address>]")
		}
		c, err := parseAmount(f[1])
		if err != nil {
			return a, err
		}
		a.amount = c
		if len(f) == 4 {
			a.to = f[3]
		}
	default:
		return a, errors.New("Usage: " + walletUsage)
	}
	return a, nil
}

func parseAmount(s string) (tlb.Coins, error) {
	c, err := tlb.FromTON(s)
	if err != nil || c.Nano().Sign() <= 0 {
		return tlb.Coins{}, fmt.Errorf("bad amount %q: want a positive number of TON, e.g. 0.1", s)
	}
	return c, nil
}

func runWallet(s *session, line string) {
	out := s.w()
	warn := func(err error) { fmt.Fprintf(out, "%s %v\n", tag("warn"), err) }
	args, err := parseWalletArgs(line)
	if err != nil {
		warn(err)
		return
	}
	w := s.wallet
	addr, err := w.myAddress()
	if err != nil {
		warn(err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	switch args.sub {
	case "create":
		fmt.Fprintf(out, "%s Wallet (%s, %s) from your identity key: %s\n", tag("ok"), strings.ToUpper(w.ver), w.net, addr)
	case "version":
		if args.ver != "" {
			if err := w.setVersion(args.ver); err != nil {
				warn(err)
				return
			}
			addr, _ = w.myAddress()
		}
		fmt.Fprintf(out, "%s Wallet version %s (%s): %s\n", tag("info"), strings.ToUpper(w.ver), w.net, addr)
	case "":
		fmt.Fprintf(out, "%s Wallet address (%s, %s): %s\n", tag("info"), strings.ToUpper(w.ver), w.net, addr)
		rows, err := w.overview(ctx)
		if err != nil {
			warn(fmt.Errorf("balance unavailable: %v", err))
			return
		}
		for _, r := range rows {
			if r.Err != nil {
				fmt.Fprintf(out, "%s %s %s: unavailable: %v\n", tag("info"), strings.ToUpper(r.Ver), r.Addr, r.Err)
				continue
			}
			fmt.Fprintf(out, "%s %s%s %s: %s, %s TON\n", tag("info"), strings.ToUpper(r.Ver), map[bool]string{true: " (selected)"}[r.Selected], r.Addr, r.Info.Status, r.Info.Balance.String())
		}
		if r, err := selectedRow(rows); err == nil {
			fmt.Fprintf(out, "%s Balance: %s TON (%s)\n", tag("info"), r.Info.Balance.String(), statusLine(r.Info))
		}
	case "send":
		w.send(ctx, s, args)
	case "activate":
		w.activate(ctx, s)
	}
}

func isPeerKey(s string) bool {
	raw, err := hex.DecodeString(strings.TrimSpace(s))
	return err == nil && len(raw) == ed25519.PublicKeySize
}

// sendTarget turns a recipient into the address to pay: a peer public key (64 hex) -> its V3R2 wallet, not bounceable
// (the wallet may not be deployed yet); otherwise a TON address (friendly EQ…/UQ…/kQ…/0Q… with checksum, or raw
// 0:<hex>), sent as written. A friendly address made for the other network is refused, so testnet coins never
// target a mainnet address by mistake (and the other way round).
func (w *walletCtl) sendTarget(peer string) (*address.Address, error) {
	peer = strings.TrimSpace(peer)
	if raw, err := hex.DecodeString(peer); err == nil && len(raw) == ed25519.PublicKeySize {
		to, err := walletAddress(ed25519.PublicKey(raw), w.net)
		if err != nil {
			return nil, err
		}
		return to.Bounce(false), nil
	}
	if strings.Contains(peer, ":") {
		a, err := address.ParseRawAddr(peer)
		if err != nil {
			return nil, fmt.Errorf("not a public key or TON address: %s", peer)
		}
		return a.Testnet(w.net == "testnet").Bounce(false), nil
	}
	a, err := address.ParseAddr(peer)
	if err != nil {
		return nil, fmt.Errorf("not a public key or TON address: %s", peer)
	}
	if a.IsTestnetOnly() != (w.net == "testnet") {
		return nil, fmt.Errorf("%s is a %s address, but the wallet is on %s", peer, map[bool]string{true: "testnet", false: "mainnet"}[a.IsTestnetOnly()], w.net)
	}
	return a, nil
}

// activateTarget is the first configured bouncer and the amount sent to it.
func (w *walletCtl) activateTarget() (*address.Address, tlb.Coins, error) {
	if len(w.cfg.Bouncers) == 0 {
		return nil, tlb.Coins{}, fmt.Errorf("no bouncer configured: add \"bouncers\": [\"<address>\"] to %s", walletConfigFile)
	}
	to, err := address.ParseAddr(w.cfg.Bouncers[0])
	if err != nil {
		return nil, tlb.Coins{}, fmt.Errorf("bad bouncer address %q: %v", w.cfg.Bouncers[0], err)
	}
	amt := w.cfg.ActivateAmount
	if amt == "" {
		amt = defaultActivateAmount
	}
	coins, err := parseAmount(amt)
	return to, coins, err
}

func (w *walletCtl) doTransfer(ctx context.Context, to *address.Address, amt tlb.Coins, bounce bool) ([]byte, error) {
	ch, err := w.connect(ctx)
	if err != nil {
		return nil, err
	}
	return ch.Send(ctx, to, amt, bounce)
}

func (w *walletCtl) send(ctx context.Context, s *session, a walletArgs) {
	out := s.w()
	peer := a.to
	if peer == "" {
		peer = s.c.lastPeerKey()
	}
	if peer == "" {
		fmt.Fprintf(out, "%s no chat partner yet: use /wallet send <amount> to <public_key | address>\n", tag("warn"))
		return
	}
	to, err := w.sendTarget(peer)
	if err != nil {
		fmt.Fprintf(out, "%s %v\n", tag("warn"), err)
		return
	}
	prompt := fmt.Sprintf("Send %s TON to %s on %s? [y/N] ", a.amount.String(), to, w.net)
	if isPeerKey(peer) {
		prompt = fmt.Sprintf("Send %s TON to %s (peer %s) on %s? [y/N] ", a.amount.String(), to, peer, w.net)
	}
	if !s.confirm(prompt) {
		fmt.Fprintf(out, "%s cancelled, nothing sent\n", tag("info"))
		return
	}
	w.transfer(ctx, out, to, a.amount, false)
}

func (w *walletCtl) activate(ctx context.Context, s *session) {
	out := s.w()
	to, coins, err := w.activateTarget()
	if err != nil {
		fmt.Fprintf(out, "%s %v\n", tag("warn"), err)
		return
	}
	if !s.confirm(fmt.Sprintf("Activate wallet: send %s TON to bouncer %s on %s (it is returned)? [y/N] ", coins.String(), to, w.net)) {
		fmt.Fprintf(out, "%s cancelled, nothing sent\n", tag("info"))
		return
	}
	w.transfer(ctx, out, to, coins, true)
}

func (w *walletCtl) transfer(ctx context.Context, out io.Writer, to *address.Address, amt tlb.Coins, bounce bool) {
	h, err := w.doTransfer(ctx, to, amt, bounce)
	if err == nil {
		fmt.Fprintf(out, "%s Sent %s TON. tx hash: %x\n", tag("ok"), amt.String(), h)
		return
	}
	fmt.Fprintf(out, "%s send failed: %v\n", tag("warn"), err)
}
