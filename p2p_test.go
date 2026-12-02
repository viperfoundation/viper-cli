package main

import (
	"net"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viperfoundation/viper-cli/internal/appref"
	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/tl"
)

func TestP2PSchemasEqualApp(t *testing.T) {
	if len(p2pTypes) != len(appref.P2PSchemas) {
		t.Fatalf("%d types, app has %d", len(p2pTypes), len(appref.P2PSchemas))
	}
	for i, ty := range p2pTypes {
		if ty.schema != appref.P2PSchemas[i] {
			t.Errorf("schema %d differs:\n cli %s\n app %s", i, ty.schema, appref.P2PSchemas[i])
		}
	}
	// field names, order and tl tags of the structs equal the app's
	apps := []any{appref.P2PConnectRequest{}, appref.P2PConnectOffer{}, appref.P2PConnectOfferAck{}, appref.P2PConnectAnswer{}, appref.P2PRestartRequest{}, appref.P2PRestartAck{}}
	for i, a := range apps {
		x, y := reflect.TypeOf(p2pTypes[i].v), reflect.TypeOf(a)
		if x.Name() != y.Name() || x.NumField() != y.NumField() {
			t.Fatalf("%s vs %s", x.Name(), y.Name())
		}
		for f := 0; f < x.NumField(); f++ {
			if x.Field(f).Name != y.Field(f).Name || x.Field(f).Tag != y.Field(f).Tag || x.Field(f).Type != y.Field(f).Type {
				t.Errorf("%s field %d differs", x.Name(), f)
			}
		}
	}
}

func TestHP01Codec(t *testing.T) {
	me := newParty(t)
	p := hp01Probe(hp01ReflexReq, me.pub)
	if len(p) != appref.ProbeLen || string(p[:4]) != appref.ProbeMagic || p[4] != appref.ProbeTypeReflexReq || string(p[5:]) != string(me.pub[:8]) {
		t.Fatalf("bad probe %x", p)
	}
	if hp01Magic != appref.ProbeMagic || hp01ReflexReq != appref.ProbeTypeReflexReq || hp01ReflexResp != appref.ProbeTypeReflexResp || hp01Len != appref.ProbeLen {
		t.Fatal("constants differ from the app")
	}
	resp := func(typ byte, s string) []byte { return append([]byte{'H', 'P', '0', '1', typ, byte(len(s))}, s...) }
	for _, tc := range []struct {
		b  []byte
		ok bool
	}{
		{resp(4, "1.2.3.4:5000"), true},
		{resp(4, "[2001:db8::1]:40000"), true},
		{resp(3, "1.2.3.4:5000"), false},
		{resp(4, "not-an-address"), false},
		{resp(4, "0.0.0.0:5"), false},
		{resp(4, "1.2.3.4:0"), false},
		{resp(4, "224.0.0.1:5"), false},
		{append(resp(4, "1.2.3.4:5000")[:8], 0), false}, // truncated
		{[]byte("XXXX\x04\x03a:1"), false},
		{[]byte("HP01\x04"), false},
	} {
		got, ok := hp01ParseReflexResp(tc.b)
		if ok != tc.ok || appref.IsRoutableHostPort(string(tc.b[min(6, len(tc.b)):])) && false {
			t.Errorf("%q: got %q %v want ok=%v", tc.b, got, ok, tc.ok)
		}
	}
	for _, s := range []string{"1.2.3.4:5", "x", "[::]:1", "1.2.3.4:70000", "224.0.0.1:1"} {
		if isRoutableHostPort(s) != appref.IsRoutableHostPort(s) {
			t.Errorf("isRoutableHostPort(%q) differs from the app", s)
		}
	}
}

// fakeResponder listens on a loopback UDP port and answers type-3 probes with "ip:port" of the sender
// (or with reply if given). Returns the relay address to pass to reflexQuery (responder port - 1).
func fakeResponder(t *testing.T, reply func(from *net.UDPAddr) []byte) (relayAddr string, hits func() int) {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	n := make(chan int, 100)
	go func() {
		buf := make([]byte, 64)
		for {
			k, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if k != hp01Len || string(buf[:4]) != "HP01" || buf[4] != 3 {
				continue
			}
			n <- 1
			ua := from.(*net.UDPAddr)
			if r := reply(ua); r != nil {
				pc.WriteTo(r, from)
			}
		}
	}()
	port := pc.LocalAddr().(*net.UDPAddr).Port
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port-1)), func() int { return len(n) }
}

func TestReflexQuery(t *testing.T) {
	me := newParty(t)
	client, _ := net.ListenPacket("udp4", "127.0.0.1:0")
	defer client.Close()
	addr, _ := fakeResponder(t, func(from *net.UDPAddr) []byte {
		s := from.String()
		return append([]byte("HP01\x04"+string(rune(len(s)))), s...)
	})
	got, err := reflexQuery(client, addr, me.pub, 2, 300*time.Millisecond)
	if err != nil || got != client.LocalAddr().String() {
		t.Fatalf("got %q %v, want %s", got, err, client.LocalAddr())
	}
}

func TestReflexQueryRejectsOtherSourceAndGarbage(t *testing.T) {
	me := newParty(t)
	client, _ := net.ListenPacket("udp4", "127.0.0.1:0")
	defer client.Close()
	// a spoofer on another port answers first with a valid reply; the real responder sends garbage
	spoof, _ := net.ListenPacket("udp4", "127.0.0.1:0")
	defer spoof.Close()
	addr, _ := fakeResponder(t, func(from *net.UDPAddr) []byte {
		spoof.WriteTo([]byte("HP01\x04\x0b6.6.6.6:6666"), from)
		return []byte("HP01\x04\x03abc")
	})
	if got, err := reflexQuery(client, addr, me.pub, 1, 300*time.Millisecond); err == nil {
		t.Fatalf("accepted %q", got)
	}
}

func TestP2PCandidates(t *testing.T) {
	got := p2pCandidates("1.2.3.4:5000", []string{"192.168.1.7"}, 6000)
	want := []string{"pq=1.2.3.4:5000", "pq=192.168.1.7:6000"} // pq= only: a plain entry would point at the probe socket
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if got := p2pCandidates("", nil, 1); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	s := joinCandidates(want)
	if s != strings.Join(want, ",") || appref.JoinCandidates(want) != s {
		t.Fatal("join differs from the app")
	}
	for _, in := range []string{"", "a,b", " a , ,b,", ",,"} {
		if !reflect.DeepEqual(splitCandidates(in), appref.SplitCandidates(in)) && len(splitCandidates(in))+len(appref.SplitCandidates(in)) != 0 {
			t.Errorf("split %q: %v vs app %v", in, splitCandidates(in), appref.SplitCandidates(in))
		}
	}
}

func TestP2PAllowlist(t *testing.T) {
	a, b := newParty(t).hex(), newParty(t).hex()
	var p p2pState
	if p.allowed(a) {
		t.Fatal("empty allowlist must deny (fail-closed)")
	}
	bad := p.allowCSV(strings.ToUpper(a) + ", nothex ,," + b[:10])
	if !p.allowed(a) || p.allowed(b) || len(bad) != 2 {
		t.Fatalf("allowed(a)=%v allowed(b)=%v bad=%v", p.allowed(a), p.allowed(b), bad)
	}
	if !p.allowed(strings.ToUpper(a)) {
		t.Fatal("case-insensitive")
	}
}

func offerQuery(from, endpoint, cands string) *rldp.Query {
	return &rldp.Query{Data: P2PConnectOffer{FromPubKey: from, Endpoint: endpoint, Candidates: cands, QueryID: make([]byte, 32)}}
}

func TestHandleQueryOffer(t *testing.T) {
	me, peer, stranger := newParty(t), newParty(t), newParty(t)
	for _, tc := range []struct {
		name    string
		from    party
		want    bool
		display string
	}{
		{"allowed", peer, true, "[p2p] offer from " + peer.hex() + " (endpoint 1.2.3.4:5, candidates pq=1.2.3.4:5,10.0.0.2:6)"},
		{"stranger", stranger, false, "[p2p] declined offer from " + stranger.hex()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := me.client()
			f := &fakeRelay{}
			c.rldp = f
			c.p2p.add(peer.hex())
			out := captureStdout(t, func() {
				if err := c.handleQuery(nil, offerQuery(strings.ToUpper(tc.from.hex()), "1.2.3.4:5", "pq=1.2.3.4:5,10.0.0.2:6")); err != nil {
					t.Fatal(err)
				}
			})
			ack, ok := f.answers[0].(P2PConnectOfferAck)
			if !ok || ack.Success != tc.want || len(ack.QueryID) != 32 {
				t.Fatalf("answer %+v", f.answers[0])
			}
			if !strings.Contains(out, tc.display) {
				t.Fatalf("screen %q lacks %q", out, tc.display)
			}
		})
	}
}

func TestHandleQueryRestartDeclined(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	c := me.client()
	f := &fakeRelay{}
	c.rldp = f
	c.p2p.add(peer.hex()) // even an allowed peer cannot restart us
	for _, tc := range []struct{ target, want string }{
		{me.hex(), "restart declined: not evidence of a dead transport"},
		{peer.hex(), "restart target mismatch"},
	} {
		if err := c.handleQuery(nil, &rldp.Query{Data: P2PRestartRequest{RequesterPubKey: peer.hex(), TargetPubKey: tc.target, Reason: "x", QueryID: make([]byte, 32)}}); err != nil {
			t.Fatal(err)
		}
		ack := f.answers[len(f.answers)-1].(P2PRestartAck)
		if ack.Success || ack.Message != tc.want {
			t.Fatalf("got %+v", ack)
		}
	}
}

func TestP2PCommandSignalling(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	refl, _ := fakeResponder(t, func(from *net.UDPAddr) []byte {
		s := "203.0.113.9:4444"
		return append([]byte("HP01\x04"+string(rune(len(s)))), s...)
	})
	for _, tc := range []struct {
		name string
		ans  P2PConnectAnswer
		want string
	}{
		{"ok", P2PConnectAnswer{Success: true, Endpoint: "198.51.100.2:777", Message: "ok"}, "[p2p] " + peer.hex() + " endpoint 198.51.100.2:777"},
		{"refused", P2PConnectAnswer{Message: "rendezvous unavailable"}, "[p2p] " + peer.hex() + " refused: rendezvous unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := me.client()
			c.serverAddr = refl
			f := &fakeRelay{respond: func(q, r tl.Serializable) error {
				*r.(*P2PConnectAnswer) = tc.ans
				return nil
			}}
			c.rldp = f
			out := captureStdout(t, func() { runP2P(&session{c: c}, "/p2p "+peer.hex()) })
			t.Cleanup(func() { c.p2p.conn.Close() })
			req := f.queries[0].query.(P2PConnectRequest)
			cands := splitCandidates(req.Candidates)
			if req.FromPubKey != me.hex() || req.TargetPubKey != peer.hex() || len(req.QueryID) != 32 || len(cands) < 2 || cands[0] != "pq=203.0.113.9:4444" || cands[len(cands)-1] == "" {
				t.Fatalf("request %+v", req)
			}
			if !strings.Contains(out, tc.want) || !c.p2p.allowed(peer.hex()) {
				t.Fatalf("screen %q, allowed=%v", out, c.p2p.allowed(peer.hex()))
			}
			if tc.ans.Success && !strings.Contains(out, "not implemented yet") {
				t.Fatalf("no phase-1 notice: %q", out)
			}
		})
	}
	// bad input sends nothing
	c := me.client()
	f := &fakeRelay{}
	c.rldp = f
	out := captureStdout(t, func() {
		runP2P(&session{c: c}, "/p2p nothex")
		runP2P(&session{c: c}, "/p2p "+me.hex())
		runP2P(&session{c: c}, "/p2p")
	})
	if len(f.queries) != 0 || strings.Count(out, "[warn]") != 3 {
		t.Fatalf("queries %d, screen %q", len(f.queries), out)
	}
}
