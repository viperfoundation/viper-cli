package main

// Qwen Pack Light in AI Chat: the decision flow is internal/aipack (the app's AIQwenPack); the two models run in
// process behind packEngine, which another build step provides (newPackEngine).

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/viperfoundation/viper-cli/internal/aipack"
)

// packEngine is the pack's two models. dir holds generator/ and reranker/ (the app's folders).
//
// Score gets the full raw reranker prompt (aipack.RerankPrompt / ChatPrompt: system + user + "<think>\n\n</think>\n\n"
// already in it, no chat template to apply) and returns P(yes) = softmax([logit_no, logit_yes])[1] at the last position.
// Retell runs the generator greedy (temperature 0), chat template with system and user messages and enable_thinking
// false, up to maxTokens (aipack.RetellTokens = 200), and returns the raw text.
type packEngine interface {
	Score(prompt string) (float64, error)
	Retell(system, user string, maxTokens int) (string, error)
	Close()
}

// newPackEngine opens the engine on dir; the in-process one replaces this seam.
var newPackEngine = func(dir string) (packEngine, error) { return nil, errors.New("native engine not built") }

// packHost keeps one engine open for the folder it was started on.
type packHost struct {
	mu  sync.Mutex
	dir string
	eng packEngine
}

func (h *packHost) get(dir string) (packEngine, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.eng != nil && h.dir == dir {
		return h.eng, nil
	}
	if h.eng != nil {
		h.eng.Close()
		h.eng = nil
	}
	e, err := newPackEngine(dir)
	if err != nil {
		return nil, err
	}
	h.dir, h.eng = dir, e
	return e, nil
}

func (h *packHost) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.eng != nil {
		h.eng.Close()
		h.eng = nil
	}
}

func prefixRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// packTurns is AIKnowledge.chatTurns over AI Chat's stored messages: each question with the answer that followed it.
func packTurns(msgs []storedMsg) []aipack.Turn {
	var out []aipack.Turn
	for i := 0; i < len(msgs); i++ {
		if !msgs[i].Mine {
			continue
		}
		q, a, viper := msgs[i].Text, "", false
		if i+1 < len(msgs) && !msgs[i+1].Mine {
			a, viper = stripSourceLine(msgs[i+1].Text), msgs[i+1].Viper
		}
		t := "User: " + q
		if a != "" {
			t += "\nAssistant: " + a
		}
		out = append(out, aipack.Turn{ID: fmt.Sprintf("chat:%d", len(out)+1), Text: prefixRunes(t, aipack.TurnCap),
			Question: prefixRunes(q, aipack.TurnCap), Viper: a != "" && viper})
	}
	return out
}

// askPack answers one question with the pack: the chat's related turns, the candidates for the enriched query,
// then the decision flow. Guide pages only; the app's own knowledge items and switches do not exist here.
func askPack(eng packEngine, question string, history []aipack.Turn, extra []aipack.Candidate) (aipack.Result, error) {
	chat := aipack.ChatChain(question, history)
	cands := append(append([]aipack.Candidate{}, extra...), aipack.Candidates(aipack.Query(question, chat))...) // learned memories and notes first
	return aipack.Answer(question, chat, history, cands, eng.Score, func(system, user string) (string, error) {
		return eng.Retell(system, user, aipack.RetellTokens)
	})
}

func isPackModel(model string) bool { return strings.HasPrefix(model, packPrefix) }
