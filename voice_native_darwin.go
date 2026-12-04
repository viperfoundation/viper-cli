//go:build viperllm && darwin && cgo

package main

// Voice through libViperLLMBridge (llmkit/Sources/ViperLLMBridge/Voice.swift): the microphone and Whisper
// large-v3 turbo on the Neural Engine, in process. Same dylib as the MLX chat models.

/*
#cgo CFLAGS: -I${SRCDIR}/llmkit/include
#cgo LDFLAGS: -L${SRCDIR}/llmkit/dist -lViperLLMBridge -Wl,-rpath,${SRCDIR}/llmkit/dist
#include <stdlib.h>
#include "viperllm.h"
*/
import "C"

import "unsafe"

type nativeVoice struct{ h unsafe.Pointer }

func init() {
	loadVoice = func(modelDir, tokDir string) (voiceEngine, error) {
		md, td := C.CString(modelDir), C.CString(tokDir)
		defer C.free(unsafe.Pointer(md))
		defer C.free(unsafe.Pointer(td))
		var e *C.char
		h := C.vlk_whisper_load(md, td, &e)
		if h == nil {
			return nil, cerr(e)
		}
		return &nativeVoice{h: h}, nil
	}
}

func (v *nativeVoice) Listen() (string, error) {
	var e *C.char
	s := C.vlk_listen(v.h, &e)
	if s == nil {
		return "", cerr(e)
	}
	defer C.vlk_free(s)
	return C.GoString(s), nil
}

func (v *nativeVoice) Stop()          { C.vlk_listen_stop() }
func (v *nativeVoice) Cancel()        { C.vlk_listen_cancel() }
func (v *nativeVoice) Level() float64 { return float64(C.vlk_mic_level()) }
