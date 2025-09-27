package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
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
	"github.com/xssnick/tonutils-go/adnl/rldp"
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

// NoiseSession holds cipher states for a peer
type NoiseSession struct {
	sendCipher *noise.CipherState
	recvCipher *noise.CipherState
}

type ClientRelay struct {
	gateway      *adnl.Gateway
	privateKey   ed25519.PrivateKey
	publicKey    ed25519.PublicKey
	serverPubKey ed25519.PublicKey
	peer         adnl.Peer
	rldp         *rldp.RLDP
	// Established Noise sessions for encryption/decryption
	noiseSessions sync.Map // map[string]*NoiseSession - key is peer public key hex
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

	// Create self-session immediately on startup using our own public key
	if err := client.establishNoiseSession(publicKeyToHex(pubKey)); err != nil {
		return nil, fmt.Errorf("failed to establish self-session: %v", err)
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
		// Handle encrypted message - try session first, then fallback
		var decryptedText string
		var err error
		var decrypted bool

		if sessionData, exists := c.noiseSessions.Load(data.From); exists {
			// Try using existing session first
			session := sessionData.(*NoiseSession)
			if session.recvCipher != nil {
				decryptedBytes, decErr := session.recvCipher.Decrypt(nil, nil, data.EncryptedData)
				if decErr == nil {
					decryptedText = string(decryptedBytes)
					decrypted = true
					// c.Output(fmt.Sprintf("\n🔒 Decrypted message from %s (via session): %s\n", data.From, decryptedText))
					c.Output(fmt.Sprintf("\n🔒 Decrypted message from %s: %s\n", data.From, decryptedText))
				} else {
					c.Output(fmt.Sprintf("\n🔒 Session decrypt failed from %s: %v, trying fallback...\n", data.From, decErr))
				}
			}
		}

		if !decrypted {
			// Fallback to one-time decryption
			decryptedText, err = decryptMessage(data.EncryptedData, c.privateKey)
			if err != nil {
				c.Output(fmt.Sprintf("\n🔒 Encrypted message from %s (failed to decrypt: %v)\n", data.From, err))
			} else {
				c.Output(fmt.Sprintf("\n🔒 Decrypted message from %s (via fallback): %s\n", data.From, decryptedText))
			}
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

			// Establish Noise session for efficient encryption
			if err := c.establishNoiseSession(data.From); err != nil {
				c.Output(fmt.Sprintf("Warning: failed to establish secure session with %s: %v\n", data.From, err))
			} else {
				// c.Output(fmt.Sprintf("🔒 Secure session established with %s\n", data.From))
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

// establishNoiseSession creates cipher states for a peer using simple deterministic approach
func (c *ClientRelay) establishNoiseSession(targetPubKey string) error {
	// Check if session already exists
	if _, exists := c.noiseSessions.Load(targetPubKey); exists {
		return nil // Already established
	}

	// Create a shared secret based on both public keys (deterministic)
	ourKey := publicKeyToHex(c.publicKey)
	theirKey := targetPubKey

	// Special handling for self-communication
	if ourKey == theirKey {
		// For self-messages, create two identical cipher states
		sessionSeed := "self_" + ourKey
		cs := noise.NewCipherSuite(
			noise.DH25519,
			noise.CipherChaChaPoly,
			noise.HashBLAKE2s,
		)

		// Generate static keypair for self
		staticKeypair, err := cs.GenerateKeypair(strings.NewReader(sessionSeed))
		if err != nil {
			return fmt.Errorf("failed to generate self keypair: %v", err)
		}

		// Create two identical handshake states - one for send, one for receive
		config := noise.Config{
			CipherSuite: cs,
			Pattern:     noise.HandshakeN,
			Initiator:   true,
			Random:      strings.NewReader(sessionSeed + "_send"),
			PeerStatic:  staticKeypair.Public,
		}

		hsSend, err := noise.NewHandshakeState(config)
		if err != nil {
			return fmt.Errorf("failed to create self send handshake: %v", err)
		}

		// Create identical handshake for receive
		config.Random = strings.NewReader(sessionSeed + "_send") // Same seed for deterministic result
		hsRecv, err := noise.NewHandshakeState(config)
		if err != nil {
			return fmt.Errorf("failed to create self recv handshake: %v", err)
		}

		// Create send cipher
		_, sendCipher, _, err := hsSend.WriteMessage(nil, []byte("self_message"))
		if err != nil {
			return fmt.Errorf("self send handshake failed: %v", err)
		}

		// Create identical receive cipher
		_, recvCipher, _, err := hsRecv.WriteMessage(nil, []byte("self_message"))
		if err != nil {
			return fmt.Errorf("self recv handshake failed: %v", err)
		}

		// Store the session with identical but separate cipher instances
		session := &NoiseSession{
			sendCipher: sendCipher,
			recvCipher: recvCipher,
		}
		c.noiseSessions.Store(targetPubKey, session)

		return nil
	}

	// Ensure both sides use the same order for deterministic results
	var sessionSeed string
	if strings.Compare(ourKey, theirKey) < 0 {
		sessionSeed = ourKey + theirKey
	} else {
		sessionSeed = theirKey + ourKey
	}

	// Create deterministic XX handshake
	isInitiator := strings.Compare(ourKey, theirKey) < 0

	config := noise.Config{
		CipherSuite: noise.NewCipherSuite(
			noise.DH25519,
			noise.CipherChaChaPoly,
			noise.HashBLAKE2s,
		),
		Pattern:   noise.HandshakeXX,
		Initiator: isInitiator,
		Random:    strings.NewReader(sessionSeed), // Deterministic random
	}

	// Generate our static keypair from our own seed (unique per client)
	ourSeed := sessionSeed + ourKey
	ourKeypair, err := config.CipherSuite.GenerateKeypair(strings.NewReader(ourSeed))
	if err != nil {
		return fmt.Errorf("failed to generate our keypair: %v", err)
	}
	config.StaticKeypair = ourKeypair

	// Generate peer's static keypair from their seed (for simulation)
	theirSeed := sessionSeed + theirKey
	theirKeypair, err := config.CipherSuite.GenerateKeypair(strings.NewReader(theirSeed))
	if err != nil {
		return fmt.Errorf("failed to generate their keypair: %v", err)
	}

	// Create handshake state
	hs, err := noise.NewHandshakeState(config)
	if err != nil {
		return fmt.Errorf("failed to create handshake state: %v", err)
	}

	// Simulate full XX handshake deterministically
	var sendCipher, recvCipher *noise.CipherState

	if isInitiator {
		// Initiator side: -> e, <- e ee s es, -> s se

		// Message 1: -> e
		msg1, _, _, err := hs.WriteMessage(nil, nil)
		if err != nil {
			return fmt.Errorf("initiator msg1 failed: %v", err)
		}

		// Create responder for simulation
		responderConfig := config
		responderConfig.Initiator = false
		responderConfig.StaticKeypair = theirKeypair
		responderHS, err := noise.NewHandshakeState(responderConfig)
		if err != nil {
			return fmt.Errorf("failed to create responder: %v", err)
		}

		// Responder reads msg1, sends msg2: <- e ee s es
		_, _, _, err = responderHS.ReadMessage(nil, msg1)
		if err != nil {
			return fmt.Errorf("responder read msg1 failed: %v", err)
		}

		msg2, _, _, err := responderHS.WriteMessage(nil, nil)
		if err != nil {
			return fmt.Errorf("responder msg2 failed: %v", err)
		}

		// Initiator reads msg2, sends msg3: -> s se
		_, _, _, err = hs.ReadMessage(nil, msg2)
		if err != nil {
			return fmt.Errorf("initiator read msg2 failed: %v", err)
		}

		_, sendCipher, recvCipher, err = hs.WriteMessage(nil, nil)
		if err != nil {
			return fmt.Errorf("initiator msg3 failed: %v", err)
		}

	} else {
		// Responder side: simulate the same handshake but from responder perspective

		// Create initiator for simulation
		initiatorConfig := config
		initiatorConfig.Initiator = true
		initiatorConfig.StaticKeypair = theirKeypair
		initiatorHS, err := noise.NewHandshakeState(initiatorConfig)
		if err != nil {
			return fmt.Errorf("failed to create initiator: %v", err)
		}

		// Initiator sends msg1: -> e
		msg1, _, _, err := initiatorHS.WriteMessage(nil, nil)
		if err != nil {
			return fmt.Errorf("simulated initiator msg1 failed: %v", err)
		}

		// We (responder) read msg1, send msg2: <- e ee s es
		_, _, _, err = hs.ReadMessage(nil, msg1)
		if err != nil {
			return fmt.Errorf("responder read msg1 failed: %v", err)
		}

		msg2, _, _, err := hs.WriteMessage(nil, nil)
		if err != nil {
			return fmt.Errorf("responder msg2 failed: %v", err)
		}

		// Initiator reads msg2, sends msg3: -> s se
		_, _, _, err = initiatorHS.ReadMessage(nil, msg2)
		if err != nil {
			return fmt.Errorf("initiator read msg2 failed: %v", err)
		}

		msg3, _, _, err := initiatorHS.WriteMessage(nil, nil)
		if err != nil {
			return fmt.Errorf("initiator msg3 failed: %v", err)
		}

		// We (responder) read msg3 to complete handshake
		_, recvCipher, sendCipher, err = hs.ReadMessage(nil, msg3)
		if err != nil {
			return fmt.Errorf("responder read msg3 failed: %v", err)
		}
	}

	var sessionSendCipher, sessionRecvCipher *noise.CipherState
	sessionSendCipher = sendCipher
	sessionRecvCipher = recvCipher

	// Store the session
	session := &NoiseSession{
		sendCipher: sessionSendCipher,
		recvCipher: sessionRecvCipher,
	}
	c.noiseSessions.Store(targetPubKey, session)

	// c.Output(fmt.Sprintf("🔒 Session established: our=%s, their=%s, we_are_initiator=%v\n",
	// 	ourKey[:8], theirKey[:8], strings.Compare(ourKey, theirKey) < 0))

	return nil
}

// Noise Protocol encryption/decryption functions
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

// Noise Protocol uses Ed25519 keys directly

// This function is no longer needed for asymmetric encryption
// but keeping it for backward compatibility
func generateSharedKey(privateKey ed25519.PrivateKey, publicKey ed25519.PublicKey) []byte {
	// This function is deprecated - we now use asymmetric encryption
	// Return empty key to indicate this should not be used
	return nil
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

	// Ensure session exists for the target (create if needed)
	if _, exists := c.noiseSessions.Load(targetPubKey); !exists {
		if err := c.establishNoiseSession(targetPubKey); err != nil {
			return fmt.Errorf("failed to establish session with %s: %v", targetPubKey, err)
		}
	}

	// Get Noise session for this peer
	sessionData, exists := c.noiseSessions.Load(targetPubKey)
	if !exists {
		return fmt.Errorf("no session available for %s", targetPubKey)
	}

	session := sessionData.(*NoiseSession)
	if session.sendCipher == nil {
		return fmt.Errorf("invalid session cipher for %s", targetPubKey)
	}

	// Encrypt with Noise session
	encryptedData, err := session.sendCipher.Encrypt(nil, nil, []byte(message))
	if err != nil {
		return fmt.Errorf("failed to encrypt with session: %v", err)
	}
	// c.Output(fmt.Sprintf("🔒 Encrypting with Noise session for %s\n", targetPubKey))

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

				// Establish Noise session for efficient encryption
				if err := c.establishNoiseSession(targetPubKey); err != nil {
					fmt.Printf("Warning: failed to establish secure session with %s: %v\n", targetPubKey, err)
				} else {
					// just continue
					// fmt.Printf("🔒 Secure session established with %s\n", targetPubKey)
				}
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

	// Connect to server
	serverAddr := "127.0.0.1:9000"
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
