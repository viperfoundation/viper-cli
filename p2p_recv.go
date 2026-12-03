package main

// Inbound P2P messages over a punched link (app: macos/mobile/p2p_quic.go:773-913, p2p_punched_quic.go:1397-1423).

import (
	"encoding/hex"
	"fmt"
	"strings"

	quicgo "github.com/xssnick/quic-go-ton"
	"github.com/xssnick/tonutils-go/tl"
)

// serveAcceptedStreams serves every stream a peer opens on its link until the link ends.
func (c *ClientRelay) serveAcceptedStreams(peerHex string, conn *quicgo.Conn) {
	for {
		st, err := conn.AcceptStream(conn.Context())
		if err != nil {
			return
		}
		go c.servePunchedStream(peerHex, st)
	}
}

// servePunchedStream reads one boxed query or message and answers a query (fire-and-forget for a message).
func (c *ClientRelay) servePunchedStream(peerHex string, st *quicgo.Stream) {
	id, payload, err := readPunchedBoxed(st, punchedQUICMaxObj)
	if err != nil {
		st.CancelRead(1)
		st.CancelWrite(1)
		return
	}
	switch id {
	case idQuicQuery:
		answer, err := c.handleP2PQUICQuery(peerHex, payload)
		if err != nil {
			st.CancelWrite(1)
			return
		}
		if err := writePunchedBoxed(st, idQuicAnswer, answer); err != nil {
			st.CancelWrite(1)
		}
	case idQuicMessage:
		_, _ = c.handleP2PQUICQuery(peerHex, payload) // its answer is discarded, which is what fire-and-forget means
	default:
		st.CancelRead(1)
		st.CancelWrite(1)
	}
}

// handleP2PQUICQuery parses one boxed object and returns the boxed answer. Reactions and anything else are refused.
func (c *ClientRelay) handleP2PQUICQuery(peerHex string, payload []byte) ([]byte, error) {
	var data any
	rest, err := tl.ParseNoCopy(&data, payload, true)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, fmt.Errorf("unexpected %d trailing query bytes", len(rest))
	}
	switch msg := data.(type) {
	case ChatMessage:
		return tl.Serialize(c.handleP2PChat(peerHex, msg), true)
	case ChatResponse:
		return tl.Serialize(ChatResponse{Success: true, Message: "Reverse ACK received", MessageID: msg.MessageID}, true)
	}
	return nil, fmt.Errorf("unsupported P2P query type %T", data)
}

// handleP2PChat accepts a message only from the link's own key, and only if its ENC envelope decrypts. The id set
// is shared with the relay path, so a copy that comes later by relay is acked and not shown.
func (c *ClientRelay) handleP2PChat(peerHex string, msg ChatMessage) ChatResponse {
	reject := ChatResponse{Success: false, Message: "rejected", MessageID: msg.MessageID}
	if strings.ToLower(msg.From) != peerHex || !c.p2p.allowed(peerHex) {
		fmt.Printf("%s rejected direct message: sender is not the link\n", tag("p2p"))
		return reject
	}
	decrypted := c.tryDecryptMessage(msg.Content, peerHex)
	if !strings.HasSuffix(decrypted, " (decrypted)") {
		fmt.Printf("%s rejected direct message from %s: not an encrypted envelope\n", tag("p2p"), peerHex)
		return reject
	}
	ok := ChatResponse{Success: true, Message: "Message received (p2p quic)", MessageID: msg.MessageID}
	if !c.seen.addIfNew(peerHex, msg.MessageID) { // shown already (by either path): acked, not shown again
		return ok
	}
	c.setLastPeer(peerHex)
	c.p2p.markDirect(hex.EncodeToString(msg.MessageID)) // the TUI paints it as a P2P message
	c.deliverChat(peerHex, msg.MessageID, msg.Content, decrypted)
	return ok
}
