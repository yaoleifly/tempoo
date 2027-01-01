import UIKit
import XCTest
@testable import Alma

/// Each workspace's own logo, sent by the computer's Alma as a data: URL,
/// shows on its card; a space folded from several workspaces takes any of
/// theirs.
@MainActor
final class HerdrWorkspaceIconTests: XCTestCase {
    private func dataURL() -> String {
        // 96px, as the server draws them.
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        let img = UIGraphicsImageRenderer(size: CGSize(width: 96, height: 96), format: format).image { ctx in
            UIColor.systemTeal.setFill()
            ctx.fill(CGRect(x: 0, y: 0, width: 96, height: 96))
        }
        return "data:image/png;base64," + img.pngData()!.base64EncodedString()
    }

    func testDecodesADataURL() {
        let img = AgentsModel.dataImage(dataURL())
        XCTAssertNotNil(img)
        XCTAssertEqual(img?.size.width ?? 0, 32, accuracy: 0.5, "96px at 3x is a 32pt picture")
        XCTAssertNil(AgentsModel.dataImage("data:image/png;base64,bm90IGEgcG5n"))
        XCTAssertNil(AgentsModel.dataImage("https://example.com/logo.png"))
    }

    func testAFoldedSpaceTakesAnyOfItsLogos() {
        let snap = HerdrSnapshot(.object([
            "workspaces": .array([
                .object(["workspace_id": "w1", "label": "alma", "tab_count": 1]),
                .object(["workspace_id": "hc:a", "label": "alma", "tab_count": 2]),
                .object(["workspace_id": "w2", "label": "magpie", "tab_count": 1]),
            ]),
            "tabs": .array([]),
            "panes": .array([]),
        ]))
        let logo = AgentsModel.dataImage(dataURL())!
        let faces = WorkspaceFace.all(snap, muted: [], sort: .herdr, icons: ["w1": logo])
        XCTAssertNil(faces[0].icon, "All has no logo")
        XCTAssertTrue(faces.first { $0.label == "alma" }?.icon === logo)
        XCTAssertNil(faces.first { $0.label == "magpie" }?.icon)
    }

    // MARK: A computer that couldn't answer

    private func answer(_ status: Int, _ body: String) -> HTTPResponse {
        HTTPResponse(status: status, headers: [:], body: Data(body.utf8))
    }

    func testReadsTheAnswer() {
        XCTAssertEqual(AgentsModel.iconAsk(answer(200, #"{"icons":{"w1":"data:x"},"custom":[]}"#)), .answered(["w1": "data:x"]))
        XCTAssertEqual(AgentsModel.iconAsk(answer(200, #"{"icons":{}}"#)), .answered([:]))
        // Restarting, or cut off on the way: asked again.
        XCTAssertEqual(AgentsModel.iconAsk(nil), .failed)
        XCTAssertEqual(AgentsModel.iconAsk(answer(502, "{}")), .failed)
        XCTAssertEqual(AgentsModel.iconAsk(answer(503, "<html></html>")), .failed)
        XCTAssertEqual(AgentsModel.iconAsk(answer(200, #"{"icons":{"w1":"da"#)), .failed)
        XCTAssertEqual(AgentsModel.iconAsk(answer(200, "")), .failed)
        // An older Alma: not asked again.
        XCTAssertEqual(AgentsModel.iconAsk(answer(404, #"{"error":"Route not found"}"#)), .noRoute)
        XCTAssertEqual(AgentsModel.iconAsk(answer(200, "\n<!doctype html><html></html>")), .noRoute)
    }

    func testAsksLessAndLessOften() {
        XCTAssertEqual((0...7).map { AgentsModel.iconSteps(fails: $0) }, [150, 1, 2, 4, 8, 16, 30, 30])
        XCTAssertEqual(AgentsModel.iconSteps(fails: 1_000), 30)
    }

    private final class Mac: Backend, @unchecked Sendable {
        final class Socket: BackendSocket, @unchecked Sendable {
            let messages: AsyncStream<SocketMessage>
            let feed: AsyncStream<SocketMessage>.Continuation
            init() { (messages, feed) = AsyncStream.makeStream() }
            func send(text: String) async throws {}
            func close() async { feed.finish() }
        }
        let link = Socket()
        let icon: String
        var asks = 0
        init(icon: String) { self.icon = icon }
        let displayName = "Mac"
        let isEncrypted = false
        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            switch path {
            case "/api/herdr/info":
                return HTTPResponse(status: 200, headers: [:], body: Data(#"{"online":true}"#.utf8))
            case "/api/herdr/workspace-icons":
                asks += 1
                // Its Alma is only just starting the first time.
                if asks == 1 { return HTTPResponse(status: 502, headers: [:], body: Data("{}".utf8)) }
                return HTTPResponse(status: 200, headers: [:], body: Data(#"{"icons":{"w1":"\#(icon)"}}"#.utf8))
            default:
                return HTTPResponse(status: 404, headers: [:], body: Data("{}".utf8))
            }
        }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw RelayError.notConnected
        }
        func socket(path: String) async throws -> any BackendSocket { link }
        func shutdown() async {}
    }

    /// A computer whose Alma was restarting when it was asked showed letters
    /// for five minutes.
    func testAsksAgainSoonAfterAFailure() async throws {
        let mac = Mac(icon: dataURL())
        let model = AgentsModel(backend: mac)
        mac.link.feed.yield(.text(#"{"type":"herdr","online":true}"#))
        mac.link.feed.yield(.text(#"{"type":"snapshot","snapshot":{"workspaces":[{"workspace_id":"w1","label":"magpie","tab_count":1,"folder":"/p/magpie"}],"tabs":[],"panes":[{"pane_id":"p1","tab_id":"t1","workspace_id":"w1","cwd":"/p/magpie"}]}}"#))
        model.start()
        defer { model.stop() }
        for _ in 0..<200 where model.workspaceIcons["w1"] == nil {
            try await Task.sleep(for: .milliseconds(100))
        }
        XCTAssertNotNil(model.workspaceIcons["w1"], "asked \(mac.asks) times in twenty seconds")
        XCTAssertEqual(mac.asks, 2)
    }
}
