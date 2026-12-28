import XCTest
@testable import Alma

/// A chat is made ready while the finger is still on its row
/// (postmortem/487): which touches count, what is asked of the Mac, and
/// what becomes of a chat nobody opened.
@MainActor
final class BeforeTapTests: XCTestCase {
    // MARK: Which touches count

    private final class Finger: UITouch {
        var at = CGPoint(x: 100, y: 100)
        override func location(in view: UIView?) -> CGPoint { at }
    }

    private var readied = 0

    private func recognizer(in view: UIView = UIView()) -> RestRecognizer {
        let r = RestRecognizer()
        readied = 0
        r.ready = { [unowned self] in self.readied += 1 }
        view.addGestureRecognizer(r)
        return r
    }

    private func pause(_ seconds: TimeInterval) { RunLoop.main.run(until: Date().addingTimeInterval(seconds)) }

    func testAFingerAtRestIsEnoughAndCountsOnce() {
        let r = recognizer(), f = Finger()
        r.touchesBegan([f], with: UIEvent())
        XCTAssertEqual(readied, 0, "a flick lands like this too")
        pause(0.1)
        XCTAssertEqual(readied, 1, "ready before the finger lifts")
        r.touchesEnded([f], with: UIEvent())
        XCTAssertEqual(readied, 1)
    }

    func testAQuickTapCountsAtItsLift() {
        let r = recognizer(), f = Finger()
        r.touchesBegan([f], with: UIEvent())
        r.touchesEnded([f], with: UIEvent())
        XCTAssertEqual(readied, 1)
        pause(0.1)
        XCTAssertEqual(readied, 1)
    }

    func testAFingerThatSetsOffAsksForNothing() {
        let r = recognizer(), f = Finger()
        r.touchesBegan([f], with: UIEvent())
        f.at.y -= RestRecognizer.slop + 1
        r.touchesMoved([f], with: UIEvent())
        pause(0.1)
        r.touchesEnded([f], with: UIEvent())
        XCTAssertEqual(readied, 0)
    }

    func testAFingerThatTremblesStillRests() {
        let r = recognizer(), f = Finger()
        r.touchesBegan([f], with: UIEvent())
        f.at.y -= 2
        r.touchesMoved([f], with: UIEvent())
        pause(0.1)
        XCTAssertEqual(readied, 1)
    }

    func testASecondFingerAndATakenTouchAskForNothing() {
        var r = recognizer()
        r.touchesBegan([Finger()], with: UIEvent())
        r.touchesBegan([Finger()], with: UIEvent())
        pause(0.1)
        XCTAssertEqual(readied, 0)

        r = recognizer()
        let f = Finger()
        r.touchesBegan([f], with: UIEvent())
        r.touchesCancelled([f], with: UIEvent())
        pause(0.1)
        XCTAssertEqual(readied, 0)
    }

    private final class Gliding: UIScrollView {
        override var isDecelerating: Bool { true }
    }

    func testStoppingAGlidingListOpensNothing() {
        let list = Gliding(), row = UIView()
        list.addSubview(row)
        let r = recognizer(in: row), f = Finger()
        r.touchesBegan([f], with: UIEvent())
        pause(0.1)
        r.touchesEnded([f], with: UIEvent())
        XCTAssertEqual(readied, 0)
    }

    func testItNeverStandsInTheWay() {
        let r = recognizer()
        XCTAssertFalse(r.canPrevent(UITapGestureRecognizer()))
        XCTAssertFalse(r.canBePrevented(by: UIPanGestureRecognizer()))
        XCTAssertFalse(r.cancelsTouchesInView)
        XCTAssertFalse(r.delaysTouchesBegan)
        XCTAssertFalse(r.delaysTouchesEnded)
    }

    // MARK: What it makes ready

    private final class FakeBackend: Backend, @unchecked Sendable {
        var asked: [String] = []
        var displayName: String { "fake" }
        var isEncrypted: Bool { true }
        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            let parts = path.split(separator: "?")[0].split(separator: "/").map(String.init)
            guard method == "GET", parts.count == 3, parts[1] == "threads" else {
                return HTTPResponse(status: 404, headers: [:], body: Data(#"{"error":"nope"}"#.utf8))
            }
            let id = parts[2]
            await MainActor.run { asked.append(id) }
            try await Task.sleep(for: .milliseconds(50))
            let rows: [[String: Any]] = (0..<2).map { i in
                ["id": "\(id)--m\(i)", "threadId": id, "message": ["id": "m\(i)", "role": i == 0 ? "user" : "assistant", "parts": [["type": "text", "text": "row \(i)"]]]]
            }
            let thread: [String: Any] = ["id": id, "title": "Chat", "model": "p:m", "isGenerating": id.contains("busy"), "isFavorited": false, "isIncognito": false,
                                         "createdAt": "2026-12-20T10:00:00.000Z", "updatedAt": "2026-12-22T10:00:00.000Z",
                                         "metadata": ["activePath": rows.map { $0["id"]! }], "messages": rows]
            return HTTPResponse(status: 200, headers: [:], body: try JSONSerialization.data(withJSONObject: thread))
        }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw RelayError.notConnected
        }
        func socket(path: String) async throws -> any BackendSocket { throw RelayError.notConnected }
        func shutdown() async {}
    }

    /// ThreadModel holds its app unowned: the test keeps it alive.
    private var app: AppModel!

    private func start() -> FakeBackend {
        // A simulator the UI tests ran on still knows their computer: the app
        // would connect to it and read its open chats once more.
        let known = UserDefaults.standard.data(forKey: "pairings.v2")
        UserDefaults.standard.removeObject(forKey: "pairings.v2")
        defer { UserDefaults.standard.set(known, forKey: "pairings.v2") }
        app = AppModel()
        let backend = FakeBackend()
        app.useBackendForTesting(backend)
        return backend
    }

    private func wait(_ timeout: TimeInterval = 5, until done: () -> Bool) async {
        let limit = Date().addingTimeInterval(timeout)
        while !done(), Date() < limit { try? await Task.sleep(for: .milliseconds(20)) }
    }

    private func id(_ name: String) -> String { "\(name)-\(UUID().uuidString.prefix(8))" }

    func testThePageGetsTheReadiedChatAndAsksForNothingMore() async {
        let backend = start(), a = id("ready")
        app.readyThread(a)
        app.readyThread(a)
        await wait { !backend.asked.isEmpty }
        let page = app.threadModel(for: a), lease = ThreadModelLease()
        lease.bind(page, app: app)
        await wait { page.loaded }
        XCTAssertEqual(page.messages.count, 2)
        XCTAssertEqual(backend.asked, [a], "the touch's fetch is the page's")

        // The touch's own two seconds end; the page keeps its chat.
        try? await Task.sleep(for: AppModel.readiedStays + .milliseconds(300))
        XCTAssertTrue(app.isHolding(page))
        XCTAssertTrue(app.threadModel(for: a) === page)
        lease.release()
        XCTAssertFalse(app.isHolding(page), "the page was the only one left holding it")
        XCTAssertFalse(app.threadModel(for: a) === page)
    }

    func testAChatNobodyOpenedIsLetGo() async {
        let backend = start(), a = id("ready"), busy = id("busy")
        for name in [a, busy] {
            app.readyThread(name)
            await wait { backend.asked.last == name }
            weak var m = app.threadModel(for: name)
            await wait { m?.loaded == true }
            XCTAssertNotNil(m)
            await wait { m == nil }
            XCTAssertNil(m, "\(name) stayed")
        }
    }

    func testOnlyTheLastRowTouchedIsKept() async {
        let backend = start(), ids = (0..<5).map { id("ready\($0)") }
        app.readyThread(ids[0])
        weak var first = app.threadModel(for: ids[0])
        await wait { first?.loaded == true }
        for i in ids.dropFirst() { app.readyThread(i) }
        await wait { first == nil }
        XCTAssertNil(first)
        await wait { backend.asked.last == ids[4] }
        XCTAssertEqual(Set(backend.asked).count, backend.asked.count, "each at most once")
    }

    func testAnOpenChatAndPagesThatAreNoChatAreLeftAlone() async {
        let backend = start(), a = id("open")
        let page = app.threadModel(for: a), lease = ThreadModelLease()
        lease.bind(page, app: app)
        await wait { page.loaded }
        app.readyThread(a)
        app.readyThread("draft-1")
        app.readyThread(AgentRoute.home)
        try? await Task.sleep(for: .milliseconds(200))
        XCTAssertEqual(backend.asked, [a])
        XCTAssertTrue(app.isHolding(page))
        lease.release()
    }
}
