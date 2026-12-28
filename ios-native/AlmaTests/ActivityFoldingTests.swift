import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// Settings → Tool calls and Fold thinking, and the fold of a run of steps
/// the turn is still on (X: @elespitter: a tap on it turned the chevron and
/// left the Bash rows there).
@MainActor
final class ActivityFoldingTests: XCTestCase {
    private var windows: [UIWindow] = []

    override func tearDown() async throws {
        for w in windows { w.isHidden = true }
        windows = []
    }

    // MARK: The settings

    private func read(_ text: String) -> ActivityFolding { AppSettings(JSONValue.parse(text)).folding }

    func testReadFromTheComputersSettings() {
        XCTAssertEqual(read("{}"), ActivityFolding(tools: .auto, foldsThinking: false))
        XCTAssertEqual(read(#"{"ui":{"theme":"x"},"chat":{}}"#), ActivityFolding())
        XCTAssertEqual(read(#"{"ui":{"toolCardDefaultExpand":"always"}}"#).tools, .always)
        XCTAssertEqual(read(#"{"ui":{"toolCardDefaultExpand":"never"}}"#).tools, .never)
        XCTAssertEqual(read(#"{"ui":{"toolCardDefaultExpand":"auto"}}"#).tools, .auto)
        XCTAssertEqual(read(#"{"ui":{"toolCardDefaultExpand":"from a newer one"}}"#).tools, .auto)
        XCTAssertTrue(read(#"{"chat":{"autoCollapseReasoning":true}}"#).foldsThinking)
    }

    /// Each row sends its own key and nothing else.
    func testWhatIsSent() {
        XCTAssertEqual(ActivityFolding.Change.tools(.never).body, ["ui": ["toolCardDefaultExpand": "never"]])
        XCTAssertEqual(ActivityFolding.Change.foldsThinking(true).body, ["chat": ["autoCollapseReasoning": true]])
    }

    func testAChangeShowsAtOnceAndIsSaved() async {
        let app = AppModel()
        let computer = FoldingBackend()
        app.useBackendForTesting(computer)
        async let tools = app.setFolding(.tools(.never))
        async let thinking = app.setFolding(.foldsThinking(true))
        let saved = await [tools, thinking]
        XCTAssertEqual(saved, [true, true])
        XCTAssertEqual(Set(computer.puts), [#"{"ui":{"toolCardDefaultExpand":"never"}}"#, #"{"chat":{"autoCollapseReasoning":true}}"#])
        XCTAssertEqual(app.folding, ActivityFolding(tools: .never, foldsThinking: true))
        XCTAssertEqual(app.settings.folding, app.folding)
    }

    /// The answer to the first pick has the second one's old value in it.
    func testAnAnswerDoesntUndoWhatWasPickedSince() async throws {
        let app = AppModel()
        let computer = FoldingBackend()
        computer.hold()
        app.useBackendForTesting(computer)
        let first = Task { await app.setFolding(.tools(.always)) }
        try await until { computer.puts.count == 1 }
        let second = Task { await app.setFolding(.tools(.never)) }
        try await until { app.folding.tools == .never }
        computer.release()
        let a = await first.value
        XCTAssertTrue(a)
        XCTAssertEqual(app.folding.tools, .never)
        let b = await second.value
        XCTAssertTrue(b)
        XCTAssertEqual(app.folding.tools, .never)
        XCTAssertEqual(computer.puts, [#"{"ui":{"toolCardDefaultExpand":"always"}}"#, #"{"ui":{"toolCardDefaultExpand":"never"}}"#])
    }

    func testAChangeTheComputerDidntTakeIsUndone() async {
        let app = AppModel()
        let computer = FoldingBackend()
        app.useBackendForTesting(computer)
        let kept = await app.setFolding(.tools(.always))
        XCTAssertTrue(kept)
        computer.fail()
        let lost = await app.setFolding(.tools(.never))
        XCTAssertFalse(lost, "the row says so")
        XCTAssertEqual(app.folding, ActivityFolding(tools: .always))
        XCTAssertEqual(app.settings.folding, app.folding)
        let other = await app.setFolding(.foldsThinking(true))
        XCTAssertFalse(other)
        XCTAssertEqual(app.folding, ActivityFolding(tools: .always))
    }

    private func until(_ done: () -> Bool) async throws {
        for _ in 0..<300 where !done() { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertTrue(done())
    }

    // MARK: A run of steps in an agent's chat

    func testWhatARunOfStepsShows() {
        let auto = ActivityFolding(), always = ActivityFolding(tools: .always), never = ActivityFolding(tools: .never)
        XCTAssertEqual(auto.steps(choice: nil, live: true), .tail)
        XCTAssertEqual(auto.steps(choice: nil, live: false), .line)
        XCTAssertEqual(always.steps(choice: nil, live: true), .all)
        XCTAssertEqual(always.steps(choice: nil, live: false), .all)
        XCTAssertEqual(never.steps(choice: nil, live: true), .line)
        XCTAssertEqual(never.steps(choice: nil, live: false), .line)
        // A tap wins over every setting, live and after.
        for folding in [auto, always, never] {
            for live in [true, false] {
                XCTAssertEqual(folding.steps(choice: false, live: live), .line)
                XCTAssertEqual(folding.steps(choice: true, live: live), .all)
            }
        }
        // A subagent's transcript doesn't open whole.
        XCTAssertEqual(always.readOnly.steps(choice: nil, live: false), .line)
        XCTAssertEqual(never.readOnly.steps(choice: nil, live: true), .line)
    }

    private func bash(_ n: Int, done: Bool = true) -> HerdrChatItem {
        HerdrChatItem(.object([
            "id": .string("t\(n)"), "kind": .string("tool"),
            "tool": .object(["id": .string("k\(n)"), "name": .string("Bash"), "done": .bool(done), "summary": .string("ls \(n)"),
                             "input": .object(["command": .string("ls \(n)")]), "result": .string("a\nb\nc")]),
        ]))!
    }

    private func thought(_ id: String) -> HerdrChatItem {
        HerdrChatItem(.object(["id": .string(id), "kind": .string("thinking"), "text": .string("One line.\n\nAnother line.\n\nA third.")]))!
    }

    /// How tall a run of steps draws.
    private func height(_ items: [HerdrChatItem], live: Bool, choice: Bool? = nil, _ folding: ActivityFolding = ActivityFolding(), folds: RowFolds = RowFolds(), liveThought: Bool = false) -> CGFloat {
        let group = AgentChatGroup.grouping(items)[0]
        XCTAssertTrue(group.isSteps)
        if let choice { folds.open["\(group.id)/steps"] = choice }
        let host = UIHostingController(rootView: AgentChatGroupView(group: group, held: live, liveThought: liveThought)
            .environment(\.rowFolds, folds)
            .environment(\.activityFolding, folding)
            .environment(AppModel())
            .frame(width: 360))
        return host.sizeThatFits(in: CGSize(width: 360, height: 10_000)).height
    }

    func testALiveRunFoldsToItsLine() {
        let run = (0..<7).map { bash($0) }
        let line = height(run, live: false)
        let tail = height(run, live: true)
        let all = height(run, live: true, choice: true)
        XCTAssertGreaterThan(tail, line + 60, "the latest steps are there")
        XCTAssertGreaterThan(all, tail + 40, "opened, all of them are")
        XCTAssertEqual(height(run, live: true, choice: false), line, accuracy: 2, "folded, only the line is left")
        // The run settles: folded stays folded, opened stays open.
        XCTAssertEqual(height(run, live: false, choice: false), line, accuracy: 2)
        XCTAssertEqual(height(run, live: false, choice: true), all, accuracy: 2)
    }

    func testTheSettingSaysHowARunStarts() {
        let run = (0..<7).map { bash($0) }
        let line = height(run, live: false)
        XCTAssertEqual(height(run, live: true, ActivityFolding(tools: .never)), line, accuracy: 2)
        // Open, with each call's details still folded.
        let always = height(run, live: false, ActivityFolding(tools: .always))
        XCTAssertEqual(always, height(run, live: false, choice: true), accuracy: 2, "every step, each with its details folded")
        XCTAssertGreaterThan(always, line + 100)
        XCTAssertEqual(height(run, live: false, choice: false, ActivityFolding(tools: .always)), line, accuracy: 2)
    }

    func testFoldThinkingKeepsAThoughtsWordsForATap() {
        let run = [bash(0), thought("k0")]
        let shown = height(run, live: true, liveThought: true)
        let fold = ActivityFolding(foldsThinking: true)
        let folded = height(run, live: true, fold, liveThought: true)
        XCTAssertGreaterThan(shown, folded + 30)
        let folds = RowFolds()
        folds.open["k0/thought"] = true
        XCTAssertEqual(height(run, live: true, fold, folds: folds, liveThought: true), shown, accuracy: 2)
    }

    /// A list builds a row again when it scrolls back: the choice is there,
    /// and a row nobody touched has none.
    func testAChoiceIsThereInAnotherCell() throws {
        struct Row: View {
            @KeptChoice("steps") var choice
            let set: Bool?
            let read: (Bool?) -> Void
            var body: some View {
                let _ = read(choice)
                Color.clear.onAppear { if let set { choice = set } }
            }
        }
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let folds = RowFolds()
        func draw(_ row: String, set: Bool? = nil) -> Bool? {
            var last: Bool?
            let window = UIWindow(windowScene: scene)
            window.rootViewController = UIHostingController(rootView: Row(set: set) { last = $0 }
                .environment(\.rowFolds, folds).environment(\.rowFoldKey, row))
            window.makeKeyAndVisible()
            windows.append(window)
            RunLoop.main.run(until: Date(timeIntervalSinceNow: 0.2))
            return last
        }
        XCTAssertEqual(draw("a", set: false), false)
        XCTAssertEqual(draw("a"), false, "folded, not merely untouched")
        XCTAssertNil(draw("b"))
    }

    // MARK: Alma's own chat

    func testHowARunStartsInAlmasChat() {
        func opens(_ f: ActivityFolding, running: Bool, thinkingOnly: Bool = false) -> Bool { f.opensRun(running: running, thinkingOnly: thinkingOnly) }
        XCTAssertTrue(opens(ActivityFolding(), running: true))
        XCTAssertFalse(opens(ActivityFolding(), running: false))
        XCTAssertFalse(opens(ActivityFolding(foldsThinking: true), running: true), "as before the setting had a row here")
        XCTAssertFalse(opens(ActivityFolding(tools: .never), running: true))
        XCTAssertTrue(opens(ActivityFolding(tools: .always), running: false))
        XCTAssertTrue(opens(ActivityFolding(tools: .always, foldsThinking: true), running: true))
        XCTAssertFalse(opens(ActivityFolding(tools: .always, foldsThinking: true), running: true, thinkingOnly: true))
    }

    /// The button that folds a whole turn says what is on screen.
    func testTheTurnsButtonFollowsTheSetting() {
        let done = [TurnFold.Segment(id: "a", waitsOnApproval: false), TurnFold.Segment(id: "b", waitsOnApproval: false, thinkingOnly: true)]
        let live = done.map { TurnFold.Segment(id: $0.id, waitsOnApproval: false, openByDefault: true, thinkingOnly: $0.thinkingOnly) }
        let bot = [TurnFold.Segment(id: "a", waitsOnApproval: false, bot: true)]
        func open(_ s: [TurnFold.Segment], _ f: ActivityFolding) -> [Bool] {
            TurnFold.under(f, s).map { TurnFold.isOpen($0, choices: [:], defaultOpen: false) }
        }
        XCTAssertEqual(open(done, ActivityFolding()), [false, false])
        XCTAssertEqual(open(live, ActivityFolding()), [true, true])
        XCTAssertEqual(open(live, ActivityFolding(tools: .never)), [false, false])
        XCTAssertEqual(open(done, ActivityFolding(tools: .always)), [true, true])
        XCTAssertEqual(open(done, ActivityFolding(tools: .always, foldsThinking: true)), [true, false])
        XCTAssertEqual(open(bot, ActivityFolding(tools: .always)), [false], "a room bot's stays folded")
        let folded = TurnFold.toggled(TurnFold.under(ActivityFolding(tools: .always), done), choices: [:], defaultOpen: false)
        XCTAssertEqual(folded, ["a": false, "b": false])
    }
}

/// Merges a PUT into its settings and answers with the whole, as the
/// computer does.
private final class FoldingBackend: Backend, @unchecked Sendable {
    private let lock = NSLock()
    private var sent: [String] = []
    private var groups: [String: JSONValue] = [:]
    private var held = false, failing = false
    var puts: [String] { lock.withLock { sent } }
    func hold() { lock.withLock { held = true } }
    func release() { lock.withLock { held = false } }
    func fail() { lock.withLock { failing = true } }
    var displayName: String { "Test" }
    var isEncrypted: Bool { false }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        guard method == "PUT", path == "/api/settings", let body else { throw URLError(.timedOut) }
        let (answer, fails) = lock.withLock {
            sent.append(String(decoding: body, as: UTF8.self))
            if !failing {
                for (k, v) in JSONValue.parse(body)?.object ?? [:] {
                    groups[k] = .object((groups[k]?.object ?? [:]).merging(v.object ?? [:]) { $1 })
                }
            }
            return (JSONValue.object(groups), failing)
        }
        while lock.withLock({ held }) { try await Task.sleep(for: .milliseconds(5)) }
        if fails { throw URLError(.networkConnectionLost) }
        return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: answer.encoded())
    }

    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        throw URLError(.timedOut)
    }

    func socket(path: String) async throws -> any BackendSocket { throw URLError(.timedOut) }
    func shutdown() async {}
}
