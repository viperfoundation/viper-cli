package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFitRules(t *testing.T) {
	for _, c := range []struct {
		ram, need int
		want      string
	}{{8, 8, "Fits"}, {16, 8, "Fits"}, {6, 8, "Tight"}, {5, 8, "Not enough memory"}, {22, 24, "Tight"}, {21, 24, "Not enough memory"}} {
		if got := fitWord(c.ram, c.need); got != c.want {
			t.Errorf("fit(%d GB, needs %d) = %s, want %s", c.ram, c.need, got, c.want)
		}
	}
}

func TestAutomaticByRAM(t *testing.T) {
	for ram, want := range map[int]string{4: "qwen3-1.7b", 7: "qwen3-1.7b", 8: "qwen3-4b", 16: "qwen3-4b", 24: "gpt-oss-20b", 64: "gpt-oss-20b"} {
		if got := autoSpec(ram).ID; got != want {
			t.Errorf("auto on %d GB = %s, want %s", ram, got, want)
		}
	}
}

// fakeHF serves one model: a tree API with an LFS file and a plain file, and /resolve with Range support.
type fakeHF struct {
	srv         *httptest.Server
	big, small  []byte
	bigSHA      string
	ranges      []string
	badBigBytes bool
}

func newFakeHF(t *testing.T, s aiModelSpec) *fakeHF {
	f := &fakeHF{big: []byte(strings.Repeat("0123456789", 50)), small: []byte(`{"a":1}`)}
	sum := sha256.Sum256(f.big)
	f.bigSHA = hex.EncodeToString(sum[:])
	mux := http.NewServeMux()
	mux.HandleFunc("/api/models/"+s.Repo+"/tree/"+s.Rev, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `[{"type":"file","path":"config.json","size":%d},{"type":"directory","path":"sub"},
			{"type":"file","path":"sub/model.safetensors","size":%d,"lfs":{"oid":%q,"size":%d}},{"type":"file","path":".gitattributes","size":1}]`,
			len(f.small), len(f.big), f.bigSHA, len(f.big))
	})
	mux.HandleFunc("/"+s.Repo+"/resolve/"+s.Rev+"/", func(w http.ResponseWriter, r *http.Request) {
		body := f.small
		if strings.HasSuffix(r.URL.Path, "model.safetensors") {
			body = f.big
			if f.badBigBytes {
				body = []byte(strings.Repeat("x", len(f.big)))
			}
		}
		var from int
		if rg := r.Header.Get("Range"); rg != "" {
			f.ranges = append(f.ranges, rg)
			fmt.Sscanf(rg, "bytes=%d-", &from)
			w.WriteHeader(http.StatusPartialContent)
		}
		w.Write(body[from:])
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func testAM(t *testing.T) (*aiModels, aiModelSpec) {
	models, hf := t.TempDir(), t.TempDir()
	was := [2]func() string{aiModelsDir, hfCacheDir}
	aiModelsDir, hfCacheDir = func() string { return models }, func() string { return hf }
	t.Cleanup(func() { aiModelsDir, hfCacheDir = was[0], was[1] })
	am := newAIModels()
	am.freeSpace = func(string) (int64, error) { return 1 << 40, nil }
	s, _ := specByID("qwen3-0.6b")
	return am, s
}

func TestDownloadResumesVerifiesAndMarks(t *testing.T) {
	am, s := testAM(t)
	f := newFakeHF(t, s)
	am.base = f.srv.URL
	part := filepath.Join(am.dir(s), "sub", "model.safetensors.part")
	os.MkdirAll(filepath.Dir(part), 0o755)
	os.WriteFile(part, f.big[:100], 0o644)
	if st, n := am.state(s); st != partlyDownloaded || n != 100 {
		t.Fatalf("state before = %d (%d bytes), want partly 100", st, n)
	}
	if err := am.download(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if len(f.ranges) != 1 || f.ranges[0] != "bytes=100-" {
		t.Fatalf("ranges = %v, want one resume from 100", f.ranges)
	}
	got, _ := os.ReadFile(filepath.Join(am.dir(s), "sub", "model.safetensors"))
	if string(got) != string(f.big) {
		t.Fatal("resumed file differs")
	}
	if _, err := os.Stat(part); err == nil {
		t.Fatal(".part left behind")
	}
	if b, _ := os.ReadFile(filepath.Join(am.dir(s), verifiedMark)); string(b) != s.Rev {
		t.Fatalf(".verified = %q", b)
	}
	if _, err := os.Stat(filepath.Join(am.dir(s), ".gitattributes")); err == nil {
		t.Fatal("fetched .gitattributes")
	}
	if am.got.Load() != am.total.Load() || am.total.Load() != int64(len(f.big)+len(f.small)) {
		t.Fatalf("progress %d of %d", am.got.Load(), am.total.Load())
	}
	if st, _ := am.state(s); st != downloaded || am.target(s.ID) != am.dir(s) {
		t.Fatal("not downloaded after download")
	}
}

func TestDownloadRejectsShaMismatch(t *testing.T) {
	am, s := testAM(t)
	f := newFakeHF(t, s)
	f.badBigBytes = true
	am.base = f.srv.URL
	err := am.download(context.Background(), s)
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("err = %v, want SHA-256 mismatch", err)
	}
	dir := filepath.Join(am.dir(s), "sub")
	for _, n := range []string{"model.safetensors", "model.safetensors.part"} {
		if _, e := os.Stat(filepath.Join(dir, n)); e == nil {
			t.Fatalf("%s kept after a bad hash", n)
		}
	}
	if _, e := os.Stat(filepath.Join(am.dir(s), verifiedMark)); e == nil {
		t.Fatal(".verified written after a failure")
	}
}

func TestDownloadNeedsFreeSpace(t *testing.T) {
	am, s := testAM(t)
	f := newFakeHF(t, s)
	am.base = f.srv.URL
	am.freeSpace = func(string) (int64, error) { return 1 << 20, nil }
	err := am.download(context.Background(), s)
	if err == nil || !strings.Contains(err.Error(), "Needs") || !strings.Contains(err.Error(), "available") {
		t.Fatalf("err = %v, want Needs X free, Y available", err)
	}
}

func TestHFCacheCountsAsDownloaded(t *testing.T) {
	am, s := testAM(t)
	snap := am.hfSnapshot(s)
	os.MkdirAll(snap, 0o755)
	os.WriteFile(filepath.Join(snap, "config.json"), []byte("{}"), 0o644)
	if st, _ := am.state(s); st != downloaded {
		t.Fatal("HF cache not counted")
	}
	if am.target(s.ID) != s.Repo {
		t.Fatalf("target %q, want the repo id", am.target(s.ID))
	}
}

// ---- the picker ----

func openPicker(t *testing.T) tuiModel {
	m := testTUI(t)
	m, _ = press(m, kDown) // AI Chat
	m = typeText(m, "/model")
	m, _ = press(m, kEnter)
	if m.ov != ovModels {
		t.Fatal("/model did not open the picker")
	}
	return m
}

func TestPickerEnterOnDownloadedSetsAndPersists(t *testing.T) {
	m := testTUI(t)
	s, _ := specByID("qwen3-1.7b")
	os.MkdirAll(m.am.dir(s), 0o755)
	os.WriteFile(filepath.Join(m.am.dir(s), verifiedMark), []byte(s.Rev), 0o644)
	m, _ = press(m, kDown)
	m = typeText(m, "/model")
	m, _ = press(m, kEnter)
	if v := m.View(); !strings.Contains(v, "Automatic (→ Qwen3 4B)") || !strings.Contains(v, "Downloaded") || !strings.Contains(v, "Fits") {
		t.Fatalf("picker view lacks rows:\n%s", v)
	}
	m, _ = press(m, kDown, kDown, kDown) // Automatic, 0.6B, 0.8B, 1.7B
	m, _ = press(m, kEnter)
	if m.ov != ovNone || m.st.AIModel != "qwen3-1.7b" {
		t.Fatalf("ov %v choice %q", m.ov, m.st.AIModel)
	}
	if m.ai.model != m.am.dir(s) {
		t.Fatalf("ai model %q, want the local dir", m.ai.model)
	}
	st2, _ := loadStore(m.st.path)
	if st2.AIModel != "qwen3-1.7b" {
		t.Fatal("choice not persisted")
	}
}

func TestPickerDeleteAsksThenDeletes(t *testing.T) {
	m := testTUI(t)
	s, _ := specByID("qwen3-0.6b")
	os.MkdirAll(m.am.dir(s), 0o755)
	os.WriteFile(filepath.Join(m.am.dir(s), verifiedMark), []byte(s.Rev), 0o644)
	m, _ = press(m, kDown)
	m = typeText(m, "/model")
	m, _ = press(m, kEnter)
	m, _ = press(m, kDown) // Automatic -> 0.6B is row 1
	m = feed(m, kRune('x'))
	if !strings.Contains(m.View(), "Delete the downloaded files?") {
		t.Fatal("no confirmation")
	}
	m = feed(m, kRune('n'))
	if _, err := os.Stat(m.am.dir(s)); err != nil {
		t.Fatal("deleted without y")
	}
	m = feed(feed(m, kRune('x')), kRune('y'))
	if _, err := os.Stat(m.am.dir(s)); err == nil {
		t.Fatal("not deleted after y")
	}
}

func TestPickerEscCloses(t *testing.T) {
	m, _ := press(openPicker(t), kEsc)
	if m.ov != ovNone {
		t.Fatal("Esc left the picker open")
	}
}

func TestProgressLineWhileDownloading(t *testing.T) {
	m := testTUI(t)
	m, _ = press(m, kDown)
	if strings.Contains(m.View(), "Downloading") {
		t.Fatal("progress without a download")
	}
	m.am.busy, m.am.name = true, "Qwen3 4B"
	m.am.total.Store(2 << 30)
	m.am.got.Store(1 << 30)
	if v := m.View(); !strings.Contains(v, "Downloading Qwen3 4B: 1.0 GB of 2.0 GB · /model to cancel") {
		t.Fatalf("no progress line:\n%s", v)
	}
	m.am.cancel = func() {}
	m = feed(m, dlDoneMsg{err: context.Canceled})
	if m.am.busy || strings.Contains(m.View(), "Downloading Qwen3") {
		t.Fatal("progress stays after cancel")
	}
}

func TestQwenPackLightRunsFromLangchainGPT(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VIPER_PACK_DIR", dir)
	s, ok := specByID("qwen-pack-light")
	if !ok || !isPack(s) {
		t.Fatal("Qwen Pack Light missing from the catalogue")
	}
	am := &aiModels{}
	if st, _ := am.state(s); st != notDownloaded {
		t.Fatal("pack without langchain-gpt must not count as downloaded")
	}
	if got := am.target("qwen-pack-light"); got != packPrefix+dir {
		t.Fatalf("target %q", got)
	}
}
