package main

// Sending over a punched link (app: macos/mobile/p2p_direct_send.go:51-239). Only the outcome matters here: a
// Success answer is delivered; anything else falls back to the relay under the same stored id.

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"time"

	"github.com/xssnick/tonutils-go/tl"
)

// p2pAnswerLimit is how long a direct send waits for its answer (app directAnswerLimit, 8-20 s).
// shortcut: no silence cutoff and no retry on a new stream; upgrade when a radio stall shows up in the field.
var p2pAnswerLimit = 8 * time.Second

// p2pMaxAnswer bounds a direct answer (app p2p_direct_send.go:177 maxAnswer 4096); a larger one is not a delivery.
const p2pMaxAnswer = 4096

// trySendDirect sends text as the stored message storeID over a live link. True = the peer answered Success.
// False = the caller sends it by relay under the same id.
func (c *ClientRelay) trySendDirect(peer, text, storeID string) bool {
	pp := c.punchedPeer(peer)
	if pp == nil {
		log.Printf("%s send %s: no live link, relay", tag("p2p"), storeID)
		return false
	}
	peerPub, err := hexToPublicKey(peer)
	if err != nil {
		return false
	}
	peerX, err := ed25519PublicKeyToX25519(peerPub)
	if err != nil {
		return false
	}
	// v1 envelope, as the app sends over a link (p2p_direct_send.go); the relay copy may be v3
	nonce, ct, err := encryptMessageV1(c.x25519PrivateKey, peerX, []byte(text))
	if err != nil {
		return false
	}
	msg := ChatMessage{
		From:      publicKeyToHex(c.publicKey),
		To:        peer,
		Content:   fmt.Sprintf("1|ENC|%s|%s", base64.StdEncoding.EncodeToString(nonce), base64.StdEncoding.EncodeToString(ct)),
		Timestamp: time.Now().Unix(),
		MessageID: wireMessageID(storeID), // the stored id: the relay fallback uses it too
	}
	payload, err := tl.Serialize(msg, true)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), p2pAnswerLimit)
	defer cancel()
	st, err := pp.conn.OpenStreamSync(ctx)
	if err != nil {
		log.Printf("%s send %s: open stream: %v, relay", tag("p2p"), storeID, err)
		return false // not sent
	}
	_ = st.SetDeadline(time.Now().Add(p2pAnswerLimit))
	if err := writePunchedBoxed(st, idQuicQuery, payload); err != nil {
		st.CancelWrite(1)
		log.Printf("%s send %s: write: %v, relay", tag("p2p"), storeID, err)
		return false // not sent
	}
	id, body, err := readPunchedBoxed(st, p2pMaxAnswer)
	if err != nil || id != idQuicAnswer {
		log.Printf("%s send %s: no answer (err %v), relay same id", tag("p2p"), storeID, err)
		return false // sent, no answer: the relay gets it under the same id
	}
	var data any
	if _, err := tl.ParseNoCopy(&data, body, true); err != nil {
		return false
	}
	resp, ok := data.(ChatResponse)
	log.Printf("%s send %s: direct answer success=%v", tag("p2p"), storeID, ok && resp.Success)
	return ok && resp.Success
}
