package main

// vcap-announce: per-peer upgrade to v3 with no relay change. Before the first ordinary text to a peer that is neither
// pinned nor announced, the client sends ONE plain v1 chat text announcing that it reads v3; a new client that gets it
// hides it and pins the sender. Ordinary messages carry nothing extra.

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/viperfoundation/viper-cli/internal/appref"
)

func useEnc(t *testing.T, mode string) {
	t.Helper()
	oldM, oldF := modernEncryption.Load(), forceV1.Load()
	t.Cleanup(func() { modernEncryption.Store(oldM); forceV1.Store(oldF) })
	modernEncryption.Store(mode == "v3")
	forceV1.Store(mode == "v1")
}

// plainOf opens a sealed message as the recipient would, WITHOUT the receive-side stripping.
func plainOf(t *testing.T, m ChatMessage, to, from party) (pt []byte, v3 bool) {
	t.Helper()
	c := to.client()
	_, nonce, ct := splitENC(t, m.Content)
	pt, err := decryptMessage(c.x25519PrivateKey, mustX(t, from), nonce, ct)
	if err != nil {
		t.Fatal(err)
	}
	return pt, isForwardSecretEnvelope(ct)
}

func splitENC(t *testing.T, content string) (string, []byte, []byte) {
	t.Helper()
	parts := strings.Split(stripAppPrefix(content), "|")
	n, err1 := base64.StdEncoding.DecodeString(parts[1])
	c, err2 := base64.StdEncoding.DecodeString(parts[2])
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	return parts[0], n, c
}

func mustX(t *testing.T, p party) [32]byte { t.Helper(); return p.xPub }

// recvLog runs a client's incoming messages through the same path as handleQuery's delivery and records what is shown.
func shownOf(c *ClientRelay, from string, m ChatMessage) (shown []string) {
	c.onMessage = func(_, _, text string) { shown = append(shown, text) }
	dec := c.tryDecryptMessage(m.Content, from)
	captureStdoutQuiet(func() { c.deliverChat(from, m.MessageID, m.Content, dec) })
	return
}

func captureStdoutQuiet(fn func()) {
	old := os.Stdout
	os.Stdout, _ = os.Open(os.DevNull)
	defer func() { os.Stdout = old }()
	fn()
}

func TestVcapAnnounceBytes(t *testing.T) {
	const want = "🔒 Viper: this chat can use stronger encryption (v3). Update Viper to turn it on. v3:0123456789abcdef"
	key := "0123456789ABCDEF" + strings.Repeat("0", 48)
	if got := announceText(key); got != want {
		t.Fatalf("%q", got)
	}
	t.Logf("announce hex: %s", hex.EncodeToString([]byte(want)))
	if h, ok := parseAnnounce(want); !ok || h != "0123456789abcdef" {
		t.Fatal(h, ok)
	}
	for _, bad := range []string{want + " ", " " + want, want[:len(want)-1], want + "0", strings.Replace(want, "0123", "012G", 1), "hello"} {
		if _, ok := parseAnnounce(bad); ok {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestVcapStripsLegacyTextMarker(t *testing.T) {
	for _, in := range []string{"hi" + tagEncode("{vcap:v3}"), "hi" + tagEncode("{vcap:v3:0123456789abcdef}"), "h" + tagEncode("{vcap:v3}") + "i"} {
		if got := stripVcap(in); got != "hi" {
			t.Fatalf("%q", got)
		}
	}
	if in := "hi" + tagEncode("{vcap:x"); stripVcap(in) != in {
		t.Fatal("unterminated stripped")
	}
}

// harness: a sender client over a fake relay; wire() returns what the relay got, in order.
func announceWorld(t *testing.T, a, b party) (*ClientRelay, func() []ChatMessage) {
	t.Helper()
	c := a.client()
	f := &fakeRelay{}
	c.rldp = f
	return c, func() []ChatMessage {
		f.mu.Lock()
		defer f.mu.Unlock()
		var out []ChatMessage
		for _, q := range f.queries {
			if m, ok := q.query.(ChatMessage); ok {
				out = append(out, m)
			}
		}
		return out
	}
}

func opened(t *testing.T, m ChatMessage, to, from party) (string, bool) {
	t.Helper()
	pt, v3 := plainOf(t, m, to, from)
	return string(pt), v3
}

func TestVcapFirstSendAnnouncesOnce(t *testing.T) {
	useEnc(t, "auto")
	a, b := newParty(t), newParty(t)
	c, wire := announceWorld(t, a, b)
	var announced []string
	c.onAnnounced = func(k string) { announced = append(announced, k) }
	if err := c.sendChat(b.hex(), "hello", hex.EncodeToString(newChatMessageID(nil, nil))); err != nil {
		t.Fatal(err)
	}
	w := wire()
	if len(w) != 2 {
		t.Fatalf("%d messages", len(w))
	}
	p0, v0 := opened(t, w[0], b, a)
	p1, v1 := opened(t, w[1], b, a)
	if v0 || v1 || p0 != announceText(a.hex()) || p1 != "hello" {
		t.Fatalf("%q %v / %q %v", p0, v0, p1, v1)
	}
	// the old app code opens the announce as plain text
	_, n, ct := splitENC(t, w[0].Content)
	if got, err := appref.Open(b.xPriv, a.xPub, n, ct); err != nil || string(got) != announceText(a.hex()) {
		t.Fatal(err, string(got))
	}
	// second send: no announce
	if err := c.sendChat(b.hex(), "again", hex.EncodeToString(newChatMessageID(nil, nil))); err != nil {
		t.Fatal(err)
	}
	if w = wire(); len(w) != 3 {
		t.Fatalf("second send: %d messages", len(w))
	}
	if p, _ := opened(t, w[2], b, a); p != "again" || len(announced) != 1 {
		t.Fatal(p, announced)
	}
}

func TestVcapNoAnnounceForSelfControlPinnedOrForced(t *testing.T) {
	a, b := newParty(t), newParty(t)
	check := func(mode, peer, text string, pin bool) {
		useEnc(t, mode)
		c, wire := announceWorld(t, a, b)
		if pin {
			c.pinV3(peer)
		}
		if err := c.sendChat(peer, text, hex.EncodeToString(newChatMessageID(nil, nil))); err != nil {
			t.Fatal(err)
		}
		if n := len(wire()); n != 1 {
			t.Fatalf("%s %q pin=%v: %d messages", mode, text, pin, n)
		}
	}
	check("auto", a.hex(), "note", false)
	check("auto", b.hex(), "READ_UP_TO:1700000000000", false)
	check("auto", b.hex(), "x", true)
	check("v1", b.hex(), "x", false)
	check("v3", b.hex(), "x", false)
}

func TestVcapReceivedAnnouncePinsHidesThenV3(t *testing.T) {
	useEnc(t, "auto")
	a, b := newParty(t), newParty(t)
	ann := sealed(t, a, b, announceText(a.hex()))
	cb := b.client()
	var pinned []string
	cb.onPin = func(k string) { pinned = append(pinned, k) }
	if shown := shownOf(cb, a.hex(), ann); len(shown) != 0 {
		t.Fatalf("announce shown: %q", shown)
	}
	if !cb.isV3Peer(a.hex()) || len(pinned) != 1 {
		t.Fatal("not pinned")
	}
	m, err := cb.sealedMessage(a.hex(), "next")
	if err != nil {
		t.Fatal(err)
	}
	if p, v3 := opened(t, m, a, b); !v3 || p != "next" {
		t.Fatalf("v3=%v %q", v3, p)
	}
}

func TestVcapReflectedOrForeignAnnounceHiddenNotPinned(t *testing.T) {
	useEnc(t, "auto")
	a, b, c3 := newParty(t), newParty(t), newParty(t)
	// my own announce reflected back as "from b"
	m := sealed(t, a, b, announceText(a.hex()))
	m.From, m.To = m.To, m.From
	ca := a.client()
	if shown := shownOf(ca, b.hex(), m); len(shown) != 0 || ca.isV3Peer(b.hex()) {
		t.Fatalf("reflected: shown %q pinned %v", shown, ca.isV3Peer(b.hex()))
	}
	// b sends an announce naming a third key
	f := sealed(t, b, a, announceText(c3.hex()))
	if shown := shownOf(ca, b.hex(), f); len(shown) != 0 || ca.isV3Peer(b.hex()) {
		t.Fatalf("foreign: shown %q pinned %v", shown, ca.isV3Peer(b.hex()))
	}
}

func TestVcapReceiveV3Pins(t *testing.T) {
	useEnc(t, "v3")
	a, b := newParty(t), newParty(t)
	m := sealed(t, a, b, "hey")
	useEnc(t, "auto")
	cb := b.client()
	if got := cb.tryDecryptMessage(m.Content, a.hex()); got != "hey (decrypted)" || !cb.isV3Peer(a.hex()) {
		t.Fatal(got)
	}
}

func TestVcapPinsAndAnnouncedSurviveEncryptedStore(t *testing.T) {
	vaultDir(t)
	if err := startVault(answers("password1", "password1"), io.Discard); err != nil {
		t.Fatal(err)
	}
	st, _ := loadStore(chatsFile)
	c := newParty(t).client()
	c.pinV3("aa")
	c.markAnnounced("bb")
	st.V3Peers, st.Announced = c.v3PeersSnapshot(), c.announcedSnapshot()
	if err := st.save(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(chatsFile)
	if bytes.Contains(raw, []byte("v3_peers")) || bytes.Contains(raw, []byte("announced")) {
		t.Fatal("plaintext on disk")
	}
	st2, err := loadStore(chatsFile)
	if err != nil || !st2.V3Peers["aa"] || !st2.Announced["bb"] {
		t.Fatal(err, st2.V3Peers, st2.Announced)
	}
	c2 := newParty(t).client()
	c2.loadV3Peers(st2.V3Peers)
	c2.loadAnnounced(st2.Announced)
	if !c2.isV3Peer("aa") || !c2.wasAnnounced("bb") {
		t.Fatal("not loaded")
	}
}

// A v3 record binds sender and recipient (deriveMessageKeyV3 info): my own v3 reflected back does not open, so no pin.
func TestVcapReflectedV3DoesNotOpenOrPin(t *testing.T) {
	useEnc(t, "v3")
	a, b := newParty(t), newParty(t)
	m := sealed(t, a, b, "mine v3")
	useEnc(t, "auto")
	m.From, m.To = m.To, m.From
	ca := a.client()
	if got := ca.tryDecryptMessage(m.Content, b.hex()); strings.HasSuffix(got, "(decrypted)") || ca.isV3Peer(b.hex()) {
		t.Fatalf("opened or pinned: %q", got)
	}
}

func TestVcapV1AfterPinDoesNotUnpin(t *testing.T) {
	useEnc(t, "v1")
	a, b := newParty(t), newParty(t)
	old := sealed(t, a, b, "downgrade attempt")
	useEnc(t, "auto")
	cb := b.client()
	cb.pinV3(a.hex())
	if got := cb.tryDecryptMessage(old.Content, a.hex()); got != "downgrade attempt (decrypted)" {
		t.Fatal(got)
	}
	if !cb.isV3Peer(a.hex()) {
		t.Fatal("unpinned")
	}
}

func TestVcapEncFlag(t *testing.T) {
	for _, ok := range []string{"auto", "v1", "v3"} {
		if got, err := parseEnc(ok); err != nil || got != ok {
			t.Fatal(ok, got, err)
		}
	}
	for _, bad := range []string{"", "v2", "V3", "AUTO"} {
		if _, err := parseEnc(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	a, b := newParty(t), newParty(t)
	useEnc(t, "v1") // forced legacy: v1, no marker, even to a pinned peer
	ca := a.client()
	ca.pinV3(b.hex())
	pt, v3 := plainOf(t, func() ChatMessage { m, _ := ca.sealedMessage(b.hex(), "x"); return m }(), b, a)
	if v3 || string(pt) != "x" {
		t.Fatalf("v1: v3=%v %q", v3, pt)
	}
	useEnc(t, "v3") // forced v3 to everyone, no marker
	pt, v3 = plainOf(t, sealed(t, a, b, "y"), b, a)
	if !v3 || string(pt) != "y" {
		t.Fatalf("v3: v3=%v %q", v3, pt)
	}
}

// /history shows no announce (mine or theirs), and decrypting a theirs one pins its sender by the same hex rule.
func TestVcapHistoryHidesAnnounceAndPins(t *testing.T) {
	useEnc(t, "auto")
	a, b, c3 := newParty(t), newParty(t), newParty(t)
	theirs := sealed(t, b, a, announceText(b.hex()))
	mine := sealed(t, a, b, announceText(a.hex()))
	foreign := sealed(t, b, a, announceText(c3.hex()))
	plain := sealed(t, b, a, "real text")
	ca := a.client()
	if got, ok := ca.historyContent(StoredMessage{From: b.hex(), To: a.hex(), Content: foreign.Content}); ok || got != "" || ca.isV3Peer(b.hex()) {
		t.Fatalf("foreign announce: %q %v pinned=%v", got, ok, ca.isV3Peer(b.hex()))
	}
	if _, ok := ca.historyContent(StoredMessage{From: a.hex(), To: b.hex(), Content: mine.Content}); ok || ca.isV3Peer(b.hex()) {
		t.Fatal("my announce shown or pinned")
	}
	if got, ok := ca.historyContent(StoredMessage{From: b.hex(), To: a.hex(), Content: plain.Content}); !ok || got != "real text" {
		t.Fatalf("%q %v", got, ok)
	}
	if _, ok := ca.historyContent(StoredMessage{From: b.hex(), To: a.hex(), Content: theirs.Content}); ok || !ca.isV3Peer(b.hex()) {
		t.Fatal("their announce shown or not pinned")
	}
}
