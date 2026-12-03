//
//  AIToolCallParser.swift
//  ViperLLMKit
//
//  Reads a model's tool calls out of its raw reply. A call is only ever PARSED
//  here, never run: the app turns it into a draft the user must confirm.
//
//  Three shapes, all seen on real models:
//   - Qwen3.5 / BotPsy: <tool_call><function=NAME><parameter=ARG>VALUE</parameter>…</function></tool_call>
//   - the same wrapper with JSON inside: <tool_call>{"name":…,"arguments":{…}}</tool_call>
//   - gpt-oss (Harmony): <|channel|>commentary to=functions.NAME <|constrain|>json<|message|>{…}<|call|>
//  Text that is not a call comes back unchanged and in order; a call that does not
//  parse (cut off, broken JSON) is dropped from the text and not returned.
//

import Foundation

public struct AIToolCall: Equatable, Sendable {
    public var name: String
    /// Every argument as text: the tools take strings only.
    public var arguments: [String: String]

    public init(name: String, arguments: [String: String]) {
        self.name = name
        self.arguments = arguments
    }
}

public enum AIToolCallParser {
    /// `calls` in order of appearance; `text` is `raw` without the call markup.
    public static func parse(_ raw: String) -> (calls: [AIToolCall], text: String) {
        var calls: [AIToolCall] = []
        var text = raw
        text = strip(text, from: harmony, calls: &calls) { m, s in harmonyCall(m, in: s) }
        text = strip(text, from: tagged, calls: &calls) { m, s in taggedCall(m, in: s) }
        return (calls, text)
    }

    // MARK: Qwen

    // The wrapper, closed or (a reply cut at its end, or a model that forgot the tag) open to the end.
    private static let tagged = try! NSRegularExpression(pattern: #"<tool_call>(.*?)(?:</tool_call>|\z)"#,
                                                         options: [.dotMatchesLineSeparators])
    private static let function = try! NSRegularExpression(pattern: #"<function=([\w.\-]+)>(.*?)</function>"#,
                                                           options: [.dotMatchesLineSeparators])
    private static let parameter = try! NSRegularExpression(pattern: #"<parameter=(\w+)>\s*(.*?)\s*</parameter>"#,
                                                            options: [.dotMatchesLineSeparators])

    private static func taggedCall(_ m: NSTextCheckingResult, in s: String) -> AIToolCall? {
        let inner = String(s[Range(m.range(at: 1), in: s)!])
        if let f = function.firstMatch(in: inner, range: NSRange(inner.startIndex..., in: inner)) {
            let name = String(inner[Range(f.range(at: 1), in: inner)!])
            let body = String(inner[Range(f.range(at: 2), in: inner)!])
            var args: [String: String] = [:]
            for p in parameter.matches(in: body, range: NSRange(body.startIndex..., in: body)) {
                args[String(body[Range(p.range(at: 1), in: body)!])] = String(body[Range(p.range(at: 2), in: body)!])
            }
            return AIToolCall(name: bare(name), arguments: args)
        }
        guard let obj = jsonObject(inner), let name = obj["name"] as? String else { return nil }
        return AIToolCall(name: bare(name), arguments: strings(obj["arguments"] as? [String: Any] ?? obj["parameters"] as? [String: Any] ?? [:]))
    }

    // MARK: Harmony

    // A call is a commentary message addressed "to=functions.NAME" (in the header, or just before the channel
    // token) and runs to <|call|> (or the end of the reply while it is still being written).
    private static let harmony = try! NSRegularExpression(
        pattern: #"(?:<\|start\|>assistant)?(?:\s*to=([\w.\-]+))?<\|channel\|>commentary([^<]*)(?:<\|constrain\|>[^<]*)?<\|message\|>(.*?)(?:<\|call\|>|<\|end\|>|<\|return\|>|\z)"#,
        options: [.dotMatchesLineSeparators])

    private static func harmonyCall(_ m: NSTextCheckingResult, in s: String) -> AIToolCall? {
        func group(_ i: Int) -> String? { Range(m.range(at: i), in: s).map { String(s[$0]) } }
        let header = group(2) ?? ""
        let recipient = group(1) ?? header.range(of: #"to=([\w.\-]+)"#, options: .regularExpression)
            .map { String(header[$0].dropFirst(3)) }
        // A commentary message with no recipient is the model talking, not calling.
        guard let recipient, let body = group(3), let obj = jsonObject(body) else { return nil }
        return AIToolCall(name: bare(recipient), arguments: strings(obj))
    }

    // MARK: Helpers

    /// Removes every match of `re` from `text`, adding the calls it could read.
    private static func strip(_ text: String, from re: NSRegularExpression, calls: inout [AIToolCall],
                              read: (NSTextCheckingResult, String) -> AIToolCall?) -> String {
        let matches = re.matches(in: text, range: NSRange(text.startIndex..., in: text))
        // A Harmony commentary message with no recipient is plain text, not markup.
        var out = text
        for m in matches.reversed() {
            let call = read(m, text)
            if re === harmony && call == nil && isPlainCommentary(m, in: text) { continue }
            if let call { calls.insert(call, at: 0) }
            out.removeSubrange(Range(m.range, in: out)!)
        }
        return out
    }

    private static func isPlainCommentary(_ m: NSTextCheckingResult, in s: String) -> Bool {
        let whole = String(s[Range(m.range, in: s)!])
        return !whole.contains("to=")
    }

    private static func bare(_ name: String) -> String {
        name.split(separator: ".").last.map(String.init) ?? name
    }

    private static func jsonObject(_ text: String) -> [String: Any]? {
        let t = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let data = t.data(using: .utf8) else { return nil }
        return (try? JSONSerialization.jsonObject(with: data)) as? [String: Any]
    }

    private static func strings(_ o: [String: Any]) -> [String: String] {
        var out: [String: String] = [:]
        for (k, v) in o {
            switch v {
            case let s as String: out[k] = s
            case is NSNull: continue
            case let n as NSNumber: out[k] = n.stringValue
            default:
                if let d = try? JSONSerialization.data(withJSONObject: v, options: [.fragmentsAllowed]),
                   let s = String(data: d, encoding: .utf8) { out[k] = s }
            }
        }
        return out
    }
}
