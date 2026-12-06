package main

// The Knowledge screen (/knowledge in AI Chat), as the app's: the guides with an on/off switch each and tr("My knowledge"),
// the user's own items (add, edit, delete, on/off). Data and storage: knowledge.go.

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/viperfoundation/viper-cli/internal/aipack"
)

type knowScreen struct {
	sel     int  // guides, then items, then the "add" row
	form    bool // the add/edit form is open
	field   int  // 0 title, 1 text
	editID  string
	confirm string // item id waiting for y (delete)
	title   textinput.Model
	text    textinput.Model
	err     string
}

type knowGuide struct {
	ID    string
	Pages int
	About string // the first sentence of its first page
}

// knowGuides lists the built-in guides in the pack's order.
func knowGuides() []knowGuide {
	var out []knowGuide
	for _, p := range aipack.Pages() {
		g, _, _ := strings.Cut(p.ID, ":")
		if len(out) == 0 || out[len(out)-1].ID != g {
			about, _, _ := strings.Cut(p.EN, ". ")
			out = append(out, knowGuide{ID: g, About: snip(strings.Join(strings.Fields(about), " "), 60)})
		}
		out[len(out)-1].Pages++
	}
	return out
}

func (m tuiModel) openKnow() (tea.Model, tea.Cmd) {
	m.ov = ovKnow
	m.kn = knowScreen{}
	return m, nil
}

func knowInput(ph string) textinput.Model {
	in := textinput.New()
	in.Placeholder, in.Prompt, in.Width = ph, "", 60
	return in
}

func (m tuiModel) knowKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	d := &m.st.Know
	guides := knowGuides()
	n := len(guides) + len(d.Items) + 1
	s := k.String()
	if m.kn.form {
		switch s {
		case "esc":
			m.kn.form = false
		case "tab", "shift+tab", "up", "down":
			m.knowField(1 - m.kn.field)
		case "enter":
			if m.kn.field == 0 {
				m.knowField(1)
				break
			}
			if msg := d.put(m.kn.editID, m.kn.title.Value(), m.kn.text.Value()); msg != "" {
				m.kn.err = msg
				break
			}
			m.save()
			m.kn.form = false
			m.flash = tr("Knowledge saved")
		default:
			var cmd tea.Cmd
			if m.kn.field == 0 {
				m.kn.title, cmd = m.kn.title.Update(k)
			} else {
				m.kn.text, cmd = m.kn.text.Update(k)
			}
			return m, cmd
		}
		return m, nil
	}
	if m.kn.confirm != "" {
		if s == "y" {
			d.remove(m.kn.confirm)
			m.save()
			m.kn.sel = min(m.kn.sel, len(guides)+len(d.Items))
			m.flash = tr("Item deleted")
		}
		m.kn.confirm = ""
		return m, nil
	}
	item := -1 // the selected item, if one
	if i := m.kn.sel - len(guides); i >= 0 && i < len(d.Items) {
		item = i
	}
	switch s {
	case "esc", "q":
		m.ov = ovNone
	case "up":
		m.kn.sel = (m.kn.sel + n - 1) % n
	case "down":
		m.kn.sel = (m.kn.sel + 1) % n
	case " ", "enter":
		switch {
		case m.kn.sel < len(guides):
			d.toggleGuide(guides[m.kn.sel].ID)
			m.save()
		case item >= 0 && s == " ":
			d.Items[item].Off = !d.Items[item].Off
			m.save()
		case item >= 0:
			m.knowForm(d.Items[item])
		default:
			m.knowForm(knowItem{})
		}
	case "a":
		m.knowForm(knowItem{})
	case "e":
		if item >= 0 {
			m.knowForm(d.Items[item])
		}
	case "d", "x":
		if item >= 0 {
			m.kn.confirm = d.Items[item].ID
		}
	}
	return m, nil
}

func (m *tuiModel) knowForm(it knowItem) {
	m.kn.form, m.kn.editID, m.kn.err = true, it.ID, ""
	m.kn.title, m.kn.text = knowInput("title"), knowInput("the text the model may use")
	m.kn.text.CharLimit = 0
	m.kn.title.SetValue(it.Title)
	m.kn.text.SetValue(it.Text)
	m.knowField(0)
}

func (m *tuiModel) knowField(f int) {
	m.kn.field = f
	m.kn.title.Blur()
	m.kn.text.Blur()
	if f == 0 {
		m.kn.title.Focus()
	} else {
		m.kn.text.Focus()
	}
}

func (m tuiModel) knowView() string {
	d := m.st.Know
	if m.kn.form {
		head := "New item"
		if m.kn.editID != "" {
			head = "Edit item"
		}
		box := func(i int, label string, in textinput.Model) string {
			if m.kn.field == i {
				label = bold.Render(label)
			}
			return label + "\n" + in.View()
		}
		lines := []string{box(0, "Title", m.kn.title), "", box(1, "Text", m.kn.text)}
		if m.kn.err != "" {
			lines = append(lines, "", red.Render(m.kn.err))
		}
		return card(tr("Knowledge: ")+head, strings.Join(lines, "\n"), "", dim.Render(tr("Tab next field · Enter save · Esc cancel")))
	}
	off := d.off()
	guides := knowGuides()
	var rows []string
	row := func(i int, text string) {
		mark := "  "
		if i == m.kn.sel {
			mark, text = "▸ ", bold.Render(text)
		}
		rows = append(rows, mark+text)
	}
	onOff := func(on bool) string {
		if on {
			return "[x] "
		}
		return "[ ] "
	}
	rows = append(rows, dim.Render(tr("Viper guides (a switched-off guide is never sent)")))
	first := len(rows)
	for i, g := range guides {
		row(i, onOff(!off[g.ID])+g.ID+dim.Render(" · "+g.About))
	}
	guideEnd := len(rows)
	rows = append(rows, "", dim.Render(tr("My knowledge")))
	for i, it := range d.Items {
		row(len(guides)+i, onOff(!it.Off)+snip(it.Title, 60))
	}
	row(len(guides)+len(d.Items), "+ Add an item")
	// a window around the selection: the screen is shorter than 31 guides and the items
	room := max(m.h-12, 6)
	sel := first + m.kn.sel
	if m.kn.sel >= len(guides) {
		sel = guideEnd + 1 + (m.kn.sel - len(guides)) + 1
	}
	from := min(max(sel-room/2, 0), max(len(rows)-room, 0))
	rows = rows[from:min(from+room, len(rows))]
	foot := "↑↓ choose · Space on/off · Enter edit · a add · d delete · Esc close"
	if m.kn.confirm != "" {
		foot = warn.Render(tr("Delete this item? y confirms, any other key cancels"))
	}
	return card("Knowledge", strings.Join(rows, "\n"), "", dim.Render(foot))
}
