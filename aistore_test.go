package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func newID(t *testing.T) ed25519.PrivateKey {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestAISealRoundtripTamperAndWrongKey(t *testing.T) {
	k, other := newID(t), newID(t)
	plain := []byte(`{"secret":"how do I hide from the relay"}`)
	f, err := aiSeal(k.Seed(), plain)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := aiOpen(k.Seed(), f); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("roundtrip: %q %v", got, err)
	}
	if bytes.Contains(f, []byte("hide from the relay")) {
		t.Fatal("plaintext in the file")
	}
	if _, err := aiOpen(other.Seed(), f); err == nil {
		t.Fatal("another identity opened the file")
	}
	for _, i := range []int{0, len(aiMagic), len(aiMagic) + 5, aiHdrLen + 3, len(f) - 1} { // magic, version, salt, nonce, tag
		c := append([]byte(nil), f...)
		c[i] ^= 1
		if _, err := aiOpen(k.Seed(), c); err == nil {
			t.Fatalf("flipped byte %d went unnoticed", i)
		}
	}
	if _, err := aiOpen(k.Seed(), f[:20]); err == nil {
		t.Fatal("truncated file opened")
	}
}

func TestAISealFreshNonceAndSaltEachWrite(t *testing.T) {
	k := newID(t)
	a, _ := aiSeal(k.Seed(), []byte("same"))
	b, _ := aiSeal(k.Seed(), []byte("same"))
	if bytes.Equal(a[aiHdrLen-aiSaltLen:aiHdrLen], b[aiHdrLen-aiSaltLen:aiHdrLen]) {
		t.Fatal("salt repeated")
	}
	n := aiHdrLen + 24
	if bytes.Equal(a[aiHdrLen:n], b[aiHdrLen:n]) || bytes.Equal(a, b) {
		t.Fatal("nonce repeated")
	}
}

func aiStoreAt(t *testing.T, dir string) *chatStore {
	st, err := loadStore(filepath.Join(dir, chatsFile))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestAIStoreFileHasNoPlaintextAndSurvivesReload(t *testing.T) {
	dir, k := t.TempDir(), newID(t)
	st := aiStoreAt(t, dir)
	if err := st.openAI(k); err != nil {
		t.Fatal(err)
	}
	m := newTUI(st, strings.Repeat("a", 64), "")
	m.gotoTab(tabAI)
	m.addAI(m.current(), "purple needle question", true)
	m.addAI(m.current(), "purple needle answer", false)
	raw, err := os.ReadFile(filepath.Join(dir, aiFileName))
	if err != nil || bytes.Contains(raw, []byte("purple needle")) {
		t.Fatalf("ai file: %v plaintext=%v", err, bytes.Contains(raw, []byte("purple needle")))
	}
	if fi, _ := os.Stat(filepath.Join(dir, aiFileName)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if c, _ := os.ReadFile(filepath.Join(dir, chatsFile)); bytes.Contains(c, []byte("purple needle")) {
		t.Fatal("AI text in the chats file")
	}
	again := aiStoreAt(t, dir)
	if err := again.openAI(k); err != nil || len(again.AIConvs) != 1 || len(again.chat(aiPrefix+again.AIConvs[0].ID)) != 2 {
		t.Fatalf("reload: %v %+v", err, again.AIConvs)
	}
}

func TestAIStoreUnreadableFileIsKeptNotReplaced(t *testing.T) {
	for name, damage := range map[string]func(path string, k ed25519.PrivateKey) ed25519.PrivateKey{
		"tampered": func(p string, k ed25519.PrivateKey) ed25519.PrivateKey {
			b, _ := os.ReadFile(p)
			b[len(b)-1] ^= 1
			os.WriteFile(p, b, 0o600)
			return k
		},
		"other identity": func(p string, k ed25519.PrivateKey) ed25519.PrivateKey { return newID(t) },
	} {
		dir, k := t.TempDir(), newID(t)
		st := aiStoreAt(t, dir)
		st.openAI(k)
		m := newTUI(st, strings.Repeat("a", 64), "")
		m.gotoTab(tabAI)
		m.addAI(m.current(), "hello", true)
		p := filepath.Join(dir, aiFileName)
		before, _ := os.ReadFile(p)
		use := damage(p, k)
		before, _ = os.ReadFile(p)
		again := aiStoreAt(t, dir)
		err := again.openAI(use)
		if err == nil || !strings.Contains(err.Error(), "kept as") || len(again.AIConvs) != 0 {
			t.Fatalf("%s: err=%v convs=%v", name, err, again.AIConvs)
		}
		bad, _ := filepath.Glob(p + ".bad-*")
		if len(bad) != 1 {
			t.Fatalf("%s: no .bad copy: %v", name, bad)
		}
		if kept, _ := os.ReadFile(bad[0]); !bytes.Equal(kept, before) {
			t.Fatalf("%s: the kept file changed", name)
		}
	}
}

func TestAIMigrationFromOldSingleChatIsVerifiedAndIdempotent(t *testing.T) {
	dir, k := t.TempDir(), newID(t)
	st := aiStoreAt(t, dir)
	st.Messages = []storedMsg{{ID: "ai-1", Peer: aiPeer, Mine: true, Text: "old question", At: 100},
		{ID: "ai-2", Peer: aiPeer, Text: "old answer", At: 101}, {ID: "x", Peer: "b" + strings.Repeat("0", 63), Text: "human", At: 5}}
	st.save()
	again := aiStoreAt(t, dir)
	if len(again.chat(aiPeer)) != 2 {
		t.Fatal("setup: old chat not in the chats file")
	}
	if err := again.openAI(k); err != nil {
		t.Fatal(err)
	}
	if len(again.chat(aiPeer)) != 0 || len(again.chat(aiPrefix+"legacy")) != 2 || len(again.AIConvs) != 1 {
		t.Fatalf("migrated: old=%d new=%d convs=%d", len(again.chat(aiPeer)), len(again.chat(aiPrefix+"legacy")), len(again.AIConvs))
	}
	if c, _ := os.ReadFile(filepath.Join(dir, chatsFile)); bytes.Contains(c, []byte("old question")) || !bytes.Contains(c, []byte("human")) {
		t.Fatal("chats file: old AI text still there, or a human chat lost")
	}
	third := aiStoreAt(t, dir)
	if err := third.openAI(k); err != nil || len(third.AIConvs) != 1 || len(third.chat(aiPrefix+"legacy")) != 2 {
		t.Fatalf("second run: %v convs=%d", err, len(third.AIConvs))
	}
	// crash between the write and the removal: the old chat is still in the chats file, the conversation is already in ai_chats.enc
	crashed := aiStoreAt(t, dir)
	crashed.Messages = append(crashed.Messages, storedMsg{ID: "ai-1", Peer: aiPeer, Mine: true, Text: "old question", At: 100},
		storedMsg{ID: "ai-2", Peer: aiPeer, Text: "old answer", At: 101})
	crashed.save()
	last := aiStoreAt(t, dir)
	if err := last.openAI(k); err != nil || len(last.AIConvs) != 1 || len(last.chat(aiPrefix+"legacy")) != 2 || len(last.chat(aiPeer)) != 0 {
		t.Fatalf("after a crash: %v convs=%d", err, len(last.AIConvs))
	}
}

func TestAIMigrationKeepsOldChatWhenWriteFails(t *testing.T) {
	st := &chatStore{path: filepath.Join(t.TempDir(), chatsFile)}
	st.Messages = []storedMsg{{ID: "ai-1", Peer: aiPeer, Mine: true, Text: "q", At: 1}}
	st.ai = aiFile{path: filepath.Join(t.TempDir(), "no", "such", "dir", aiFileName), seed: newID(t).Seed()}
	if err := st.migrateLegacyAI(); err == nil || len(st.chat(aiPeer)) != 1 {
		t.Fatalf("err=%v old=%d: the old chat must stay when the new file is not written", err, len(st.chat(aiPeer)))
	}
}

func TestAITempWritesNothing(t *testing.T) {
	dir := t.TempDir()
	st, _ := loadStore("") // -temp
	if err := st.openAI(newID(t)); err != nil {
		t.Fatal(err)
	}
	m := newTUI(st, strings.Repeat("a", 64), "")
	m.gotoTab(tabAI)
	m.addAI(m.current(), "memory only", true)
	if es, _ := os.ReadDir(dir); len(es) != 0 || st.ai.path != "" || len(st.chat(m.current())) != 1 {
		t.Fatalf("temp: files=%d path=%q", len(es), st.ai.path)
	}
}

func TestAIConversationsNewOpenRenameDelete(t *testing.T) {
	m := testTUI(t)
	m.st.openAI(testIdentity)
	var seen [][]chatTurn
	m.ai.call = func(t []chatTurn) (string, error) { seen = append(seen, t); return "ans", nil }
	m, _ = press(m, rn('3'))
	first := m.current()
	m = typeText(m, "first question here")
	m, cmd := press(m, kEnter)
	m = feed(m, cmd())
	m, _ = press(m, kEsc, rn('n')) // list focus, new conversation
	second := m.current()
	if second == first || len(m.aiRows()) != 2 {
		t.Fatalf("n did not open a new conversation: %v", m.aiRows())
	}
	m = typeText(m, "second topic")
	m, cmd = press(m, kEnter)
	m = feed(m, cmd())
	if last := seen[len(seen)-1]; len(last) != 2 || last[1].Content != "second topic" {
		t.Fatalf("the model got another conversation's history: %+v", last)
	}
	if r := m.aiRows(); r[0] != second || r[1] != first {
		t.Fatalf("order %v", r)
	}
	if m.name(first) != "first question here" {
		t.Fatalf("title %q", m.name(first))
	}
	m, _ = press(m, kEsc, kDown, kEnter) // open the first one
	if m.current() != first || m.focus != focusInput {
		t.Fatalf("Enter did not open the first conversation: %s", m.current())
	}
	m, _ = press(m, kEsc, rn('r'))
	m.input.SetValue("My title")
	m, _ = press(m, kEnter)
	if m.name(first) != "My title" || m.focus != focusList {
		t.Fatalf("rename: %q", m.name(first))
	}
	m, _ = press(m, rn('d'))
	if !strings.Contains(m.View(), "Delete") {
		t.Fatal("no delete confirmation")
	}
	m, _ = press(m, rn('x')) // any other key cancels
	if len(m.aiRows()) != 2 {
		t.Fatal("deleted without y")
	}
	m, _ = press(m, rn('d'), rn('y'))
	if len(m.aiRows()) != 1 || len(m.st.chat(first)) != 0 || m.current() != second {
		t.Fatalf("delete: rows=%v", m.aiRows())
	}
	reloaded := aiStoreAt(t, filepath.Dir(m.st.path))
	reloaded.openAI(testIdentity)
	if len(reloaded.AIConvs) != 1 || len(reloaded.chat(first)) != 0 {
		t.Fatal("the deletion was not saved")
	}
	m, _ = press(m, rn('d'), rn('y')) // the last one: an empty one replaces it
	if len(m.aiRows()) != 1 || m.current() == second {
		t.Fatalf("last delete: %v", m.aiRows())
	}
}

func TestAIAnswerGoesToTheConversationThatAsked(t *testing.T) {
	m := testTUI(t)
	m.ai.call = func([]chatTurn) (string, error) { return "late", nil }
	m, _ = press(m, rn('3'))
	asked := m.current()
	m = typeText(m, "q")
	m, cmd := press(m, kEnter)
	m, _ = press(m, kEsc, rn('n'))
	m = feed(m, cmd())
	if got := m.st.chat(asked); len(got) != 2 || got[1].Text != "late" || len(m.st.chat(m.current())) != 0 {
		t.Fatalf("answer landed elsewhere: %+v", got)
	}
}

func TestAITabFitsSmallTerminals(t *testing.T) {
	for _, sz := range [][2]int{{60, 16}, {80, 24}} {
		m := testTUI(t)
		m.w, m.h = sz[0], sz[1]
		m, _ = press(m, rn('3'))
		m.addAI(m.current(), "how do I add a contact with a very long question that overflows", true)
		m.addAI(m.current(), "Use Ctrl+N.", false)
		m, _ = press(m, kEsc, rn('n'))
		v := m.View()
		lines := strings.Split(v, "\n")
		if len(lines) != sz[1] {
			t.Fatalf("%dx%d: %d lines", sz[0], sz[1], len(lines))
		}
		for _, l := range lines {
			if lipgloss.Width(l) > sz[0] {
				t.Fatalf("%dx%d: line too wide (%d): %q", sz[0], sz[1], lipgloss.Width(l), ansi.Strip(l))
			}
		}
	}
}

func TestAIRenderSample(t *testing.T) {
	m := testTUI(t)
	m.w, m.h = 80, 24
	m, _ = press(m, rn('3'))
	m.addAI(m.current(), "how do I add a contact?", true)
	m.addAI(m.current(), "Press Ctrl+N, paste the public key or @username, name them.", false)
	m, _ = press(m, kEsc, rn('n'))
	m = typeText(m, "what is P2P?")
	t.Log("\n" + ansi.Strip(m.View()))
}
