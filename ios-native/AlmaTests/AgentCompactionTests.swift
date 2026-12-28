import SwiftUI
import XCTest
@testable import Alma

/// Codex's own summary of a compacted context is a line in the chat, not
/// pages of it (X: elespitter).
@MainActor
final class AgentCompactionTests: XCTestCase {
    private static let summary = "## Handoff summary\n\n" + (1...40).map { "- Step \($0): the helper in `util.go` was renamed." }.joined(separator: "\n")

    private func item(_ id: String, _ kind: String, _ text: String, summary: String? = nil) throws -> HerdrChatItem {
        var j: [String: JSONValue] = ["id": .string(id), "kind": .string(kind), "text": .string(text)]
        if let summary { j["summary"] = .string(summary) }
        return try XCTUnwrap(HerdrChatItem(.object(j)))
    }

    private func height(_ item: HerdrChatItem) -> CGFloat {
        UIHostingController(rootView: AgentChatItemView(item: item).frame(width: 361)).sizeThatFits(in: CGSize(width: 361, height: CGFloat.infinity)).height
    }

    func testSummaryIsOneLine() throws {
        let folded = try item("c1", "notice", "Context compacted", summary: Self.summary)
        XCTAssertEqual(folded.kind, .notice)
        XCTAssertEqual(folded.summary, Self.summary)
        XCTAssertGreaterThan(height(folded), 10)
        XCTAssertLessThan(height(folded), 60)
        // The same words as a reply, as they were drawn before.
        XCTAssertGreaterThan(height(try item("a1", "assistant", Self.summary)), 600)
        XCTAssertLessThan(height(try item("c2", "notice", "Context compacted")), 60)
    }

    /// Light and dark, among other rows: for the eye.
    func testShots() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let dir = "/tmp/agent-compaction"
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        let items = [
            try item("u1", "user", "Rename the helper in util.go"),
            try item("a1", "assistant", "Renamed it, and changed its callers."),
            try item("c1", "notice", "Context compacted", summary: Self.summary),
            try item("a2", "assistant", "Now the tests."),
            try item("c2", "notice", "Context compacted"),
            try item("a3", "assistant", "All green."),
        ]
        for style in [UIUserInterfaceStyle.light, .dark] {
            let window = UIWindow(windowScene: scene)
            window.overrideUserInterfaceStyle = style
            window.frame = CGRect(x: 0, y: 0, width: 393, height: 480)
            window.rootViewController = UIHostingController(rootView: VStack(spacing: 14) { ForEach(items, id: \.id) { AgentChatItemView(item: $0) }; Spacer(minLength: 0) }
                .padding(.top, 20)
                .padding(.horizontal, 16)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(Theme.Surface.background))
            window.makeKeyAndVisible()
            RunLoop.main.run(until: Date().addingTimeInterval(0.6))
            window.layoutIfNeeded()
            let img = UIGraphicsImageRenderer(bounds: window.bounds).image { _ in window.drawHierarchy(in: window.bounds, afterScreenUpdates: true) }
            try? img.pngData()?.write(to: URL(fileURLWithPath: "\(dir)/\(style == .dark ? "dark" : "light").png"))
            window.isHidden = true
        }
    }
}
