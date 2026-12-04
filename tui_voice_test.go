package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type fakeVoice struct{ stops, cancels int }

func (f *fakeVoice) Listen() (string, error) { return "привет", nil }
func (f *fakeVoice) Stop()                   { f.stops++ }
func (f *fakeVoice) Cancel()                 { f.cancels++ }
func (f *fakeVoice) Level() float64          { return 0.05 }

func TestOrbFrameIsARoundLitSphere(t *testing.T) {
	for _, ph := range []voicePhase{vListen, vThink, vSpeak, vLoading, vError} {
		lines := orbFrame(1.3, 0.05, ph)
		if len(lines) != orbH {
			t.Fatalf("phase %d: %d lines", ph, len(lines))
		}
		mid, top := ansi.Strip(lines[orbH/2]), ansi.Strip(lines[0])
		if w := len([]rune(mid)); w != orbW {
			t.Fatalf("phase %d: middle row is %d wide", ph, w)
		}
		if strings.Count(mid, " ") >= strings.Count(top, " ") { // round: the middle is fuller than the top
			t.Fatalf("phase %d: not a sphere:\n%s\n%s", ph, top, mid)
		}
	}
}

func TestSpeakableDropsMarkdownAndCode(t *testing.T) {
	got := speakable("**Да**, открой `Settings` → https://x.y\n```\ncode\n```\n# Готово")
	if strings.ContainsAny(got, "*`#") || strings.Contains(got, "http") || strings.Contains(got, "code") || !strings.Contains(got, "Готово") {
		t.Fatalf("%q", got)
	}
	if sayVoice("привет") != "Milena" || sayVoice("hello") != "Samantha" {
		t.Fatal("voice by script")
	}
}

// Heard text goes to the open conversation like typed text; Esc leaves voice mode and drops the phrase.
func TestVoiceHeardAsksTheModelAndEscLeaves(t *testing.T) {
	m := testTUI(t)
	m.tab = tabAI
	m.newAIConv()
	asked := ""
	m.ai.call = func(turns []chatTurn) (string, error) { asked = turns[len(turns)-1].Content; return "ok", nil }
	f := &fakeVoice{}
	voiceEng = f
	defer func() { voiceEng = nil }()
	m.voice = &voiceState{peer: m.current()}
	m.voice.phase = vListen
	nm, cmd, ok := m.voiceMsg(voiceHeardMsg{text: " привет "})
	m = nm.(tuiModel)
	if !ok || !m.voice.fixing || cmd == nil {
		t.Fatalf("heard: not fixing first")
	}
	fixed := cmd().(voiceFixed)
	if fixed.heard != "привет" || fixed.text != "ok" { // the fake model answers "ok" to the fix prompt too
		t.Fatalf("fix: %#v", fixed)
	}
	nm, cmd, _ = m.voiceMsg(voiceFixed{"привет", "привет"})
	m = nm.(tuiModel)
	if m.voice.phase != vThink || m.voice.fixing || m.voice.heard != "привет" || !m.ai.busy || cmd == nil {
		t.Fatalf("heard: phase %d heard %q busy %v", m.voice.phase, m.voice.heard, m.ai.busy)
	}
	if msg := cmd(); msg != nil {
		if r, ok := msg.(aiReplyMsg); !ok || r.text != "ok" || asked != "привет" {
			t.Fatalf("asked %q got %#v", asked, msg)
		}
	}
	m.voice.phase = vListen
	nm2, _ := m.voiceKey(tea.KeyMsg{Type: tea.KeyEsc})
	m = nm2.(tuiModel)
	if m.voice != nil || f.cancels != 1 {
		t.Fatalf("esc: voice %v cancels %d", m.voice, f.cancels)
	}
}

// The fix is the app's: names only toward listed contacts; a long reply (an answer) or an empty one keeps the heard text.
func TestVoiceFixPromptAndAccept(t *testing.T) {
	p := voiceFixPrompt("напиши боре", []string{"Боря"})
	if !strings.Contains(p, "Contacts:\nБоря") || !strings.HasSuffix(p, "Transcript: напиши боре") {
		t.Fatalf("%q", p)
	}
	if strings.Contains(voiceFixPrompt("x", nil), "Contacts:") {
		t.Fatal("no contacts, no list")
	}
	cases := map[string]string{
		"<think>hm</think>\nCorrected: \"Напиши Боре\"\nextra": "Напиши Боре",
		"":                           "напиши боре",
		strings.Repeat("слово ", 20): "напиши боре",
	}
	for raw, want := range cases {
		if got := voiceFixAccept(raw, "напиши боре"); got != want {
			t.Fatalf("%q -> %q, want %q", raw, got, want)
		}
	}
}
