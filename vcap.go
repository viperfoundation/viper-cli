package main

// vcap: per-peer upgrade to v3 with no relay change. An ordinary v1 text ends with the marker {vcap:v3} written as
// Unicode tag characters (the app's MessageEnvelope.tags() scheme), inside the encryption. A peer whose message shows
// the marker, or opens as v3, is pinned as v3-capable: from then on we send it v3 with no marker. Pins never go back.

import "strings"

// vcapMarker = "{vcap:v3}" with every ASCII byte b as U+E0000+b (UTF-8 f3a081bb ... f3a081bd).
var vcapMarker = func() string {
	var b strings.Builder
	for _, r := range "{vcap:v3}" {
		b.WriteRune(0xE0000 + r)
	}
	return b.String()
}()

func addVcap(text string) string { return text + vcapMarker }

// stripVcap removes the exact marker sequence wherever it is; found = it was there.
func stripVcap(text string) (string, bool) {
	if !strings.Contains(text, vcapMarker) {
		return text, false
	}
	return strings.ReplaceAll(text, vcapMarker, ""), true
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

// openPlain turns a decrypted record into display text: strips the marker and pins the sender (not ourselves).
func (c *ClientRelay) openPlain(peer string, plaintext []byte, v3 bool) string {
	text, marked := stripVcap(string(plaintext))
	if (marked || v3) && peer != publicKeyToHex(c.publicKey) {
		c.pinV3(peer)
	}
	return text
}
