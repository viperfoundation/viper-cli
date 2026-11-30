package main

// EXPECTED-VULN tests: they PASS while a known protocol weakness exists and document it on the real code.
// When the protocol is fixed (see SECURITY-FINDINGS.md), each one starts failing: flip it into a regression test.
// Lean: reflection, replay_opens, ts_not_authenticated (lean/ViperCli/Protocol.lean).

import (
	"strings"

	"github.com/xssnick/tonutils-go/adnl/rldp"
	"testing"
)

// sendCapture runs SendMessage from `from` through the fake relay and returns what the relay received.
func sendCapture(t *testing.T, from, to party, text string) ChatMessage {
	t.Helper()
	f := &fakeRelay{sent: make(chan struct{}, 1)}
	c := from.client()
	c.rldp = f
	if err := c.SendMessage(to.hex(), text); err != nil {
		t.Fatal(err)
	}
	f.wait(t)
	return f.queries[0].query.(ChatMessage)
}

// Finding F1 (reflection): the relay swaps From/To of MY message to B and sends it back to me; it opens and is shown
// as a message FROM B. Cause: one AES key per unordered pair, no direction in AAD.
func TestVulnReflection(t *testing.T) {
	a, b := newParty(t), newParty(t)
	m := sendCapture(t, a, b, "transfer approved")
	m.From, m.To = m.To, m.From // relay rewrites the header only
	got := a.client().tryDecryptMessage(m.Content, m.From)
	if got != "transfer approved (decrypted)" {
		t.Fatalf("reflection no longer opens (%q): weakness fixed? turn this into a regression test", got)
	}
	f := &fakeRelay{}
	ca := a.client()
	ca.rldp = f
	if err := ca.handleQuery(nil, &rldp.Query{Data: m}); err != nil { // shown as "Message from <b>: transfer approved (decrypted)"
		t.Fatal(err)
	}
}

// Finding F2 (replay): the same wire message delivered twice opens twice and is acknowledged twice; no seen-set.
func TestVulnReplay(t *testing.T) {
	a, b := newParty(t), newParty(t)
	m := sendCapture(t, a, b, "meet at 9")
	f := &fakeRelay{}
	cb := b.client()
	cb.rldp = f
	for i := 0; i < 2; i++ {
		if got := cb.tryDecryptMessage(m.Content, m.From); got != "meet at 9 (decrypted)" {
			t.Fatalf("delivery %d: %q", i+1, got)
		}
		if err := cb.handleQuery(nil, &rldp.Query{Data: m}); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.answers) != 2 {
		t.Fatalf("replay acknowledged %d times, want 2 (no dedupe) — fixed? update the test", len(f.answers))
	}
}

// Finding F3 (time): Timestamp and MessageID are outside the AEAD; the relay may rewrite them and the message still
// opens. /history prints the relay's timestamp.
func TestVulnTimestampNotAuthenticated(t *testing.T) {
	a, b := newParty(t), newParty(t)
	m := sendCapture(t, a, b, "now")
	for _, ts := range []int64{0, m.Timestamp - 86400*365, m.Timestamp + 86400} {
		got, ok := b.client().historyContent(StoredMessage{From: m.From, To: m.To, Content: m.Content, Timestamp: ts})
		if !ok || got != "now" {
			t.Fatalf("ts %d: %q", ts, got)
		}
	}
	if !strings.HasPrefix(m.Content, "1|ENC|") || strings.Count(m.Content, "|") != 3 {
		t.Fatal("wire content no longer 1|ENC|nonce|ct: protocol changed? update the test")
	}
}
