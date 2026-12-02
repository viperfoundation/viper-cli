package main

// Protocol findings on the real code (SECURITY-FINDINGS.md). TestReflection and TestReplay are regressions (the attack
// is rejected; read each comment for the exact mode). TestVulnTimestampNotAuthenticated is still EXPECTED-VULN: it
// passes while the weakness exists and starts failing once the app authenticates time and id; flip it then.
// Lean: reflection, reflection_rejected_v3, replay_opens, replay_rejected, ts_not_authenticated (lean/ViperCli/Protocol.lean).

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

// sealed is what SendMessage puts on the wire, without its background print (which races captureStdout).
func sealed(t *testing.T, from, to party, text string) ChatMessage {
	t.Helper()
	m, err := from.client().sealedMessage(to.hex(), text)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// useV3 sets the send-side record format for one test (-enc v3 / VIPER_MSG_V2=1) and restores it after.
func useV3(t *testing.T, on bool) {
	t.Helper()
	old := modernEncryption.Load()
	modernEncryption.Store(on)
	t.Cleanup(func() { modernEncryption.Store(old) })
}

// Finding F1 (reflection): the relay swaps From/To of MY message to B and sends it back to me.
// FIXED for chat bodies SENT with v3 (-enc v3): the ephemeral key went to B's public key and the HKDF info is ordered
// sender|recipient, so my own key cannot open it as "from B". NOT fixed under v1 (the default, as in the app): a v1
// message still opens reflected, because reading every format stays on — whatever I sent in v1 can be reflected.
// Lean: reflection (v1), reflection_rejected_v3.
func TestReflection(t *testing.T) {
	a, b := newParty(t), newParty(t)
	reflected := func(t *testing.T) (ChatMessage, string) {
		m := sealed(t, a, b, "transfer approved")
		m.From, m.To = m.To, m.From // relay rewrites the header only
		out := captureStdout(t, func() {
			ca := a.client()
			ca.rldp = &fakeRelay{}
			if err := ca.handleQuery(nil, &rldp.Query{Data: m}); err != nil {
				t.Fatal(err)
			}
		})
		return m, out
	}
	t.Run("v1 still opens", func(t *testing.T) {
		useV3(t, false)
		m, out := reflected(t)
		if got := a.client().tryDecryptMessage(m.Content, m.From); got != "transfer approved (decrypted)" {
			t.Fatalf("v1 reflection: %q", got)
		}
		if !strings.Contains(out, "Message from "+b.hex()+": transfer approved (decrypted)") {
			t.Fatalf("screen: %q", out)
		}
	})
	t.Run("v3 rejected", func(t *testing.T) {
		useV3(t, true)
		m, out := reflected(t)
		if got := a.client().tryDecryptMessage(m.Content, m.From); strings.HasSuffix(got, "(decrypted)") {
			t.Fatalf("v3 reflection opened: %q", got)
		}
		if strings.Contains(out, "transfer approved") {
			t.Fatalf("reflected v3 message shown as plaintext: %q", out)
		}
		if got := b.client().tryDecryptMessage(m.Content, a.hex()); got != "transfer approved (decrypted)" {
			t.Fatalf("the real recipient must still open it: %q", got)
		}
	})
}

// Finding F2 (replay), FIXED client-side: a persistent seen-set of (sender, message id). The record layer still opens a
// replayed copy (no protocol change: Lean replay_opens); handleQuery shows it once, hands it to the bot once, and answers
// the repeat with the same "Message received" as the app's firstRelayDelivery, so an honest relay stops retrying.
// Lean: replay_opens, replay_rejected, forged_copy_does_not_block.
func TestReplay(t *testing.T) {
	a, b := newParty(t), newParty(t)
	m := sealed(t, a, b, "meet at 9")
	t.Run("record layer still opens", func(t *testing.T) {
		for i := 0; i < 2; i++ {
			if got := b.client().tryDecryptMessage(m.Content, m.From); got != "meet at 9 (decrypted)" {
				t.Fatalf("delivery %d: %q", i+1, got)
			}
		}
	})
	t.Run("shown once", func(t *testing.T) {
		cb := b.client()
		f := &fakeRelay{}
		cb.rldp = f
		var bot []string
		cb.onMessage = func(_, _, text string) { bot = append(bot, text) }
		out := captureStdout(t, func() {
			for i := 0; i < 3; i++ {
				if err := cb.handleQuery(nil, &rldp.Query{Data: m}); err != nil {
					t.Fatal(err)
				}
			}
		})
		if n := strings.Count(out, "meet at 9"); n != 1 || len(bot) != 1 {
			t.Fatalf("replayed delivery shown %d times, bot got %d, want 1 and 1:\n%s", n, len(bot), out)
		}
		if len(f.answers) != 3 {
			t.Fatalf("answered %d of 3 deliveries; every delivery gets an answer so the relay stops retrying", len(f.answers))
		}
		for _, a := range f.answers {
			if r := a.(ChatResponse); !r.Success || r.Message != "Message received" {
				t.Fatalf("answer %+v", r)
			}
		}
	})
	t.Run("forged copy does not block", func(t *testing.T) {
		// The relay knows every id: a junk copy under the real (From, id) must not poison the seen-set.
		cb := b.client()
		cb.rldp = &fakeRelay{}
		junk := m
		junk.Content = encFor(t, newParty(t), b, "meet at 9")
		out := captureStdout(t, func() {
			for _, d := range []ChatMessage{junk, m} {
				if err := cb.handleQuery(nil, &rldp.Query{Data: d}); err != nil {
					t.Fatal(err)
				}
			}
		})
		if !strings.Contains(out, "meet at 9 (decrypted)") {
			t.Fatalf("genuine message after a forged copy not shown:\n%s", out)
		}
	})
}

// Finding F3 (time), STILL OPEN in every format: Timestamp and MessageID are outside the AEAD (v1 has no AAD; v2/v3
// authenticate only a constant domain tag), so the relay may rewrite them and the message still opens; /history prints
// the relay's time. Fixing it needs time and id in the AAD — a wire change the app has to make first.
func TestVulnTimestampNotAuthenticated(t *testing.T) {
	a, b := newParty(t), newParty(t)
	for _, v3 := range []bool{false, true} {
		useV3(t, v3)
		m := sendCapture(t, a, b, "now")
		for _, ts := range []int64{0, m.Timestamp - 86400*365, m.Timestamp + 86400} {
			got, ok := b.client().historyContent(StoredMessage{From: m.From, To: m.To, Content: m.Content, Timestamp: ts})
			if !ok || got != "now" {
				t.Fatalf("v3=%v ts %d: %q", v3, ts, got)
			}
		}
		if !strings.HasPrefix(m.Content, "1|ENC|") || strings.Count(m.Content, "|") != 3 {
			t.Fatal("wire content no longer 1|ENC|nonce|ct: protocol changed? update the test")
		}
	}
}
