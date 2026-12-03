# llama.cpp engine for AI Chat (`-tags llamacpp`)

An in-process engine: GGUF chat with the model's own chat template (Qwen3 with thinking off), the Qwen3-Reranker
yes/no score, and Qwen Pack Light (`llamaPackEngine`). No server, no network once the GGUF files are downloaded.
Without the tag a stub answers every call with an error and the program stays pure Go.

On macOS the MLX engine stays the default; with `-tags llamacpp` and without `viperllm` the picker lists the GGUF
catalogue (`tui_ai_gguf.go`). On Linux and Windows the GGUF catalogue is always the picker's list.

## Build (needs cmake, a C/C++ compiler and cgo)

macOS (Metal) and Linux (CPU):

    uv tool install cmake            # if cmake is missing
    llama/build.sh                   # fetches v1.1.0, builds static libs (nice, -j4; JOBS=8 to change)
    go build -tags llamacpp .

Linux options: `GGML_CUDA=1 llama/build.sh` or `GGML_VULKAN=1 llama/build.sh`, then add the backend libs, e.g.
`CGO_LDFLAGS="-lggml-cuda -L/usr/local/cuda/lib64 -lcudart -lcublas" go build -tags llamacpp .` (CUDA/Vulkan are
untested here).

Windows (NOT RUN here: no Windows machine; written from llama.cpp's build docs):

    # MSVC (x64 Native Tools prompt)
    cmake -S third_party\llama.cpp -B third_party\llama.cpp-build\b -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF ^
      -DLLAMA_BUILD_COMMON=OFF -DLLAMA_BUILD_APP=OFF -DLLAMA_OPENSSL=OFF -DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_EXAMPLES=OFF ^
      -DLLAMA_BUILD_SERVER=OFF -DLLAMA_BUILD_TOOLS=OFF -DGGML_NATIVE=OFF -DCMAKE_INSTALL_PREFIX=third_party\llama.cpp-build
    cmake --build third_party\llama.cpp-build\b --config Release -j4 --target install
    # cgo needs MinGW-w64 gcc (cgo cannot use cl.exe), so use MinGW for the static libs instead:
    cmake -G "MinGW Makefiles" ... (same flags) && cmake --build ... && go build -tags llamacpp .

The `.a` names from MinGW match the `#cgo LDFLAGS` in `llama_engine.go`; MSVC's `.lib` files do not, so use MinGW.

Cross compiling WITH the tag needs a C toolchain for the target (e.g. `CC=x86_64-linux-gnu-gcc` plus libs built
for that target); not tried. WITHOUT the tag `GOOS=linux|windows go build ./...` works (pure Go stub).

## Test

    VIPER_LLAMA_TEST=1 go test -tags llamacpp -run TestLlamaLive -v .

Downloads Qwen3-0.6B Q8_0 and the reranker Q8_0 (about 1.3 GB, into `$TMPDIR/viper-llama-test`, or `VIPER_LLAMA_DIR`),
asks one question, scores a relevant and an irrelevant pair, and runs the pack seam. `VIPER_LLAMA_LOG=1` shows
llama.cpp's own log.

## GGUF catalogue (pinned; sizes and sha256 from the Hugging Face file list, 2026-12-03)

| id | repo @ revision | file | size | sha256 | licence |
|---|---|---|---|---|---|
| qwen3-0.6b, pack generator | Qwen/Qwen3-0.6B-GGUF @ 23749fef | Qwen3-0.6B-Q8_0.gguf | 639446688 | 9465e63a22add5354d9bb4b99e90117043c7124007664907259bd16d043bb031 | Apache-2.0 |
| qwen3-1.7b | Qwen/Qwen3-1.7B-GGUF @ 90862c4b | Qwen3-1.7B-Q8_0.gguf | 1834426016 | 061b54daade076b5d3362dac252678d17da8c68f07560be70818cace6590cb1a | Apache-2.0 |
| qwen3-4b (Instruct-2507) | unsloth/Qwen3-4B-Instruct-2507-GGUF @ a06e946b | Qwen3-4B-Instruct-2507-Q4_K_M.gguf | 2497281120 | 3605803b982cb64aead44f6c1b2ae36e3acdb41d8e46c8a94c6533bc4c67e597 | Apache-2.0 |
| gpt-oss-20b | ggml-org/gpt-oss-20b-GGUF @ 41e8a94d | gpt-oss-20b-MXFP4.gguf | 12109566624 | 27cd6c432c7672cb812a92f611cf3ba7bbc35928262bb1e1253ff4ee6ae35901 | Apache-2.0 |
| pack reranker | mradermacher/Qwen3-Reranker-0.6B-GGUF @ 6727da81 | Qwen3-Reranker-0.6B.Q8_0.gguf | 639150752 | c525a7449243f690a7062e6377d6cf5adbb289354bd4316312367cd20e187ab7 | Apache-2.0 (base Qwen/Qwen3-Reranker-0.6B) |

Qwen has no official GGUF of Qwen3-4B-Instruct-2507 or of the reranker, hence unsloth and mradermacher (third-party
conversions of Apache-2.0 weights). Full revisions are in `tui_ai_gguf.go`.
