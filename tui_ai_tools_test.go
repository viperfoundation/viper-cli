package main

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestResolveTargetLikeTheApp(t *testing.T) {
	ts := []aiTarget{{"aa11", "Боря Петров"}, {"bb22", "Anna"}, {"cc33", "Анна"}, {"dd44", "Анатолий"}}
	for q, want := range map[string]string{"Боре": "aa11", "боря петров": "aa11", "@Anna": "bb22", "BB22": "bb22", "анне": "cc33"} {
		if got, _ := resolveTarget(q, ts); got.key != want {
			t.Fatalf("%q -> %q, want %q", q, got.key, want)
		}
	}
	if got, many := resolveTarget("ан", ts); got.key != "" || len(many) != 2 { // Анна and Анатолий: never a guess
		t.Fatalf("ambiguous: %v %v", got, many)
	}
	if got, many := resolveTarget("Вася", ts); got.key != "" || many != nil {
		t.Fatal("nobody")
	}
}

func TestConfirmWord(t *testing.T) {
	for s, want := range map[string]int{"Да.": 1, "Отправляй!": 1, "yes": 1, "Нет": -1, "отмена": -1, "да нет наверное": -1,
		"а какая сегодня погода в Москве и завтра": 0, "": 0} {
		if got := confirmWord(s); got != want {
			t.Fatalf("%q -> %d, want %d", s, got, want)
		}
	}
}

func TestToolContextCarriesContactsAndDate(t *testing.T) {
	c := aiToolContext(time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC), []string{"Боря"})
	if !strings.Contains(c, "2026-12-04 15:00") || !strings.Contains(c, "contacts:\nБоря\n") || !strings.Contains(aiToolSchemas, `"send_message"`) {
		t.Fatal(c)
	}
}

// A send_message call is a draft, never a send; Enter sends it through the ordinary path, Esc drops it.
func TestAIDraftSendsOnlyOnEnter(t *testing.T) {
	m := testTUI(t)
	friend := strings.Repeat("ab", 32)
	m.st.Contacts = append(m.st.Contacts, contact{Key: friend, Name: "Боря"})
	m.tab = tabAI
	m.newAIConv()
	conv := m.current()
	nm, _ := m.aiReply(aiReplyMsg{peer: conv, text: "", calls: []aiToolCall{{"send_message", map[string]string{"to": "Боре", "text": "опоздаю на 10 минут"}}}})
	m = nm.(tuiModel)
	if m.aiDraft == nil || m.aiDraft.to.key != friend || m.aiDraft.problem != "" {
		t.Fatalf("draft: %+v", m.aiDraft)
	}
	for _, s := range m.st.Messages {
		if s.Peer == friend {
			t.Fatal("sent before Enter")
		}
	}
	nm, _ = m.key(tea.KeyMsg{Type: tea.KeyEnter})
	m = nm.(tuiModel)
	sent := false
	for _, s := range m.st.Messages {
		sent = sent || s.Peer == friend && s.Mine && s.Text == "опоздаю на 10 минут"
	}
	if !sent || m.aiDraft != nil {
		t.Fatalf("enter: sent %v draft %v", sent, m.aiDraft)
	}
	nm, _ = m.aiReply(aiReplyMsg{peer: conv, calls: []aiToolCall{{"send_message", map[string]string{"to": "Вася", "text": "x"}}}})
	m = nm.(tuiModel)
	if m.aiDraft == nil || !strings.Contains(m.aiDraft.problem, "Вася") {
		t.Fatalf("unknown: %+v", m.aiDraft)
	}
	nm, _ = m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if nm.(tuiModel).aiDraft != nil {
		t.Fatal("esc keeps the draft")
	}
}
