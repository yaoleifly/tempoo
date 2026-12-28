import SwiftUI
import UIKit

/// Some rows of a source file, one item of its lazy stack.
///
/// While the page moves they are two texts, the numbers and the code. A row
/// used to be two texts of its own, both selectable, and a flick's first
/// move had a screen of them made at once: some 20 ms, just as the page
/// began to follow the finger (postmortem/493). Nobody selects a word of a
/// page on the move, so the rows of their own, which can be selected without
/// the breaks a screen puts into a line, come once it has been still
/// (SourceRest). They stand where the text had them, to the pixel
/// (SourceMetrics).
struct SourceBlock: View {
    let page: SourcePage
    let id: Int
    let metrics: SourceMetrics
    let rest: SourceRest
    /// Before the block's own number, where several texts share a page.
    var order = 0
    @State private var wait = SourceRest.Wait()
    @Environment(\.accessibilityVoiceOverEnabled) private var voiceOver

    /// Rows in a block.
    static let size = 8

    static func count(_ page: SourcePage) -> Int { (page.rows.count + size - 1) / size }

    /// The rows of a block. A block may outlive its page for a moment, and
    /// ask a shorter one for rows it hasn't got.
    static func range(_ id: Int, of page: SourcePage) -> Range<Int> {
        min(id * size, page.rows.count)..<min((id + 1) * size, page.rows.count)
    }

    var body: some View {
        let rows = page.rows[Self.range(id, of: page)]
        // VoiceOver goes from row to row, and would lose its place.
        let spacing = voiceOver ? nil : metrics.spacing
        let alone = spacing == nil ? rows.count : min(wait.rows, rows.count)
        VStack(alignment: .leading, spacing: 0) {
            ForEach(rows.prefix(alone)) { row in
                line(Text(verbatim: page.number(of: row)), Text(page.text(of: row))).lineLimit(1)
                    // An empty line has no number beside it to be as high as.
                    .frame(height: page.gutter > 0 ? nil : metrics.row, alignment: .top)
            }
            if alone < rows.count {
                let rows = rows.dropFirst(alone)
                line(Text(verbatim: rows.map(page.number).joined(separator: "\n")), Text(page.text(of: rows)))
                    .lineSpacing(spacing ?? 0)
                    .textSelection(.disabled)
            }
        }
        .font(.code)
        .frame(height: CGFloat(rows.count) * metrics.row, alignment: .top)
        .onAppear { rest.came(wait, order + id) }
        .onDisappear { rest.left(order + id) }
    }

    private func line(_ numbers: Text, _ code: Text) -> some View {
        HStack(alignment: .top, spacing: SourcePage.gap) {
            if page.gutter > 0 {
                numbers
                    .foregroundStyle(.tertiary)
                    .fixedSize()
                    .frame(width: page.gutter, alignment: .leading)
                    .textSelection(.disabled)
            }
            code.fixedSize()
        }
    }
}

/// How high a row of code is, and what a text of several needs between its
/// lines to have them as far apart. A text of one line is as high as its
/// font; one of several has its lines a point or two further apart.
struct SourceMetrics: Equatable {
    var row: CGFloat
    /// Nil if no spacing does it: every row is a text of its own then.
    var spacing: CGFloat?

    /// What the code is.
    enum Face: Hashable, Sendable {
        /// A file, or what a command printed.
        case code
        /// A change: smaller, with some room around each line.
        case diff
        /// An edit in an agent's chat, smaller still (EditDiff).
        case edit

        var font: Font {
            switch self {
            case .code: .code
            case .diff: .system(.footnote, design: .monospaced)
            case .edit: .system(.caption, design: .monospaced)
            }
        }
        /// Above and below a line, together.
        var pad: CGFloat { self == .diff ? 3 : 0 }
    }

    @MainActor private static var known: [Key: SourceMetrics] = [:]
    private struct Key: Hashable {
        let face: Face
        let type: DynamicTypeSize
        let scale: CGFloat
    }

    /// Asks SwiftUI, once for each text size.
    @MainActor static func of(_ type: DynamicTypeSize, scale: CGFloat, face: Face = .code) -> SourceMetrics {
        let key = Key(face: face, type: type, scale: scale)
        if let hit = known[key] { return hit }
        func height(_ lines: Int, _ spacing: CGFloat = 0) -> CGFloat {
            let text = Text(verbatim: Array(repeating: "0", count: lines).joined(separator: "\n"))
                .font(face.font).lineSpacing(spacing).fixedSize()
                .dynamicTypeSize(type).environment(\.displayScale, scale)
            return UIHostingController(rootView: text).sizeThatFits(in: CGSize(width: 1000, height: 10_000)).height
        }
        let line = height(1), row = line + face.pad, more = CGFloat(SourceBlock.size - 1)
        func step(_ spacing: CGFloat) -> CGFloat { (height(SourceBlock.size, spacing) - line) / more }
        // Closer together than lines are by themselves, a spacing is what is
        // taken off. Further apart, it stands in for the room the font leaves
        // between lines instead of adding to it: up to there nothing changes.
        let own = step(0)
        let spacing = row <= own ? row - own : row - (step(row) - row)
        let there = step(spacing)
        let made = SourceMetrics(row: row, spacing: abs(there - row) * more < 0.5 ? spacing : nil)
        known[key] = made
        return made
    }
}

/// Gives the blocks on the screen rows of their own once the page is still,
/// a few at a time, and takes them back from the ones that have left it: a
/// page flicked back has as much to make as one flicked on.
@MainActor
final class SourceRest {
    @Observable
    final class Wait {
        /// How many of the block's first rows are texts of their own.
        fileprivate(set) var rows = 0
        nonisolated init() {}
    }

    /// How long the page has to have been still.
    static let still: TimeInterval = 0.2
    /// Rows at a time.
    static let step = 4

    /// Being dragged, or gliding.
    var moving = false {
        didSet { if moving != oldValue { quiet() } }
    }
    private var here: [Int: Wait] = [:]
    private var gone: [Wait] = []
    private var quietAt: CFTimeInterval = 0
    private var due = false

    func came(_ wait: Wait, _ block: Int) {
        here[block] = wait
        gone.removeAll { $0 === wait }
        quiet()
    }

    func left(_ block: Int) {
        guard let wait = here.removeValue(forKey: block), wait.rows > 0 else { return }
        gone.append(wait)
    }

    /// Before iOS 18 a page doesn't say that it moves, only that blocks come.
    private func quiet() {
        quietAt = CACurrentMediaTime() + Self.still
        guard !due, !moving, next != nil || !gone.isEmpty else { return }
        due = true
        fire(after: Self.still)
    }

    private var next: Wait? {
        here.filter { $0.value.rows < SourceBlock.size }.min { $0.key < $1.key }?.value
    }

    private func fire(after seconds: TimeInterval) {
        DispatchQueue.main.asyncAfter(deadline: .now() + seconds) { [weak self] in
            MainActor.assumeIsolated { self?.fired() }
        }
    }

    private func fired() {
        guard !moving else { return due = false }
        let left = quietAt - CACurrentMediaTime()
        if left > 0.001 { return fire(after: left) }
        if !gone.isEmpty {
            for wait in gone { wait.rows = 0 }
            gone = []
        } else if let next {
            next.rows += Self.step
        } else {
            return due = false
        }
        fire(after: 1.0 / 40)
    }
}
