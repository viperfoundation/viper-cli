package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"strings"
	"testing"

	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/tl"
)

// chat.reaction is from, to, message_id, emoji in that order (tonwhisper.go:4444, struct at :240).
func TestChatReactionTLRoundTrip(t *testing.T) {
	in := ChatMessageReaction{From: "aa", To: "bb", MessageID: bytes.Repeat([]byte{9}, 32), Emoji: "1|ENC|x|y"}
	data, err := tl.Serialize(in, true)
	if err != nil {
		t.Fatal(err)
	}
	want := crc32.ChecksumIEEE([]byte("chat.reaction from:string to:string message_id:int256 emoji:string = chat.Reaction"))
	if got := binary.LittleEndian.Uint32(data[:4]); got != want {
		t.Fatalf("type id %08x, want %08x (schema field order)", got, want)
	}
	var out ChatMessageReaction
	if _, err := tl.Parse(&out, data, true); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(in) != fmt.Sprint(out) {
		t.Fatalf("round trip: %v != %v", out, in)
	}
}

// SendReaction seals the emoji for the peer; the peer's client opens it with the same keys.
func TestSendReactionRoundTripsEmoji(t *testing.T) {
	a, b := newParty(t), newParty(t)
	id := hex.EncodeToString(bytes.Repeat([]byte{7}, 32))
	f := &fakeRelay{}
	ca := a.client()
	ca.rldp = f
	if err := ca.SendReaction(b.hex(), id, "👍"); err != nil {
		t.Fatal(err)
	}
	q, ok := f.queries[0].query.(ChatMessageReaction)
	if !ok || f.queries[0].max != 2048 {
		t.Fatalf("query %#v max %d, want chat.reaction with max 2048", f.queries[0].query, f.queries[0].max)
	}
	if q.From != a.hex() || q.To != b.hex() || hex.EncodeToString(q.MessageID) != id || !strings.HasPrefix(q.Emoji, "1|ENC|") {
		t.Fatalf("wire fields: %+v", q)
	}
	var got string
	cb := b.client()
	cb.onReaction = func(from, mid, emoji string) { got = from + " " + mid + " " + emoji }
	if err := cb.handleReaction(&fakeRelay{}, nil, &rldp.Query{}, q); err != nil {
		t.Fatal(err)
	}
	if want := a.hex() + " " + id + " 👍"; got != want {
		t.Fatalf("received %q, want %q", got, want)
	}
}

// Saved Messages: the reaction is sealed to my own key and opens with it.
func TestSendReactionSavedMessages(t *testing.T) {
	a := newParty(t)
	id := hex.EncodeToString(bytes.Repeat([]byte{3}, 32))
	f := &fakeRelay{}
	ca := a.client()
	ca.rldp = f
	if err := ca.SendReaction(a.hex(), id, "🔥"); err != nil {
		t.Fatal(err)
	}
	var got string
	ca.onReaction = func(_, _, emoji string) { got = emoji }
	if err := ca.handleReaction(f, nil, &rldp.Query{}, f.queries[0].query.(ChatMessageReaction)); err != nil {
		t.Fatal(err)
	}
	if got != "🔥" {
		t.Fatalf("own reaction opened as %q, want 🔥", got)
	}
}

func TestSendReactionRejectsBadID(t *testing.T) {
	a, b := newParty(t), newParty(t)
	ca := a.client()
	ca.rldp = &fakeRelay{}
	if err := ca.SendReaction(b.hex(), "not-hex", "👍"); err == nil {
		t.Fatal("bad message id sent")
	}
}

// Reactions are one per person per message; an empty emoji removes that person's reaction.
func TestSetReaction(t *testing.T) {
	s := &chatStore{Messages: []storedMsg{{ID: "x", Peer: "p"}}}
	s.setReaction("x", "me", "👍")
	s.setReaction("x", "p", "❤️")
	if s.Messages[0].Reactions["me"] != "👍" || s.Messages[0].Reactions["p"] != "❤️" {
		t.Fatalf("reactions %v", s.Messages[0].Reactions)
	}
	s.setReaction("x", "me", "")
	if _, ok := s.Messages[0].Reactions["me"]; ok {
		t.Fatalf("removed reaction still there: %v", s.Messages[0].Reactions)
	}
	b, _ := json.Marshal(storedMsg{ID: "y"})
	if strings.Contains(string(b), "reactions") {
		t.Fatalf("empty reactions written: %s", b)
	}
}

// The live path hands the relay's message id (hex) to onMessage, so the TUI can store it.
func TestDeliverChatPassesWireID(t *testing.T) {
	c := newParty(t).client()
	id := bytes.Repeat([]byte{4}, 32)
	var gotFrom, gotID, gotText string
	c.onMessage = func(from, mid, text string) { gotFrom, gotID, gotText = from, mid, text }
	swapStdout(t, func() { c.deliverChat("ab", id, "ENC|x|y", "hello (decrypted)") })
	if gotFrom != "ab" || gotID != hex.EncodeToString(id) || gotText != "hello" {
		t.Fatalf("onMessage got %q %q %q", gotFrom, gotID, gotText)
	}
}
