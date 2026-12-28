import XCTest
@testable import Alma

/// Codex's Ultrafast (Discord: jimmy): `fastMode` with `metadata.ultrafast`.
@MainActor
final class ComposerSpeedTests: XCTestCase {
    private func thread(_ json: String) throws -> ChatThread {
        try XCTUnwrap(ChatThread(try XCTUnwrap(JSONValue.parse(json))))
    }

    private func model(_ type: String, _ caps: String) throws -> ModelInfo {
        try XCTUnwrap(ModelInfo(try XCTUnwrap(JSONValue.parse(#"{"providerId":"codex","id":"sol","providerType":"\#(type)","capabilities":\#(caps)}"#))))
    }

    func testAChatsOwnSpeed() throws {
        XCTAssertNil(try thread(#"{"id":"t"}"#).speed)
        XCTAssertEqual(try thread(#"{"id":"t","fastMode":true}"#).speed, .fast)
        XCTAssertEqual(try thread(#"{"id":"t","fastMode":true,"metadata":{"ultrafast":true}}"#).speed, .ultrafast)
        // Fast switched off by a client that doesn't know the mark.
        XCTAssertEqual(try thread(#"{"id":"t","fastMode":false,"metadata":{"ultrafast":true}}"#).speed, .standard)
    }

    func testChoosingKeepsTheRestOfTheMetadata() throws {
        var t = try thread(#"{"id":"t","metadata":{"labelIds":["l1"]}}"#)
        t.speed = .ultrafast
        XCTAssertEqual(t.speed, .ultrafast)
        XCTAssertEqual(t.raw["metadata"]?["labelIds"]?.array?.first?.string, "l1")
        XCTAssertEqual(ChatThread(t.cacheJSON)?.speed, .ultrafast, "through the copy kept on the phone")
        t.speed = .fast
        XCTAssertEqual(t.speed, .fast)
    }

    func testOnlyACodexModelThatOffersIt() throws {
        XCTAssertTrue(try model("acp", #"{"acpFastMode":true,"acpUltrafast":true}"#).ultrafast)
        XCTAssertFalse(try model("acp", #"{"acpFastMode":true}"#).ultrafast)
        XCTAssertFalse(try model("openai", #"{"serviceTiers":["priority"],"acpUltrafast":true}"#).ultrafast)
    }

    /// One update carries both, and a new chat gets the mark before its
    /// first turn is sent.
    func testWhatIsSent() async throws {
        let app = AppModel()
        let backend = SpeedBackend()
        app.useBackendForTesting(backend)
        app.devSeedModels([try model("acp", #"{"acpFastMode":true,"acpUltrafast":true}"#)], selected: "codex:sol", effort: "medium")
        await app.setThreadSpeed("t1", to: .ultrafast)
        await app.setThreadSpeed("t1", to: .fast)
        XCTAssertEqual(backend.puts, [
            #"{"fastMode":true,"metadata":{"ultrafast":true},"skipUpdatedAt":true}"#,
            #"{"fastMode":true,"skipUpdatedAt":true}"#,
        ])
        backend.puts = []
        app.composerSpeed = .fast
        _ = try await app.createThread(title: "New")
        XCTAssertEqual(backend.puts, [], "the send says Fast by itself")
        app.composerSpeed = .ultrafast
        let t = try await app.createThread(title: "New")
        XCTAssertEqual(backend.puts, [#"{"fastMode":true,"metadata":{"ultrafast":true},"skipUpdatedAt":true}"#])
        XCTAssertEqual(t.speed, .ultrafast)
        app.composerSpeed = nil
    }
}

/// Keeps the thread updates sent, keys sorted.
private final class SpeedBackend: Backend, @unchecked Sendable {
    private let lock = NSLock()
    private var sent: [String] = []
    var puts: [String] {
        get { lock.withLock { sent } }
        set { lock.withLock { sent = newValue } }
    }
    var displayName: String { "Test" }
    var isEncrypted: Bool { false }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        guard path.hasPrefix("/api/threads"), let body else { throw URLError(.timedOut) }
        if method == "PUT" {
            let sorted = try JSONSerialization.data(withJSONObject: JSONSerialization.jsonObject(with: body), options: .sortedKeys)
            lock.withLock { sent.append(String(decoding: sorted, as: UTF8.self)) }
        }
        return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: Data(#"{"id":"t9","title":"New"}"#.utf8))
    }

    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        throw URLError(.timedOut)
    }

    func socket(path: String) async throws -> any BackendSocket { throw URLError(.timedOut) }
    func shutdown() async {}
}
