import SwiftUI

/// What a command was or what it printed, in a box: long lines go on on
/// further rows, addresses open. Cut off the main thread, and only the rows
/// near the screen are views, as a file's are (SourcePage, SourceBlock).
///
/// A single text of a long output grew past what Core Animation will draw,
/// and the box came up empty (the same failure as `SourceView`'s).
struct CodeBox: View {
    let text: String
    var tint: Color?
    /// The page's, and this box's place on it.
    let rest: SourceRest
    let order: Int
    @Environment(\.dynamicTypeSize) private var type
    @Environment(\.displayScale) private var scale
    @State private var pages = CodePages<Key, Page>()

    private struct Key: Equatable {
        let text: String
        let tint: Color?
    }

    struct Page: Sendable {
        let source: SourcePage
        /// The widest row, in columns.
        let columns: CGFloat
    }

    /// No more of it than this many characters.
    static let most = 40_000
    /// A row's longest, in columns.
    static let wrap: CGFloat = 160
    /// Short enough to be cut where it is shown.
    private static let atOnce = 8_000

    var body: some View {
        let key = Key(text: text, tint: tint), color = tint ?? Theme.Text.primary
        let column = CodeWidth.column(.callout)
        let row = SourceMetrics.of(type, scale: scale)
        let page = pages.page(key) {
            text.utf8.count <= Self.atOnce ? (Self.page(text, link: color, wide: column.wide), true) : nil
        }
        Group {
            if let page {
                let source = page.source, rows = source.rows.count, high = row.row
                CodeColumn(count: SourceBlock.count(source), top: { CGFloat(min($0 * SourceBlock.size, rows)) * high },
                           width: (page.columns * column.width + 1).rounded(.up), inset: 12) { id in
                    SourceBlock(page: source, id: id, metrics: row, rest: rest, order: order * 1_000_000)
                }
                .foregroundStyle(tint ?? .primary)
                .textSelection(.enabled)
                .codeBox()
            } else {
                CodePending()
            }
        }
        .task(id: key) {
            await pages.make(key) { _ in
                let text = text, wide = column.wide
                return await Task.detached(priority: .userInitiated) { Self.page(text, link: color, wide: wide) }.value
            }
        }
    }

    nonisolated static func page(_ text: String, link: Color, wide: CGFloat) -> Page {
        var body = text
        if text.utf8.count > most, let end = text.index(text.startIndex, offsetBy: most, limitedBy: text.endIndex), end < text.endIndex {
            body = text[..<end] + "\n…"
        }
        // A tab is drawn some columns wide, and counted as one when cut.
        let linked = CodeURL.linked(body)
        let source = SourcePage(linked, layout: .init(width: wrap, column: 1, wide: wide, numbered: false), link: link)
        let units = Array(linked.string.utf16)
        let columns = source.rows.reduce(0) { max($0, CodeWidth.columns(units[$1.start..<$1.start + $1.length], wide: wide)) }
        return Page(source: source, columns: columns)
    }
}
