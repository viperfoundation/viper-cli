// C-ABI over ViperLLMKit for viper-cli (cgo). See include/viperllm.h.
import Foundation
import ViperLLMKit

private final class Box { let obj: AnyObject; init(_ o: AnyObject) { obj = o } }

private func setErr(_ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?, _ msg: String) {
    err?.pointee = strdup(msg)
}

private func engine(_ h: UnsafeMutableRawPointer?) -> SmallLLMEngine? {
    h.flatMap { Unmanaged<Box>.fromOpaque($0).takeUnretainedValue().obj as? SmallLLMEngine }
}

@_cdecl("vlk_gen_load")
public func vlk_gen_load(_ dir: UnsafePointer<CChar>?, _ maxTokens: Int32, _ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?) -> UnsafeMutableRawPointer? {
    do {
        let e = try SmallLLMEngine(directory: URL(fileURLWithPath: String(cString: dir!)), maxTokens: Int(maxTokens))
        return Unmanaged.passRetained(Box(e)).toOpaque()
    } catch { setErr(err, "\(error)"); return nil }
}

private func run(_ e: SmallLLMEngine, _ prompt: String, _ maxTokens: Int32, _ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?) -> UnsafeMutablePointer<CChar>? {
    do {
        let r = try e.reply(to: prompt, maxTokens: maxTokens > 0 ? Int(maxTokens) : nil, onText: { _ in }, shouldContinue: { true })
        return strdup(SmallLLMEngine.withoutReasoning(r.text))
    } catch { setErr(err, "\(error)"); return nil }
}

@_cdecl("vlk_gen_chat")
public func vlk_gen_chat(_ h: UnsafeMutableRawPointer?, _ system: UnsafePointer<CChar>?, _ user: UnsafePointer<CChar>?, _ maxTokens: Int32, _ greedy: Int32, _ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?) -> UnsafeMutablePointer<CChar>? {
    guard let e = engine(h) else { setErr(err, "bad handle"); return nil }
    let sys = system.map { String(cString: $0) }
    e.setConversation(instructions: (sys?.isEmpty ?? true) ? nil : sys, turns: [])
    e.greedy = greedy != 0
    return run(e, String(cString: user!), maxTokens, err)
}

@_cdecl("vlk_gen_chat_json")
public func vlk_gen_chat_json(_ h: UnsafeMutableRawPointer?, _ json: UnsafePointer<CChar>?, _ maxTokens: Int32, _ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?) -> UnsafeMutablePointer<CChar>? {
    guard let e = engine(h) else { setErr(err, "bad handle"); return nil }
    guard let msgs = try? JSONSerialization.jsonObject(with: Data(String(cString: json!).utf8)) as? [[String: Any]] else {
        setErr(err, "messages must be a JSON array of {role,content}"); return nil
    }
    var system: [String] = [], turns: [(role: String, content: String)] = []
    for m in msgs {
        let role = m["role"] as? String ?? "user", content = m["content"] as? String ?? ""
        if role == "system" { system.append(content) } else { turns.append((role, content)) }
    }
    guard let last = turns.popLast(), last.role == "user" else { setErr(err, "last message must be from the user"); return nil }
    e.setConversation(instructions: system.isEmpty ? nil : system.joined(separator: "\n"), turns: turns)
    e.greedy = false
    return run(e, last.content, maxTokens, err)
}

@_cdecl("vlk_rr_load")
public func vlk_rr_load(_ dir: UnsafePointer<CChar>?, _ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?) -> UnsafeMutableRawPointer? {
    do {
        let r = try QwenReranker(directory: URL(fileURLWithPath: String(cString: dir!)))
        return Unmanaged.passRetained(Box(r)).toOpaque()
    } catch { setErr(err, "\(error)"); return nil }
}

@_cdecl("vlk_rr_score")
public func vlk_rr_score(_ h: UnsafeMutableRawPointer?, _ prompt: UnsafePointer<CChar>?, _ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?) -> Double {
    guard let h, let r = Unmanaged<Box>.fromOpaque(h).takeUnretainedValue().obj as? QwenReranker else { setErr(err, "bad handle"); return .nan }
    do { return try r.yesProbability(String(cString: prompt!)) } catch { setErr(err, "\(error)"); return .nan }
}

@_cdecl("vlk_close")
public func vlk_close(_ h: UnsafeMutableRawPointer?) { if let h { Unmanaged<Box>.fromOpaque(h).release() } }

@_cdecl("vlk_free")
public func vlk_free(_ s: UnsafeMutablePointer<CChar>?) { free(s) }
