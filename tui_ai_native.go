package main

// Ordinary AI Chat models in process (viperllm build): the model string is a local directory or a repo id whose
// Hugging Face snapshot is on disk; anything else (not downloaded, the pack) keeps the mlx_lm.server path.

import (
	"os"
	"path/filepath"
	"strings"
)

// nativeModelDir is the model folder to load in process, or "" when there is none.
func nativeModelDir(model string) string {
	if strings.HasPrefix(model, packPrefix) {
		return ""
	}
	if filepath.IsAbs(model) {
		if _, err := os.Stat(filepath.Join(model, "config.json")); err == nil {
			return model
		}
		return ""
	}
	snaps, _ := filepath.Glob(filepath.Join(hfCacheDir(), "models--"+strings.ReplaceAll(model, "/", "--"), "snapshots", "*", "config.json"))
	if len(snaps) == 0 {
		return ""
	}
	return filepath.Dir(snaps[len(snaps)-1])
}

// native loads the engine on first use and keeps it for the same folder.
func (l *localModel) native(dir string) (*nativeGen, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.nat != nil && l.natDir == dir {
		return l.nat, nil
	}
	if l.nat != nil {
		l.nat.Close()
		l.nat = nil
	}
	g, err := newNativeGen(dir, 800)
	if err != nil {
		return nil, err
	}
	l.nat, l.natDir = g, dir
	return g, nil
}

// closeNative is called with l.mu held (stop).
func (l *localModel) closeNative() {
	if l.nat != nil {
		l.nat.Close()
		l.nat = nil
	}
}
