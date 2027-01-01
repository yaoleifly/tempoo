// Voice input through the speech service set in Alma on the computer
// (Settings → Voice → Speech input): the phone records, the computer sends
// the recording to its provider and answers with the words, so the keys
// never leave it. The words come once the reader has finished speaking.

import AVFoundation

/// `POST /api/speech/transcribe` on the paired computer.
enum ComputerSpeech {
    /// 16 kHz 16-bit mono.
    static let bytesPerSecond = 32000
    /// A recording longer than this goes in parts: the computer takes 25 MB
    /// at a time, and a direct connection waits 30 s for each answer.
    static let partBytes = 300 * bytesPerSecond
    /// Shorter than this is a slip of the finger, not speech.
    static let minimumBytes = bytesPerSecond / 5

    struct Failure: LocalizedError, Equatable {
        let message: String
        var errorDescription: String? { message }
    }

    /// The words in a recording (16 kHz 16-bit mono), in the language set
    /// on the computer.
    static func words(in pcm: Data, over backend: any Backend) async throws -> String {
        var heard: [String] = []
        for part in parts(of: pcm) {
            let text = try await transcribe(wav(part), over: backend)
            if !text.isEmpty { heard.append(text) }
        }
        return joined(heard)
    }

    private static func transcribe(_ wav: Data, over backend: any Backend) async throws -> String {
        // One key for both tries: the computer runs a keyed request once and
        // answers the second with the first's words, so a link that drops
        // under the answer costs no second transcription.
        let headers = ["content-type": "audio/wav", Idempotency.header: Idempotency.newKey()]
        let response: HTTPResponse
        do {
            response = try await backend.request("POST", "/api/speech/transcribe", headers: headers, body: wav)
        } catch {
            try Task.checkCancellation()
            Log.dictation.info("Computer speech: \(String(describing: type(of: error))), once more")
            response = try await backend.request("POST", "/api/speech/transcribe", headers: headers, body: wav)
        }
        guard response.isOK, let text = response.json?["text"]?.string else { throw failure(response) }
        return text.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// What went wrong, in the reader's words where the phone knows them,
    /// else as the provider said it.
    static func failure(_ r: HTTPResponse) -> Failure {
        let said = r.json?["error"]?.string
        if said == "No speech provider is set up" {
            return Failure(message: String(localized: "Choose a speech service in Alma on your computer: Settings → Voice → Speech input."))
        }
        if r.status == 404, said == nil {
            return Failure(message: String(localized: "Update Alma on your computer to use its speech service."))
        }
        return Failure(message: said ?? "HTTP \(r.status)")
    }

    /// Cut in parts of at most `limit`, each at the quietest tenth of a
    /// second near its end, so that no word is split.
    static func parts(of pcm: Data, limit: Int = partBytes) -> [Data] {
        let pcm = Data(pcm)
        var out: [Data] = []
        var start = 0
        while pcm.count - start > limit {
            let window = bytesPerSecond / 10
            let end = start + limit
            var best = end, quietest = Double.infinity
            var at = max(start + window, end - 10 * bytesPerSecond)
            while at + window <= end {
                let loudness = energy(pcm, at, window)
                if loudness <= quietest { (quietest, best) = (loudness, at + window / 2) }
                at += window
            }
            best -= (best - start) % 2
            out.append(pcm.subdata(in: start..<best))
            start = best
        }
        out.append(pcm.subdata(in: start..<pcm.count))
        return out
    }

    private static func energy(_ pcm: Data, _ at: Int, _ count: Int) -> Double {
        pcm.withUnsafeBytes { raw in
            var sum = 0.0
            for i in stride(from: at, to: at + count - 1, by: 2) {
                let sample = Double(Int16(littleEndian: raw.loadUnaligned(fromByteOffset: i, as: Int16.self)))
                sum += sample * sample
            }
            return sum
        }
    }

    /// Parts put together: a space between words, none between two
    /// characters of a script written without them.
    static func joined(_ parts: [String]) -> String {
        parts.reduce(into: "") { out, next in
            if let a = out.unicodeScalars.last, let b = next.unicodeScalars.first, !(unspaced(a) && unspaced(b)) { out += " " }
            out += next
        }
    }

    /// Kana, Han and their punctuation, full-width forms. Not Hangul:
    /// Korean is written with spaces.
    private static func unspaced(_ c: Unicode.Scalar) -> Bool {
        switch c.value {
        case 0x3000...0x30FF, 0x3400...0x9FFF, 0xF900...0xFAFF, 0xFF00...0xFFEF, 0x20000...0x3FFFF: true
        default: false
        }
    }

    /// A WAV file around 16 kHz 16-bit mono samples.
    static func wav(_ pcm: Data) -> Data {
        var out = Data(capacity: pcm.count + 44)
        func u32(_ v: Int) { withUnsafeBytes(of: UInt32(v).littleEndian) { out.append(contentsOf: $0) } }
        func u16(_ v: Int) { withUnsafeBytes(of: UInt16(v).littleEndian) { out.append(contentsOf: $0) } }
        out.append(contentsOf: Array("RIFF".utf8)); u32(36 + pcm.count)
        out.append(contentsOf: Array("WAVEfmt ".utf8)); u32(16)
        u16(1); u16(1); u32(16000); u32(bytesPerSecond); u16(2); u16(16)
        out.append(contentsOf: Array("data".utf8)); u32(pcm.count)
        out.append(pcm)
        return out
    }

    /// The service chosen on the computer, by name; nil when there is none
    /// it can use for the phone (on-device Whisper included).
    static func service(in settings: JSONValue?) -> String? {
        switch settings?["whisper"]?["provider"]?.string {
        case "deepgram": "Deepgram"
        case "soniox": "Soniox"
        case "assemblyai": "AssemblyAI"
        case "gladia": "Gladia"
        case "dashscope": String(localized: "Qwen (DashScope)")
        case "doubao": String(localized: "Doubao (Volcengine)")
        case "mimo": String(localized: "Xiaomi MiMo")
        case "openai-compatible": String(localized: "OpenAI compatible")
        default: nil
        }
    }
}

final class ComputerPipe: DictationPipe, @unchecked Sendable {
    private let transcribe: @Sendable (Data) async throws -> String
    private let mic = MicTap()
    private let lock = NSLock()
    // Under `lock`.
    private var audio = Data()
    private var closed = false
    private var asking: Task<String, any Error>?

    init(transcribe: @escaping @Sendable (Data) async throws -> String) { self.transcribe = transcribe }

    convenience init(backend: any Backend) {
        self.init { try await ComputerSpeech.words(in: $0, over: backend) }
    }

    /// The upload and the provider's work, both longer with the recording.
    var settleTime: Duration? {
        .seconds(60 + lock.withLock { audio.count } / (2 * ComputerSpeech.bytesPerSecond))
    }

    func start(onText: @escaping @Sendable (String) -> Void,
               onLevel: @escaping @Sendable (Double) -> Void,
               onError: @escaping @Sendable (String) -> Void) async throws {
        let format = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: 16000, channels: 1, interleaved: true)!
        try mic.start(format: format, onLevel: onLevel, onLost: onError) { [weak self] buffer in
            guard let data = buffer.int16ChannelData?[0] else { return }
            self?.take(Data(bytes: data, count: Int(buffer.frameLength) * 2))
        }
        // Let go while the microphone was opening: stop() found nothing to stop.
        if lock.withLock({ closed }) { mic.stop() }
    }

    func take(_ samples: Data) {
        lock.withLock { if !closed { audio.append(samples) } }
    }

    func finish() async throws -> String? {
        mic.stop()
        let nothing = ComputerSpeech.Failure(message: String(localized: "No words were heard. Try again."))
        let task: Task<String, any Error>? = lock.withLock {
            guard !closed else { return nil }
            closed = true
            let recorded = audio
            audio = Data()
            guard recorded.count >= ComputerSpeech.minimumBytes else { return nil }
            let transcribe = self.transcribe
            let task = Task { try await transcribe(recorded) }
            asking = task
            return task
        }
        guard let task else { throw nothing }
        let words = try await task.value
        guard !words.isEmpty else { throw nothing }
        return words
    }

    func stop() {
        mic.stop()
        lock.withLock {
            closed = true
            audio = Data()
            asking?.cancel()
            asking = nil
        }
    }
}
