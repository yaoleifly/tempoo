import XCTest
@testable import Alma

/// The pushed screen as the rows that changed (GitHub #51).
final class ScreenPatchTests: XCTestCase {
    private func patch(_ json: String) -> [JSONValue] { JSONValue.parse(json)!.array! }

    func testRowsAreTakenOverOrNew() {
        XCTAssertEqual(ScreenPatch.text(patch(#"[[0,1],"X",[2,1]]"#), on: "a\nb\nc"), "a\nX\nc")
        XCTAssertEqual(ScreenPatch.text(patch(#"[[1,2],"d"]"#), on: "a\nb\nc"), "b\nc\nd")
        XCTAssertEqual(ScreenPatch.text(patch(#"[[0,1],"b\r",[2,1]]"#), on: "a\r\nx\r\n"), "a\r\nb\r\n")
        XCTAssertEqual(ScreenPatch.text(patch(#"[""]"#), on: "a\nb"), "")
        XCTAssertEqual(ScreenPatch.text(patch("[[0,1],[1,0]]"), on: "a"), "a")
        XCTAssertEqual(ScreenPatch.text(patch(#"[[1,1],"é中"]"#), on: "x\n参数\ny"), "参数\né中")
    }

    func testOneThatDoesNotFitIsRefused() {
        for p in ["[[0,4]]", "[[3,1]]", "[[-1,1]]", "[[0,-1]]", "[[0]]", "[[0,1,2]]", "[null]", "[1]"] {
            XCTAssertNil(ScreenPatch.text(patch(p), on: "a\nb\nc"), p)
        }
    }

    func testAnyTwoScreensComeOutAsSent() {
        var r = SystemRandomNumberGenerator()
        for _ in 0..<2_000 {
            let before = (0...Int.random(in: 0...11, using: &r)).map { _ in "r\(Int.random(in: 0..<6))" }
            var p: [JSONValue] = [], want: [String] = []
            for _ in 0...Int.random(in: 0...5) {
                if Bool.random() {
                    let row = "n\(Int.random(in: 0..<100))"
                    p.append(.string(row))
                    want.append(row)
                } else {
                    let start = Int.random(in: 0..<before.count), n = Int.random(in: 0...(before.count - start))
                    p.append(.array([.number(Double(start)), .number(Double(n))]))
                    want += before[start..<start + n]
                }
            }
            XCTAssertEqual(ScreenPatch.text(p, on: before.joined(separator: "\n")), want.joined(separator: "\n"))
        }
    }

    /// A Mac whose sockets each send what the test puts in.
    private final class Mac: Backend, @unchecked Sendable {
        final class Socket: BackendSocket, @unchecked Sendable {
            let messages: AsyncStream<SocketMessage>
            let put: AsyncStream<SocketMessage>.Continuation
            init() { (messages, put) = AsyncStream.makeStream() }
            func send(text: String) async throws {}
            func close() async { put.finish() }
        }
        @MainActor var paths: [String] = []
        @MainActor var sockets: [Socket] = []
        var displayName: String { "stub" }
        var isEncrypted: Bool { true }
        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            HTTPResponse(status: 404, headers: [:], body: Data())
        }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, any Error>) {
            throw RelayError.notConnected
        }
        @MainActor func socket(path: String) async throws -> any BackendSocket {
            guard path.hasPrefix("/ws/herdr/screen") else { throw RelayError.notConnected }
            let s = Socket()
            paths.append(path)
            sockets.append(s)
            return s
        }
        func shutdown() async {}
    }

    @MainActor
    func testTheScreenFollowsPatchesAndStartsOverAfterALostOne() async throws {
        let mac = Mac(), feed = AgentScreenFeed()
        let agents = AgentsModel(backend: mac)
        func until(_ what: String, _ ok: () -> Bool) async throws {
            for _ in 0..<800 where !ok() { try await Task.sleep(for: .milliseconds(10)) }
            XCTAssertTrue(ok(), what)
        }
        let job = Task { await feed.run(agents, paneID: "p1") }
        defer { job.cancel() }
        try await until("a socket") { mac.sockets.count == 1 }
        XCTAssertTrue(mac.paths[0].contains("patch=1") && mac.paths[0].contains("pane=p1"), mac.paths[0])
        // Blank rows at the end are not drawn, and still count for the patches.
        mac.sockets[0].put.yield(.text(#"{"type":"screen","seq":1,"cols":20,"rows":4,"read":{"text":"one\ntwo\n\n"}}"#))
        try await until("the first screen") { feed.text == "one\ntwo" }
        mac.sockets[0].put.yield(.text(#"{"type":"screen","seq":2,"base":1,"patch":[[0,1],"TWO",[2,1],"four"],"read":{},"cols":20,"rows":4}"#))
        try await until("the patched screen") { feed.text == "one\nTWO\n\nfour" }
        mac.sockets[0].put.yield(.text(#"{"type":"screen","seq":4,"base":3,"patch":[[0,4]],"read":{},"cols":20,"rows":4}"#))
        try await until("a new socket") { mac.sockets.count == 2 }
        XCTAssertEqual(feed.text, "one\nTWO\n\nfour")
        mac.sockets[1].put.yield(.text(#"{"type":"screen","seq":1,"cols":20,"rows":4,"read":{"text":"again"}}"#))
        try await until("the whole screen again") { feed.text == "again" }
    }
}
