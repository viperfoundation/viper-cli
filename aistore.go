package main

// AI conversations on disk: ai_chats.enc next to the chats file.
//
//	"VIPERAI1\n" | version (1 byte) | salt (32) | nonce (24) | XChaCha20-Poly1305(JSON)
//
// key = HKDF-SHA256(ikm = the identity Ed25519 seed, salt = the header salt, info = "viper-cli ai-chats v1"); the
// header (magic, version, salt) is the AAD. Salt and nonce are fresh on every write. The identity key itself sits
// in the password vault, so reading AI chats needs both. -temp has no path: nothing is written.

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

const (
	aiFileName = "ai_chats.enc"
	aiMagic    = "VIPERAI1\n"
	aiVersion  = 1
	aiSaltLen  = 32
	aiInfo     = "viper-cli ai-chats v1"
	aiHdrLen   = len(aiMagic) + 1 + aiSaltLen
)

// aiFile is the store's link to the file; zero = no file (-temp, or no identity given).
type aiFile struct {
	path string
	seed []byte
	sum  [32]byte // of the plaintext last written or read: an unchanged state is not rewritten
}

type aiPayload struct {
	Convs    []aiConv    `json:"convs"`
	Messages []storedMsg `json:"messages"`
}

func aiSeal(seed, plain []byte) ([]byte, error) { return sealFile(aiMagic, aiInfo, seed, plain) }

func aiOpen(seed, file []byte) ([]byte, error) { return openFile(aiMagic, aiInfo, seed, file) }

// sealFile / openFile: the layout above for any file with a 9-byte magic (knowledge.enc shares it, knowledge.go).
func sealFile(magic, info string, seed, plain []byte) ([]byte, error) {
	hdr := make([]byte, aiHdrLen)
	copy(hdr, magic)
	hdr[len(magic)] = aiVersion
	if _, err := rand.Read(hdr[len(magic)+1:]); err != nil {
		return nil, err
	}
	a, err := aiAEAD(info, seed, hdr[len(magic)+1:])
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return a.Seal(append(hdr, nonce...), nonce, plain, hdr), nil
}

func openFile(magic, info string, seed, file []byte) ([]byte, error) {
	if len(file) < aiHdrLen+chacha20poly1305.NonceSizeX+chacha20poly1305.Overhead || !bytes.HasPrefix(file, []byte(magic)) || file[len(magic)] != aiVersion {
		return nil, errors.New("not a " + strings.TrimSpace(magic) + " file")
	}
	hdr := file[:aiHdrLen]
	a, err := aiAEAD(info, seed, hdr[len(magic)+1:])
	if err != nil {
		return nil, err
	}
	rest := file[aiHdrLen:]
	return a.Open(nil, rest[:a.NonceSize()], rest[a.NonceSize():], hdr)
}

func aiAEAD(info string, seed, salt []byte) (cipherAEAD, error) {
	key := make([]byte, chacha20poly1305.KeySize)
	if _, err := io.ReadFull(hkdf.New(sha256.New, seed, salt, []byte(info)), key); err != nil {
		return nil, err
	}
	return chacha20poly1305.NewX(key)
}

type cipherAEAD interface {
	NonceSize() int
	Seal(dst, nonce, plaintext, additionalData []byte) []byte
	Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error)
}

// payload is the AI part of the store as JSON.
func (s *chatStore) aiPayload() []byte {
	p := aiPayload{Convs: s.AIConvs, Messages: []storedMsg{}}
	if p.Convs == nil {
		p.Convs = []aiConv{}
	}
	for _, x := range s.Messages {
		if strings.HasPrefix(x.Peer, aiPrefix) {
			p.Messages = append(p.Messages, x)
		}
	}
	b, _ := json.Marshal(p)
	return b
}

// openAI loads ai_chats.enc (next to the chats file) with the identity key and migrates the old single AI chat.
// An unreadable file (changed, or written by another identity) is renamed .bad-<time>, never deleted or overwritten;
// the error says so and the store starts with no conversations.
func (s *chatStore) openAI(priv ed25519.PrivateKey) error {
	if s.path == "" || len(priv) != ed25519.PrivateKeySize {
		return nil // -temp: memory only
	}
	s.ai = aiFile{path: filepath.Join(filepath.Dir(s.path), aiFileName), seed: priv.Seed()}
	var loadErr error
	if b, err := os.ReadFile(s.ai.path); err == nil {
		var p aiPayload
		plain, err := aiOpen(s.ai.seed, b)
		if err == nil {
			err = json.Unmarshal(plain, &p)
		}
		if err != nil {
			bad := fmt.Sprintf("%s.bad-%d", s.ai.path, time.Now().Unix())
			os.Rename(s.ai.path, bad)
			loadErr = fmt.Errorf("AI chats could not be opened with this identity or the file was changed; kept as %s", filepath.Base(bad))
		} else {
			s.AIConvs = p.Convs
			s.Messages = append(s.Messages, p.Messages...)
		}
	}
	s.ai.sum = sha256.Sum256(s.aiPayload())
	if err := s.migrateLegacyAI(); err != nil && loadErr == nil {
		loadErr = err
	}
	if err := s.openKnow(); err != nil && loadErr == nil { // knowledge.go
		loadErr = err
	}
	return loadErr
}

// saveAI writes the conversations when they changed: temp file + rename, 0600.
func (s *chatStore) saveAI() error {
	if s.ai.path == "" {
		return nil
	}
	plain := s.aiPayload()
	if sum := sha256.Sum256(plain); sum != s.ai.sum {
		if err := s.writeAI(plain); err != nil {
			return err
		}
	}
	return s.saveKnow()
}

func (s *chatStore) writeAI(plain []byte) error {
	b, err := aiSeal(s.ai.seed, plain)
	if err != nil {
		return err
	}
	if err := writeAtomic(s.ai.path, b); err != nil {
		return err
	}
	s.ai.sum = sha256.Sum256(plain)
	return nil
}

// migrateLegacyAI moves the old single AI chat (Peer "ai") into conversation "legacy", reads the file back, and only
// then drops the old messages from the chats file. Safe to run again: it never adds a second copy.
func (s *chatStore) migrateLegacyAI() error {
	old := s.chat(aiPeer)
	if len(old) == 0 || s.ai.path == "" {
		return nil
	}
	peer := aiPrefix + "legacy"
	if s.aiConv(peer) == nil {
		s.AIConvs = append(s.AIConvs, aiConv{ID: "legacy", Created: old[0].At})
		for _, x := range old {
			x.Peer = peer
			s.Messages = append(s.Messages, x)
		}
	}
	if err := s.writeAI(s.aiPayload()); err != nil {
		return err
	}
	b, err := os.ReadFile(s.ai.path)
	if err != nil {
		return err
	}
	plain, err := aiOpen(s.ai.seed, b)
	var p aiPayload
	if err == nil {
		err = json.Unmarshal(plain, &p)
	}
	if err != nil {
		return fmt.Errorf("AI chats migration not verified (%v); old chat kept", err)
	}
	have := map[string]string{}
	for _, x := range p.Messages {
		if x.Peer == peer {
			have[x.ID] = x.Text
		}
	}
	for _, x := range old {
		if t, ok := have[x.ID]; !ok || t != x.Text {
			return errors.New("AI chats migration not verified; old chat kept")
		}
	}
	kept := s.Messages[:0]
	for _, x := range s.Messages {
		if x.Peer != aiPeer {
			kept = append(kept, x)
		}
	}
	s.Messages = kept
	return s.save()
}
