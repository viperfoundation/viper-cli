package main

// Where the two lines of work meet: main's wire (1| prefix, app-like ids, retries) over the record layer (v1/v3 boxes,
// seen-set). The wire must be what the app sends and reads, byte for byte.

import (
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viperfoundation/viper-cli/internal/appref"
	"github.com/xssnick/tonutils-go/adnl/rldp"
)

func TestWireMatchesApp(t *testing.T) {
	a, b := newParty(t), newParty(t)
	for _, v3 := range []bool{false, true} {
		mode := map[bool]string{false: "v1", true: "v3"}[v3]
		useEnc(t, mode) // forced formats: no capability marker in the plaintext
		m := sealed(t, a, b, "hello app")
		parts := strings.Split(m.Content, "|")
		if len(parts) != 4 || parts[0] != "1" || parts[1] != "ENC" {
			t.Fatalf("v3=%v wire %q is not 1|ENC|nonce|ct", v3, m.Content)
		}
		n, _ := base64.StdEncoding.DecodeString(parts[2])
		ct, _ := base64.StdEncoding.DecodeString(parts[3])
		if p, err := appref.Open(b.xPriv, a.xPub, n, ct); err != nil || string(p) != "hello app" {
			t.Fatalf("v3=%v the app cannot open the CLI box: %v", v3, err)
		}
		// and the other way: the app's box in the app's wire form is shown by the CLI, live and from history
		an, act, err := appref.Seal(mode, b.xPriv, a.xPub, []byte("hello cli"))
		if err != nil {
			t.Fatal(err)
		}
		wire := "1|ENC|" + base64.StdEncoding.EncodeToString(an) + "|" + base64.StdEncoding.EncodeToString(act)
		if got := a.client().tryDecryptMessage(wire, b.hex()); got != "hello cli (decrypted)" {
			t.Fatalf("v3=%v live: %q", v3, got)
		}
		if got, ok := a.client().historyContent(StoredMessage{From: b.hex(), To: a.hex(), Content: wire}); !ok || got != "hello cli" {
			t.Fatalf("v3=%v history: %q %v", v3, got, ok)
		}
	}
}

// A retry keeps the message id and re-seals (fresh nonce): the receiver shows it once, the sender's id is the wire id.
func TestRetrySameIDShownOnce(t *testing.T) {
	a, b := newParty(t), newParty(t)
	id := newChatMessageID(nil, nil)
	first, retry := sealed(t, a, b, "once"), sealed(t, a, b, "once")
	first.MessageID, retry.MessageID = id, id
	if first.Content == retry.Content {
		t.Fatal("a retry must be re-sealed with a fresh nonce")
	}
	if string(wireMessageID(hex.EncodeToString(id))) != string(id) {
		t.Fatal("store id must be the wire id (delivery_check uses it)")
	}
	cb := b.client()
	f := &fakeRelay{}
	cb.rldp = f
	out := captureStdout(t, func() {
		for _, d := range []ChatMessage{first, retry, first} {
			if err := cb.handleQuery(nil, &rldp.Query{Data: d}); err != nil {
				t.Fatal(err)
			}
		}
	})
	if n := strings.Count(out, "once"); n != 1 || len(f.answers) != 3 {
		t.Fatalf("shown %d times (want 1), answered %d (want 3):\n%s", n, len(f.answers), out)
	}
}

// Chat files written by main (out-… ids, delivered/read states) and by the old tui-next (auto flag) both load.
func TestStoreLoadsBothBranchesFormats(t *testing.T) {
	path := filepath.Join(t.TempDir(), chatsFile)
	data := `{"contacts":[{"key":"aa","name":"Anna","auto":true},{"key":"bb","name":"Bob"}],
"messages":[{"id":"out-1-1","peer":"aa","mine":true,"text":"a","at":1,"state":"delivered"},
{"id":"5651630000000000000000000000000000000000000000000000000000000001","peer":"bb","mine":true,"text":"b","at":2,"state":"read"},
{"id":"in-3-3","peer":"aa","mine":false,"text":"c","at":3}],"unread":{"aa":1}}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := loadStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Messages) != 3 || !s.Contacts[0].Auto || s.Messages[0].State != stateDelivered || s.Messages[1].State != stateRead {
		t.Fatalf("loaded %+v", s)
	}
	if len(wireMessageID("out-1-1")) != 32 {
		t.Fatal("old out- ids must still map to a 32-byte wire id")
	}
}
