//go:build llamacpp

package main

// In-process llama.cpp (cgo, static libs from llama/build.sh): GGUF chat with the model's own template, and the
// Qwen3-Reranker yes/no score. One call at a time. No server, no network.

/*
#cgo CFLAGS: -I${SRCDIR}/third_party/llama.cpp-build/include -Wno-deprecated-declarations
#cgo LDFLAGS: -L${SRCDIR}/third_party/llama.cpp-build/lib -lllama -lggml -lggml-cpu -lggml-base
#cgo darwin LDFLAGS: -lggml-metal -lggml-blas -framework Accelerate -framework Metal -framework Foundation -lc++
#cgo linux LDFLAGS: -lstdc++ -lm -lpthread -lgomp
#cgo windows LDFLAGS: -lstdc++ -lm -lpthread
#include <stdlib.h>
#include "llama.h"

static void quiet_log(enum ggml_log_level l, const char *t, void *u) {}
static void log_quiet(void) { llama_log_set(quiet_log, NULL); }
*/
import "C"

import (
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"unsafe"
)

const llamaBuilt = true

const (
	llamaCtx   = 8192
	llamaChunk = 512 // tokens per llama_decode (n_batch = n_ubatch = this)
)

var backendOnce sync.Once

type llamaEngine struct {
	mu      sync.Mutex
	path    string
	model   *C.struct_llama_model
	ctx     *C.struct_llama_context
	vocab   *C.struct_llama_vocab
	tmpl    string
	noThink bool // Qwen3 hybrid template: ask for the empty <think></think> block
	harmony bool // gpt-oss: keep only the final channel
	yes, no C.llama_token
}

func newLlamaEngine() *llamaEngine { return &llamaEngine{} }

// Loaded is the path of the model now in memory ("" when none).
func (e *llamaEngine) Loaded() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.path
}

// Load opens a GGUF file (all layers on the GPU backend when the build has one: Metal, CUDA, Vulkan), replacing any model loaded.
func (e *llamaEngine) Load(path string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closeLocked()
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("model file: %w (download it with /model)", err)
	}
	backendOnce.Do(func() {
		if os.Getenv("VIPER_LLAMA_LOG") == "" {
			C.log_quiet()
		}
		C.llama_backend_init()
	})
	cp := C.CString(path)
	defer C.free(unsafe.Pointer(cp))
	mp := C.llama_model_default_params()
	mp.n_gpu_layers = 999
	m := C.llama_model_load_from_file(cp, mp)
	if m == nil {
		return fmt.Errorf("llama.cpp could not load %s", path)
	}
	cparams := C.llama_context_default_params()
	cparams.n_ctx, cparams.n_batch, cparams.n_ubatch = llamaCtx, llamaChunk, llamaChunk
	n := C.int32_t(max(2, runtime.NumCPU()/2))
	cparams.n_threads, cparams.n_threads_batch = n, n
	c := C.llama_init_from_model(m, cparams)
	if c == nil {
		C.llama_model_free(m)
		return errors.New("llama.cpp could not create a context (not enough memory?)")
	}
	e.model, e.ctx, e.path = m, c, path
	e.vocab = C.llama_model_get_vocab(m)
	e.tmpl = "chatml"
	if t := C.llama_model_chat_template(m, nil); t != nil {
		e.tmpl = C.GoString(t)
	}
	e.noThink = strings.Contains(e.tmpl, "enable_thinking")
	e.harmony = strings.Contains(e.tmpl, "<|channel|>")
	e.yes, e.no = e.single("yes"), e.single("no")
	return nil
}

func (e *llamaEngine) single(s string) C.llama_token {
	t, err := e.tokenize(s, false, false)
	if err != nil || len(t) != 1 {
		return -1
	}
	return t[0]
}

func (e *llamaEngine) closeLocked() {
	if e.ctx != nil {
		C.llama_free(e.ctx)
	}
	if e.model != nil {
		C.llama_model_free(e.model)
	}
	e.ctx, e.model, e.path = nil, nil, ""
}

// Close frees the model; the engine can Load again.
func (e *llamaEngine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closeLocked()
}

func (e *llamaEngine) tokenize(s string, special, parse bool) ([]C.llama_token, error) {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	buf := make([]C.llama_token, len(s)+8)
	n := C.llama_tokenize(e.vocab, cs, C.int32_t(len(s)), &buf[0], C.int32_t(len(buf)), C.bool(special), C.bool(parse))
	if n < 0 { // -n is the size needed
		buf = make([]C.llama_token, -n)
		n = C.llama_tokenize(e.vocab, cs, C.int32_t(len(s)), &buf[0], C.int32_t(len(buf)), C.bool(special), C.bool(parse))
	}
	if n < 0 {
		return nil, errors.New("tokenize failed")
	}
	return buf[:n], nil
}

// decode feeds tokens from an empty context; the logits of the last token stay readable.
func (e *llamaEngine) decode(toks []C.llama_token) error {
	for i := 0; i < len(toks); i += llamaChunk {
		j := min(i+llamaChunk, len(toks))
		if r := C.llama_decode(e.ctx, C.llama_batch_get_one(&toks[i], C.int32_t(j-i))); r != 0 {
			return fmt.Errorf("llama_decode failed (%d)", int(r))
		}
	}
	return nil
}

func (e *llamaEngine) reset() { C.llama_memory_clear(C.llama_get_memory(e.ctx), true) }

// prompt renders turns with the model's own chat template.
func (e *llamaEngine) prompt(turns []chatTurn) (string, error) {
	msgs := make([]C.struct_llama_chat_message, len(turns))
	total := 0
	for i, t := range turns {
		msgs[i].role, msgs[i].content = C.CString(t.Role), C.CString(t.Content)
		total += len(t.Content) + len(t.Role)
	}
	defer func() {
		for _, m := range msgs {
			C.free(unsafe.Pointer(m.role))
			C.free(unsafe.Pointer(m.content))
		}
	}()
	tm := C.CString(e.tmpl)
	defer C.free(unsafe.Pointer(tm))
	buf := make([]byte, 2*total+2048)
	n := int(C.llama_chat_apply_template(tm, &msgs[0], C.size_t(len(msgs)), true, (*C.char)(unsafe.Pointer(&buf[0])), C.int32_t(len(buf))))
	if n > len(buf) {
		buf = make([]byte, n)
		n = int(C.llama_chat_apply_template(tm, &msgs[0], C.size_t(len(msgs)), true, (*C.char)(unsafe.Pointer(&buf[0])), C.int32_t(len(buf))))
	}
	if n < 0 {
		return "", errors.New("this model's chat template is not supported by llama.cpp")
	}
	p := string(buf[:n])
	if e.noThink {
		p += "<think>\n\n</think>\n\n" // what Qwen3's template does for enable_thinking=false
	}
	return p, nil
}

// Chat answers the turns (system/user/assistant) with the model's chat template; greedy = temperature 0.
func (e *llamaEngine) Chat(turns []chatTurn, maxTokens int, greedy bool) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx == nil {
		return "", errors.New("no model loaded")
	}
	if len(turns) == 0 {
		return "", errors.New("no messages")
	}
	p, err := e.prompt(turns)
	if err != nil {
		return "", err
	}
	toks, err := e.tokenize(p, true, true)
	if err != nil {
		return "", err
	}
	if len(toks)+maxTokens > llamaCtx {
		return "", fmt.Errorf("the conversation is too long for the %d-token context", llamaCtx)
	}
	e.reset()
	if err := e.decode(toks); err != nil {
		return "", err
	}
	sp := C.llama_sampler_chain_init(C.llama_sampler_chain_default_params())
	defer C.llama_sampler_free(sp)
	if greedy {
		C.llama_sampler_chain_add(sp, C.llama_sampler_init_greedy())
	} else { // Qwen's recommended non-thinking settings
		C.llama_sampler_chain_add(sp, C.llama_sampler_init_top_k(20))
		C.llama_sampler_chain_add(sp, C.llama_sampler_init_top_p(0.8, 1))
		C.llama_sampler_chain_add(sp, C.llama_sampler_init_temp(0.7))
		C.llama_sampler_chain_add(sp, C.llama_sampler_init_dist(C.LLAMA_DEFAULT_SEED))
	}
	var out []byte
	piece := make([]byte, 256)
	for i := 0; i < maxTokens; i++ {
		t := C.llama_sampler_sample(sp, e.ctx, -1)
		if C.llama_vocab_is_eog(e.vocab, t) {
			break
		}
		n := C.llama_token_to_piece(e.vocab, t, (*C.char)(unsafe.Pointer(&piece[0])), C.int32_t(len(piece)), 0, C.bool(e.harmony))
		if n > 0 {
			out = append(out, piece[:n]...)
		}
		one := t
		if r := C.llama_decode(e.ctx, C.llama_batch_get_one(&one, 1)); r != 0 {
			return "", fmt.Errorf("llama_decode failed (%d)", int(r))
		}
	}
	return cleanAnswer(string(out), e.harmony), nil
}

// cleanAnswer: gpt-oss keeps its final channel only; a leftover empty think block goes.
func cleanAnswer(s string, harmony bool) string {
	if harmony {
		const mark = "<|channel|>final<|message|>"
		i := strings.LastIndex(s, mark)
		if i < 0 {
			return "" // cut off inside the analysis channel
		}
		s = s[i+len(mark):]
		for _, e := range []string{"<|return|>", "<|end|>"} {
			s = strings.TrimSuffix(s, e)
		}
	}
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "<think>"); ok {
		if _, after, ok := strings.Cut(rest, "</think>"); ok {
			s = strings.TrimSpace(after)
		}
	}
	return s
}

// Score is P(yes) = softmax([logit_no, logit_yes])[1] at the last position of the raw prompt (Qwen3-Reranker as a
// causal LM, like the app's QwenReranker).
func (e *llamaEngine) Score(prompt string) (float64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx == nil {
		return 0, errors.New("no model loaded")
	}
	if e.yes < 0 || e.no < 0 {
		return 0, errors.New("the model has no \"yes\"/\"no\" tokens")
	}
	toks, err := e.tokenize(prompt, false, true)
	if err != nil {
		return 0, err
	}
	if len(toks) == 0 || len(toks) > llamaCtx {
		return 0, errors.New("reranker prompt is empty or too long")
	}
	e.reset()
	if err := e.decode(toks); err != nil {
		return 0, err
	}
	lg := C.llama_get_logits_ith(e.ctx, -1)
	if lg == nil {
		return 0, errors.New("no logits")
	}
	l := unsafe.Slice((*float32)(unsafe.Pointer(lg)), int(C.llama_vocab_n_tokens(e.vocab)))
	return 1 / (1 + math.Exp(float64(l[e.no])-float64(l[e.yes]))), nil
}
