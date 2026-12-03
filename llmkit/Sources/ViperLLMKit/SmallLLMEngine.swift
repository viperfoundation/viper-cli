//
//  SmallLLMEngine.swift
//  ViperLLMKit
//
//  A blocking, one-turn-at-a-time chat engine over a local MLX model folder
//  (config.json, model.safetensors, tokenizer files), shaped like Edge0's
//  engine so the app can treat both the same way. Every call blocks its
//  thread: the app calls it from one serial background queue, never from the
//  main thread or Swift's cooperative pool.
//

import Foundation
import MLX
import MLXLLM
import MLXLMCommon
import Tokenizers

public enum SmallLLMError: Error, LocalizedError {
    case emptyPrompt
    public var errorDescription: String? {
        switch self {
        case .emptyPrompt: return "Message cannot be empty"
        }
    }
}

/// One answer and what it cost.
public struct SmallLLMReply: Sendable {
    public var text = ""
    public var promptTokens: Int?
    public var generatedTokens: Int?
    public var promptTime: TimeInterval?
    public var generateTime: TimeInterval?
    public var timeToFirstToken: TimeInterval?
    public var stopReason: String?
    public var peakMemoryBytes: Int?
    /// Tool calls the model made (empty unless the engine has tools): parsed, never run.
    public var toolCalls: [AIToolCall] = []
}

/// MLX's allocator counters (the unified memory the model uses), for the AI
/// tab's debug line. Process-wide: both engines share one MLX.
public enum MLXMemoryStats {
    public static func resetPeak() { Memory.peakMemory = 0 }
    public static var peak: Int { Memory.peakMemory }
    public static var active: Int { Memory.activeMemory }
    public static var cache: Int { Memory.cacheMemory }
}

public final class SmallLLMEngine: @unchecked Sendable {
    private let container: ModelContainer
    private let parameters: GenerateParameters
    /// The system message every conversation starts with.
    /// Read by reset(): a new conversation can start with other instructions.
    public var instructions: String?
    /// Tool schemas for the chat template (OpenAI function format), or nil: then no template sees a tool
    /// and every prompt is the one a tool-less engine always built. Set once, before the first reply.
    public var tools: [[String: any Sendable]]?
    private var session: ChatSession
    /// The conversation so far, question and answer per turn, with the
    /// reasoning taken out. Every turn starts a fresh ChatSession from it.
    ///
    /// Why not one KV-cached session (the engine until 325): mlx-swift-lm's
    /// cached path templates [system, user] on EVERY turn and appends it to the
    /// cache, so the system prompt sat between every pair of turns, and each
    /// answer's <think> block stayed in the context — a shape Qwen3's own
    /// template never produces. On Qwen3 1.7B that made turns repeat an earlier
    /// answer word for word ("Хорошо, как у тебя?" three times, 325; reproduced
    /// on the Mac: viper-lab/cases/ai-repeat-loop). Replaying the history goes
    /// through the model's template, which is what it was trained on. The cost
    /// is the history's prefill on every turn instead of only the new message.
    private var history: [Chat.Message] = []
    /// What of a user turn the history keeps (the app drops the turn's knowledge section); nil keeps it whole.
    public var historyFilter: ((String) -> String)?

    /// Sampling for a plain answer: lower than Qwen3's chat default (0.7),
    /// so facts are guessed less. With thinking, Qwen3's own thinking-mode
    /// settings — greedy-ish sampling makes its reasoning loop.
    public static let answerSampling: (temperature: Float, topP: Float) = (0.4, 0.9)
    public static let thinkingSampling: (temperature: Float, topP: Float) = (0.6, 0.95)
    /// Greedy decoding without a repetition penalty (Qwen Pack Light's retell, as langchain-gpt app06.py runs it).
    public var greedy = false

    /// gpt-oss answers in OpenAI's Harmony format: it always reasons first (an
    /// analysis channel), then answers (a final channel), with special tokens
    /// between. Read from config.json's model_type at load.
    public let speaksHarmony: Bool
    /// Harmony models reason even with Think off; this much is added to the
    /// answer's budget so the analysis does not eat the answer.
    public static let harmonyReasoningTokens = 600

    /// Loads the model. Blocking.
    public init(directory: URL, instructions: String? = nil, maxTokens: Int = 400,
                cacheLimitBytes: Int = 128 * 1024 * 1024,
                progress: (String) -> Void = { _ in }) throws {
        Memory.cacheLimit = cacheLimitBytes
        progress("Loading model…")
        speaksHarmony = Self.modelType(in: directory) == "gpt_oss"
        let loaded = try Self.blocking {
            try await LLMModelFactory.shared.loadContainer(from: directory, using: TransformersTokenizerLoader())
        }
        container = loaded
        self.instructions = instructions
        parameters = GenerateParameters(maxTokens: maxTokens, temperature: Self.answerSampling.temperature,
                                        topP: Self.answerSampling.topP, repetitionPenalty: 1.1)
        session = ChatSession(loaded, instructions: instructions, generateParameters: parameters,
                              additionalContext: Self.templateContext(thinking: false))
        progress("Model ready")
    }

    /// Blocking. `onText` gets the whole reply so far after every chunk;
    /// generation stops at the next chunk once `shouldContinue` is false.
    /// `thinking`: Qwen3 reasons first, inside a <think> block (the app hides it).
    /// `asToolResult`: `prompt` is the result of the tool call the last answer made, not a user message.
    public func reply(to prompt: String, asToolResult: Bool = false, maxTokens: Int? = nil, thinking: Bool = false,
                      onText: @escaping (String) -> Void,
                      shouldContinue: @escaping () -> Bool) throws -> SmallLLMReply {
        let trimmed = prompt.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { throw SmallLLMError.emptyPrompt }
        // This answer's settings; the next answer sets its own.
        let sampling = thinking ? Self.thinkingSampling : Self.answerSampling
        self.session.generateParameters.maxTokens = (maxTokens ?? parameters.maxTokens ?? 400)
            + (speaksHarmony ? Self.harmonyReasoningTokens : 0)
        self.session.generateParameters.temperature = sampling.temperature
        self.session.generateParameters.topP = sampling.topP
        if greedy {
            self.session.generateParameters.temperature = 0
            self.session.generateParameters.topP = 1
            self.session.generateParameters.repetitionPenalty = nil
        }
        self.session = ChatSession(container, instructions: instructions, history: history,
                                   generateParameters: self.session.generateParameters,
                                   additionalContext: Self.templateContext(thinking: thinking), tools: tools)
        // ChatSession is not Sendable; it is only ever used from this one
        // blocked caller at a time (the app's serial engine queue).
        nonisolated(unsafe) let session = self.session
        let harmony = speaksHarmony
        let withTools = tools != nil
        // What the screen gets: tool-call markup out (only with tools), Harmony as <think>.
        let shown: @Sendable (String) -> String = { raw in
            var t = raw
            if withTools { t = AIToolCallParser.parse(t).text }
            return harmony ? Self.harmonyAsThink(t) : t
        }
        nonisolated(unsafe) let onText: (String) -> Void = (harmony || withTools) ? { onText(shown($0)) } : onText
        nonisolated(unsafe) let shouldContinue = shouldContinue
        MLXMemoryStats.resetPeak()
        let started = Date()
        let reply = try Self.blocking {
            var reply = SmallLLMReply()
            var libraryCalls: [AIToolCall] = []
            for try await item in session.streamDetails(to: trimmed, role: asToolResult ? .tool : .user) {
                switch item {
                case .chunk(let chunk):
                    if reply.timeToFirstToken == nil {
                        reply.timeToFirstToken = Date().timeIntervalSince(started)
                    }
                    reply.text += chunk
                    onText(reply.text)
                case .toolCall(let call):
                    // The library's own parser took a call out of the text (Qwen's XML form).
                    libraryCalls.append(AIToolCall(name: call.function.name, arguments: call.function.arguments.mapValues { v in
                        if case .string(let s) = v { return s }
                        return "\(v.anyValue)"
                    }))
                case .info(let info):
                    reply.promptTokens = info.promptTokenCount
                    reply.generatedTokens = info.generationTokenCount
                    reply.promptTime = info.promptTime
                    reply.generateTime = info.generateTime
                    reply.stopReason = "\(info.stopReason)"
                default:
                    break
                }
                if !shouldContinue() { reply.stopReason = "stopped"; break }
            }
            reply.peakMemoryBytes = MLXMemoryStats.peak
            if withTools { reply.toolCalls = libraryCalls + AIToolCallParser.parse(reply.text).calls }
            reply.text = shown(reply.text)
            return reply
        }
        history.append(asToolResult ? .tool(trimmed) : .user(historyFilter?(trimmed) ?? trimmed))
        history.append(.assistant(Self.withoutReasoning(reply.text),
                                  toolCalls: reply.toolCalls.isEmpty ? nil
                                  : reply.toolCalls.map { ToolCall(function: .init(name: $0.name, arguments: $0.arguments)) }))
        return reply
    }

    /// viper-cli addition: replace the conversation with (role, content) turns, user/assistant only.
    public func setConversation(instructions: String?, turns: [(role: String, content: String)]) {
        reset()
        self.instructions = instructions
        history = turns.map { $0.role == "assistant" ? Chat.Message.assistant($0.content) : Chat.Message.user($0.content) }
    }

    /// Forget the conversation.
    public func reset() {
        history = []
        session = ChatSession(container, instructions: instructions, generateParameters: parameters,
                              additionalContext: Self.templateContext(thinking: false), tools: tools)
    }

    /// What every chat template gets: Qwen3's `enable_thinking`, and gpt-oss's
    /// `reasoning_effort` (low for a plain answer, medium with Think). A
    /// template ignores the keys it does not use.
    static func templateContext(thinking: Bool) -> [String: any Sendable] {
        ["enable_thinking": thinking, "reasoning_effort": thinking ? "medium" : "low"]
    }

    static func modelType(in directory: URL) -> String? {
        guard let data = try? Data(contentsOf: directory.appendingPathComponent("config.json")),
              let json = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else { return nil }
        return json["model_type"] as? String
    }

    /// A Harmony reply (decoded with its special tokens) in the shape the app
    /// already handles: the analysis channel becomes a <think> block (left open
    /// while it is still being written), the final channel becomes the answer,
    /// and every other special token is dropped. Text without Harmony tokens
    /// comes back unchanged.
    public static func harmonyAsThink(_ raw: String) -> String {
        guard raw.contains("<|channel|>") || raw.contains("<|message|>") else { return raw }
        var out = ""
        var rest = Substring(raw)
        // Text before the first channel (normally nothing) is kept as answer.
        if let first = rest.range(of: "<|channel|>") {
            out += Self.withoutHarmonyTokens(String(rest[..<first.lowerBound]))
            rest = rest[first.upperBound...]
        } else {
            return Self.withoutHarmonyTokens(raw)
        }
        while true {
            // "<channel name>[ to=…][<|constrain|>…]<|message|>content<|end|>|<|return|>|<|call|>|<|start|>…"
            let header: Substring
            var body: Substring = ""
            var closed = false
            if let msg = rest.range(of: "<|message|>") {
                header = rest[..<msg.lowerBound]
                let after = rest[msg.upperBound...]
                let ends = ["<|end|>", "<|return|>", "<|call|>", "<|start|>", "<|channel|>"]
                let stop = ends.compactMap { after.range(of: $0)?.lowerBound }.min()
                body = stop.map { after[..<$0] } ?? after
                closed = stop != nil
                rest = stop.map { after[$0...] } ?? ""
            } else {
                break  // a header still being written: nothing to show yet
            }
            let channel = header.split(whereSeparator: { $0 == " " || $0 == "<" }).first.map(String.init) ?? ""
            let text = String(body)
            if channel == "analysis" {
                out += "<think>" + text + (closed ? "</think>" : "")
            } else {
                out += text
            }
            guard let next = rest.range(of: "<|channel|>") else { break }
            rest = rest[next.upperBound...]
        }
        return out
    }

    private static func withoutHarmonyTokens(_ s: String) -> String {
        s.replacingOccurrences(of: #"<\|[a-z_]+\|>"#, with: "", options: .regularExpression)
    }

    /// An answer as it goes back into the history: the <think> block out,
    /// also one an answer was cut inside (no closing tag).
    public static func withoutReasoning(_ text: String) -> String {
        var t = text
        while let open = t.range(of: "<think>") {
            if let close = t.range(of: "</think>", range: open.upperBound..<t.endIndex) {
                t.removeSubrange(open.lowerBound..<close.upperBound)
            } else {
                t.removeSubrange(open.lowerBound..<t.endIndex)
            }
        }
        return t.replacingOccurrences(of: "</think>", with: "").trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// Runs async work to completion on the calling (non-cooperative) thread.
    static func blocking<T>(_ work: @escaping @Sendable () async throws -> T) throws -> T {
        nonisolated(unsafe) var result: Result<T, Error>?
        let done = DispatchSemaphore(value: 0)
        Task.detached {
            do { result = .success(try await work()) } catch { result = .failure(error) }
            done.signal()
        }
        done.wait()
        return try result!.get()
    }
}

/// swift-transformers' tokenizer behind mlx-swift-lm's protocol (what the
/// MLXHuggingFace macro would generate, written out to avoid swift-syntax).
struct TransformersTokenizerLoader: MLXLMCommon.TokenizerLoader {
    func load(from directory: URL) async throws -> any MLXLMCommon.Tokenizer {
        TokenizerBridge(try await AutoTokenizer.from(modelFolder: directory))
    }
}

struct TokenizerBridge: MLXLMCommon.Tokenizer {
    private let upstream: any Tokenizers.Tokenizer

    init(_ upstream: any Tokenizers.Tokenizer) { self.upstream = upstream }

    func encode(text: String, addSpecialTokens: Bool) -> [Int] {
        upstream.encode(text: text, addSpecialTokens: addSpecialTokens)
    }

    func decode(tokenIds: [Int], skipSpecialTokens: Bool) -> String {
        upstream.decode(tokens: tokenIds, skipSpecialTokens: skipSpecialTokens)
    }

    func convertTokenToId(_ token: String) -> Int? { upstream.convertTokenToId(token) }
    func convertIdToToken(_ id: Int) -> String? { upstream.convertIdToToken(id) }

    var bosToken: String? { upstream.bosToken }
    var eosToken: String? { upstream.eosToken }
    var unknownToken: String? { upstream.unknownToken }

    func applyChatTemplate(messages: [[String: any Sendable]], tools: [[String: any Sendable]]?,
                           additionalContext: [String: any Sendable]?) throws -> [Int] {
        do {
            return try upstream.applyChatTemplate(messages: messages, tools: tools,
                                                  additionalContext: additionalContext)
        } catch Tokenizers.TokenizerError.missingChatTemplate {
            throw MLXLMCommon.TokenizerError.missingChatTemplate
        }
    }
}
