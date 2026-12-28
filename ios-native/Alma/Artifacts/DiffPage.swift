import SwiftUI
import UIKit

/// A change cut into the blocks a page shows it in. Made off the main
/// thread, whatever its length; only the blocks near the screen are ever
/// turned into views (CodeColumn, postmortem/517).
struct DiffPage: @unchecked Sendable {
    /// What a page is made of.
    enum Change: Equatable, Sendable {
        /// What was there and what is now. `first` is the file's line the
        /// two begin at (an edit's start_line): the numbers count from it.
        case sides(old: String, new: String, first: Int = 1)
        /// What git says of a file.
        case patch(String)

        var bytes: Int {
            switch self {
            case .sides(let old, let new, _): old.utf8.count + new.utf8.count
            case .patch(let text): text.utf8.count
            }
        }
    }

    struct Row: Equatable {
        let op: LineDiff.Op
        /// Its lines in the two sides, from 1.
        let old: Int?
        let new: Int?
        /// Where it is in the text, in UTF-16 units.
        let start: Int
        let length: Int
        /// The line goes on past what is shown.
        let clipped: Bool
    }

    /// Up to eight lines in a row, or how many were left out.
    struct Block: Equatable {
        let rows: Range<Int>
        let skipped: Int
        /// The gaps above it.
        let gaps: Int
    }

    /// More rows of one change than anyone reads on a phone.
    static let most = 10_000
    /// A line is drawn only this far: one of a minified bundle or a data
    /// file ran to hundreds of thousands of characters.
    static let lineCap = 1_000
    /// A line this long is a block of its own. A block is drawn as one
    /// picture, as wide as its longest line.
    static let long = 200
    /// Longer sides stay in one colour.
    static let highlightCap = 40_000
    /// Short enough to be worked out where it is shown, in time for the
    /// first frame.
    static let atOnce = 8_000

    /// The rows a line each. Never written to once it is here, so any thread
    /// may read it.
    let text: NSAttributedString
    let rows: [Row]
    let blocks: [Block]
    /// The first line's number in the file.
    let first: Int
    /// Digits of the longest number.
    let digits: Int
    /// The widest line, in columns.
    let columns: CGFloat
    /// Rows left out at the end.
    let more: Int

    init(_ change: Change, wide: CGFloat, most: Int = Self.most) {
        let all: [LineDiff.Row]
        switch change {
        case .sides(let old, let new, let first):
            all = LineDiff.rows(LineDiff.diff(old, new))
            self.first = first
        case .patch(let text):
            all = UnifiedDiff.rows(text)
            first = 1
        }
        var units: [UInt16] = []
        var rows: [Row] = [], blocks: [Block] = []
        var from = 0, gaps = 0, last = 1
        var columns: CGFloat = 0
        func close() {
            if from < rows.count { blocks.append(Block(rows: from..<rows.count, skipped: 0, gaps: gaps)) }
            from = rows.count
        }
        for row in all.prefix(most) {
            switch row {
            case .gap(_, let count):
                close()
                blocks.append(Block(rows: from..<from, skipped: count, gaps: gaps))
                gaps += 1
            case .line(let line):
                let start = units.count
                units.append(contentsOf: line.text.utf16)
                // A Windows line end: two lines that differ only there are a
                // change, but there is nothing of it to see.
                if units.count > start, units.last == 0x0D { units.removeLast() }
                let clipped = units.count - start > Self.lineCap
                if clipped {
                    // Not between the halves of a character.
                    var end = start + Self.lineCap
                    if (0xDC00...0xDFFF).contains(units[end]) { end -= 1 }
                    units.removeSubrange(end...)
                    units.append(contentsOf: Self.goesOn)
                }
                // A line end of any other kind would put the rest of the
                // block's lines beside the wrong numbers.
                for i in start..<units.count where Self.breaks(units[i]) { units[i] = 0x20 }
                let length = units.count - start
                if length > Self.long { close() }
                rows.append(Row(op: line.op, old: line.oldNumber, new: line.newNumber, start: start, length: length, clipped: clipped))
                columns = max(columns, CodeWidth.columns(units[start...], wide: wide))
                units.append(0x0A)
                last = max(last, line.oldNumber ?? 0, line.newNumber ?? 0)
                if length > Self.long || rows.count - from == SourceBlock.size { close() }
            }
        }
        close()
        text = NSAttributedString(string: String(decoding: units, as: UTF16.self))
        self.rows = rows
        self.blocks = blocks
        self.columns = columns
        digits = max(2, String(last + first - 1).count)
        more = max(0, all.count - most)
    }

    private init(_ page: DiffPage, text: NSAttributedString) {
        self.text = text
        rows = page.rows
        blocks = page.blocks
        first = page.first
        digits = page.digits
        columns = page.columns
        more = page.more
    }

    private static let goesOn = Array(" …".utf16)

    /// A text begins another line at these.
    static func breaks(_ unit: UInt16) -> Bool {
        (0x0A...0x0D).contains(unit) || unit == 0x85 || unit == 0x2028 || unit == 0x2029
    }

    // MARK: Colours

    /// The page of a change, in its language's colours if those come cheap;
    /// `whole` says that there are no more of them to come.
    static func made(_ change: Change, language: String, dark: Bool, wide: CGFloat, most: Int = Self.most) -> (page: DiffPage, whole: Bool) {
        let page = DiffPage(change, wide: wide, most: most)
        guard case .sides(let old, let new, _) = change, !language.isEmpty else { return (page, true) }
        var whole = true
        func paint(_ side: String) -> NSAttributedString? {
            guard !side.isEmpty, side.utf8.count <= highlightCap else { return nil }
            let painted = NativeHighlighter.painted(side, language: language, dark: dark)
            if painted == nil { whole = false }
            return painted
        }
        let o = paint(old), n = paint(new)
        return (page.painted(old: o, new: n), whole)
    }

    nonisolated static func make(_ change: Change, language: String, dark: Bool, wide: CGFloat, most: Int = Self.most) async -> (page: DiffPage, whole: Bool) {
        await Task.detached(priority: .userInitiated) {
            made(change, language: language, dark: dark, wide: wide, most: most)
        }.value
    }

    /// The same page in colour, for a language only the highlighter that
    /// runs a JavaScript engine knows.
    nonisolated func highlighted(_ change: Change, language: String, dark: Bool) async -> DiffPage {
        guard case .sides(let old, let new, _) = change else { return self }
        func paint(_ side: String) async -> NSAttributedString? {
            guard !side.isEmpty, side.utf8.count <= Self.highlightCap else { return nil }
            return NSAttributedString(await Highlighter.shared.highlight(side, language: language, dark: dark))
        }
        let o = await paint(old), n = await paint(new)
        return await Task.detached(priority: .userInitiated) { painted(old: o, new: n) }.value
    }

    /// Each side is coloured whole (a line alone loses the string or comment
    /// it stands in), and a line takes its colours from the side it is on.
    func painted(old: NSAttributedString?, new: NSAttributedString?) -> DiffPage {
        guard old != nil || new != nil else { return self }
        let a = old.map(Side.init), b = new.map(Side.init)
        let out = NSMutableAttributedString(attributedString: text)
        out.beginEditing()
        var i = 0
        while i < rows.count {
            let deleted = rows[i].op == .delete
            guard let side = deleted ? a : b, let number = deleted ? rows[i].old : rows[i].new,
                  let line = side.line(number) else { i += 1; continue }
            // Lines that follow each other in the side too are done as one.
            var end = i + 1, upTo = line.upperBound
            while !rows[end - 1].clipped, end < rows.count, (rows[end].op == .delete) == deleted,
                  let next = side.line(number + end - i), next.lowerBound == upTo + 1,
                  (deleted ? rows[end].old : rows[end].new) == number + end - i {
                upTo = next.upperBound
                end += 1
            }
            let length = rows[end - 1].start + rows[end - 1].length - rows[i].start - (rows[end - 1].clipped ? Self.goesOn.count : 0)
            if length > 0, line.lowerBound + length <= side.text.length {
                let shift = rows[i].start - line.lowerBound
                side.text.enumerateAttribute(.foregroundColor, in: NSRange(location: line.lowerBound, length: length)) { color, range, _ in
                    guard let color else { return }
                    out.addAttribute(.foregroundColor, value: color, range: NSRange(location: range.location + shift, length: range.length))
                }
            }
            i = end
        }
        out.endEditing()
        return DiffPage(self, text: out)
    }

    /// A side in colour, and where its lines are, as `LineDiff.lines` has them.
    private struct Side {
        let text: NSAttributedString
        private let lines: [Range<Int>]

        init(_ text: NSAttributedString) {
            self.text = text
            var lines: [Range<Int>] = []
            let units = Array(text.string.utf16)
            var start = 0
            func add(_ end: Int) {
                lines.append(start..<(end > start && units[end - 1] == 0x0D ? end - 1 : end))
                start = end + 1
            }
            for i in units.indices where units[i] == 0x0A { add(i) }
            if start < units.count { add(units.count) }
            self.lines = lines
        }

        func line(_ number: Int) -> Range<Int>? {
            lines.indices.contains(number - 1) ? lines[number - 1] : nil
        }
    }

    // MARK: What a block shows

    /// Several rows' code as one text, a line each.
    func code(_ range: Range<Int>) -> AttributedString {
        guard let from = rows[range].first, let to = rows[range].last else { return AttributedString() }
        var out = AttributedString(text.attributedSubstring(from: NSRange(location: from.start, length: to.start + to.length - from.start)))
        out.font = SourceMetrics.Face.diff.font
        return out
    }

    /// Their numbers in one of the sides, as wide as the room for them; nil
    /// if none of them is in it.
    func numbers(_ range: Range<Int>, _ side: KeyPath<Row, Int?>) -> String? {
        guard rows[range].contains(where: { $0[keyPath: side] != nil }) else { return nil }
        return rows[range].map { row in
            let number = row[keyPath: side].map { String($0 + first - 1) } ?? ""
            return String(repeating: " ", count: max(0, digits - number.count)) + number
        }.joined(separator: "\n")
    }

    /// Rows one after another on which the same happened.
    func runs(_ range: Range<Int>) -> [Range<Int>] {
        var out: [Range<Int>] = []
        for i in range {
            if let last = out.last, rows[last.lowerBound].op == rows[i].op { out[out.count - 1] = last.lowerBound..<i + 1 }
            else { out.append(i..<i + 1) }
        }
        return out
    }

    /// How far down a block begins; asked for one past the last, how high
    /// they all are.
    func top(_ block: Int, _ metrics: DiffMetrics) -> CGFloat {
        guard block < blocks.count else {
            guard let last = blocks.last else { return 0 }
            return CGFloat(rows.count) * metrics.lines.row + CGFloat(last.gaps + (last.skipped > 0 ? 1 : 0)) * metrics.gap
        }
        return CGFloat(blocks[block].rows.lowerBound) * metrics.lines.row + CGFloat(blocks[block].gaps) * metrics.gap
    }
}

/// What a diff's lines and gaps take.
struct DiffMetrics: Equatable {
    var lines: SourceMetrics
    var gap: CGFloat
    /// One column of the code.
    var column: CGFloat
    /// The columns a character past ASCII may take.
    var wide: CGFloat

    static let sign: CGFloat = 18

    func gutter(_ page: DiffPage) -> CGFloat { CGFloat(page.digits) * max(8, column) + 10 }
    func width(_ page: DiffPage) -> CGFloat {
        (gutter(page) * 2 + Self.sign + 12 + page.columns * column + 8).rounded(.up)
    }

    @MainActor private static var known: [Key: DiffMetrics] = [:]
    private struct Key: Hashable {
        let type: DynamicTypeSize
        let scale: CGFloat
        let column: CGFloat
    }

    /// Asks SwiftUI, once for each text size.
    @MainActor static func of(_ type: DynamicTypeSize, scale: CGFloat) -> DiffMetrics {
        let column = CodeWidth.column(.footnote)
        let key = Key(type: type, scale: scale, column: column.width)
        if let hit = known[key] { return hit }
        let gap = DiffGap(count: 1, leading: 0).fixedSize().dynamicTypeSize(type).environment(\.displayScale, scale)
        let made = DiffMetrics(lines: SourceMetrics.of(type, scale: scale, face: .diff),
                               gap: UIHostingController(rootView: gap).sizeThatFits(in: CGSize(width: 1000, height: 1000)).height,
                               column: column.width, wide: column.wide)
        known[key] = made
        return made
    }
}
