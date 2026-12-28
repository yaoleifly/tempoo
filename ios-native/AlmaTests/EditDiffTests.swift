import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// What an edit changes, as an agent's chat and its approval card show it
/// (postmortem/559).
@MainActor
final class EditDiffTests: XCTestCase {
    private func page(_ old: String, _ new: String) -> EditPage { EditPage(old: old, new: new, wide: 1.6) }

    private func lines(_ page: EditPage) -> [String] { page.blocks.flatMap(\.lines) }

    /// The lines as a card had them when each was a text of its own.
    private func plain(_ old: String, _ new: String) -> [String] {
        let a = old.components(separatedBy: "\n"), b = new.components(separatedBy: "\n")
        var head = 0
        while head < a.count, head < b.count, a[head] == b[head] { head += 1 }
        var tail = 0
        while tail < a.count - head, tail < b.count - head, a[a.count - 1 - tail] == b[b.count - 1 - tail] { tail += 1 }
        return a[max(0, head - 2)..<head].map { " " + $0 } + a[head..<(a.count - tail)].map { "-" + $0 }
            + b[head..<(b.count - tail)].map { "+" + $0 } + a[(a.count - tail)..<min(a.count, a.count - tail + 2)].map { " " + $0 }
    }

    func testAnEditShowsWhatChangedAndTwoLinesAround() {
        XCTAssertEqual(lines(page("a\nb\nc\nd\ne\nf\ng", "a\nb\nc\nD\nD2\ne\nf\ng")), [" b", " c", "-d", "+D", "+D2", " e", " f"])
    }

    func testLinesAreTheOnesTheyWere() {
        var seed: UInt64 = 7
        func next(_ n: Int) -> Int { seed = seed &* 6364136223846793005 &+ 1442695040888963407; return Int(seed >> 33) % n }
        let words = ["a", "b", "", "let x = 1", "中文", "🎉 ok", "\tif"]
        func side() -> String { (0...next(30)).map { _ in words[next(words.count)] }.joined(separator: "\n") }
        for _ in 0..<500 {
            let old = side(), new = side()
            guard !old.isEmpty, !new.isEmpty else { continue }
            XCTAssertEqual(lines(page(old, new)), plain(old, new))
        }
    }

    /// A new file has no old line, and one that is emptied no new one.
    func testAnEmptySideHasNoLines() {
        XCTAssertEqual(lines(page("", "a\nb")), ["+a", "+b"])
        XCTAssertEqual(lines(page("a", "")), ["-a"])
        XCTAssertTrue(page("", "").blocks.isEmpty)
    }

    func testBlocksHoldEveryLineOnceInOrder() {
        let old = (1...21).map { "old \($0)" }.joined(separator: "\n"), new = (1...40).map { "new \($0)" }.joined(separator: "\n")
        let page = page("same\n" + old + "\nend", "same\n" + new + "\nend")
        var row = 0
        for block in page.blocks {
            XCTAssertEqual(block.first, row)
            XCTAssertTrue((1...SourceBlock.size).contains(block.lines.count))
            let sign = block.kind == .kept ? " " : block.kind == .added ? "+" : "-"
            XCTAssertTrue(block.lines.allSatisfy { $0.hasPrefix(sign) })
            row += block.lines.count
        }
        XCTAssertEqual(row, page.rows)
        XCTAssertEqual(page.rows, 63)
        XCTAssertEqual(page.blocks.count, 1 + 3 + 5 + 1)
    }

    /// Only a line feed ends a line, and nothing else may begin one inside a
    /// block: the fills would stand beside the wrong lines.
    func testLineEnds() {
        XCTAssertEqual(lines(page("", "a\r\nb\u{2028}c\u{0B}d\r")), ["+a", "+b c d"])
        XCTAssertEqual(lines(page("a\nb", "a\r\nb")), ["-a", "+a", " b"])
    }

    func testALongLineIsCutAndStandsAlone() {
        let page = page("", "a\n" + String(repeating: "x", count: 5_000) + "\nb")
        XCTAssertEqual(page.blocks.map(\.lines.count), [1, 1, 1])
        XCTAssertEqual(page.blocks[1].lines[0].count, 1 + DiffPage.lineCap + 2)
        XCTAssertTrue(page.blocks[1].lines[0].hasSuffix(" …"))
        // Not through the middle of an emoji.
        let emoji = lines(self.page("", "a" + String(repeating: "🎉", count: 800)))[0]
        XCTAssertFalse(emoji.unicodeScalars.contains("\u{FFFD}"))
        XCTAssertEqual(emoji.utf16.count, 1 + DiffPage.lineCap - 1 + 2)
    }

    /// Eight lines in one text stand where eight texts did.
    func testLinesAreAsFarApartAsTheirRows() {
        for type in DynamicTypeSize.allCases {
            let metrics = SourceMetrics.of(type, scale: 3, face: .edit)
            guard let spacing = metrics.spacing else { XCTFail("no spacing for \(type)"); continue }
            let text = Text(verbatim: ["+let a", "+中文，标点。", "+日本語", "+ok 🎉", "+", "+é ∑ → ✓"].joined(separator: "\n"))
                .font(SourceMetrics.Face.edit.font).lineSpacing(spacing).fixedSize()
                .dynamicTypeSize(type).environment(\.displayScale, 3)
            let height = UIHostingController(rootView: text).sizeThatFits(in: CGSize(width: 2000, height: 10_000)).height
            XCTAssertEqual(height, metrics.row * 6, accuracy: 0.5, "\(type)")
        }
    }

    private func texts(in view: UIView) -> Int {
        var n = 0
        func look(_ layer: CALayer) {
            if layer.contents != nil || String(describing: Swift.type(of: layer)).contains("Drawing") { n += 1 }
            layer.sublayers?.forEach(look)
        }
        look(view.layer)
        return n
    }

    /// A card asking to write a long file makes what a short one does.
    func testALongFileMakesOnlyTheLinesNearTheCard() throws {
        func layers(_ count: Int) -> Int {
            let text = (1...count).map { "line \($0)" }.joined(separator: "\n")
            let view = ScrollView(.vertical) { EditDiff(old: "", new: text) }
                .frame(maxHeight: 170).fixedSize(horizontal: false, vertical: true)
            let window = UIWindow(frame: CGRect(x: 0, y: 0, width: 400, height: 800))
            let host = UIHostingController(rootView: view)
            window.rootViewController = host
            window.isHidden = false
            window.layoutIfNeeded()
            defer { window.isHidden = true }
            return texts(in: host.view)
        }
        let short = layers(200), long = layers(5_000)
        XCTAssertGreaterThan(short, 2)
        XCTAssertLessThan(short, 20)
        XCTAssertEqual(short, long)
    }

    /// The card is as high as its lines, before any of them is made.
    func testTheCardIsAsHighAsItsLines() {
        let row = SourceMetrics.of(.large, scale: 3, face: .edit).row
        func height(_ count: Int) -> CGFloat {
            let text = (1...count).map { "line \($0)" }.joined(separator: "\n")
            let view = ScrollView(.vertical) { EditDiff(old: "", new: text) }
                .frame(maxHeight: 170).fixedSize(horizontal: false, vertical: true)
                .dynamicTypeSize(.large).environment(\.displayScale, 3)
            return UIHostingController(rootView: view).sizeThatFits(in: CGSize(width: 390, height: 800)).height
        }
        XCTAssertEqual(height(3), row * 3 + 12, accuracy: 0.5)
        XCTAssertEqual(height(2_000), 170, accuracy: 0.5)
    }
}
