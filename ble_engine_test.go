package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"testing"
	"time"
)

func startBLETest(t *testing.T, ph *fakePhone) (*bleEngine, string, func()) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	e := newBLEEngine(ph, priv)
	e.logf = func(string, ...any) {} // goroutines outlive the test: no t.Logf
	ctx, cancel := context.WithCancel(context.Background())
	go e.Run(ctx)
	return e, hex.EncodeToString(ph.pub()), cancel
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", what)
}

func TestBLEDiscoveryOnlyUntilRequested(t *testing.T) {
	ph := newFakePhone(20)
	e, key, stop := startBLETest(t, ph)
	defer stop()
	waitFor(t, "peer found", func() bool { n := e.Nearby(); return len(n) == 1 && n[0].Key == key })
	time.Sleep(200 * time.Millisecond)
	if e.Linked(key) {
		t.Fatal("linked without a request: found is not linked")
	}
	e.Request(key)
	waitFor(t, "link", func() bool { return e.Linked(key) })
}

func TestBLELoopbackBothWays(t *testing.T) {
	for _, fast := range []bool{true, false} {
		ph := newFakePhone(20) // smallest packet: every frame is cut into pieces
		ph.noFast = !fast
		e, key, stop := startBLETest(t, ph)
		var mu sync.Mutex
		var in []string
		e.onMessage = func(peer, id string, at time.Time, text string) bool {
			mu.Lock()
			defer mu.Unlock()
			if peer != key {
				t.Errorf("message from %s", peer)
			}
			in = append(in, id+"|"+text)
			return true
		}
		e.Request(key)
		waitFor(t, "link", func() bool { return e.Linked(key) })
		id := hex.EncodeToString(make([]byte, 32))
		if !e.Send(key, id, "hello from the CLI", 3*time.Second) {
			t.Fatal("no ack from the phone")
		}
		got := ph.received()
		if len(got) != 1 || got[0].Text != "hello from the CLI" || got[0].ID != id || got[0].TS == 0 {
			t.Fatalf("phone received %+v", got)
		}
		ph.Say("ab12", "hello from the phone")
		waitFor(t, "message in", func() bool { mu.Lock(); defer mu.Unlock(); return len(in) == 1 })
		if in[0] != "ab12|hello from the phone" {
			t.Fatalf("got %q", in[0])
		}
		waitFor(t, "ack back", func() bool { ph.mu.Lock(); defer ph.mu.Unlock(); return len(ph.acks) == 1 && ph.acks[0] == "ab12" })
		stop()
	}
}

func TestBLEConsentRefusedThenAllowed(t *testing.T) {
	old := bleRetryDelay
	bleRetryDelay = 50 * time.Millisecond
	defer func() { bleRetryDelay = old }()
	ph := newFakePhone(100)
	ph.refuse = 2 // the user has not tapped Allow yet
	e, key, stop := startBLETest(t, ph)
	defer stop()
	e.Request(key)
	waitFor(t, "link after the user allowed", func() bool { return e.Linked(key) })
	if ph.hellos != 3 {
		t.Fatalf("hellos=%d, want 3 (two refused, one answered)", ph.hellos)
	}
}

func TestBLEUnackedMessageNotAckedWhenHostRefuses(t *testing.T) {
	ph := newFakePhone(100)
	e, key, stop := startBLETest(t, ph)
	defer stop()
	e.onMessage = func(string, string, time.Time, string) bool { return false } // host not ready: no ack, sender retries
	e.Request(key)
	waitFor(t, "link", func() bool { return e.Linked(key) })
	ph.Say("ff", "x")
	time.Sleep(300 * time.Millisecond)
	ph.mu.Lock()
	defer ph.mu.Unlock()
	if len(ph.acks) != 0 {
		t.Fatal("acked a message the host did not take")
	}
}

func TestBLEDisconnectStopsRedial(t *testing.T) {
	ph := newFakePhone(100)
	e, key, stop := startBLETest(t, ph)
	defer stop()
	e.Request(key)
	waitFor(t, "link", func() bool { return e.Linked(key) })
	e.Disconnect(key)
	if e.Linked(key) {
		t.Fatal("still linked")
	}
	time.Sleep(400 * time.Millisecond)
	if e.Linked(key) {
		t.Fatal("redialled after Disconnect")
	}
}
