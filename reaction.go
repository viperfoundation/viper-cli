package main

// Chat reactions on the wire, as the app sends them (viper-private macos/mobile/tonwhisper.go: SubmitReaction ~3498,
// receive ~1965, decryptReactionEmojiWithContext ~4148). The emoji is sealed like a message body and sent as "1|ENC|…".

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/xssnick/tonutils-go/adnl/rldp"
)

// ChatMessageReaction is chat.reaction (registered in registerTLTypes): Emoji is the sealed emoji.
type ChatMessageReaction struct {
	From      string `tl:"string"`
	To        string `tl:"string"`
	MessageID []byte `tl:"int256"`
	Emoji     string `tl:"string"`
}

// reactionKey is the X25519 key a reaction between me and peerHex is sealed with (my own key for Saved Messages).
func (c *ClientRelay) reactionKey(peerHex string) ([32]byte, error) {
	if peerHex == publicKeyToHex(c.publicKey) {
		return c.x25519PublicKey, nil
	}
	ed, err := hexToPublicKey(peerHex)
	if err != nil {
		return [32]byte{}, fmt.Errorf("failed to parse reaction target public key: %v", err)
	}
	return ed25519PublicKeyToX25519(ed)
}

// SendReaction sends my reaction emoji to the message messageIDHex in the chat with peer. Sending the same emoji
// again changes nothing: the app has no reaction removal on the wire.
func (c *ClientRelay) SendReaction(peer, messageIDHex, emoji string) error {
	id, err := hex.DecodeString(messageIDHex)
	if err != nil {
		return fmt.Errorf("invalid messageID format: %v", err)
	}
	key, err := c.reactionKey(peer)
	if err != nil {
		return err
	}
	nonce, ciphertext, err := encryptMessage(c.x25519PrivateKey, key, []byte(emoji))
	if err != nil {
		return fmt.Errorf("failed to encrypt reaction: %v", err)
	}
	sealed := fmt.Sprintf("1|ENC|%s|%s", base64.StdEncoding.EncodeToString(nonce), base64.StdEncoding.EncodeToString(ciphertext))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp ChatResponse
	q := ChatMessageReaction{From: publicKeyToHex(c.publicKey), To: peer, MessageID: id, Emoji: sealed}
	if err := c.query(ctx, 2048, q, &resp); err != nil {
		return fmt.Errorf("failed to submit reaction: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("server returned error: %s", resp.Message)
	}
	return nil
}

// openReaction returns the emoji a reaction carries; text that is not sealed is taken as it is (as the app does).
func (c *ClientRelay) openReaction(r ChatMessageReaction) (string, error) {
	payload, _ := strings.CutPrefix(r.Emoji, "1|")
	if !strings.HasPrefix(payload, "ENC|") {
		return payload, nil
	}
	parts := strings.Split(payload, "|")
	if len(parts) != 3 {
		return "", fmt.Errorf("invalid encrypted reaction format")
	}
	nonce, err := base64.StdEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	ciphertext, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return "", err
	}
	// The sealing key is the other side of the chat: the peer, or for my own reaction the message's other participant.
	counterpart := r.From
	if r.From == publicKeyToHex(c.publicKey) {
		counterpart = r.To
	}
	key, err := c.reactionKey(counterpart)
	if err != nil {
		return "", err
	}
	plain, err := decryptMessage(c.x25519PrivateKey, key, nonce, ciphertext)
	return string(plain), err
}

// handleReaction stores an incoming chat.reaction through onReaction and answers the relay as the app does.
func (c *ClientRelay) handleReaction(rl relayTransport, transferID []byte, query *rldp.Query, data ChatMessageReaction) error {
	if emoji, err := c.openReaction(data); err == nil && c.onReaction != nil {
		c.onReaction(data.From, hex.EncodeToString(data.MessageID), emoji)
	} else if err != nil {
		c.Output(fmt.Sprintf("\n%s reaction from %s not opened: %v\n", tag("warn"), data.From, err))
	}
	return rl.SendAnswer(context.Background(), query.MaxAnswerSize, query.Timeout, query.ID, transferID,
		ChatResponse{Success: true, Message: "Reaction update received", MessageID: data.MessageID})
}
