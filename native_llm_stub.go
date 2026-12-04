//go:build !viperllm || !darwin || !cgo

package main

import "errors"

// The default build has no in-process engine: AI Chat uses mlx_lm.server.
const nativeBuilt = false

var errNativeNotBuilt = errors.New("native engine not built")

type nativeGen struct{}
type nativeRR struct{}

func newNativeGen(dir string, maxTokens int) (*nativeGen, error) { return nil, errNativeNotBuilt }
func newNativeRR(dir string) (*nativeRR, error)                  { return nil, errNativeNotBuilt }
func (g *nativeGen) Chat(system, user string, maxTokens int, greedy bool) (string, error) {
	return "", errNativeNotBuilt
}
func (g *nativeGen) ChatTurns(msgs []chatTurn, maxTokens int) (string, error) {
	return "", errNativeNotBuilt
}
func (g *nativeGen) ChatTools(msgs []chatTurn, tools string, maxTokens int) (string, []aiToolCall, error) {
	return "", nil, errNativeNotBuilt
}
func (g *nativeGen) Close()                              {}
func (r *nativeRR) Score(prompt string) (float64, error) { return 0, errNativeNotBuilt }
func (r *nativeRR) Close()                               {}
