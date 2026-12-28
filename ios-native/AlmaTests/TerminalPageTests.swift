import SwiftUI
import XCTest
@testable import Alma

/// The screen is drawn a row at a time, only the rows near it: each must look
/// as it did when the whole text was one.
@MainActor
final class TerminalPageTests: XCTestCase {
    private var seed: UInt64 = 7
    private func random(_ n: Int) -> Int {
        seed = seed &* 6364136223846793005 &+ 1442695040888963407
        return Int((seed >> 33) % UInt64(n))
    }

    /// Text as an agent writes it: colours that run on over the ends of
    /// lines, boxes, Chinese, links, a cursor.
    private func screen(rows: Int) -> String {
        let words = ["let", "页面", "│", "─────", "⏺", "error:", "  ", "日本語", "✓", "a_b", "🙂", "█▀", "1.", "é"]
        let escapes = ["\u{1B}[0m", "\u{1B}[1m", "\u{1B}[2m", "\u{1B}[3;4m", "\u{1B}[7m", "\u{1B}[27m", "\u{1B}[31m", "\u{1B}[92m", "\u{1B}[39m",
                       "\u{1B}[48;5;24m", "\u{1B}[38;2;200;100;0m", "\u{1B}[49m", "\u{1B}[104m", "\u{1B}[K", "\u{1B}]8;;https://a.b\u{07}",
                       "\u{1B}]8;;\u{1B}\\", "\u{1B}[m", "\u{1B}[22;24m"]
        return (0..<rows).map { _ in
            (0..<random(9)).map { _ in (random(2) == 0 ? escapes[random(escapes.count)] : "") + words[random(words.count)] + (random(3) == 0 ? " " : "") }.joined()
        }.joined(separator: "\n")
    }

    /// Characters with the style each is in.
    private func looks(_ scan: ANSIText.Scan) -> [(UnicodeScalar, ANSIText.Style)] {
        var out = scan.text.unicodeScalars.map { ($0, ANSIText.Style()) }
        for run in scan.runs { for i in run.lo..<run.hi { out[i].1 = scan.styles[run.style] } }
        return out
    }

    func testARowAloneLooksAsItDoesInTheWholeText() {
        for _ in 0..<60 {
            let raw = screen(rows: 30)
            let page = TerminalPage(raw, paneColumns: 80, phoneColumns: nil)
            let whole = looks(ANSIText.scan(raw)).split(omittingEmptySubsequences: false) { $0.0 == "\n" }
            XCTAssertEqual(page.rows.count, whole.count)
            for (row, old) in zip(page.rows, whole) {
                let new = looks(ANSIText.scan(row.text, from: row.style))
                XCTAssertTrue(new.elementsEqual(old, by: ==), "the row \(row.text.debugDescription)")
            }
        }
    }

    /// Every character stands on its own cells, whatever its font gives it.
    func testCharactersStandOnTheirCells() throws {
        // Emoji are wider for their size the smaller they are.
        for size in [8, 11, 13, 13.5, 17, 26] as [CGFloat] {
            let ink = ink(size)
            for row in TerminalPage(screen(rows: 60), paneColumns: 80, phoneColumns: nil).rows {
                let text = ANSIText.scan(row.text).text, drawn = ink.drawing(row)
                guard let line = drawn.line else { continue }
                // Where each letter is drawn (a caret stands in the middle
                // of the room between two).
                var drawnAt: [Int: CGFloat] = [:], emoji: Set<Int> = []
                for run in CTLineGetGlyphRuns(line) as! [CTRun] {
                    let n = CTRunGetGlyphCount(run)
                    let font = (CTRunGetAttributes(run) as NSDictionary)[kCTFontAttributeName as String] as! CTFont
                    let inEmoji = CTFontCopyPostScriptName(font) as String == "AppleColorEmoji"
                    var places = [CGPoint](repeating: .zero, count: n), units = [CFIndex](repeating: 0, count: n)
                    CTRunGetPositions(run, CFRange(location: 0, length: n), &places)
                    CTRunGetStringIndices(run, CFRange(location: 0, length: n), &units)
                    for (unit, place) in zip(units, places) {
                        drawnAt[unit] = min(drawnAt[unit] ?? .infinity, place.x)
                        if inEmoji { emoji.insert(unit) }
                    }
                }
                var unit = 0, cell = 0
                for ch in text {
                    if let x = drawnAt[unit] { XCTAssertEqual(x, CGFloat(cell) * ink.face.cell, accuracy: 0.6, "\(ch) in \(text)") }
                    if emoji.contains(unit) { XCTAssertEqual(TerminalCells.width(of: ch), 2, "\(ch) is one cell, so it is a plain mark") }
                    unit += ch.utf16.count
                    cell += TerminalCells.width(of: ch)
                }
            }
        }
    }

    func testPaintedCellsAreWhole() {
        let ink = ink(13), cell = ink.face.cell
        func spans(_ text: String) -> [ClosedRange<Int>] {
            ink.drawing(.init(text: text, style: .init())).spans.map { Int(($0.x / cell).rounded())...Int((($0.x + $0.width) / cell).rounded()) }
        }
        XCTAssertEqual(spans("ab\u{1B}[41mcd\u{1B}[1mef\u{1B}[42m页\u{1B}[0m gh"), [2...6, 6...8])
        XCTAssertEqual(spans("ab cd"), [])
        XCTAssertEqual(ink.drawing(.init(text: "ab\u{1B}[41m  \u{1B}[0m    ", style: .init())).cells, 4)
        XCTAssertEqual(ink.drawing(.init(text: "     ", style: .init())).cells, 0)
        XCTAssertEqual(ink.drawing(.init(text: "ok   ", style: .init())).cells, 2)
        XCTAssertEqual(TerminalPage.Row(text: "\u{1B}[41mok \u{1B}[0m  ", style: .init()).plain, "ok")
    }

    private func ink(_ size: CGFloat) -> TerminalInk {
        TerminalInk(face: TerminalRowFace(font: TerminalFont.current.uiFont(size: size), scheme: .resolved(dark: true), scale: 3), traits: .current)
    }

    func testCarryIsWhatThePartsAboveLeaveOff() {
        var style = ANSIText.Style()
        ANSIText.carry("\u{1B}[1;31mred\u{1B}]0;a [32m title\u{07} on", &style)
        XCTAssertEqual(style, ANSIText.Style(fg: .indexed(1), bold: true))
        ANSIText.carry("still \u{1B}[48;2;1;2;3mpainted\u{1B}[22m", &style)
        XCTAssertEqual(style, ANSIText.Style(fg: .indexed(1), bg: .rgb(1, 2, 3)))
        ANSIText.carry("\u{1B}[0m", &style)
        XCTAssertEqual(style, ANSIText.Style())
    }

    /// A line printed below, and a history read back above, leave the rows
    /// that were there with their numbers, so they are not drawn again.
    /// What is kept of the screens before gives the page the whole screen
    /// does, and only what changed is made again (postmortem 649).
    func testAScreenThatComesAgainIsLaidOutAsTheWhole() {
        for _ in 0..<40 {
            let kept = TerminalReflow.Reflower()
            var lines = screen(rows: 20).components(separatedBy: "\n"), width: Int? = 24
            for _ in 0..<30 {
                switch random(7) {
                case 0: lines.removeFirst(); lines.append(screen(rows: 1))
                case 1: lines.insert(screen(rows: 1), at: random(lines.count))
                case 2 where lines.count > 2: lines.remove(at: random(lines.count))
                case 3: width = [nil, 6, 14, 24, 50][random(5)]
                default: lines[random(lines.count)] = screen(rows: 1)
                }
                let text = lines.joined(separator: "\n")
                XCTAssertEqual(TerminalPage(text, paneColumns: 40, phoneColumns: width, kept: kept), TerminalPage(text, paneColumns: 40, phoneColumns: width))
                XCTAssertEqual(kept.widest(text), TerminalReflow.widest(text))
            }
        }
        let kept = TerminalReflow.Reflower()
        var made = 0
        func lay(_ lines: [String]) -> Int {
            made = 0
            var style = ANSIText.Style()
            kept.lay(lines.joined(separator: "\n"), paneColumns: 120, to: 40) { row in
                if !row.carried { made += 1 }
                row.carry(&style)
            }
            return made
        }
        var lines = (0..<50).map { "\u{1B}[2m\($0)\u{1B}[0m " + String(repeating: "word ", count: 12) + "\($0)" }
        XCTAssertEqual(lay(lines), 100)
        lines[20] = "\u{1B}[2m20\u{1B}[0m " + String(repeating: "other ", count: 10)
        XCTAssertEqual(lay(lines), 2)
        XCTAssertEqual(lay(lines), 0)
    }

    func testRowsKeepTheirNumbers() {
        func page(_ r: Range<Int>) -> TerminalPage { TerminalPage(r.map { "line \($0)" }.joined(separator: "\n"), paneColumns: 80, phoneColumns: nil) }
        let first = page(100..<160)
        let printed = page(103..<163).numbered(after: first)
        XCTAssertEqual(printed.first, first.first + 3)
        XCTAssertEqual(printed.rows[0], first.rows[3])
        let history = page(0..<163).numbered(after: printed)
        XCTAssertEqual(history.end, printed.end)
        XCTAssertEqual(history.rows[history.rows.count - 60], printed.rows[0])
        let longer = page(0..<2000).numbered(after: page(1500..<2000).numbered(after: history))
        XCTAssertEqual(longer.end, history.end)
    }

    /// A sheet of `page` in a scroll view 600 high.
    private func open(_ page: TerminalPage) throws -> (UIWindow, UIScrollView, TerminalSheet, TerminalRowFace) {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 390, height: 800)
        let scroll = UIScrollView(frame: CGRect(x: 0, y: 120, width: 390, height: 600))
        scroll.contentInsetAdjustmentBehavior = .never
        let sheet = TerminalSheet(), face = TerminalRowFace(font: TerminalFont.current.uiFont(size: 13), scheme: .resolved(dark: true), scale: 3)
        window.addSubview(scroll)
        scroll.addSubview(sheet)
        window.isHidden = false
        lay(page, in: sheet, scroll, face)
        return (window, scroll, sheet, face)
    }

    private func lay(_ page: TerminalPage, in sheet: TerminalSheet, _ scroll: UIScrollView, _ face: TerminalRowFace) {
        sheet.show(page, face: face, selectable: true)
        sheet.frame = CGRect(x: 0, y: 0, width: 390, height: CGFloat(page.rows.count) * face.height)
        scroll.contentSize = sheet.frame.size
    }

    private func numbers(_ n: Range<Int>) -> TerminalPage {
        TerminalPage(n.map { "line \($0)" }.joined(separator: "\n"), paneColumns: 80, phoneColumns: nil)
    }

    func testOnlyTheRowsNearTheScreenAreMade() throws {
        let page = numbers(0..<20000)
        let (window, scroll, sheet, face) = try open(page)
        defer { window.isHidden = true }
        func check(_ line: UInt = #line) {
            let top = Int(scroll.contentOffset.y / face.height), foot = min(page.rows.count - 1, Int((scroll.contentOffset.y + 599) / face.height))
            for n in top...foot { XCTAssertNotNil(sheet.rows[n], "row \(n)", line: line) }
            XCTAssertLessThan(sheet.rows.count, 130, line: line)
            for (n, row) in sheet.rows { XCTAssertEqual(row.cells.minY, CGFloat(n) * face.height, accuracy: 0.01, line: line) }
        }
        scroll.contentOffset.y = scroll.contentSize.height - 600
        sheet.layoutIfNeeded()
        check()
        // A drag, a flick, a jump: the rows are there in the same step.
        for step in [3.0, 40, 900, 9000, -5000, 12, 200000, -260000] {
            for _ in 0..<12 {
                scroll.contentOffset.y = min(max(0, scroll.contentOffset.y - step), scroll.contentSize.height - 600)
                check()
            }
        }
        // More room, as when the keyboard goes.
        scroll.frame.size.height = 760
        let foot = Int((scroll.contentOffset.y + 759) / face.height)
        XCTAssertNotNil(sheet.rows[min(foot, page.rows.count - 1)])
    }

    /// What is on the screen is neither made nor drawn again by a scroll or
    /// by a line printed below it.
    func testRowsStayAsDrawn() throws {
        let old = numbers(100..<160)
        let (window, scroll, sheet, face) = try open(old)
        defer { window.isHidden = true }
        scroll.contentOffset.y = scroll.contentSize.height - 600
        sheet.layoutIfNeeded()
        for row in sheet.rows.values { row.displayIfNeeded() }
        let before = sheet.rows
        let printed = numbers(103..<163).numbered(after: old)
        lay(printed, in: sheet, scroll, face)
        sheet.layoutIfNeeded()
        var same = 0
        for (n, row) in sheet.rows where before[n] === row {
            same += 1
            XCTAssertFalse(row.needsDisplay(), "row \(n)")
        }
        XCTAssertGreaterThan(same, 30)
        for (n, row) in sheet.rows { XCTAssertEqual(row.cells.minY, CGFloat(n - printed.first) * face.height, accuracy: 0.01) }
    }

    /// A row's height is the font's, on whole pixels, whatever it holds.
    func testEveryRowIsOneHeight() {
        for scale in [2.0, 3.0] {
            let face = TerminalRowFace(font: TerminalFont.current.uiFont(size: 11.5), scheme: nil, scale: scale)
            XCTAssertEqual((face.height * scale).rounded(), face.height * scale, accuracy: 0.001)
            let ink = TerminalInk(face: face, traits: .current)
            for text in ["plain", "中文和 English", "🙂"] {
                let row = TerminalRowLayer()
                row.take(.init(text: text, style: .init()), ink: ink)
                row.stand(at: 40)
                XCTAssertEqual(row.cells.minY, 40, accuracy: 0.01)
                XCTAssertEqual(row.cells.height, face.height, accuracy: 0.01)
                for side in [row.bounds.width, row.bounds.height, row.position.y] {
                    XCTAssertEqual((side * scale).rounded(), side * scale, accuracy: 0.01, text)
                }
            }
        }
    }

    func testVoiceOverReadsTheRows() throws {
        let (window, scroll, sheet, _) = try open(numbers(0..<3000))
        defer { window.isHidden = true }
        scroll.contentOffset.y = scroll.contentSize.height - 600
        let read = (sheet.accessibilityElements ?? []).compactMap { ($0 as? UIAccessibilityElement)?.accessibilityLabel }
        XCTAssertEqual(read.last, "line 2999")
        XCTAssertLessThan(read.count, 130)
        XCTAssertGreaterThan(read.count, 30)
    }

    /// The widest row, in cells: a Chinese character takes two, and the
    /// spaces at a row's end count.
    func testTheWidestRowIsMeasuredInCells() {
        XCTAssertEqual(TerminalReflow.widest("ab\n\u{1B}[31m页面\u{1B}[0m c\nabc   "), 6)
        XCTAssertEqual(TerminalReflow.widest("页面页面\nabc"), 8)
        XCTAssertEqual(TerminalReflow.widest(""), 0)
        XCTAssertEqual(TerminalReflow.widest("中 "), 3)
    }

    func testTheBlankEndIsCutOff() {
        XCTAssertEqual("a\n\u{1B}[2mb\u{1B}[0m\n \n\u{1B}[0m  \n".trimmingTrailingBlankLines(), "a\n\u{1B}[2mb\u{1B}[0m")
        XCTAssertEqual("a\n\nb".trimmingTrailingBlankLines(), "a\n\nb")
        XCTAssertEqual("\n  \n".trimmingTrailingBlankLines(), "")
        XCTAssertEqual("".trimmingTrailingBlankLines(), "")
    }

    func testAnEmptyRowOfABoxHasNothingToCopy() {
        XCTAssertFalse(TerminalSheet.saysSomething(""))
        XCTAssertFalse(TerminalSheet.saysSomething("    "))
        XCTAssertFalse(TerminalSheet.saysSomething("│        │"))
        XCTAssertFalse(TerminalSheet.saysSomething("╭────────╮"))
        XCTAssertTrue(TerminalSheet.saysSomething("│ ls     │"))
        XCTAssertTrue(TerminalSheet.saysSomething("⏺"))
    }
}
