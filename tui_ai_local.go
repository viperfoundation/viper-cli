package main

// AI Chat runs its model inside this process, no server: MLX (viperllm build, as the app) for a downloaded MLX model,
// llama.cpp (llamacpp build) for a .gguf file, the Qwen Pack for "pack:". Not downloaded: /model downloads it first.

import (
	"errors"
	"strings"
	"sync"

	"github.com/viperfoundation/viper-cli/internal/aipack"
)

const (
	aiModelDefault = "mlx-community/gpt-oss-20b-MXFP4-Q8"
	aiModelSmall   = "mlx-community/Qwen3-0.6B-8bit" // -ai-model qwen
)

// localModel holds the in-process engines of AI Chat (loaded on the first question).
type localModel struct {
	model  string // a repo id, or a local directory (starts with "/"); guarded by mm, never by mu (ensure holds mu for minutes)
	mm     sync.Mutex
	mu     sync.Mutex
	nat    *nativeGen // in-process engine (viperllm build), lazy; closed by stop()
	natDir string
	pack   packHost     // Qwen Pack Light's in-process engine (tui_ai_pack.go)
	gguf   *llamaEngine // a .gguf model answers in this process (llama.cpp); loaded on the first question
}

func isGGUF(model string) bool { return strings.HasSuffix(strings.ToLower(model), ".gguf") }

// chatGGUF answers with llama.cpp in-process, loading (or switching to) the chosen file first. Blocks.
func (l *localModel) chatGGUF(msgs []chatTurn) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gguf == nil {
		l.gguf = newLlamaEngine()
	}
	if path := l.get(); l.gguf.Loaded() != path {
		if err := l.gguf.Load(path); err != nil {
			return "", err
		}
	}
	return l.gguf.Chat(msgs, 1024, false)
}

func (l *localModel) get() string {
	l.mm.Lock()
	defer l.mm.Unlock()
	return l.model
}

// setModel changes what the next question loads (the caller stops the old engine).
func (l *localModel) setModel(model string) {
	l.mm.Lock()
	l.model = model
	l.mm.Unlock()
}

func aiModelName(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "gpt-oss", "gpt-oss-20b":
		return aiModelDefault
	case "qwen", "qwen3", "small":
		return aiModelSmall
	}
	return s
}

// stop unloads every in-process engine (model change, exit).
func (l *localModel) stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pack.close()
	l.closeNative()
	if l.gguf != nil {
		l.gguf.Close()
	}
}

// newLocalAIChat is AI Chat backed by localModel: the first question loads the model in this process.
func newLocalAIChat(model string) (aiChat, *localModel) {
	lm := &localModel{model: aiModelName(model)}
	a := aiChat{url: "this computer", model: lm.model}
	a.call = func(msgs []chatTurn) (string, error) {
		if isGGUF(lm.get()) {
			return lm.chatGGUF(msgs)
		}
		if dir := nativeModelDir(lm.get()); nativeBuilt && dir != "" { // downloaded model: in process, no server
			g, err := lm.native(dir)
			if err != nil {
				return "", err
			}
			return g.ChatTurns(msgs, 800)
		}
		if !nativeBuilt && !llamaBuilt {
			return "", errors.New("this build has no local AI engine (build with -tags viperllm on a Mac, -tags llamacpp elsewhere)")
		}
		return "", errors.New("the model is not downloaded: /model, then Enter downloads it")
	}
	a.callTools = func(msgs []chatTurn) (string, []aiToolCall, error) { // the command layer (tui_ai_tools.go)
		dir := nativeModelDir(lm.get())
		if !nativeBuilt || dir == "" || isGGUF(lm.get()) {
			return "", nil, errNoTools
		}
		g, err := lm.native(dir)
		if err != nil {
			return "", nil, err
		}
		return g.ChatTools(msgs, aiToolSchemas, 800)
	}
	a.pack = func(question string, history []aipack.Turn, extra []aipack.Candidate) (aipack.Result, error) {
		dir, _ := strings.CutPrefix(lm.get(), packPrefix)
		eng, err := lm.pack.get(dir)
		if err != nil {
			return aipack.Result{}, err
		}
		return askPack(eng, question, history, extra)
	}
	return a, lm
}
