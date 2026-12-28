import SwiftUI
import XCTest
@testable import Alma

/// The lists over the field after "/" and "@": a long one makes only the rows
/// in sight, a short one is as tall as its rows (postmortem/571).
@MainActor
final class PickerScrollTests: XCTestCase {
    @MainActor private final class Made { var rows = Set<Int>() }

    private struct Row: View {
        let i: Int
        let made: Made
        var body: some View {
            _ = made.rows.insert(i)
            return Text("row \(i)").font(.footnote).padding(.vertical, 10)
        }
    }

    /// The panel as the composers hold it, in a window: its height and the rows made.
    private func show(_ count: Int, most: CGFloat = 240) throws -> (CGFloat, Set<Int>) {
        let made = Made()
        var height: CGFloat = 0
        let view = VStack {
            Spacer(minLength: 0)
            PickerScroll(rows: count, most: most, top: 4, bottom: 4) {
                ForEach(0..<count, id: \.self) { Row(i: $0, made: made) }
            }
            .frame(maxHeight: most)
            .fixedSize(horizontal: false, vertical: true)
            .background(GeometryReader { g in Color.clear.onAppear { height = g.size.height } })
        }
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: view)
        window.isHidden = false
        defer { window.isHidden = true }
        window.layoutIfNeeded()
        RunLoop.main.run(until: Date().addingTimeInterval(0.3))
        return (height, made.rows)
    }

    func testALongListMakesTheRowsInSight() throws {
        let (height, rows) = try show(200)
        XCTAssertEqual(height, 240, accuracy: 0.5)
        XCTAssertTrue(rows.contains(0))
        XCTAssertTrue((5...30).contains(rows.count), "made \(rows.count)")
    }

    func testAShortListIsAsTallAsItsRows() throws {
        let (one, _) = try show(1)
        let (three, rows) = try show(3)
        XCTAssertEqual(rows.count, 3)
        XCTAssertLessThan(three, 200)
        XCTAssertEqual(three - 8, (one - 8) * 3, accuracy: 1.5)
    }

    func testAVersionIsReadTheSameEachTime() {
        for _ in 0..<2 {
            XCTAssertEqual(AgentLaunch.claudeVersion("claude-sonnet-5-6"), "sonnet 5.6")
            XCTAssertEqual(AgentLaunch.claudeVersion("Sonnet 5.6"), "sonnet 5.6")
            XCTAssertNil(AgentLaunch.claudeVersion("Sonnet"))
        }
    }
}
