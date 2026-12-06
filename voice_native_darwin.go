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

import (
	"errors"
	"unsafe"
)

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

// TranscribeFile: the text of an m4a or mp4 (media_audio.go).
func (v *nativeVoice) TranscribeFile(path string) (string, error) {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	var e *C.char
	s := C.vlk_transcribe_file(v.h, p, &e)
	if s == nil {
		return "", cerr(e)
	}
	defer C.vlk_free(s)
	return C.GoString(s), nil
}

// nativeAudioSeconds is the length of an audio file as the transcriber reads it (tests).
func nativeAudioSeconds(path string) (float64, error) {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	var e *C.char
	s := C.vlk_audio_seconds(p, &e)
	if s < 0 {
		return 0, cerr(e)
	}
	return float64(s), nil
}

func init() {
	nativeAudioSecondsFn = nativeAudioSeconds
	recordStart = func(path string) error {
		p := C.CString(path)
		defer C.free(unsafe.Pointer(p))
		var e *C.char
		if C.vlk_rec_start(p, &e) != 0 {
			return cerr(e)
		}
		return nil
	}
	recordStop = func() (float64, error) {
		s := float64(C.vlk_rec_stop())
		if s < 0 {
			return 0, errors.New("not recording")
		}
		return s, nil
	}
	recordLevel = func() float64 { return float64(C.vlk_rec_level()) }
}
