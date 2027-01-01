// The computer's own sign-in to the relay, as the phone sees it. It runs out
// (or is refused) without a word at home, where the phone reaches the
// computer directly, and away from home nothing connects: told here while
// there is still time, and named instead of the network once it is too late
// (postmortem 790).

import SwiftUI

struct RelaySignIn: Sendable, Equatable {
    /// none (Remote Access is off), ok, renewing, expiring, expired, refused.
    var state: String
    var expiresAt: Date?
    /// Why it was refused: "relay_key" is a self-hosted relay's own key.
    var reason: String?
    /// Only the user can put it right, at the computer.
    var needsSignIn: Bool
    /// Learnt from the relay's answer: the computer was away, or too old
    /// to say so itself.
    var fromRelay = false

    init(state: String, expiresAt: Date? = nil, reason: String? = nil, needsSignIn: Bool, fromRelay: Bool = false) {
        self.state = state
        self.expiresAt = expiresAt
        self.reason = reason
        self.needsSignIn = needsSignIn
        self.fromRelay = fromRelay
    }

    init?(_ json: JSONValue?) {
        guard let state = json?["state"]?.string else { return nil }
        self.init(
            state: state,
            expiresAt: json?["expiresAt"]?.double.map { Date(timeIntervalSince1970: $0 / 1000) },
            reason: json?["reason"]?.string,
            needsSignIn: json?["needsSignIn"]?.bool == true)
    }

    /// What the relay's answer says when it turned the computer away.
    static let expiredAtRelay = RelaySignIn(state: "expired", needsSignIn: true, fromRelay: true)

    /// Still accepted for now.
    var isAhead: Bool { state == "expiring" }

    /// What is known once the relay has been asked for the computer, and
    /// whether the sign-in is what keeps the phone out. `presence` nil: the
    /// relay wasn't reached, so it may well be the network.
    static func settle(_ known: RelaySignIn?, presence: PairingPresence?, expired: Bool) -> (known: RelaySignIn?, blocks: Bool) {
        if expired {
            if let known, known.needsSignIn, !known.isAhead { return (known, true) }
            return (.expiredAtRelay, true)
        }
        switch presence {
        // The relay has the computer: whatever was wrong is over.
        case .online?: return (known?.needsSignIn == true && known?.isAhead == false ? nil : known, false)
        case .offline?:
            if known?.fromRelay == true { return (nil, false) }
            return (known, known?.needsSignIn == true && known?.isAhead == false)
        case nil: return (known, false)
        }
    }

    private var isKey: Bool { reason == "relay_key" }

    var title: String {
        if isAhead { return String(localized: "The computer's Remote Access sign-in runs out soon") }
        if state == "expired" { return String(localized: "The computer's Remote Access sign-in has expired") }
        if isKey { return String(localized: "The relay refused the computer's access key") }
        return String(localized: "The relay refused the computer's sign-in")
    }

    /// Under the title while the phone still reaches the computer.
    var caption: String {
        if isAhead { return String(localized: "After that, this phone won't be able to connect away from your network. Sign in again on the computer: Settings → Remote Access.") }
        if isKey { return String(localized: "This phone won't be able to connect away from your network. Check the relay's access key on the computer: Settings → Remote Access.") }
        return String(localized: "This phone won't be able to connect away from your network. Sign in again on the computer: Settings → Remote Access.")
    }

    /// Under the title when the phone is out and can't connect.
    var downCaption: String {
        if isKey { return String(localized: "It isn't your network. Check the relay's access key on the computer: Settings → Remote Access.") }
        return String(localized: "It isn't your network. Sign in again on the computer: Settings → Remote Access.")
    }

    /// Why the phone is offline, where one sentence says it.
    var offlineReason: String {
        state == "expired" ? Self.expiredReason : title
    }

    static var expiredReason: String {
        String(localized: "The computer's Remote Access sign-in has expired. It isn't your network: sign in again on the computer, in Settings → Remote Access.")
    }

    #if DEBUG
    /// ALMA_DEV_RELAY_SIGNIN=expired|refused|key|expiring|away: the notice
    /// without a computer in that state (away: as seen from outside).
    static var dev: RelaySignIn? {
        switch ProcessInfo.processInfo.environment["ALMA_DEV_RELAY_SIGNIN"] {
        case "expired"?, "away"?: RelaySignIn(state: "expired", needsSignIn: true)
        case "refused"?: RelaySignIn(state: "refused", reason: "account_banned", needsSignIn: true)
        case "key"?: RelaySignIn(state: "refused", reason: "relay_key", needsSignIn: true)
        case "expiring"?: RelaySignIn(state: "expiring", needsSignIn: true)
        default: nil
        }
    }

    static var devAway: Bool { ProcessInfo.processInfo.environment["ALMA_DEV_RELAY_SIGNIN"] == "away" }
    #endif
}

/// The notice itself: what is wrong, and what to do about it.
struct RelaySignInCard: View {
    let title: String
    let caption: String

    private static let shape = RoundedRectangle(cornerRadius: 20, style: .continuous)

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(title)
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(Theme.Text.primary)
            Text(caption)
                .font(.footnote)
                .foregroundStyle(.secondary)
        }
        .multilineTextAlignment(.leading)
        .fixedSize(horizontal: false, vertical: true)
        .padding(.horizontal, 16)
        .padding(.vertical, 12)
        .frame(maxWidth: 420, alignment: .leading)
        // Text passing under it stays out of the words.
        .background(Theme.Surface.background.opacity(0.72), in: Self.shape)
        .floatingChrome(Self.shape, interactive: false)
        .shadow(color: Theme.shade(0.16), radius: 12, y: 4)
        .contentShape(Self.shape)
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isButton)
    }
}

/// Drops in under the status bar while the phone is connected, once a day
/// per computer: the time to put it right is before going out. A tap opens
/// Settings, where it stays; a swipe up puts it away.
struct RelaySignInNote: View {
    @AppEnvironment private var app
    @State private var shown: RelaySignIn?

    private static let seenKey = "relaySignInNoteSeen"

    private var due: RelaySignIn? {
        guard app.status == .online, let s = app.relaySignIn, s.needsSignIn else { return nil }
        return s
    }

    private var announce: String? {
        guard let p = app.pairing, let s = due else { return nil }
        return Self.key(computer: p.id, state: s.state, on: .now)
    }

    nonisolated static func key(computer: String, state: String, on day: Date) -> String {
        "\(computer)|\(state)|\(Int(Calendar.current.startOfDay(for: day).timeIntervalSince1970))"
    }

    var body: some View {
        ZStack {
            if let s = shown {
                RelaySignInCard(title: s.title, caption: s.caption)
                    .onTapGesture {
                        shown = nil
                        app.settingsOpen = true
                    }
                    .gesture(DragGesture(minimumDistance: 8).onEnded { g in
                        if g.translation.height < 0 { withAnimation(Motion.snappy) { shown = nil } }
                    })
                    .accessibilityIdentifier("relaySignIn.note")
                    .padding(.horizontal, TopChrome.noteSideMargin)
                    .padding(.top, 6)
                    .transition(.move(edge: .top).combined(with: .opacity))
            }
        }
        .animation(.spring(response: 0.4, dampingFraction: 0.9), value: shown)
        .task(id: announce) {
            #if DEBUG
            if let s = RelaySignIn.dev {
                if !RelaySignIn.devAway { shown = s }
                return
            }
            #endif
            guard let key = announce, let s = due else {
                shown = nil
                return
            }
            let seen = UserDefaults.standard.stringArray(forKey: Self.seenKey) ?? []
            guard !seen.contains(key) else { return }
            try? await Task.sleep(for: .seconds(1))
            guard !Task.isCancelled else { return }
            UserDefaults.standard.set(Array((seen + [key]).suffix(20)), forKey: Self.seenKey)
            shown = s
            Haptics.selection()
            try? await Task.sleep(for: .seconds(10))
            if !Task.isCancelled { shown = nil }
        }
    }
}

/// First under the computer's connection in Settings for as long as it lasts.
struct RelaySignInRow: View {
    @AppEnvironment private var app

    private var notice: RelaySignIn? {
        #if DEBUG
        if let s = RelaySignIn.dev { return s }
        #endif
        return app.relaySignIn?.needsSignIn == true ? app.relaySignIn : nil
    }

    var body: some View {
        if let s = notice {
            VStack(alignment: .leading, spacing: SettingsGrid.subtitleGapY) {
                Text(s.title).foregroundStyle(Theme.Status.waiting)
                Text(app.relaySignInBlocks ? s.downCaption : s.caption)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
            .accessibilityElement(children: .combine)
            .accessibilityIdentifier("settings.relaySignIn")
        }
    }
}
