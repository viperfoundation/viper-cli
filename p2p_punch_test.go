package main

import (
	"net"
	"testing"
	"time"
)

// Step 1: a probe from a raw socket is answered by the punched socket, and its source is learned.
func TestProbeConnAcksREQAndLearns(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	raw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pc := newProbeConn(raw, me.pub)
	t.Cleanup(func() { pc.Close() })
	cli, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	if _, err := cli.WriteTo(hp01Probe(hp01TypeReq, peer.pub), raw.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	cli.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := cli.ReadFrom(buf)
	if err != nil || n != hp01Len || string(buf[:4]) != hp01Magic || buf[4] != hp01TypeAck {
		t.Fatalf("no ACK to REQ: n=%d err=%v buf=%x", n, err, buf[:n])
	}
	var id [8]byte
	copy(id[:], peer.pub[:8])
	if got := pc.learnedAddr(id, time.Time{}); got == nil || got.String() != cli.LocalAddr().String() {
		t.Fatalf("learned %v, want %s", got, cli.LocalAddr())
	}
}
