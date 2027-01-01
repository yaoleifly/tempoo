import XCTest
@testable import Alma

/// Retry and Edit on an agent's message: the old turn is gone from the press
/// on, not when the computer has taken the conversation back and the new one
/// is written, up to two minutes later (postmortem/803). As the desktop's
/// herdr/chat_redo_test.go.
@MainActor
final class AgentRedoTests: XCTestCase {
    /// A Mac with a transcript that can be written over.
    private final class Mac: Backend, @unchecked Sendable {
        var items: [String] = []
        var session = 1
        var displayName: String { "redo" }
        var isEncrypted: Bool { true }
        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            if path.hasPrefix("/api/herdr/chat/turns") {
                let turns = items.filter { $0.hasPrefix("u") }.map(Self.item)
                return HTTPResponse(status: 200, headers: [:], body: JSONValue.object(["turns": .array(turns)]).encoded())
            }
            guard path.hasPrefix("/api/herdr/chat") else { return HTTPResponse(status: 404, headers: [:], body: Data()) }
            let json: JSONValue = .object([
                "session_id": .string("s\(session)"),
                "page": .object(["items": .array(items.map(Self.item)), "start": .number(0), "end": .number(100)]),
            ])
            return HTTPResponse(status: 200, headers: [:], body: json.encoded())
        }
        /// "u1=words": what the user said is u…, the agent's a….
        private static func item(_ s: String) -> JSONValue {
            let parts = s.split(separator: "=", maxSplits: 1).map(String.init)
            return .object(["id": .string(parts[0]), "kind": .string(s.hasPrefix("u") ? "user" : "assistant"), "text": .string(parts[1])])
        }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw RelayError.notConnected
        }
        func socket(path: String) async throws -> any BackendSocket { throw RelayError.notConnected }
        func shutdown() async {}
    }

    private let mac = Mac()
    private var runs: [Task<Void, Never>] = []
    private let redoFor = AgentChatModel.redoFor
    override func tearDown() async throws {
        runs.forEach { $0.cancel() }
        runs = []
        AgentChatModel.redoFor = redoFor
    }

    private func wait(_ timeout: TimeInterval = 5, until done: () -> Bool) async {
        let limit = Date().addingTimeInterval(timeout)
        while !done(), Date() < limit { try? await Task.sleep(for: .milliseconds(10)) }
    }

    private func open(_ items: [String]) async -> AgentChatModel {
        mac.items = items
        let model = AgentChatModel(paneID: "p1")
        model.retryBase = .milliseconds(10)
        model.retryMax = .milliseconds(20)
        model.fastRetryBase = .milliseconds(10)
        runs.append(Task { await model.run(mac) })
        await wait { model.phase == .ready }
        await wait { model.turns != nil }
        return model
    }

    /// The transcript read anew, as after a rewind: another session's.
    private func page(_ model: AgentChatModel, _ items: [String]) async {
        mac.items = items
        mac.session += 1
        let before = model.generation
        model.nudge()
        await wait { model.generation > before }
        XCTAssertGreaterThan(model.generation, before, "read again")
    }

    /// What the chat draws: the rows' ids, and the words shown as sent.
    private func shows(_ model: AgentChatModel) -> String {
        (model.items.map(\.id) + model.chatSending.map { "(\($0.text ?? ""))" }).joined(separator: " ")
    }

    private let old = ["u1=go on", "a1=one", "u2=go on", "a2=two", "u3=and?", "a3=three"]

    func testTheOldTurnIsGoneAtThePress() async {
        let model = await open(old)
        let id = model.redo("u2", as: "go on")
        XCTAssertEqual(shows(model), "u1 a1 (go on)", "at the press")
        XCTAssertEqual(model.turns?.map(\.id), ["u1"], "the rail has no mark for what is gone")
        XCTAssertEqual(model.redoing, id)
        // The agent stops: what it says of that is the old turn's, and the
        // page read meanwhile has the old message, not the new one.
        await page(model, old + ["u4=[Request interrupted by user]"])
        XCTAssertEqual(shows(model), "u1 a1 (go on)", "read again before the computer went back")
        model.wentBack(id, "go on")
        XCTAssertEqual(shows(model), "u1 a1 (go on)", "the computer went back")
        await page(model, old + ["u4=[Request interrupted by user]"])
        XCTAssertEqual(shows(model), "u1 a1 (go on)", "the old transcript once more")
        await page(model, ["u1=go on", "a1=one"])
        XCTAssertEqual(shows(model), "u1 a1 (go on)", "the cut one")
        await page(model, ["u1=go on", "a1=one", "u9=go on", "a9=new"])
        XCTAssertEqual(shows(model), "u1 a1 u9 a9", "the new turn")
        XCTAssertEqual(model.sentAs["u9"], id, "the same bubble going on")
        XCTAssertNil(model.redoing)
    }

    func testARefusalPutsItAllBack() async {
        let model = await open(old)
        _ = model.send("later")
        let id = model.redo("u1", as: "changed")
        XCTAssertEqual(shows(model), "(changed)")
        model.unsend(id)
        XCTAssertEqual(shows(model), "u1 a1 u2 a2 u3 a3 (later)")
        XCTAssertEqual(model.turns?.map(\.id), ["u1", "u2", "u3"])
        XCTAssertNil(model.redoing)
    }

    func testWhatIsSentMeanwhileStays() async {
        let model = await open(old)
        _ = model.send("before")
        let id = model.redo("u2", as: "go on")
        _ = model.send("since")
        XCTAssertEqual(shows(model), "u1 a1 (go on) (since)")
        model.wentBack(id, "go on, in full")
        XCTAssertEqual(shows(model), "u1 a1 (go on, in full) (since)", "what was sent before it went with the rest")
    }

    /// A message with no words of its own here (a picture): the bubble comes
    /// once the computer says what it was.
    func testNoWordsUntilTheComputerSaysThem() async {
        let model = await open(old)
        let id = model.redo("u2", as: "")
        XCTAssertEqual(shows(model), "u1 a1")
        model.wentBack(id, "[Image #1]")
        XCTAssertEqual(shows(model), "u1 a1 ([Image #1])")
    }

    /// A transcript that keeps the old turn shows what is new at once, and
    /// the old again only when it is there for good.
    func testWhatIsNewShowsThoughTheOldStays() async {
        AgentChatModel.redoFor = .seconds(2)
        let model = await open(["u1=a", "a1=one"])
        let id = model.redo("u1", as: "a")
        model.wentBack(id, "a")
        await page(model, ["u1=a", "a1=one", "u2=a", "a2=two"])
        XCTAssertEqual(shows(model), "u2 a2")
        await wait { model.redoing == nil }
        XCTAssertEqual(shows(model), "u1 a1 u2 a2")
    }

    /// The cut transcript can be here before the computer's answer is, and
    /// what was read of a long old one can start past the message.
    func testTheTranscriptChangesFirst() async {
        let model = await open(old)
        var id = model.redo("u2", as: "go on")
        await page(model, ["u1=go on", "a1=one"])
        model.wentBack(id, "go on")
        XCTAssertNil(model.redoing)
        await page(model, ["u1=go on", "a1=one", "u9=go on", "a9=new"])
        XCTAssertEqual(shows(model), "u1 a1 u9 a9")

        id = model.redo("u9", as: "go on")
        model.wentBack(id, "go on")
        await page(model, ["a9=new"])
        XCTAssertEqual(shows(model), "(go on)", "only the old one's end read")
        await page(model, ["u9=go on", "a10=newer"])
        XCTAssertEqual(shows(model), "u9 a10", "cut after the message")
    }
}
