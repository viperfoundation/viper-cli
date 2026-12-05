package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viperfoundation/viper-cli/internal/aipack"
)

// A two-repo spec: both parts are fetched (pinned revisions, SHA-256) into <id>/generator and <id>/reranker.
func TestQwenPackLightDownloadsBothRepos(t *testing.T) {
	am, _ := testAM(t)
	s, ok := specByID("qwen-pack-light")
	if !ok || !isPack(s) || len(s.Parts) != 2 {
		t.Fatal("Qwen Pack Light missing from the catalogue")
	}
	if s.Parts[0].Repo != "mlx-community/Qwen3-0.6B-4bit" || s.Parts[0].Rev != "73e3e38d981303bc594367cd910ea6eb48349da8" ||
		s.Parts[1].Repo != "mlx-community/Qwen3-Reranker-0.6B-mxfp8" || s.Parts[1].Rev != "a82f9f1c5dcb88c1156492f4dafb22366c1178da" {
		t.Fatalf("parts %+v", s.Parts)
	}
	bodies := map[string][]byte{}
	mux := http.NewServeMux()
	for i, p := range s.Parts {
		body := []byte(strings.Repeat(fmt.Sprint(i), 300))
		sum := sha256.Sum256(body)
		bodies["/"+p.Repo+"/resolve/"+p.Rev+"/model.safetensors"] = body
		mux.HandleFunc("/api/models/"+p.Repo+"/tree/"+p.Rev, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `[{"type":"file","path":"model.safetensors","size":300,"lfs":{"oid":%q,"size":300}},{"type":"file","path":"config.json","size":2}]`, hex.EncodeToString(sum[:]))
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if b, ok := bodies[r.URL.Path]; ok {
			w.Write(b)
		} else if strings.HasSuffix(r.URL.Path, "config.json") {
			w.Write([]byte("{}"))
		} else {
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	am.base = srv.URL
	if st, _ := am.state(s); st != notDownloaded {
		t.Fatal("empty pack counts as downloaded")
	}
	if _, ok := am.size(s); ok {
		t.Fatal("size known before the file lists")
	}
	if err := am.download(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if st, _ := am.state(s); st != downloaded {
		t.Fatal("not downloaded after both parts")
	}
	if n, ok := am.size(s); !ok || n != 604 {
		t.Fatalf("size %d %v", n, ok)
	}
	for i, f := range []string{"generator", "reranker"} {
		b, err := os.ReadFile(filepath.Join(aiModelsDir(), "qwen-pack-light", f, "model.safetensors"))
		if err != nil || string(b) != strings.Repeat(fmt.Sprint(i), 300) {
			t.Fatalf("%s: %v", f, err)
		}
	}
	if got, want := am.target("qwen-pack-light"), packPrefix+filepath.Join(aiModelsDir(), "qwen-pack-light"); got != want {
		t.Fatalf("target %q want %q", got, want)
	}
	// one part gone: partly, not downloaded
	os.RemoveAll(filepath.Join(aiModelsDir(), "qwen-pack-light", "reranker"))
	if st, _ := am.state(s); st != partlyDownloaded {
		t.Fatalf("state with one part = %d", st)
	}
}

func TestQwenPackLightFromTheHFCacheOnlyLinksIn(t *testing.T) {
	am, _ := testAM(t)
	s, _ := specByID("qwen-pack-light")
	for _, p := range s.Parts {
		d := am.hfSnapshot(p)
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "config.json"), []byte("{}"), 0o644)
	}
	if st, _ := am.state(s); st != downloaded {
		t.Fatal("both in the HF cache must count as downloaded")
	}
	dir := strings.TrimPrefix(am.target("qwen-pack-light"), packPrefix)
	for _, f := range []string{"generator", "reranker"} {
		if _, err := os.Stat(filepath.Join(dir, f, "config.json")); err != nil {
			t.Fatalf("%s not reachable in %s: %v", f, dir, err)
		}
	}
}

type fakeEngine struct {
	scores  []string
	retells [][2]string
	closed  bool
}

func (f *fakeEngine) Score(p string) (float64, error) {
	f.scores = append(f.scores, p)
	if strings.Contains(p, aipack.ChatDocument) {
		return 0.1, nil
	}
	return 0.95, nil
}
func (f *fakeEngine) Retell(sys, user string, n int) (string, error) {
	if n != 200 {
		return "", errors.New("max tokens")
	}
	f.retells = append(f.retells, [2]string{sys, user})
	return "Use Settings → Network.", nil
}
func (f *fakeEngine) Close() { f.closed = true }

func TestAskPackAnswersFromGuidePagesWithTheEngine(t *testing.T) {
	e := &fakeEngine{}
	r, err := askPack(e, "how do I turn on P2P?", nil, nil)
	if err != nil || len(r.Sources) == 0 || !strings.Contains(r.Text, "\nИсточник: ") {
		t.Fatalf("%+v %v", r, err)
	}
	if len(e.retells) != 1 || e.retells[0][0] != aipack.RetellSystem || !strings.HasPrefix(e.retells[0][1], "Question: how do I turn on P2P?\n\nGuide pages:\n") {
		t.Fatalf("retell %+v", e.retells)
	}
	if !strings.HasPrefix(e.scores[1], aipack.Pre) || !strings.HasSuffix(e.scores[1], aipack.Suf) {
		t.Fatal("score prompt is not the raw reranker prompt")
	}
}

func TestPackTurnsKeepTheViperFlagAndCaps(t *testing.T) {
	msgs := []storedMsg{{Mine: true, Text: "hi"}, {Text: "hello"}, {Mine: true, Text: "what is viper?"},
		{Text: "An app.\nИсточник: about", Viper: true}, {Mine: true, Text: "unanswered"}}
	got := packTurns(msgs)
	if len(got) != 3 || got[0].Text != "User: hi\nAssistant: hello" || got[0].Viper || got[0].ID != "chat:1" ||
		!got[1].Viper || got[1].Text != "User: what is viper?\nAssistant: An app." || got[2].Text != "User: unanswered" {
		t.Fatalf("%+v", got)
	}
}

func TestAIChatWithThePackShowsTheEngineError(t *testing.T) {
	m := testTUI(t)
	m.ai.model = packPrefix + "/nowhere"
	lm := &localModel{model: m.ai.model}
	m.ai.pack = func(q string, h []aipack.Turn, _ []aipack.Candidate) (aipack.Result, error) {
		eng, err := lm.pack.get("/nowhere")
		if err != nil {
			return aipack.Result{}, err
		}
		return askPack(eng, q, h, nil)
	}
	m, _ = press(m, rn('3'))
	m = typeText(m, "hi")
	m, cmd := press(m, kEnter)
	m = feed(m, cmd())
	want := "native engine not built" // the native build gets as far as loading, and says what is missing
	if nativeBuilt {
		want = "config.json"
	}
	if m.ai.busy || !strings.Contains(m.flash, want) {
		t.Fatalf("flash %q", m.flash)
	}
	for _, x := range m.st.chat(m.current()) {
		if !x.Mine {
			t.Fatal("an error was stored as an answer")
		}
	}
}

func TestAIChatWithThePackStoresTheViperFlag(t *testing.T) {
	was := newPackEngine
	e := &fakeEngine{}
	newPackEngine = func(string) (packEngine, error) { return e, nil }
	defer func() { newPackEngine = was }()
	m := testTUI(t)
	m.ai.model = packPrefix + "/x"
	lm := &localModel{model: m.ai.model}
	m.ai.pack = func(q string, h []aipack.Turn, _ []aipack.Candidate) (aipack.Result, error) {
		eng, err := lm.pack.get("/x")
		if err != nil {
			return aipack.Result{}, err
		}
		return askPack(eng, q, h, nil)
	}
	m, _ = press(m, rn('3'))
	m = typeText(m, "how do I turn on P2P?")
	m, cmd := press(m, kEnter)
	m = feed(m, cmd())
	msgs := m.st.chat(m.current())
	if len(msgs) != 2 || !msgs[1].Viper || strings.Contains(msgs[1].Text, "Источник") {
		t.Fatalf("%+v", msgs)
	}
	lm.stop()
	if !e.closed {
		t.Fatal("stop must close the engine")
	}
}
