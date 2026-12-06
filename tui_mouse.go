package main

// Mouse in the TUI (Bubble Tea cell-motion mode; -no-mouse turns it off). What can be clicked is recorded while View
// draws (a hit map: screen rectangles with an action), not recomputed from the layout afterwards: a click is matched
// against the last render. Left click: a tab name switches tabs; a chat or contact row opens it; a media message plays
// (click again stops, or downloads it if it is not here yet); another message is selected; a palette or menu entry
// runs; [ y ] [ n ] buttons answer a question. The wheel scrolls the messages.
//
// Mouse mode stops the terminal's own text selection: hold Shift (Option in iTerm2) and drag to select text as usual.

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const wheelStep = 3

// mouseOff is -no-mouse: the terminal keeps the mouse (native text selection).
var mouseOff bool

// hit is one clickable rectangle (cell coordinates, top-left origin) and what it does.
type hit struct {
	x, y, w, h int
	kind, arg  string
	n          int
}

// hitMap is the clickable things of the last View. A pointer inside the model: View is a value method.
type hitMap struct{ hits []hit }

func (h *hitMap) reset() {
	if h != nil {
		h.hits = h.hits[:0]
	}
}

func (h *hitMap) add(kind, arg string, n, x, y, w, ht int) {
	if h != nil && w > 0 && ht > 0 {
		h.hits = append(h.hits, hit{x, y, w, ht, kind, arg, n})
	}
}

// at is the topmost hit under (x, y): the last one drawn.
func (h *hitMap) at(x, y int) (hit, bool) {
	if h == nil {
		return hit{}, false
	}
	for i := len(h.hits) - 1; i >= 0; i-- {
		t := h.hits[i]
		if x >= t.x && x < t.x+t.w && y >= t.y && y < t.y+t.h {
			return t, true
		}
	}
	return hit{}, false
}

// lw is the list pane's width, as View computes it.
func (m tuiModel) lw() int { return min(36, max(m.w, 60)/3) }

// bodyTop: the screen row where the body starts (header, tab bar above it).
const bodyTop = 2

// addButtons records the [ … ] buttons found in a card drawn with its top-left corner at (x, y); each button is its
// label text, answered by the key named in keys (same order).
func (h *hitMap) addButtons(card string, x, y int, labels, keys []string) {
	for i, l := range strings.Split(card, "\n") {
		plain := ansi.Strip(l)
		for j, lab := range labels {
			if k := strings.Index(plain, lab); k >= 0 {
				h.add("key", keys[j], 0, x+lipgloss.Width(plain[:k]), y+i, lipgloss.Width(lab), 1)
			}
		}
	}
}

// cardAt: where place() puts a card over a body of bodyH rows and w columns.
func cardAt(card string, bodyH, w int) (x, y int) {
	return max(0, (w-lipgloss.Width(card))/2), bodyTop + max(0, (bodyH-lipgloss.Height(card))/2)
}

func keyFor(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// mouse handles a mouse event against the last render.
func (m tuiModel) mouse(ev tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.voice != nil || m.rec != nil { // these screens are keyboard only
		return m, nil
	}
	switch {
	case ev.Button == tea.MouseButtonWheelUp || ev.Button == tea.MouseButtonWheelDown:
		d := wheelStep
		if ev.Button == tea.MouseButtonWheelDown {
			d = -wheelStep
		}
		switch m.tab {
		case tabChats, tabAI:
			if m.ov == ovNone {
				m.scroll = max(0, m.scroll+d)
			}
		case tabContacts:
			if n := len(m.contactList()); n > 0 {
				m.csel = max(0, min(n-1, m.csel-d/wheelStep))
			}
		}
		return m, nil
	case ev.Button != tea.MouseButtonLeft || ev.Action != tea.MouseActionPress:
		return m, nil
	}
	h, ok := m.hits.at(ev.X, ev.Y)
	if !ok {
		return m, nil
	}
	m.flash = ""
	switch h.kind {
	case "tab":
		return m, m.gotoTab(tabID(h.n))
	case "row": // a chat in the list
		m.selectRow(h.n)
		m.focusTo(focusInput)
	case "contact":
		m.csel = h.n
		nm, cmd := m.contactsKey(tea.KeyMsg{Type: tea.KeyEnter})
		return nm, cmd
	case "msg":
		msgs := m.st.chat(m.current())
		for i, msg := range msgs {
			if msg.ID != h.arg {
				continue
			}
			if msg.Media != nil && !m.msel.menu && !m.msel.forward {
				return m.mediaOpen(msg)
			}
			m.msel.on, m.msel.peer, m.msel.idx, m.msel.menu = true, m.current(), i, false
		}
	case "pal":
		if items := m.palette(); h.n < len(items) {
			m.input.SetValue(items[h.n].Name)
			nm, cmd := m.sendInput()
			return nm, cmd
		}
	case "menu":
		if m.selOn() && m.msel.menu {
			m.msel.menuSel = h.n
			nm, cmd, _ := m.menuKey("enter")
			return nm, cmd
		}
	case "lang": // Settings: the language row
		m.setLang(!uiRU.Load())
	case "key":
		return m.key(keyFor(h.arg))
	}
	return m, nil
}

// footButtons appends "[ y ] [ n ]" to a question in the footer (foot is what is drawn so far, row its screen row)
// and records them; the returned text is what to add after foot.
func (m tuiModel) footButtons(foot string, row int) string {
	x := lipgloss.Width(foot) + 2
	m.hits.add("key", "y", 0, x, row, 5, 1)
	m.hits.add("key", "n", 0, x+6, row, 5, 1)
	return "  " + warn.Render("[ y ] [ n ]")
}
