package main

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	quicgo "github.com/xssnick/quic-go-ton"
	tonquic "github.com/xssnick/tonutils-go/adnl/quic"
	"github.com/xssnick/tonutils-go/tl"
)

// Step 2: the framing is byte-identical to tonutils' own quic.query / quic.answer / quic.message objects.
func TestPunchedFramingMatchesTonutils(t *testing.T) {
	for _, pl := range [][]byte{nil, []byte("abc"), bytes.Repeat([]byte{7}, 300)} {
		for _, c := range []struct {
			id   uint32
			want any
		}{
			{idQuicQuery, tonquic.Query{Data: pl}},
			{idQuicAnswer, tonquic.Answer{Data: pl}},
			{idQuicMessage, tonquic.Message{Data: pl}},
		} {
			want, err := tl.Serialize(c.want, true)
			if err != nil {
				t.Fatal(err)
			}
			got, err := marshalPunchedBoxed(c.id, pl)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("len %d id %x: got %x want %x (err %v)", len(pl), c.id, got, want, err)
			}
		}
	}
}

// Step 2: mutual raw-key TLS. The dialer is accepted only under the key it expects; the right key connects.
func TestPunchedQUICPinsPeerKey(t *testing.T) {
	srv, cli, other := newParty(t), newParty(t), newParty(t)
	sraw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	st := &quicgo.Transport{Conn: newProbeConn(sraw, srv.pub)}
	l, err := st.Listen(punchedQUICServerTLS(srv.priv), punchedQUICConfig())
	if err != nil {
		t.Fatal(err)
	}
	craw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ct := &quicgo.Transport{Conn: newProbeConn(craw, cli.pub)}
	t.Cleanup(func() { l.Close(); ct.Close(); st.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if conn, err := ct.Dial(ctx, sraw.LocalAddr(), punchedQUICClientTLS(cli.priv, other.pub), punchedQUICConfig()); err == nil {
		conn.CloseWithError(0, "")
		t.Fatal("dialled a server that is not the expected key")
	}
	conn, err := ct.Dial(ctx, sraw.LocalAddr(), punchedQUICClientTLS(cli.priv, srv.pub), punchedQUICConfig())
	if err != nil {
		t.Fatalf("right key refused: %v", err)
	}
	defer conn.CloseWithError(0, "")
	sconn, err := l.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := sconn.ConnectionState().TLS.PeerRawPublicKey; !bytes.Equal(got, cli.pub) {
		t.Fatalf("server sees key %x, want %x", got, cli.pub)
	}
}
