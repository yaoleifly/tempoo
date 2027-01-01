// Folding a list section. A List takes rows out by fading them where they
// stand while everything below slides up over them, so the next header ran
// across the text of the rows going away. Waiting for the fade before the
// slide fixed that but left a hollow beat each way: an empty block that
// stood, then shrank, and on unfolding opened empty, then filled — with 28
// rows that hollow was the whole screen. So it is one motion now: folding,
// the rows are gone the frame after the tap and the sections below slide
// straight up into the space; unfolding, the space opens and the rows fade
// in as it opens. The header's chevron and count answer on the tap.

import SwiftUI

@MainActor @Observable
final class SectionFolds {
    /// Sections whose rows are see-through, from the tap that folds them
    /// until the one that unfolds them.
    private var closing: Set<String> = []
    /// Those of them whose rows have left the list. Nothing looks different
    /// then, so nobody is told: telling would build the list once more.
    @ObservationIgnored private var left: Set<String> = []
    /// Sections whose rows are in the list again, fading in.
    private var opening: Set<String> = []
    private var pending: [String: Task<Void, Never>] = [:]

    /// The sections below moving into place, or out of the way.
    static let move = Animation.timingCurve(0.77, 0, 0.175, 1, duration: 0.26)
    static let fadeIn = Animation.timingCurve(0.23, 1, 0.32, 1, duration: 0.2)

    /// Whether the rows of `key` are see-through now.
    func hidden(_ key: String) -> Bool { leaving(key) || opening.contains(key) }

    private func leaving(_ key: String) -> Bool { closing.contains(key) && !left.contains(key) }

    /// Whether the header of `key` shows the section folded: it turns on the tap.
    func looksFolded(_ key: String, _ folded: Bool) -> Bool { folded || leaving(key) }

    func toggle(_ key: String, folded: Binding<Bool>) {
        pending.removeValue(forKey: key)?.cancel()
        if leaving(key), !folded.wrappedValue {
            // Tapped again before the rows left: they come straight back.
            withAnimation(Self.fadeIn) { _ = closing.remove(key) }
        } else if folded.wrappedValue {
            withAnimation(Self.move) {
                opening.insert(key)
                _ = closing.remove(key)
                folded.wrappedValue = false
            }
            // They fade in while the space is still opening, once the
            // header below has mostly passed them.
            pending[key] = Task { @MainActor [weak self] in
                try? await Task.sleep(for: .milliseconds(60))
                guard let self, !Task.isCancelled else { return }
                withAnimation(Self.fadeIn) { _ = opening.remove(key) }
            }
        } else {
            // See-through at once, with no fade for the header below to
            // run across; the next frame they leave.
            var t = Transaction()
            t.disablesAnimations = true
            withTransaction(t) {
                _ = opening.remove(key)
                left.remove(key)
                closing.insert(key)
            }
            pending[key] = Task { @MainActor [weak self] in
                try? await Task.sleep(for: .milliseconds(16))
                guard let self, !Task.isCancelled else { return }
                withAnimation(Self.move) { folded.wrappedValue = true }
                // See-through until they are gone: shown again in the same
                // motion, the rows leaving came back as a ghost under the
                // sections sliding over them.
                try? await Task.sleep(for: .milliseconds(400))
                guard !Task.isCancelled else { return }
                left.insert(key)
            }
        }
    }
}

/// A mark before a name, in a column of its own. SF Symbols run from 13 to
/// 18 points wide at one size, and the names after them started anywhere in
/// those five points. The mark stands on the column's leading edge, where
/// the rows under it start; the widest (code) borrows from the gap after it.
struct GlyphColumn: View {
    let symbol: String
    let size: CGFloat

    static func width(_ size: CGFloat) -> CGFloat { (size * 1.45).rounded() }

    var body: some View {
        Image(systemName: symbol)
            .font(.system(size: size, weight: .medium))
            .frame(width: Self.width(size), alignment: .leading)
            .accessibilityHidden(true)
    }
}

/// The header of a folding section: its title (after a mark, for a smart
/// category), a quiet label; while folded the count and a chevron say there
/// is more in it.
struct FoldHeader: View {
    let title: Text
    var symbol: String?
    let count: Int
    let folded: Bool
    let toggle: () -> Void
    @ScaledMetric(relativeTo: .footnote) private var glyph: CGFloat = 11

    init(title: LocalizedStringKey, count: Int, folded: Bool, toggle: @escaping () -> Void) {
        self.init(Text(title), count: count, folded: folded, toggle: toggle)
    }

    init(_ title: Text, symbol: String? = nil, count: Int, folded: Bool, toggle: @escaping () -> Void) {
        self.title = title
        self.symbol = symbol
        self.count = count
        self.folded = folded
        self.toggle = toggle
    }

    var body: some View {
        Button(action: toggle) {
            HStack(spacing: 6) {
                if let symbol { GlyphColumn(symbol: symbol, size: glyph) }
                title.lineLimit(1)
                if folded {
                    Text(count, format: .number)
                        .fontWeight(.regular)
                        .monospacedDigit()
                        .transition(.opacity)
                }
                Spacer(minLength: 0)
                Image(systemName: "chevron.down")
                    .font(.caption2.weight(.semibold))
                    .rotationEffect(.degrees(folded ? -90 : 0))
                    .opacity(folded ? 1 : 0)
            }
            .font(.footnote.weight(.medium))
            .foregroundStyle(Theme.Text.secondary)
            .contentShape(Rectangle())
            .animation(Motion.snappy, value: folded)
        }
        .buttonStyle(.plain)
        .textCase(nil)
        .accessibilityValue(folded ? "Collapsed" : "Expanded")
    }
}

/// A row that opens the rows after it. A DisclosureGroup moves those in from
/// the edge; here they line up with the rest of the list.
struct FoldRow<Rows: View>: View {
    let title: LocalizedStringKey
    @Binding var isExpanded: Bool
    @ViewBuilder let rows: Rows

    init(_ title: LocalizedStringKey, isExpanded: Binding<Bool>, @ViewBuilder rows: () -> Rows) {
        self.title = title
        _isExpanded = isExpanded
        self.rows = rows()
    }

    var body: some View {
        Button {
            withAnimation(Motion.snappy) { isExpanded.toggle() }
        } label: {
            HStack {
                Text(title).foregroundStyle(Theme.Text.primary)
                Spacer(minLength: 0)
                Image(systemName: "chevron.right")
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(.tertiary)
                    .rotationEffect(.degrees(isExpanded ? 90 : 0))
            }
            .contentShape(Rectangle())
        }
        .accessibilityValue(isExpanded ? "Expanded" : "Collapsed")
        if isExpanded { rows }
    }
}

extension View {
    /// A row of a folding section: see-through while its section folds or unfolds.
    func foldingRow(_ folds: SectionFolds, _ key: String) -> some View {
        let hidden = folds.hidden(key)
        // The rules between rows go with them, or they stand in the gap.
        return opacity(hidden ? 0 : 1)
            .listRowSeparator(hidden ? .hidden : .automatic)
            .allowsHitTesting(!hidden)
    }
}
