package main

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

func bleClientWithPhone(t *testing.T) (*ClientRelay, *fakePhone, string, func()) {
	t.Helper()
	ph := newFakePhone(40)
	c := newParty(t).client()
	e, key, stop := startBLETest(t, ph)
	e.priv = c.privateKey
	e.pub = []byte(c.publicKey)
	e.onMessage = c.handleBLEChat
	c.ble = e
	e.Request(key)
	waitFor(t, "link", func() bool { return e.Linked(key) })
	return c, ph, key, stop
}

func TestBLEIncomingGoesThroughTheSharedPath(t *testing.T) {
	c, ph, key, stop := bleClientWithPhone(t)
	defer stop()
	got := make(chan string, 4)
	c.onMessage = func(from, id, text string) { got <- from + "|" + id + "|" + text }
	id := strings.Repeat("ab", 32)
	ph.Say(id, "hi over bluetooth")
	select {
	case m := <-got:
		if m != key+"|"+id+"|hi over bluetooth" {
			t.Fatalf("got %q", m)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no message")
	}
	if !bleCarried(id) {
		t.Fatal("message not marked as carried over Bluetooth")
	}
	// the same id again (a retry, or the relay copy): acked, not shown twice
	ph.Say(id, "hi over bluetooth")
	select {
	case m := <-got:
		t.Fatalf("shown twice: %q", m)
	case <-time.After(300 * time.Millisecond):
	}
	// a second id from the same peer is a new message
	ph.Say(strings.Repeat("cd", 32), "second")
	select {
	case <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("second message lost")
	}
}

func TestBLEIncomingAnnouncePinsAndIsHidden(t *testing.T) {
	c, ph, key, stop := bleClientWithPhone(t)
	defer stop()
	got := make(chan string, 4)
	c.onMessage = func(from, id, text string) { got <- text }
	ph.Say(strings.Repeat("11", 32), announceText(key))
	waitFor(t, "pin", func() bool { return c.isV3Peer(key) })
	select {
	case m := <-got:
		t.Fatalf("announce shown: %q", m)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestBLESendChatPrefersLinkAndMarksDelivered(t *testing.T) {
	c, ph, key, stop := bleClientWithPhone(t)
	defer stop()
	id := hex.EncodeToString(newChatMessageID(nil, nil))
	if err := c.sendChat(key, "over the air", id); err != nil { // no relay session in the test: only the link can succeed
		t.Fatal(err)
	}
	got := ph.received()
	if len(got) != 1 || got[0].Text != "over the air" || got[0].ID != id {
		t.Fatalf("phone received %+v", got)
	}
	if ok, err := c.checkDelivered(id); !ok || err != nil {
		t.Fatalf("checkDelivered = %v, %v", ok, err)
	}
}

func TestBLESendChatFallsBackWithoutLink(t *testing.T) {
	c := newParty(t).client()
	if c.trySendBLE(strings.Repeat("0", 64), "x", "id") {
		t.Fatal("sent with no engine")
	}
	e := newBLEEngine(newFakePhone(20), c.privateKey)
	c.ble = e
	if c.trySendBLE(strings.Repeat("0", 64), "x", "id") {
		t.Fatal("sent with no link")
	}
}

func TestBLEMarkAndStore(t *testing.T) {
	if bleMark(storedMsg{}) != "" || !strings.Contains(bleMark(storedMsg{BLE: true}), "via Bluetooth") {
		t.Fatal("mark")
	}
	var s chatStore
	s.Messages = []storedMsg{{ID: "a"}, {ID: "b"}}
	s.setBLE("b", true)
	if s.Messages[0].BLE || !s.Messages[1].BLE {
		t.Fatal("setBLE")
	}
}
