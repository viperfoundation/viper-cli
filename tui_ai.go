package main

// AI Chat in the TUI: conversations with the local model (-llm, -model). Its messages are stored on this computer only:
// they never go to the relay, delivery polling, read receipts or presence (aiPeer is never a contact).

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/viperfoundation/viper-cli/internal/aipack"
)

// aiPeer is the pre-conversations single AI Chat (migrated once, aistore.go). A conversation's peer id is "ai:<id>":
// neither is a hex key, so validPeerKey refuses them and they can never be sent to the relay.
const aiPeer = "ai"
const aiPrefix = "ai:"

func isAIPeer(p string) bool { return p == aiPeer || strings.HasPrefix(p, aiPrefix) }

// aiConv is one AI conversation; its messages are chat messages with Peer "ai:<ID>" (kept in ai_chats.enc, not in the chats file).
type aiConv struct {
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"` // set by r (rename); empty = the first question
	Created int64  `json:"created"`
}

func (s *chatStore) aiConv(peer string) *aiConv {
	for i := range s.AIConvs {
		if aiPrefix+s.AIConvs[i].ID == peer {
			return &s.AIConvs[i]
		}
	}
	return nil
}

func (s *chatStore) renameAI(peer, title string) {
	if c := s.aiConv(peer); c != nil {
		c.Title = strings.TrimSpace(title)
	}
}

func (s *chatStore) deleteAI(peer string) {
	kept := s.Messages[:0]
	for _, x := range s.Messages {
		if x.Peer != peer {
			kept = append(kept, x)
		}
	}
	s.Messages = kept
	for i := range s.AIConvs {
		if aiPrefix+s.AIConvs[i].ID == peer {
			s.AIConvs = append(s.AIConvs[:i], s.AIConvs[i+1:]...)
			break
		}
	}
}

// aiRows: the conversations, last activity first.
func (m tuiModel) aiRows() []string {
	last := map[string]int64{}
	var keys []string
	for _, c := range m.st.AIConvs {
		last[aiPrefix+c.ID] = c.Created
		keys = append(keys, aiPrefix+c.ID)
	}
	for _, x := range m.st.Messages {
		if _, ok := last[x.Peer]; ok {
			last[x.Peer] = max(last[x.Peer], x.At)
		}
	}
	for i, j := 0, len(keys)-1; i < j; i, j = i+1, j-1 { // newest first on a tie
		keys[i], keys[j] = keys[j], keys[i]
	}
	sort.SliceStable(keys, func(i, j int) bool { return last[keys[i]] > last[keys[j]] })
	return keys
}

// aiTitle: a renamed title, else the first question trimmed, else "New chat".
func (m tuiModel) aiTitle(peer string) string {
	if c := m.st.aiConv(peer); c != nil && c.Title != "" {
		return snip(c.Title, 40)
	}
	for _, x := range m.st.chat(peer) {
		if x.Mine && !x.Local {
			return snip(strings.TrimSpace(firstLine(x.Text)), 28)
		}
	}
	if peer == aiPeer {
		return "AI Chat"
	}
	return "New chat"
}

// newAIConv adds an empty conversation on top and opens it.
func (m *tuiModel) newAIConv() {
	b := make([]byte, 6)
	rand.Read(b)
	c := aiConv{ID: hex.EncodeToString(b), Created: m.now().Unix()}
	m.st.AIConvs = append(m.st.AIConvs, c)
	m.save()
	m.selectRow(indexOf(m.aiRows(), aiPrefix+c.ID))
	m.focusTo(focusInput)
}

// aiKey: n new, d delete (y confirms), r rename, on the AI Chat tab with the list focused.
func (m tuiModel) aiKey(k tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	if m.tab != tabAI || m.ov != ovNone {
		return m, nil, false
	}
	s := k.String()
	if m.delAI != "" {
		peer := m.delAI
		m.delAI = ""
		if s == "y" {
			m.st.deleteAI(peer)
			if len(m.st.AIConvs) == 0 {
				m.newAIConv()
			}
			m.save()
			m.selectRow(m.aiSel)
			m.focusTo(focusList)
			m.flash = "Conversation deleted"
		} else {
			m.flash = "Conversation kept"
		}
		return m, nil, true
	}
	if m.renAI != "" && s == "esc" {
		m.renAI = ""
		m.input.SetValue("")
		m.focusTo(focusList)
		return m, nil, true
	}
	if m.focus != focusList || m.renAI != "" {
		return m, nil, false
	}
	switch s {
	case "n":
		m.newAIConv()
	case "d":
		m.delAI = m.current()
	case "r":
		m.renAI = m.current()
		m.input.SetValue(m.aiTitle(m.renAI))
		m.input.CursorEnd()
		m.focusTo(focusInput)
	default:
		return m, nil, false
	}
	return m, nil, true
}

// aiKnowledgeRules is the app's AIKnowledge.instruction: answer about Viper only from the pages, say so when they do not.
const aiKnowledgeRules = "First decide whether the question, read together with the earlier turns of this chat above it, is about Viper. " +
	"If it is not about Viper (general knowledge, math, coding, writing, other topics, or a follow-up to such a turn), ignore this knowledge entirely: " +
	"it is answered normally from what you know, continuing the chat; this knowledge does not limit it and is not mentioned; end it with «Источник: none». " +
	"Answer questions about Viper ONLY from the guide pages and learned memories above, briefly (1-3 sentences), in the language of the question. " +
	"Do not invent anything: no menu items or features that are not in the pages. If they do not answer a question about Viper, say honestly that the guide does not cover it. " +
	"End with a separate line: «Источник: <page id>» naming what you used (for example «Источник: calls:3»), or «Источник: none» if the guide has no answer."

const aiSystem = "You are a helpful assistant inside the Viper messenger terminal client. Answer briefly."

// aiChat is the local model behind AI Chat; call is a field so tests use a fake.
type aiChat struct {
	call       func(msgs []chatTurn) (string, error)
	callTools  func(msgs []chatTurn) (string, []aiToolCall, error) // with send_message (tui_ai_tools.go); errNoTools when the engine has none
	url, model string
	pack       func(question string, history []aipack.Turn, extra []aipack.Candidate) (aipack.Result, error) // Qwen Pack Light (tui_ai_pack.go); nil without a local server
	busy       bool                                                                                          // a question is on the wire (one at a time; "thinking…" shows)
}

type aiReplyMsg struct {
	peer  string // the conversation that asked: the answer goes there even if another is open now
	text  string
	viper bool // the answer cites Viper sources (the pack): a follow-up to it is about Viper
	err   error
	calls []aiToolCall // send_message proposals: shown as a draft, sent only on the user's Enter
}

func (a aiChat) hint() string {
	h := fmt.Sprintf("Local model on %s (%s). Nothing leaves this computer.", a.url, a.model)
	h += " /model picks the model."
	return h
}

// addAI stores one AI Chat message; a received answer is not unread and not pending, so nothing sends it.
func (m *tuiModel) addAI(peer, text string, mine bool) {
	now := m.now()
	m.seq++
	m.st.Messages = append(m.st.Messages, storedMsg{ID: fmt.Sprintf("ai-%d-%d", now.UnixNano(), m.seq),
		Peer: peer, Mine: mine, Text: text, At: now.Unix()})
	m.save()
}

// askAI stores my question and asks the model in a Cmd, so Update never waits on the network.
func (m tuiModel) askAI(text string) (tea.Model, tea.Cmd) {
	if m.ai.busy {
		m.flash = "still answering the last question"
		return m, nil
	}
	peer := m.current()
	m.addAI(peer, text, true)
	m.scroll = 0
	m.ai.busy = true
	know := m.st.mem().Block(text) // learned memories first, then the user's notes (internal/memory)
	sys := aiSystem
	if know != "" {
		sys += "\n\n[Knowledge]\n\n" + know + "\n\n" + aiKnowledgeRules + "\n\n[End of knowledge]"
	}
	turns := []chatTurn{{"system", sys}}
	chat := m.st.chat(peer) // this conversation only
	chat = slicesDeleteLocal(chat)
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
			r, err := pack(text, history, memoryCands(m.st.mem(), text))
			return aiReplyMsg{peer: peer, text: r.Text, viper: len(r.Sources) > 0, err: err}
		}
	}
	call, callTools := m.ai.call, m.ai.callTools
	withTools := append([]chatTurn{}, turns...) // the tool context rides on this question only, never stored
	last := &withTools[len(withTools)-1]
	last.Content += "\n\n" + aiToolContext(m.now(), m.toolContacts())
	return m, func() tea.Msg {
		if callTools != nil {
			text, calls, err := callTools(withTools)
			if !errors.Is(err, errNoTools) {
				return aiReplyMsg{peer: peer, text: text, err: err, calls: calls}
			}
		}
		text, err := call(turns)
		return aiReplyMsg{peer: peer, text: text, err: err}
	}
}

// aiReply stores the answer; an error is a flash line, never an answer.
func (m tuiModel) aiReply(msg aiReplyMsg) (tea.Model, tea.Cmd) {
	m.ai.busy = false
	if msg.err != nil {
		m.flash = "AI Chat: " + msg.err.Error()
		return m, nil
	}
	if msg.peer != aiPeer && m.st.aiConv(msg.peer) == nil { // deleted while the model was thinking
		return m, nil
	}
	text := stripSourceLine(msg.text)
	if d := m.draftFrom(msg.peer, msg.calls); d != nil {
		m.aiDraft = d
		if strings.TrimSpace(text) == "" {
			text = "Draft below."
		}
	}
	m.addAI(msg.peer, text, false)
	if msg.viper {
		m.st.Messages[len(m.st.Messages)-1].Viper = true
		m.save()
	}
	return m, nil
}
