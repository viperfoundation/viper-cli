package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestGGUFCatalogueIsPinned(t *testing.T) {
	hex40 := regexp.MustCompile(`^[0-9a-f]{40}$`)
	var specs []aiModelSpec
	for _, s := range ggufCatalogue {
		specs = append(specs, s)
		specs = append(specs, s.Parts...)
	}
	for _, s := range specs {
		if isPack(s) {
			continue
		}
		if !hex40.MatchString(s.Rev) || ggufFile(s) == "" {
			t.Errorf("%s: rev %q file %q", s.ID, s.Rev, ggufFile(s))
		}
	}
	for _, id := range []string{"qwen3-1.7b", "qwen3-4b", "gpt-oss-20b"} { // autoSpec ids exist in both catalogues
		found := false
		for _, s := range ggufCatalogue {
			found = found || s.ID == id
		}
		if !found {
			t.Errorf("GGUF catalogue lacks %s", id)
		}
	}
}

// A GGUF repo holds many quantisations: only the pinned file is listed, downloaded and verified.
func TestGGUFDownloadsOnlyItsFile(t *testing.T) {
	body := []byte("gguf-bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/models/Qwen/Qwen3-0.6B-GGUF/tree/23749fefcc72300e3a2ad315e1317431b06b590a" {
			json.NewEncoder(w).Encode([]map[string]any{
				{"type": "file", "path": "Qwen3-0.6B-Q8_0.gguf", "size": len(body), "lfs": map[string]any{"oid": "ff", "size": len(body)}},
				{"type": "file", "path": "Other-Q4.gguf", "size": 5},
			})
			return
		}
		w.Write(body)
	}))
	defer srv.Close()
	am := newAIModels()
	am.base, am.hc = srv.URL, srv.Client()
	dir := t.TempDir()
	old := aiModelsDir
	aiModelsDir = func() string { return dir }
	defer func() { aiModelsDir = old }()
	s := ggufCatalogue[0]
	f, err := am.files(s)
	if err != nil || len(f) != 1 || f[0].Path != "Qwen3-0.6B-Q8_0.gguf" {
		t.Fatalf("files %v %v", f, err)
	}
	if err := am.download(context.Background(), s); err == nil { // wrong sha256 must discard the file
		t.Fatal("bad sha accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, s.ID, "Qwen3-0.6B-Q8_0.gguf")); err == nil {
		t.Fatal("unverified file kept")
	}
}
