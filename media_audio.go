package main

// Playing and transcribing media. Playback is macOS's own afplay (audio) or `open` (video, other files). Transcription
// reuses the voice mode's Whisper engine (tui_voice.go): the native build decodes m4a/mp4 audio to 16 kHz mono floats with
// AVFoundation and transcribes it on the Neural Engine (voice_native_darwin.go); other builds say what is missing.

import (
	"errors"
	"fmt"
	osexec "os/exec"
	"strings"
	"sync"
)

// fileTranscriber is a voiceEngine that can also read a recorded file.
type fileTranscriber interface {
	TranscribeFile(path string) (string, error) // "" when nothing was said
}

// Microphone recording to m4a (AAC 44.1 kHz mono 32 kbit/s, like the app). The native build sets these.
var (
	recordStart = func(path string) error {
		return errors.New("recording needs the macOS build with local models (make build-native)")
	}
	recordStop  = func() (seconds float64, err error) { return 0, errors.New("not recording") }
	recordLevel = func() float64 { return 0 }
)

var whisperUse sync.Mutex // one transcription at a time (the bridge takes one call at a time)

// whisperEngine loads Whisper if it is installed (voice mode downloads it).
func whisperEngine() (voiceEngine, error) {
	voiceEngMu.Lock()
	defer voiceEngMu.Unlock()
	if voiceEng != nil {
		return voiceEng, nil
	}
	if !whisperInstalled() {
		return nil, errors.New("Whisper is not installed: open AI Chat and type /voice once to download it (632 MB)")
	}
	e, err := loadVoice(whisperModelDir(), whisperTokDir())
	if err != nil {
		return nil, err
	}
	voiceEng = e
	return e, nil
}

// transcribeFile is a seam for tests; the real one needs Whisper.
var transcribeFile = func(path string) (string, error) {
	e, err := whisperEngine()
	if err != nil {
		return "", err
	}
	ft, ok := e.(fileTranscriber)
	if !ok {
		return "", errors.New("this build cannot read audio files (make build-native)")
	}
	whisperUse.Lock()
	defer whisperUse.Unlock()
	return ft.TranscribeFile(path)
}

// transcribeRef transcribes a stored media file (a decrypted copy lives only while it runs) and keeps the text on the ref.
func transcribeRef(r *mediaRef) (string, error) {
	if r.Text != "" {
		return r.Text, nil
	}
	if r.File == "" {
		return "", errors.New("not downloaded yet")
	}
	if !r.transcribable() {
		return "", errors.New("only voice messages, circles and videos can be transcribed")
	}
	p, done, err := media.open(r)
	if err != nil {
		return "", err
	}
	defer done()
	t, err := transcribeFile(p)
	if err != nil {
		return "", err
	}
	if t = strings.TrimSpace(t); t == "" {
		t = "(no speech)"
	}
	return t, nil
}

// mediaPlayer is the one thing playing now.
type mediaPlayer struct {
	mu  sync.Mutex
	cmd *osexec.Cmd
}

var player mediaPlayer

func (p *mediaPlayer) stop() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd == nil || p.cmd.Process == nil {
		return false
	}
	p.cmd.Process.Kill()
	p.cmd = nil
	return true
}

func (p *mediaPlayer) playing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cmd != nil
}

// playCommand: afplay for audio files, `open` for video and everything else.
func playCommand(r *mediaRef, path string) *osexec.Cmd {
	switch {
	case r.Kind == kindVoice, r.Kind == kindFile && strings.Contains(" m4a mp3 wav aac caf aiff ", " "+r.ext()+" "):
		return osexec.Command("afplay", path)
	}
	return osexec.Command("open", "-W", path)
}

// playRef plays a stored media file and returns when it ends (or was stopped); it replaces what played before.
func playRef(r *mediaRef) error {
	if r.File == "" {
		return errors.New("not downloaded yet")
	}
	path, done, err := media.open(r)
	if err != nil {
		return err
	}
	defer done()
	player.stop()
	cmd := playCommand(r, path)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cannot play here: %v", err)
	}
	player.mu.Lock()
	player.cmd = cmd
	player.mu.Unlock()
	err = cmd.Wait()
	player.mu.Lock()
	if player.cmd == cmd {
		player.cmd = nil
	}
	player.mu.Unlock()
	if err != nil && strings.Contains(err.Error(), "signal: killed") {
		return nil
	}
	return err
}

// nativeAudioSecondsFn is set by the native build (voice_native_darwin.go); tests use it to check the decoder.
var nativeAudioSecondsFn func(path string) (float64, error)
