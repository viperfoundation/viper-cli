package main

// The GGUF catalogue for the llama.cpp engine (Linux, Windows, or macOS built with -tags llamacpp and without MLX).
// Same ids as the MLX catalogue so "Automatic" and saved choices carry over. Each spec is one file of a pinned
// revision; the sha256 and size are read from the Hugging Face file list and checked on download (checked 2026-12-03:
// sizes/oids in llama/README.md).

import (
	"path/filepath"
	"strings"
)

var ggufCatalogue = []aiModelSpec{
	{"qwen3-0.6b", "Qwen3 0.6B", "Qwen/Qwen3-0.6B-GGUF", "23749fefcc72300e3a2ad315e1317431b06b590a", 2, "Apache-2.0", nil},
	{"qwen3-1.7b", "Qwen3 1.7B", "Qwen/Qwen3-1.7B-GGUF", "90862c4b9d2787eaed51d12237eafdfe7c5f6077", 4, "Apache-2.0", nil},
	{"qwen-pack-light", "Qwen Pack Light", "", "", 4, "Apache-2.0", ggufPackParts},
	{"qwen3-4b", "Qwen3 4B", "unsloth/Qwen3-4B-Instruct-2507-GGUF", "a06e946bb6b655725eafa393f4a9745d460374c9", 8, "Apache-2.0", nil},
	{"gpt-oss-20b", "GPT-OSS 20B", "ggml-org/gpt-oss-20b-GGUF", "41e8a94d15d62070b36cf4553a0250717ecf46b8", 24, "Apache-2.0", nil},
}

// Qwen Pack Light on llama.cpp: the Qwen3-0.6B generator and the Qwen3-Reranker-0.6B, one GGUF each (the reranker
// has no official GGUF repo; mradermacher's static Q8_0 is a plain conversion of Qwen/Qwen3-Reranker-0.6B, Apache-2.0).
var ggufPackParts = []aiModelSpec{
	{"qwen-pack-light/generator", "Qwen3 0.6B (generator)", "Qwen/Qwen3-0.6B-GGUF", "23749fefcc72300e3a2ad315e1317431b06b590a", 2, "Apache-2.0", nil},
	{"qwen-pack-light/reranker", "Qwen3 Reranker 0.6B", "mradermacher/Qwen3-Reranker-0.6B-GGUF", "6727da811d2cc45b078b744bffaaab122a0691da", 2, "Apache-2.0", nil},
}

// ggufFiles is the one file each GGUF repo spec downloads, keyed by spec id.
var ggufFiles = map[string]string{
	"qwen3-0.6b":                "Qwen3-0.6B-Q8_0.gguf",
	"qwen3-1.7b":                "Qwen3-1.7B-Q8_0.gguf",
	"qwen3-4b":                  "Qwen3-4B-Instruct-2507-Q4_K_M.gguf",
	"gpt-oss-20b":               "gpt-oss-20b-MXFP4.gguf",
	"qwen-pack-light/generator": "Qwen3-0.6B-Q8_0.gguf",
	"qwen-pack-light/reranker":  "Qwen3-Reranker-0.6B.Q8_0.gguf",
}

// ggufFile is the GGUF file of s, "" for an MLX spec (MLX and GGUF specs share ids; the repo name tells them apart).
func ggufFile(s aiModelSpec) string {
	if !strings.HasSuffix(s.Repo, "-GGUF") {
		return ""
	}
	return ggufFiles[s.ID]
}

func (am *aiModels) ggufPath(s aiModelSpec) string { return filepath.Join(am.dir(s), ggufFile(s)) }
