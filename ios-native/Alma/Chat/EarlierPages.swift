import SwiftUI

/// Has the page before a conversation's first row come by itself as the
/// reader nears the top, so that nobody has to stop there and press for it.
/// The row at the top stays: it shows that a page is on its way, and can be
/// pressed for one that didn't come.
@MainActor
final class EarlierPages {
    /// How far ahead of the reader, in heights of the reading area: a fling
    /// covers one in a fifth of a second, about what a page takes to come.
    static let reach: CGFloat = 2
    /// How long a page that didn't come is left before it is asked for again.
    static let retry: Duration = .seconds(3)
    /// How long the list has to put a page in before its top is looked at
    /// again: tool calls fold, and sixty of them can be one row.
    static let landing: Duration = .milliseconds(100)

    /// Whether the list, as it stands, wants the page before its first row.
    var wanted: () -> Bool = { false }
    /// Gets that page. False: it didn't come.
    var load: () async -> Bool = { false }

    private var asking = false
    private var round = 0

    /// The list scrolled, or has other rows.
    func look() {
        guard !asking, wanted() else { return }
        ask(pressed: false)
    }

    /// The row at the top was pressed: now, whatever was waited for.
    func press() { ask(pressed: true) }

    /// Another conversation: what the last one waited for is not its concern.
    func startOver() {
        round &+= 1
        asking = false
    }

    private func ask(pressed: Bool) {
        round &+= 1
        let mine = round
        asking = true
        Task { [weak self] in
            guard let self, self.round == mine else { return }
            // Asked again out of the layout pass or the jump it was noticed
            // in, which may have left the page somewhere else.
            if pressed || self.wanted() {
                let came = await self.load()
                try? await Task.sleep(for: came ? Self.landing : Self.retry)
            }
            guard self.round == mine else { return }
            self.asking = false
            self.look()
        }
    }
}

/// The row at the top of a conversation with more before it. As tall while a
/// page is on its way as before and after: it changes by itself, and what is
/// being read under it mustn't move.
struct EarlierPagesLabel: View {
    let loading: Bool

    var body: some View {
        ZStack {
            Text("Load earlier messages").font(.footnote).opacity(loading ? 0 : 1)
            if loading { ProgressView().controlSize(.small) }
        }
        .frame(minHeight: 22)
    }
}
