import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// Diffs and command output in blocks, of which only those near the screen
/// exist (postmortem/517).
@MainActor
final class DiffPageTests: XCTestCase {
    private func page(_ old: String, _ new: String, first: Int = 1, most: Int = DiffPage.most) -> DiffPage {
        DiffPage(.sides(old: old, new: new, first: first), wide: 1.6, most: most)
    }

    private func lines(_ range: ClosedRange<Int>) -> String { range.map { "line \($0)" }.joined(separator: "\n") }

    private func text(_ page: DiffPage, _ row: DiffPage.Row) -> String {
        (page.text.string as NSString).substring(with: NSRange(location: row.start, length: row.length))
    }

    // MARK: The page

    func testBlocksHoldEveryRowOnceInOrder() {
        let old = lines(1...200)
        let new = old.replacingOccurrences(of: "line 50\n", with: "line fifty\nand more\n").replacingOccurrences(of: "line 150\n", with: "")
        let page = page(old, new)
        let rows = LineDiff.rows(LineDiff.diff(old, new))
        var shown: [LineDiff.Row] = [], at = 0
        for block in page.blocks {
            XCTAssertEqual(block.rows.lowerBound, at)
            if block.skipped > 0 {
                XCTAssertTrue(block.rows.isEmpty)
                shown.append(.gap(id: 0, count: block.skipped))
            }
            XCTAssertLessThanOrEqual(block.rows.count, SourceBlock.size)
            for row in page.rows[block.rows] {
                shown.append(.line(.init(id: 0, op: row.op, text: text(page, row), oldNumber: row.old, newNumber: row.new)))
            }
            at = block.rows.upperBound
        }
        XCTAssertEqual(at, page.rows.count)
        XCTAssertEqual(shown, rows.map { row in
            switch row {
            case .gap(_, let count): .gap(id: 0, count: count)
            case .line(let l): .line(.init(id: 0, op: l.op, text: l.text, oldNumber: l.oldNumber, newNumber: l.newNumber))
            }
        })
        XCTAssertTrue(page.blocks.contains { $0.skipped > 0 })
    }

    func testNumbersCountFromTheEditsLine() {
        let page = page("a\nb\nc", "a\nB\nc", first: 98)
        let all = 0..<page.rows.count
        XCTAssertEqual(page.numbers(all, \.old), " 98\n 99\n   \n100")
        XCTAssertEqual(page.numbers(all, \.new), " 98\n   \n 99\n100")
        XCTAssertNil(page.numbers(1..<2, \.new))
        XCTAssertEqual(page.runs(all), [0..<1, 1..<2, 2..<3, 3..<4])
        XCTAssertEqual(String(page.code(all).characters), "a\nb\nB\nc")
    }

    func testBlocksBeginWhereTheOnesBeforeEnd() {
        let old = lines(1...300)
        let page = page(old, old.replacingOccurrences(of: "line 90\n", with: "").replacingOccurrences(of: "line 200\n", with: "x\n"))
        let metrics = DiffMetrics.of(.large, scale: 3)
        var y: CGFloat = 0
        for (i, block) in page.blocks.enumerated() {
            XCTAssertEqual(page.top(i, metrics), y, accuracy: 0.001)
            y += block.skipped > 0 ? metrics.gap : CGFloat(block.rows.count) * metrics.lines.row
        }
        XCTAssertEqual(page.top(page.blocks.count, metrics), y, accuracy: 0.001)
        XCTAssertEqual(DiffPage(.sides(old: "", new: ""), wide: 1.6).top(0, metrics), 0)
    }

    func testLongLinesAreCutAndStandAlone() {
        let page = page("", "a\n" + String(repeating: "x", count: 5_000) + "\n" + String(repeating: "y", count: 300) + "\nb")
        XCTAssertEqual(page.rows.map(\.length), [1, DiffPage.lineCap + 2, 300, 1])
        XCTAssertEqual(page.blocks.map(\.rows), [0..<1, 1..<2, 2..<3, 3..<4])
        XCTAssertTrue(text(page, page.rows[1]).hasSuffix("x …"))
        // Not through the middle of an emoji.
        let emoji = self.page("", "a" + String(repeating: "🎉", count: 800))
        XCTAssertEqual(emoji.rows[0].length, DiffPage.lineCap - 1 + 2)
        XCTAssertFalse(emoji.text.string.unicodeScalars.contains("\u{FFFD}"))
    }

    func testRowsPastTheMostAreCounted() {
        let page = page("", lines(1...50), most: 20)
        XCTAssertEqual(page.rows.count, 20)
        XCTAssertEqual(page.more, 30)
        XCTAssertEqual(self.page("", lines(1...50)).more, 0)
    }

    func testAPageOfAPatch() {
        let page = DiffPage(.patch("--- a/a\n+++ b/a\n@@ -3,3 +3,3 @@\n keep\n-old\n+new\n tail\n"), wide: 1.6)
        XCTAssertEqual(page.rows.map(\.op), [.equal, .delete, .insert, .equal])
        XCTAssertEqual(page.rows.map { text(page, $0) }, ["keep", "old", "new", "tail"])
        XCTAssertEqual(page.blocks.map(\.skipped), [2, 0])
        XCTAssertTrue(DiffPage(.patch(""), wide: 1.6).rows.isEmpty)
    }

    // MARK: Windows line ends

    func testWindowsLineEndsAreLineEnds() {
        XCTAssertEqual(LineDiff.lines("a\r\nb\r\n").count, 2)
        XCTAssertEqual(LineDiff.lines("a\n\nb"), ["a", "", "b"])
        XCTAssertEqual(LineDiff.lines("a\nb\n"), ["a", "b"])
        XCTAssertEqual(LineDiff.lines("\n"), [""])
        XCTAssertTrue(LineDiff.lines("").isEmpty)
        let page = page("a\r\nb\r\nc\r\n", "a\r\nB\r\nc\r\n")
        XCTAssertEqual(page.rows.map(\.op), [.equal, .delete, .insert, .equal])
        XCTAssertEqual(page.rows.map { text(page, $0) }, ["a", "b", "B", "c"])
        // A change of the line ends alone is still a change.
        XCTAssertEqual(LineDiff.counts("a\nb\n", "a\r\nb\r\n").added, 2)
    }

    func testAPatchOfAFileWithWindowsLineEnds() {
        let rows = UnifiedDiff.rows("@@ -1,3 +1,3 @@\r\n a\r\n-b\r\n+B\r\n \r\n")
        XCTAssertEqual(rows.count, 4)
        let page = DiffPage(.patch("@@ -1,3 +1,3 @@\n a\r\n-b\r\n+B\r\n \r\n"), wide: 1.6)
        XCTAssertEqual(page.rows.map { text(page, $0) }, ["a", "b", "B", ""])
        XCTAssertEqual(page.rows.map(\.op), [.equal, .delete, .insert, .equal])
    }

    // MARK: Colours

    /// Each line has the colours it has in its side, coloured whole.
    func testLinesHaveTheirSidesColours() throws {
        let old = "let a = 1 // one\n/* begins\nstill in it */\nlet s = \"中文 🎉\"\nlet b = 2\n"
        let new = "let a = 1 // one\n/* begins\nanother line\nstill in it */\nlet s = \"中文 🎉!\"\nlet b = 2\nlet c = 3\n"
        for dark in [false, true] {
            let made = DiffPage.made(.sides(old: old, new: new), language: "swift", dark: dark, wide: 1.6)
            XCTAssertTrue(made.whole)
            let sides = [old, new].map { NativeHighlighter.painted($0, language: "swift", dark: dark)! }
            var colours = Set<UIColor>()
            for row in made.page.rows {
                let side = sides[row.op == .delete ? 0 : 1]
                let number = try XCTUnwrap(row.op == .delete ? row.old : row.new)
                let before = LineDiff.lines(side.string).prefix(number - 1).reduce(0) { $0 + $1.utf16.count + 1 }
                for i in 0..<row.length {
                    let is_ = made.page.text.attribute(.foregroundColor, at: row.start + i, effectiveRange: nil) as? UIColor
                    let was = side.attribute(.foregroundColor, at: before + i, effectiveRange: nil) as? UIColor
                    XCTAssertEqual(is_, was, "\(row) at \(i)")
                    if let is_ { colours.insert(is_) }
                }
            }
            XCTAssertGreaterThan(colours.count, 2)
        }
    }

    func testALanguageOnlyTheOtherHighlighterKnowsSaysSo() {
        XCTAssertTrue(DiffPage.made(.sides(old: "a", new: "b"), language: "", dark: false, wide: 1.6).whole)
        XCTAssertTrue(DiffPage.made(.patch("@@ -1 +1 @@\n-a\n+b\n"), language: "swift", dark: false, wide: 1.6).whole)
    }

    // MARK: On the screen

    /// Eight lines of a diff as one text stand where eight texts of one did.
    func testLinesOfADiffAreAsFarApartAsTheirRows() {
        for type in DynamicTypeSize.allCases {
            let metrics = SourceMetrics.of(type, scale: 3, face: .diff)
            guard let spacing = metrics.spacing else { XCTFail("no spacing for \(type)"); continue }
            let text = Text(verbatim: ["let a", "中文，标点。", "日本語", "ok 🎉", "", "é ∑ → ✓"].joined(separator: "\n"))
                .font(SourceMetrics.Face.diff.font).lineSpacing(spacing).fixedSize()
                .dynamicTypeSize(type).environment(\.displayScale, 3)
            let height = UIHostingController(rootView: text).sizeThatFits(in: CGSize(width: 2000, height: 10_000)).height
            XCTAssertEqual(height, metrics.row * 6 - SourceMetrics.Face.diff.pad, accuracy: 0.5, "\(type)")
        }
    }

    func testOnlyTheBlocksNearThePageAreMade() {
        let top: (Int) -> CGFloat = { CGFloat($0) * 100 }
        func near(_ y: CGFloat, _ height: CGFloat = 800, count: Int = 100) -> Range<Int> {
            CodeColumn<EmptyView>.near(CGRect(x: 0, y: y, width: 400, height: height), count: count, top: top)
        }
        XCTAssertEqual(near(0), 0..<12)
        XCTAssertEqual(near(5_000), 47..<62)
        XCTAssertEqual(near(9_500), 92..<100)
        // Far below what the page shows, or far above it.
        XCTAssertTrue(near(-5_000).isEmpty)
        XCTAssertTrue(near(50_000).count <= 1)
        XCTAssertEqual(CodeColumn<EmptyView>.near(nil, count: 7, top: top), 0..<7)
        XCTAssertTrue(near(0, count: 0).isEmpty)
    }

    private final class Made { var ids = Set<Int>() }

    private struct Probe: View {
        let made: Made
        let id: Int
        var body: some View {
            made.ids.insert(id)
            return Color.red.frame(height: 100)
        }
    }

    /// The first frame has its blocks: the box doesn't come up empty.
    func testTheBlocksOnTheScreenAreThereAtOnce() {
        let made = Made()
        let view = ScrollView {
            VStack {
                CodeColumn(count: 500, top: { CGFloat($0) * 100 }, width: 900) { Probe(made: made, id: $0) }
            }
        }
        let window = UIWindow(frame: CGRect(x: 0, y: 0, width: 400, height: 800))
        window.rootViewController = UIHostingController(rootView: view)
        window.isHidden = false
        window.layoutIfNeeded()
        XCTAssertTrue(made.ids.isSuperset(of: 0..<8), "\(made.ids.sorted())")
        XCTAssertLessThan(made.ids.count, 20)
        window.isHidden = true
    }

    // MARK: Output

    func testOutputIsCutIntoRowsWithoutNumbers() {
        let long = String(repeating: "word ", count: 100)
        let page = CodeBox.page("one\n\n" + long + "\nsee http://localhost:3000/a.", link: .red, wide: 1.6)
        XCTAssertEqual(page.source.gutter, 0)
        let rows = page.source.rows.map { String(page.source.text(of: $0).characters) }
        XCTAssertEqual(rows[0], "one")
        XCTAssertEqual(rows[1], "")
        XCTAssertEqual(rows.dropFirst(2).dropLast().joined(), long)
        XCTAssertLessThanOrEqual(page.columns, CodeBox.wrap)
        let last = page.source.text(of: page.source.rows.last!)
        XCTAssertEqual(last.runs.compactMap(\.link).map(\.absoluteString), ["http://localhost:3000/a"])
    }

    func testOutputStopsAtTheMost() {
        let page = CodeBox.page(String(repeating: "中文 line\n", count: 10_000), link: .red, wide: 1.6)
        let text = page.source.text.string
        XCTAssertEqual(text.count, CodeBox.most + 2)
        XCTAssertTrue(text.hasSuffix("\n…"))
    }

    func testRowsOfABoxTakeTheirRoom() {
        let page = CodeBox.page("one\n\nthree\n", link: .red, wide: 1.6)
        let metrics = SourceMetrics.of(.large, scale: 3)
        let block = SourceBlock(page: page.source, id: 0, metrics: metrics, rest: SourceRest())
        let height = UIHostingController(rootView: block).sizeThatFits(in: CGSize(width: 400, height: 10_000)).height
        XCTAssertEqual(height, metrics.row * 3, accuracy: 0.01)
    }

    // MARK: Pages

    func testAPageStaysUntilTheNextIsThere() async {
        let pages = CodePages<String, Int>()
        XCTAssertNil(pages.page("a") { nil })
        await pages.make("a") { _ in 1 }
        XCTAssertEqual(pages.page("a") { nil }, 1)
        XCTAssertEqual(pages.page("b") { nil }, 1, "the last one, until b's is made")
        await pages.make("b") { first in
            first(2)
            XCTAssertEqual(pages.page("b") { nil }, 2)
            return 3
        }
        XCTAssertEqual(pages.page("b") { nil }, 3)
        var asked = 0
        await pages.make("b") { _ in asked += 1; return 4 }
        XCTAssertEqual(asked, 0, "it is here already")
        XCTAssertEqual(pages.page("c") { (5, true) }, 5)
        await pages.make("c") { _ in asked += 1; return 6 }
        XCTAssertEqual(asked, 0, "made where it was shown")
    }

    func testAnOlderPageDoesNotTakeANewerOnesPlace() async {
        let pages = CodePages<String, Int>()
        await pages.make("a") { _ in
            await pages.make("b") { _ in 2 }
            return 1
        }
        XCTAssertEqual(pages.page("b") { nil }, 2)
    }
}
