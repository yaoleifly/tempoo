// Usage: the tokens Alma's chats spent on the computer and what they cost at
// list prices, as the desktop's Settings → Usage counts them
// (GET /api/usage/stats; X: @Karmiator). Coding agents' own sessions aren't
// in these records. Android's twin is settings/UsagePage.kt.

import SwiftUI

enum UsagePeriod: String, CaseIterable, Identifiable {
    case day, week, month, year, all

    var id: String { rawValue }

    var title: String {
        switch self {
        case .day: String(localized: "Today")
        case .week: String(localized: "7 Days")
        case .month: String(localized: "Month")
        case .year: String(localized: "Year")
        case .all: String(localized: "All")
        }
    }
}

/// What the chart shows, and what the lists are sorted by.
enum UsageMetric { case cost, tokens }

struct UsageStats: Equatable, Sendable {
    /// Where a cost of nothing comes from.
    enum Pricing: String { case priced, included, unknown }

    /// A provider or a model.
    struct Share: Identifiable, Equatable, Sendable {
        let id: String
        let name: String
        /// The model's provider, for a model.
        let from: String
        let tokens: Double
        let cost: Double
        let pricing: Pricing
    }

    /// A day, or a month of days ("2026-12").
    struct Bar: Identifiable, Equatable, Sendable {
        let id: String
        var tokens: Double = 0
        var cost: Double = 0
    }

    var cost = 0.0
    var tokens = 0.0
    var input = 0.0
    var output = 0.0
    var cacheRead = 0.0
    var cacheWrite = 0.0
    var messages = 0.0
    var unpriced = 0
    /// The computer still reads the price list: its costs are all nothing.
    var pricesPending = false
    var providers: [Share] = []
    var models: [Share] = []
    var days: [Bar] = []

    var isEmpty: Bool { tokens == 0 && messages == 0 }

    init?(_ j: JSONValue?) {
        guard let s = j?["summary"] else { return nil }
        func n(_ v: JSONValue?, _ k: String) -> Double { v?[k]?.double ?? 0 }
        cost = n(s, "totalCost")
        tokens = n(s, "totalTokens")
        input = n(s, "totalInputTokens")
        output = n(s, "totalOutputTokens")
        cacheRead = n(s, "totalCachedTokens")
        cacheWrite = n(s, "totalCacheWriteTokens")
        messages = n(s, "messageCount")
        unpriced = Int(n(s, "unknownPricingModelCount"))
        pricesPending = j?["pricingReady"]?.bool == false
        func pricing(_ v: JSONValue) -> Pricing { v["pricingStatus"]?.string.flatMap(Pricing.init) ?? .priced }
        providers = (j?["byProvider"]?.array ?? []).map { v in
            let id = v["providerId"]?.string ?? ""
            return Share(id: id, name: v["providerName"]?.string ?? id, from: "", tokens: n(v, "totalTokens"), cost: n(v, "cost"), pricing: pricing(v))
        }
        models = (j?["byModel"]?.array ?? []).map { v in
            let id = v["modelId"]?.string ?? "", from = v["providerId"]?.string ?? ""
            return Share(id: from + ":" + id, name: id, from: v["providerName"]?.string ?? from, tokens: n(v, "totalTokens"), cost: n(v, "cost"), pricing: pricing(v))
        }
        days = (j?["byDate"]?.array ?? []).compactMap { v in
            v["date"]?.string.map { Bar(id: String($0.prefix(10)), tokens: n(v, "totalTokens"), cost: n(v, "cost")) }
        }
    }

    // Days are named by the computer's calendar; between names, count in
    // one without daylight saving.
    static let calendar: Calendar = {
        var c = Calendar(identifier: .gregorian)
        c.timeZone = .gmt
        return c
    }()

    static func date(_ id: String) -> Date? {
        let p = id.split(separator: "-").compactMap { Int($0) }
        guard p.count >= 2 else { return nil }
        return calendar.date(from: DateComponents(year: p[0], month: p[1], day: p.count > 2 ? p[2] : 1))
    }

    private static func id(_ d: Date, month: Bool) -> String {
        let c = calendar.dateComponents([.year, .month, .day], from: d)
        let ym = String(format: "%04d-%02d", c.year ?? 0, c.month ?? 0)
        return month ? ym : ym + String(format: "-%02d", c.day ?? 0)
    }

    /// The chart's bars, one with nothing for a day without use: days for a
    /// week and a month, months for longer. None for a single day.
    /// `today` is the day on the phone.
    func bars(_ period: UsagePeriod, today: String) -> [Bar] {
        guard period != .day, let now = Self.date(today) else { return [] }
        let monthly = period == .year || period == .all
        var sums: [String: Bar] = [:]
        for d in days {
            let key = monthly ? String(d.id.prefix(7)) : d.id
            sums[key, default: Bar(id: key)].tokens += d.tokens
            sums[key]?.cost += d.cost
        }
        let used = sums.keys.compactMap(Self.date)
        var from: Date
        switch period {
        case .week: from = Self.calendar.date(byAdding: .day, value: -7, to: now) ?? now
        case .month: from = Self.date(String(today.prefix(7))) ?? now
        case .year: from = Self.date(String(today.prefix(4)) + "-01") ?? now
        default: from = used.min() ?? now
        }
        // The computer may be a day ahead of the phone, or behind it.
        from = min(from, used.min() ?? from)
        let to = max(now, used.max() ?? now)
        var out: [Bar] = []
        while from <= to, out.count < 1200 {
            let key = Self.id(from, month: monthly)
            out.append(sums[key] ?? Bar(id: key))
            guard let next = Self.calendar.date(byAdding: monthly ? .month : .day, value: 1, to: from) else { break }
            from = next
        }
        return out
    }

    static func today(_ now: Date = .now) -> String {
        let c = Calendar(identifier: .gregorian).dateComponents([.year, .month, .day], from: now)
        return String(format: "%04d-%02d-%02d", c.year ?? 0, c.month ?? 0, c.day ?? 0)
    }

    static func sorted(_ list: [Share], by metric: UsageMetric) -> [Share] {
        list.sorted { a, b in
            let x = metric == .cost ? (a.cost, a.tokens) : (a.tokens, a.cost)
            let y = metric == .cost ? (b.cost, b.tokens) : (b.tokens, b.cost)
            return x != y ? x > y : a.id < b.id
        }
    }

    static func tokens(_ n: Double) -> String {
        switch n {
        case 1e9...: String(format: "%.2fB", n / 1e9)
        case 1e6...: String(format: "%.2fM", n / 1e6)
        case 1e3...: String(format: "%.1fK", n / 1e3)
        default: String(Int(n))
        }
    }

    static func money(_ n: Double) -> String {
        if n <= 0 { return "$0" }
        if n < 0.01 { return "<$0.01" }
        return "$" + n.formatted(.number.precision(.fractionLength(2)).locale(Locale(identifier: "en_US")))
    }
}

extension AlmaAPI {
    func usage(_ period: UsagePeriod) async throws -> UsageStats {
        let r = try check(await backend.get("/api/usage/stats?period=" + period.rawValue))
        guard let s = UsageStats(r.json) else { throw APIError(status: 404, message: "") }
        return s
    }
}

@MainActor @Observable
final class UsageModel {
    enum State: Equatable { case loading, ready, old, failed(String) }

    private(set) var state = State.loading
    /// The figures shown: the last ones read, until the period's are here.
    private(set) var stats: UsageStats?
    /// Whose figures `stats` are.
    private(set) var shown: UsagePeriod?
    @ObservationIgnored private var known: [UsagePeriod: UsageStats] = [:]
    @ObservationIgnored private var asked = 0
    @ObservationIgnored var every = Duration.seconds(2)

    /// Reads a period, again while the computer's prices aren't there yet.
    func load(_ period: UsagePeriod, _ api: AlmaAPI?) async {
        guard let api else { return }
        asked += 1
        let n = asked
        if let s = known[period] { take(s, period) }
        for _ in 0 ..< 10 {
            do {
                let s = try await api.usage(period)
                guard n == asked, !Task.isCancelled else { return }
                known[period] = s
                take(s, period)
                guard s.pricesPending else { return }
                try await Task.sleep(for: every)
                guard n == asked else { return }
            } catch {
                if error is CancellationError || Task.isCancelled || n != asked { return }
                if let e = error as? APIError, e.status == 404 || e.status == 400 {
                    state = .old
                } else if shown != period {
                    state = .failed(error.localizedDescription)
                }
                return
            }
        }
    }

    private func take(_ s: UsageStats, _ period: UsagePeriod) {
        if stats != s { stats = s }
        if shown != period { shown = period }
        if state != .ready { state = .ready }
    }
}

/// Settings → Usage.
struct UsagePage: View {
    @AppEnvironment private var app
    @State private var model = UsageModel()
    @State private var period = UsagePeriod.month
    @State private var metric: UsageMetric?
    @State private var picked: String?
    @State private var allModels = false

    /// Rows of the models' list before Show All.
    private static let few = 8

    var body: some View {
        List {
            Section {
                Picker("Period", selection: $period) {
                    ForEach(UsagePeriod.allCases) { Text(verbatim: $0.title).tag($0) }
                }
                .pickerStyle(.segmented)
                .labelsHidden()
                .listRowBackground(Color.clear)
                .listRowInsets(EdgeInsets())
                .accessibilityIdentifier("usage.period")
            }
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
                Button("Try again") { Task { await model.load(period, app.api) } }
            case .ready:
                if let s = model.stats {
                    if s.isEmpty {
                        Text("No usage yet").foregroundStyle(Theme.Text.secondary)
                    } else {
                        figures(s)
                    }
                }
            }
        }
        .listSectionSpacing(.compact)
        .navigationTitle("Usage")
        .navigationBarTitleDisplayMode(.inline)
        .task(id: period) {
            picked = nil
            await model.load(period, app.api)
        }
        .refreshable { await model.load(period, app.api) }
    }

    @ViewBuilder private func figures(_ s: UsageStats) -> some View {
        // Someone on subscriptions alone has no cost to look at.
        let metric = metric ?? (s.cost > 0 || s.pricesPending ? .cost : .tokens)
        let bars = s.bars(model.shown ?? period, today: UsageStats.today())
        let bar = bars.first { $0.id == picked }
        Section {
            VStack(alignment: .leading, spacing: 18) {
                HStack(alignment: .top, spacing: SettingsGrid.rowGapX) {
                    total(.cost, bar == nil ? String(localized: "Estimated cost") : String(localized: "Cost"), bar,
                          s.pricesPending ? "–" : UsageStats.money(bar?.cost ?? s.cost), on: metric == .cost)
                    total(.tokens, String(localized: "Tokens"), bar, UsageStats.tokens(bar?.tokens ?? s.tokens), on: metric == .tokens)
                }
                if bars.count > 1 { UsageBars(bars: bars, metric: metric, picked: $picked) }
            }
            .padding(.vertical, 6)
            VStack(spacing: 12) {
                line("Input", s.input)
                line("Output", s.output)
                if s.cacheRead > 0 { line("Cache read", s.cacheRead) }
                if s.cacheWrite > 0 { line("Cache write", s.cacheWrite) }
                LabeledContent("Messages") { Text(verbatim: Int(s.messages).formatted()).monospacedDigit() }
            }
            .font(.subheadline)
            .padding(.vertical, 4)
        }
        .opacity(model.shown == period ? 1 : 0.5)
        if !s.providers.isEmpty {
            Section("By provider") {
                ForEach(UsageStats.sorted(s.providers, by: metric)) { UsageShareRow(share: $0, metric: metric, pending: s.pricesPending) }
            }
        }
        if !s.models.isEmpty {
            let models = UsageStats.sorted(s.models, by: metric)
            Section {
                ForEach(allModels ? models : Array(models.prefix(Self.few))) { UsageShareRow(share: $0, metric: metric, pending: s.pricesPending) }
                if !allModels, models.count > Self.few {
                    Button("Show all \(models.count)") { allModels = true }
                }
            } header: {
                Text("By model")
            } footer: {
                Text("Costs are estimated from list prices. Coding agents' own sessions aren't included.")
            }
        }
    }

    /// A headline figure; tapping it puts it in the chart.
    private func total(_ m: UsageMetric, _ title: String, _ bar: UsageStats.Bar?, _ value: String, on: Bool) -> some View {
        Button {
            guard !on else { return }
            Haptics.selection()
            metric = m
        } label: {
            VStack(alignment: .leading, spacing: 4) {
                Text(verbatim: bar.map { title + " · " + UsageBars.label($0.id) } ?? title)
                    .font(.footnote).foregroundStyle(Theme.Text.secondary).lineLimit(1)
                Text(verbatim: value)
                    .font(.system(size: 26, weight: .medium)).monospacedDigit()
                    .foregroundStyle(on ? Theme.Text.primary : Theme.Text.secondary)
                    .lineLimit(1).minimumScaleFactor(0.6)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(on ? .isSelected : [])
    }

    private func line(_ title: LocalizedStringKey, _ n: Double) -> some View {
        LabeledContent(title) { Text(verbatim: UsageStats.tokens(n)).monospacedDigit() }
    }
}

/// A provider or a model: its name, and both figures with the chosen one first.
private struct UsageShareRow: View {
    let share: UsageStats.Share
    let metric: UsageMetric
    /// The prices aren't read yet.
    let pending: Bool

    private var cost: String {
        if pending { return "–" }
        if share.cost > 0 { return UsageStats.money(share.cost) }
        return switch share.pricing {
        case .priced: UsageStats.money(0)
        case .included: String(localized: "Included")
        case .unknown: String(localized: "No price")
        }
    }

    var body: some View {
        let tokens = UsageStats.tokens(share.tokens)
        HStack(alignment: .firstTextBaseline, spacing: SettingsGrid.trailingMinX) {
            VStack(alignment: .leading, spacing: SettingsGrid.subtitleGapY) {
                Text(verbatim: share.name).foregroundStyle(Theme.Text.primary).lineLimit(1).truncationMode(.middle)
                if !share.from.isEmpty {
                    Text(verbatim: share.from).font(.footnote).foregroundStyle(Theme.Text.secondary).lineLimit(1)
                }
            }
            Spacer(minLength: SettingsGrid.trailingMinX)
            VStack(alignment: .trailing, spacing: SettingsGrid.subtitleGapY) {
                Text(verbatim: metric == .cost ? cost : tokens).foregroundStyle(Theme.Text.primary)
                Text(verbatim: metric == .cost ? tokens : cost).font(.footnote).foregroundStyle(Theme.Text.secondary)
            }
            .monospacedDigit().lineLimit(1).layoutPriority(1)
        }
        .accessibilityElement(children: .combine)
    }
}

/// One bar a day (or a month) in one ink. A tap picks a bar and lets it go;
/// a held finger reads along them.
struct UsageBars: View {
    let bars: [UsageStats.Bar]
    let metric: UsageMetric
    @Binding var picked: String?
    private static let height: CGFloat = 112

    private func value(_ b: UsageStats.Bar) -> Double { metric == .cost ? b.cost : b.tokens }
    private func text(_ n: Double) -> String { metric == .cost ? UsageStats.money(n) : UsageStats.tokens(n) }

    /// "Dec 14", or "Dec 2026" for a month.
    static func label(_ id: String) -> String {
        guard let d = UsageStats.date(id) else { return id }
        var style = id.count > 7 ? Date.FormatStyle.dateTime.month(.abbreviated).day() : Date.FormatStyle.dateTime.year().month(.abbreviated)
        style.timeZone = .gmt
        return d.formatted(style)
    }

    var body: some View {
        let top = bars.map(value).max() ?? 0
        VStack(spacing: 4) {
            HStack {
                Spacer()
                Text(verbatim: text(top)).font(.caption2).monospacedDigit().foregroundStyle(Theme.Text.secondary)
            }
            .accessibilityHidden(true)
            GeometryReader { g in
                let slot = g.size.width / CGFloat(max(1, bars.count))
                let gap = min(2, slot * 0.3)
                HStack(alignment: .bottom, spacing: 0) {
                    ForEach(bars) { b in
                        let v = value(b), w = min(24, slot - gap)
                        UnevenRoundedRectangle(topLeadingRadius: min(4, w / 2), topTrailingRadius: min(4, w / 2))
                            .fill(b.id == picked ? Theme.Text.primary : Theme.Palette.control)
                            .opacity(picked == nil || b.id == picked ? 1 : 0.4)
                            .frame(width: w, height: v > 0 && top > 0 ? max(2, Self.height * v / top) : 0)
                            .frame(width: slot, height: Self.height, alignment: .bottom)
                            .accessibilityElement()
                            .accessibilityLabel(Self.label(b.id))
                            .accessibilityValue(text(v))
                    }
                }
                .contentShape(.rect)
                .onTapGesture { p in
                    let id = bar(at: p.x, slot)
                    pick(id == picked ? nil : id)
                }
                .gesture(LongPressGesture(minimumDuration: 0.2).sequenced(before: DragGesture(minimumDistance: 0))
                    .onChanged { if case .second(true, let drag?) = $0 { pick(bar(at: drag.location.x, slot)) } })
            }
            .frame(height: Self.height)
            .overlay(alignment: .top) { Theme.Palette.line2.frame(height: 0.5) }
            .overlay(alignment: .bottom) { Theme.Palette.border.frame(height: 0.5) }
            HStack {
                Text(verbatim: bars.first.map { Self.label($0.id) } ?? "")
                Spacer()
                Text(verbatim: bars.last.map { Self.label($0.id) } ?? "")
            }
            .font(.caption2).foregroundStyle(Theme.Text.secondary)
            .accessibilityHidden(true)
        }
    }

    private func bar(at x: CGFloat, _ slot: CGFloat) -> String {
        bars[min(bars.count - 1, max(0, Int(x / slot)))].id
    }

    private func pick(_ id: String?) {
        guard id != picked else { return }
        Haptics.selection()
        picked = id
    }
}
