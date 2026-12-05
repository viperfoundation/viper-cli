package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The Memory screen (tui_memscreen.go) driven with key messages; a scripted model, no network.

var kCtrlO = tea.KeyMsg{Type: tea.KeyCtrlO}

func memScreenTUI(t *testing.T) tuiModel {
	m, _ := memTUI(t)
	m, _ = press(m, kCtrlO)
	if m.ov != ovMemory || m.ms == nil {
		t.Fatal("Ctrl+O did not open the Memory screen")
	}
	return m
}

func screen(m tuiModel) string { return ansi.Strip(m.View()) }

func gotoMemTab(t *testing.T, m tuiModel, tab int) tuiModel {
	t.Helper()
	for i := 0; i < 8 && m.ms.tab != tab; i++ {
		m, _ = press(m, kTab)
	}
	if m.ms.tab != tab {
		t.Fatalf("could not reach tab %d", tab)
	}
	return m
}

// drive runs a command chain to its end (a reflection sends its steps one by one).
func driveCmds(m tuiModel, cmd tea.Cmd) tuiModel {
	for i := 0; cmd != nil && i < 30; i++ {
		x, c := m.Update(cmd())
		m, cmd = x.(tuiModel), c
	}
	return m
}

func mustHave(t *testing.T, v string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(v, w) {
			t.Fatalf("screen lacks %q:\n%s", w, v)
		}
	}
}

// learn runs Reflect and Remember through the screen and returns the learned id.
func learn(t *testing.T, m tuiModel) (tuiModel, string) {
	m = gotoMemTab(t, m, msReflect)
	m = typeText(m, memQ)
	m, cmd := press(m, kEnter)
	m = driveCmds(m, cmd)
	m, _ = press(m, rn('r'))
	if !strings.HasPrefix(m.ms.kept, "learned:") {
		t.Fatalf("not remembered: %q\n%s", m.ms.msg, screen(m))
	}
	return m, m.ms.kept
}

func TestMemoryScreenOpensAndClosesWithKeysInTheFooter(t *testing.T) {
	m := memScreenTUI(t)
	v := screen(m)
	mustHave(t, v, "Memory", "1 Recall", "2 Reflect", "3 Documents", "4 Memories", "5 Graph", "6 Stats", "Banks", "viper-guides", "viper-guides-kb", "Enter runs")
	m, _ = press(m, kEsc) // leaves the input
	mustHave(t, screen(m), "Esc", "Tab tabs")
	m, _ = press(m, kEsc)
	if m.ov != ovNone || m.ms != nil {
		t.Fatal("Esc did not close the screen")
	}
	// /memory with no arguments opens it too
	m = typeText(m, "/memory ")
	m, _ = press(m, kEnter)
	if m.ov != ovMemory {
		t.Fatal("/memory did not open the screen")
	}
}

func TestMemoryScreenEveryTabOnAnEmptyBankAt80x24(t *testing.T) {
	m := memScreenTUI(t)
	m.w, m.h = 80, 24
	empty := map[int]string{msRecall: "Ask in any words", msReflect: "answers", msDocs: "documents", msMemories: "memories", msGraph: "no links", msStats: "0 learned"}
	for tab := msRecall; tab <= msStats; tab++ {
		m = gotoMemTab(t, m, tab)
		v := screen(m)
		mustHave(t, v, empty[tab])
		lines := strings.Split(v, "\n")
		if len(lines) > 24 {
			t.Fatalf("tab %d: %d lines at 80x24", tab, len(lines))
		}
		for _, l := range lines {
			if lipgloss.Width(l) > 80 {
				t.Fatalf("tab %d: line wider than 80: %q", tab, l)
			}
		}
	}
	m, _ = press(m, rn('b')) // the knowledge bank, empty
	m = gotoMemTab(t, m, msDocs)
	mustHave(t, screen(m), "148 documents", "guide")
	m = gotoMemTab(t, m, msMemories)
	mustHave(t, screen(m), "passages", "guide")
	m, _ = press(m, kEnter, rn('d'), rn('f'), rn('j'), rn('k')) // keys on nothing must not panic
	m = gotoMemTab(t, m, msRecall)
	m = typeText(m, "zzzxqq")
	m, _ = press(m, kEnter)
	mustHave(t, screen(m), "Nothing found")
}

func TestMemoryScreenReflectShowsStepsThenRememberThenBeforeAfterRecall(t *testing.T) {
	m := memScreenTUI(t)
	// before: Recall brings no learned memory for the question in other words
	m = typeText(m, "exchange public keys offline")
	m, _ = press(m, kEnter)
	before := screen(m)
	mustHave(t, before, "memories ·", " ms")
	if strings.Contains(before, "★") {
		t.Fatalf("a learned memory before Remember:\n%s", before)
	}

	m = gotoMemTab(t, m, msReflect)
	m = typeText(m, memQ)
	m, cmd := press(m, kEnter)
	if !m.ms.rfRunning || cmd == nil {
		t.Fatal("reflection did not start")
	}
	x, cmd := m.Update(cmd()) // the first step lands: phrases and guides, nothing else yet
	m = x.(tuiModel)
	mustHave(t, screen(m), "1 Think", "working")
	if strings.Contains(screen(m), "3 Answer") {
		t.Fatal("the answer is shown before it landed")
	}
	m = driveCmds(m, cmd)
	mustHave(t, screen(m), "2 Pages", "3 Answer", "People nearby", "4 Check", "✔", "r remembers it")
	if m.ai.busy {
		t.Fatal("the model stays busy after the reflection")
	}

	m, _ = press(m, rn('r'))
	id := m.ms.kept
	mustHave(t, screen(m), "remembered as "+id, "g: Recall")
	n := len(m.st.mem().Links())
	m, _ = press(m, rn('r')) // a second r does not keep it twice
	if len(m.st.mem().Links()) != n {
		t.Fatal("kept twice")
	}

	m, _ = press(m, rn('g')) // one key: the same question in Recall
	after := screen(m)
	mustHave(t, after, "Recall ›", id, "★", "experience")
	top := -1
	for i, h := range m.ms.hits {
		if h.id == id && h.learned && i < 3 {
			top = i
		}
	}
	if m.ms.tab != msRecall || top < 0 {
		t.Fatalf("the learned memory should be among the first hits: %d hits", len(m.ms.hits))
	}
	m.ms.rsel = top
	m, _ = press(m, kEnter)
	mustHave(t, screen(m), "People nearby", id) // Enter shows the full text
}

func TestMemoryScreenReflectThatFailsTheCheckCannotBeRemembered(t *testing.T) {
	m := memScreenTUI(t)
	m.ai.call = func(msgs []chatTurn) (string, error) {
		if strings.Contains(msgs[0].Content, "search phrases") {
			return "Bluetooth nearby", nil
		}
		return "Нажмите «Поделиться» → «Bluetooth».\nSources: bluetooth:1", nil
	}
	m = gotoMemTab(t, m, msReflect)
	m = typeText(m, memQ)
	m, cmd := press(m, kEnter)
	m = driveCmds(m, cmd)
	mustHave(t, screen(m), "✘ not on the pages", "Поделиться", "not kept")
	m, _ = press(m, rn('r'))
	if m.ms.kept != "" || m.st.mem().Counts().Learned != 0 {
		t.Fatal("an unchecked answer was kept")
	}
}

func TestMemoryScreenDocumentsConfirmDeleteAddExportImport(t *testing.T) {
	m := memScreenTUI(t)
	m, id := learn(t, m)
	m = gotoMemTab(t, m, msDocs)
	mustHave(t, screen(m), id, "learned", "guide")
	// n keeps, any other key than y keeps
	m, _ = press(m, rn('d'))
	mustHave(t, screen(m), "Delete "+id, "y confirms")
	m, _ = press(m, rn('n'))
	if m.st.mem().Counts().Learned != 1 {
		t.Fatal("deleted without a y")
	}
	mustHave(t, screen(m), "kept")
	// a guide page cannot be deleted at all
	m, _ = press(m, rn('j'), rn('d'))
	if m.ms.confirm != "" {
		t.Fatal("asked to delete a guide page")
	}
	mustHave(t, screen(m), "guide pages stay")
	m, _ = press(m, rn('k'), rn('d'), rn('y'))
	if m.st.mem().Counts().Learned != 0 || len(m.st.mem().Links()) != 0 {
		t.Fatal("y did not delete")
	}

	// add a text file to the knowledge bank, export it, import it into a clean bank
	dir := t.TempDir()
	note := filepath.Join(dir, "note.txt")
	os.WriteFile(note, []byte("The door code is kept by Dana.\n\nStandup at nine."), 0600)
	m, _ = press(m, rn('b'))
	m = gotoMemTab(t, m, msDocs)
	m, _ = press(m, rn('a'))
	mustHave(t, screen(m), "Add text file", "Enter runs")
	m = typeText(m, note)
	m, _ = press(m, kEnter)
	mustHave(t, screen(m), "added note:", "note")
	out := filepath.Join(dir, "k.json")
	m, _ = press(m, rn('E'))
	m = typeText(m, out)
	m, _ = press(m, kEnter)
	b, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(b), "viper-knowledge-bank") {
		t.Fatalf("export: %v %s", err, b)
	}
	m, _ = press(m, rn('d'))
	mustHave(t, screen(m), "Delete note:")
	m, _ = press(m, rn('y'))
	if len(m.st.mem().Knowledge()) != 0 {
		t.Fatal("knowledge document not deleted")
	}
	m, _ = press(m, rn('i'))
	m = typeText(m, out)
	m, _ = press(m, kEnter)
	mustHave(t, screen(m), "imported 1 new documents")
	m = gotoMemTab(t, m, msRecall)
	m = typeText(m, "who keeps the door code")
	m, _ = press(m, kEnter)
	mustHave(t, screen(m), "note", "Dana")
	if err := os.WriteFile(filepath.Join(dir, "bin"), []byte{0, 1, 2}, 0600); err != nil {
		t.Fatal(err)
	}
	m = gotoMemTab(t, m, msDocs)
	m, _ = press(m, rn('a'))
	m = typeText(m, filepath.Join(dir, "bin"))
	m, _ = press(m, kEnter)
	mustHave(t, screen(m), "not a text file")
}

func TestMemoryScreenExportOneDocumentOfTheAIBank(t *testing.T) {
	m := memScreenTUI(t)
	m, id := learn(t, m)
	m = gotoMemTab(t, m, msDocs)
	out := filepath.Join(t.TempDir(), "one.json")
	m, _ = press(m, rn('e'))
	m = typeText(m, out)
	m, _ = press(m, kEnter)
	b, _ := os.ReadFile(out)
	if !strings.Contains(string(b), "viper-memory-bank") || !strings.Contains(string(b), id) {
		t.Fatalf("one-document export: %s", b)
	}
	m, _ = press(m, rn('e')) // typing a path that exists must not overwrite it
	m = typeText(m, out)
	m, _ = press(m, kEnter)
	mustHave(t, screen(m), "could not write")
}

func TestMemoryScreenMemoriesFilterForgetAndWheel(t *testing.T) {
	m := memScreenTUI(t)
	m, id := learn(t, m)
	m = gotoMemTab(t, m, msMemories)
	mustHave(t, screen(m), "all types", "★", id)
	m, _ = press(m, rn('t')) // world
	if strings.Contains(screen(m), id) {
		t.Fatal("the world filter shows an experience")
	}
	m, _ = press(m, rn('t')) // experience
	mustHave(t, screen(m), "1 memories", id)
	m, _ = press(m, rn('f'))
	mustHave(t, screen(m), "Forget "+id, "y confirms")
	m, _ = press(m, rn('x'))
	if m.st.mem().Counts().Learned != 1 {
		t.Fatal("forgot without a y")
	}
	m, _ = press(m, rn('f'), rn('y'))
	if m.st.mem().Counts().Learned != 0 {
		t.Fatal("y did not forget")
	}
	m, _ = press(m, rn('t'), rn('t')) // observation, then all
	m, _ = press(m, rn('t'))          // world
	m.ms.ki = 0
	mustHave(t, screen(m), "all types")
	before := m.ms.msel
	x, _ := m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	m = x.(tuiModel)
	if m.ms.msel != before+3 {
		t.Fatalf("wheel down moved the selection from %d to %d", before, m.ms.msel)
	}
	x, _ = m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp})
	if x.(tuiModel).ms.msel != before {
		t.Fatal("wheel up")
	}
	m, _ = press(m, kEnter)
	mustHave(t, screen(m), "world")
}

func TestMemoryScreenGraphListsNeighbours(t *testing.T) {
	m := memScreenTUI(t)
	m, _ = learn(t, m)
	m = gotoMemTab(t, m, msGraph)
	v := screen(m)
	mustHave(t, v, "whole memory", "nodes", "selected", "links", "derived", "●")
	if m.ms.g == nil || len(m.ms.g.nodes) != 3 {
		t.Fatalf("graph: %+v", m.ms.g)
	}
	m, _ = press(m, rn('n'))
	if m.ms.g.sel != 1 {
		t.Fatal("n")
	}
	mustHave(t, screen(m), "← derived learned:") // a guide page's link back to the learned memory
	m, _ = press(m, kEnter)
	mustHave(t, screen(m), "around "+m.ms.g.center)
	m, _ = press(m, rn('+'), rn('-'), rn('t'))
	mustHave(t, screen(m), "derived")
}

func TestMemoryScreenStatsAndBankSwitch(t *testing.T) {
	m := memScreenTUI(t)
	m, _ = learn(t, m)
	m = gotoMemTab(t, m, msStats)
	mustHave(t, screen(m), "1 learned", "experience 1", "derived", "Knowledge bank")
	m, _ = press(m, rn('b'))
	mustHave(t, screen(m), "▸ viper-guides-kb")
	m, _ = press(m, rn('2'))
	mustHave(t, screen(m), "viper bank") // Reflect is for the viper bank
	m, _ = press(m, rn('b'))
	mustHave(t, screen(m), "▸ viper-guides ")
}
