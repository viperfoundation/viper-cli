package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func init() { settingsPath = "" } // tests never write viper_settings.json into the repo

// langTUI is a test TUI with settings saved under a temp dir and the language reset afterwards.
func langTUI(t *testing.T) (tuiModel, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), settingsFile)
	was := settingsPath
	settingsPath = p
	uiRU.Store(false)
	t.Cleanup(func() { settingsPath = was; uiRU.Store(false) })
	return testTUI(t), p
}

func TestLangDefaultEnglishThenRussian(t *testing.T) {
	m, _ := langTUI(t)
	ref := &mediaRef{Kind: kindVoice, DurMs: 23600, File: "x"}
	if got := ref.line(); got != "🎤 voice 0:23" {
		t.Fatalf("default: %q", got)
	}
	m.st.Messages = append(m.st.Messages, storedMsg{ID: "a", Peer: m.me, Text: ref.line(), Media: ref})
	m.setLang(true)
	if got := ref.line(); got != "🎤 голосовое 0:23" || m.st.Messages[0].Text != got {
		t.Fatalf("russian: %q / stored %q", got, m.st.Messages[0].Text)
	}
	if !strings.Contains(m.View(), "Настройки") || !strings.Contains(helpView(), "Клавиши") {
		t.Fatalf("tab bar or help not Russian:\n%s", m.View())
	}
	m.setLang(false)
	if ref.line() != "🎤 voice 0:23" || !strings.Contains(m.View(), "Settings") {
		t.Fatal("back to English failed")
	}
}

func TestLangPersistAndFlag(t *testing.T) {
	m, p := langTUI(t)
	m.setLang(true)
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), `"ru"`) {
		t.Fatalf("saved: %s", b)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	uiRU.Store(false)
	if err := initLang("", p); err != nil || !uiRU.Load() {
		t.Fatalf("reload: ru=%v err=%v", uiRU.Load(), err)
	}
	if err := initLang("en", p); err != nil || uiRU.Load() { // -lang overrides the file, for this run
		t.Fatal("-lang en did not override")
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), `"ru"`) {
		t.Fatal("-lang must not rewrite the file")
	}
	if initLang("de", p) == nil {
		t.Fatal("bad -lang accepted")
	}
	if err := initLang("", ""); err != nil || uiRU.Load() { // -temp: nothing on disk, English
		t.Fatal("temp default")
	}
	m.setLang(true)
	settingsPath = ""
	m.setLang(false) // -temp: memory only, no file written
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), `"ru"`) {
		t.Fatal("temp mode wrote the file")
	}
}

func TestSettingsScreenPaletteAndClick(t *testing.T) {
	m, _ := langTUI(t)
	m.input.SetValue("/")
	m.focusTo(focusInput)
	if !strings.Contains(names(m.palette()), "/settings") {
		t.Fatalf("palette: %s", names(m.palette()))
	}
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyCtrlS})
	if m.tab != tabSettings || !strings.Contains(m.View(), "English") {
		t.Fatalf("ctrl+s: tab=%v", m.tab)
	}
	x, y := find(t, m, "Language")
	m, _ = click(m, x, y)
	if !uiRU.Load() || !strings.Contains(m.View(), "Язык") {
		t.Fatalf("click did not switch:\n%s", m.View())
	}
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyLeft})
	if uiRU.Load() {
		t.Fatal("left did not switch back")
	}
	m.tab = tabChats
	m.input.SetValue("/settings")
	nm, _ := m.sendInput()
	if nm.(tuiModel).tab != tabSettings {
		t.Fatal("/settings did not open Settings")
	}
}

// AI Chat header, hints, placeholder and the voice screen are Russian in RU and unchanged in EN; "local model" shows once.
func TestRussianAIChatAndVoiceScreens(t *testing.T) {
	m, _ := langTUI(t)
	m.tab = tabAI
	m.newAIConv()
	m.w, m.h = 100, 30
	en := m.View()
	if strings.Count(en, "local model") != 1 || !strings.Contains(en, "Message") || !strings.Contains(en, "n new  d del  r rename") {
		t.Fatalf("EN header/placeholder/hints:\n%s", en)
	}
	uiRU.Store(true)
	ru := m.View()
	for _, w := range []string{"локальная модель · ничего не покидает этот компьютер", "Сообщение", "n новый  d удалить  r имя"} {
		if !strings.Contains(ru, w) {
			t.Errorf("RU lacks %q:\n%s", w, ru)
		}
	}
	if strings.Contains(ru, "local model") {
		t.Errorf("RU still English:\n%s", ru)
	}
	m.voice = &voiceState{peer: m.current(), phase: vSpeak}
	if v := m.View(); !strings.Contains(v, "Говорю…") || !strings.Contains(v, "Enter прерывает") || !strings.Contains(v, "Esc выход из голосового режима") {
		t.Errorf("RU voice screen:\n%s", v)
	}
	uiRU.Store(false)
	if v := m.View(); !strings.Contains(v, "Speaking…") || !strings.Contains(v, "Enter interrupts") {
		t.Errorf("EN voice screen:\n%s", v)
	}
}
