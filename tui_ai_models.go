package main

// AI Chat model catalogue and downloader, as the Viper app's AIModelStore: plain mlx_lm models (ids, repos, pinned
// revisions, RAM and licences copied from the app), fetched without Python from Hugging Face into
// ~/Library/Application Support/viper-cli/AIModels/<id>/ with resume and SHA-256 checks. Not copied: Edge0, Qwen Pack
// Light and the MedPsy models (they need the app's own runtime).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

type aiModelSpec struct {
	ID, Name, Repo, Rev string
	RAM                 int // GB the app asks for
	License             string
	Parts               []aiModelSpec // a pack of several repos (Qwen Pack Light); each part lives in <pack id>/<folder>
}

// aiCatalogue is smallest first, like the app.
var aiCatalogue = []aiModelSpec{
	{"qwen3-0.6b", "Qwen3 0.6B", "mlx-community/Qwen3-0.6B-4bit", "73e3e38d981303bc594367cd910ea6eb48349da8", 4, "Apache-2.0", nil},
	{"qwen3.5-0.8b", "Qwen3.5 0.8B", "mlx-community/Qwen3.5-0.8B-4bit", "da28692b5f139cb0ec58a356b437486b7dac7462", 4, "Apache-2.0", nil},
	{"qwen3-1.7b", "Qwen3 1.7B", "mlx-community/Qwen3-1.7B-4bit", "3b1b1768f8f8cf8351c712464f906e86c2b8269e", 4, "Apache-2.0", nil},
	{"qwen-pack-light", "Qwen Pack Light", "", "", 4, "Apache-2.0", packParts},
	{"smollm3-3b", "SmolLM3 3B", "mlx-community/SmolLM3-3B-4bit", "d3a7e0594d6642dbcfb7d149bed8b0bdf49f95ce", 6, "Apache-2.0", nil},
	{"qwen3.5-2b", "Qwen3.5 2B", "mlx-community/Qwen3.5-2B-4bit", "674aaa7240b91e8012fcad5d791b7dfe5ba90207", 6, "Apache-2.0", nil},
	{"granite-4.0-micro", "Granite 4.0 Micro", "mlx-community/granite-4.0-h-micro-4bit", "0a29e17503da7de371af61a0a532853810637627", 6, "Apache-2.0", nil},
	{"phi-4-mini", "Phi-4 mini", "mlx-community/Phi-4-mini-instruct-4bit", "ac1c269cb4222a4e136a3d09edad301056c1f36a", 8, "MIT", nil},
	{"qwen3-4b", "Qwen3 4B", "mlx-community/Qwen3-4B-Instruct-2507-4bit", "50d427756c6b1b2fe0c0a10f67fbda1fc8e82c1b", 8, "Apache-2.0", nil},
	{"ministral-3-3b", "Ministral 3 3B", "mlx-community/Ministral-3-3B-Instruct-2512-4bit", "a962dcb09eee4169c890e544c9eb938f1113fdee", 8, "Apache-2.0", nil},
	{"gpt-oss-20b", "GPT-OSS 20B", "mlx-community/gpt-oss-20b-MXFP4-Q8", "773a7da77e569019bb0fd17a554b263738d669a3", 24, "Apache-2.0", nil},
}

const (
	aiAuto     = "auto"
	packPrefix = "pack:" // AI Chat model string of the pack: packPrefix + the folder with generator/ and reranker/
)

// Qwen Pack Light, as the app's (AIModelSpec.qwenPackLight): two Qwen 0.6B in AIModels/qwen-pack-light/{generator,reranker}.
// Qwen3-Reranker picks guide pages, Qwen3-0.6B retells them (internal/aipack); the models run in-process (tui_ai_pack.go).
var packParts = []aiModelSpec{
	{"qwen-pack-light/generator", "Qwen3 0.6B (generator)", "mlx-community/Qwen3-0.6B-4bit", "73e3e38d981303bc594367cd910ea6eb48349da8", 4, "Apache-2.0", nil},
	{"qwen-pack-light/reranker", "Qwen3 Reranker 0.6B", "mlx-community/Qwen3-Reranker-0.6B-mxfp8", "a82f9f1c5dcb88c1156492f4dafb22366c1178da", 4, "Apache-2.0", nil},
}

func isPack(s aiModelSpec) bool { return len(s.Parts) > 0 }

// packDirFor is the folder the engine opens (generator/ and reranker/ inside): ours, with a part that is only in the
// Hugging Face cache linked in.
func (am *aiModels) packDirFor(s aiModelSpec) string {
	d := am.dir(s)
	for _, p := range s.Parts {
		if st, _ := am.state(p); st == downloaded && am.target(p.ID) == p.Repo { // in the HF cache only
			l := am.dir(p)
			if _, err := os.Lstat(l); err != nil {
				os.MkdirAll(filepath.Dir(l), 0o755)
				os.Symlink(am.hfSnapshot(p), l)
			}
		}
	}
	return d
}

func specByID(id string) (aiModelSpec, bool) {
	for _, s := range aiCatalogue {
		if s.ID == id {
			return s, true
		}
		for _, p := range s.Parts {
			if p.ID == id {
				return p, true
			}
		}
	}
	return aiModelSpec{}, false
}

// autoSpec is what "Automatic" means on a Mac with ramGB.
func autoSpec(ramGB int) aiModelSpec {
	id := "qwen3-1.7b"
	switch {
	case ramGB >= 24:
		id = "gpt-oss-20b"
	case ramGB >= 8:
		id = "qwen3-4b"
	}
	s, _ := specByID(id)
	return s
}

// fitWord is the app's rule: RAM >= need fits, within 2 GB is tight, else not enough.
func fitWord(ramGB, need int) string {
	switch {
	case ramGB >= need:
		return "Fits"
	case ramGB+2 >= need:
		return "Tight"
	}
	return "Not enough memory"
}

func fmtBytes(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%d MB", (n+(1<<20)-1)>>20)
}

// hostRAMGB is this Mac's memory in GB, rounded up (0 when unknown).
func hostRAMGB() int {
	if runtime.GOOS != "darwin" {
		return hostRAMOther()
	}
	out, err := osexec.Command("sysctl", "-n", "hw.memsize").Output()
	b, perr := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil || perr != nil {
		return 0
	}
	return int((b + (1 << 30) - 1) >> 30)
}

type hfFile struct {
	Path string
	Size int64
	SHA  string // sha256 of an LFS file; "" for a plain git file (size check only)
}

// Locations are variables so tests use temp dirs.
var (
	aiModelsDir = func() string {
		if runtime.GOOS != "darwin" { // Linux: ~/.config/viper-cli, Windows: %AppData%\viper-cli
			if c, err := os.UserConfigDir(); err == nil {
				return filepath.Join(c, "viper-cli", "AIModels")
			}
		}
		h, _ := os.UserHomeDir()
		return filepath.Join(h, "Library", "Application Support", "viper-cli", "AIModels")
	}
	hfCacheDir = func() string {
		h, _ := os.UserHomeDir()
		return filepath.Join(h, ".cache", "huggingface", "hub")
	}
)

const (
	aiHeadroom   = 512 << 20
	verifiedMark = ".verified"
)

// aiModels is the shared state behind the picker: the HF file lists, the one running download, the server.
type aiModels struct {
	base string // https://huggingface.co; a test server in tests
	hc   *http.Client
	lm   *localModel // nil in tests that never start a server

	mu    sync.Mutex
	trees map[string][]hfFile
	ramGB int

	got, total atomic.Int64 // progress of the running download
	busy       bool         // written in Update only
	name, id   string
	pending    string // choice to make active when the download ends
	cancel     context.CancelFunc

	freeSpace func(dir string) (int64, error)
}

func newAIModels() *aiModels {
	return &aiModels{base: "https://huggingface.co", hc: &http.Client{}, trees: map[string][]hfFile{}, freeSpace: diskFree}
}

func (am *aiModels) ram() int {
	am.mu.Lock()
	defer am.mu.Unlock()
	if am.ramGB == 0 {
		am.ramGB = hostRAMGB()
	}
	return am.ramGB
}

// resolve turns a stored choice ("", "auto" or an id) into a catalogue entry.
func (am *aiModels) resolve(choice string) aiModelSpec {
	if s, ok := specByID(choice); ok {
		return s
	}
	return autoSpec(am.ram())
}

func (am *aiModels) dir(s aiModelSpec) string { return filepath.Join(aiModelsDir(), s.ID) }

func (am *aiModels) hfSnapshot(s aiModelSpec) string {
	return filepath.Join(hfCacheDir(), "models--"+strings.ReplaceAll(s.Repo, "/", "--"), "snapshots", s.Rev)
}

const (
	notDownloaded = iota
	partlyDownloaded
	downloaded
)

// state: .verified with the pinned revision or a Hugging Face cache snapshot = downloaded; leftovers = partly (bytes on disk).
func (am *aiModels) state(s aiModelSpec) (int, int64) {
	if isPack(s) { // downloaded when every part is
		var n int64
		all, some := true, false
		for _, p := range s.Parts {
			st, b := am.state(p)
			all, some, n = all && st == downloaded, some || st != notDownloaded, n+b
		}
		switch {
		case all:
			return downloaded, 0
		case some:
			return partlyDownloaded, n
		}
		return notDownloaded, 0
	}
	if ggufFile(s) != "" {
		if b, err := os.ReadFile(filepath.Join(am.dir(s), verifiedMark)); err == nil && strings.TrimSpace(string(b)) == s.Rev {
			if _, err := os.Stat(am.ggufPath(s)); err == nil {
				return downloaded, 0
			}
		}
	} else if _, err := os.Stat(filepath.Join(am.hfSnapshot(s), "config.json")); err == nil {
		return downloaded, 0
	}
	if b, err := os.ReadFile(filepath.Join(am.dir(s), verifiedMark)); err == nil && strings.TrimSpace(string(b)) == s.Rev {
		return downloaded, 0
	}
	var n int64
	filepath.WalkDir(am.dir(s), func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, e := d.Info(); e == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	if n > 0 {
		return partlyDownloaded, n
	}
	return notDownloaded, 0
}

// target is what mlx_lm loads for a choice: our verified dir, else the repo id (the HF cache, or mlx_lm's own download).
func (am *aiModels) target(choice string) string {
	s := am.resolve(choice)
	if isPack(s) {
		return packPrefix + am.packDirFor(s)
	}
	if ggufFile(s) != "" { // llama.cpp opens the file itself; a missing file is its error message
		return am.ggufPath(s)
	}
	if b, err := os.ReadFile(filepath.Join(am.dir(s), verifiedMark)); err == nil && strings.TrimSpace(string(b)) == s.Rev {
		return am.dir(s)
	}
	return s.Repo
}

// files is the file list of a pinned revision (cached after the first answer).
func (am *aiModels) files(s aiModelSpec) ([]hfFile, error) {
	if isPack(s) { // fills the parts' lists (sizes show in the picker)
		for _, p := range s.Parts {
			if _, err := am.files(p); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	am.mu.Lock()
	f, ok := am.trees[s.ID]
	am.mu.Unlock()
	if ok {
		return f, nil
	}
	resp, err := am.hc.Get(fmt.Sprintf("%s/api/models/%s/tree/%s?recursive=1", am.base, s.Repo, s.Rev))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Hugging Face file list: HTTP %d", resp.StatusCode)
	}
	var raw []struct {
		Type string `json:"type"`
		Path string `json:"path"`
		Size int64  `json:"size"`
		LFS  *struct {
			OID  string `json:"oid"`
			Size int64  `json:"size"`
		} `json:"lfs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}
	for _, r := range raw {
		if r.Type != "file" || r.Path == ".gitattributes" || r.Path == "README.md" {
			continue
		}
		if g := ggufFile(s); g != "" && r.Path != g { // one GGUF of a repo that holds many quantisations
			continue
		}
		if !filepath.IsLocal(r.Path) { // trust boundary: a path from the network stays inside the model dir
			return nil, fmt.Errorf("unsafe file name %q", r.Path)
		}
		h := hfFile{Path: r.Path, Size: r.Size}
		if r.LFS != nil {
			h.Size, h.SHA = r.LFS.Size, r.LFS.OID
		}
		f = append(f, h)
	}
	if len(f) == 0 {
		return nil, errors.New("Hugging Face file list is empty")
	}
	am.mu.Lock()
	am.trees[s.ID] = f
	am.mu.Unlock()
	return f, nil
}

func (am *aiModels) size(s aiModelSpec) (int64, bool) {
	if isPack(s) {
		var n int64
		for _, p := range s.Parts {
			k, ok := am.size(p)
			if !ok {
				return 0, false
			}
			n += k
		}
		return n, true
	}
	am.mu.Lock()
	defer am.mu.Unlock()
	f, ok := am.trees[s.ID]
	var n int64
	for _, x := range f {
		n += x.Size
	}
	return n, ok
}

// download fetches every file of s into its dir (resuming .part files), then writes .verified. Blocks: run in a Cmd.
func (am *aiModels) download(ctx context.Context, s aiModelSpec) error {
	if isPack(s) {
		for _, p := range s.Parts {
			if err := am.download(ctx, p); err != nil {
				return err
			}
		}
		return nil
	}
	files, err := am.files(s)
	if err != nil {
		return err
	}
	dir := am.dir(s)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var total, have int64
	for _, f := range files {
		total += f.Size
		p := filepath.Join(dir, f.Path)
		if fi, err := os.Stat(p); err == nil {
			have += fi.Size()
		} else if fi, err := os.Stat(p + ".part"); err == nil {
			have += fi.Size()
		}
	}
	am.total.Store(total)
	am.got.Store(0)
	free, err := am.freeSpace(dir)
	if err != nil {
		return err
	}
	if need := total - have + aiHeadroom; free < need {
		return fmt.Errorf("Needs %s free, %s available", fmtBytes(need), fmtBytes(free))
	}
	for _, f := range files {
		if err := am.fetch(ctx, s, dir, f); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, verifiedMark), []byte(s.Rev), 0o644)
}

type countWriter struct {
	w io.Writer
	n *atomic.Int64
}

func (c countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n.Add(int64(n))
	return n, err
}

func (am *aiModels) fetch(ctx context.Context, s aiModelSpec, dir string, f hfFile) error {
	final := filepath.Join(dir, f.Path)
	if fi, err := os.Stat(final); err == nil && fi.Size() == f.Size { // renamed only after its checks passed
		am.got.Add(f.Size)
		return nil
	}
	part := final + ".part"
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return err
	}
	var off int64
	if fi, err := os.Stat(part); err == nil {
		off = fi.Size()
		if off > f.Size {
			os.Remove(part)
			off = 0
		}
	}
	if off < f.Size || f.Size == 0 {
		req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/%s/resolve/%s/%s", am.base, s.Repo, s.Rev, f.Path), nil)
		if err != nil {
			return err
		}
		if off > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", off))
		}
		resp, err := am.hc.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
		switch {
		case resp.StatusCode == http.StatusPartialContent && off > 0:
			am.got.Add(off)
		case resp.StatusCode == http.StatusOK: // no range support: start over
			flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		default:
			return fmt.Errorf("%s: HTTP %d", f.Path, resp.StatusCode)
		}
		out, err := os.OpenFile(part, flags, 0o644)
		if err != nil {
			return err
		}
		_, err = io.Copy(countWriter{out, &am.got}, resp.Body)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err // the .part stays for the next try
		}
	} else {
		am.got.Add(off)
	}
	fi, err := os.Stat(part)
	if err != nil {
		return err
	}
	if fi.Size() != f.Size {
		return fmt.Errorf("%s: got %d of %d bytes", f.Path, fi.Size(), f.Size)
	}
	if f.SHA != "" {
		h := sha256.New()
		in, err := os.Open(part)
		if err != nil {
			return err
		}
		_, err = io.Copy(h, in)
		in.Close()
		if err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) != f.SHA {
			os.Remove(part)
			return fmt.Errorf("%s: SHA-256 mismatch, file discarded", f.Path)
		}
	}
	return os.Rename(part, final)
}

// remove deletes only our own copy of s (never the Hugging Face cache).
func (am *aiModels) remove(s aiModelSpec) error { return os.RemoveAll(am.dir(s)) }
