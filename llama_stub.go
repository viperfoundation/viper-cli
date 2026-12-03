//go:build !llamacpp

package main

import "errors"

// Without the llamacpp tag the engine is a stub: every call says how to build the real one.
var errNoLlama = errors.New("this build has no llama.cpp engine: build with `llama/build.sh` then `go build -tags llamacpp` (see llama/README.md)")

const llamaBuilt = false

type llamaEngine struct{}

func newLlamaEngine() *llamaEngine                              { return &llamaEngine{} }
func (*llamaEngine) Load(path string) error                     { return errNoLlama }
func (*llamaEngine) Loaded() string                             { return "" }
func (*llamaEngine) Chat([]chatTurn, int, bool) (string, error) { return "", errNoLlama }
func (*llamaEngine) Score(string) (float64, error)              { return 0, errNoLlama }
func (*llamaEngine) Close()                                     {}
