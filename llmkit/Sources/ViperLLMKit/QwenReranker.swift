//
//  QwenReranker.swift
//  ViperLLMKit
//
//  Qwen3-Reranker read the way it is meant to be: one forward pass over the
//  whole prompt, then softmax over the "no"/"yes" logits at the last position
//  (langchain-gpt app06.py `rr_score`). The checkpoint is a Qwen3ForCausalLM,
//  so mlx-swift-lm's Qwen3 loader opens it. The prompt is built by the app.
//  Blocking, like SmallLLMEngine: call it from one serial background queue.
//

import Foundation
import MLX
import MLXLLM
import MLXLMCommon

public final class QwenReranker: @unchecked Sendable {
    private let container: ModelContainer
    private let yes: Int
    private let no: Int

    public enum Failure: Error, LocalizedError {
        case noYesNoTokens
        public var errorDescription: String? { "The reranker's tokenizer has no \"yes\"/\"no\" tokens." }
    }

    /// Loads the model. Blocking.
    public init(directory: URL) throws {
        let loaded = try SmallLLMEngine.blocking {
            try await LLMModelFactory.shared.loadContainer(from: directory, using: TransformersTokenizerLoader())
        }
        let ids = try SmallLLMEngine.blocking {
            await loaded.perform { ctx in (ctx.tokenizer.convertTokenToId("yes"), ctx.tokenizer.convertTokenToId("no")) }
        }
        guard let y = ids.0, let n = ids.1 else { throw Failure.noYesNoTokens }
        container = loaded
        yes = y
        no = n
    }

    /// P("yes") for a full reranker prompt, 0...1.
    public func yesProbability(_ prompt: String) throws -> Double {
        let (yes, no) = (self.yes, self.no)
        return try SmallLLMEngine.blocking { [container] in
            await container.perform { ctx in
                let ids = ctx.tokenizer.encode(text: prompt, addSpecialTokens: false).map(Int32.init)
                let logits = ctx.model(MLXArray(ids).expandedDimensions(axis: 0), cache: nil)
                let last = logits[0, -1]
                let pair = softmax(stacked([last[no], last[yes]]).asType(.float32))
                return Double(pair[1].item(Float.self))
            }
        }
    }
}
