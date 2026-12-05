package main

// AI Chat's memory (Hindsight's reflect → remember → recall, as the Viper app has it): /reflect, /remember, /memory,
// /recall, /forget, /graph, /knowledge. The bank is internal/memory; this file is the commands and memory.enc.
// Every command and its output is stored as a Local message: shown in the chat, never sent to the model.

import (
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/viperfoundation/viper-cli/internal/aipack"
	"github.com/viperfoundation/viper-cli/internal/memory"
)

const memFileName = "memory.enc"

// mem is the memory bank; without a file (-temp) it lives in memory only.
func (s *chatStore) mem() *memory.Store {
	if s.Mem == nil {
		s.Mem = memory.New()
	}
	return s.Mem
}

// openMemory loads memory.enc next to ai_chats.enc (same encryption, aistore.go). An unreadable file is renamed
// .bad-<time>, never deleted or overwritten.
func (s *chatStore) openMemory(priv ed25519.PrivateKey) error {
	m := s.mem()
	s.memFile = aiFile{path: filepath.Join(filepath.Dir(s.path), memFileName), seed: priv.Seed()}
	b, err := os.ReadFile(s.memFile.path)
	if err != nil {
		return nil
	}
	plain, err := aiOpen(s.memFile.seed, b)
	if err == nil {
		err = m.Unmarshal(plain)
	}
	if err != nil {
		bad := fmt.Sprintf("%s.bad-%d", s.memFile.path, time.Now().Unix())
		os.Rename(s.memFile.path, bad)
		s.Mem = memory.New()
		return fmt.Errorf("AI memory could not be opened with this identity or the file was changed; kept as %s", filepath.Base(bad))
	}
	s.memFile.sum = sha256.Sum256(plain)
	return nil
}

// saveMem writes memory.enc when the bank changed.
func (s *chatStore) saveMem() error {
	if s.memFile.path == "" {
		return nil
	}
	plain, err := s.mem().Marshal()
	if err != nil {
		return err
	}
	if sha256.Sum256(plain) == s.memFile.sum {
		return nil
	}
	b, err := aiSeal(s.memFile.seed, plain)
	if err != nil {
		return err
	}
	if err := writeAtomic(s.memFile.path, b); err != nil {
		return err
	}
	s.memFile.sum = sha256.Sum256(plain)
	return nil
}

func slicesDeleteLocal(msgs []storedMsg) []storedMsg {
	var out []storedMsg
	for _, x := range msgs {
		if !x.Local {
			out = append(out, x)
		}
	}
	return out
}

// memoryCands: learned memories and note passages as extra candidates for the pack.
func memoryCands(s *memory.Store, q string) (out []aipack.Candidate) {
	for _, u := range s.Learned(q) {
		out = append(out, aipack.Candidate{ID: u.ID, Text: u.Text})
	}
	for _, p := range s.Passages(q, 3) {
		out = append(out, aipack.Candidate{ID: p.ID, Text: p.Text})
	}
	return
}

// say stores one local line of the AI chat (a command typed, or its output).
func (m *tuiModel) say(peer, text string, mine bool) {
	m.addAI(peer, text, mine)
	m.st.Messages[len(m.st.Messages)-1].Local = true
	m.save()
}

type reflectMsg struct {
	peer string
	res  memory.Result
	err  error
}

var memCommands = map[string]bool{"/reflect": true, "/remember": true, "/memory": true, "/recall": true, "/forget": true, "/graph": true, "/knowledge": true}

func (m tuiModel) memCommands() []cmdSpec {
	return []cmdSpec{
		{Name: "/reflect", Usage: "/reflect <question>", Help: "think in other words, search the guides, answer from the pages, check every menu named"},
		{Name: "/remember", Usage: "/remember", Help: "keep the last checked reflection as a learned memory"},
		{Name: "/memory", Usage: "/memory [stats|export|import <file>]", Help: "open the Memory screen (Ctrl+O); stats = text overview; export [<file> [documentID]] / import <file>"},
		{Name: "/recall", Usage: "/recall <question>", Help: "ranked memories and which ways found them"},
		{Name: "/forget", Usage: "/forget <id>", Help: "delete one learned memory"},
		{Name: "/graph", Usage: "/graph [id] [--text]", Help: "the memory graph: overlay (arrows pan, +/- zoom, tab link type, n/p pick, Enter walk, q close) or a text tree"},
		{Name: "/knowledge", Usage: "/knowledge add|export|import <file>", Help: "your own text files, searched and used in answers"},
	}
}

// memCommand runs an AI Chat memory command; ok = the text was one.
func (m tuiModel) memCommand(text string) (tea.Model, tea.Cmd, bool) {
	f := strings.Fields(text)
	if len(f) == 0 || !memCommands[f[0]] {
		return m, nil, false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(text, f[0]))
	if f[0] == "/memory" && rest == "" { // the Memory screen (tui_memscreen.go); /memory stats is the text overview
		m.openMemory()
		return m, nil, true
	}
	peer := m.current()
	m.say(peer, text, true)
	mem := m.st.mem()
	reply := func(s string) (tea.Model, tea.Cmd, bool) {
		m.say(peer, s, false)
		if err := m.st.saveMem(); err != nil {
			m.flash = "could not save memory: " + err.Error()
		}
		return m, nil, true
	}
	switch f[0] {
	case "/reflect":
		if rest == "" {
			return reply("usage: /reflect <question>")
		}
		if m.ai.busy {
			return reply("still answering the last question")
		}
		m.ai.busy = true
		call := m.ai.call
		return m, func() tea.Msg {
			r, err := memory.Run(rest, func(p string, _ int) (string, error) { return call([]chatTurn{{"user", p}}) }, func(memory.Result) {})
			return reflectMsg{peer: peer, res: r, err: err}
		}, true
	case "/remember":
		r := m.reflected
		if r == nil {
			return reply("nothing to remember: /reflect <question> first")
		}
		if !r.CanKeep() {
			return reply("the last reflection did not pass the check, so it is not kept")
		}
		id := mem.Retain(*r, m.now())
		m.reflected = nil
		return reply("remembered as " + id + " (" + fmt.Sprint(len(r.Sources)) + " derived links)")
	case "/memory":
		return m.memoryCmd(rest, reply)
	case "/recall":
		if rest == "" {
			return reply("usage: /recall <question>")
		}
		var b strings.Builder
		for i, h := range mem.Recall(rest, 8) {
			var ways []string
			for _, w := range []string{"words", "graph"} {
				if h.Ways[w] {
					ways = append(ways, w)
				}
			}
			fmt.Fprintf(&b, "%d. %s  (%s)\n", i+1, mem.Label(h.Unit.ID), strings.Join(ways, "+"))
		}
		if b.Len() == 0 {
			return reply("nothing recalled")
		}
		return reply(strings.TrimRight(b.String(), "\n"))
	case "/forget":
		if rest == "" {
			return reply("usage: /forget <id>")
		}
		if err := mem.Forget(rest); err != nil {
			return reply(err.Error())
		}
		return reply("forgot " + rest)
	case "/graph":
		return m.graphCmd(rest, reply)
	case "/knowledge":
		return m.knowledgeCmd(rest, reply)
	}
	return m, nil, true
}

func (m tuiModel) memoryCmd(rest string, reply func(string) (tea.Model, tea.Cmd, bool)) (tea.Model, tea.Cmd, bool) {
	mem := m.st.mem()
	a := strings.Fields(rest)
	switch {
	case len(a) == 1 && a[0] == "stats":
		c := mem.Counts()
		return reply(fmt.Sprintf("Memory bank \"viper\": %d units (%d world: guide pages, %d experience, %d observation), %d learned\n%d documents, %d links (%s), %d entities\nKnowledge bank: %d documents",
			c.World+c.Experience+c.Observation, c.World, c.Experience, c.Observation, c.Learned, c.Documents, c.Links, strings.Join(mem.LinkTypes(), ", "), c.Entities, c.Knowledge))
	case a[0] == "export" && len(a) >= 2 && len(a) <= 3:
		doc := ""
		if len(a) == 3 {
			doc = a[2]
		}
		b, err := mem.Export(doc)
		if err != nil {
			return reply(err.Error())
		}
		return reply(writeNew(a[1], b, "exported"))
	case a[0] == "import" && len(a) == 2:
		b, err := readCapped(a[1])
		if err != nil {
			return reply(err.Error())
		}
		r, err := mem.Import(b)
		if err != nil {
			return reply("import failed: " + err.Error())
		}
		return reply(fmt.Sprintf("imported: %d documents, %d units, %d entities, %d links added; %d skipped (already here or invalid)", r.Documents, r.Units, r.Entities, r.Links, r.Skipped))
	}
	return reply("usage: /memory (the screen, Ctrl+O) | /memory stats | /memory export <file> [documentID] | /memory import <file>")
}

func (m tuiModel) knowledgeCmd(rest string, reply func(string) (tea.Model, tea.Cmd, bool)) (tea.Model, tea.Cmd, bool) {
	mem := m.st.mem()
	a := strings.Fields(rest)
	if len(a) != 2 {
		return reply("usage: /knowledge add <file> | export <file> | import <file>")
	}
	switch a[0] {
	case "add":
		b, err := readCapped(a[1])
		if err != nil {
			return reply(err.Error())
		}
		if !validText(b) {
			return reply("not a text file")
		}
		id := mem.AddKnowledge(string(b))
		return reply(fmt.Sprintf("added %s (%d passages in the knowledge bank now)", id, len(mem.Passages(string(b)[:min(len(b), 200)], 1000))))
	case "export":
		b, _ := mem.ExportKnowledge()
		return reply(writeNew(a[1], b, "exported the knowledge bank"))
	case "import":
		b, err := readCapped(a[1])
		if err != nil {
			return reply(err.Error())
		}
		n, g, err := mem.ImportKnowledgeFull(b)
		if err != nil {
			return reply("import failed: " + err.Error())
		}
		return reply(fmt.Sprintf("imported %d new documents (%d were guide pages this client already has)", n, g))
	}
	return reply("usage: /knowledge add <file> | export <file> | import <file>")
}

func validText(b []byte) bool {
	return strings.ToValidUTF8(string(b), "") == string(b) && !strings.ContainsRune(string(b), 0)
}

func expand(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, rest)
		}
	}
	return p
}

const maxBankFile = 32 << 20

func readCapped(p string) ([]byte, error) {
	p = expand(p)
	st, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if st.Size() > maxBankFile {
		return nil, errors.New("file is over 32 MB")
	}
	return os.ReadFile(p)
}

// writeNew writes an export (plain JSON, the shared format: it is for sharing) and never overwrites a file.
func writeNew(p string, b []byte, what string) string {
	p = expand(p)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "could not write " + p + ": " + err.Error()
	}
	defer f.Close()
	if _, err := f.Write(b); err != nil {
		return "could not write " + p + ": " + err.Error()
	}
	return fmt.Sprintf("%s to %s (%d bytes, plain JSON: it is not encrypted)", what, p, len(b))
}

// reflectDone shows the four steps and whether the reflection can be kept.
func (m tuiModel) reflectDone(msg reflectMsg) (tea.Model, tea.Cmd) {
	m.ai.busy = false
	if msg.err != nil {
		m.flash = "AI Chat: " + msg.err.Error()
		return m, nil
	}
	if msg.peer != aiPeer && m.st.aiConv(msg.peer) == nil {
		return m, nil
	}
	r := msg.res
	var b strings.Builder
	// shortcut: the steps appear together when the model is done, not one by one (the app streams them); stream with a Cmd per step.
	fmt.Fprintf(&b, "1. Think: guides %s; phrases: %s\n", orNone(strings.Join(r.Guides, ", ")), orNone(strings.Join(r.Phrases, "; ")))
	fmt.Fprintf(&b, "2. Pages: %s\n", orNone(strings.Join(r.Pages, ", ")))
	fmt.Fprintf(&b, "3. Answer: %s\n", orNone(r.Answer))
	claims := memory.Claims(r.Answer)
	switch {
	case r.NotInGuides:
		fmt.Fprintf(&b, "4. Check: the guides do not answer this\n")
	case len(r.Unsupported) > 0:
		fmt.Fprintf(&b, "4. Check: not on the pages: %s\n", strings.Join(r.Unsupported, ", "))
	default:
		fmt.Fprintf(&b, "4. Check: %d named menus/buttons, all on the pages; sources %s\n", len(claims), orNone(strings.Join(r.Sources, ", ")))
	}
	if r.CanKeep() {
		m.reflected = &r
		b.WriteString("/remember keeps it.")
	} else {
		m.reflected = nil
		b.WriteString("Not kept: it did not pass the check.")
	}
	m.say(msg.peer, b.String(), false)
	return m, nil
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}
