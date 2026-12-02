package main

// The punched QUIC link (app: macos/mobile/p2p_punched_quic.go:1520-1597 TLS and config, :1397-1512 framing).
// Same ALPN, SNI, curve, timers and windows as the app, so the app and this client handshake and frame alike.

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	quicgo "github.com/xssnick/quic-go-ton"
	forktls "github.com/xssnick/quic-go-ton/tls"
	"github.com/xssnick/tonutils-go/tl"
)

const (
	punchedQUICALPN   = "viper-p2p-quic" // ours, not tonutils' "ton": a wrong listener fails at ALPN
	punchedQUICSNI    = "viper.p2p"      // a constant: identity is the raw key, not a name
	punchedQUICMaxObj = 4 << 20          // a query's answer allowance (quic.DefaultMaxObjectSize)
)

// punchedDialWindow is the whole handshake window, not quic-go's 5 s default (app :1585-1590). A var for tests.
var punchedDialWindow = 10 * time.Second

// The boxed-object ids of tonutils' QUIC framing, computed the same way (tl.CRC of the same schema).
var (
	idQuicMessage = tl.CRC("quic.message data:bytes = quic.Request")
	idQuicQuery   = tl.CRC("quic.query data:bytes = quic.Request")
	idQuicAnswer  = tl.CRC("quic.answer data:bytes = quic.Response")
)

// punchedQUICCurves: X25519 alone, no ML-KEM share (app :1600-1615): a 1216 B ClientHello costs a second Initial per try on a radio.
var punchedQUICCurves = []forktls.CurveID{forktls.X25519}

func punchedQUICConfig() *quicgo.Config { return punchedQUICConfigFor(punchedDialWindow) }

// punchedQUICConfigFor takes the handshake window explicitly, so an attempt keeps the one it started with.
func punchedQUICConfigFor(dial time.Duration) *quicgo.Config {
	return &quicgo.Config{
		Versions:                       []quicgo.Version{quicgo.Version1},
		MaxIdleTimeout:                 15 * time.Second,
		KeepAlivePeriod:                5 * time.Second,
		HandshakeIdleTimeout:           dial,
		InitialPacketSize:              1232,
		InitialStreamReceiveWindow:     4 << 20,
		MaxStreamReceiveWindow:         6 << 20,
		InitialConnectionReceiveWindow: 4 << 20,
		MaxConnectionReceiveWindow:     24 << 20,
		MaxIncomingStreams:             1024,
		MaxIncomingUniStreams:          -1,
	}
}

// punchedQUICServerTLS accepts any raw key at the handshake; attachPunchedPeer decides with the allowlist.
func punchedQUICServerTLS(priv ed25519.PrivateKey) *forktls.Config {
	return &forktls.Config{
		MinVersion:             forktls.VersionTLS13,
		NextProtos:             []string{punchedQUICALPN},
		ClientAuth:             forktls.RequireAnyClientCert,
		CurvePreferences:       punchedQUICCurves,
		SessionTicketsDisabled: true,
		RawPublicKeys: &forktls.RawPublicKeyConfig{
			PrivateKey: priv,
			Verify:     func(ed25519.PublicKey) error { return nil },
		},
	}
}

// punchedQUICClientTLS pins the server to the key we dialled for.
func punchedQUICClientTLS(priv ed25519.PrivateKey, expected ed25519.PublicKey) *forktls.Config {
	return &forktls.Config{
		MinVersion:             forktls.VersionTLS13,
		NextProtos:             []string{punchedQUICALPN},
		ServerName:             punchedQUICSNI,
		CurvePreferences:       punchedQUICCurves,
		SessionTicketsDisabled: true,
		RawPublicKeys: &forktls.RawPublicKeyConfig{
			PrivateKey: priv,
			Verify: func(peer ed25519.PublicKey) error {
				if !peer.Equal(expected) {
					return errors.New("punched-QUIC: peer key mismatch")
				}
				return nil
			},
		},
	}
}

// marshalPunchedBoxed renders `<id> data:bytes`: LE32 constructor id, then the TL bytes field padded to 4.
func marshalPunchedBoxed(id uint32, payload []byte) ([]byte, error) {
	wire := make([]byte, 4, len(payload)+12)
	binary.LittleEndian.PutUint32(wire, id)
	return tl.AppendBytes(wire, payload)
}

// writePunchedBoxed writes one boxed object and closes the send side: that is how the reader knows it is complete.
func writePunchedBoxed(w io.Writer, id uint32, payload []byte) error {
	wire, err := marshalPunchedBoxed(id, payload)
	if err != nil {
		return err
	}
	for len(wire) > 0 {
		n, err := w.Write(wire)
		if err != nil {
			return err
		}
		wire = wire[n:]
	}
	if c, ok := w.(interface{ Close() error }); ok {
		return c.Close()
	}
	return nil
}

// readPunchedBoxed reads one boxed object of at most limit bytes; trailing bytes are an error.
func readPunchedBoxed(r io.Reader, limit int64) (uint32, []byte, error) {
	if limit <= 0 {
		limit = punchedQUICMaxObj
	}
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(r, limit+1))
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, nil, fmt.Errorf("punched-QUIC: no answer: %w", err)
	}
	if n > limit {
		return 0, nil, fmt.Errorf("punched-QUIC: object exceeds %d bytes", limit)
	}
	b := buf.Bytes()
	if len(b) < 4 {
		return 0, nil, errors.New("punched-QUIC: peer closed the stream without an answer")
	}
	id := binary.LittleEndian.Uint32(b[:4])
	payload, rest, err := tl.FromBytesNoCopy(b[4:])
	if err != nil {
		return 0, nil, err
	}
	if len(rest) != 0 {
		return 0, nil, fmt.Errorf("punched-QUIC: %d trailing bytes", len(rest))
	}
	return id, payload, nil
}
