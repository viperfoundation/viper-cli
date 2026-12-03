//go:build viperllm && darwin && cgo

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/viperfoundation/viper-cli/internal/aipack"
)

func rssMB() float64 {
	var ru syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return float64(ru.Maxrss) / 1e6 // bytes on darwin
}

// VIPER_LLM_TEST_DIR=<dir>: the pack (Qwen3-0.6B-4bit + Qwen3-Reranker-0.6B-mxfp8) is downloaded there if missing.
func TestNativeEngineLive(t *testing.T) {
	root := os.Getenv("VIPER_LLM_TEST_DIR")
	if root == "" {
		t.Skip("VIPER_LLM_TEST_DIR not set")
	}
	was := aiModelsDir
	aiModelsDir = func() string { return root }
	t.Cleanup(func() { aiModelsDir = was })
	am := newAIModels()
	var pack aiModelSpec
	for _, s := range aiCatalogue {
		if isPack(s) {
			pack = s
		}
	}
	if st, _ := am.state(pack.Parts[0]); st != downloaded {
		t.Log("downloading", pack.Parts[0].Repo)
	}
	for _, p := range pack.Parts {
		if st, _ := am.state(p); st != downloaded {
			if err := am.download(context.Background(), p); err != nil {
				t.Fatal(err)
			}
		}
	}
	dir := filepath.Join(root, pack.ID)

	t0 := time.Now()
	eng, err := nativePackEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	t.Logf("load both: %v, RSS %.0f MB", time.Since(t0), rssMB())

	t0 = time.Now()
	g := eng.(*nativePack).gen
	ans, err := g.ChatTurns([]chatTurn{{"system", "Answer briefly."}, {"user", "What is the capital of France?"}}, 60)
	if err != nil || !strings.Contains(ans, "Paris") {
		t.Fatalf("answer %q err %v", ans, err)
	}
	t.Logf("ChatTurns: %q in %v", ans, time.Since(t0))

	t0 = time.Now()
	hi, err := eng.Score(aipack.RerankPrompt("How do I send a file?", "To send a file, open a chat and tap the paperclip."))
	if err != nil {
		t.Fatal(err)
	}
	lo, _ := eng.Score(aipack.RerankPrompt("How do I send a file?", "The weather in Lisbon is sunny."))
	t.Logf("Score relevant %.4f, irrelevant %.4f in %v, RSS %.0f MB", hi, lo, time.Since(t0), rssMB())
	if !(hi > lo) {
		t.Fatalf("reranker order wrong: %v vs %v", hi, lo)
	}
}
