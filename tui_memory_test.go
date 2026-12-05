package main

import (
	tea "github.com/charmbracelet/bubbletea"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viperfoundation/viper-cli/internal/memory"
)

// AI Chat's memory commands, driven through the real key path with a scripted model (no network, no engine).

const memQ = "Как обменяться публичными ключами без интернета?"

func scriptedModel(seen *[][]chatTurn) func([]chatTurn) (string, error) {
	return func(msgs []chatTurn) (string, error) {
		*seen = append(*seen, msgs)
		p := msgs[len(msgs)-1].Content
		switch {
		case strings.Contains(p, "search phrases"):
			return "Guides: Bluetooth: friends nearby\nexchange public keys offline\nshare public key via Bluetooth\nadd contact without internet\nnearby people\nобмен публичными ключами без интернета\nпубличный ключ через Bluetooth", nil
		case strings.Contains(p, "Guide pages:"):
			return "Без интернета — через Bluetooth рядом: откройте «People nearby»: человек виден над чатами, связь идёт с телефона на телефон (No internet needed).\nSources: bluetooth:0, bluetooth:2", nil
		}
		return "plain answer", nil
	}
}

func memTUI(t *testing.T) (tuiModel, *[][]chatTurn) {
	m := testTUI(t)
	if err := m.st.openAI(testIdentity); err != nil {
		t.Fatal(err)
	}
	seen := new([][]chatTurn)
	m.ai.call = scriptedModel(seen)
	m, _ = press(m, rn('3'))
	return m, seen
}

// run types a line in the AI chat, presses Enter, finishes a model call if one started, and returns the last line shown.
func memRun(t *testing.T, m tuiModel, line string) (tuiModel, string) {
	t.Helper()
	m = typeText(m, line+" ") // the space closes the command palette so Enter sends
	m, cmd := press(m, kEnter)
	if cmd != nil {
		m = feed(m, cmd())
	}
	msgs := m.st.chat(m.current())
	out := msgs[len(msgs)-1].Text
	t.Logf("> %s\n%s", line, out)
	return m, out
}

func TestMemoryReflectRememberRecallInTheTUI(t *testing.T) {
	m, seen := memTUI(t)

	m, out := memRun(t, m, "/reflect "+memQ)
	for _, want := range []string{"1. Think", "2. Pages", "bluetooth:0", "3. Answer", "4. Check", "/remember keeps it"} {
		if !strings.Contains(out, want) {
			t.Fatalf("reflect output lacks %q:\n%s", want, out)
		}
	}
	m, out = memRun(t, m, "/remember")
	id := strings.Fields(strings.TrimPrefix(out, "remembered as "))[0]
	if !strings.HasPrefix(id, "learned:") {
		t.Fatalf("remember: %s", out)
	}
	if _, out = memRun(t, m, "/remember"); !strings.Contains(out, "nothing to remember") {
		t.Fatalf("a second /remember has nothing: %s", out)
	}

	m, out = memRun(t, m, "/memory stats")
	if !strings.Contains(out, "1 experience") || !strings.Contains(out, "1 learned") || !strings.Contains(out, "derived") {
		t.Fatalf("overview: %s", out)
	}
	m, out = memRun(t, m, "/recall exchange public keys offline")
	if !strings.Contains(out, id) || !strings.Contains(out, "graph") {
		t.Fatalf("recall: %s", out)
	}
	m, out = memRun(t, m, "/graph "+id+" --text")
	if !strings.Contains(out, "derived (") || !strings.Contains(out, "degree") {
		t.Fatalf("graph text: %s", out)
	}

	// The next question carries the learned memory first; commands are not part of the model's history.
	*seen = nil
	m, _ = memRun(t, m, "как поделиться ключом с другом рядом, если нет сети?")
	sys := (*seen)[0][0].Content
	if !strings.Contains(sys, "Learned (from earlier questions, checked against the guide pages):") || !strings.Contains(sys, "People nearby") {
		t.Fatalf("system turn lacks the learned memory: %s", sys)
	}
	for _, turn := range (*seen)[0][1:] {
		if strings.Contains(turn.Content, "/memory") || strings.Contains(turn.Content, "remembered as") {
			t.Fatalf("a command leaked into the history: %+v", turn)
		}
	}
	// an unrelated question does not
	*seen = nil
	m, _ = memRun(t, m, "How do I record a voice message?")
	if strings.Contains((*seen)[0][0].Content, "Learned") {
		t.Fatal("unrelated question got the learned memory")
	}

	m, out = memRun(t, m, "/forget "+id)
	if !strings.Contains(out, "forgot") {
		t.Fatal(out)
	}
	if _, out = memRun(t, m, "/forget bluetooth:0"); !strings.Contains(out, "not a learned memory") {
		t.Fatal(out)
	}
}

func TestMemoryIsEncryptedOnDiskAndComesBack(t *testing.T) {
	m, _ := memTUI(t)
	m, _ = memRun(t, m, "/reflect "+memQ)
	m, _ = memRun(t, m, "/remember")
	note := filepath.Join(t.TempDir(), "note.txt")
	os.WriteFile(note, []byte("The door code is kept by Dana.\n\nStandup at nine."), 0600)
	m, out := memRun(t, m, "/knowledge add "+note)
	if !strings.Contains(out, "added note:") {
		t.Fatal(out)
	}
	path := filepath.Join(filepath.Dir(m.st.path), memFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"People nearby", "публичными", "Dana", "learned", "viper-memory-bank"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("memory.enc holds the plaintext %q", secret)
		}
	}
	// a fresh store with the same identity reads it back; another identity does not
	again := &chatStore{path: m.st.path}
	if err := again.openAI(testIdentity); err != nil {
		t.Fatal(err)
	}
	if len(again.mem().Learned("exchange public keys offline")) != 1 || len(again.mem().Passages("door code", 3)) != 1 {
		t.Fatal("memory did not come back")
	}
	other := &chatStore{path: m.st.path}
	if err := other.openAI(newID(t)); err == nil || len(other.mem().Knowledge()) != 0 {
		t.Fatal("another identity must not read the memory")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the unreadable file must be moved aside, not left or overwritten")
	}
}

func TestMemoryExportImportCommands(t *testing.T) {
	m, _ := memTUI(t)
	m, _ = memRun(t, m, "/reflect "+memQ)
	m, out := memRun(t, m, "/remember")
	id := strings.Fields(strings.TrimPrefix(out, "remembered as "))[0]
	dir := t.TempDir()
	all, one := filepath.Join(dir, "all.json"), filepath.Join(dir, "one.json")
	if m, out = memRun(t, m, "/memory export "+all); !strings.Contains(out, "exported") {
		t.Fatal(out)
	}
	if m, out = memRun(t, m, "/memory export "+one+" "+id); !strings.Contains(out, "exported") {
		t.Fatal(out)
	}
	if m, out = memRun(t, m, "/memory export "+all); !strings.Contains(out, "could not write") {
		t.Fatalf("an export must not overwrite: %s", out)
	}
	m, _ = memRun(t, m, "/forget "+id)
	m, out = memRun(t, m, "/memory import "+one)
	if !strings.Contains(out, "1 units") || !strings.Contains(out, "2 links") {
		t.Fatalf("import: %s", out)
	}
	if _, out = memRun(t, m, "/memory import "+all); !strings.Contains(out, "0 units") || !strings.Contains(out, "skipped") {
		t.Fatalf("merge must skip what is there: %s", out)
	}
	kn := filepath.Join(dir, "k.json")
	m, _ = memRun(t, m, "/knowledge add "+filepath.Join(dir, "one.json")) // any text file is a document
	if m, out = memRun(t, m, "/knowledge export "+kn); !strings.Contains(out, "exported") {
		t.Fatal(out)
	}
	b, _ := os.ReadFile(kn)
	if !strings.Contains(string(b), memory.FormatKnowledge) {
		t.Fatal("knowledge export has the wrong format")
	}
}

func TestGraphOverlayKeys(t *testing.T) {
	m, _ := memTUI(t)
	m, out := memRun(t, m, "/graph")
	if !strings.Contains(out, "no links") || m.ov != ovNone {
		t.Fatalf("an empty bank has no graph: %s", out)
	}
	m, _ = memRun(t, m, "/reflect "+memQ)
	m, out = memRun(t, m, "/remember")
	id := strings.Fields(strings.TrimPrefix(out, "remembered as "))[0]
	m, _ = memRun(t, m, "/graph "+id)
	if m.ov != ovGraph || m.gv == nil || m.gv.center != id || len(m.gv.nodes) != 3 {
		t.Fatalf("overlay not open on %s: ov=%v gv=%+v", id, m.ov, m.gv)
	}
	if v := m.View(); !strings.Contains(v, "around "+id) || !strings.Contains(v, "◉") {
		t.Fatalf("overlay view:\n%s", v)
	}
	zoom := m.gv.zoom
	m, _ = press(m, rn('+'))
	if m.gv.zoom <= zoom {
		t.Fatal("+ must zoom in")
	}
	m, _ = press(m, rn('-'), rn('-'))
	if m.gv.zoom >= zoom {
		t.Fatal("- must zoom out")
	}
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyRight})
	if m.gv.panX <= 0 {
		t.Fatal("right must pan")
	}
	m, _ = press(m, rn('n'))
	if m.gv.sel != 1 {
		t.Fatal("n picks the next node")
	}
	m, _ = press(m, kTab)
	if m.gv.types[m.gv.ti] != "derived" {
		t.Fatalf("tab cycles the link type: %q", m.gv.types[m.gv.ti])
	}
	picked := m.gv.nodes[m.gv.sel]
	m, _ = press(m, kEnter)
	if m.gv.center != picked || m.gv.sel != 0 {
		t.Fatalf("enter walks to the picked node: %q, want %q", m.gv.center, picked)
	}
	m, _ = press(m, rn('q'))
	if m.ov != ovNone || m.gv != nil {
		t.Fatal("q closes the overlay")
	}
}
