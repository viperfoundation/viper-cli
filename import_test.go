package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"io"
	"strings"
	"testing"

	"github.com/xssnick/tonutils-go/ton/wallet"
)

// The phrase gives the key the iOS app derives (the same tonutils call); hex seed and full key give it too.
func TestImportPhraseOrKey(t *testing.T) {
	words := wallet.NewSeed()
	want, err := wallet.SeedToPrivateKeyWithOptions(words)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{
		strings.Join(words, " "),
		"  " + strings.ToUpper(strings.Join(words, "\n  ")) + " ",
		hex.EncodeToString(want.Seed()),
		hex.EncodeToString(want),
	} {
		if k, err := parseImport(in); err != nil || !k.Equal(want) {
			t.Fatalf("%.20q: %v", in, err)
		}
	}
	bad := append([]byte{}, want...)
	bad[40] ^= 1
	wrong := append(append([]string{}, words[:23]...), "abandon")
	for _, in := range []string{"", "hello", hex.EncodeToString(bad), hex.EncodeToString(want[:31]), strings.Join(wrong, " ")} {
		if _, err := parseImport(in); err == nil {
			t.Fatalf("%.20q must be refused", in)
		}
	}
}

// -import saves the given key as the new identity, and never touches a folder that already has one.
func TestImportBecomesTheIdentityNeverReplacesOne(t *testing.T) {
	vaultDir(t)
	t.Cleanup(func() { importedKey = nil })
	_, want, _ := ed25519.GenerateKey(nil)
	if err := askImport(answers(hex.EncodeToString(want.Seed()))); err != nil {
		t.Fatal(err)
	}
	if err := startVault(answers("password1", "password1"), io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, k, err := loadOrGenerateClientKeys(false); err != nil || !k.Equal(want) {
		t.Fatalf("identity is not the imported key: %v", err)
	}
	importedKey = nil
	if err := askImport(answers(hex.EncodeToString(want.Seed()))); err == nil || !strings.Contains(err.Error(), "already has an identity") {
		t.Fatalf("must refuse: %v", err)
	}
}
