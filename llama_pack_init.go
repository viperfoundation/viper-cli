//go:build llamacpp && !viperllm

package main

func init() { newPackEngine = llamaPackEngine }
