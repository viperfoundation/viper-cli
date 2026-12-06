package main

// Sending a file over the relay file channel (the upload half of relayfile.go).

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// uploadRelayFile stores the file at path for peer and returns its transfer id. progress (may be nil) gets chunks done and total.
func (c *ClientRelay) uploadRelayFile(peer, path string, progress func(done, total int)) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= 0 {
		return "", errors.New("the file is empty or unreadable")
	}
	peerX, err := c.peerX25519(peer)
	if err != nil {
		return "", err
	}
	self := publicKeyToHex(c.publicKey)
	id := newID32()
	chunks := int32((st.Size() + relayFileRawChunk - 1) / relayFileRawChunk)
	var init FileUploadInitResponse
	if err := c.fileQuery(4096, 15*time.Second, FileUploadInitRequest{From: self, To: peer, TransferID: id,
		FileSize: st.Size() + int64(chunks)*relayFileEncOver, ChunkCount: chunks, MessageID: newID32()}, &init); err != nil {
		return "", fmt.Errorf("upload init: %w", err)
	}
	if !init.Success {
		return "", errors.New(init.Message)
	}
	release := func() { // file_done from the sender frees a half-finished upload (idempotent)
		var r FileDoneResponse
		_ = c.fileQuery(4096, 10*time.Second, FileDoneRequest{From: self, TransferID: id, MessageID: newID32()}, &r)
	}
	buf := make([]byte, relayFileRawChunk)
	for i := int32(0); i < chunks; i++ {
		n, err := io.ReadFull(f, buf)
		if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
			release()
			return "", err
		}
		nonce, ct, err := encryptMessageV1(c.x25519PrivateKey, peerX, buf[:n]) // v1: exactly 28 bytes of overhead, as the declared size says
		if err != nil {
			release()
			return "", err
		}
		var cr FileChunkResponse
		if err := c.fileQuery(4096, 30*time.Second, FileChunkRequest{From: self, TransferID: id, Index: i, Data: append(nonce, ct...), MessageID: newID32()}, &cr); err != nil {
			release()
			return "", fmt.Errorf("chunk %d: %w", i, err)
		}
		if !cr.Success {
			release()
			return "", fmt.Errorf("chunk %d rejected: %s", i, cr.Message)
		}
		if progress != nil {
			progress(int(i)+1, int(chunks))
		}
	}
	var done FileCompleteResponse
	if err := c.fileQuery(4096, 15*time.Second, FileCompleteRequest{From: self, TransferID: id, MessageID: newID32()}, &done); err != nil {
		release()
		return "", fmt.Errorf("complete: %w", err)
	}
	if !done.Success {
		release()
		return "", errors.New(done.Message)
	}
	return hex.EncodeToString(id), nil
}
