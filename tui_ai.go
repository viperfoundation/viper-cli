package main

// AI Chat in the TUI: a pinned chat with the local model (-llm, -model). Its messages are stored on this computer only:
// they never go to the relay, delivery polling, read receipts or presence (aiPeer is never a contact).

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/viperfoundation/viper-cli/internal/aipack"
)

// aiPeer is the row id of AI Chat; not a hex key, so validPeerKey refuses it and it can never be sent to the relay.
const aiPeer = "ai"

const aiSystem = "You are a helpful assistant inside the Viper messenger terminal client. Answer briefly."

// aiChat is the local model behind AI Chat; call is a field so tests use a fake.
type aiChat struct {
	call       func(msgs []chatTurn) (string, error)
	url, model string
	pack       func(question string, history []aipack.Turn) (aipack.Result, error) // Qwen Pack Light (tui_ai_pack.go); nil without a local server
	busy       bool                                                                // a question is on the wire (one at a time; "thinking…" shows)
}

type aiReplyMsg struct {
	text  string
	viper bool // the answer cites Viper sources (the pack): a follow-up to it is about Viper
	err   error
}

func newAIChat(url, model string) aiChat {
	url = strings.TrimRight(url, "/")
	client := &http.Client{Timeout: 10 * time.Minute}
	return aiChat{call: func(msgs []chatTurn) (string, error) { return chatCompletion(client, url, model, msgs) }, url: url, model: model}
}

func (a aiChat) hint() string {
	h := fmt.Sprintf("Local model at %s (%s). Nothing leaves this computer.", a.url, a.model)
	if strings.HasPrefix(a.url, "local") { // our own server: /model picks what it runs
		h += " /model picks the model."
	}
	return h
}

// addAI stores one AI Chat message; a received answer is not unread and not pending, so nothing sends it.
func (m *tuiModel) addAI(text string, mine bool) {
	now := m.now()
	m.seq++
	m.st.Messages = append(m.st.Messages, storedMsg{ID: fmt.Sprintf("ai-%d-%d", now.UnixNano(), m.seq),
		Peer: aiPeer, Mine: mine, Text: text, At: now.Unix()})
	m.save()
}

// askAI stores my question and asks the model in a Cmd, so Update never waits on the network.
func (m tuiModel) askAI(text string) (tea.Model, tea.Cmd) {
	if m.ai.busy {
		m.flash = "still answering the last question"
		return m, nil
	}
	m.addAI(text, true)
	m.scroll = 0
	m.ai.busy = true
	turns := []chatTurn{{"system", aiSystem}}
	chat := m.st.chat(aiPeer)
	if len(chat) > maxContext {
		chat = chat[len(chat)-maxContext:]
	}
	for _, s := range chat {
		role := "assistant"
		if s.Mine {
			role = "user"
		}
		turns = append(turns, chatTurn{role, s.Text})
	}
	if pack := m.ai.pack; pack != nil && isPackModel(m.ai.model) {
		history := packTurns(chat[:len(chat)-1])
		return m, func() tea.Msg {
			r, err := pack(text, history)
			return aiReplyMsg{text: r.Text, viper: len(r.Sources) > 0, err: err}
		}
	}
	call := m.ai.call
	return m, func() tea.Msg {
		text, err := call(turns)
		return aiReplyMsg{text: text, err: err}
	}
}

// aiReply stores the answer; an error is a flash line, never an answer.
func (m tuiModel) aiReply(msg aiReplyMsg) (tea.Model, tea.Cmd) {
	m.ai.busy = false
	if msg.err != nil {
		m.flash = "AI Chat: " + msg.err.Error()
		return m, nil
	}
	m.addAI(stripSourceLine(msg.text), false)
	if msg.viper {
		m.st.Messages[len(m.st.Messages)-1].Viper = true
		m.save()
	}
	return m, nil
}
