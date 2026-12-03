#!/bin/sh
# Builds llama.cpp (pinned) into third_party/llama.cpp-build/{lib,include} as static libs for `go build -tags llamacpp`.
# macOS: Metal on. Linux: CPU; GGML_CUDA=1 or GGML_VULKAN=1 adds that backend. Windows: see llama/README.md.
set -eu
TAG=v1.1.0
SHA256=370603b8d973f4c02cd68ff2b815859c0f71878a57075cf2758015ceb7fc7990
root=$(cd "$(dirname "$0")/.." && pwd)
tp=$root/third_party
src=$tp/llama.cpp
out=$tp/llama.cpp-build
if [ ! -f "$src/CMakeLists.txt" ]; then
	mkdir -p "$tp/.dl" "$src"
	curl -fsSL -o "$tp/.dl/llama.tar.gz" "https://github.com/ggml-org/llama.cpp/archive/refs/tags/$TAG.tar.gz"
	echo "$SHA256  $tp/.dl/llama.tar.gz" | shasum -a 256 -c -
	tar xzf "$tp/.dl/llama.tar.gz" -C "$src" --strip-components=1
fi
metal=OFF; [ "$(uname -s)" = Darwin ] && metal=ON
cuda=OFF; [ "${GGML_CUDA:-}" = 1 ] && cuda=ON
vulkan=OFF; [ "${GGML_VULKAN:-}" = 1 ] && vulkan=ON
jobs=${JOBS:-4}
nice -n 19 cmake -S "$src" -B "$out/b" -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF \
	-DLLAMA_BUILD_COMMON=OFF -DLLAMA_BUILD_APP=OFF -DLLAMA_OPENSSL=OFF -DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_EXAMPLES=OFF -DLLAMA_BUILD_SERVER=OFF -DLLAMA_BUILD_TOOLS=OFF -DLLAMA_CURL=OFF \
	-DGGML_METAL=$metal -DGGML_METAL_EMBED_LIBRARY=ON -DGGML_CUDA=$cuda -DGGML_VULKAN=$vulkan -DGGML_NATIVE=OFF \
	-DCMAKE_INSTALL_PREFIX="$out"
nice -n 19 cmake --build "$out/b" -j"$jobs" --target install
echo "llama.cpp $TAG installed in $out"
