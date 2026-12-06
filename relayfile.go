package main

// Relay file channel, the client side of viper-private/macos/mobile/relayfile.go (the app's), for voice messages, video
// circles and files. A file is cut into 256 KiB chunks, each sealed for the recipient with the message scheme
// (X25519 ECDH, SHA-256 key, AES-GCM, fresh nonce, sent as nonce||ciphertext) and stored on the relay, which sees no
// content or name. The sender then sends ONE ordinary encrypted chat message, the offer:
//
//	RELAY_FILE:<64 hex transfer id>:<size>:<kind>:<durationMs>:<base64 file name>
//
// kind is the app's MediaKind raw value: voice, videoNote or none (a plain file). The recipient pulls the chunks,
// opens them, confirms with file_done and the relay deletes the blob. Upload here is the app's sequential path
// (file_upload_init, file_chunk, file_complete); the app's parallel init2 is an optimisation, not a requirement.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/xssnick/tonutils-go/tl"
)

const (
	relayFileRawChunk = 256 * 1024 // plaintext bytes per chunk
	relayFileEncOver  = 12 + 16    // AES-GCM nonce + tag added per chunk
	relayFileAttempts = 4          // transport tries per query
	relayOfferPrefix  = "RELAY_FILE:"
	// maxMediaBytes: what the CLI downloads; a file is sealed in memory before it is stored (vault.go).
	maxMediaBytes = 256 << 20
)

// The kinds the app knows (Viper/ContentView.swift MediaKind).
const (
	kindVoice     = "voice"
	kindVideoNote = "videoNote"
	kindFile      = "none"
)

// ---- TL types (the scheme strings must equal the relay's: a type id is the hash of its scheme) ----

type FileUploadInitRequest struct {
	From       string `tl:"string"`
	To         string `tl:"string"`
	TransferID []byte `tl:"int256"`
	FileSize   int64  `tl:"long"`
	ChunkCount int32  `tl:"int"`
	JWS        string `tl:"string"`
	MessageID  []byte `tl:"int256"`
}
type FileUploadInitResponse struct {
	Success   bool   `tl:"bool"`
	Message   string `tl:"string"`
	MessageID []byte `tl:"int256"`
}
type FileChunkRequest struct {
	From       string `tl:"string"`
	TransferID []byte `tl:"int256"`
	Index      int32  `tl:"int"`
	Data       []byte `tl:"bytes"`
	MessageID  []byte `tl:"int256"`
}
type FileChunkResponse struct {
	Success   bool   `tl:"bool"`
	Message   string `tl:"string"`
	Index     int32  `tl:"int"`
	MessageID []byte `tl:"int256"`
}
type FileCompleteRequest struct {
	From       string `tl:"string"`
	TransferID []byte `tl:"int256"`
	MessageID  []byte `tl:"int256"`
}
type FileCompleteResponse struct {
	Success   bool   `tl:"bool"`
	Message   string `tl:"string"`
	MessageID []byte `tl:"int256"`
}
type FileDownloadInitRequest struct {
	From       string `tl:"string"`
	TransferID []byte `tl:"int256"`
	MessageID  []byte `tl:"int256"`
}
type FileDownloadInitResponse struct {
	Success    bool   `tl:"bool"`
	Message    string `tl:"string"`
	Sender     string `tl:"string"`
	FileSize   int64  `tl:"long"`
	ChunkCount int32  `tl:"int"`
	MessageID  []byte `tl:"int256"`
}
type FileGetChunkRequest struct {
	From       string `tl:"string"`
	TransferID []byte `tl:"int256"`
	Index      int32  `tl:"int"`
	MessageID  []byte `tl:"int256"`
}
type FileGetChunkResponse struct {
	Success   bool   `tl:"bool"`
	Message   string `tl:"string"`
	Index     int32  `tl:"int"`
	Data      []byte `tl:"bytes"`
	MessageID []byte `tl:"int256"`
}
type FileDoneRequest struct {
	From       string `tl:"string"`
	TransferID []byte `tl:"int256"`
	MessageID  []byte `tl:"int256"`
}
type FileDoneResponse struct {
	Success   bool   `tl:"bool"`
	Message   string `tl:"string"`
	MessageID []byte `tl:"int256"`
}

func registerFileTL() {
	tl.Register(FileUploadInitRequest{}, "chat.file_upload_init from:string to:string transfer_id:int256 file_size:long chunk_count:int jws:string message_id:int256 = chat.FileUploadInitRequest")
	tl.Register(FileUploadInitResponse{}, "chat.file_upload_init_response success:bool message:string message_id:int256 = chat.FileUploadInitResponse")
	tl.Register(FileChunkRequest{}, "chat.file_chunk from:string transfer_id:int256 index:int data:bytes message_id:int256 = chat.FileChunkRequest")
	tl.Register(FileChunkResponse{}, "chat.file_chunk_response success:bool message:string index:int message_id:int256 = chat.FileChunkResponse")
	tl.Register(FileCompleteRequest{}, "chat.file_complete from:string transfer_id:int256 message_id:int256 = chat.FileCompleteRequest")
	tl.Register(FileCompleteResponse{}, "chat.file_complete_response success:bool message:string message_id:int256 = chat.FileCompleteResponse")
	tl.Register(FileDownloadInitRequest{}, "chat.file_download_init from:string transfer_id:int256 message_id:int256 = chat.FileDownloadInitRequest")
	tl.Register(FileDownloadInitResponse{}, "chat.file_download_init_response success:bool message:string sender:string file_size:long chunk_count:int message_id:int256 = chat.FileDownloadInitResponse")
	tl.Register(FileGetChunkRequest{}, "chat.file_get_chunk from:string transfer_id:int256 index:int message_id:int256 = chat.FileGetChunkRequest")
	tl.Register(FileGetChunkResponse{}, "chat.file_get_chunk_response success:bool message:string index:int data:bytes message_id:int256 = chat.FileGetChunkResponse")
	tl.Register(FileDoneRequest{}, "chat.file_done from:string transfer_id:int256 message_id:int256 = chat.FileDoneRequest")
	tl.Register(FileDoneResponse{}, "chat.file_done_response success:bool message:string message_id:int256 = chat.FileDoneResponse")
}

// ---- the offer ----

// relayOffer is one RELAY_FILE chat message.
type relayOffer struct {
	ID    string // transfer id, 64 lowercase hex
	Size  int64
	Kind  string // kindVoice, kindVideoNote or kindFile
	DurMs int
	Name  string // as the sender named it; display only, never a path
}

// parseRelayOffer reads the app's offer (ContentView.handleIncomingRelayFileOffer): five fields split on the first four
// colons, a 64-char id, an unknown kind meaning a plain file, an unreadable name meaning "file".
func parseRelayOffer(s string) (relayOffer, bool) {
	rest, ok := strings.CutPrefix(s, relayOfferPrefix)
	if !ok {
		return relayOffer{}, false
	}
	p := strings.SplitN(rest, ":", 5)
	if len(p) != 5 || len(p[0]) != 64 {
		return relayOffer{}, false
	}
	if b, err := hex.DecodeString(p[0]); err != nil || len(b) != 32 {
		return relayOffer{}, false
	}
	o := relayOffer{ID: strings.ToLower(p[0]), Kind: kindFile, Name: "file"}
	o.Size, _ = strconv.ParseInt(p[1], 10, 64)
	if p[2] == kindVoice || p[2] == kindVideoNote {
		o.Kind = p[2]
	}
	o.DurMs, _ = strconv.Atoi(p[3])
	if b, err := base64.StdEncoding.DecodeString(p[4]); err == nil && len(b) > 0 {
		if n := cleanName(string(b)); n != "" {
			o.Name = n
		}
	}
	return o, true
}

// wire is the offer text, as the app's sendMediaRelay builds it.
func (o relayOffer) wire() string {
	return fmt.Sprintf("%s%s:%d:%s:%d:%s", relayOfferPrefix, o.ID, o.Size, o.Kind, o.DurMs, base64.StdEncoding.EncodeToString([]byte(o.Name)))
}

// cleanName makes a peer-given file name safe to show: no path, no control characters, at most 80 runes.
func cleanName(s string) string {
	s = strings.ReplaceAll(s, "\\", "/")
	s = s[strings.LastIndex(s, "/")+1:]
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '‮' || r == '‭' { // controls and bidi overrides
			return -1
		}
		return r
	}, s)
	if r := []rune(strings.TrimSpace(s)); len(r) > 80 {
		return string(r[:80])
	}
	return strings.TrimSpace(s)
}

// mediaFileName is the app's naming of its own notes: vm_<ms>_<id>.m4a for voice, vn_<ms>_<id>.mp4 for a circle.
func mediaFileName(kind string, durMs int, id string) string {
	switch kind {
	case kindVoice:
		return fmt.Sprintf("vm_%d_%s.m4a", durMs, id)
	case kindVideoNote:
		return fmt.Sprintf("vn_%d_%s.mp4", durMs, id)
	}
	return "file_" + id
}

// ---- transfer ----

var errTransferGone = errors.New("the relay no longer has this file")

// fileQuery is one file-channel query with retries: transport errors back off and retry, a Success=false answer is
// final (the caller reads it from resp).
func (c *ClientRelay) fileQuery(max uint64, timeout time.Duration, req, resp tl.Serializable) error {
	var last error
	for i := 0; i < relayFileAttempts; i++ {
		if i > 0 {
			time.Sleep(time.Duration(i) * 400 * time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		last = c.query(ctx, max, req, resp)
		cancel()
		if last == nil {
			return nil
		}
	}
	return last
}

func newID32() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b
}

func (c *ClientRelay) peerX25519(peer string) ([32]byte, error) {
	var zero [32]byte
	if strings.EqualFold(peer, publicKeyToHex(c.publicKey)) {
		return c.x25519PublicKey, nil
	}
	ed, err := hexToPublicKey(peer)
	if err != nil {
		return zero, fmt.Errorf("bad peer key: %v", err)
	}
	return ed25519PublicKeyToX25519(ed)
}

// downloadRelayFile pulls transfer idHex addressed to us, opens every chunk and hands the whole file to store; only when
// store succeeds does it confirm with file_done (the relay then deletes the blob). allow decides on the relay-reported
// sender before one byte is fetched: files come only from contacts, as in the app. Returns that sender.
func (c *ClientRelay) downloadRelayFile(idHex string, allow func(sender string) bool, store func(plain []byte) error, progress func(done, total int)) (string, error) {
	id, err := hex.DecodeString(idHex)
	if err != nil || len(id) != 32 {
		return "", errors.New("bad transfer id")
	}
	self := publicKeyToHex(c.publicKey)
	var init FileDownloadInitResponse
	if err := c.fileQuery(8192, 15*time.Second, FileDownloadInitRequest{From: self, TransferID: id, MessageID: newID32()}, &init); err != nil {
		return "", fmt.Errorf("download init: %w", err)
	}
	if !init.Success {
		return "", fmt.Errorf("%w: %s", errTransferGone, init.Message)
	}
	if allow != nil && !allow(init.Sender) {
		return init.Sender, errors.New("refused: the sender is not this chat's contact (files come only from contacts you added); add them, then open it again")
	}
	if init.FileSize > maxMediaBytes+int64(init.ChunkCount)*relayFileEncOver+relayFileEncOver || init.ChunkCount <= 0 || init.ChunkCount > maxMediaBytes/relayFileRawChunk+2 {
		return init.Sender, fmt.Errorf("too large for the CLI (%d MB, limit %d MB)", init.FileSize>>20, maxMediaBytes>>20)
	}
	senderX, err := c.peerX25519(init.Sender)
	if err != nil {
		return init.Sender, err
	}
	plain := make([]byte, 0, max(0, int(init.FileSize)-int(init.ChunkCount)*relayFileEncOver))
	for i := int32(0); i < init.ChunkCount; i++ {
		var cr FileGetChunkResponse
		if err := c.fileQuery(400*1024, 60*time.Second, FileGetChunkRequest{From: self, TransferID: id, Index: i, MessageID: newID32()}, &cr); err != nil {
			return init.Sender, fmt.Errorf("chunk %d: %w", i, err)
		}
		if !cr.Success {
			return init.Sender, fmt.Errorf("chunk %d rejected: %s", i, cr.Message)
		}
		if len(cr.Data) <= relayFileEncOver {
			return init.Sender, fmt.Errorf("chunk %d truncated", i)
		}
		p, err := decryptMessage(c.x25519PrivateKey, senderX, cr.Data[:12], cr.Data[12:])
		if err != nil {
			return init.Sender, fmt.Errorf("chunk %d does not open: %v", i, err)
		}
		if int64(len(plain)+len(p)) > maxMediaBytes {
			return init.Sender, errors.New("too large for the CLI")
		}
		plain = append(plain, p...)
		if progress != nil {
			progress(int(i)+1, int(init.ChunkCount))
		}
	}
	if err := store(plain); err != nil {
		return init.Sender, err
	}
	var done FileDoneResponse
	_ = c.fileQuery(4096, 10*time.Second, FileDoneRequest{From: self, TransferID: id, MessageID: newID32()}, &done) // best effort; the relay's TTL cleans up
	return init.Sender, nil
}
