package main

// Encryption at rest: client_private.key and viper_chats.json live on disk only as .enc files.
// Format: "VIPERENC1\n" | t u32 | m KiB u32 | p u8 | salt 16 | nonce 24 | XChaCha20-Poly1305 ciphertext.
// The key is argon2id(password, salt, t, m, p); the AD is every byte before the ciphertext, so the
// parameters cannot be changed without failing the tag. The KDF runs once per file per run; every save
// reuses the key with a fresh random nonce.

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/term"
)

const (
	encMagic  = "VIPERENC1\n"
	encExt    = ".enc"
	saltLen   = 16
	hdrLen    = len(encMagic) + 4 + 4 + 1 + saltLen + chacha20poly1305.NonceSizeX
	minPwLen  = 8
	maxKDFMem = 1 << 20 // KiB: refuse a header asking for more than 1 GiB
)

type kdfParams struct {
	t, m uint32
	p    uint8
}

// kdfDefault is what new files are written with; tests lower it.
var kdfDefault = kdfParams{3, 64 * 1024, 4}

var errWrongPassword = errors.New("wrong password")

// vlt is the unlocked vault of this run; nil = plaintext files (unit tests only, main always sets it).
var vlt *vault

type slot struct {
	kp   kdfParams
	salt []byte
	key  []byte
}

type vault struct {
	mu    sync.Mutex
	pw    []byte
	slots map[string]*slot // per path
}

func newVault(pw string) *vault { return &vault{pw: []byte(pw), slots: map[string]*slot{}} }

func (v *vault) derive(kp kdfParams, salt []byte) []byte {
	return argon2.IDKey(v.pw, salt, kp.t, kp.m, kp.p, chacha20poly1305.KeySize)
}

// seal encrypts plain for path with a fresh nonce; the slot (salt, key) of a path is made once.
func (v *vault) seal(path string, plain []byte) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	s := v.slots[path]
	if s == nil {
		s = &slot{kp: kdfDefault, salt: make([]byte, saltLen)}
		if _, err := rand.Read(s.salt); err != nil {
			return nil, err
		}
		s.key = v.derive(s.kp, s.salt)
		v.slots[path] = s
	}
	hdr := make([]byte, 0, hdrLen)
	hdr = append(hdr, encMagic...)
	hdr = binary.BigEndian.AppendUint32(hdr, s.kp.t)
	hdr = binary.BigEndian.AppendUint32(hdr, s.kp.m)
	hdr = append(hdr, s.kp.p)
	hdr = append(hdr, s.salt...)
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	hdr = append(hdr, nonce...)
	aead, err := chacha20poly1305.NewX(s.key)
	if err != nil {
		return nil, err
	}
	return append(hdr, aead.Seal(nil, nonce, plain, hdr)...), nil
}

// open decrypts blob for path and remembers its slot, so later saves skip the KDF.
func (v *vault) open(path string, blob []byte) ([]byte, error) {
	if len(blob) < hdrLen+chacha20poly1305.Overhead || string(blob[:len(encMagic)]) != encMagic {
		return nil, fmt.Errorf("%s is not a viper encrypted file", path)
	}
	o := len(encMagic)
	kp := kdfParams{binary.BigEndian.Uint32(blob[o:]), binary.BigEndian.Uint32(blob[o+4:]), blob[o+8]}
	if kp.t == 0 || kp.t > 100 || kp.m == 0 || kp.m > maxKDFMem || kp.p == 0 {
		return nil, fmt.Errorf("%s: unsupported key-derivation parameters", path)
	}
	salt := blob[o+9 : o+9+saltLen]
	nonce := blob[o+9+saltLen : hdrLen]
	v.mu.Lock()
	defer v.mu.Unlock()
	key := v.derive(kp, salt)
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nonce, blob[hdrLen:], blob[:hdrLen])
	if err != nil {
		return nil, errWrongPassword // wrong password and a damaged file look the same
	}
	v.slots[path] = &slot{kp, bytes.Clone(salt), key}
	return plain, nil
}

func (v *vault) readFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path + encExt)
	if err != nil {
		return nil, err
	}
	return v.open(path+encExt, b)
}

func (v *vault) writeFile(path string, plain []byte) error {
	b, err := v.seal(path+encExt, plain)
	if err != nil {
		return err
	}
	return writeAtomic(path+encExt, b)
}

// writeAtomic: temp file, owner-only, rename.
func writeAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0600); err != nil { // WriteFile keeps the mode of an existing file
		return err
	}
	return os.Rename(tmp, path)
}

// shredRemove overwrites with zeros, syncs and removes. Best effort only: on SSD wear levelling and on
// APFS copy-on-write the old blocks may survive, so this is not a guarantee.
func shredRemove(path string) error {
	if st, err := os.Stat(path); err == nil {
		if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
			f.Write(make([]byte, st.Size()))
			f.Sync()
			f.Close()
		}
	}
	return os.Remove(path)
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// ---- password input ----

type asker func(prompt string) (string, error)

// termAsker reads a hidden line from the terminal.
func termAsker(out io.Writer) asker {
	return func(prompt string) (string, error) {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return "", errors.New("no terminal to ask the password; use -password-file <path>")
		}
		fmt.Fprint(out, prompt)
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(out)
		return string(b), err
	}
}

// fileAsker gives the trimmed file content for every question. The file must not be readable by others.
func fileAsker(path string) (asker, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("-password-file %s is readable by group/others (mode %o); chmod 600 it", path, st.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pw := strings.TrimSpace(string(b))
	return func(string) (string, error) { return pw, nil }, nil
}

// askNew asks a new password twice (minimum length, must match).
func askNew(ask asker, label string) (string, error) {
	a, err := ask(label + " (min 8 characters): ")
	if err != nil {
		return "", err
	}
	if len(a) < minPwLen {
		return "", fmt.Errorf("password too short: at least %d characters", minPwLen)
	}
	b, err := ask("Repeat the password: ")
	if err != nil {
		return "", err
	}
	if a != b {
		return "", errors.New("the two passwords differ")
	}
	return a, nil
}

// ---- startup ----

// startVault unlocks, migrates or creates the encrypted identity and chats in the working directory and
// sets vlt. -temp never calls it: that mode reads and writes nothing. Plaintext is only removed after the .enc copy decrypts to the same bytes.
func startVault(ask asker, out io.Writer) error {
	files := []string{clientPrivKeyFile, chatsFile}
	var anyEnc, anyPlain bool
	for _, f := range files {
		e, p := exists(f+encExt), exists(f)
		if e && p {
			return fmt.Errorf("both %s and %s exist: not guessing which is current; move the one you do not want aside", f, f+encExt)
		}
		anyEnc, anyPlain = anyEnc || e, anyPlain || p
	}
	var v *vault
	if anyEnc {
		for try := 1; ; try++ {
			pw, err := ask("Password: ")
			if err != nil {
				return err
			}
			v = newVault(pw)
			err = nil
			for _, f := range files {
				if exists(f + encExt) {
					if _, err = v.readFile(f); err != nil {
						break
					}
				}
			}
			if err == nil {
				break
			}
			if !errors.Is(err, errWrongPassword) {
				return err
			}
			fmt.Fprintln(out, tag("warn")+" wrong password")
			if try == 3 {
				return errors.New("wrong password 3 times")
			}
		}
	} else {
		if anyPlain {
			fmt.Fprintln(out, tag("info")+" Your key and chats will be encrypted with a password. If you forget it, the account and its TON wallet are lost for good.")
		} else {
			fmt.Fprintln(out, tag("info")+" New identity: choose a password. If you forget it, the account and its TON wallet are lost for good.")
		}
		pw, err := askNew(ask, "New password")
		if err != nil {
			return err
		}
		v = newVault(pw)
	}
	var made []string
	fail := func(err error) error {
		for _, p := range made {
			os.Remove(p)
		}
		return fmt.Errorf("%w (plaintext files kept, nothing was removed)", err)
	}
	var migrated []string
	for _, f := range files {
		if !exists(f) {
			continue
		}
		plain, err := os.ReadFile(f)
		if err != nil {
			return fail(err)
		}
		made = append(made, f+encExt, f+encExt+".tmp")
		if err := v.writeFile(f, plain); err != nil {
			return fail(err)
		}
		back, err := v.readFile(f)
		if err != nil || !bytes.Equal(back, plain) {
			return fail(fmt.Errorf("verification of %s failed", f+encExt))
		}
		migrated = append(migrated, f)
	}
	for _, f := range migrated {
		if err := shredRemove(f); err != nil {
			return fmt.Errorf("%s is encrypted but the plaintext could not be removed: %w", f, err)
		}
		fmt.Fprintln(out, tag("ok")+" "+f+" encrypted to "+f+encExt)
	}
	vlt = v
	if !exists(clientPrivKeyFile + encExt) { // new identity, or the one given to -import
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		if importedKey != nil {
			pub, priv = importedKey.Public().(ed25519.PublicKey), importedKey
		}
		if err := saveClientKeys(pub, priv); err != nil {
			return err
		}
	}
	return nil
}

// ---- password change ----

// changePassword re-encrypts both files under newPw after checking oldPw; both new files are written to
// temp names first, then renamed, so a failure leaves the old pair intact.
func changePassword(oldPw, newPw string) error {
	v := vlt
	if v == nil {
		return errors.New("no encrypted identity in this mode")
	}
	if subtle.ConstantTimeCompare([]byte(oldPw), v.pw) != 1 {
		return errWrongPassword
	}
	if len(newPw) < minPwLen {
		return fmt.Errorf("password too short: at least %d characters", minPwLen)
	}
	nv := newVault(newPw)
	var tmps, finals []string
	cleanup := func() {
		for _, t := range tmps {
			os.Remove(t)
		}
	}
	for _, f := range []string{clientPrivKeyFile, chatsFile} {
		if !exists(f + encExt) {
			continue
		}
		plain, err := v.readFile(f)
		if err != nil {
			cleanup()
			return err
		}
		b, err := nv.seal(f+encExt, plain)
		if err != nil {
			cleanup()
			return err
		}
		t := f + encExt + ".new"
		tmps = append(tmps, t)
		if err := os.WriteFile(t, b, 0600); err != nil {
			cleanup()
			return err
		}
		finals = append(finals, f+encExt)
	}
	for i, t := range tmps {
		if err := os.Rename(t, finals[i]); err != nil {
			cleanup()
			return err
		}
	}
	v.mu.Lock()
	v.pw, v.slots = nv.pw, nv.slots
	v.mu.Unlock()
	return nil
}

// askChangePassword is the interactive /password.
func askChangePassword(ask asker) error {
	old, err := ask("Current password: ")
	if err != nil {
		return err
	}
	pw, err := askNew(ask, "New password")
	if err != nil {
		return err
	}
	return changePassword(old, pw)
}
