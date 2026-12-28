// A pane's screen laid out again at the phone's width. Lines the Mac's pane
// wrapped (the terminal's own soft wrap, or a TUI wrapping its paragraphs)
// are joined back into paragraphs, then wrapped at the phone's columns,
// keeping each paragraph's hanging indent, colors and styles.

import Foundation

nonisolated enum TerminalReflow {
    private enum Token {
        case escape(String)
        case char(Character, width: Int)
    }

    /// A space drawn on a background, such as the empty part of a meter or
    /// the padding of a highlighted tab: it shows, so it is never a place to
    /// break or a gap to close.
    private static let painted: Character = "\u{00A0}"

    /// What a meter is drawn with.
    private static let barCells: Set<Character> = ["█", "▉", "▊", "▋", "▌", "▍", "▎", "▏", "░", "▒", "▓", painted]

    /// Box edges and rules: such lines are drawn, not written, so they are
    /// never joined to their neighbours.
    private static let boxLeading: Set<Character> = ["│", "┃", "║", "╭", "╮", "╰", "╯", "├", "┤", "┌", "┐", "└", "┘", "─", "━", "═", "▐", "▌", "█", painted]
    private static let boxTrailing: Set<Character> = ["│", "┃", "║", "╮", "╯", "┐", "┘", "┤", "─", "━", "═"]

    private struct Line {
        var tokens: [Token]

        init(_ tokens: [Token]) { self.tokens = tokens }

        init(parsing raw: Substring) {
            var tokens: [Token] = []
            var it = Array(raw)
            if it.last == "\r" { it.removeLast() }
            var i = 0
            while i < it.count {
                let c = it[i]
                if c == "\u{1B}" {
                    var j = i + 1
                    if j < it.count, it[j] == "[" {
                        j += 1
                        while j < it.count, !(it[j].asciiValue.map { (0x40...0x7E).contains($0) } ?? false) { j += 1 }
                        j += 1
                    } else if j < it.count, it[j] == "]" {
                        while j < it.count, it[j] != "\u{07}", !(it[j] == "\u{1B}" && j + 1 < it.count && it[j + 1] == "\\") { j += 1 }
                        j += it.indices.contains(j) && it[j] == "\u{1B}" ? 2 : 1
                    } else {
                        j += 1
                    }
                    j = min(j, it.count)
                    tokens.append(.escape(String(it[i..<j])))
                    i = j
                    continue
                }
                if c != "\r" { tokens.append(.char(c, width: TerminalCells.width(of: c))) }
                i += 1
            }
            self.tokens = tokens
        }

        var text: String {
            var out = ""
            for tok in tokens {
                switch tok {
                case .escape(let e): out.append(e)
                case .char(let c, _): out.append(c)
                }
            }
            return out
        }

        /// Cells up to the last character that isn't a space.
        var width: Int {
            var all = 0, written = 0
            for case .char(let c, let w) in tokens {
                all += w
                if c != " ", c != TerminalReflow.painted { written = all }
            }
            return written
        }

        var isBlank: Bool {
            for case .char(let c, _) in tokens where c != " " { return false }
            return true
        }

        func trimmingTrailingSpaces() -> Line {
            var t = tokens
            // Drop trailing spaces, keeping escapes that follow them.
            var kept: [Token] = []
            while let last = t.last {
                if case .char(let c, _) = last, c == " " || c == TerminalReflow.painted { t.removeLast(); continue }
                if case .escape = last { kept.insert(last, at: 0); t.removeLast(); continue }
                break
            }
            return Line(t + kept)
        }

        func droppingIndent(_ n: Int) -> [Token] {
            var left = n
            return tokens.filter { tok in
                if left > 0, case .char(" ", _) = tok { left -= 1; return false }
                return true
            }
        }
    }

    /// What decides whether a row goes on from the one above it, and
    /// whether it can stay as it was written.
    private struct Shape {
        /// Drawn, not written: a box's edge or a rule.
        var boxy = false
        var blank = true
        /// Cells up to the last character that isn't a space.
        var width = 0
        var indent = 0
        /// Where the text starts after a list marker (`⏺ `, `- `, `1. `,
        /// `⎿  `), so wrapped lines line up under it.
        var textStart = 0
        /// The cells the first word takes: what didn't fit on the line above
        /// if this one is its continuation. A wide (CJK) character is a word
        /// by itself.
        var firstWord = (width: 0, wide: false)
        var endsWide = false
        /// Characters in it, the spaces at its end too, and the cells they take.
        var count = 0
        var cells = 0
        /// Nothing to take off: no spaces at its end, no carriage return.
        var clean = true

        init(_ row: String) {
            var row = row
            let ascii = row.withUTF8 { buf in buf.allSatisfy { $0 < 0x80 } ? Shape(ascii: buf) : nil }
            self = ascii ?? Shape(characters: row)
        }

        private init(ascii b: UnsafeBufferPointer<UInt8>) {
            var i = 0
            /// The first word is over; the marker's candidate, then where
            /// the text after it begins.
            var word = 0, marker: [UInt8] = [], inWord = false, wordDone = false, text: Int?
            while i < b.count {
                let c = b[i]
                if c == 0x1B {
                    i = Shape.past(escapeAt: i, count: b.count) { b[$0] }
                    continue
                }
                i += 1
                if c == 0x0D {
                    clean = false
                    continue
                }
                count += 1
                if c == 0x20 {
                    if blank { indent = count }
                    if inWord { inWord = false; wordDone = true }
                    continue
                }
                blank = false
                width = count
                if !wordDone {
                    inWord = true
                    word += 1
                    if marker.count < 5 { marker.append(c) }
                } else if text == nil { text = count - 1 }
            }
            firstWord = (word, false)
            cells = count
            if width < count { clean = false }
            textStart = indent
            if let text, Shape.marks(marker) { textStart = text }
        }

        /// A list marker: up to three digits and a dot or bracket, or one or
        /// two signs.
        private static func marks(_ m: [UInt8]) -> Bool {
            func digit(_ c: UInt8) -> Bool { (0x30...0x39).contains(c) }
            func sign(_ c: UInt8) -> Bool { !digit(c) && !(0x41...0x5A).contains(c) && !(0x61...0x7A).contains(c) }
            guard let last = m.last, m.count < 5 else { return false }
            if m.count <= 2, m.allSatisfy(sign) { return true }
            return m.count >= 2 && (last == 0x2E || last == 0x29) && m.dropLast().allSatisfy(digit)
        }

        private init(characters row: String) {
            let it = Array(row)
            var cs: [(ch: Character, width: Int)] = []
            cs.reserveCapacity(it.count)
            var i = 0
            while i < it.count {
                let c = it[i]
                if c == "\u{1B}" {
                    i = Shape.past(escapeAt: i, count: it.count) { it[$0].asciiValue ?? 0 }
                    continue
                }
                i += 1
                if c == "\r" { clean = false } else { cs.append((c, TerminalCells.width(of: c))) }
            }
            count = cs.count
            cells = cs.reduce(0) { $0 + $1.width }
            guard let first = cs.firstIndex(where: { $0.ch != " " }) else {
                indent = count
                textStart = count
                clean = clean && count == 0
                return
            }
            let last = cs.lastIndex { $0.ch != " " } ?? first
            blank = false
            indent = first
            endsWide = cs[last].width == 2
            boxy = TerminalReflow.boxLeading.contains(cs[first].ch) || TerminalReflow.boxTrailing.contains(cs[last].ch)
            if let written = cs[...last].lastIndex(where: { $0.ch != " " && $0.ch != TerminalReflow.painted }) {
                width = cs[...written].reduce(0) { $0 + $1.width }
                if written < count - 1 { clean = false }
            } else {
                clean = false
            }
            firstWord = cs[first].width == 2 ? (2, true)
                : (cs[first...].prefix { $0.ch != " " && $0.width == 1 }.count, false)
            textStart = first
            guard let end = cs[first...].firstIndex(where: { $0.ch == " " }), end - first < 5,
                  let text = cs[end...].firstIndex(where: { $0.ch != " " }) else { return }
            if String(cs[first..<end].map(\.ch)).wholeMatch(of: /\d{1,3}[.)]|[^\p{L}\p{N}]{1,2}/) != nil { textStart = text }
        }

        /// Past the escape sequence at `i`, whatever it is.
        private static func past(escapeAt i: Int, count: Int, byte: (Int) -> UInt8) -> Int {
            var j = i + 1
            if j < count, byte(j) == 0x5B {
                j += 1
                while j < count, !(0x40...0x7E).contains(byte(j)) { j += 1 }
                j += 1
            } else if j < count, byte(j) == 0x5D {
                while j < count, byte(j) != 0x07, !(byte(j) == 0x1B && j + 1 < count && byte(j + 1) == 0x5C) { j += 1 }
                j += j < count && byte(j) == 0x1B ? 2 : 1
            } else {
                j += 1
            }
            return min(j, count)
        }
    }

    /// `raw` as the pane drew it at `paneColumns`, laid out at `width`.
    static func reflow(_ raw: String, paneColumns: Int, to width: Int) -> String {
        rows(raw, paneColumns: paneColumns, to: width).joined(separator: "\n")
    }

    /// The rows of a text as the pane drew them.
    static func rows(_ raw: String) -> [String] {
        raw.utf8.split(separator: 0x0A, omittingEmptySubsequences: false).map { String(Substring($0)) }
    }

    /// The cells a row takes, its escapes and the spaces at its end aside.
    static func width(_ row: String) -> Int { Shape(row).width }

    /// The cells the widest row takes.
    static func widest(_ raw: String) -> Int { rows(raw).reduce(0) { max($0, Shape($1).cells) } }

    /// The size a screen is laid out at.
    private struct Room: Equatable {
        /// The pane's columns.
        let columns: Int
        /// Where the text in it breaks. A TUI often wraps a little short of
        /// the pane's edge: the widest written line says where.
        let wrapAt: Int
        /// The columns it gets; nil leaves it as the pane drew it.
        let width: Int?

        init(_ shapes: some Sequence<Shape>, columns: Int, width: Int?) {
            self.columns = columns
            self.width = width
            let written = width == nil ? columns : shapes.lazy.filter { !$0.boxy }.map(\.width).max() ?? columns
            wrapAt = max(1, min(columns, written >= columns * 3 / 5 ? written : columns))
        }
    }

    /// `raw` as the pane drew it at `paneColumns`, laid out at `width`, row
    /// by row. A row is taken apart only when it has to be joined to another
    /// or broken: most of a long history stays as it was written.
    static func rows(_ raw: String, paneColumns: Int, to width: Int) -> [String] {
        guard width >= 8 else { return rows(raw) }
        var brush = Brush()
        let rows = rows(raw).map { brush.painting($0) }
        let shapes = rows.map { Shape($0) }
        let room = Room(shapes, columns: paneColumns, width: width)
        var out: [String] = []
        out.reserveCapacity(rows.count)
        var i = 0
        while i < rows.count {
            let n = paragraph(at: i, of: rows.count, in: room) { shapes[$0] }
            out.append(contentsOf: lay(rows[i..<(i + n)], shapes[i..<(i + n)], in: room, width: width))
            i += n
        }
        return out
    }

    private enum Join {
        /// The terminal's own wrap: the row filled the pane, and the rest
        /// went on the next row from its first column.
        case soft
        /// A TUI's wrap: what follows lines up under the text, is no new
        /// list item, and its first word didn't fit.
        case hard
    }

    /// Whether `next` goes on with the paragraph `row` is the last row of,
    /// whose text starts at `hang`.
    private static func join(_ row: Shape, _ next: Shape, hang: Int, in room: Room) -> Join? {
        guard !next.blank, !next.boxy else { return nil }
        if row.width >= room.columns, next.indent == 0 { return .soft }
        guard next.indent == hang, next.textStart == next.indent else { return nil }
        let word = next.firstWord
        let need = (word.wide || row.endsWide ? 0 : 1) + word.width
        let slack = 3
        return row.width + need > room.wrapAt - slack ? .hard : nil
    }

    /// How many rows the paragraph that begins at row `i` takes.
    private static func paragraph(at i: Int, of count: Int, in room: Room, shape: (Int) -> Shape) -> Int {
        var row = shape(i)
        guard room.width != nil, !row.boxy else { return 1 }
        var hang = row.textStart
        var n = 1
        while i + n < count {
            let next = shape(i + n)
            guard let join = join(row, next, hang: hang, in: room) else { break }
            if join == .soft { hang = 0 }
            row = next
            n += 1
        }
        return n
    }

    /// The rows of a paragraph, laid out at `width`.
    private static func lay(_ rows: ArraySlice<String>, _ shapes: ArraySlice<Shape>, in room: Room, width: Int) -> [String] {
        let first = rows.startIndex
        let shape = shapes[first]
        if shape.boxy {
            if shape.clean, shape.width <= width, shape.count <= width { return [rows[first]] }
            return wrap(fitBox(Line(parsing: Substring(rows[first])), to: width), hang: 0, width: width)
        }
        if rows.count == 1, shape.clean, shape.width <= width { return [rows[first]] }
        var line = Line(parsing: Substring(rows[first]))
        var hang = shape.textStart
        for i in rows.indices.dropFirst() {
            let row = shapes[i - 1], next = shapes[i]
            let soft = join(row, next, hang: hang, in: room) == .soft
            if soft { hang = 0 }
            var tokens = soft ? line.tokens : line.trimmingTrailingSpaces().tokens
            if !soft, !(next.firstWord.wide || row.endsWide) { tokens.append(.char(" ", width: 1)) }
            tokens += Line(parsing: Substring(rows[i])).droppingIndent(hang)
            line = Line(tokens)
        }
        return wrap(line.trimmingTrailingSpaces(), hang: min(hang, width / 3), width: width)
    }

    /// Lays a live screen out each time it changes, and keeps what it made of
    /// the rows: a screen that comes again with one row changed costs the
    /// paragraph that row is in (postmortem 649).
    final class Reflower {
        /// A row as it is laid out, and what it leaves the next one in.
        struct Laid {
            let text: String
            let width: Int
            private var from: ANSIText.Style?
            private var to = ANSIText.Style()
            /// Read before, in some style.
            var carried: Bool { from != nil }

            init(_ text: String) {
                self.text = text
                width = Shape(text).width
            }

            /// `style` is what the row begins in, and becomes what the next
            /// one does.
            mutating func carry(_ style: inout ANSIText.Style) {
                if from != style {
                    from = style
                    to = style
                    ANSIText.carry(text, &to)
                }
                style = to
            }
        }

        /// A row, and what those above it left on.
        private struct Key: Hashable {
            let line: String
            let brush: Brush

            // By its bytes: a string's own looks at each character in it.
            static func == (a: Key, b: Key) -> Bool {
                guard a.brush == b.brush else { return false }
                var a = a.line, b = b.line
                return a.withUTF8 { a in b.withUTF8 { b in a.count == b.count && (a.isEmpty || memcmp(a.baseAddress!, b.baseAddress!, a.count) == 0) } }
            }

            func hash(into h: inout Hasher) {
                var line = line
                line.withUTF8 { h.combine(bytes: UnsafeRawBufferPointer($0)) }
                h.combine(brush)
            }
        }

        private final class Row {
            let line: String
            /// With its painted spaces marked.
            let text: String
            let shape: Shape
            let cells: Int
            /// What it leaves on.
            let brush: Brush
            /// No other row's, ever.
            let id: Int
            var seen = 0
            /// The rows of the paragraph it last began, and that laid out.
            var paragraph: [Int] = []
            var room: Room?
            var laid: [Laid] = []

            init(_ line: String, _ brush: Brush, id: Int) {
                self.id = id
                var brush = brush
                self.line = line
                text = brush.painting(line)
                self.brush = brush
                shape = Shape(text)
                cells = text == line ? shape.cells : Shape(line).cells
            }
        }

        private var kept: [Key: Row] = [:]
        private var rows: [Row] = []
        private var pass = 0
        private var made = 0

        /// The cells the widest row of `raw` takes.
        func widest(_ raw: String) -> Int {
            read(raw)
            return rows.reduce(0) { max($0, $1.cells) }
        }

        /// Hands on the rows of `raw`, drawn at `paneColumns`, as they are at
        /// `width`, or as the pane drew them.
        func lay(_ raw: String, paneColumns: Int, to width: Int?, _ each: (inout Laid) -> Void) {
            read(raw)
            let width = width.flatMap { $0 >= 8 ? $0 : nil }
            let room = Room(rows.lazy.map(\.shape), columns: paneColumns, width: width)
            var i = 0
            while i < rows.count {
                let n = TerminalReflow.paragraph(at: i, of: rows.count, in: room) { rows[$0].shape }
                let first = rows[i], paragraph = rows[i..<(i + n)]
                if first.room != room || !first.paragraph.elementsEqual(paragraph.lazy.map(\.id)) {
                    first.room = room
                    first.paragraph = paragraph.map(\.id)
                    let texts = width.map { TerminalReflow.lay(paragraph.map(\.text)[...], paragraph.map(\.shape)[...], in: room, width: $0) }
                    first.laid = (texts ?? [first.line]).map(Laid.init)
                }
                for k in first.laid.indices { each(&first.laid[k]) }
                i += n
            }
        }

        /// Makes `rows` of the text.
        private func read(_ raw: String) {
            pass += 1
            var brush = Brush()
            rows.removeAll(keepingCapacity: true)
            for line in TerminalReflow.rows(raw) {
                let key = Key(line: line, brush: brush)
                let row: Row
                if let same = kept[key] { row = same } else {
                    made += 1
                    row = Row(line, brush, id: made)
                    kept[key] = row
                }
                row.seen = pass
                rows.append(row)
                brush = row.brush
            }
            // Those of the last screens stay: a spinner comes round again.
            if kept.count > 2 * rows.count + 32 { kept = kept.filter { pass - $0.value.seen < 8 } }
        }
    }

    /// Whether spaces show, the style carried from row to row.
    private struct Brush: Hashable {
        private var bg = false
        private var reverse = false

        /// The parameters of an `ESC [ … m`.
        private mutating func apply(_ params: ArraySlice<UInt8>) {
            let ps = params.split(separator: 0x3B, omittingEmptySubsequences: false)
            func number(_ p: ArraySlice<UInt8>) -> Int {
                var n = 0
                for c in p {
                    guard (0x30...0x39).contains(c), n < 1_000_000 else { return 0 }
                    n = n * 10 + Int(c - 0x30)
                }
                return n
            }
            var k = 0
            while k < ps.count {
                // `48:5:102` carries its color in one parameter, `48;5;102` in the next ones.
                let parts = ps[k].split(separator: 0x3A)
                let colon = ps[k].contains(0x3A)
                let skip = !colon && k + 1 < ps.count ? (ps[k + 1].elementsEqual([0x35]) ? 2 : 4) : 0
                switch parts.first.map(number) ?? 0 {
                case 0: bg = false; reverse = false
                case 7: reverse = true
                case 27: reverse = false
                case 40...47, 100...107: bg = true
                case 49: bg = false
                case 48: bg = true; k += skip
                case 38, 58: k += skip
                default: break
                }
                k += 1
            }
        }

        /// `row` with each space drawn on a background (or in reverse video)
        /// made `painted`.
        mutating func painting(_ row: String) -> String {
            var row = row
            guard bg || reverse || row.utf8.contains(0x1B) else { return row }
            if let done = row.withUTF8({ buf in buf.allSatisfy { $0 < 0x80 } ? painting(ascii: buf) : nil }) {
                return done.map { String(decoding: $0, as: UTF8.self) } ?? row
            }
            let cs = Array(row)
            var out = ""
            out.reserveCapacity(row.utf8.count)
            var i = 0
            while i < cs.count {
                let c = cs[i]
                if c == "\u{1B}", i + 1 < cs.count, cs[i + 1] == "[" {
                    var j = i + 2
                    while j < cs.count, !(cs[j].asciiValue.map { (0x40...0x7E).contains($0) } ?? false) { j += 1 }
                    if j < cs.count, cs[j] == "m" { apply(Array(String(cs[(i + 2)..<j]).utf8)[...]) }
                    j = min(j + 1, cs.count)
                    out.append(contentsOf: cs[i..<j])
                    i = j
                    continue
                }
                out.append(c == " " && (bg || reverse) ? TerminalReflow.painted : c)
                i += 1
            }
            return out
        }

        /// The same for a row of plain ASCII; `.some(nil)` when nothing in it
        /// changes.
        private mutating func painting(ascii b: UnsafeBufferPointer<UInt8>) -> [UInt8]?? {
            var out: [UInt8] = []
            var from = 0, i = 0
            while i < b.count {
                let c = b[i]
                if c == 0x1B, i + 1 < b.count, b[i + 1] == 0x5B {
                    var j = i + 2
                    while j < b.count, !(0x40...0x7E).contains(b[j]) { j += 1 }
                    if j < b.count, b[j] == 0x6D { apply(Array(b[(i + 2)..<j])[...]) }
                    i = min(j + 1, b.count)
                    continue
                }
                if c == 0x20, bg || reverse {
                    if out.isEmpty { out.reserveCapacity(b.count * 2) }
                    out.append(contentsOf: b[from..<i])
                    out.append(contentsOf: [0xC2, 0xA0])
                    from = i + 1
                }
                i += 1
            }
            guard !out.isEmpty else { return .some(nil) }
            out.append(contentsOf: b[from...])
            return out
        }
    }

    /// A meter wider than the phone: shrunk to fit, keeping evenly spaced
    /// cells so it stays as full as it was.
    private static func shrinkingBars(_ line: Line, to width: Int) -> Line {
        var excess = line.width - width
        guard excess > 0 else { return line }
        var runs: [[Int]] = []
        var run: [Int] = []
        for (k, tok) in line.tokens.enumerated() {
            guard case .char(let c, _) = tok else { continue }
            if !c.isASCII, barCells.contains(c) { run.append(k) } else {
                if run.count >= 10 { runs.append(run) }
                run = []
            }
        }
        if run.count >= 10 { runs.append(run) }
        var drop = Set<Int>()
        for run in runs.sorted(by: { $0.count > $1.count }) where excess > 0 {
            let keep = max(8, run.count - excess)
            guard keep < run.count else { continue }
            let kept = Set((0..<keep).map { run[$0 * run.count / keep] })
            drop.formUnion(run.filter { !kept.contains($0) })
            excess -= run.count - keep
        }
        guard !drop.isEmpty else { return line }
        return Line(line.tokens.enumerated().filter { !drop.contains($0.offset) }.map(\.element))
    }

    /// A boxed line made to fit: rules shortened and the padding before
    /// the right edge taken in.
    private static func fitBox(_ line: Line, to width: Int) -> Line {
        var fitted = Line(parsing: Substring(line.text.fittingRules(to: width))).trimmingTrailingSpaces()
        var excess = fitted.width - width
        guard excess > 0, let edge = fitted.tokens.lastIndex(where: { if case .char(let c, _) = $0 { boxTrailing.contains(c) } else { false } }) else {
            return fitted
        }
        var k = edge - 1
        var gap: [Int] = []
        while k >= 0 {
            if case .char(" ", _) = fitted.tokens[k] { gap.append(k) } else if case .char = fitted.tokens[k] { break }
            k -= 1
        }
        for idx in gap.dropLast().prefix(excess) {
            fitted.tokens.remove(at: idx)
            excess -= 1
        }
        return fitted
    }

    /// A line too wide for the phone with wide gaps in it, such as a prompt
    /// with a part pushed to the right edge: the widest gaps close to two
    /// spaces, as far as it takes to fit.
    private static func closingGaps(_ line: Line, to width: Int) -> Line {
        var excess = line.width - width
        guard excess > 0 else { return line }
        let lead = line.tokens.firstIndex { if case .char(" ", _) = $0 { false } else if case .char = $0 { true } else { false } } ?? 0
        var gaps: [[Int]] = []
        var run: [Int] = []
        for (k, tok) in line.tokens.enumerated() where k >= lead {
            guard case .char(let c, _) = tok else { continue }
            if c == " " { run.append(k) } else {
                if run.count >= 4 { gaps.append(run) }
                run = []
            }
        }
        guard !gaps.isEmpty else { return line }
        var drop = Set<Int>()
        for gap in gaps.sorted(by: { $0.count > $1.count }) where excess > 0 {
            let cut = min(excess, gap.count - 2)
            drop.formUnion(gap.prefix(cut))
            excess -= cut
        }
        return Line(line.tokens.enumerated().filter { !drop.contains($0.offset) }.map(\.element))
    }

    /// One logical line broken into rows of at most `width` cells, at
    /// spaces where it can and around wide characters, each continuation
    /// indented by `hang`.
    private static func wrap(_ line: Line, hang: Int, width: Int) -> [String] {
        let line = closingGaps(shrinkingBars(line, to: width), to: width)
        guard line.width > width else { return [line.text] }
        var rows: [String] = []
        var current: [Token] = []
        var used = 0
        // Where the next row could start: the token index, and whether the
        // token before it is a space to drop.
        var breakAt: (index: Int, space: Bool)?
        let pad = [Token](repeating: .char(" ", width: 1), count: hang)

        func emit(upTo index: Int, dropSpace: Bool) {
            let head = Line(Array(current[..<(dropSpace ? index - 1 : index)])).trimmingTrailingSpaces()
            rows.append(head.text)
            // Escapes on the row just written still apply to the next one,
            // as the parser carries style across lines.
            current = pad + current[index...].drop { if case .char(" ", _) = $0 { true } else { false } }
            used = 0
            for case .char(_, let w) in current { used += w }
            breakAt = nil
        }

        for tok in line.tokens {
            guard case .char(let c, let w) = tok else {
                current.append(tok)
                continue
            }
            if used + w > width, used > hang {
                if c == " " { emit(upTo: current.count, dropSpace: false); continue }
                // Break at the last space unless that leaves the row mostly
                // empty; a word longer than that is cut where it is.
                if let b = breakAt, b.index > hang, Line(Array(current[..<b.index])).width * 2 >= width { emit(upTo: b.index, dropSpace: b.space) } else { emit(upTo: current.count, dropSpace: false) }
            }
            if w == 2, used > hang { breakAt = (current.count, false) }
            current.append(tok)
            used += w
            if c == " " { breakAt = (current.count, true) } else if w == 2 { breakAt = (current.count, false) }
        }
        let tail = Line(current).trimmingTrailingSpaces()
        if !tail.isBlank || rows.isEmpty { rows.append(tail.text) }
        return rows
    }
}
