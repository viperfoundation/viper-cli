package main

// vcap-announce: per-peer upgrade to v3 with no relay change. A client that reads v3 sends ONE plain v1 chat text
// (announceText) before its first ordinary text to a peer; a new client that receives it hides it and pins the sender.
// Ordinary messages carry nothing extra. A peer pinned as v3-capable gets v3; pins never go back.

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
)

// tagEncode writes ASCII as Unicode tag characters (each byte b as U+E0000+b), the app's MessageEnvelope.tags().
func tagEncode(ascii string) string {
	var b strings.Builder
	for _, r := range ascii {
		b.WriteRune(0xE0000 + r)
	}
	return b.String()
}

// announcePrefix + the first 16 lowercase hex chars of the SENDER's Ed25519 key is the announce text: one ordinary
// v1 chat message, sent once per peer before the first ordinary text. Old clients show it as a text.
const announcePrefix = "🔒 Viper: this chat can use stronger encryption (v3). Update Viper to turn it on. v3:"

func announceText(senderHex string) string { return announcePrefix + strings.ToLower(senderHex)[:16] }

// parseAnnounce: text is exactly the prefix + 16 lowercase hex chars.
func parseAnnounce(text string) (hex16 string, ok bool) {
	h, ok := strings.CutPrefix(text, announcePrefix)
	if !ok || len(h) != 16 {
		return "", false
	}
	for _, r := range h {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return "", false
		}
	}
	return h, true
}

// stripVcap drops every tag-encoded {vcap:...} sequence ("{vcap:" to the next "}"): markers an earlier test build put
// in the text. Display and storage only; nothing pins from it.
func stripVcap(text string) string {
	open, end := tagEncode("{vcap:"), tagEncode("}")
	for {
		i := strings.Index(text, open)
		if i < 0 {
			return text
		}
		j := strings.Index(text[i+len(open):], end)
		if j < 0 {
			return text
		}
		text = text[:i] + text[i+len(open)+j+len(end):]
	}
}

// isControlText: texts that keep today's format and never carry the marker (read receipts, the app's edit, reaction
// and live-location headers).
func isControlText(text string) bool {
	if controlPrefix(text) != "" {
		return true
	}
	for _, p := range []string{"✏️ Edited", "Reacted ", "📍 Live update"} {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}

func (c *ClientRelay) isV3Peer(peer string) bool {
	c.v3Mu.Lock()
	defer c.v3Mu.Unlock()
	return c.v3Peers[strings.ToLower(peer)]
}

// pinV3 records peer as v3-capable (never undone) and tells the store once.
func (c *ClientRelay) pinV3(peer string) {
	peer = strings.ToLower(peer)
	c.v3Mu.Lock()
	if c.v3Peers == nil {
		c.v3Peers = map[string]bool{}
	}
	fresh := !c.v3Peers[peer]
	c.v3Peers[peer] = true
	c.v3Mu.Unlock()
	if fresh && c.onPin != nil {
		c.onPin(peer)
	}
}

func (c *ClientRelay) loadV3Peers(m map[string]bool) {
	c.v3Mu.Lock()
	defer c.v3Mu.Unlock()
	if c.v3Peers == nil {
		c.v3Peers = map[string]bool{}
	}
	for k, v := range m {
		if v {
			c.v3Peers[strings.ToLower(k)] = true
		}
	}
}

func (c *ClientRelay) v3PeersSnapshot() map[string]bool {
	c.v3Mu.Lock()
	defer c.v3Mu.Unlock()
	out := make(map[string]bool, len(c.v3Peers))
	for k := range c.v3Peers {
		out[k] = true
	}
	return out
}

// openPlain turns a decrypted record into display text. The sender is pinned when the record opened as v3, or when the
// text is an announce naming the sender's own key prefix (a reflected announce carries mine and pins nothing).
func (c *ClientRelay) openPlain(peer string, plaintext []byte, v3 bool) string {
	text := stripVcap(string(plaintext))
	pin := v3
	if h, ok := parseAnnounce(text); ok && len(peer) >= 16 && h == strings.ToLower(peer)[:16] {
		pin = true
	}
	if pin && peer != publicKeyToHex(c.publicKey) {
		c.pinV3(peer)
	}
	return text
}

func (c *ClientRelay) wasAnnounced(peer string) bool {
	c.v3Mu.Lock()
	defer c.v3Mu.Unlock()
	return c.announced[strings.ToLower(peer)]
}

func (c *ClientRelay) markAnnounced(peer string) {
	peer = strings.ToLower(peer)
	c.v3Mu.Lock()
	if c.announced == nil {
		c.announced = map[string]bool{}
	}
	fresh := !c.announced[peer]
	c.announced[peer] = true
	c.v3Mu.Unlock()
	if fresh && c.onAnnounced != nil {
		c.onAnnounced(peer)
	}
}

func (c *ClientRelay) loadAnnounced(m map[string]bool) {
	c.v3Mu.Lock()
	defer c.v3Mu.Unlock()
	if c.announced == nil {
		c.announced = map[string]bool{}
	}
	for k, v := range m {
		if v {
			c.announced[strings.ToLower(k)] = true
		}
	}
}

func (c *ClientRelay) announcedSnapshot() map[string]bool {
	c.v3Mu.Lock()
	defer c.v3Mu.Unlock()
	out := make(map[string]bool, len(c.announced))
	for k := range c.announced {
		out[k] = true
	}
	return out
}

// announceFirst sends the announce before the first ordinary text to a peer that is neither pinned nor announced
// (auto mode only, never to self). It is marked done only once the announce was accepted; on failure the real message
// follows anyway, and the next send tries again.
// shortcut: the CLI does not send push-silent envelopes ("2|s|" is not implemented here), so the announce is a normal push.
func (c *ClientRelay) announceFirst(peer, text string) {
	if forceV1.Load() || modernEncryption.Load() || isControlText(text) || peer == publicKeyToHex(c.publicKey) ||
		c.isV3Peer(peer) || c.wasAnnounced(peer) {
		return
	}
	id := make([]byte, 32)
	rand.Read(id)
	storeID := hex.EncodeToString(id)
	ann := announceText(publicKeyToHex(c.publicKey))
	if c.trySendDirect(peer, ann, storeID) {
		c.markAnnounced(peer)
		return
	}
	msg, err := c.sealedMessage(peer, ann)
	if err != nil {
		return
	}
	msg.MessageID = id
	if c.deliver(msg) == nil {
		c.markAnnounced(peer)
	}
}
