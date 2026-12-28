import XCTest
@testable import Alma

/// issue #118: a phone whose link was reset (LAN direct, code 1006) missed
/// the approval card's `show` frame; a push woke it for the card, but
/// opening the chat showed nothing to allow. Opening a chat (a notification
/// tap), a resume and a socket (re)connect now pull what the Mac waits on; a
/// failed read is retried; and a `show` / `resolved` frame that lands while
/// the read is in flight is replayed over its answer instead of being wiped
/// or revived by it.
@MainActor
final class PendingApprovalsSyncTests: XCTestCase {
    /// Holds a read in flight so the test can deliver a frame before it is
    /// answered, then let the answer through.
    private actor Gate {
        private var arrived = false
        private var released = false
        private var arrivalWaiters: [CheckedContinuation<Void, Never>] = []
        private var releaseWaiters: [CheckedContinuation<Void, Never>] = []

        func waitArrival() async {
            if arrived { return }
            await withCheckedContinuation { arrivalWaiters.append($0) }
        }

        func arriveAndWait() async {
            arrived = true
            for w in arrivalWaiters { w.resume() }
            arrivalWaiters.removeAll()
            if !released {
                await withCheckedContinuation { releaseWaiters.append($0) }
            }
        }

        func release() {
            released = true
            for w in releaseWaiters { w.resume() }
            releaseWaiters.removeAll()
        }
    }

    private final class FakeBackend: Backend, @unchecked Sendable {
        enum Reply {
            case ok(Data)
            case failure(String)
        }

        private let lock = NSLock()
        private var approvalReplies: [Reply] = []
        private var approvalGets = 0
        private var approvalCompleted = 0
        private var questionGets = 0
        private var gate: Gate?

        func setApprovals(_ rows: [[String: Any]]) {
            let data = (try? JSONSerialization.data(withJSONObject: rows)) ?? Data("[]".utf8)
            lock.withLock { approvalReplies = [.ok(data)] }
        }

        func setApprovalReplies(_ replies: [Reply]) {
            lock.withLock { approvalReplies = replies }
        }

        func setGate(_ gate: Gate?) {
            lock.withLock { self.gate = gate }
        }

        var approvalRequestCount: Int { lock.withLock { approvalGets } }
        var completedApprovalRequests: Int { lock.withLock { approvalCompleted } }
        var questionRequestCount: Int { lock.withLock { questionGets } }

        var displayName: String { "fake" }
        var isEncrypted: Bool { true }

        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            if method == "GET", path == "/api/handoff/tool-approvals" {
                let (reply, gate): (Reply?, Gate?) = lock.withLock {
                    approvalGets += 1
                    let reply = approvalReplies.isEmpty ? nil : approvalReplies.removeFirst()
                    return (reply, self.gate)
                }
                if let gate { await gate.arriveAndWait() }
                lock.withLock { approvalCompleted += 1 }
                switch reply {
                case .ok(let data)?:
                    return HTTPResponse(status: 200, headers: [:], body: data)
                case .failure(let why)?:
                    throw RelayError.closed(why)
                case nil:
                    return HTTPResponse(status: 200, headers: [:], body: Data("[]".utf8))
                }
            }
            if method == "GET", path == "/api/handoff/user-questions" {
                lock.withLock { questionGets += 1 }
                return HTTPResponse(status: 200, headers: [:], body: Data("[]".utf8))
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

    private func wait(_ timeout: TimeInterval = 5, until done: () -> Bool) async {
        let limit = Date().addingTimeInterval(timeout)
        while !done(), Date() < limit { try? await Task.sleep(for: .milliseconds(20)) }
    }

    private func row(_ requestId: String, thread: String, call: String, command: String = "rm -rf build") -> [String: Any] {
        ["requestId": requestId, "threadId": thread, "title": "Allow Bash Command?", "message": "Remove build",
         "type": "warning", "metadata": ["toolCallId": call, "command": command, "description": "Remove build"]]
    }

    private func frame(_ r: [String: Any]) throws -> JSONValue {
        try XCTUnwrap(JSONValue.parse(try JSONSerialization.data(withJSONObject: r)))
    }

    private func makeApp(_ backend: FakeBackend) -> AppModel {
        let app = AppModel()
        self.app = app
        app.useBackendForTesting(backend)
        return app
    }

    /// A notification tap (or any way into a chat) reaches `open(threadId:)`:
    /// the card the Mac waits on is pulled at once, so it shows over the
    /// composer.
    func testOpeningAChatPullsTheWaitingApproval() async throws {
        let tid = "sync-open-\(UUID().uuidString.prefix(8))"
        let backend = FakeBackend()
        backend.setApprovals([row("r-open", thread: tid, call: "call-open")])
        let app = makeApp(backend)
        app.open(threadId: tid)
        await wait { app.pendingApprovals.contains { $0.requestId == "r-open" } }
        XCTAssertEqual(app.pendingApprovals.map(\.requestId), ["r-open"])
        XCTAssertEqual(app.composerApprovals(threadId: tid, personal: false).map(\.requestId), ["r-open"])
        XCTAssertEqual(app.pendingApproval(forToolCalls: ["call-open"])?.requestId, "r-open")
        XCTAssertGreaterThanOrEqual(backend.approvalRequestCount, 1)
    }

    /// A link reset mid-read fails the GET: the read is retried instead of
    /// leaving the list empty until the socket happens to reconnect.
    func testAFailedReadIsRetried() async throws {
        let tid = "sync-retry-\(UUID().uuidString.prefix(8))"
        let rows = try JSONSerialization.data(withJSONObject: [row("r-retry", thread: tid, call: "call-retry")])
        let backend = FakeBackend()
        backend.setApprovalReplies([.failure("Relay connection closed (1006)"), .ok(rows)])
        let app = makeApp(backend)
        app.open(threadId: tid)
        await wait(5) { app.pendingApprovals.contains { $0.requestId == "r-retry" } }
        XCTAssertEqual(app.pendingApprovals.map(\.requestId), ["r-retry"])
        XCTAssertEqual(backend.approvalRequestCount, 2, "one failed read, one retry")
    }

    /// A `show` frame that lands while the GET is in flight survives its
    /// (older) answer.
    func testAShowArrivingDuringTheReadIsNotWipedByIt() async throws {
        let tid = "sync-show-\(UUID().uuidString.prefix(8))"
        let gate = Gate()
        let backend = FakeBackend()
        backend.setGate(gate)
        backend.setApprovals([]) // the answer predates the card
        let app = makeApp(backend)
        app.open(threadId: tid)
        await gate.waitArrival()
        app.devDeliverApproval(.show(try frame(row("r-show", thread: tid, call: "call-show"))))
        await gate.release()
        await wait { backend.completedApprovalRequests >= 1 }
        try? await Task.sleep(for: .milliseconds(100))
        XCTAssertEqual(app.pendingApprovals.map(\.requestId), ["r-show"], "the stale answer did not wipe the card")
    }

    /// A `resolved` frame that lands while the GET is in flight is not
    /// revived by its (older) answer.
    func testAResolvedArrivingDuringTheReadIsNotRevivedByIt() async throws {
        let tid = "sync-resolved-\(UUID().uuidString.prefix(8))"
        let gate = Gate()
        let backend = FakeBackend()
        backend.setGate(gate)
        backend.setApprovals([row("r-resolved", thread: tid, call: "call-resolved")])
        let app = makeApp(backend)
        app.open(threadId: tid)
        await gate.waitArrival()
        app.devDeliverApproval(.resolved(requestId: "r-resolved"))
        await gate.release()
        await wait { backend.completedApprovalRequests >= 1 }
        try? await Task.sleep(for: .milliseconds(100))
        XCTAssertTrue(app.pendingApprovals.isEmpty, "the stale answer did not revive the answered card")
    }
}
