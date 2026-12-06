// Voice for viper-cli's AI Chat: the microphone through AVAudioEngine, Whisper large-v3 turbo through WhisperKit
// (argmaxinc, MIT; CoreML on the Neural Engine, so it does not take the GPU from the chat model). The same model and
// end-of-phrase rule as the app's orb (Viper/AIOrbWhisper.swift). Audio never leaves the Mac. See include/viperllm.h.
@preconcurrency import AVFoundation
import CoreMedia
import Foundation
@preconcurrency import WhisperKit

private final class VoiceBox: @unchecked Sendable { let kit: WhisperKit; init(_ k: WhisperKit) { kit = k } }

private func setVoiceErr(_ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?, _ msg: String) {
    err?.pointee = strdup(msg)
}

private final class Out<T>: @unchecked Sendable { var r: Result<T, Error>?; init() {} }

/// Runs async work to completion from a C caller's thread.
private func blocking<T: Sendable>(_ work: @escaping @Sendable () async throws -> T) throws -> T {
    let out = Out<T>(), done = DispatchSemaphore(value: 0)
    Task.detached(priority: .userInitiated) {
        do { out.r = .success(try await work()) } catch { out.r = .failure(error) }
        done.signal()
    }
    done.wait()
    return try out.r!.get()
}

@_cdecl("vlk_whisper_load")
public func vlk_whisper_load(_ modelDir: UnsafePointer<CChar>?, _ tokenizerDir: UnsafePointer<CChar>?,
                             _ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?) -> UnsafeMutableRawPointer? {
    let model = String(cString: modelDir!), tok = String(cString: tokenizerDir!)
    do {
        let kit = try blocking {
            try await WhisperKit(WhisperKitConfig(modelFolder: model, tokenizerFolder: URL(fileURLWithPath: tok),
                                                  verbose: false, logLevel: .error, prewarm: true, load: true, download: false))
        }
        return Unmanaged.passRetained(VoiceBox(kit)).toOpaque()
    } catch { setVoiceErr(err, "\(error)"); return nil }
}

@_cdecl("vlk_whisper_close")
public func vlk_whisper_close(_ h: UnsafeMutableRawPointer?) { if let h { Unmanaged<VoiceBox>.fromOpaque(h).release() } }

// MARK: - End of a phrase (the app's AIOrbUtterance)

struct Utterance {
    static let silence = 1.2, idle = 8.0, longest = 30.0
    static let floorMin: Float = 0.008
    enum Step: Equatable { case go, end(spoke: Bool) }
    private(set) var spoke = false
    private var elapsed = 0.0, quiet = 0.0
    private var noise: Float?

    mutating func feed(rms: Float, seconds: Double) -> Step {
        elapsed += seconds
        if elapsed <= 0.3 { noise = max(noise ?? 0, rms); return .go }
        let threshold = max(Self.floorMin, min((noise ?? 0) * 3, 0.03))
        if rms > threshold { spoke = true; quiet = 0 } else { quiet += seconds }
        if spoke && quiet >= Self.silence { return .end(spoke: true) }
        if !spoke && elapsed >= Self.idle { return .end(spoke: false) }
        if elapsed >= Self.longest { return .end(spoke: spoke) }
        return .go
    }

    static func rms(_ s: [Float]) -> Float {
        guard !s.isEmpty else { return 0 }
        return (s.reduce(0) { $0 + $1 * $1 } / Float(s.count)).squareRoot()
    }
}

// MARK: - Listening

/// One phrase at a time. stop() ends it now (transcribe what was said), cancel() drops it.
private final class Listener: @unchecked Sendable {
    static let shared = Listener()
    private let lock = NSLock()
    private var samples: [Float] = []
    private var utterance = Utterance()
    private var ended: DispatchSemaphore?
    private var cancelled = false
    private(set) var level: Float = 0

    func record() throws -> [Float]? {
        guard Self.micAllowed() else { throw NSError(domain: "voice", code: 1, userInfo: [NSLocalizedDescriptionKey:
            "microphone access denied: System Settings > Privacy & Security > Microphone, allow your terminal"]) }
        let engine = AVAudioEngine()
        let input = engine.inputNode
        let format = input.outputFormat(forBus: 0)
        guard format.sampleRate > 0, format.channelCount > 0,
              let target = AVAudioFormat(commonFormat: .pcmFormatFloat32, sampleRate: 16_000, channels: 1, interleaved: false),
              let converter = AVAudioConverter(from: format, to: target) else {
            throw NSError(domain: "voice", code: 2, userInfo: [NSLocalizedDescriptionKey: "no microphone input"])
        }
        let ended = DispatchSemaphore(value: 0)
        lock.withLock { samples = []; utterance = Utterance(); cancelled = false; level = 0; self.ended = ended }
        input.installTap(onBus: 0, bufferSize: 1600, format: format) { [self] buffer, _ in
            let chunk = Self.resample(buffer, converter, target)
            guard !chunk.isEmpty else { return }
            let r = Utterance.rms(chunk)
            lock.withLock {
                guard self.ended != nil else { return }
                samples += chunk
                level = r
                if case .end = utterance.feed(rms: r, seconds: Double(chunk.count) / 16_000) { finishLocked() }
            }
        }
        engine.prepare()
        try engine.start()
        ended.wait()
        input.removeTap(onBus: 0)
        engine.stop()
        return lock.withLock { () -> [Float]? in
            level = 0
            return cancelled || !utterance.spoke ? (cancelled ? nil : []) : samples
        }
    }

    private func finishLocked() { ended?.signal(); ended = nil }
    func stop() { lock.withLock { finishLocked() } }
    func cancel() { lock.withLock { cancelled = true; finishLocked() } }
    var currentLevel: Float { lock.withLock { level } }

    fileprivate static func micAllowed() -> Bool {
        switch AVCaptureDevice.authorizationStatus(for: .audio) {
        case .authorized: return true
        case .notDetermined:
            let s = DispatchSemaphore(value: 0)
            final class Ok: @unchecked Sendable { var v = false }
            let ok = Ok()
            AVCaptureDevice.requestAccess(for: .audio) { ok.v = $0; s.signal() }
            s.wait()
            return ok.v
        default: return false
        }
    }

    private static func resample(_ buffer: AVAudioPCMBuffer, _ converter: AVAudioConverter, _ target: AVAudioFormat) -> [Float] {
        let capacity = AVAudioFrameCount((Double(buffer.frameLength) * target.sampleRate / buffer.format.sampleRate).rounded(.up)) + 64
        guard let out = AVAudioPCMBuffer(pcmFormat: target, frameCapacity: capacity) else { return [] }
        var supplied = false
        var error: NSError?
        converter.convert(to: out, error: &error) { _, status in
            if supplied { status.pointee = .noDataNow; return nil }
            supplied = true
            status.pointee = .haveData
            return buffer
        }
        guard error == nil, let ch = out.floatChannelData?[0] else { return [] }
        return Array(UnsafeBufferPointer(start: ch, count: Int(out.frameLength)))
    }
}

/// Records one phrase and transcribes it. "" when nothing was said; NULL with err "cancelled" after vlk_listen_cancel.
@_cdecl("vlk_listen")
public func vlk_listen(_ h: UnsafeMutableRawPointer?, _ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?) -> UnsafeMutablePointer<CChar>? {
    guard let h else { setVoiceErr(err, "bad handle"); return nil }
    let box = Unmanaged<VoiceBox>.fromOpaque(h).takeUnretainedValue()
    do {
        guard let audio = try Listener.shared.record() else { setVoiceErr(err, "cancelled"); return nil }
        if audio.isEmpty { return strdup("") }
        let options = DecodingOptions(task: .transcribe, language: nil, temperature: 0, usePrefillPrompt: false,
                                      detectLanguage: true, skipSpecialTokens: true, withoutTimestamps: true)
        let text = try blocking { try await box.kit.transcribe(audioArray: audio, decodeOptions: options) }
            .map(\.text).joined(separator: " ").trimmingCharacters(in: .whitespacesAndNewlines)
        return strdup(text)
    } catch { setVoiceErr(err, "\(error.localizedDescription)"); return nil }
}

@_cdecl("vlk_listen_stop")
public func vlk_listen_stop() { Listener.shared.stop() }

@_cdecl("vlk_listen_cancel")
public func vlk_listen_cancel() { Listener.shared.cancel() }

/// The microphone's loudness now (RMS of the last chunk, 0 when not listening): the orb pulses with it.
@_cdecl("vlk_mic_level")
public func vlk_mic_level() -> Float { Listener.shared.currentLevel }

// MARK: - Files and voice messages (viper-cli /play, /transcribe, /voice)

/// An audio file (m4a, or the audio track of an mp4) as 16 kHz mono floats, the format Whisper takes.
private func decodeAudio16k(_ path: String) throws -> [Float] {
    let asset = AVURLAsset(url: URL(fileURLWithPath: path))
    guard let track = asset.tracks(withMediaType: .audio).first else {
        throw NSError(domain: "voice", code: 3, userInfo: [NSLocalizedDescriptionKey: "no audio in this file"])
    }
    let reader = try AVAssetReader(asset: asset)
    let out = AVAssetReaderTrackOutput(track: track, outputSettings: [
        AVFormatIDKey: kAudioFormatLinearPCM, AVSampleRateKey: 16_000, AVNumberOfChannelsKey: 1,
        AVLinearPCMBitDepthKey: 32, AVLinearPCMIsFloatKey: true, AVLinearPCMIsBigEndianKey: false,
        AVLinearPCMIsNonInterleaved: false])
    reader.add(out)
    guard reader.startReading() else {
        throw reader.error ?? NSError(domain: "voice", code: 4, userInfo: [NSLocalizedDescriptionKey: "cannot read this audio"])
    }
    var samples: [Float] = []
    while let sb = out.copyNextSampleBuffer() {
        guard let block = CMSampleBufferGetDataBuffer(sb) else { continue }
        let n = CMBlockBufferGetDataLength(block) / MemoryLayout<Float>.size
        var chunk = [Float](repeating: 0, count: n)
        chunk.withUnsafeMutableBytes { _ = CMBlockBufferCopyDataBytes(block, atOffset: 0, dataLength: n * MemoryLayout<Float>.size, destination: $0.baseAddress!) }
        samples += chunk
    }
    if reader.status == .failed { throw reader.error ?? NSError(domain: "voice", code: 4, userInfo: nil) }
    return samples
}

/// Seconds of audio in a file, decoded the way vlk_transcribe_file decodes it; -1 + err on failure.
@_cdecl("vlk_audio_seconds")
public func vlk_audio_seconds(_ path: UnsafePointer<CChar>?, _ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?) -> Double {
    do { return Double(try decodeAudio16k(String(cString: path!)).count) / 16_000 }
    catch { setVoiceErr(err, "\(error.localizedDescription)"); return -1 }
}

/// Transcribes a recorded file (voice message, video circle): "" when nothing was said.
@_cdecl("vlk_transcribe_file")
public func vlk_transcribe_file(_ h: UnsafeMutableRawPointer?, _ path: UnsafePointer<CChar>?,
                                _ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?) -> UnsafeMutablePointer<CChar>? {
    guard let h else { setVoiceErr(err, "bad handle"); return nil }
    let box = Unmanaged<VoiceBox>.fromOpaque(h).takeUnretainedValue()
    do {
        let audio = try decodeAudio16k(String(cString: path!))
        if audio.count < 1600 { return strdup("") }
        let options = DecodingOptions(task: .transcribe, language: nil, temperature: 0, usePrefillPrompt: false,
                                      detectLanguage: true, skipSpecialTokens: true, withoutTimestamps: true)
        let text = try blocking { try await box.kit.transcribe(audioArray: audio, decodeOptions: options) }
            .map(\.text).joined(separator: " ").trimmingCharacters(in: .whitespacesAndNewlines)
        return strdup(text)
    } catch { setVoiceErr(err, "\(error.localizedDescription)"); return nil }
}

/// Records the microphone to an m4a the way the app's voice messages are made (Viper/VoiceMessage.swift):
/// AAC, 44.1 kHz, mono, 32 kbit/s. One recording at a time.
private final class Recorder: @unchecked Sendable {
    static let shared = Recorder()
    private let lock = NSLock()
    private var engine: AVAudioEngine?
    private var file: AVAudioFile?
    private var frames: Int64 = 0
    private(set) var level: Float = 0

    func start(_ path: String) throws {
        guard Listener.micAllowed() else { throw NSError(domain: "voice", code: 1, userInfo: [NSLocalizedDescriptionKey:
            "microphone access denied: System Settings > Privacy & Security > Microphone, allow your terminal"]) }
        if lock.withLock({ self.engine != nil }) { throw NSError(domain: "voice", code: 5, userInfo: [NSLocalizedDescriptionKey: "already recording"]) }
        let engine = AVAudioEngine()
        let input = engine.inputNode
        let format = input.outputFormat(forBus: 0)
        let file = try AVAudioFile(forWriting: URL(fileURLWithPath: path), settings: [
            AVFormatIDKey: Int(kAudioFormatMPEG4AAC), AVSampleRateKey: 44100, AVNumberOfChannelsKey: 1,
            AVEncoderBitRateKey: 32000, AVEncoderAudioQualityKey: AVAudioQuality.medium.rawValue])
        guard format.sampleRate > 0, format.channelCount > 0,
              let converter = AVAudioConverter(from: format, to: file.processingFormat) else {
            throw NSError(domain: "voice", code: 2, userInfo: [NSLocalizedDescriptionKey: "no microphone input"])
        }
        let target = file.processingFormat
        lock.withLock { self.engine = engine; self.file = file; frames = 0; level = 0 }
        input.installTap(onBus: 0, bufferSize: 4096, format: format) { [self] buffer, _ in
            let capacity = AVAudioFrameCount((Double(buffer.frameLength) * target.sampleRate / format.sampleRate).rounded(.up)) + 64
            guard let out = AVAudioPCMBuffer(pcmFormat: target, frameCapacity: capacity) else { return }
            var supplied = false
            var error: NSError?
            converter.convert(to: out, error: &error) { _, status in
                if supplied { status.pointee = .noDataNow; return nil }
                supplied = true; status.pointee = .haveData; return buffer
            }
            guard error == nil, out.frameLength > 0, let ch = out.floatChannelData?[0] else { return }
            let r = Utterance.rms(Array(UnsafeBufferPointer(start: ch, count: Int(out.frameLength))))
            lock.withLock {
                guard let f = self.file else { return }
                try? f.write(from: out)
                frames += Int64(out.frameLength)
                level = r
            }
        }
        engine.prepare()
        do { try engine.start() } catch { input.removeTap(onBus: 0); lock.withLock { self.engine = nil; self.file = nil }; throw error }
    }

    /// Ends the recording and closes the file (the m4a is only complete after this); the length in seconds.
    func stop() -> Double {
        let (e, rate) = lock.withLock { () -> (AVAudioEngine?, Double) in (engine, file?.processingFormat.sampleRate ?? 44100) }
        guard let e else { return -1 }
        e.inputNode.removeTap(onBus: 0)
        e.stop()
        return lock.withLock {
            let s = Double(frames) / rate
            file = nil; engine = nil; level = 0
            return s
        }
    }

    var currentLevel: Float { lock.withLock { level } }
}

@_cdecl("vlk_rec_start")
public func vlk_rec_start(_ path: UnsafePointer<CChar>?, _ err: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?) -> Int32 {
    do { try Recorder.shared.start(String(cString: path!)); return 0 }
    catch { setVoiceErr(err, "\(error.localizedDescription)"); return -1 }
}

/// Stops the recording and closes the file; seconds recorded, -1 when none was running.
@_cdecl("vlk_rec_stop")
public func vlk_rec_stop() -> Double { Recorder.shared.stop() }

@_cdecl("vlk_rec_level")
public func vlk_rec_level() -> Float { Recorder.shared.currentLevel }
