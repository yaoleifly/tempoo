import Foundation
import XCTest
@testable import Alma

@MainActor
final class HerdrLaterTests: XCTestCase {
    private final class MockLaterBackend: Backend, @unchecked Sendable {
        let displayName = "Test Mac"
        let isEncrypted = false
        let lock = NSLock()
        var later: [String: Double] = [:]
        /// nil: a host too old to keep them.
        var done: [String: Double]?
        /// A tab whose agent works: the host won't mark it.
        var busy: String?
        var failPut = false
        var lastPutBody: JSONValue?

        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            if path.hasPrefix("/api/herdr/done") {
                let parsed = method == "PUT" ? body.flatMap { JSONValue.parse($0) } : nil
                return lock.withLock {
                    guard done != nil else { return HTTPResponse(status: 404, headers: [:], body: Data()) }
                    if let tab = parsed?["tab"]?.string {
                        lastPutBody = parsed
                        if tab == busy {
                            let refusal: JSONValue = ["error": ["code": "busy", "message": "This chat isn't finished yet."]]
                            return HTTPResponse(status: 409, headers: [:], body: refusal.encoded())
                        }
                        if let ms = parsed?["done"]?.double {
                            done?[tab] = ms
                        } else {
                            done?[tab] = parsed?["done"]?.bool == true ? 1_800_000_000_000 : nil
                        }
                        if done?[tab] != nil { later[tab] = nil }
                    }
                    let tabs = (done ?? [:]).mapValues { JSONValue.number($0) }
                    return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: (["tabs": .object(tabs)] as JSONValue).encoded())
                }
            }
            if path.hasPrefix("/api/herdr/later") {
                if method == "PUT" {
                    let parsed = body.flatMap { JSONValue.parse($0) }
                    let fail: Bool = lock.withLock {
                        lastPutBody = parsed
                        return failPut
                    }
                    if fail { return HTTPResponse(status: 500, headers: [:], body: Data()) }
                    lock.withLock {
                        if let map = parsed?["tabs"]?.object {
                            later = map.compactMapValues { $0.double }
                        } else if let tab = parsed?["tab"]?.string {
                            if let ms = parsed?["until"]?.double, ms > 0 {
                                later[tab] = ms
                                done?[tab] = nil
                            } else {
                                later.removeValue(forKey: tab)
                            }
                        }
                    }
                }
                let tabs: [String: JSONValue] = lock.withLock {
                    later.mapValues { .number($0) }
                }
                return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: (["tabs": .object(tabs)] as JSONValue).encoded())
            }
            return HTTPResponse(status: 404, headers: [:], body: Data())
        }

        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw URLError(.unsupportedURL)
        }

        func socket(path: String) async throws -> any BackendSocket {
            throw URLError(.cannotConnectToHost)
        }

        func shutdown() async {}
    }

    func testLaterSyncApplySetCancelAndRollback() async throws {
        let backend = MockLaterBackend()
        let model = AgentsModel(backend: backend)
        XCTAssertNil(model.later)

        // Incoming WS "later" frame populates synced state.
        let t1 = Date(timeIntervalSince1970: 1_900_000_000)
        XCTAssertTrue(model.apply(["type": "later", "tabs": ["tab-1": .number(t1.timeIntervalSince1970 * 1000)]]))
        XCTAssertEqual(model.later?["tab-1"]?.timeIntervalSince1970, t1.timeIntervalSince1970)

        // Setting Later pushes PUT /api/herdr/later and updates model.
        let t2 = Date(timeIntervalSince1970: 1_900_003_600)
        try await model.setLater("tab-2", until: t2)
        XCTAssertEqual(model.later?["tab-2"]?.timeIntervalSince1970, t2.timeIntervalSince1970)
        XCTAssertEqual(backend.lock.withLock { backend.later["tab-2"] }, t2.timeIntervalSince1970 * 1000)

        // Cancelling Later sends null and clears tab-1.
        try await model.setLater("tab-1", until: nil)
        XCTAssertNil(model.later?["tab-1"])
        XCTAssertNil(backend.lock.withLock { backend.later["tab-1"] })

        // Failed PUT rolls back immediately and reloads server state.
        backend.lock.withLock { backend.failPut = true }
        do {
            try await model.setLater("tab-fail", until: t2)
            XCTFail("expected setLater failure")
        } catch {}
        XCTAssertNil(model.later?["tab-fail"])
        XCTAssertEqual(model.later?["tab-2"]?.timeIntervalSince1970, t2.timeIntervalSince1970)
    }

    func testDoneIsKeptByTheHostAndExcludesLater() async throws {
        let backend = MockLaterBackend()
        backend.done = [:]
        let model = AgentsModel(backend: backend)
        XCTAssertNil(model.doneTabs, "nothing is offered before the host has answered")

        let marked = Date(timeIntervalSince1970: 1_790_000_000)
        XCTAssertTrue(model.apply(["type": "done", "tabs": ["tab-1": .number(marked.timeIntervalSince1970 * 1000)]]))
        XCTAssertEqual(model.doneTabs, ["tab-1": marked])

        // A chat put off is put off no longer once it is Done.
        let until = Date(timeIntervalSince1970: 1_900_000_000)
        try await model.setLater("tab-2", until: until)
        try await model.setDone("tab-2", true)
        XCTAssertEqual(backend.lock.withLock { backend.lastPutBody }, ["tab": "tab-2", "done": true])
        XCTAssertEqual(model.doneTabs?["tab-2"], Date(timeIntervalSince1970: 1_800_000_000), "the host's own time")
        XCTAssertNil(model.later?["tab-2"])

        // And the other way round.
        try await model.setLater("tab-2", until: until)
        XCTAssertNil(model.doneTabs?["tab-2"])
        XCTAssertEqual(model.later?["tab-2"], until)

        // Undo of that gives the mark back as it was.
        try await model.setDone("tab-2", true, at: marked)
        XCTAssertEqual(backend.lock.withLock { backend.lastPutBody }, ["tab": "tab-2", "done": .number(1_790_000_000_000)])
        XCTAssertEqual(model.doneTabs?["tab-2"], marked)

        try await model.setDone("tab-2", false)
        XCTAssertEqual(backend.lock.withLock { backend.lastPutBody }, ["tab": "tab-2", "done": false])
        XCTAssertNil(model.doneTabs?["tab-2"])
    }

    func testAChatStillAtWorkIsNotMarkedDone() async throws {
        let backend = MockLaterBackend()
        backend.done = [:]
        backend.busy = "tab-1"
        let model = AgentsModel(backend: backend)
        let until = Date(timeIntervalSince1970: 1_900_000_000)
        try await model.setLater("tab-1", until: until)
        do {
            try await model.setDone("tab-1", true)
            XCTFail("the host refused")
        } catch let error as AgentError {
            XCTAssertEqual(error.code, "busy")
        }
        XCTAssertEqual(model.doneTabs, [:])
        XCTAssertEqual(model.later, ["tab-1": until], "still put off")
    }

    func testAHostWithoutDoneOffersNone() async {
        let backend = MockLaterBackend()
        let model = AgentsModel(backend: backend)
        do {
            try await model.setDone("tab-1", true)
            XCTFail("no such route")
        } catch {}
        XCTAssertNil(model.doneTabs)
    }

    func testNarrowScreenDenseIconsWrapInsteadOfCrushingTitle() {
        // Reproduces narrow iPhone Later row (Session #1-#4): muted + branch + PR + loop (138pt) + Tomorrow 9:00 AM (132pt) on 328pt row.
        let dense = TabRowLayoutMetrics.compute(
            totalWidth: 328,
            titleIdealWidth: 160,
            badgesIdealWidth: 138,
            trailingIdealWidth: 132,
            alignTrailingToFirstLine: true
        )
        XCTAssertTrue(dense.badgesWrapped, "dense badges must wrap off Line 1 instead of squeezing title to '...'")
        XCTAssertGreaterThanOrEqual(dense.titleWidth, 180, "title keeps full space beside trailing Later time")
        XCTAssertEqual(dense.subtitleWidth, 328, "subtitle spans full row width when trailing is aligned to Line 1")

        // Narrow iPhone Later row with 20:00 (56pt) + muted + branch + loop 20:15 (96pt) + long Chinese title (190pt).
        let loopLater = TabRowLayoutMetrics.compute(
            totalWidth: 328,
            titleIdealWidth: 190,
            badgesIdealWidth: 96,
            trailingIdealWidth: 56,
            alignTrailingToFirstLine: true
        )
        XCTAssertTrue(loopLater.badgesWrapped, "loop + mute + branch should wrap when title needs width")
        XCTAssertGreaterThanOrEqual(loopLater.titleWidth, 260)

        // Sparse row (muted + branch only = 32pt, 20:00 = 56pt): stays compact inline on 2 lines.
        let sparse = TabRowLayoutMetrics.compute(
            totalWidth: 328,
            titleIdealWidth: 180,
            badgesIdealWidth: 32,
            trailingIdealWidth: 56,
            alignTrailingToFirstLine: true
        )
        XCTAssertFalse(sparse.badgesWrapped, "sparse badges stay inline when title still has generous room")
        XCTAssertGreaterThanOrEqual(sparse.titleWidth, 220)

        // Short title ("11", 20pt) with dense badges still fits cleanly on 1 line without wrapping needlessly.
        let shortTitle = TabRowLayoutMetrics.compute(
            totalWidth: 328,
            titleIdealWidth: 20,
            badgesIdealWidth: 96,
            trailingIdealWidth: 56,
            alignTrailingToFirstLine: true
        )
        XCTAssertFalse(shortTitle.badgesWrapped)
    }
}
