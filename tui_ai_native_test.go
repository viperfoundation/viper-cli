package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeModelDir(t *testing.T) {
	hf := t.TempDir()
	was := hfCacheDir
	hfCacheDir = func() string { return hf }
	t.Cleanup(func() { hfCacheDir = was })
	snap := filepath.Join(hf, "models--a--b", "snapshots", "rev1")
	os.MkdirAll(snap, 0o755)
	if nativeModelDir("a/b") != "" {
		t.Fatal("no config.json yet")
	}
	os.WriteFile(filepath.Join(snap, "config.json"), []byte("{}"), 0o644)
	if got := nativeModelDir("a/b"); got != snap {
		t.Fatalf("got %q", got)
	}
	if nativeModelDir(snap) != snap || nativeModelDir("pack:"+snap) != "" || nativeModelDir("x/y") != "" {
		t.Fatal("path / pack / missing")
	}
}
