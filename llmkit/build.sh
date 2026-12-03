#!/bin/sh
# Builds libViperLLMBridge.dylib (swift build) and the Metal shader library (xcodebuild: SwiftPM alone does not
# compile mlx's .metal files) into llmkit/dist. Put both next to the viper-cli binary.
set -e
cd "$(dirname "$0")"
nice -n 10 swift build -c release
nice -n 10 xcodebuild -scheme ViperLLMBridge -destination 'platform=macOS' -configuration Release \
  -derivedDataPath .build-xc -skipPackagePluginValidation -skipMacroValidation build >/dev/null
mkdir -p dist
cp .build/release/libViperLLMBridge.dylib dist/
cp .build-xc/Build/Products/Release/mlx-swift_Cmlx.bundle/Contents/Resources/default.metallib dist/mlx.metallib
ls -l dist
