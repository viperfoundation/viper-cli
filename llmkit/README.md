# llmkit: the app's MLX runtime inside viper-cli

`Sources/ViperLLMKit` is a copy of viper-apple's `Packages/ViperLLMKit` (SmallLLMEngine, QwenReranker, AIToolCallParser; same pins:
mlx-swift-lm 3.31.4, swift-transformers 1.3.4). Differences: `SmallLLMEngine.setConversation` (replay [{role,content}] turns, used
by `vlk_gen_chat_json`) and `withoutReasoning` is public. `Sources/ViperLLMBridge/Bridge.swift` is the C ABI (`include/viperllm.h`).

## Build

    llmkit/build.sh                      # -> llmkit/dist/libViperLLMBridge.dylib (42 MB) + mlx.metallib (3.8 MB)
    go build -tags viperllm -ldflags '-extldflags "-Wl,-rpath,@executable_path"' -o viper-cli .
    cp llmkit/dist/* <dir of viper-cli>/  # dylib and mlx.metallib next to the binary

Metal shaders: `swift build` does not compile mlx's `.metal` files. `xcodebuild -scheme ViperLLMBridge ... -derivedDataPath
llmkit/.build-xc build` does (it emits `mlx-swift_Cmlx.bundle/Contents/Resources/default.metallib`); build.sh copies that file as
`mlx.metallib` next to the dylib, which is where MLX looks (verified: without it "Failed to load the default metallib"; with only
`mlx.metallib` next to the dylib it works). xcodebuild needs `-skipPackagePluginValidation -skipMacroValidation`.
The default `go build` / `go test` (no tag) need none of this.

## Live test

    VIPER_LLM_TEST_DIR=/tmp/vlk-models go test -tags viperllm -count=1 -run TestNativeEngineLive -v .

Downloads Qwen3-0.6B-4bit and Qwen3-Reranker-0.6B-mxfp8 (the pack) there if missing. `go test -tags viperllm` finds the dylib via an rpath
to llmkit/dist.
