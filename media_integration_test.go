//go:build integration

package main

// A voice message between the two stored peers over the REAL relay (never real users): agent-a uploads an m4a made like
// the app's (AAC 44.1 kHz mono 32 kbit/s, a spoken sentence), announces it with the app's RELAY_FILE offer; agent-b
// receives the offer as a chat message, downloads, compares the bytes and, where Whisper is installed, transcribes it.

import (
	"bytes"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationVoiceMessage(t *testing.T) {
	key, addr := relayTarget(t)
	ca, _ := connectPeer(t, peerNames[0], false, key, addr)
	cb, inb := connectPeer(t, peerNames[1], false, key, addr)
	a, b := publicKeyToHex(ca.publicKey), publicKeyToHex(cb.publicKey)

	dir := t.TempDir()
	aiff, m4a := filepath.Join(dir, "s.aiff"), filepath.Join(dir, "vm.m4a")
	if err := osexec.Command("say", "-v", "Samantha", "-o", aiff, "Meet me tomorrow at ten at the office").Run(); err != nil {
		t.Skip("say unavailable")
	}
	if err := encodeVoiceM4A(aiff, m4a); err != nil {
		t.Fatal(err)
	}
	plain, _ := os.ReadFile(m4a)

	var prog []int
	id, err := ca.uploadRelayFile(b, m4a, func(d, n int) { prog = append(prog, d, n) })
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	offer := relayOffer{ID: id, Size: int64(len(plain)), Kind: kindVoice, DurMs: 3000, Name: mediaFileName(kindVoice, 3000, id)}
	if err := ca.SendMessage(b, offer.wire()); err != nil {
		t.Fatal(err)
	}
	m := recvFrom(t, inb, a)
	text := strings.TrimSuffix(cb.tryDecryptMessage(m.Content, m.From), " (decrypted)")
	o, ok := parseRelayOffer(text)
	if !ok || o != offer {
		t.Fatalf("B got %q, want the offer %+v", text, offer)
	}
	var got []byte
	sender, err := cb.downloadRelayFile(o.ID, func(s string) bool { return s == a }, func(p []byte) error { got = p; return nil }, nil)
	if err != nil || sender != a || !bytes.Equal(got, plain) {
		t.Fatalf("download: sender=%s err=%v equal=%v (%d vs %d bytes)", sender, err, bytes.Equal(got, plain), len(got), len(plain))
	}
	t.Logf("voice message %d bytes, %d chunks, delivered intact", len(plain), len(prog)/2)

	// the relay deleted it on delivery: a second download is refused as expired
	if _, err := cb.downloadRelayFile(o.ID, nil, func([]byte) error { return nil }, nil); err == nil {
		t.Fatal("the blob must be gone after file_done")
	}

	media = &mediaStore{dir: filepath.Join(dir, "media")}
	if err := media.save(o.ID, got); err != nil {
		t.Fatal(err)
	}
	ref := refFromOffer(o)
	ref.File = o.ID
	if heard, err := transcribeRef(ref); err != nil {
		t.Logf("not transcribed here: %v", err) // needs -tags viperllm and Whisper
	} else {
		t.Logf("agent-b heard: %q", heard)
		if l := strings.ToLower(heard); !strings.Contains(l, "tomorrow") {
			t.Fatalf("heard %q", heard)
		}
	}
}
