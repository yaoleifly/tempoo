import XCTest
@testable import Alma

/// The files agents send: a transfer that stops goes on from there, and a
/// file that is here isn't fetched again. Android's twin is SentStoreTest.kt.
final class SentStoreTests: XCTestCase {
    private var root: URL!

    override func setUp() {
        root = FileManager.default.temporaryDirectory.appendingPathComponent("sent-\(UUID().uuidString)", isDirectory: true)
    }

    override func tearDown() { try? FileManager.default.removeItem(at: root) }

    private struct Dropped: Error {}

    /// A computer with one file, answering as Go's http.ServeContent does.
    private actor Computer {
        var data: Data
        var modified: String?
        var status: Int?
        var off = false
        var dropAfter: Int?
        /// The body just ends instead of failing.
        var quietly = false
        private(set) var asked: [[String: String]] = []

        init(_ data: Data, modified: String? = "Mon, 28 Dec 2026 10:00:00 GMT") { (self.data, self.modified) = (data, modified) }

        func set(_ change: @Sendable (isolated Computer) -> Void) { change(self) }

        func open(_ headers: [String: String]) throws -> SentStore.Answer {
            asked.append(headers)
            if off { throw Dropped() }
            if let status { return answer(status, [:], Data(#"{"error":"no"}"#.utf8)) }
            var h = ["Content-Type": "application/octet-stream"]
            if let modified { h["Last-Modified"] = modified }
            if let modified, headers["If-Modified-Since"] == modified { return answer(304, h, Data()) }
            if let range = headers["Range"], let modified, headers["If-Range"] == modified {
                let from = Int(range.dropFirst("bytes=".count).dropLast())!
                if from >= data.count { return answer(416, ["Content-Range": "bytes */\(data.count)"], Data()) }
                h["Content-Range"] = "bytes \(from)-\(data.count - 1)/\(data.count)"
                h["Content-Length"] = "\(data.count - from)"
                return answer(206, h, data.suffix(from: from))
            }
            h["Content-Length"] = "\(data.count)"
            return answer(200, h, data)
        }

        private func answer(_ status: Int, _ headers: [String: String], _ body: Data) -> SentStore.Answer {
            let (stream, c) = AsyncThrowingStream<Data, Error>.makeStream()
            let sent = dropAfter.map { min($0, body.count) } ?? body.count
            let bytes = Data(body)
            for at in stride(from: 0, to: sent, by: 1000) { c.yield(bytes[at ..< min(at + 1000, sent)]) }
            if dropAfter != nil, !quietly { c.finish(throwing: Dropped()) } else { c.finish() }
            return (RelayResponseHead(status: status, headers: headers), stream)
        }
    }

    private final class Told: @unchecked Sendable {
        private let lock = NSLock()
        private var list: [(Int64, Int64?)] = []
        var all: [(Int64, Int64?)] { lock.withLock { list } }
        func add(_ got: Int64, _ total: Int64?) { lock.withLock { list.append((got, total)) } }
    }

    private func bytes(_ n: Int, _ seed: Int = 0) -> Data { Data((0 ..< n).map { UInt8(truncatingIfNeeded: $0 * 31 + seed) }) }

    private func get(_ c: Computer, name: String = "app.apk", key: String = "k", cap: Int64 = 1 << 30, told: Told = Told()) async throws -> URL {
        try await SentStore(root: root, cap: cap).fetch(key: key, name: name, open: { try await c.open($0) }, progress: { told.add($0, $1) })
    }

    private func stops(_ c: Computer, file: StaticString = #filePath, line: UInt = #line) async {
        do { _ = try await get(c); XCTFail("came whole", file: file, line: line) } catch {}
    }

    func testGoesOnWhereItStopped() async throws {
        let all = bytes(50_000)
        let c = Computer(all)
        await c.set { $0.dropAfter = 20_500 }
        await stops(c)
        await c.set { $0.dropAfter = nil }
        let told = Told()
        let file = try await get(c, told: told)
        XCTAssertEqual(try Data(contentsOf: file), all)
        XCTAssertEqual(file.lastPathComponent, "app.apk")
        let last = await c.asked.last
        XCTAssertEqual(last?["Range"], "bytes=20500-")
        XCTAssertEqual(last?["Accept-Encoding"], "identity")
        XCTAssertEqual(told.all.first?.0, 20_500)
        XCTAssertEqual(told.all.first?.1, 50_000)
        XCTAssertEqual(told.all.last?.0, 50_000)
    }

    func testAShortBodyIsNotTheFile() async throws {
        let all = bytes(9_000)
        let c = Computer(all)
        await c.set { $0.dropAfter = 4_000; $0.quietly = true }
        await stops(c)
        await c.set { $0.dropAfter = nil }
        let file = try await get(c)
        XCTAssertEqual(try Data(contentsOf: file), all)
        let last = await c.asked.last
        XCTAssertEqual(last?["Range"], "bytes=4000-")
    }

    func testAChangedFileStartsOver() async throws {
        let c = Computer(bytes(9_000))
        await c.set { $0.dropAfter = 4_000 }
        await stops(c)
        let new = bytes(7_000, 5)
        await c.set { $0.dropAfter = nil; $0.data = new; $0.modified = "Tue, 29 Dec 2026 10:00:00 GMT" }
        let file = try await get(c)
        XCTAssertEqual(try Data(contentsOf: file), new)
        let asked = await c.asked.count
        XCTAssertEqual(asked, 2)
    }

    func testAFileHereIsNotFetchedAgain() async throws {
        let all = bytes(5_000)
        let c = Computer(all)
        _ = try await get(c)
        let told = Told()
        _ = try await get(c, told: told)
        let last = await c.asked.last
        XCTAssertEqual(last?["If-Modified-Since"], "Mon, 28 Dec 2026 10:00:00 GMT")
        XCTAssertTrue(told.all.isEmpty)
        // Out of reach, or gone from the computer: the one here does.
        await c.set { $0.off = true }
        let away = try await get(c)
        XCTAssertEqual(try Data(contentsOf: away), all)
        await c.set { $0.off = false; $0.status = 404 }
        let gone = try await get(c)
        XCTAssertEqual(try Data(contentsOf: gone), all)
        // Another by now.
        let new = bytes(6_000, 3)
        await c.set { $0.status = nil; $0.data = new; $0.modified = "Tue, 29 Dec 2026 10:00:00 GMT" }
        let changed = try await get(c)
        XCTAssertEqual(try Data(contentsOf: changed), new)
    }

    /// What never changes under its name isn't asked after at all.
    func testAFixedFileIsNotAskedAfter() async throws {
        let all = bytes(5_000)
        let c = Computer(all, modified: nil)
        func one() async throws -> URL {
            try await SentStore(root: root).fetch(key: "k", name: "a.mp4", fixed: true, open: { try await c.open($0) })
        }
        await c.set { $0.dropAfter = 2_000 }
        do { _ = try await one(); XCTFail("came whole") } catch {}
        await c.set { $0.dropAfter = nil }
        let whole = try await one()
        XCTAssertEqual(try Data(contentsOf: whole), all)
        await c.set { $0.off = true }
        let again = try await one()
        XCTAssertEqual(try Data(contentsOf: again), all)
        let asked = await c.asked.count
        XCTAssertEqual(asked, 2)
    }

    func testAComputerThatDoesNotAnswerIsNotWaitedFor() async throws {
        let all = bytes(5_000)
        let c = Computer(all)
        _ = try await get(c)
        let store = SentStore(root: root, quick: .milliseconds(100))
        let from = ContinuousClock.now
        let file = try await store.fetch(key: "k", name: "app.apk", open: { _ in
            try await Task.sleep(for: .seconds(20))
            throw Dropped()
        })
        XCTAssertEqual(try Data(contentsOf: file), all)
        XCTAssertLessThan(from.duration(to: .now), .seconds(5))
    }

    func testANewVersionThatStops() async throws {
        let c = Computer(bytes(5_000))
        _ = try await get(c)
        let new = bytes(8_000, 9)
        await c.set { $0.data = new; $0.modified = "Tue, 29 Dec 2026 10:00:00 GMT"; $0.dropAfter = 3_000 }
        await stops(c)
        await c.set { $0.dropAfter = nil }
        let file = try await get(c)
        XCTAssertEqual(try Data(contentsOf: file), new)
        let last = await c.asked.last
        XCTAssertEqual(last?["Range"], "bytes=3000-")
    }

    func testWithoutAStampNothingIsKept() async throws {
        let all = bytes(5_000)
        let c = Computer(all, modified: nil)
        await c.set { $0.dropAfter = 2_000 }
        await stops(c)
        await c.set { $0.dropAfter = nil }
        _ = try await get(c)
        let file = try await get(c)
        XCTAssertEqual(try Data(contentsOf: file), all)
        let asked = await c.asked
        XCTAssertEqual(asked.count, 3)
        XCTAssertTrue(asked.allSatisfy { $0["Range"] == nil && $0["If-Modified-Since"] == nil })
    }

    func testARefusalIsSaid() async throws {
        for status in [404, 413, 500] {
            let c = Computer(bytes(10))
            await c.set { $0.status = status }
            do {
                _ = try await get(c)
                XCTFail("\(status) opened")
            } catch {
                XCTAssertEqual((error as? APIError)?.message, HerdrSent.refusal(status: status, body: Data()).message)
            }
        }
    }

    func testAllHereButNotNamed() async throws {
        let all = bytes(4_000)
        let c = Computer(all)
        let file = try await get(c)
        let dir = file.deletingLastPathComponent()
        try FileManager.default.moveItem(at: file, to: dir.appendingPathComponent(".part"))
        let about = SentStore.About(tag: nil, modified: "Mon, 28 Dec 2026 10:00:00 GMT", total: 4_000)
        try Data(about.text.utf8).write(to: dir.appendingPathComponent(".about"))
        await c.set { $0.off = true }
        let again = try await get(c)
        XCTAssertEqual(try Data(contentsOf: again), all)
    }

    func testFilesDoNotShareAPlace() async throws {
        let (a, b, p) = (bytes(3_000, 1), bytes(3_000, 2), bytes(3_000, 3))
        let one = try await get(Computer(a), key: "a")
        let two = try await get(Computer(b), key: "b")
        let part = try await get(Computer(p), name: ".part", key: "c")
        XCTAssertEqual(try Data(contentsOf: one), a)
        XCTAssertEqual(try Data(contentsOf: two), b)
        XCTAssertEqual(try Data(contentsOf: part), p)
    }

    func testTheOldestGoFirst() async throws {
        let store = SentStore(root: root, cap: 10_600)
        var dirs: [URL] = []
        for i in 0 ..< 5 {
            let file = try await get(Computer(bytes(3_000, i)), key: "k\(i)")
            let dir = file.deletingLastPathComponent()
            try FileManager.default.setAttributes([.modificationDate: Date(timeIntervalSince1970: 1_000_000 + Double(i) * 100)], ofItemAtPath: dir.path)
            dirs.append(dir)
        }
        await store.trim(busy: ["k0"])
        XCTAssertEqual(dirs.map { FileManager.default.fileExists(atPath: $0.path) }, [true, false, false, true, true])
    }

    func testPieces() {
        XCTAssertEqual(SentStore.range("bytes 100-199/200")?.from, 100)
        XCTAssertEqual(SentStore.range("bytes 100-199/200")?.of, 200)
        XCTAssertEqual(SentStore.range("bytes 5-9/*")?.from, 5)
        XCTAssertNil(SentStore.range("bytes 5-9/*")?.of)
        XCTAssertNil(SentStore.range("bytes */200"))
        XCTAssertNil(SentStore.range(nil))
        let about = SentStore.About(tag: "\"x\"", modified: nil, total: 7, done: true)
        XCTAssertEqual(SentStore.About(about.text), about)
        XCTAssertNil(SentStore.About("2\n\n\n\n\n"))
    }

    // MARK: SentDownloads

    /// Only `stream` is asked of it.
    private final class Link: Backend, @unchecked Sendable {
        let computer: Computer
        init(_ computer: Computer) { self.computer = computer }
        var displayName: String { "Mac" }
        var isEncrypted: Bool { true }
        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse { throw Dropped() }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            try await computer.open(headers)
        }
        func socket(path: String) async throws -> any BackendSocket { throw Dropped() }
        func shutdown() async {}
    }

    @MainActor
    func testADroppedLinkIsTakenUpAgainByItself() async throws {
        let all = bytes(30_000)
        let c = Computer(all)
        await c.set { $0.dropAfter = 12_000 }
        let link = Link(c)
        let downloads = SentDownloads(store: SentStore(root: root), waits: [.milliseconds(300), .milliseconds(300)])
        let item = downloads.start(key: "k", name: "app.apk", route: "/f") { link }
        XCTAssertEqual(item.phase, .running)
        // The same file from another card: the one on its way.
        XCTAssertTrue(downloads.start(key: "k", name: "app.apk", route: "/f") { link } === item)
        try await Task.sleep(for: .milliseconds(150))
        await c.set { $0.dropAfter = nil }
        let file = await item.run?.value
        XCTAssertEqual(try file.map { try Data(contentsOf: $0) }, all)
        XCTAssertEqual(item.phase, .done)
        XCTAssertNil(item.note)
        let last = await c.asked.last
        XCTAssertEqual(last?["Range"], "bytes=12000-")
    }

    @MainActor
    func testWhatNeverAnsweredSaysSoAtOnceAndWhatLostItsLinkGoesOnLater() async throws {
        let all = bytes(30_000)
        let c = Computer(all)
        await c.set { $0.off = true }
        let link = Link(c)
        let downloads = SentDownloads(store: SentStore(root: root), waits: [.milliseconds(20)])
        let item = downloads.start(key: "k", name: "app.apk", route: "/f") { link }
        let none = await item.run?.value
        XCTAssertNil(none ?? nil)
        XCTAssertEqual(item.phase, .failed)
        XCTAssertNotNil(item.error)
        var asked = await c.asked.count
        XCTAssertEqual(asked, 1)
        downloads.resume()
        XCTAssertEqual(item.phase, .failed, "nothing of it is here: not for the app to start")

        await c.set { $0.off = false; $0.dropAfter = 10_000 }
        downloads.start(key: "k", name: "app.apk", route: "/f") { link }
        while await c.asked.count < 2 { try await Task.sleep(for: .milliseconds(1)) }
        await c.set { $0.off = true }
        _ = await item.run?.value
        XCTAssertEqual(item.phase, .failed)
        XCTAssertEqual(item.got, 10_000)
        XCTAssertNotNil(item.note)
        await c.set { $0.off = false; $0.dropAfter = nil }
        downloads.resume()
        XCTAssertEqual(item.phase, .running)
        let file = await item.run?.value
        XCTAssertEqual(try file.map { try Data(contentsOf: $0) }, all)
        asked = await c.asked.count
        XCTAssertGreaterThanOrEqual(asked, 3)
    }

    @MainActor
    func testATapHoldsItAndTheNextGoesOn() async throws {
        let all = bytes(30_000)
        let c = Computer(all)
        await c.set { $0.dropAfter = 10_000 }
        let link = Link(c)
        let downloads = SentDownloads(store: SentStore(root: root), waits: [.seconds(30)])
        let item = downloads.start(key: "k", name: "app.apk", route: "/f") { link }
        try await Task.sleep(for: .milliseconds(300))
        XCTAssertEqual(item.phase, .running, "waiting for its next try")
        let held = item.run
        downloads.pause(item)
        XCTAssertEqual(item.phase, .paused)
        let none = await held?.value
        XCTAssertNil(none ?? nil)
        downloads.resume()
        XCTAssertEqual(item.phase, .paused, "held by hand")
        await c.set { $0.dropAfter = nil }
        downloads.start(key: "k", name: "app.apk", route: "/f") { link }
        let file = await item.run?.value
        XCTAssertEqual(try file.map { try Data(contentsOf: $0) }, all)
        let last = await c.asked.last
        XCTAssertEqual(last?["Range"], "bytes=10000-")
    }

    @MainActor
    func testAFileOnTheDiskIsRead() throws {
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        let url = root.appendingPathComponent("notes.txt")
        try Data("héllo".utf8).write(to: url)
        let small = try SentFileSource(file: url)
        XCTAssertTrue(small.previewable)
        XCTAssertEqual(try small.copy(), url)
        // Cut in the middle of a character, still text.
        let odd = root.appendingPathComponent("long.log2")
        try Data(("a" + String(repeating: "é", count: 300_000)).utf8).write(to: odd)
        XCTAssertTrue(try SentFileSource(file: odd).previewable)
        let bin = root.appendingPathComponent("app.apk")
        try bytes(2_000).write(to: bin)
        XCTAssertFalse(try SentFileSource(file: bin).previewable)
    }
}
