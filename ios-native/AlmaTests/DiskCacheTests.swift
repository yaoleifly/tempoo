import XCTest
@testable import Alma

/// Attachments are kept on the phone once read: the second look at a chat
/// full of pictures costs no trip over the relay.
final class DiskCacheTests: XCTestCase {
    private final class CountingBackend: Backend, @unchecked Sendable {
        let lock = NSLock()
        var gets: [String] = []
        var body = Data("picture".utf8)
        /// What an up-to-date computer answers a chat's `preview` with.
        var small: Data?
        var displayName: String { "fake" }
        var isEncrypted: Bool { true }
        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            lock.withLock { gets.append(path) }
            if let small, path.contains("preview=") {
                return HTTPResponse(status: 200, headers: ["x-alma-preview": "small"], body: small)
            }
            return HTTPResponse(status: 200, headers: [:], body: self.body)
        }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw RelayError.notConnected
        }
        func socket(path: String) async throws -> any BackendSocket { throw RelayError.notConnected }
        func shutdown() async {}
    }

    private var dir: URL!

    override func setUp() {
        dir = FileManager.default.temporaryDirectory.appendingPathComponent("DiskCacheTests-\(UUID().uuidString)")
    }

    override func tearDown() {
        try? FileManager.default.removeItem(at: dir)
    }

    func testKeepsBytesAcrossInstancesAndKeepsComputersApart() {
        let a = DiskCache(directory: dir, capacity: 1 << 20)
        let k1 = DiskCache.key("mac-1", "/api/gallery/cache/x.png", "")
        let k2 = DiskCache.key("mac-2", "/api/gallery/cache/x.png", "")
        XCTAssertNotEqual(k1, k2)
        a.store(Data("one".utf8), for: k1)
        // A later launch: a new instance over the same folder.
        let b = DiskCache(directory: dir, capacity: 1 << 20)
        XCTAssertEqual(b.data(for: k1), Data("one".utf8))
        XCTAssertNil(b.data(for: k2))
    }

    func testEvictsTheLeastRecentlyReadPastTheCap() throws {
        let cache = DiskCache(directory: dir, capacity: 1000)
        let blob = Data(repeating: 7, count: 300)
        cache.store(blob, for: "a")
        cache.store(blob, for: "b")
        cache.store(blob, for: "c")
        // Make the order plain: a read long ago, b and c later; then a is read.
        let fm = FileManager.default
        try fm.setAttributes([.modificationDate: Date(timeIntervalSinceNow: -300)], ofItemAtPath: dir.appendingPathComponent("b").path)
        try fm.setAttributes([.modificationDate: Date(timeIntervalSinceNow: -200)], ofItemAtPath: dir.appendingPathComponent("c").path)
        try fm.setAttributes([.modificationDate: Date(timeIntervalSinceNow: -400)], ofItemAtPath: dir.appendingPathComponent("a").path)
        XCTAssertNotNil(cache.data(for: "a"))
        // 1200 > 1000: trims to 900, dropping b, the oldest read.
        cache.store(blob, for: "d")
        XCTAssertNil(cache.data(for: "b"))
        XCTAssertNotNil(cache.data(for: "a"))
        XCTAssertNotNil(cache.data(for: "c"))
        XCTAssertNotNil(cache.data(for: "d"))
    }

    func testGalleryImagesComeDownOnceAndOtherFilesEveryTime() async throws {
        let backend = CountingBackend()
        let api = AlmaAPI(backend: backend, scope: "mac-1", disk: DiskCache(directory: dir, capacity: 1 << 20))
        let gallery = "http://localhost:23001/api/gallery/cache/upload-0123456789abcdef.png"
        _ = try await api.imageData(url: gallery)
        let second = try await api.imageData(url: gallery)
        XCTAssertEqual(second, Data("picture".utf8))
        XCTAssertEqual(backend.gets, ["/api/gallery/cache/upload-0123456789abcdef.png"])

        // A file on the Mac can be written again: never from the cache.
        _ = try await api.imageData(url: "/Users/me/outputs/chart.png")
        _ = try await api.imageData(url: "/Users/me/outputs/chart.png")
        XCTAssertEqual(backend.gets.count, 3)
    }

    /// A chat's picture comes down small, once; opening it brings the picture
    /// itself, which the chat uses from then on (#707).
    func testAChatsPictureComesDownSmall() async throws {
        let backend = CountingBackend()
        backend.small = Data("small".utf8)
        let api = AlmaAPI(backend: backend, scope: "mac-1", disk: DiskCache(directory: dir, capacity: 1 << 20))
        let img = "http://localhost:23001/api/gallery/cache/upload-0123456789abcdef.png"
        for _ in 0..<2 {
            let got = try await api.chatImageData(url: img, tall: 780)
            XCTAssertEqual(got, Data("small".utf8))
        }
        XCTAssertEqual(backend.gets, ["/api/gallery/cache/upload-0123456789abcdef.png?preview=780"])
        let whole = try await api.imageData(url: img)
        XCTAssertEqual(whole, Data("picture".utf8))
        let after = try await api.chatImageData(url: img, tall: 780)
        XCTAssertEqual(after, Data("picture".utf8))
        XCTAssertEqual(backend.gets.count, 2)
        // Neither would decode: both are fetched again.
        api.forgetImage(url: img)
        _ = try await api.chatImageData(url: img, tall: 780)
        XCTAssertEqual(backend.gets.count, 3)
    }

    /// An older computer sends the picture itself, and it is kept as that.
    func testAnOlderComputerSendsThePictureItself() async throws {
        let backend = CountingBackend()
        let api = AlmaAPI(backend: backend, scope: "mac-1", disk: DiskCache(directory: dir, capacity: 1 << 20))
        let img = "/api/herdr/image/0123456789abcdef0123456789abcdef.png"
        _ = try await api.chatImageData(url: img, tall: 780)
        let whole = try await api.imageData(url: img)
        XCTAssertEqual(whole, Data("picture".utf8))
        XCTAssertEqual(backend.gets, [img + "?preview=780"])
        // A file that can change is asked for each time, small too.
        _ = try await api.chatImageData(url: "/Users/me/outputs/chart.png", tall: 780)
        _ = try await api.chatImageData(url: "/Users/me/outputs/chart.png", tall: 780)
        XCTAssertEqual(backend.gets.count, 3)
        XCTAssertTrue(backend.gets.last?.hasSuffix("&preview=780") == true, backend.gets.last ?? "")
        // A picture of the web, or one with no height: as before.
        XCTAssertFalse(AlmaAPI.hasSmallCopy("/api/assets/x.png"))
        XCTAssertFalse(AlmaAPI.hasSmallCopy("/api/herdr/files/binary?path=x.png"))
        // What an agent sent, and a picture its reply names, have one.
        _ = try await api.chatImageData(url: HerdrSent.url(pane: "w1:p2", path: "/Users/me/out/shot.png"), tall: 780)
        XCTAssertTrue(backend.gets.last?.hasSuffix("&preview=780") == true, backend.gets.last ?? "")
        XCTAssertTrue(AlmaAPI.hasSmallCopy("/api/herdr/file?path=x.png"))
        _ = try await api.chatImageData(url: "/api/herdr/image/00000000000000000000000000000000.png", tall: 0)
        XCTAssertEqual(backend.gets.last, "/api/herdr/image/00000000000000000000000000000000.png")
    }

    func testAnImageThatWouldNotDecodeIsFetchedAgain() async throws {
        let backend = CountingBackend()
        let api = AlmaAPI(backend: backend, scope: "mac-1", disk: DiskCache(directory: dir, capacity: 1 << 20))
        let img = "/api/herdr/image/0123456789abcdef0123456789abcdef.png"
        backend.body = Data("<html>".utf8)
        _ = try await api.imageData(url: img)
        api.forgetImage(url: img)
        backend.body = Data("picture".utf8)
        let again = try await api.imageData(url: img)
        XCTAssertEqual(again, Data("picture".utf8))
        _ = try await api.imageData(url: img)
        XCTAssertEqual(backend.gets.count, 2)
    }

    func testAWorkspaceFileIsKeptPerVersion() async throws {
        let backend = CountingBackend()
        let api = AlmaAPI(backend: backend, scope: "mac-1", disk: DiskCache(directory: dir, capacity: 1 << 20))
        _ = try await api.fileBytes(workspaceId: "w", path: "a.pdf", version: "10@1")
        _ = try await api.fileBytes(workspaceId: "w", path: "a.pdf", version: "10@1")
        XCTAssertEqual(backend.gets.count, 1)
        // Written again on the Mac: a new version, fetched afresh.
        backend.body = Data("new".utf8)
        let changed = try await api.fileBytes(workspaceId: "w", path: "a.pdf", version: "3@2")
        XCTAssertEqual(changed, Data("new".utf8))
        XCTAssertEqual(backend.gets.count, 2)
        // No version: always fetched.
        _ = try await api.fileBytes(workspaceId: "w", path: "a.pdf")
        XCTAssertEqual(backend.gets.count, 3)
    }

    func testUnscopedAPIKeepsNothing() {
        XCTAssertNil(AlmaAPI(backend: CountingBackend()).disk)
        XCTAssertFalse(AlmaAPI.isImmutable("/api/files-abs-binary?path=/x.png"))
        XCTAssertTrue(AlmaAPI.isImmutable("/api/gallery/cache/inline-abc.png"))
    }
}
