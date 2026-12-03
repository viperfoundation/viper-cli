package main

// Qwen Pack Light on llama.cpp: the Qwen3-0.6B GGUF retells, the Qwen3-Reranker-0.6B GGUF scores. dir holds
// generator/ and reranker/ (the pack's folders), each with one .gguf (tui_ai_gguf.go downloads them there).

import (
	"errors"
	"fmt"
	"path/filepath"
)

type llamaPack struct{ gen, rerank *llamaEngine }

// llamaPackEngine opens both models; it fails (and frees what it opened) when a folder has no GGUF or does not load.
func llamaPackEngine(dir string) (packEngine, error) {
	p := &llamaPack{newLlamaEngine(), newLlamaEngine()}
	for _, x := range []struct {
		e   *llamaEngine
		sub string
	}{{p.gen, "generator"}, {p.rerank, "reranker"}} {
		g, _ := filepath.Glob(filepath.Join(dir, x.sub, "*.gguf"))
		if len(g) == 0 {
			p.Close()
			return nil, fmt.Errorf("no GGUF in %s: download Qwen Pack Light with /model", filepath.Join(dir, x.sub))
		}
		if err := x.e.Load(g[0]); err != nil {
			p.Close()
			return nil, err
		}
	}
	return p, nil
}

func (p *llamaPack) Score(prompt string) (float64, error) { return p.rerank.Score(prompt) }

func (p *llamaPack) Retell(system, user string, maxTokens int) (string, error) {
	if system == "" && user == "" {
		return "", errors.New("nothing to retell")
	}
	return p.gen.Chat([]chatTurn{{"system", system}, {"user", user}}, maxTokens, true)
}

func (p *llamaPack) Close() {
	p.gen.Close()
	p.rerank.Close()
}
