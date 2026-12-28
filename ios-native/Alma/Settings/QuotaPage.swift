// Quota left: what each subscription's login on the computer still has, as
// the foot of the desktop's sidebar shows it (quota_glance.go; X: @Karmiator,
// #236). The computer keeps the figures (GET /api/quotas) and asks the
// vendors again when told to (POST /api/quotas/refresh, at most every 20 s).
// Android's twin is settings/QuotaPage.kt.

import SwiftUI

/// One login's windows, as the computer lists it.
struct QuotaAccount: Identifiable, Equatable, Sendable {
    struct Window: Equatable, Sendable {
        let name: String
        /// Several windows that belong together ("Gemini", "Claude").
        let group: String
        /// Percent used, 0 to 100.
        let used: Double
        /// The vendor's own words in place of a share ("12 left").
        let text: String
        /// The vendor's own count beside the share ("7.48 / 50").
        let display: String
        let unlimited: Bool
        let resetsAt: Date?

        init?(_ j: JSONValue) {
            guard let name = j["name"]?.string, !name.isEmpty else { return nil }
            self.name = name
            group = j["group"]?.string ?? ""
            used = j["used"]?.double ?? 0
            text = j["text"]?.string ?? ""
            display = j["display"]?.string ?? ""
            unlimited = j["unlimited"]?.bool ?? false
            resetsAt = j["resetsAt"]?.string.flatMap(QuotaAccount.date)
        }

        /// Percent left; nil where the vendor gives no share.
        var left: Double? { text.isEmpty && !unlimited ? min(100, max(0, 100 - used)) : nil }

        /// A window of one model only ("7 days · Fable").
        var ofOneModel: Bool { name.contains(" · ") }
    }

    let id: String
    let provider: String
    let name: String
    /// What the person calls this login, else its account.
    let login: String
    let plan: String
    let balance: String
    /// When the figures are from, if not from now.
    let asOf: Date?
    /// Windows of a group side by side.
    let windows: [Window]

    init?(_ j: JSONValue) {
        guard let id = j["id"]?.string, !id.isEmpty else { return nil }
        self.id = id
        provider = j["provider"]?.string ?? ""
        name = j["name"]?.string ?? provider
        let label = j["label"]?.string ?? ""
        login = label.isEmpty ? j["account"]?.string ?? "" : label
        plan = j["plan"]?.string ?? ""
        balance = j["balance"]?.string ?? ""
        asOf = j["asOf"]?.string.flatMap(Self.date)
        windows = Self.byGroup((j["windows"]?.array ?? []).compactMap(Window.init))
    }

    static func date(_ iso: String) -> Date? {
        (try? Date.ISO8601FormatStyle(includingFractionalSeconds: true).parse(iso)) ?? (try? Date.ISO8601FormatStyle().parse(iso))
    }

    static func byGroup(_ all: [Window]) -> [Window] {
        var order: [String] = []
        for w in all where !order.contains(w.group) { order.append(w.group) }
        return order.count < 2 ? all : order.flatMap { g in all.filter { $0.group == g } }
    }

    /// Percent left for work: the tightest window's. One model's own window
    /// counts only where there is no other, and of several groups the one
    /// with the most left, since work can move there.
    var left: Double? {
        let shares = windows.filter { $0.left != nil }
        let whole = shares.filter { !$0.ofOneModel }
        let count = whole.isEmpty ? shares : whole
        return Dictionary(grouping: count, by: \.group).values.compactMap { $0.compactMap(\.left).min() }.max()
    }

    /// From here down a share stands out.
    static let low = 10.0
    static func isLow(_ left: Double) -> Bool { left.rounded() <= low }

    /// The agent the login is for, whichever way the computer names it.
    var vendor: String {
        switch provider.lowercased() {
        case "claude", "anthropic", "claude-subscription": "claude"
        case "codex", "openai", "chatgpt": "codex"
        case "agy", "agy-cli", "agy-tui", "antigravity": "agy"
        case "grok", "xai": "grok"
        case "opencode", "opencode-go", "opencode-zen": "opencode"
        case let other: other
        }
    }

    /// Claude's logins, Codex's, Antigravity's, then the others as they come,
    /// each vendor's together; an id once.
    static func sorted(_ list: [QuotaAccount]) -> [QuotaAccount] {
        var order = ["claude", "codex", "agy"]
        var seen = Set<String>()
        let list = list.filter { seen.insert($0.id).inserted }
        for a in list where !order.contains(a.vendor) { order.append(a.vendor) }
        return order.flatMap { v in list.filter { $0.vendor == v } }
    }
}

extension QuotaAccount.Window {
    /// The name in the phone's language: "5 hours", "7 days · Fable".
    var title: String {
        let parts = name.components(separatedBy: " · ")
        let head = switch parts[0] {
        case "5 hours": String(localized: "5-hour")
        case "7 days": String(localized: "7-day")
        case "Weekly": String(localized: "Weekly")
        case "Month", "Monthly": String(localized: "Monthly")
        default: parts[0]
        }
        return ([head] + parts.dropFirst()).joined(separator: " · ")
    }

    var figure: String {
        if !text.isEmpty { return text }
        if unlimited { return String(localized: "Unlimited") }
        if !display.isEmpty { return display }
        return (left ?? 0).rounded().formatted() + "%"
    }

    /// The hour within a day from now, else the day.
    func reset(now: Date = .now, locale: Locale = .current) -> String? {
        guard let resetsAt, resetsAt > now else { return nil }
        let day = resetsAt.timeIntervalSince(now) >= 24 * 3600
        var style = day ? Date.FormatStyle.dateTime.month(.abbreviated).day() : Date.FormatStyle.dateTime.hour().minute()
        style.locale = locale
        return String(localized: "resets \(resetsAt.formatted(style))")
    }
}

extension AlmaAPI {
    /// What the computer's logins have left. `refresh` has it ask the
    /// vendors now. `pending`: some are still being asked.
    func quotas(refresh: Bool = false) async throws -> (accounts: [QuotaAccount], pending: Bool) {
        let r = try check(refresh ? await backend.post("/api/quotas/refresh", json: [:]) : await backend.get("/api/quotas"))
        return (QuotaAccount.sorted((r.json?["accounts"]?.array ?? []).compactMap(QuotaAccount.init)), r.json?["pending"]?.bool ?? false)
    }
}

@MainActor @Observable
final class QuotaModel {
    enum State: Equatable { case loading, ready, old, failed(String) }

    private(set) var state = State.loading
    private(set) var accounts: [QuotaAccount] = []
    private(set) var pending = false
    @ObservationIgnored var every = Duration.seconds(2)
    /// The figures move slowly: once a minute while the page is open.
    @ObservationIgnored var rest = Duration.seconds(60)

    func load(_ api: AlmaAPI?, refresh: Bool = false) async {
        guard let api else { return }
        do {
            let r = try await api.quotas(refresh: refresh)
            if accounts != r.accounts { accounts = r.accounts }
            if pending != r.pending { pending = r.pending }
            if state != .ready { state = .ready }
        } catch {
            if error is CancellationError || Task.isCancelled { return }
            if let e = error as? APIError, e.status == 404 || e.status == 400 {
                state = .old
            } else if state != .ready { // the figures known stay
                state = .failed(error.localizedDescription)
            }
        }
    }

    /// Asks again until the page is left: soon while the computer still
    /// waits for a vendor.
    func follow(_ api: @MainActor () -> AlmaAPI?) async {
        while !Task.isCancelled {
            try? await Task.sleep(for: pending ? every : rest)
            if state != .old, !Task.isCancelled { await load(api()) }
        }
    }
}

/// Settings → Quota Left, and the agents list's More → Quota Left.
struct QuotaPage: View {
    /// The computer asked, by its scope; nil is the one connected to.
    var computer: String?
    @AppEnvironment private var app
    @State private var model = QuotaModel()

    private var api: AlmaAPI? { app.api(on: computer) }

    var body: some View {
        List {
            switch model.state {
            case .loading:
                HStack(spacing: SettingsGrid.inlineGapX) {
                    ProgressView().controlSize(.small)
                    Text("Loading…").foregroundStyle(Theme.Text.secondary)
                }
            case .old:
                Text("Update Alma on your computer to do this from here.").foregroundStyle(Theme.Text.secondary)
            case .failed(let why):
                Text(why).foregroundStyle(Theme.Text.secondary)
                Button("Try Again") { Task { await model.load(api) } }
            case .ready where model.accounts.isEmpty && model.pending:
                HStack(spacing: SettingsGrid.inlineGapX) {
                    ProgressView().controlSize(.small)
                    Text("Loading…").foregroundStyle(Theme.Text.secondary)
                }
            case .ready where model.accounts.isEmpty:
                Text("No subscriptions signed in on your computer").foregroundStyle(Theme.Text.secondary)
            case .ready:
                ForEach(model.accounts) { a in
                    Section { QuotaAccountRows(account: a) }
                }
            }
        }
        .listSectionSpacing(.compact)
        .navigationTitle("Quota Left")
        .navigationBarTitleDisplayMode(.inline)
        .task {
            await model.load(api)
            await model.follow { api }
        }
        .refreshable { await model.load(api, refresh: true) }
        .accessibilityIdentifier("quota.page")
    }
}

/// The page by itself, over the agents list.
struct QuotaSheet: View {
    var computer: String?
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            QuotaPage(computer: computer)
                .toolbar {
                    ToolbarItem(placement: .confirmationAction) { Button("Done") { dismiss() } }
                }
        }
    }
}

/// A login: who it is, then a line for each of its windows.
private struct QuotaAccountRows: View {
    let account: QuotaAccount

    private var who: String { [account.login, account.plan].filter { !$0.isEmpty }.joined(separator: " · ") }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: SettingsGrid.rowGapX) {
                icon.foregroundStyle(Theme.Text.primary).frame(width: SettingsGrid.iconWidth)
                VStack(alignment: .leading, spacing: SettingsGrid.subtitleGapY) {
                    Text(verbatim: account.name).foregroundStyle(Theme.Text.primary).lineLimit(1)
                    if !who.isEmpty {
                        Text(verbatim: who).font(.footnote).foregroundStyle(Theme.Text.secondary).lineLimit(1).truncationMode(.middle)
                    }
                }
                Spacer(minLength: SettingsGrid.trailingMinX)
                if !account.balance.isEmpty {
                    Text(verbatim: account.balance).font(.subheadline).monospacedDigit().foregroundStyle(Theme.Text.primary)
                }
            }
            .accessibilityElement(children: .combine)
            ForEach(Array(account.windows.enumerated()), id: \.offset) { i, w in
                VStack(alignment: .leading, spacing: 10) {
                    if !w.group.isEmpty, i == 0 || account.windows[i - 1].group != w.group {
                        Text(verbatim: w.group).font(.footnote).foregroundStyle(Theme.Text.secondary)
                    }
                    QuotaWindowLine(window: w)
                }
            }
            if let asOf = account.asOf {
                Text("as of \(asOf.formatted(date: .omitted, time: .shortened))").font(.footnote).foregroundStyle(Theme.Text.secondary)
            }
        }
        .padding(.vertical, 6)
        .accessibilityIdentifier("quota.\(account.id)")
    }

    @ViewBuilder private var icon: some View {
        if AgentKind(rawValue: account.vendor) != nil {
            AgentGlyph(agent: account.vendor, base: 20).accessibilityHidden(true)
        } else {
            Image(systemName: "sparkle").font(.system(size: 17)).accessibilityHidden(true)
        }
    }
}

private struct QuotaWindowLine: View {
    let window: QuotaAccount.Window
    @Environment(\.locale) private var locale

    private var low: Bool { window.left.map(QuotaAccount.isLow) ?? false }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(verbatim: window.title).foregroundStyle(Theme.Text.primary).lineLimit(1)
                if let reset = window.reset(locale: locale) {
                    Text(verbatim: reset).font(.footnote).foregroundStyle(Theme.Text.secondary).lineLimit(1)
                }
                Spacer(minLength: 8)
                if low {
                    Image(systemName: "exclamationmark.circle").font(.footnote).foregroundStyle(Theme.Status.failed)
                        .accessibilityLabel((window.left ?? 0).rounded() <= 0 ? "Used up" : "Running low")
                }
                Text(verbatim: window.figure).monospacedDigit().lineLimit(1)
                    .foregroundStyle(low ? Theme.Status.failed : Theme.Text.primary)
                    .layoutPriority(1)
            }
            .font(.subheadline)
            if let left = window.left {
                Capsule().fill(Theme.Palette.line2)
                    .overlay(alignment: .leading) {
                        GeometryReader { g in
                            Capsule().fill(low ? Theme.Status.failed : Theme.Text.primary)
                                .frame(width: left <= 0 ? 0 : max(4, g.size.width * left / 100))
                        }
                    }
                    .frame(height: 4)
                    .accessibilityHidden(true)
            }
        }
        .accessibilityElement(children: .combine)
    }
}
