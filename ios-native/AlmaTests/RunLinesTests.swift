import SwiftUI
import XCTest
@testable import Alma

/// The running tasks as the lines their list draws (postmortem/729).
final class RunLinesTests: XCTestCase {
    private func run(_ id: String, _ status: String = "done") -> PersonalTask {
        .run(BackgroundRun(JSONValue.parse(#"{"id":"\#(id)","kind":"routine","title":"\#(id)","status":"\#(status)"}"#)!)!)
    }

    private func isTask(_ line: RunLine) -> Bool {
        if case .task = line.kind { true } else { false }
    }

    /// Every card opens once and closes once, and a name is never inside one.
    private func assertCardsClosed(_ lines: [RunLine], line at: UInt = #line) {
        var open = false
        for l in lines {
            guard isTask(l) else {
                XCTAssertFalse(open, "a name inside a card: \(l.id)", line: at)
                continue
            }
            XCTAssertEqual(l.first, !open, "first strip of \(l.id)", line: at)
            open = !l.last
        }
        XCTAssertFalse(open, "the last card is closed", line: at)
    }

    func testTheTwoSectionsAreCardsUnderTheirNames() {
        let lines = RunLine.lines([run("a", "running"), run("b"), run("c", "waiting"), run("d")])
        assertCardsClosed(lines)
        XCTAssertEqual(lines.map(\.id), ["active", "run:a", "run:c", "recent", "run:b", "run:d"])
        XCTAssertEqual(lines.filter { !isTask($0) }.map(\.first), [true, false])
    }

    func testNothingRunningSaysSoAndKeepsTheRecentOnes() {
        XCTAssertEqual(RunLine.lines([]).map(\.id), ["nothing"])
        let lines = RunLine.lines([run("a")])
        assertCardsClosed(lines)
        XCTAssertEqual(lines.map(\.id), ["nothing", "recent", "run:a"])
        XCTAssertFalse(lines[1].first)
    }

    func testThirtyFinishedOnesShowAndEveryRunningOne() {
        let lines = RunLine.lines((0..<40).map { run("on\($0)", "running") } + (0..<50).map { run("off\($0)") })
        assertCardsClosed(lines)
        XCTAssertEqual(lines.filter(isTask).count, 40 + 30)
        XCTAssertEqual(lines.last?.id, "run:off29")
    }

    func testATaskListedTwiceHasTwoIds() {
        let lines = RunLine.lines([run("a", "running"), run("a"), run("a"), run("b")])
        assertCardsClosed(lines)
        XCTAssertEqual(Set(lines.map(\.id)).count, lines.count)
    }

    /// Rows are measured as they come near the screen; the list must still
    /// move by exactly what it was scrolled, down and back up.
    @MainActor
    func testTheRowsMoveExactlyAsFarAsTheListIsScrolled() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let model = PersonalRunsModel()
        // One, two and three lines a row, so a guessed height is wrong.
        model.runs = (0..<40).map { i in
            let words = String(repeating: "word \(i * 7) ", count: [1, 9, 4, 22][i % 4])
            let title = i % 5 == 0 ? words : "Run \(i)"
            return BackgroundRun(JSONValue.parse(#"{"id":"r\#(i)","kind":"routine","title":"\#(title)","status":"done","summary":"\#(words)"}"#)!)!
        }
        model.loaded = true
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: PersonalRunsSheet(model: model).environment(AppModel()))
        window.makeKeyAndVisible()
        defer { window.isHidden = true; window.rootViewController = nil }
        RunLoop.main.run(until: Date().addingTimeInterval(0.6))
        let list = try XCTUnwrap(scrollView(in: window), "no list")
        list.showsVerticalScrollIndicator = false

        let step = 40, top = 260, bottom = Int(window.bounds.height) - 120
        var worst = 0.0, stood = 1.0, moved = 0
        var before = shades(window)
        func scroll(by dy: Int) {
            autoreleasepool {
                list.contentOffset.y += CGFloat(dy)
                RunLoop.main.run(until: Date().addingTimeInterval(0.03))
                let after = shades(window)
                worst = max(worst, difference(before, after, moved: dy, rows: top..<bottom))
                stood = min(stood, difference(before, after, moved: 0, rows: top..<bottom))
                before = after
                moved += abs(dy)
            }
        }
        while list.contentOffset.y + CGFloat(step) + list.bounds.height < list.contentSize.height + list.adjustedContentInset.bottom { scroll(by: step) }
        XCTAssertGreaterThan(moved, 800, "the list is too short to say anything")
        while list.contentOffset.y - CGFloat(step) > -list.adjustedContentInset.top { scroll(by: -step) }
        XCTAssertGreaterThan(stood, 0.02, "the pictures show no rows")
        XCTAssertLessThan(worst, 0.01, "rows jumped while the list was scrolled")
    }

    @MainActor
    private func scrollView(in view: UIView) -> UIScrollView? {
        if let s = view as? UIScrollView, s.bounds.height > 300 { return s }
        return view.subviews.lazy.compactMap { self.scrollView(in: $0) }.first
    }

    /// The window as one byte of grey a point.
    @MainActor
    private func shades(_ window: UIWindow) -> (w: Int, px: [UInt8]) {
        let w = Int(window.bounds.width), h = Int(window.bounds.height)
        var px = [UInt8](repeating: 0, count: w * h)
        let f = UIGraphicsImageRendererFormat()
        f.scale = 1
        let shot = UIGraphicsImageRenderer(size: window.bounds.size, format: f).image { _ in
            window.drawHierarchy(in: window.bounds, afterScreenUpdates: true)
        }
        px.withUnsafeMutableBytes {
            CGContext(data: $0.baseAddress, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w,
                      space: CGColorSpaceCreateDeviceGray(), bitmapInfo: CGImageAlphaInfo.none.rawValue)?
                .draw(shot.cgImage!, in: CGRect(x: 0, y: 0, width: w, height: h))
        }
        return (w, px)
    }

    /// The share of points that aren't where scrolling by `dy` puts them.
    private func difference(_ a: (w: Int, px: [UInt8]), _ b: (w: Int, px: [UInt8]), moved dy: Int, rows: Range<Int>) -> Double {
        var off = 0
        for y in rows {
            for x in 0..<a.w where abs(Int(a.px[(y + dy) * a.w + x]) - Int(b.px[y * a.w + x])) > 24 { off += 1 }
        }
        return Double(off) / Double(rows.count * a.w)
    }
}
