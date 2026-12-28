import XCTest
@testable import Alma

/// The Agents list sorts like a to-do of attention (asuka0x109 on T3 Code,
/// 2026-11-08): Needs You, then the agents at work, then the rest.
@MainActor
final class AgentAttentionTests: XCTestCase {
    private static func snapshot(_ statuses: [(tab: String, ws: String, agent: String?, status: String)]) -> HerdrSnapshot {
        var tabs: [JSONValue] = [], panes: [JSONValue] = []
        for s in statuses {
            tabs.append(.object(["tab_id": .string(s.tab), "workspace_id": .string(s.ws)]))
            var pane: [String: JSONValue] = ["pane_id": .string("p" + s.tab), "workspace_id": .string(s.ws), "tab_id": .string(s.tab), "agent_status": .string(s.status)]
            if let a = s.agent { pane["agent"] = .string(a) }
            panes.append(.object(pane))
        }
        return HerdrSnapshot(.object([
            "workspaces": .array([.object(["workspace_id": "w1", "label": "alma"]), .object(["workspace_id": "w2", "label": "herdr"])]),
            "tabs": .array(tabs), "panes": .array(panes),
        ]))
    }

    func testSplitsByAttention() {
        let snap = Self.snapshot([
            ("t1", "w1", "claude", "blocked"),
            ("t2", "w1", "codex", "working"),
            ("t3", "w1", "claude", "idle"),
            ("t4", "w2", nil, "working"), // a busy shell is no agent
            ("t5", "w2", "pi", "working"),
        ])
        let urgent = snap.panes.filter { $0.agentStatus == .blocked }
        let split = AgentAttention.split(snap, workspaces: snap.workspaces, sort: .herdr, urgent: urgent, pin: nil)
        XCTAssertEqual(split.working.map(\.id), ["t2", "t5"])
        XCTAssertEqual(split.settled.map(\.id), ["t3", "t4"])
    }

    /// The Mac corrects an omp pane herdr calls idle; the tab's roll-up keeps herdr's word.
    func testATabsStatusIsItsAgentPanes() {
        let snap = HerdrSnapshot(.object([
            "workspaces": .array([.object(["workspace_id": "w1", "label": "alma"])]),
            "tabs": .array([.object(["tab_id": "t1", "workspace_id": "w1", "agent_status": "idle"]),
                            .object(["tab_id": "t2", "workspace_id": "w1", "agent_status": "done"])]),
            "panes": .array([.object(["pane_id": "p1", "workspace_id": "w1", "tab_id": "t1", "agent": "omp", "agent_status": "working"]),
                             .object(["pane_id": "p2", "workspace_id": "w1", "tab_id": "t2"])]),
        ]))
        XCTAssertEqual(snap.status(of: snap.tabs[0]), .working)
        XCTAssertEqual(snap.status(of: snap.tabs[1]), .done, "no agent pane: the tab's own word")
        XCTAssertEqual(snap.tabs(in: snap.workspaces[0], sortedBy: .status).map(\.id), ["t2", "t1"])
    }

    func testTheOpenTabStaysWhereItWasOpened() {
        let snap = Self.snapshot([("t2", "w1", "codex", "done"), ("t3", "w1", "claude", "working")])
        let split = AgentAttention.split(snap, workspaces: snap.workspaces, sort: .herdr, urgent: [], pin: (tab: "t2", working: true))
        XCTAssertEqual(split.working.map(\.id), ["t2", "t3"])
        XCTAssertEqual(split.settled.map(\.id), [])
        let settledPin = AgentAttention.split(snap, workspaces: snap.workspaces, sort: .herdr, urgent: [], pin: (tab: "t3", working: false))
        XCTAssertEqual(settledPin.working.map(\.id), [])
        XCTAssertEqual(settledPin.settled.map(\.id), ["t2", "t3"])
    }

    func testPinnedTabsLeaveWorkingAndSettled() {
        let snap = Self.snapshot([("t1", "w1", "codex", "working"), ("t2", "w1", "claude", "idle"), ("t3", "w2", "claude", "idle")])
        let split = AgentAttention.split(snap, workspaces: snap.workspaces, sort: .herdr, urgent: [], pin: nil, pinned: ["t1", "t3"])
        XCTAssertEqual(split.working.map(\.id), [])
        XCTAssertEqual(split.settled.map(\.id), ["t2"])
    }

    func testNeedsYouIsOneRowPerTab() {
        let snap = HerdrSnapshot(.object([
            "workspaces": .array([.object(["workspace_id": "w1", "label": "alma"])]),
            "tabs": .array([.object(["tab_id": "t1", "workspace_id": "w1"]), .object(["tab_id": "t2", "workspace_id": "w1"])]),
            "panes": .array([
                .object(["pane_id": "a", "workspace_id": "w1", "tab_id": "t1", "agent": "claude", "agent_status": "done"]),
                .object(["pane_id": "b", "workspace_id": "w1", "tab_id": "t2", "agent": "codex", "agent_status": "blocked"]),
                .object(["pane_id": "c", "workspace_id": "w1", "tab_id": "t1", "agent": "claude", "agent_status": "blocked"]),
            ]),
        ]))
        let urgent = ["c", "b", "a"].compactMap { snap.pane($0) }
        let rows = AgentAttention.needsYou(snap, urgent: urgent)
        XCTAssertEqual(rows.map(\.tab.id), ["t1", "t2"])
        XCTAssertEqual(rows.map(\.pane.id), ["c", "b"])
        let split = AgentAttention.split(snap, workspaces: snap.workspaces, sort: .herdr, urgent: urgent, pin: nil)
        XCTAssertEqual(split.working.map(\.id) + split.settled.map(\.id), [])
    }

    /// A tab where Claude Code opened Antigravity in a split lists both:
    /// the second agent is a row of its own (Discord: hanslin1666).
    func testEveryAgentInATabIsListed() {
        let snap = HerdrSnapshot(.object([
            "workspaces": .array([.object(["workspace_id": "w1", "label": "alma"])]),
            "tabs": .array([.object(["tab_id": "t1", "workspace_id": "w1"]), .object(["tab_id": "t2", "workspace_id": "w1"])]),
            "panes": .array([
                .object(["pane_id": "sh", "workspace_id": "w1", "tab_id": "t1", "agent_status": "idle"]),
                .object(["pane_id": "cc", "workspace_id": "w1", "tab_id": "t1", "agent": "claude", "agent_status": "working"]),
                .object(["pane_id": "ag", "workspace_id": "w1", "tab_id": "t1", "agent": "antigravity", "agent_status": "idle"]),
                .object(["pane_id": "x", "workspace_id": "w1", "tab_id": "t2", "agent": "codex", "agent_status": "idle"]),
            ]),
        ]))
        XCTAssertEqual(AgentAttention.furtherAgents(snap.tab("t1")!, snap).map(\.id), ["ag"])
        XCTAssertEqual(AgentAttention.furtherAgents(snap.tab("t2")!, snap).map(\.id), [])
    }

    /// A main chat's sub-agents go with its tab, never into the list on
    /// their own: one working puts the tab in Working, one asking puts it
    /// once in Needs You and out of both (X: Miaouqb5l saw each twice).
    func testSubAgentsGoWithTheirTab() {
        func snap(_ kid: String) -> HerdrSnapshot {
            HerdrSnapshot(.object([
                "workspaces": .array([.object(["workspace_id": "w1", "label": "alma"])]),
                "tabs": .array([.object(["tab_id": "t1", "workspace_id": "w1"]), .object(["tab_id": "t2", "workspace_id": "w1"])]),
                "panes": .array([
                    .object(["pane_id": "lead", "workspace_id": "w1", "tab_id": "t1", "agent": "claude", "agent_status": "idle"]),
                    .object(["pane_id": "a", "workspace_id": "w1", "tab_id": "t1", "agent": "claude", "agent_status": .string(kid)]),
                    .object(["pane_id": "b", "workspace_id": "w1", "tab_id": "t1", "agent": "claude", "agent_status": "idle"]),
                    .object(["pane_id": "c", "workspace_id": "w1", "tab_id": "t1", "agent": "claude", "agent_status": "idle"]),
                    .object(["pane_id": "x", "workspace_id": "w1", "tab_id": "t2", "agent": "codex", "agent_status": "idle"]),
                ]),
            ]))
        }
        let working = snap("working")
        XCTAssertEqual(AgentAttention.furtherAgents(working.tab("t1")!, working).map(\.id), ["a", "b", "c"])
        var split = AgentAttention.split(working, workspaces: working.workspaces, sort: .herdr, urgent: [], pin: nil)
        XCTAssertEqual(split.working.map(\.id), ["t1"])
        XCTAssertEqual(split.settled.map(\.id), ["t2"])

        let asking = snap("blocked")
        let urgent = asking.panes.filter { $0.agentStatus == .blocked }
        XCTAssertEqual(AgentAttention.needsYou(asking, urgent: urgent).map(\.tab.id), ["t1"])
        split = AgentAttention.split(asking, workspaces: asking.workspaces, sort: .herdr, urgent: urgent, pin: nil)
        XCTAssertEqual(split.working.map(\.id) + split.settled.map(\.id), ["t2"])
    }

    /// A swarm's workers run in tabs of their own: each is listed under its
    /// coordinator's row, not again beside it, and the row goes where the
    /// most urgent of them would (X: Miaouqb5l). A worker whose coordinator
    /// is gone is a chat of its own.
    func testSwarmWorkersGoWithTheirCoordinator() {
        func snap(_ worker: String) -> HerdrSnapshot {
            func pane(_ id: String, _ tab: String, _ status: String = "idle") -> JSONValue {
                .object(["pane_id": .string(id), "workspace_id": "w1", "tab_id": .string(tab), "agent": "claude", "agent_status": .string(status)])
            }
            return HerdrSnapshot(.object([
                "workspaces": .array([.object(["workspace_id": "w1", "label": "alma"])]),
                "tabs": .array(["c", "w1", "w2", "w3", "x", "o"].map { .object(["tab_id": .string($0), "workspace_id": "w1"]) }),
                "panes": .array([pane("pc", "c"), pane("pc2", "c"), pane("p1", "w1"), pane("p2", "w2", worker), pane("p3", "w3"), pane("px", "x"), pane("po", "o")]),
            ]))
        }
        let teams = [
            AgentSwarmTeam(.object(["coordinatorPane": "pc", "panes": .array(["pc", "pc2", "p1", "p2", "p3", "gone"])]))!,
            AgentSwarmTeam(lead: "gone", panes: ["po"]),
        ]
        let working = snap("working")
        let under = AgentSwarmTeam.under(working, teams)
        XCTAssertEqual(under, ["w1": "c", "w2": "c", "w3": "c"])
        XCTAssertEqual(AgentAttention.furtherAgents(working.tab("c")!, working, under: under).map(\.id), ["pc2", "p1", "p2", "p3"])
        var split = AgentAttention.split(working, workspaces: working.workspaces, sort: .herdr, urgent: [], pin: nil, under: under)
        XCTAssertEqual(split.working.map(\.id), ["c"])
        XCTAssertEqual(split.settled.map(\.id), ["x", "o"])

        let asking = snap("blocked")
        let urgent = asking.panes.filter { $0.agentStatus == .blocked }
        let needs = AgentAttention.needsYou(asking, urgent: urgent, under: under)
        XCTAssertEqual(needs.map(\.tab.id), ["c"])
        XCTAssertEqual(needs.map(\.pane.id), ["p2"])
        split = AgentAttention.split(asking, workspaces: asking.workspaces, sort: .herdr, urgent: urgent, pin: nil, under: under)
        XCTAssertEqual(split.working.map(\.id) + split.settled.map(\.id), ["x", "o"])

        // A worker that leads a swarm of its own: its workers go to the top.
        let nested = AgentSwarmTeam.under(working, teams + [AgentSwarmTeam(lead: "p1", panes: ["px"])])
        XCTAssertEqual(nested["x"], "c")
    }

    /// A legion commander's herdr members on this computer go under it, from
    /// GET /api/lead/all (Discord: 毛丁); Alma threads and another computer's
    /// panes do not.
    func testLeadTeams() {
        let leads: JSONValue = .array([
            .object(["ref": "herdr:pc", "children": .array(["herdr:p1", "alma:T9", "herdr:m2/p3", "herdr:pc", "herdr:p2"])]),
            .object(["ref": "alma:T1", "children": .array(["herdr:po"])]),
            .object(["ref": "herdr:m2/p5", "children": .array(["herdr:m2/p6"])]),
            .object(["ref": "herdr:lonely"]),
        ])
        XCTAssertEqual(AgentSwarmTeam.leadTeams(leads), [AgentSwarmTeam(lead: "pc", panes: ["p1", "p2"])])
        XCTAssertEqual(AgentSwarmTeam.leadTeams(nil), [])
    }

    /// An Alma chat's soldiers go under a row that names it; it has none of
    /// its own in the agents list (Discord: jym).
    func testAnAlmaChatsAgentsStandTogether() {
        let leads = AgentAlmaLead.all(.array([
            .object(["ref": "alma:T2", "title": "Second", "children": .array(["herdr:p3", "herdr:p4"])]),
            .object(["ref": "alma:T1", "title": " First ", "children": .array(["herdr:p1", "alma:T9", "herdr:m2/p3", "herdr:p3"])]),
            .object(["ref": "alma:T3", "title": "", "children": .array(["herdr:p5", "herdr:p6"])]),
            .object(["ref": "alma:T4", "title": "Only chats", "children": .array(["alma:T5"])]),
            .object(["ref": "herdr:pc", "title": "A herdr chat", "children": .array(["herdr:p1"])]),
        ]))
        XCTAssertEqual(leads, [
            AgentAlmaLead(id: "T1", title: "First", panes: ["p1", "p3"]),
            AgentAlmaLead(id: "T2", title: "Second", panes: ["p3", "p4"]),
        ])
        XCTAssertEqual(AgentAlmaLead.all(nil), [])

        let s = HerdrSnapshot(DuoSideSwitchCostTests.bigSnapshot(tabs: 12))
        let tab = { (pane: String) in s.pane(pane)!.tabID }
        // p3 is the first lead's; the second is left with one chat, no row.
        XCTAssertEqual(AgentAlmaLead.over(s, leads, nest: [:]).mapValues(\.id), [tab("p1"): "T1", tab("p3"): "T1"])
        // A chat already under another's row stays there.
        XCTAssertEqual(AgentAlmaLead.over(s, leads, nest: [tab("p1"): "x"]).mapValues(\.id), [tab("p3"): "T2", tab("p4"): "T2"])

        let tabs = ["p1", "p2", "p3", "p4"].compactMap { s.tab(tab($0)) }
        let units = AgentAlmaLead.units(tabs, AgentAlmaLead.over(s, leads, nest: [:]))
        XCTAssertEqual(units.map { $0.lead?.id }, ["T1", nil, nil])
        XCTAssertEqual(units.map { $0.tabs.map(\.id) }, [[tab("p1"), tab("p3")], [tab("p2")], [tab("p4")]])
        XCTAssertEqual(AgentAlmaLead.units(tabs, [:]).count, 4)
    }

    func testALeadFoldedByHandIsRemembered() {
        let folds = ["T1": true, "studio/T2": false]
        XCTAssertEqual(AgentAlmaLead.decodeFolds(AgentAlmaLead.encodeFolds(folds)), folds)
        XCTAssertEqual(AgentAlmaLead.decodeFolds(""), [:])
    }

    /// X: C2hhh1992761 — a lead that started many agents filled the list
    /// with them after they finished. Finished ones fold into one row; the
    /// open chat, one at work or asking, and agents a person opened stay rows.
    func testFinishedAgentsAnotherStartedFold() {
        func pane(_ id: String, tab: String, _ status: String, parent: String? = nil) -> JSONValue {
            var p: [String: JSONValue] = ["pane_id": .string(id), "workspace_id": "w1", "tab_id": .string(tab), "agent": "claude", "agent_status": .string(status)]
            if let parent { p["parent_pane_id"] = .string(parent) }
            return .object(p)
        }
        let tabs = ["lead", "w1", "w2", "w3", "w4", "w5"]
        let snap = HerdrSnapshot(.object([
            "workspaces": .array([.object(["workspace_id": "w1", "label": "alma"])]),
            "tabs": .array(tabs.map { .object(["tab_id": .string($0), "workspace_id": "w1"]) }),
            "panes": .array([
                pane("pl", tab: "lead", "working"),
                pane("h1", tab: "lead", "done", parent: "pl"), // hc run --bg helper
                pane("s1", tab: "lead", "idle"),                // a split a person opened
                pane("p1", tab: "w1", "done"),
                pane("p2", tab: "w2", "working"),
                pane("p3", tab: "w3", "idle"),
                pane("p4", tab: "w4", "blocked"),
                pane("p5", tab: "w5", "done"),                  // the open chat
            ]),
        ]))
        var under: [String: String] = [:]
        for w in tabs.dropFirst() { under[w] = "lead" }
        let kids = AgentAttention.furtherAgents(snap.tab("lead")!, snap, under: under)
        let open = AgentRoute.pane("p5")
        let folded = AgentAttention.kidsShown(kids, under: under, open: open, unfolded: false)
        XCTAssertEqual(folded.folded, 3)
        XCTAssertEqual(folded.shown.map(\.id), ["s1", "p2", "p4", "p5"])
        let all = AgentAttention.kidsShown(kids, under: under, open: open, unfolded: true)
        XCTAssertEqual(all.folded, 3)
        XCTAssertEqual(all.shown.count, kids.count)
        // A worker's tab open is the worker's chat open.
        XCTAssertFalse(AgentAttention.kidDone(snap.pane("p1")!, under: under, open: AgentRoute.tab("w1")))
        // One finished stays a row: a fold row would save nothing.
        let one = AgentAttention.kidsShown(kids.filter { ["p1", "p2"].contains($0.id) }, under: under, open: nil, unfolded: false)
        XCTAssertEqual(one.folded, 0)
        XCTAssertEqual(one.shown.count, 2)
    }

    /// X: @Orz_C — 1 main agent + 4 child agents (2 same-tab helpers + 2
    /// separate-tab children) must all nest under main via parentPaneID, and
    /// leadPane(in:) must keep main as the lead even if ordered after children.
    func testFiveAgentTreeWithMixedTabsAndLeadPanePriority() {
        func pane(_ id: String, tab: String, ws: String = "w1", agent: String? = "omp", status: String = "idle", parent: String? = nil) -> JSONValue {
            var p: [String: JSONValue] = ["pane_id": .string(id), "workspace_id": .string(ws), "tab_id": .string(tab), "agent_status": .string(status)]
            if let agent { p["agent"] = .string(agent) }
            if let parent { p["parent_pane_id"] = .string(parent) }
            return .object(p)
        }
        let snap = HerdrSnapshot(.object([
            "workspaces": .array([
                .object(["workspace_id": "w1", "label": "proj"]),
                .object(["workspace_id": "w2", "label": "other"]),
            ]),
            "tabs": .array([
                .object(["tab_id": "t-c3", "workspace_id": "w1"]),
                .object(["tab_id": "t-c4", "workspace_id": "w2"]),
                .object(["tab_id": "t-main", "workspace_id": "w1"]),
            ]),
            "panes": .array([
                pane("p-c1", tab: "t-main", status: "working", parent: "p-main"),
                pane("p-main", tab: "t-main", status: "idle"),
                pane("p-c2", tab: "t-main", status: "done", parent: "p-main"),
                pane("p-c3", tab: "t-c3", status: "working", parent: "p-main"),
                pane("p-c4", tab: "t-c4", ws: "w2", status: "done", parent: "p-main"),
            ]),
        ]))
        XCTAssertEqual(snap.leadPane(in: snap.tab("t-main")!)?.id, "p-main")

        // Separate-tab children nest under main even with no swarm/lead teams.
        let under = AgentSwarmTeam.under(snap, [])
        XCTAssertEqual(under, ["t-c3": "t-main", "t-c4": "t-main"])

        let kids = AgentAttention.furtherAgents(snap.tab("t-main")!, snap, under: under)
        XCTAssertEqual(kids.map(\.id), ["p-c1", "p-c2", "p-c3", "p-c4"])

        let split = AgentAttention.split(snap, workspaces: snap.workspaces, sort: .herdr, urgent: [], pin: nil, under: under)
        XCTAssertEqual(split.working.map(\.id), ["t-main"])
        XCTAssertTrue(split.settled.isEmpty)
    }

    func testKidTreeRoleAssignment() {
        XCTAssertEqual(KidTreeRole.child(index: 0, count: 1, hasFoldRow: false), .last)
        XCTAssertEqual(KidTreeRole.child(index: 0, count: 1, hasFoldRow: true), .middle)
        XCTAssertEqual(KidTreeRole.child(index: 0, count: 2, hasFoldRow: false), .middle)
        XCTAssertEqual(KidTreeRole.child(index: 1, count: 2, hasFoldRow: false), .last)
        XCTAssertEqual(KidTreeRole.child(index: 1, count: 2, hasFoldRow: true), .middle)
    }

    func testParentFoldHidesWorkingAndDoneKeepsBlockedAndOpen() {
        func pane(_ id: String, tab: String, _ status: String, parent: String? = nil) -> JSONValue {
            var o: [String: JSONValue] = ["pane_id": .string(id), "workspace_id": "w1", "tab_id": .string(tab), "agent": "claude", "agent_status": .string(status)]
            if let parent { o["parent_pane_id"] = .string(parent) }
            return .object(o)
        }
        let tabs = ["lead", "w1", "w2", "w3", "w4", "w5"]
        let snap = HerdrSnapshot(.object([
            "workspaces": .array([.object(["workspace_id": "w1", "label": "proj"])]),
            "tabs": .array(tabs.map { .object(["tab_id": .string($0), "workspace_id": "w1"]) }),
            "panes": .array([
                pane("pl", tab: "lead", "working"),
                pane("s1", tab: "lead", "idle"),
                pane("p1", tab: "w1", "working"),
                pane("p2", tab: "w2", "working"),
                pane("p3", tab: "w3", "done"),
                pane("p4", tab: "w4", "blocked"),
                pane("p5", tab: "w5", "done"),
            ]),
        ]))
        var under: [String: String] = [:]
        for w in tabs.dropFirst() { under[w] = "lead" }
        let kids = AgentAttention.furtherAgents(snap.tab("lead")!, snap, under: under)
        let open = AgentRoute.pane("p5")

        // Expanded parent keeps existing finished-fold logic.
        let expanded = AgentAttention.kidsShown(kids, under: under, open: open, unfolded: false, parentFolded: false)
        XCTAssertEqual(expanded.hidden, 0)
        XCTAssertEqual(expanded.folded, 0)
        XCTAssertEqual(expanded.shown.count, kids.count)

        // Collapsed parent hides working, done, and split children, keeping only blocked and open.
        let collapsed = AgentAttention.kidsShown(kids, under: under, open: open, unfolded: false, parentFolded: true)
        XCTAssertEqual(collapsed.folded, 0)
        XCTAssertEqual(collapsed.hidden, 4)
        XCTAssertEqual(collapsed.shown.map(\.id), ["p4", "p5"])

        // Single working child collapses completely.
        let single = AgentAttention.kidsShown(kids.filter { $0.id == "p1" }, under: under, open: nil, unfolded: false, parentFolded: true)
        XCTAssertTrue(single.shown.isEmpty)
        XCTAssertEqual(single.folded, 0)
        XCTAssertEqual(single.hidden, 1)

        // Storage encoding round-trip.
        let encoded = AgentAttention.encodeFoldedParents(["t2", "t1", ""])
        XCTAssertEqual(encoded, "t1\nt2")
        XCTAssertEqual(AgentAttention.decodeFoldedParents(encoded), Set(["t1", "t2"]))
    }

    func testHerdrLeadWithWorkingChildrenStaysWorking() {
        let snap = HerdrSnapshot(.object([
            "workspaces": .array([.object(["workspace_id": "w1", "label": "alma"])]),
            "tabs": .array([
                .object(["tab_id": "t-lead", "workspace_id": "w1"]),
                .object(["tab_id": "t-sleep", "workspace_id": "w1"]),
                .object(["tab_id": "t-shell", "workspace_id": "w1"]),
                .object(["tab_id": "t-idle", "workspace_id": "w1"]),
            ]),
            "panes": .array([
                .object(["pane_id": "p-lead", "workspace_id": "w1", "tab_id": "t-lead", "agent": "claude", "agent_status": "done"]),
                .object(["pane_id": "p-sleep", "workspace_id": "w1", "tab_id": "t-sleep", "agent": "claude", "agent_status": "idle", "sleeping": .bool(true)]),
                .object(["pane_id": "p-shell", "workspace_id": "w1", "tab_id": "t-shell", "agent_status": "idle"]),
                .object(["pane_id": "p-idle", "workspace_id": "w1", "tab_id": "t-idle", "agent": "codex", "agent_status": "idle"]),
            ]),
        ]))
        let activeLeads: Set<String> = ["p-lead", "p-sleep", "p-shell"]
        let split = AgentAttention.split(snap, workspaces: snap.workspaces, sort: .herdr, urgent: [], pin: nil, activeLeadPanes: activeLeads)
        XCTAssertEqual(split.working.map(\.id), ["t-lead"])
        XCTAssertEqual(split.settled.map(\.id), ["t-sleep", "t-shell", "t-idle"])
    }

    /// One walk over the panes says what asking tab by tab says: workers'
    /// work counts for their lead, a sleeping agent and a shell for nobody
    /// (postmortem/688).
    func testOneWalkAgreesWithAskingEachTab() {
        let states = ["working", "idle", "blocked", "done", "working"]
        var tabs: [JSONValue] = [], panes: [JSONValue] = []
        var under: [String: String] = [:], leads = Set<String>()
        for i in 0..<60 {
            let tab = "t\(i)"
            tabs.append(.object(["tab_id": .string(tab), "workspace_id": "w1"]))
            // Tabs 40… are workers, some of a tab with nothing of its own to do.
            if i >= 40 { under[tab] = "t\((i * 7) % 40)" }
            for n in 0..<(i % 3) {
                let id = "p\(i)-\(n)"
                var pane: [String: JSONValue] = ["pane_id": .string(id), "workspace_id": "w1", "tab_id": .string(tab), "agent_status": .string(states[(i + n) % 5])]
                if (i + n) % 4 != 0 { pane["agent"] = "claude" }
                if (i + n) % 7 == 0 { pane["sleeping"] = .bool(true) }
                if i % 11 == 1 { leads.insert(id) }
                panes.append(.object(pane))
            }
        }
        let snap = HerdrSnapshot(.object([
            "workspaces": .array([.object(["workspace_id": "w1", "label": "alma"])]), "tabs": .array(tabs), "panes": .array(panes),
        ]))
        let none: [String: String] = [:], quiet = Set<String>()
        for (nest, active) in [(none, quiet), (under, quiet), (none, leads), (under, leads)] {
            let busy = AgentAttention.workingHomes(snap, under: nest, activeLeadPanes: active)
            let rows = snap.tabs.filter { nest[$0.id] == nil }
            for tab in rows {
                XCTAssertEqual(busy.contains(tab.id), AgentAttention.isWorking(tab, snap, under: nest, activeLeadPanes: active), tab.id)
            }
            let split = AgentAttention.split(snap, workspaces: snap.workspaces, sort: .herdr, urgent: [], pin: nil, under: nest, activeLeadPanes: active)
            XCTAssertEqual(split.working.map(\.id), rows.filter { busy.contains($0.id) }.map(\.id))
            XCTAssertEqual(split.working.count + split.settled.count, rows.count)
            XCTAssertFalse(split.working.isEmpty)
        }
    }

    func testWorkersStandInTheTabsOrder() {
        let snap = Self.snapshot(["a", "b", "c", "d", "e"].map { ($0, "w1", "claude", "idle") })
        let under = ["e": "b", "a": "b", "d": "c"]
        XCTAssertEqual(AgentAttention.workers(snap, under: under), ["b": ["a", "e"], "c": ["d"]])
        XCTAssertEqual(AgentAttention.workers(snap, under: [:]), [:])
        XCTAssertEqual(AgentAttention.furtherAgents(snap.tab("b")!, snap, under: under).map(\.id), ["pa", "pe"])
        XCTAssertEqual(AgentAttention.furtherAgents(snap.tab("e")!, snap, under: under).map(\.id), [])
    }

    func testAKeptValueIsMadeAgainOnlyForAnotherKey() {
        let kept = KeptValue<[Int], Int>()
        XCTAssertEqual(kept([1, 2]) { 3 }, 3)
        XCTAssertEqual(kept([1, 2]) { XCTFail("made twice"); return 0 }, 3)
        XCTAssertEqual(kept([2, 2]) { 4 }, 4)
        XCTAssertEqual(kept([1, 2]) { 5 }, 5, "only the last one is kept")
        XCTAssertEqual(kept.made, 3)
    }
}
