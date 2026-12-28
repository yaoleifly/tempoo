// The app is back on screen and its relay link may be long dead: a sleeping
// phone's socket ends without a word. Proving that takes seconds of silence,
// and only then did a new dial start, so every return to the app cost the
// whole wait plus the whole dial (X: ZhiLinBu). Here the new dial starts
// beside the check, and whichever is ready first is the tunnel.
// Mirrored by Android's `ResumeRace.kt`.

import Foundation

/// What the app came back to, see `ResumeRace.run`.
enum ResumeOutcome<T: Sendable>: Sendable {
    /// The old link answered: nothing changes.
    case alive
    /// A new link was ready before the old one answered.
    case fresh(T)
    /// The old link is dead. A dial that began is still on its way.
    case dead(String)
}

extension ResumeOutcome: Equatable where T: Equatable {}

enum ResumeRace {
    /// A living link answers well within this, and no dial is started.
    static let headStart: Duration = .milliseconds(1500)
    /// Away for longer than this, the old link is more likely dead than
    /// not: the dial starts at once.
    static let longAway: Duration = .seconds(30)

    static func headStart(away: Duration) -> Duration { away >= longAway ? .zero : headStart }

    private enum Event<T: Sendable>: Sendable {
        case proved(String?)
        case waited
        case dialed(T?)
    }

    /// `prove` answers nil when the old link is alive, else why it is dead.
    /// `dial` starts a new link; it is the caller's to use or to give up,
    /// also after this returned. Nil when the caller was cancelled.
    static func run<T: Sendable>(
        headStart: Duration,
        prove: @escaping @Sendable () async -> String?,
        dial: @escaping @Sendable () async -> Task<T, Error>
    ) async -> ResumeOutcome<T>? {
        let (events, out) = AsyncStream.makeStream(of: Event<T>.self)
        let proof = Task { out.yield(.proved(await prove())) }
        let wait = Task {
            if headStart > .zero { try? await Task.sleep(for: headStart) }
            out.yield(.waited)
        }
        defer {
            proof.cancel()
            wait.cancel()
            out.finish()
        }
        for await event in events {
            switch event {
            case .proved(nil): return .alive
            case .proved(let why?): return .dead(why)
            case .waited:
                let started = await dial()
                Task { out.yield(.dialed(try? await started.value)) }
            case .dialed(let link?): return .fresh(link)
            // The dial failed: the old link is all there is left to wait for.
            case .dialed(nil): continue
            }
        }
        return nil
    }
}
