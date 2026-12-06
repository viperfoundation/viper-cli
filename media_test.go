package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestMediaLines(t *testing.T) {
	cases := []struct {
		r    mediaRef
		want string
	}{
		{mediaRef{Kind: kindVoice, DurMs: 23600, File: "x"}, "🎤 голосовое 0:23"},
		{mediaRef{Kind: kindVideoNote, DurMs: 12000, File: "x"}, "⭕ кружок 0:12"},
		{mediaRef{Kind: kindFile, Name: "clip.MP4", File: "x"}, "🎬 видео"},
		{mediaRef{Kind: kindFile, Name: "x.pdf", File: "x"}, "📎 файл x.pdf"},
		{mediaRef{Kind: kindFile, Name: "a.jpg", File: "x"}, "🖼 фото"},
		{mediaRef{Kind: kindVoice, DurMs: 83000}, "🎤 голосовое 1:23 ⏳"},
		{mediaRef{Kind: kindVoice, DurMs: 5000, Err: "expired on the relay"}, "🎤 голосовое 0:05 ⚠ expired on the relay"},
		{mediaRef{Kind: kindVoice, DurMs: 5000, File: "x", Text: "привет"}, "🎤 голосовое 0:05\n“привет”"},
	}
	for _, c := range cases {
		if got := c.r.line(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
	}
	// a voice file named like a video must not be called video
	if (&mediaRef{Kind: kindVoice, Name: "a.mp4"}).isVideo() {
		t.Error("voice is voice")
	}
}

// mediaTUI is a chat with Anna (a contact) and a fake download.
func mediaTUI(t *testing.T) (tuiModel, string, *[]string) {
	t.Helper()
	m := testTUI(t)
	old := media
	media = &mediaStore{dir: filepath.Join(t.TempDir(), mediaDirName)}
	t.Cleanup(func() { media = old; vlt = nil })
	peer := peerKey(t)
	m.st.addContact(peer, "Anna")
	var calls []string
	m.mediaGet = func(id, p string, contact bool, save func([]byte) error) error {
		calls = append(calls, id)
		if !contact {
			return errors.New("not a contact")
		}
		return save([]byte("RIFFfake-audio"))
	}
	m.sel = indexOf(m.rows(), peer)
	m.focusTo(focusInput)
	return m, peer, &calls
}

// drain feeds a Cmd's message back, as the program does.
func drain(m tuiModel, cmd tea.Cmd) tuiModel {
	for cmd != nil {
		msg := cmd()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				m = drain(m, c)
			}
			return m
		}
		if _, tick := msg.(recTick); tick { // the tick re-arms itself for ever
			return m
		}
		x, c := m.Update(msg)
		m, cmd = x.(tuiModel), c
	}
	return m
}

func TestIncomingOfferStoresLineAndDownloads(t *testing.T) {
	m, peer, calls := mediaTUI(t)
	offer := appOffer("voice", 23600, "vm_23600_"+fixtureID+".m4a")
	x, cmd := m.Update(incomingMsg{from: peer, id: "w1", text: offer, at: time.Unix(100, 0)})
	m = x.(tuiModel)
	last := m.st.Messages[len(m.st.Messages)-1]
	if last.Media == nil || last.Text != "🎤 голосовое 0:23 ⏳" || last.Mine {
		t.Fatalf("stored %+v", last)
	}
	if strings.Contains(last.Text, "RELAY_FILE") {
		t.Fatal("the chat must not show the raw offer")
	}
	// the same offer again (a redelivery under another id) is dropped
	m = feed(m, incomingMsg{from: peer, id: "w2", text: offer, at: time.Unix(101, 0)})
	if len(m.st.chat(peer)) != 1 {
		t.Fatalf("duplicate offer shown: %d", len(m.st.chat(peer)))
	}
	m = drain(m, cmd)
	got := m.st.chat(peer)[0]
	if len(*calls) != 1 || got.Media.File != fixtureID || got.Text != "🎤 голосовое 0:23" {
		t.Fatalf("after the download: calls=%v %+v", *calls, got)
	}
	if b, err := media.load(fixtureID); err != nil || !bytes.Equal(b, []byte("RIFFfake-audio")) {
		t.Fatalf("stored file: %q %v", b, err)
	}
	if st, _ := os.Stat(media.path(fixtureID)); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
}

func TestMediaSealedWithPassword(t *testing.T) {
	m, peer, _ := mediaTUI(t)
	kdfOld := kdfDefault
	kdfDefault = kdfParams{1, 64, 1} // fast for the test
	t.Cleanup(func() { kdfDefault = kdfOld })
	vlt = newVault("correct horse")
	secret := []byte("the words nobody else may read")
	m.mediaGet = func(id, p string, c bool, save func([]byte) error) error { return save(secret) }
	x, cmd := m.Update(incomingMsg{from: peer, id: "w1", text: appOffer("voice", 1000, "a.m4a"), at: time.Unix(1, 0)})
	m = x.(tuiModel)
	m = drain(m, cmd)
	raw, err := os.ReadFile(media.path(fixtureID) + encExt)
	if err != nil || bytes.Contains(raw, secret) || !bytes.HasPrefix(raw, []byte("VIPERENC1\n")) {
		t.Fatalf("on disk must be sealed: %v %q", err, raw[:min(len(raw), 20)])
	}
	if _, err := os.Stat(media.path(fixtureID)); err == nil {
		t.Fatal("no plaintext copy may remain")
	}
	if b, err := media.load(fixtureID); err != nil || !bytes.Equal(b, secret) {
		t.Fatalf("load: %v", err)
	}
	// playing opens a private copy and removes it
	p, done, err := media.open(m.st.chat(peer)[0].Media)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 || !strings.HasSuffix(p, "vm_1000_"+fixtureID+".m4a") {
		t.Fatalf("temp copy %s %v", p, st.Mode())
	}
	done()
	if _, err := os.Stat(p); err == nil {
		t.Fatal("temp copy must be removed")
	}
}

func TestMediaFromNonContactAndExpired(t *testing.T) {
	m, _, _ := mediaTUI(t)
	stranger := peerKey(t)
	x, cmd := m.Update(incomingMsg{from: stranger, id: "w1", text: appOffer("none", 0, "x.pdf"), at: time.Unix(1, 0)})
	m = x.(tuiModel)
	m = drain(m, cmd)
	g := m.st.chat(stranger)[0]
	if g.Media.File != "" || !strings.Contains(g.Text, "⚠") || g.Media.Gone {
		t.Fatalf("a stranger's file must not land: %+v", g)
	}
	// the relay no longer has it: final, never retried
	m.mediaGet = func(string, string, bool, func([]byte) error) error { return errTransferGone }
	m.st.addContact(stranger, "S")
	m.inflight = map[string]bool{}
	m = drain(m, m.fetchCmd(g.ID))
	g = m.st.chat(stranger)[0]
	if !g.Media.Gone || !strings.Contains(g.Text, "expired") {
		t.Fatalf("%+v", g)
	}
	if m.fetchCmd(g.ID) != nil {
		t.Fatal("an expired file is not fetched again")
	}
}

func TestMediaEnterPlaysTranscribeAndAnalyze(t *testing.T) {
	m, peer, _ := mediaTUI(t)
	x, cmd := m.Update(incomingMsg{from: peer, id: "w1", text: appOffer("voice", 4000, "a.m4a"), at: time.Unix(1, 0)})
	m = drain(x.(tuiModel), cmd)
	m.st.Messages = append(m.st.Messages, storedMsg{ID: "t1", Peer: peer, Text: "plain text", At: 5})

	oldT := transcribeFile
	transcribeFile = func(path string) (string, error) {
		if b, err := os.ReadFile(path); err != nil || string(b) != "RIFFfake-audio" || !strings.HasSuffix(path, ".m4a") {
			t.Errorf("the transcriber must get a decrypted .m4a copy: %q %v", path, err)
		}
		return " Завтра в 10 встречаемся у офиса. ", nil
	}
	t.Cleanup(func() { transcribeFile = oldT })

	// /transcribe works on the newest media message even though a text follows it
	m.input.SetValue("/transcribe")
	x2, cmd := m.Update(kEnter)
	m = drain(x2.(tuiModel), cmd)
	got := m.st.chat(peer)[0]
	if got.Media.Text != "Завтра в 10 встречаемся у офиса." || !strings.Contains(got.Text, "“Завтра в 10") {
		t.Fatalf("%+v", got)
	}

	// /analyze: a new AI conversation with the prompt and the model's answer
	var prompt string
	m.ai.call = func(turns []chatTurn) (string, error) {
		prompt = turns[len(turns)-1].Content
		return "Summary: meeting tomorrow.", nil
	}
	m.input.SetValue("/analyze")
	x2, cmd = m.Update(kEnter)
	m = drain(x2.(tuiModel), cmd)
	if len(m.st.AIConvs) == 0 || !strings.HasPrefix(m.st.AIConvs[len(m.st.AIConvs)-1].Title, "Разбор: 🎤 голосовое 0:04") || m.current() != peer {
		t.Fatalf("analysis conversation: %+v current=%s", m.st.AIConvs, m.current())
	}
	conv := aiPrefix + m.st.AIConvs[len(m.st.AIConvs)-1].ID
	chat := m.st.chat(conv)
	if len(chat) != 2 || !strings.Contains(prompt, "Answer in Russian") || !strings.Contains(prompt, "Завтра в 10") || chat[1].Text != "Summary: meeting tomorrow." {
		t.Fatalf("prompt=%q chat=%+v", prompt, chat)
	}
	if m.ai.busy {
		t.Fatal("busy must clear")
	}

	// Enter on the selected media message plays (a Cmd is returned), Enter on text does not
	m.input.SetValue("")
	m, _ = press(m, kUp) // the last message is the text
	m, _ = press(m, kUp) // the voice message
	if !m.msel.on || m.st.chat(peer)[m.msel.idx].Media == nil {
		t.Fatalf("selection idx=%d", m.msel.idx)
	}
	x3, cmd := m.Update(kEnter)
	m = x3.(tuiModel)
	if cmd == nil || !strings.Contains(m.flash, "playing") || m.msel.menu {
		t.Fatalf("Enter on media must play: flash=%q menu=%v", m.flash, m.msel.menu)
	}
}

func TestMediaMenuAndDelete(t *testing.T) {
	m, peer, _ := mediaTUI(t)
	x, cmd := m.Update(incomingMsg{from: peer, id: "w1", text: appOffer("none", 0, "x.pdf"), at: time.Unix(1, 0)})
	m = drain(x.(tuiModel), cmd)
	msg := m.st.chat(peer)[0]
	if keys := func() string {
		var s string
		for _, it := range selMenuItems(msg) {
			s += it.key
		}
		return s
	}(); keys != "pracfsud" { // a pdf: Play only, no Transcribe, no Edit
		t.Fatalf("menu keys %q", keys)
	}
	voice := storedMsg{Media: &mediaRef{Kind: kindVoice}, Mine: true}
	if it := selMenuItems(voice); it[0].key != "p" || it[1].key != "t" || it[2].key != "i" {
		t.Fatalf("voice menu %+v", it)
	}
	m.transcribeCmd(msg, false)
	if !strings.Contains(m.flash, "only voice") {
		t.Fatalf("a pdf is not transcribed: %q", m.flash)
	}
	m.msel.on, m.msel.peer = true, peer
	m.deleteFor([]string{msg.ID})
	if _, err := os.Stat(media.path(fixtureID)); err == nil {
		t.Fatal("deleting the message must delete its file")
	}
}

// stubRecorder replaces the microphone: recordStart writes bytes, recordStop reports secs.
func stubRecorder(t *testing.T, data []byte, secs float64) {
	t.Helper()
	s0, p0, l0 := recordStart, recordStop, recordLevel
	recordStart = func(path string) error { return os.WriteFile(path, data, 0o600) }
	recordStop = func() (float64, error) { return secs, nil }
	recordLevel = func() float64 { return 0.1 }
	t.Cleanup(func() { recordStart, recordStop, recordLevel = s0, p0, l0 })
}

func TestVoiceRecordAndSend(t *testing.T) {
	m, peer, _ := mediaTUI(t)
	stubRecorder(t, []byte("m4a-bytes"), 7.4)
	var uploaded []byte
	m.mediaPut = func(p, path string) (string, error) {
		uploaded, _ = os.ReadFile(path)
		return fixtureID, nil
	}
	var sent []string
	m.send = func(p, text, id string) error { sent = append(sent, p+"|"+text); return nil }
	m.input.SetValue("/voice")
	x, cmd := m.Update(kEnter)
	m = drain(x.(tuiModel), cmd) // opens the microphone; the recording tick keeps running, so drain only the start
	if m.rec == nil || m.rec.starting {
		t.Fatalf("recording must be on: %+v", m.rec)
	}
	if v := ansi.Strip(m.View()); !strings.Contains(v, "REC") || !strings.Contains(v, "Enter sends") {
		t.Fatalf("no recording line:\n%s", v)
	}
	x, cmd = m.Update(kEnter)
	m = drain(x.(tuiModel), cmd)
	if m.rec != nil {
		t.Fatal("Enter ends the recording")
	}
	msgs := m.st.chat(peer)
	if len(msgs) != 1 || !msgs[0].Mine || msgs[0].Media == nil || msgs[0].Text != "🎤 голосовое 0:07" || msgs[0].Media.DurMs != 7400 {
		t.Fatalf("%+v", msgs)
	}
	if string(uploaded) != "m4a-bytes" {
		t.Fatalf("uploaded %q", uploaded)
	}
	if len(sent) != 1 {
		t.Fatalf("sent %v", sent)
	}
	o, ok := parseRelayOffer(strings.TrimPrefix(sent[0], peer+"|"))
	if !ok || o.ID != fixtureID || o.Kind != kindVoice || o.DurMs != 7400 || o.Size != 9 || !strings.HasPrefix(o.Name, "vm_7400_") || !strings.HasSuffix(o.Name, ".m4a") {
		t.Fatalf("the peer must get the app's offer, not the chat line: %q", sent[0])
	}
	// my own copy plays
	if b, err := media.load(msgs[0].Media.File); err != nil || string(b) != "m4a-bytes" {
		t.Fatalf("own copy: %v", err)
	}
}

func TestVoiceCancelAndTooShort(t *testing.T) {
	m, peer, _ := mediaTUI(t)
	stubRecorder(t, []byte("x"), 0.2)
	m.mediaPut = func(string, string) (string, error) { t.Fatal("nothing may upload"); return "", nil }
	for _, key := range []tea.KeyMsg{kEsc, kEnter} {
		m.input.SetValue("/voice")
		x, cmd := m.Update(kEnter)
		m = drain(x.(tuiModel), cmd)
		m, _ = press(m, key)
		if m.rec != nil || len(m.st.chat(peer)) != 0 {
			t.Fatalf("%v: rec=%v msgs=%d", key, m.rec, len(m.st.chat(peer)))
		}
	}
	if !strings.Contains(m.flash, "too short") {
		t.Fatalf("flash %q", m.flash)
	}
	// no microphone: an error, no recording state
	recordStart = func(string) error { return errors.New("microphone access denied") }
	m.input.SetValue("/voice")
	x, cmd := m.Update(kEnter)
	m = drain(x.(tuiModel), cmd)
	if m.rec != nil || !strings.Contains(m.flash, "denied") {
		t.Fatalf("rec=%v flash=%q", m.rec, m.flash)
	}
}

func TestVoiceUploadFailureMarksFailed(t *testing.T) {
	m, peer, _ := mediaTUI(t)
	stubRecorder(t, []byte("abc"), 2)
	m.mediaPut = func(string, string) (string, error) { return "", errors.New("PRO_REQUIRED: too big") }
	m.send = func(string, string, string) error { t.Fatal("no offer without an upload"); return nil }
	m.input.SetValue("/voice")
	x, cmd := m.Update(kEnter)
	m = drain(x.(tuiModel), cmd)
	x, cmd = m.Update(kEnter)
	m = drain(x.(tuiModel), cmd)
	if got := m.st.chat(peer)[0]; got.State != stateFailed || !strings.Contains(m.flash, "PRO_REQUIRED") {
		t.Fatalf("%+v flash=%q", got, m.flash)
	}
}
