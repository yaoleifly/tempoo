import XCTest
@testable import Alma

/// A new chat's first message, sent from the phone just before its link
/// dropped: the bubble went after 20s while the chat had not read the
/// transcript yet, and the chat said "No conversation yet" under a working
/// agent — the message looked lost.
@MainActor
final class AgentChatSendingTests: XCTestCase {
    /// A Mac whose pane has no transcript (`code`) until `written` is set,
    /// then one holding the sent message; or no answer at all while `down`.
    private final class NewChatBackend: Backend, @unchecked Sendable {
        var code: String
        var written: String?
        var down = false
        /// Rows the agent wrote after the message.
        var after = 0
        init(code: String) { self.code = code }

        var displayName: String { "new chat" }
        var isEncrypted: Bool { true }
        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            if down { throw RelayError.notConnected }
            if path.hasPrefix("/api/herdr/chat/turns") {
                return HTTPResponse(status: 200, headers: [:], body: JSONValue.object(["turns": .array([])]).encoded())
            }
            guard let written else {
                return HTTPResponse(status: 200, headers: [:], body: JSONValue.object(["error": .object(["code": .string(code)])]).encoded())
            }
            let item: JSONValue = .object(["id": .string("u1"), "kind": .string("user"), "text": .string(written)])
            let rest: [JSONValue] = (0..<after).map { .object(["id": .string("a\($0)"), "kind": .string("assistant"), "text": .string("step \($0)")]) }
            let json: JSONValue = .object([
                "session_id": .string("s1"),
                "page": .object(["items": .array([item] + rest), "start": .number(0), "end": .number(100)]),
            ])
            return HTTPResponse(status: 200, headers: [:], body: json.encoded())
        }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw RelayError.notConnected
        }
        func socket(path: String) async throws -> any BackendSocket { throw RelayError.notConnected }
        func shutdown() async {}
    }

    private var runs: [Task<Void, Never>] = []
    private var hold = AgentChatModel.sentHold
    override func setUp() async throws {
        hold = AgentChatModel.sentHold
        AgentChatModel.sentHold = .milliseconds(100)
    }
    override func tearDown() async throws {
        runs.forEach { $0.cancel() }
        runs = []
        AgentChatModel.sentHold = hold
    }

    private func wait(_ timeout: TimeInterval = 5, until done: () -> Bool) async {
        let limit = Date().addingTimeInterval(timeout)
        while !done(), Date() < limit { try? await Task.sleep(for: .milliseconds(20)) }
    }

    func testTheFirstMessageStaysUntilTheTranscriptHasIt() async {
        let backend = NewChatBackend(code: "transcript_not_found")
        let model = AgentChatModel(paneID: "p1")
        runs.append(Task { await model.run(backend) })
        await wait { model.phase == .unavailable("transcript_not_found") }
        let id = model.send("hello")
        backend.down = true
        model.sent(id)
        try? await Task.sleep(for: .milliseconds(600))
        XCTAssertEqual(model.sending.map(\.id), [id], "the link is down and the chat has no transcript yet: the message stays")
        backend.down = false
        try? await Task.sleep(for: .milliseconds(400))
        XCTAssertEqual(model.sending.map(\.id), [id], "the agent hasn't written its session yet: still there")
        backend.written = "hello"
        model.nudge()
        await wait { model.phase == .ready }
        XCTAssertEqual(model.items.map(\.id), ["u1"])
        XCTAssertTrue(model.sending.isEmpty, "the transcript's own message takes its place")
    }

    func testALinkDropIsAskedAgainSoon() async {
        let backend = NewChatBackend(code: "transcript_not_found")
        let model = AgentChatModel(paneID: "p1")
        runs.append(Task { await model.run(backend) })
        await wait { model.phase == .unavailable("transcript_not_found") }
        // The phone loses its link, and the ask the agent's turn set off fails.
        backend.down = true
        model.nudge()
        try? await Task.sleep(for: .milliseconds(1_200))
        backend.down = false
        backend.written = "hello"
        // No nudge comes now: waiting 15s for one left the chat empty.
        await wait(4) { model.phase == .ready }
        XCTAssertEqual(model.phase, .ready)
    }

    func testWorkingUnavailableRetriesPromptlyWithoutNudge() async {
        let backend = NewChatBackend(code: "no_agent_session")
        let model = AgentChatModel(paneID: "p1")
        model.setWorking(true)
        runs.append(Task { await model.run(backend) })
        await wait { model.phase == .unavailable("no_agent_session") }
        backend.written = "hello"
        // No nudge comes; working pane should recover in ~2s instead of 15s.
        await wait(4) { model.phase == .ready }
        XCTAssertEqual(model.phase, .ready)
        XCTAssertEqual(model.items.map(\.id), ["u1"])
    }

    /// A new tab's first message, sent from the new-chat page, and the chat
    /// opened minutes later: the agent had written 40 rows under the
    /// message, and only the page's last 20 were matched, so the sent
    /// bubble stayed at the bottom — the message twice.
    func testAChatOpenedLateTakesTheFirstMessageAtTheTopOfItsPage() async {
        AgentChatModel.sentHold = .seconds(60)
        let backend = NewChatBackend(code: "transcript_not_found")
        backend.written = "https://x.com/a/status/1?s=46"
        backend.after = 40
        let model = AgentChatModel(paneID: "p1")
        model.sent(model.send("https://x.com/a/status/1?s=46"))
        runs.append(Task { await model.run(backend) })
        await wait { model.phase == .ready }
        XCTAssertEqual(model.items.count, 41)
        XCTAssertTrue(model.sending.isEmpty, "the page has the message: its sent bubble goes at once, not after the hold")
    }

    /// Claude Code writes a paste down in `<pasted_content>` tags: compared
    /// with them in, the page never had a new chat's first message, and the
    /// sent bubble stayed under the real one until the hold was over.
    func testAPastedFirstMessageIsShownOnce() async {
        AgentChatModel.sentHold = .seconds(60)
        let said = "帮忙合并一波哈\n\nhttps://github.com/a/b/pull/42\nhttps://github.com/a/b/pull/46"
        let backend = NewChatBackend(code: "transcript_not_found")
        backend.written = "<pasted_content id=\"cb24\">\n\(said)\n</pasted_content id=\"cb24\">"
        let model = AgentChatModel(paneID: "p1")
        model.sent(model.send(said))
        runs.append(Task { await model.run(backend) })
        await wait { model.phase == .ready }
        XCTAssertEqual(model.items.map(\.id), ["u1"])
        XCTAssertTrue(model.sending.isEmpty, "the page has the message, tags or not")
    }

    /// A picture goes out as its path and comes back as `[Image #1]`.
    func testAPictureNamedByTheAgentIsTheOneSent() {
        let path = #""/Users/y/Library/Application Support/alma/herdr/uploads/20261219-122725-bb5f939c.png""#
        let sends = [user("sending-1", path + " 看看这个"), user("sending-2", path + " /home/y/alma/herdr/uploads/1/b.JPG")]
        XCTAssertEqual(AgentChatModel.unmatched(sends, in: [user("u1", "[Image #1] 看看这个")], after: [:]).map(\.id), ["sending-2"])
        XCTAssertEqual(AgentChatModel.unmatched(sends, in: [user("u1", "[Image #1] 看看这个"), user("u2", "[Image #2] [Image #3]")], after: [:]).map(\.id), [])
        XCTAssertEqual(AgentChatModel.unmatched([sends[1]], in: [user("u1", "[Image #1]")], after: [:]).map(\.id), ["sending-2"], "one picture isn't two")
        // The path kept as it was; other words, or another file, are told apart.
        XCTAssertEqual(AgentChatModel.unmatched([sends[0]], in: [user("u1", path + " 看看这个")], after: [:]).map(\.id), [])
        XCTAssertEqual(AgentChatModel.unmatched([sends[0]], in: [user("u1", "[Image #1] 别的")], after: [:]).map(\.id), ["sending-1"])
        XCTAssertEqual(AgentChatModel.unmatched([user("sending-3", "/tmp/a.png")], in: [user("u1", "/tmp/b.png")], after: [:]).map(\.id), ["sending-3"])
    }

    private func user(_ id: String, _ text: String) -> HerdrChatItem {
        HerdrChatItem(sending: text, id: id)
    }

    func testAPageMatchesOnlyAfterWhatTheChatHeldAtTheSend() {
        let s1 = user("sending-1", "continue")
        let page = [user("u1", "continue"), user("a1", "x"), user("u2", "other")]
        // Held up to u1 when sent: the earlier "continue" is another message.
        XCTAssertEqual(AgentChatModel.unmatched([s1], in: page, after: ["sending-1": "u1"]).map(\.id), ["sending-1"])
        // Held nothing: the page's "continue" is it.
        XCTAssertEqual(AgentChatModel.unmatched([s1], in: page, after: [:]).map(\.id), [])
        // The page starts past what was held: all of it came after.
        XCTAssertEqual(AgentChatModel.unmatched([s1], in: page, after: ["sending-1": "gone"]).map(\.id), [])
    }

    func testEachUserMessageStandsForOneSend() {
        let sends = [user("sending-1", "go on"), user("sending-2", "go  on")]
        let page = [user("u1", "go on")]
        XCTAssertEqual(AgentChatModel.unmatched(sends, in: page, after: [:]).map(\.id), ["sending-2"])
        let both = page + [user("u2", "go on")]
        XCTAssertEqual(AgentChatModel.unmatched(sends, in: both, after: [:]).map(\.id), [])
    }

    /// A slash command is a notice in the transcript, and a plugin's skill
    /// typed by its own name is recorded under its full one: the sent
    /// bubble stayed beside it for the length of the hold.
    func testARecordedCommandStandsForTheOneSent() {
        func row(_ text: String, _ command: String = "input") -> HerdrChatItem {
            HerdrChatItem(.object(["id": .string("n1"), "kind": .string("notice"), "text": .string(text), "command": .string(command)]))!
        }
        let left = { (sent: String, item: HerdrChatItem) in
            AgentChatModel.unmatched([self.user("sending-1", sent)], in: [item], after: [:]).count
        }
        XCTAssertEqual(left("/hello Ann", row("/demo:hello Ann")), 0)
        XCTAssertEqual(left("/demo:hello  Ann", row("/demo:hello Ann")), 0)
        XCTAssertEqual(left("/compact", row("/compact")), 0)
        XCTAssertEqual(left("/hello Ann", row("/demo:hello Bob")), 1)
        XCTAssertEqual(left("/other:hello Ann", row("/demo:hello Ann")), 1)
        XCTAssertEqual(left("/hello a:b", row("/greet a:b")), 1)
        XCTAssertEqual(left("/compact", row("/compact", "output")), 1)
        XCTAssertEqual(left("hello Ann", row("/demo:hello Ann")), 1)
    }

    func testAPaneThatNeverHasATranscriptLetsTheMessageGo() async {
        let backend = NewChatBackend(code: "unsupported_agent")
        let model = AgentChatModel(paneID: "p1")
        runs.append(Task { await model.run(backend) })
        await wait { model.phase == .unavailable("unsupported_agent") }
        let id = model.send("hello")
        model.sent(id)
        await wait { model.sending.isEmpty }
        XCTAssertTrue(model.sending.isEmpty)
    }
}
