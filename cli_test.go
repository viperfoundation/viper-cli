package main

// Client paths not covered by main_test.go / client_test.go: register, disconnect, ping, key files on disk,
// what the user sees on screen for incoming messages and /history, DHT config loading. No network.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/adnl"
	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/liteclient"
	"github.com/xssnick/tonutils-go/tl"
)

// captureStdout returns what fn printed with fmt.Print* (the client writes all user-facing output to stdout).
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	bgSends.Wait() // a background SendMessage from earlier still prints through os.Stdout
	old := os.Stdout
	os.Stdout = w
	done := make(chan []byte)
	go func() { b, _ := io.ReadAll(r); done <- b }()
	defer func() { os.Stdout = old }()
	fn()
	bgSends.Wait()
	w.Close()
	return string(<-done)
}

// fakePeer is the part of adnl.Peer the client calls outside RLDP (Ping, Close); any other call panics.
type fakePeer struct {
	adnl.Peer
	pingErr error
	closed  bool
}

func (p *fakePeer) Ping(context.Context) (time.Duration, error)          { return time.Millisecond, p.pingErr }
func (p *fakePeer) Close()                                               { p.closed = true }
func (p *fakePeer) Reinit()                                              {}
func (p *fakePeer) SetDisconnectHandler(func(string, ed25519.PublicKey)) {}

func serverCmd(t *testing.T, f *fakeRelay, i int) ChatMessage {
	t.Helper()
	m, ok := f.queries[i].query.(ChatMessage)
	if !ok || m.To != "server" || len(m.MessageID) != 32 {
		t.Fatalf("query %d is not a server command: %+v", i, f.queries[i].query)
	}
	return m
}

func TestRegisterWithServer(t *testing.T) {
	me := newParty(t)
	answer := func(ok bool, msg string, err error) func(q, r tl.Serializable) error {
		return func(_, r tl.Serializable) error {
			*r.(*ChatResponse) = ChatResponse{Success: ok, Message: msg}
			return err
		}
	}
	for _, tc := range []struct {
		name    string
		respond func(q, r tl.Serializable) error
		wantErr string
	}{
		{"accepted", answer(true, "Registered", nil), ""},
		{"refused", answer(false, "banned", nil), "registration failed: banned"},
		{"one client per IP", answer(false, "IP address 1.2.3.4 already in use", nil), "IP RESTRICTION"},
		{"transport error", answer(false, "", errors.New("timeout")), "failed to register with relay server: timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeRelay{respond: tc.respond}
			c := me.client()
			c.rldp = f
			err := c.registerWithServer()
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err %v, want %q", err, tc.wantErr)
			}
			if m := serverCmd(t, f, 0); m.Content != "/register" || m.From != me.hex() {
				t.Fatalf("query %+v", m)
			}
		})
	}
}

func TestDisconnect(t *testing.T) {
	me := newParty(t)
	// The /disconnect answer is ignored: even a failing relay must not keep the client from closing.
	f := &fakeRelay{respond: func(_, _ tl.Serializable) error { return errors.New("gone") }}
	p := &fakePeer{}
	c := me.client()
	c.rldp, c.peer = f, p
	if err := c.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if m := serverCmd(t, f, 0); m.Content != "/disconnect" || m.From != me.hex() {
		t.Fatalf("query %+v", m)
	}
	if !p.closed {
		t.Fatal("peer not closed")
	}
}

func TestPing(t *testing.T) {
	c := newParty(t).client()
	c.peer = &fakePeer{}
	if err := c.Ping(); err != nil {
		t.Fatal(err)
	}
	c.peer = &fakePeer{pingErr: errors.New("lost")}
	if err := c.Ping(); err == nil {
		t.Fatal("ping error swallowed")
	}
}

func TestSaveKeysAndLoadKey(t *testing.T) {
	t.Chdir(t.TempDir())
	me := newParty(t)
	c := me.client()
	if _, err := c.LoadKey(); err == nil {
		t.Fatal("LoadKey without a key file: want error")
	}
	if err := c.SaveKeys(); err != nil {
		t.Fatal(err)
	}
	for f, mode := range map[string]os.FileMode{clientKeyFile: 0644, clientPrivKeyFile: 0600} {
		st, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != mode {
			t.Errorf("%s mode %v, want %v", f, st.Mode().Perm(), mode)
		}
	}
	got, err := c.LoadKey()
	if err != nil || got != me.hex() {
		t.Fatal("LoadKey does not return the saved public key", err)
	}
	pub, priv, err := loadOrGenerateClientKeys(false) // next launch: same identity from client_private.key
	if err != nil || !pub.Equal(me.pub) || !priv.Equal(me.priv) {
		t.Fatal("reload after SaveKeys gave another identity", err)
	}
}

func TestIncomingMessageOnScreen(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	for _, tc := range []struct {
		name string
		m    ChatMessage
		want string
	}{
		{"from peer", ChatMessage{From: peer.hex(), To: me.hex(), Content: encFor(t, peer, me, "hi")}, "\n[msg] Message from " + peer.hex() + ": hi (decrypted)\n"},
		{"to myself", ChatMessage{From: me.hex(), To: me.hex(), Content: encFor(t, me, me, "note")}, "\n[msg] Message to yourself: note (decrypted)\n"},
		{"plain text", ChatMessage{From: peer.hex(), To: me.hex(), Content: "plain"}, "\n[msg] Message from " + peer.hex() + ": plain\n"},
		{"relay shutdown", ChatMessage{From: "server", Content: "/server_shutdown"}, "\n[warn] Relay server is shutting down..."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := me.client()
			f := &fakeRelay{}
			c.rldp = f
			tc.m.MessageID = make([]byte, 32)
			out := captureStdout(t, func() {
				if err := c.handleQuery(nil, &rldp.Query{Data: tc.m}); err != nil {
					t.Fatal(err)
				}
			})
			if out != tc.want {
				t.Fatalf("printed %q, want %q", out, tc.want)
			}
			if len(f.answers) != 1 || !f.answers[0].(ChatResponse).Success {
				t.Fatalf("not acknowledged: %+v", f.answers)
			}
		})
	}
}

// historyRelay answers the two /history queries with the given stored messages.
func historyRelay(msgs []StoredMessage) *fakeRelay {
	body, _ := json.Marshal(msgs)
	return &fakeRelay{respond: func(_, r tl.Serializable) error {
		switch res := r.(type) {
		case *MessageHistorySizeResponse:
			*res = MessageHistorySizeResponse{Success: true, MessageCount: int32(len(msgs)), TotalSize: int32(len(body))}
		case *MessageHistoryResponse:
			*res = MessageHistoryResponse{Success: true, Messages: string(body)}
		}
		return nil
	}}
}

func TestHistoryOnScreen(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	ts := int64(1767225600)
	stamp := time.Unix(ts, 0).Format("2006-01-02 15:04:05")
	c := me.client()
	c.rldp = historyRelay([]StoredMessage{
		{From: me.hex(), To: peer.hex(), Content: encFor(t, me, peer, "ping"), Timestamp: ts, MessageID: "00"},
		{From: peer.hex(), To: me.hex(), Content: encFor(t, peer, me, "pong"), Timestamp: ts, MessageID: "01"},
	})
	out := captureStdout(t, func() {
		if err := c.GetMessageHistory(peer.hex()); err != nil {
			t.Fatal(err)
		}
	})
	for _, want := range []string{
		"[info] History size: 2 messages",
		"[info] Successfully fetched 2 messages from history",
		"[sent] [" + stamp + "] You: ping\n",
		"[msg] [" + stamp + "] " + peer.hex()[:8] + "...: pong\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("history output lacks %q:\n%s", want, out)
		}
	}
}

// Bug (SECURITY-FINDINGS.md): /history printed From[:8], so a relay-supplied sender shorter than 8 chars crashed the client.
func TestHistoryShortSenderDoesNotPanic(t *testing.T) {
	me := newParty(t)
	c := me.client()
	c.rldp = historyRelay([]StoredMessage{{From: "srv", To: me.hex(), Content: "hello", Timestamp: 1, MessageID: "00"}})
	out := captureStdout(t, func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("GetMessageHistory panicked on a short sender: %v", r)
			}
		}()
		if err := c.GetMessageHistory("srv"); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "] srv: hello\n") {
		t.Fatalf("short sender line missing:\n%s", out)
	}
}

func TestFindServerAddressBadKey(t *testing.T) {
	if _, _, err := findServerAddress("zz"); err == nil || !strings.Contains(err.Error(), "error decoding server key") {
		t.Fatalf("err %v", err) // fails before any gateway or DHT traffic
	}
}

func TestInitializeDHTClientConfigErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	if _, err := initializeDHTClient(nil); err == nil || !strings.Contains(err.Error(), "error reading config.json") {
		t.Fatalf("missing config: %v", err)
	}
	if err := os.WriteFile("config.json", []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := initializeDHTClient(nil); err == nil || !strings.Contains(err.Error(), "error parsing config.json") {
		t.Fatalf("bad config: %v", err)
	}
}

func TestShippedConfigHasDHTNodes(t *testing.T) {
	b, err := os.ReadFile("config.json")
	if err != nil {
		t.Fatal(err)
	}
	var g liteclient.GlobalConfig
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	if len(g.DHT.StaticNodes.Nodes) == 0 {
		t.Fatal("config.json has no DHT static nodes: the relay can never be found")
	}
	for i, n := range g.DHT.StaticNodes.Nodes {
		if len(n.ID.Key) == 0 || len(n.AddrList.Addrs) == 0 {
			t.Errorf("node %d has no key or address", i)
		}
	}
}

// The public key printed at start ("Your public key: %x") is what peers paste into /msg: it must round-trip.
func TestPrintedPublicKeyRoundTrips(t *testing.T) {
	me := newParty(t)
	k, err := hexToPublicKey(me.hex() + "\n")
	if err != nil || !bytes.Equal(k, me.pub) || len(k) != ed25519.PublicKeySize {
		t.Fatalf("got %x, %v", k, err)
	}
}

// Bug: Connect called registerTL every time, and tl.Register panics on a second registration. TestMain registers
// first, so the integration test (and any process with two clients, e.g. the two-agent harness) panicked in Connect.
func TestRegisterTLTwiceDoesNotPanic(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("second registerTL (a second Connect) panicked: %v", r)
		}
	}()
	registerTL()
}

// -addr skips the DHT; without it the DHT is asked; when the DHT fails, the default relay falls back to its known
// address and any other relay to 127.0.0.1:9000, with a hint on screen.
func TestResolveRelayAddr(t *testing.T) {
	other := newParty(t).hex()
	found := func(string) (string, ed25519.PublicKey, error) { return "10.0.0.1:1", nil, nil }
	missing := func(string) (string, ed25519.PublicKey, error) { return "", nil, errors.New("not found") }
	noDHT := func(string) (string, ed25519.PublicKey, error) {
		t.Fatal("DHT asked although -addr was given")
		return "", nil, nil
	}
	for _, tc := range []struct {
		name, addr, key string
		find            func(string) (string, ed25519.PublicKey, error)
		want, screen    string
	}{
		{"-addr wins", "1.2.3.4:5", other, noDHT, "1.2.3.4:5", ""},
		{"DHT", "", other, found, "10.0.0.1:1", ""},
		{"default relay, DHT fails", "", defaultRelayKey, missing, defaultRelayAddr, "[warn] relay not found in DHT; using the default relay address " + defaultRelayAddr + "\n"},
		{"other relay, DHT fails", "", other, missing, "127.0.0.1:9000", "[warn] relay not found in DHT; pass -addr host:port (trying 127.0.0.1:9000)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			out := captureStdout(t, func() { got = resolveRelayAddr(tc.addr, tc.key, tc.find) })
			if got != tc.want || out != tc.screen {
				t.Fatalf("got %q, screen %q; want %q, %q", got, out, tc.want, tc.screen)
			}
		})
	}
}

// Keepalive reconnect: with -addr it reuses that address (no DHT); after a failed DHT lookup it reuses the address
// that worked, not a hard-coded one.
func TestReconnectAddr(t *testing.T) {
	c := newParty(t).client()
	c.serverAddr = "1.2.3.4:5"
	missing := func(string) (string, ed25519.PublicKey, error) { return "", nil, errors.New("not found") }
	if got := c.reconnectAddr(missing); got != "1.2.3.4:5" {
		t.Fatalf("after DHT failure: %q", got)
	}
	c.fixedAddr = true
	if got := c.reconnectAddr(func(string) (string, ed25519.PublicKey, error) { t.Fatal("DHT asked with -addr"); return "", nil, nil }); got != "1.2.3.4:5" {
		t.Fatalf("with -addr: %q", got)
	}
}

// A wrong relay key on the command line must stop the start, before any socket is opened.
func TestNewClientRelayRejectsBadRelayKey(t *testing.T) {
	for _, k := range []string{"zz", "abcd", defaultRelayKey + "00"} {
		if _, err := NewClientRelay(k, true); err == nil || !strings.Contains(err.Error(), "relay public key") {
			t.Errorf("%q: err %v", k, err)
		}
	}
}

// /online <key>: one presence.subscribe with that key; the snapshot line for it is printed.
func TestOnline(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	ts := int64(1767225600)
	snapshot := func(ok bool, statuses string, err error) func(q, r tl.Serializable) error {
		return func(_, r tl.Serializable) error {
			*r.(*PresenceSubscribeResponse) = PresenceSubscribeResponse{Success: ok, Statuses: statuses, Seq: 7}
			return err
		}
	}
	for _, tc := range []struct {
		name    string
		respond func(q, r tl.Serializable) error
		screen  string
		wantErr string
	}{
		{"online", snapshot(true, peer.hex()+"|1|"+fmt.Sprint(ts), nil), "[online] " + peer.hex() + " online now\n", ""},
		{"offline", snapshot(true, peer.hex()+"|0|"+fmt.Sprint(ts), nil), "[offline] " + peer.hex() + " last seen " + time.Unix(ts, 0).Format("2006-01-02 15:04") + "\n", ""},
		{"last seen unknown", snapshot(true, peer.hex()+"|0|0", nil), "[offline] " + peer.hex() + " offline, last seen unknown\n", ""},
		{"hidden", snapshot(true, "", nil), "[info] " + peer.hex() + ": the relay shows no presence (hidden or unknown)\n", ""},
		{"refused", snapshot(false, "rate limited", nil), "", "relay refused presence: rate limited"},
		{"timeout", snapshot(true, "", errors.New("deadline exceeded")), "", "presence query failed: deadline exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeRelay{respond: tc.respond}
			c := me.client()
			c.rldp = f
			var err error
			out := captureStdout(t, func() { err = c.Online(peer.hex()) })
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err %v, want %q", err, tc.wantErr)
			}
			if out != tc.screen {
				t.Fatalf("screen %q, want %q", out, tc.screen)
			}
			q := f.queries[0]
			if r := q.query.(PresenceSubscribe); r.OwnerPubKey != me.hex() || r.PeerPubKeys != peer.hex() || len(r.QueryID) != 32 || q.max != 1<<20 {
				t.Fatalf("query %+v max %d", r, q.max)
			}
		})
	}
	f := &fakeRelay{}
	c := me.client()
	c.rldp = f
	for _, bad := range []string{"zz", "abcd", peer.hex() + "00"} {
		if err := c.Online(bad); err == nil || !strings.Contains(err.Error(), "not a public key") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if len(f.queries) != 0 {
		t.Fatal("a bad key reached the relay")
	}
}

// A pushed presence.update is shown and acknowledged with presence.updateAck.
func TestPresenceUpdatePush(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	f := &fakeRelay{}
	c := me.client()
	c.rldp = f
	qid := make([]byte, 32)
	qid[0] = 5
	out := captureStdout(t, func() {
		if err := c.handleQuery(nil, &rldp.Query{Data: PresenceUpdate{PubKey: peer.hex(), Online: true, Seq: 8, QueryID: qid}}); err != nil {
			t.Fatal(err)
		}
	})
	if out != "\n[online] "+peer.hex()+" online now\n" {
		t.Fatalf("screen %q", out)
	}
	if a, ok := f.answers[0].(PresenceUpdateAck); !ok || !a.Success || a.QueryID[0] != 5 {
		t.Fatalf("answer %+v", f.answers)
	}
}
