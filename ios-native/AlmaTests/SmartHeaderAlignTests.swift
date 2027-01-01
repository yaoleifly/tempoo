import SwiftUI
import XCTest
@testable import Alma

/// The names of the smart categories start on one line whatever their marks
/// (SF Symbols are 13 to 18 points wide at one size), in the chat list and
/// on the Agents tab, folded or open. Measured on what is drawn.
@MainActor
final class SmartHeaderAlignTests: XCTestCase {
    private let symbols = ["bug", "sparkles", "code", "rocket", "book", "palette", "wrench", "message", "layers"]
        .map { SmartCategory(id: $0, name: $0, icon: $0).symbol }
    private let width: CGFloat = 320

    func testChatListNamesShareOneStart() throws {
        for folded in [false, true] {
            try sameStart("chat list, folded \(folded)") { symbol, title in
                ListLabelText(label: .group(GroupLine(key: "k", title: title, kind: .smart(categoryId: "c", symbol: symbol), count: 7, collapsed: folded)), first: true)
            }
        }
    }

    func testAgentsNamesShareOneStart() throws {
        var starts: [CGFloat] = []
        for folded in [false, true] {
            starts.append(try sameStart("agents, folded \(folded)") { symbol, title in
                FoldHeader(Text(verbatim: title), symbol: symbol, count: 7, folded: folded) {}
            })
        }
        XCTAssertEqual(starts[0], starts[1], accuracy: 0.34, "folding moves the name")
    }

    /// A category's header is the other sections' header with a mark: the
    /// same leading edge, height and, while folded, chevron.
    func testCategoryHeaderIsTheSectionsHeader() throws {
        for folded in [false, true] {
            let plain = try ink(FoldHeader(title: "Pinned", count: 7, folded: folded) {})
            let smart = try ink(FoldHeader(Text(verbatim: "Misc tasks"), symbol: "sparkles", count: 7, folded: folded) {})
            XCTAssertEqual(plain.columns.first!, smart.columns.first!, accuracy: 1.5, "leading edge, folded \(folded)")
            // The chevron stands at the row's end while folded; an open
            // section draws none, and its row ends with the name.
            if folded {
                XCTAssertGreaterThan(plain.columns.last!, width - 4, "chevron at the end")
                XCTAssertEqual(plain.columns.last!, smart.columns.last!, accuracy: 0.34, "chevron")
            } else {
                XCTAssertLessThan(plain.columns.last!, width / 2, "no chevron while open")
                XCTAssertLessThan(smart.columns.last!, width / 2, "no chevron while open")
            }
            XCTAssertEqual(plain.height, smart.height, accuracy: 1, "height, folded \(folded)")
        }
    }

    @discardableResult
    private func sameStart<V: View>(_ what: String, _ row: (String, String) -> V) throws -> CGFloat {
        var first: CGFloat?
        for symbol in symbols {
            let start = try nameStart(row(symbol, "HHHH"), without: row(symbol, " "))
            let mark = try XCTUnwrap(ink(row(symbol, "HHHH")).columns.first)
            XCTAssertLessThan(mark, 2.5, "\(what): \(symbol) stands off the leading edge")
            XCTAssertGreaterThan(start, 15, "\(what): \(symbol) has no column")
            if let first { XCTAssertEqual(start, first, accuracy: 0.34, "\(what): the name after \(symbol)") }
            first = first ?? start
        }
        return try XCTUnwrap(first)
    }

    /// Where a row first differs from the same row without its name (a space
    /// for a name: an empty one makes the row lower and moves the mark).
    private func nameStart<A: View, B: View>(_ row: A, without bare: B) throws -> CGFloat {
        let a = try pixels(row), b = try pixels(bare)
        XCTAssertEqual(a.w, b.w)
        for x in 0..<a.w where (0..<min(a.h, b.h)).contains(where: { abs(Int(a.alpha[$0 * a.w + x]) - Int(b.alpha[$0 * b.w + x])) > 40 }) {
            return CGFloat(x) / 3
        }
        XCTFail("no name drawn")
        return 0
    }

    private func ink<V: View>(_ row: V) throws -> (columns: [CGFloat], height: CGFloat) {
        let p = try pixels(row)
        let columns = (0..<p.w).filter { x in (0..<p.h).contains { p.alpha[$0 * p.w + x] > 40 } }.map { CGFloat($0) / 3 }
        XCTAssertFalse(columns.isEmpty, "nothing drawn")
        return (columns, CGFloat(p.h) / 3)
    }

    private func pixels<V: View>(_ row: V) throws -> (w: Int, h: Int, alpha: [UInt8]) {
        let r = ImageRenderer(content: row.frame(width: width))
        r.scale = 3
        let image = try XCTUnwrap(r.cgImage)
        let w = image.width, h = image.height
        var alpha = [UInt8](repeating: 0, count: w * h)
        let ctx = try XCTUnwrap(CGContext(data: &alpha, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w,
                                          space: CGColorSpaceCreateDeviceGray(), bitmapInfo: CGImageAlphaInfo.alphaOnly.rawValue))
        ctx.draw(image, in: CGRect(x: 0, y: 0, width: w, height: h))
        return (w, h, alpha)
    }
}
