package main

// Unit tests for the pure parts of the client. Lean twins live in lean/ViperCli/Protocol.lean (theorem names in comments).

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xssnick/tonutils-go/tl"
)

func TestMain(m *testing.M) {
	registerTL()
	useColor = false          // exact screen lines in tests, even when go test streams to a terminal
	forceV1.Store(true)       // the suite sends one wire message per send; vcap tests (vcap_test.go) switch auto on
	log.SetOutput(io.Discard) // the client logs key material hex at every step; keep test output readable
	os.Exit(m.Run())
}

// party is one identity: an Ed25519 pair plus the derived X25519 pair, as NewClientRelay builds it.
type party struct {
	pub         ed25519.PublicKey
	priv        ed25519.PrivateKey
	xPriv, xPub [32]byte
}

func newParty(t *testing.T) party {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	xp, xP := deriveX25519FromEd25519(priv)
	return party{pub, priv, xp, xP}
}

func (p party) hex() string { return publicKeyToHex(p.pub) }

func (p party) client() *ClientRelay {
	return &ClientRelay{privateKey: p.priv, publicKey: p.pub, x25519PrivateKey: p.xPriv, x25519PublicKey: p.xPub, seen: loadSeenSet("")}
}

// encFor builds the wire content the way SendMessage does: ENC|nonce|ciphertext, sealed with ECDH(from, to).
func encFor(t *testing.T, from, to party, text string) string {
	t.Helper()
	toX, err := ed25519PublicKeyToX25519(to.pub)
	if err != nil {
		t.Fatal(err)
	}
	n, ct, err := encryptMessage(from.xPriv, toX, []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return "ENC|" + base64.StdEncoding.EncodeToString(n) + "|" + base64.StdEncoding.EncodeToString(ct)
}

// ---- identity: keys on disk ----

func TestKeysGenerateSaveLoad(t *testing.T) {
	t.Chdir(t.TempDir())
	pub1, priv1, err := loadOrGenerateClientKeys(false) // missing key file -> new identity, saved
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(clientPrivKeyFile)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0600 {
		t.Fatalf("private key file mode %v, want 0600", st.Mode().Perm())
	}
	if pubFile, _ := os.ReadFile(clientKeyFile); string(pubFile) != hex.EncodeToString(pub1) {
		t.Fatal("public key file does not hold the public key hex")
	}
	pub2, priv2, err := loadOrGenerateClientKeys(false) // identity = the saved pair (Lean: identity_stable)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pub1, pub2) || !bytes.Equal(priv1, priv2) {
		t.Fatal("second start did not load the same identity")
	}
	if !bytes.Equal(priv2.Public().(ed25519.PublicKey), pub2) {
		t.Fatal("loaded public key is not derived from the private key")
	}
}

func TestKeysTempModeWritesNothing(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if _, _, err := loadOrGenerateClientKeys(true); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("temp mode wrote %d files", len(ents))
	}
}

// Documents CURRENT behaviour (not a wish): an unreadable key file is silently replaced by a NEW identity.
func TestKeysCorruptFileIsReplaced(t *testing.T) {
	for name, content := range map[string]string{"bad hex": strings.Repeat("zz", 64), "short": "abcd"} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile(clientPrivKeyFile, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			pub, _, err := loadOrGenerateClientKeys(false)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(filepath.Join(".", clientKeyFile))
			if string(got) != hex.EncodeToString(pub) {
				t.Fatal("new identity was not written over the corrupt one")
			}
		})
	}
}

// ---- Ed25519 -> X25519 ----

func TestX25519FromPublicMatchesFromPrivate(t *testing.T) {
	for i := 0; i < 32; i++ {
		p := newParty(t)
		fromPub, err := ed25519PublicKeyToX25519(p.pub)
		if err != nil {
			t.Fatal(err)
		}
		if fromPub != p.xPub { // what a peer derives from my Ed25519 key == what I derive from my seed
			t.Fatalf("key %d: X25519 from public %x != from private %x", i, fromPub, p.xPub)
		}
	}
}

func TestX25519FromBadPublicKey(t *testing.T) {
	for name, k := range map[string][]byte{
		"short":        make([]byte, 31),
		"long":         make([]byte, 33),
		"not on curve": append([]byte{2}, make([]byte, 31)...), // y = 2 has no x on edwards25519
	} {
		if _, err := ed25519PublicKeyToX25519(k); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestHexToPublicKey(t *testing.T) {
	p := newParty(t)
	if k, err := hexToPublicKey("  " + p.hex() + "\n"); err != nil || !bytes.Equal(k, p.pub) {
		t.Fatalf("valid hex: %v", err)
	}
	for _, bad := range []string{"", "zz", "xyz" + p.hex()} {
		if _, err := hexToPublicKey(bad); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

// ---- encrypt / decrypt ----

func TestEncryptDecrypt(t *testing.T) {
	a, b, c := newParty(t), newParty(t), newParty(t)
	msg := []byte("meet at the north gate")
	nonce, ct, err := encryptMessage(a.xPriv, b.xPub, msg)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, msg) {
		t.Fatal("plaintext visible in ciphertext")
	}
	flip := func(x []byte, i int) []byte { y := bytes.Clone(x); y[i] ^= 1; return y }
	cases := []struct {
		name          string
		priv, peerPub [32]byte
		nonce, ct     []byte
		ok            bool
	}{
		{"recipient decrypts", b.xPriv, a.xPub, nonce, ct, true},            // Lean: recipient_decrypts
		{"sender decrypts too", a.xPriv, b.xPub, nonce, ct, true},           // Lean: sender_decrypts
		{"third party fails", c.xPriv, a.xPub, nonce, ct, false},            // Lean: outsider_cannot_decrypt
		{"third party with b pub", c.xPriv, b.xPub, nonce, ct, false},       // Lean: outsider_cannot_decrypt
		{"recipient, wrong sender", b.xPriv, c.xPub, nonce, ct, false},      // Lean: decrypt_names_pair
		{"tampered ciphertext", b.xPriv, a.xPub, nonce, flip(ct, 0), false}, // Lean: tamper_rejected
		{"tampered tag", b.xPriv, a.xPub, nonce, flip(ct, len(ct)-1), false},
		{"tampered nonce", b.xPriv, a.xPub, flip(nonce, 3), ct, false},
		{"truncated", b.xPriv, a.xPub, nonce, ct[:len(ct)-1], false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pt, err := decryptMessage(tc.priv, tc.peerPub, tc.nonce, tc.ct)
			if tc.ok && (err != nil || !bytes.Equal(pt, msg)) {
				t.Fatalf("want %q, got %q, %v", msg, pt, err)
			}
			if !tc.ok && err == nil {
				t.Fatalf("want rejection, got %q", pt)
			}
		})
	}
}

func TestEncryptFreshNonce(t *testing.T) {
	a, b := newParty(t), newParty(t)
	n1, c1, _ := encryptMessage(a.xPriv, b.xPub, []byte("same"))
	n2, c2, _ := encryptMessage(a.xPriv, b.xPub, []byte("same"))
	if bytes.Equal(n1, n2) || bytes.Equal(c1, c2) {
		t.Fatal("same plaintext gave the same nonce/ciphertext")
	}
}

// Lean: size_leaks — encryption hides content, not length.
func TestCiphertextLengthFollowsPlaintext(t *testing.T) {
	a, b := newParty(t), newParty(t)
	for msg, bytesOnWire := range map[string]int{"": 16, "a": 17, "hello": 21, "é": 18, "привет": 28, strings.Repeat("x", 1000): 1016} {
		// SendMessage encrypts []byte(message): UTF-8 bytes, so "é" (1 character) costs 2 bytes.
		_, ct, _ := encryptMessage(a.xPriv, b.xPub, []byte(msg))
		if len(ct) != bytesOnWire {
			t.Fatalf("%q -> ciphertext %d bytes, want %d", msg, len(ct), bytesOnWire)
		}
	}
}

// ---- wire content: ENC|nonce|ciphertext ----

func TestTryDecryptMessage(t *testing.T) {
	a, b, c := newParty(t), newParty(t), newParty(t)
	good := encFor(t, a, b, "hello")
	parts := strings.Split(good, "|")
	ct, _ := base64.StdEncoding.DecodeString(parts[2])
	ct[0] ^= 1
	tampered := parts[0] + "|" + parts[1] + "|" + base64.StdEncoding.EncodeToString(ct)
	cases := []struct {
		name, content, from string
		me                  party
		want                string // exact, or suffix when it starts with "…"
	}{
		{"plain passes through", "hi", a.hex(), b, "hi"},
		{"decrypts", good, a.hex(), b, "hello (decrypted)"},
		{"self note", encFor(t, b, b, "note"), b.hex(), b, "note (decrypted)"},
		{"two parts", "ENC|abc", a.hex(), b, "…(Invalid encrypted message format)"},
		{"four parts", good + "|x", a.hex(), b, "…(Invalid encrypted message format)"},
		{"bad nonce b64", "ENC|!!|" + parts[2], a.hex(), b, "…(Failed to decode nonce)"},
		{"bad ct b64", "ENC|" + parts[1] + "|!!", a.hex(), b, "…(Failed to decode ciphertext)"},
		{"bad sender hex", good, "zz", b, "…(Failed to parse sender's public key)"},
		{"short sender key", good, "abcd", b, "…(Failed to derive sender's X25519 key)"},
		{"claimed sender is wrong", good, c.hex(), b, "…(Decryption failed: cipher: message authentication failed)"},
		{"not the recipient", good, a.hex(), c, "…(Decryption failed: cipher: message authentication failed)"},
		{"tampered", tampered, a.hex(), b, "…(Decryption failed: cipher: message authentication failed)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.me.client().tryDecryptMessage(tc.content, tc.from)
			if suf, ok := strings.CutPrefix(tc.want, "…"); ok {
				if !strings.HasSuffix(got, suf) || !strings.HasPrefix(got, tc.content) {
					t.Fatalf("got %q, want content + %q", got, suf)
				}
			} else if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// ---- message (de)serialization ----

func TestChatMessageTLRoundTrip(t *testing.T) {
	id := bytes.Repeat([]byte{7}, 32)
	in := ChatMessage{From: "aa", To: "bb", Content: "ENC|x|y", Timestamp: 1764000000, MessageID: id}
	data, err := tl.Serialize(in, true)
	if err != nil {
		t.Fatal(err)
	}
	var out ChatMessage
	if _, err := tl.Parse(&out, data, true); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(in) != fmt.Sprint(out) {
		t.Fatalf("round trip: %v != %v", out, in)
	}
	var wrong ChatResponse
	if _, err := tl.Parse(&wrong, data, true); err == nil {
		t.Fatal("chat.message parsed as chat.response")
	}
}

func TestStoredMessageJSON(t *testing.T) {
	var ms []StoredMessage
	if err := json.Unmarshal([]byte(`[{"from":"a","to":"b","content":"c","timestamp":5,"message_id":"00"}]`), &ms); err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0] != (StoredMessage{"a", "b", "c", 5, "00"}) {
		t.Fatalf("got %+v", ms)
	}
	if err := json.Unmarshal([]byte(`{"not":"a list"}`), &ms); err == nil {
		t.Fatal("object accepted as message list")
	}
}

// ---- commands ----

func TestParseCommand(t *testing.T) {
	cases := []struct {
		in   string
		want command
	}{
		{"exit", command{kind: cmdExit}},
		{"/online abc", command{kind: cmdOnline, key: "abc"}},
		{"/online", command{kind: cmdUsage, text: "[warn] Usage: /online <public_key>"}},
		{"/msg abc hello world", command{kind: cmdMsg, key: "abc", text: "hello world"}},
		{"/msg abc  two  spaces", command{kind: cmdMsg, key: "abc", text: " two  spaces"}},
		{"/msg abc", command{kind: cmdUsage, text: "[warn] Usage: /msg <public_key> <text>"}},
		{"/msg", command{kind: cmdUnknown}}, // input is trimmed, so "/msg " never reaches the prefix check
		{"/history abc", command{kind: cmdHistory, key: "abc"}},
		{"/history a b", command{kind: cmdHistory, key: "a b"}},
		{"/history", command{kind: cmdUnknown}},
		{"/MSG abc hi", command{kind: cmdUnknown}},
		{"", command{kind: cmdUnknown}},
		{"hello", command{kind: cmdUnknown}},
	}
	for _, tc := range cases {
		if got := parseCommand(tc.in); got != tc.want {
			t.Errorf("parseCommand(%q) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
}
