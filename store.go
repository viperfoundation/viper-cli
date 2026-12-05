package main

// Local chat store for the TUI: the relay deletes a message once it is delivered, so contacts and the chat log
// live in one JSON file next to the identity (owner-only, 0600), encrypted with the user's password (vault.go).

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/viperfoundation/viper-cli/internal/memory"
)

const chatsFile = "viper_chats.json"

// logFile is the TUI log next to the chats: relay, P2P and message ids, never message text or keys.
const logFile = "viper-cli.log"

type contact struct {
	Key  string `json:"key"`
	Name string `json:"name,omitempty"`
	// Auto: added only because this person wrote first; not a contact the user chose. Old files have no
	// flag, so every entry in them stays a contact.
	Auto bool `json:"auto,omitempty"`
}

// Message states follow the app: pending (clock), sent (relay accepted), delivered (relay's delivery_check said so),
// read (the peer's READ_UP_TO covers it), failed; "" = received.
const (
	statePending   = "pending"
	stateSent      = "sent"
	stateDelivered = "delivered"
	stateFailed    = "failed"
	stateRead      = "read"
)

type storedMsg struct {
	ID     string `json:"id"`
	Peer   string `json:"peer"`
	Mine   bool   `json:"mine"`
	Text   string `json:"text"`
	At     int64  `json:"at"`
	State  string `json:"state,omitempty"`
	Edited bool   `json:"edited,omitempty"` // changed on this computer (tui_select.go)
	Local  bool   `json:"local,omitempty"`  // an AI Chat command and its output (/memory, /reflect…): shown, never sent to the model
	Viper  bool   `json:"viper,omitempty"`  // an AI Chat answer that cited Viper sources (tui_ai_pack.go)
	P2P    bool   `json:"p2p,omitempty"`    // went over a direct link, either way: green border (bubbles.go)
	BLE    bool   `json:"ble,omitempty"`    // went over Bluetooth, either way: "via Bluetooth" under the bubble (ble_client.go)
	// Reactions: one emoji per person (key = their hex key; mine = my key). reaction.go, tui_react.go.
	Reactions map[string]string `json:"reactions,omitempty"`
}

type chatStore struct {
	path     string         // "" = memory only (-temp writes nothing)
	Contacts []contact      `json:"contacts"`
	Messages []storedMsg    `json:"messages"`
	Unread   map[string]int `json:"unread,omitempty"`
	// V3Peers: peers known to read v3 (vcap.go); a pin is never removed.
	V3Peers   map[string]bool `json:"v3_peers,omitempty"`
	Announced map[string]bool `json:"announced,omitempty"` // peers that got our v3 announce (vcap.go)
	AIModel   string          `json:"ai_model,omitempty"`  // AI Chat model: "auto" or a catalogue id (tui_ai_models.go)

	// AI conversations live in ai_chats.enc (aistore.go), never in the chats file: their messages are in Messages
	// (Peer "ai:<id>") while running and filtered out of the chats file on save.
	AIConvs []aiConv `json:"-"`
	ai      aiFile
	Mem     *memory.Store `json:"-"` // the AI memory bank and notes, memory.enc (tui_memory.go)
	memFile aiFile
}

// loadStore reads path; a missing file is an empty store. An unreadable file is moved aside, never deleted.
func loadStore(path string) (*chatStore, error) {
	s := &chatStore{path: path, Unread: map[string]int{}}
	if path == "" {
		return s, nil
	}
	var b []byte
	var err error
	if vlt != nil {
		b, err = vlt.readFile(path)
	} else {
		b, err = os.ReadFile(path)
	}
	if os.IsNotExist(err) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(b, s)
	}
	if err != nil {
		if vlt != nil { // never move an encrypted file aside as "broken": the password is right (startVault checked it)
			return &chatStore{path: path, Unread: map[string]int{}}, fmt.Errorf("chat file unreadable (%v); left untouched", err)
		}
		aside := fmt.Sprintf("%s.broken-%d", path, time.Now().Unix())
		os.Rename(path, aside)
		s = &chatStore{path: path, Unread: map[string]int{}}
		return s, fmt.Errorf("chat file unreadable (%v), moved to %s", err, aside)
	}
	if s.Unread == nil {
		s.Unread = map[string]int{}
	}
	return s, nil
}

// save writes the whole store via a temp file and rename, owner-only.
// shortcut: rewrites the full file on every change; move to an append log if chats grow to many MB.
func (s *chatStore) save() error {
	if s.path == "" {
		return nil
	}
	cp := *s
	cp.Messages = nil
	for _, x := range s.Messages {
		if !strings.HasPrefix(x.Peer, aiPrefix) { // a legacy "ai" chat stays here until aistore.go migrated it
			cp.Messages = append(cp.Messages, x)
		}
	}
	b, err := json.MarshalIndent(&cp, "", " ")
	if err != nil {
		return err
	}
	if vlt != nil { // encrypted at rest (vault.go)
		err = vlt.writeFile(s.path, b)
	} else {
		err = writeAtomic(s.path, b)
	}
	if err != nil {
		return err
	}
	return s.saveAI()
}

func (s *chatStore) contact(key string) *contact {
	for i := range s.Contacts {
		if s.Contacts[i].Key == key {
			return &s.Contacts[i]
		}
	}
	return nil
}

// isContact: a contact the user chose (an Auto entry is only a chat with someone who wrote first).
func (s *chatStore) isContact(key string) bool {
	c := s.contact(key)
	return c != nil && !c.Auto
}

// addIncoming makes sure a sender has an entry (for presence), without making them a contact.
func (s *chatStore) addIncoming(key string) bool {
	if s.contact(key) != nil {
		return false
	}
	s.Contacts = append(s.Contacts, contact{Key: key, Auto: true})
	return true
}

// removeContact drops the contact entry only; the chat's messages stay.
func (s *chatStore) removeContact(key string) {
	for i := range s.Contacts {
		if s.Contacts[i].Key == key {
			s.Contacts = append(s.Contacts[:i], s.Contacts[i+1:]...)
			return
		}
	}
}

// addContact adds key as a real contact (or renames it when name is given) and reports whether it was new.
func (s *chatStore) addContact(key, name string) bool {
	if c := s.contact(key); c != nil {
		c.Auto = false
		if name != "" {
			c.Name = name
		}
		return false
	}
	s.Contacts = append(s.Contacts, contact{Key: key, Name: name})
	return true
}

// setP2P marks message id as carried over a direct link (or not).
func (s *chatStore) setP2P(id string, on bool) {
	for i := range s.Messages {
		if s.Messages[i].ID == id {
			s.Messages[i].P2P = on
		}
	}
}

func (s *chatStore) setBLE(id string, on bool) {
	for i := range s.Messages {
		if s.Messages[i].ID == id {
			s.Messages[i].BLE = on
		}
	}
}

func (s *chatStore) setState(id, state string) {
	for i := range s.Messages {
		if s.Messages[i].ID == id {
			s.Messages[i].State = state
		}
	}
}

// setReaction sets from's reaction on message id; an empty emoji removes it.
func (s *chatStore) setReaction(id, from, emoji string) {
	for i := range s.Messages {
		if s.Messages[i].ID != id {
			continue
		}
		if emoji == "" {
			delete(s.Messages[i].Reactions, from)
			continue
		}
		if s.Messages[i].Reactions == nil {
			s.Messages[i].Reactions = map[string]string{}
		}
		s.Messages[i].Reactions[from] = emoji
	}
}

func (s *chatStore) chat(peer string) []storedMsg {
	var out []storedMsg
	for _, m := range s.Messages {
		if m.Peer == peer {
			out = append(out, m)
		}
	}
	return out
}
