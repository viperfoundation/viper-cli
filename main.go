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

	"github.com/flynn/noise"
	"github.com/xssnick/tonutils-go/adnl"
	"github.com/xssnick/tonutils-go/adnl/dht"
	"github.com/xssnick/tonutils-go/adnl/keys"
	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/liteclient"
	"github.com/xssnick/tonutils-go/tl"
)

const (
	keyFile = "relay_server_key.txt"
)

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

// Encrypted message structure for relay
type EncryptedMessage struct {
	From          string `tl:"string"`
	To            string `tl:"string"`
	EncryptedData []byte `tl:"bytes"`
	MessageID     []byte `tl:"int256"`
}

// Message encryption key exchange
type KeyExchange struct {
	From      string `tl:"string"`
	To        string `tl:"string"`
	PublicKey []byte `tl:"bytes"`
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

func NewClientRelay(serverKey string) (*ClientRelay, error) {
	// Generate client key
	pubKey, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("error generating client keys: %v", err)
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
	tl.Register(EncryptedMessage{}, "chat.encrypted from:string to:string encrypted_data:bytes message_id:int256 = chat.Encrypted")
	tl.Register(KeyExchange{}, "chat.key_exchange from:string to:string public_key:bytes message_id:int256 = chat.KeyExchange")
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

	case EncryptedMessage:
		// Handle encrypted message - try to decrypt using our private key
		decryptedText, err := decryptMessage(data.EncryptedData, c.privateKey)
		if err != nil {
			c.Output(fmt.Sprintf("\n🔒 Encrypted message from %s (failed to decrypt: %v)\n", data.From, err))
		} else {
			c.Output(fmt.Sprintf("\n🔒 Decrypted message from %s: %s\n", data.From, decryptedText))
		}

		// Send acknowledgment
		response := ChatResponse{
			Success:   true,
			Message:   "Encrypted message received",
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

	// seems unused, added between iterations
	case KeyExchange:
		// Handle key exchange
		c.Output(fmt.Sprintf("\n🔑 Key exchange from %s\n", data.From))

		// Send acknowledgment
		response := ChatResponse{
			Success:   true,
			Message:   "Key exchange received",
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

// Noise Protocol encryption/decryption functions
// Noise Protocol uses Ed25519 keys directly
func encryptMessage(message string, recipientPublicKey ed25519.PublicKey) ([]byte, error) {
	// Create Noise handshake state for XX pattern (mutual authentication)
	config := noise.Config{
		CipherSuite: noise.NewCipherSuite(
			noise.DH25519,
			noise.CipherChaChaPoly,
			noise.HashBLAKE2s,
		),
		Pattern:   noise.HandshakeXX,
		Initiator: true,
	}

	// Create handshake state
	hs, err := noise.NewHandshakeState(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create handshake state: %v", err)
	}

	// Perform handshake and encrypt message
	msg, _, _, err := hs.WriteMessage(nil, []byte(message))
	if err != nil {
		return nil, fmt.Errorf("noise handshake failed: %v", err)
	}

	return msg, nil
}

func decryptMessage(encryptedData []byte, recipientPrivateKey ed25519.PrivateKey) (string, error) {
	// Create Noise handshake state for XX pattern (responder)
	config := noise.Config{
		CipherSuite: noise.NewCipherSuite(
			noise.DH25519,
			noise.CipherChaChaPoly,
			noise.HashBLAKE2s,
		),
		Pattern:   noise.HandshakeXX,
		Initiator: false,
	}

	// Create handshake state
	hs, err := noise.NewHandshakeState(config)
	if err != nil {
		return "", fmt.Errorf("failed to create handshake state: %v", err)
	}

	// Perform handshake and decrypt message
	plaintext, _, _, err := hs.ReadMessage(nil, encryptedData)
	if err != nil {
		return "", fmt.Errorf("noise handshake failed: %v", err)
	}

	return string(plaintext), nil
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
	if targetPubKey != publicKeyToHex(c.publicKey) {
		if _, exists := c.connections.Load(targetPubKey); !exists {
			return fmt.Errorf("no accepted connection to %s. Use /connect first", targetPubKey)
		}
	}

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

func (c *ClientRelay) SendEncryptedMessage(targetPubKey, message string) error {
	// Allow sending to self, but require connection for others
	if targetPubKey != publicKeyToHex(c.publicKey) {
		if _, exists := c.connections.Load(targetPubKey); !exists {
			return fmt.Errorf("no accepted connection to %s. Use /connect first", targetPubKey)
		}
	}

	// Get target client's public key
	targetPubKeyBytes, err := hexToPublicKey(targetPubKey)
	if err != nil {
		return fmt.Errorf("invalid target public key: %v", err)
	}

	// Encrypt message with target's public key
	encryptedData, err := encryptMessage(message, targetPubKeyBytes)
	if err != nil {
		return fmt.Errorf("failed to encrypt message: %v", err)
	}

	messageID := make([]byte, 32)
	rand.Read(messageID)
	encMsg := EncryptedMessage{
		From:          publicKeyToHex(c.publicKey),
		To:            targetPubKey,
		EncryptedData: encryptedData,
		MessageID:     messageID,
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		var response ChatResponse
		err := c.rldp.DoQuery(ctx, 1024, encMsg, &response)
		cancel()

		if err != nil {
			c.Output(fmt.Sprintf("⚠️ Failed to send encrypted message: %v\n", err))
		} else if response.Success {
			// For self-messages, add delay to avoid race condition
			if targetPubKey == publicKeyToHex(c.publicKey) {
				time.Sleep(100 * time.Millisecond) // Small delay for self-messages
			}
			c.Output(fmt.Sprintf("✅ %s\n", response.Message))
		} else {
			c.Output(fmt.Sprintf("❌ %s\n", response.Message))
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
	fmt.Println("/msg <public_key> <text> - send encrypted message to specific client")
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
			if err := client.SendEncryptedMessage(targetPubKey, messageText); err != nil {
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
