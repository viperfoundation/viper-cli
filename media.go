package main

// Voice messages, video circles, videos and files in a chat (the RELAY_FILE offers, relayfile.go). The offer is a chat
// message; the file itself is downloaded once and kept in the media folder next to the chats file:
//   - with a password (the normal start) each file is sealed like the chats file (vault.go: VIPERENC1, XChaCha20-
//     Poly1305, key from the password) as <id>.enc; playing opens it into a 0700 temp folder and removes the copy after;
//   - with -temp (no password, nothing written) it is a 0600 file in a fresh 0700 temp folder, removed on exit.
// The chat line shows what it is ("🎤 voice 0:23"); the message carries a mediaRef.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const mediaDirName = "viper_media"

// mediaRef is what a chat message knows about its file. File is the stored name in the media folder ("" = not here yet).
type mediaRef struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	DurMs int    `json:"ms,omitempty"`
	Name  string `json:"name,omitempty"`
	Size  int64  `json:"size,omitempty"`
	File  string `json:"file,omitempty"`
	Err   string `json:"err,omitempty"`   // why the last download failed
	Gone  bool   `json:"gone,omitempty"`  // the relay no longer has it: no retry
	Text  string `json:"text,omitempty"`  // the transcript, once made
	Offer string `json:"offer,omitempty"` // my own message: the RELAY_FILE text to (re)send
}

var hexID = regexp.MustCompile(`^[0-9a-f]{64}$`)

func refFromOffer(o relayOffer) *mediaRef {
	return &mediaRef{ID: o.ID, Kind: o.Kind, DurMs: o.DurMs, Name: o.Name, Size: o.Size}
}

func fmtDur(ms int) string {
	s := ms / 1000
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func (r *mediaRef) ext() string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(r.Name), "."))
}

func (r *mediaRef) isVideo() bool {
	switch r.ext() {
	case "mp4", "mov", "m4v":
		return r.Kind != kindVoice
	}
	return false
}

func (r *mediaRef) isPhoto() bool {
	switch r.ext() {
	case "jpg", "jpeg", "png", "heic", "gif", "webp":
		return r.Kind == kindFile
	}
	return false
}

// transcribable: the audio can be turned into text (voice, circles and videos, as in the app's menu).
func (r *mediaRef) transcribable() bool {
	return r.Kind == kindVoice || r.Kind == kindVideoNote || r.isVideo()
}

// line is the chat line: "🎤 voice 0:23", "⭕ circle 0:12", "🎬 video", "📎 file x.pdf" (голосовое, кружок, видео, файл when the UI is Russian), then the state and the transcript.
func (r *mediaRef) line() string {
	var s string
	switch {
	case r.Kind == kindVoice:
		s = "🎤 " + tr("voice") + " " + fmtDur(r.DurMs)
	case r.Kind == kindVideoNote:
		s = "⭕ " + tr("circle") + " " + fmtDur(r.DurMs)
	case r.isVideo():
		s = "🎬 " + tr("video")
	case r.isPhoto():
		s = "🖼 " + tr("photo")
	default:
		s = "📎 " + tr("file") + " " + r.Name
	}
	switch {
	case r.File != "":
	case r.Err != "":
		s += " ⚠ " + r.Err
	default:
		s += " ⏳"
	}
	if r.Text != "" {
		s += "\n“" + r.Text + "”"
	}
	return s
}

// mediaStore is the media folder.
type mediaStore struct{ dir string }

var media = &mediaStore{dir: mediaDirName}

func (s *mediaStore) path(id string) string { return filepath.Join(s.dir, id) }

func (s *mediaStore) ready() error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(s.dir, 0o700)
}

// save stores the file under its transfer id: sealed with the password when there is one, else 0600.
func (s *mediaStore) save(id string, plain []byte) error {
	if !hexID.MatchString(id) {
		return fmt.Errorf("bad media id")
	}
	if err := s.ready(); err != nil {
		return err
	}
	if vlt != nil {
		return vlt.writeFile(s.path(id), plain)
	}
	return writeAtomic(s.path(id), plain)
}

func (s *mediaStore) load(id string) ([]byte, error) {
	if !hexID.MatchString(id) {
		return nil, fmt.Errorf("bad media id")
	}
	if vlt != nil {
		return vlt.readFile(s.path(id))
	}
	return os.ReadFile(s.path(id))
}

// remove deletes the stored file (a deleted message takes its file along).
func (s *mediaStore) remove(id string) {
	if !hexID.MatchString(id) {
		return
	}
	for _, p := range []string{s.path(id), s.path(id) + encExt} {
		shredRemove(p)
	}
}

// open puts a readable copy of the file in a private temp folder, named like the app names it so players and `open`
// see the right type; cleanup removes the copy.
func (s *mediaStore) open(r *mediaRef) (path string, cleanup func(), err error) {
	plain, err := s.load(r.ID)
	if err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp("", "viper-media-")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { os.RemoveAll(dir) }
	name := mediaFileName(r.Kind, r.DurMs, r.ID)
	if r.Kind == kindFile {
		name = r.ID[:8] + "_" + safeFileName(r.Name)
	}
	path = filepath.Join(dir, name)
	if err := os.WriteFile(path, plain, 0o600); err != nil {
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}

var unsafeName = regexp.MustCompile(`[^\p{L}\p{N}._ -]`)

func safeFileName(n string) string {
	n = strings.TrimLeft(unsafeName.ReplaceAllString(filepath.Base(n), "_"), ".")
	if n == "" {
		return "file"
	}
	return n
}
