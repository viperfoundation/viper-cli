// swift-tools-version: 6.1
// Copy of the app's ViperLLMKit (same pins) + a C-ABI bridge for viper-cli.
import PackageDescription

let package = Package(
    name: "ViperLLMBridge",
    platforms: [.macOS(.v14)],
    products: [
        .library(name: "ViperLLMBridge", type: .dynamic, targets: ["ViperLLMBridge"]),
    ],
    dependencies: [
        .package(url: "https://github.com/ml-explore/mlx-swift-lm", exact: "3.31.4"),
        .package(url: "https://github.com/huggingface/swift-transformers", exact: "1.3.4"),
        .package(url: "https://github.com/argmaxinc/WhisperKit", exact: "1.1.1"),
    ],
    targets: [
        .target(
            name: "ViperLLMKit",
            dependencies: [
                .product(name: "MLXLLM", package: "mlx-swift-lm"),
                .product(name: "MLXLMCommon", package: "mlx-swift-lm"),
                .product(name: "Tokenizers", package: "swift-transformers"),
            ]
        ),
        .target(name: "ViperLLMBridge", dependencies: ["ViperLLMKit", .product(name: "WhisperKit", package: "WhisperKit")]),
    ]
)
