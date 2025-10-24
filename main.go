package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/xssnick/tonutils-go/adnl"
	"github.com/xssnick/tonutils-go/adnl/dht"
	"github.com/xssnick/tonutils-go/adnl/keys"
	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/liteclient"
	"github.com/xssnick/tonutils-go/tl"
)

const (
	keyFile           = "relay_server_key.txt"
	clientKeyFile     = "client_key.txt"
	clientPrivKeyFile = "client_private.key"
)

// Gateway ping management
var gatewayPingTicker *time.Ticker
var gatewayPingMutex sync.RWMutex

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
	From      string `tl:"string"`
	To        string `tl:"string"`
	PublicKey []byte `tl:"bytes"`
	Signature []byte `tl:"bytes"`
	MessageID []byte `tl:"int256"`
}

// Connection response structure
type ConnectionResponse struct {
	From      string `tl:"string"`
	To        string `tl:"string"`
	Accepted  bool   `tl:"bool"`
	Message   string `tl:"string"`
	MessageID []byte `tl:"int256"`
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
	// Output synchronization
	outputMutex sync.Mutex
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
func loadOrGenerateClientKeys() (ed25519.PublicKey, ed25519.PrivateKey, error) {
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

func NewClientRelay(serverKey string) (*ClientRelay, error) {
	// Load or generate client keys
	pubKey, privKey, err := loadOrGenerateClientKeys()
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

	client := &ClientRelay{
		gateway:      gateway,
		privateKey:   privKey,
		publicKey:    pubKey,
		serverPubKey: serverPubKey,
	}

	return client, nil
}

// Output method to send messages with mutex synchronization
func (c *ClientRelay) Output(message string) {
	c.outputMutex.Lock()
	defer c.outputMutex.Unlock()
	fmt.Print(message)
}

func (c *ClientRelay) Connect(serverAddr string) error {
	// Register TL structures first
	tl.Register(ChatMessage{}, "chat.message from:string to:string content:string timestamp:long message_id:int256 = chat.Message")
	tl.Register(ChatResponse{}, "chat.response success:bool message:string message_id:int256 = chat.Response")
	tl.Register(ConnectionRequest{}, "chat.connection_request from:string to:string public_key:bytes signature:bytes message_id:int256 = chat.ConnectionRequest")
	tl.Register(ConnectionResponse{}, "chat.connection_response from:string to:string accepted:bool message:string message_id:int256 = chat.ConnectionResponse")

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

		// Display received message
		if data.From == publicKeyToHex(c.publicKey) {
			c.Output(fmt.Sprintf("\n📩 Message to yourself: %s\n", data.Content))
		} else {
			c.Output(fmt.Sprintf("\n📩 Message from %s: %s\n", data.From, data.Content))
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
		c.Output(fmt.Sprintf("Signature: %x\n", data.Signature))
		c.Output(fmt.Sprintf("Use /accept %s or /reject %s to respond\n", data.From, data.From))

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

func (c *ClientRelay) SendMessage(targetPubKey, message string) error {
	// Allow sending to self, but require connection for others
	// if targetPubKey != publicKeyToHex(c.publicKey) {
	// 	if _, exists := c.connections.Load(targetPubKey); !exists {
	// 		return fmt.Errorf("no accepted connection to %s. Use /connect first", targetPubKey)
	// 	}
	// }

	messageID := make([]byte, 32)
	rand.Read(messageID)
	msg := ChatMessage{
		From:      publicKeyToHex(c.publicKey),
		To:        targetPubKey,
		Content:   message,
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
			fmt.Printf("✅ %s\n", response.Message)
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
		From:      publicKeyToHex(c.publicKey),
		To:        targetPubKey,
		PublicKey: c.publicKey,
		Signature: signature,
		MessageID: messageID,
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
				From:      publicKeyToHex(c.publicKey),
				To:        targetPubKey,
				Accepted:  true,
				Message:   "Connection accepted",
				MessageID: messageID,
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
				From:      publicKeyToHex(c.publicKey),
				To:        targetPubKey,
				Accepted:  false,
				Message:   "Connection rejected",
				MessageID: messageID,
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
	if len(os.Args) < 2 {
		fmt.Println("Usage: go run clientRelay/main.go <server_key>")
		fmt.Println("Example: go run clientRelay/main.go <server_public_key_hex>")
		os.Exit(1)
	}

	serverKey := os.Args[1]

	// Create client
	client, err := NewClientRelay(serverKey)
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

	// Save client keys after successful connection
	if err := client.SaveKeys(); err != nil {
		log.Printf("Warning: failed to save client keys: %v", err)
	} else {
		fmt.Printf("✅ Client keys saved to %s and %s\n", clientKeyFile, clientPrivKeyFile)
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
	fmt.Printf("Your public key: %x\n", client.publicKey)
	fmt.Println("\n=== Relay Chat ===")
	fmt.Println("Commands:")
	fmt.Println("/online - list connected clients")
	fmt.Println("/msg <public_key> <text> - send message to specific client")
	fmt.Println("/connect <public_key> - request connection to another client")
	fmt.Println("/accept <public_key> - accept connection request")
	fmt.Println("/reject <public_key> - reject connection request")
	fmt.Println("exit - disconnect and exit")
	fmt.Printf("\n💡 You can send messages to yourself using your public key: %x\n", client.publicKey)
	fmt.Printf("💡 Use /online to see other connected clients and their public keys\n")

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
			if err := client.SendMessage(targetPubKey, messageText); err != nil {
				fmt.Printf("⚠️ %v\n", err)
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
		} else if input == "/online" {
			client.ListConnections()
		} else {
			fmt.Println("⚠️ Unknown command. Use /msg, /connect, /accept, /reject, /online, or /ping")
		}

		fmt.Print("> ")
	}

	// Disconnect
	client.Disconnect()
	fmt.Println("Disconnected from relay server")
}
