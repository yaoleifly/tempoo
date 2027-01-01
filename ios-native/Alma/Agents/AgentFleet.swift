// Every paired computer's agents in one list (X: @Orz_C): the phone stays
// connected to each, and the agents page lists them together. The computer
// on screen keeps herdr's own ids; another computer's are scoped
// "@<pairing>/<id>", so the same tab id on two computers stays two rows,
// and a route says whose agent it opens.

import Foundation
import UIKit

enum HerdrScope {
    /// An id as the merged list knows it: as is for the computer on screen.
    static func scoped(_ id: String, _ scope: String?) -> String {
        guard let scope else { return id }
        return "@\(scope)/\(id)"
    }

    /// Whose an id is (nil: the computer on screen) and the computer's own id.
    static func split(_ id: String) -> (scope: String?, local: String) {
        guard id.hasPrefix("@"), let slash = id.firstIndex(of: "/") else { return (nil, id) }
        return (String(id[id.index(after: id.startIndex)..<slash]), String(id[id.index(after: slash)...]))
    }

    static func local(_ id: String) -> String { split(id).local }
}

extension HerdrWorkspace {
    func scoped(_ scope: String?) -> HerdrWorkspace {
        guard scope != nil else { return self }
        var w = self
        w.id = HerdrScope.scoped(id, scope)
        w.also = also.map { HerdrScope.scoped($0, scope) }
        return w
    }

    var local: HerdrWorkspace {
        var w = self
        w.id = HerdrScope.local(id)
        w.also = also.map(HerdrScope.local)
        return w
    }
}

extension HerdrTab {
    func scoped(_ scope: String?) -> HerdrTab {
        guard scope != nil else { return self }
        var t = self
        t.id = HerdrScope.scoped(id, scope)
        t.workspaceID = HerdrScope.scoped(workspaceID, scope)
        return t
    }

    var local: HerdrTab {
        var t = self
        t.id = HerdrScope.local(id)
        t.workspaceID = HerdrScope.local(workspaceID)
        return t
    }
}

extension HerdrPane {
    func scoped(_ scope: String?) -> HerdrPane {
        guard scope != nil else { return self }
        var p = self
        p.id = HerdrScope.scoped(id, scope)
        p.workspaceID = HerdrScope.scoped(workspaceID, scope)
        p.tabID = HerdrScope.scoped(tabID, scope)
        return p
    }

    var local: HerdrPane {
        var p = self
        p.id = HerdrScope.local(id)
        p.workspaceID = HerdrScope.local(workspaceID)
        p.tabID = HerdrScope.local(tabID)
        return p
    }
}

extension HerdrSnapshot {
    func scoped(_ scope: String?) -> HerdrSnapshot {
        guard scope != nil else { return self }
        var s = self
        s.workspaces = workspaces.map { $0.scoped(scope) }
        s.tabs = tabs.map { $0.scoped(scope) }
        s.panes = panes.map { $0.scoped(scope) }
        return s
    }

    /// Several computers' snapshots as one, each in its own scope, in order.
    static func merged(_ parts: [(scope: String?, snapshot: HerdrSnapshot)]) -> HerdrSnapshot {
        guard parts.count != 1 else { return parts[0].snapshot.scoped(parts[0].scope) }
        var out = HerdrSnapshot()
        out.version = parts.first?.snapshot.version
        for part in parts {
            let s = part.snapshot.scoped(part.scope)
            out.workspaces += s.workspaces
            out.tabs += s.tabs
            out.panes += s.panes
        }
        return out
    }

    /// Without these panes, and without the tabs and workspaces that held
    /// nothing else.
    func without(_ gone: Set<String>) -> HerdrSnapshot {
        guard !gone.isEmpty, panes.contains(where: { gone.contains($0.id) }) else { return self }
        var s = self
        let touched = Set(panes.filter { gone.contains($0.id) }.map(\.tabID))
        s.panes = panes.filter { !gone.contains($0.id) }
        let emptied = touched.subtracting(s.panes.map(\.tabID))
        guard !emptied.isEmpty else { return s }
        var lost: [String: Int] = [:]
        for t in tabs where emptied.contains(t.id) { lost[t.workspaceID, default: 0] += 1 }
        s.tabs = tabs.filter { !emptied.contains($0.id) }
        let held = Set(s.tabs.map(\.workspaceID))
        s.workspaces = workspaces.compactMap { w in
            guard let n = lost[w.id] else { return w }
            guard held.contains(w.id) else { return nil }
            var w = w
            w.tabCount = max(0, w.tabCount - n)
            return w
        }
        return s
    }
}

/// The agents of the computers the list shows, read as one: each read is
/// the computers' own, merged; each action goes to the computer the tab or
/// pane is on, with its own ids.
@MainActor
struct AgentFleet {
    struct Member {
        /// The pairing's id.
        let id: String
        let title: String
        let model: AgentsModel
        /// nil for the computer on screen, whose ids stay as they are.
        let scope: String?
    }

    let members: [Member]

    /// What each computer showed, by its id, for a list that must not move
    /// just now (ListHold); nil: as it is.
    var held: [String: HerdrSnapshot]?

    init(_ members: [Member]) { self.members = members }

    private func shown(_ m: Member) -> HerdrSnapshot { held?[m.id] ?? m.model.snapshot }

    /// Each computer's agents as they are now, to be `held` later.
    var snapshots: [String: HerdrSnapshot] {
        Dictionary(members.map { ($0.id, $0.model.snapshot) }, uniquingKeysWith: { a, _ in a })
    }

    /// Every listed computer's workspaces, tabs and panes, in the members'
    /// order. Merged on each read: a page reads it once per update.
    /// Single local computer fast path avoids allocating arrays or checking mirrors.
    var snapshot: HerdrSnapshot {
        if members.count == 1, members[0].scope == nil { return shown(members[0]) }
        return .merged(members.map { ($0.scope, shown($0)) }).without(mirrored)
    }

    /// Panes another listed computer serves as its own, by the ids the list
    /// knows (X: @Orz_C). Computers whose Herdr Cores are connected to each
    /// other (`hc machine add`) each list every terminal of the mesh, so a
    /// phone paired with several showed one agent once per computer, under
    /// different titles. A terminal is the same one where its core's id and
    /// its address there agree (electron/herdr/core-ids.ts), never by its
    /// title; the copy its own computer serves stays, and another
    /// computer's copy shows while its own one isn't answering.
    var mirrored: Set<String> {
        guard many else { return [] }
        var own: [String: String] = [:]
        for m in members where m.model.connected && m.model.live && m.model.herdrOnline {
            for p in shown(m).panes {
                if let k = p.meshKey, k.own { own[k.key] = m.id }
            }
        }
        guard !own.isEmpty else { return [] }
        var out = Set<String>()
        for m in members {
            for p in shown(m).panes {
                guard let k = p.meshKey, !k.own, let owner = own[k.key], owner != m.id else { continue }
                out.insert(HerdrScope.scoped(p.id, m.scope))
            }
        }
        return out
    }

    /// More than one computer listed: each row says whose it is.
    var many: Bool { members.count > 1 }
    /// The one computer listed.
    var single: Member? { members.count == 1 ? members[0] : nil }
    /// The computer on screen, when listed.
    var here: Member? { members.first { $0.scope == nil } }
    /// The computer on screen, when listed; else the one listed.
    var primary: Member? { here ?? single }

    func member(for id: String) -> Member? {
        let scope = HerdrScope.split(id).scope
        return members.first { $0.scope == scope }
    }

    /// The computer's name for a row, when the list holds several.
    func computer(of id: String) -> String? { many ? member(for: id)?.title : nil }

    /// The machine tag shown on a project: its own remote `hc` machine, its
    /// paired computer when multiple computers are listed, or its paired
    /// computer when any workspace in `snapshot` runs on a remote `hc` machine.
    func machine(of ws: HerdrWorkspace, in snapshot: HerdrSnapshot) -> String? {
        if let m = ws.machine, !m.isEmpty { return m }
        if many || snapshot.hasRemoteMachine { return member(for: ws.id)?.title }
        return nil
    }

    /// A workspace's single-line display name including its machine when
    /// multiple machines exist.
    func workspaceTitle(_ ws: HerdrWorkspace, in snapshot: HerdrSnapshot) -> String {
        if let m = machine(of: ws, in: snapshot) { return "\(ws.label) · \(m)" }
        return ws.label
    }

    /// The computer isn't answering: its rows are last time's.
    func isOffline(_ id: String) -> Bool {
        guard let m = member(for: id) else { return false }
        return !m.model.connected || !m.model.herdrOnline
    }

    var connected: Bool { members.contains { $0.model.connected } }
    var herdrOnline: Bool { members.isEmpty || members.contains { $0.model.herdrOnline } }
    var herdrOfflineReason: String? { single?.model.herdrOfflineReason }
    var herdrSetup: HerdrSetup? { single?.model.herdrSetup }

    var needsYou: [HerdrPane] {
        // Stable: each computer's own order within an urgency.
        let hidden = mirrored
        let all = members.flatMap { m in m.model.needsYou(in: shown(m)).map { $0.scoped(m.scope) } }.filter { !hidden.contains($0.id) }
        return all.enumerated().sorted { ($0.element.urgency, $0.offset) < ($1.element.urgency, $1.offset) }.map(\.element)
    }

    var doneUnread: [HerdrPane] {
        let hidden = mirrored
        return members.flatMap { m in m.model.doneUnread.map { $0.scoped(m.scope) } }
            .filter { !hidden.contains($0.id) }
            .sorted { ($0.lastActive ?? .distantPast) > ($1.lastActive ?? .distantPast) }
    }

    var handled: Set<String> {
        Set(members.flatMap { m in m.model.handled.map { HerdrScope.scoped($0, m.scope) } })
    }

    /// nil when no computer listed keeps pins (older Alma everywhere).
    var pinned: [String]? {
        let keeping = members.filter { $0.model.pinned != nil }
        guard !keeping.isEmpty else { return nil }
        return keeping.flatMap { m in (m.model.pinned ?? []).map { HerdrScope.scoped($0, m.scope) } }
    }

    /// nil when no computer listed keeps workspace pins (older Alma everywhere).
    var pinnedWorkspaces: [String]? {
        let keeping = members.filter { $0.model.pinnedWorkspaces != nil }
        guard !keeping.isEmpty else { return nil }
        return keeping.flatMap { m in (m.model.pinnedWorkspaces ?? []).map { HerdrScope.scoped($0, m.scope) } }
    }

    /// Whether the computer of this tab keeps its pins.
    func keepsPins(_ tabID: String) -> Bool { member(for: tabID)?.model.pinned != nil }

    /// Whether the computer of this workspace keeps its workspace pins.
    func keepsWorkspacePins(_ wsID: String) -> Bool { member(for: wsID)?.model.pinnedWorkspaces != nil }

    /// nil when no computer listed keeps synced Later (older Alma everywhere).
    var later: [String: Date]? {
        let keeping = members.filter { $0.model.later != nil }
        guard !keeping.isEmpty else { return nil }
        var out: [String: Date] = [:]
        for m in keeping {
            for (tabID, date) in m.model.later ?? [:] {
                out[HerdrScope.scoped(tabID, m.scope)] = date
            }
        }
        return out
    }

    /// Whether the computer of this tab keeps synced Later.
    func keepsLater(_ tabID: String) -> Bool { member(for: tabID)?.model.later != nil }

    /// The chats marked Done, and when; nil when no computer listed keeps
    /// them (older Alma everywhere).
    var doneTabs: [String: Date]? {
        let keeping = members.filter { $0.model.doneTabs != nil }
        guard !keeping.isEmpty else { return nil }
        var out: [String: Date] = [:]
        for m in keeping {
            for (tabID, date) in m.model.doneTabs ?? [:] { out[HerdrScope.scoped(tabID, m.scope)] = date }
        }
        return out
    }

    /// Whether the computer of this tab keeps the chats marked Done.
    func keepsDone(_ tabID: String) -> Bool { member(for: tabID)?.model.doneTabs != nil }

    /// Scoped smart categories merged across every listed computer that supports them.
    var smartCategories: SmartCategoriesState? {
        let keeping = members.filter { $0.model.smartCategories != nil }
        guard !keeping.isEmpty else { return nil }
        if keeping.count == 1, keeping[0].scope == nil {
            return keeping[0].model.smartCategories
        }
        var out = SmartCategoriesState()
        for m in keeping {
            guard let sc = m.model.smartCategories else { continue }
            if sc.running { out.running = true }
            if out.errorCode.isEmpty && !sc.errorCode.isEmpty {
                out.errorCode = sc.errorCode
                out.error = sc.error
            }
            if sc.updatedAt > out.updatedAt { out.updatedAt = sc.updatedAt }
            for cat in sc.orderedCategories {
                let scopedID = HerdrScope.scoped(cat.id, m.scope)
                out.categories.append(SmartCategory(id: scopedID, name: cat.name, icon: cat.icon, description: cat.description, order: out.categories.count))
            }
            for (tid, asg) in sc.assignments {
                out.assignments[HerdrScope.scoped(tid, m.scope)] = SmartAssignment(
                    categoryId: HerdrScope.scoped(asg.categoryId, m.scope),
                    fingerprint: asg.fingerprint,
                    assignedAt: asg.assignedAt,
                    locked: asg.locked
                )
            }
        }
        return out
    }

    func smartCategories(for tabID: String) -> [SmartCategory] {
        guard let m = member(for: tabID), let sc = m.model.smartCategories else { return [] }
        return sc.orderedCategories.map { cat in
            SmartCategory(id: HerdrScope.scoped(cat.id, m.scope), name: cat.name, icon: cat.icon, description: cat.description, order: cat.order)
        }
    }

    func smartCategoryID(for tabID: String) -> String? {
        guard let m = member(for: tabID),
              let cid = m.model.smartCategories?.assignments[HerdrScope.local(tabID)]?.categoryId,
              !cid.isEmpty else { return nil }
        return HerdrScope.scoped(cid, m.scope)
    }

    func loadSmartCategories() async {
        for m in members { await m.model.loadSmartCategories() }
    }

    func classifySmartCategories(mode: String = "recluster", language: String = "") async {
        for m in members { await m.model.classifySmartCategories(mode: mode, language: language) }
    }

    func assignSmartCategory(tabID: String, categoryID: String) async {
        guard let m = member(for: tabID) else { return }
        let localCat = categoryID.isEmpty ? "" : HerdrScope.local(categoryID)
        await m.model.assignSmartCategory(tabID: HerdrScope.local(tabID), categoryID: localCat)
    }

    func renameSmartCategory(id: String, name: String) async {
        guard let m = member(for: id) else { return }
        await m.model.renameSmartCategory(id: HerdrScope.local(id), name: name)
    }

    func removeSmartCategory(id: String) async {
        guard let m = member(for: id) else { return }
        await m.model.removeSmartCategory(id: HerdrScope.local(id))
    }

    /// With the computer on screen alone, worked out from the snapshot the
    /// list shows (PM-382); several computers' come from their own.
    func swarmUnder(in snapshot: HerdrSnapshot) -> [String: String] {
        if members.count == 1, members[0].scope == nil { return AgentSwarmTeam.under(snapshot, members[0].model.swarms) }
        return swarmUnder
    }

    var swarmUnder: [String: String] {
        var out: [String: String] = [:]
        for m in members {
            for (k, v) in m.model.swarmUnder { out[HerdrScope.scoped(k, m.scope)] = HerdrScope.scoped(v, m.scope) }
        }
        return out
    }

    /// The Alma chats with agents in this list. Only the computer this app
    /// has open can show one (its chats have no scope).
    var almaLeads: [AgentAlmaLead] {
        members.flatMap { m in
            m.scope == nil ? m.model.almaLeads : m.model.almaLeads.map {
                AgentAlmaLead(id: HerdrScope.scoped($0.id, m.scope), title: $0.title, panes: $0.panes.map { HerdrScope.scoped($0, m.scope) }, here: false)
            }
        }
    }

    var startable: [AgentKind] {
        let sets = members.map { Set($0.model.startable) }
        let all = sets.reduce(Set<AgentKind>()) { $0.union($1) }
        return AgentKind.allCases.filter(all.contains)
    }

    func startable(in workspaceID: String) -> [AgentKind] { member(for: workspaceID)?.model.startable ?? startable }

    // MARK: Per row

    func shownStatus(_ pane: HerdrPane) -> AgentStatus {
        member(for: pane.id)?.model.shownStatus(pane.local) ?? pane.agentStatus
    }

    /// A row's lookups take the snapshot the list shows, its panes from
    /// there: reading each computer's own live snapshot, every row of the
    /// agents list was built again on every change of herdr's state, ~360
    /// rows a second while agents worked, under an open chat too (PM-382).
    func isReadDone(_ tab: HerdrTab, in snapshot: HerdrSnapshot) -> Bool {
        member(for: tab.id)?.model.isReadDone(among: snapshot.panes(in: tab).map(\.local)) ?? false
    }

    /// Mute state of a tab; nil where its Alma mutes only spaces.
    func tabMuted(_ tab: HerdrTab) -> Bool? {
        member(for: tab.id)?.model.mutedTabs.map { $0.contains(HerdrScope.local(tab.id)) }
    }

    /// Mute state of a space; nil where its Alma can't mute.
    func spaceMuted(_ ws: HerdrWorkspace) -> Bool? {
        guard let muted = member(for: ws.id)?.model.muted else { return nil }
        return ws.local.ids.contains(where: muted.contains)
    }

    /// Every computer's workspace logos, by the ids the list knows.
    var workspaceIcons: [String: UIImage] {
        var out: [String: UIImage] = [:]
        for m in members { for (id, img) in m.model.workspaceIcons { out[HerdrScope.scoped(id, m.scope)] = img } }
        return out
    }

    /// One space's logo, from any of the workspaces it stands for.
    func workspaceIcon(of ws: HerdrWorkspace) -> UIImage? {
        guard let icons = member(for: ws.id)?.model.workspaceIcons, !icons.isEmpty else { return nil }
        return ws.local.ids.lazy.compactMap { icons[$0] }.first
    }

    /// Every muted space, as the list knows them.
    var muted: Set<String> {
        Set(members.flatMap { m in (m.model.muted ?? []).map { HerdrScope.scoped($0, m.scope) } })
    }

    /// The pull request a tab's folder is on, with the computer to act on it.
    func pr(for tab: HerdrTab, in snapshot: HerdrSnapshot) -> (target: PRTarget, agents: AgentsModel)? {
        guard let m = member(for: tab.id), let found = m.model.pr(among: snapshot.panes(in: tab).map(\.local)) else { return nil }
        return (PRTarget(pr: found.pr, pane: found.pane), m.model)
    }

    /// Whether a tab's work is in origin's default branch, from the computer it is on.
    func landed(for tab: HerdrTab, in snapshot: HerdrSnapshot) -> HerdrLanded? {
        member(for: tab.id)?.model.landed(among: snapshot.panes(in: tab).map(\.local))
    }

    /// The goal or loop on a tab's row, from the computer it is on.
    func rowOngoing(for tab: HerdrTab, in snapshot: HerdrSnapshot) -> HerdrOngoing? {
        member(for: tab.id)?.model.rowOngoing(among: snapshot.panes(in: tab).map(\.local))
    }

    func scheduleResume(_ pane: HerdrPane, sendAt: Date, text: String? = nil, reason: String = "usage_limit") async throws {
        guard let m = member(for: pane.id) else { return }
        try await m.model.scheduleResume(pane.local, sendAt: sendAt, text: text, reason: reason)
    }

    func cancelScheduledResume(_ pane: HerdrPane) async throws {
        guard let m = member(for: pane.id) else { return }
        try await m.model.cancelScheduledResume(pane.local)
    }

    func resumeNow(_ pane: HerdrPane, text: String? = nil, sendPrompt: Bool = true) async throws {
        guard let m = member(for: pane.id) else { return }
        try await m.model.resumeNow(pane.local, text: text, sendPrompt: sendPrompt)
    }

    // MARK: Archived chats

    /// Archived chats of a space (nil: of every computer listed); nil when
    /// no computer concerned archives.
    func archivedCount(in ws: HerdrWorkspace?) -> Int? {
        guard let ws else {
            let counts = members.compactMap(\.model.archivedCount)
            return counts.isEmpty ? nil : counts.reduce(0, +)
        }
        guard let m = member(for: ws.id), m.model.archivedCount != nil else { return nil }
        let local = ws.local
        return m.model.archive?.chats.filter { $0.isIn(local, of: m.model.snapshot) }.count ?? 0
    }

    /// Where every archived chat is listed: the one computer that has
    /// some, as its own page; else the computer on screen's.
    var archiveRoute: String {
        let having = members.filter { ($0.model.archivedCount ?? 0) > 0 }
        guard having.count == 1, let scope = having[0].scope else { return AgentRoute.archived }
        return AgentRoute.archivedPrefix + HerdrScope.scoped("", scope)
    }

    /// The first space of each computer, with the computer's name, when the
    /// list holds several: where its heading goes.
    func computerHeads(_ spaces: [HerdrWorkspace]) -> [String: String] {
        guard many else { return [:] }
        var seen = Set<String>(), out: [String: String] = [:]
        for ws in spaces {
            let scope = HerdrScope.split(ws.id).scope ?? ""
            if seen.insert(scope).inserted, let m = member(for: ws.id) { out[ws.id] = m.title }
        }
        return out
    }

    // MARK: Actions, each on the computer it belongs to

    @discardableResult
    func markHandled(_ pane: HerdrPane) -> String? {
        guard let m = member(for: pane.id) else { return nil }
        return m.model.markHandled(pane.local).map { HerdrScope.scoped($0, m.scope) }
    }

    func unmarkHandled(_ key: String) { member(for: key)?.model.unmarkHandled(HerdrScope.local(key)) }

    func setPinned(_ tabID: String, _ on: Bool) async throws {
        try await member(for: tabID)?.model.setPinned(HerdrScope.local(tabID), on)
    }

    func setWorkspacePinned(_ ws: HerdrWorkspace, _ on: Bool) async throws {
        try await member(for: ws.id)?.model.setWorkspacePinned(ws.local, on)
    }

    func setLater(_ tabID: String, until: Date?) async throws {
        try await member(for: tabID)?.model.setLater(HerdrScope.local(tabID), until: until)
    }

    func setDone(_ tabID: String, _ done: Bool, at: Date? = nil) async throws {
        try await member(for: tabID)?.model.setDone(HerdrScope.local(tabID), done, at: at)
    }

    /// Whether the computer of this id is answering with its own snapshot:
    /// what the phone keeps about its tabs can be tidied.
    func isLive(_ id: String) -> Bool {
        guard let m = member(for: id) else { return false }
        return m.model.live && m.model.herdrOnline
    }

    func setMuted(_ tab: HerdrTab, _ on: Bool) async throws {
        try await member(for: tab.id)?.model.setMuted(tab.local, on)
    }

    func setMuted(_ ws: HerdrWorkspace, _ on: Bool) async throws {
        try await member(for: ws.id)?.model.setMuted(ws.local, on)
    }

    func rename(_ tab: HerdrTab, to label: String) async throws {
        try await member(for: tab.id)?.model.rename(tab.local, to: label)
    }

    func close(_ tab: HerdrTab) async throws { try await member(for: tab.id)?.model.close(tab.local) }

    func rename(_ ws: HerdrWorkspace, to label: String) async throws {
        guard let m = member(for: ws.id) else { throw AgentError(message: String(localized: "That computer isn't connected.")) }
        try await m.model.rename(ws.local, to: label)
    }

    func close(_ ws: HerdrWorkspace) async throws {
        guard let m = member(for: ws.id) else { throw AgentError(message: String(localized: "That computer isn't connected.")) }
        try await m.model.close(ws.local)
    }

    func move(_ tab: HerdrTab, to offset: Int) async throws { try await member(for: tab.id)?.model.move(tab.local, to: offset) }

    func canArchive(_ id: String) -> Bool { member(for: id)?.model.archivedCount != nil }

    func archiveChat(_ pane: HerdrPane) async throws { try await member(for: pane.id)?.model.archiveChat(pane.local) }

    func setPermissionMode(_ pane: HerdrPane, mode: String) {
        member(for: pane.id)?.model.setPermissionMode(pane.local, mode: mode)
    }

    func isRestarting(_ paneID: String) -> Bool {
        member(for: paneID)?.model.restarts[HerdrScope.local(paneID)]?.running == true
    }

    /// Starts an agent in a new tab of the workspace, on its computer;
    /// the new pane's id as the list knows it.
    func newAgentTab(in ws: HerdrWorkspace, cwd: String?, agent: AgentKind?, worktree: Bool? = nil, onStep: (@MainActor (WorktreeStep) -> Void)? = nil) async throws -> String? {
        guard let m = member(for: ws.id) else { return nil }
        return try await m.model.newAgentTab(in: ws.local, cwd: cwd, agent: agent, worktree: worktree, onStep: onStep).map { HerdrScope.scoped($0, m.scope) }
    }

    /// Starts an agent in a new tab of the workspace (optionally in a worktree),
    /// waits for it to launch, and delivers its first prompt.
    func newAgentTabAndPrompt(in ws: HerdrWorkspace, cwd: String?, agent: AgentKind?, worktree: Bool, prompt: String, args: [String] = [], permissionMode: String? = nil, account: String? = nil, onStep: (@MainActor (WorktreeStep) -> Void)? = nil) async throws -> (paneID: String, promptError: String?)? {
        guard let m = member(for: ws.id) else { return nil }
        guard let out = try await m.model.newAgentTabAndPrompt(in: ws.local, cwd: cwd, agent: agent, worktree: worktree, prompt: prompt, args: args, permissionMode: permissionMode, account: account, macScope: m.scope ?? MacScope.current, onStep: onStep) else { return nil }
        return (HerdrScope.scoped(out.paneID, m.scope), out.promptError)
    }

    /// The further logins a new chat of `agent` in the workspace can start
    /// on: only in Herdr Core's workspaces on the computer itself.
    func accounts(_ agent: AgentKind, in ws: HerdrWorkspace) -> [HerdrAccount] {
        guard ws.machine?.isEmpty != false, HerdrScope.local(ws.id).hasPrefix("hc:") else { return [] }
        return member(for: ws.id)?.model.accounts.filter { $0.agent == agent.rawValue } ?? []
    }

    /// What a new chat of `agent` in the workspace can start on, as its computer says.
    func launchOptions(_ agent: AgentKind, forWorkspace workspaceID: String, cwd: String? = nil, fast: Bool = false) async -> AgentLaunch? {
        await member(for: workspaceID)?.model.launchOptions(agent, cwd: cwd, fast: fast)
    }

    /// Slash commands for a lazy new chat tab before its pane exists.
    func commands(_ agent: AgentKind, forWorkspace workspaceID: String, cwd: String? = nil) async -> [AgentCommand] {
        await member(for: workspaceID)?.model.commands(agent: agent.rawValue, cwd: cwd) ?? []
    }

    /// The saved prompts of the workspace's computer.
    func prompts(forWorkspace workspaceID: String) async -> [PromptInfo]? {
        await member(for: workspaceID)?.model.prompts()
    }

    /// "@" subagents / "$" skills for a lazy new chat tab before its pane exists.
    func mentions(_ agent: AgentKind, forWorkspace workspaceID: String, cwd: String? = nil) async -> [AgentCommand] {
        await member(for: workspaceID)?.model.mentions(agent: agent.rawValue, cwd: cwd) ?? []
    }

    /// Saves draft text for a scoped pane (used to carry follow-up text typed while its worktree was being created).
    func saveDraft(_ text: String, forScopedPane scopedID: String) {
        let (scope, local) = HerdrScope.split(scopedID)
        AgentComposerDrafts.saveText(local, text, mac: scope ?? MacScope.current)
    }

    /// Uploads raw attachment bytes to the computer the workspace's chats run on.
    func upload(_ data: Data, mimeType: String, name: String? = nil, for ws: HerdrWorkspace) async throws -> String {
        guard let m = member(for: ws.id) else { throw AgentError(message: String(localized: "That computer isn't connected.")) }
        return try await m.model.upload(data, mimeType: mimeType, name: name, machine: ws.machine)
    }

    /// The same for a large local file (e.g. transcoded video).
    func upload(file url: URL, mimeType: String, name: String, for ws: HerdrWorkspace) async throws -> String {
        guard let m = member(for: ws.id) else { throw AgentError(message: String(localized: "That computer isn't connected.")) }
        return try await m.model.upload(file: url, mimeType: mimeType, name: name, machine: ws.machine)
    }

    /// The workspace's more folders, set on its computer.
    @discardableResult
    func setWorkspaceDirs(_ ws: HerdrWorkspace, _ dirs: [String]) async throws -> [String] {
        guard let m = member(for: ws.id) else { throw AgentError(message: String(localized: "That computer isn't connected.")) }
        return try await m.model.setWorkspaceDirs(ws.local, dirs)
    }

    /// The workspace's worktree choice, set on its computer.
    @discardableResult
    func setWorktree(_ ws: HerdrWorkspace, on: Bool? = nil, base: String? = nil) async throws -> WorktreeSetting {
        guard let m = member(for: ws.id) else { throw AgentError(message: String(localized: "That computer isn't connected.")) }
        return try await m.model.setWorktree(ws.local, on: on, base: base)
    }

    func kick() { for m in members { m.model.kick() } }

    func loadAgents() async {
        for m in members { await m.model.loadAgents() }
    }

    /// The chats' own words, asked of every computer listed.
    func searchChats(_ query: String) async -> [String: String] {
        // Every computer asked at once, the answers read in order.
        let asks = members.map { m in (m.scope, Task { await m.model.searchChats(query) }) }
        var out: [String: String] = [:]
        for (scope, ask) in asks {
            for (k, v) in await ask.value where out[HerdrScope.scoped(k, scope)] == nil { out[HerdrScope.scoped(k, scope)] = v }
        }
        return out
    }

    /// Spaces grouped by computer, in the members' order, each computer's
    /// in the order given.
    func byComputer(_ spaces: [HerdrWorkspace]) -> [HerdrWorkspace] {
        guard many else { return spaces }
        let rank = Dictionary(uniqueKeysWithValues: members.enumerated().map { ($0.element.scope ?? "", $0.offset) })
        return spaces.enumerated().sorted {
            let a = rank[HerdrScope.split($0.element.id).scope ?? ""] ?? 0, b = rank[HerdrScope.split($1.element.id).scope ?? ""] ?? 0
            return (a, $0.offset) < (b, $1.offset)
        }.map(\.element)
    }
}
