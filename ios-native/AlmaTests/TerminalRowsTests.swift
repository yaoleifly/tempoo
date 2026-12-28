import SwiftTerm
import UIKit
import XCTest
@testable import Alma

/// The terminal keeps a picture of each row (TerminalRows) and draws only the
/// rows that changed: what is on screen has to be what SwiftTerm would have
/// drawn, and a scroll must not draw the screen again.
@MainActor
final class TerminalRowsTests: XCTestCase {
    /// Passes on what the app's own delegate does.
    nonisolated private final class Passing: NSObject, TerminalViewDelegate {
        func sizeChanged(source: TerminalView, newCols: Int, newRows: Int) {}
        func setTerminalTitle(source: TerminalView, title: String) {}
        func hostCurrentDirectoryUpdate(source: TerminalView, directory: String?) {}
        func send(source: TerminalView, data: ArraySlice<UInt8>) {}
        func scrolled(source: TerminalView, position: Double) {}
        func requestOpenLink(source: TerminalView, link: String, params: [String: String]) {}
        func bell(source: TerminalView) {}
        func clipboardCopy(source: TerminalView, content: Data) {}
        func clipboardRead(source: TerminalView) -> Data? { nil }
        func iTermContent(source: TerminalView, content: ArraySlice<UInt8>) {}
        func rangeChanged(source: TerminalView, startY: Int, endY: Int) {
            MainActor.assumeIsolated { (source as? MirrorTerminalView)?.outputWillShow() }
        }
    }

    private var window: UIWindow!
    private var host: TerminalHostView!
    private let passing = Passing()
    private var saved: String?
    private var term: MirrorTerminalView { host.terminal }
    private var drawn: Int { term.text!.drawn }

    override func setUp() async throws {
        saved = UserDefaults.standard.string(forKey: TerminalScheme.defaultsKey)
        // In a scene, or nothing is put on screen (and drawn).
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 390, height: 640)
        host = TerminalHostView(cols: 44, rows: 20)
        // Clear of the status bar: the system blurs a scroll view under it.
        host.frame = CGRect(x: 0, y: 120, width: 390, height: 420)
        term.terminalDelegate = passing
        window.addSubview(host)
        window.isHidden = false
    }

    override func tearDown() async throws {
        window.isHidden = true
        window = nil
        host = nil
        UserDefaults.standard.set(saved, forKey: TerminalScheme.defaultsKey)
    }

    private func settle(_ seconds: TimeInterval = 0.06) {
        RunLoop.main.run(until: Date(timeIntervalSinceNow: seconds))
        CATransaction.flush()
    }

    private func write(_ text: String) {
        term.mirrorFeed(text)
        settle()
    }

    /// The window's own scale: SwiftTerm draws its lines as thick as the
    /// screen's points allow.
    private var scale: CGFloat { term.traitCollection.displayScale }

    private func bitmap(_ size: CGSize, _ paint: (CGContext) -> Void) -> [UInt8] {
        let w = Int(size.width * scale), h = Int(size.height * scale)
        var px = [UInt8](repeating: 0, count: w * h * 4)
        px.withUnsafeMutableBytes { raw in
            let c = CGContext(data: raw.baseAddress, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4,
                              space: CGColorSpace(name: CGColorSpace.sRGB)!, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)!
            c.translateBy(x: 0, y: CGFloat(h))
            c.scaleBy(x: scale, y: -scale)
            paint(c)
        }
        return px
    }

    /// Points where the rows on screen and SwiftTerm's drawing of the whole
    /// screen are clearly different.
    private func differing(name: String) -> Int {
        // The window's own picture, of the view around the terminal: the
        // terminal ends half a point past a pixel, and a picture of it alone
        // comes out stretched. Taking it lays the window out, so the drawing
        // to compare it with comes after.
        let f = UIGraphicsImageRendererFormat()
        f.scale = scale
        f.preferredRange = .standard
        // The caret is a view of its own over the text.
        let carets = term.subviews.filter { String(describing: type(of: $0)).contains("Caret") && !$0.isHidden }
        carets.forEach { $0.isHidden = true }
        defer { carets.forEach { $0.isHidden = false } }
        let all = UIGraphicsImageRenderer(bounds: host.bounds, format: f).image { _ in
            host.drawHierarchy(in: host.bounds, afterScreenUpdates: true)
        }
        let at = host.convert(term.bounds, from: term)
        let seen = CGSize(width: floor(at.width * scale) / scale, height: floor(at.height * scale) / scale)
        let wanted = bitmap(seen) { c in term.drawScreen(in: c) }
        let shown = bitmap(seen) { c in
            UIGraphicsPushContext(c)
            all.draw(in: CGRect(x: -at.minX, y: -at.minY, width: host.bounds.width, height: host.bounds.height))
            UIGraphicsPopContext()
        }
        var off = 0
        for i in stride(from: 0, to: wanted.count, by: 4)
        where (0..<3).contains(where: { abs(Int(wanted[i + $0]) - Int(shown[i + $0])) > 60 }) { off += 1 }
        for (kind, px) in [("wanted", wanted), ("shown", shown)] {
            var px = px
            let w = Int(seen.width * scale), h = Int(seen.height * scale)
            let image = px.withUnsafeMutableBytes { raw in
                CGContext(data: raw.baseAddress, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4,
                          space: CGColorSpace(name: CGColorSpace.sRGB)!, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)!.makeImage()!
            }
            let shot = XCTAttachment(image: UIImage(cgImage: image))
            shot.name = "\(name)-\(kind)"
            shot.lifetime = .keepAlways
            add(shot)
        }
        return off
    }

    private func same(_ name: String, file: StaticString = #filePath, line: UInt = #line) {
        XCTAssertLessThan(differing(name: name), 60, name, file: file, line: line)
    }

    private let colourful = "\u{1B}[1;31mred bold\u{1B}[0m \u{1B}[3;32mgreen slanted\u{1B}[0m \u{1B}[4mline\u{1B}[0m\r\n"
        + "\u{1B}[44;97m blue page \u{1B}[0m \u{1B}[7minverse\u{1B}[0m \u{1B}[9mstruck\u{1B}[0m\r\n"
        + "\u{2500}\u{2500}\u{256E} \u{2502}\r\n"
        + "\u{4F60}\u{597D}\u{FF0C}\u{7EC8}\u{7AEF} mixed \u{1F600} e\u{301}\r\n"

    private func history(_ n: Int) {
        write((1...n).map { "\u{1B}[3\($0 % 7 + 1)mrow \($0)\u{1B}[0m " + String(repeating: "x", count: $0 % 30) }.joined(separator: "\r\n") + "\r\n")
    }

    private func scroll(to y: CGFloat) {
        term.setContentOffset(CGPoint(x: 0, y: y), animated: false)
        settle()
    }

    // MARK: The picture is SwiftTerm's

    func testRowsLookAsDrawnWhole() {
        write(colourful)
        same("plain")
        history(60)
        write(colourful)
        same("after history")
        scroll(to: term.contentSize.height - term.bounds.height - 137.3)
        same("between rows")
        scroll(to: 0)
        same("top")
    }

    func testRowsFollowEditsOfTheScreen() {
        history(40)
        write(colourful)
        write("\u{1B}[5;3Hwritten over\u{1B}[8;1H\u{1B}[K\u{1B}[9;5H\u{1B}[3P")
        same("written over")
        write("\u{1B}[4;1H\u{1B}[2Ltwo lines came in\u{1B}[10;1H\u{1B}[3M")
        same("lines in and out")
        write("\u{1B}[3;12r\u{1B}[12;1H\r\nregion\r\nscrolled\u{1B}[3;1H\u{1B}M\u{1B}Mback\u{1B}[r")
        same("scroll region")
        write("\u{1B}[?1049h\u{1B}[2J\u{1B}[3;3Hother screen")
        same("alternate screen")
        write("\u{1B}[?1049l")
        same("back from it")
    }

    func testRowsFollowAFullScrollback() {
        history(1500)
        same("scrollback full")
        for i in 0..<5 { write("late \(i) \u{1B}[42m  \u{1B}[0m\r\n") }
        same("lines recycled")
    }

    func testRowsFollowColoursAndSizes() throws {
        write(colourful)
        write("\u{1B}]4;1;rgb:00/ff/ff\u{1B}\\")
        same("palette colour set")
        write("\u{1B}[?5h")
        same("reverse video")
        write("\u{1B}[?5l")
        same("reverse video over")
        write("\u{1B}]11;rgb:20/40/20\u{1B}\\")
        same("page colour set")
        term.apply(try XCTUnwrap(TerminalScheme.lightSchemes.last))
        settle()
        same("another scheme")
        term.applyFont(size: 17, face: TerminalFont.current)
        host.setNeedsLayout()
        settle()
        same("larger text")
    }

    func testRowsFollowTheSelection() {
        write(colourful)
        history(8)
        term.selectAll(nil)
        settle()
        XCTAssertTrue(term.selectionActive)
        same("selected")
        term.selectNone()
        settle()
        same("not selected")
    }

    func testDoubledLines() {
        write("one\r\n\u{1B}#3twice\r\n\u{1B}")
        write("#4twice\r\n\u{1B}#6wide\r\nplain")
        same("doubled")
    }

    // MARK: Only what changed is drawn

    /// SwiftTerm paints a block a pixel past its cell above and below; kept
    /// to its row it ends at the cell. Nothing else differs.
    func testBlocksEndWithTheirCells() {
        write("one\r\n \u{2588}\u{2592}\u{2591} \r\nthree\r\n")
        let cell = MirrorTerminalView.cell(for: TerminalTextSize.current, face: TerminalFont.current)
        let edges = Int(ceil(cell.width * scale)) * 2
        XCTAssertLessThanOrEqual(differing(name: "blocks"), 3 * edges)
        // Rows of blocks still meet.
        write("\u{1B}[2J\u{1B}[H" + (1...6).map { _ in "\u{2588}\u{2588}" }.joined(separator: "\r\n") + "\r\n")
        XCTAssertLessThanOrEqual(differing(name: "a bar of blocks"), 2 * edges)
    }

    func testAScrollDrawsTheRowsThatComeIn() {
        history(200)
        scroll(to: 1000)
        let cell = term.cellSize.height
        let before = drawn
        for i in 1...10 { scroll(to: 1000 + CGFloat(i) * cell) }
        XCTAssertLessThanOrEqual(drawn - before, 11)
        XCTAssertGreaterThanOrEqual(drawn - before, 9)
        same("after steps")
    }

    func testOutputDrawsTheRowsItWrote() {
        history(60)
        write("\u{1B}[H")
        var before = drawn
        write("\u{1B}[7;1Hone row\u{1B}[K")
        XCTAssertEqual(drawn - before, 1, "one row written")
        // A line at the foot moves the others up: they keep their pictures.
        write("\u{1B}[20;1H")
        before = drawn
        write("\r\nthe next")
        XCTAssertLessThanOrEqual(drawn - before, 2, "a line at the foot")
        same("after output")
    }

    func testARepaintOfTheSameTextDrawsNothing() {
        let screen = "\u{1B}[H" + (1...15).map { "line \($0) of a program\u{1B}[K" }.joined(separator: "\r\n")
        let blank = drawn
        write(screen)
        let before = drawn
        XCTAssertGreaterThanOrEqual(before - blank, 15)
        write(screen)
        XCTAssertEqual(drawn - before, 0)
    }

    /// The library sets such a row against the far edge of the screen, past
    /// the cells it takes.
    func testRightToLeftTextIsAllThere() {
        history(5)
        write("\u{1B}[2J\u{1B}[Hplain first\r\n\u{23F5}\u{23F5} \u{2714} \u{0633}\u{0644}\u{0627}\u{0645}\r\n"
            + "\u{05E9}\u{05DC}\u{05D5}\u{05DD} and more\r\n\r\n\u{1B}[41m\u{0633}\u{0644}\u{0627}\u{0645}\u{1B}[0m on red\r\nplain last")
        same("right to left")
        scroll(to: max(0, term.contentOffset.y - 40.3))
        same("right to left, scrolled")
        // Over three rows, and only the first holds any of it.
        write("\u{1B}[2J\u{1B}[H\u{05E9}\u{05DC}\u{05D5}\u{05DD} " + String(repeating: "word ", count: 22) + "\r\nplain last")
        same("right to left, wrapped")
        // It turns only once the rest of it is there.
        write("\u{1B}[2J\u{1B}[H" + String(repeating: "1234 ", count: 10))
        same("numbers")
        write(String(repeating: "5678 ", count: 6) + "\u{05E9}\u{05DC}\u{05D5}\u{05DD}")
        same("numbers turned around")
    }

    /// A picture hangs over the rows under its own, so the screen is drawn
    /// whole while there is one, and by rows again after it.
    func testAPictureIsDrawnWithTheWholeScreen() {
        history(30)
        XCTAssertGreaterThan(term.text!.rowsShown, 0)
        write("\u{1B}Pq#1;2;100;0;0" + String(repeating: "#1!60~-", count: 10) + "\u{1B}\\\r\nafter the picture\r\n")
        XCTAssertTrue(term.drawsWhole)
        XCTAssertEqual(term.text!.rowsShown, 0)
        same("picture")
        scroll(to: term.contentOffset.y - 77.7)
        same("picture, scrolled")
        write("\u{1B}[H\u{1B}[2J\u{1B}[3J" + colourful)
        if !term.drawsWhole { XCTAssertGreaterThan(term.text!.rowsShown, 0) }
        same("after the picture")
    }

    func testTheViewItselfHoldsNoPicture() {
        write(colourful)
        XCTAssertNil(term.layer.contents)
    }

    // MARK: What a chunk does besides writing

    func testChunkMarks() {
        typealias Marks = MirrorTerminalView.ChunkMarks
        XCTAssertEqual(Marks("plain \u{1B}[31mred\u{1B}[0m \u{1B}]0;title\u{07}"), Marks(""))
        XCTAssertTrue(Marks("\u{1B}]4;1;red\u{07}").recolours)
        XCTAssertTrue(Marks("\u{1B}]104\u{07}").recolours)
        XCTAssertTrue(Marks("\u{1B}c").recolours)
        XCTAssertFalse(Marks("\u{1B}]10;?\u{07}").recolours)
        XCTAssertTrue(Marks("a\u{1B}#6").doubles)
        for c in ["\u{0590}", "\u{0633}", "\u{07FF}", "\u{08A0}", "\u{08FF}", "\u{FB1D}", "\u{FDFF}", "\u{FEFC}", "\u{10800}", "\u{1E900}",
                  "\u{200F}", "\u{202B}", "\u{202E}", "\u{2067}"] {
            XCTAssertTrue(Marks("a" + c + "b").rightToLeft, c)
        }
        for c in ["\u{E9}", "\u{416}", "\u{58F}", "\u{914}", "\u{2500}", "\u{23F5}", "\u{4F60}", "\u{FF0C}", "\u{1F600}", "\u{200D}"] {
            XCTAssertFalse(Marks("a" + c + "b").rightToLeft, c)
        }
        XCTAssertEqual(Marks("a\u{1B}").openEnd, "\u{1B}")
        XCTAssertEqual(Marks("a\u{1B}]10").openEnd, "\u{1B}]10")
        XCTAssertEqual(Marks("a\u{1B}[3").openEnd, "")
    }
}
