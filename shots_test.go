//go:build shots

package main

// Marketing screenshots: View() frames of AI Chat (answered by the real gpt-oss:20b on Ollama, through askAI with
// the knowledge block), the voice orb (fake engine, no microphone) and a demo Chats tab, in English and Russian.
// Writes 24-bit ANSI frames to $SHOTS_OUT/<lang>/*.ansi and the answers to $SHOTS_OUT/<lang>/answers.json (reused
// on the next run, so a re-render does not ask the model again; delete the file to ask anew). Temp store only.
//
//	SHOTS_OUT=/some/dir go test -tags shots -run TestShots -timeout 30m .

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

type shotVoice struct{ level float64 }

func (f shotVoice) Listen() (string, error) { select {} }
func (f shotVoice) Stop()                   {}
func (f shotVoice) Cancel()                 {}
func (f shotVoice) Level() float64          { return f.level }

type shotAnswer struct {
	Q, A string
	Secs float64
}

func TestShots(t *testing.T) {
	out := os.Getenv("SHOTS_OUT")
	if out == "" {
		t.Skip("SHOTS_OUT not set")
	}
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)
	defer uiRU.Store(false)
	client := &http.Client{Timeout: 10 * time.Minute}
	questions := map[string][2]string{
		"en": {"How do I share my public key with a friend nearby without internet?", "Who created Viper Messenger?"},
		"ru": {"Как передать свой публичный ключ другу рядом без интернета?", "Кто создал Viper Messenger?"},
	}
	for _, lang := range []string{"en", "ru"} {
		dir := filepath.Join(out, lang)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		uiRU.Store(lang == "ru")
		write := func(name, s string) {
			if err := os.WriteFile(filepath.Join(dir, name+".ansi"), []byte(s), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var cached []shotAnswer
		if b, err := os.ReadFile(filepath.Join(dir, "answers.json")); err == nil {
			_ = json.Unmarshal(b, &cached)
		}

		m := testTUI(t)
		m.w, m.h, m.relay = 110, 38, "online" // relay shown as up, as in a normal session
		m.ai = aiChat{url: "this computer", model: "gpt-oss:20b"}
		m.tab = tabAI
		m.newAIConv()
		var answers []shotAnswer
		for i, q := range questions[lang] {
			var have *shotAnswer
			if i < len(cached) && cached[i].Q == q {
				have = &cached[i]
			}
			m.ai.call = func(turns []chatTurn) (string, error) {
				if have != nil {
					return have.A, nil
				}
				return chatCompletion(client, "http://127.0.0.1:11434", "gpt-oss:20b", turns)
			}
			start := time.Now()
			nm, cmd := m.askAI(q)
			m = nm.(tuiModel)
			msg := cmd().(aiReplyMsg)
			if msg.err != nil {
				t.Fatalf("%s: %v", lang, msg.err)
			}
			a := shotAnswer{q, msg.text, time.Since(start).Seconds()}
			if have != nil {
				a = *have
			}
			answers = append(answers, a)
			m = feed(m, msg)
		}
		b, _ := json.MarshalIndent(answers, "", "  ")
		if err := os.WriteFile(filepath.Join(dir, "answers.json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		m.focusTo(focusInput)
		write("01-ai-chat", m.View())

		// voice mode over the same conversation; the spoken answer is the real first answer
		first := answers[0]
		voiceEng = shotVoice{level: 0.035}
		m.voice = &voiceState{peer: m.current(), phase: vListen, t: 1.3}
		write("02-orb-listening", m.View())
		m.voice = &voiceState{peer: m.current(), phase: vThink, heard: first.Q, t: 2.1}
		write("03-orb-thinking", m.View())
		m.voice = &voiceState{peer: m.current(), phase: vSpeak, answer: speakable(stripSourceLine(first.A)), t: 1.31}
		write("04-orb-speaking", m.View())
		voiceEng, m.voice = nil, nil
		if err := os.WriteFile(filepath.Join(dir, "spoken.txt"), []byte(speakable(stripSourceLine(first.A))), 0o644); err != nil {
			t.Fatal(err)
		}

		// demo Chats tab: a fake contact in this temp store, nothing sent
		c := testTUI(t)
		c.w, c.h, c.relay = 110, 38, "online"
		anna := peerKey(t)
		name := map[string]string{"en": "Anna", "ru": "Анна"}[lang]
		c.st.addContact(anna, name)
		lines := map[string][3]string{
			"en": {"Are you at the station already?", "Almost, 5 min. No signal here though", "Fine, Viper works over Bluetooth too 🙂"},
			"ru": {"Ты уже на вокзале?", "Почти, 5 минут. Тут правда нет сети", "Ничего, Viper работает и по Bluetooth 🙂"},
		}[lang]
		base := c.now().Add(-20 * time.Minute)
		add := func(mine bool, text string, at time.Time, ref *mediaRef) {
			c.st.Messages = append(c.st.Messages, storedMsg{ID: fmt.Sprintf("demo-%d", len(c.st.Messages)), Peer: anna,
				Mine: mine, Text: text, At: at.Unix(), State: map[bool]string{true: "read"}[mine], Media: ref})
		}
		add(true, lines[0], base, nil)
		add(false, lines[1], base.Add(2*time.Minute), nil)
		ref := &mediaRef{ID: "demo", Kind: kindVoice, DurMs: 23400, File: "demo"}
		add(false, ref.line(), base.Add(3*time.Minute), ref)
		add(true, lines[2], base.Add(5*time.Minute), nil)
		c.tab = tabChats
		c.selectRow(indexOf(c.rows(), anna))
		c.focusTo(focusInput)
		write("05-chats-voice", c.View())
	}
}
