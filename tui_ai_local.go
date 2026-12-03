package main

// AI Chat without a hand-started server: when -llm is not given, the first question starts mlx_lm.server with
// -ai-model on 127.0.0.1 (a free port) and the TUI stops it on exit. A server already answering on the usual
// local port with that model is reused and left running (it is not ours).

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/viperfoundation/viper-cli/internal/aipack"
)

const (
	aiModelDefault = "mlx-community/gpt-oss-20b-MXFP4-Q8"
	aiModelSmall   = "mlx-community/Qwen3-0.6B-8bit" // -ai-model qwen
	aiReusePort    = 8090                            // where a hand-started mlx_lm.server usually listens
	aiStartLimit   = 10 * time.Minute                // first start may download the model
)

// localModel owns at most one mlx_lm.server it started itself.
type localModel struct {
	model  string // a repo id, or a local directory (starts with "/"); guarded by mm, never by mu (ensure holds mu for minutes)
	mm     sync.Mutex
	mu     sync.Mutex
	url    string      // "" until up
	cmd    *osexec.Cmd // nil when reusing someone else's server
	nat    *nativeGen  // in-process engine (viperllm build), lazy; closed by stop()
	natDir string
	pack   packHost     // Qwen Pack Light's in-process engine (tui_ai_pack.go)
	gguf   *llamaEngine // a .gguf model answers in this process (llama.cpp); loaded on the first question
}

func isGGUF(model string) bool { return strings.HasSuffix(strings.ToLower(model), ".gguf") }

// chatGGUF answers with llama.cpp in-process, loading (or switching to) the chosen file first. Blocks.
func (l *localModel) chatGGUF(msgs []chatTurn) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gguf == nil {
		l.gguf = newLlamaEngine()
	}
	if path := l.get(); l.gguf.Loaded() != path {
		if err := l.gguf.Load(path); err != nil {
			return "", err
		}
	}
	return l.gguf.Chat(msgs, 1024, false)
}

func (l *localModel) get() string {
	l.mm.Lock()
	defer l.mm.Unlock()
	return l.model
}

// setModel changes what the next server runs (the caller stops the old one).
func (l *localModel) setModel(model string) {
	l.mm.Lock()
	l.model = model
	l.mm.Unlock()
}

func aiModelName(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "gpt-oss", "gpt-oss-20b":
		return aiModelDefault
	case "qwen", "qwen3", "small":
		return aiModelSmall
	}
	return s
}

// serves reports whether url is an OpenAI-compatible server that lists model ("" = any list will do).
func serves(url, model string) bool {
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(url + "/v1/models")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&out) != nil {
		return false
	}
	for _, d := range out.Data {
		if model == "" || d.ID == model {
			return true
		}
	}
	return false
}

func mlxServerPath() (string, error) {
	if p, err := osexec.LookPath("mlx_lm.server"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".local", "bin", "mlx_lm.server")
	if _, err := os.Stat(p); err == nil {
		return p, nil
	}
	return "", errors.New("mlx_lm.server not found: install it with `uv tool install mlx-lm`, or pass -llm <url>")
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// ensure returns the URL of a server with the model, starting one if needed (blocks; call it off the Update loop).
func (l *localModel) ensure() (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.url != "" && (l.cmd == nil || l.cmd.ProcessState == nil) {
		return l.url, nil
	}
	model := l.get()
	isPath := strings.HasPrefix(model, "/")
	want := model // a local dir is only ever served by our own server: never reuse, and any model list means ready
	if isPath {
		want = ""
	}
	if u := fmt.Sprintf("http://127.0.0.1:%d", aiReusePort); !isPath && serves(u, want) {
		l.url = u
		return u, nil
	}
	port, err := freePort()
	if err != nil {
		return "", err
	}
	bin, err := mlxServerPath()
	if err != nil {
		return "", err
	}
	cmd := osexec.Command(bin, "--model", model, "--host", "127.0.0.1", "--port", fmt.Sprint(port))
	setProcGroup(cmd) // stop() ends its whole group
	if f, err := os.OpenFile("viper-ai-server.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		cmd.Stdout, cmd.Stderr = f, f
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start mlx_lm.server: %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	u := fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(aiStartLimit)
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			return "", fmt.Errorf("mlx_lm.server exited (%v): see viper-ai-server.log", err)
		case <-time.After(500 * time.Millisecond):
		}
		if serves(u, want) {
			l.url, l.cmd = u, cmd
			return u, nil
		}
	}
	killProcGroup(cmd)
	return "", errors.New("mlx_lm.server did not come up in time: see viper-ai-server.log")
}

// stop ends the server this TUI started; a reused server is left alone.
func (l *localModel) stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cmd != nil && l.cmd.Process != nil {
		killProcGroup(l.cmd)
	}
	l.cmd, l.url = nil, ""
	l.pack.close()
	l.closeNative()
	if l.gguf != nil {
		l.gguf.Close()
	}
}

// newLocalAIChat is AI Chat backed by localModel: the first question starts the server.
func newLocalAIChat(model string) (aiChat, *localModel) {
	lm := &localModel{model: aiModelName(model)}
	client := &http.Client{Timeout: 10 * time.Minute}
	a := aiChat{url: "local (started on first question)", model: lm.model}
	a.call = func(msgs []chatTurn) (string, error) {
		if isGGUF(lm.get()) {
			return lm.chatGGUF(msgs)
		}
		if dir := nativeModelDir(lm.get()); nativeBuilt && dir != "" { // downloaded model: in process, no server
			g, err := lm.native(dir)
			if err != nil {
				return "", err
			}
			return g.ChatTurns(msgs, 800)
		}
		u, err := lm.ensure()
		if err != nil {
			return "", err
		}
		return chatCompletion(client, u, lm.get(), msgs)
	}
	a.pack = func(question string, history []aipack.Turn) (aipack.Result, error) {
		dir, _ := strings.CutPrefix(lm.get(), packPrefix)
		eng, err := lm.pack.get(dir)
		if err != nil {
			return aipack.Result{}, err
		}
		return askPack(eng, question, history)
	}
	return a, lm
}
