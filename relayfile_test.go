package main

// The file channel against a fake relay (no network), and the offer's wire format. The offer fixtures are the app's
// own: viper-apple ViperTests/RelayMessagingE2ETests.swift (pushHintsNeverChangeWhatThePeerReceives) builds
// "RELAY_FILE:<id>:5120:voice:2300:<base64 vm_2300_<id>.m4a>".

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/xssnick/tonutils-go/adnl/rldp"
	"github.com/xssnick/tonutils-go/tl"
)

const fixtureID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func appOffer(kind string, ms int, name string) string {
	return fmt.Sprintf("RELAY_FILE:%s:5120:%s:%d:%s", fixtureID, kind, ms, base64.StdEncoding.EncodeToString([]byte(name)))
}

func TestOfferAppFixtureRoundTrip(t *testing.T) {
	in := appOffer("voice", 2300, "vm_2300_"+fixtureID+".m4a") // what the app sends for a voice note
	o, ok := parseRelayOffer(in)
	if !ok || o.ID != fixtureID || o.Size != 5120 || o.Kind != kindVoice || o.DurMs != 2300 || o.Name != "vm_2300_"+fixtureID+".m4a" {
		t.Fatalf("parsed %+v ok=%v", o, ok)
	}
	if o.wire() != in {
		t.Fatalf("wire() = %q, want the app's %q", o.wire(), in)
	}
	for _, c := range []struct{ kind, name string }{{kindVideoNote, "vn_1200_" + fixtureID + ".mp4"}, {kindFile, "отчёт.pdf"}} {
		in := appOffer(c.kind, 0, c.name)
		o, ok := parseRelayOffer(in)
		if !ok || o.Kind != c.kind || o.Name != c.name || o.wire() != in {
			t.Fatalf("%s: %+v ok=%v wire=%q", c.kind, o, ok, o.wire())
		}
	}
}

func TestOfferParseEdges(t *testing.T) {
	good := appOffer("voice", 1000, "a.m4a")
	for _, bad := range []string{
		"", "hello", "RELAY_FILE:", "RELAY_FILE:" + fixtureID, // not an offer
		strings.Replace(good, fixtureID, fixtureID[:63], 1),           // id of 63 chars
		strings.Replace(good, fixtureID, strings.Repeat("zz", 32), 1), // not hex
		"RELAY_FILE:" + fixtureID + ":1:voice:5",                      // four fields
		" " + good,                                                    // the app tests the prefix exactly
	} {
		if _, ok := parseRelayOffer(bad); ok {
			t.Errorf("%q must not parse", bad)
		}
	}
	// the app: an unknown kind is a plain file, a name that is not base64 is "file", a name keeps no path
	o, ok := parseRelayOffer(appOffer("photo", 0, "x"))
	if !ok || o.Kind != kindFile {
		t.Fatalf("unknown kind: %+v", o)
	}
	o, _ = parseRelayOffer("RELAY_FILE:" + fixtureID + ":1:none:0:***not base64***")
	if o.Name != "file" {
		t.Fatalf("bad name: %q", o.Name)
	}
	o, _ = parseRelayOffer(appOffer("none", 0, "../../etc/passwd\x00‮.txt"))
	if o.Name != "passwd.txt" {
		t.Fatalf("path and control characters must go: %q", o.Name)
	}
	if o, _ = parseRelayOffer(strings.ToUpper(good[:11]) + strings.ToUpper(fixtureID) + good[11+64:]); o.ID != fixtureID {
		t.Fatalf("id is lowercased: %q", o.ID)
	}
}

func TestMediaFileNames(t *testing.T) { // Viper/ContentView.swift mediaFileName
	if mediaFileName(kindVoice, 2300, "ab") != "vm_2300_ab.m4a" || mediaFileName(kindVideoNote, 12000, "ab") != "vn_12000_ab.mp4" || mediaFileName(kindFile, 0, "ab") != "file_ab" {
		t.Fatal("file names differ from the app's")
	}
}

// ---- fake relay with the file channel ----

type blob struct {
	sender, to string
	size       int64
	chunks     map[int32][]byte
	count      int32
	complete   bool
}

type fakeFiles struct {
	mu    sync.Mutex
	blobs map[string]*blob
	done  []string
	gets  int
	fail  func(q tl.Serializable) error // a transport error for a query, nil = none
}

func newFakeFiles() *fakeFiles { return &fakeFiles{blobs: map[string]*blob{}} }

func (f *fakeFiles) SendAnswer(context.Context, uint64, uint32, []byte, []byte, tl.Serializable) error {
	return nil
}
func (f *fakeFiles) SetOnQuery(func([]byte, *rldp.Query) error) {}

func (f *fakeFiles) DoQuery(_ context.Context, max uint64, q, result tl.Serializable) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		if err := f.fail(q); err != nil {
			return err
		}
	}
	switch m := q.(type) {
	case FileUploadInitRequest:
		id := hex.EncodeToString(m.TransferID)
		if f.blobs[id] != nil {
			*result.(*FileUploadInitResponse) = FileUploadInitResponse{Message: "transfer id already in use"}
			return nil
		}
		f.blobs[id] = &blob{sender: m.From, to: m.To, size: m.FileSize, count: m.ChunkCount, chunks: map[int32][]byte{}}
		*result.(*FileUploadInitResponse) = FileUploadInitResponse{Success: true}
	case FileChunkRequest:
		b := f.blobs[hex.EncodeToString(m.TransferID)]
		if b == nil || b.sender != m.From || m.Index < 0 || m.Index >= b.count {
			*result.(*FileChunkResponse) = FileChunkResponse{Message: "unknown transfer or bad index"}
			return nil
		}
		b.chunks[m.Index] = append([]byte(nil), m.Data...)
		*result.(*FileChunkResponse) = FileChunkResponse{Success: true, Index: m.Index}
	case FileCompleteRequest:
		b := f.blobs[hex.EncodeToString(m.TransferID)]
		ok := b != nil && int32(len(b.chunks)) == b.count
		if ok {
			b.complete = true
		}
		*result.(*FileCompleteResponse) = FileCompleteResponse{Success: ok, Message: "complete"}
	case FileDownloadInitRequest:
		b := f.blobs[hex.EncodeToString(m.TransferID)]
		if b == nil || !b.complete || b.to != m.From {
			*result.(*FileDownloadInitResponse) = FileDownloadInitResponse{Message: "unknown or expired transfer"}
			return nil
		}
		*result.(*FileDownloadInitResponse) = FileDownloadInitResponse{Success: true, Sender: b.sender, FileSize: b.size, ChunkCount: b.count}
	case FileGetChunkRequest:
		f.gets++
		b := f.blobs[hex.EncodeToString(m.TransferID)]
		if b == nil || b.to != m.From || b.chunks[m.Index] == nil {
			*result.(*FileGetChunkResponse) = FileGetChunkResponse{Message: "no such chunk"}
			return nil
		}
		*result.(*FileGetChunkResponse) = FileGetChunkResponse{Success: true, Index: m.Index, Data: b.chunks[m.Index]}
	case FileDoneRequest:
		id := hex.EncodeToString(m.TransferID)
		if b := f.blobs[id]; b != nil && (b.to == m.From || b.sender == m.From) {
			delete(f.blobs, id) // delete-on-delivery, and the sender's cancel
			f.done = append(f.done, id)
		}
		*result.(*FileDoneResponse) = FileDoneResponse{Success: true}
	default:
		return fmt.Errorf("fake relay: unexpected %T", q)
	}
	return nil
}

// putBlob stores plain for `to` the way the app's SendFileRelay does and returns its transfer id.
func (f *fakeFiles) putBlob(t *testing.T, from, to party, plain []byte) string {
	t.Helper()
	toX, err := ed25519PublicKeyToX25519(to.pub)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	rand.Read(id)
	b := &blob{sender: from.hex(), to: to.hex(), chunks: map[int32][]byte{}, complete: true}
	for i := 0; i*relayFileRawChunk < len(plain); i++ {
		part := plain[i*relayFileRawChunk : min(len(plain), (i+1)*relayFileRawChunk)]
		n, ct, err := encryptMessageV1(from.xPriv, toX, part)
		if err != nil {
			t.Fatal(err)
		}
		b.chunks[int32(i)] = append(n, ct...)
		b.size += int64(len(part) + relayFileEncOver)
		b.count++
	}
	f.blobs[hex.EncodeToString(id)] = b
	return hex.EncodeToString(id)
}

func randBytes(n int) []byte { b := make([]byte, n); rand.Read(b); return b }

func TestDownloadRelayFile(t *testing.T) {
	registerTL()
	a, b := newParty(t), newParty(t)
	f := newFakeFiles()
	cb := b.client()
	cb.rldp = f
	plain := randBytes(2*relayFileRawChunk + 1234) // three chunks, the last one short
	id := f.putBlob(t, a, b, plain)
	var got []byte
	var seen []int
	sender, err := cb.downloadRelayFile(id, func(s string) bool { return s == a.hex() }, func(p []byte) error { got = p; return nil },
		func(d, n int) { seen = append(seen, d, n) })
	if err != nil || sender != a.hex() || !bytes.Equal(got, plain) {
		t.Fatalf("err=%v sender=%s equal=%v", err, sender, bytes.Equal(got, plain))
	}
	if fmt.Sprint(seen) != "[1 3 2 3 3 3]" {
		t.Fatalf("progress %v", seen)
	}
	if len(f.done) != 1 || f.done[0] != id || f.blobs[id] != nil {
		t.Fatalf("file_done must follow a stored file and delete the blob: done=%v", f.done)
	}
}

func TestDownloadRefusals(t *testing.T) {
	registerTL()
	a, b, c := newParty(t), newParty(t), newParty(t)
	f := newFakeFiles()
	cb := b.client()
	cb.rldp = f
	store := func(p []byte) error { t.Fatal("must not store"); return nil }

	id := f.putBlob(t, a, b, randBytes(300000))
	if _, err := cb.downloadRelayFile(id, func(string) bool { return false }, store, nil); err == nil || !strings.Contains(err.Error(), "contact") {
		t.Fatalf("a non-contact must be refused: %v", err)
	}
	if f.gets != 0 || len(f.done) != 0 {
		t.Fatalf("refused before a byte is fetched and without file_done: gets=%d done=%v", f.gets, f.done)
	}

	if _, err := cb.downloadRelayFile(strings.Repeat("ab", 32), nil, store, nil); !errors.Is(err, errTransferGone) {
		t.Fatalf("an unknown transfer is final: %v", err)
	}
	if _, err := cb.downloadRelayFile("zz", nil, store, nil); err == nil {
		t.Fatal("bad id")
	}

	// a blob sealed by someone else than the relay says: the chunk does not open, nothing is stored or confirmed
	forged := f.putBlob(t, c, b, randBytes(1000))
	f.blobs[forged].sender = a.hex()
	if _, err := cb.downloadRelayFile(forged, nil, store, nil); err == nil || !strings.Contains(err.Error(), "does not open") {
		t.Fatalf("forged chunk: %v", err)
	}
	if len(f.done) != 0 {
		t.Fatal("no file_done for a file that did not open")
	}

	// bigger than the CLI takes: refused from the declared size, before any chunk
	f.gets = 0
	big := f.putBlob(t, a, b, randBytes(10))
	f.blobs[big].size, f.blobs[big].count = maxMediaBytes*2, 2000
	if _, err := cb.downloadRelayFile(big, nil, store, nil); err == nil || !strings.Contains(err.Error(), "too large") || f.gets != 0 {
		t.Fatalf("oversize: %v gets=%d", err, f.gets)
	}

	// store fails: no file_done, the relay keeps the file for another try
	again := f.putBlob(t, a, b, randBytes(10))
	if _, err := cb.downloadRelayFile(again, nil, func([]byte) error { return errors.New("disk full") }, nil); err == nil || len(f.done) != 0 || f.blobs[again] == nil {
		t.Fatalf("a failed store must keep the blob: %v", err)
	}
}

func TestDownloadRetriesTransportErrors(t *testing.T) {
	registerTL()
	a, b := newParty(t), newParty(t)
	f := newFakeFiles()
	cb := b.client()
	cb.rldp = f
	id := f.putBlob(t, a, b, randBytes(5000))
	fails := 2
	f.fail = func(q tl.Serializable) error {
		if _, ok := q.(FileGetChunkRequest); ok && fails > 0 {
			fails--
			return errors.New("link lost")
		}
		return nil
	}
	var n int
	if _, err := cb.downloadRelayFile(id, nil, func(p []byte) error { n = len(p); return nil }, nil); err != nil || n != 5000 {
		t.Fatalf("a flaky link must be retried: n=%d err=%v", n, err)
	}
}

func TestUploadThenDownload(t *testing.T) {
	registerTL()
	a, b := newParty(t), newParty(t)
	f := newFakeFiles()
	ca, cb := a.client(), b.client()
	ca.rldp, cb.rldp = f, f
	plain := randBytes(relayFileRawChunk + 999)
	path := filepath.Join(t.TempDir(), "vm.m4a")
	os.WriteFile(path, plain, 0o600)
	var prog []int
	id, err := ca.uploadRelayFile(b.hex(), path, func(d, n int) { prog = append(prog, d, n) })
	if err != nil || len(id) != 64 || fmt.Sprint(prog) != "[1 2 2 2]" {
		t.Fatalf("id=%q err=%v prog=%v", id, err, prog)
	}
	bl := f.blobs[id]
	var enc int64
	for _, c := range bl.chunks {
		enc += int64(len(c))
	}
	if !bl.complete || bl.to != b.hex() || bl.sender != a.hex() || bl.size != int64(len(plain))+2*relayFileEncOver || enc != bl.size {
		t.Fatalf("declared size %d, stored %d, plain %d (overhead must be exactly %d per chunk)", bl.size, enc, len(plain), relayFileEncOver)
	}
	for _, c := range bl.chunks {
		if bytes.Contains(c, plain[:64]) {
			t.Fatal("a chunk holds plaintext")
		}
	}
	var got []byte
	if _, err := cb.downloadRelayFile(id, nil, func(p []byte) error { got = p; return nil }, nil); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("B did not get what A sent: %v", err)
	}
	// the app's receiver opens our chunks the way ours does: nonce is the first 12 bytes
	if _, err := ca.downloadRelayFile(id, nil, func([]byte) error { return nil }, nil); err == nil {
		t.Fatal("the file is gone after delivery")
	}
}

func TestUploadFailureReleasesTheTransfer(t *testing.T) {
	registerTL()
	a, b := newParty(t), newParty(t)
	f := newFakeFiles()
	ca := a.client()
	ca.rldp = f
	f.fail = func(q tl.Serializable) error {
		if c, ok := q.(FileChunkRequest); ok && c.Index == 1 {
			return errors.New("link lost")
		}
		return nil
	}
	path := filepath.Join(t.TempDir(), "x")
	os.WriteFile(path, randBytes(3*relayFileRawChunk), 0o600)
	if _, err := ca.uploadRelayFile(b.hex(), path, nil); err == nil {
		t.Fatal("want an error")
	}
	if len(f.blobs) != 0 || len(f.done) != 1 {
		t.Fatalf("a failed upload must be released (file_done) so a retry is not 'id in use': blobs=%d done=%v", len(f.blobs), f.done)
	}
	if _, err := ca.uploadRelayFile(b.hex(), filepath.Join(t.TempDir(), "none"), nil); err == nil {
		t.Fatal("missing file")
	}
	empty := filepath.Join(t.TempDir(), "e")
	os.WriteFile(empty, nil, 0o600)
	if _, err := ca.uploadRelayFile(b.hex(), empty, nil); err == nil {
		t.Fatal("empty file")
	}
}
