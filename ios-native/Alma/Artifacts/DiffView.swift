import SwiftUI

/// A change, line by line: the numbers of both sides, a sign, the code in
/// its language's colours. The page is worked out off the main thread, and
/// only the lines near the screen are views (DiffPage, CodeColumn).
struct DiffView: View {
    let change: DiffPage.Change
    /// The file it is of, for its language.
    var path = ""
    /// A short change is there in the first frame. Not where a page holds
    /// many: they would all be worked out before it opens.
    var atOnce = true
    @Environment(\.colorScheme) private var scheme
    @Environment(\.dynamicTypeSize) private var type
    @Environment(\.displayScale) private var scale
    @State private var pages = CodePages<Key, DiffPage>()

    private struct Key: Equatable {
        let change: DiffPage.Change
        let path: String
        let dark: Bool
    }

    var body: some View {
        let key = Key(change: change, path: path, dark: scheme == .dark)
        let metrics = DiffMetrics.of(type, scale: scale)
        let page = pages.page(key) {
            guard atOnce, change.bytes <= DiffPage.atOnce else { return nil }
            return DiffPage.made(change, language: Highlighter.language(forPath: path), dark: key.dark, wide: metrics.wide)
        }
        VStack(alignment: .leading, spacing: 8) {
            if let page {
                DiffColumn(page: page, metrics: metrics)
                if page.more > 0 {
                    Text("\(page.more) more lines")
                        .font(.caption)
                        .foregroundStyle(Theme.Text.tertiary)
                }
            } else {
                CodePending().diffBox()
            }
        }
        .task(id: key) {
            await pages.make(key) { first in
                let language = Highlighter.language(forPath: path)
                let made = await DiffPage.make(change, language: language, dark: key.dark, wide: metrics.wide)
                if made.whole { return made.page }
                first(made.page)
                return await made.page.highlighted(change, language: language, dark: key.dark)
            }
        }
    }
}

/// A page that is there already.
struct DiffColumn: View {
    let page: DiffPage
    let metrics: DiffMetrics

    var body: some View {
        let page = page, metrics = metrics
        CodeColumn(count: page.blocks.count, top: { page.top($0, metrics) }, width: metrics.width(page)) { id in
            DiffBlock(page: page, id: id, metrics: metrics)
        }
        .diffBox()
    }
}

/// Up to eight lines of a diff as four texts, the fills behind them, or a
/// gap. A line used to be four texts of its own, in a stack and with a fill:
/// a flick through a long diff spent most of each frame making them
/// (postmortem/517).
private struct DiffBlock: View {
    let page: DiffPage
    let id: Int
    let metrics: DiffMetrics
    @Environment(\.accessibilityVoiceOverEnabled) private var voiceOver

    var body: some View {
        // A block may outlive its page for a moment, and ask a shorter one
        // for lines it hasn't got.
        if page.blocks.indices.contains(id) {
            let block = page.blocks[id]
            if block.skipped > 0 {
                DiffGap(count: block.skipped, leading: metrics.gutter(page) * 2 + DiffMetrics.sign)
                    .frame(height: metrics.gap)
            } else if let spacing = metrics.lines.spacing, !voiceOver {
                lines(block.rows, spacing: spacing)
            } else {
                // VoiceOver goes from line to line.
                VStack(spacing: 0) {
                    ForEach(block.rows, id: \.self) { lines($0..<$0 + 1, spacing: 0) }
                }
            }
        }
    }

    private func lines(_ rows: Range<Int>, spacing: CGFloat) -> some View {
        let gutter = metrics.gutter(page), runs = page.runs(rows)
        return HStack(alignment: .top, spacing: 0) {
            numbers(page.numbers(rows, \.old), gutter)
            numbers(page.numbers(rows, \.new), gutter)
            Group {
                if runs.contains(where: { page.rows[$0.lowerBound].op != .equal }) { Text(signs(runs)) }
                else { Color.clear }
            }
            .frame(width: DiffMetrics.sign)
            Text(page.code(rows))
                .foregroundStyle(Theme.Text.primary)
                .fixedSize()
        }
        .font(SourceMetrics.Face.diff.font)
        .foregroundStyle(.tertiary)
        .lineSpacing(spacing)
        .padding(.top, SourceMetrics.Face.diff.pad / 2)
        // As wide as the box at least: a short diff's fills stopped at its
        // longest line.
        .frame(maxWidth: .infinity, alignment: .leading)
        .frame(height: CGFloat(rows.count) * metrics.lines.row, alignment: .top)
        .background { fills(runs) }
    }

    @ViewBuilder private func numbers(_ text: String?, _ gutter: CGFloat) -> some View {
        if let text {
            Text(verbatim: text).fixedSize().frame(width: gutter, alignment: .trailing)
        } else {
            Color.clear.frame(width: gutter, height: 1)
        }
    }

    private func signs(_ runs: [Range<Int>]) -> AttributedString {
        var out = AttributedString()
        for run in runs {
            let op = page.rows[run.lowerBound].op
            let sign = op == .insert ? "+" : op == .delete ? "−" : " "
            var text = AttributedString(Array(repeating: sign, count: run.count).joined(separator: "\n"))
            text.foregroundColor = op == .insert ? Diff.addedText : Diff.removedText
            if !out.characters.isEmpty { out.append(AttributedString("\n")) }
            out.append(text)
        }
        return out
    }

    /// Plain colours, which cost a layer and no drawing.
    private func fills(_ runs: [Range<Int>]) -> some View {
        VStack(spacing: 0) {
            ForEach(runs, id: \.lowerBound) { run in
                let op = page.rows[run.lowerBound].op
                (op == .insert ? Diff.addedFill : op == .delete ? Diff.removedFill : Color.clear)
                    .frame(height: CGFloat(run.count) * metrics.lines.row)
            }
        }
    }
}

/// Lines nothing happened to, left out.
struct DiffGap: View {
    let count: Int
    let leading: CGFloat

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "ellipsis").font(.caption2.weight(.bold))
            Text("\(count) unchanged line\(count == 1 ? "" : "s")").font(.caption)
        }
        .foregroundStyle(.tertiary)
        .padding(.vertical, 5)
        .padding(.leading, leading)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Theme.Surface.separator.opacity(0.25))
    }
}
