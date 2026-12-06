package main

// Message selection in the open chat, like tapping a bubble in the app: ↑ on an empty input (or Ctrl+↑) selects the
// last message, Enter or Space opens its action menu (Reply, Reactions, Copy, Forward, Edit, Select, Select up to this
// message, Delete for me), in the app's order. Multi-select: Space toggles, c copies, d deletes, Esc exits.

import (
	"encoding/hex"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// msgSel is the message selection of the open chat (zero = off). Reply and edit outlive a selection.
type msgSel struct {
	on      bool            // selection mode: ↑ ↓ move between the messages of peer
	peer    string          // the chat the selection belongs to
	idx     int             // the selected message, an index into the chat
	menu    bool            // the action menu of idx is open
	menuSel int             // the highlighted menu item
	multi   bool            // multi-select (Select / Select up to this message)
	picked  map[string]bool // message ids chosen in multi-select
	forward bool            // the chat picker for Forward is open
	pickSel int             // the highlighted chat in the picker
	confirm bool            // y deletes delIDs for me
	delIDs  []string
	replyTo string // id of the message a reply is written to ("" = none)
	editing string // id of the message being edited ("" = none)
}

// exit leaves selection, its menu, multi-select and the pickers; a pending reply or edit stays.
func (s *msgSel) exit() {
	s.on, s.menu, s.multi, s.forward, s.confirm = false, false, false, false, false
	s.picked, s.delIDs = nil, nil
}

type menuItem struct{ label, key string }

// selMenuItems: the app's order; Edit only on my own message.
func selMenuItems(msg storedMsg) []menuItem {
	items := append(mediaMenuItems(msg), menuItem{"Reply", "r"}, menuItem{"Reactions", "a"}, menuItem{"Copy", "c"}, menuItem{"Forward", "f"})
	if msg.Mine && msg.Media == nil {
		items = append(items, menuItem{"Edit", "e"})
	}
	return append(items, menuItem{"Select", "s"}, menuItem{"Select up to this message", "u"}, menuItem{"Delete for me", "d"})
}

// selOn: the selection belongs to the chat on screen.
func (m tuiModel) selOn() bool { return m.msel.on && m.msel.peer == m.current() }

// selKey takes the keys of selection, its menu, the forward picker and the delete question; handled=false lets key() go on.
func (m tuiModel) selKey(k tea.KeyMsg) (tuiModel, tea.Cmd, bool) {
	s := k.String()
	if m.ov != ovNone {
		return m, nil, false
	}
	if m.msel.on && (!m.selOn() || len(m.st.chat(m.current())) == 0) { // the chat changed under the selection
		m.msel.exit()
	}
	if m.msel.on {
		m.msel.idx = min(m.msel.idx, len(m.st.chat(m.current()))-1)
	}
	switch {
	case m.msel.confirm:
		m.msel.confirm = false
		if s == "y" {
			m.deleteFor(m.msel.delIDs)
		} else {
			m.flash = tr("Kept")
		}
		return m, nil, true
	case m.msel.forward:
		return m.forwardKey(s)
	case m.msel.menu:
		return m.menuKey(s)
	case m.msel.on:
		return m.selectKey(s)
	}
	if m.focus != focusInput {
		return m, nil, false
	}
	if s == "esc" && (m.msel.replyTo != "" || m.msel.editing != "") {
		m.msel.replyTo, m.msel.editing = "", ""
		m.input.SetValue("")
		m.flash = tr("Cancelled")
		return m, nil, true
	}
	if msgs := m.st.chat(m.current()); len(msgs) > 0 && (s == "ctrl+up" || (s == "up" && m.input.Value() == "")) {
		m.msel.on, m.msel.peer, m.msel.idx = true, m.current(), len(msgs)-1
		return m, nil, true
	}
	return m, nil, false
}

// selectKey: the keys while messages are selected (no menu open).
func (m tuiModel) selectKey(s string) (tuiModel, tea.Cmd, bool) {
	msgs := m.st.chat(m.current())
	switch s {
	case "up":
		m.msel.idx = max(0, m.msel.idx-1)
	case "down":
		m.msel.idx = min(len(msgs)-1, m.msel.idx+1)
	case "esc":
		m.msel.exit()
		m.focusTo(focusInput)
	case "enter", " ":
		if m.msel.multi {
			m.toggle(msgs[m.msel.idx].ID)
		} else if s == "enter" && msgs[m.msel.idx].Media != nil { // Enter plays, Space opens the menu
			m.msel.exit()
			m.focusTo(focusInput)
			nm, cmd := m.mediaOpen(msgs[m.msel.idx])
			return nm, cmd, true
		} else {
			m.msel.menu, m.msel.menuSel = true, 0
		}
	case "c":
		if m.msel.multi {
			var texts []string
			for _, msg := range m.pickedMsgs() {
				texts = append(texts, msg.Text)
			}
			if len(texts) == 0 {
				m.flash = tr("Select messages first: Space")
			} else {
				m.copyText(strings.Join(texts, "\n"))
			}
		}
	case "d":
		if m.msel.multi {
			m.askDelete(idsOf(m.pickedMsgs()))
		}
	case "f":
		if m.msel.multi {
			if len(m.pickedMsgs()) == 0 {
				m.flash = tr("Select messages first: Space")
			} else {
				m.msel.forward, m.msel.pickSel = true, 0
			}
		}
	}
	return m, nil, true
}

// menuKey: ↑ ↓ and Enter choose, Esc closes, a first letter runs that item.
func (m tuiModel) menuKey(s string) (tuiModel, tea.Cmd, bool) {
	items := selMenuItems(m.st.chat(m.current())[m.msel.idx])
	switch s {
	case "esc":
		m.msel.menu = false
		return m, nil, true
	case "up":
		m.msel.menuSel = max(0, m.msel.menuSel-1)
		return m, nil, true
	case "down":
		m.msel.menuSel = min(len(items)-1, m.msel.menuSel+1)
		return m, nil, true
	case "enter":
		s = items[m.msel.menuSel].key
	}
	for _, it := range items {
		if it.key == s {
			m.msel.menu = false
			m2, cmd := m.act(s)
			return m2, cmd, true
		}
	}
	return m, nil, true
}

// act runs one menu item on the selected message.
func (m tuiModel) act(key string) (tuiModel, tea.Cmd) {
	msg := m.st.chat(m.current())[m.msel.idx]
	switch key {
	case "p", "t", "i":
		m.msel.exit()
		m.focusTo(focusInput)
		return m.mediaAct(key, msg)
	case "r":
		m.msel.replyTo = msg.ID
		m.msel.exit()
		m.focusTo(focusInput)
	case "a":
		m.openReactions(msg.ID)
	case "c":
		m.copyText(msg.Text)
	case "f":
		m.msel.forward, m.msel.pickSel = true, 0
	case "e":
		m.msel.editing = msg.ID
		m.msel.exit()
		m.input.SetValue(msg.Text)
		m.input.CursorEnd()
		m.focusTo(focusInput)
	case "s":
		m.msel.multi, m.msel.picked = true, map[string]bool{msg.ID: true}
	case "u":
		m.msel.multi, m.msel.picked = true, map[string]bool{}
		for _, x := range m.st.chat(m.current())[:m.msel.idx+1] {
			m.msel.picked[x.ID] = true
		}
	case "d":
		m.askDelete([]string{msg.ID})
	}
	return m, nil
}

// forwardKey: the chat picker; Enter sends the text to the chosen chat and leaves the open chat as it was.
func (m tuiModel) forwardKey(s string) (tuiModel, tea.Cmd, bool) {
	rows := m.forwardTargets()
	switch s {
	case "esc":
		m.msel.forward = false
	case "up":
		m.msel.pickSel = max(0, m.msel.pickSel-1)
	case "down":
		m.msel.pickSel = min(len(rows)-1, m.msel.pickSel+1)
	case "enter":
		src := m.current()
		msgs := []storedMsg{m.st.chat(src)[m.msel.idx]}
		if m.msel.multi { // every picked message, in chat order
			msgs = m.pickedMsgs()
		}
		texts := forwardTexts(src, m.name(src), msgs) // forward.go: the app's "Forwarded from" header
		if len(texts) == 0 {
			m.flash = tr("Nothing to forward")
			return m, nil, true
		}
		var cmds []tea.Cmd
		for _, t := range texts {
			cmds = append(cmds, m.queue(rows[m.msel.pickSel], t))
		}
		m.msel.exit()
		m.focusTo(focusInput)
		m.flash = tr("Forwarded")
		if len(texts) > 1 {
			m.flash = fmt.Sprintf("Forwarded %d messages", len(texts))
		}
		return m, tea.Sequence(cmds...), true
	}
	return m, nil, true
}

// selSend: Enter while replying sends the quoted form, Enter while editing replaces the text here; ok=false sends as usual.
func (m tuiModel) selSend(text string) (tuiModel, tea.Cmd, bool) {
	if m.msel.editing != "" {
		for i := range m.st.Messages {
			if m.st.Messages[i].ID == m.msel.editing {
				// shortcut: local only until the app's edit control is ported; the other devices keep the old text
				m.st.Messages[i].Text, m.st.Messages[i].Edited = text, true
			}
		}
		m.msel.editing = ""
		m.save()
		return m, nil, true
	}
	quoted, ok := m.msgByID(m.msel.replyTo)
	if !ok {
		m.msel.replyTo = ""
		return m, nil, false
	}
	m.msel.replyTo = ""
	m.scroll = 0
	// shortcut: plain-text quote, not the app's reply envelope; switch to the app format when it is ported
	return m, m.queue(m.current(), "> "+firstLine(quoted.Text)+"\n"+text), true
}

// queue stores text as my pending message to peer and sends it: the send path of sendInput, without the command check.
func (m *tuiModel) queue(peer, text string) tea.Cmd {
	if isAIPeer(peer) { // AI Chat is local: nothing addressed to it may reach the relay
		m.flash = tr("AI Chat is local; open it and type to ask the model")
		return nil
	}
	m.seq++
	id := hex.EncodeToString(newChatMessageID(chatTail(m.st.Messages, peer)))
	m.st.Messages = append(m.st.Messages, storedMsg{ID: id, Peer: peer, Mine: true, Text: text, At: m.now().Unix(), State: statePending})
	if m.send == nil {
		m.flash = tr("not connected to the relay yet: the message waits")
	}
	m.save()
	return m.resend(id)
}

// deleteFor removes messages from this computer only; nothing is sent.
func (m *tuiModel) deleteFor(ids []string) {
	drop := map[string]bool{}
	for _, id := range ids {
		drop[id] = true
	}
	peer := m.current()
	var kept []storedMsg
	for _, msg := range m.st.Messages {
		if !(msg.Peer == peer && drop[msg.ID]) {
			kept = append(kept, msg)
		} else if msg.Media != nil && msg.Media.File != "" { // the file goes with its message
			media.remove(msg.Media.ID)
		}
	}
	m.st.Messages = kept
	m.save()
	m.msel.exit()
	m.focusTo(focusInput)
	m.flash = tr("Deleted for me")
}

func (m *tuiModel) askDelete(ids []string) {
	if len(ids) == 0 {
		m.flash = tr("Select messages first: Space")
		return
	}
	m.msel.confirm, m.msel.delIDs = true, ids
}

func (m *tuiModel) copyText(s string) {
	if err := m.copy(s); err != nil {
		m.flash = tr("copy failed; select the text with the mouse")
	} else {
		m.flash = tr("Copied")
	}
}

func (m *tuiModel) toggle(id string) {
	if m.msel.picked == nil {
		m.msel.picked = map[string]bool{}
	}
	if m.msel.picked[id] {
		delete(m.msel.picked, id)
	} else {
		m.msel.picked[id] = true
	}
}

// pickedMsgs: the multi-selected messages of the open chat, in chat order.
func (m tuiModel) pickedMsgs() []storedMsg {
	var out []storedMsg
	for _, msg := range m.st.chat(m.current()) {
		if m.msel.picked[msg.ID] {
			out = append(out, msg)
		}
	}
	return out
}

func idsOf(msgs []storedMsg) []string {
	var ids []string
	for _, msg := range msgs {
		ids = append(ids, msg.ID)
	}
	return ids
}

func (m tuiModel) msgByID(id string) (storedMsg, bool) {
	for _, msg := range m.st.Messages {
		if msg.ID == id {
			return msg, true
		}
	}
	return storedMsg{}, false
}

// selBar: the one-line bar above the input while replying or editing.
func (m tuiModel) selBar() []string {
	if msg, ok := m.msgByID(m.msel.editing); ok {
		return []string{dim.Render(tr(" ✎ editing: ") + snip(firstLine(msg.Text), 40))}
	}
	if msg, ok := m.msgByID(m.msel.replyTo); ok {
		who := m.name(msg.Peer)
		if msg.Mine {
			who = tr("You")
		}
		return []string{green.Render(" ↩ " + who + ": " + snip(firstLine(msg.Text), 40))}
	}
	return nil
}

// selHeader: the header text on the right of the chat title while selecting.
func (m tuiModel) selHeader() string {
	switch {
	case !m.selOn():
		return ""
	case m.msel.multi:
		return green.Render(fmt.Sprintf("%d selected", len(m.msel.picked)))
	}
	return dim.Render(tr("select: ↑↓ move · Enter actions · Esc back"))
}

// selMark: the cursor (▶) on the selected bubble and a ✓ on each multi-selected one (bubble lines start with a space).
func (m tuiModel) selMark(i int, msg storedMsg, ls []string) []string {
	mark := ""
	switch {
	case m.selOn() && i == m.msel.idx:
		mark = "▶"
	case m.selOn() && m.msel.multi && m.msel.picked[msg.ID]:
		mark = "✓"
	}
	if mark != "" && len(ls) > 0 {
		ls[0] = mark + ls[0][1:]
	}
	return ls
}

// selSpan: the lines of the selected bubble in the chat lines (as chatLines draws them).
func (m tuiModel) selSpan(msgs []storedMsg, iw int) (top, bot int, ok bool) {
	if !m.selOn() || m.msel.idx >= len(msgs) {
		return 0, 0, false
	}
	n := 0
	for i, msg := range msgs {
		if i > 0 && !sameGroup(msgs[i-1], msg) {
			n++
		}
		last := i == len(msgs)-1 || !sameGroup(msg, msgs[i+1])
		h := len(m.bubble(msg, iw, last))
		if i == m.msel.idx {
			return n, n + h, true
		}
		n += h
	}
	return 0, 0, false
}

// selEnd: the end line of the chat window: the scroll as before, moved so the selected bubble is in view.
func (m tuiModel) selEnd(msgs []storedMsg, iw, n, areaH int) int {
	end := n - min(m.scroll, max(0, n-areaH))
	if top, bot, ok := m.selSpan(msgs, iw); ok {
		if bot > end {
			end = bot
		}
		if top < end-areaH {
			end = min(n, top+areaH)
		}
	}
	return end
}

// selHelpRows: the help lines of selection.
func selHelpRows() [][2]string {
	return [][2]string{
		{"↑ (empty input)", "or Ctrl+↑: select a message; ↑ / ↓ move, Enter opens its actions, Esc back"},
		{"Space", "multi-select: toggle the message · f forward · c copy all · d delete for me · Esc exit"},
	}
}

// selFoot: the delete question replaces the footer until y or another key answers it.
func (m tuiModel) selFoot(foot string, row int) string {
	if m.msel.confirm {
		f := " " + warn.Render(fmt.Sprintf(tr("Delete %d message(s) for me? Only on this computer. y confirms, any other key cancels"), len(m.msel.delIDs)))
		return f + m.footButtons(f, row)
	}
	switch { // what the keys do right now, so nobody has to guess
	case !m.selOn() || m.msel.menu || m.msel.forward:
	case m.msel.multi:
		return " " + dim.Render(fmt.Sprintf(tr("%d selected · Space pick · f forward · c copy · d delete · Esc exit"), len(m.pickedMsgs())))
	default:
		return " " + dim.Render(tr("↑ ↓ move · Enter actions (Reply, Forward, Copy…) · Esc back"))
	}
	return foot
}

// selOverlay draws the action menu over the chat (above the input) and the forward picker over the screen.
func (m tuiModel) selOverlay(body string, lw, bodyH, w int) string {
	if !m.selOn() {
		return body
	}
	if m.msel.forward {
		return place(body, m.pickView(), w)
	}
	if m.msel.menu {
		items := selMenuItems(m.st.chat(m.current())[m.msel.idx])
		var ls []string
		for i, it := range items {
			l := lipgloss.NewStyle().Foreground(accent).Render(it.key) + "  " + it.label
			if i == m.msel.menuSel {
				l = lipgloss.NewStyle().Background(lipgloss.Color("23")).Width(30).Render(ansi.Strip(l))
			}
			ls = append(ls, l)
		}
		mv := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).Render(strings.Join(ls, "\n"))
		my := bodyH - 4 - lipgloss.Height(mv)
		for i := range items {
			m.hits.add("menu", "", i, lw+3, bodyTop+my+1+i, lipgloss.Width(mv)-2, 1)
		}
		return placeAt(body, mv, lw+2, my, w)
	}
	return body
}

func (m tuiModel) pickView() string {
	var ls []string
	for i, key := range m.forwardTargets() {
		l := " " + m.name(key)
		if i == m.msel.pickSel {
			l = lipgloss.NewStyle().Background(lipgloss.Color("23")).Width(36).Render(ansi.Strip(l))
		}
		ls = append(ls, l)
	}
	ls = append(ls, dim.Render(tr("Enter forward · Esc cancel")))
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).Padding(0, 1).Render(strings.Join(ls, "\n"))
}

// forwardTargets: the chats Forward can send to; AI Chat is not one (as the app's ForwardPickerView).
func (m tuiModel) forwardTargets() []string {
	return m.chatRows()
}

// editedMark: the footer mark of a message changed on this computer.
func (msg storedMsg) editedMark() string {
	if msg.Edited {
		return " (edited)"
	}
	return ""
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// snip: the first n runes of s, with … when cut.
func snip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
