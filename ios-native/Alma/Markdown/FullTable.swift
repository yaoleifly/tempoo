import SwiftUI
import UIKit

/// A table on the whole screen, read before it is drawn (postmortem/595).
///
/// Every cell was a MarkdownUI document of its own, all of them made and
/// measured twice with the tap still waiting. Nearly every cell is words, and
/// those are a Text each here, as in a chat's tables (PlainTable); how wide
/// they are is asked of CoreText, so the columns are known with no cell made
/// and only the rows by the screen have to be.
struct FullTable: Sendable {
    struct Cell: Sendable {
        let words: AttributedString
        /// Cut at its links' icons; nil for a cell with none.
        let pieces: [PlainProse.Piece]?
        /// On one line.
        let wide: CGFloat
        let linked: Bool
    }

    /// Round a cell's words, and how narrow and wide its column may be with it.
    static let padding = CGSize(width: 14, height: 10), least: CGFloat = 88, most: CGFloat = 360

    let alignments: [MarkdownTableModel.ColumnAlignment]
    /// Nil for a cell with more than words in it (a picture, a formula, HTML).
    let rows: [[Cell?]]
    /// What each column's widest words take, padding included.
    private let natural: [CGFloat]
    /// Whether words are all there is.
    let plain: Bool
    /// Whose icons are before its links.
    let sites: [String]

    init(_ model: MarkdownTableModel, typeSize: DynamicTypeSize) {
        let size = round(typeSize.markdownBody * 15 / 17)
        let columns = model.columnCount
        var natural = Array(repeating: Self.least, count: columns), plain = true
        rows = model.allRows.enumerated().map { r, row in
            let look = PlainLook(size: size, strong: r == 0, measured: true)
            return (0..<columns).map { c in
                guard let cell = Self.cell(c < row.count ? row[c] : "", look: look) else {
                    plain = false
                    return nil
                }
                natural[c] = max(natural[c], min(Self.most, ceil(cell.wide + 2 * Self.padding.width)))
                return cell
            }
        }
        alignments = (0..<columns).map { model.alignment(forColumn: $0) }
        self.natural = natural
        self.plain = plain
        sites = Set(rows.joined().compactMap { $0?.pieces }.joined().compactMap(\.site)).sorted()
    }

    private static func cell(_ markdown: String, look: PlainLook) -> Cell? {
        let safe = MarkdownTableModel.inlineCellMarkdown(markdown)
        guard var words = PlainTable.text(safe, look: look) else { return nil }
        var pieces: [PlainProse.Piece]?
        if PlainTable.hasIcon(safe) {
            guard let cut = PlainProse.cut(words) else { return nil }
            pieces = cut
        }
        // An icon is as wide as it is drawn, whatever is beside it.
        let long = (pieces ?? [PlainProse.Piece(words: words)]).reduce(0) { $0 + width($1.words) + ($1.site == nil ? 0 : Favicons.size.width) }
        words.uiKit.font = nil
        pieces = pieces?.map { piece in
            var piece = piece
            piece.words.uiKit.font = nil
            return piece
        }
        // To a third of a point, as SwiftUI has it.
        return Cell(words: words, pieces: pieces, wide: ceil(long * 3) / 3, linked: MarkdownCache.hasLink(safe))
    }

    private static func width(_ words: AttributedString) -> CGFloat {
        guard let words = try? NSAttributedString(words, including: \.uiKit) else { return 0 }
        return CTLineGetTypographicBounds(CTLineCreateWithAttributedString(words), nil, nil, nil)
    }

    /// The table as last read, so that a turn of the phone or the copy mark
    /// doesn't read it again.
    @MainActor
    final class Read {
        private var size: DynamicTypeSize?, table: FullTable?

        func value(for size: DynamicTypeSize, _ make: () -> FullTable) -> FullTable {
            if self.size == size, let table { return table }
            let table = make()
            (self.size, self.table) = (size, table)
            return table
        }
    }

    /// The columns in a page `room` wide: what is left over is shared out.
    func widths(_ room: CGFloat) -> [CGFloat] {
        let spare = room - natural.reduce(0, +)
        return spare > 0 ? natural.map { $0 + spare / CGFloat(natural.count) } : natural
    }
}

struct FullTableGrid: View {
    let table: FullTable
    let room: CGFloat
    /// How many icons came after it was first drawn.
    @State private var came = 0

    var body: some View {
        page.task { await Favicons.shared.fetch(table.sites) { came += 1 } }
    }

    private var page: some View {
        let widths = table.widths(room)
        return LazyVStack(alignment: .leading, spacing: 0, pinnedViews: .sectionHeaders) {
            Section {
                ForEach(1..<max(1, table.rows.count), id: \.self) { r in FullTableRow(table: table, row: r, widths: widths, came: came) }
            } header: {
                FullTableRow(table: table, row: 0, widths: widths, came: came)
            }
        }
        .frame(width: widths.reduce(0, +), alignment: .leading)
    }
}

private struct FullTableRow: View {
    let table: FullTable
    let row: Int
    let widths: [CGFloat]
    /// See FullTableGrid: its rows are drawn again with the icons there are.
    let came: Int
    @Environment(\.displayScale) private var scale

    var body: some View {
        let cells = table.rows[row]
        FullTableRowLayout(widths: widths, words: cells.map { $0?.wide ?? 0 }, alignments: table.alignments, least: row == 0 ? 40 : 38) {
            ForEach(0..<cells.count, id: \.self) { c in
                if let cell = cells[c], !cell.words.characters.isEmpty {
                    (cell.pieces.map(PlainProse.text) ?? Text(cell.words))
                        .lineSpacing(2)
                        .multilineTextAlignment(table.alignments[c].textAlignment)
                        .modifier(SelectableUnlessLinked(linked: cell.linked))
                } else {
                    Color.clear
                }
            }
        }
        .background {
            VStack(spacing: 0) {
                row == 0 ? Theme.Surface.codeBlock : row % 2 == 0 ? Theme.Surface.codeBlock.opacity(0.45) : Theme.Surface.background
                Theme.Surface.separator.opacity(row == 0 ? 1 : 0.7).frame(height: row == 0 ? 1 : 0.5)
            }
        }
        .overlay { ColumnLines(widths: widths, scale: scale).fill(Theme.Surface.separator.opacity(0.35)).allowsHitTesting(false) }
    }
}

/// The line at the end of every column but the last.
private struct ColumnLines: Shape {
    let widths: [CGFloat], scale: CGFloat

    func path(in rect: CGRect) -> Path {
        var path = Path(), x = rect.minX
        for w in widths.dropLast() {
            x += w
            // On whole pixels, as SwiftUI puts a view.
            let from = ((x - 0.5) * scale).rounded() / scale
            path.addRect(CGRect(x: from, y: rect.minY, width: (x * scale).rounded() / scale - from, height: rect.height))
        }
        return path
    }
}

/// A row's cells, each in its column and in the middle of the row.
private struct FullTableRowLayout: Layout {
    let widths: [CGFloat], words: [CGFloat]
    let alignments: [MarkdownTableModel.ColumnAlignment]
    let least: CGFloat

    func makeCache(subviews: Subviews) -> [CGSize] {
        subviews.enumerated().map { c, cell in
            let inside = widths[c] - 2 * FullTable.padding.width
            return words[c] == 0 ? .zero : cell.sizeThatFits(words[c] > inside ? ProposedViewSize(width: inside, height: nil) : .unspecified)
        }
    }

    func updateCache(_ cache: inout [CGSize], subviews: Subviews) { cache = makeCache(subviews: subviews) }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout [CGSize]) -> CGSize {
        CGSize(width: widths.reduce(0, +), height: max(least, ceil((cache.map(\.height).max() ?? 0) + 2 * FullTable.padding.height)))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout [CGSize]) {
        var x = bounds.minX
        for (c, cell) in subviews.enumerated() {
            let inside = widths[c] - 2 * FullTable.padding.width, size = cache[c]
            let aside: CGFloat = switch alignments[c] {
            case .leading: 0
            case .center: (inside - size.width) / 2
            case .trailing: inside - size.width
            }
            cell.place(at: CGPoint(x: x + FullTable.padding.width + aside, y: bounds.midY - size.height / 2),
                       proposal: words[c] > inside ? ProposedViewSize(width: inside, height: nil) : .unspecified)
            x += widths[c]
        }
    }
}
