import os
import SwiftUI

/// One file on its way to the phone, wherever its card is by now.
@MainActor
@Observable
final class SentDownload {
    enum Phase { case running, paused, failed, done }

    let key: String
    let name: String
    fileprivate(set) var phase = Phase.done
    /// Bytes here, and of how many; 0 until the file is really coming.
    fileprivate(set) var got: Int64 = 0
    fileprivate(set) var total: Int64?

    /// Why it failed, for the alert.
    @ObservationIgnored fileprivate(set) var error: String?
    /// Failed for want of a connection, not by the computer's answer.
    @ObservationIgnored fileprivate var dropped = false
    @ObservationIgnored fileprivate(set) var startedAt = Date.distantPast
    /// Which start this is: what an earlier one still says no longer counts.
    @ObservationIgnored fileprivate var turn = 0
    @ObservationIgnored fileprivate var again: (() -> Void)?
    /// The wait before the next try, cut short when the app comes back.
    @ObservationIgnored fileprivate var pause: Task<Void, Never>?
    /// The file, or nil when it was held or failed.
    @ObservationIgnored fileprivate(set) var run: Task<URL?, Never>?

    fileprivate init(key: String, name: String) {
        (self.key, self.name) = (key, name)
    }

    /// "12 MB / 80 MB"
    var progress: String? {
        guard got > 0 else { return nil }
        let size = { ByteCountFormatter.string(fromByteCount: $0, countStyle: .file) }
        return total.map { "\(size(got)) / \(size($0))" } ?? size(got)
    }

    /// The line of its card while there is something to say.
    var note: String? {
        switch phase {
        case .running: progress
        case .paused, .failed: progress.map { String(localized: "Paused") + " · " + $0 }
        case .done: nil
        }
    }
}

/// The files agents sent, fetched by the app and not by the card tapped: the
/// chat can be left meanwhile, a dropped link is taken up again where it
/// broke, and a card that is drawn again finds its file on the way. iOS lets
/// the app run on for about half a minute once it is put away; what isn't
/// here by then goes on when the app is opened again. Android's twin is
/// agents/SentDownloads.kt.
@MainActor
@Observable
final class SentDownloads {
    static let shared = SentDownloads(store: .shared)

    @ObservationIgnored private let store: SentStore
    @ObservationIgnored private let waits: [Duration]
    private var items: [String: SentDownload] = [:]
    @ObservationIgnored private var held = UIBackgroundTaskIdentifier.invalid

    init(store: SentStore, waits: [Duration] = [1, 2, 4, 8, 15, 30].map { .seconds($0) }) {
        (self.store, self.waits) = (store, waits)
    }

    /// The file at `route`, a path on the computer a page belongs to (nil:
    /// the one on screen).
    static func key(_ computer: String?, _ route: String, in app: AppModel?) -> String {
        (computer ?? app?.pairing?.id ?? "") + "\n" + route
    }

    subscript(key: String) -> SentDownload? { items[key] }

    private var running: [SentDownload] { items.values.filter { $0.phase == .running } }

    /// Starts the file or goes on with it; one already on its way is left at
    /// that. `patient`: a computer that can't be reached is tried again from
    /// the first. `backend`: the connection to that computer as it is now.
    @discardableResult
    func start(key: String, name: String, route: String, patient: Bool = false, backend: @escaping @MainActor () -> (any Backend)?) -> SentDownload {
        let item = items[key] ?? SentDownload(key: key, name: name)
        if items[key] == nil { items[key] = item }
        guard item.phase != .running else { return item }
        item.phase = .running
        item.error = nil
        item.dropped = false
        item.startedAt = .now
        item.turn += 1
        item.again = { [weak self] in self?.start(key: key, name: name, route: route, patient: true, backend: backend) }
        let turn = item.turn
        let before = item.run
        item.run = Task {
            // One held a moment ago may still be closing the same file.
            _ = await before?.value
            let file = await self.settled(item, turn: turn, route: route, patient: patient, backend: backend)
            self.keepAwake()
            return file
        }
        keepAwake()
        return item
    }

    private func settled(_ item: SentDownload, turn: Int, route: String, patient: Bool, backend: @escaping @MainActor () -> (any Backend)?) async -> URL? {
        do {
            let file = try await whole(item, turn: turn, route: route, patient: patient, backend: backend)
            guard item.turn == turn, item.phase == .running else { return nil }
            item.phase = .done
            item.got = 0
            item.total = nil
            let (store, busy) = (store, running.map(\.key) + [item.key])
            Task.detached(priority: .utility) { await store.trim(busy: busy) }
            return file
        } catch {
            guard item.turn == turn, item.phase == .running else { return nil }
            item.dropped = !(error is APIError)
            if !item.dropped { item.got = 0 }
            item.error = error.localizedDescription
            item.phase = .failed
            Log.app.info("sent file stopped at \(item.got): \(String(describing: type(of: error)))")
            return nil
        }
    }

    private func whole(_ item: SentDownload, turn: Int, route: String, patient: Bool, backend: @escaping @MainActor () -> (any Backend)?) async throws -> URL {
        var failures = 0
        var moved = patient
        while true {
            try Task.checkCancellation()
            let meter = Meter()
            do {
                return try await store.fetch(key: item.key, name: item.name, fixed: AlmaAPI.isImmutable(route), open: { headers in
                    guard let there = await backend() else {
                        throw Away()
                    }
                    return try await there.stream("GET", route, headers: headers, body: nil)
                }, progress: { got, total in
                    guard meter.tells(got, total) else { return }
                    Task { @MainActor in
                        guard item.turn == turn, item.phase == .running else { return }
                        item.got = got
                        item.total = total
                    }
                })
            } catch let error as APIError {
                throw error
            } catch {
                try Task.checkCancellation()
                // A computer that never answered isn't waited for: the card says so at once.
                let (began, came, got) = meter.seen
                if began { moved = true }
                // What came since it last told: `resume` goes by it.
                if began, item.turn == turn, item.phase == .running { item.got = got }
                if came { failures = 0 }
                guard moved, failures < waits.count else { throw error }
                await rest(item, waits[failures])
                failures += 1
            }
        }
    }

    private func rest(_ item: SentDownload, _ wait: Duration) async {
        let pause = Task<Void, Never> { do { try await Task.sleep(for: wait) } catch {} }
        item.pause = pause
        await withTaskCancellationHandler { await pause.value } onCancel: { pause.cancel() }
        item.pause = nil
    }

    /// The same, from that computer over whichever connection it has then:
    /// the one on screen may be another by the time the file goes on.
    @discardableResult
    func start(name: String, route: String, on computer: String?, in app: AppModel) -> SentDownload {
        let id = computer ?? app.pairing?.id
        return start(key: Self.key(computer, route, in: app), name: name, route: route) { [weak app] in
            app?.backend(on: id == app?.pairing?.id ? nil : id)
        }
    }

    /// What came stays; `start` goes on from there.
    func pause(_ item: SentDownload) {
        guard item.phase == .running else { return }
        item.phase = .paused
        item.run?.cancel()
        keepAwake()
    }

    /// The app is on the screen again: what lost its connection while it was
    /// away goes on.
    func resume() {
        for item in items.values {
            if item.phase == .running {
                item.pause?.cancel()
            } else if item.phase == .failed, item.dropped, item.got > 0, item.startedAt > .now - 24 * 3600 {
                item.again?()
            }
        }
        keepAwake()
    }

    /// Asks the system for the half minute after the app is put away, while
    /// a file is on its way.
    private func keepAwake() {
        if running.isEmpty {
            guard held != .invalid else { return }
            UIApplication.shared.endBackgroundTask(held)
            held = .invalid
        } else if held == .invalid {
            held = UIApplication.shared.beginBackgroundTask(withName: "sent files") { [weak self] in
                MainActor.assumeIsolated {
                    guard let self, self.held != .invalid else { return }
                    UIApplication.shared.endBackgroundTask(self.held)
                    self.held = .invalid
                }
            }
        }
    }

    private struct Away: LocalizedError {
        var errorDescription: String? { String(localized: "Not connected to your computer.") }
    }

    /// Tells of the progress five times a second, not with every piece, and
    /// remembers whether anything came at all.
    private final class Meter: Sendable {
        private struct State {
            var base: Int64?
            var got: Int64 = 0
            var told: ContinuousClock.Instant?
        }

        private let state = OSAllocatedUnfairLock(initialState: State())

        func tells(_ got: Int64, _ total: Int64?) -> Bool {
            state.withLock { s in
                if s.base == nil { s.base = got }
                s.got = got
                let now = ContinuousClock.now
                if let told = s.told, got != total, told.duration(to: now) < .milliseconds(200) { return false }
                s.told = now
                return true
            }
        }

        /// The computer answered with the file; bytes of it came.
        var seen: (began: Bool, came: Bool, got: Int64) {
            state.withLock { s in (s.base != nil, s.got > (s.base ?? 0), s.got) }
        }
    }
}
