package main

// User scenarios, end to end on the real client code (keys, crypto, wire structs, handleQuery, /history),
// with an in-memory relay (hub) in place of the network. Run: go test -run Scenario -v .
//
// The hub is NOT the production relay (that lives in viper-private). It implements only what the client needs:
// /register, /disconnect, routing chat.message to an online peer, storing every message for /history,
// and the RLDP answer-size limit. Its offline behaviour are this file's choice, not the relay's.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/tl"
)

type hub struct {
	mu      sync.Mutex
	online  map[string]bool         // registered and not disconnected
	seen    map[string]int64        // when a client disconnected (presence last_seen)
	clients map[string]*ClientRelay // every client that ever logged in, to deliver to it
	store   []StoredMessage
	inbox   map[string]chan ChatMessage // what each client received, in order (for tests and agents)
}

func newHub() *hub {
	return &hub{online: map[string]bool{}, seen: map[string]int64{}, clients: map[string]*ClientRelay{}, inbox: map[string]chan ChatMessage{}}
}

// hubConn is one client's link to the hub: it plays the role of *rldp.RLDP for that client.
type hubConn struct {
	h    *hub
	me   string
	mu   sync.Mutex
	acks []ChatResponse // answers this client sent back to the relay (acknowledgements)
}

// login creates a client for p, connects it to the hub and registers it, like Connect does.
func (h *hub) login(t *testing.T, p party) *ClientRelay {
	t.Helper()
	c := p.client()
	c.rldp = &hubConn{h: h, me: p.hex()}
	h.mu.Lock()
	if h.inbox[p.hex()] == nil {
		h.inbox[p.hex()] = make(chan ChatMessage, 100)
	}
	h.clients[p.hex()] = c
	h.mu.Unlock()
	if err := c.registerWithServer(); err != nil {
		t.Fatal(err)
	}
	return c
}

// next waits for the next message delivered to who.
func (h *hub) next(t *testing.T, who string) ChatMessage {
	t.Helper()
	h.mu.Lock()
	ch := h.inbox[who]
	h.mu.Unlock()
	select {
	case m := <-ch:
		return m
	case <-time.After(5 * time.Second):
		t.Fatalf("nothing delivered to %s", who[:8])
	}
	return ChatMessage{}
}

func fit(max uint64, s string) error {
	if uint64(len(s)) > max {
		return fmt.Errorf("answer %d bytes > max answer size %d", len(s), max)
	}
	return nil
}

func (c *hubConn) DoQuery(_ context.Context, max uint64, q, result tl.Serializable) error {
	h := c.h
	switch m := q.(type) {
	case ChatMessage:
		r := result.(*ChatResponse)
		if m.To == "server" {
			h.mu.Lock()
			defer h.mu.Unlock()
			switch m.Content {
			case "/register":
				h.online[m.From] = true
				*r = ChatResponse{Success: true, Message: "Registered", MessageID: m.MessageID}
			case "/disconnect":
				delete(h.online, m.From)
				h.seen[m.From] = time.Now().Unix()
				*r = ChatResponse{Success: true, Message: "Disconnected", MessageID: m.MessageID}
			default:
				*r = ChatResponse{Success: false, Message: "unknown server command", MessageID: m.MessageID}
			}
			return nil
		}
		h.mu.Lock()
		h.store = append(h.store, StoredMessage{From: m.From, To: m.To, Content: m.Content, Timestamp: m.Timestamp, MessageID: hex.EncodeToString(m.MessageID)})
		inbox, dst := h.inbox[m.To], h.clients[m.To]
		if !h.online[m.To] {
			dst = nil
		}
		h.mu.Unlock()
		if dst == nil {
			*r = ChatResponse{Success: true, Message: "Message stored, recipient offline", MessageID: m.MessageID}
			return nil
		}
		qid := make([]byte, 32)
		rand.Read(qid)
		if err := dst.handleQuery(nil, &rldp.Query{ID: qid, MaxAnswerSize: 1024, Timeout: uint32(time.Now().Add(10 * time.Second).Unix()), Data: m}); err != nil {
			return err
		}
		inbox <- m
		*r = ChatResponse{Success: true, Message: "Message delivered", MessageID: m.MessageID}
		return nil
	case PresenceSubscribe:
		h.mu.Lock()
		defer h.mu.Unlock()
		var st []string
		for _, k := range strings.Split(m.PeerPubKeys, ",") {
			if h.online[k] {
				st = append(st, k+"|1|0")
			} else if _, known := h.clients[k]; known {
				st = append(st, fmt.Sprintf("%s|0|%d", k, h.seen[k]))
			} // unknown keys: no entry, as a relay that hides them
		}
		*result.(*PresenceSubscribeResponse) = PresenceSubscribeResponse{Success: true, Statuses: strings.Join(st, ","), QueryID: m.QueryID}
		return nil
	case MessageHistorySizeRequest:
		body := h.history(m.From, m.PeerKey)
		*result.(*MessageHistorySizeResponse) = MessageHistorySizeResponse{Success: true, MessageCount: int32(strings.Count(body, `"message_id"`)), TotalSize: int32(len(body)), MessageID: m.MessageID}
		return nil
	case MessageHistoryRequest:
		body := h.history(m.From, m.PeerKey)
		if err := fit(max, body); err != nil {
			return err
		}
		*result.(*MessageHistoryResponse) = MessageHistoryResponse{Success: true, Messages: body, MessageID: m.MessageID}
		return nil
	}
	return fmt.Errorf("hub: unexpected query %T", q)
}

func (h *hub) history(a, b string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []StoredMessage{}
	for _, m := range h.store {
		if m.From == a && m.To == b || m.From == b && m.To == a {
			out = append(out, m)
		}
	}
	j, _ := json.Marshal(out)
	return string(j)
}

func (c *hubConn) SendAnswer(_ context.Context, _ uint64, _ uint32, _, _ []byte, answer tl.Serializable) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acks = append(c.acks, answer.(ChatResponse))
	return nil
}

func (c *hubConn) SetOnQuery(func([]byte, *rldp.Query) error) {}

// run executes one REPL line the way main()'s loop does (parseCommand, then the same method), and returns the screen text.
func run(t *testing.T, c *ClientRelay, line string) string {
	t.Helper()
	return captureStdout(t, func() {
		switch cmd := parseCommand(strings.TrimSpace(line)); cmd.kind {
		case cmdUsage:
			fmt.Println(cmd.text)
		case cmdMsg:
			if err := c.SendMessage(cmd.key, cmd.text); err != nil {
				fmt.Printf("[warn] %v\n", err)
			}
		case cmdHistory:
			if err := c.GetMessageHistory(cmd.key); err != nil {
				fmt.Printf("[warn] Failed to get message history: %v\n", err)
			}
		case cmdOnline:
			if err := c.Online(cmd.key); err != nil {
				fmt.Printf("[warn] %v\n", err)
			}
		case cmdExit:
			c.Disconnect()
		default:
			fmt.Println("[warn] Unknown command. Use /msg, /history or /online")
		}
		time.Sleep(100 * time.Millisecond) // /msg answers from a goroutine
	})
}

func mustContain(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("screen lacks %q:\n%s", w, out)
		}
	}
}

func (h *hub) noPlaintext(t *testing.T, texts ...string) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.store {
		for _, s := range texts {
			if strings.Contains(m.Content, s) {
				t.Errorf("relay stored plaintext %q", s)
			}
		}
	}
}

// S1. Saved messages: a user writes to their own key and reads it back from /history.
func TestScenarioSavedMessages(t *testing.T) {
	h := newHub()
	me := newParty(t)
	c := h.login(t, me)
	out := run(t, c, "/msg "+me.hex()+" buy batteries")
	mustContain(t, out, "[msg] Message to yourself: buy batteries (decrypted)", "[ok] Message delivered (encrypted)")
	out = run(t, c, "/history "+me.hex())
	mustContain(t, out, "[info] History size: 1 messages", "] You: buy batteries\n")
	h.noPlaintext(t, "buy batteries")
}

// S2. Two users: Alice sees Bob online (/online <bob>), they talk, and both see the same conversation in /history.
func TestScenarioTwoUsersChat(t *testing.T) {
	h := newHub()
	alice, bob := newParty(t), newParty(t)
	ca, cb := h.login(t, alice), h.login(t, bob)

	mustContain(t, run(t, ca, "/online "+bob.hex()), "[online] "+bob.hex()+" online now\n")
	out := run(t, ca, "/msg "+bob.hex()+" meet at the north gate at 6")
	mustContain(t, out, "[ok] Message delivered (encrypted)", "[msg] Message from "+alice.hex()+": meet at the north gate at 6 (decrypted)")
	if m := h.next(t, bob.hex()); m.From != alice.hex() {
		t.Fatalf("bob got %+v", m)
	}
	run(t, cb, "/msg "+alice.hex()+" ok, 6 it is") // alice's text carried the marker: bob pinned her, this is v3
	h.next(t, alice.hex())

	for _, side := range []struct {
		c    *ClientRelay
		peer party
		mine string
		them string
	}{{ca, bob, "meet at the north gate at 6", "ok, 6 it is"}, {cb, alice, sentV3Label, "meet at the north gate at 6"}} {
		out := run(t, side.c, "/history "+side.peer.hex())
		mustContain(t, out, "[info] History size: 2 messages", "] You: "+side.mine+"\n", "] "+side.peer.hex()[:8]+"...: "+side.them+"\n")
	}
	if a := cb.rldp.(*hubConn).acks; len(a) != 1 || !a[0].Success {
		t.Fatalf("bob acknowledged %+v", a)
	}
	h.noPlaintext(t, "north gate", "6 it is")
}

// S3. The recipient is offline: the message waits on the relay; after login the recipient finds it in /history.
// The client itself keeps no outbox and no local message store.
func TestScenarioOfflineRecipient(t *testing.T) {
	h := newHub()
	alice, bob := newParty(t), newParty(t)
	ca := h.login(t, alice)
	mustContain(t, run(t, ca, "/msg "+bob.hex()+" call me when you land"), "[ok] Message stored, recipient offline (encrypted)")
	cb := h.login(t, bob)
	mustContain(t, run(t, cb, "/history "+alice.hex()), "] "+alice.hex()[:8]+"...: call me when you land\n")
}

// S4. Mistakes at the prompt: a typo in the key, a missing text, an unknown command. Nothing reaches the relay.
func TestScenarioTypos(t *testing.T) {
	h := newHub()
	c := h.login(t, newParty(t))
	mustContain(t, run(t, c, "/msg zz hello"), "[warn] failed to parse target public key")
	mustContain(t, run(t, c, "/msg abcd"), "[warn] Usage: /msg <public_key> <text>")
	mustContain(t, run(t, c, "/send abcd hi"), "[warn] Unknown command. Use /msg, /history or /online")
	if len(h.store) != 0 {
		t.Fatalf("relay stored %d messages from typos", len(h.store))
	}
}

// S5. A third user on the same relay cannot read a conversation even if the relay hands it the stored messages.
func TestScenarioOutsiderCannotRead(t *testing.T) {
	h := newHub()
	alice, bob, eve := newParty(t), newParty(t), newParty(t)
	ca := h.login(t, alice)
	h.login(t, bob)
	run(t, ca, "/msg "+bob.hex()+" the key is under the mat")
	stored := h.store[0]
	if got := eve.client().tryDecryptMessage(stored.Content, stored.From); !strings.Contains(got, "Decryption failed") {
		t.Fatalf("eve read %q", got)
	}
}

// S6. Logout: exit sends /disconnect; /online shows Bob offline with a last-seen time, and messages wait again.
func TestScenarioLogout(t *testing.T) {
	h := newHub()
	alice, bob := newParty(t), newParty(t)
	ca, cb := h.login(t, alice), h.login(t, bob)
	cb.peer = &fakePeer{}
	run(t, cb, "exit")
	if !cb.peer.(*fakePeer).closed {
		t.Fatal("exit did not close the connection")
	}
	mustContain(t, run(t, ca, "/online "+bob.hex()), "[offline] "+bob.hex()+" last seen "+time.Now().Format("2006-01-02"))
	mustContain(t, run(t, ca, "/msg "+bob.hex()+" still there?"), "recipient offline")
}

// S7. A long conversation still fits: /history sizes its answer buffer from the size query (TotalSize + 1 KB).
func TestScenarioLongHistory(t *testing.T) {
	h := newHub()
	alice, bob := newParty(t), newParty(t)
	ca := h.login(t, alice)
	h.login(t, bob)
	for i := 0; i < 60; i++ {
		if err := ca.SendMessage(bob.hex(), fmt.Sprintf("line %02d %s", i, strings.Repeat("x", 100))); err != nil {
			t.Fatal(err)
		}
		h.next(t, bob.hex())
	}
	out := run(t, ca, "/history "+bob.hex())
	mustContain(t, out, "[info] Successfully fetched 60 messages from history", "] You: line 59 ")
}

// partyFromKey rebuilds a party from a loaded private key, as NewClientRelay does.
func partyFromKey(priv ed25519.PrivateKey) party {
	xp, xP := deriveX25519FromEd25519(priv)
	return party{priv.Public().(ed25519.PublicKey), priv, xp, xP}
}

// lineOrder fails unless every want appears in out, in this order.
func lineOrder(t *testing.T, out string, want ...string) {
	t.Helper()
	at := 0
	for _, w := range want {
		i := strings.Index(out[at:], w)
		if i < 0 {
			t.Fatalf("%q missing or out of order in:\n%s", w, out)
		}
		at += i + len(w)
	}
}

// S8. Backup and move to another computer: copy client_private.key (and client_key.txt) to a new directory; the
// same identity starts there and reads the messages that were sent to it meanwhile.
func TestScenarioBackupRestoreIdentity(t *testing.T) {
	home, other := t.TempDir(), t.TempDir()
	var orig ed25519.PrivateKey
	inTempDir(t, home, func() {
		_, priv, err := loadOrGenerateClientKeys(false)
		if err != nil {
			t.Fatal(err)
		}
		orig = priv
	})
	for _, f := range []string{clientPrivKeyFile, clientKeyFile} {
		b, err := os.ReadFile(filepath.Join(home, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(other, f), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var restored ed25519.PrivateKey
	inTempDir(t, other, func() {
		_, priv, err := loadOrGenerateClientKeys(false)
		if err != nil {
			t.Fatal(err)
		}
		restored = priv
	})
	if !restored.Equal(orig) {
		t.Fatal("the copied key started a different identity")
	}
	h := newHub()
	bob := newParty(t)
	cb := h.login(t, bob)
	me := partyFromKey(restored)
	run(t, cb, "/msg "+me.hex()+" welcome back")
	cm := h.login(t, me)
	mustContain(t, run(t, cm, "/history "+bob.hex()), "] "+bob.hex()[:8]+"...: welcome back\n")
}

// inTempDir runs fn inside dir (the CLI keeps its keys in the current directory).
func inTempDir(t *testing.T, dir string, fn func()) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	fn()
}

// S9. Russian, emoji and a long message arrive exactly as written, live and in /history.
func TestScenarioUnicodeAndLongText(t *testing.T) {
	h := newHub()
	alice, bob := newParty(t), newParty(t)
	ca, cb := h.login(t, alice), h.login(t, bob)
	long := strings.Repeat("Длинное сообщение 🚀 ", 1000) + "конец"
	for _, text := range []string{"Привет, встречаемся у озера в 15:00 🏕️👍", long} {
		if err := ca.SendMessage(bob.hex(), text); err != nil {
			t.Fatal(err)
		}
		m := h.next(t, bob.hex())
		if got := cb.tryDecryptMessage(m.Content, m.From); got != text+" (decrypted)" {
			t.Fatalf("bob read %d bytes, sent %d", len(got), len(text))
		}
	}
	mustContain(t, run(t, cb, "/history "+alice.hex()), "...: Привет, встречаемся у озера в 15:00 🏕️👍\n", "...: "+long+"\n")
}

// S10. Text that looks like the wire format (starts with ENC|, contains |) is still just text for the receiver.
func TestScenarioTextLooksLikeWireFormat(t *testing.T) {
	h := newHub()
	alice, bob := newParty(t), newParty(t)
	ca, cb := h.login(t, alice), h.login(t, bob)
	for _, text := range []string{"ENC|not|encrypted", "a|b|c", "ENC|", "|"} {
		out := run(t, ca, "/msg "+bob.hex()+" "+text)
		mustContain(t, out, "[msg] Message from "+alice.hex()+": "+text+" (decrypted)\n")
		h.next(t, bob.hex())
	}
	lineOrder(t, run(t, cb, "/history "+alice.hex()), "...: ENC|not|encrypted\n", "...: a|b|c\n", "...: ENC|\n", "...: |\n")
}

// S11. Three users: Alice writes Bob and Carol. Each sees only their own conversation; Carol cannot open Alice -> Bob.
func TestScenarioThreeUsers(t *testing.T) {
	h := newHub()
	alice, bob, carol := newParty(t), newParty(t), newParty(t)
	ca, cb, cc := h.login(t, alice), h.login(t, bob), h.login(t, carol)
	run(t, ca, "/msg "+bob.hex()+" for bob only")
	run(t, ca, "/msg "+carol.hex()+" for carol only")
	toBob := h.next(t, bob.hex())
	h.next(t, carol.hex())
	outB, outC := run(t, cb, "/history "+alice.hex()), run(t, cc, "/history "+alice.hex())
	mustContain(t, outB, "for bob only")
	mustContain(t, outC, "for carol only")
	if strings.Contains(outB, "for carol") || strings.Contains(outC, "for bob") {
		t.Fatal("a history shows another pair's message")
	}
	if got := cc.tryDecryptMessage(toBob.Content, toBob.From); !strings.Contains(got, "Decryption failed") {
		t.Fatalf("carol opened alice -> bob: %q", got)
	}
}

// S12. Several messages while the recipient is offline: after login, /history shows them all, in the order sent.
func TestScenarioOfflineMessagesInOrder(t *testing.T) {
	h := newHub()
	alice, bob := newParty(t), newParty(t)
	ca := h.login(t, alice)
	for _, s := range []string{"one", "two", "three"} {
		mustContain(t, run(t, ca, "/msg "+bob.hex()+" "+s), "recipient offline")
	}
	cb := h.login(t, bob)
	lineOrder(t, run(t, cb, "/history "+alice.hex()), "[info] History size: 3 messages", "...: one\n", "...: two\n", "...: three\n")
}

// shutdown announces /server_shutdown to every online client, as the relay does before it stops.
func (h *hub) shutdown(t *testing.T) {
	h.mu.Lock()
	var cs []*ClientRelay
	for k := range h.online {
		cs = append(cs, h.clients[k])
	}
	h.mu.Unlock()
	for _, c := range cs {
		if err := c.handleQuery(nil, &rldp.Query{Data: ChatMessage{From: "server", Content: "/server_shutdown", MessageID: make([]byte, 32)}}); err != nil {
			t.Fatal(err)
		}
	}
}

// S13. The relay announces a shutdown: the user sees it and the client acknowledges.
func TestScenarioRelayShutdownNotice(t *testing.T) {
	h := newHub()
	c := h.login(t, newParty(t))
	out := captureStdout(t, func() { h.shutdown(t) })
	mustContain(t, out, "[warn] Relay server is shutting down...")
	if a := c.rldp.(*hubConn).acks; len(a) != 1 || a[0].Message != "Shutdown acknowledged" {
		t.Fatalf("acks %+v", a)
	}
}

// S14. The relay restarts and forgets who is online: messages wait until the client registers again (what the
// keepalive does after it reconnects), then arrive live again. The transport reconnect itself is not exercised here.
func TestScenarioReconnectAfterRelayRestart(t *testing.T) {
	h := newHub()
	alice, bob := newParty(t), newParty(t)
	ca, cb := h.login(t, alice), h.login(t, bob)
	h.mu.Lock()
	h.online = map[string]bool{alice.hex(): true}
	h.mu.Unlock()
	mustContain(t, run(t, ca, "/msg "+bob.hex()+" are you there?"), "recipient offline")
	if err := cb.registerWithServer(); err != nil {
		t.Fatal(err)
	}
	mustContain(t, run(t, ca, "/msg "+bob.hex()+" back online"), "[ok] Message delivered", "[msg] Message from "+alice.hex()+": back online (decrypted)")
	lineOrder(t, run(t, cb, "/history "+alice.hex()), "...: are you there?\n", "...: back online\n")
}

// S15. A wrong relay key on the command line: a malformed one stops the start with a clear error; a well-formed key
// of a relay nobody runs ends at the DHT hint.
func TestScenarioWrongRelayKey(t *testing.T) {
	if _, err := NewClientRelay("76ecf2b0", true); err == nil || !strings.Contains(err.Error(), "bad relay public key") {
		t.Fatalf("short key: %v", err)
	}
	unknown := newParty(t).hex()
	out := captureStdout(t, func() {
		resolveRelayAddr("", unknown, func(string) (string, ed25519.PublicKey, error) { return "", nil, fmt.Errorf("not found") })
	})
	mustContain(t, out, "[warn] relay not found in DHT; pass -addr host:port")
}

// S16. Notes to yourself and a chat with a friend, interleaved: each /history holds only its own conversation.
func TestScenarioSelfAndFriendInterleaved(t *testing.T) {
	h := newHub()
	alice, bob := newParty(t), newParty(t)
	ca, cb := h.login(t, alice), h.login(t, bob)
	for _, l := range []string{alice.hex() + " note 1", bob.hex() + " msg 1", alice.hex() + " note 2", bob.hex() + " msg 2"} {
		run(t, ca, "/msg "+l)
	}
	self, friend := run(t, ca, "/history "+alice.hex()), run(t, ca, "/history "+bob.hex())
	lineOrder(t, self, "[info] History size: 2 messages", "You: note 1\n", "You: note 2\n")
	lineOrder(t, friend, "[info] History size: 2 messages", "You: msg 1\n", "You: msg 2\n")
	if strings.Contains(self, "msg ") || strings.Contains(friend, "note ") {
		t.Fatal("conversations mixed")
	}
	lineOrder(t, run(t, cb, "/history "+alice.hex()), "...: msg 1\n", "...: msg 2\n")
}
