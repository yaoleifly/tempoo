// Voice input through the computer's speech service (ComputerASR.swift):
// what goes to the computer, what comes back, and what is said when it fails.

import XCTest
@testable import Alma

private final class SpeechBackend: Backend, @unchecked Sendable {
    let displayName = "test"
    let isEncrypted = false
    private let lock = NSLock()
    private var answers: [Result<HTTPResponse, any Error>]
    private var seen: [(method: String, path: String, headers: [String: String], body: Data)] = []
    var calls: [(method: String, path: String, headers: [String: String], body: Data)] { lock.withLock { seen } }

    init(_ answers: [Result<HTTPResponse, any Error>]) { self.answers = answers }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        try lock.withLock {
            seen.append((method, path, headers, body ?? Data()))
            return answers.isEmpty ? .failure(URLError(.badServerResponse)) : answers.removeFirst()
        }.get()
    }
    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) { throw URLError(.unsupportedURL) }
    func socket(path: String) async throws -> any BackendSocket { throw URLError(.unsupportedURL) }
    func shutdown() async {}
}

private func answer(_ status: Int, _ json: String) -> Result<HTTPResponse, any Error> {
    .success(HTTPResponse(status: status, headers: [:], body: Data(json.utf8)))
}

final class ComputerASRTests: XCTestCase {
    /// `seconds` of a tone, or of silence.
    private func pcm(_ seconds: Double, loud: Bool = true) -> Data {
        var out = Data()
        for i in 0..<Int(seconds * 16000) {
            let v = loud ? Int16(8000 * sin(Double(i) * 0.3)) : 0
            withUnsafeBytes(of: v.littleEndian) { out.append(contentsOf: $0) }
        }
        return out
    }

    private func said(_ backend: SpeechBackend, _ audio: Data) async -> String {
        do { return try await ComputerSpeech.words(in: audio, over: backend) } catch { return "! " + error.localizedDescription }
    }

    func testTheRecordingGoesAsAWavFile() async throws {
        let b = SpeechBackend([answer(200, #"{"text":" 帮我改一下标题 ","language":"zh"}"#)])
        let audio = pcm(1)
        let words = await said(b, audio)
        XCTAssertEqual(words, "帮我改一下标题")
        let call = try XCTUnwrap(b.calls.first)
        XCTAssertEqual(b.calls.count, 1)
        XCTAssertEqual(call.method, "POST")
        XCTAssertEqual(call.path, "/api/speech/transcribe")
        XCTAssertEqual(call.headers["content-type"], "audio/wav")
        XCTAssertEqual(call.body.count, 44 + 32000)
        XCTAssertEqual(call.body.suffix(32000), audio)
        let head = [UInt8](call.body.prefix(44))
        XCTAssertEqual(String(decoding: head[0..<4], as: UTF8.self), "RIFF")
        XCTAssertEqual(String(decoding: head[8..<16], as: UTF8.self), "WAVEfmt ")
        XCTAssertEqual(head[4..<8].map { $0 }, [36 + 0, 125, 0, 0].map { UInt8($0) }) // 32036 = 0x7D24
        XCTAssertEqual(head[20..<24].map { $0 }, [1, 0, 1, 0])                        // PCM, mono
        XCTAssertEqual(head[24..<28].map { $0 }, [0x80, 0x3E, 0, 0])                  // 16000
        XCTAssertEqual(head[34..<36].map { $0 }, [16, 0])
        XCTAssertEqual(String(decoding: head[36..<40], as: UTF8.self), "data")
    }

    /// The link dropped under the answer: asked again with the same key, so
    /// the computer gives the first run's words and pays for no second.
    func testALostAnswerIsAskedForAgain() async {
        let b = SpeechBackend([.failure(URLError(.networkConnectionLost)), answer(200, #"{"text":"ok"}"#)])
        let words = await said(b, pcm(1))
        XCTAssertEqual(words, "ok")
        XCTAssertEqual(b.calls.count, 2)
        XCTAssertNotNil(b.calls[0].headers[Idempotency.header])
        XCTAssertEqual(b.calls[0].headers[Idempotency.header], b.calls[1].headers[Idempotency.header])
    }

    /// A refusal is an answer: said at once, never asked again.
    func testWhatTheComputerRefusesIsSaid() async {
        let cases: [(Result<HTTPResponse, any Error>, String)] = [
            (answer(502, #"{"error":"MiMo: invalid api key"}"#), "MiMo: invalid api key"),
            (answer(400, #"{"error":"No speech provider is set up"}"#), String(localized: "Choose a speech service in Alma on your computer: Settings → Voice → Speech input.")),
            (answer(404, "Cannot POST /api/speech/transcribe"), String(localized: "Update Alma on your computer to use its speech service.")),
            (answer(500, ""), "HTTP 500"),
        ]
        for (reply, message) in cases {
            let b = SpeechBackend([reply])
            let words = await said(b, pcm(1))
            XCTAssertEqual(words, "! " + message)
            XCTAssertEqual(b.calls.count, 1)
        }
    }

    func testALongRecordingIsCutWhereItIsQuiet() {
        let limit = 20 * 32000
        // 17 s of talk, a second of quiet, then talk again.
        let audio = pcm(17) + pcm(1, loud: false) + pcm(12)
        let parts = ComputerSpeech.parts(of: audio, limit: limit)
        XCTAssertEqual(parts.count, 2)
        XCTAssertEqual(parts.reduce(Data(), +), audio)
        XCTAssertTrue((17 * 32000...18 * 32000).contains(parts[0].count), "cut at \(parts[0].count)")
        // No quiet anywhere: still cut, still whole samples, nothing lost.
        let steady = ComputerSpeech.parts(of: pcm(45), limit: limit)
        XCTAssertEqual(steady.count, 3)
        XCTAssertEqual(steady.reduce(Data(), +), pcm(45))
        XCTAssertTrue(steady.allSatisfy { $0.count <= limit && $0.count % 2 == 0 })
        XCTAssertEqual(ComputerSpeech.parts(of: pcm(3), limit: limit).count, 1)
    }

    func testPartsAreJoinedAsTheScriptIsWritten() {
        XCTAssertEqual(ComputerSpeech.joined(["今天先到这里。", "明天继续"]), "今天先到这里。明天继续")
        XCTAssertEqual(ComputerSpeech.joined(["Open the file.", "Then run it"]), "Open the file. Then run it")
        XCTAssertEqual(ComputerSpeech.joined(["打开", "main.go"]), "打开 main.go")
        XCTAssertEqual(ComputerSpeech.joined(["안녕하세요", "반갑습니다"]), "안녕하세요 반갑습니다")
        XCTAssertEqual(ComputerSpeech.joined([]), "")
    }

    func testThePipeSendsWhatItHeardOnce() async throws {
        let sent = Sent()
        let pipe = ComputerPipe { sent.add($0); return "好" }
        XCTAssertEqual(pipe.settleTime, .seconds(60))
        for _ in 0..<40 { pipe.take(pcm(1)) }
        XCTAssertEqual(pipe.settleTime, .seconds(80))
        let words = try await pipe.finish()
        XCTAssertEqual(words, "好")
        XCTAssertEqual(sent.sizes, [40 * 32000])
        pipe.take(pcm(1)) // the tap's last buffer, after letting go
        pipe.stop()
        do {
            _ = try await pipe.finish()
            XCTFail("a second finish gave words")
        } catch {}
        XCTAssertEqual(sent.sizes.count, 1)
    }

    func testNothingHeardIsSaid() async {
        let sent = Sent()
        for (audio, words) in [(pcm(0.1), "never asked"), (pcm(2, loud: false), "")] {
            let pipe = ComputerPipe { sent.add($0); return words }
            pipe.take(audio)
            do {
                _ = try await pipe.finish()
                XCTFail("words out of nothing")
            } catch {
                XCTAssertEqual(error.localizedDescription, String(localized: "No words were heard. Try again."))
            }
        }
        XCTAssertEqual(sent.sizes, [64000])
    }

    func testStopEndsTheRequest() async throws {
        let ended = expectation(description: "cancelled")
        let pipe = ComputerPipe { _ in
            do { try await Task.sleep(for: .seconds(60)) } catch { ended.fulfill(); throw error }
            return "太迟"
        }
        pipe.take(pcm(1))
        let finishing = Task { try? await pipe.finish() }
        try await Task.sleep(for: .milliseconds(100))
        pipe.stop()
        await fulfillment(of: [ended], timeout: 3)
        let words = await finishing.value
        XCTAssertNil(words)
    }

    func testTheServiceChosenOnTheComputer() {
        func name(_ json: String) -> String? { ComputerSpeech.service(in: JSONValue.parse(Data(json.utf8))) }
        XCTAssertEqual(name(#"{"whisper":{"provider":"deepgram"}}"#), "Deepgram")
        XCTAssertEqual(name(#"{"whisper":{"provider":"mimo"}}"#), String(localized: "Xiaomi MiMo"))
        XCTAssertNil(name(#"{"whisper":{"provider":"local"}}"#))
        XCTAssertNil(name(#"{"whisper":{}}"#))
        XCTAssertNil(name("[]"))
    }
}

private final class Sent: @unchecked Sendable {
    private let lock = NSLock()
    private var all: [Int] = []
    var sizes: [Int] { lock.withLock { all } }
    func add(_ d: Data) { lock.withLock { all.append(d.count) } }
}
