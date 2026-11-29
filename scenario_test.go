package main

// User scenarios, end to end on the real client code (keys, crypto, wire structs, handleQuery, /history),
// with an in-memory relay (hub) in place of the network. Run: go test -run Scenario -v .
//
// The hub is NOT the production relay (that lives in viper-private). It implements only what the client needs:
// /register, /list, /disconnect, routing chat.message to an online peer, storing every message for /history,
// and the RLDP answer-size limit. Its /list text and offline behaviour are this file's choice, not the relay's.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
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
	clients map[string]*ClientRelay // every client that ever logged in, to deliver to it
	store   []StoredMessage
	inbox   map[string]chan ChatMessage // what each client received, in order (for tests and agents)
}

func newHub() *hub {
	return &hub{online: map[string]bool{}, clients: map[string]*ClientRelay{}, inbox: map[string]chan ChatMessage{}}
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
				*r = ChatResponse{Success: true, Message: "Disconnected", MessageID: m.MessageID}
			case "/list":
				keys := make([]string, 0, len(h.online))
				for k := range h.online {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				msg := fmt.Sprintf("Online clients (%d): %s", len(keys), strings.Join(keys, ", "))
				if err := fit(max, msg); err != nil {
					return err
				}
				*r = ChatResponse{Success: true, Message: msg, MessageID: m.MessageID}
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
				fmt.Printf("⚠️ %v\n", err)
			}
		case cmdHistory:
			if err := c.GetMessageHistory(cmd.key); err != nil {
				fmt.Printf("⚠️ Failed to get message history: %v\n", err)
			}
		case cmdOnline:
			c.ListConnections()
		case cmdExit:
			c.Disconnect()
		default:
			fmt.Println("⚠️ Unknown command. Use /msg, /history, or /online")
		}
		time.Sleep(100 * time.Millisecond) // /msg and /online answer from a goroutine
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
	mustContain(t, out, "📩 Message to yourself: buy batteries 🔓", "✅ Message delivered (encrypted 🔒)")
	out = run(t, c, "/history "+me.hex())
	mustContain(t, out, "📏 History size: 1 messages", "] You: buy batteries\n")
	h.noPlaintext(t, "buy batteries")
}

// S2. Two users: both online, see each other in /online, talk, and both see the same conversation in /history.
func TestScenarioTwoUsersChat(t *testing.T) {
	h := newHub()
	alice, bob := newParty(t), newParty(t)
	ca, cb := h.login(t, alice), h.login(t, bob)

	out := run(t, ca, "/online")
	mustContain(t, out, "🌐 Online clients (2):", alice.hex(), bob.hex())

	out = run(t, ca, "/msg "+bob.hex()+" meet at the north gate at 6")
	mustContain(t, out, "✅ Message delivered (encrypted 🔒)", "📩 Message from "+alice.hex()+": meet at the north gate at 6 🔓")
	if m := h.next(t, bob.hex()); m.From != alice.hex() {
		t.Fatalf("bob got %+v", m)
	}
	run(t, cb, "/msg "+alice.hex()+" ok, 6 it is")
	h.next(t, alice.hex())

	for _, side := range []struct {
		c    *ClientRelay
		peer party
		mine string
		them string
	}{{ca, bob, "meet at the north gate at 6", "ok, 6 it is"}, {cb, alice, "ok, 6 it is", "meet at the north gate at 6"}} {
		out := run(t, side.c, "/history "+side.peer.hex())
		mustContain(t, out, "📏 History size: 2 messages", "] You: "+side.mine+"\n", "] "+side.peer.hex()[:8]+"...: "+side.them+"\n")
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
	mustContain(t, run(t, ca, "/msg "+bob.hex()+" call me when you land"), "✅ Message stored, recipient offline (encrypted 🔒)")
	cb := h.login(t, bob)
	mustContain(t, run(t, cb, "/history "+alice.hex()), "] "+alice.hex()[:8]+"...: call me when you land\n")
}

// S4. Mistakes at the prompt: a typo in the key, a missing text, an unknown command. Nothing reaches the relay.
func TestScenarioTypos(t *testing.T) {
	h := newHub()
	c := h.login(t, newParty(t))
	mustContain(t, run(t, c, "/msg zz hello"), "⚠️ failed to parse target public key")
	mustContain(t, run(t, c, "/msg abcd"), "⚠️ Usage: /msg <public_key> <text>")
	mustContain(t, run(t, c, "/send abcd hi"), "⚠️ Unknown command. Use /msg, /history, or /online")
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

// S6. Logout: exit sends /disconnect; the user disappears from /online.
func TestScenarioLogout(t *testing.T) {
	h := newHub()
	alice, bob := newParty(t), newParty(t)
	ca, cb := h.login(t, alice), h.login(t, bob)
	cb.peer = &fakePeer{}
	run(t, cb, "exit")
	if !cb.peer.(*fakePeer).closed {
		t.Fatal("exit did not close the connection")
	}
	out := run(t, ca, "/online")
	mustContain(t, out, "Online clients (1): "+alice.hex())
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
	mustContain(t, out, "📜 Successfully fetched 60 messages from history", "] You: line 59 ")
}
