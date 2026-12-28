import SwiftUI
import XCTest
@testable import Alma

/// Settings › Coding Agents: the computer's agents, their versions, and
/// updating them from the phone.
@MainActor
final class CodingAgentsTests: XCTestCase {
    private func agent(_ kind: String, _ more: [String: JSONValue] = [:]) -> JSONValue {
        var o: [String: JSONValue] = ["kind": .string(kind), "name": .string(kind), "installed": true, "installable": true, "version": "1.0.0", "latest": "1.0.0", "update": false, "phase": "", "progress": .null, "error": "", "code": "", "log": ""]
        for (k, v) in more { o[k] = v }
        return .object(o)
    }

    func testReadsTheList() throws {
        let list = CodingAgent.sorted([
            agent("grok"),
            agent("codex", ["version": "0.80.0", "latest": "0.81.0", "update": true]),
            agent("devin", ["installed": false, "installable": false, "version": ""]),
            agent("claude"),
            ["name": "no kind"],
        ].compactMap(CodingAgent.init))
        XCTAssertEqual(list.map(\.kind), ["claude", "codex", "grok"]) // the menus' order; one that can't be installed is left out
        XCTAssertEqual(list[0].versionText, "1.0.0")
        XCTAssertEqual(list[1].versionText, "0.80.0 → 0.81.0")
        XCTAssertEqual(list[0].name, "Claude Code")
    }

    func testUpdatesAndFollows() async throws {
        let b = AgentsBackend([.array([agent("claude", ["latest": "1.1.0", "update": true]), agent("codex", ["latest": "2.0.0", "update": true])])])
        let api = AlmaAPI(backend: b)
        let m = CodingAgentsModel()
        await m.load(api)
        XCTAssertEqual(m.state, .ready)
        XCTAssertEqual(m.outdated.map(\.kind), ["claude", "codex"])

        b.answers = [
            .array([agent("claude", ["latest": "1.1.0", "update": true, "phase": "updating"]), agent("codex", ["latest": "2.0.0", "update": true, "phase": "queued"])]),
            .array([agent("claude", ["version": "1.1.0", "latest": "1.1.0"]), agent("codex", ["latest": "2.0.0", "update": true, "phase": "failed", "code": "network", "error": "x"])]),
        ]
        await m.update(["claude", "codex"], api)
        XCTAssertEqual(b.asked.last, #"POST /api/herdr/agents/update {"kinds":["claude","codex"]}"#)
        XCTAssertTrue(m.busy)
        XCTAssertTrue(m.outdated.isEmpty)

        m.every = .milliseconds(10)
        let follow = Task { await m.follow { api } }
        for _ in 0..<200 where m.busy { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertFalse(m.busy)
        let n = b.asked.count
        try await Task.sleep(for: .milliseconds(100))
        XCTAssertEqual(b.asked.count, n, "nothing is under way, so nothing is asked")
        follow.cancel()
        XCTAssertEqual(m.agents.map(\.version), ["1.1.0", "1.0.0"])
        XCTAssertTrue(m.agents[1].failed)
    }

    /// An answer asked for before the update was sent doesn't put the list back.
    func testAnOlderAnswerIsLeft() async throws {
        let b = AgentsBackend([.array([agent("claude", ["latest": "1.1.0", "update": true])])])
        let api = AlmaAPI(backend: b)
        let m = CodingAgentsModel()
        await m.load(api)
        b.slow = .milliseconds(300) // the next question's answer is late
        let late = Task { await m.load(api) }
        try await Task.sleep(for: .milliseconds(50))
        b.slow = nil
        b.answers = [.array([agent("claude", ["latest": "1.1.0", "update": true, "phase": "updating"])])]
        await m.update(["claude"], api)
        await late.value
        XCTAssertEqual(m.agents.first?.phase, "updating")
    }

    func testAnOlderAlma() async throws {
        let m = CodingAgentsModel()
        await m.load(AlmaAPI(backend: AgentsBackend([], status: 404)))
        XCTAssertEqual(m.state, .old)
    }

    func testAFailedUpdateGivesTheButtonBack() async throws {
        let b = AgentsBackend([.array([agent("claude", ["latest": "1.1.0", "update": true])])])
        let api = AlmaAPI(backend: b)
        let m = CodingAgentsModel()
        await m.load(api)
        b.status = 502
        await m.update(["claude"], api)
        XCTAssertEqual(m.outdated.map(\.kind), ["claude"])
        XCTAssertNotNil(m.problem)
    }

    /// The page, to look at (DESIGN_SHOTS_DIR).
    func testPageShot() async throws {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { throw XCTSkip("no DESIGN_SHOTS_DIR") }
        let list: JSONValue = .array([
            agent("claude", ["version": "2.1.207", "latest": "2.1.211", "update": true]),
            agent("codex", ["version": "0.98.0", "latest": "0.99.1", "update": true, "phase": "updating"]),
            agent("pi", ["version": "0.70.2", "latest": "0.71.0", "update": true, "phase": "queued"]),
            agent("opencode", ["version": "1.3.0", "latest": "1.3.4", "update": true, "phase": "failed", "code": "network"]),
            agent("grok", ["version": "0.4.1", "latest": "0.4.1"]),
            agent("amp", ["installed": false, "version": ""]),
            agent("hermes", ["installed": false, "version": "", "phase": "installing", "progress": .number(0.42)]),
        ])
        for dark in [false, true] {
            let app = AppModel()
            app.useBackendForTesting(AgentsBackend([list]))
            let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
            let window = UIWindow(windowScene: scene)
            window.frame = CGRect(x: 0, y: 0, width: 402, height: 874)
            window.overrideUserInterfaceStyle = dark ? .dark : .light
            window.rootViewController = UIHostingController(rootView: NavigationStack { CodingAgentsSettings() }.environment(app)
                .environment(\.locale, Locale(identifier: dark ? "en" : "zh-Hans")))
            window.isHidden = false
            try await Task.sleep(for: .seconds(2))
            let png = UIGraphicsImageRenderer(bounds: window.bounds).pngData { _ in window.drawHierarchy(in: window.bounds, afterScreenUpdates: true) }
            try png.write(to: URL(fileURLWithPath: dir).appendingPathComponent(dark ? "agents-dark.png" : "agents-light.png"))
            window.isHidden = true
        }
    }
}

private final class AgentsBackend: Backend, @unchecked Sendable {
    private let lock = NSLock()
    private var _answers: [JSONValue]
    private var _asked: [String] = []
    private var _status: Int
    private var _slow: Duration?
    /// The lists to answer with, in turn; the last one stays.
    var answers: [JSONValue] { get { lock.withLock { _answers } } set { lock.withLock { _answers = newValue } } }
    var asked: [String] { lock.withLock { _asked } }
    var status: Int { get { lock.withLock { _status } } set { lock.withLock { _status = newValue } } }
    var slow: Duration? { get { lock.withLock { _slow } } set { lock.withLock { _slow = newValue } } }
    var displayName: String { "Test" }
    var isEncrypted: Bool { false }

    init(_ answers: [JSONValue], status: Int = 200) {
        _answers = answers
        _status = status
    }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        guard path.hasPrefix("/api/herdr/agents/") else { return HTTPResponse(status: 404, headers: [:], body: Data()) }
        let (answer, status, slow) = lock.withLock {
            _asked.append("\(method) \(path)" + (body.map { " " + String(decoding: $0, as: UTF8.self) } ?? ""))
            let a = _answers.count > 1 ? _answers.removeFirst() : _answers.first ?? .array([])
            return (a, _status, _slow)
        }
        if let slow { try await Task.sleep(for: slow) }
        let json: JSONValue = status == 200 ? ["agents": answer] : ["error": "no"]
        return HTTPResponse(status: status, headers: ["content-type": "application/json"], body: json.encoded())
    }

    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        throw URLError(.timedOut)
    }

    func socket(path: String) async throws -> any BackendSocket { throw URLError(.timedOut) }
    func shutdown() async {}
}
