//go:build viperllm && darwin && cgo

package main

// In-process MLX models through libViperLLMBridge (llmkit/, the app's ViperLLMKit). The dylib sits next to the
// binary (rpath @executable_path); build with llmkit/build.sh, then go build -tags viperllm.

/*
#cgo CFLAGS: -I${SRCDIR}/llmkit/include
#cgo LDFLAGS: -L${SRCDIR}/llmkit/dist -lViperLLMBridge -Wl,-rpath,${SRCDIR}/llmkit/dist
#include <stdlib.h>
#include "viperllm.h"
*/
import "C"

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"unsafe"
)

const nativeBuilt = true

func cerr(e *C.char) error {
	if e == nil {
		return errors.New("native engine: unknown error")
	}
	defer C.vlk_free(e)
	return errors.New(C.GoString(e))
}

// nativeGen is SmallLLMEngine over an MLX model directory. One call at a time (mu).
type nativeGen struct {
	mu sync.Mutex
	h  unsafe.Pointer
}

func newNativeGen(dir string, maxTokens int) (*nativeGen, error) {
	cd := C.CString(dir)
	defer C.free(unsafe.Pointer(cd))
	var e *C.char
	h := C.vlk_gen_load(cd, C.int(maxTokens), &e)
	if h == nil {
		return nil, cerr(e)
	}
	return &nativeGen{h: h}, nil
}

func (g *nativeGen) text(s *C.char, e *C.char) (string, error) {
	if s == nil {
		return "", cerr(e)
	}
	defer C.vlk_free(s)
	return C.GoString(s), nil
}

// Chat is one turn, thinking off; greedy = temperature 0 without repetition penalty.
func (g *nativeGen) Chat(system, user string, maxTokens int, greedy bool) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.h == nil {
		return "", errors.New("native engine closed")
	}
	cs, cu := C.CString(system), C.CString(user)
	defer C.free(unsafe.Pointer(cs))
	defer C.free(unsafe.Pointer(cu))
	gr := 0
	if greedy {
		gr = 1
	}
	var e *C.char
	return g.text(C.vlk_gen_chat(g.h, cs, cu, C.int(maxTokens), C.int(gr), &e), e)
}

// ChatTurns answers the last (user) message of a conversation; earlier turns are replayed as history.
func (g *nativeGen) ChatTurns(msgs []chatTurn, maxTokens int) (string, error) {
	b, err := json.Marshal(msgs)
	if err != nil {
		return "", err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.h == nil {
		return "", errors.New("native engine closed")
	}
	cj := C.CString(string(b))
	defer C.free(unsafe.Pointer(cj))
	var e *C.char
	return g.text(C.vlk_gen_chat_json(g.h, cj, C.int(maxTokens), &e), e)
}

// ChatTools is ChatTurns with tool schemas in the template (vlk_gen_chat_tools): the reply's text and the calls
// the model made, parsed, never run.
func (g *nativeGen) ChatTools(msgs []chatTurn, tools string, maxTokens int) (string, []aiToolCall, error) {
	b, err := json.Marshal(msgs)
	if err != nil {
		return "", nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.h == nil {
		return "", nil, errors.New("native engine closed")
	}
	cj, ct := C.CString(string(b)), C.CString(tools)
	defer C.free(unsafe.Pointer(cj))
	defer C.free(unsafe.Pointer(ct))
	var e *C.char
	out, err := g.text(C.vlk_gen_chat_tools(g.h, cj, ct, C.int(maxTokens), &e), e)
	if err != nil {
		return "", nil, err
	}
	var r struct {
		Text  string       `json:"text"`
		Calls []aiToolCall `json:"calls"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return "", nil, err
	}
	return r.Text, r.Calls, nil
}

func (g *nativeGen) Close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.h != nil {
		C.vlk_close(g.h)
		g.h = nil
	}
}

// nativeRR is QwenReranker.
type nativeRR struct {
	mu sync.Mutex
	h  unsafe.Pointer
}

func newNativeRR(dir string) (*nativeRR, error) {
	cd := C.CString(dir)
	defer C.free(unsafe.Pointer(cd))
	var e *C.char
	h := C.vlk_rr_load(cd, &e)
	if h == nil {
		return nil, cerr(e)
	}
	return &nativeRR{h: h}, nil
}

// Score is P(yes) for a full raw reranker prompt.
func (r *nativeRR) Score(prompt string) (float64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.h == nil {
		return 0, errors.New("native engine closed")
	}
	cp := C.CString(prompt)
	defer C.free(unsafe.Pointer(cp))
	var e *C.char
	v := float64(C.vlk_rr_score(r.h, cp, &e))
	if e != nil {
		return 0, cerr(e)
	}
	return v, nil
}

func (r *nativeRR) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.h != nil {
		C.vlk_close(r.h)
		r.h = nil
	}
}

// nativePack is the Qwen Pack's two models: dir/generator (retell) and dir/reranker.
type nativePack struct {
	gen *nativeGen
	rr  *nativeRR
}

func nativePackEngine(dir string) (packEngine, error) {
	g, err := newNativeGen(filepath.Join(dir, "generator"), 200)
	if err != nil {
		return nil, err
	}
	r, err := newNativeRR(filepath.Join(dir, "reranker"))
	if err != nil {
		g.Close()
		return nil, err
	}
	return &nativePack{g, r}, nil
}

func (p *nativePack) Score(prompt string) (float64, error) { return p.rr.Score(prompt) }
func (p *nativePack) Retell(system, user string, maxTokens int) (string, error) {
	return p.gen.Chat(system, user, maxTokens, true)
}
func (p *nativePack) Close() { p.gen.Close(); p.rr.Close() }

func init() { newPackEngine = nativePackEngine }
