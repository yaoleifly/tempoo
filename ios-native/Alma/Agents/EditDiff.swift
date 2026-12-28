import SwiftUI

/// Removed lines in red, added lines in green, trimmed to what changed.
///
/// Every line was a text of its own, made the moment the card came up: an
/// agent asking to write a file of 2,000 lines held the page up for as many
/// (postmortem/559). Up to eight lines of one kind are one text now, and only
/// those near the part that shows exist.
struct EditDiff: View {
    let old: String
    let new: String
    @Environment(\.dynamicTypeSize) private var type
    @Environment(\.displayScale) private var scale
    @State private var made = Made()

    /// Above the first line and below the last.
    private static let pad: CGFloat = 6
    /// Beside a line.
    fileprivate static let side: CGFloat = 8

    /// The page last shown. Any length is cut where it is shown: a card that
    /// got its height later would jump under the finger.
    private final class Made {
        private var last: (old: String, new: String, page: EditPage)?

        func page(_ old: String, _ new: String, wide: CGFloat) -> EditPage {
            if let last, last.old == old, last.new == new { return last.page }
            let page = EditPage(old: old, new: new, wide: wide)
            last = (old, new, page)
            return page
        }
    }

    var body: some View {
        let column = CodeWidth.column(.caption1)
        let page = made.page(old, new, wide: column.wide)
        let metrics = SourceMetrics.of(type, scale: scale, face: .edit), row = metrics.row, pad = Self.pad
        CodeColumn(count: page.blocks.count,
                   top: { $0 < page.blocks.count ? pad + CGFloat(page.blocks[$0].first) * row : pad * 2 + CGFloat(page.rows) * row },
                   width: (page.columns * column.width + 1).rounded(.up) + Self.side * 2) { id in
            // A block may outlive its page for a moment.
            if page.blocks.indices.contains(id) { EditBlock(block: page.blocks[id], metrics: metrics) }
        }
        .background(Theme.Surface.code, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
    }
}

/// Up to eight lines of a change that are all kept, all removed or all added.
private struct EditBlock: View {
    let block: EditPage.Block
    let metrics: SourceMetrics
    @Environment(\.accessibilityVoiceOverEnabled) private var voiceOver

    var body: some View {
        Group {
            if let spacing = metrics.spacing, !voiceOver {
                Text(verbatim: block.lines.joined(separator: "\n")).lineSpacing(spacing).fixedSize()
            } else {
                // VoiceOver goes from line to line.
                VStack(alignment: .leading, spacing: 0) {
                    ForEach(block.lines.indices, id: \.self) { i in
                        Text(verbatim: block.lines[i]).fixedSize().frame(height: metrics.row, alignment: .top)
                    }
                }
            }
        }
        .font(SourceMetrics.Face.edit.font)
        .foregroundStyle(block.kind == .kept ? Theme.Text.secondary : Theme.Text.primary)
        .padding(.horizontal, EditDiff.side)
        .frame(maxWidth: .infinity, alignment: .leading)
        .frame(height: CGFloat(block.lines.count) * metrics.row, alignment: .top)
        .background(fill)
    }

    private var fill: Color {
        switch block.kind {
        case .kept: .clear
        case .removed: .red.opacity(0.08)
        case .added: .green.opacity(0.09)
        }
    }
}

/// The lines an edit changes, with two more on either side, in the blocks
/// its card shows them in.
struct EditPage: Sendable {
    enum Kind: Sendable { case kept, removed, added }

    struct Block: Equatable, Sendable {
        let kind: Kind
        /// The first line's place in the card.
        let first: Int
        /// Each with its sign.
        let lines: [String]
    }

    private(set) var blocks: [Block] = []
    private(set) var rows = 0
    /// The widest line, in columns.
    private(set) var columns: CGFloat = 0

    /// `wide` as in `CodeWidth`.
    init(old: String, new: String, wide: CGFloat) {
        let a = Self.lines(old), b = Self.lines(new)
        var head = 0
        while head < a.count, head < b.count, a[head] == b[head] { head += 1 }
        var tail = 0
        while tail < a.count - head, tail < b.count - head, a[a.count - 1 - tail] == b[b.count - 1 - tail] { tail += 1 }
        add(a[max(0, head - 2)..<head], .kept, " ", wide)
        add(a[head..<a.count - tail], .removed, "-", wide)
        add(b[head..<b.count - tail], .added, "+", wide)
        add(a[(a.count - tail)..<min(a.count, a.count - tail + 2)], .kept, " ", wide)
    }

    /// A text's lines, their line ends taken off; none of an empty one.
    private static func lines(_ text: String) -> [Substring] {
        text.isEmpty ? [] : text.utf8.split(separator: 0x0A, omittingEmptySubsequences: false).map(Substring.init)
    }

    private mutating func add(_ lines: ArraySlice<Substring>, _ kind: Kind, _ sign: Character, _ wide: CGFloat) {
        var held: [String] = []
        func full(_ page: inout EditPage) {
            guard !held.isEmpty else { return }
            page.blocks.append(Block(kind: kind, first: page.rows, lines: held))
            page.rows += held.count
            held = []
        }
        for line in lines {
            var units = Array(line.utf16)
            if units.last == 0x0D { units.removeLast() }
            // What a text would begin another line at.
            for i in units.indices where DiffPage.breaks(units[i]) { units[i] = 0x20 }
            if units.count > DiffPage.lineCap {
                let half = UTF16.isTrailSurrogate(units[DiffPage.lineCap])
                units.removeSubrange((DiffPage.lineCap - (half ? 1 : 0))...)
                units += Array(" …".utf16)
            }
            // A block is one picture, as wide as its longest line.
            if units.count > DiffPage.long { full(&self) }
            columns = max(columns, CodeWidth.columns(units[...], wide: wide) + 1)
            held.append(String(sign) + String(decoding: units, as: UTF16.self))
            if units.count > DiffPage.long || held.count == SourceBlock.size { full(&self) }
        }
        full(&self)
    }
}
