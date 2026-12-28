import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// A long block of code draws the lines near the screen itself: they have to
/// stand where Text put them, and to be there when they are looked at.
@MainActor final class LongCodeTests: XCTestCase {
    private static let mixed = """
    // 中文注释：把长文件画成一行一行 🎉 ok
    func main() {
    \tlet a = "héllo wörld" // tab first
    \t\treturn a + "日本語かな カナ" + "한국어"

    ├── src → out ⏺ done ✓
    let x = [1, 2, 3].map { $0 * 2 }   
    }
    """

    private func face(_ type: DynamicTypeSize = .large, scale: CGFloat = 3) -> CodeFace { .of(type, scale: scale) }

    /// The fence is read as splitting the source into lines did, and quicker.
    func testTheFenceIsReadAsBefore() {
        func before(_ source: String) -> (lang: String, code: String) {
            var lines = source.split(separator: "\n", omittingEmptySubsequences: false)
            guard let first = lines.first else { return ("", "") }
            let lang = first.drop(while: { $0 == "`" || $0 == "~" || $0 == " " }).trimmingCharacters(in: .whitespaces)
            lines.removeFirst()
            if let last = lines.last, last.trimmingCharacters(in: .whitespaces).allSatisfy({ $0 == "`" || $0 == "~" }), !last.isEmpty { lines.removeLast() }
            return (String(lang), lines.joined(separator: "\n"))
        }
        func check(_ s: String) {
            let old = before(s), new = CodeBlockView.parse(s)
            XCTAssertEqual(old.lang, new.lang, s.debugDescription)
            XCTAssertEqual(old.code, new.code, s.debugDescription)
        }
        for s in ["", "```", "```\n", "```\n```", "```swift\na\n```", "```\na\n", "```\na\n``` \t", "\n", "\n\n", "~~~ c \nx\n~~~"] { check(s) }
        var random = SystemRandomNumberGenerator()
        let bits = ["a", "```swift\n", "\n```", "\n~~~ ", "\n   ", "\n\t`", "\n", "中文", "🙂", " ", "`", "let x"]
        for _ in 0..<3_000 { check((0..<Int.random(in: 0..<12, using: &random)).map { _ in bits.randomElement(using: &random)! }.joined()) }
        XCTAssertEqual(CodeBlockView.parse("```c\r\na\r\nb\r\n```").code, "a\r\nb")
        XCTAssertEqual(CodeBlockView.parse("```c\r\na\r\nb\r\n```").lang, "c")
        let long = "```swift\n" + (0..<2_000).map { "    let row\($0) = Row(id: \($0), title: \"Row number \($0)\")\n" }.joined() + "```"
        let ways: [(String, (String) -> (lang: String, code: String))] = [("before", { before($0) }), ("now", { CodeBlockView.parse($0) })]
        for (name, read) in ways {
            let t = CACurrentMediaTime()
            for _ in 0..<20 { _ = read(long) }
            print("FENCE \(name) \((CACurrentMediaTime() - t) / 20 * 1000) ms")
        }
    }

    func testLinesEndWhereTextEndsThem() {
        func texts(_ s: String) -> [String] {
            let units = Array(s.utf16)
            return CodePage.lines(units).map { String(utf16CodeUnits: Array(units[Int($0.start)..<Int($0.start + $0.length)]), count: Int($0.length)) }
        }
        XCTAssertEqual(texts(""), [""])
        XCTAssertEqual(texts("a\n"), ["a", ""])
        XCTAssertEqual(texts("a\r\nb\rc\u{2028}d\u{2029}e\u{85}f\u{0C}g\u{0B}h"), ["a", "b", "c", "d", "e", "f", "g\u{0B}h"])
        XCTAssertEqual(CodePage.lines(Array("ab\n\tb\né".utf16)).map(\.plain), [true, false, false])
    }

    func testABlockIsAsHighAndWideAsItsText() {
        for type in [DynamicTypeSize.xSmall, .large, .xxLarge, .accessibility2, .accessibility5] {
            for text in ["a", "a\n", Self.mixed, Self.mixed + "\n\n" + Self.mixed, String(repeating: "let value = 1\n", count: 70)] {
                let page = CodePage(text, face: face(type), wraps: false)
                let host = UIHostingController(rootView: Text(verbatim: text).font(.code).fixedSize().dynamicTypeSize(type).environment(\.displayScale, 3))
                let size = host.sizeThatFits(in: CGSize(width: 100_000, height: 100_000))
                XCTAssertEqual(page.height(for: 300) - 24, size.height, accuracy: 0.34, "\(type) \(text.prefix(12))")
                XCTAssertEqual(page.natural - 24, size.width, accuracy: 1, "\(type) \(text.prefix(12))")
            }
        }
    }

    func testWrappedRowsFitAndLoseNothing() {
        let text = (0..<40).map { "\($0) " + String(repeating: ["word ", "中文长句子没有空格", "🎉", "a_very_long_name_without_spaces", "\t"][$0 % 5], count: 3 + $0) }.joined(separator: "\n")
        for width in [200, 354.5, 900] as [CGFloat] {
            let page = CodePage(text, face: face(), wraps: true)
            let rows = page.rows(for: width)
            var said = ""
            var last = 0
            for row in rows {
                if Int(row.start) > last { said += "\n" }
                said += page.text.substring(with: row.range)
                last = Int(row.start + row.length)
                let line = CTLineCreateWithAttributedString(page.string(row.range, paint: nil))
                XCTAssertLessThanOrEqual(CTLineGetTypographicBounds(line, nil, nil, nil) - CTLineGetTrailingWhitespaceWidth(line), width - 24 + 0.5)
            }
            XCTAssertEqual(said, text)
            XCTAssertEqual(page.height(for: width), page.face.height(rows.count) + 24)
        }
    }

    func testAReplyThatGrowsIsCutAsItWouldBeWhole() {
        let text = (0..<30).map { String(repeating: "word\($0) 中文 ", count: $0) }.joined(separator: "\n")
        var page: CodePage?
        for end in stride(from: 10, through: text.count, by: 137) {
            let part = String(text.prefix(end))
            let next = CodePage(part, face: face(), wraps: true, after: page)
            XCTAssertEqual(next.rows(for: 340), CodePage(part, face: face(), wraps: true).rows(for: 340))
            page = next
        }
        // And one that is another text altogether.
        let other = CodePage("x\ny", face: face(), wraps: true, after: page)
        XCTAssertEqual(other.rows(for: 340).count, 2)
    }

    func testOnlyWhatIsNearIsMade() {
        XCTAssertEqual(CodeSheet.near(0...800, reach: 0, pitch: 20, count: 1000), 0..<10)
        XCTAssertEqual(CodeSheet.near(-900 ... -100, reach: 50, pitch: 20, count: 1000), 0..<0)
        XCTAssertEqual(CodeSheet.near(81_000...82_000, reach: 0, pitch: 20, count: 1000), 0..<0)
        XCTAssertEqual(CodeSheet.near(19_950...22_000, reach: 0, pitch: 20, count: 999), 249..<250)

        let (window, list, sheet) = stand(CodePage(String(repeating: "let value = 1\n", count: 2000), face: face(), wraps: false))
        for y in [0, 5, 300, 20_000, 41_000, 12_000, 0] as [CGFloat] {
            list.contentOffset.y = y
            list.layoutIfNeeded()
            let high = 21 * CGFloat(CodeSheet.size)
            let first = max(0, Int((y - 12) / high)), last = min(500, Int((y + 600 - 12) / high))
            for n in first...last { XCTAssertNotNil(sheet.pieces[n]?.tiles[0], "\(y): \(n)") }
            XCTAssertLessThan(sheet.pieces.count, 24)
        }
        window.isHidden = true
    }

    func testARowMadeAheadDrawsNothingUntilItLands() {
        let (window, list, sheet) = stand(CodePage(Self.mixed, face: face(), wraps: false))
        let holder = UIView(frame: sheet.frame), room = RowRoom()
        holder.addSubview(sheet)
        sheet.frame = holder.bounds
        window.addSubview(room)
        sheet.removeFromSuperview()
        room.addSubview(holder)
        holder.addSubview(sheet)
        sheet.layoutIfNeeded()
        XCTAssertTrue(sheet.pieces.isEmpty)
        // UIKit says nothing to a view whose parent moves within a window.
        list.addSubview(holder)
        CodeSheet.landed()
        sheet.layoutIfNeeded()
        XCTAssertFalse(sheet.pieces.isEmpty)
        window.isHidden = true
    }

    func testTheRowsLookAsTextDid() async throws {
        for (type, dark) in [(DynamicTypeSize.large, false), (.large, true), (.xSmall, false), (.accessibility1, true)] {
            for (text, language) in [(Self.mixed, "swift"), (Self.mixed, "text"), ("{\n  \"a\": [1, true, null],\n  \"b\": \"中\"\n}", "json")] {
                let wide: CGFloat = 380, key = Highlighter.key(text, language: language, dark: dark)
                let paint = await CodePaint.make(text, language: language, dark: dark)
                if let paint { CodePaint.known.setObject(paint, forKey: key as NSNumber, cost: 1) }
                _ = await Highlighter.shared.highlight(text, language: language, dark: dark)
                func look(_ view: some View) throws -> [UInt8] {
                    try pixels(view.dynamicTypeSize(type).environment(\.colorScheme, dark ? .dark : .light), wide: wide, dark: dark)
                }
                let old = try look(HighlightedCode(code: text, language: language, streaming: false).fixedSize().padding(12).frame(width: wide, alignment: .leading).clipped())
                let new = try look(LongCode(code: text, language: language, wraps: false, streaming: false).frame(width: wide))
                XCTAssertEqual(old.count, new.count)
                var off = 0, most = 0
                for i in 0..<min(old.count, new.count) {
                    let d = abs(Int(old[i]) - Int(new[i]))
                    if d > 24 { off += 1 }
                    most = max(most, d)
                }
                print("LOOK \(type) dark=\(dark) \(language) most=\(most) off=\(off) of \(old.count)")
                XCTAssertLessThan(off, old.count / 5000, "\(type) dark=\(dark) \(language), most \(most)")
            }
        }
    }

    private func scene() throws -> UIWindowScene { try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first) }

    private func stand(_ page: CodePage) -> (UIWindow, UIScrollView, CodeSheet) {
        let window = UIWindow(frame: CGRect(x: 0, y: 0, width: 390, height: 600))
        let list = UIScrollView(frame: window.bounds), sheet = CodeSheet()
        list.contentInsetAdjustmentBehavior = .never
        window.addSubview(list)
        sheet.frame = CGRect(x: 0, y: 0, width: 390, height: page.height(for: 390))
        list.contentSize = sheet.frame.size
        list.addSubview(sheet)
        window.isHidden = false
        sheet.show(page, paint: nil)
        list.layoutIfNeeded()
        sheet.layoutIfNeeded()
        return (window, list, sheet)
    }

    private func pixels(_ view: some View, wide: CGFloat, dark: Bool) throws -> [UInt8] {
        let window = UIWindow(windowScene: try scene())
        window.overrideUserInterfaceStyle = dark ? .dark : .light
        let host = UIHostingController(rootView: view.background(Color(uiColor: .systemBackground)).frame(maxHeight: .infinity, alignment: .top).ignoresSafeArea())
        window.rootViewController = host
        window.isHidden = false
        host.view.layoutIfNeeded()
        for _ in 0..<6 { RunLoop.main.run(until: Date(timeIntervalSinceNow: 0.03)) }
        let size = CGSize(width: wide, height: 420), scale = 3, w = Int(size.width) * scale, h = Int(size.height) * scale
        let format = UIGraphicsImageRendererFormat()
        format.scale = CGFloat(scale)
        let image = UIGraphicsImageRenderer(size: size, format: format).image { _ in window.drawHierarchy(in: window.bounds, afterScreenUpdates: true) }
        window.isHidden = true
        var bytes = [UInt8](repeating: 0, count: w * h * 4)
        let context = try XCTUnwrap(CGContext(data: &bytes, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4, space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue))
        context.draw(try XCTUnwrap(image.cgImage), in: CGRect(x: 0, y: 0, width: w, height: h))
        return bytes
    }
}
