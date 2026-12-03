package main

// vcap: per-peer upgrade to v3 with no relay change. An ordinary v1 text ends with the marker {vcap:v3} written as
// Unicode tag characters (the app's MessageEnvelope.tags() scheme), inside the encryption. A peer whose message shows
// the marker, or opens as v3, is pinned as v3-capable: from then on we send it v3 with no marker. Pins never go back.

import "strings"

// tagEncode writes ASCII as Unicode tag characters (each byte b as U+E0000+b), the app's MessageEnvelope.tags().
func tagEncode(ascii string) string {
	var b strings.Builder
	for _, r := range ascii {
		b.WriteRune(0xE0000 + r)
	}
	return b.String()
}

const vcapOpen = "{vcap:"

// vcapMarkerFor is the marker a sender with Ed25519 key senderHex puts at the end of a text: "{vcap:v3:" + the first
// 16 lowercase hex chars of the sender's key + "}", as tag characters. The key prefix binds the claim to its author, so
// a relay that reflects my own text back as "from P" cannot make me pin P.
func vcapMarkerFor(senderHex string) string {
	return tagEncode("{vcap:v3:" + strings.ToLower(senderHex)[:16] + "}")
}

func addVcap(text, senderHex string) string { return text + vcapMarkerFor(senderHex) }

// stripVcap removes every tag-encoded {vcap:...} sequence ("{vcap:" to the next "}", old form and new) and returns
// the claims: the text between "{vcap:" and "}" decoded to ASCII, e.g. "v3:0123456789abcdef" or "v3".
func stripVcap(text string) (clean string, claims []string) {
	open, end := tagEncode(vcapOpen), tagEncode("}")
	for {
		i := strings.Index(text, open)
		if i < 0 {
			return text, claims
		}
		rest := text[i+len(open):]
		j := strings.Index(rest, end)
		if j < 0 {
			return text, claims // unterminated: not a marker
		}
		var c strings.Builder
		for _, r := range rest[:j] {
			if r >= 0xE0020 && r <= 0xE007E {
				c.WriteRune(r - 0xE0000)
			}
		}
		claims = append(claims, c.String())
		text = text[:i] + rest[j+len(end):]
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

// openPlain turns a decrypted record into display text: strips the marker, and pins the sender when the record opened
// as v3 or the marker names the sender's own key prefix (never ourselves).
func (c *ClientRelay) openPlain(peer string, plaintext []byte, v3 bool) string {
	text, claims := stripVcap(string(plaintext))
	pin := v3
	for _, cl := range claims {
		if len(peer) >= 16 && cl == "v3:"+strings.ToLower(peer)[:16] {
			pin = true
		}
	}
	if pin && peer != publicKeyToHex(c.publicKey) {
		c.pinV3(peer)
	}
	return text
}
