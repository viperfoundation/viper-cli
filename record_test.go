package main

// The compatibility gate for the message record layer (record.go) against the app. internal/appref is a VERBATIM copy
// of the app's functions (viper-private/macos/mobile/tonwhisper.go, commit in its header). No device needed:
//   - golden vectors: fixed keys + a fixed random stream give byte-identical v1/v2/v3 boxes from the CLI and the app,
//     pinned below so a change on either side shows up here;
//   - both directions with real randomness: CLI seals → app opens, app seals → CLI opens, for v1, v2, v3.

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	mrand "math/rand/v2"
	"strings"
	"testing"

	"github.com/viperfoundation/viper-cli/internal/appref"
)

// fixedRand makes crypto/rand deterministic for one test. Both the CLI and the app copy draw nonce, salt and the v3
// ephemeral key through rand.Read, which reads rand.Reader — that is the injection point, no code path differs.
func fixedRand(t *testing.T, seed byte) {
	t.Helper()
	old := rand.Reader
	rand.Reader = mrand.NewChaCha8([32]byte{seed})
	t.Cleanup(func() { rand.Reader = old })
}

func seedParty(b byte) party {
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{b}, 32))
	xp, xP := deriveX25519FromEd25519(priv)
	return party{priv.Public().(ed25519.PublicKey), priv, xp, xP}
}

func cliSeal(mode string, priv, peerPub [32]byte, pt []byte) ([]byte, []byte, error) {
	switch mode {
	case "v1":
		return encryptMessageV1(priv, peerPub, pt)
	case "v2":
		return encryptMessageV2(priv, peerPub, pt)
	}
	return encryptMessageV3(priv, peerPub, pt)
}

var modes = []string{"v1", "v2", "v3"}

// alice (seed 0x01…) → bob (seed 0x02…), "hello viper", random stream ChaCha8 seed {7,0,…}: nonce ‖ ciphertext.
var goldenRecord = map[string]string{
	"v1": "0e42d4cae8864908e0b8c7528876b43a1118d86c2a52864693e03e0f9ef49882aa26b2fca1cb90",
	"v2": "be544c14e69fa48233703b71020e42d4cae8864908e0b8c7520e360aa404427c9053d9a667d3c46f4c34128edaacc68c0d9b867a5f55478ff7dcbe2b6b30738c",
	"v3": "4f8f789f44ebb18eaefca77203be489578ab97bc2fdbc5dc67e03b21a76529927c1abf86800b6fbfd06b2f5e0d33703b7158a07611ce9337376b0e4da88e4a270c7028bc885a3164577f3eb74e23fc891d90729489b0e78b29ed45fb2ece4a3b",
}

func TestRecordGoldenVectors(t *testing.T) {
	alice, bob := seedParty(1), seedParty(2)
	pt := []byte("hello viper")
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			fixedRand(t, 7)
			n, ct, err := cliSeal(mode, alice.xPriv, bob.xPub, pt)
			if err != nil {
				t.Fatal(err)
			}
			fixedRand(t, 7)
			an, act, err := appref.Seal(mode, alice.xPriv, bob.xPub, pt)
			if err != nil {
				t.Fatal(err)
			}
			got := hex.EncodeToString(append(bytes.Clone(n), ct...))
			if app := hex.EncodeToString(append(bytes.Clone(an), act...)); got != app {
				t.Fatalf("CLI and app seal differ on the same keys and random stream:\ncli %s\napp %s", got, app)
			}
			if got != goldenRecord[mode] {
				t.Fatalf("golden vector changed:\ngot  %s\nwant %s", got, goldenRecord[mode])
			}
			if p, err := appref.Open(bob.xPriv, alice.xPub, n, ct); err != nil || !bytes.Equal(p, pt) {
				t.Fatalf("app does not open the golden box: %v", err)
			}
			if p, err := decryptMessage(bob.xPriv, alice.xPub, an, act); err != nil || !bytes.Equal(p, pt) {
				t.Fatalf("CLI does not open the golden box: %v", err)
			}
			if mode != "v1" && ct[0] != map[string]byte{"v2": 0x02, "v3": 0x03}[mode] {
				t.Fatalf("marker byte %#x", ct[0])
			}
		})
	}
}

// Both implementations, both directions, real randomness. sealers/openers are indexed by who runs them.
func TestRecordCompat(t *testing.T) {
	a, b, c := newParty(t), newParty(t), newParty(t)
	pt := []byte("cross-compat: the app and the CLI read each other")
	seal := map[string]func(string, [32]byte, [32]byte, []byte) ([]byte, []byte, error){"cli": cliSeal, "app": appref.Seal}
	open := map[string]func([32]byte, [32]byte, []byte, []byte) ([]byte, error){"cli": decryptMessage, "app": appref.Open}
	for _, mode := range modes {
		for _, dir := range [][2]string{{"cli", "app"}, {"app", "cli"}} {
			t.Run(mode+"/"+dir[0]+" seals, "+dir[1]+" opens", func(t *testing.T) {
				n, ct, err := seal[dir[0]](mode, a.xPriv, b.xPub, pt)
				if err != nil {
					t.Fatal(err)
				}
				if p, err := open[dir[1]](b.xPriv, a.xPub, n, ct); err != nil || !bytes.Equal(p, pt) {
					t.Fatalf("recipient: %v", err)
				}
				// The sender reopens v1/v2 (static schedule); v3's ephemeral key is gone, as in the app.
				_, err = open[dir[1]](a.xPriv, b.xPub, n, ct)
				if (err == nil) != (mode != "v3") {
					t.Fatalf("sender reopen: err=%v", err)
				}
				if _, err := open[dir[1]](c.xPriv, a.xPub, n, ct); err == nil {
					t.Fatal("outsider opened it")
				}
				bad := bytes.Clone(ct)
				bad[len(bad)-1] ^= 1
				if _, err := open[dir[1]](b.xPriv, a.xPub, n, bad); err == nil {
					t.Fatal("tampered box opened")
				}
				// A note to self stays reopenable in every format (v3 too: sender = recipient).
				n, ct, _ = seal[dir[0]](mode, a.xPriv, a.xPub, pt)
				if p, err := open[dir[1]](a.xPriv, a.xPub, n, ct); err != nil || !bytes.Equal(p, pt) {
					t.Fatalf("note to self: %v", err)
				}
				// Reflection: my box to b, opened by me as if b sent it. The app's decryptMessageV2 tries the send key
				// on purpose (own reactions/names), so v2 reflects; v1 has one key per pair; v3 does not reflect.
				n, ct, _ = seal[dir[0]](mode, a.xPriv, b.xPub, pt)
				_, err = open[dir[1]](a.xPriv, b.xPub, n, ct)
				if (err == nil) != (mode != "v3") {
					t.Fatalf("reflection: err=%v", err)
				}
			})
		}
	}
}

// A legacy (v1) box can start with 0x02 or 0x03 by chance (1 in 128); the reader must fall through to v1, like the app.
func TestRecordMarkerCollisionFallsThrough(t *testing.T) {
	a, b := newParty(t), newParty(t)
	pt := []byte(strings.Repeat("x", 64)) // long enough to pass the v3 length check too
	hit := map[byte]bool{}
	for i := 0; i < 20000 && len(hit) < 2; i++ {
		n, ct, _ := encryptMessageV1(a.xPriv, b.xPub, pt)
		if ct[0] != 0x02 && ct[0] != 0x03 {
			continue
		}
		hit[ct[0]] = true
		for name, open := range map[string]func([32]byte, [32]byte, []byte, []byte) ([]byte, error){"cli": decryptMessage, "app": appref.Open} {
			if p, err := open(b.xPriv, a.xPub, n, ct); err != nil || !bytes.Equal(p, pt) {
				t.Fatalf("%s: v1 box starting with %#x did not open: %v", name, ct[0], err)
			}
		}
	}
	if len(hit) < 2 {
		t.Fatalf("no colliding v1 box found: %v", hit)
	}
}

// The chat body under -enc v3, through the real send path. Lean: recipient_decrypts_v3, sender_cannot_reopen_v3,
// note_to_self_v3.
func TestEncryptDecryptV3(t *testing.T) {
	useV3(t, true)
	a, b := newParty(t), newParty(t)
	m := sendCapture(t, a, b, "fresh key per message")
	t.Run("recipient opens", func(t *testing.T) {
		if got := b.client().tryDecryptMessage(m.Content, a.hex()); got != "fresh key per message (decrypted)" {
			t.Fatal(got)
		}
	})
	t.Run("sender cannot reopen", func(t *testing.T) {
		if got := a.client().tryDecryptMessage(m.Content, b.hex()); strings.HasSuffix(got, "(decrypted)") {
			t.Fatal(got)
		}
	})
	t.Run("note to self", func(t *testing.T) {
		self := sendCapture(t, a, a, "remember the code")
		if got := a.client().tryDecryptMessage(self.Content, a.hex()); got != "remember the code (decrypted)" {
			t.Fatal(got)
		}
		if got, _ := a.client().historyContent(StoredMessage{From: a.hex(), To: a.hex(), Content: self.Content}); got != "remember the code" {
			t.Fatalf("/history note to self: %q", got)
		}
	})
	t.Run("own v3 in history is labelled", func(t *testing.T) {
		got, ok := a.client().historyContent(StoredMessage{From: a.hex(), To: b.hex(), Content: m.Content})
		if !ok || got != sentV3Label {
			t.Fatalf("%q", got)
		}
	})
}

func TestEncFlag(t *testing.T) {
	for in, want := range map[string]bool{"v1": false, "v3": true} {
		if got, err := parseEnc(in); err != nil || got != want {
			t.Fatalf("%s: %v %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "v2", "V3", "aes"} {
		if _, err := parseEnc(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}
