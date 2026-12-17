package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"filippo.io/edwards25519"
	"github.com/xssnick/tonutils-go/adnl"
	"github.com/xssnick/tonutils-go/adnl/address"
	"github.com/xssnick/tonutils-go/adnl/dht"
	"github.com/xssnick/tonutils-go/adnl/keys"
	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/liteclient"
	"github.com/xssnick/tonutils-go/tl"
	"golang.org/x/crypto/curve25519"
)

const (
	keyFile           = "relay_server_key.txt"
	clientKeyFile     = "client_key.txt"
	clientPrivKeyFile = "client_private.key"

	// The default Viper relay (the one the app uses). Public values. The DHT has no entry for it (2026-11-29),
	// so its address is built in as the fallback.
	defaultRelayKey  = "76ecf2b069c88b2f23db78e01c394f1dee91d76d943c98896e6cd87ce814d502"
	defaultRelayAddr = "167.235.52.199:3478"
)

// Message history request structure
type MessageHistoryRequest struct {
	From      string `tl:"string"` // Requester's public key
	PeerKey   string `tl:"string"` // Peer's public key to get history with
	MessageID []byte `tl:"int256"`
}

// Message history response structure
type MessageHistoryResponse struct {
	Success   bool   `tl:"bool"`
	Messages  string `tl:"string"` // JSON-encoded array of messages
	MessageID []byte `tl:"int256"`
}

// Message history size request structure
type MessageHistorySizeRequest struct {
	From      string `tl:"string"` // Requester's public key
	PeerKey   string `tl:"string"` // Peer's public key to get history size with
	MessageID []byte `tl:"int256"`
}

// Message history size response structure
type MessageHistorySizeResponse struct {
	Success      bool   `tl:"bool"`
	MessageCount int32  `tl:"int"` // Number of messages
	TotalSize    int32  `tl:"int"` // Approximate total size in bytes
	MessageID    []byte `tl:"int256"`
}

// Presence (relay protocol shared with the app): subscribe to peers, get a snapshot, then pushed updates.
type PresenceSubscribe struct {
	OwnerPubKey string `tl:"string"`
	PeerPubKeys string `tl:"string"` // comma-separated; replaces the previous watch list
	QueryID     []byte `tl:"int256"`
}

type PresenceSubscribeResponse struct {
	Success  bool   `tl:"bool"`
	Statuses string `tl:"string"` // "pubkey|1or0|lastseen_unix,…"; the reason when Success is false
	Seq      int64  `tl:"long"`
	QueryID  []byte `tl:"int256"`
}

type PresenceUpdate struct {
	PubKey   string `tl:"string"`
	Online   bool   `tl:"bool"`
	LastSeen int64  `tl:"long"`
	Seq      int64  `tl:"long"`
	QueryID  []byte `tl:"int256"`
}

type PresenceUpdateAck struct {
	Success bool   `tl:"bool"`
	QueryID []byte `tl:"int256"`
}

// StoredMessage represents a message in storage format (for JSON parsing)
type StoredMessage struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Content   string `json:"content"`
	Timestamp int64  `json:"timestamp"`
	MessageID string `json:"message_id"`
}

// Gateway ping management
var gatewayPingTicker *time.Ticker
var gatewayPingMutex sync.RWMutex

// X25519 encryption functions (correct implementation from 2side.go)
func deriveX25519FromEd25519(ed25519PrivKey ed25519.PrivateKey) ([32]byte, [32]byte) {
	// Convert Ed25519 private key → X25519 private key (correct method from 2side.go)
	h := sha512.Sum512(ed25519PrivKey.Seed())
	h[0] &= 248
	h[31] &= 127
	h[31] |= 64

	var x25519Priv [32]byte
	copy(x25519Priv[:], h[:32])

	// Generate X25519 public key from private key
	var x25519Pub [32]byte
	curve25519.ScalarBaseMult(&x25519Pub, &x25519Priv)

	return x25519Priv, x25519Pub
}

func ed25519PublicKeyToX25519(ed25519PubKey ed25519.PublicKey) ([32]byte, error) {
	var x25519Pub [32]byte

	// Convert ed25519 public key to edwards25519 point
	edPoint, err := (&edwards25519.Point{}).SetBytes(ed25519PubKey)
	if err != nil {
		return x25519Pub, fmt.Errorf("invalid ed25519 public key: %v", err)
	}

	// Convert edwards25519 point to montgomery (X25519)
	x25519Bytes := edPoint.BytesMontgomery()
	copy(x25519Pub[:], x25519Bytes)

	return x25519Pub, nil
}

func stripAppPrefix(content string) string {
	if rest, ok := strings.CutPrefix(content, "1|"); ok && strings.HasPrefix(rest, "ENC|") {
		return rest
	}
	return content
}

// tryDecryptMessage attempts to decrypt a message if it's encrypted
func (c *ClientRelay) tryDecryptMessage(content string, senderPubKeyHex string) string {
	content = stripAppPrefix(content)
	// Check if message is encrypted (format: ENC|nonce_base64|ciphertext_base64)
	if !strings.HasPrefix(content, "ENC|") {
		return content // Not encrypted
	}

	parts := strings.Split(content, "|")
	if len(parts) != 3 {
		return content + " (Invalid encrypted message format)"
	}

	nonceBase64 := parts[1]
	ciphertextBase64 := parts[2]

	// Decode base64
	nonce, err := base64.StdEncoding.DecodeString(nonceBase64)
	if err != nil {
		return content + " (Failed to decode nonce)"
	}

	ciphertext, err := base64.StdEncoding.DecodeString(ciphertextBase64)
	if err != nil {
		return content + " (Failed to decode ciphertext)"
	}

	// Derive sender's X25519 public key from their Ed25519 public key
	var senderX25519PubKey [32]byte
	if senderPubKeyHex == publicKeyToHex(c.publicKey) {
		// Message from self
		senderX25519PubKey = c.x25519PublicKey
		log.Printf("%s Message from self, using own X25519 key", tag("crypto"))
	} else {
		// Derive sender's X25519 public key from their Ed25519 public key
		senderEd25519PubKey, err := hexToPublicKey(senderPubKeyHex)
		if err != nil {
			log.Printf("%s Failed to parse sender's public key: %v", tag("warn"), err)
			return content + " (Failed to parse sender's public key)"
		}

		senderX25519PubKey, err = ed25519PublicKeyToX25519(senderEd25519PubKey)
		if err != nil {
			log.Printf("%s Failed to derive X25519 key from Ed25519: %v", tag("warn"), err)
			return content + " (Failed to derive sender's X25519 key)"
		}

		log.Printf("%s Derived X25519 key for sender %s: %x", tag("crypto"), senderPubKeyHex, senderX25519PubKey)
	}

	// Decrypt using X25519 ECDH
	plaintext, v3, err := decryptMessageInfo(c.x25519PrivateKey, senderX25519PubKey, nonce, ciphertext)
	if err != nil {
		return content + fmt.Sprintf(" (Decryption failed: %v)", err)
	}

	return c.openPlain(senderPubKeyHex, plaintext, v3) + " (decrypted)"
}

// Chat structures for RLDP chat functionality
type ChatMessage struct {
	From      string `tl:"string"`
	To        string `tl:"string"`
	Content   string `tl:"string"`
	Timestamp int64  `tl:"long"`
	MessageID []byte `tl:"int256"`
}

type ChatResponse struct {
	Success   bool   `tl:"bool"`
	Message   string `tl:"string"`
	MessageID []byte `tl:"int256"`
}

// DeliveryCheckRequest asks the relay whether the recipient has the message (the same TL as the app).
type DeliveryCheckRequest struct {
	MessageID []byte `tl:"int256"`
}

// DeliveryCheckResponse: Success = the recipient has it; the relay keeps undelivered messages and re-sends them.
type DeliveryCheckResponse struct {
	Success   bool   `tl:"bool"`
	MessageID []byte `tl:"int256"`
}

// relayTransport is the part of *rldp.RLDP the client uses; tests swap in a fake (client_test.go).
type relayTransport interface {
	DoQuery(ctx context.Context, maxAnswerSize uint64, query, result tl.Serializable) error
	SendAnswer(ctx context.Context, maxAnswerSize uint64, timeoutAt uint32, queryId, toTransferId []byte, answer tl.Serializable) error
	SetOnQuery(handler func(transferId []byte, query *rldp.Query) error)
}

type ClientRelay struct {
	gateway      *adnl.Gateway
	privateKey   ed25519.PrivateKey
	publicKey    ed25519.PublicKey
	serverPubKey ed25519.PublicKey
	// mu guards gateway, peer, rldp, kickCh, pingFails and serverAddr (keepalive, reconnect and TUI goroutines share them).
	mu        sync.RWMutex
	peer      relayPeer
	rldp      relayTransport
	pingFails int
	kickCh    chan struct{} // a signal to the reconnect loop; see kick
	loopOnce  sync.Once
	// dial opens a connection to addr (nil = the real relay); tests swap in a fake.
	dial func(addr string) (relayPeer, relayTransport, error)
	// -transport: quic, rldp or auto (relay_quic.go). dialRLDP and dialQUICFn are test seams (nil = the real dials).
	transportMode string
	dialRLDP      func(addr string) (relayPeer, relayTransport, error)
	dialQUICFn    func(addr string) (relayPeer, relayTransport, error)
	quicSkipUntil time.Time
	// onConnected, if set, runs after every successful reconnect (the TUI re-subscribes and resends).
	onConnected func()
	// Output synchronization
	outputMutex sync.Mutex
	// Encryption keys (X25519 derived from ed25519)
	x25519PrivateKey [32]byte
	x25519PublicKey  [32]byte
	// Relay address in use; fixedAddr = given with -addr, so reconnects never ask the DHT.
	serverAddr string
	fixedAddr  bool
	// onMessage, if set, gets every incoming message from a peer that decrypted (bot mode); id = relay message id hex.
	onMessage func(from, messageIDHex, text string)
	// onControl, if set, gets app control text (READ_UP_TO:<ms>) from a peer; it is never printed.
	onControl func(from, text string)
	// v3Peers: peers pinned as v3-capable (vcap.go); onPin tells the store (nil = nothing to save).
	v3Mu    sync.Mutex
	v3Peers map[string]bool
	onPin   func(peer string)
	// announced: peers that got our announce (vcap.go); onAnnounced tells the store.
	announced   map[string]bool
	onAnnounced func(peer string)
	// onPresence, if set, gets every pushed presence.update (TUI online dots).
	onPresence func(key string, online bool)
	// onReaction, if set, gets every incoming chat.reaction (from, message id hex, emoji); reaction.go.
	onReaction func(from, messageIDHex, emoji string)
	// seen: (sender, message id) of every message already shown, so a replayed delivery is dropped (seen.go).
	seen *seenSet
	// lastPeer: the last peer this session wrote to or received from (/wallet send default recipient).
	peerMu   sync.Mutex
	lastPeer string
	p2p      p2pState   // p2p.go
	ble      *bleEngine // nil unless -ble (ble_client.go)
}

func (c *ClientRelay) setLastPeer(k string) {
	c.peerMu.Lock()
	c.lastPeer = k
	c.peerMu.Unlock()
}

func (c *ClientRelay) lastPeerKey() string {
	c.peerMu.Lock()
	defer c.peerMu.Unlock()
	return c.lastPeer
}

// startGatewayPing starts periodic pinging of the gateway to maintain connection
func (c *ClientRelay) startGatewayPing() {
	gatewayPingMutex.Lock()
	defer gatewayPingMutex.Unlock()

	if gatewayPingTicker != nil {
		// Already running
		return
	}

	log.Printf("%s Starting gateway ping goroutine", tag("net"))

	gatewayPingTicker = time.NewTicker(10 * time.Second) // Ping every 10 seconds
	ticker := gatewayPingTicker                          // the goroutine reads its own ticker; the global is cleared under the lock

	go func() {
		defer func() {
			gatewayPingMutex.Lock()
			gatewayPingTicker = nil
			gatewayPingMutex.Unlock()
		}()

		for range ticker.C {
			if c == nil {
				log.Printf("%s Client is nil, stopping gateway ping", tag("warn"))
				return
			}
			c.Ping() // a failed ping repairs the connection (Ping)
		}
	}()
}

// reconnectAddr is where the keepalive reconnects: the -addr address as is, else the DHT, else the address that worked.
func (c *ClientRelay) reconnectAddr(find func(string) (string, ed25519.PublicKey, error)) string {
	if c.fixedAddr {
		return c.serverAddr
	}
	addr, foundPubKey, err := find(publicKeyToHex(c.serverPubKey))
	if err != nil {
		log.Printf("%s Failed to find server address via DHT: %v; reusing %s", tag("error"), err, c.serverAddr)
		return c.serverAddr
	}
	log.Printf("%s Found server via DHT: %s", tag("ok"), addr)
	if foundPubKey != nil {
		c.serverPubKey = foundPubKey
	}
	return addr
}

// resolveRelayAddr picks the relay address at start: -addr as is (no DHT), else the DHT, else a fallback with a hint.
func resolveRelayAddr(addr, serverKey string, find func(string) (string, ed25519.PublicKey, error)) string {
	if addr != "" {
		log.Printf("%s Using relay address from -addr: %s", tag("net"), addr)
		return addr
	}
	log.Printf("%s Searching for relay server in DHT...", tag("net"))
	found, _, err := find(serverKey)
	if err == nil {
		return found
	}
	log.Printf("%s DHT search failed: %v", tag("warn"), err)
	if strings.EqualFold(strings.TrimSpace(serverKey), defaultRelayKey) {
		fmt.Printf("%s relay not found in DHT; using the default relay address %s\n", tag("warn"), defaultRelayAddr)
		return defaultRelayAddr
	}
	fmt.Printf("%s relay not found in DHT; pass -addr host:port (trying 127.0.0.1:9000)\n", tag("warn"))
	return "127.0.0.1:9000"
}

// stopGatewayPing stops the gateway ping
func (c *ClientRelay) stopGatewayPing() {
	gatewayPingMutex.Lock()
	defer gatewayPingMutex.Unlock()

	if gatewayPingTicker != nil {
		gatewayPingTicker.Stop()
		gatewayPingTicker = nil
		log.Printf("%s Stopped gateway ping", tag("net"))
	}
}

// loadOrGenerateClientKeys loads existing client keys or generates new ones
func loadOrGenerateClientKeys(useTemp bool) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	// If temp mode, always generate temporary keys
	if useTemp {
		log.Printf("%s Generating temporary client keypair (not saving)...", tag("info"))
		pubKey, privKey, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, nil, fmt.Errorf("error generating temporary keys: %v", err)
		}
		log.Printf("%s Temporary client public key: %x", tag("info"), pubKey)
		return pubKey, privKey, nil
	}

	if vlt != nil { // startVault made sure the key exists; an unreadable one is an error, never a new identity
		b, err := vlt.readFile(clientPrivKeyFile)
		if err != nil {
			return nil, nil, fmt.Errorf("cannot read %s: %v", clientPrivKeyFile+encExt, err)
		}
		pk, err := hex.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(pk) != ed25519.PrivateKeySize {
			return nil, nil, fmt.Errorf("%s does not hold a private key", clientPrivKeyFile+encExt)
		}
		privKey := ed25519.PrivateKey(pk)
		return privKey.Public().(ed25519.PublicKey), privKey, nil
	}

	// Try to load existing private key
	if privKeyData, err := os.ReadFile(clientPrivKeyFile); err == nil {
		// Parse hex-encoded private key
		privKeyHex := strings.TrimSpace(string(privKeyData))
		if len(privKeyHex) == 128 { // 64 bytes * 2 hex chars = 128 chars
			privKeyBytes := make([]byte, ed25519.PrivateKeySize)
			_, err := fmt.Sscanf(privKeyHex, "%x", &privKeyBytes)
			if err == nil {
				privKey := ed25519.PrivateKey(privKeyBytes)
				pubKey := privKey.Public().(ed25519.PublicKey)
				log.Printf("%s Loaded existing client keypair from files", tag("info"))
				log.Printf("%s Client public key: %x", tag("info"), pubKey)
				return pubKey, privKey, nil
			}
		}
	}

	// Generate new keypair if loading failed
	log.Printf("%s Generating new client keypair...", tag("info"))
	pubKey, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("error generating client keys: %v", err)
	}

	// Save the new keys
	if err := saveClientKeys(pubKey, privKey); err != nil {
		log.Printf("%s Warning: failed to save client keys: %v", tag("warn"), err)
	} else {
		log.Printf("%s Saved new client keypair to files", tag("info"))
	}

	log.Printf("%s New client public key: %x", tag("info"), pubKey)
	return pubKey, privKey, nil
}

// saveClientKeys saves both client public and private keys to files
func saveClientKeys(pubKey ed25519.PublicKey, privKey ed25519.PrivateKey) error {
	// Save public key (hex format)
	pubKeyHex := fmt.Sprintf("%x", pubKey)
	if err := os.WriteFile(clientKeyFile, []byte(pubKeyHex), 0644); err != nil {
		return fmt.Errorf("failed to save client public key: %v", err)
	}

	// Save private key (hex format, secure permissions)
	privKeyHex := fmt.Sprintf("%x", privKey)
	if vlt != nil {
		if err := vlt.writeFile(clientPrivKeyFile, []byte(privKeyHex)); err != nil {
			return fmt.Errorf("failed to save client private key: %v", err)
		}
		return nil
	}
	if err := os.WriteFile(clientPrivKeyFile, []byte(privKeyHex), 0600); err != nil { // 0600 = read/write for owner only
		return fmt.Errorf("failed to save client private key: %v", err)
	}

	return nil
}

func NewClientRelay(serverKey string, useTemp bool) (*ClientRelay, error) {
	// Load or generate client keys
	pubKey, privKey, err := loadOrGenerateClientKeys(useTemp)
	if err != nil {
		return nil, fmt.Errorf("failed to load or generate client keys: %v", err)
	}

	// Parse server public key (before any socket is opened)
	serverPubKey, err := hexToPublicKey(serverKey)
	if err == nil && len(serverPubKey) != ed25519.PublicKeySize {
		err = fmt.Errorf("%d bytes, want %d (64 hex chars)", len(serverPubKey), ed25519.PublicKeySize)
	}
	if err != nil {
		return nil, fmt.Errorf("bad relay public key: %v", err)
	}

	// Create ADNL gateway
	gateway := newClientGateway(privKey)
	if err := gateway.StartClient(); err != nil {
		return nil, fmt.Errorf("failed to start client: %v", err)
	}

	// Derive X25519 keys from ed25519 for encryption
	x25519Priv, x25519Pub := deriveX25519FromEd25519(privKey)

	client := &ClientRelay{
		gateway:          gateway,
		privateKey:       privKey,
		publicKey:        pubKey,
		serverPubKey:     serverPubKey,
		x25519PrivateKey: x25519Priv,
		x25519PublicKey:  x25519Pub,
		transportMode:    relayTransportMode,
	}
	if useTemp {
		client.seen = loadSeenSet("") // -temp writes nothing to disk
	} else {
		client.seen = loadSeenSet(seenFile)
	}

	log.Printf("%s X25519 encryption public key: %x", tag("crypto"), x25519Pub)

	if bleEnabled {
		client.startBLE()
	}
	return client, nil
}

// Output method to send messages with mutex synchronization
// deliverChat shows one decrypted incoming message; app control text is routed to onControl and never printed.
func (c *ClientRelay) deliverChat(from string, messageID []byte, content, decrypted string) {
	c.showChat(from, messageID, decrypted, strings.HasPrefix(stripAppPrefix(content), "ENC|"))
}

// showChat is deliverChat after the envelope check: forward = the text came out of an encrypted record (relay, P2P) or an
// authenticated Bluetooth session (ble_client.go), so bot mode and the TUI may take it.
func (c *ClientRelay) showChat(from string, messageID []byte, decrypted string, forward bool) {
	text, ok := strings.CutSuffix(decrypted, " (decrypted)")
	if _, announce := parseAnnounce(text); ok && announce { // vcap announce: never shown, stored or counted (vcap.go)
		return
	}
	if controlPrefix(text) != "" {
		if c.onControl != nil {
			c.onControl(from, text)
		}
		return
	}
	if from == publicKeyToHex(c.publicKey) {
		c.Output(fmt.Sprintf("\n%s Message to yourself: %s\n", tag("msg"), decrypted))
	} else {
		c.Output(fmt.Sprintf("\n%s Message from %s: %s\n", tag("msg"), from, decrypted))
		if ok && c.onMessage != nil && forward {
			c.onMessage(from, hex.EncodeToString(messageID), text) // the wire id: the TUI keeps it (reactions need it)
		}
	}
}

func (c *ClientRelay) Output(message string) {
	c.outputMutex.Lock()
	defer c.outputMutex.Unlock()
	fmt.Print(message)
}

// errTransient marks a send that failed on the connection (the relay may be back soon); errNotConnected is the same kind.
var errTransient = errors.New("relay connection lost")
var errNotConnected = fmt.Errorf("%w: not connected to the relay", errTransient)

var registerTLOnce sync.Once

// registerTL registers the chat wire types once per process (Connect calls it; tests call it in TestMain).
// tl.Register panics on a second registration, so a second Connect in the same process used to crash.
func registerTL() { registerTLOnce.Do(registerTLTypes) }

func registerTLTypes() {
	tl.Register(ChatMessage{}, "chat.message from:string to:string content:string timestamp:long message_id:int256 = chat.Message")
	tl.Register(ChatResponse{}, "chat.response success:bool message:string message_id:int256 = chat.Response")
	tl.Register(MessageHistoryRequest{}, "chat.message_history_request from:string peer_key:string message_id:int256 = chat.MessageHistoryRequest")
	tl.Register(MessageHistoryResponse{}, "chat.message_history_response success:bool messages:string message_id:int256 = chat.MessageHistoryResponse")
	tl.Register(MessageHistorySizeRequest{}, "chat.message_history_size_request from:string peer_key:string message_id:int256 = chat.MessageHistorySizeRequest")
	tl.Register(PresenceSubscribe{}, "presence.subscribe owner_pub_key:string peer_pub_keys:string query_id:int256 = presence.Subscribe")
	tl.Register(PresenceSubscribeResponse{}, "presence.subscribeResponse success:bool statuses:string seq:long query_id:int256 = presence.SubscribeResponse")
	tl.Register(PresenceUpdate{}, "presence.update pub_key:string online:bool last_seen:long seq:long query_id:int256 = presence.Update")
	tl.Register(PresenceUpdateAck{}, "presence.updateAck success:bool query_id:int256 = presence.UpdateAck")
	tl.Register(SearchUsersRequest{}, "chat.search_users_request owner_pub_key:string query:string message_id:int256 = chat.SearchUsersRequest") // @name lookup (username.go)
	tl.Register(SearchUsersResponse{}, "chat.search_users_response success:bool users:string message_id:int256 = chat.SearchUsersResponse")
	tl.Register(DeliveryCheckRequest{}, "chat.delivery_check_request message_id:int256 = chat.DeliveryCheckRequest")
	tl.Register(DeliveryCheckResponse{}, "chat.delivery_check_response success:bool message_id:int256 = chat.DeliveryCheckResponse")
	tl.Register(ChatMessageReaction{}, "chat.reaction from:string to:string message_id:int256 emoji:string = chat.Reaction") // reaction.go
	registerP2PTL()
	tl.Register(MessageHistorySizeResponse{}, "chat.message_history_size_response success:bool message_count:int total_size:int message_id:int256 = chat.MessageHistorySizeResponse")
	registerFileTL() // relayfile.go
}

func (c *ClientRelay) Connect(serverAddr string) error {

	// Register TL structures first
	registerTL()

	// Connect to relay server
	peer, rl, err := c.dialer()(serverAddr)
	if err != nil {
		return fmt.Errorf("failed to connect to relay server: %v", err)
	}
	c.setConn(peer, rl)

	if err := c.registerWithRetry(); err != nil {
		c.teardown()
		return err
	}

	c.mu.Lock()
	c.serverAddr = serverAddr
	if c.kickCh == nil {
		c.kickCh = make(chan struct{}, 1)
	}
	c.mu.Unlock()
	c.loopOnce.Do(func() { go c.reconnectLoop() })

	// Start gateway ping to maintain connection
	c.startGatewayPing()

	return nil
}

// dialer is the connection function: the test seam c.dial, else the real relay.
func (c *ClientRelay) dialer() func(addr string) (relayPeer, relayTransport, error) {
	if c.dial != nil {
		return c.dial
	}
	return c.dialAuto
}

// dialRelay opens the ADNL peer to addr on the client's gateway (a new one after teardown) and wraps it in RLDP.
func (c *ClientRelay) dialRelay(addr string) (relayPeer, relayTransport, error) {
	c.mu.Lock()
	if c.gateway == nil {
		gw := newClientGateway(c.privateKey)
		if err := gw.StartClient(); err != nil {
			c.mu.Unlock()
			return nil, nil, err
		}
		c.gateway = gw
	}
	gw := c.gateway
	c.mu.Unlock()
	peer, err := gw.RegisterClient(addr, c.serverPubKey)
	if err != nil {
		return nil, nil, err
	}
	return peer, rldp.NewClientV2(peer), nil
}

// setConn makes peer and rl the live connection and arms the disconnect handler: a closed socket kicks a reconnect at once.
func (c *ClientRelay) setConn(peer relayPeer, rl relayTransport) {
	c.mu.Lock()
	c.peer, c.rldp = peer, rl
	c.mu.Unlock()
	rl.SetOnQuery(func(transferID []byte, query *rldp.Query) error {
		return c.handleQuery(transferID, query)
	})
	peer.SetDisconnectHandler(func(string, ed25519.PublicKey) { c.kick() })
}

// closeConn drops the live connection; the disconnect handler is disarmed first so our own close does not kick.
func (c *ClientRelay) closeConn() {
	if p := c.getPeer(); p != nil {
		p.SetDisconnectHandler(nil)
		p.Close()
	}
}

// teardown is closeConn plus the gateway and its socket, so the next dial opens a new one.
func (c *ClientRelay) teardown() {
	c.closeConn()
	c.mu.Lock()
	gw := c.gateway
	c.gateway = nil
	c.mu.Unlock()
	if gw != nil {
		gw.Close()
	}
}

// kick asks the reconnect loop to run (no-op if one is already queued, or before Connect).
func (c *ClientRelay) kick() {
	c.mu.RLock()
	ch := c.kickCh
	c.mu.RUnlock()
	select {
	case ch <- struct{}{}:
	default:
	}
}

// reconnectLoop runs one reconnect per kick, retrying with backoff 1 s → 15 s until the relay accepts /register.
func (c *ClientRelay) reconnectLoop() {
	c.mu.RLock()
	kick := c.kickCh
	c.mu.RUnlock()
	for range kick {
		wait := time.Duration(0)
		for !c.reconnectOnce() {
			time.Sleep(wait)
			wait = min(max(2*wait, time.Second), 15*time.Second)
		}
		select { // kicks queued during the reconnect are stale now
		case <-kick:
		default:
		}
		if c.onConnected != nil {
			c.onConnected()
		}
	}
}

// reconnectOnce tries the cached relay address on a new socket; only if that fails, the DHT address.
func (c *ClientRelay) reconnectOnce() bool {
	c.teardown()
	c.mu.RLock()
	addr := c.serverAddr
	c.mu.RUnlock()
	if c.tryAddr(addr) {
		return true
	}
	next := c.reconnectAddr(findServerAddress) // returns addr again when fixed (-addr) or the DHT finds nothing
	return next != addr && c.tryAddr(next)
}

// tryAddr dials addr and registers; a failure tears the attempt down again.
func (c *ClientRelay) tryAddr(addr string) bool {
	peer, rl, err := c.dialer()(addr)
	if err != nil {
		log.Printf("%s Reconnect to %s failed: %v", tag("error"), addr, err)
		c.teardown()
		return false
	}
	c.setConn(peer, rl)
	if err := c.registerWithRetry(); err != nil {
		log.Printf("%s Re-register with %s failed: %v", tag("error"), addr, err)
		c.teardown()
		return false
	}
	c.mu.Lock()
	c.serverAddr, c.pingFails = addr, 0
	c.mu.Unlock()
	log.Printf("%s Reconnected to relay", tag("ok"))
	return true
}

// registerWithRetry tries /register 3 times, repairing the socket (Reinit) between the tries.
func (c *ClientRelay) registerWithRetry() error {
	var err error
	for try := 0; try < 3; try++ {
		if try > 0 {
			if p := c.getPeer(); p != nil {
				p.Reinit()
			}
		}
		if err = c.registerWithServer(); err == nil {
			return nil
		}
	}
	return err
}

// registerWithServer registers the client with the relay server (one try)
func (c *ClientRelay) registerWithServer() error {
	messageID := make([]byte, 32)
	rand.Read(messageID)
	registerMsg := ChatMessage{
		From:      publicKeyToHex(c.publicKey),
		To:        "server",
		Content:   "/register",
		Timestamp: time.Now().Unix(),
		MessageID: messageID,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	var response ChatResponse
	err := c.query(ctx, 1024, registerMsg, &response)
	cancel()

	if err != nil {
		return fmt.Errorf("failed to register with relay server: %v", err)
	}

	// Check if registration was successful
	if !response.Success {
		// Check if it's an IP restriction error
		if strings.Contains(response.Message, "IP address") && strings.Contains(response.Message, "already in use") {
			return fmt.Errorf("%s IP RESTRICTION: %s\n%s Only one client per IP address is allowed", tag("error"), response.Message, tag("info"))
		}
		return fmt.Errorf("registration failed: %s", response.Message)
	}

	return nil
}

// getPeer and transport read the live connection under the lock; the keepalive and reconnect goroutines swap it.
func (c *ClientRelay) getPeer() relayPeer {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.peer
}

func (c *ClientRelay) transport() relayTransport {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.rldp
}

// query is one RLDP query on the live connection; errNotConnected while the relay is being reconnected.
func (c *ClientRelay) query(ctx context.Context, max uint64, q, result tl.Serializable) error {
	rl := c.transport()
	if rl == nil {
		return errNotConnected
	}
	return rl.DoQuery(ctx, max, q, result)
}

func (c *ClientRelay) handleQuery(transferID []byte, query *rldp.Query) error {
	rl := c.transport()
	if rl == nil {
		return errNotConnected
	}
	switch data := query.Data.(type) {
	case ChatMessage:
		log.Printf("%s recv from %s id %x len %d", tag("msg"), data.From, data.MessageID, len(data.Content))
		// Handle server shutdown
		if data.From == "server" && data.Content == "/server_shutdown" {
			c.Output("\n" + tag("warn") + " Relay server is shutting down...")
			response := ChatResponse{
				Success:   true,
				Message:   "Shutdown acknowledged",
				MessageID: data.MessageID,
			}
			return rl.SendAnswer(
				context.Background(),
				query.MaxAnswerSize,
				query.Timeout,
				query.ID,
				transferID,
				response,
			)
		}

		// A replay of a message already shown (F2, also a retry under the same id): answer like the first time so the relay stops retrying, show nothing.
		if c.seen.has(data.From, data.MessageID) {
			log.Printf("%s replayed delivery dropped: from %s id %x", tag("warn"), data.From, data.MessageID)
			return c.rldp.SendAnswer(context.Background(), query.MaxAnswerSize, query.Timeout, query.ID, transferID,
				ChatResponse{Success: true, Message: "Message received", MessageID: data.MessageID})
		}

		decryptedContent := c.tryDecryptMessage(data.Content, data.From)
		shown := true
		if strings.HasSuffix(decryptedContent, " (decrypted)") {
			// only after it opened: a forged copy under a real id cannot block it; check and record are one step (review 4)
			shown = c.seen.addIfNew(data.From, data.MessageID)
		}
		if data.From != publicKeyToHex(c.publicKey) {
			c.setLastPeer(data.From)
		}
		if shown {
			c.deliverChat(data.From, data.MessageID, data.Content, decryptedContent)
		}

		// Send acknowledgment
		response := ChatResponse{
			Success:   true,
			Message:   "Message received",
			MessageID: data.MessageID,
		}
		return rl.SendAnswer(
			context.Background(),
			query.MaxAnswerSize,
			query.Timeout,
			query.ID,
			transferID,
			response,
		)

	case PresenceUpdate: // pushed after a /online subscribe
		c.Output("\n" + presenceLine(data.PubKey, data.Online, data.LastSeen) + "\n")
		if c.onPresence != nil {
			c.onPresence(strings.ToLower(data.PubKey), data.Online)
		}
		return rl.SendAnswer(context.Background(), query.MaxAnswerSize, query.Timeout, query.ID, transferID,
			PresenceUpdateAck{Success: true, QueryID: data.QueryID})

	case ChatMessageReaction:
		return c.handleReaction(rl, transferID, query, data)
	case P2PConnectOffer, P2PRestartRequest:
		return c.handleP2P(transferID, query)

	default:
		return fmt.Errorf("invalid message type")
	}
}

func presenceLine(key string, online bool, lastSeen int64) string {
	switch {
	case online:
		return tag("online") + " " + key + " online now"
	case lastSeen == 0: // the production relay sends 0 even right after a logout (2026-11-29)
		return tag("offline") + " " + key + " offline, last seen unknown"
	}
	return tag("offline") + " " + key + " last seen " + time.Unix(lastSeen, 0).Format("2006-01-02 15:04")
}

// Online asks the relay whether peer is online now (presence.subscribe with that one key) and prints the answer.
func (c *ClientRelay) Online(peer string) error {
	if k, err := hexToPublicKey(peer); err != nil || len(k) != ed25519.PublicKeySize {
		return fmt.Errorf("not a public key: %q (want 64 hex chars)", peer)
	}
	st, err := c.Presence([]string{peer})
	if err != nil {
		return err
	}
	for k, p := range st {
		if strings.EqualFold(k, peer) {
			fmt.Println(presenceLine(peer, p.online, p.lastSeen))
			return nil
		}
	}
	fmt.Println(tag("info") + " " + peer + ": the relay shows no presence (hidden or unknown)")
	return nil
}

type presenceStatus struct {
	online   bool
	lastSeen int64
}

// Presence subscribes to peers (replacing the previous watch list) and returns the relay's snapshot by key;
// a peer missing from the map is hidden or unknown. Later changes arrive as pushed presence.update.
func (c *ClientRelay) Presence(peers []string) (map[string]presenceStatus, error) {
	qid := make([]byte, 32)
	rand.Read(qid)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp PresenceSubscribeResponse
	if err := c.query(ctx, 1<<20, PresenceSubscribe{OwnerPubKey: publicKeyToHex(c.publicKey), PeerPubKeys: strings.Join(peers, ","), QueryID: qid}, &resp); err != nil {
		return nil, fmt.Errorf("presence query failed: %v", err)
	}
	if !resp.Success {
		return nil, fmt.Errorf("relay refused presence: %s", resp.Statuses)
	}
	out := map[string]presenceStatus{}
	for _, entry := range strings.Split(resp.Statuses, ",") {
		if p := strings.Split(entry, "|"); len(p) == 3 {
			lastSeen, _ := strconv.ParseInt(p[2], 10, 64)
			out[strings.ToLower(p[0])] = presenceStatus{online: p[1] == "1", lastSeen: lastSeen}
		}
	}
	return out, nil
}

// findServerAddress searches for relay server address in DHT
func findServerAddress(serverPubKeyHex string) (string, ed25519.PublicKey, error) {
	// Decode server's public key
	var serverPubKey ed25519.PublicKey = make([]byte, ed25519.PublicKeySize)
	_, err := fmt.Sscanf(serverPubKeyHex, "%x", &serverPubKey)
	if err != nil {
		return "", nil, fmt.Errorf("error decoding server key: %v", err)
	}

	// Create temporary gateway for DHT
	_, tempPrivKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, fmt.Errorf("error generating temp key: %v", err)
	}

	tempGateway := adnl.NewGateway(tempPrivKey)
	if err := tempGateway.StartClient(); err != nil {
		return "", nil, fmt.Errorf("error starting temp gateway: %v", err)
	}
	defer tempGateway.Close()

	// Initialize DHT client
	dhtClient, err := initializeDHTClient(tempGateway)
	if err != nil {
		return "", nil, fmt.Errorf("failed to initialize DHT: %v", err)
	}

	// Get key ID from public key for v1.15.0
	keyID, err := tl.Hash(keys.PublicKeyED25519{Key: serverPubKey})
	if err != nil {
		return "", nil, fmt.Errorf("error creating key ID: %v", err)
	}

	log.Printf("%s Looking for relay server with ID: %x", tag("net"), keyID)

	// Search address in DHT with retries
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for i := 0; i < 3; i++ {
		addrList, pubKey, err := dhtClient.FindAddresses(ctx, keyID)
		if err == nil && len(addrList.Addresses) > 0 {
			addr := addrList.Addresses[0]
			serverAddr := fmt.Sprintf("%s:%d", address.IPValue(addr).String(), address.PortValue(addr))
			log.Printf("%s Found relay server at: %s", tag("ok"), serverAddr)
			return serverAddr, pubKey, nil
		}
		log.Printf("%s DHT search attempt %d failed: %v", tag("warn"), i+1, err)
		time.Sleep(2 * time.Second)
	}

	return "", nil, fmt.Errorf("relay server address not found in DHT after all attempts")
}

// initializeDHTClient initializes DHT client with config.json
func initializeDHTClient(gateway *adnl.Gateway) (*dht.Client, error) {
	// Read global config
	content, err := os.ReadFile("config.json")
	if err != nil {
		return nil, fmt.Errorf("error reading config.json: %v", err)
	}

	// Parse JSON into GlobalConfig struct
	var globalConfig liteclient.GlobalConfig
	if err := json.Unmarshal(content, &globalConfig); err != nil {
		return nil, fmt.Errorf("error parsing config.json: %v", err)
	}

	// Create DHT client with configuration
	dhtClient, err := dht.NewClientFromConfig(gateway, &globalConfig)
	if err != nil {
		return nil, fmt.Errorf("error creating DHT client: %v", err)
	}

	return dhtClient, nil
}

// Helper functions
func publicKeyToHex(pubKey ed25519.PublicKey) string {
	return fmt.Sprintf("%x", pubKey)
}

func hexToPublicKey(hexStr string) (ed25519.PublicKey, error) {
	// Remove any whitespace
	hexStr = strings.TrimSpace(hexStr)

	// Convert hex string to bytes
	keyBytes := make([]byte, ed25519.PublicKeySize)
	_, err := fmt.Sscanf(hexStr, "%x", &keyBytes)
	if err != nil {
		return nil, err
	}

	return ed25519.PublicKey(keyBytes), nil
}

// SendMessage encrypts and sends in the background (the prompt comes back at once); the answer is printed.
func (c *ClientRelay) SendMessage(targetPubKey, message string) error {
	msg, err := c.sealedMessage(targetPubKey, message)
	if err != nil {
		return err
	}
	c.setLastPeer(targetPubKey)
	bgSends.Add(1)
	go func() {
		defer bgSends.Done()
		c.announceFirst(targetPubKey, message)
		c.deliver(msg)
	}()
	return nil
}

// bgSends counts background deliveries, so tests can wait for them before they swap os.Stdout.
var bgSends sync.WaitGroup

// sendChat sends text to peer as the chat message storeID (the TUI's stored id). A resend keeps the same
// MessageID and only re-encrypts (fresh nonce), as the app does, so a copy the relay already took is a duplicate.
func (c *ClientRelay) sendChat(peer, text, storeID string) error {
	if c.trySendBLE(peer, text, storeID) { // a Bluetooth link with the peer took it and the peer acked (ble_client.go)
		return nil
	}
	c.announceFirst(peer, text)
	if c.trySendDirect(peer, text, storeID) { // a live link delivered it: the relay is not asked (p2p_send.go)
		c.p2p.markDirect(storeID)
		return nil
	}
	msg, err := c.sealedMessage(peer, text)
	if err != nil {
		return err
	}
	msg.MessageID = wireMessageID(storeID)
	return c.deliver(msg)
}

// wireMessageID is the relay MessageID of the stored message storeID: the wire id itself (hex), so resends and checks match.
// shortcut: a store id from before the app scheme ("out-…") is hashed, so its resend still works, until those messages are gone.
func wireMessageID(storeID string) []byte {
	if id, err := hex.DecodeString(storeID); err == nil && len(id) == 32 {
		return id
	}
	id := sha256.Sum256([]byte(storeID))
	return id[:]
}

// newChatMessageID mints a message id the way the app does (viper-private macos/mobile/chatorder.go:89-106):
// "VQc", flag '0' (unordered), sha256[:6] of the two previous ids to the peer (zero if none), 16 random bytes.
func newChatMessageID(prev, prevPrev []byte) []byte {
	id := make([]byte, 32)
	copy(id[0:3], "VQc")
	id[3] = '0'
	if len(prev) > 0 {
		d := sha256.Sum256(prev)
		copy(id[4:10], d[:6])
	}
	if len(prevPrev) > 0 {
		d := sha256.Sum256(prevPrev)
		copy(id[10:16], d[:6])
	}
	rand.Read(id[16:])
	return id
}

// chatTail returns the wire ids of the two newest messages I sent to peer (the ones a new id names).
func chatTail(msgs []storedMsg, peer string) (prev, prevPrev []byte) {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Mine && msgs[i].Peer == peer {
			if id, err := hex.DecodeString(msgs[i].ID); err == nil && len(id) == 32 {
				if prev == nil {
					prev = id
				} else {
					return prev, id
				}
			}
		}
	}
	return prev, prevPrev
}

// checkDelivered asks the relay whether the recipient has storeID; a failed check is transient (the TUI polls again).
func (c *ClientRelay) checkDelivered(storeID string) (bool, error) {
	if c.p2p.isDirect(storeID) || bleCarried(storeID) { // delivered over a link: nothing to ask the relay (p2p_send.go, ble_client.go)
		return true, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var resp DeliveryCheckResponse
	if err := c.query(ctx, 1024, DeliveryCheckRequest{MessageID: wireMessageID(storeID)}, &resp); err != nil {
		return false, fmt.Errorf("%w: %v", errTransient, err)
	}
	return resp.Success, nil
}

// sealedMessage builds the chat.message for targetPubKey with message encrypted for it.
func (c *ClientRelay) sealedMessage(targetPubKey, message string) (ChatMessage, error) {
	// Always encrypt messages
	var targetX25519PubKey [32]byte
	if targetPubKey == publicKeyToHex(c.publicKey) {
		// Sending to self (saved messages) - use own X25519 public key
		targetX25519PubKey = c.x25519PublicKey
		log.Printf("%s Sending to self (saved messages), using own X25519 key", tag("crypto"))
	} else {
		// Derive recipient's X25519 public key from their Ed25519 public key
		targetEd25519PubKey, err := hexToPublicKey(targetPubKey)
		if err != nil {
			return ChatMessage{}, fmt.Errorf("failed to parse target public key: %v", err)
		}

		targetX25519PubKey, err = ed25519PublicKeyToX25519(targetEd25519PubKey)
		if err != nil {
			return ChatMessage{}, fmt.Errorf("failed to derive X25519 key from Ed25519: %v", err)
		}

		log.Printf("%s Derived X25519 key for peer %s: %x", tag("crypto"), targetPubKey, targetX25519PubKey)
	}

	// The chat body, as the app seals it: v3 (ephemeral key per message) under -enc v3, else v1. Notes to self too.
	var nonce, ciphertext []byte
	var err error
	self := targetPubKey == publicKeyToHex(c.publicKey)
	switch {
	case self || forceV1.Load() || modernEncryption.Load(): // notes to self, -enc v1, -enc v3: as before
		nonce, ciphertext, err = encryptMessageForwardSecret(c.x25519PrivateKey, targetX25519PubKey, []byte(message))
	case c.isV3Peer(targetPubKey): // pinned: v3
		nonce, ciphertext, err = encryptMessageV3(c.x25519PrivateKey, targetX25519PubKey, []byte(message))
	default: // auto, peer unknown: plain v1 (the announce goes before the first text, announceFirst in vcap.go)
		nonce, ciphertext, err = encryptMessageV1(c.x25519PrivateKey, targetX25519PubKey, []byte(message))
	}
	if err != nil {
		return ChatMessage{}, fmt.Errorf("failed to encrypt message: %v", err)
	}

	// Format as 1|ENC|nonce_base64|ciphertext_base64: the "1|" is the app's version prefix (tonwhisper.go:3604), so the relay pools it with retry
	nonceBase64 := base64.StdEncoding.EncodeToString(nonce)
	ciphertextBase64 := base64.StdEncoding.EncodeToString(ciphertext)
	content := fmt.Sprintf("1|ENC|%s|%s", nonceBase64, ciphertextBase64)

	log.Printf("%s Sending encrypted message to %s", tag("crypto"), targetPubKey)

	messageID := make([]byte, 32)
	rand.Read(messageID)
	msg := ChatMessage{
		From:      publicKeyToHex(c.publicKey),
		To:        targetPubKey,
		Content:   content,
		Timestamp: time.Now().Unix(),
		MessageID: messageID,
	}

	return msg, nil
}

// deliver sends one chat.message to the relay, waits for its answer and prints it.
func (c *ClientRelay) deliver(msg ChatMessage) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	var response ChatResponse
	err := c.query(ctx, 1024, msg, &response)
	cancel()
	log.Printf("%s send to %s id %x len %d: err=%v ok=%v %q", tag("msg"), msg.To, msg.MessageID, len(msg.Content), err, response.Success, response.Message)

	switch {
	case err != nil:
		fmt.Printf("%s Failed to send message: %v\n", tag("warn"), err)
		err = fmt.Errorf("%w: %v", errTransient, err) // the TUI keeps the message pending and retries
	case response.Success:
		fmt.Printf("%s %s (encrypted)\n", tag("ok"), response.Message)
	default:
		fmt.Printf("%s %s\n", tag("error"), response.Message)
		err = fmt.Errorf("relay refused: %s", response.Message)
	}
	return err
}

// Ping checks the connection. The first failed ping repairs the socket (Reinit), the second starts a full reconnect.
func (c *ClientRelay) Ping() error {
	p := c.getPeer()
	if p == nil {
		c.kick()
		return errNotConnected
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := p.Ping(ctx); err != nil {
		c.mu.Lock()
		c.pingFails++
		n := c.pingFails
		c.mu.Unlock()
		log.Printf("%s Gateway ping failed (%d in a row): %v", tag("warn"), n, err)
		switch n {
		case 1:
			p.Reinit()
		case 2:
			c.kick()
		}
		return err
	}
	c.mu.Lock()
	c.pingFails = 0
	c.mu.Unlock()
	return nil
}

func (c *ClientRelay) SaveKeys() error {
	return saveClientKeys(c.publicKey, c.privateKey)
}

func (c *ClientRelay) LoadKey() (string, error) {
	data, err := os.ReadFile(clientKeyFile)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func (c *ClientRelay) GetMessageHistory(peerPubKey string) error {
	// Step 1: Request history size first
	sizeMessageID := make([]byte, 32)
	for i := range sizeMessageID {
		sizeMessageID[i] = byte(i % 256)
	}

	sizeReq := MessageHistorySizeRequest{
		From:      publicKeyToHex(c.publicKey),
		PeerKey:   peerPubKey,
		MessageID: sizeMessageID,
	}

	fmt.Printf("%s Requesting history size for %s <-> %s\n", tag("info"), publicKeyToHex(c.publicKey), peerPubKey)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	var sizeResponse MessageHistorySizeResponse
	err := c.query(ctx, 1024, sizeReq, &sizeResponse)
	cancel()

	if err != nil {
		return fmt.Errorf("failed to get message history size: %v", err)
	}

	if !sizeResponse.Success {
		return fmt.Errorf("server returned error for history size request")
	}

	fmt.Printf("%s History size: %d messages, ~%d bytes\n", tag("info"), sizeResponse.MessageCount, sizeResponse.TotalSize)

	// Step 2: Calculate buffer size with some margin
	bufferSize := uint64(sizeResponse.TotalSize + 1024) // Add 1KB margin
	if bufferSize < 1024 {
		bufferSize = 1024 // Minimum 1KB
	}

	// Step 3: Request actual history with appropriate buffer size
	messageID := make([]byte, 32)
	for i := range messageID {
		messageID[i] = byte((i + 1) % 256)
	}

	histReq := MessageHistoryRequest{
		From:      publicKeyToHex(c.publicKey),
		PeerKey:   peerPubKey,
		MessageID: messageID,
	}

	fmt.Printf("%s Requesting history with buffer size: %d bytes\n", tag("info"), bufferSize)

	ctx, cancel = context.WithTimeout(context.Background(), 15*time.Second)
	var response MessageHistoryResponse
	err = c.query(ctx, bufferSize, histReq, &response)
	cancel()

	if err != nil {
		return fmt.Errorf("failed to get message history: %v", err)
	}

	if !response.Success {
		return fmt.Errorf("server returned error for message history request")
	}

	// Parse JSON messages
	var storedMessages []StoredMessage
	if err := json.Unmarshal([]byte(response.Messages), &storedMessages); err != nil {
		return fmt.Errorf("failed to parse message history JSON: %v", err)
	}

	fmt.Printf("%s Successfully fetched %d messages from history\n", tag("info"), len(storedMessages))

	// Display messages with decryption
	shown := map[string]bool{}
	for _, storedMsg := range storedMessages {
		_, err := hex.DecodeString(storedMsg.MessageID)
		if err != nil {
			fmt.Printf("%s Failed to decode message ID: %v\n", tag("warn"), err)
		}

		messageContent, ok := c.historyContent(storedMsg)
		if !ok {
			continue
		}
		if k := storedMsg.From + "|" + storedMsg.MessageID; shown[k] {
			messageContent += " " + duplicateLabel
		} else {
			shown[k] = true
		}

		// Display message
		timestamp := time.Unix(storedMsg.Timestamp, 0).Format("2006-01-02 15:04:05")
		if storedMsg.From == publicKeyToHex(c.publicKey) {
			fmt.Printf("%s [%s] You: %s\n", tag("sent"), timestamp, messageContent)
		} else {
			from := storedMsg.From // relay-supplied: may be shorter than 8 chars
			if len(from) >= 8 {
				from = from[:8] + "..."
			}
			fmt.Printf("%s [%s] %s: %s\n", tag("msg"), timestamp, from, messageContent)
		}
	}

	return nil
}

const (
	sentV3Label    = "(sent with -enc v3: only the recipient can open it)"
	duplicateLabel = "(duplicate: the relay listed this message id twice)"
)

// historyContent returns what /history shows for one stored message (decrypted when it can be).
// ok=false: the message is skipped (sender key not convertible to X25519), as before the refactor.
func (c *ClientRelay) historyContent(m StoredMessage) (content string, ok bool) {
	content, ok = c.historyContentRaw(m)
	if _, announce := parseAnnounce(content); announce { // vcap announce (decrypting it already pinned): never shown
		return "", false
	}
	return content, ok
}

func (c *ClientRelay) historyContentRaw(m StoredMessage) (content string, ok bool) {
	m.Content = stripAppPrefix(m.Content)
	messageContent := m.Content
	if strings.HasPrefix(m.Content, "ENC|") {
		fmt.Printf("%s Decrypting history message from %s\n", tag("crypto"), m.From)

		// Parse encrypted message format: ENC|<nonce_base64>|<ciphertext_base64>
		parts := strings.Split(m.Content, "|")
		if len(parts) == 3 {
			nonceB64 := parts[1]
			ciphertextB64 := parts[2]

			nonce, err1 := base64.StdEncoding.DecodeString(nonceB64)
			ciphertext, err2 := base64.StdEncoding.DecodeString(ciphertextB64)

			if err1 == nil && err2 == nil {
				// Get sender's X25519 public key
				senderEd25519PubKey, err := hexToPublicKey(m.From)
				if err == nil {
					var senderX25519PubKey [32]byte
					if m.From == publicKeyToHex(c.publicKey) {
						// Message from self - use recipient's X25519 public key for decryption
						// (we encrypted with our private key + recipient's public key)
						if m.To == publicKeyToHex(c.publicKey) {
							// Self-to-self message - use our own public key
							senderX25519PubKey = c.x25519PublicKey
						} else {
							// Message to peer - use peer's X25519 public key
							// Derive recipient's X25519 public key
							recipientEd25519PubKey, err := hexToPublicKey(m.To)
							if err != nil {
								fmt.Printf("%s Failed to parse recipient's public key: %v\n", tag("warn"), err)
								senderX25519PubKey = c.x25519PublicKey
							} else {
								senderX25519PubKey, err = ed25519PublicKeyToX25519(recipientEd25519PubKey)
								if err != nil {
									fmt.Printf("%s Failed to derive recipient's X25519 key: %v\n", tag("warn"), err)
									senderX25519PubKey = c.x25519PublicKey
								} else {
									fmt.Printf("%s Derived recipient's X25519 key for self-message decryption to %s\n", tag("crypto"), m.To)
								}
							}
						}
					} else {
						// Check if we have stored X25519 key for this peer
						// Derive sender's X25519 public key from their Ed25519 public key
						senderX25519PubKey, err = ed25519PublicKeyToX25519(senderEd25519PubKey)
						if err != nil {
							fmt.Printf("%s Failed to derive sender's X25519 key: %v\n", tag("warn"), err)
							return m.Content + " (Failed to decrypt - invalid sender key)", false
						}
						fmt.Printf("%s Derived sender's X25519 key for history decryption from peer %s\n", tag("crypto"), m.From)
					}

					if err == nil {
						// Decrypt message
						fmt.Printf("%s Attempting to decrypt with sender X25519 key: %x\n", tag("crypto"), senderX25519PubKey)
						plaintext, v3, err := decryptMessageInfo(c.x25519PrivateKey, senderX25519PubKey, nonce, ciphertext)
						if err == nil {
							messageContent = c.openPlain(m.From, plaintext, v3)
							fmt.Printf("%s Successfully decrypted history message: %s\n", tag("crypto"), messageContent)
						} else if m.From == publicKeyToHex(c.publicKey) && m.To != m.From && isForwardSecretEnvelope(ciphertext) {
							messageContent = sentV3Label // ours, v3: its ephemeral key was wiped when it was sent
						} else {
							fmt.Printf("%s Failed to decrypt history message: %v\n", tag("warn"), err)
							fmt.Printf("%s Sender: %s, Nonce: %x, Ciphertext length: %d\n", tag("warn"), m.From, nonce, len(ciphertext))
						}
					} else {
						fmt.Printf("%s Failed to convert sender key to X25519: %v\n", tag("warn"), err)
					}
				} else {
					fmt.Printf("%s Failed to parse sender ed25519 key: %v\n", tag("warn"), err)
				}
			} else {
				fmt.Printf("%s Failed to decode base64 encrypted data: %v, %v\n", tag("warn"), err1, err2)
			}
		} else {
			fmt.Printf("%s Invalid encrypted message format, expected 3 parts, got %d\n", tag("warn"), len(parts))
		}
	}

	return messageContent, true
}

func (c *ClientRelay) Disconnect() error {
	c.closePunched() // the punched socket and its links end with the relay session (p2p_link.go)
	messageID := make([]byte, 32)
	rand.Read(messageID)
	disconnectMsg := ChatMessage{
		From:      publicKeyToHex(c.publicKey),
		To:        "server",
		Content:   "/disconnect",
		Timestamp: time.Now().Unix(),
		MessageID: messageID,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	var response ChatResponse
	c.query(ctx, 1024, disconnectMsg, &response)
	cancel()

	// Stop gateway ping
	c.stopGatewayPing()

	c.closeConn()
	return nil
}

func main() {
	// Define flags
	tempMode := flag.Bool("temp", false, "Use temporary keys (don't save or load from files)")
	importFlag := flag.Bool("import", false, "sign in with an existing account: asks its recovery phrase or private key (hidden); only in a folder without an identity")
	loginEmailFlag := flag.Bool("login-email", false, "sign in with your email (Turnkey, as the app's Continue with Email): asks the email and the code sent to it; only in a folder without an identity")
	addrFlag := flag.String("addr", os.Getenv("VIPER_RELAY_ADDR"), "relay address host:port; skips the DHT (default $VIPER_RELAY_ADDR)")
	botFile := flag.String("bot", "", "bot mode: answer incoming messages with a local model; the file is the persona (system prompt)")
	model := flag.String("model", "gpt-oss:20b", "bot: model name sent to the model server")
	llmURL := flag.String("llm", "http://localhost:11434", "bot mode only: OpenAI-compatible model server (Ollama by default). TUI AI Chat never uses a server")
	aiModel := flag.String("ai-model", "gpt-oss", "TUI AI Chat without -llm: gpt-oss (20B, ~12 GB), qwen (Qwen3-0.6B, small) or a Hugging Face MLX model id")
	to := flag.String("to", "", "bot: talk only to this public key")
	first := flag.String("first", "", "bot: send this first message to -to")
	turns := flag.Int("turns", 0, "bot: exit after sending this many messages (0 = no limit)")
	plain := flag.Bool("plain", false, "line interface with explicit commands (for AI agents and scripts); automatic when not a terminal and with -bot")
	enc := flag.String("enc", map[bool]string{false: "auto", true: "v3"}[modernEncryption.Load()],
		"record format for messages you send: auto (v1 + a capability marker until the peer is known to read v3, then v3), v1 (force legacy, no marker) or v3 (force v3 to everyone; app builds with ton-whisper e0f6c87+ only). Default v3 when VIPER_MSG_V2=1. Reading: all formats")
	transportFlag := flag.String("transport", transportAuto, "relay link: quic (as the app), rldp (ADNL/UDP), or auto = QUIC first, RLDP only when the QUIC dial fails")
	flag.BoolVar(&mouseOff, "no-mouse", false, "TUI: do not capture the mouse (clicks, wheel), so the terminal selects text as usual")
	flag.BoolVar(&bleEnabled, "ble", bleBuilt, "talk to Viper phones and computers nearby over Bluetooth LE, no internet; on by default in builds with -tags ble (off in -bot unless given), -ble=false turns it off; /nearby and /ble connect")
	p2pAllow := flag.String("p2p-allow", "", "comma-separated public keys whose P2P offers are accepted (keys used with /p2p are added too)")
	netFlag := flag.String("net", "mainnet", "TON network for /wallet: mainnet (default) or testnet")
	walletVer := flag.String("wallet-version", "", "TON wallet version for /wallet: v3r2 (default, the app's), v4r2 or v5r1; saved in wallet.json when switched in the app or with /wallet version")
	langFlag := flag.String("lang", "", "interface language for this run: en (default) or ru; the choice made in Settings is saved in viper_settings.json")
	pwFile := flag.String("password-file", "", "file holding the password of the encrypted key and chats (for -bot and scripts; must not be group/world readable)")
	flag.CommandLine.SetOutput(os.Stdout)
	flag.Usage = func() {
		fmt.Println("Usage: viper-cli [flags] [relay_public_key_hex]")
		fmt.Println("Without a key: the default Viper relay " + defaultRelayKey)
		fmt.Println("Example: viper-cli -addr " + defaultRelayAddr)
		fmt.Println("Example: viper-cli -temp")
		fmt.Println("Example: viper-cli -plain   (line mode for scripts and AI agents; the default on a terminal is the full-screen UI)")
		fmt.Println("Example: viper-cli -bot examples/hiker.md -to <friend public key> -first \"hi\" -turns 6")
		fmt.Println("\nFlags:")
		flag.PrintDefaults()
	}

	// Parse flags
	flag.Parse()
	mode, err := parseTransportMode(*transportFlag)
	if err != nil {
		log.Fatal(err)
	}
	relayTransportMode = mode
	bleEnabled = bleWanted(bleEnabled, *botFile != "", flagGiven("ble"))

	// Relay key: the argument, or the default Viper relay
	args := flag.Args()
	serverKey := defaultRelayKey
	if len(args) > 0 {
		serverKey = args[0]
	}
	encMode, err := parseEnc(*enc)
	if err != nil {
		fmt.Println(tag("warn") + " " + err.Error())
		os.Exit(1)
	}
	modernEncryption.Store(encMode == "v3")
	forceV1.Store(encMode == "v1")
	if *first != "" && (*to == "" || *botFile == "") {
		fmt.Println(tag("warn") + " -first needs -bot and -to")
		os.Exit(1)
	}

	if *netFlag != "testnet" && *netFlag != "mainnet" {
		fmt.Println(tag("warn") + " -net " + strconv.Quote(*netFlag) + ": want testnet or mainnet")
		os.Exit(1)
	}
	walletCfg, err := loadWalletConfig(walletConfigFile)
	if err != nil {
		fmt.Println(tag("warn") + " " + err.Error())
		os.Exit(1)
	}
	if *walletVer != "" {
		walletCfg.Version = *walletVer
	}
	if _, err := parseWalletVersion(walletCfg.Version); err != nil {
		fmt.Println(tag("warn") + " " + err.Error())
		os.Exit(1)
	}

	// Password before anything else: the key and chats are encrypted on disk (vault.go).
	var ask asker = termAsker(os.Stdout)
	if *pwFile != "" {
		if ask, err = fileAsker(*pwFile); err != nil {
			fmt.Println(tag("warn") + " " + err.Error())
			os.Exit(1)
		}
	}
	if *tempMode {
		settingsPath = "" // -temp: the language lives in memory only
	}
	if err := initLang(*langFlag, settingsPath); err != nil {
		fmt.Println(tag("warn") + " " + err.Error())
		os.Exit(1)
	}
	if *importFlag {
		err := errors.New("-import cannot be used with -temp")
		if !*tempMode {
			err = askImport(ask)
		}
		if err != nil {
			fmt.Println(tag("warn") + " " + err.Error())
			os.Exit(1)
		}
	}
	if *loginEmailFlag {
		err := errors.New("-login-email cannot be used with -temp or -import")
		if !*tempMode && !*importFlag {
			err = askLoginEmail(lineAsker(os.Stdin, os.Stdout), os.Stdout)
		}
		if err != nil {
			fmt.Println(tag("warn") + " " + err.Error())
			os.Exit(1)
		}
	}
	if !*tempMode { // -temp reads and writes nothing
		if err := startVault(ask, os.Stdout); err != nil {
			fmt.Println(tag("warn") + " " + err.Error())
			os.Exit(1)
		}
	}

	// A person at a terminal gets the full-screen UI (tui.go); -plain, -bot and pipes keep the line interface below.
	if useTUI(*plain, *botFile != "", isTerminal(os.Stdin), isTerminal(os.Stdout)) {
		tuiModel := "" // "" = the saved /model choice
		flag.Visit(func(f *flag.Flag) {
			if f.Name == "ai-model" {
				tuiModel = *aiModel
			}
		})
		runTUI(serverKey, *addrFlag, *tempMode, *netFlag, walletCfg, *p2pAllow, tuiModel)
		return
	}

	// Create client
	client, err := NewClientRelay(serverKey, *tempMode)
	if err != nil {
		log.Fatal("Failed to create client:", err)
	}

	// Relay address: -addr, else DHT, else fallback
	serverAddr := resolveRelayAddr(*addrFlag, serverKey, findServerAddress)
	client.fixedAddr = *addrFlag != ""
	for _, k := range client.p2p.allowCSV(*p2pAllow) {
		fmt.Printf("%s -p2p-allow: ignored %q (not a 64-hex public key)\n", tag("warn"), k)
	}

	// Connect to server
	if err := client.Connect(serverAddr); err != nil {
		// Check if it's an IP restriction error
		if strings.Contains(err.Error(), "IP RESTRICTION") {
			fmt.Println(tag("error") + " CONNECTION REJECTED")
			fmt.Println(err.Error())
			fmt.Println("\n" + tag("info") + " Solutions:")
			fmt.Println("   • Disconnect the existing client from this IP")
			fmt.Println("   • Use a different IP address")
			fmt.Println("   • Wait for the existing client to disconnect")
			os.Exit(1)
		}
		log.Fatal("Failed to connect to server:", err)
	}

	// Save client keys after successful connection (only if not in temp mode)
	if !*tempMode {
		if err := client.SaveKeys(); err != nil {
			log.Printf("Warning: failed to save client keys: %v", err)
		} else {
			fmt.Printf("%s Client keys saved to %s and %s\n", tag("ok"), clientKeyFile, clientPrivKeyFile)
		}
	} else {
		fmt.Printf("%s Temporary mode: keys will not be saved\n", tag("warn"))
	}

	// Handle graceful shutdown
	signalCh := make(chan os.Signal, 1)
	signal.Notify(signalCh, os.Interrupt, syscall.SIGTERM)

	go func() {
		<-signalCh
		fmt.Println("\nDisconnecting from relay server...")
		client.Disconnect()
		os.Exit(0)
	}()

	// Start periodic ping to keep connection alive
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				if err := client.Ping(); err != nil {
					// fmt.Printf("%s Connection lost, attempting to reconnect...\n", tag("warn"))
					// Could add reconnection logic here
					// Or just comment because connect automatically restored by tonutils-go
				}
			case <-signalCh:
				return
			}
		}
	}()

	fmt.Printf("%s Connected to relay server\n", tag("ok"))
	if *botFile != "" {
		runBot(client, *botFile, *model, *llmURL, *to, *first, *turns)
		return
	}
	if *tempMode {
		fmt.Printf("%s Temporary mode: Using temporary keys\n", tag("info"))
	} else {
		fmt.Printf("%s Using persistent keys from files\n", tag("info"))
	}
	fmt.Printf("Your public key: %x\n", client.publicKey)
	fmt.Println("\n=== Relay Chat ===")
	fmt.Println("Commands:")
	for _, c := range registry {
		fmt.Println(c.Usage + " - " + c.Help)
	}
	fmt.Printf("\n%s You can send messages to yourself using your public key: %x\n", tag("info"), client.publicKey)
	fmt.Printf("%s All messages are automatically encrypted\n", tag("info"))

	scanner := bufio.NewScanner(os.Stdin)
	sess := &session{c: client, wallet: newWalletCtl(client.privateKey, *netFlag, walletCfg)}
	sess.confirm = func(prompt string) bool {
		fmt.Print(prompt)
		if !scanner.Scan() {
			return false
		}
		a := strings.ToLower(strings.TrimSpace(scanner.Text()))
		return a == "y" || a == "yes"
	}
	fmt.Print("> ")

	for scanner.Scan() {
		sess.dispatch(strings.TrimSpace(scanner.Text()))
		if sess.quit {
			break
		}
		fmt.Print("> ")
	}

	// Disconnect
	client.Disconnect()
	fmt.Println("Disconnected from relay server")
}

type cmdKind int

const (
	cmdUnknown cmdKind = iota
	cmdExit
	cmdUsage // text = usage line to print
	cmdMsg   // key, text
	cmdHistory
	cmdOnline
)

type command struct {
	kind      cmdKind
	key, text string
}

// parseCommand maps one trimmed input line to a command (same rules as the original main loop).
func parseCommand(input string) command {
	switch {
	case input == "exit":
		return command{kind: cmdExit}
	case strings.HasPrefix(input, "/msg "):
		parts := strings.SplitN(input, " ", 3)
		if len(parts) < 3 {
			return command{kind: cmdUsage, text: tag("warn") + " Usage: /msg <public_key> <text>"}
		}
		return command{kind: cmdMsg, key: parts[1], text: parts[2]}
	case strings.HasPrefix(input, "/history "):
		parts := strings.SplitN(input, " ", 2)
		if len(parts) < 2 {
			return command{kind: cmdUsage, text: tag("warn") + " Usage: /history <public_key>"}
		}
		return command{kind: cmdHistory, key: parts[1]}
	case strings.HasPrefix(input, "/online "):
		return command{kind: cmdOnline, key: strings.TrimSpace(strings.TrimPrefix(input, "/online "))}
	case input == "/online":
		return command{kind: cmdUsage, text: tag("warn") + " Usage: /online <public_key>"}
	}
	return command{kind: cmdUnknown}
}

// TODO: Remove x25519_keys.json, use in-memory storage instead
