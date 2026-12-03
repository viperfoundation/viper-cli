package main

// Bluetooth LE wire protocol, byte-for-byte the app's (SPEC-BLE.md). Pure Go, no radio: the transport is ble_engine.go.
// App sources: Viper/BluetoothDiscovery.swift (NearbyProtocol, proof), BluetoothSession.swift (handshake, records, frames).

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

// GATT table (BluetoothDiscovery.swift:113-141). Only the service UUID is advertised.
const (
	bleServiceUUID   = "8E7A1D01-5B1C-4E0B-9C62-56A5A0E3F001"
	bleIdentityUUID  = "8E7A1D00-5B1C-4E0B-9C62-56A5A0E3F002"
	bleChallengeUUID = "8E7A1D00-5B1C-4E0B-9C62-56A5A0E3F003"
	bleProofUUID     = "8E7A1D00-5B1C-4E0B-9C62-56A5A0E3F004"
	bleSessionUUID   = "8E7A1D00-5B1C-4E0B-9C62-56A5A0E3F005"
	bleInboxUUID     = "8E7A1D00-5B1C-4E0B-9C62-56A5A0E3F006"
	bleOutboxUUID    = "8E7A1D00-5B1C-4E0B-9C62-56A5A0E3F007"
	bleFastService   = "8E7A1D02-5B1C-4E0B-9C62-56A5A0E3F001" // side-car, never advertised: fastInbox only
	bleFastInboxUUID = "8E7A1D00-5B1C-4E0B-9C62-56A5A0E3F008"
)

const (
	bleVersion      = 1
	bleProofDomain  = "viper-ble-proof-v1"
	bleSessDomain   = "viper-ble-session-v1"
	bleHelloLen     = 1 + 32 + 32 + 64
	bleReplyLen     = 1 + 32 + 64
	bleMaxFrameBody = 16 * 1024 // BluetoothSession.swift:57
	bleMaxCounter   = 1_000_000 // BLEFrameAssembler.maxCounterGap
)

// bleProofMessage is what a peripheral signs: "viper-ble-proof-v1|<nonce hex>|<its pubkey hex>".
func bleProofMessage(nonce, prover []byte) []byte {
	return []byte(bleProofDomain + "|" + hex.EncodeToString(nonce) + "|" + hex.EncodeToString(prover))
}

// bleVerifyProof checks the proof characteristic (0x01 || 64-byte signature) against the nonce we sent.
func bleVerifyProof(proof, nonce, prover []byte) bool {
	return len(proof) == 65 && proof[0] == bleVersion && len(prover) == 32 &&
		ed25519.Verify(prover, bleProofMessage(nonce, prover), proof[1:])
}

func bleHelloMessage(initiator, ephI, responder []byte) []byte {
	return []byte(bleSessDomain + "|hello|" + hex.EncodeToString(initiator) + "|" + hex.EncodeToString(ephI) + "|" + hex.EncodeToString(responder))
}

func bleReplyMessage(responder, ephR, initiator, ephI []byte) []byte {
	return []byte(bleSessDomain + "|reply|" + hex.EncodeToString(responder) + "|" + hex.EncodeToString(ephR) + "|" +
		hex.EncodeToString(initiator) + "|" + hex.EncodeToString(ephI))
}

// bleHello builds HELLO = 0x01 || id_i || eph_i || sig_i for a responder whose proven key is responder.
func bleHello(priv ed25519.PrivateKey, ephI []byte, responder []byte) []byte {
	id := []byte(priv.Public().(ed25519.PublicKey))
	sig := ed25519.Sign(priv, bleHelloMessage(id, ephI, responder))
	return bytes.Join([][]byte{{bleVersion}, id, ephI, sig}, nil)
}

// bleParseReply verifies REPLY = 0x01 || eph_r || sig_r made by the responder key and returns eph_r.
func bleParseReply(reply []byte, responder, initiator, ephI []byte) ([]byte, error) {
	if len(reply) != bleReplyLen || reply[0] != bleVersion {
		return nil, errors.New("malformed REPLY")
	}
	ephR, sig := reply[1:33], reply[33:]
	if !ed25519.Verify(responder, bleReplyMessage(responder, ephR, initiator, ephI), sig) {
		return nil, errors.New("REPLY signature invalid")
	}
	return ephR, nil
}

// bleParseHello is the responder's side (used by the loopback test and a future peripheral role).
func bleParseHello(hello, responder []byte) (initiator, ephI []byte, err error) {
	if len(hello) != bleHelloLen || hello[0] != bleVersion {
		return nil, nil, errors.New("malformed HELLO")
	}
	initiator, ephI = hello[1:33], hello[33:65]
	if !ed25519.Verify(initiator, bleHelloMessage(initiator, ephI, responder), hello[65:]) {
		return nil, nil, errors.New("HELLO signature invalid")
	}
	return initiator, ephI, nil
}

// bleCrypto is one session's record layer: a ChaCha20-Poly1305 key per direction, the 64-bit counter is the nonce.
type bleCrypto struct {
	send, recv   []byte
	sendCounter  uint64
	lastRecv     uint64
	haveLastRecv bool
}

// newBLECrypto derives k_i2r || k_r2i = HKDF-SHA256(X25519(own, peer), salt=domain, info=id_i||eph_i||id_r||eph_r, 64).
func newBLECrypto(initiatorRole bool, own *ecdh.PrivateKey, peerEph, idI, ephI, idR, ephR []byte) (*bleCrypto, error) {
	peer, err := ecdh.X25519().NewPublicKey(peerEph)
	if err != nil {
		return nil, err
	}
	shared, err := own.ECDH(peer)
	if err != nil {
		return nil, err
	}
	info := bytes.Join([][]byte{idI, ephI, idR, ephR}, nil)
	keys := make([]byte, 64)
	if _, err := io.ReadFull(hkdf.New(sha256.New, shared, []byte(bleSessDomain), info), keys); err != nil {
		return nil, err
	}
	if initiatorRole {
		return &bleCrypto{send: keys[:32], recv: keys[32:]}, nil
	}
	return &bleCrypto{send: keys[32:], recv: keys[:32]}, nil
}

func bleNonce(counter uint64) []byte {
	n := make([]byte, 12)
	binary.BigEndian.PutUint64(n[4:], counter)
	return n
}

// seal returns the wire frame: u16 BE length || u64 BE counter || ciphertext || 16-byte tag (length counts all after itself).
func (c *bleCrypto) seal(plain []byte) ([]byte, error) {
	if len(plain) > bleMaxFrameBody {
		return nil, errors.New("payload too large")
	}
	counter := c.sendCounter
	c.sendCounter++
	aead, err := chacha20poly1305.New(c.send)
	if err != nil {
		return nil, err
	}
	body := binary.BigEndian.AppendUint64(nil, counter)
	body = aead.Seal(body, bleNonce(counter), plain, nil)
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(body))), body...), nil
}

// open decrypts a frame body (everything after the length). A counter at or below the last accepted one is a replay.
func (c *bleCrypto) open(body []byte) ([]byte, error) {
	if len(body) < 8+16 {
		return nil, errors.New("short frame")
	}
	counter := binary.BigEndian.Uint64(body)
	if c.haveLastRecv && counter <= c.lastRecv {
		return nil, errors.New("replayed counter")
	}
	aead, err := chacha20poly1305.New(c.recv)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, bleNonce(counter), body[8:], nil)
	if err != nil {
		return nil, err
	}
	c.lastRecv, c.haveLastRecv = counter, true
	return plain, nil
}

// bleAssembler rebuilds frames from in-order chunks (BLEFrameAssembler, BluetoothSession.swift:183-246). A sender cuts
// every frame into its own chunks, so a frame starts at a chunk start; an impossible length or an implausible counter
// discards the buffer and waits for the next chunk.
type bleAssembler struct {
	buf       []byte
	Discarded int
}

func (a *bleAssembler) feed(chunk []byte, last uint64, haveLast bool) [][]byte {
	a.buf = append(a.buf, chunk...)
	var frames [][]byte
	for len(a.buf) >= 2 {
		n := int(binary.BigEndian.Uint16(a.buf))
		if n < 24 || n > bleMaxFrameBody+64 {
			a.discard()
			break
		}
		if len(a.buf) >= 10 {
			counter := binary.BigEndian.Uint64(a.buf[2:])
			ok := counter <= bleMaxCounter
			if haveLast {
				ok = counter > last && counter-last <= bleMaxCounter
			}
			if !ok {
				a.discard()
				break
			}
		}
		if len(a.buf) < 2+n {
			break
		}
		body := append([]byte(nil), a.buf[2:2+n]...)
		frames = append(frames, body)
		last, haveLast = binary.BigEndian.Uint64(body), true
		a.buf = a.buf[2+n:]
	}
	return frames
}

func (a *bleAssembler) discard() { a.buf = nil; a.Discarded++ }

// bleChunks cuts a frame into packets of at most size bytes (the link's write size; at least 20).
func bleChunks(frame []byte, size int) [][]byte {
	size = max(size, 20)
	var out [][]byte
	for len(frame) > 0 {
		n := min(size, len(frame))
		out = append(out, frame[:n])
		frame = frame[n:]
	}
	return out
}

// bleChat is the chat payload inside a frame: {"t":"msg","id":hex,"ts":unix ms,"text":...} or {"t":"ack","id":hex}.
type bleChat struct {
	T    string `json:"t"`
	ID   string `json:"id"`
	TS   int64  `json:"ts,omitempty"`
	Text string `json:"text,omitempty"`
}

// bleParseChat: ok only for a chat payload; bulk/control payloads (first byte < 0x20, bulk protocol) are ignored by us.
func bleParseChat(p []byte) (bleChat, bool) {
	var c bleChat
	if len(p) == 0 || p[0] != '{' || json.Unmarshal(p, &c) != nil || c.ID == "" || (c.T != "msg" && c.T != "ack") {
		return bleChat{}, false
	}
	return c, true
}
