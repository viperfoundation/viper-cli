package main

// -import: sign in with an existing Viper account in a new folder, by its recovery phrase (as the iOS app:
// mobile GenerateAccountFromMnemonic = tonutils SeedToPrivateKeyWithOptions, the standard TON derivation) or by
// its private key in hex (the 32-byte seed the app shows, or the 64-byte key this client stores). It never
// replaces an identity: startVault only uses it where a new one would be made.

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/xssnick/tonutils-go/ton/wallet"
)

var importedKey ed25519.PrivateKey // set by -import; startVault saves it instead of a fresh key

func parseImport(s string) (ed25519.PrivateKey, error) {
	words := strings.Fields(strings.ToLower(s))
	switch {
	case len(words) >= 12:
		k, err := wallet.SeedToPrivateKeyWithOptions(words)
		if err != nil {
			return nil, errors.New("not a valid TON recovery phrase: " + err.Error())
		}
		return k, nil
	case len(words) == 1:
		b, err := hex.DecodeString(strings.TrimPrefix(words[0], "0x"))
		switch {
		case err == nil && len(b) == ed25519.SeedSize:
			return ed25519.NewKeyFromSeed(b), nil
		case err == nil && len(b) == ed25519.PrivateKeySize:
			k := ed25519.NewKeyFromSeed(b[:ed25519.SeedSize])
			if !k.Public().(ed25519.PublicKey).Equal(ed25519.PublicKey(b[ed25519.SeedSize:])) {
				return nil, errors.New("the private key's second half is not its public key")
			}
			return k, nil
		}
	}
	return nil, errors.New("give the recovery phrase (24 words) or the private key (64 or 128 hex characters)")
}

// askImport reads the phrase or key hidden, after checking this folder has no identity yet.
func askImport(ask asker) error {
	if err := noIdentity("-import"); err != nil {
		return err
	}
	s, err := ask("Recovery phrase or private key (hidden): ")
	if err != nil {
		return err
	}
	importedKey, err = parseImport(s)
	return err
}

func noIdentity(flag string) error {
	if exists(clientPrivKeyFile) || exists(clientPrivKeyFile+encExt) {
		return errors.New("this folder already has an identity: " + flag + " only signs in where there is none (run it in an empty folder); nothing was changed")
	}
	return nil
}
