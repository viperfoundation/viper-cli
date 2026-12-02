package main

// TON wallet commands (raw mode). The identity key IS the wallet key, as in the app: wallet V3R2 with the
// default subwallet. /wallet commands are internal: they never go to the relay as chat messages.

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

// walletConfig is wallet.json next to config.json: {"bouncers": ["EQ…"], "activate_amount": "0.05"}.
type walletConfig struct {
	Bouncers       []string `json:"bouncers"`
	ActivateAmount string   `json:"activate_amount"`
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
	Balance(ctx context.Context) (tlb.Coins, error)
	// Send returns the hash of the wallet's transaction. The wallet's stateInit rides along while the account is not active.
	Send(ctx context.Context, to *address.Address, amount tlb.Coins, bounce bool) ([]byte, error)
}

type walletCtl struct {
	key     ed25519.PrivateKey
	net     string // "testnet" or "mainnet"
	cfg     walletConfig
	connect func(ctx context.Context) (walletChain, error)
}

func newWalletCtl(key ed25519.PrivateKey, net string, cfg walletConfig) *walletCtl {
	w := &walletCtl{key: key, net: net, cfg: cfg}
	w.connect = w.liteConnect
	return w
}

// walletAddress is the V3R2 address of an Ed25519 public key, in the form the app shows (bounceable; testnet flag by network).
func walletAddress(pub ed25519.PublicKey, net string) (*address.Address, error) {
	a, err := wallet.AddressFromPubKey(pub, wallet.V3R2, wallet.DefaultSubwallet)
	if err != nil {
		return nil, err
	}
	return a.Testnet(net == "testnet").Bounce(true), nil
}

func (w *walletCtl) myAddress() (*address.Address, error) {
	return walletAddress(w.key.Public().(ed25519.PublicKey), w.net)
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
	wl, err := wallet.FromPrivateKey(api, w.key, wallet.V3R2)
	if err != nil {
		return nil, err
	}
	return &liteChain{w: wl, api: api}, nil
}

func (l *liteChain) Balance(ctx context.Context) (tlb.Coins, error) {
	blk, err := l.api.CurrentMasterchainInfo(ctx)
	if err != nil {
		return tlb.Coins{}, err
	}
	return l.w.GetBalance(ctx, blk)
}

func (l *liteChain) Send(ctx context.Context, to *address.Address, amount tlb.Coins, bounce bool) ([]byte, error) {
	msg := wallet.SimpleMessage(to, amount, nil)
	msg.InternalMessage.Bounce = bounce
	return l.w.SendManyWaitTxHash(ctx, []*wallet.Message{msg})
}

// parseWalletArgs parses what follows "/wallet": "", "create", "activate", "send <amount> [to <public_key>]".
type walletArgs struct {
	sub    string // "", "create", "send", "activate"
	amount tlb.Coins
	to     string // peer public key hex; "" = last peer
}

const walletUsage = "/wallet [create | send <amount> [to <public_key>] | activate]"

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
	case "send":
		if len(f) != 2 && !(len(f) == 4 && f[2] == "to") {
			return a, errors.New("Usage: /wallet send <amount> [to <public_key>]")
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
	warn := func(err error) { fmt.Printf("%s %v\n", tag("warn"), err) }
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
		fmt.Printf("%s Wallet (V3R2, %s) from your identity key: %s\n", tag("ok"), w.net, addr)
	case "":
		fmt.Printf("%s Wallet address (%s): %s\n", tag("info"), w.net, addr)
		ch, err := w.connect(ctx)
		if err == nil {
			var bal tlb.Coins
			if bal, err = ch.Balance(ctx); err == nil {
				fmt.Printf("%s Balance: %s TON\n", tag("info"), bal.String())
				return
			}
		}
		warn(fmt.Errorf("balance unavailable: %v", err))
	case "send":
		w.send(ctx, s, args)
	case "activate":
		w.activate(ctx, s)
	}
}

func (w *walletCtl) send(ctx context.Context, s *session, a walletArgs) {
	peer := a.to
	if peer == "" {
		peer = s.c.lastPeerKey()
	}
	if peer == "" {
		fmt.Printf("%s no chat partner yet: use /wallet send <amount> to <public_key>\n", tag("warn"))
		return
	}
	raw, err := hex.DecodeString(peer)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		fmt.Printf("%s not a public key: %s\n", tag("warn"), peer)
		return
	}
	to, err := walletAddress(ed25519.PublicKey(raw), w.net)
	if err != nil {
		fmt.Printf("%s %v\n", tag("warn"), err)
		return
	}
	to = to.Bounce(false) // the recipient's wallet may not be deployed yet
	prompt := fmt.Sprintf("Send %s TON to %s (peer %s) on %s? [y/N] ", a.amount.String(), to, peer, w.net)
	if !s.confirm(prompt) {
		fmt.Printf("%s cancelled, nothing sent\n", tag("info"))
		return
	}
	w.transfer(ctx, to, a.amount, false)
}

func (w *walletCtl) activate(ctx context.Context, s *session) {
	if len(w.cfg.Bouncers) == 0 {
		fmt.Printf("%s no bouncer configured: add \"bouncers\": [\"<address>\"] to %s\n", tag("warn"), walletConfigFile)
		return
	}
	to, err := address.ParseAddr(w.cfg.Bouncers[0])
	if err != nil {
		fmt.Printf("%s bad bouncer address %q: %v\n", tag("warn"), w.cfg.Bouncers[0], err)
		return
	}
	amt := w.cfg.ActivateAmount
	if amt == "" {
		amt = defaultActivateAmount
	}
	coins, err := parseAmount(amt)
	if err != nil {
		fmt.Printf("%s %v\n", tag("warn"), err)
		return
	}
	if !s.confirm(fmt.Sprintf("Activate wallet: send %s TON to bouncer %s on %s (it is returned)? [y/N] ", coins.String(), to, w.net)) {
		fmt.Printf("%s cancelled, nothing sent\n", tag("info"))
		return
	}
	w.transfer(ctx, to, coins, true)
}

func (w *walletCtl) transfer(ctx context.Context, to *address.Address, amt tlb.Coins, bounce bool) {
	ch, err := w.connect(ctx)
	if err == nil {
		var h []byte
		if h, err = ch.Send(ctx, to, amt, bounce); err == nil {
			fmt.Printf("%s Sent %s TON. tx hash: %x\n", tag("ok"), amt.String(), h)
			return
		}
	}
	fmt.Printf("%s send failed: %v\n", tag("warn"), err)
}

// activeChecker is optional: a chain that can tell whether the wallet contract is deployed (the TUI shows it).
type activeChecker interface {
	Active(ctx context.Context, addr *address.Address) (bool, error)
}

func (l *liteChain) Active(ctx context.Context, addr *address.Address) (bool, error) {
	blk, err := l.api.CurrentMasterchainInfo(ctx)
	if err != nil {
		return false, err
	}
	acc, err := l.api.GetAccount(ctx, blk, addr)
	if err != nil {
		return false, err
	}
	return acc.IsActive, nil
}
