package main

// Username lookup: parsing a peer reference and resolving @name over the relay's search (the app's SearchUsers call).
// The integration part uses an in-process relay (no network): the real relay needs DHT bootstrap to start.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xssnick/tonutils-go/tl"
)

// Registering a username is test-only here (the client never sets one): the app's SetUsername call, tonwhisper.go:399-407.
type SetUsernameRequest struct {
	OwnerPubKey string `tl:"string"`
	Username    string `tl:"string"`
	MessageID   []byte `tl:"int256"`
}

type SetUsernameResponse struct {
	Success   bool   `tl:"bool"`
	Message   string `tl:"string"`
	MessageID []byte `tl:"int256"`
}

func init() {
	tl.Register(SetUsernameRequest{}, "chat.set_username_request owner_pub_key:string username:string message_id:int256 = chat.SetUsernameRequest")
	tl.Register(SetUsernameResponse{}, "chat.set_username_response success:bool message:string message_id:int256 = chat.SetUsernameResponse")
}

func TestParsePeerRef(t *testing.T) {
	key := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		in, wantKey, wantName string
		wantErr               bool
	}{
		{in: key, wantKey: key},
		{in: strings.ToUpper(key), wantKey: key},
		{in: "@Alice_01", wantName: "alice_01"},
		{in: "alice_01", wantName: "alice_01"},
		{in: "@alice.ton", wantName: "alice.ton"},
		{in: "  @bob-2  ", wantName: "bob-2"},
		{in: "@", wantErr: true},
		{in: "", wantErr: true},
		{in: "ali ce", wantErr: true},
		{in: "@ali/ce", wantErr: true},
		{in: "@ярослав", wantErr: true},
		{in: strings.Repeat("ab", 8), wantName: strings.Repeat("ab", 8)}, // 16 hex: a name, not a key
		{in: strings.Repeat("ab", 31), wantErr: true},                    // 62 hex: not a key, too long for a name
	} {
		k, n, err := parsePeerRef(tc.in)
		if (err != nil) != tc.wantErr || k != tc.wantKey || n != tc.wantName {
			t.Errorf("parsePeerRef(%q) = %q, %q, %v; want %q, %q, err=%v", tc.in, k, n, err, tc.wantKey, tc.wantName, tc.wantErr)
		}
	}
}

// directoryRelay answers the relay's username calls in memory: SetUsernameRequest stores the name,
// SearchUsersRequest returns exact and prefix matches like relayServer's userindex.search does.
// Every request must serialize, which checks the TL registration the wire needs.
func directoryRelay(t *testing.T, names map[string]string) *fakeRelay {
	return &fakeRelay{respond: func(q, r tl.Serializable) error {
		if _, err := tl.Serialize(q, true); err != nil {
			t.Fatalf("%T does not serialize: %v", q, err)
		}
		switch req := q.(type) {
		case SetUsernameRequest:
			names[strings.ToLower(req.Username)] = req.OwnerPubKey
			*r.(*SetUsernameResponse) = SetUsernameResponse{Success: true}
		case SearchUsersRequest:
			var users []User
			for n, k := range names {
				if strings.HasPrefix(n, strings.ToLower(req.Query)) {
					users = append(users, User{PubKey: k, Username: n})
				}
			}
			js, _ := json.Marshal(users)
			*r.(*SearchUsersResponse) = SearchUsersResponse{Success: true, Users: string(js)}
		default:
			t.Fatalf("unexpected query %T", q)
		}
		return nil
	}}
}

func TestLookupUsernameAgainstRelay(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	alice, _, _ := ed25519.GenerateKey(rand.Reader)
	names := map[string]string{}
	f := directoryRelay(t, names)
	c := &ClientRelay{publicKey: pub, rldp: f}
	ctx := context.Background()

	// Register alice_01 on the relay, as the app does.
	var reg SetUsernameResponse
	if err := f.DoQuery(ctx, 1024, SetUsernameRequest{OwnerPubKey: publicKeyToHex(alice), Username: "Alice_01", MessageID: make([]byte, 32)}, &reg); err != nil || !reg.Success {
		t.Fatalf("register: %v %+v", err, reg)
	}

	for _, ref := range []string{"@alice_01", "Alice_01", "@ALICE_01"} {
		got, err := c.LookupUsername(ref)
		if err != nil || got != publicKeyToHex(alice) {
			t.Fatalf("LookupUsername(%q) = %q, %v; want the registered key", ref, got, err)
		}
	}
	// Plain mode's /msg takes the same reference: a key stays a key, a name is looked up.
	if got, err := c.resolvePeer("@Alice_01"); err != nil || got != publicKeyToHex(alice) {
		t.Fatalf("resolvePeer(@Alice_01) = %q, %v", got, err)
	}
	// A prefix hit is not the name: the exact match is required.
	if got, err := c.LookupUsername("@alice"); err == nil {
		t.Fatalf("LookupUsername(@alice) = %q; a prefix of a name must be not found", got)
	}
	if _, err := c.LookupUsername("@nobody_here"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown name: err = %v, want not found", err)
	}
}
