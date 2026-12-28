import Foundation
import Observation

/// A value kept with what it was made from, and made again only once that
/// differs. `make` reads nothing but the key: what else it read would change
/// unseen (that is ObservedMemo's).
@MainActor
final class KeptValue<Key: Equatable, Value> {
    private var last: (key: Key, value: Value)?
    /// How many times `make` ran (tests).
    private(set) var made = 0

    init() {}

    func callAsFunction(_ key: Key, _ make: () -> Value) -> Value {
        if let last, last.key == key { return last.value }
        made += 1
        let value = make()
        last = (key, value)
        return value
    }
}

/// Work over every chat, kept until something it read changes.
///
/// ThreadsView's navigation path is its own state, so every push and pop
/// (and every tap that writes the view's state: a search bar, a toast, a
/// side switch) ran its body again, and the list was worked out again with
/// it: filtered, grouped into projects or GTD sections, nested, counted,
/// over every chat. With ~2000 chats that is a frame or more on the main
/// thread before the page could move, so every tap hitched (postmortem/374).
///
/// `compute` runs under observation tracking: whatever it read from an
/// `@Observable` model marks the value stale when it changes, and bumps
/// `generation`, which the body reads, so the view still renders the
/// change. What it read from the view's own state is `key`.
@MainActor
@Observable
final class ObservedMemo<Key: Equatable, Value> {
    private var generation = 0
    @ObservationIgnored private var key: Key?
    @ObservationIgnored private var value: Value?
    @ObservationIgnored private var stale = true
    @ObservationIgnored private weak var hold: ListHold?
    /// How many times `compute` ran (tests).
    @ObservationIgnored private(set) var computed = 0

    init() {}

    /// With a `hold`, a change waits until no hand is on the list, so no
    /// row moves under it. A new `key` (the reader's own doing) does not.
    func callAsFunction(_ key: Key, hold: ListHold? = nil, _ compute: () -> Value) -> Value {
        _ = generation
        self.hold = hold
        if let value, self.key == key {
            if !stale { return value }
            if let hold, hold.held {
                tellLater(hold)
                return value
            }
        }
        stale = false
        computed += 1
        MemoStats.computed += 1
        let v = withObservationTracking(compute) { [weak self] in
            // Called in the model's willSet, before the new value is in:
            // only mark it; the render this bump causes reads the new one.
            if Thread.isMainThread {
                MainActor.assumeIsolated { self?.invalidate() }
            } else {
                Task { @MainActor in self?.invalidate() }
            }
        }
        self.key = key
        value = v
        return v
    }

    private func invalidate() {
        guard !stale else { return }
        stale = true
        if let hold, hold.held { tellLater(hold) } else { generation &+= 1 }
    }

    private func tellLater(_ hold: ListHold) {
        hold.missed(ObjectIdentifier(self)) { [weak self] in
            if let self, stale { generation &+= 1 }
        }
    }
}

/// A memo for each layout of the list. With one for all three, every switch
/// put another layout in it, so each worked its rows out again from every
/// chat, although nothing had changed since it was last shown
/// (postmortem/611). A layout that is not on the screen only marks its rows
/// stale when a chat changes; nothing is worked out until it is shown.
@MainActor
final class LayoutMemos<Key: Equatable, Value> {
    private var kept: [ThreadsLayout: ObservedMemo<Key, Value>] = [:]

    init() {}

    subscript(_ layout: ThreadsLayout) -> ObservedMemo<Key, Value> {
        if let memo = kept[layout] { return memo }
        let memo = ObservedMemo<Key, Value>()
        kept[layout] = memo
        return memo
    }
}

/// How many times any `ObservedMemo` worked its value out (tests).
@MainActor
enum MemoStats {
    static var computed = 0
}

/// Work over every chat whose answer rarely changes, for a view that must
/// not be worked out again each time the chats do.
///
/// `ObservedMemo` tells its view whenever anything `compute` read changes,
/// so the view's body runs again even when the answer is the same. That is
/// right for the list, which shows every chat; it is wrong for the open
/// chat's page, whose back button only counts the other chats waiting:
/// every `thread_updated` from the Mac (another chat's reply, a title, an
/// agent at work) worked the whole chat page out again (postmortem/380).
///
/// Here a change runs `compute` again on its own, after the change is in,
/// and the view is told only when the answer differs.
@MainActor
@Observable
final class ObservedSelector<Key: Equatable, Value: Equatable> {
    private var generation = 0
    @ObservationIgnored private var key: Key?
    @ObservationIgnored private var value: Value?
    @ObservationIgnored private var compute: (() -> Value)?
    @ObservationIgnored private var tracking = 0
    /// How many times `compute` ran (tests).
    @ObservationIgnored private(set) var computed = 0

    init() {}

    func callAsFunction(_ key: Key, _ compute: @escaping () -> Value) -> Value {
        _ = generation
        self.compute = compute
        if let value, self.key == key { return value }
        self.key = key
        let v = track(compute)
        value = v
        return v
    }

    private func track(_ compute: () -> Value) -> Value {
        tracking &+= 1
        let mine = tracking
        computed += 1
        return withObservationTracking(compute) { [weak self] in
            // Called in the model's willSet, before the new value is in:
            // look again once it is.
            Task { @MainActor in self?.refresh(mine) }
        }
    }

    private func refresh(_ from: Int) {
        // A newer key has its own tracking; this one is spent.
        guard from == tracking, let compute else { return }
        let v = track(compute)
        if v != value {
            value = v
            generation &+= 1
        }
    }
}
