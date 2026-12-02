package appref

// Verbatim copies from origin/feature/prod-ios commit 582acc2 (viper-private), for the P2P compatibility tests:
//   macos/mobile/p2p_rendezvous.go lines 41-80 (p2p.* structs) and 107-116 (tl.Register schema strings, listed in P2PSchemas),
//   macos/mobile/holepunch.go lines 37-46 (HP01 constants), 1255-1277 (isRoutableHostPort), 1396-1415 (join/splitCandidates),
//   macos/mobile/p2p_punched_quic.go:89 (pq= prefix).
// Do not edit; re-copy from the app.

import (
	"net"
	"strconv"
	"strings"
)

// Rendezvous TL structures. Schema strings MUST match the relay exactly.
type P2PConnectRequest struct {
	FromPubKey   string `tl:"string"`
	TargetPubKey string `tl:"string"`
	Candidates   string `tl:"string"`
	QueryID      []byte `tl:"int256"`
}

type P2PConnectOffer struct {
	FromPubKey string `tl:"string"`
	Endpoint   string `tl:"string"`
	Candidates string `tl:"string"`
	QueryID    []byte `tl:"int256"`
}

type P2PConnectOfferAck struct {
	Success bool   `tl:"bool"`
	QueryID []byte `tl:"int256"`
}

type P2PConnectAnswer struct {
	Success    bool   `tl:"bool"`
	PeerPubKey string `tl:"string"`
	Endpoint   string `tl:"string"`
	Message    string `tl:"string"`
	QueryID    []byte `tl:"int256"`
}

type P2PRestartRequest struct {
	RequesterPubKey string `tl:"string"`
	TargetPubKey    string `tl:"string"`
	Reason          string `tl:"string"`
	QueryID         []byte `tl:"int256"`
}

type P2PRestartAck struct {
	Success bool   `tl:"bool"`
	Message string `tl:"string"`
	QueryID []byte `tl:"int256"`
}

// P2PSchemas are the tl.Register schema strings of registerP2PTLStructures, in the app's order (punchEndpoint ones left out).
var P2PSchemas = []string{
	"p2p.connectRequest from_pub_key:string target_pub_key:string candidates:string query_id:int256 = p2p.ConnectRequest",
	"p2p.connectOffer from_pub_key:string endpoint:string candidates:string query_id:int256 = p2p.ConnectOffer",
	"p2p.connectOfferAck success:bool query_id:int256 = p2p.ConnectOfferAck",
	"p2p.connectAnswer success:bool peer_pub_key:string endpoint:string message:string query_id:int256 = p2p.ConnectAnswer",
	"p2p.restartRequest requester_pub_key:string target_pub_key:string reason:string query_id:int256 = p2p.RestartRequest",
	"p2p.restartAck success:bool message:string query_id:int256 = p2p.RestartAck",
}

const (
	probeMagic          = "HP01"
	probeTypeReq        = byte(1) // punch probe request
	probeTypeAck        = byte(2) // punch probe acknowledgement
	probeTypeReflexReq  = byte(3) // client -> relay STUN port: "what's my ip:port?"
	probeTypeReflexResp = byte(4) // relay STUN port -> client: observed "ip:port"
	probeTypeBye        = byte(5) // peer -> peer: "I am going away"
	probeLen            = 13
)

const PunchedQUICCandidatePrefix = "pq="

// isRoutableHostPort reports whether s is an "ip:port" that could be an
// address at all.
//
// Deliberately NOT "is it public". The obvious version of this check required
// a public IP, which would have been correct on the internet and wrong
// everywhere the system is actually tested: the netns NAT lab gives its
// "public" side a 10.x address, and a self-hosted relay on a LAN echoes a
// private one. Both would have started failing NAT detection with no error
// anyone could read. The protection that matters is the source pinning above;
// this is only here to keep unparseable bytes out of the candidate we
// advertise.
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

// joinCandidates serializes candidate addresses for the rendezvous payload.
func joinCandidates(cands []string) string {
	return strings.Join(cands, ",")
}

// splitCandidates parses a comma-separated candidate list.
func splitCandidates(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := parts[:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Exported handles for the tests (not part of the copied blocks).
const (
	ProbeMagic          = probeMagic
	ProbeLen            = probeLen
	ProbeTypeReflexReq  = probeTypeReflexReq
	ProbeTypeReflexResp = probeTypeReflexResp
)

func IsRoutableHostPort(s string) bool  { return isRoutableHostPort(s) }
func JoinCandidates(c []string) string  { return joinCandidates(c) }
func SplitCandidates(s string) []string { return splitCandidates(s) }
