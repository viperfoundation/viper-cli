//go:build viperllm && darwin && cgo

package main

import (
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestTranscribeSpokenM4A: macOS `say` speaks a sentence, afconvert makes the app's voice m4a, Whisper reads it back.
// Runs only where Whisper is installed (AI Chat /voice downloads it).
func TestTranscribeSpokenM4A(t *testing.T) {
	if !whisperInstalled() {
		t.Skip("Whisper is not installed")
	}
	dir := t.TempDir()
	aiff, m4a := filepath.Join(dir, "s.aiff"), filepath.Join(dir, "vm.m4a")
	if err := osexec.Command("say", "-v", "Samantha", "-o", aiff, "Meet me tomorrow at ten at the office").Run(); err != nil {
		t.Skip("say unavailable")
	}
	if err := osexec.Command("afconvert", "-f", "m4af", "-d", "aac@44100", "-c", "1", "-b", "32000", aiff, m4a).Run(); err != nil {
		t.Fatal(err)
	}
	got, err := transcribeFile(m4a)
	if err != nil {
		t.Fatal(err)
	}
	if l := strings.ToLower(got); !strings.Contains(l, "tomorrow") || !strings.Contains(l, "office") {
		t.Fatalf("heard %q", got)
	}
	_ = os.Remove(m4a)
}
