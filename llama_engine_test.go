//go:build llamacpp

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/viperfoundation/viper-cli/internal/aipack"
)

func rssMB() int64 {
	var ru syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	if runtime.GOOS == "darwin" {
		return ru.Maxrss >> 20 // bytes
	}
	return ru.Maxrss >> 10 // KB
}

// TestLlamaLive downloads (once) Qwen3-0.6B and the Qwen3 reranker GGUFs, then asks and scores. VIPER_LLAMA_TEST=1.
func TestLlamaLive(t *testing.T) {
	if os.Getenv("VIPER_LLAMA_TEST") != "1" {
		t.Skip("set VIPER_LLAMA_TEST=1 (downloads ~1.3 GB on the first run)")
	}
	dir := os.Getenv("VIPER_LLAMA_DIR")
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "viper-llama-test")
	}
	old := aiModelsDir
	aiModelsDir = func() string { return dir }
	defer func() { aiModelsDir = old }()
	am := newAIModels()
	pack, _ := specByID("qwen-pack-light")
	if !isPack(pack) {
		t.Fatal("no GGUF pack in the catalogue")
	}
	if st, _ := am.state(pack); st != downloaded {
		if err := am.download(context.Background(), pack); err != nil {
			t.Fatal(err)
		}
	}
	gen, rer := filepath.Join(am.dir(pack), "generator"), filepath.Join(am.dir(pack), "reranker")
	t0 := time.Now()
	e := newLlamaEngine()
	g, _ := filepath.Glob(filepath.Join(gen, "*.gguf"))
	if err := e.Load(g[0]); err != nil {
		t.Fatal(err)
	}
	load := time.Since(t0)
	t0 = time.Now()
	ans, err := e.Chat([]chatTurn{{"system", "Answer in one short sentence."}, {"user", "What is the capital of France?"}}, 64, true)
	if err != nil || ans == "" {
		t.Fatalf("answer %q err %v", ans, err)
	}
	t.Logf("load %v, answer %v: %q", load, time.Since(t0), ans)
	e.Close()

	r := newLlamaEngine()
	rg, _ := filepath.Glob(filepath.Join(rer, "*.gguf"))
	if err := r.Load(rg[0]); err != nil {
		t.Fatal(err)
	}
	q := "How do I turn off read receipts?"
	t0 = time.Now()
	hi, err := r.Score(aipack.RerankPrompt(q, "Read receipts: open Settings, Privacy, and switch Read receipts off; others then do not see when you read their messages."))
	if err != nil {
		t.Fatal(err)
	}
	lo, err := r.Score(aipack.RerankPrompt(q, "Sourdough bread needs flour, water, salt and a starter; bake it at 230 degrees for 40 minutes."))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("relevant %.4f, irrelevant %.4f (2 scores in %v), peak RSS %d MB", hi, lo, time.Since(t0), rssMB())
	if !(hi > lo) {
		t.Fatalf("relevant %.4f must beat irrelevant %.4f", hi, lo)
	}
	r.Close()

	p, err := llamaPackEngine(am.dir(pack)) // the pack seam: both models, Retell + Score
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	s, err := p.Score(aipack.RerankPrompt(q, "Settings, Privacy: Read receipts."))
	if err != nil || s <= 0 || s >= 1 {
		t.Fatalf("pack score %v %v", s, err)
	}
	out, err := p.Retell("Retell the page in one sentence.", fmt.Sprintf("Page: Settings, Privacy, Read receipts switch.\nQuestion: %s", q), 60)
	if err != nil || out == "" {
		t.Fatalf("retell %q %v", out, err)
	}
	t.Logf("pack score %.4f, retell %q", s, out)
}
