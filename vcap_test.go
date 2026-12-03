package main

// vcap: per-peer upgrade to v3 without a relay change. The marker {vcap:v3} (Unicode tag characters) rides inside
// the encryption at the end of an ordinary v1 text; a peer that shows it is pinned and gets v3 from then on.

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/xssnick/tonutils-go/adnl/rldp"

	"github.com/viperfoundation/viper-cli/internal/appref"
)

// The vector shared with the app: UTF-8 of the tag-character string for "{vcap:v3}".
const vcapVector = "f3a081bbf3a081b6f3a081a3f3a081a1f3a081b0f3a080baf3a081b6f3a080b3f3a081bd"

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

func TestVcapMarkerBytes(t *testing.T) {
	if hex.EncodeToString([]byte(vcapMarker)) != vcapVector {
		t.Fatalf("marker %x", []byte(vcapMarker))
	}
	t.Logf("vcap vector: %s", vcapVector)
	if got := addVcap("hi"); got != "hi"+vcapMarker {
		t.Fatal("append")
	}
	if s, ok := stripVcap("hi" + vcapMarker); s != "hi" || !ok {
		t.Fatal(s, ok)
	}
	if s, ok := stripVcap("a" + vcapMarker + "b"); s != "ab" || !ok { // defensive: anywhere
		t.Fatal(s, ok)
	}
	if s, ok := stripVcap("hi"); s != "hi" || ok {
		t.Fatal(s, ok)
	}
}

func TestVcapUnknownPeerGetsV1PlusMarker(t *testing.T) {
	useEnc(t, "auto")
	a, b := newParty(t), newParty(t)
	m := sealed(t, a, b, "hello")
	pt, v3 := plainOf(t, m, b, a)
	if v3 || string(pt) != "hello"+vcapMarker {
		t.Fatalf("v3=%v %q", v3, pt)
	}
}

func TestVcapReceiveMarkerPinsAndStrips(t *testing.T) {
	useEnc(t, "auto")
	a, b := newParty(t), newParty(t)
	m := sealed(t, a, b, "hello")
	cb := b.client()
	var pinned []string
	cb.onPin = func(k string) { pinned = append(pinned, k) }
	if got := cb.tryDecryptMessage(m.Content, a.hex()); got != "hello (decrypted)" {
		t.Fatalf("%q", got)
	}
	if !cb.isV3Peer(a.hex()) || len(pinned) != 1 || pinned[0] != a.hex() {
		t.Fatal("not pinned", pinned)
	}
	// the stored/forwarded text has no marker
	var stored string
	cb.onMessage = func(from, id, text string) { stored = text }
	cb.deliverChat(a.hex(), []byte{1}, m.Content, "hello"+" (decrypted)")
	if strings.Contains(stored, "\U000E007B") {
		t.Fatal("marker in stored text")
	}
}

func TestVcapNextSendIsV3WithoutMarker(t *testing.T) {
	useEnc(t, "auto")
	a, b := newParty(t), newParty(t)
	ca := a.client()
	first, err := ca.sealedMessage(b.hex(), "one")
	if err != nil {
		t.Fatal(err)
	}
	// b answers with a marker: a is pinned for b
	reply := sealed(t, b, a, "two")
	if got := ca.tryDecryptMessage(reply.Content, b.hex()); got != "two (decrypted)" {
		t.Fatal(got)
	}
	second, err := ca.sealedMessage(b.hex(), "three")
	if err != nil {
		t.Fatal(err)
	}
	if pt, v3 := plainOf(t, first, b, a); v3 || !bytes.HasSuffix(pt, []byte(vcapMarker)) {
		t.Fatal("first")
	}
	pt, v3 := plainOf(t, second, b, a)
	if !v3 || string(pt) != "three" {
		t.Fatalf("second v3=%v %q", v3, pt)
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

func TestVcapNoMarkerOnControlOrSelf(t *testing.T) {
	useEnc(t, "auto")
	a, b := newParty(t), newParty(t)
	for _, text := range []string{"READ_UP_TO:1700000000000", "✏️ Edited", "Reacted 👍 to \"x\"", "📍 Live update"} {
		pt, _ := plainOf(t, sealed(t, a, b, text), b, a)
		if string(pt) != text {
			t.Fatalf("%q got marker", text)
		}
	}
	self := sealed(t, a, a, "note")
	pt, _ := plainOf(t, self, a, a)
	if string(pt) != "note" {
		t.Fatalf("self %q", pt)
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

func TestVcapPinsSurviveEncryptedStore(t *testing.T) {
	vaultDir(t)
	if err := startVault(answers("password1", "password1"), io.Discard); err != nil {
		t.Fatal(err)
	}
	st, _ := loadStore(chatsFile)
	c := newParty(t).client()
	c.pinV3("aa")
	st.V3Peers = c.v3PeersSnapshot()
	if err := st.save(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(chatsFile)
	if bytes.Contains(raw, []byte("v3_peers")) {
		t.Fatal("plaintext pins on disk")
	}
	st2, err := loadStore(chatsFile)
	if err != nil || !st2.V3Peers["aa"] {
		t.Fatal(err, st2.V3Peers)
	}
	c2 := newParty(t).client()
	c2.loadV3Peers(st2.V3Peers)
	if !c2.isV3Peer("aa") {
		t.Fatal("not loaded")
	}
}

// The app's reference code (internal/appref) opens a v1 + marker record: the marker is just text to it.
func TestVcapOldAppOpensV1WithMarker(t *testing.T) {
	useEnc(t, "auto")
	a, b := newParty(t), newParty(t)
	m := sealed(t, a, b, "old build")
	_, n, ct := splitENC(t, m.Content)
	pt, err := appref.Open(b.xPriv, a.xPub, n, ct)
	if err != nil || string(pt) != "old build"+vcapMarker {
		t.Fatal(err, string(pt))
	}
}

func TestVcapReplayedViaHandleQuery(t *testing.T) {
	useEnc(t, "auto")
	a, b := newParty(t), newParty(t)
	m := sealed(t, a, b, "via relay")
	cb := b.client()
	cb.rldp = &fakeRelay{}
	var got string
	cb.onMessage = func(_, _, text string) { got = text }
	captureStdout(t, func() {
		if err := cb.handleQuery(nil, &rldp.Query{Data: m}); err != nil {
			t.Fatal(err)
		}
	})
	if got != "via relay" || !cb.isV3Peer(a.hex()) {
		t.Fatalf("%q", got)
	}
}
