package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// vaultDir: temp working dir, cheap argon2, and the global vault reset afterwards.
func vaultDir(t *testing.T) string {
	t.Helper()
	old := kdfDefault
	kdfDefault = kdfParams{1, 8, 1}
	dir := t.TempDir()
	t.Chdir(dir)
	vlt = nil
	t.Cleanup(func() { kdfDefault = old; vlt = nil })
	return dir
}

// answers: an asker that returns the given lines in order.
func answers(a ...string) asker {
	return func(string) (string, error) {
		if len(a) == 0 {
			return "", io.EOF
		}
		s := a[0]
		a = a[1:]
		return s, nil
	}
}

func TestVaultRoundtripAndTamper(t *testing.T) {
	vaultDir(t)
	v := newVault("correct horse")
	blob, err := v.seal("f", []byte("secret text"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, []byte("secret")) {
		t.Fatal("plaintext in blob")
	}
	got, err := newVault("correct horse").open("f", blob)
	if err != nil || string(got) != "secret text" {
		t.Fatal(got, err)
	}
	if _, err := newVault("wrong password").open("f", blob); err != errWrongPassword {
		t.Fatalf("wrong password: %v", err)
	}
	for _, i := range []int{3, len(encMagic) + 1, hdrLen - 1, hdrLen + 2, len(blob) - 1} { // magic, params, nonce, body, tag
		bad := bytes.Clone(blob)
		bad[i] ^= 1
		if _, err := newVault("correct horse").open("f", bad); err == nil {
			t.Fatalf("tampered byte %d accepted", i)
		}
	}
	b2, _ := v.seal("f", []byte("secret text"))
	if bytes.Equal(blob, b2) {
		t.Fatal("nonce reused")
	}
}

func TestStartVaultNewIdentityWritesOnlyEnc(t *testing.T) {
	dir := vaultDir(t)
	if err := startVault(answers("password1", "password1"), io.Discard); err != nil {
		t.Fatal(err)
	}
	if !exists(clientPrivKeyFile+encExt) || exists(clientPrivKeyFile) || exists(chatsFile) {
		t.Fatal("files:", dirNames(dir))
	}
	if _, _, err := loadOrGenerateClientKeys(false); err != nil {
		t.Fatal(err)
	}
	st, _ := loadStore(chatsFile)
	st.addContact(strings.Repeat("a", 64), "x")
	if err := st.save(); err != nil || !exists(chatsFile+encExt) || exists(chatsFile) {
		t.Fatal(err, dirNames(dir))
	}
}

func TestStartVaultRejectsShortAndMismatch(t *testing.T) {
	vaultDir(t)
	if startVault(answers("short", "short"), io.Discard) == nil || startVault(answers("password1", "password2"), io.Discard) == nil {
		t.Fatal("accepted")
	}
	if exists(clientPrivKeyFile+encExt) || vlt != nil {
		t.Fatal("wrote something")
	}
}

func plainSetup(t *testing.T) (key, chats []byte) {
	key = []byte(strings.Repeat("ab", 64))
	chats = []byte(`{"contacts":[],"messages":[{"id":"1","text":"hi"}]}`)
	if err := os.WriteFile(clientPrivKeyFile, key, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chatsFile, chats, 0600); err != nil {
		t.Fatal(err)
	}
	return
}

func TestMigrationEncryptsVerifiesAndRemovesPlaintext(t *testing.T) {
	vaultDir(t)
	key, chats := plainSetup(t)
	if err := startVault(answers("password1", "password1"), io.Discard); err != nil {
		t.Fatal(err)
	}
	if exists(clientPrivKeyFile) || exists(chatsFile) {
		t.Fatal("plaintext left")
	}
	v := newVault("password1")
	if b, err := v.readFile(clientPrivKeyFile); err != nil || !bytes.Equal(b, key) {
		t.Fatal("key", err)
	}
	if b, err := v.readFile(chatsFile); err != nil || !bytes.Equal(b, chats) {
		t.Fatal("chats", err)
	}
	// next start: unlock with the password, wrong one first
	vlt = nil
	if err := startVault(answers("nope-nope", "password1"), io.Discard); err != nil || vlt == nil {
		t.Fatal(err)
	}
}

func TestMigrationFailureKeepsPlaintext(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a read-only directory")
	}
	dir := vaultDir(t)
	key, _ := plainSetup(t)
	os.Chmod(dir, 0o500)
	defer os.Chmod(dir, 0o700)
	err := startVault(answers("password1", "password1"), io.Discard)
	os.Chmod(dir, 0o700)
	if err == nil {
		t.Fatal("expected failure")
	}
	if b, _ := os.ReadFile(clientPrivKeyFile); !bytes.Equal(b, key) || !exists(chatsFile) {
		t.Fatal("plaintext lost")
	}
	if exists(clientPrivKeyFile+encExt) || exists(chatsFile+encExt) || vlt != nil {
		t.Fatal("partial enc left", dirNames(dir))
	}
}

func TestWrongPasswordThreeTimesChangesNothing(t *testing.T) {
	dir := vaultDir(t)
	if err := startVault(answers("password1", "password1"), io.Discard); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, dir)
	vlt = nil
	var out bytes.Buffer
	if err := startVault(answers("bad-one-1", "bad-one-2", "bad-one-3", "password1"), &out); err == nil || vlt != nil {
		t.Fatal("opened")
	}
	if strings.Count(out.String(), "wrong password") != 3 {
		t.Fatal(out.String())
	}
	if after := snapshot(t, dir); after != before {
		t.Fatal("disk changed")
	}
}

func TestBothPlainAndEncExits(t *testing.T) {
	dir := vaultDir(t)
	plainSetup(t)
	os.WriteFile(clientPrivKeyFile+encExt, []byte("x"), 0600)
	err := startVault(answers("password1", "password1"), io.Discard)
	if err == nil || !strings.Contains(err.Error(), clientPrivKeyFile) || !strings.Contains(err.Error(), clientPrivKeyFile+encExt) {
		t.Fatal(err)
	}
	if !exists(clientPrivKeyFile) || exists(chatsFile+encExt) {
		t.Fatal("touched", dirNames(dir))
	}
}

func TestChangePassword(t *testing.T) {
	vaultDir(t)
	if err := startVault(answers("password1", "password1"), io.Discard); err != nil {
		t.Fatal(err)
	}
	st, _ := loadStore(chatsFile)
	st.addContact(strings.Repeat("b", 64), "bob")
	st.save()
	if err := changePassword("wrong-old", "password2"); err != errWrongPassword {
		t.Fatal(err)
	}
	if err := askChangePassword(answers("password1", "password2", "password2")); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{clientPrivKeyFile, chatsFile} {
		if _, err := newVault("password1").readFile(f); err == nil {
			t.Fatal("old password still opens", f)
		}
		if _, err := newVault("password2").readFile(f); err != nil {
			t.Fatal(err)
		}
	}
	st.save() // the live vault now writes under the new password
	if _, err := newVault("password2").readFile(chatsFile); err != nil {
		t.Fatal(err)
	}
	if exists(clientPrivKeyFile+encExt+".new") || exists(chatsFile+encExt+".new") {
		t.Fatal("temp left")
	}
}

func TestPasswordFileModeCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unix modes")
	}
	p := filepath.Join(t.TempDir(), "pw")
	os.WriteFile(p, []byte("  password1\n"), 0600)
	a, err := fileAsker(p)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := a("x"); s != "password1" {
		t.Fatalf("%q", s)
	}
	os.Chmod(p, 0640)
	if _, err := fileAsker(p); err == nil {
		t.Fatal("group-readable accepted")
	}
}

func dirNames(dir string) []string {
	var n []string
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		n = append(n, e.Name())
	}
	return n
}

func snapshot(t *testing.T, dir string) string {
	var sb strings.Builder
	for _, n := range dirNames(dir) {
		b, _ := os.ReadFile(filepath.Join(dir, n))
		sb.WriteString(n + ":" + string(b) + "\n")
	}
	return sb.String()
}
