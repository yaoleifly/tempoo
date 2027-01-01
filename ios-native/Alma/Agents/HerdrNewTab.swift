import SwiftUI

/// What a New Tab under way has to show: the workspace it is starting in,
/// and what went wrong. Its own object, for the button and the list may be
/// two columns apart (ThreadsView.listRaised).
@MainActor @Observable
final class HerdrNewTabState {
    /// The workspace a new tab is starting in.
    var starting: String?
    var startError: String?
    var worktreeError: String?
}

struct HerdrNewTabAlerts: ViewModifier {
    @Bindable var state: HerdrNewTabState

    func body(content: Content) -> some View {
        content
            .alert("Couldn't start the agent", isPresented: Binding(get: { state.startError != nil }, set: { if !$0 { state.startError = nil } })) {
                Button("OK", role: .cancel) {}
            } message: {
                Text(state.startError ?? "")
            }
            .alert("Couldn't change the worktree setting", isPresented: Binding(get: { state.worktreeError != nil }, set: { if !$0 { state.worktreeError = nil } })) {
                Button("OK", role: .cancel) {}
            } message: {
                Text(state.worktreeError ?? "")
            }
    }
}

/// herdr's New Tab menu, for the list's own button and the rail's.
@MainActor
struct HerdrNewTab {
    let app: AppModel
    /// Read again at the tap: a menu may have been made a while before.
    let fleet: () -> AgentFleet?
    let snapshot: HerdrSnapshot
    /// The one workspace the list shows; nil for all of them.
    let workspace: HerdrWorkspace?
    let state: HerdrNewTabState

    func items() -> [AttachMenuItem] {
        let fleet = fleet()
        guard let ws = workspace ?? (snapshot.workspaces.count == 1 ? snapshot.workspaces.first : nil) else {
            var rows = (fleet?.startable ?? AgentKind.allCases).map { agent in
                AttachMenuItem(title: agent.title, icon: agent.menuUIImage,
                               children: spaceItems(title: String(localized: "Start \(agent.title) in")) { start(agent, in: $0) })
            }
            if !rows.isEmpty { rows[0].groupTitle = String(localized: "New Tab") }
            rows.append(AttachMenuItem(title: String(localized: "Terminal"), image: "terminal", startsGroup: true,
                                       children: spaceItems(title: String(localized: "Open Terminal in")) { start(nil, in: $0) }))
            return rows
        }
        var rows = (fleet?.startable(in: ws.id) ?? AgentKind.allCases).map { agent in
            AttachMenuItem(title: agent.title, icon: agent.menuUIImage) { start(agent, in: ws) }
        }
        if !rows.isEmpty {
            rows[0].groupTitle = String(localized: "New Tab in \(ws.label)") + ((fleet?.machine(of: ws, in: snapshot) ?? ws.machine).map { " · \($0)" } ?? "")
        }
        rows.append(AttachMenuItem(title: String(localized: "Terminal"), image: "terminal", startsGroup: true) { start(nil, in: ws) })
        // In a git repository: each new chat in a worktree of its
        // own, remembered for the workspace by its computer.
        if ws.gitRepo {
            rows.append(AttachMenuItem(title: String(localized: "Worktree"), image: "arrow.triangle.branch", startsGroup: true, checked: ws.worktree.on) {
                setWorktree(ws, on: !ws.worktree.on)
            })
        }
        return rows
    }

    /// The spaces a new tab can go in: one section under the title, or with
    /// several computers listed, a section per computer under its name
    /// (an offline one's left out: nothing can start there).
    private func spaceItems(title: String, start: @escaping (HerdrWorkspace) -> Void) -> [AttachMenuItem] {
        let fleet = fleet()
        func section(_ title: String, _ spaces: [HerdrWorkspace], many: Bool) -> [AttachMenuItem] {
            spaces.enumerated().map { i, ws in
                AttachMenuItem(title: many ? ws.title : (fleet?.workspaceTitle(ws, in: snapshot) ?? ws.title), icon: MenuGlyph.folderImage,
                               startsGroup: i == 0, groupTitle: i == 0 ? title : nil) { start(ws) }
            }
        }
        guard let fleet, fleet.many else { return section(title, snapshot.workspaces, many: false) }
        return fleet.members.filter { $0.model.connected && $0.model.herdrOnline }.flatMap { m in
            section(m.title, snapshot.workspaces.filter { HerdrScope.split($0.id).scope == m.scope }, many: true)
        }
    }

    /// Turns the workspace's worktree on or off; the switch moves at once.
    private func setWorktree(_ ws: HerdrWorkspace, on: Bool) {
        guard let fleet = fleet() else { return }
        Haptics.selection()
        Task {
            do { _ = try await fleet.setWorktree(ws, on: on) } catch { state.worktreeError = error.localizedDescription }
        }
    }

    /// Starts the agent (nil: a plain terminal) in a new tab, in the
    /// workspace's configured folder (falling back to its first tab's pane
    /// cwd if absent), then opens it as soon as the Mac reports the pane. A
    /// chat agent's page opens at once, ready to type, with its model and
    /// level to pick; the tab is made (in a worktree of its own where the
    /// workspace says so) when the first message goes (WorktreeCreatingView).
    private func start(_ agent: AgentKind?, in ws: HerdrWorkspace) {
        guard let agents = fleet(), state.starting == nil else { return }
        let now = agents.snapshot
        let ws = now.workspace(ws.id) ?? ws
        let cwd = now.workspaceFolder(for: ws)
        Haptics.impact(.light)
        if ws.worktreeOn || agent?.hasChat == true {
            AgentsHomeView.openCreating(agent, in: ws, cwd: cwd, agents: agents, app: app) { [state] in state.startError = $0 }
            return
        }
        state.starting = ws.id
        Task {
            defer { state.starting = nil }
            do {
                if let pane = try await agents.newAgentTab(in: ws, cwd: cwd, agent: agent) {
                    app.requestedThreadId = AgentRoute.pane(pane)
                }
            } catch {
                state.startError = error.localizedDescription
            }
        }
    }
}

/// New Tab down a Duo's rail, on the page's side: there with the list put
/// away too, so it finds what the list shows by itself. SwiftUI builds a
/// toolbar menu's rows closed or not (PM-398), and herdr's state changes
/// every second or so while agents work: the rows are made again only when
/// they would read differently.
struct HerdrRailNewTab: View {
    @AppEnvironment private var app
    let state: HerdrNewTabState
    @AppStorage(MacScope.active("agents.workspace")) private var selected = ""
    @AppStorage("agents.computer") private var computerFilter = ""
    @AppStorage("agents.workspaceStyle") private var workspaceStyle = WorkspaceStyle.standard

    var body: some View {
        let filter = computerFilter
        let fleet = app.agentFleet(only: filter)
        let snapshot = fleet?.snapshot ?? HerdrSnapshot()
        let ws = workspaceStyle == .tree ? nil : snapshot.workspace(selected)
        Group {
            if state.starting != nil {
                ProgressView()
            } else {
                Rows(key: key(fleet, snapshot, ws),
                     menu: HerdrNewTab(app: app, fleet: { [app] in app.agentFleet(only: filter) }, snapshot: snapshot, workspace: ws, state: state))
                    .equatable()
            }
        }
        .task(id: filter) { await app.agentFleet(only: filter)?.loadAgents() }
    }

    private func key(_ fleet: AgentFleet?, _ snapshot: HerdrSnapshot, _ ws: HerdrWorkspace?) -> [AnyHashable] {
        var key: [AnyHashable] = [ws?.id ?? ""]
        for s in snapshot.workspaces {
            key += [s.id, fleet?.workspaceTitle(s, in: snapshot) ?? s.title, s.gitRepo, s.worktree]
        }
        for m in fleet?.members ?? [] {
            key += [m.id, m.title, m.model.connected && m.model.herdrOnline, m.model.startable]
        }
        return key
    }

    private struct Rows: View, Equatable {
        let key: [AnyHashable]
        let menu: HerdrNewTab

        nonisolated static func == (a: Self, b: Self) -> Bool { a.key == b.key }

        var body: some View {
            BarMenu(label: String(localized: "New Tab"), symbol: "plus", identifier: "herdrNewTab", system: true) { menu.items() }
                .disabled(menu.snapshot.workspaces.isEmpty)
        }
    }
}
