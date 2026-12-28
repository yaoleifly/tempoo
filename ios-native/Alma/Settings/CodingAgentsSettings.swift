// The computer's coding agents: which are installed, their versions, and
// installing or updating them from the phone (Discord: jjb). The computer
// looks the versions up and runs each CLI's own update command
// (GET /api/herdr/agents/versions, POST …/update), as desktop's Settings →
// General does; Android's twin is settings/CodingAgentsSettings.kt.

import SwiftUI

/// One agent as the computer lists it.
struct CodingAgent: Identifiable, Equatable, Sendable {
    let kind: String
    let name: String
    let installed: Bool
    let installable: Bool
    let version: String
    let latest: String
    /// Whether `latest` is newer than `version`.
    let update: Bool
    /// "", "queued", "installing", "updating" or "failed".
    var phase: String
    /// A download's part done, 0…1.
    let progress: Double?
    var error: String
    var code: String

    var id: String { kind }
    var busy: Bool { phase == "queued" || phase == "installing" || phase == "updating" }
    var failed: Bool { phase == "failed" }

    init?(_ j: JSONValue) {
        guard let kind = j["kind"]?.string, !kind.isEmpty else { return nil }
        self.kind = kind
        name = AgentKind(rawValue: kind)?.title ?? j["name"]?.string ?? kind
        installed = j["installed"]?.bool ?? false
        installable = j["installable"]?.bool ?? false
        version = j["version"]?.string ?? ""
        latest = j["latest"]?.string ?? ""
        update = j["update"]?.bool ?? false
        phase = j["phase"]?.string ?? ""
        progress = j["progress"]?.double
        error = j["error"]?.string ?? ""
        code = j["code"]?.string ?? ""
    }

    /// What it runs, and what it can be updated to.
    var versionText: String {
        update && !version.isEmpty && !latest.isEmpty ? "\(version) → \(latest)" : version
    }

    /// Why it failed and what to do about it, in desktop's words.
    var failure: (title: String, hint: String) {
        switch code {
        case "network":
            (String(localized: "Couldn't reach the download server"), String(localized: "Check the computer's internet connection or proxy, then try again."))
        case "region":
            (String(localized: "\(name) isn't available in your region"), String(localized: "Its download was refused where the computer is."))
        case "checksum":
            (String(localized: "The download was damaged"), String(localized: "This usually passes. Try again."))
        case "disk":
            (String(localized: "Not enough disk space"), String(localized: "Free up some space on the computer, then try again."))
        case "permission":
            (String(localized: "Alma couldn't write the files"), String(localized: "A folder on the computer isn't writable."))
        case "timeout":
            (String(localized: "It took too long"), String(localized: "The connection may be slow. Try again."))
        case "unsupported":
            (String(localized: "This computer isn't supported yet"), "")
        case "needs":
            (String(localized: "Something the installer needs is missing"), error)
        default:
            (String(localized: "Something went wrong"), error)
        }
    }

    /// Those there first, then those that can be installed, each in the
    /// order of the app's agent menus.
    static func sorted(_ list: [CodingAgent]) -> [CodingAgent] {
        let order = Dictionary(uniqueKeysWithValues: AgentKind.allCases.enumerated().map { ($1.rawValue, $0) })
        return list.filter { $0.installed || $0.installable || $0.busy || $0.failed }
            .sorted { (order[$0.kind] ?? .max, $0.kind) < (order[$1.kind] ?? .max, $1.kind) }
    }
}

extension AlmaAPI {
    /// The computer's coding agents. `fresh`: looks for new versions now.
    func codingAgents(fresh: Bool = false) async throws -> [CodingAgent] {
        Self.codingAgents(try check(await backend.get("/api/herdr/agents/versions" + (fresh ? "?fresh=1" : ""))))
    }

    /// Updates `kinds`, or installs the ones that aren't there. Answers at
    /// once with the list as it starts.
    func updateCodingAgents(_ kinds: [String]) async throws -> [CodingAgent] {
        Self.codingAgents(try check(await backend.post("/api/herdr/agents/update", json: ["kinds": .array(kinds.map { .string($0) })])))
    }

    private static func codingAgents(_ r: HTTPResponse) -> [CodingAgent] {
        CodingAgent.sorted((r.json?["agents"]?.array ?? []).compactMap(CodingAgent.init))
    }
}

/// The page's list, asked for again while something is under way.
@MainActor @Observable
final class CodingAgentsModel {
    enum State: Equatable { case loading, ready, old, failed(String) }

    private(set) var state = State.loading
    private(set) var agents: [CodingAgent] = []
    /// A question that couldn't be asked, said under the list.
    private(set) var problem: String?
    /// Counts the questions; an answer to one asked before the last update
    /// was sent is out of date.
    @ObservationIgnored private var asked = 0
    @ObservationIgnored private var floor = 0
    @ObservationIgnored var every = Duration.milliseconds(1500)

    var busy: Bool { agents.contains(where: \.busy) }
    var outdated: [CodingAgent] { agents.filter { $0.installed && $0.update && !$0.busy } }

    func load(_ api: AlmaAPI?, fresh: Bool = false) async {
        guard let api else { return }
        asked += 1
        let n = asked
        do {
            take(try await api.codingAgents(fresh: fresh), asked: n)
        } catch {
            fail(error)
        }
    }

    func update(_ kinds: [String], _ api: AlmaAPI?) async {
        guard let api, !kinds.isEmpty else { return }
        // Seen at once: the answer comes a moment later.
        let before = agents
        for i in agents.indices where kinds.contains(agents[i].kind) && !agents[i].busy {
            agents[i].phase = "queued"
            agents[i].error = ""
            agents[i].code = ""
        }
        asked += 1
        floor = asked
        let n = asked
        do {
            take(try await api.updateCodingAgents(kinds), asked: n)
        } catch {
            if n == floor { agents = before }
            fail(error)
        }
    }

    /// Asks again while something is under way, until the page is left.
    func follow(_ api: @MainActor () -> AlmaAPI?) async {
        while !Task.isCancelled {
            try? await Task.sleep(for: every)
            if busy, !Task.isCancelled { await load(api()) }
        }
    }

    private func take(_ list: [CodingAgent], asked n: Int) {
        guard n >= floor else { return }
        if agents != list { agents = list }
        if state != .ready { state = .ready }
        if problem != nil { problem = nil }
    }

    private func fail(_ error: Error) {
        if error is CancellationError || Task.isCancelled { return }
        // An Alma from before this page, or a server with no agents of its own.
        if let e = error as? APIError, e.status == 404 || e.status == 400 {
            state = .old
        } else if state == .ready {
            problem = error.localizedDescription
        } else {
            state = .failed(error.localizedDescription)
        }
    }
}

struct CodingAgentsSettings: View {
    @AppEnvironment private var app
    @State private var model = CodingAgentsModel()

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
                Button("Try Again") { Task { await model.load(app.api) } }
            case .ready:
                let there = model.agents.filter(\.installed)
                let others = model.agents.filter { !$0.installed }
                if !there.isEmpty {
                    Section { ForEach(there) { row($0) } }
                }
                if !others.isEmpty {
                    Section("Not Installed") { ForEach(others) { row($0) } }
                }
                if let problem = model.problem {
                    Text(problem).font(.footnote).foregroundStyle(Theme.Text.destructive)
                }
            }
        }
        .navigationTitle("Coding Agents")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            if model.outdated.count > 1 {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("Update All") { update(model.outdated.map(\.kind)) }
                        .accessibilityIdentifier("agents.updateAll")
                }
            }
        }
        .task {
            await model.load(app.api)
            await model.follow { app.api }
        }
        .refreshable { await model.load(app.api, fresh: true) }
    }

    private func row(_ a: CodingAgent) -> some View {
        CodingAgentRow(agent: a) { update([a.kind]) }
    }

    private func update(_ kinds: [String]) {
        Haptics.selection()
        Task { await model.update(kinds, app.api) }
    }
}

private struct CodingAgentRow: View {
    let agent: CodingAgent
    let act: () -> Void

    var body: some View {
        HStack(spacing: SettingsGrid.rowGapX) {
            AgentGlyph(agent: agent.kind, base: 20)
                .foregroundStyle(agent.installed ? Theme.Text.primary : Theme.Text.secondary)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: agent.name)
                if agent.failed {
                    let f = agent.failure
                    Text(f.title).font(.footnote).foregroundStyle(Theme.Text.destructive)
                    if !f.hint.isEmpty {
                        Text(f.hint).font(.footnote).foregroundStyle(Theme.Text.secondary).lineLimit(4)
                    }
                } else if !agent.versionText.isEmpty {
                    Text(verbatim: agent.versionText)
                        .font(.footnote.monospacedDigit())
                        .foregroundStyle(Theme.Text.secondary)
                }
            }
            Spacer(minLength: SettingsGrid.trailingMinX)
            trailing
        }
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("agents.\(agent.kind)")
    }

    @ViewBuilder private var trailing: some View {
        if agent.busy {
            HStack(spacing: SettingsGrid.inlineGapX) {
                Text(phaseText).font(.footnote.monospacedDigit()).foregroundStyle(Theme.Text.secondary)
                if agent.phase != "queued" { ProgressView().controlSize(.small) }
            }
        } else if agent.failed {
            action("Try Again")
        } else if !agent.installed {
            action("Install")
        } else if agent.update {
            action("Update")
        }
    }

    private var phaseText: String {
        switch agent.phase {
        case "queued": String(localized: "Waiting")
        case "installing":
            if let p = agent.progress, p > 0, p < 1 { p.formatted(.percent.precision(.fractionLength(0))) } else { String(localized: "Installing") }
        default: String(localized: "Updating")
        }
    }

    private func action(_ title: LocalizedStringKey) -> some View {
        Button(title, action: act)
            .font(.footnote.weight(.semibold))
            .buttonStyle(.bordered)
            .buttonBorderShape(.capsule)
            .controlSize(.small)
            .tint(Theme.Text.primary)
            .fixedSize()
    }
}
