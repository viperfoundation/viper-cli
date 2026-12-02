package main

// HP01 probes (app: macos/mobile/holepunch.go:37-46) and the reflexive query to the relay's responder on port+1
// (relayServer/natstun.go): "what is my public ip:port?". Phase 1 uses only types 3 and 4.

import (
	"crypto/ed25519"
	"fmt"
	"net"
	"strconv"
	"time"
)

const (
	hp01Magic          = "HP01"
	hp01ReflexReq      = byte(3)
	hp01ReflexResp     = byte(4)
	hp01Len            = 13
	hp01ReflexAddrMax  = 47
	p2pCandidatePrefix = "pq="
)

// hp01Probe builds a 13-byte probe: "HP01", type, first 8 bytes of the public key.
func hp01Probe(typ byte, pub ed25519.PublicKey) []byte {
	b := make([]byte, hp01Len)
	copy(b, hp01Magic)
	b[4] = typ
	copy(b[5:], pub[:8])
	return b
}

// hp01ParseReflexResp returns the ip:port of a type-4 reply: magic(4)+type(1)+len(1)+"ip:port". Only a routable
// ip:port is accepted (an unchecked one would point other people's punch traffic anywhere).
func hp01ParseReflexResp(b []byte) (string, bool) {
	if len(b) < 6 || string(b[:4]) != hp01Magic || b[4] != hp01ReflexResp {
		return "", false
	}
	n := int(b[5])
	if n == 0 || n > hp01ReflexAddrMax || len(b) < 6+n {
		return "", false
	}
	s := string(b[6 : 6+n])
	if !isRoutableHostPort(s) {
		return "", false
	}
	return s, true
}

func isRoutableHostPort(s string) bool {
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && !ip.IsUnspecified() && !ip.IsMulticast()
}

// reflexQuery asks the responder at relayAddr (host:port of the relay's ADNL port; the responder is port+1)
// from conn, sending up to attempts times, per apart. Answers count only from the address asked.
func reflexQuery(conn net.PacketConn, relayAddr string, pub ed25519.PublicKey, attempts int, per time.Duration) (string, error) {
	host, ps, err := net.SplitHostPort(relayAddr)
	if err != nil {
		return "", err
	}
	port, err := strconv.Atoi(ps)
	if err != nil {
		return "", err
	}
	dst, err := net.ResolveUDPAddr("udp", net.JoinHostPort(host, strconv.Itoa(port+1)))
	if err != nil {
		return "", err
	}
	req := hp01Probe(hp01ReflexReq, pub)
	buf := make([]byte, 128)
	for i := 0; i < attempts; i++ {
		if _, err := conn.WriteTo(req, dst); err != nil {
			return "", err
		}
		deadline := time.Now().Add(per)
		for {
			conn.SetReadDeadline(deadline)
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				break // timeout: send again
			}
			ua, ok := from.(*net.UDPAddr)
			if !ok || ua.Port != dst.Port || !ua.IP.Equal(dst.IP) {
				continue // not the relay's responder
			}
			if s, ok := hp01ParseReflexResp(buf[:n]); ok {
				return s, nil
			}
		}
	}
	return "", fmt.Errorf("no reflexive answer from %s (relay older than the app, or UDP blocked)", dst)
}
