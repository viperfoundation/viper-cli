//go:build (llamacpp && !viperllm) || !darwin

package main

// llama.cpp is the engine here, so /model lists GGUF models.
func init() { aiCatalogue = ggufCatalogue }
