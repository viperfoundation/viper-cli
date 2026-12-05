package main

// The Memory screen: a full-screen overlay (Ctrl+O in AI Chat, or /memory) laid out like the Hindsight web UI and the
// app's Memory screens: banks on the left, tabs on the right (Recall, Reflect, Documents, Memories, Graph, Stats).
// Everything here is the same internal/memory store the slash commands use; keys are listed in the footer.

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/viperfoundation/viper-cli/internal/memory"
)

const (
	msRecall = iota
	msReflect
	msDocs
	msMemories
	msGraph
	msStats
)

var msTabNames = []string{"Recall", "Reflect", "Documents", "Memories", "Graph", "Stats"}
var msKinds = []string{"", "world", "experience", "observation"}

type msHit struct {
	rank          int
	id, kind, doc string
	ways          string
	score         float64
	text          string
	learned       bool
}

type memScreen struct {
	tab, bank int // bank 0 = "viper" (what AI Chat knows and learned), 1 = the knowledge bank (your documents)
	in        textinput.Model
	editing   bool   // the input has the keys
	prompt    string // "add", "export", "export-all", "import": the input holds a file path
	confirm   string // "delete" or "forget": waits for y
	confirmID string
	msg       string

	rq     string
	hits   []msHit
	rms    time.Duration
	rsel   int
	detail bool

	rf        memory.Result
	rfQ       string
	rfRunning bool
	rfDone    bool
	rfErr     string
	kept      string // the id /remember made

	dsel int
	ki   int
	msel int

	g    *graphState
	gerr string
}

func newMemScreen() *memScreen {
	in := textinput.New()
	in.Prompt = ""
	in.CharLimit = 400
	in.Focus()
	return &memScreen{in: in, editing: true}
}

func (m *tuiModel) openMemory() {
	m.ms, m.ov = newMemScreen(), ovMemory
}

// ---- messages of a running reflection ----

type memStepMsg struct {
	res memory.Result
	ch  chan tea.Msg
}
type memDoneMsg struct {
	res memory.Result
	err error
}

func waitMem(ch chan tea.Msg) tea.Cmd { return func() tea.Msg { return <-ch } }

// memMsg handles the reflection's steps as they land; ok = it was one of ours.
func (m tuiModel) memMsg(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case memStepMsg:
		if m.ms != nil {
			m.ms.rf = msg.res
		}
		return m, waitMem(msg.ch), true
	case memDoneMsg:
		m.ai.busy = false
		if m.ms != nil {
			m.ms.rfRunning, m.ms.rfDone = false, true
			if msg.err != nil {
				m.ms.rfErr = msg.err.Error()
			} else {
				m.ms.rf = msg.res
			}
		}
		return m, nil, true
	case tea.MouseMsg:
		if m.ov == ovMemory && m.ms != nil && msg.Action == tea.MouseActionPress {
			switch msg.Button {
			case tea.MouseButtonWheelUp:
				m.memMove(-3)
			case tea.MouseButtonWheelDown:
				m.memMove(3)
			}
		}
		return m, nil, m.ov == ovMemory
	}
	return m, nil, false
}

// ---- keys ----

func (m tuiModel) memKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s, mem, key := m.ms, m.st.mem(), k.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	switch {
	case s.confirm != "": // a delete or forget never happens without a plain y
		id, what := s.confirmID, s.confirm
		s.confirm, s.confirmID = "", ""
		if key != "y" {
			s.msg = "kept"
			return m, nil
		}
		var err error
		switch {
		case s.bank == 1:
			err = mem.DeleteKnowledge(id)
		case what == "forget":
			err = mem.Forget(id)
		default:
			err = mem.DeleteDocument(id)
		}
		if err != nil {
			s.msg = err.Error()
		} else {
			s.msg = "deleted " + id
			m.memSave()
			s.clamp(mem)
		}
		return m, nil
	case s.prompt != "":
		switch key {
		case "esc":
			s.prompt = ""
			s.in.SetValue("")
			s.in.Blur()
		case "enter":
			m.memPath()
		default:
			s.in, _ = s.in.Update(k)
		}
		return m, nil
	case s.editing:
		switch key {
		case "esc":
			s.editing = false
			s.in.Blur()
		case "enter":
			return m.memSubmit()
		case "tab":
			m.memGoto(s.nextTab(1))
		case "shift+tab":
			m.memGoto(s.nextTab(-1))
		default:
			s.in, _ = s.in.Update(k)
		}
		return m, nil
	}
	switch key {
	case "esc", "q":
		m.ov, m.ms = ovNone, nil
		return m, nil
	case "tab":
		m.memGoto(s.nextTab(1))
	case "shift+tab":
		m.memGoto(s.nextTab(-1))
	case "1", "2", "3", "4", "5", "6":
		m.memGoto(int(key[0] - '1'))
	case "b":
		s.bank = 1 - s.bank
		s.rsel, s.dsel, s.msel, s.detail, s.hits = 0, 0, 0, false, nil
		if s.bank == 1 && (s.tab == msReflect || s.tab == msGraph) {
			s.tab = msRecall
		}
	case "up", "k":
		m.memMove(-1)
	case "down", "j":
		m.memMove(1)
	case "pgup":
		m.memMove(-10)
	case "pgdown":
		m.memMove(10)
	case "/":
		if s.tab == msRecall || s.tab == msReflect {
			s.editing = true
			s.in.Focus()
		}
	default:
		return m.memTabKey(k)
	}
	return m, nil
}

// nextTab is the tab after (or before) this one that the bank has: the knowledge bank has no Reflect or Graph.
func (s *memScreen) nextTab(d int) int {
	t := s.tab
	for i := 0; i < len(msTabNames); i++ {
		t = (t + d + len(msTabNames)) % len(msTabNames)
		if s.bank == 0 || (t != msReflect && t != msGraph) {
			break
		}
	}
	return t
}

func (m *tuiModel) memGoto(t int) {
	s := m.ms
	if s.bank == 1 && (t == msReflect || t == msGraph) {
		s.msg = "this tab is for the viper bank (b switches the bank)"
		return
	}
	s.tab, s.detail, s.msg = t, false, ""
	s.in.Blur()
	s.editing = false
	switch t {
	case msRecall:
		s.in.SetValue(s.rq)
		s.editing = s.rq == "" // with results on screen the keys pick, / edits
		if s.editing {
			s.in.Focus()
		}
	case msReflect:
		s.in.SetValue(s.rfQ)
		s.editing = !s.rfRunning && s.rfQ == ""
		if s.editing {
			s.in.Focus()
		}
	case msGraph:
		s.g, s.gerr = &graphState{types: append([]string{""}, m.st.mem().LinkTypes()...), zoom: 1}, ""
		if err := s.g.rebuild(m.st); err != nil {
			s.g, s.gerr = nil, err.Error()
		}
	}
}

// memSubmit runs the input on Enter: a recall or a reflection.
func (m tuiModel) memSubmit() (tea.Model, tea.Cmd) {
	s := m.ms
	q := strings.TrimSpace(s.in.Value())
	if q == "" {
		return m, nil
	}
	s.editing = false
	s.in.Blur()
	switch s.tab {
	case msRecall:
		m.memRecall(q)
	case msReflect:
		if s.bank == 1 {
			return m, nil
		}
		if m.ai.busy {
			s.msg = "the model is answering something else"
			return m, nil
		}
		call := m.ai.call
		if call == nil {
			s.msg = "no model: Reflect needs the local model (/model)"
			return m, nil
		}
		m.ai.busy = true
		s.rf, s.rfQ, s.rfRunning, s.rfDone, s.rfErr, s.kept, s.msg = memory.Result{Question: q}, q, true, false, "", "", ""
		ch := make(chan tea.Msg, 8)
		go func() {
			r, err := memory.Run(q, func(p string, _ int) (string, error) { return call([]chatTurn{{"user", p}}) },
				func(r memory.Result) { ch <- memStepMsg{r, ch} })
			ch <- memDoneMsg{r, err}
		}()
		return m, waitMem(ch)
	}
	return m, nil
}

func (m *tuiModel) memRecall(q string) {
	s, mem := m.ms, m.st.mem()
	s.rq, s.rsel, s.detail, s.hits = q, 0, false, nil
	t0 := time.Now()
	if s.bank == 1 {
		for i, p := range mem.AllPassages(q, 20) {
			doc, _, _ := strings.Cut(p.ID, "#")
			kind := "note"
			if p.Guide {
				kind = "guide"
			}
			s.hits = append(s.hits, msHit{rank: i + 1, id: p.ID, kind: kind, doc: doc, ways: "words", text: p.Text})
		}
	} else {
		for i, h := range mem.Recall(q, 20) {
			var ways []string
			for _, w := range []string{"meaning", "words", "graph"} {
				if h.Ways[w] {
					ways = append(ways, w)
				}
			}
			s.hits = append(s.hits, msHit{rank: i + 1, id: h.Unit.ID, kind: h.Unit.Kind, doc: h.Unit.DocumentID, ways: strings.Join(ways, "+"),
				score: h.Score, text: h.Unit.Text, learned: isLearned(h.Unit)})
		}
	}
	s.rms = time.Since(t0)
}

func isLearned(u memory.Unit) bool {
	for _, t := range u.Tags {
		if t == "learned" {
			return true
		}
	}
	return false
}

func (m *tuiModel) memSave() {
	if err := m.st.saveMem(); err != nil {
		m.ms.msg = "could not save memory: " + err.Error()
	}
}

// memPath runs the path prompt: add a text file, export, import.
func (m *tuiModel) memPath() {
	s, mem := m.ms, m.st.mem()
	path := strings.TrimSpace(s.in.Value())
	what := s.prompt
	s.prompt = ""
	s.in.SetValue("")
	s.in.Blur()
	if path == "" {
		return
	}
	switch what {
	case "add":
		b, err := readCapped(path)
		switch {
		case err != nil:
			s.msg = err.Error()
		case !validText(b):
			s.msg = "not a text file"
		default:
			s.msg = "added " + mem.AddKnowledge(string(b))
			m.memSave()
		}
	case "import":
		b, err := readCapped(path)
		if err != nil {
			s.msg = err.Error()
			return
		}
		if s.bank == 1 {
			n, err := mem.ImportKnowledge(b)
			if err != nil {
				s.msg = "import failed: " + err.Error()
				return
			}
			s.msg = fmt.Sprintf("imported %d new documents", n)
		} else {
			r, err := mem.Import(b)
			if err != nil {
				s.msg = "import failed: " + err.Error()
				return
			}
			s.msg = fmt.Sprintf("imported: %d documents, %d units, %d links added; %d skipped", r.Documents, r.Units, r.Links, r.Skipped)
		}
		m.memSave()
	case "export", "export-all":
		var b []byte
		var err error
		id := ""
		if what == "export" {
			id = s.currentDocID(mem)
		}
		switch {
		case s.bank == 1 && id != "":
			b, err = mem.ExportKnowledgeDoc(id)
		case s.bank == 1:
			b, err = mem.ExportKnowledge()
		default:
			b, err = mem.Export(id)
		}
		if err != nil {
			s.msg = err.Error()
			return
		}
		s.msg = writeNew(path, b, "exported")
	}
}

func (s *memScreen) currentDocID(mem *memory.Store) string {
	if s.bank == 1 {
		if d := mem.KnowledgeDocs(); s.dsel < len(d) && !contains1(d[s.dsel].Tags, "guide") {
			return d[s.dsel].ID
		}
		return "" // a guide page is not exported or deleted
	}
	if d := mem.Documents(); s.dsel < len(d) && !d[s.dsel].Guide {
		return d[s.dsel].ID
	}
	return "" // a guide page is not exported: the whole bank is
}

// memTabKey: the keys of one tab.
func (m tuiModel) memTabKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s, mem, key := m.ms, m.st.mem(), k.String()
	switch s.tab {
	case msRecall:
		if key == "enter" && len(s.hits) > 0 {
			s.detail = !s.detail
		}
	case msReflect:
		switch key {
		case "r":
			switch {
			case s.kept != "" || !s.rfDone:
			case !s.rf.CanKeep():
				s.msg = "not kept: the answer did not pass the check"
			default:
				s.kept = mem.Retain(s.rf, m.now())
				s.msg = fmt.Sprintf("remembered as %s (%d derived links)", s.kept, len(s.rf.Sources))
				m.memSave()
			}
		case "g": // before/after is one key apart: the same question in Recall
			if s.rfQ != "" {
				s.tab = msRecall
				s.in.SetValue(s.rfQ)
				m.memRecall(s.rfQ)
			}
		}
	case msDocs:
		switch key {
		case "enter":
			s.detail = !s.detail
		case "a":
			s.prompt, s.msg = "add", ""
			s.in.SetValue("")
			s.in.Focus()
		case "e", "E":
			s.prompt, s.msg = "export", ""
			if key == "E" {
				s.prompt = "export-all"
			}
			s.in.SetValue("")
			s.in.Focus()
		case "i":
			s.prompt, s.msg = "import", ""
			s.in.SetValue("")
			s.in.Focus()
		case "d":
			if id := s.docID(mem); id == "" {
				s.msg = "nothing to delete here (guide pages stay)"
			} else {
				s.confirm, s.confirmID = "delete", id
			}
		}
	case msMemories:
		switch key {
		case "t":
			s.ki, s.msel = (s.ki+1)%len(msKinds), 0
		case "enter":
			s.detail = !s.detail
		case "f":
			us := s.unitList(mem)
			switch {
			case s.msel >= len(us):
			case !isLearned(us[s.msel]) && !contains1(us[s.msel].Tags, "guide") && s.bank == 0:
				s.confirm, s.confirmID = "delete", us[s.msel].DocumentID
			case !isLearned(us[s.msel]):
				s.msg = "guide pages cannot be forgotten"
			default:
				s.confirm, s.confirmID = "forget", us[s.msel].ID
			}
		}
	case msGraph:
		g := s.g
		if g == nil {
			return m, nil
		}
		switch key {
		case "left":
			g.panX -= 0.1 / g.zoom
		case "right":
			g.panX += 0.1 / g.zoom
		case "+", "=":
			g.zoom = min(g.zoom*1.25, 32)
		case "-", "_":
			g.zoom = max(g.zoom/1.25, 0.25)
		case "t":
			g.ti = (g.ti + 1) % len(g.types)
			if err := g.rebuild(m.st); err != nil {
				s.msg = err.Error()
				g.ti = 0
				g.rebuild(m.st)
			}
		case "n":
			g.sel = (g.sel + 1) % len(g.nodes)
		case "p":
			g.sel = (g.sel + len(g.nodes) - 1) % len(g.nodes)
		case "enter":
			g.center = g.nodes[g.sel]
			g.rebuild(m.st)
		}
	}
	return m, nil
}

func contains1(l []string, x string) bool {
	for _, y := range l {
		if y == x {
			return true
		}
	}
	return false
}

// docID is the selected document if it may be deleted ("" for a guide page).
func (s *memScreen) docID(mem *memory.Store) string { return s.currentDocID(mem) }

func (s *memScreen) unitList(mem *memory.Store) []memory.Unit {
	if s.bank == 1 {
		var out []memory.Unit
		for _, p := range mem.KnowledgePassages() {
			doc, _, _ := strings.Cut(p.ID, "#")
			kind := "note"
			if p.Guide {
				kind = "guide"
			}
			out = append(out, memory.Unit{ID: p.ID, Text: p.Text, Kind: kind, DocumentID: doc})
		}
		return out
	}
	return mem.UnitsOfKind(msKinds[s.ki])
}

func (m *tuiModel) memMove(d int) {
	s, mem := m.ms, m.st.mem()
	mv := func(sel *int, n int) { *sel = max(0, min(*sel+d, n-1)) }
	switch s.tab {
	case msRecall:
		mv(&s.rsel, len(s.hits))
	case msDocs:
		n := len(mem.KnowledgeDocs())
		if s.bank == 0 {
			n = len(mem.Documents())
		}
		mv(&s.dsel, n)
	case msMemories:
		mv(&s.msel, len(s.unitList(mem)))
	case msGraph:
		if s.g != nil {
			if d > 0 {
				s.g.sel = min(s.g.sel+d, len(s.g.nodes)-1)
			} else {
				s.g.sel = max(s.g.sel+d, 0)
			}
		}
	}
}

func (s *memScreen) clamp(mem *memory.Store) {
	s.dsel, s.msel, s.rsel = 0, 0, 0
	s.hits, s.detail = nil, false
}

// ---- view ----

var (
	kindStyle = map[string]lipgloss.Style{
		"world":       lipgloss.NewStyle().Foreground(lipgloss.Color("12")),
		"experience":  lipgloss.NewStyle().Foreground(lipgloss.Color("10")),
		"observation": lipgloss.NewStyle().Foreground(lipgloss.Color("13")),
		"note":        lipgloss.NewStyle().Foreground(lipgloss.Color("14")),
		"guide":       lipgloss.NewStyle().Foreground(lipgloss.Color("12")),
	}
	msSel = lipgloss.NewStyle().Background(lipgloss.Color("23"))
)

func msFit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return ansi.Truncate(s, w, "…")
}

func msOneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func wrap(s string, w int) []string {
	if w < 8 {
		w = 8
	}
	return strings.Split(ansi.Wrap(s, w, ""), "\n")
}

// window returns the rows [from,to) of n that keep sel in view within h rows.
func window(sel, n, h int) (int, int) {
	if h < 1 {
		h = 1
	}
	from := max(0, min(sel-h+1, n-h))
	if sel < from {
		from = sel
	}
	return from, min(n, from+max(h, 0))
}

func (m tuiModel) memView(w, h int) string {
	s, mem := m.ms, m.st.mem()
	if s == nil {
		return ""
	}
	lw := 26
	if w < 80 {
		lw = 20
	}
	rw := w - lw - 1
	bh := max(h-3, 4)

	var tabs []string
	for i, n := range msTabNames {
		t := fmt.Sprintf("%d %s", i+1, n)
		if i == s.tab {
			t = lipgloss.NewStyle().Foreground(accent).Bold(true).Underline(true).Render(t)
		} else {
			t = dim.Render(t)
		}
		tabs = append(tabs, t)
	}
	head := msFit(" "+lipgloss.NewStyle().Foreground(accent).Bold(true).Render("Memory")+"  "+strings.Join(tabs, "  "), w)

	left := fitLines(m.memBanks(mem, lw), lw, bh)
	right := fitLines(m.memTab(rw, bh), rw, bh)
	sep := strings.TrimRight(strings.Repeat("│\n", bh), "\n")
	body := lipgloss.JoinHorizontal(lipgloss.Top, left, dim.Render(sep), right)

	msg := ""
	switch {
	case s.confirm != "":
		what := "Delete " + s.confirmID + " and what came from it"
		if s.confirm == "forget" {
			what = "Forget " + s.confirmID
		}
		msg = warn.Render(what + "? y confirms, any other key cancels")
	case s.prompt != "":
		label := map[string]string{"add": "Add text file", "import": "Import file", "export": "Export this document to", "export-all": "Export the whole bank to"}[s.prompt]
		msg = lipgloss.NewStyle().Foreground(accent).Render(label+": ") + s.in.View()
	case s.msg != "":
		msg = green.Render(s.msg)
	}
	return lipgloss.JoinVertical(lipgloss.Left, head, body, msFit(msg, w), dim.Render(msFit(m.memFooter(), w)))
}

func (m tuiModel) memFooter() string {
	s := m.ms
	common := "Tab tabs · b bank · "
	switch {
	case s.confirm != "":
		return "y confirms · any other key cancels"
	case s.prompt != "":
		return "type a file path · Enter runs · Esc cancels"
	case s.editing:
		return "type · Enter runs · Tab next tab · Esc leaves input"
	}
	switch s.tab {
	case msRecall:
		return common + "/ query · ↑↓ · Enter text · Esc"
	case msReflect:
		return common + "/ ask · r remember · g recall it · Esc"
	case msDocs:
		return common + "↑↓ Enter · a add · e/E export · i import · d del"
	case msMemories:
		return common + "↑↓ Enter · t type · f forget · Esc"
	case msGraph:
		return common + "←→ pan · +/- · n/p node · Enter walk · t type"
	}
	return common + "Esc closes"
}

func fitLines(lines []string, w, h int) string {
	out := make([]string, h)
	for i := range out {
		l := ""
		if i < len(lines) {
			l = msFit(lines[i], w)
		}
		out[i] = l + strings.Repeat(" ", max(0, w-lipgloss.Width(l)))
	}
	return strings.Join(out, "\n")
}

func (m tuiModel) memBanks(mem *memory.Store, w int) []string {
	s := m.ms
	c := mem.Counts()
	row := func(on bool, name string) string {
		if on {
			return lipgloss.NewStyle().Foreground(accent).Bold(true).Render("▸ " + name)
		}
		return "  " + name
	}
	return []string{
		dim.Render(" Banks"), "",
		row(s.bank == 0, memory.MemoryBankName),
		dim.Render(fmt.Sprintf("   %d memories", c.World+c.Experience+c.Observation)),
		dim.Render(fmt.Sprintf("   %d documents", c.Documents)),
		dim.Render(fmt.Sprintf("   %d learned", c.Learned)),
		dim.Render(fmt.Sprintf("   %d links", c.Links)), "",
		row(s.bank == 1, memory.KnowledgeBankName),
		dim.Render(fmt.Sprintf("   %d documents", len(mem.KnowledgeDocs()))),
		dim.Render(fmt.Sprintf("   %d passages", len(mem.KnowledgePassages()))), "",
		dim.Render(" b switches bank"),
	}
}

func (m tuiModel) memTab(w, h int) []string {
	s, mem := m.ms, m.st.mem()
	pad := func(ls []string) []string {
		for i := range ls {
			ls[i] = " " + ls[i]
		}
		return ls
	}
	switch s.tab {
	case msRecall:
		return pad(m.memRecallView(w-2, h))
	case msReflect:
		return pad(m.memReflectView(w-2, h))
	case msDocs:
		return pad(m.memDocsView(mem, w-2, h))
	case msMemories:
		return pad(m.memMemoriesView(mem, w-2, h))
	case msGraph:
		return m.memGraphView(mem, w, h)
	}
	return pad(m.memStatsView(mem, w-2))
}

func (m tuiModel) inputLine(label string) string {
	s := m.ms
	if s.editing {
		return lipgloss.NewStyle().Foreground(accent).Render(label) + s.in.View()
	}
	return dim.Render(label) + s.in.Value()
}

func (m tuiModel) memRecallView(w, h int) []string {
	s := m.ms
	lines := []string{m.inputLine("Recall › ")}
	if s.rq == "" {
		return append(lines, "", dim.Render("Ask in any words: found by words and through the graph, no model answer."), dim.Render("A learned memory is marked ★."))
	}
	if len(s.hits) == 0 {
		return append(lines, "", "Nothing found.")
	}
	lines = append(lines, dim.Render(fmt.Sprintf("%d memories · %d ms", len(s.hits), s.rms.Milliseconds())))
	if s.detail {
		hit := s.hits[s.rsel]
		lines = append(lines, memHitHead(hit), "")
		return append(lines, wrap(hit.text, w)...)
	}
	rows := max(h-len(lines)-5, 3)
	from, to := window(s.rsel, len(s.hits), rows)
	for i := from; i < to; i++ {
		l := memHitHead(s.hits[i])
		if i == s.rsel {
			l = msSel.Render(ansi.Strip(l))
		}
		lines = append(lines, l)
	}
	lines = append(lines, dim.Render(strings.Repeat("─", min(w, 40))))
	prev := wrap(msOneLine(s.hits[s.rsel].text), w)
	return append(lines, prev[:min(len(prev), 3)]...)
}

func memHitHead(h msHit) string {
	mark := " "
	if h.learned {
		mark = lipgloss.NewStyle().Foreground(lipgloss.Color("11")).Render("★")
	}
	score := fmt.Sprintf("%.4f", h.score)
	if h.score == 0 {
		score = "-"
	}
	return fmt.Sprintf("%2d %s %s %s  %s  %s", h.rank, mark, kindStyle[h.kind].Render(fmt.Sprintf("%-11s", h.kind)), h.doc, dim.Render(h.ways), dim.Render(score))
}

func (m tuiModel) memReflectView(w, h int) []string {
	s := m.ms
	lines := []string{m.inputLine("Reflect › ")}
	r := s.rf
	if s.rfQ == "" {
		hint := "The model thinks in other words, the guides are searched, it answers only from the pages, and code checks every menu it names. Then r keeps it."
		for _, l := range wrap(hint, w) {
			lines = append(lines, dim.Render(l))
		}
		return lines
	}
	lines = append(lines, "")
	if len(r.Phrases) > 0 || len(r.Guides) > 0 {
		lines = append(lines, "1 Think   guides: "+orNone(strings.Join(r.Guides, ", ")))
		lines = append(lines, wrap("          phrases: "+orNone(strings.Join(r.Phrases, "; ")), w)...)
	}
	if len(r.Pages) > 0 {
		lines = append(lines, wrap("2 Pages   "+strings.Join(r.Pages, ", "), w)...)
	}
	if r.Answer != "" || s.rfDone {
		lines = append(lines, wrap("3 Answer  "+orNone(r.Answer), w)...)
	}
	switch {
	case s.rfErr != "":
		lines = append(lines, warn.Render("model error: "+s.rfErr))
	case s.rfDone && r.NotInGuides:
		lines = append(lines, warn.Render("4 Check   the guides do not answer this"))
	case s.rfDone && len(r.Unsupported) > 0:
		lines = append(lines, warn.Render("4 Check   ✘ not on the pages: "+strings.Join(r.Unsupported, ", ")))
	case s.rfDone:
		lines = append(lines, green.Render(fmt.Sprintf("4 Check   ✔ %d named menus/buttons, all on the pages · sources %s", len(memory.Claims(r.Answer)), orNone(strings.Join(r.Sources, ", ")))))
	}
	switch {
	case s.rfRunning:
		lines = append(lines, "", dim.Render("working…"))
	case s.kept != "":
		lines = append(lines, "", green.Render("✔ remembered as "+s.kept), dim.Render("g: Recall this question and see it come first"))
	case s.rfDone && r.CanKeep():
		lines = append(lines, "", lipgloss.NewStyle().Foreground(accent).Render("r remembers it"))
	case s.rfDone:
		lines = append(lines, "", warn.Render("not kept: it did not pass the check"))
	}
	return lines
}

func (m tuiModel) memDocsView(mem *memory.Store, w, h int) []string {
	s := m.ms
	type row struct {
		id, text, tag string
		n             int
	}
	var rows []row
	if s.bank == 1 {
		for _, d := range mem.KnowledgeDocs() {
			tag := "note"
			if contains1(d.Tags, "guide") {
				tag = "guide"
			}
			rows = append(rows, row{d.ID, d.Text, tag, len(strings.Split(d.Text, "\n\n"))})
		}
	} else {
		for _, d := range mem.Documents() {
			t := "learned"
			if d.Guide {
				t = "guide"
			} else if !contains1(d.Tags, "learned") {
				t = "imported"
			}
			rows = append(rows, row{d.ID, d.Text, t, d.Units})
		}
	}
	lines := []string{dim.Render(fmt.Sprintf("%d documents", len(rows))), ""}
	if len(rows) == 0 {
		return append(lines, "No documents yet.", dim.Render("a adds a text file: it is kept word for word and used in answers."))
	}
	sel := min(s.dsel, len(rows)-1)
	if s.detail {
		r := rows[sel]
		lines = append(lines, r.id+"  "+dim.Render(fmt.Sprintf("%s · %d memories/passages", r.tag, r.n)), "")
		return append(lines, wrap(r.text, w)...)
	}
	from, to := window(sel, len(rows), h-len(lines))
	for i := from; i < to; i++ {
		r := rows[i]
		l := fmt.Sprintf("%-18s %-8s %s", r.id, r.tag, msOneLine(r.text))
		if i == sel {
			l = msSel.Render(msFit(l, w))
		}
		lines = append(lines, l)
	}
	return lines
}

func (m tuiModel) memMemoriesView(mem *memory.Store, w, h int) []string {
	s := m.ms
	us := s.unitList(mem)
	kind := "all types"
	if s.bank == 0 && msKinds[s.ki] != "" {
		kind = msKinds[s.ki]
	}
	lines := []string{dim.Render(fmt.Sprintf("%d memories · %s (t changes)", len(us), kind)), ""}
	if len(us) == 0 {
		return append(lines, "Nothing here.")
	}
	sel := min(s.msel, len(us)-1)
	if s.detail {
		u := us[sel]
		lines = append(lines, u.ID+"  "+kindStyle[u.Kind].Render(u.Kind), "")
		lines = append(lines, wrap(u.Text, w)...)
		if nb := mem.Neighbours(u.ID); len(nb) > 0 {
			lines = append(lines, "", dim.Render(fmt.Sprintf("%d links", len(nb))))
		}
		return lines
	}
	from, to := window(sel, len(us), h-len(lines))
	for i := from; i < to; i++ {
		u := us[i]
		mark := " "
		if isLearned(u) {
			mark = "★"
		}
		l := fmt.Sprintf("%s %-11s %-16s %s", mark, u.Kind, u.ID, msOneLine(u.Text))
		if i == sel {
			l = msSel.Render(msFit(ansi.Strip(l), w))
		} else {
			l = strings.Replace(l, u.Kind, kindStyle[u.Kind].Render(u.Kind), 1)
		}
		lines = append(lines, l)
	}
	return lines
}

func (m tuiModel) memGraphView(mem *memory.Store, w, h int) []string {
	s := m.ms
	if s.g == nil {
		return []string{"", " " + orNone(s.gerr), "", " " + dim.Render("/reflect then r remembers a memory: its links to the guide pages are the graph.")}
	}
	g := s.g
	nw := 0
	if w >= 50 {
		nw = min(max(w/3, 24), 48)
	}
	cw := w - nw - 1
	typ := g.types[g.ti]
	if typ == "" {
		typ = "all links"
	}
	scope := "whole memory"
	if g.center != "" {
		scope = "around " + g.center
	}
	head := dim.Render(fmt.Sprintf(" %s · %s · %d nodes · zoom %.1f", scope, typ, len(g.nodes), g.zoom))
	canvas := strings.Split(g.canvas(cw, max(h-2, 3)), "\n")
	side := []string{dim.Render("selected"), msFit(mem.Label(g.nodes[g.sel]), nw), ""}
	nbs := mem.Neighbours(g.nodes[g.sel])
	side = append(side, dim.Render(fmt.Sprintf("%d links", len(nbs))))
	for _, n := range nbs {
		arrow := "→"
		if !n.Out {
			arrow = "←"
		}
		side = append(side, fmt.Sprintf("%s %s %s", arrow, n.Type, n.ID))
	}
	out := []string{head}
	for i, c := range canvas {
		l := c + strings.Repeat(" ", max(0, cw-lipgloss.Width(c)))
		if nw > 0 {
			sl := ""
			if i < len(side) {
				sl = msFit(side[i], nw)
			}
			l += " " + sl
		}
		out = append(out, l)
	}
	return out
}

func (m tuiModel) memStatsView(mem *memory.Store, w int) []string {
	c := mem.Counts()
	lines := []string{
		"Bank viper: what AI Chat knows and has learned",
		"",
		fmt.Sprintf("%d memories  %s %d   %s %d   %s %d", c.World+c.Experience+c.Observation,
			kindStyle["world"].Render("world"), c.World, kindStyle["experience"].Render("experience"), c.Experience, kindStyle["observation"].Render("observation"), c.Observation),
		fmt.Sprintf("%d learned (★) · %d documents · %d entities", c.Learned, c.Documents, c.Entities),
		fmt.Sprintf("%d links", c.Links),
	}
	types := map[string]int{}
	for _, l := range mem.Links() {
		types[l.Type]++
	}
	var names []string
	for t := range types {
		names = append(names, t)
	}
	sort.Strings(names)
	for _, t := range names {
		lines = append(lines, fmt.Sprintf("   %-10s %d", t, types[t]))
	}
	lines = append(lines, "", fmt.Sprintf("Knowledge bank: %d documents, %d passages", c.Knowledge, len(mem.KnowledgePassages())), "",
		dim.Render("Sealed in memory.enc with this account's key. Files are shared as viper-memory-bank /"), dim.Render("viper-knowledge-bank v1 JSON, also the app's."))
	return lines
}
