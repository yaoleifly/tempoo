import MarkdownUI
import SwiftUI

/// A table of text, read once and drawn straight from it (PM-435).
///
/// MarkdownUI draws every cell as a paragraph of its own: five style readers,
/// two picture providers, a task that looks for pictures, and an anchor the
/// lines between the rows are measured from. Five rows of four took as long
/// as two frames last, each time a reply with a table scrolled in. Nearly
/// every cell is text, code or a link with its site's icon, and those are a
/// Text each here. A table with anything else in it (a picture, a formula,
/// HTML) is MarkdownUI's as before.
final class PlainTable {
    let alignments: [MarkdownTableModel.ColumnAlignment]
    let rows: [[AttributedString]]
    /// The cells with a site's icon in them, by their place in the table (row
    /// after row), cut at their icons.
    let icons: [Int: [PlainProse.Piece]]
    /// Whose icons those are.
    let sites: [String]

    private init(alignments: [MarkdownTableModel.ColumnAlignment], rows: [[AttributedString]], icons: [Int: [PlainProse.Piece]]) {
        self.alignments = alignments
        self.rows = rows
        self.icons = icons
        sites = Set(icons.values.joined().compactMap(\.site)).sorted()
    }

    /// What a table's box needs to know of it.
    final class Read {
        /// Nil for a table MarkdownUI is to draw.
        let table: PlainTable?
        /// See WideBound.table.
        let least: CGFloat
        /// See MarkdownCache.hasLink.
        let linked: Bool

        init(table: PlainTable?, least: CGFloat, linked: Bool) {
            self.table = table
            self.least = least
            self.linked = linked
        }
    }

    nonisolated(unsafe) private static let cache: NSCache<NSString, Read> = {
        let c = NSCache<NSString, Read>()
        c.countLimit = 64
        return c
    }()

    /// `markdown`: as MarkdownUI writes the table back (renderMarkdown), its
    /// links, pictures and formulas already in Markdown's own words.
    static func read(_ markdown: String, typeSize: DynamicTypeSize) -> Read {
        let key = "\(typeSize)\n\(markdown)" as NSString
        if let hit = cache.object(forKey: key) { return hit }
        let read = Read(table: make(markdown, typeSize: typeSize), least: WideBound.table(markdown, typeSize: typeSize),
                        linked: MarkdownCache.hasLink(markdown))
        cache.setObject(read, forKey: key)
        return read
    }

    private static func make(_ markdown: String, typeSize: DynamicTypeSize) -> PlainTable? {
        guard let model = MarkdownTableModel.parse(markdown) else { return nil }
        let size = typeSize.markdownBody * 15 / 17
        var rows: [[AttributedString]] = [], icons: [Int: [PlainProse.Piece]] = [:]
        for (r, row) in model.allRows.enumerated() {
            let look = PlainLook(size: size, strong: r == 0)
            var cells: [AttributedString] = []
            for cell in row {
                guard let text = text(cell, look: look) else { return nil }
                if hasIcon(cell) {
                    guard let pieces = PlainProse.cut(text) else { return nil }
                    icons[rows.count * model.columnCount + cells.count] = pieces
                }
                cells.append(text)
            }
            rows.append(cells)
        }
        return PlainTable(alignments: model.alignments, rows: rows, icons: icons)
    }

    static func hasIcon(_ cell: String) -> Bool { cell.contains("![](favicon://") }

    /// A cell's text, as Theme.alma's `tableCell` has it. Nil for a cell with
    /// more than text in it; its sites' icons stay in it (PlainProse.cut).
    static func text(_ cell: String, look: PlainLook) -> AttributedString? {
        guard cell.contains(where: { "\\*_`[]<>&~!\n".contains($0) }) else {
            var out = AttributedString(cell)
            look.setFont(&out, out.startIndex..<out.endIndex, [])
            return out
        }
        guard var out = try? AttributedString(markdown: cell, options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace)),
              look.style(&out, marksInLinks: PlainProse.hasMarkInLink(cell), breaks: false, icons: true) else { return nil }
        return out
    }
}

extension PlainTable {
    /// A block of a reply that is a table and nothing else.
    final class Block {
        /// As MarkdownUI has it, for the full screen table.
        let content: MarkdownContent
        let read: Read

        init(content: MarkdownContent, read: Read) {
            self.content = content
            self.read = read
        }
    }

    private final class Found { let block: Block?; init(_ b: Block?) { block = b } }

    nonisolated(unsafe) private static let blocks: NSCache<NSString, Found> = {
        let c = NSCache<NSString, Found>()
        c.countLimit = 200
        return c
    }()

    /// Nil for a block that is more than a table, or a table MarkdownUI is to
    /// draw. `block`: one that is no longer being written.
    static func block(_ block: String, typeSize: DynamicTypeSize) -> Block? {
        guard isWritten(as: block) else { return nil }
        let key = "\(typeSize)\n\(block)" as NSString
        if let hit = blocks.object(forKey: key) { return hit.block }
        let content = MarkdownCache.content(block), markdown = content.renderMarkdown()
        var found: Block?
        // Anything under it or over it is a line of its own.
        if markdown.split(separator: "\n").allSatisfy({ $0.hasPrefix("|") }) {
            let read = read(markdown, typeSize: typeSize)
            if read.table != nil { found = Block(content: content, read: read) }
        }
        blocks.setObject(Found(found), forKey: key)
        return found
    }

    private static func isWritten(as block: String) -> Bool { block.utf8.first == UInt8(ascii: "|") }

    /// How much of a table is built at a time, in a row built ahead
    /// (RowSlices): as many rows as a block of words takes, and at first
    /// fewer, for the box comes with them.
    struct Slices {
        let count: Int
        private let first: Int, each: Int

        /// Of the text alone: how many rows it has is not worth reading it
        /// for. One for a block that is no table, or whose pictures and links
        /// of code or bold words leave it to MarkdownUI, which draws it whole.
        init(_ block: MarkdownBlock) {
            var lines = 1, bars = 0
            if block.kind == .prose, PlainTable.isWritten(as: block.text), !["![", "[`", "[*", "[~"].contains(where: block.text.contains) {
                for u in block.text.utf8 {
                    if u == UInt8(ascii: "\n") { lines += 1 }
                    if u == UInt8(ascii: "|"), lines == 1 { bars += 1 }
                }
            }
            let columns = max(1, bars - 1)
            first = max(1, 8 / columns)
            each = max(1, 12 / columns)
            // Its second line is not a row.
            count = 1 + (max(0, lines - 1 - first) + each - 1) / each
        }

        /// How many rows are there with the first `n` slices.
        func rows(_ n: Int) -> Int { first + (n - 1) * each }
    }
}

struct PlainTableView: View {
    let table: PlainTable
    /// Only the first ones, of a table built a few rows at a time.
    var rows: Int?
    var narrowest: CGFloat = PlainTableLayout.narrowest
    /// How many icons came after it was first drawn.
    @State private var came = 0

    var body: some View {
        if table.sites.isEmpty {
            page
        } else {
            page.task { await Favicons.shared.fetch(table.sites) { came += 1 } }
        }
    }

    private var page: some View {
        let shown = min(rows ?? .max, table.rows.count), columns = table.alignments.count
        return PlainTableLayout(columns: columns, rows: shown, alignments: table.alignments, narrowest: narrowest) {
            ForEach(0..<shown * columns, id: \.self) { i in cell(i, table.alignments[i % columns]) }
            ForEach(0..<max(0, shown - 1), id: \.self) { _ in Theme.Surface.separator }
        }
    }

    /// The lines of a cell that wraps are where its column is. A few
    /// characters never wrap, and are drawn where they always were: aligned,
    /// they'd move by a part of a pixel.
    @ViewBuilder private func cell(_ i: Int, _ alignment: MarkdownTableModel.ColumnAlignment) -> some View {
        let words = table.rows[i / table.alignments.count][i % table.alignments.count]
        if alignment != .leading, words.characters.count > 10 {
            text(i, words).multilineTextAlignment(alignment == .center ? .center : .trailing)
        } else {
            text(i, words)
        }
    }

    private func text(_ i: Int, _ words: AttributedString) -> Text {
        guard let pieces = table.icons[i] else { return Text(words) }
        _ = came
        return PlainProse.text(pieces)
    }
}

/// Each column as wide as its widest cell, each row as high as its highest;
/// a point round the table and between its columns, and a line between its
/// rows, as wide as the table. A Grid says the same, for half as much again
/// as the words themselves take (PM-461). Its views: the cells, a row after
/// another, then the lines.
///
/// A table that needs more than there is wraps its cells: the widest columns
/// give way first, down to one width they share, until it fits. None gets
/// under `narrowest`; what needs more even then says so (its ideal width),
/// and scrolls sideways (ScrollsIfWide). Cells had one line each before, so
/// a sentence in one made the table many screens wide (Discord: 许浩然).
struct PlainTableLayout: Layout {
    let columns: Int, rows: Int
    let alignments: [MarkdownTableModel.ColumnAlignment]
    var narrowest = Self.narrowest
    /// Round the words of a cell, and how narrow it may be with it.
    static let padding = CGSize(width: 12, height: 8), least: CGFloat = 72
    /// How narrow a column of words that wrap may get.
    static let narrowest: CGFloat = 180

    /// The table with its cells in so much width.
    struct Fit {
        var words: [CGSize]
        var widths: [CGFloat]
        var heights: [CGFloat]
    }

    struct Cache {
        /// Every cell on a line of its own.
        var natural: Fit
        /// The last one asked for that wraps, and the widest its columns are.
        var wrapped: (cap: CGFloat, fit: Fit)?
    }

    func makeCache(subviews: Subviews) -> Cache {
        var fit = Fit(words: [], widths: Array(repeating: Self.least, count: columns), heights: Array(repeating: 0, count: rows))
        fit.words.reserveCapacity(columns * rows)
        for i in 0..<min(columns * rows, subviews.count) {
            let size = subviews[i].sizeThatFits(.unspecified)
            fit.words.append(size)
            fit.widths[i % columns] = max(fit.widths[i % columns], size.width + 2 * Self.padding.width)
            fit.heights[i / columns] = max(fit.heights[i / columns], size.height + 2 * Self.padding.height)
        }
        return Cache(natural: fit)
    }

    func updateCache(_ cache: inout Cache, subviews: Subviews) { cache = makeCache(subviews: subviews) }

    /// The widest a column may be for the table to fit in `room`, or as near
    /// to it as `narrowest` lets it. Nil: every column has what it needs.
    static func cap(_ widths: [CGFloat], room: CGFloat, narrowest: CGFloat) -> CGFloat? {
        var left = room - CGFloat(widths.count + 1)
        for (i, width) in widths.sorted().enumerated() {
            let share = left / CGFloat(widths.count - i)
            // Not for the last bit of a sum.
            if width > share + 0.01 {
                let cap = max(narrowest, share.rounded(.down))
                return widths.contains { $0 > cap } ? cap : nil
            }
            left -= width
        }
        return nil
    }

    /// `room` nil: as narrow as the table gets.
    private func fit(_ room: CGFloat?, subviews: Subviews, cache: inout Cache) -> Fit {
        guard let cap = Self.cap(cache.natural.widths, room: room ?? 0, narrowest: narrowest) else { return cache.natural }
        if let wrapped = cache.wrapped, wrapped.cap == cap { return wrapped.fit }
        var fit = cache.natural
        fit.widths = fit.widths.map { min($0, cap) }
        fit.heights = Array(repeating: 0, count: rows)
        let inside = cap - 2 * Self.padding.width
        for i in 0..<fit.words.count {
            if fit.words[i].width > inside {
                fit.words[i] = subviews[i].sizeThatFits(ProposedViewSize(width: inside, height: nil))
            }
            fit.heights[i / columns] = max(fit.heights[i / columns], fit.words[i].height + 2 * Self.padding.height)
        }
        cache.wrapped = (cap, fit)
        return fit
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout Cache) -> CGSize {
        let fit = fit(proposal.width, subviews: subviews, cache: &cache)
        return CGSize(width: fit.widths.reduce(0, +) + CGFloat(columns + 1), height: fit.heights.reduce(0, +) + CGFloat(rows + 1))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout Cache) {
        let fit = fit(proposal.width, subviews: subviews, cache: &cache)
        // Half a pixel goes up or down by the last bit of a sum: added up in
        // this order, here and above, it goes where a Grid has it.
        var y: CGFloat = 0
        for r in 0..<rows {
            var x: CGFloat = 0
            for c in 0..<columns where r * columns + c < fit.words.count {
                let i = r * columns + c
                let words = fit.words[i], cell = max(Self.least, words.width + 2 * Self.padding.width)
                let aside: CGFloat = switch alignments[c] {
                case .leading: 0
                case .center: (fit.widths[c] - cell) / 2
                case .trailing: fit.widths[c] - cell
                }
                // Beside words that wrap, a short cell is at their first line.
                let down = fit.heights[r] == cache.natural.heights[r] ? (fit.heights[r] - (words.height + 2 * Self.padding.height)) / 2 : 0
                let wraps = cache.natural.words[i] != words
                subviews[i].place(at: CGPoint(x: bounds.minX + 1 + x + aside + Self.padding.width, y: bounds.minY + 1 + y + down + Self.padding.height),
                                  proposal: wraps ? ProposedViewSize(width: fit.widths[c] - 2 * Self.padding.width, height: nil) : .unspecified)
                x += fit.widths[c]
                x += 1
            }
            y += fit.heights[r]
            let line = columns * rows + r
            if r < rows - 1, line < subviews.count {
                subviews[line].place(at: CGPoint(x: bounds.minX, y: bounds.minY + 1 + y), proposal: ProposedViewSize(width: bounds.width, height: 1))
            }
            y += 1
        }
    }
}
