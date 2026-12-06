package main

// The Settings tab (Ctrl+S, /settings): the interface language, English (default) or Русский. Switches at once, saved
// in viper_settings.json (lang.go). The language row is one click target: a click toggles it, as ←/→/Space/Enter do.

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func (m tuiModel) settingsKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc", "q":
		m.tab = tabChats
	case "left", "right", "enter", " ", "space", "l":
		m.setLang(!uiRU.Load())
	case "?":
		m.ov = ovHelp
	}
	return m, nil
}

func (m tuiModel) settingsView(w, h int) string {
	pick := func(name string, on bool) string {
		if on {
			return selStyle.Render(" " + name + " ")
		}
		return dim.Render(" " + name + " ")
	}
	row := tr("Language") + ":  " + pick("English", !uiRU.Load()) + " " + pick("Русский", uiRU.Load())
	lines := []string{"⚙", "", row, "", dim.Render(tr("← → / Space / Enter / click: switch language · Esc back")), "",
		dim.Render(tr("Saved in viper_settings.json next to the chats (-temp: this run only). -lang en|ru overrides for one run."))}
	if m.flash != "" {
		lines = append(lines, "", green.Render(m.flash))
	}
	// where centerTab puts the row: the same arithmetic as centerTab
	top := max(0, (h-2-len(lines))/2)
	rw := lipgloss.Width(row)
	m.hits.add("lang", "", 0, 1+max(0, (w-2-rw)/2), bodyTop+1+top+2, rw, 1)
	return centerTab(w, h, strings.Join(lines, "\n"))
}
