package main

// The AI Chat model picker (/model in AI Chat), as the app's AIModelPickerView: Automatic plus the catalogue, with
// size, RAM, licence, fit and download state. Downloads run in a Cmd; a 500 ms tick redraws the progress line.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type modelPicker struct {
	sel     int  // 0 = Automatic, then the catalogue
	confirm bool // x asked; waits for y
}

type (
	treeMsg   struct{} // a file list arrived (sizes show)
	dlTick    struct{} // redraw the progress
	dlDoneMsg struct{ err error }
)

// openModels opens the picker on the active choice and asks for the file lists it still lacks.
func (m tuiModel) openModels() (tea.Model, tea.Cmd) {
	if m.am == nil {
		m.flash = "no model picker here"
		return m, nil
	}
	m.ov = ovModels
	m.mp = modelPicker{}
	if s, ok := specByID(m.st.AIModel); ok {
		for i, c := range aiCatalogue {
			if c.ID == s.ID {
				m.mp.sel = i + 1
			}
		}
	}
	var cmds []tea.Cmd
	for _, s := range aiCatalogue {
		if _, ok := m.am.size(s); !ok {
			s := s
			cmds = append(cmds, func() tea.Msg { m.am.files(s); return treeMsg{} })
		}
	}
	return m, tea.Batch(cmds...)
}

func (m tuiModel) rowSpec(i int) (aiModelSpec, string) {
	if i == 0 {
		return m.am.resolve(aiAuto), aiAuto
	}
	return aiCatalogue[i-1], aiCatalogue[i-1].ID
}

func (m tuiModel) modelsKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	n := len(aiCatalogue) + 1
	s, choice := m.rowSpec(m.mp.sel)
	if m.mp.confirm {
		m.mp.confirm = false
		if k.String() == "y" {
			m.deleteModel(s)
		}
		return m, nil
	}
	switch k.String() {
	case "esc", "q":
		m.ov = ovNone
	case "up":
		m.mp.sel = (m.mp.sel + n - 1) % n
	case "down":
		m.mp.sel = (m.mp.sel + 1) % n
	case "c":
		if m.am.busy {
			m.am.cancel()
		}
	case "x":
		if m.am.busy && m.am.id == s.ID {
			m.flash = "downloading this model: c cancels first"
		} else if st, _ := m.am.state(s); st == notDownloaded {
			m.flash = "nothing downloaded to delete"
		} else {
			m.mp.confirm = true
		}
	case "enter":
		if st, _ := m.am.state(s); st == downloaded {
			m.applyChoice(choice)
			m.ov = ovNone
			return m, nil
		}
		if isPack(s) { // nothing to download here: it runs from langchain-gpt
			m.flash = "Qwen Pack Light needs langchain-gpt with serve06.py in " + packDir() + " (or set VIPER_PACK_DIR)"
			return m, nil
		}
		m.ov = ovNone
		return m.startDownload(s, choice)
	}
	return m, nil
}

// applyChoice makes choice the model AI Chat uses: saved, and the next question starts the right server.
func (m *tuiModel) applyChoice(choice string) {
	m.st.AIModel = choice
	m.save()
	target := m.am.target(choice)
	m.ai.model = target
	if m.am.lm != nil {
		m.am.lm.setModel(target)
		go m.am.lm.stop() // off Update: stop waits for a server that is still starting
	}
}

func (m *tuiModel) deleteModel(s aiModelSpec) {
	if isPack(s) {
		m.flash = "Qwen Pack Light lives in langchain-gpt: not deleted"
		return
	}
	if st, _ := m.am.state(s); st == downloaded && m.am.target(s.ID) != m.am.dir(s) {
		m.flash = s.Name + " is in the Hugging Face cache: not deleted"
		return
	}
	if err := m.am.remove(s); err != nil {
		m.flash = "delete failed: " + err.Error()
		return
	}
	m.flash = s.Name + " deleted"
	m.applyChoice(m.activeChoice()) // the active model may have just lost its files
}

func (m tuiModel) activeChoice() string {
	if _, ok := specByID(m.st.AIModel); ok {
		return m.st.AIModel
	}
	return aiAuto
}

func (m tuiModel) startDownload(s aiModelSpec, choice string) (tea.Model, tea.Cmd) {
	if m.am.busy {
		m.flash = "a download is running: /model, then c cancels it"
		return m, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	am := m.am
	am.busy, am.name, am.id, am.pending, am.cancel = true, s.Name, s.ID, choice, cancel
	am.got.Store(0)
	am.total.Store(0)
	return m, tea.Batch(func() tea.Msg { return dlDoneMsg{am.download(ctx, s)} },
		tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg { return dlTick{} }))
}

// modelMsg handles the download messages; ok=false for anything else.
func (m tuiModel) modelMsg(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case treeMsg:
		return m, nil, true
	case dlTick:
		if m.am != nil && m.am.busy {
			return m, tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg { return dlTick{} }), true
		}
		return m, nil, true
	case dlDoneMsg:
		am := m.am
		am.busy = false
		am.cancel()
		switch {
		case msg.err == nil:
			m.applyChoice(am.pending)
			m.flash = am.name + " downloaded: AI Chat uses it"
		case errors.Is(msg.err, context.Canceled):
			m.flash = "download cancelled"
		default:
			m.flash = "download failed: " + msg.err.Error()
		}
		return m, nil, true
	}
	return m, nil, false
}

// dlLine is the progress shown in AI Chat while a download runs.
func (m tuiModel) dlLine() string {
	if m.am == nil || !m.am.busy {
		return ""
	}
	tot := "…"
	if t := m.am.total.Load(); t > 0 {
		tot = fmtBytes(t)
	}
	return fmt.Sprintf("Downloading %s: %s of %s · /model to cancel", m.am.name, fmtBytes(m.am.got.Load()), tot)
}

func (m tuiModel) modelsView() string {
	ram := m.am.ram()
	active := m.activeChoice()
	var rows []string
	for i := 0; i <= len(aiCatalogue); i++ {
		s, choice := m.rowSpec(i)
		name := s.Name
		if i == 0 {
			name = "Automatic (→ " + s.Name + ")"
		}
		size := "…"
		if n, ok := m.am.size(s); ok {
			size = fmtBytes(n)
		}
		st, part := m.am.state(s)
		state := ""
		switch {
		case m.am.busy && m.am.id == s.ID:
			state = "Downloading…"
		case st == downloaded:
			state = "Downloaded"
		case st == partlyDownloaded:
			state = "Partly downloaded (" + fmtBytes(part) + ")"
		}
		line := fmt.Sprintf("%s · %s download · needs %d GB RAM · %s · %s", name, size, s.RAM, s.License, fitWord(ram, s.RAM))
		if isPack(s) {
			line = fmt.Sprintf("%s · two Qwen 0.6B, answers from Viper's guides · needs %d GB RAM · %s · %s", name, s.RAM, s.License, fitWord(ram, s.RAM))
		}
		if state != "" {
			line += " · " + state
		}
		if choice == active {
			line += " ✓"
		}
		mark := "  "
		if i == m.mp.sel {
			mark = "▸ "
			line = bold.Render(line)
		}
		rows = append(rows, mark+line)
	}
	foot := "↑↓ choose · Enter use · x delete · c cancel download · Esc close"
	if m.mp.confirm {
		foot = warn.Render("Delete the downloaded files? y confirms, any other key cancels")
	}
	return card("AI model  ("+fmt.Sprint(ram)+" GB RAM on this Mac)", strings.Join(rows, "\n"), "", dim.Render(foot))
}
