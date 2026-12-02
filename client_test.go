package main

// Relay-side behaviour with a fake transport (no network). Real relay: integration_test.go (-tags integration).

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/tl"
)

type fakeQuery struct {
	max   uint64
	query tl.Serializable
}

// fakeRelay records every query and answers it with respond (nil respond = success with zero values).
type fakeRelay struct {
	mu      sync.Mutex
	queries []fakeQuery
	answers []tl.Serializable
	respond func(q tl.Serializable, result tl.Serializable) error
	sent    chan struct{}
}

func (f *fakeRelay) DoQuery(_ context.Context, max uint64, q, result tl.Serializable) error {
	f.mu.Lock()
	f.queries = append(f.queries, fakeQuery{max, q})
	f.mu.Unlock()
	defer func() {
		if f.sent != nil {
			f.sent <- struct{}{}
		}
	}()
	if f.respond != nil {
		return f.respond(q, result)
	}
	if r, ok := result.(*ChatResponse); ok {
		*r = ChatResponse{Success: true, Message: "ok"}
	}
	return nil
}

func (f *fakeRelay) SendAnswer(_ context.Context, _ uint64, _ uint32, _, _ []byte, answer tl.Serializable) error {
	f.answers = append(f.answers, answer)
	return nil
}

func (f *fakeRelay) SetOnQuery(func([]byte, *rldp.Query) error) {}

func (f *fakeRelay) wait(t *testing.T) {
	t.Helper()
	select {
	case <-f.sent:
	case <-time.After(5 * time.Second):
		t.Fatal("no query reached the relay")
	}
}

func TestSendMessageWire(t *testing.T) {
	a, b, c := newParty(t), newParty(t), newParty(t)
	for _, to := range []party{b, a} { // to a peer, and to self (saved messages)
		f := &fakeRelay{sent: make(chan struct{}, 1)}
		ca := a.client()
		ca.rldp = f
		text := "the relay must not read this"
		if err := ca.SendMessage(to.hex(), text); err != nil {
			t.Fatal(err)
		}
		f.wait(t)
		m := f.queries[0].query.(ChatMessage)
		// Lean: relay_sees_metadata — From/To travel in clear; only Content is sealed.
		if m.From != a.hex() || m.To != to.hex() || len(m.MessageID) != 32 {
			t.Fatalf("header %+v", m)
		}
		if !strings.HasPrefix(m.Content, "1|ENC|") || strings.Contains(m.Content, text) {
			t.Fatalf("content not sealed: %q", m.Content)
		}
		if got := to.client().tryDecryptMessage(m.Content, m.From); got != text+" (decrypted)" {
			t.Fatalf("recipient got %q", got)
		}
		if got := c.client().tryDecryptMessage(m.Content, m.From); !strings.Contains(got, "Decryption failed") {
			t.Fatalf("outsider got %q", got)
		}
	}
}

func TestSendMessageBadKeySendsNothing(t *testing.T) {
	a := newParty(t)
	f := &fakeRelay{}
	ca := a.client()
	ca.rldp = f
	for _, k := range []string{"zz", "abcd", "02" + strings.Repeat("00", 31)} { // bad hex, short, not on curve
		if err := ca.SendMessage(k, "x"); err == nil {
			t.Errorf("%q: want error", k)
		}
	}
	if len(f.queries) != 0 {
		t.Fatalf("%d queries sent for invalid keys", len(f.queries))
	}
}

func TestHistoryContent(t *testing.T) {
	me, peer, other, x := newParty(t), newParty(t), newParty(t), newParty(t)
	cm := me.client()
	tampered := encFor(t, peer, me, "abc")
	tampered = tampered[:len(tampered)-4] + "AAA=" // flips tag bytes
	foreign := encFor(t, other, x, "not for me")
	cases := []struct {
		name string
		m    StoredMessage
		want string
		ok   bool
	}{
		{"peer to me", StoredMessage{From: peer.hex(), To: me.hex(), Content: encFor(t, peer, me, "hi")}, "hi", true},
		{"me to peer", StoredMessage{From: me.hex(), To: peer.hex(), Content: encFor(t, me, peer, "yo")}, "yo", true}, // Lean: sender_decrypts
		{"me to me", StoredMessage{From: me.hex(), To: me.hex(), Content: encFor(t, me, me, "note")}, "note", true},
		{"plain", StoredMessage{From: peer.hex(), To: me.hex(), Content: "plain"}, "plain", true},
		{"tampered stays sealed", StoredMessage{From: peer.hex(), To: me.hex(), Content: tampered}, tampered, true}, // Lean: tamper_rejected
		// Lean: history_is_relay_list — the client shows what the relay returned, even a pair it is not part of.
		{"foreign pair shown raw", StoredMessage{From: other.hex(), To: x.hex(), Content: foreign}, foreign, true},
		{"unusable sender key skipped", StoredMessage{From: "abcd", To: me.hex(), Content: "ENC|AA==|AA=="}, "ENC|AA==|AA== (Failed to decrypt - invalid sender key)", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := cm.historyContent(tc.m)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("got (%q, %v), want (%q, %v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestGetMessageHistory(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	list, _ := json.Marshal([]StoredMessage{{From: peer.hex(), To: me.hex(), Content: encFor(t, peer, me, "hi"), Timestamp: 1, MessageID: "00"}})
	relay := func(sizeOK, histOK bool, body string, err error) func(q, r tl.Serializable) error {
		return func(q, r tl.Serializable) error {
			switch res := r.(type) {
			case *MessageHistorySizeResponse:
				*res = MessageHistorySizeResponse{Success: sizeOK, MessageCount: 1, TotalSize: 5000}
				return err
			case *MessageHistoryResponse:
				*res = MessageHistoryResponse{Success: histOK, Messages: body}
			}
			return nil
		}
	}
	cases := []struct {
		name    string
		respond func(q, r tl.Serializable) error
		wantErr string
	}{
		{"ok", relay(true, true, string(list), nil), ""},
		{"empty", relay(true, true, "[]", nil), ""},
		{"size query fails", relay(true, true, "", errors.New("timeout")), "failed to get message history size"},
		{"size refused", relay(false, true, "", nil), "history size request"},
		{"history refused", relay(true, false, "", nil), "message history request"},
		{"bad json", relay(true, true, "{", nil), "failed to parse message history JSON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeRelay{respond: tc.respond}
			cm := me.client()
			cm.rldp = f
			err := cm.GetMessageHistory(peer.hex())
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err %v, want %q", err, tc.wantErr)
			}
			if tc.name == "ok" {
				if len(f.queries) != 2 || f.queries[1].max != 5000+1024 {
					t.Fatalf("queries %+v", f.queries)
				}
				if q := f.queries[1].query.(MessageHistoryRequest); q.From != me.hex() || q.PeerKey != peer.hex() {
					t.Fatalf("history request %+v", q)
				}
			}
		})
	}
}

func TestHandleQuery(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	f := &fakeRelay{}
	cm := me.client()
	cm.rldp = f
	id := make([]byte, 32)
	id[0] = 9
	for _, m := range []ChatMessage{
		{From: peer.hex(), To: me.hex(), Content: encFor(t, peer, me, "hi"), MessageID: id},
		{From: "server", Content: "/server_shutdown", MessageID: id},
	} {
		if err := cm.handleQuery(nil, &rldp.Query{Data: m}); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.answers) != 2 {
		t.Fatalf("%d answers", len(f.answers))
	}
	for _, a := range f.answers {
		if r := a.(ChatResponse); !r.Success || r.MessageID[0] != 9 {
			t.Fatalf("answer %+v", r)
		}
	}
	if err := cm.handleQuery(nil, &rldp.Query{Data: ChatResponse{}}); err == nil {
		t.Fatal("non-message query accepted")
	}
}
