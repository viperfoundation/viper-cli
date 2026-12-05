package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viperfoundation/viper-cli/internal/aipack"
)

func askFake(t *testing.T, m tuiModel, q string) (tuiModel, string) {
	t.Helper()
	var sys string
	m.ai.call = func(msgs []chatTurn) (string, error) { sys = msgs[0].Content; return "ok", nil }
	m, _ = press(m, rn('3'))
	m = typeText(m, q)
	m, cmd := press(m, kEnter)
	m = feed(m, cmd())
	return m, sys
}

func TestKnowledgePagesReachTheChatModel(t *testing.T) {
	_, sys := askFake(t, testTUI(t), "how do I exchange public keys without internet?")
	for _, want := range []string{"[Knowledge]", "[about] About Viper:", "Guide pages:", "Источник: <page id>", "[End of knowledge]"} {
		if !strings.Contains(sys, want) {
			t.Fatalf("system lacks %q:\n%s", want, sys)
		}
	}
	if n := strings.Count(sys, "\n[") - 1; n > 5 || strings.Count(sys, "\n\n[") < 2 {
		t.Logf("pages: %d", n)
	}
}

func TestKnowledgeRussianQuestionGetsRussianPages(t *testing.T) {
	ru := knowledgeSection("обмен публичными ключами без интернета", knowData{})
	en := knowledgeSection("exchange public keys without internet", knowData{})
	top := aipack.TopPages("обмен публичными ключами без интернета", 1)[0]
	if !strings.Contains(ru, top.RU) || strings.Contains(ru, top.EN) {
		t.Fatalf("Russian question did not get the RU half of %s", top.ID)
	}
	top = aipack.TopPages("exchange public keys without internet", 1)[0]
	if !strings.Contains(en, top.EN) || strings.Contains(en, top.RU) {
		t.Fatalf("English question did not get the EN half of %s", top.ID)
	}
}

func TestKnowledgeUnrelatedQuestionStillGetsFactsAndRule(t *testing.T) {
	s := knowledgeSection("what is the capital of France", knowData{})
	if !strings.Contains(s, aipack.Facts) || !strings.Contains(s, "Источник: none") {
		t.Fatalf("facts or rule missing:\n%s", s)
	}
	if len([]rune(s)) > knowBudget {
		t.Fatalf("section is %d runes, over the budget", len([]rune(s)))
	}
}

func TestKnowledgeSwitchedOffGuideIsExcluded(t *testing.T) {
	q := "how do I exchange public keys without internet?"
	g, _, _ := strings.Cut(aipack.TopPages(q, 1)[0].ID, ":")
	d := knowData{}
	d.toggleGuide(g)
	for _, p := range aipack.TopPagesOff(q, 8, d.off()) {
		if strings.HasPrefix(p.ID, g+":") {
			t.Fatalf("guide %s is off but page %s came", g, p.ID)
		}
	}
	for _, c := range aipack.CandidatesOff(q, d.off()) {
		if strings.HasPrefix(c.ID, g+":") {
			t.Fatalf("pack candidate %s from a guide that is off", c.ID)
		}
	}
	if s := knowledgeSection(q, d); strings.Contains(s, "["+g+":") {
		t.Fatalf("prompt has a page of the off guide %s", g)
	}
	d.toggleGuide(g)
	if len(d.GuidesOff) != 0 {
		t.Fatal("second toggle did not switch it on")
	}
}

func TestKnowledgeOwnItemReachesThePrompt(t *testing.T) {
	m := testTUI(t)
	if msg := m.st.Know.put("", "Office wifi", "The office wifi password is blue-heron-42"); msg != "" {
		t.Fatal(msg)
	}
	m.st.Know.put("", "Cats", "Cats sleep a lot")
	_, sys := askFake(t, m, "what is the office wifi password?")
	if !strings.Contains(sys, "My knowledge:\n## Office wifi\nThe office wifi password is blue-heron-42") || strings.Contains(sys, "Cats sleep") {
		t.Fatalf("item not picked right:\n%s", sys)
	}
	m.st.Know.Items[0].Off = true
	if s := knowledgeSection("what is the office wifi password?", m.st.Know); strings.Contains(s, "blue-heron") {
		t.Fatal("a switched-off item was sent")
	}
}

func TestKnowledgeEncryptedRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st, _ := loadStore(filepath.Join(dir, chatsFile))
	st.openAI(testIdentity)
	st.Know.toggleGuide("calls")
	st.Know.put("", "Secret title", "secret body text")
	if err := st.save(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, knowFileName))
	if err != nil || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "calls") {
		t.Fatalf("file missing or readable: %v", err)
	}
	back, _ := loadStore(filepath.Join(dir, chatsFile))
	if err := back.openAI(testIdentity); err != nil {
		t.Fatal(err)
	}
	if len(back.Know.GuidesOff) != 1 || back.Know.GuidesOff[0] != "calls" || len(back.Know.Items) != 1 || back.Know.Items[0].Text != "secret body text" {
		t.Fatalf("round trip: %+v", back.Know)
	}
	if _, err := openFile(knowMagic, knowInfo, make([]byte, 32), raw); err == nil {
		t.Fatal("opened with another key")
	}
	tmp, _ := loadStore("")
	tmp.openAI(testIdentity)
	tmp.Know.put("", "a", "b")
	tmp.save()
	if _, err := os.Stat(filepath.Join(dir, "none")); err == nil {
		t.Fatal("unexpected file")
	}
}
