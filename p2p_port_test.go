package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"testing"
)

func TestPunchedPortIsADNLPlus4(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	gw := newClientGateway(priv)
	if err := gw.StartClient(); err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	p := int(adnlPort.Load())
	if p == 0 {
		t.Fatal("ADNL port not recorded")
	}
	pc, err := listenPunched()
	if err != nil {
		t.Fatal(err)
	}
	got := pc.LocalAddr().(*net.UDPAddr).Port
	if got != p+punchedPortOffset {
		t.Fatalf("punched port %d, want ADNL %d + 4", got, p)
	}
	// busy: falls back to an ephemeral port instead of failing
	pc2, err := listenPunched()
	if err != nil {
		t.Fatal(err)
	}
	if pc2.LocalAddr().(*net.UDPAddr).Port == got {
		t.Fatal("second bind reused the busy port")
	}
	pc.Close()
	pc2.Close()
}
