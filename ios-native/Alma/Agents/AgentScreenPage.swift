// A pane's screen, or its history, laid out in rows (`TerminalSheet` draws
// those near the screen).

import Foundation

/// The rows of a pane's text as the page shows them. Each knows the style it
/// begins in, so any one can be drawn alone. Made without the font or the
/// colours, off the main thread when it is long.
struct TerminalPage: Equatable, Sendable {
    struct Row: Equatable, Sendable {
        /// Its characters and escapes.
        let text: String
        /// What the rows above left off in.
        let style: ANSIText.Style
    }

    private(set) var rows: [Row] = []
    /// The widest row, in cells.
    private(set) var widest = 0
    /// The first row's number. A row keeps its number while the page moves:
    /// a line printed below, a history read back above.
    private(set) var first = 0

    /// The number past the last row's.
    var end: Int { first + rows.count }

    init() {}

    /// The same for a live screen, whose rows `kept` remembers.
    init(_ text: String, paneColumns: Int, phoneColumns: Int?, kept: TerminalReflow.Reflower) {
        var style = ANSIText.Style()
        kept.lay(text, paneColumns: paneColumns, to: phoneColumns) { row in
            rows.append(Row(text: row.text, style: style))
            widest = max(widest, row.width)
            row.carry(&style)
        }
    }

    /// `text` as the pane drew it at `paneColumns`, laid out again at
    /// `phoneColumns` when given.
    init(_ text: String, paneColumns: Int, phoneColumns: Int?) {
        let texts = phoneColumns.map { TerminalReflow.rows(text, paneColumns: paneColumns, to: $0) } ?? TerminalReflow.rows(text)
        var style = ANSIText.Style()
        rows.reserveCapacity(texts.count)
        for text in texts {
            rows.append(Row(text: text, style: style))
            widest = max(widest, TerminalReflow.width(text))
            ANSIText.carry(text, &style)
        }
    }

    /// Numbered so that the rows it has in common with `old`, the page it
    /// takes the place of, keep theirs: they stay as drawn and only move.
    func numbered(after old: TerminalPage) -> TerminalPage {
        guard !old.rows.isEmpty, !rows.isEmpty else { return self }
        var page = self
        // The end is what the two share, a history read above the screen.
        page.first = old.end - rows.count
        let n = rows.count
        guard n <= Self.short, old.rows.count <= Self.short else { return page }
        /// How many rows are where they were, the page moved up by `k`.
        func kept(_ k: Int) -> Int {
            var same = 0
            for i in max(0, -k)..<max(max(0, -k), min(n, old.rows.count - k)) where rows[i] == old.rows[i + k] { same += 1 }
            return same
        }
        var best = (k: 0, kept: kept(0))
        if best.kept < n * 3 / 4 {
            for k in 1..<max(2, old.rows.count) {
                let same = kept(k)
                if same > best.kept { best = (k, same) }
            }
        }
        if best.kept > 0 { page.first = old.first + best.k }
        return page
    }

    /// As many rows as are made where they are shown, and compared one by one.
    nonisolated static let short = 300
}
