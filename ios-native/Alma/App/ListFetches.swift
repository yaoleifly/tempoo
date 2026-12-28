import Foundation

/// What a list fetch reads: bootstrap reads everything refreshThreads
/// does, and the models, so it stands in for one.
enum ListFetch: Int, Comparable, Sendable {
    case refresh, bootstrap
    static func < (a: Self, b: Self) -> Bool { a.rawValue < b.rawValue }
}

/// One thread-list fetch at a time (AppModel's bootstrap and
/// refreshThreads). A call while one runs does not start another: it waits
/// for it, and one more run follows, the largest kind asked for meanwhile,
/// so whatever the running fetch was too early to see is still read once.
/// Before this every trigger fetched on its own: a foreground ran the
/// bootstrap and, a moment later, the socket's reconnect a refresh, and a
/// link that kept dropping fetched the list again on every reconnect
/// (Discord: pseudoyu, the relay serving the list hundreds of times a
/// minute). Android: ListFetches.kt.
@MainActor
final class ListFetches<Kind: Comparable & Sendable> {
    private var running: Task<Void, Never>?
    private var pending: Kind?
    /// Runs that started (for tests and the log).
    private(set) var runs = 0

    func run(_ kind: Kind, _ op: @escaping @MainActor (Kind) async -> Void) async {
        if let running {
            pending = pending.map { max($0, kind) } ?? kind
            await running.value
            return
        }
        let task = Task { @MainActor [weak self] in
            var next: Kind? = kind
            while let k = next {
                self?.runs += 1
                await op(k)
                next = self?.pending
                self?.pending = nil
            }
            self?.running = nil
        }
        running = task
        await task.value
    }
}

/// A fetch asked again on its own after it fails, sooner at first
/// (`PollBackoff`). One at a time, as the list's are, so an older answer
/// never lands on a newer one. Android: ListFetches.kt.
@MainActor
final class RetriedFetch {
    private let fetches = ListFetches<ListFetch>()
    private var waits: PollBackoff
    private var retry: Task<Void, Never>?

    init(base: Double = 2, cap: Double = 30) { waits = PollBackoff(base: base, cap: cap) }

    /// `op` returns false to be asked again.
    func run(_ op: @escaping @MainActor () async -> Bool) async {
        await fetches.run(.refresh) { [weak self] _ in
            let done = await op()
            guard let self else { return }
            if done {
                stop()
                waits.reset()
            } else if retry == nil {
                let wait = waits.next(changed: false)
                retry = Task { [weak self] in
                    try? await Task.sleep(for: .seconds(wait))
                    guard let self, !Task.isCancelled else { return }
                    retry = nil
                    await run(op)
                }
            }
        }
    }

    func stop() {
        retry?.cancel()
        retry = nil
    }
}
