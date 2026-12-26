import SwiftUI
import UIKit

/// A file cut into the rows a screen shows it in. Made off the main thread:
/// a long file takes a while to colour and cut, and the page it opens in is
/// sliding in meanwhile (postmortem/493). The text stays in one piece; rows
/// are cut out of it when they come into view (SourceBlock).
struct SourcePage: @unchecked Sendable {
    struct Row: Identifiable, Equatable {
        let id: Int
        /// The line's number, on its first row only.
        let number: Int?
        /// Where it is in the text, in UTF-16 units.
        let start: Int
        let length: Int
    }

    /// What a page is cut for.
    struct Layout: Sendable, Equatable {
        /// The room there is for the numbers and the code.
        var width: CGFloat
        /// One code column, and how many of them a CJK character takes.
        var column: CGFloat
        var wide: CGFloat
        /// A file's lines have numbers, a command's output has none.
        var numbered = true

        static func digits(lines: Int) -> Int { max(String(lines).count, 2) }
        func gutter(lines: Int) -> CGFloat { CGFloat(Self.digits(lines: lines)) * column }
        func columns(lines: Int) -> CGFloat {
            max(20, (numbered ? width - gutter(lines: lines) - SourcePage.gap : width) / column)
        }
    }

    /// Between the numbers and the code.
    static let gap: CGFloat = 12

    /// Never written to once it is here, so any thread may read it.
    let text: NSAttributedString
    let rows: [Row]
    /// The numbers' width; 0 where there are none.
    let gutter: CGFloat
    /// The colour of an address, where they open.
    let link: Color?
    /// Digits of the widest number there is room for.
    private let digits: Int

    func text(of row: Row) -> AttributedString {
        guard row.length > 0 else { return AttributedString() }
        return dressed(text.attributedSubstring(from: NSRange(location: row.start, length: row.length)))
    }

    /// Several rows as one text, a line each.
    func text(of rows: ArraySlice<Row>) -> AttributedString {
        let all = NSMutableAttributedString()
        for row in rows {
            if row.id != rows.first?.id { all.append(NSAttributedString(string: "\n")) }
            all.append(text.attributedSubstring(from: NSRange(location: row.start, length: row.length)))
        }
        return dressed(all)
    }

    private func dressed(_ text: NSAttributedString) -> AttributedString {
        var out = AttributedString(text)
        out.font = .code
        if let link { CodeURL.dress(&out, color: link) }
        return out
    }

    /// A row's number as wide as the room for it; blank under the first row.
    func number(of row: Row) -> String {
        let number = row.number.map(String.init) ?? ""
        return String(repeating: " ", count: max(0, digits - number.count)) + number
    }

    /// The page of a file, coloured and cut on a background thread.
    nonisolated static func make(_ text: String, language: String, dark: Bool, layout: Layout) async -> SourcePage {
        let made = Task.detached(priority: .userInitiated) { () -> SourcePage? in
            guard let painted = NativeHighlighter.painted(text, language: language, dark: dark) else { return nil }
            return SourcePage(painted, layout: layout)
        }
        if let page = await made.value { return page }
        // The other highlighter runs a JavaScript engine: short texts only.
        let colored = text.utf8.count > 40_000 ? AttributedString(text)
            : await Highlighter.shared.highlight(text, language: language, dark: dark)
        return await Task.detached(priority: .userInitiated) { SourcePage(NSAttributedString(colored), layout: layout) }.value
    }

    init(_ text: NSAttributedString, layout: Layout, link: Color? = nil) {
        let string = text.string
        let units = Array(string.utf16)
        let lines = Self.lines(units)
        let columns = layout.columns(lines: lines.count)
        var rows: [Row] = []
        rows.reserveCapacity(lines.count)
        for (n, line) in lines.enumerated() {
            var start = line.start
            var first = true
            func add(_ length: Int) {
                rows.append(Row(id: rows.count, number: first ? n + 1 : nil, start: start, length: length))
                start += length
                first = false
            }
            let length = line.end - line.start
            if line.isPlain {
                if CGFloat(length) <= columns + 0.01 { add(length) }
                else { SourceWrap.rows(units[line.start..<line.end], columns: columns, wide: layout.wide).forEach(add) }
            } else {
                let from = String.Index(utf16Offset: line.start, in: string), to = String.Index(utf16Offset: line.end, in: string)
                let chars = Array(string[from..<to])
                var i = 0
                for count in SourceWrap.rows(chars, columns: columns, wide: layout.wide) {
                    add(chars[i..<i + count].reduce(0) { $0 + $1.utf16.count })
                    i += count
                }
            }
        }
        self.text = text
        self.rows = rows
        self.link = link
        gutter = layout.numbered ? layout.gutter(lines: lines.count) : 0
        digits = layout.numbered ? Layout.digits(lines: lines.count) : 0
    }

    struct Line: Equatable {
        var start: Int
        var end: Int
        /// ASCII all through: a unit is a character, one column wide.
        var isPlain: Bool
    }

    /// The lines of a text, by the line ends `Character.isNewline` knows; an
    /// end at the very end begins no new line.
    static func lines(_ units: [UInt16]) -> [Line] {
        units.withUnsafeBufferPointer { u in
            var out: [Line] = []
            out.reserveCapacity(u.count / 32 + 1)
            var start = 0, i = 0
            var plain = true
            while i < u.count {
                let c = u[i]
                if (0x0A...0x0D).contains(c) || c == 0x85 || c == 0x2028 || c == 0x2029 {
                    out.append(Line(start: start, end: i, isPlain: plain))
                    if c == 0x0D, i + 1 < u.count, u[i + 1] == 0x0A { i += 1 }
                    start = i + 1
                    plain = true
                } else if c >= 0x80 {
                    plain = false
                }
                i += 1
            }
            if start < u.count || out.isEmpty { out.append(Line(start: start, end: u.count, isPlain: plain)) }
            return out
        }
    }
}

extension SourceWrap {
    /// The same breaks for a line that is ASCII all through, by its units.
    static func rows(_ line: ArraySlice<UInt16>, columns: CGFloat, wide: CGFloat) -> [Int] {
        guard !line.isEmpty else { return [0] }
        let most = max(1, Int(columns + 0.01)), near = Int(columns / 4)
        var out: [Int] = []
        var s = line.startIndex
        while s < line.endIndex {
            let i = min(s + most, line.endIndex)
            let e: Int
            if i == line.endIndex { e = i }
            else if line[i] == 0x20 { e = i + 1 }
            else if let space = line[s..<i].lastIndex(of: 0x20), i - (space + 1) <= near { e = space + 1 }
            else if closingUnits.contains(line[i]), i - 1 > s { e = i - 1 }
            else { e = i }
            out.append(e - s)
            s = e
        }
        return out
    }

    private static let closingUnits = Set(",.;:!?)]}".utf16)
}
