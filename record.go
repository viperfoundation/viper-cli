package main

// Message record layer, ported from the iOS/macOS app: viper-private/macos/mobile/tonwhisper.go (encryptMessage …
// decryptMessageV1), viper-private 05c2888 (2026-11-29). Byte-compatible with the app; record_test.go proves it against
// a verbatim copy (internal/appref). Kept as close to the app's text as possible so a diff against it stays readable.
// Differences: MobileSetForwardSecrecy is not ported (the CLI sets the same switch with -enc, see parseEnc).

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sync/atomic"

	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/hkdf"
)

// parseEnc reads -enc: "auto" (default: v1 + capability marker until the peer is known to read v3, then v3), "v1" (force
// legacy, no marker) or "v3" (force v3 to everyone; app builds with ton-whisper e0f6c87+ only). v2 is not a choice.
func parseEnc(s string) (string, error) {
	switch s {
	case "auto", "v1", "v3":
		return s, nil
	}
	return "", fmt.Errorf("-enc %q: want auto, v1 or v3", s)
}

// ---------------------------------------------------------------------------
// Message record layer
//
// v1 (legacy, still read): key = SHA-256(X25519(a_priv, b_pub)). One key per pair
// for all time, shared by both directions, no domain separation, no AAD, and a
// random 96-bit nonce under that never-changing key — which is exactly the
// AES-GCM usage NIST bounds at 2^32 invocations per key.
//
// v2 (this): the same ECDH, but the shared secret is run through HKDF with a
// domain tag and a transcript of BOTH public keys, and split into two keys so
// A->B and B->A never share one. Each message then derives its OWN record key
// from a fresh 24-byte salt, so every AES-GCM key encrypts exactly one message
// and the invocation bound stops being a question at all:
//
//	okm          = HKDF-SHA256(ikm: X25519(priv, peer_pub),
//	                           salt: "viper-msg-v1",
//	                           info: "viper-msg-v1|" ‖ hex(lo) ‖ "|" ‖ hex(hi))[:64]
//	k_lo2hi      = okm[0:32]      // key of the party with the smaller public key
//	k_hi2lo      = okm[32:64]
//	k_record     = HKDF-SHA256(ikm: k_direction, salt: msg_salt, info: "viper-msg-v1|record")
//	ciphertext   = 0x02 ‖ msg_salt ‖ AES-256-GCM(k_record, nonce, plaintext, aad: "viper-msg-v1")
//
// The 0x02 marker rides inside the ciphertext field, so the wire envelope
// ("1|ENC|<nonce_b64>|<ciphertext_b64>") is unchanged and a client that predates
// this simply fails to open the box instead of rendering something unreadable.
// Decryption always accepts both formats; whether we SEND v2 is a switch, because
// a peer on an older build cannot read it (see MobileSetMessageEncryptionV2).
const (
	msgV2Marker  = 0x02
	msgV2SaltLen = 24
	msgV2Domain  = "viper-msg-v1"
	msgV2InfoRec = "viper-msg-v1|record"

	// v3 adds an ephemeral key per message; see the block comment above
	// encryptMessageV3.
	msgV3Marker  = 0x03
	msgV3Domain  = "viper-msg-v2"
	msgV3InfoRec = "viper-msg-v2|record"
	msgV3EphLen  = 32
)

// Send-side switch. Off until the fleet can read the modern format: an older
// peer would drop the message. Reading every format is always on.
var modernEncryption atomic.Bool

// forceV1 (-enc v1): legacy only, no capability marker (testing). Off = auto, see vcap.go.
var forceV1 atomic.Bool

func init() {
	if os.Getenv("VIPER_MSG_V2") == "1" {
		modernEncryption.Store(true)
	}
}

// deriveMessageKeys returns the two directional keys for a pair. `send` is the
// key this device encrypts with, `recv` the one it decrypts the peer with. For a
// note to self both are the same key, since there is only one direction.
func deriveMessageKeys(x25519PrivKey [32]byte, peerX25519PubKey [32]byte) (send, recv [32]byte, err error) {
	shared, err := curve25519.X25519(x25519PrivKey[:], peerX25519PubKey[:])
	if err != nil {
		return send, recv, fmt.Errorf("X25519 key exchange failed: %v", err)
	}

	ownPub, err := curve25519.X25519(x25519PrivKey[:], curve25519.Basepoint)
	if err != nil {
		return send, recv, fmt.Errorf("X25519 public key derivation failed: %v", err)
	}

	// Transcript: both public keys in a fixed order, so the two sides derive the
	// same key schedule without agreeing on who is "first".
	lo, hi := ownPub, peerX25519PubKey[:]
	sameKey := bytes.Equal(ownPub, peerX25519PubKey[:])
	if bytes.Compare(lo, hi) > 0 {
		lo, hi = hi, lo
	}
	info := fmt.Sprintf("%s|%s|%s", msgV2Domain, hex.EncodeToString(lo), hex.EncodeToString(hi))

	okm := make([]byte, 64)
	if _, err := io.ReadFull(hkdf.New(sha256.New, shared, []byte(msgV2Domain), []byte(info)), okm); err != nil {
		return send, recv, fmt.Errorf("HKDF failed: %v", err)
	}

	if sameKey {
		// Saved messages / contact names encrypted to self: one direction only.
		copy(send[:], okm[:32])
		copy(recv[:], okm[:32])
		return send, recv, nil
	}
	if bytes.Equal(ownPub, lo) {
		copy(send[:], okm[:32])
		copy(recv[:], okm[32:])
	} else {
		copy(send[:], okm[32:])
		copy(recv[:], okm[:32])
	}
	return send, recv, nil
}

// recordKey derives the single-use key for one message from its salt.
func recordKey(dirKey [32]byte, salt []byte) ([32]byte, error) {
	var k [32]byte
	if _, err := io.ReadFull(hkdf.New(sha256.New, dirKey[:], salt, []byte(msgV2InfoRec)), k[:]); err != nil {
		return k, fmt.Errorf("record key derivation failed: %v", err)
	}
	return k, nil
}

func sealWithKey(key [32]byte, plaintext, aad []byte) (nonce, ciphertext []byte, err error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, nil, err
	}
	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce = make([]byte, aesgcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	return nonce, aesgcm.Seal(nil, nonce, plaintext, aad), nil
}

func openWithKey(key [32]byte, nonce, ciphertext, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return aesgcm.Open(nil, nonce, ciphertext, aad)
}

// ---------------------------------------------------------------------------
// v3: an ephemeral key per message
//
// v1 and v2 both do a static-static ECDH: the shared secret is a function of the
// two long-term account keys and nothing else, so it is the same secret today as
// it was a year ago. Whoever recorded the traffic and later obtains a recovery
// phrase decrypts everything ever sent between that pair, in both directions.
//
// v3 mixes a fresh ephemeral key into every message:
//
//	DH1 = X25519(IK_sender, IK_recipient)   authenticates the sender
//	DH2 = X25519(EK_sender, IK_recipient)   contributes the ephemeral secret
//	okm = HKDF-SHA256(DH1 ‖ DH2, salt "viper-msg-v2",
//	                  info "viper-msg-v2|" ‖ hex(IK_send) ‖ "|" ‖ hex(IK_recv) ‖ "|" ‖ hex(EK))
//
// DH1 is what keeps the sender authenticated — without it anyone could encrypt
// to the recipient claiming to be someone else, which is the usual trap when
// static-static is replaced by ephemeral-static. DH2 is what the sender's own
// key can no longer reconstruct: the ephemeral private key is wiped as soon as
// the message is sealed. The identities go into `info` in sender-then-recipient
// order, so the schedule is direction-bound without needing two derived keys.
//
// WHAT THIS DOES AND DOES NOT GIVE. Compromising the SENDER's account key no
// longer decrypts what they sent — that half is genuinely forward-secret.
// Compromising the RECIPIENT's key still does, because DH1 and DH2 are both
// computable from it. Closing that half needs the recipient to publish
// short-lived prekeys and delete their private halves on rotation, which means
// relay storage and a key-agreement round the recipient can be offline for
// (X3DH). Until then this is half of forward secrecy, and it is the half that
// works without any server change.
//
// The record key per message from v2 is kept, so one AES-GCM key still encrypts
// exactly one message.
func deriveMessageKeyV3(ownX25519Priv [32]byte, peerX25519Pub [32]byte, ephPub [32]byte,
	senderPub [32]byte, recipientPub [32]byte, ephSecret []byte) ([32]byte, error) {
	var key [32]byte

	dh1, err := curve25519.X25519(ownX25519Priv[:], peerX25519Pub[:])
	if err != nil {
		return key, fmt.Errorf("X25519 (identity) failed: %v", err)
	}
	defer wipe(dh1)

	ikm := make([]byte, 0, len(dh1)+len(ephSecret))
	ikm = append(ikm, dh1...)
	ikm = append(ikm, ephSecret...)
	defer wipe(ikm)

	info := fmt.Sprintf("%s|%s|%s|%s", msgV3Domain,
		hex.EncodeToString(senderPub[:]), hex.EncodeToString(recipientPub[:]),
		hex.EncodeToString(ephPub[:]))

	if _, err := io.ReadFull(hkdf.New(sha256.New, ikm, []byte(msgV3Domain), []byte(info)), key[:]); err != nil {
		return key, fmt.Errorf("HKDF failed: %v", err)
	}
	return key, nil
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func encryptMessageV3(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, plaintext []byte) (nonce, ciphertext []byte, err error) {
	ownPub, err := curve25519.X25519(x25519PrivKey[:], curve25519.Basepoint)
	if err != nil {
		return nil, nil, fmt.Errorf("X25519 public key derivation failed: %v", err)
	}
	var senderPub [32]byte
	copy(senderPub[:], ownPub)

	// Ephemeral key pair for this one message. The private half never leaves
	// this function and is wiped before it returns.
	var ephPriv [32]byte
	if _, err := rand.Read(ephPriv[:]); err != nil {
		return nil, nil, err
	}
	defer wipe(ephPriv[:])
	ephPubBytes, err := curve25519.X25519(ephPriv[:], curve25519.Basepoint)
	if err != nil {
		return nil, nil, fmt.Errorf("ephemeral public key derivation failed: %v", err)
	}
	var ephPub [32]byte
	copy(ephPub[:], ephPubBytes)

	dh2, err := curve25519.X25519(ephPriv[:], peerX25519PubKey[:])
	if err != nil {
		return nil, nil, fmt.Errorf("X25519 (ephemeral) failed: %v", err)
	}
	defer wipe(dh2)

	sessionKey, err := deriveMessageKeyV3(x25519PrivKey, peerX25519PubKey, ephPub, senderPub, peerX25519PubKey, dh2)
	if err != nil {
		return nil, nil, err
	}
	defer wipe(sessionKey[:])

	salt := make([]byte, msgV2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, err
	}
	key, err := recordKeyV3(sessionKey, salt)
	if err != nil {
		return nil, nil, err
	}
	defer wipe(key[:])

	nonce, sealed, err := sealWithKey(key, plaintext, []byte(msgV3Domain))
	if err != nil {
		return nil, nil, err
	}

	ciphertext = make([]byte, 0, 1+msgV3EphLen+len(salt)+len(sealed))
	ciphertext = append(ciphertext, msgV3Marker)
	ciphertext = append(ciphertext, ephPub[:]...)
	ciphertext = append(ciphertext, salt...)
	ciphertext = append(ciphertext, sealed...)
	return nonce, ciphertext, nil
}

func decryptMessageV3(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, nonce, ciphertext []byte) ([]byte, error) {
	ownPub, err := curve25519.X25519(x25519PrivKey[:], curve25519.Basepoint)
	if err != nil {
		return nil, fmt.Errorf("X25519 public key derivation failed: %v", err)
	}
	var recipientPub [32]byte
	copy(recipientPub[:], ownPub)

	var ephPub [32]byte
	copy(ephPub[:], ciphertext[1:1+msgV3EphLen])

	// The recipient reaches the same DH2 from the other side: its own private
	// key against the sender's ephemeral public key.
	dh2, err := curve25519.X25519(x25519PrivKey[:], ephPub[:])
	if err != nil {
		return nil, fmt.Errorf("X25519 (ephemeral) failed: %v", err)
	}
	defer wipe(dh2)

	// info is built sender-then-recipient, and here the peer IS the sender.
	sessionKey, err := deriveMessageKeyV3(x25519PrivKey, peerX25519PubKey, ephPub, peerX25519PubKey, recipientPub, dh2)
	if err != nil {
		return nil, err
	}
	defer wipe(sessionKey[:])

	salt := ciphertext[1+msgV3EphLen : 1+msgV3EphLen+msgV2SaltLen]
	key, err := recordKeyV3(sessionKey, salt)
	if err != nil {
		return nil, err
	}
	defer wipe(key[:])

	return openWithKey(key, nonce, ciphertext[1+msgV3EphLen+msgV2SaltLen:], []byte(msgV3Domain))
}

func recordKeyV3(sessionKey [32]byte, salt []byte) ([32]byte, error) {
	var k [32]byte
	if _, err := io.ReadFull(hkdf.New(sha256.New, sessionKey[:], salt, []byte(msgV3InfoRec)), k[:]); err != nil {
		return k, fmt.Errorf("record key derivation failed: %v", err)
	}
	return k, nil
}

// encryptMessage is the record layer for everything EXCEPT the body of a chat
// message: reactions, contact names, notes to self. Those all have one property
// in common — we have to be able to reopen them ourselves later — so they stay
// on the static schedule, where the pair key is reconstructible from our own
// account key. For a note to self forward secrecy is meaningless anyway: the
// only reader is the writer, and the key has to survive.
func encryptMessage(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, plaintext []byte) (nonce, ciphertext []byte, err error) {
	if modernEncryption.Load() {
		return encryptMessageV2(x25519PrivKey, peerX25519PubKey, plaintext)
	}
	return encryptMessageV1(x25519PrivKey, peerX25519PubKey, plaintext)
}

// encryptMessageForwardSecret is the record layer for the BODY of a chat
// message, and the only place v3 is used. The trade it makes is the whole point
// and also its cost: once the ephemeral private key is wiped, the sender cannot
// reopen the ciphertext either. That is fine here because an outgoing message is
// kept in the device's own store (LocalMessageStore), which is where the app
// reads it from; the relay copy exists only to be delivered, and the relay
// deletes it on delivery.
func encryptMessageForwardSecret(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, plaintext []byte) (nonce, ciphertext []byte, err error) {
	if modernEncryption.Load() {
		return encryptMessageV3(x25519PrivKey, peerX25519PubKey, plaintext)
	}
	return encryptMessageV1(x25519PrivKey, peerX25519PubKey, plaintext)
}

// isForwardSecretEnvelope reports whether a ciphertext is a v3 box, which the
// sender is not able to open.
func isForwardSecretEnvelope(ciphertext []byte) bool {
	return len(ciphertext) > 1+msgV3EphLen+msgV2SaltLen && ciphertext[0] == msgV3Marker
}

func encryptMessageV2(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, plaintext []byte) (nonce, ciphertext []byte, err error) {
	sendKey, _, err := deriveMessageKeys(x25519PrivKey, peerX25519PubKey)
	if err != nil {
		return nil, nil, err
	}

	salt := make([]byte, msgV2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, err
	}
	key, err := recordKey(sendKey, salt)
	if err != nil {
		return nil, nil, err
	}

	nonce, sealed, err := sealWithKey(key, plaintext, []byte(msgV2Domain))
	if err != nil {
		return nil, nil, err
	}

	// marker ‖ salt ‖ sealed, so the wire envelope does not have to change.
	ciphertext = make([]byte, 0, 1+len(salt)+len(sealed))
	ciphertext = append(ciphertext, msgV2Marker)
	ciphertext = append(ciphertext, salt...)
	ciphertext = append(ciphertext, sealed...)
	return nonce, ciphertext, nil
}

func encryptMessageV1(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, plaintext []byte) (nonce, ciphertext []byte, err error) {
	// Perform ECDH to get shared secret
	sharedSecret, err := curve25519.X25519(x25519PrivKey[:], peerX25519PubKey[:])
	if err != nil {
		return nil, nil, fmt.Errorf("X25519 key exchange failed: %v", err)
	}

	// Derive AES key from shared secret
	aesKey := sha256.Sum256(sharedSecret[:])

	// Create AES-GCM cipher
	block, err := aes.NewCipher(aesKey[:])
	if err != nil {
		return nil, nil, err
	}

	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}

	// Generate random nonce
	nonce = make([]byte, aesgcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}

	// Encrypt plaintext
	ciphertext = aesgcm.Seal(nil, nonce, plaintext, nil)

	return nonce, ciphertext, nil
}

// decryptMessage accepts every record format the app has ever sent. A modern box
// is recognised by its marker byte; because a legacy ciphertext could start with
// the same byte by chance (1 in 256), a failed modern open falls through to the
// older formats rather than dropping the message.
func decryptMessage(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, nonce, ciphertext []byte) ([]byte, error) {
	pt, _, err := decryptMessageInfo(x25519PrivKey, peerX25519PubKey, nonce, ciphertext)
	return pt, err
}

// decryptMessageInfo is decryptMessage that also says whether the record opened as v3.
func decryptMessageInfo(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, nonce, ciphertext []byte) (pt []byte, v3 bool, err error) {
	if len(ciphertext) > 1+msgV3EphLen+msgV2SaltLen && ciphertext[0] == msgV3Marker {
		if plaintext, err := decryptMessageV3(x25519PrivKey, peerX25519PubKey, nonce, ciphertext); err == nil {
			return plaintext, true, nil
		}
	}
	pt, err = decryptLegacy(x25519PrivKey, peerX25519PubKey, nonce, ciphertext)
	return pt, false, err
}

func decryptLegacy(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, nonce, ciphertext []byte) ([]byte, error) {
	if len(ciphertext) > 1+msgV2SaltLen && ciphertext[0] == msgV2Marker {
		if plaintext, err := decryptMessageV2(x25519PrivKey, peerX25519PubKey, nonce, ciphertext); err == nil {
			return plaintext, nil
		}
	}
	return decryptMessageV1(x25519PrivKey, peerX25519PubKey, nonce, ciphertext)
}

// decryptMessageV2 tries the receive key first and the send key second.
//
// The second attempt is not redundancy for its own sake: v2 carries content we
// wrote ourselves and have to reopen later — our own reactions, our own contact
// names, our own messages pulled back out of relay history — and those were
// sealed with our SEND key. A reader that only ever tried the receive key would
// turn a user's own reaction into an unreadable blob in their own chat.
//
// What that costs is reflection resistance: a ciphertext can be replayed back at
// its author and still open. On this path that is not worth much to an attacker
// — the relay binds every message to the authenticated sender, and the payload
// is an emoji or a contact name — and the chat body does not rely on it at all,
// since v3's per-message ephemeral key cannot be reflected.
func decryptMessageV2(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, nonce, ciphertext []byte) ([]byte, error) {
	sendKey, recvKey, err := deriveMessageKeys(x25519PrivKey, peerX25519PubKey)
	if err != nil {
		return nil, err
	}
	salt := ciphertext[1 : 1+msgV2SaltLen]
	body := ciphertext[1+msgV2SaltLen:]

	for _, dirKey := range [][32]byte{recvKey, sendKey} {
		key, err := recordKey(dirKey, salt)
		if err != nil {
			return nil, err
		}
		if plaintext, err := openWithKey(key, nonce, body, []byte(msgV2Domain)); err == nil {
			return plaintext, nil
		}
	}
	return nil, fmt.Errorf("v2 record did not open with either direction key")
}

func decryptMessageV1(x25519PrivKey [32]byte, peerX25519PubKey [32]byte, nonce, ciphertext []byte) ([]byte, error) {
	// Perform ECDH to get shared secret
	sharedSecret, err := curve25519.X25519(x25519PrivKey[:], peerX25519PubKey[:])
	if err != nil {
		return nil, fmt.Errorf("X25519 key exchange failed: %v", err)
	}

	// Derive AES key from shared secret
	aesKey := sha256.Sum256(sharedSecret[:])

	// Create AES-GCM cipher
	block, err := aes.NewCipher(aesKey[:])
	if err != nil {
		return nil, err
	}

	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	// Decrypt ciphertext
	plaintext, err := aesgcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, err
	}

	return plaintext, nil
}
