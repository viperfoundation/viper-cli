package main

// Tabs: Contacts, Chats, AI Chat, Wallet, Profile, Settings. Chats is the original two-pane screen; AI Chat is a conversation list and the open
// conversation, the same two panes; Wallet and Profile are the existing windows (Ctrl+W, Ctrl+P), so the bar follows m.ov for those two.
// Switching: alt+1..6 and Ctrl+←/→ everywhere; plain 1..6 where no text is typed (chat list, Contacts, Profile, Wallet menu).

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type tabID int

const (
	tabContacts tabID = iota
	tabChats
	tabAI
	tabWallet
	tabProfile
	tabSettings
	tabMarket
	tabBot
	tabCount
)

var tabNames = [tabCount]string{"Contacts", "Chats", "AI Chat", "Wallet", "Profile", "Settings", "Market", "Bot"}

type myNameMsg struct {
	name string
	err  error
}
type setNameMsg struct {
	name string
	err  error
}

func (m tuiModel) activeTab() tabID {
	return m.tab
}

// gotoTab leaves any window and opens tab t.
func (m *tuiModel) gotoTab(t tabID) tea.Cmd {
	m.ov, m.nameEdit = ovNone, false
	switch t {
	case tabContacts, tabChats:
		m.tab = t
		m.focusTo(focusList)
	case tabAI:
		m.tab = tabAI
		if len(m.st.AIConvs) == 0 {
			m.newAIConv()
		}
		m.selectRow(m.aiSel)
		m.focusTo(focusInput)
	case tabWallet:
		m.focusTo(focusList)
		return m.openWallet()
	case tabProfile:
		return m.openProfile()
	case tabSettings:
		m.tab = tabSettings
		m.focusTo(focusList)
	case tabMarket:
		m.focusTo(focusList)
		return m.openMarket()
	case tabBot:
		m.focusTo(focusList)
		return m.openBot()
	}
	return nil
}

// openProfile shows the Profile window and asks the relay for my current username.
func (m *tuiModel) openProfile() tea.Cmd {
	m.tab, m.ov, m.nameEdit = tabProfile, ovNone, false
	m.focusTo(focusList)
	if m.myName == nil {
		return nil
	}
	f := m.myName
	return func() tea.Msg { n, err := f(); return myNameMsg{n, err} }
}

// tabKey handles the tab-switching keys; ok = consumed.
func (m tuiModel) tabKey(k tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	s := k.String()
	to := tabID(-1)
	switch {
	case strings.HasPrefix(s, "alt+") && len(s) == 5 && s[4] >= '1' && s[4] < '1'+byte(tabCount):
		to = tabID(s[4] - '1')
	case s == "ctrl+right":
		to = (m.activeTab() + 1) % tabCount
	case s == "ctrl+left":
		to = (m.activeTab() + tabCount - 1) % tabCount
	case len(s) == 1 && s[0] >= '1' && s[0] < '1'+byte(tabCount) && m.noTyping():
		to = tabID(s[0] - '1')
	}
	if to < 0 {
		return m, nil, false
	}
	cmd := m.gotoTab(to)
	return m, cmd, true
}

// noTyping: no text field has the cursor, so a digit is a tab key.
func (m tuiModel) noTyping() bool {
	if m.ov != ovNone || m.rmPeer != "" {
		return false
	}
	switch m.tab {
	case tabProfile:
		return !m.nameEdit
	case tabWallet:
		return m.wal.state == wsMain
	case tabMarket:
		return m.mkt.state == mkList
	case tabBot:
		return m.bot.confirm == nil
	}
	return m.focus == focusList
}

// profileKey: the Profile window. u edits my username.
func (m tuiModel) profileKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.nameEdit {
		switch k.String() {
		case "esc":
			m.nameEdit = false
		case "enter":
			name, err := checkOwnUsername(m.nameIn.Value())
			if err != nil {
				m.nameErr = err.Error()
				return m, nil
			}
			if m.setName == nil {
				m.nameErr = "not connected to the relay"
				return m, nil
			}
			f := m.setName
			m.nameErr, m.namePending = "", true
			return m, func() tea.Msg { return setNameMsg{name, f(name)} }
		default:
			m.nameErr = ""
			var cmd tea.Cmd
			m.nameIn, cmd = m.nameIn.Update(k)
			return m, cmd
		}
		return m, nil
	}
	switch k.String() {
	case "esc", "q":
		m.tab = tabChats
	case "u":
		m.nameEdit, m.nameErr = true, ""
		m.nameIn.SetValue(m.username)
		m.nameIn.CursorEnd()
		m.nameIn.Focus()
	case "w":
		cmd := m.openWallet()
		return m, cmd
	case "enter", "c":
		if err := m.copy(m.me); err != nil {
			m.flash = tr("copy failed; select the key with the mouse")
		} else {
			m.flash = tr("Your public key is copied")
		}
	}
	return m, nil
}

// nameMsgs applies the answers of the username calls.
func (m tuiModel) nameMsgs(msg tea.Msg) (tea.Model, bool) {
	switch msg := msg.(type) {
	case myNameMsg:
		if msg.err == nil {
			m.username = msg.name
		}
	case setNameMsg:
		m.namePending = false
		if msg.err != nil {
			m.nameErr = msg.err.Error()
		} else {
			m.username, m.nameEdit, m.nameErr = msg.name, false, ""
			m.flash = tr("Username saved")
			if msg.name == "" {
				m.flash = tr("Username removed")
			}
		}
	default:
		return m, false
	}
	return m, true
}

func (m tuiModel) tabBar(w int) string {
	unread := 0
	for _, n := range m.st.Unread {
		unread += n
	}
	cur := m.activeTab()
	var parts []string
	x := 1
	for i, n := range tabNames {
		l := fmt.Sprintf(" %d %s", i+1, tr(n))
		if tabID(i) == tabChats && unread > 0 {
			l += fmt.Sprintf(" (%d)", unread)
		}
		l += " "
		m.hits.add("tab", "", i, x, 1, lipgloss.Width(l), 1)
		x += lipgloss.Width(l) + 1
		if tabID(i) == cur {
			parts = append(parts, lipgloss.NewStyle().Foreground(lipgloss.Color("#000000")).Background(accent).Bold(true).Render(l))
		} else {
			parts = append(parts, dim.Render(l))
		}
	}
	return ansi.Truncate(" "+strings.Join(parts, " "), w, "")
}

// contactList: the people I named (not the ones who only wrote first).
func (m tuiModel) contactList() []contact {
	var cs []contact
	for _, c := range m.st.Contacts {
		if !c.Auto && c.Key != m.me {
			cs = append(cs, c)
		}
	}
	return cs
}

func (m tuiModel) contactsKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	cs := m.contactList()
	switch k.String() {
	case "up":
		m.csel = max(0, m.csel-1)
	case "down":
		m.csel = max(0, min(m.csel+1, len(cs)-1))
	case "enter", "right":
		if m.csel < len(cs) {
			m.tab = tabChats
			m.selectRow(indexOf(m.rows(), cs[m.csel].Key))
			m.focusTo(focusInput)
		}
	case "?":
		m.ov = ovHelp
	}
	return m, nil
}

func (m tuiModel) contactsView(w, h int) string {
	cs := m.contactList()
	var ls []string
	for i, c := range cs {
		dot := "  "
		if m.online[c.Key] {
			dot = green.Render("● ")
		}
		name := c.Name
		if name == "" {
			name = "(no name)"
		}
		l := spread(dot+bold.Render(name), dim.Render(c.Key), w-2)
		m.hits.add("contact", "", i, 1, bodyTop+1+i, w-2, 1)
		if i == m.csel {
			l = selStyle.Width(w - 2).Render(ansi.Strip(l))
		}
		ls = append(ls, l)
	}
	if len(cs) == 0 {
		ls = append(ls, dim.Render(tr(" No contacts yet. Ctrl+N: paste a public key or @username and name the person.")))
	}
	for len(ls) < h-3 {
		ls = append(ls, "")
	}
	ls = append(ls[:min(len(ls), h-3)], dim.Render(tr(" ↑↓ select · Enter open the chat · Ctrl+N add a contact")))
	return fullPane(w, h, strings.Join(ls, "\n"))
}

// fullPane is one pane over the whole body (pane's right tees are for the list/chat shared line).
func fullPane(w, h int, content string) string {
	return strings.NewReplacer("┬", "╮", "┴", "╯").Replace(pane(w, h, true, false, content))
}

// centerTab puts the lines (a "\n" inside one is several lines) in the middle of a full pane, each line centred.
func centerTab(w, h int, lines ...string) string {
	var out []string
	for _, l := range strings.Split(strings.Join(lines, "\n"), "\n") {
		out = append(out, strings.Repeat(" ", max(0, (w-2-lipgloss.Width(l))/2))+l)
	}
	if top := (h - 2 - len(out)) / 2; top > 0 {
		out = append(make([]string, top), out...)
	}
	return fullPane(w, h, strings.Join(out, "\n"))
}

// block pads lines to one width so centerTab centres them as an aligned group.
func block(lines ...string) string {
	w := 0
	for _, l := range lines {
		w = max(w, lipgloss.Width(l))
	}
	for i, l := range lines {
		lines[i] = l + strings.Repeat(" ", w-lipgloss.Width(l))
	}
	return strings.Join(lines, "\n")
}

// middle shortens s to its first a and last b characters.
func middle(s string, a, b int) string {
	if len(s) <= a+b+1 {
		return s
	}
	return s[:a] + "…" + s[len(s)-b:]
}

// bigFont: 3x5 block glyphs for the balance.
var bigFont = map[rune][5]string{
	'0': {"███", "█ █", "█ █", "█ █", "███"}, '1': {" █ ", "██ ", " █ ", " █ ", "███"},
	'2': {"███", "  █", "███", "█  ", "███"}, '3': {"███", "  █", "███", "  █", "███"},
	'4': {"█ █", "█ █", "███", "  █", "  █"}, '5': {"███", "█  ", "███", "  █", "███"},
	'6': {"███", "█  ", "███", "█ █", "███"}, '7': {"███", "  █", "  █", "  █", "  █"},
	'8': {"███", "█ █", "███", "█ █", "███"}, '9': {"███", "█ █", "███", "  █", "███"},
	'.': {" ", " ", " ", " ", "█"}, ',': {" ", " ", " ", " ", "█"}, ' ': {"  ", "  ", "  ", "  ", "  "},
	'T': {"███", " █ ", " █ ", " █ ", " █ "}, 'O': {"███", "█ █", "█ █", "█ █", "███"}, 'N': {"█ █", "███", "███", "███", "█ █"},
}

// bigBalance renders "<bal> TON" in block digits under a 💎 when it fits maxW columns and maxH rows, else as one bold line.
func bigBalance(bal string, maxW, maxH int) []string {
	text := bal + " TON"
	var rows [5]string
	for i, r := range text {
		g, ok := bigFont[r]
		if !ok {
			g = bigFont[' ']
		}
		for j := range rows {
			if i > 0 {
				rows[j] += " "
			}
			rows[j] += g[j]
		}
	}
	if lipgloss.Width(rows[0]) > maxW || maxH < 17 {
		return []string{bold.Render("💎 " + text)}
	}
	out := []string{"💎", ""}
	for _, r := range rows {
		out = append(out, green.Bold(true).Render(r))
	}
	return append(out, "")
}

// fullTab is a full-screen tab body: a title, then the lines.
func fullTab(w, h int, title string, lines ...string) string {
	return fullPane(w, h, " "+lipgloss.NewStyle().Foreground(accent).Bold(true).Render(title)+"\n\n "+strings.Join(lines, "\n "))
}
