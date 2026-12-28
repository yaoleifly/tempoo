import SwiftUI
import XCTest
@testable import Alma

/// Who a bot talks with: its own USER.md, for a bot that answers somebody
/// else's chat.
final class BotUserTests: XCTestCase {
    private func read(_ user: JSONValue?) async throws -> String? {
        var bot: [String: JSONValue] = ["id": "mia", "slug": "mia", "name": "Mia", "soul": "# Mia"]
        bot["user"] = user
        return try await AlmaAPI(backend: BotBackend(.object(bot))).botDetail("mia").user
    }

    func testOfferedOnlyWhereTheServerHasOne() async throws {
        let filled = try await read("Sam, my partner")
        XCTAssertEqual(filled, "Sam, my partner")
        let blank = try await read("")
        XCTAssertEqual(blank, "")
        let none = try await read(nil) // the default bot, or an older server
        XCTAssertNil(none)
    }

    func testSaved() async throws {
        let b = BotBackend(.object([:]))
        try await AlmaAPI(backend: b).updateBotUser("mia", content: "Sam")
        XCTAssertEqual(b.puts, ["/api/bots/mia/user Sam"])
    }

    /// The bot's page with its fold, to look at (DESIGN_SHOTS_DIR).
    @MainActor
    func testPageShot() async throws {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { throw XCTSkip("no DESIGN_SHOTS_DIR") }
        for user in ["", "Sam, my partner. Prefers short answers."] {
            let app = AppModel()
            app.useBackendForTesting(BotBackend(["id": "mia", "slug": "mia", "name": "Mia", "enabled": true, "soul": "# Mia", "user": .string(user)]))
            let bot = try XCTUnwrap(BotProfile(["id": "mia", "slug": "mia", "name": "Mia", "enabled": true]))
            let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
            let window = UIWindow(windowScene: scene)
            window.frame = CGRect(x: 0, y: 0, width: 402, height: 2000)
            window.rootViewController = UIHostingController(rootView: NavigationStack { BotDetailView(bot: bot) }.environment(app)
                .environment(\.locale, Locale(identifier: "zh-Hans")))
            window.isHidden = false
            try await Task.sleep(for: .seconds(3))
            let png = UIGraphicsImageRenderer(bounds: window.bounds).pngData { _ in window.drawHierarchy(in: window.bounds, afterScreenUpdates: true) }
            try png.write(to: URL(fileURLWithPath: dir).appendingPathComponent(user.isEmpty ? "bot-user-empty.png" : "bot-user.png"))
            window.isHidden = true
        }
    }
}

private final class BotBackend: Backend, @unchecked Sendable {
    private let lock = NSLock()
    private let detail: JSONValue
    private var sent: [String] = []
    var puts: [String] { lock.withLock { sent } }
    var displayName: String { "Test" }
    var isEncrypted: Bool { false }

    init(_ detail: JSONValue) { self.detail = detail }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        if method == "PUT", let body {
            let content = JSONValue.parse(body)?["content"]?.string ?? ""
            lock.withLock { sent.append("\(path) \(content)") }
        }
        return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: detail.encoded())
    }

    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        throw URLError(.timedOut)
    }

    func socket(path: String) async throws -> any BackendSocket { throw URLError(.timedOut) }
    func shutdown() async {}
}
