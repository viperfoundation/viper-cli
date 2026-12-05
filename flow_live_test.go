package main

// The whole Hindsight flow in the CLI on a copy of the server bank, with a live model (Ollama, OpenAI-compatible):
// Recall does not know -> Reflect -> Remember -> Recall finds it -> AI Chat uses it. Skipped unless VIPER_FLOW_OUT is set.
//
//	VIPER_FLOW_OUT=~/Desktop/viper-hindsight/cli-flow go test -tags viperllm,ble -run TestLiveHindsightFlow -count=1 -timeout 30m .
//
// VIPER_FLOW_BANK (the viper-memory-bank file), VIPER_FLOW_MODEL (default gpt-oss:20b) and VIPER_FLOW_URL (default
// http://127.0.0.1:11434) override the defaults. Output: cli-flow.json, screen-*.txt (Memory screen at 100x40),
// learned-document.txt.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/viperfoundation/viper-cli/internal/memory"
)

type flowHit struct {
	Rank    int     `json:"rank"`
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	Ways    string  `json:"ways"`
	Score   float64 `json:"score"`
	Learned bool    `json:"learned"`
}

type flowRecall struct {
	Question    string    `json:"question"`
	LearnedRank int       `json:"learned_rank"` // 0 = no learned memory among the first 20
	Top5        []flowHit `json:"top5"`
}

type flowChat struct {
	Question     string   `json:"question"`
	Answer       string   `json:"answer"`
	LearnedBlock bool     `json:"learned_block_in_prompt"`
	GuidePages   []string `json:"guide_pages_in_prompt"`
	RawAnswer    string   `json:"raw_answer"`
	Seconds      float64  `json:"seconds"`
}

func flowRecallOf(mem *memory.Store, q string) flowRecall {
	r := flowRecall{Question: q}
	for i, h := range mem.Recall(q, 20) {
		var ways []string
		for _, w := range []string{"words", "graph"} {
			if h.Ways[w] {
				ways = append(ways, w)
			}
		}
		learned := isLearned(h.Unit)
		if learned && r.LearnedRank == 0 {
			r.LearnedRank = i + 1
		}
		if i < 5 {
			r.Top5 = append(r.Top5, flowHit{i + 1, h.Unit.ID, h.Unit.Kind, strings.Join(ways, "+"), h.Score, learned})
		}
	}
	return r
}

func TestLiveHindsightFlow(t *testing.T) {
	out := os.Getenv("VIPER_FLOW_OUT")
	if out == "" {
		t.Skip("set VIPER_FLOW_OUT to run the live flow")
	}
	home, _ := os.UserHomeDir()
	out = expand(out)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(out, 0o755))
	bankPath := os.Getenv("VIPER_FLOW_BANK")
	if bankPath == "" {
		bankPath = filepath.Join(home, "Desktop/viper-hindsight/data/viper-guides-ollama-copy.viper-memory.json")
	}
	model, url := os.Getenv("VIPER_FLOW_MODEL"), os.Getenv("VIPER_FLOW_URL")
	if model == "" {
		model = "gpt-oss:20b"
	}
	if url == "" {
		url = "http://127.0.0.1:11434"
	}
	qs := []string{"обмен публичными ключами без интернета"} // Russian only
	res := map[string]any{"model": model, "bank_file": bankPath, "questions": qs}

	// 1. a fresh store, started from the server copy
	m := testTUI(t)
	must(m.st.openAI(testIdentity))
	m.st.Mem = memory.New()
	mem := m.st.mem()
	raw, err := os.ReadFile(bankPath)
	must(err)
	imp, err := mem.Import(raw)
	must(err)
	res["import"] = imp
	if imp.Guides != 148 || imp.Units != 0 || imp.Skipped != 0 {
		t.Fatalf("the copy should be this client's own 148 guide pages: %+v", imp)
	}
	res["bank_counts"] = mem.Counts()

	hc := &http.Client{Timeout: 25 * time.Minute}
	kbPath := os.Getenv("VIPER_FLOW_KB")
	if kbPath == "" {
		kbPath = filepath.Join(home, "Desktop/viper-hindsight/data/viper-guides-kb.viper-knowledge.json")
	}
	kbRaw, err := os.ReadFile(kbPath)
	must(err)
	kbAdded, kbGuides, err := mem.ImportKnowledgeFull(kbRaw)
	must(err)
	res["kb_file"], res["kb_import"] = kbPath, map[string]int{"added": kbAdded, "guide_pages_already_here": kbGuides}
	if kbGuides != 148 || kbAdded != 0 {
		t.Fatalf("the kb copy should be this client's own 148 guide pages: added %d guides %d", kbAdded, kbGuides)
	}
	var lastSys, lastRaw string
	m.ai.call = func(msgs []chatTurn) (string, error) {
		lastSys = msgs[0].Content
		a, err := chatCompletion(hc, url, model, msgs)
		lastRaw = a
		return a, err
	}
	m, _ = press(m, rn('3'))
	ask := func(q string) flowChat { // the path the TUI uses: a new conversation, the question typed, Enter
		m.newAIConv()
		lastSys, lastRaw = "", ""
		t0 := time.Now()
		m = typeText(m, q)
		var cmd tea.Cmd
		m, cmd = press(m, kEnter)
		if cmd != nil {
			m = feed(m, cmd())
		}
		msgs := m.st.chat(m.current())
		c := flowChat{Question: q, Seconds: time.Since(t0).Seconds(), LearnedBlock: strings.Contains(lastSys, "Learned (from earlier questions"), RawAnswer: lastRaw}
		for _, l := range strings.Split(lastSys, "\n") {
			if strings.HasPrefix(l, "[") && strings.Contains(l, "] ") && !strings.HasPrefix(l, "[Knowledge") && !strings.HasPrefix(l, "[End") {
				c.GuidePages = append(c.GuidePages, l[:strings.Index(l, "]")+1])
			}
		}
		if len(msgs) > 0 {
			c.Answer = msgs[len(msgs)-1].Text
		}
		t.Logf("chat %q (%.0fs, learned block %v): %.200s", q, c.Seconds, c.LearnedBlock, c.Answer)
		return c
	}
	dump := func(name, text string) { must(os.WriteFile(filepath.Join(out, name), []byte(text), 0o644)) }
	m.w, m.h = 100, 40

	// 2. before: Recall and chat
	var before []flowRecall
	for _, q := range qs {
		before = append(before, flowRecallOf(mem, q))
	}
	res["recall_before"] = before
	var chatBefore []flowChat
	for _, q := range qs {
		chatBefore = append(chatBefore, ask(q))
	}
	res["chat_before"] = chatBefore

	// 3. the Memory screen: Recall before
	m, _ = press(m, kCtrlO)
	if m.ov != ovMemory {
		t.Fatal("Memory screen did not open")
	}
	dump("screen-0-banks.txt", screen(m))
	m = typeText(m, qs[0])
	m, _ = press(m, kEnter)
	dump("screen-1-recall-before.txt", screen(m))

	// 4. Reflect on the Russian question, step by step, timed
	m = gotoMemTab(t, m, msReflect)
	m = typeText(m, qs[0])
	m, cmd := press(m, kEnter)
	type step struct {
		Step    string  `json:"step"`
		Seconds float64 `json:"seconds_since_previous"`
	}
	var steps []step
	last := time.Now()
	for i := 0; cmd != nil && i < 30; i++ {
		msg := cmd()
		name := "step"
		switch msg.(type) {
		case memDoneMsg:
			name = "answer+check"
		case memStepMsg:
			name = map[bool]string{true: "pages", false: "think"}[len(msg.(memStepMsg).res.Pages) > 0]
		}
		steps = append(steps, step{name, time.Since(last).Seconds()})
		last = time.Now()
		x, c := m.Update(msg)
		m, cmd = x.(tuiModel), c
	}
	rf := m.ms.rf
	res["reflect"] = map[string]any{"question": qs[0], "guides": rf.Guides, "phrases": rf.Phrases, "pages": rf.Pages, "answer": rf.Answer,
		"sources": rf.Sources, "unsupported": rf.Unsupported, "not_in_guides": rf.NotInGuides, "can_keep": rf.CanKeep(),
		"claims": memory.Claims(rf.Answer), "steps": steps, "error": m.ms.rfErr}
	dump("screen-2-reflect-after-answer.txt", screen(m))

	// 5. Remember (only a checked answer can be kept), then Recall again on the same screen
	if rf.CanKeep() {
		m, _ = press(m, rn('r'))
		res["remembered"] = m.ms.kept
		dump("screen-2b-reflect-remembered.txt", screen(m))
		m, _ = press(m, rn('g'))
	} else {
		res["remembered"] = ""
		m, _ = press(m, rn('g')) // the same question in Recall, to show nothing changed
	}
	dump("screen-3-recall-after.txt", screen(m))
	m = gotoMemTab(t, m, msDocs)
	dump("screen-4-documents.txt", screen(m))
	if id := m.ms.kept; id != "" {
		if d := mem.Documents(); len(d) > 0 && d[0].ID == id {
			dump("learned-document.txt", d[0].Text)
		}
	}
	// the knowledge bank: its documents (the guide pages) and the same question searched there
	m, _ = press(m, rn('b'))
	dump("screen-5-kb-documents.txt", screen(m))
	m = gotoMemTab(t, m, msRecall)
	m = typeText(m, qs[0])
	m, _ = press(m, kEnter)
	dump("screen-6-kb-recall.txt", screen(m))
	m, _ = press(m, kEsc) // the input is left already after Enter: this closes the screen

	// 6. after: Recall and chat
	var after []flowRecall
	for _, q := range qs {
		after = append(after, flowRecallOf(mem, q))
	}
	res["recall_after"] = after
	var chatAfter []flowChat
	for _, q := range qs {
		chatAfter = append(chatAfter, ask(q))
	}
	res["chat_after"] = chatAfter

	b, _ := json.MarshalIndent(res, "", " ")
	dump("cli-flow.json", string(b))
	for i, q := range qs {
		t.Logf("%q: learned rank before %d, after %d", q, before[i].LearnedRank, after[i].LearnedRank)
	}
	t.Logf("reflect: can_keep=%v unsupported=%v steps=%+v", rf.CanKeep(), rf.Unsupported, steps)
}
