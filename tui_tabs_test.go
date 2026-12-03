package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/xssnick/tonutils-go/tl"
)

func alt(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}, Alt: true} }
func rn(r rune) tea.KeyMsg  { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

func TestTabsSwitchAndRender(t *testing.T) {
	m := testTUI(t)
	m.st.addContact(strings.Repeat("ab", 32), "Anna")
	m.st.Unread[strings.Repeat("ab", 32)] = 3
	if m.activeTab() != tabChats || !strings.Contains(m.View(), "2 Chats (3)") {
		t.Fatalf("starts on Chats with the unread count:\n%s", m.View())
	}
	for _, c := range []struct {
		key  tea.KeyMsg
		want tabID
		text string
	}{
		{rn('1'), tabContacts, "Anna"},
		{rn('3'), tabAI, "AI Chat"},
		{alt('5'), tabProfile, "Public key"},
		{rn('2'), tabChats, "Saved Messages"},
		{alt('1'), tabContacts, "Enter open the chat"},
		{tea.KeyMsg{Type: tea.KeyCtrlRight}, tabChats, "Saved Messages"},
		{tea.KeyMsg{Type: tea.KeyCtrlLeft}, tabContacts, "Anna"},
	} {
		m, _ = press(m, c.key)
		if m.activeTab() != c.want || !strings.Contains(m.View(), c.text) {
			t.Fatalf("after %v: tab %d, want %d with %q:\n%s", c.key, m.activeTab(), c.want, c.text, m.View())
		}
		t.Logf("tab %s:\n%s", tabNames[c.want], m.View())
	}
	// Wallet tab with no wallet: a full-screen reason, Esc goes back to Chats.
	m, _ = press(m, rn('4'))
	if m.activeTab() != tabWallet || !strings.Contains(m.View(), "wallet is not available") {
		t.Fatalf("no wallet: tab %d\n%s", m.activeTab(), m.View())
	}
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.activeTab() != tabChats {
		t.Fatal("Esc on the Wallet tab goes back to Chats")
	}
}

// Wallet and Profile fill the body like Chats, at every size the terminal test uses, with a wallet and without.
func TestWalletProfileTabsFitTerminal(t *testing.T) {
	m, _, _, _, _ := walletTUI(t)
	for _, size := range [][2]int{{60, 16}, {80, 24}, {120, 36}} {
		m.w, m.h = size[0], size[1]
		for _, k := range []tea.KeyMsg{{Type: tea.KeyCtrlW}, {Type: tea.KeyCtrlP}} {
			m, _ = press(m, k)
			lines := strings.Split(m.View(), "\n")
			if len(lines) != m.h {
				t.Fatalf("%dx%d tab %d: %d lines", size[0], size[1], m.activeTab(), len(lines))
			}
			for _, l := range lines {
				if lipgloss.Width(l) > m.w {
					t.Fatalf("%dx%d tab %d: line %d wide: %q", size[0], size[1], m.activeTab(), lipgloss.Width(l), l)
				}
			}
		}
	}
	m.w, m.h = 120, 36
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyCtrlW})
	if v := m.View(); !strings.Contains(v, "💎") || !strings.Contains(v, "Address") || !strings.Contains(v, "5 Profile") {
		t.Fatalf("wallet tab:\n%s", v)
	}
	t.Logf("wallet tab:\n%s", m.View())
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyCtrlP})
	if m.activeTab() != tabProfile {
		t.Fatal("Ctrl+P switches to Profile")
	}
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.activeTab() != tabChats {
		t.Fatal("Esc on Profile goes back to Chats")
	}
}

func TestTabDigitTypesInInput(t *testing.T) {
	m := testTUI(t)
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyTab}) // focus the input
	m = typeText(m, "12")
	if m.activeTab() != tabChats || m.input.Value() != "12" {
		t.Fatalf("digits in the input are text: tab %d, input %q", m.activeTab(), m.input.Value())
	}
	m, _ = press(m, alt('1'))
	if m.activeTab() != tabContacts {
		t.Fatal("alt+1 switches even with the cursor in the input")
	}
}

func TestContactsOpenChat(t *testing.T) {
	m := testTUI(t)
	a, b := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	m.st.addContact(a, "Anna")
	m.st.addContact(b, "Boris")
	m, _ = press(m, rn('1'), tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyEnter})
	if m.activeTab() != tabChats || m.current() != b || m.focus != focusInput {
		t.Fatalf("Enter on Boris: tab %d current %s focus %d", m.activeTab(), m.current(), m.focus)
	}
}

func TestAITabShowsOneChat(t *testing.T) {
	m := testTUI(t)
	m, _ = press(m, rn('3'))
	if !isAIPeer(m.current()) || m.focus != focusInput {
		t.Fatalf("AI tab opens the AI chat: %s focus %d", m.current(), m.focus)
	}
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyEsc}, tea.KeyMsg{Type: tea.KeyDown})
	if !isAIPeer(m.current()) {
		t.Fatal("arrows must not leave the AI chats on their tab")
	}
}

// ---- username ----

func usernameRelayTUI(t *testing.T, taken map[string]string) (tuiModel, ed25519.PublicKey) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	f := &fakeRelay{respond: func(q, r tl.Serializable) error {
		if _, err := tl.Serialize(q, true); err != nil {
			t.Fatalf("%T does not serialize: %v", q, err)
		}
		switch req := q.(type) {
		case SetUsernameRequest:
			resp := SetUsernameResponse{Success: true}
			if o, ok := taken[req.Username]; ok && o != req.OwnerPubKey {
				resp = SetUsernameResponse{Message: "Username is already taken"}
			} else {
				taken[req.Username] = req.OwnerPubKey
			}
			*r.(*SetUsernameResponse) = resp
		case GetUserInfoRequest:
			js := []byte(`{}`)
			for n, k := range taken {
				if k == req.OwnerPubKey {
					js, _ = json.Marshal(User{PubKey: k, Username: n})
				}
			}
			*r.(*GetUserInfoResponse) = GetUserInfoResponse{Success: true, UserInfo: string(js)}
		default:
			t.Fatalf("unexpected %T", q)
		}
		return nil
	}}
	c := &ClientRelay{publicKey: pub, rldp: f}
	m := testTUI(t)
	m.myName, m.setName = c.MyUsername, c.SetUsername
	return m, pub
}

// drive runs the Cmd a key returned and feeds its message back.
func drive(m tuiModel, cmd tea.Cmd) tuiModel {
	if cmd != nil {
		m = feed(m, cmd())
	}
	return m
}

func TestProfileSetUsername(t *testing.T) {
	taken := map[string]string{"bob_the": "someone-else"}
	m, pub := usernameRelayTUI(t, taken)
	m, cmd := press(m, alt('5'))
	m = drive(m, cmd)
	if !strings.Contains(m.View(), "no username") {
		t.Fatalf("no username yet:\n%s", m.View())
	}
	m, _ = press(m, rn('u'))
	// invalid: too short, .ton, bad characters: refused before the wire
	for _, bad := range []string{"abc", "alice.ton", "al ice!"} {
		m.nameIn.SetValue(bad)
		var cmd tea.Cmd
		m, cmd = press(m, tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil || m.nameErr == "" || !m.nameEdit {
			t.Fatalf("%q must be refused locally: cmd=%v err=%q", bad, cmd != nil, m.nameErr)
		}
	}
	// taken: the relay's text shows, the editor stays open
	m.nameIn.SetValue("@Bob_The")
	m, cmd = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = drive(m, cmd)
	if !m.nameEdit || !strings.Contains(m.nameErr, "already taken") || !strings.Contains(m.View(), "already taken") {
		t.Fatalf("taken: edit=%v err=%q", m.nameEdit, m.nameErr)
	}
	// happy path
	m.nameIn.SetValue("Alice_01")
	m, cmd = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = drive(m, cmd)
	if m.nameEdit || m.username != "alice_01" || taken["alice_01"] != publicKeyToHex(pub) || !strings.Contains(ansi.Strip(m.View()), "@alice_01") {
		t.Fatalf("saved: edit=%v username=%q relay=%v", m.nameEdit, m.username, taken)
	}
	// reopening reads it back from the relay
	m.username = ""
	m, cmd = press(m, tea.KeyMsg{Type: tea.KeyEsc}, tea.KeyMsg{Type: tea.KeyCtrlP})
	m = drive(m, cmd)
	if m.username != "alice_01" {
		t.Fatalf("MyUsername read back %q", m.username)
	}
}

func TestCheckOwnUsername(t *testing.T) {
	for in, want := range map[string]string{"@Alice": "alice", " bob_1 ": "bob_1", "": "", "a.b-c_d": "a.b-c_d"} {
		if got, err := checkOwnUsername(in); err != nil || got != want {
			t.Errorf("%q = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"abc", strings.Repeat("a", 33), "x.ton", "ab cd", "ярослав"} {
		if _, err := checkOwnUsername(in); err == nil {
			t.Errorf("%q must be refused", in)
		}
	}
}

func TestBigBalance(t *testing.T) {
	big := bigBalance("1.25", 60, 20)
	if len(big) != 8 || !strings.Contains(big[2], "█") || lipgloss.Width(big[2]) > 60 {
		t.Fatalf("big balance: %q", big)
	}
	if one := bigBalance("1.25", 20, 20); len(one) != 1 || !strings.Contains(one[0], "💎 1.25 TON") {
		t.Fatalf("narrow falls back to one line: %q", one)
	}
	if one := bigBalance("1.25", 80, 10); len(one) != 1 {
		t.Fatal("short screen falls back to one line")
	}
}

func TestWalletProfileRender80(t *testing.T) {
	m, _, _, _, _ := walletTUI(t)
	m.w, m.h = 80, 24
	m, cmd := press(m, tea.KeyMsg{Type: tea.KeyCtrlW})
	m = feed(m, cmd())
	t.Logf("wallet 80x24:\n%s", ansi.Strip(m.View()))
	m.username = "alice_01"
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyCtrlP})
	t.Logf("profile 80x24:\n%s", ansi.Strip(m.View()))
}
