package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestUseTUI(t *testing.T) {
	cases := []struct {
		plain, bot, in, out, want bool
	}{
		{false, false, true, true, true},   // a person at a terminal
		{true, false, true, true, false},   // -plain
		{false, true, true, true, false},   // -bot always plain
		{false, false, false, true, false}, // stdin piped (an agent writes commands)
		{false, false, true, false, false}, // stdout piped (output read by a script)
		{false, false, false, false, false},
	}
	for _, c := range cases {
		if got := useTUI(c.plain, c.bot, c.in, c.out); got != c.want {
			t.Errorf("useTUI(plain=%v bot=%v stdin=%v stdout=%v) = %v, want %v", c.plain, c.bot, c.in, c.out, got, c.want)
		}
	}
}

func TestStoreSaveLoadPerms(t *testing.T) {
	path := filepath.Join(t.TempDir(), chatsFile)
	if err := os.WriteFile(path, []byte(`{"contacts":[]}`), 0644); err != nil { // an older, too open file
		t.Fatal(err)
	}
	s, err := loadStore(path)
	if err != nil {
		t.Fatal(err)
	}
	s.addContact("aa", "Anna")
	s.Messages = append(s.Messages, storedMsg{ID: "1", Peer: "aa", Mine: true, Text: "hi", At: 5, State: stateSent})
	s.Unread["aa"] = 2
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0600 {
		t.Fatalf("mode %v, want 0600", st.Mode().Perm())
	}
	r, err := loadStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if r.contact("aa").Name != "Anna" || len(r.Messages) != 1 || r.Messages[0].Text != "hi" || r.Unread["aa"] != 2 {
		t.Fatalf("reloaded %+v", r)
	}
	if s.addContact("aa", "") || r.contact("aa").Name != "Anna" {
		t.Fatal("re-adding a contact without a name must keep it")
	}
}

func TestStoreTempWritesNothing(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	s, _ := loadStore("")
	s.addContact("aa", "")
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	if ls, _ := os.ReadDir(dir); len(ls) != 0 {
		t.Fatalf("temp store wrote %v", ls)
	}
}

func TestStoreBrokenFileMovedAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, chatsFile)
	os.WriteFile(path, []byte("not json"), 0600)
	s, err := loadStore(path)
	if err == nil || len(s.Contacts) != 0 {
		t.Fatalf("want an error and an empty store, got %v %+v", err, s)
	}
	aside, _ := filepath.Glob(path + ".broken-*")
	if len(aside) != 1 {
		t.Fatalf("broken file not kept aside: %v", aside)
	}
	if b, _ := os.ReadFile(aside[0]); string(b) != "not json" {
		t.Fatal("aside copy changed")
	}
}

// ---- model ----

func peerKey(t *testing.T) string {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return publicKeyToHex(pub)
}

func testTUI(t *testing.T) tuiModel {
	st, _ := loadStore(filepath.Join(t.TempDir(), chatsFile))
	m := newTUI(st, peerKey(t), defaultRelayKey)
	m.w, m.h = 120, 36
	models, hf, was := t.TempDir(), t.TempDir(), [2]func() string{aiModelsDir, hfCacheDir} // no real disks, a 16 GB Mac
	aiModelsDir, hfCacheDir = func() string { return models }, func() string { return hf }
	t.Cleanup(func() { aiModelsDir, hfCacheDir = was[0], was[1] })
	m.am.ramGB = 16
	m.now = func() time.Time { return time.Date(2026, 11, 29, 15, 4, 0, 0, time.Local) }
	return m
}

func press(m tuiModel, keys ...tea.KeyMsg) (tuiModel, tea.Cmd) {
	var cmd tea.Cmd
	for _, k := range keys {
		var x tea.Model
		x, cmd = m.Update(k)
		m = x.(tuiModel)
	}
	return m, cmd
}

func typeText(m tuiModel, s string) tuiModel {
	for _, r := range s {
		m, _ = press(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return m
}

func feed(m tuiModel, msg tea.Msg) tuiModel {
	x, _ := m.Update(msg)
	return x.(tuiModel)
}

var (
	kEnter = tea.KeyMsg{Type: tea.KeyEnter}
	kEsc   = tea.KeyMsg{Type: tea.KeyEsc}
	kDown  = tea.KeyMsg{Type: tea.KeyDown}
	kUp    = tea.KeyMsg{Type: tea.KeyUp}
	kTab   = tea.KeyMsg{Type: tea.KeyTab}
	kCtrlN = tea.KeyMsg{Type: tea.KeyCtrlN}
	kCtrlP = tea.KeyMsg{Type: tea.KeyCtrlP}
	kHelp  = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}}
)

func TestTUISavedMessagesPinned(t *testing.T) {
	m := testTUI(t)
	a, b := peerKey(t), peerKey(t)
	m = feed(m, incomingMsg{from: a, text: "older", at: time.Unix(100, 0)})
	m = feed(m, incomingMsg{from: b, text: "newer", at: time.Unix(200, 0)})
	if r := m.rows(); len(r) != 4 || r[0] != m.me || r[1] != aiPeer || r[2] != b || r[3] != a {
		t.Fatalf("rows = %v, want saved, AI Chat, newest, older", r)
	}
	v := m.View()
	for _, want := range []string{"Saved Messages", "notes to yourself", "encrypted end to end", "Ctrl+N"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q", want)
		}
	}
}

func TestTUINewChat(t *testing.T) {
	m := testTUI(t)
	m, _ = press(m, kCtrlN)
	if m.ov != ovNewChat || !strings.Contains(m.View(), "New Chat") {
		t.Fatal("Ctrl+N did not open New Chat")
	}
	m = typeText(m, "a b!")
	m, _ = press(m, kEnter, kEnter)
	if m.newErr == "" || len(m.st.Contacts) != 0 || !strings.Contains(m.View(), "64 hex") {
		t.Fatal("a bad key must be refused with a message")
	}
	m.newKey.SetValue("")
	friend := peerKey(t)
	m = typeText(m, strings.ToUpper(friend))
	m, _ = press(m, kEnter)
	m = typeText(m, "Anna")
	m, _ = press(m, kEnter)
	if m.ov != ovNone || m.current() != friend || m.focus != focusInput {
		t.Fatalf("after New Chat: overlay %v current %s focus %v", m.ov, m.current(), m.focus)
	}
	if c := m.st.contact(friend); c == nil || c.Name != "Anna" {
		t.Fatalf("contact = %+v", c)
	}
	if !strings.Contains(m.View(), "Anna") {
		t.Fatal("view lacks the new chat")
	}
	if b, err := os.ReadFile(m.st.path); err != nil || !strings.Contains(string(b), friend) {
		t.Fatal("contact not saved to disk")
	}
	m, _ = press(m, kCtrlN, kEsc)
	if m.ov != ovNone || len(m.st.Contacts) != 1 {
		t.Fatal("Esc must cancel New Chat")
	}
}

// New Chat with @name: Enter looks it up (looking up…), shows the short key, and a second Enter starts the chat
// with the name as the contact name. A name the relay does not know is «not found», and nothing is added.
func TestTUINewChatUsername(t *testing.T) {
	m := testTUI(t)
	friend := peerKey(t)
	m.lookup = func(ref string) (string, error) {
		if ref == "@anna" {
			return friend, nil
		}
		return "", errors.New("not found")
	}
	m, _ = press(m, kCtrlN)
	m = typeText(m, "@anna")
	m, cmd := press(m, kEnter)
	if !strings.Contains(m.View(), "looking up") || cmd == nil {
		t.Fatal("Enter on @name must start the lookup")
	}
	m = feed(m, cmd())
	if !strings.Contains(m.View(), friend[:6]) || len(m.st.Contacts) != 0 {
		t.Fatal("found name must show the key and not add the contact yet")
	}
	m, _ = press(m, kEnter)
	if m.ov != ovNone || m.current() != friend {
		t.Fatalf("after Enter: overlay %v current %s", m.ov, m.current())
	}
	if c := m.st.contact(friend); c == nil || c.Name != "anna" {
		t.Fatalf("contact = %+v; want the username as the name", c)
	}

	m.selectRow(indexOf(m.rows(), m.me)) // Ctrl+N inside someone's chat names that person; New Chat from the notes chat
	m, _ = press(m, kCtrlN)
	m = typeText(m, "@nobody")
	m, cmd = press(m, kEnter)
	m = feed(m, cmd())
	if !strings.Contains(m.View(), "not found") || m.ov != ovNewChat || len(m.st.Contacts) != 1 {
		t.Fatal("unknown name must show not found and stay in New Chat")
	}
}

func TestTUISendStates(t *testing.T) {
	m := testTUI(t)
	friend := peerKey(t)
	m.st.addContact(friend, "Anna")
	var sentTo, sentText string
	fail := false
	m = feed(m, relayMsg{status: "online", send: func(p, s, _ string) error {
		sentTo, sentText = p, s
		if fail {
			return errors.New("relay timeout")
		}
		return nil
	}, ping: func() error { return nil }})
	m, _ = press(m, kDown, kDown, kEnter)
	m = typeText(m, "hello there")
	m, cmd := press(m, kEnter)
	msgs := m.st.chat(friend)
	if len(msgs) != 1 || msgs[0].State != statePending || !msgs[0].Mine || m.input.Value() != "" {
		t.Fatalf("after Enter: %+v input %q", msgs, m.input.Value())
	}
	if !strings.Contains(m.View(), "◷") {
		t.Fatal("pending message lacks the clock")
	}
	m = feed(m, cmd())
	if sentTo != friend || sentText != "hello there" || m.st.chat(friend)[0].State != stateSent {
		t.Fatalf("send(%s, %q) state %s", sentTo, sentText, m.st.chat(friend)[0].State)
	}
	if !strings.Contains(m.View(), "15:04 ✓") { // accepted by the relay: one tick at once, as the app
		t.Fatal("sent message lacks time and tick")
	}
	fail = true
	m = typeText(m, "second")
	m, cmd = press(m, kEnter)
	m = feed(m, cmd())
	if m.st.chat(friend)[1].State != stateFailed || !strings.Contains(m.View(), "not sent") {
		t.Fatal("a failed send must say so")
	}
	m, _ = press(m, kEnter) // empty input sends nothing
	if len(m.st.chat(friend)) != 2 {
		t.Fatal("empty input was sent")
	}
}

func TestTUIOfflineSendQueues(t *testing.T) {
	m := testTUI(t)
	m, _ = press(m, kEnter)
	m = typeText(m, "note")
	m, cmd := press(m, kEnter)
	if cmd != nil || m.st.chat(m.me)[0].State != statePending || !strings.Contains(m.View(), "◷") {
		t.Fatal("without the relay a message must queue as pending, sent on connect")
	}
}

func TestTUIIncomingUnread(t *testing.T) {
	m := testTUI(t)
	stranger := peerKey(t)
	m = feed(m, incomingMsg{from: stranger, text: "hi from far away", at: m.now()})
	if m.current() != m.me {
		t.Fatal("an incoming message moved the selection")
	}
	if m.st.contact(stranger) == nil || m.st.Unread[stranger] != 1 {
		t.Fatalf("contacts %+v unread %v", m.st.Contacts, m.st.Unread)
	}
	v := m.View()
	if !strings.Contains(v, shortKey(stranger)) || !strings.Contains(v, "hi from far away") || !strings.Contains(v, " 1 ") {
		t.Fatal("list row lacks key, preview or unread count")
	}
	m, _ = press(m, kDown, kDown)
	if m.st.Unread[stranger] != 0 || !strings.Contains(m.View(), "hi from far away") {
		t.Fatal("opening the chat must clear unread and show the message")
	}
	m = feed(m, incomingMsg{from: stranger, text: "again", at: m.now()})
	if m.st.Unread[stranger] != 0 {
		t.Fatal("a message into the open chat is not unread")
	}
}

func TestTUIOverlays(t *testing.T) {
	m := testTUI(t)
	var copied string
	m.copy = func(s string) error { copied = s; return nil }
	m, _ = press(m, kCtrlP)
	if v := m.View(); !strings.Contains(v, "Public key") || !strings.Contains(v, middle(m.me, 10, 8)) {
		t.Fatal("profile lacks my full key")
	}
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	if copied != m.me || !strings.Contains(m.View(), "copied") {
		t.Fatal("c must copy my key")
	}
	m, _ = press(m, kEsc, kHelp)
	if m.ov != ovHelp || !strings.Contains(m.View(), "new chat: paste a public key") {
		t.Fatal("? must open help")
	}
	m, _ = press(m, kEsc)
	if m.ov != ovNone {
		t.Fatal("Esc must close help")
	}
	m, _ = press(m, kTab, kHelp) // in the input '?' is text
	if m.ov != ovNone || m.input.Value() != "?" {
		t.Fatal("'?' in the input must be typed, not open help")
	}
	m, _ = press(m, kEsc, kUp)
	if m.focus != focusList {
		t.Fatal("Esc must go back to the list")
	}
	_, cmd := press(m, tea.KeyMsg{Type: tea.KeyCtrlC})
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("Ctrl+C must quit")
	}
}

func TestTUIPresenceAndRelayStatus(t *testing.T) {
	m := testTUI(t)
	friend := peerKey(t)
	m.st.addContact(friend, "Anna")
	if !strings.Contains(m.View(), "connecting") {
		t.Fatal("header must show the relay connecting")
	}
	m = feed(m, relayMsg{status: "online", send: func(string, string, string) error { return nil }, ping: func() error { return nil }})
	m = feed(m, presenceMsg{key: friend, online: true})
	m, _ = press(m, kDown, kDown)
	v := m.View()
	if !strings.Contains(v, "relay online") || !strings.Contains(v, "● Anna") || !strings.Contains(v, "online") {
		t.Fatal("relay status or online dot missing")
	}
	m = feed(m, relayMsg{status: "offline: no route"})
	if !strings.Contains(m.View(), "offline: no route") {
		t.Fatal("relay error not shown")
	}
}

// The view must fill the terminal exactly: one extra line scrolls the header off a real screen.
func TestTUIViewFitsTerminal(t *testing.T) {
	for _, size := range [][2]int{{120, 36}, {80, 24}, {60, 16}, {200, 50}} {
		m := testTUI(t)
		m.w, m.h = size[0], size[1]
		for _, step := range []func(tuiModel) tuiModel{
			func(m tuiModel) tuiModel { return m }, // empty, first start
			func(m tuiModel) tuiModel {
				return feed(m, incomingMsg{from: peerKey(t), text: strings.Repeat("long words without end ", 40), at: m.now()})
			},
			func(m tuiModel) tuiModel { m, _ = press(m, kCtrlN); return m },
			func(m tuiModel) tuiModel { m, _ = press(m, kEsc, kCtrlP); return m },
			func(m tuiModel) tuiModel { m, _ = press(m, kEsc, kHelp); return m },
		} {
			m = step(m)
			ls := strings.Split(m.View(), "\n")
			if len(ls) != m.h {
				t.Fatalf("%dx%d: %d lines", m.w, m.h, len(ls))
			}
			for _, l := range ls {
				if w := lipgloss.Width(l); w > m.w {
					t.Fatalf("%dx%d: line %d cells wide: %q", m.w, m.h, w, l)
				}
			}
		}
	}
}

func TestTUIPresenceSubscribe(t *testing.T) {
	defer func(d time.Duration) { pingEvery = d }(pingEvery)
	pingEvery = time.Millisecond
	m := testTUI(t)
	anna, bob := peerKey(t), peerKey(t)
	m.st.addContact(anna, "Anna")
	var asked [][]string
	watch := func(keys []string) (map[string]presenceStatus, error) {
		asked = append(asked, keys)
		return map[string]presenceStatus{anna: {online: true}}, nil
	}
	x, cmd := m.Update(relayMsg{status: "online", send: func(string, string, string) error { return nil }, ping: func() error { return nil }, watch: watch})
	m = x.(tuiModel)
	for _, msg := range cmd().(tea.BatchMsg) { // the ping tick and the subscribe
		if r := msg(); r != nil {
			if snap, ok := r.(presenceSnapshot); ok {
				m = feed(m, snap)
			}
		}
	}
	if len(asked) != 1 || len(asked[0]) != 1 || asked[0][0] != anna || !m.online[anna] {
		t.Fatalf("connect must subscribe the contacts (not me): asked %v online %v", asked, m.online)
	}
	x, cmd = m.Update(incomingMsg{from: bob, text: "hi", at: m.now()})
	m = feed(x.(tuiModel), cmd())
	if len(asked) != 2 || len(asked[1]) != 2 {
		t.Fatalf("a new chat must re-subscribe the whole list: %v", asked)
	}
	m = feed(m, presenceMsg{key: anna, online: false})
	if m.online[anna] || strings.Contains(m.View(), "● Anna") {
		t.Fatal("a pushed offline update must clear the dot")
	}
	x, cmd = m.Update(relayMsg{status: "online", send: m.send, ping: m.ping, watch: watch})
	if _, isBatch := cmd().(tea.BatchMsg); isBatch {
		t.Fatal("staying online must not re-subscribe on every ping")
	}
}

// A chat reopened after a restart shows what the store holds, both directions, in order.
func TestTUIOpenChatShowsStoredMessages(t *testing.T) {
	m := testTUI(t)
	friend := peerKey(t)
	m.st.addContact(friend, "agent-b")
	m.st.Messages = append(m.st.Messages,
		storedMsg{ID: "1", Peer: friend, Mine: true, Text: "first from me", At: m.now().Unix() - 60, State: stateSent},
		storedMsg{ID: "2", Peer: friend, Text: "answer from agent-b", At: m.now().Unix() - 30})
	if err := m.st.save(); err != nil {
		t.Fatal(err)
	}
	st, err := loadStore(m.st.path)
	if err != nil {
		t.Fatal(err)
	}
	r := newTUI(st, m.me, defaultRelayKey)
	r.w, r.h, r.now = 80, 24, m.now
	r, _ = press(r, kDown, kDown, kEnter)
	v := r.View()
	i, j := strings.Index(v, "first from me"), strings.LastIndex(v, "answer from agent-b") // the list row also previews the last one
	if i < 0 || j < 0 || i > j {
		t.Fatalf("open chat must show both stored messages in order:\n%s", v)
	}
}
