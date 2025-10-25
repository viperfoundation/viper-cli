package main

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"filippo.io/edwards25519"
	"github.com/xssnick/tonutils-go/adnl"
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
	x25519KeysFile    = "x25519_keys.json"
)

// X25519Key represents a stored X25519 public key
type X25519Key struct {
	PeerPubKey   string `json:"peer_pub_key"`   // Peer's Ed25519 public key (hex)
	X25519PubKey string `json:"x25519_pub_key"` // Peer's X25519 public key (hex)
	Timestamp    int64  `json:"timestamp"`      // When key was stored
}

// X25519KeysStorage represents storage for X25519 keys
type X25519KeysStorage struct {
	Keys []X25519Key `json:"keys"`
}

// Get X25519 key request structure
type GetX25519KeyRequest struct {
	RequesterPubKey string `tl:"string"` // Who is requesting X25519 key
	TargetPubKey    string `tl:"string"` // Target's Ed25519 public key
	MessageID       []byte `tl:"int256"`
}

// Get X25519 key response structure
type GetX25519KeyResponse struct {
	Success      bool   `tl:"bool"`
	X25519PubKey string `tl:"string"` // Target's X25519 public key (hex)
	MessageID    []byte `tl:"int256"`
}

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

// X25519 encryption functions (same as tonwhisper.go)
func deriveX25519FromEd25519(ed25519PrivKey ed25519.PrivateKey) ([32]byte, [32]byte) {
	var x25519Priv [32]byte
	var x25519Pub [32]byte

	// Convert ed25519 private key to curve25519 (X25519)
	hash := sha256.Sum256(ed25519PrivKey.Seed())
	copy(x25519Priv[:], hash[:])

	// Clamp the private key for X25519
	x25519Priv[0] &= 248
	x25519Priv[31] &= 127
	x25519Priv[31] |= 64

	// Generate X25519 public key from private key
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

func encryptMessage(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, plaintext []byte) (nonce, ciphertext []byte, err error) {
	// Perform ECDH to get shared secret
	sharedSecret, err := curve25519.X25519(x25519PrivKey[:], peerX25519PubKey[:])
	if err != nil {
		return nil, nil, fmt.Errorf("X25519 key exchange failed: %v", err)
	}

	// Derive AES key from shared secret
	aesKey := sha256.Sum256(sharedSecret[:])

	// Create AES-GCM cipher
	block, err := aes.NewCipher(aesKey[:])
	if err != nil {
		return nil, nil, err
	}

	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}

	// Generate random nonce
	nonce = make([]byte, aesgcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}

	// Encrypt plaintext
	ciphertext = aesgcm.Seal(nil, nonce, plaintext, nil)

	return nonce, ciphertext, nil
}

func decryptMessage(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, nonce, ciphertext []byte) ([]byte, error) {
	// Perform ECDH to get shared secret
	sharedSecret, err := curve25519.X25519(x25519PrivKey[:], peerX25519PubKey[:])
	if err != nil {
		return nil, fmt.Errorf("X25519 key exchange failed: %v", err)
	}

	// Derive AES key from shared secret
	aesKey := sha256.Sum256(sharedSecret[:])

	// Create AES-GCM cipher
	block, err := aes.NewCipher(aesKey[:])
	if err != nil {
		return nil, err
	}

	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	// Decrypt ciphertext
	plaintext, err := aesgcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, err
	}

	return plaintext, nil
}

// loadX25519Keys loads X25519 keys from JSON file
func (c *ClientRelay) loadX25519Keys() error {
	data, err := os.ReadFile(x25519KeysFile)
	if err != nil {
		if os.IsNotExist(err) {
			// File doesn't exist, start with empty keys
			return nil
		}
		return err
	}

	var storage X25519KeysStorage
	if err := json.Unmarshal(data, &storage); err != nil {
		return err
	}

	// Load keys into memory
	for _, key := range storage.Keys {
		// Convert hex string to [32]byte
		x25519KeyBytes, err := hex.DecodeString(key.X25519PubKey)
		if err != nil {
			log.Printf("⚠️ Failed to decode X25519 key for peer %s: %v", key.PeerPubKey, err)
			continue
		}

		if len(x25519KeyBytes) == 32 {
			var x25519Key [32]byte
			copy(x25519Key[:], x25519KeyBytes)
			c.peerX25519Keys.Store(key.PeerPubKey, x25519Key)
			log.Printf("🔐 Loaded X25519 key for peer %s", key.PeerPubKey)
		} else {
			log.Printf("⚠️ Invalid X25519 key length for peer %s: %d", key.PeerPubKey, len(x25519KeyBytes))
		}
	}

	log.Printf("🔐 Loaded %d X25519 keys from storage", len(storage.Keys))
	return nil
}

// saveX25519Keys saves X25519 keys to JSON file
func (c *ClientRelay) saveX25519Keys() error {
	var storage X25519KeysStorage

	// Collect all keys from memory
	c.peerX25519Keys.Range(func(key, value interface{}) bool {
		if peerPubKey, ok := key.(string); ok {
			if x25519Key, ok := value.([32]byte); ok {
				storage.Keys = append(storage.Keys, X25519Key{
					PeerPubKey:   peerPubKey,
					X25519PubKey: hex.EncodeToString(x25519Key[:]),
					Timestamp:    time.Now().Unix(),
				})
			}
		}
		return true
	})

	data, err := json.MarshalIndent(storage, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(x25519KeysFile, data, 0644)
}

// storeX25519Key stores a single X25519 key for a peer
func (c *ClientRelay) storeX25519Key(peerPubKey string, x25519PubKey [32]byte) error {
	// Store in memory
	c.peerX25519Keys.Store(peerPubKey, x25519PubKey)

	// Save to file
	return c.saveX25519Keys()
}

// GetX25519Key fetches X25519 key for a specific peer from relay server
func (c *ClientRelay) GetX25519Key(targetPubKey string) (string, error) {
	messageID := make([]byte, 32)
	for i := range messageID {
		messageID[i] = byte((i + 6) % 256)
	}

	getReq := GetX25519KeyRequest{
		RequesterPubKey: publicKeyToHex(c.publicKey),
		TargetPubKey:    targetPubKey,
		MessageID:       messageID,
	}

	log.Printf("🔐 Requesting X25519 key for peer %s from relay server", targetPubKey)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	var response GetX25519KeyResponse
	err := c.rldp.DoQuery(ctx, 1024, getReq, &response)
	cancel()

	if err != nil {
		return "", fmt.Errorf("failed to get X25519 key: %v", err)
	}

	if !response.Success {
		return "", fmt.Errorf("server returned error for X25519 key request")
	}

	log.Printf("🔐 Successfully fetched X25519 key for peer %s: %s", targetPubKey, response.X25519PubKey)
	return response.X25519PubKey, nil
}

// tryDecryptMessage attempts to decrypt a message if it's encrypted
func (c *ClientRelay) tryDecryptMessage(content string, senderPubKeyHex string) string {
	// Check if message is encrypted (format: ENC|nonce_base64|ciphertext_base64)
	if !strings.HasPrefix(content, "ENC|") {
		return content // Not encrypted
	}

	parts := strings.Split(content, "|")
	if len(parts) != 3 {
		return content + " [⚠️ Invalid encrypted message format]"
	}

	nonceBase64 := parts[1]
	ciphertextBase64 := parts[2]

	// Decode base64
	nonce, err := base64.StdEncoding.DecodeString(nonceBase64)
	if err != nil {
		return content + " [⚠️ Failed to decode nonce]"
	}

	ciphertext, err := base64.StdEncoding.DecodeString(ciphertextBase64)
	if err != nil {
		return content + " [⚠️ Failed to decode ciphertext]"
	}

	// Get sender's X25519 public key (prefer stored key from connection)
	var senderX25519PubKey [32]byte
	if storedKey, exists := c.peerX25519Keys.Load(senderPubKeyHex); exists {
		// Use stored X25519 key from connection exchange
		senderX25519PubKey = storedKey.([32]byte)
		log.Printf("🔐 Using stored X25519 key for %s: %x", senderPubKeyHex, senderX25519PubKey)
	} else if senderPubKeyHex == publicKeyToHex(c.publicKey) {
		// Message from self
		senderX25519PubKey = c.x25519PublicKey
		log.Printf("🔐 Message from self, using own X25519 key")
	} else {
		// Try to get X25519 key from relay server
		log.Printf("🔐 No stored X25519 key for %s, requesting from relay", senderPubKeyHex)
		x25519KeyHex, err := c.GetX25519Key(senderPubKeyHex)
		if err == nil {
			// Decode and store the key
			x25519KeyBytes, err := hex.DecodeString(x25519KeyHex)
			if err == nil && len(x25519KeyBytes) == 32 {
				var x25519Key [32]byte
				copy(x25519Key[:], x25519KeyBytes)
				c.peerX25519Keys.Store(senderPubKeyHex, x25519Key)
				senderX25519PubKey = x25519Key
				log.Printf("🔐 Retrieved and stored X25519 key for %s: %s", senderPubKeyHex, x25519KeyHex)
			} else {
				log.Printf("⚠️ Failed to decode X25519 key from relay: %v", err)
				// Fallback to converting ed25519 to X25519
				senderEd25519PubKey, err := hexToPublicKey(senderPubKeyHex)
				if err != nil {
					return content + " [⚠️ Invalid sender public key]"
				}
				senderX25519PubKey, err = ed25519PublicKeyToX25519(senderEd25519PubKey)
				if err != nil {
					return content + fmt.Sprintf(" [⚠️ Failed to convert sender key: %v]", err)
				}
			}
		} else {
			log.Printf("⚠️ Failed to get X25519 key from relay: %v", err)
			// Fallback to converting ed25519 to X25519
			senderEd25519PubKey, err := hexToPublicKey(senderPubKeyHex)
			if err != nil {
				return content + " [⚠️ Invalid sender public key]"
			}
			senderX25519PubKey, err = ed25519PublicKeyToX25519(senderEd25519PubKey)
			if err != nil {
				return content + fmt.Sprintf(" [⚠️ Failed to convert sender key: %v]", err)
			}
		}
		log.Printf("⚠️ No stored X25519 key for %s, using converted key (may fail)", senderPubKeyHex)
	}

	// Decrypt using X25519 ECDH
	plaintext, err := decryptMessage(c.x25519PrivateKey, senderX25519PubKey, nonce, ciphertext)
	if err != nil {
		return content + fmt.Sprintf(" [⚠️ Decryption failed: %v]", err)
	}

	return string(plaintext) + " 🔓"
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

// Connection request structure
type ConnectionRequest struct {
	From         string `tl:"string"`
	To           string `tl:"string"`
	PublicKey    []byte `tl:"bytes"` // Ed25519 public key
	X25519PubKey []byte `tl:"bytes"` // X25519 public key for encryption
	Signature    []byte `tl:"bytes"`
	MessageID    []byte `tl:"int256"`
}

// Connection response structure
type ConnectionResponse struct {
	From         string `tl:"string"`
	To           string `tl:"string"`
	Accepted     bool   `tl:"bool"`
	Message      string `tl:"string"`
	X25519PubKey []byte `tl:"bytes"` // X25519 public key for encryption (if accepted)
	MessageID    []byte `tl:"int256"`
}

type ClientRelay struct {
	gateway      *adnl.Gateway
	privateKey   ed25519.PrivateKey
	publicKey    ed25519.PublicKey
	serverPubKey ed25519.PublicKey
	peer         adnl.Peer
	rldp         *rldp.RLDP
	// Pending connection requests
	pendingConnections sync.Map // map[string]*ConnectionRequest - key is target public key
	// Accepted connections
	connections sync.Map // map[string]bool - key is other client's public key
	// X25519 public keys of connected peers
	peerX25519Keys sync.Map // map[string][32]byte - key is peer's ed25519 public key (hex), value is their X25519 public key
	// Output synchronization
	outputMutex sync.Mutex
	// Encryption keys (X25519 derived from ed25519)
	x25519PrivateKey [32]byte
	x25519PublicKey  [32]byte
}

// startGatewayPing starts periodic pinging of the gateway to maintain connection
func (c *ClientRelay) startGatewayPing() {
	gatewayPingMutex.Lock()
	defer gatewayPingMutex.Unlock()

	if gatewayPingTicker != nil {
		// Already running
		return
	}

	log.Printf("🏓 Starting gateway ping goroutine")

	gatewayPingTicker = time.NewTicker(10 * time.Second) // Ping every 10 seconds

	go func() {
		defer func() {
			gatewayPingMutex.Lock()
			gatewayPingTicker = nil
			gatewayPingMutex.Unlock()
		}()

		for range gatewayPingTicker.C {
			if c == nil || c.peer == nil {
				log.Printf("⚠️ Client is nil, stopping gateway ping")
				return
			}

			// Ping the gateway to maintain connection
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, err := c.peer.Ping(ctx)
			cancel()

			if err != nil {
				log.Printf("⚠️ Gateway ping failed: %v", err)
				log.Printf("🔄 Attempting to reconnect to gateway...")

				// Reconnect to gateway
				if c != nil && c.peer != nil {
					// Stop current connection
					c.peer.Close()

					// Find server address using DHT
					serverKey := publicKeyToHex(c.serverPubKey)
					serverAddr, foundPubKey, err := findServerAddress(serverKey)
					if err != nil {
						log.Printf("❌ Failed to find server address via DHT: %v", err)
						// Fallback to hardcoded address
						serverAddr = "172.20.10.15:9000"
						log.Printf("🔄 Using fallback address: %s", serverAddr)
					} else {
						log.Printf("✅ Found server via DHT: %s", serverAddr)
						// Update server public key if found
						if foundPubKey != nil {
							c.serverPubKey = foundPubKey
						}
					}

					// Reconnect to gateway
					peer, err := c.gateway.RegisterClient(serverAddr, c.serverPubKey)
					if err != nil {
						log.Printf("❌ Failed to reconnect to gateway: %v", err)
					} else {
						log.Printf("✅ Successfully reconnected to gateway")

						// Update peer and RLDP
						c.peer = peer
						c.rldp = rldp.NewClientV2(peer)

						// Set up query handler for new connection
						c.rldp.SetOnQuery(func(transferID []byte, query *rldp.Query) error {
							return c.handleQuery(transferID, query)
						})

						// Re-register with server
						if err := c.registerWithServer(); err != nil {
							log.Printf("❌ Failed to re-register with server: %v", err)
						} else {
							log.Printf("✅ Successfully re-registered with server")
						}
					}
				}
			} else {
				// log.Printf("🏓 Gateway ping successful")
			}
		}
	}()
}

// stopGatewayPing stops the gateway ping
func (c *ClientRelay) stopGatewayPing() {
	gatewayPingMutex.Lock()
	defer gatewayPingMutex.Unlock()

	if gatewayPingTicker != nil {
		gatewayPingTicker.Stop()
		gatewayPingTicker = nil
		log.Printf("🛑 Stopped gateway ping")
	}
}

// loadOrGenerateClientKeys loads existing client keys or generates new ones
func loadOrGenerateClientKeys(useTemp bool) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	// If temp mode, always generate temporary keys
	if useTemp {
		log.Printf("🔧 Generating temporary client keypair (not saving)...")
		pubKey, privKey, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, nil, fmt.Errorf("error generating temporary keys: %v", err)
		}
		log.Printf("📋 Temporary client public key: %x", pubKey)
		return pubKey, privKey, nil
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
				log.Printf("🔑 Loaded existing client keypair from files")
				log.Printf("📋 Client public key: %x", pubKey)
				return pubKey, privKey, nil
			}
		}
	}

	// Generate new keypair if loading failed
	log.Printf("🔧 Generating new client keypair...")
	pubKey, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("error generating client keys: %v", err)
	}

	// Save the new keys
	if err := saveClientKeys(pubKey, privKey); err != nil {
		log.Printf("⚠️ Warning: failed to save client keys: %v", err)
	} else {
		log.Printf("💾 Saved new client keypair to files")
	}

	log.Printf("📋 New client public key: %x", pubKey)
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

	// Create ADNL gateway
	gateway := adnl.NewGateway(privKey)
	if err := gateway.StartClient(); err != nil {
		return nil, fmt.Errorf("failed to start client: %v", err)
	}

	// Parse server public key
	serverPubKey, err := hexToPublicKey(serverKey)
	if err != nil {
		return nil, fmt.Errorf("failed to parse server public key: %v", err)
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
	}

	log.Printf("🔐 X25519 encryption public key: %x", x25519Pub)

	return client, nil
}

// Output method to send messages with mutex synchronization
func (c *ClientRelay) Output(message string) {
	c.outputMutex.Lock()
	defer c.outputMutex.Unlock()
	fmt.Print(message)
}

func (c *ClientRelay) Connect(serverAddr string) error {
	// Load X25519 keys from storage
	if err := c.loadX25519Keys(); err != nil {
		log.Printf("⚠️ Failed to load X25519 keys: %v", err)
	}

	// Register TL structures first
	tl.Register(ChatMessage{}, "chat.message from:string to:string content:string timestamp:long message_id:int256 = chat.Message")
	tl.Register(ChatResponse{}, "chat.response success:bool message:string message_id:int256 = chat.Response")
	tl.Register(ConnectionRequest{}, "chat.connection_request from:string to:string public_key:bytes x25519_pub_key:bytes signature:bytes message_id:int256 = chat.ConnectionRequest")
	tl.Register(ConnectionResponse{}, "chat.connection_response from:string to:string accepted:bool message:string x25519_pub_key:bytes message_id:int256 = chat.ConnectionResponse")
	tl.Register(GetX25519KeyRequest{}, "chat.get_x25519_key_request requester_pub_key:string target_pub_key:string message_id:int256 = chat.GetX25519KeyRequest")
	tl.Register(GetX25519KeyResponse{}, "chat.get_x25519_key_response success:bool x25519_pub_key:string message_id:int256 = chat.GetX25519KeyResponse")
	tl.Register(MessageHistoryRequest{}, "chat.message_history_request from:string peer_key:string message_id:int256 = chat.MessageHistoryRequest")
	tl.Register(MessageHistoryResponse{}, "chat.message_history_response success:bool messages:string message_id:int256 = chat.MessageHistoryResponse")
	tl.Register(MessageHistorySizeRequest{}, "chat.message_history_size_request from:string peer_key:string message_id:int256 = chat.MessageHistorySizeRequest")
	tl.Register(MessageHistorySizeResponse{}, "chat.message_history_size_response success:bool message_count:int total_size:int message_id:int256 = chat.MessageHistorySizeResponse")

	// Connect to relay server
	peer, err := c.gateway.RegisterClient(serverAddr, c.serverPubKey)
	if err != nil {
		return fmt.Errorf("failed to connect to relay server: %v", err)
	}

	c.peer = peer

	// Create RLDP client
	c.rldp = rldp.NewClientV2(peer)

	// Set query handler for incoming messages
	c.rldp.SetOnQuery(func(transferID []byte, query *rldp.Query) error {
		return c.handleQuery(transferID, query)
	})

	// Register with server
	messageID := make([]byte, 32)
	rand.Read(messageID)
	registerMsg := ChatMessage{
		From:      publicKeyToHex(c.publicKey),
		To:        "server",
		Content:   "/register",
		Timestamp: time.Now().Unix(),
		MessageID: messageID,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	var response ChatResponse
	err = c.rldp.DoQuery(ctx, 1024, registerMsg, &response)
	cancel()

	if err != nil {
		return fmt.Errorf("failed to register with relay server: %v", err)
	}

	// Check if registration was successful
	if !response.Success {
		// Check if it's an IP restriction error
		if strings.Contains(response.Message, "IP address") && strings.Contains(response.Message, "already in use") {
			return fmt.Errorf("❌ IP RESTRICTION: %s\n💡 Only one client per IP address is allowed", response.Message)
		}
		return fmt.Errorf("registration failed: %s", response.Message)
	}

	// Start gateway ping to maintain connection
	c.startGatewayPing()

	return nil
}

// registerWithServer registers the client with the relay server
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

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	var response ChatResponse
	err := c.rldp.DoQuery(ctx, 1024, registerMsg, &response)
	cancel()

	if err != nil {
		return fmt.Errorf("failed to register with relay server: %v", err)
	}

	// Check if registration was successful
	if !response.Success {
		// Check if it's an IP restriction error
		if strings.Contains(response.Message, "IP address") && strings.Contains(response.Message, "already in use") {
			return fmt.Errorf("❌ IP RESTRICTION: %s\n💡 Only one client per IP address is allowed", response.Message)
		}
		return fmt.Errorf("registration failed: %s", response.Message)
	}

	return nil
}

func (c *ClientRelay) handleQuery(transferID []byte, query *rldp.Query) error {
	switch data := query.Data.(type) {
	case ChatMessage:
		// Handle server shutdown
		if data.From == "server" && data.Content == "/server_shutdown" {
			c.Output("\n⚠️ Relay server is shutting down...")
			response := ChatResponse{
				Success:   true,
				Message:   "Shutdown acknowledged",
				MessageID: data.MessageID,
			}
			return c.rldp.SendAnswer(
				context.Background(),
				query.MaxAnswerSize,
				query.Timeout,
				query.ID,
				transferID,
				response,
			)
		}

		// Try to decrypt message
		decryptedContent := c.tryDecryptMessage(data.Content, data.From)

		// Display received message
		if data.From == publicKeyToHex(c.publicKey) {
			c.Output(fmt.Sprintf("\n📩 Message to yourself: %s\n", decryptedContent))
		} else {
			c.Output(fmt.Sprintf("\n📩 Message from %s: %s\n", data.From, decryptedContent))
		}

		// Send acknowledgment
		response := ChatResponse{
			Success:   true,
			Message:   "Message received",
			MessageID: data.MessageID,
		}
		return c.rldp.SendAnswer(
			context.Background(),
			query.MaxAnswerSize,
			query.Timeout,
			query.ID,
			transferID,
			response,
		)

	case ConnectionRequest:
		// Handle connection request - store for manual approval
		c.Output(fmt.Sprintf("\n🔗 Connection request from %s\n", data.From))
		c.Output(fmt.Sprintf("Public key: %x\n", data.PublicKey))
		c.Output(fmt.Sprintf("X25519 pub key: %x\n", data.X25519PubKey))
		c.Output(fmt.Sprintf("Signature: %x\n", data.Signature))
		c.Output(fmt.Sprintf("Use /accept %s or /reject %s to respond\n", data.From, data.From))

		// Store peer's X25519 public key
		if len(data.X25519PubKey) == 32 {
			var peerX25519PubKey [32]byte
			copy(peerX25519PubKey[:], data.X25519PubKey)

			// Store in memory and save to file
			if err := c.storeX25519Key(data.From, peerX25519PubKey); err != nil {
				log.Printf("⚠️ Failed to store X25519 key for peer %s: %v", data.From, err)
			} else {
				log.Printf("🔐 Stored X25519 key for peer %s", data.From)
			}
		}

		// Store pending connection
		c.pendingConnections.Store(data.From, &data)

		// Send acknowledgment
		ack := ChatResponse{
			Success:   true,
			Message:   "Connection request received",
			MessageID: data.MessageID,
		}
		return c.rldp.SendAnswer(
			context.Background(),
			query.MaxAnswerSize,
			query.Timeout,
			query.ID,
			transferID,
			ack,
		)

	case ConnectionResponse:
		// Handle connection response
		if data.Accepted {
			c.Output(fmt.Sprintf("\n✅ Connection accepted by %s: %s\n", data.From, data.Message))
			c.connections.Store(data.From, true)

			// Store peer's X25519 public key for encryption
			if len(data.X25519PubKey) == 32 {
				var peerX25519Key [32]byte
				copy(peerX25519Key[:], data.X25519PubKey)

				// Store in memory and save to file
				if err := c.storeX25519Key(data.From, peerX25519Key); err != nil {
					log.Printf("⚠️ Failed to store X25519 key for accepted peer %s: %v", data.From, err)
				} else {
					log.Printf("🔐 Stored X25519 key for accepted peer %s", data.From)
				}
			}
		} else {
			c.Output(fmt.Sprintf("\n❌ Connection rejected by %s: %s\n", data.From, data.Message))
		}

		// Send acknowledgment
		response := ChatResponse{
			Success:   true,
			Message:   "Connection response received",
			MessageID: data.MessageID,
		}
		return c.rldp.SendAnswer(
			context.Background(),
			query.MaxAnswerSize,
			query.Timeout,
			query.ID,
			transferID,
			response,
		)

	default:
		return fmt.Errorf("invalid message type")
	}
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

	log.Printf("🔍 Looking for relay server with ID: %x", keyID)

	// Search address in DHT with retries
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for i := 0; i < 3; i++ {
		addrList, pubKey, err := dhtClient.FindAddresses(ctx, keyID)
		if err == nil && len(addrList.Addresses) > 0 {
			addr := addrList.Addresses[0]
			serverAddr := fmt.Sprintf("%s:%d", addr.IP.String(), addr.Port)
			log.Printf("✅ Found relay server at: %s", serverAddr)
			return serverAddr, pubKey, nil
		}
		log.Printf("⚠️ DHT search attempt %d failed: %v", i+1, err)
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

func (c *ClientRelay) SendMessage(targetPubKey, message string, encrypted bool) error {
	content := message

	// Encrypt if requested
	if encrypted {
		// Get recipient's X25519 public key for encryption
		var targetX25519PubKey [32]byte
		if targetPubKey == publicKeyToHex(c.publicKey) {
			// Sending to self (saved messages) - use own X25519 public key
			targetX25519PubKey = c.x25519PublicKey
			log.Printf("🔐 Sending to self (saved messages), using own X25519 key")
		} else {
			// Sending to another peer - use THEIR X25519 public key
			if storedKey, exists := c.peerX25519Keys.Load(targetPubKey); exists {
				targetX25519PubKey = storedKey.([32]byte)
				log.Printf("🔐 Using stored X25519 key of peer %s for encryption: %x", targetPubKey, targetX25519PubKey)
			} else {
				// Try to get X25519 key from relay server
				log.Printf("🔐 No stored X25519 key for %s, requesting from relay", targetPubKey)
				x25519KeyHex, err := c.GetX25519Key(targetPubKey)
				if err == nil {
					// Decode and store the key
					x25519KeyBytes, err := hex.DecodeString(x25519KeyHex)
					if err == nil && len(x25519KeyBytes) == 32 {
						var x25519Key [32]byte
						copy(x25519Key[:], x25519KeyBytes)
						c.peerX25519Keys.Store(targetPubKey, x25519Key)
						targetX25519PubKey = x25519Key
						log.Printf("🔐 Retrieved and stored X25519 key for peer %s: %s", targetPubKey, x25519KeyHex)
					} else {
						log.Printf("⚠️ Failed to decode X25519 key from relay: %v", err)
						return fmt.Errorf("failed to decode X25519 key from relay: %v", err)
					}
				} else {
					log.Printf("⚠️ Failed to get X25519 key from relay: %v", err)
					return fmt.Errorf("failed to get X25519 key from relay: %v", err)
				}
			}
		}

		// Encrypt message using X25519 ECDH
		nonce, ciphertext, err := encryptMessage(c.x25519PrivateKey, targetX25519PubKey, []byte(message))
		if err != nil {
			return fmt.Errorf("failed to encrypt message: %v", err)
		}

		// Format as ENC|nonce_base64|ciphertext_base64
		nonceBase64 := base64.StdEncoding.EncodeToString(nonce)
		ciphertextBase64 := base64.StdEncoding.EncodeToString(ciphertext)
		content = fmt.Sprintf("ENC|%s|%s", nonceBase64, ciphertextBase64)

		log.Printf("🔐 Sending encrypted message to %s", targetPubKey)
	}

	messageID := make([]byte, 32)
	rand.Read(messageID)
	msg := ChatMessage{
		From:      publicKeyToHex(c.publicKey),
		To:        targetPubKey,
		Content:   content,
		Timestamp: time.Now().Unix(),
		MessageID: messageID,
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		var response ChatResponse
		err := c.rldp.DoQuery(ctx, 1024, msg, &response)
		cancel()

		if err != nil {
			fmt.Printf("⚠️ Failed to send message: %v\n", err)
		} else if response.Success {
			if encrypted {
				fmt.Printf("✅ %s (encrypted 🔒)\n", response.Message)
			} else {
				fmt.Printf("✅ %s\n", response.Message)
			}
		} else {
			fmt.Printf("❌ %s\n", response.Message)
		}
	}()

	return nil
}

func (c *ClientRelay) RequestConnection(targetPubKey string) error {
	// Don't allow connecting to self
	if targetPubKey == publicKeyToHex(c.publicKey) {
		return fmt.Errorf("cannot connect to yourself")
	}

	// Don't allow connecting to server
	if targetPubKey == publicKeyToHex(c.serverPubKey) {
		return fmt.Errorf("cannot connect to server")
	}

	// Create real signature using Ed25519
	message := []byte(fmt.Sprintf("connection_request:%s:%s", publicKeyToHex(c.publicKey), targetPubKey))
	signature := ed25519.Sign(c.privateKey, message)

	messageID := make([]byte, 32)
	rand.Read(messageID)
	connReq := ConnectionRequest{
		From:         publicKeyToHex(c.publicKey),
		To:           targetPubKey,
		PublicKey:    c.publicKey,
		X25519PubKey: c.x25519PublicKey[:], // Send X25519 public key for encryption
		Signature:    signature,
		MessageID:    messageID,
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		var response ChatResponse
		err := c.rldp.DoQuery(ctx, 1024, connReq, &response)
		cancel()

		if err != nil {
			fmt.Printf("⚠️ Failed to send connection request: %v\n", err)
		} else if response.Success {
			fmt.Printf("✅ %s\n", response.Message)
		} else {
			fmt.Printf("❌ %s\n", response.Message)
		}
	}()

	return nil
}

func (c *ClientRelay) ListConnections() error {
	messageID := make([]byte, 32)
	rand.Read(messageID)
	msg := ChatMessage{
		From:      publicKeyToHex(c.publicKey),
		To:        "server",
		Content:   "/list",
		Timestamp: time.Now().Unix(),
		MessageID: messageID,
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var response ChatResponse
		err := c.rldp.DoQuery(ctx, 1024, msg, &response)
		cancel()

		if err != nil {
			fmt.Printf("⚠️ Failed to get online clients: %v\n", err)
		} else {
			fmt.Printf("🌐 %s\n", response.Message)
		}
	}()

	return nil
}

func (c *ClientRelay) AcceptConnection(targetPubKey string) error {
	// Find pending connection
	if _, exists := c.pendingConnections.Load(targetPubKey); exists {
		// Send connection response
		go func() {
			messageID := make([]byte, 32)
			rand.Read(messageID)
			connResp := ConnectionResponse{
				From:         publicKeyToHex(c.publicKey),
				To:           targetPubKey,
				Accepted:     true,
				Message:      "Connection accepted",
				X25519PubKey: c.x25519PublicKey[:], // Send X25519 public key for encryption
				MessageID:    messageID,
			}

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			var response ChatResponse
			err := c.rldp.DoQuery(ctx, 1024, connResp, &response)
			cancel()

			if err != nil {
				fmt.Printf("⚠️ Failed to send connection response: %v\n", err)
			} else {
				fmt.Printf("✅ Connection accepted: %s\n", targetPubKey)
				c.connections.Store(targetPubKey, true)
			}
		}()

		// Remove from pending
		c.pendingConnections.Delete(targetPubKey)
		return nil
	}

	return fmt.Errorf("no pending connection from %s", targetPubKey)
}

func (c *ClientRelay) RejectConnection(targetPubKey string) error {
	// Find pending connection
	if _, exists := c.pendingConnections.Load(targetPubKey); exists {
		// Send connection response
		go func() {
			messageID := make([]byte, 32)
			rand.Read(messageID)
			connResp := ConnectionResponse{
				From:         publicKeyToHex(c.publicKey),
				To:           targetPubKey,
				Accepted:     false,
				Message:      "Connection rejected",
				X25519PubKey: []byte{}, // Empty for rejected connections
				MessageID:    messageID,
			}

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			var response ChatResponse
			err := c.rldp.DoQuery(ctx, 1024, connResp, &response)
			cancel()

			if err != nil {
				fmt.Printf("⚠️ Failed to send connection response: %v\n", err)
			} else {
				fmt.Printf("❌ Connection rejected: %s\n", targetPubKey)
			}
		}()

		// Remove from pending
		c.pendingConnections.Delete(targetPubKey)
		return nil
	}

	return fmt.Errorf("no pending connection from %s", targetPubKey)
}

func (c *ClientRelay) Ping() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := c.peer.Ping(ctx)

	if err != nil {
		// Or just comment because connect automatically restored by tonutils-go
		// fmt.Printf("❌ Ping failed: %v\n", err)
		return err
	}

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

	fmt.Printf("📏 Requesting history size for %s <-> %s\n", publicKeyToHex(c.publicKey), peerPubKey)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	var sizeResponse MessageHistorySizeResponse
	err := c.rldp.DoQuery(ctx, 1024, sizeReq, &sizeResponse)
	cancel()

	if err != nil {
		return fmt.Errorf("failed to get message history size: %v", err)
	}

	if !sizeResponse.Success {
		return fmt.Errorf("server returned error for history size request")
	}

	fmt.Printf("📏 History size: %d messages, ~%d bytes\n", sizeResponse.MessageCount, sizeResponse.TotalSize)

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

	fmt.Printf("📜 Requesting history with buffer size: %d bytes\n", bufferSize)

	ctx, cancel = context.WithTimeout(context.Background(), 15*time.Second)
	var response MessageHistoryResponse
	err = c.rldp.DoQuery(ctx, bufferSize, histReq, &response)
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

	fmt.Printf("📜 Successfully fetched %d messages from history\n", len(storedMessages))

	// Display messages with decryption
	for _, storedMsg := range storedMessages {
		_, err := hex.DecodeString(storedMsg.MessageID)
		if err != nil {
			fmt.Printf("⚠️ Failed to decode message ID: %v\n", err)
		}

		// Decrypt message content if it's encrypted
		messageContent := storedMsg.Content
		if strings.HasPrefix(storedMsg.Content, "ENC|") {
			fmt.Printf("🔐 Decrypting history message from %s\n", storedMsg.From)

			// Parse encrypted message format: ENC|<nonce_base64>|<ciphertext_base64>
			parts := strings.Split(storedMsg.Content, "|")
			if len(parts) == 3 {
				nonceB64 := parts[1]
				ciphertextB64 := parts[2]

				nonce, err1 := base64.StdEncoding.DecodeString(nonceB64)
				ciphertext, err2 := base64.StdEncoding.DecodeString(ciphertextB64)

				if err1 == nil && err2 == nil {
					// Get sender's X25519 public key
					senderEd25519PubKey, err := hexToPublicKey(storedMsg.From)
					if err == nil {
						var senderX25519PubKey [32]byte
						if storedMsg.From == publicKeyToHex(c.publicKey) {
							// Message from self - use recipient's X25519 public key for decryption
							// (we encrypted with our private key + recipient's public key)
							if storedMsg.To == publicKeyToHex(c.publicKey) {
								// Self-to-self message - use our own public key
								senderX25519PubKey = c.x25519PublicKey
							} else {
								// Message to peer - use peer's X25519 public key
								if storedKey, exists := c.peerX25519Keys.Load(storedMsg.To); exists {
									if peerKey, ok := storedKey.([32]byte); ok {
										senderX25519PubKey = peerKey
										fmt.Printf("🔐 Using peer's X25519 key for self-message decryption to %s\n", storedMsg.To)
									} else {
										fmt.Printf("⚠️ Invalid stored X25519 key format for peer %s\n", storedMsg.To)
										senderX25519PubKey = c.x25519PublicKey
									}
								} else {
									fmt.Printf("🔐 No stored X25519 key for recipient %s, using own key\n", storedMsg.To)
									senderX25519PubKey = c.x25519PublicKey
								}
							}
						} else {
							// Check if we have stored X25519 key for this peer
							if storedKey, exists := c.peerX25519Keys.Load(storedMsg.From); exists {
								if peerKey, ok := storedKey.([32]byte); ok {
									senderX25519PubKey = peerKey
									fmt.Printf("🔐 Using stored X25519 key for history decryption from peer %s\n", storedMsg.From)
								} else {
									fmt.Printf("⚠️ Invalid stored X25519 key format for peer %s\n", storedMsg.From)
									// Fallback to converting ed25519 to X25519
									senderX25519PubKey, err = ed25519PublicKeyToX25519(senderEd25519PubKey)
								}
							} else {
								// No stored key - use fallback conversion (no relay request to avoid repeated calls)
								fmt.Printf("🔐 No stored X25519 key for %s, using ed25519->x25519 conversion\n", storedMsg.From)
								senderX25519PubKey, err = ed25519PublicKeyToX25519(senderEd25519PubKey)
							}
						}

						if err == nil {
							// Decrypt message
							fmt.Printf("🔐 Attempting to decrypt with sender X25519 key: %x\n", senderX25519PubKey)
							plaintext, err := decryptMessage(c.x25519PrivateKey, senderX25519PubKey, nonce, ciphertext)
							if err == nil {
								messageContent = string(plaintext)
								fmt.Printf("🔓 Successfully decrypted history message: %s\n", messageContent)
							} else {
								fmt.Printf("⚠️ Failed to decrypt history message: %v\n", err)
								fmt.Printf("⚠️ Sender: %s, Nonce: %x, Ciphertext length: %d\n", storedMsg.From, nonce, len(ciphertext))
							}
						} else {
							fmt.Printf("⚠️ Failed to convert sender key to X25519: %v\n", err)
						}
					} else {
						fmt.Printf("⚠️ Failed to parse sender ed25519 key: %v\n", err)
					}
				} else {
					fmt.Printf("⚠️ Failed to decode base64 encrypted data: %v, %v\n", err1, err2)
				}
			} else {
				fmt.Printf("⚠️ Invalid encrypted message format, expected 3 parts, got %d\n", len(parts))
			}
		}

		// Display message
		timestamp := time.Unix(storedMsg.Timestamp, 0).Format("2006-01-02 15:04:05")
		if storedMsg.From == publicKeyToHex(c.publicKey) {
			fmt.Printf("📤 [%s] You: %s\n", timestamp, messageContent)
		} else {
			fmt.Printf("📥 [%s] %s: %s\n", timestamp, storedMsg.From[:8]+"...", messageContent)
		}
	}

	return nil
}

func (c *ClientRelay) Disconnect() error {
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
	c.rldp.DoQuery(ctx, 1024, disconnectMsg, &response)
	cancel()

	// Stop gateway ping
	c.stopGatewayPing()

	c.peer.Close()
	return nil
}

func main() {
	// Define flags
	tempMode := flag.Bool("temp", false, "Use temporary keys (don't save or load from files)")

	// Parse flags
	flag.Parse()

	// Get server key from remaining arguments
	args := flag.Args()
	if len(args) < 1 {
		fmt.Println("Usage: go run clientRelay/main.go [-temp] <server_key>")
		fmt.Println("Example: go run clientRelay/main.go <server_public_key_hex>")
		fmt.Println("Example: go run clientRelay/main.go -temp <server_public_key_hex>")
		fmt.Println("\nFlags:")
		fmt.Println("  -temp    Use temporary keys (don't save or load from files)")
		os.Exit(1)
	}

	serverKey := args[0]

	// Create client
	client, err := NewClientRelay(serverKey, *tempMode)
	if err != nil {
		log.Fatal("Failed to create client:", err)
	}

	// Find server address via DHT or use fallback
	log.Printf("🔍 Searching for relay server in DHT...")
	serverAddr, _, err := findServerAddress(serverKey)
	if err != nil {
		log.Printf("⚠️ DHT search failed: %v", err)
		log.Printf("📡 Using fallback address: 127.0.0.1:9000")
		serverAddr = "127.0.0.1:9000"
	}

	// Connect to server
	if err := client.Connect(serverAddr); err != nil {
		// Check if it's an IP restriction error
		if strings.Contains(err.Error(), "IP RESTRICTION") {
			fmt.Println("🚫 CONNECTION REJECTED")
			fmt.Println(err.Error())
			fmt.Println("\n💡 Solutions:")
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
			fmt.Printf("✅ Client keys saved to %s and %s\n", clientKeyFile, clientPrivKeyFile)
		}
	} else {
		fmt.Printf("⚠️ Temporary mode: keys will not be saved\n")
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
					// fmt.Printf("⚠️ Connection lost, attempting to reconnect...\n")
					// Could add reconnection logic here
					// Or just comment because connect automatically restored by tonutils-go
				}
			case <-signalCh:
				return
			}
		}
	}()

	fmt.Printf("✅ Connected to relay server\n")
	if *tempMode {
		fmt.Printf("🔑 Temporary mode: Using temporary keys\n")
	} else {
		fmt.Printf("🔑 Using persistent keys from files\n")
	}
	fmt.Printf("Your public key: %x\n", client.publicKey)
	fmt.Println("\n=== Relay Chat ===")
	fmt.Println("Commands:")
	fmt.Println("/online - list connected clients")
	fmt.Println("/msg <public_key> <text> - send plaintext message")
	fmt.Println("/setup <public_key> - load x25519 pub_key for encrypting messages")
	fmt.Println("/encrypt <public_key> <text> - send encrypted message 🔒")
	fmt.Println("/connect <public_key> - request connection (exchanges X25519 keys)")
	fmt.Println("/accept <public_key> - accept connection request")
	fmt.Println("/reject <public_key> - reject connection request")
	fmt.Println("/history <public_key> - get message history with peer")
	fmt.Println("exit - disconnect and exit")
	fmt.Printf("\n💡 You can send messages to yourself using your public key: %x\n", client.publicKey)
	fmt.Printf("💡 Use /online to see other connected clients and their public keys\n")
	fmt.Printf("💡 Encrypted messages are automatically decrypted when received 🔓\n")
	fmt.Printf("💡 For secure encryption, establish a connection first with /connect\n")

	scanner := bufio.NewScanner(os.Stdin)
	fmt.Print("> ")

	for scanner.Scan() {
		input := strings.TrimSpace(scanner.Text())

		if input == "exit" {
			break
		}

		if strings.HasPrefix(input, "/msg ") {
			parts := strings.SplitN(input, " ", 3)
			if len(parts) < 3 {
				fmt.Println("⚠️ Usage: /msg <public_key> <text>")
				fmt.Print("> ")
				continue
			}
			targetPubKey := parts[1]
			messageText := parts[2]
			if err := client.SendMessage(targetPubKey, messageText, false); err != nil {
				fmt.Printf("⚠️ %v\n", err)
			}
		} else if strings.HasPrefix(input, "/encrypt ") {
			parts := strings.SplitN(input, " ", 3)
			if len(parts) < 3 {
				fmt.Println("⚠️ Usage: /encrypt <public_key> <text>")
				fmt.Print("> ")
				continue
			}
			targetPubKey := parts[1]
			messageText := parts[2]
			if err := client.SendMessage(targetPubKey, messageText, true); err != nil {
				fmt.Printf("⚠️ %v\n", err)
			}
		} else if strings.HasPrefix(input, "/setup ") {
			parts := strings.SplitN(input, " ", 2)
			if len(parts) < 2 {
				fmt.Println("⚠️ Usage: /setup <ed25519_public_key>")
				fmt.Print("> ")
				continue
			}
			targetPubKey := parts[1]
			// Get X25519 key for the target peer
			x25519Key, err := client.GetX25519Key(targetPubKey)
			if err != nil {
				fmt.Printf("❌ Failed to get X25519 key: %v\n", err)
			} else {
				fmt.Printf("🔐 X25519 key for %s: %s\n", targetPubKey, x25519Key)
				// Store the key locally
				x25519KeyBytes, err := hex.DecodeString(x25519Key)
				if err == nil && len(x25519KeyBytes) == 32 {
					var key [32]byte
					copy(key[:], x25519KeyBytes)
					if err := client.storeX25519Key(targetPubKey, key); err != nil {
						fmt.Printf("⚠️ Failed to store X25519 key locally: %v\n", err)
					} else {
						fmt.Printf("✅ X25519 key stored locally for %s\n", targetPubKey)
					}
				}
			}
		} else if strings.HasPrefix(input, "/connect ") {
			parts := strings.SplitN(input, " ", 2)
			if len(parts) < 2 {
				fmt.Println("⚠️ Usage: /connect <public_key>")
				fmt.Print("> ")
				continue
			}
			targetPubKey := parts[1]
			if err := client.RequestConnection(targetPubKey); err != nil {
				fmt.Printf("⚠️ %v\n", err)
			}
		} else if strings.HasPrefix(input, "/accept ") {
			parts := strings.SplitN(input, " ", 2)
			if len(parts) < 2 {
				fmt.Println("⚠️ Usage: /accept <public_key>")
				fmt.Print("> ")
				continue
			}
			targetPubKey := parts[1]
			if err := client.AcceptConnection(targetPubKey); err != nil {
				fmt.Printf("⚠️ Failed to accept connection: %v\n", err)
			}
		} else if strings.HasPrefix(input, "/reject ") {
			parts := strings.SplitN(input, " ", 2)
			if len(parts) < 2 {
				fmt.Println("⚠️ Usage: /reject <public_key>")
				fmt.Print("> ")
				continue
			}
			targetPubKey := parts[1]
			if err := client.RejectConnection(targetPubKey); err != nil {
				fmt.Printf("⚠️ Failed to reject connection: %v\n", err)
			}
		} else if strings.HasPrefix(input, "/history ") {
			parts := strings.SplitN(input, " ", 2)
			if len(parts) < 2 {
				fmt.Println("⚠️ Usage: /history <public_key>")
				fmt.Print("> ")
				continue
			}
			peerPubKey := parts[1]
			if err := client.GetMessageHistory(peerPubKey); err != nil {
				fmt.Printf("⚠️ Failed to get message history: %v\n", err)
			}
		} else if input == "/online" {
			client.ListConnections()
		} else {
			fmt.Println("⚠️ Unknown command. Use /msg, /encrypt, /connect, /accept, /reject, /history, or /online")
		}

		fmt.Print("> ")
	}

	// Disconnect
	client.Disconnect()
	fmt.Println("Disconnected from relay server")
}

// TODO: Remove x25519_keys.json, use in-memory storage instead
