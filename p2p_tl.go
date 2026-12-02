package main

// P2P signalling wire types. Schema strings are copies of the app's (origin/feature/prod-ios 582acc2,
// macos/mobile/p2p_rendezvous.go:107-116); internal/appref holds the verbatim original and p2p_test.go compares.

import "github.com/xssnick/tonutils-go/tl"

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

// p2pTypes: same order as appref.P2PSchemas.
var p2pTypes = []struct {
	v      any
	schema string
}{
	{P2PConnectRequest{}, "p2p.connectRequest from_pub_key:string target_pub_key:string candidates:string query_id:int256 = p2p.ConnectRequest"},
	{P2PConnectOffer{}, "p2p.connectOffer from_pub_key:string endpoint:string candidates:string query_id:int256 = p2p.ConnectOffer"},
	{P2PConnectOfferAck{}, "p2p.connectOfferAck success:bool query_id:int256 = p2p.ConnectOfferAck"},
	{P2PConnectAnswer{}, "p2p.connectAnswer success:bool peer_pub_key:string endpoint:string message:string query_id:int256 = p2p.ConnectAnswer"},
	{P2PRestartRequest{}, "p2p.restartRequest requester_pub_key:string target_pub_key:string reason:string query_id:int256 = p2p.RestartRequest"},
	{P2PRestartAck{}, "p2p.restartAck success:bool message:string query_id:int256 = p2p.RestartAck"},
}

func registerP2PTL() {
	for _, t := range p2pTypes {
		tl.Register(t.v, t.schema)
	}
}
