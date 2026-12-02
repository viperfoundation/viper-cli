package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/adnl/rldp"
)

func TestSeenSet(t *testing.T) {
	id := func(b byte) []byte { x := make([]byte, 32); x[0] = b; return x }
	t.Run("persists across restart", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), seenFile)
		s := loadSeenSet(path)
		s.add("peer", id(1))
		if !loadSeenSet(path).has("peer", id(1)) {
			t.Fatal("restart forgot the seen id")
		}
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
			t.Fatalf("state file: %v %v", err, st)
		}
	})
	t.Run("keyed by sender and id", func(t *testing.T) {
		s := loadSeenSet("")
		s.add("p1", id(1))
		if s.has("p2", id(1)) || s.has("p1", id(2)) || !s.has("p1", id(1)) {
			t.Fatal("wrong key")
		}
	})
	t.Run("bounded by window", func(t *testing.T) {
		s := loadSeenSet("")
		s.at[seenKey("old", id(1))] = time.Now().Add(-seenWindow - time.Hour).Unix()
		s.add("new", id(2))
		if s.has("old", id(1)) || !s.has("new", id(2)) {
			t.Fatal("window not applied")
		}
	})
	t.Run("bounded by size, oldest out", func(t *testing.T) {
		s := loadSeenSet("")
		now := time.Now().Unix()
		for i := 0; i < seenMax; i++ {
			s.at[seenKey("p", []byte{byte(i), byte(i >> 8)})] = now - int64(seenMax-i)
		}
		s.add("p", id(0xff))
		if len(s.at) != seenMax || s.has("p", []byte{0, 0}) || !s.has("p", id(0xff)) {
			t.Fatalf("size %d", len(s.at))
		}
	})
	t.Run("temp mode writes nothing", func(t *testing.T) {
		t.Chdir(t.TempDir())
		loadSeenSet("").add("p", id(1))
		if ents, _ := os.ReadDir("."); len(ents) != 0 {
			t.Fatalf("wrote %v", ents)
		}
	})
	t.Run("replay after restart", func(t *testing.T) {
		a, b := newParty(t), newParty(t)
		m := sealed(t, a, b, "once")
		path := filepath.Join(t.TempDir(), seenFile)
		var out string
		for i := 0; i < 2; i++ { // two runs of the client, same state file
			cb := b.client()
			cb.seen = loadSeenSet(path)
			cb.rldp = &fakeRelay{}
			out += captureStdout(t, func() { _ = cb.handleQuery(nil, &rldp.Query{Data: m}) })
		}
		if strings.Count(out, "once (decrypted)") != 1 {
			t.Fatalf("%s", out)
		}
	})
}

// /history is the relay's list; the same (sender, id) twice is labelled, not hidden.
func TestHistoryLabelsDuplicates(t *testing.T) {
	me, peer := newParty(t), newParty(t)
	c := me.client()
	enc := encFor(t, peer, me, "pong")
	c.rldp = historyRelay([]StoredMessage{
		{From: peer.hex(), To: me.hex(), Content: enc, Timestamp: 1, MessageID: "01"},
		{From: peer.hex(), To: me.hex(), Content: enc, Timestamp: 2, MessageID: "01"},
	})
	out := captureStdout(t, func() {
		if err := c.GetMessageHistory(peer.hex()); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Count(out, "...: pong\n") != 1 || strings.Count(out, "...: pong "+duplicateLabel+"\n") != 1 {
		t.Fatalf("%s", out)
	}
}
