import XCTest
@testable import Alma

/// Retry and Edit in a chat: the reply being replaced, and what followed it,
/// is off the screen from the press on, not when the new one is written
/// seconds later (postmortem/803). Same cases as the desktop's
/// y2_retry_test.go and Android's RedoTest.
@MainActor
final class RedoTests: XCTestCase {
    /// A computer whose thread socket takes what is asked, or refuses it.
    private final class Computer: Backend, @unchecked Sendable {
        @MainActor var frames: [JSONValue] = []
        @MainActor var refuses = false
        var displayName: String { "redo" }
        var isEncrypted: Bool { true }
        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            HTTPResponse(status: 404, headers: [:], body: Data())
        }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw RelayError.notConnected
        }
        func socket(path: String) async throws -> any BackendSocket {
            guard path.hasPrefix("/ws/threads") else { throw RelayError.notConnected }
            return Wire(self)
        }
        func shutdown() async {}

        private final class Wire: BackendSocket, @unchecked Sendable {
            let messages: AsyncStream<SocketMessage>
            private let end: AsyncStream<SocketMessage>.Continuation
            private weak var to: Computer?
            init(_ to: Computer) {
                self.to = to
                (messages, end) = AsyncStream.makeStream()
            }
            func send(text: String) async throws {
                guard let f = JSONValue.parse(text) else { return }
                let refused = await MainActor.run {
                    if to?.refuses == true { return true }
                    to?.frames.append(f)
                    return false
                }
                if refused { throw RelayError.notConnected }
            }
            func close() async { end.finish() }
        }

        /// The replies asked for again.
        @MainActor var retries: [String?] {
            frames.filter { $0["type"]?.string == "generate_response" }.map { $0["data"]?["retryOfMessageId"]?.string }
        }
    }

    private let computer = Computer()
    /// ThreadModel holds its app unowned: the test keeps it alive.
    private var app: AppModel?
    private let threadId = "redo-\(UUID().uuidString)"

    override func tearDown() async throws {
        app?.agents?.stop()
        app = nil
    }

    private static func payload(_ id: String, _ role: String, _ text: String, slot: String? = nil) -> [String: JSONValue] {
        ["id": .string(id), "createdAt": .string(Date().ISO8601Format()), "metadata": slot.map { ["slotId": .string($0)] } ?? [:],
         "message": ["role": .string(role), "parts": [["type": "text", "text": .string(text)]]]]
    }
    private static let talk: [(String, String, String)] = [
        ("u1", "user", "one?"), ("a1", "assistant", "one."),
        ("u2", "user", "two?"), ("a2", "assistant", "two."),
        ("u3", "user", "three?"), ("a3", "assistant", "three."),
    ]

    private func chat(connected: Bool = true, seeded: Bool = true, generating: Bool = false) async throws -> ThreadModel {
        let app = AppModel()
        self.app = app
        if connected {
            app.useBackendForTesting(computer)
            app.devListen(computer)
            let live = try XCTUnwrap(app.socket)
            let end = Date().addingTimeInterval(8)
            while await !live.isConnected, Date() < end { try await Task.sleep(for: .milliseconds(20)) }
        }
        let model = ThreadModel(threadId: threadId, app: app)
        if seeded { seed(model, generating: generating) }
        return model
    }

    private func seed(_ model: ThreadModel, generating: Bool = false) {
        let thread = ChatThread(.object(["id": .string(threadId), "title": "Redo", "createdAt": "2026-12-30T00:00:00Z", "updatedAt": "2026-12-30T00:00:00Z"]))!
        model.devSeed(thread: thread, messages: Self.talk.map { ChatMessage(.object(Self.payload($0.0, $0.1, $0.2)))! }, generating: generating)
    }

    private func ids(_ model: ThreadModel) -> String { model.shown.map(\.id).joined(separator: " ") }

    private func generating(_ on: Bool, replaces id: String? = nil) -> ThreadEvent {
        var data: [String: JSONValue] = ["id": .string(threadId), "isGenerating": .bool(on)]
        if let id { data["replacesMessageId"] = .string(id) }
        return .local("thread_generating", .object(data))
    }
    private func added(_ id: String, _ role: String, _ text: String, slot: String? = nil) -> ThreadEvent {
        var data = Self.payload(id, role, text, slot: slot)
        data["threadId"] = .string(threadId)
        return .local("message_added", .object(data))
    }

    func testTheOldReplyIsGoneAtThePress() async throws {
        let model = try await chat()
        let press = Task { await model.retry(assistantMessageId: "a2") }
        while model.redo == nil { await Task.yield() }
        XCTAssertEqual(ids(model), "u1 a1 u2", "before the computer has said anything")
        XCTAssertEqual(model.tail.count, 3, "the page's end is the question")
        XCTAssertTrue(model.isGenerating)
        await press.value
        XCTAssertEqual(computer.retries, ["a2"])
        model.handle(generating(true, replaces: "a2"))
        XCTAssertEqual(ids(model), "u1 a1 u2")
        model.handle(added("a9", "assistant", "two, again", slot: "a2"))
        XCTAssertEqual(ids(model), "u1 a1 u2 a9")
        model.handle(generating(false))
        XCTAssertNil(model.redo)
        XCTAssertEqual(ids(model), "u1 a1 u2 a9", "and it stays gone")
    }

    /// Pressed again while the first one runs: the new reply so far goes too.
    func testPressedAgainWhileItRuns() async throws {
        let model = try await chat()
        await model.retry(assistantMessageId: "a3")
        model.handle(generating(true, replaces: "a3"))
        model.handle(added("a9", "assistant", "three, ag", slot: "a3"))
        XCTAssertEqual(ids(model), "u1 a1 u2 a2 u3 a9")
        await model.retry(assistantMessageId: "a9")
        XCTAssertEqual(ids(model), "u1 a1 u2 a2 u3")
        XCTAssertEqual(computer.retries, ["a3", "a9"])
    }

    /// A press that never reached the computer said nothing and left the
    /// chat "thinking" for good.
    func testAFailedPressPutsItBackAndSaysSo() async throws {
        let model = try await chat()
        computer.refuses = true
        await model.retry(assistantMessageId: "a2")
        XCTAssertEqual(ids(model), "u1 a1 u2 a2 u3 a3")
        XCTAssertFalse(model.isGenerating)
        XCTAssertNotNil(model.lastError)
        // The error row's Retry means that reply, not the chat's last.
        computer.refuses = false
        await model.retryLast()
        XCTAssertEqual(computer.retries, ["a2"])
        XCTAssertEqual(ids(model), "u1 a1 u2")
        XCTAssertNil(model.lastError)
    }

    func testNoLinkAtAll() async throws {
        let model = try await chat(connected: false)
        await model.retry(assistantMessageId: "a3")
        XCTAssertEqual(ids(model), "u1 a1 u2 a2 u3 a3")
        XCTAssertFalse(model.isGenerating)
        XCTAssertNotNil(model.lastError)
    }

    /// Pressed on the desktop, this phone looking on.
    func testARetryPressedElsewhere() async throws {
        let model = try await chat()
        model.handle(generating(true, replaces: "a2"))
        XCTAssertEqual(ids(model), "u1 a1 u2")
        model.handle(generating(true))
        XCTAssertEqual(ids(model), "u1 a1 u2", "said again without it: nothing new")
        model.handle(generating(false))
        XCTAssertEqual(ids(model), "u1 a1 u2 a2 u3 a3", "stopped before a new reply: the old is still there")
        model.handle(generating(true))
        XCTAssertEqual(ids(model), "u1 a1 u2 a2 u3 a3", "a plain turn replaces nothing")
    }

    /// Opened, or connected again, in the middle of one: the snapshot says
    /// what it replaces, before or after the messages are read.
    func testEnteredWhileItRuns() async throws {
        let snapshot: JSONValue = ["ids": [.string(threadId)], "replacing": .object([threadId: "a2"])]
        let model = try await chat()
        model.applyGeneratingSnapshot(snapshot)
        XCTAssertEqual(ids(model), "u1 a1 u2")

        let late = try await chat(seeded: false)
        late.applyGeneratingSnapshot(snapshot)
        XCTAssertEqual(ids(late), "")
        seed(late, generating: true)
        XCTAssertEqual(ids(late), "u1 a1 u2", "read after the snapshot")
    }

    /// A reply that comes without the slot of the one it replaces lands at
    /// the end, after what is hidden: it shows all the same.
    func testANewReplyWithoutItsSlotShows() async throws {
        let model = try await chat()
        await model.retry(assistantMessageId: "a2")
        model.handle(added("a9", "assistant", "two, again"))
        XCTAssertEqual(ids(model), "u1 a1 u2 a9")
    }

    /// An edit keeps the message it changes; what followed goes at Send.
    func testAnEditTakesWhatFollows() async throws {
        let model = try await chat()
        model.beginEdit(model.messages[2])
        await model.send(text: "two, then?", files: [])
        XCTAssertEqual(ids(model), "u1 a1 u2")
        XCTAssertTrue(model.isGenerating)
    }

    func testAFailedEditPutsItAllBack() async throws {
        let model = try await chat()
        computer.refuses = true
        model.beginEdit(model.messages[2])
        await model.send(text: "two, then?", files: [])
        XCTAssertEqual(ids(model), "u1 a1 u2 a2 u3 a3")
        XCTAssertEqual(model.editing?.id, "u2", "its words wait in the field, still the edit")
        XCTAssertEqual(model.editing?.text, "two, then?")
    }
}
