package main

// Message reactions in the TUI: a picker over the chat (openReactions; Ctrl+R reacts to the last message from the
// other person) and the line under each bubble. The send runs in a Cmd and never blocks Update; the reaction shows
// at once and is rolled back if the send fails.

import (
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// reactEmojis is the picker row, in order.
var reactEmojis = []string{"👍", "❤️", "😂", "😮", "😢", "🙏", "🔥", "👎"}

// reactPicker is the open picker: the message id and the highlighted emoji.
type reactPicker struct {
	id  string
	sel int
}

// reactionMsg is an incoming chat.reaction from the relay (client.onReaction in main.go).
type reactionMsg struct{ id, from, emoji string }

// reactDone is the result of a send; prev is my reaction before it, for the rollback.
type reactDone struct {
	id, peer, emoji, prev string
	err                   error
}

// msgAt is the index of the stored message id, or -1.
func (m tuiModel) msgAt(id string) int {
	for i := range m.st.Messages {
		if m.st.Messages[i].ID == id {
			return i
		}
	}
	return -1
}

// openReactions opens the picker on message id, starting on my current reaction.
func (m *tuiModel) openReactions(id string) {
	i := m.msgAt(id)
	if i < 0 {
		m.flash = tr("message not found")
		return
	}
	if isAIPeer(m.st.Messages[i].Peer) { // AI Chat is local: a reaction would go to the relay
		m.flash = tr("no reactions in AI Chat")
		return
	}
	m.ov = ovReact
	m.rx = reactPicker{id: id, sel: indexOf(reactEmojis, m.st.Messages[i].Reactions[m.me])}
}

// reactKey: ←/→ move, Enter sends, Esc closes.
func (m tuiModel) reactKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	n := len(reactEmojis)
	switch k.String() {
	case "esc":
		m.ov = ovNone
	case "left":
		m.rx.sel = (m.rx.sel + n - 1) % n
	case "right":
		m.rx.sel = (m.rx.sel + 1) % n
	case "enter":
		return m.choose(reactEmojis[m.rx.sel])
	}
	return m, nil
}

// choose applies my reaction at once and sends it. Choosing my current emoji again sends nothing (no removal on the wire).
func (m tuiModel) choose(emoji string) (tea.Model, tea.Cmd) {
	m.ov = ovNone
	i := m.msgAt(m.rx.id)
	if i < 0 {
		return m, nil
	}
	if m.react == nil {
		m.flash = tr("reactions need the relay")
		return m, nil
	}
	prev := m.st.Messages[i].Reactions[m.me]
	if prev == emoji {
		return m, nil
	}
	id, peer := m.rx.id, m.st.Messages[i].Peer
	m.st.setReaction(id, m.me, emoji)
	m.save()
	send := m.react
	return m, func() tea.Msg {
		return reactDone{id: id, peer: peer, emoji: emoji, prev: prev, err: send(peer, id, emoji)}
	}
}

// reactLast is Ctrl+R in a chat with an empty input: the picker opens on the last message from the other person.
// A message the relay never gave an id (its id is not 32 bytes of hex) cannot be reacted to.
func (m tuiModel) reactLast() (tea.Model, tea.Cmd) {
	if m.ov != ovNone || m.input.Value() != "" {
		return m, nil
	}
	peer := m.current()
	for i := len(m.st.Messages) - 1; i >= 0; i-- {
		msg := m.st.Messages[i]
		if msg.Mine || msg.Peer != peer {
			continue
		}
		if id, err := hex.DecodeString(msg.ID); err != nil || len(id) != 32 {
			m.flash = tr("this message has no relay id, so it cannot be reacted to")
			return m, nil
		}
		m.openReactions(msg.ID)
		return m, nil
	}
	m.flash = tr("no message from them to react to")
	return m, nil
}

// reactMsg applies an incoming reaction, or the result of a send (a failed one is rolled back).
func (m tuiModel) reactMsg(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case reactionMsg:
		m.st.setReaction(msg.id, msg.from, msg.emoji)
		m.save()
	case reactDone:
		if msg.err == nil {
			return m, nil
		}
		// roll back only if nothing newer was chosen meanwhile
		if i := m.msgAt(msg.id); i >= 0 && m.st.Messages[i].Reactions[m.me] == msg.emoji {
			m.st.setReaction(msg.id, m.me, msg.prev)
			m.save()
		}
		m.flash = tr("reaction not sent: ") + msg.err.Error()
	}
	return m, nil
}

// reactLine is the reactions under a bubble, "👍 2  ❤️ 1" with mine in the accent colour; "" when there are none.
func (m tuiModel) reactLine(msg storedMsg) string {
	if len(msg.Reactions) == 0 {
		return ""
	}
	count := map[string]int{}
	for _, e := range msg.Reactions {
		count[e]++
	}
	var emojis []string
	for e := range count {
		emojis = append(emojis, e)
	}
	sort.Strings(emojis)
	var parts []string
	for _, e := range emojis {
		s := fmt.Sprintf("%s %d", e, count[e])
		if msg.Reactions[m.me] == e {
			s = lipgloss.NewStyle().Foreground(accent).Bold(true).Render(s)
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "  ")
}

// reactView is the picker card: the row of emoji, the highlighted one in brackets.
func (m tuiModel) reactView() string {
	var row []string
	for i, e := range reactEmojis {
		if i == m.rx.sel {
			row = append(row, "["+e+"]")
		} else {
			row = append(row, " "+e+" ")
		}
	}
	return card(tr("React"), strings.Join(row, " "), "", dim.Render(tr("←/→ choose · Enter send · Esc close")))
}
