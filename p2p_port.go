package main

// The punched socket binds the ADNL port + 4, as the app does (p2p_punched_quic.go:772-791): a peer that only knows
// our relay-observed endpoint derives this port (+4, ±2) and can start the link itself.

import (
	"crypto/ed25519"
	"fmt"
	"log"
	"net"
	"sync/atomic"

	"github.com/xssnick/tonutils-go/adnl"
)

const punchedPortOffset = 4

// adnlPort is the local UDP port of the client's last ADNL gateway (0 = unknown).
// shortcut: a gateway rebuilt after a reconnect may get a new port while the punched socket stays bound; the
// derived start then misses until restart, the reverse rendezvous still works. Upgrade: rebind on a port change.
var adnlPort atomic.Int32

// newClientGateway is adnl.NewGateway with a listener that records the socket's local port.
func newClientGateway(key ed25519.PrivateKey) *adnl.Gateway {
	return adnl.NewGatewayWithNetManager(key, adnl.NewSingleNetReader(func(addr string) (net.PacketConn, error) {
		pc, err := adnl.DefaultListener(addr)
		if err == nil {
			if ua, ok := pc.LocalAddr().(*net.UDPAddr); ok {
				adnlPort.Store(int32(ua.Port))
			}
		}
		return pc, err
	}))
}

// listenPunched binds the ADNL port + 4 when it is known and free, else an ephemeral port (as the app).
func listenPunched() (net.PacketConn, error) {
	if p := int(adnlPort.Load()); p > 0 && p+punchedPortOffset <= 65535 {
		pc, err := net.ListenPacket("udp4", fmt.Sprintf("0.0.0.0:%d", p+punchedPortOffset))
		if err == nil {
			return pc, nil
		}
		log.Printf("%s punched port %d busy (%v): ephemeral", tag("p2p"), p+punchedPortOffset, err)
	}
	return net.ListenPacket("udp4", "0.0.0.0:0")
}
