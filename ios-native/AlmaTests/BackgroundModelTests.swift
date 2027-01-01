import XCTest
@testable import Alma

/// Settings → Tool Model and Live translation → Model (Discord: ajian):
/// what is read from the computer's settings and what goes back.
@MainActor
final class BackgroundModelTests: XCTestCase {
    private func models(_ text: String) throws -> [ModelInfo] {
        try XCTUnwrap(JSONValue.parse(text)?.array).compactMap(ModelInfo.init)
    }

    private func list() throws -> [ModelInfo] {
        try models(#"""
        [{"providerId":"claude","providerName":"Claude Code","providerType":"acp","id":"opus","name":"Opus"},
         {"providerId":"openai","providerName":"OpenAI","providerType":"openai","id":"gpt-5.5-mini","name":"GPT-5.5 mini"},
         {"providerId":"m","providerName":"Magpie","providerType":"custom","id":"deepseek/v4-flash","name":"DeepSeek V4 Flash · DeepSeek"}]
        """#)
    }

    func testReadFromTheComputersSettings() {
        let none = AppSettings(JSONValue.parse(#"{"toolModel":{},"liveTranslation":{"source":"auto"}}"#))
        XCTAssertNil(none.toolModel)
        XCTAssertNil(none.translationModel)
        let cleared = AppSettings(JSONValue.parse(#"{"toolModel":{"model":""},"liveTranslation":{"model":""}}"#))
        XCTAssertNil(cleared.toolModel, "\"\" is none, as the computer reads it")
        XCTAssertNil(cleared.translationModel)
        let set = AppSettings(JSONValue.parse(#"{"toolModel":{"model":"openai:gpt-5.5-mini"},"liveTranslation":{"model":"m:deepseek/v4-flash"}}"#))
        XCTAssertEqual(set.backgroundModel(.tool), "openai:gpt-5.5-mini")
        XCTAssertEqual(set.backgroundModel(.translation), "m:deepseek/v4-flash")
    }

    func testAnAgentIsNotOffered() throws {
        XCTAssertEqual(BackgroundModel.offered(try list()).map(\.id), ["openai:gpt-5.5-mini", "m:deepseek/v4-flash"])
    }

    func testTheValueShown() throws {
        let all = try list()
        var s = AppSettings(nil)
        XCTAssertEqual(BackgroundModel.tool.value(in: s, models: all), String(localized: "Automatic"))
        XCTAssertEqual(BackgroundModel.translation.value(in: s, models: all), String(localized: "Tool model"))
        s.setBackgroundModel(.tool, "m:deepseek/v4-flash")
        XCTAssertEqual(BackgroundModel.tool.value(in: s, models: all), "DeepSeek V4 Flash")
        XCTAssertEqual(BackgroundModel.translation.value(in: s, models: all), String(localized: "Tool model"), "each has its own")
        s.setBackgroundModel(.tool, "p:not/listed:free")
        XCTAssertEqual(BackgroundModel.tool.value(in: s, models: all), "not/listed:free", "a model the chats don't list keeps its id")
    }

    func testTheModelSheetsGroups() throws {
        let all = try list()
        XCTAssertEqual(ModelPickerView.groups(all, favorites: ["openai:gpt-5.5-mini", "gone:x"], query: "").map(\.key),
                       ["favorites", "provider:Claude Code", "provider:Magpie", "provider:OpenAI"])
        XCTAssertEqual(ModelPickerView.groups(all, favorites: [], query: " FLASH ").flatMap { $0.models.map(\.id) }, ["m:deepseek/v4-flash"])
    }

    /// Two settings picked one after the other: both are sent, in order, each
    /// with its own key only, and the first answer doesn't undo the second.
    func testBothPicksAreSentAndStay() async throws {
        let app = AppModel()
        let backend = SettingsBackend()
        app.useBackendForTesting(backend)
        app.setBackgroundModel(.tool, "openai:gpt-5.5-mini")
        app.setBackgroundModel(.translation, "m:deepseek/v4-flash")
        app.setBackgroundModel(.tool, nil)
        XCTAssertNil(app.settings.toolModel, "shown at once")
        for _ in 0..<200 where backend.puts.count < 3 { try await Task.sleep(for: .milliseconds(10)) }
        try await Task.sleep(for: .milliseconds(100))
        XCTAssertEqual(backend.puts, [
            #"{"toolModel":{"model":"openai:gpt-5.5-mini"}}"#,
            #"{"liveTranslation":{"model":"m:deepseek/v4-flash"}}"#,
            #"{"toolModel":{"model":""}}"#,
        ])
        XCTAssertNil(app.settings.toolModel)
        XCTAssertEqual(app.settings.translationModel, "m:deepseek/v4-flash")
    }
}

/// Keeps the two model settings as the computer does: a PUT is merged in and
/// answered with the whole.
private final class SettingsBackend: Backend, @unchecked Sendable {
    private let lock = NSLock()
    private var sent: [String] = []
    private var groups: [String: JSONValue] = [:]
    var puts: [String] { lock.withLock { sent } }
    var displayName: String { "Test" }
    var isEncrypted: Bool { false }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        guard method == "PUT", path == "/api/settings", let body else { throw URLError(.timedOut) }
        let answer = lock.withLock {
            sent.append(String(decoding: body, as: UTF8.self).replacingOccurrences(of: #"\/"#, with: "/"))
            for (k, v) in JSONValue.parse(body)?.object ?? [:] { groups[k] = v }
            return JSONValue.object(groups)
        }
        return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: answer.encoded())
    }

    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        throw URLError(.timedOut)
    }

    func socket(path: String) async throws -> any BackendSocket { throw URLError(.timedOut) }
    func shutdown() async {}
}
