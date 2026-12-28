import XCTest
@testable import Alma

/// Thread-list fetches are coalesced: one at a time, and the triggers that
/// arrive while one runs share a single trailing run (Discord: pseudoyu,
/// GET /api/threads 150-600 times a minute through the relay).
@MainActor
final class ListFetchesTests: XCTestCase {
    /// Records the runs; with `hold`, the first one waits on `release()`.
    @MainActor private final class Fetcher {
        var ran: [ListFetch] = []
        let hold: Bool
        private var gate: CheckedContinuation<Void, Never>?
        init(hold: Bool) { self.hold = hold }
        var holding: Bool { gate != nil }
        func op(_ k: ListFetch) async {
            ran.append(k)
            if hold, ran.count == 1 { await withCheckedContinuation { gate = $0 } }
        }
        func release() { gate?.resume(); gate = nil }
    }

    private func settle() async { for _ in 0..<50 { await Task.yield() } }

    func testTriggersDuringAFetchShareOneTrailingRun() async {
        let f = ListFetches<ListFetch>()
        let x = Fetcher(hold: true)
        let first = Task { await f.run(.bootstrap) { await x.op($0) } }
        while !x.holding { await Task.yield() }
        // A reconnect and a few more while the bootstrap is still out.
        var others: [Task<Void, Never>] = []
        for _ in 0..<5 { others.append(Task { await f.run(.refresh) { await x.op($0) } }) }
        await settle()
        x.release()
        await first.value
        for t in others { await t.value }
        XCTAssertEqual(x.ran, [.bootstrap, .refresh], "six triggers, two fetches")
        XCTAssertEqual(f.runs, 2)
    }

    func testTheTrailingRunIsTheLargestKindAskedFor() async {
        let f = ListFetches<ListFetch>()
        let x = Fetcher(hold: true)
        let first = Task { await f.run(.refresh) { await x.op($0) } }
        while !x.holding { await Task.yield() }
        let a = Task { await f.run(.refresh) { await x.op($0) } }
        let b = Task { await f.run(.bootstrap) { await x.op($0) } }
        await settle()
        x.release()
        await first.value; await a.value; await b.value
        XCTAssertEqual(x.ran, [.refresh, .bootstrap])
    }

    func testSequentialTriggersEachFetch() async {
        let f = ListFetches<ListFetch>()
        let x = Fetcher(hold: false)
        await f.run(.refresh) { await x.op($0) }
        await f.run(.refresh) { await x.op($0) }
        XCTAssertEqual(x.ran, [.refresh, .refresh], "nothing is skipped once a fetch is done")
    }

    @MainActor private final class Asked { var n = 0 }

    func testAFailedFetchIsAskedAgainUntilItWorks() async {
        let f = RetriedFetch(base: 0.05, cap: 0.1)
        let asked = Asked()
        let op: @MainActor () async -> Bool = { asked.n += 1; return asked.n == 4 }
        await f.run(op)
        // Another trigger, before the wait is over: no second wait beside it.
        await f.run(op)
        XCTAssertEqual(asked.n, 2)
        let end = Date().addingTimeInterval(8)
        while asked.n < 4, Date() < end { try? await Task.sleep(for: .milliseconds(10)) }
        try? await Task.sleep(for: .milliseconds(400))
        XCTAssertEqual(asked.n, 4, "asked again after it worked, or by two waits at once")
        asked.n = 0
        await f.run(op)
        f.stop()
        try? await Task.sleep(for: .milliseconds(400))
        XCTAssertEqual(asked.n, 1, "asked again after the computer was left")
    }
}
