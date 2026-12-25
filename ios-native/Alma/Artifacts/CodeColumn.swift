import SwiftUI
import UIKit

/// Blocks of code one under another in a box that scrolls sideways, of which
/// only those near the part of the page on the screen exist.
///
/// A `LazyVStack` in here made them all: a sideways scroll view asks its
/// content how big it is, not which part of it can be seen, and the page
/// that scrolls is the one outside. A file of 2,900 lines written in one go
/// held the sheet up for close to four seconds, and for one or two more when
/// it closed (postmortem/517). How high every block is is known beforehand, so where
/// each belongs is too, and the page says what it shows.
struct CodeColumn<Block: View>: View {
    /// How many blocks there are.
    let count: Int
    /// Where one begins; asked for `count`, where the last one ends.
    let top: @Sendable (Int) -> CGFloat
    /// What the widest line takes.
    let width: CGFloat
    var inset: CGFloat = 0
    @ViewBuilder let block: (Int) -> Block

    /// None until the page has said what it shows, which it does before
    /// anything is drawn.
    @State private var near = 0..<0
    @State private var room: CGFloat = 0

    /// Made this far before they are seen.
    nonisolated static var margin: CGFloat { 300 }

    var body: some View {
        let count = count, inset = inset, top = top
        ScrollView(.horizontal, showsIndicators: false) {
            Stack(height: top(count)) {
                ForEach(near.clamped(to: 0..<count), id: \.self) { id in
                    block(id).layoutValue(key: Top.self, value: top(id))
                }
            }
            // At least as wide as the box: the screen's width overflowed a
            // box in an iPad's narrower detail column.
            .frame(width: max(room - inset * 2, width), alignment: .leading)
            .padding(inset)
        }
        .onGeometryChange(for: Seen.self) { proxy in
            Seen(room: proxy.size.width, near: Self.near(proxy.bounds(of: .scrollView(axis: .vertical)), count: count, inset: inset, top: top))
        } action: { seen in
            if room != seen.room { room = seen.room }
            if near != seen.near { near = seen.near }
        }
    }

    private struct Seen: Equatable, Sendable {
        var room: CGFloat
        var near: Range<Int>
    }

    /// The blocks that `page`, the part of the box the page has room for,
    /// comes within `margin` of; all of them where nothing scrolls.
    nonisolated static func near(_ page: CGRect?, count: Int, inset: CGFloat = 0, top: (Int) -> CGFloat) -> Range<Int> {
        guard let page else { return 0..<count }
        /// The first block from `low` on that begins past `y`.
        func past(_ y: CGFloat, from low: Int) -> Int {
            var low = low, high = count
            while low < high {
                let mid = (low + high) / 2
                if top(mid) > y { high = mid } else { low = mid + 1 }
            }
            return low
        }
        let first = max(0, past(page.minY - inset - margin, from: 0) - 1)
        return first..<max(first, past(page.maxY - inset + margin, from: first))
    }

    private struct Top: LayoutValueKey {
        static var defaultValue: CGFloat { 0 }
    }

    private struct Stack: Layout {
        let height: CGFloat

        func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
            CGSize(width: proposal.width ?? 0, height: height)
        }

        func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
            for view in subviews {
                view.place(at: CGPoint(x: bounds.minX, y: bounds.minY + view[Top.self]),
                           proposal: ProposedViewSize(width: bounds.width, height: nil))
            }
        }
    }
}

/// How wide a line of code is, worked out from its text (the font is
/// monospaced) rather than measured: measured by a lazy stack, it changed as
/// lines of other widths scrolled in, the box laid itself out again every
/// frame, and the app hung and was killed (Discord: tuantuantrader).
enum CodeWidth {
    /// In columns, for a line's UTF-16 units: a tab takes four, a character
    /// the font hasn't got `wide`, an emoji a little more.
    static func columns(_ units: ArraySlice<UInt16>, wide: CGFloat) -> CGFloat {
        var narrow = 0, other = 0, pairs = 0
        for u in units {
            switch u {
            case 0x09: narrow += 4
            case 0..<0x0590, 0x2010...0x205E, 0x2190...0x21FF, 0x2500...0x259F: narrow += 1
            case 0xD800...0xDBFF: pairs += 1
            // A pair's second half, a joiner, a variation selector.
            case 0xDC00...0xDFFF, 0x200B...0x200F, 0xFE00...0xFE0F: break
            default: other += 1
            }
        }
        return CGFloat(narrow) + CGFloat(other) * wide + CGFloat(pairs) * wide * 1.3
    }

    /// One column of `style`'s monospaced font, and how many of them a
    /// character it hasn't got takes.
    @MainActor static func column(_ style: UIFont.TextStyle) -> (width: CGFloat, wide: CGFloat) {
        let font = UIFont.monospacedSystemFont(ofSize: UIFont.preferredFont(forTextStyle: style).pointSize, weight: .regular)
        let width = ("0" as NSString).size(withAttributes: [.font: font]).width
        return width > 0 ? (width, font.pointSize / width) : (8, 5.0 / 3)
    }
}

/// The page of what a box shows, worked out off the main thread. While a
/// newer one is on its way (output still coming in, a change of dark mode)
/// the last stays up.
@MainActor @Observable
final class CodePages<Key: Equatable, Page> {
    private struct Made {
        let key: Key
        let page: Page
        /// Nothing about it is still to come, its colours say.
        let whole: Bool
    }

    private var made: Made?
    /// A short one, made where it is shown.
    @ObservationIgnored private var short: Made?
    @ObservationIgnored private var asked = 0
    @ObservationIgnored private var landed = 0

    nonisolated init() {}

    /// What to show for `key`; `atOnce` makes it if that takes no time.
    func page(_ key: Key, atOnce: () -> (page: Page, whole: Bool)?) -> Page? {
        if let made, made.key == key { return made.page }
        if let short, short.key == key { return short.page }
        if let now = atOnce() {
            short = Made(key: key, page: now.page, whole: now.whole)
            return now.page
        }
        return made?.page ?? short?.page
    }

    /// Makes `key`'s page if it isn't here. `make` may hand over a first one
    /// before the one it returns.
    func make(_ key: Key, _ make: @MainActor (_ first: @MainActor (Page) -> Void) async -> Page) async {
        if let made, made.key == key, made.whole { return }
        if let short, short.key == key, short.whole { return }
        asked += 1
        let turn = asked
        func land(_ page: Page, whole: Bool) {
            // One asked for later may have come sooner.
            guard turn >= landed else { return }
            landed = turn
            made = Made(key: key, page: page, whole: whole)
        }
        land(await make { land($0, whole: false) }, whole: true)
    }
}

/// While what goes in a box is being worked out.
struct CodePending: View {
    var body: some View {
        ProgressView()
            .controlSize(.small)
            .frame(maxWidth: .infinity, minHeight: 48)
            .codeBox()
    }
}

extension View {
    /// The box code stands in.
    func codeBox() -> some View {
        background(Theme.Surface.code)
            .clipShape(RoundedRectangle(cornerRadius: Theme.Radius.code, style: .continuous))
    }

    /// The box a diff stands in.
    func diffBox() -> some View {
        codeBox()
            .overlay(RoundedRectangle(cornerRadius: Theme.Radius.code, style: .continuous).strokeBorder(Theme.Surface.separator.opacity(0.5)))
    }
}
