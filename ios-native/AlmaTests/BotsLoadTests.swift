import XCTest
@testable import Alma

/// The bots' and rooms' chats are left out of the projects only once the
/// phone knows whose they are: a slow, busy or half-answering Mac left them
/// all in "Default" (Discord: Elon#24).
@MainActor
final class BotsLoadTests: XCTestCase {
    private let bots: JSONValue = ["bots": [["id": "mia", "slug": "mia", "name": "Mia", "enabled": true, "dmThreadId": "dm1"]], "templates": [["id": "t", "name": "T"]]]
    private let rooms: JSONValue = ["rooms": [["threadId": "r1", "title": "War room", "members": [["botId": "mia", "name": "Mia"]], "runtime": ["thinkingBotIds": ["mia"]]]]]
    private let groups: JSONValue = ["targets": [], "memberships": [], "bindings": []]

    private func mac() -> BotsMac {
        BotsMac(["/api/bots?all=1": bots, "/api/rooms": rooms, "/api/groups/targets": groups])
    }

    private func dir() -> URL {
        let d = FileManager.default.temporaryDirectory.appendingPathComponent("bots-load-\(UUID().uuidString)")
        addTeardownBlock { try? FileManager.default.removeItem(at: d) }
        return d
    }

    private func until(_ what: String, _ ok: () -> Bool) async throws {
        for _ in 0..<400 {
            if ok() { return }
            try await Task.sleep(for: .milliseconds(10))
        }
        XCTFail(what)
    }

    private func inCards(_ m: BotsModel) -> Set<String> {
        guard BotsSidebar.shows(supported: m.supported, loaded: m.loaded, bots: m.bots) else { return [] }
        return BotsSidebar.cardThreadIds(bots: m.bots, rooms: m.rooms)
    }

    func testAFailedListOfGroupsKeepsNoBotFromItsPlace() async throws {
        let mac = mac(), m = BotsModel()
        m.retryDelays = [.milliseconds(20), .milliseconds(20)]
        mac.answer("/api/groups/targets", nil)
        let api = AlmaAPI(backend: mac)
        let read = await m.refresh(api)
        XCTAssertFalse(read)
        XCTAssertEqual(inCards(m), ["dm1", "r1"])
        XCTAssertNotNil(m.lastError)

        // Asked for by the app, it is tried again until it is whole.
        m.scheduleRefresh(api)
        try await until("tried again") { mac.asked("/api/groups/targets") >= 3 }
        mac.answer("/api/groups/targets", groups)
        m.scheduleRefresh(api)
        try await until("whole") { m.lastError == nil }
    }

    func testAFailedListOfRoomsLeavesTheLastOne() async throws {
        let mac = mac(), m = BotsModel(), api = AlmaAPI(backend: mac)
        let first = await m.refresh(api)
        XCTAssertTrue(first)
        mac.answer("/api/rooms", nil)
        let second = await m.refresh(api)
        XCTAssertFalse(second)
        XCTAssertEqual(m.rooms.map(\.threadId), ["r1"])
        XCTAssertEqual(inCards(m), ["dm1", "r1"])
    }

    func testAFirstReadThatFailsIsTriedAgain() async throws {
        let mac = mac(), m = BotsModel()
        m.retryDelays = [.milliseconds(20), .milliseconds(20), .milliseconds(20)]
        mac.answer("/api/bots?all=1", nil)
        m.scheduleRefresh(AlmaAPI(backend: mac))
        try await until("asked") { mac.asked("/api/bots?all=1") >= 1 }
        XCTAssertFalse(m.loaded)
        mac.answer("/api/bots?all=1", bots)
        try await until("loaded") { m.loaded }
        XCTAssertEqual(inCards(m), ["dm1", "r1"])
    }

    /// A room at work sends an event every few hundred milliseconds; the
    /// read under way is let finish.
    func testARoomThatTalksDoesNotHoldTheListsBack() async throws {
        let mac = mac(), m = BotsModel(), api = AlmaAPI(backend: mac)
        mac.delay = .milliseconds(200)
        for _ in 0..<20 {
            m.scheduleRefresh(api)
            try await Task.sleep(for: .milliseconds(50))
        }
        XCTAssertEqual(inCards(m), ["dm1", "r1"])
        // And what the events were about is read after them.
        let before = mac.asked("/api/rooms")
        XCTAssertLessThan(before, 12)
        m.scheduleRefresh(api)
        try await until("one more") { mac.asked("/api/rooms") > before }
    }

    func testTheChatsAreInTheirPlaceBeforeTheMacAnswers() async throws {
        let d = dir(), m = BotsModel()
        m.cache = ThreadCache(dir: d)
        let read = await m.refresh(AlmaAPI(backend: mac()))
        XCTAssertTrue(read)
        ThreadCache.flushForTesting()

        let next = BotsModel()
        next.restore(ThreadCache(dir: d).bots())
        XCTAssertEqual(inCards(next), ["dm1", "r1"])
        XCTAssertEqual(next.bots, m.bots)
        XCTAssertNil(next.rooms.first?.thinkingBotIds, "who was thinking then says nothing about now")

        // A Mac whose server for bots isn't running answers 404: the lists
        // stay, here and in the phone's copy, and the page says why.
        let out = BotsMac([:])
        out.missing = true
        next.cache = ThreadCache(dir: d)
        _ = await next.refresh(AlmaAPI(backend: out))
        XCTAssertTrue(next.supported)
        XCTAssertEqual(inCards(next), ["dm1", "r1"])
        XCTAssertNotNil(next.listError)
        ThreadCache.flushForTesting()
        XCTAssertNotNil(ThreadCache(dir: d).bots())

        _ = await next.refresh(AlmaAPI(backend: mac()))
        XCTAssertNil(next.listError)
    }

    func testAMacWithoutBotsSaysSo() async {
        let old = BotsMac([:]), m = BotsModel()
        old.missing = true
        _ = await m.refresh(AlmaAPI(backend: old))
        XCTAssertFalse(m.supported)
        XCTAssertTrue(m.loaded)
        XCTAssertNotNil(m.listError)
    }

    /// An answer that isn't the list is a failed read, not an empty list.
    func testAnAnswerWithoutTheListEmptiesNothing() async {
        let mac = mac(), m = BotsModel(), api = AlmaAPI(backend: mac)
        _ = await m.refresh(api)
        mac.answer("/api/bots?all=1", ["ok": true])
        mac.answer("/api/rooms", ["ok": true])
        let read = await m.refresh(api)
        XCTAssertFalse(read)
        XCTAssertEqual(inCards(m), ["dm1", "r1"])
        XCTAssertNotNil(m.listError)
    }

    func testRoomsThatTakeLongDoNotHoldTheBotsBack() async throws {
        let mac = mac(), m = BotsModel()
        mac.slow = ["/api/rooms": .milliseconds(600)]
        let read = Task { await m.refresh(AlmaAPI(backend: mac)) }
        try await until("the bots") { !m.bots.isEmpty }
        XCTAssertTrue(m.rooms.isEmpty)
        XCTAssertFalse(m.loaded, "the chat list waits for whose chats are a room's")
        _ = await read.value
        XCTAssertEqual(inCards(m), ["dm1", "r1"])
    }

    /// An order shows at once, stands while a list read before it comes in,
    /// and goes back when the computer can't keep it. A computer that keeps
    /// none says nothing of one.
    func testAnOrderOfBotsIsShownAtOnceAndKept() async throws {
        func list(_ ids: [String], _ arranged: Bool?) -> JSONValue {
            var o: [String: JSONValue] = ["bots": .array(ids.map { ["id": .string($0), "slug": .string($0), "name": .string($0), "enabled": true] }),
                                          "templates": [["id": "t", "name": "T"]]]
            if let arranged { o["arranged"] = .bool(arranged) }
            return .object(o)
        }
        let mac = mac(), m = BotsModel(), api = AlmaAPI(backend: mac)
        mac.answer("/api/bots?all=1", list(["alma", "a", "b", "c"], nil))
        _ = await m.refresh(api)
        XCTAssertNil(m.arranged)
        mac.answer("/api/bots?all=1", list(["alma", "a", "b", "c"], false))
        _ = await m.refresh(api)
        XCTAssertEqual(m.arranged, false)

        mac.slow = ["/api/bots/order": .milliseconds(200)]
        mac.answer("/api/bots/order", ["success": true])
        m.order(["c", "a", "b"], api) { XCTFail($0) }
        XCTAssertEqual(m.bots.map(\.id), ["alma", "c", "a", "b"])
        XCTAssertEqual(m.arranged, true)
        _ = await m.refresh(api)
        XCTAssertEqual(m.bots.map(\.id), ["alma", "c", "a", "b"], "a list from before the order put the old one back")
        mac.answer("/api/bots?all=1", list(["alma", "c", "a", "b"], true))
        let reads = mac.asked("/api/bots?all=1")
        try await until("read again") { mac.asked("/api/bots?all=1") > reads }
        XCTAssertEqual(mac.sent("/api/bots/order"), ["ids": ["c", "a", "b"]])

        mac.answer("/api/bots/order", nil)
        var why: String?
        m.order(["b", "c", "a"], api) { why = $0 }
        XCTAssertEqual(m.bots.map(\.id), ["alma", "b", "c", "a"])
        try await until("refused") { why != nil }
        XCTAssertEqual(m.bots.map(\.id), ["alma", "c", "a", "b"])
        XCTAssertEqual(m.arranged, true)
    }

    func testAnotherMacsAnswerIsNotTaken() async throws {
        let mac = mac(), m = BotsModel(), api = AlmaAPI(backend: mac)
        mac.delay = .milliseconds(150)
        let late = Task { await m.refresh(api) }
        try await until("asked") { mac.asked("/api/bots?all=1") == 1 }
        m.clear()
        let read = await late.value
        XCTAssertFalse(read)
        XCTAssertFalse(m.loaded)
        XCTAssertTrue(m.bots.isEmpty)
        XCTAssertTrue(m.rooms.isEmpty)
    }
}

private final class BotsMac: Backend, @unchecked Sendable {
    private let lock = NSLock()
    private var answers: [String: JSONValue]
    private var counts: [String: Int] = [:]
    private var bodies: [String: JSONValue] = [:]
    var delay: Duration?
    var slow: [String: Duration] = [:]
    /// An Alma without bots.
    var missing = false
    var displayName: String { "Test" }
    var isEncrypted: Bool { false }

    init(_ answers: [String: JSONValue]) { self.answers = answers }

    func answer(_ path: String, _ j: JSONValue?) { lock.withLock { answers[path] = j } }
    func sent(_ path: String) -> JSONValue? { lock.withLock { bodies[path] } }
    func asked(_ path: String) -> Int { lock.withLock { counts[path] ?? 0 } }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        let j = lock.withLock { () -> JSONValue? in
            counts[path, default: 0] += 1
            if let body { bodies[path] = JSONValue.parse(String(decoding: body, as: UTF8.self)) }
            return answers[path]
        }
        if let delay = slow[path] ?? delay { try await Task.sleep(for: delay) }
        guard let j else { return HTTPResponse(status: missing ? 404 : 500, headers: [:], body: Data()) }
        return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: j.encoded())
    }

    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        throw URLError(.timedOut)
    }

    func socket(path: String) async throws -> any BackendSocket { throw URLError(.timedOut) }
    func shutdown() async {}
}
