import XCTest
@testable import Alma

/// The permission mode of one of Alma's own chats: read from the computer,
/// set here, and followed when it changes there.
@MainActor
final class ToolModesTests: XCTestCase {
    private actor Gate {
        private var open = false
        private var arrived = false
        func arrive() async {
            arrived = true
            while !open { try? await Task.sleep(for: .milliseconds(5)) }
        }
        func waitArrival() async { while !arrived { try? await Task.sleep(for: .milliseconds(5)) } }
        func release() { open = true }
    }

    private final class FakeBackend: Backend, @unchecked Sendable {
        private let lock = NSLock()
        private var answer: [String: Any] = ["threadIds": [String](), "modes": [String: String](), "asks": true]
        private var log: [String] = []
        private var fails = false
        private var getGate: Gate?
        private var putGate: Gate?

        func set(_ answer: [String: Any]) { lock.withLock { self.answer = answer } }
        func failPuts() { lock.withLock { fails = true } }
        func hold(get: Gate? = nil, put: Gate? = nil) { lock.withLock { getGate = get; putGate = put } }
        var calls: [String] { lock.withLock { log } }

        var displayName: String { "fake" }
        var isEncrypted: Bool { true }

        private(set) var settings: [String] {
            get { lock.withLock { stored } }
            set { lock.withLock { stored = newValue } }
        }
        private var stored: [String] = []
        /// What the last change of the settings said of "Auto-approve all".
        var approvesAll: Bool? { lock.withLock { all } }
        private var all: Bool?

        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            if path.hasPrefix("/api/handoff/tool-approvals/grants") {
                let json = body.flatMap { JSONValue.parse($0) }
                let (data, gate, fail) = lock.withLock {
                    log.append(method == "PUT" ? "PUT \(json?["threadId"]?.string ?? "") \(json?["mode"]?.string ?? "")" : "\(method) \(path)")
                    return (try? JSONSerialization.data(withJSONObject: answer), method == "PUT" ? putGate : getGate, fails && method == "PUT")
                }
                if let gate { await gate.arrive() }
                if fail { return HTTPResponse(status: 500, headers: [:], body: Data(#"{"error":"no"}"#.utf8)) }
                return HTTPResponse(status: 200, headers: [:], body: data ?? Data())
            }
            if method == "PUT", path == "/api/settings" {
                let (gate, fail) = lock.withLock {
                    let security = body.flatMap { JSONValue.parse($0) }?["security"]
                    stored.append(security?["defaultToolMode"]?.string ?? "?")
                    all = security?["autoApproveToolRequests"]?.bool
                    return (putGate, fails)
                }
                if let gate { await gate.arrive() }
                return HTTPResponse(status: fail ? 500 : 200, headers: [:], body: Data("{}".utf8))
            }
            if method == "POST", path == "/api/threads" {
                lock.withLock { log.append("POST /api/threads") }
                return HTTPResponse(status: 201, headers: [:], body: Data(#"{"id":"made","title":"New Chat","createdAt":"2026-12-29T00:00:00.000Z","updatedAt":"2026-12-29T00:00:00.000Z"}"#.utf8))
            }
            return HTTPResponse(status: 404, headers: [:], body: Data(#"{"error":"nope"}"#.utf8))
        }

        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw RelayError.notConnected
        }

        func socket(path: String) async throws -> any BackendSocket { throw RelayError.notConnected }
        func shutdown() async {}
    }

    private var app: AppModel?

    private func makeApp(_ backend: FakeBackend) -> (AppModel, AlmaAPI) {
        let app = AppModel()
        self.app = app
        app.useBackendForTesting(backend)
        return (app, AlmaAPI(backend: backend))
    }

    private func wait(until done: () -> Bool) async {
        let limit = Date().addingTimeInterval(5)
        while !done(), Date() < limit { try? await Task.sleep(for: .milliseconds(10)) }
    }

    func testReadsAChatsMode() async {
        let backend = FakeBackend()
        backend.set(["threadIds": ["t 1"], "modes": ["t 1": "bypass"], "asks": true])
        let (app, _) = makeApp(backend)
        await app.refreshToolMode("t 1")
        await app.refreshToolMode("t2")
        XCTAssertEqual(app.toolModes.chats["t 1"], .init(mode: .bypass, asks: true))
        XCTAssertEqual(app.toolModes.chats["t2"], .init(mode: .ask, asks: true), "a chat with none set asks")
        XCTAssertEqual(backend.calls.first, "GET /api/handoff/tool-approvals/grants?threadId=t%201")
    }

    func testAnOlderAlmaHasNone() async {
        let backend = FakeBackend()
        backend.set(["threadIds": ["t1"]])
        let (app, _) = makeApp(backend)
        await app.refreshToolMode("t1")
        XCTAssertNil(app.toolModes.chats["t1"])
    }

    func testSetShowsAtOnceAndGoesBackWhenRefused() async throws {
        let backend = FakeBackend()
        let (app, api) = makeApp(backend)
        await app.refreshToolMode("t1")
        let gate = Gate()
        backend.hold(put: gate)
        let set = Task { try await app.toolModes.set("t1", .auto, api: api) }
        await gate.waitArrival()
        XCTAssertEqual(app.toolModes.chats["t1"]?.mode, .auto)
        await gate.release()
        try await set.value
        XCTAssertEqual(app.toolModes.chats["t1"]?.mode, .auto)
        XCTAssertEqual(backend.calls.last, "PUT t1 auto")

        backend.failPuts()
        do {
            try await app.toolModes.set("t1", .bypass, api: api)
            XCTFail("a refused change throws")
        } catch {}
        XCTAssertEqual(app.toolModes.chats["t1"]?.mode, .auto)
    }

    /// The answer was on its way when the mode was changed: asked again.
    func testAnOldAnswerDoesNotUndoAChange() async throws {
        let backend = FakeBackend()
        let (app, api) = makeApp(backend)
        let gate = Gate()
        backend.hold(get: gate)
        let read = Task { await app.refreshToolMode("t1") }
        await gate.waitArrival()
        try await app.toolModes.set("t1", .bypass, api: api)
        backend.set(["threadIds": ["t1"], "modes": ["t1": "bypass"], "asks": true])
        await gate.release()
        await read.value
        XCTAssertEqual(app.toolModes.chats["t1"]?.mode, .bypass)
    }

    func testFollowsTheComputer() async {
        let backend = FakeBackend()
        let (app, _) = makeApp(backend)
        await app.refreshToolMode("t1")
        app.devDeliverApproval(.mode(threadId: "t1", mode: "auto"))
        XCTAssertEqual(app.toolModes.chats["t1"]?.mode, .auto)
        app.devDeliverApproval(.mode(threadId: "t1", mode: "later-mode"))
        XCTAssertEqual(app.toolModes.chats["t1"]?.mode, .auto, "a mode this phone doesn't know changes nothing")
        app.devDeliverApproval(.mode(threadId: "t2", mode: "bypass"))
        XCTAssertNil(app.toolModes.chats["t2"], "a chat not asked about is asked when shown")
        let before = app.toolModes.connects
        app.devDeliverApproval(.connected)
        XCTAssertEqual(app.toolModes.connects, before + 1)
    }

    /// Picked before the first message: the row has it before anything runs.
    func testANewChatTakesItsModeAlong() async {
        let backend = FakeBackend()
        let (app, _) = makeApp(backend)
        await app.refreshToolMode(ToolModes.newChat)
        XCTAssertEqual(backend.calls, ["GET /api/handoff/tool-approvals/grants"])
        let model = ThreadModel(draft: "draft-1", workspaceId: nil, lazy: true, app: app)
        model.startMode = .bypass
        var made: String?
        model.onCreated = { made = $0.id }
        model.devCreate()
        await wait { made != nil }
        XCTAssertEqual(made, "made")
        XCTAssertEqual(Array(backend.calls.dropFirst().prefix(2)), ["POST /api/threads", "PUT made bypass"])
        XCTAssertEqual(app.toolModes.chats["made"], .init(mode: .bypass, asks: true))
    }

    /// "Auto-approve all tool requests" is on over there: Settings shows it
    /// as full access, and a mode picked there turns it off.
    func testEverythingApproved() async throws {
        let backend = FakeBackend()
        backend.set(["threadIds": [String](), "modes": [String: String](), "defaultMode": "ask", "asks": false, "autoApprove": true])
        let (app, api) = makeApp(backend)
        await app.refreshToolMode(ToolModes.newChat)
        XCTAssertEqual(app.toolModes.shownDefault, .bypass)
        try await app.toolModes.setDefault(.auto, api: api)
        XCTAssertEqual(app.toolModes.shownDefault, .auto, "stays while the computer is asked again")
        XCTAssertFalse(app.toolModes.everything)
        XCTAssertEqual(backend.settings, ["auto"])
        XCTAssertEqual(backend.approvesAll, false)
        try await app.toolModes.setDefault(.ask, api: api)
        XCTAssertNil(backend.approvesAll, "off already: not written again")

        backend.set(["threadIds": [String](), "modes": [String: String](), "defaultMode": "ask", "asks": false])
        await app.refreshToolMode(ToolModes.newChat)
        XCTAssertNil(app.toolModes.shownDefault, "a server that decides by itself")
    }

    /// "Default permission mode" on the computer: what a chat with none
    /// picked shows, a new one too.
    func testFollowsTheDefault() async {
        let backend = FakeBackend()
        backend.set(["threadIds": ["t1"], "modes": ["t1": "ask"], "defaultMode": "bypass", "asks": true])
        let (app, _) = makeApp(backend)
        for id in ["t1", "t2", ToolModes.newChat] { await app.refreshToolMode(id) }
        XCTAssertEqual(app.toolModes.base, .bypass)
        XCTAssertEqual(app.toolModes.chats["t1"]?.mode, .ask, "picked by hand")
        XCTAssertEqual(app.toolModes.chats["t2"]?.mode, .bypass)
        app.toolModes.created("t3")
        XCTAssertEqual(app.toolModes.chats["t3"]?.mode, .bypass)

        let before = app.toolModes.connects
        app.devDeliverApproval(.mode(threadId: "", mode: "auto"))
        XCTAssertEqual(app.toolModes.base, .auto)
        XCTAssertEqual(app.toolModes.chats[ToolModes.newChat]?.mode, .auto)
        XCTAssertEqual(app.toolModes.connects, before + 1, "the chat on screen asks again")

        backend.set(["threadIds": [String](), "modes": [String: String](), "asks": true])
        await app.refreshToolMode("t1")
        XCTAssertNil(app.toolModes.base, "a server without the setting")
    }

    func testSetsTheDefault() async throws {
        let backend = FakeBackend()
        backend.set(["threadIds": [String](), "modes": [String: String](), "defaultMode": "ask", "asks": true])
        let (app, api) = makeApp(backend)
        await app.refreshToolMode(ToolModes.newChat)
        let gate = Gate()
        backend.hold(put: gate)
        let set = Task { try await app.toolModes.setDefault(.bypass, api: api) }
        await gate.waitArrival()
        XCTAssertEqual(app.toolModes.base, .bypass)
        await app.refreshToolMode(ToolModes.newChat)
        XCTAssertEqual(app.toolModes.base, .bypass, "an answer from before it")
        let before = app.toolModes.connects
        backend.set(["threadIds": [String](), "modes": [String: String](), "defaultMode": "bypass", "asks": true])
        await gate.release()
        try await set.value
        XCTAssertEqual(backend.settings, ["bypass"])
        XCTAssertEqual(app.toolModes.connects, before + 1)
        await app.refreshToolMode(ToolModes.newChat)
        XCTAssertEqual(app.toolModes.chats[ToolModes.newChat], .init(mode: .bypass, asks: true))

        backend.failPuts()
        do {
            try await app.toolModes.setDefault(.auto, api: api)
            XCTFail("a refused change throws")
        } catch {}
        XCTAssertEqual(app.toolModes.base, .bypass)
        XCTAssertEqual(app.toolModes.chats[ToolModes.newChat]?.mode, .bypass)
    }

    /// Full access by default, this one chat asks: its row says so.
    func testANewChatCanLeaveTheDefault() async {
        let backend = FakeBackend()
        backend.set(["threadIds": [String](), "modes": [String: String](), "defaultMode": "bypass", "asks": true])
        let (app, _) = makeApp(backend)
        await app.refreshToolMode(ToolModes.newChat)
        for (pick, calls) in [(ToolMode.ask, ["POST /api/threads", "PUT made ask"]), (.bypass, ["POST /api/threads"])] {
            let seen = backend.calls.count
            let model = ThreadModel(draft: "draft-\(pick)", workspaceId: nil, lazy: true, app: app)
            model.startMode = pick
            var made = false
            model.onCreated = { _ in made = true }
            model.devCreate()
            await wait { made }
            XCTAssertEqual(backend.calls.dropFirst(seen).filter { !$0.hasPrefix("GET") }, calls)
        }
    }

    func testRows() {
        let rows = ComposerPermissionButton.rows(.auto) { _ in }
        XCTAssertEqual(rows.map(\.checked), [false, true, false])
        XCTAssertEqual(Set(rows.map(\.image)).count, 3)
    }
}
