#if DEBUG
import SwiftUI

/// herdr design mockups, no pairing (ALMA_DEV_SCREEN=herdr): the real agents
/// list and agent page against a stand-in Mac that answers from fixtures.
/// ALMA_DEV_HERDR_LINK=reconnecting: the Mac doesn't answer, the list is
/// last time's. ALMA_DEV_HERDR_OPEN=<pane>: opens that agent's page.
/// ALMA_DEV_HERDR_LATER=<tab>: that chat is put off until tomorrow 9:00.
/// ALMA_DEV_HERDR_DONE=<tab>[,…]: those chats are marked Done, the first one
/// last; =none: the Mac is too old to keep any (404).
/// ALMA_DEV_HERDR_SEARCH=<query>: the list opens with that search typed.
/// ALMA_DEV_HERDR_NEWWS=1|browse|folders: New Workspace opens (walking the
/// folders, or with More Folders open).
/// ALMA_DEV_HERDR_FOLDERS=<workspace>: that workspace's Folders sheet opens.
/// ALMA_DEV_HERDR_WORKTREE=<workspace>: that workspace's Worktree sheet opens.
/// ALMA_DEV_HERDR_SENT=1: p3's agent has sent files with `alma send`.
/// ALMA_DEV_HERDR_MERMAID=1: p3's reply holds a mermaid flowchart.
/// ALMA_DEV_HERDR_REPLY=1: a reply comes in live 2.5s after a chat opens.
/// ALMA_DEV_HERDR_CODEX=1: p4's calls have all finished and a note follows.
/// ALMA_DEV_HERDR_FOLD=auto|always|never[+thinking]: Settings → Tool calls,
/// and Fold thinking on. ALMA_DEV_HERDR_SETTINGS_FAIL=1: a change isn't taken.
/// ALMA_DEV_HERDR_OPENCODE=1: p5, and a new tab, run OpenCode.
/// ALMA_DEV_HERDR_RECAP=1: a chat of the default fixture has a recap after
/// its first turn, and asking for one makes another after its last reply,
/// 2s on (as Claude Code's away summary); =none: the Mac is too old (404).
/// ALMA_DEV_HERDR_ICONS=1: the Mac found a logo in alma's folder (w1); the
/// other workspaces wear their letter.
/// ALMA_DEV_HERDR_ARCHIVED=open: the Archived page opens; =0: none archived;
/// =many: it opens with enough chats for its search field.
/// ALMA_DEV_HERDR_MANY=1: dozens of chats over two months, with times.
/// ALMA_DEV_HERDR_ANSWERED=1: no chat waits on you; one old one finished.
/// ALMA_DEV_HERDR_FILE_ROOT=<dir>: /api/herdr/file answers from that folder,
/// by file name (the pictures of an ALMA_DEV_HERDR_CHAT_FILE chat).
/// ALMA_DEV_HERDR_BLOCK=<seconds>: p1 works, then asks, that many seconds on.
/// ALMA_DEV_HERDR_READ_MS=<ms>: each screen read takes that long.
/// ALMA_DEV_HERDR_HISTORY=<n>: p1 has n lines above its screen ("hist 0000"
/// on), read with source "recent" as the Mac's scrollback.
/// ALMA_DEV_HERDR_TICK=1: p1's screen gains a line that changes every read,
/// an agent at work.
/// ALMA_DEV_HERDR_TICK=scroll: p1 prints a numbered line ("out 0000" on)
/// four times a second, and its screen is the last rows of them, pushed
/// over /ws/herdr/screen: 60 rows, or the rows the phone asks for while its
/// keyboard is up, as a Mac's pane resized (DevScrollingPane).
/// ALMA_DEV_HERDR_SCHEDSEND=<pane>: a scheduled send waits in that chat,
/// two hours on; =<pane>:sheet: and its sheet opens. The stand-in keeps
/// what PUT/DELETE /api/herdr/scheduled-send set, in the snapshot.
/// ALMA_DEV_HERDR_ECHO=1: a message sent goes as on a real Mac — the pane
/// turns working 1.5s on, the transcript has the message 1.5s after that,
/// a reply follows 2.5s later and the pane is done. =queue: the agent works
/// on, and what is sent meanwhile waits in its queue; it takes one in every
/// few seconds, and has it in the transcript a moment before the queue
/// lets it go; Edit takes back all that waits. ALMA_DEV_HERDR_ECHO_NEW=1: nothing was said before.
/// ALMA_DEV_HERDR_ECHO_FAIL=<seconds>[:<word>]: a send is refused after that
/// long, or only one with the word in it.
/// With ALMA_DEV_HERDR_NEWTAB, the new chat's first message starts the agent
/// in as many ms as ALMA_DEV_HERDR_WT_MS says (2400 by default), its steps
/// told on the way, and opens as p3, which then echoes it.
/// Rewind's points, preview and rewind answer for every chat (rewindRoute).
/// ALMA_DEV_TRANSLATE_URL=<alma-server>: live translation is asked of it;
/// =fake: the stand-in answers "（译）" + the text itself.
/// ALMA_DEV_TRANSLATE_HOLD=<seconds>: each answer takes that long (the
/// original shimmers meanwhile).
struct DevHerdrSurface: View {
    @AppEnvironment private var app
    @State private var path: [String] = []
    @State private var started = false

    /// ALMA_DEV_HERDR_SPLIT=1: the app's own split view instead (an iPad,
    /// a phone held sideways), the agents list in its sidebar and the
    /// ALMA_DEV_HERDR_OPEN pane beside it, as a tapped notification opens it.
    private let split = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_SPLIT"] == "1"
    /// ALMA_DEV_HERDR_SETTINGS=1: Settings over it, as ThreadsView opens it
    /// (live translation's languages and model, said by the stand-in Mac).
    @State private var showSettings = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_SETTINGS"] == "1"

    var body: some View {
        Group {
            if split {
                if started { ThreadsView() } else { Color.clear }
            } else {
                NavigationStack(path: $path) {
                    AgentsHomeView()
                        .navigationDestination(for: String.self) { AgentRoute.page(for: $0) }
                }
            }
        }
        .sheet(isPresented: $showSettings) { SettingsView() }
        // The More menu's pages, opened as ThreadsView opens them.
        .onChange(of: app.requestedThreadId) { _, id in
            guard !split, let id, AgentRoute.isAgentPage(id) else { return }
            app.requestedThreadId = nil
            path = [id]
        }
        .onAppear {
            // A pairing left in the simulator's keychain starts the real
            // model first; the stand-in Mac replaces it.
            guard !started else { return }
            started = true
            // Each run starts with empty message fields.
            for key in UserDefaults.standard.dictionaryRepresentation().keys where key.contains("agent.composer.drafts") {
                UserDefaults.standard.removeObject(forKey: key)
            }
            // …and on every space, whichever the last run picked.
            UserDefaults.standard.removeObject(forKey: MacScope.active("agents.workspace"))
            // …and on every computer.
            UserDefaults.standard.removeObject(forKey: "agents.computer")
            // …with Done folded, as on a new phone.
            UserDefaults.standard.removeObject(forKey: "agents.doneFolded")
            let env = ProcessInfo.processInfo.environment
            // ALMA_DEV_SCREEN_TEXT=reset: a pane's screen at the default text
            // size and layout; =fit|original|reflow: at that layout.
            if let text = env["ALMA_DEV_SCREEN_TEXT"] {
                UserDefaults.standard.removeObject(forKey: TerminalTextSize.defaultsKey)
                if let mode = TerminalWidthMode(rawValue: text) {
                    UserDefaults.standard.set(mode.rawValue, forKey: "agents.screen.layout")
                } else {
                    UserDefaults.standard.removeObject(forKey: "agents.screen.layout")
                }
            }
            let backend = FakeHerdrBackend(reachable: env["ALMA_DEV_HERDR_LINK"] != "reconnecting")
            app.useBackendForTesting(backend)
            if FakeSideChatBackend.enabled {
                let side = FakeSideChatBackend(behind: backend)
                app.useBackendForTesting(side)
                app.devListen(side)
            }
            if !FakeHerdrBackend.macSettings.isEmpty { app.devSeedSettings(.object(FakeHerdrBackend.macSettings)) }
            app.devUseAgents(AgentsModel(backend: backend), snapshot: env["ALMA_DEV_HERDR_LINK"] == "reconnecting" ? DevHerdrFixture.snapshot : nil)
            // ALMA_DEV_HERDR_PEERS=Studio,Old iMac!: more paired computers
            // beside the one on screen, with the same herdr ids and other
            // chats; one ending in "!" doesn't answer, its last state kept.
            for (i, raw) in (env["ALMA_DEV_HERDR_PEERS"] ?? "").split(separator: ",").enumerated() {
                let offline = raw.hasSuffix("!")
                let name = raw.trimmingCharacters(in: CharacterSet(charactersIn: "! "))
                let snapshot = DevHerdrFixture.peer(i)
                let peer = FakeHerdrBackend(reachable: !offline, snapshot: snapshot, name: name)
                let link = PairingLink(target: URL(string: "https://peer\(i).local")!, e2e: false, code: "")
                app.devUsePeer(Pairing(id: "dev-peer-\(i)", link: link, pairedAt: .now, name: name), AgentsModel(backend: FakeSideChatBackend.enabled ? FakeSideChatBackend(behind: peer) : peer),
                               snapshot: offline ? snapshot : nil)
                app.devSetPresence("dev-peer-\(i)", offline ? .offline : .online)
            }
            // ALMA_DEV_HERDR_PAIRED=1: the stand-in Mac ("Mac mini") and the
            // peers as paired computers, for the device menu.
            if env["ALMA_DEV_HERDR_PAIRED"] == "1" {
                let link = PairingLink(target: URL(string: "https://here.local")!, e2e: false, code: "")
                app.devSeedPairings(Pairing(id: "dev-here", link: link, pairedAt: .now, name: "Mac mini"))
            }
            // ALMA_DEV_HERDR_HIDDEN=ship,…: those Features to Show are off.
            if let hidden = env["ALMA_DEV_HERDR_HIDDEN"] {
                let ids = hidden.split(separator: ",").map { JSONValue.string(String($0)) }
                app.devSeedSettings(.object(["general": .object(["hiddenFeatures": .array(ids)])]))
            }
            if ["open", "many"].contains(env["ALMA_DEV_HERDR_ARCHIVED"] ?? "") { path = [AgentRoute.archived] }
            // ALMA_DEV_HERDR_ROUTE=<route>: that page open, e.g. herdr-ws:w1 (one space's chats).
            if let route = env["ALMA_DEV_HERDR_ROUTE"] { path = [route] }
            // ALMA_DEV_HERDR_NEWTAB=<workspace>: a new tab is opened there a
            // second in, as its + does (a worktree's page while it's made).
            if let ws = env["ALMA_DEV_HERDR_NEWTAB"] {
                Task { @MainActor in
                    try? await Task.sleep(for: .seconds(1))
                    for _ in 0..<50 where app.agentFleet(only: nil)?.snapshot.workspace(ws) == nil {
                        try? await Task.sleep(for: .milliseconds(100))
                    }
                    guard let agents = app.agentFleet(only: nil), let w = agents.snapshot.workspace(ws) else { return }
                    AgentsHomeView.devStart((env["ALMA_DEV_HERDR_OPENCODE"] ?? "").isEmpty ? .claude : .opencode, in: w, agents: agents, app: app)
                    // ALMA_DEV_HERDR_NEWTAB_PHOTO=1: a photo already on it.
                    guard env["ALMA_DEV_HERDR_NEWTAB_PHOTO"] == "1" else { return }
                    let photo = UIGraphicsImageRenderer(size: CGSize(width: 192, height: 192)).image { c in
                        UIColor.systemTeal.setFill()
                        c.fill(CGRect(x: 0, y: 0, width: 192, height: 192))
                    }
                    for c in WorktreeCreations.shared.items.values where c.attachments.isEmpty {
                        c.attachments = [.init(thumbnail: photo, path: "/tmp/photo.jpg")]
                    }
                }
            }
            // ALMA_DEV_HERDR_STARTING=<n>[:fail]: a new worktree chat whose
            // first message went, its first n steps reported (and the last
            // failing), for shots of the card under it.
            if let raw = env["ALMA_DEV_HERDR_STARTING"], let n = Int(raw.split(separator: ":").first ?? "") {
                let fail = raw.hasSuffix(":fail")
                let creations = WorktreeCreations.shared
                let route = creations.begin(
                    title: "alma", agentName: "Claude", base: "main", lazy: true, agent: .claude,
                    make: { _, _, onStep in
                        let steps: [(String, String, Double)] = [
                            ("repo", "alma", 0.3), ("fetch", "origin", 1.2), ("base", "main", 0.3),
                            ("dir", "~/dev/wt/alma-claude-3f2a", 0.35), ("branch", "claude/3f2a", 0.4),
                            ("open", "", 0.4), ("agent", "Claude", 0.5), ("send", "", 0.5),
                        ]
                        for (step, detail, wait) in steps.prefix(n) {
                            await onStep(WorktreeStep(step: step, detail: detail))
                            try await Task.sleep(for: .seconds(wait))
                        }
                        if fail { throw AgentError(message: "fatal: a branch named 'claude/3f2a' already exists") }
                        try await Task.sleep(for: .seconds(3600))
                        return nil
                    },
                    open: { _, _ in }, failedAway: { _ in }
                )
                if let id = route.split(separator: ":", maxSplits: 1).last, let c = creations.items[String(id)] {
                    creations.submit(c, text: "Fix the flaky login test")
                }
                path = [route]
            }
            if let pane = env["ALMA_DEV_HERDR_OPEN"] {
                // ALMA_DEV_HERDR_OPEN_AFTER: push it a few seconds in, as a
                // tap would, to record the push.
                if let delay = Double(env["ALMA_DEV_HERDR_OPEN_AFTER"] ?? "") {
                    Task { @MainActor in
                        try? await Task.sleep(for: .seconds(delay))
                        path = [AgentRoute.pane(pane)]
                    }
                } else if split {
                    app.requestedThreadId = AgentRoute.pane(pane)
                } else {
                    path = [AgentRoute.pane(pane)]
                }
            }
            let laterKey = MacScope.active("agents.later")
            UserDefaults.standard.removeObject(forKey: laterKey)
        }
    }
}

/// The fixed Mac the mockups show: three spaces, agents in every state.
enum DevHerdrFixture {
    static let snapshot: JSONValue = {
        func tab(_ id: String, _ ws: String, _ n: Int, _ label: String, _ status: String) -> JSONValue {
            ["tab_id": .string(id), "workspace_id": .string(ws), "number": .number(Double(n)), "label": .string(label), "agent_status": .string(status)]
        }
        func pane(_ id: String, _ tab: String, _ ws: String, _ agent: String, _ status: String, _ cwd: String, _ turn: String, kind: String? = nil, minutesAgo: Double? = nil, asleep: Bool = false) -> JSONValue {
            var p: [String: JSONValue] = ["pane_id": .string(id), "tab_id": .string(tab), "workspace_id": .string(ws), "agent": .string(agent),
                                          "agent_status": .string(status), "cwd": .string(cwd), "turn_title": .string(turn),
                                          "agent_session": ["agent": .string(agent), "kind": "id", "value": .string("s-" + id)]]
            if let kind { p["blocked_kind"] = .string(kind) }
            if asleep { p["sleeping"] = true }
            if let minutesAgo { p["last_active"] = .number((Date.now.timeIntervalSince1970 - minutesAgo * 60) * 1000) }
            return .object(p)
        }
        // ALMA_DEV_HERDR_AGY=1: Antigravity refused the turn (p9); only
        // its screen says why.
        let agy = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_AGY"] == "1"
        var tabs: [JSONValue] = [
            tab("t1", "w1", 1, "Fix the iOS archive", "blocked"),
            tab("t3", "w1", 2, "Settings redesign", "done"),
            tab("t4", "w1", 3, "Flaky UI tests", "working"),
            tab("t6", "w1", 4, "Release notes", "idle"),
            tab("t7", "w1", 5, "Migrate the KV store", "idle"),
            tab("t2", "w2", 1, "Ship relay 1.4", "blocked"),
            tab("t5", "w2", 2, "Docs search", "working"),
            tab("t8", "w3", 1, "Landing page copy", "idle"),
        ]
        let offer = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_OFFER"] == "1"
        var panes: [JSONValue] = [
            // ALMA_DEV_HERDR_OFFER=1: p1's turn is over, ending on offers.
            offer ? pane("p1", "t1", "w1", "claude", "done", "/Users/me/alma", "Rebuild the vendored SQLite")
                  : pane("p1", "t1", "w1", "claude", "blocked", "/Users/me/alma", "Rebuild the vendored SQLite", kind: "approve"),
            pane("p3", "t3", "w1", "claude", "done", "/Users/me/alma", "Group the settings by use"),
            pane("p4", "t4", "w1", "claude", "working", "/Users/me/alma", "Find why the menu test flakes"),
            // Idle a while: the Mac quit its agent and kept the tab (asleep).
            pane("p6", "t6", "w1", "claude", "idle", "/Users/me/alma", "Draft notes for 0.4.670", asleep: !DevFlags.siteShots),
            // Codex quit mid-turn: the pane is a shell again.
            ["pane_id": "p7", "tab_id": "t7", "workspace_id": "w1", "agent_status": "unknown", "cwd": "/Users/me/alma",
             "terminal_title_stripped": "zsh", "agent_exited": ["agent": "codex", "at": 1_700_000_000_000]],
            pane("p2", "t2", "w2", "codex", "blocked", "/Users/me/magpie", "Pick the rollout region", kind: "ask"),
            pane("p5", "t5", "w2", FakeHerdrBackend.openCode.isEmpty ? "codex" : "opencode", "working", "/Users/me/magpie", "Index the docs for search"),
            pane("p8", "t8", "w3", "claude", "idle", "/Users/me/website", "Rewrite the hero", asleep: !DevFlags.siteShots),
        ]
        // The shots on alma.now: no quit agent.
        if DevFlags.siteShots {
            tabs.removeAll { $0["tab_id"]?.string == "t7" }
            panes.removeAll { $0["pane_id"]?.string == "p7" }
        }
        // ALMA_DEV_HERDR_TREE=1: nested child agents under Working chats
        // (both direct children and a folded finished summary row).
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_TREE"] == "1" {
            func kidPane(_ id: String, _ tab: String, _ ws: String, _ agent: String, _ status: String, _ cwd: String, _ title: String, _ parent: String) -> JSONValue {
                ["pane_id": .string(id), "tab_id": .string(tab), "workspace_id": .string(ws), "agent": .string(agent),
                 "agent_status": .string(status), "cwd": .string(cwd), "terminal_title_stripped": .string(title),
                 "turn_title": .string(title), "parent_pane_id": .string(parent),
                 "agent_session": ["agent": .string(agent), "kind": "id", "value": .string("sess-\(id)")]]
            }
            tabs.append(tab("t4a", "w1", 20, "Fix iPad scroll", "working"))
            tabs.append(tab("t4b", "w1", 21, "Fix herdr tree agent sync", "working"))
            panes.append(kidPane("p4a", "t4a", "w1", "pi", "working", "/Users/me/alma", "Fix iPad scroll", "p4"))
            panes.append(kidPane("p4b", "t4b", "w1", "pi", "working", "/Users/me/alma", "Fix herdr tree agent sync", "p4"))
            tabs.append(tab("t5a", "w2", 22, "Index API docs", "working"))
            tabs.append(tab("t5b", "w2", 23, "Index CLI docs", "done"))
            tabs.append(tab("t5c", "w2", 24, "Index guides", "done"))
            panes.append(kidPane("p5a", "t5a", "w2", "claude", "working", "/Users/me/magpie", "Index API docs", "p5"))
            panes.append(kidPane("p5b", "t5b", "w2", "claude", "done", "/Users/me/magpie", "Index CLI docs", "p5"))
            panes.append(kidPane("p5c", "t5c", "w2", "claude", "done", "/Users/me/magpie", "Index guides", "p5"))
        }
        // ALMA_DEV_HERDR_MANY=1: a Mac with dozens of chats, unnamed tabs
        // (herdr's numbers), each saying when it last moved, over two months.
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_MANY"] == "1" {
            let topics = ["Fix the login redirect", "Speed up the sidebar", "Port the search to Go", "Why does CI hang", "Dark mode contrast",
                          "Add PDF export", "Trim the bundle", "Retry on 429", "Clean up the logger", "Upgrade to Node 22", "Crash on resume",
                          "Widget timeline", "Keyboard shortcuts", "Docs for the relay", "Localize the onboarding", "Tune the vector index",
                          "Memory leak in the pager", "Split the settings page", "Read Aloud voices", "Thread export to Markdown"]
            let spaces = [("w1", "/Users/me/alma"), ("w1", "/Users/me/alma"), ("w2", "/Users/me/magpie"), ("w3", "/Users/me/website")]
            for i in 0..<44 {
                let id = "L\(i)", (ws, cwd) = spaces[i % spaces.count]
                // Denser near now: minutes today, then days, then weeks.
                let minutes = Double(i * i) * 45 + 20
                let status = i == 1 ? "done" : i == 3 ? "done" : "idle"
                tabs.append(tab("t" + id, ws, 140 + i, "\(140 + i)", status))
                panes.append(pane("p" + id, "t" + id, ws, i % 3 == 0 ? "codex" : "claude", status, cwd, topics[i % topics.count], minutesAgo: minutes))
            }
            panes = panes.map { p in
                guard p["last_active"] == nil, case .object(var o) = p else { return p }
                o["last_active"] = .number((Date.now.timeIntervalSince1970 - 5 * 60) * 1000)
                return .object(o)
            }
        }
        // ALMA_DEV_HERDR_ANSWERED=1: nothing waits on you, and the one
        // finished chat is a month old, far down the list.
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_ANSWERED"] == "1" {
            func answered(_ v: JSONValue) -> JSONValue {
                guard case .object(var o) = v else { return v }
                let old = o["tab_id"] == "tL30"
                if old {
                    o["agent_status"] = "done"
                    if o["pane_id"] != nil { o["turn_title"] = "Find the month-old crash" }
                } else if o["agent_status"] == "blocked" || o["agent_status"] == "done" {
                    o["agent_status"] = "idle"
                    o["blocked_kind"] = nil
                }
                // An agent that quit mid-turn waits on you too.
                o["agent_exited"] = nil
                return .object(o)
            }
            tabs = tabs.map(answered)
            panes = panes.map(answered)
        }
        if agy {
            tabs.append(tab("t9", "w2", 3, "Try Antigravity", "done"))
            panes.append(pane("p9", "t9", "w2", "agy", "done", "/Users/me/magpie", "测试一下"))
        }
        var spaces: [JSONValue] = [
            ["workspace_id": "w1", "label": "alma", "tab_count": 5, "extra_dirs": ["/Users/me/alma-server", "/Users/me/design-tokens"],
             "git_repo": true, "worktree_setting": ["on": true, "base": "main"]],
            ["workspace_id": "w2", "label": "magpie", "tab_count": 2],
            ["workspace_id": "w3", "label": "website", "tab_count": 1],
        ]
        // ALMA_DEV_HERDR_ACCOUNTS=1: a workspace of Herdr Core's, where Claude
        // Code can start on a second login.
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_ACCOUNTS"] == "1" {
            spaces.append(["workspace_id": "hc:w7", "label": "relay", "tab_count": 0])
        }
        // ALMA_DEV_HERDR_SPACES=1: a Mac with many workspaces, for the
        // workspace styles (chips, cards, deck); one waits on you.
        // "deep" has them in folders of folders, for the tree.
        let many = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_SPACES"]
        if many == "1" || many == "deep" {
            let over = many == "deep" ? ["lab/", "lab/x/", "lab/x/", "work/", "work/", "", "work/airpods/"] : []
            for (i, name) in ["nextai-translator", "x-rewind", "x-hands", "naive-ai", "glean", "airpods", "cumora"].enumerated() {
                let ws = "w\(i + 4)", status = i == 4 ? "blocked" : i == 1 ? "working" : "idle"
                spaces.append(["workspace_id": .string(ws), "label": .string(name), "tab_count": 1])
                tabs.append(tab("ts\(i)", ws, 1, name, status))
                panes.append(pane("ps\(i)", "ts\(i)", ws, "claude", status, "/Users/me/" + (over.isEmpty ? "" : over[i]) + name, "Look around " + name))
            }
        }
        return [
            "version": "0.9.0",
            "workspaces": .array(spaces),
            "tabs": .array(tabs),
            "panes": .array(panes),
        ]
    }()

    /// Another paired computer (ALMA_DEV_HERDR_PEERS): herdr's own ids, the
    /// same as the first's (t1, p1, w1…), over other work.
    static func peer(_ i: Int) -> JSONValue {
        func tab(_ id: String, _ ws: String, _ n: Int, _ label: String, _ status: String) -> JSONValue {
            ["tab_id": .string(id), "workspace_id": .string(ws), "number": .number(Double(n)), "label": .string(label), "agent_status": .string(status)]
        }
        func pane(_ id: String, _ tab: String, _ ws: String, _ agent: String, _ status: String, _ cwd: String, _ turn: String, kind: String? = nil, minutesAgo: Double) -> JSONValue {
            var p: [String: JSONValue] = ["pane_id": .string(id), "tab_id": .string(tab), "workspace_id": .string(ws), "agent": .string(agent),
                                          "agent_status": .string(status), "cwd": .string(cwd), "turn_title": .string(turn),
                                          "agent_session": ["agent": .string(agent), "kind": "id", "value": .string("s\(i)-" + id)],
                                          "last_active": .number((Date.now.timeIntervalSince1970 - minutesAgo * 60) * 1000)]
            if let kind { p["blocked_kind"] = .string(kind) }
            return .object(p)
        }
        let sets: [(spaces: [(String, String)], chats: [(String, String, String, String, String?)])] = [
            ([("w1", "ml-lab"), ("w2", "infra")],
             [("w1", "codex", "blocked", "Train the reranker on the new set", "approve"),
              ("w1", "claude", "working", "Profile the eval loop", nil),
              ("w2", "claude", "done", "Rotate the TLS certificates", nil)]),
            ([("w1", "photos")],
             [("w1", "claude", "done", "Dedupe the 2019 library", nil),
              ("w1", "codex", "idle", "Tag the trip albums", nil)]),
        ]
        let set = sets[i % sets.count]
        var tabs: [JSONValue] = [], panes: [JSONValue] = []
        for (n, c) in set.chats.enumerated() {
            let id = "\(n + 1)", folder = set.spaces.first { $0.0 == c.0 }?.1 ?? "work"
            tabs.append(tab("t" + id, c.0, n + 1, c.3, c.2))
            panes.append(pane("p" + id, "t" + id, c.0, c.1, c.2, "/Users/me/" + folder, c.3, kind: c.4, minutesAgo: Double(n * 7 + 3 + i * 40)))
        }
        return [
            "version": "0.9.0",
            "workspaces": .array(set.spaces.map { ws in ["workspace_id": .string(ws.0), "label": .string(ws.1), "tab_count": .number(Double(set.chats.filter { $0.0 == ws.0 }.count))] }),
            "tabs": .array(tabs),
            "panes": .array(panes),
        ]
    }

    /// Chats the Mac archived: two idle ones it closed, one closed by hand.
    static var archived: [JSONValue] {
        func chat(_ id: String, _ hoursAgo: Double, _ reason: String, _ ws: String, _ label: String, _ tab: String, _ title: String, _ agent: String) -> JSONValue {
            ["id": .string(id), "archived_at": .number((Date.now.timeIntervalSince1970 - hoursAgo * 3600) * 1000), "reason": .string(reason),
             "workspace_id": .string(ws), "workspace": .string(label), "folder": .string("/Users/me/" + label), "tab": .string(tab),
             "title": .string(title), "agent": .string(agent), "session": .string("s-" + id), "cwd": .string("/Users/me/" + label),
             "args": [], "last_active_at": .number((Date.now.timeIntervalSince1970 - (hoursAgo + 4) * 3600) * 1000)]
        }
        return [
            chat("a1", 0.4, "auto", "w1", "alma", "Sidebar polish", "Tighten the sidebar row spacing", "claude"),
            chat("a2", 5, "manual", "w2", "magpie", "Relay metrics", "Chart the relay's reconnects", "codex"),
            chat("a3", 26, "auto", "w1", "alma", "", "", "pi"),
        ] + (ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_ARCHIVED"] != "many" ? [] : [
            chat("a4", 50, "manual", "w1", "alma", "", "Fix the upload retry", "claude"),
            chat("a5", 75, "manual", "w2", "magpie", "", "Draft the release notes", "codex"),
            chat("a6", 99, "manual", "w1", "alma", "", "Why the build is slow", "claude"),
        ])
    }

    /// Each chat's goal and loop (GET /api/herdr/ongoing), with
    /// ALMA_DEV_HERDR_GOAL set: p3 a Claude Code goal at work and a loop,
    /// p4 a loop alone, p8 a goal met, p2 a Codex goal paused on its budget,
    /// p5 a Codex goal at work. `=sheet` opens p-whatever's sheet, `=editor`
    /// and `=loop` its editor, for shots.
    static var ongoing: JSONValue {
        let now = Date.now.timeIntervalSince1970 * 1000
        func ago(_ minutes: Double) -> JSONValue { .number(now - minutes * 60_000) }
        func check(_ minutes: Double, _ met: Bool, _ reason: String) -> JSONValue {
            ["at": ago(minutes), "met": .bool(met), "reason": .string(reason)]
        }
        let loop: JSONValue = ["prompt": "/babysit-prs", "every": 1800, "cron": .null, "next": .number(now + 9 * 60_000),
                               "runs": 4, "since": ago(92), "last": ago(21)]
        return [
            "p3": ["goal": ["objective": "All tests in AlmaTests pass on the iOS 27.2 simulator, and the archive builds without warnings.",
                            "status": "active", "since": ago(32), "at": ago(3), "checks": 3,
                            "last": check(3, false, "HerdrFleetTests still fails: testSplitScopes expects two members but the fleet built one, since the second computer's snapshot arrived after the assertion. The archive step was not reached."),
                            "earlier": [check(14, false, "Two suites fail: HerdrFleetTests and ThreadLedgerTests."),
                                        check(25, false, "The build fails: AgentGoal.swift has a missing import.")]],
                   "loop": loop],
            "p4": ["goal": .null, "loop": ["prompt": "Check CI on the open PRs and fix what failed.", "every": .null, "cron": "*/15 * * * *",
                                           "next": .number(now + 6 * 60_000), "runs": 11, "since": ago(180), "last": ago(9)]],
            "p8": ["goal": ["objective": "The release notes list every fix since 0.4.670.", "status": "met", "since": ago(70), "at": ago(41), "checks": 2,
                            "last": check(41, true, "Every fix since 0.4.670 is listed under Fixes."), "earlier": []], "loop": .null],
            "p2": ["goal": ["objective": "Ship relay 1.4: the FCM path works end to end and the deploy is verified.", "status": "budget_limited",
                            "since": ago(130), "at": ago(12), "checks": 0, "last": .null, "earlier": [],
                            "tokenBudget": 500_000, "tokensUsed": 500_000, "timeUsedSeconds": 5_400], "loop": .null],
            "p5": ["goal": ["objective": "Deflake the menu test: 20 runs in a row pass.", "status": "active",
                            "since": ago(18), "at": ago(2), "checks": 0, "last": .null, "earlier": [],
                            "tokenBudget": 500_000, "tokensUsed": 182_000, "timeUsedSeconds": 1_080], "loop": .null],
        ]
    }

    /// The PR each pane's folder is on, one in every state the badge shows.
    /// The models GET /api/herdr/models lists for Claude Code.
    static let launchModels: [JSONValue] = [
        ["id": "opus", "label": "Opus"],
        ["id": "opus[1m]", "label": "Opus (1M context)"],
        ["id": "sonnet", "label": "Sonnet"],
        ["id": "sonnet[1m]", "label": "Sonnet (1M context)"],
        ["id": "opusplan", "label": "Opus Plan Mode", "description": "Opus while planning, Sonnet while doing"],
        ["id": "haiku", "label": "Haiku", "efforts": []],
    ]

    /// A project's logo as GET /api/herdr/workspace-icons sends one.
    @MainActor static func logo() -> String {
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        let png = UIGraphicsImageRenderer(size: CGSize(width: 64, height: 64), format: format).pngData { c in
            UIColor(red: 0.16, green: 0.45, blue: 0.86, alpha: 1).setFill()
            c.fill(CGRect(x: 0, y: 0, width: 64, height: 64))
            UIColor.white.setFill()
            c.cgContext.fillEllipse(in: CGRect(x: 16, y: 16, width: 32, height: 32))
        }
        return "data:image/png;base64," + png.base64EncodedString()
    }

    /// GET /api/herdr/landed: p1 has uncommitted changes beside its PR, p5's
    /// branch is 3 commits ahead of origin/main, p8's work is all in.
    /// ALMA_DEV_HERDR_LANDED=none turns the route off.
    static let landed: JSONValue = {
        func l(_ state: String, _ branch: String, ahead: Int = 0, changes: Int = 0) -> JSONValue {
            ["state": .string(state), "branch": .string(branch), "base": "origin/main", "ahead": .number(Double(ahead)), "changes": .number(Double(changes))]
        }
        // On alma.now p1's row keeps its whole title.
        if DevFlags.siteShots { return ["p3": l("landed", "settings-redesign"), "p5": l("ahead", "search-index", ahead: 3), "p8": l("landed", "main")] }
        return [
            "p1": l("dirty", "fix-ios-archive", ahead: 1, changes: 2),
            "p3": l("landed", "settings-redesign"),
            "p5": l("ahead", "search-index", ahead: 3),
            "p2": l("ahead", "relay-1.4", ahead: 1),
            "p8": l("landed", "main"),
        ]
    }()

    static let prs: JSONValue = {
        func pr(_ n: Int, _ title: String, _ branch: String, state: String = "OPEN", checks: JSONValue, draft: Bool = false) -> JSONValue {
            ["number": .number(Double(n)), "url": .string("https://github.com/me/alma/pull/\(n)"), "title": .string(title), "state": .string(state),
             "draft": .bool(draft), "branch": .string(branch), "base": "main", "checks": checks, "mergeable": "MERGEABLE"]
        }
        return [
            // ALMA_DEV_HERDR_TITLE: p1's PR (its chat's title) named otherwise.
            "p1": pr(812, ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_TITLE"] ?? "Fix the iOS archive", "fix-ios-archive", checks: "failure"),
            "p3": pr(808, "Group the settings by use", "settings-redesign", checks: "success"),
            "p4": pr(815, "Deflake the menu test", "flaky-ui", checks: "pending"),
            "p6": pr(816, "Release notes for 0.4.670", "notes-670", checks: .null, draft: true),
            "p2": pr(77, "Relay 1.4", "relay-1.4", state: "MERGED", checks: "success"),
        ]
    }()

    /// One "now" for the run: asked again, a chat that hasn't moved says the
    /// same times, as a computer's does. Off the clock, every answer was a
    /// changed one, and the page was drawn again for it.
    private static let now = Date()

    static func iso(_ secondsAgo: Double) -> JSONValue {
        .string(ISO8601DateFormatter().string(from: now.addingTimeInterval(-secondsAgo)))
    }

    /// Antigravity's chat when it refused the turn: the message sent, no reply.
    static var agyChat: JSONValue {
        ["start": 0, "end": 4000, "items": [["id": "g1", "kind": "user", "time": iso(60), "text": "测试一下"]]]
    }

    /// Antigravity's terminal then: the reason is only here.
    static let agyScreen = """
          ▄▀▀▄        Antigravity CLI 1.5.10
         ▀▀▀▀▀▀       me@example.com (Antigravity Starter Quota)
        ▀▀▀▀▀▀▀▀      Gemini 3.8 Flash (High)
    ────────────────────────────────────────────────────────────
    > 测试一下
    ⚠ This service has been disabled in this account for violation of Terms of Service. Please submit an appeal to continue using this product.
    Error ID: 19fb867c-c336-456b-b6cd-69ba8552f134-1
    ────────────────────────────────────────────────────────────
    >
    ────────────────────────────────────────────────────────────
    ? for shortcuts                       auto · Gemini 3.8 Flash · high
    """

    /// p1's first ask. Under ALMA_DEV_BOARD_PANE it was a card's task, and
    /// carries what the Mac's Alma adds under it (board.ts cardPrompt).
    static var cardAsk: String {
        let ask = "The archive fails on CI since the deployment target went to 17. Find out why and fix it."
        guard ProcessInfo.processInfo.environment["ALMA_DEV_BOARD_PANE"] != nil else { return ask }
        return ask + BoardContext.marker + """
         Added by Alma; the task is everything above the line.
        You are the chat of card c4 "Fix the iOS archive" on the board "Alma" (b_alma), in the column In progress (doing).
        It runs in: workspace alma, agent claude.
        Other open cards on this board:
        - To do: c1 "Add a dark variant of the app icon"; c2 "Speed up thread search on big histories"; c3 "Japanese strings for the boards page"
        - In progress: c5 "Deflake the menu test"
        - Review: c6 "Group the settings by use"
        The board, through the `alma board` CLI (run it in your shell; if `alma` is not found, `~/.local/bin/alma`):
        - `alma board card c4` — this card: its board, column, chat and history (`alma board card` alone works from this chat too)
        - `alma board show b_alma` — the whole board
        - `alma board move c4 review` — when your work is done, move this card to Review (Alma also does it when this chat stops)
        """
    }

    /// The chat of the agent asking to run a command.
    /// git's diff of a changed file and of a new one, for the dock's Git tab.
    static let yamlDiff = """
    diff --git a/ios-native/project.yml b/ios-native/project.yml
    index 3b1e2c4..8d0f6a1 100644
    --- a/ios-native/project.yml
    +++ b/ios-native/project.yml
    @@ -4,9 +4,10 @@ options:
       bundleIdPrefix: me.yetone
       deploymentTarget:
    -    iOS: "16.0"
    +    iOS: "17.0"
       createIntermediateGroups: true
     settings:
       base:
    -    SWIFT_VERSION: "5.9"
    +    SWIFT_VERSION: "6.0"
    +    SWIFT_STRICT_CONCURRENCY: complete
         MARKETING_VERSION: "1.69"
    @@ -41,4 +42,4 @@ targets:
         dependencies:
    -      - framework: Vendor/SQLite.xcframework
    +      - framework: Vendor/SQLite/SQLite.xcframework
             embed: true
     
    """
    static let newFileDiff = """
    diff --git a/scripts/build-sqlite.sh b/scripts/build-sqlite.sh
    new file mode 100755
    --- /dev/null
    +++ b/scripts/build-sqlite.sh
    @@ -0,0 +1,6 @@
    +#!/bin/sh
    +set -eu
    +for sdk in iphoneos iphonesimulator; do
    +  xcodebuild -scheme SQLite -sdk "$sdk" -configuration Release build
    +done
    +xcodebuild -create-xcframework -output Vendor/SQLite.xcframework
    """

    /// The one file in a pane's folder (`/api/herdr/files`).
    static let notes = "# Release notes\n\nRun the hard labor skill before shipping a build.\n\nKeep the changelog short.\n\n这一段是中文说明，发布之前请先跑一遍测试。\n"

    /// ALMA_DEV_HERDR_LOOP=1: a /loop's first run and a later one follow.
    /// Recaps of the default chat (ALMA_DEV_HERDR_RECAP): one after the
    /// first turn, and the one a POST makes, after the last reply.
    static var recaps: [JSONValue] {
        [
            ["id": "r1", "time": iso(700), "after": "c0r",
             "text": "Raised the iOS deployment target to 17 in `project.yml` and removed the iOS 16 checks it made dead. Next: the CI archive that started failing after the bump."],
            ["id": "r2", "time": iso(1), "after": "c4",
             "ask": "Raise the deployment target to iOS 17; later, get the failing CI archive to build again",
             "text": "**Goal:** get the iOS archive building on CI again after the move to iOS 17.\n\nThe vendored SQLite framework only had an iOS 15 slice, so the linker skipped it. The agent is rebuilding it for every slice; once that finishes, run the archive again to confirm."],
        ]
    }

    static var chat: JSONValue {
        var items: [JSONValue] = [
                ["id": "c0", "kind": "user", "time": iso(900), "text": "Raise the deployment target to iOS 17."],
                ["id": "c0e1", "kind": "tool", "time": iso(860), "tool": ["id": "e1", "name": "Edit", "done": true, "input": ["file_path": "/Users/me/alma/ios-native/project.yml", "old_string": "  deploymentTarget:\n    iOS: \"16.0\"", "new_string": "  deploymentTarget:\n    iOS: \"17.0\""]]],
                ["id": "c0e2", "kind": "tool", "time": iso(820), "tool": ["id": "e2", "name": "MultiEdit", "done": true, "input": ["file_path": "/Users/me/alma/ios-native/Alma/Chat/ChatView.swift", "edits": [
                    ["old_string": "        if #available(iOS 17, *) {\n            content.scrollPosition(id: $anchor)\n        } else {\n            content\n        }", "new_string": "        content.scrollPosition(id: $anchor)"],
                    ["old_string": "@available(iOS 16, *)\nstruct LegacyAnchor: View {\n    var body: some View { EmptyView() }\n}\n", "new_string": ""],
                ]]]],
                ["id": "c0r", "kind": "assistant", "time": iso(780), "text": "Raised the deployment target to 17 in `project.yml` and dropped the iOS 16 availability checks it made dead."],
                ["id": "c1", "kind": "user", "time": iso(300), "text": .string(cardAsk)],
                ["id": "c2", "kind": "tool", "time": iso(280), "tool": ["id": "k1", "name": "Bash", "done": true, "input": ["command": "gh run view --log-failed | tail -40", "description": "Read the failed run"], "result": "ld: framework 'SQLite' not found for architecture arm64"]],
                ["id": "c3", "kind": "tool", "time": iso(260), "tool": ["id": "k2", "name": "Read", "done": true, "input": ["file_path": "/Users/me/alma/ios-native/project.yml"], "result": "…"]],
                ["id": "c4", "kind": "assistant", "time": iso(240), "text": "The vendored SQLite framework only has an iOS 15 slice, so the linker skips it once the target is 17. I'll delete the old build and rebuild it for every slice."],
                ["id": "c5", "kind": "tool", "time": iso(230), "tool": ["id": "k3", "name": "Bash", "done": false, "input": ["command": "rm -rf Vendor/SQLite.xcframework && ./scripts/build-sqlite.sh", "description": "Rebuild the vendored SQLite"]]],
        ]
        // ALMA_DEV_HERDR_LONGDIFF=1: the first turn also writes an 80-line
        // file, a diff long enough to scroll under its pinned file name.
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LONGDIFF"] == "1" {
            let content = (1...80).map { "// line \($0) of the deployment notes" }.joined(separator: "\n")
            items.insert(["id": "c0e3", "kind": "tool", "time": iso(810), "tool": ["id": "e3", "name": "Write", "done": true, "input": ["file_path": "/Users/me/alma/ios-native/DEPLOY.md", "content": .string(content)]]], at: 3)
        }
        // ALMA_DEV_HERDR_LONGDIFF=wide: an Edit of a Swift file, lines of
        // every width up to far past the screen, changed here and there —
        // the diff that hung the changes sheet (Discord: tuantuantrader).
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LONGDIFF"] == "wide" {
            func source(_ edited: Bool) -> String {
                (1...360).map { n -> String in
                    let pad = String(repeating: "x", count: (n * 37) % 190)
                    // One line of a minified bundle: hundreds of thousands of
                    // characters with no break.
                    if n == 4 { return "let bundle = \"" + String(repeating: edited ? "y" : "x", count: 400_000) + "\"" }
                    let body = "    let value\(n) = compute(\(n), \"\(pad)\")"
                    return edited && n % 9 == 0 ? body + " // edited" : body
                }.joined(separator: "\n")
            }
            items.insert(["id": "c0e4", "kind": "tool", "time": iso(810), "tool": ["id": "e4", "name": "Edit", "done": true, "input": ["file_path": "/Users/me/alma/ios-native/Wide.swift", "old_string": .string(source(false)), "new_string": .string(source(true))]]], at: 3)
        }
        // ALMA_DEV_HERDR_READIMG=1: the agent reads a wide screenshot, its
        // picture under the Read row (a tool's result_images).
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_READIMG"] == "1" {
            let shot = "/Users/me/uploads/20261202-035227-b166fc63-shot.jpg"
            items.insert(["id": "c3i", "kind": "tool", "time": iso(250), "tool": ["id": "k2i", "name": "Read", "done": true, "input": ["file_path": .string(shot)],
                                                                                 "result_images": [["url": .string("/api/herdr/sent?path=" + shot), "media_type": "image/jpeg"]]]], at: items.count - 1)
        }
        // ALMA_DEV_HERDR_APPROVAL=busy: herdr has p1 blocked, but its chat
        // has the call done and the person's message just sent — at work, as
        // agy drawing that message above its input box (X: @Orz_C). The
        // screen still draws the dialog: only the chat keeps the card away.
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_APPROVAL"] == "busy" {
            items.removeLast()
            items.append(["id": "c5", "kind": "tool", "time": iso(230), "tool": ["id": "k3", "name": "Bash", "done": true, "input": ["command": "rm -rf Vendor/SQLite.xcframework && ./scripts/build-sqlite.sh", "description": "Rebuild the vendored SQLite"], "result": "ok"]])
            items.append(["id": "c6", "kind": "user", "time": iso(5), "text": "测试12345，忽略这条消息"])
        }
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_OFFER"] == "1" {
            items.removeLast()
            items.append(["id": "c6", "kind": "assistant", "time": iso(120), "text": "重建好了，现在 archive 能过。一点副作用：Mac 上原来只在触控板滚动时才浮出来的滚动条，现在会一直留出 8px 的位置。如果你觉得不齐，我可以把命令框的滚动条单独隐藏，改成右边缘渐隐来提示还有内容。要不要我顺便把 Android 也改掉？"])
        }
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LOOP"] == "1" {
            let loop = "/loop 追踪一下所有的赞助邮件和 Discord 里的赞助 DM，记得回复。对于即将到期的赞助方，记得发邮件提醒，千万不要重复发送提醒。\n\n当然，下线之前要先跟我说一声。"
            items += [
                ["id": "L1", "kind": "notice", "time": iso(200), "text": .string(loop)],
                ["id": "L1r", "kind": "assistant", "time": iso(190), "text": "No new sponsor mail or DMs since the last run."],
                ["id": "L2", "kind": "notice", "time": iso(60), "text": .string(loop)],
            ]
        }
        return ["start": 0, "end": 4000, "items": .array(items)]
    }

    /// A finished chat (p3, ALMA_DEV_HERDR_CITE=1) whose last messages
    /// quote: one a passage of an answer above, one something the agent
    /// never wrote (a card with no jump). ALMA_DEV_HERDR_QUOTES=2: then one
    /// that quotes two passages, a card each.
    static var citeChat: JSONValue {
        var items: [JSONValue] = [
                ["id": "c1", "kind": "user", "time": iso(900), "text": "The archive fails on CI since the deployment target went to 17. Find out why and fix it."],
                ["id": "c4", "kind": "assistant", "time": iso(840), "text": "The vendored SQLite framework only has an iOS 15 slice, so the linker skips it once the target is 17. I rebuilt it for every slice and the archive passes again."],
                ["id": "c5", "kind": "assistant", "time": iso(830), "text": "Three files changed: `project.yml`, the build script, and the framework itself. The other targets were already on 17."],
                ["id": "c6", "kind": "user", "time": iso(600), "text": "> only has an iOS 15 slice, so the linker skips it\n\nWhy didn't the iOS 15 build catch this?"],
                ["id": "c7", "kind": "assistant", "time": iso(580), "text": "It linked against the 15 slice it had, so nothing was missing there. Only a target past 15 needs a slice the framework didn't have."],
                ["id": "c8", "kind": "user", "time": iso(300), "text": "> ld: framework 'SQLite' not found for architecture arm64\n\nSame error on the Mac target?"],
                ["id": "c9", "kind": "assistant", "time": iso(280), "text": "No: the Mac target links the system SQLite, not the vendored one."],
        ]
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_QUOTES"] == "2" {
            items.append(["id": "c10", "kind": "user", "time": iso(200),
                          "text": .string(HerdrQuote.compose(["I rebuilt it for every slice", "the Mac target links the system SQLite"], message: "So both are fine now?"))])
        }
        return ["start": 0, "end": 4000, "items": .array(items)]
    }

    /// A long chat (p3, ALMA_DEV_HERDR_RAIL=1): twelve messages sent, each
    /// answered after a few steps, for the turn rail.
    /// A weeks-long pane: `n` items, most of them finished turns, then one
    /// turn still going with hundreds of steps (ALMA_DEV_HERDR_LONG=n).
    static func longChat(_ n: Int) -> JSONValue {
        var items: [JSONValue] = []
        let live = n / 4
        let turns = max(1, (n - live) / 5)
        for i in 0..<turns {
            let t = Double(900_000 - i * 200)
            items.append(["id": .string("l\(i)u"), "kind": "user", "time": iso(t), "text": .string("continue with step \(i)")])
            items.append(["id": .string("l\(i)t"), "kind": "thinking", "time": iso(t - 10), "text": "Looking at where the time goes."])
            items.append(["id": .string("l\(i)b"), "kind": "tool", "time": iso(t - 20), "tool": ["id": .string("l\(i)k"), "name": "Bash", "done": true, "input": ["command": "rg -n \"poll\" internal/gateway"], "result": "internal/gateway/watch.go:88: poll"]])
            items.append(["id": .string("l\(i)r"), "kind": "tool", "time": iso(t - 30), "tool": ["id": .string("l\(i)q"), "name": "Read", "done": true, "input": ["file_path": "/src/internal/gateway/watch.go"], "result": "package gateway"]])
            items.append(["id": .string("l\(i)a"), "kind": "assistant", "time": iso(t - 60), "text": .string("Done with step \(i + 1). The daemon now polls less and caches what it read, so an idle pane costs next to nothing; **the rest** of the work is unchanged.")])
        }
        items.append(["id": "lw-u", "kind": "user", "time": iso(1200), "text": "Keep going until the whole migration is done."])
        for j in 0..<live {
            items.append(["id": .string("lw\(j)"), "kind": "tool", "time": iso(Double(1100 - j)), "tool": ["id": .string("lw-k\(j)"), "name": "Bash", "done": true, "input": ["command": .string("go test ./pkg\(j)/...")], "result": "ok"]])
        }
        return ["start": 0, "end": 900_000, "items": .array(items)]
    }

    /// A long Claude Code session as a real Mac pages it
    /// (ALMA_DEV_HERDR_LONG=n with ALMA_DEV_HERDR_LONG_RICH=1): `n` items
    /// of finished turns — a message, thinking, two calls with output, a
    /// reply of a few paragraphs, a list and a code block — served 60 at a
    /// time, "Load earlier" a page further back.
    static func richItem(_ i: Int) -> JSONValue {
        let turn = i / 5, t = Double(900_000 - i * 40)
        switch i % 5 {
        case 0:
            return ["id": .string("x\(i)"), "kind": "user", "time": iso(t), "text": .string("Turn \(turn): the gateway still polls too often when idle. Find out why and fix it, then run the tests.")]
        case 1:
            return ["id": .string("x\(i)"), "kind": "thinking", "time": iso(t), "text": "Looking at where the time goes: the watcher, the poll loop, and the cache in front of git status."]
        case 2:
            return ["id": .string("x\(i)"), "kind": "tool", "time": iso(t), "tool": ["id": .string("xk\(i)"), "name": "Bash", "done": true,
                    "input": ["command": .string("rg -n \"poll\" internal/gateway # \(turn)"), "description": "Find the poll loop"],
                    "result": .string((0..<12).map { "internal/gateway/watch.go:\(80 + $0): poll(ctx, \($0))" }.joined(separator: "\n"))]]
        case 3:
            return ["id": .string("x\(i)"), "kind": "tool", "time": iso(t), "tool": ["id": .string("xk\(i)"), "name": "Read", "done": true,
                    "input": ["file_path": "/src/internal/gateway/watch.go"], "result": "package gateway\n\nfunc poll(ctx context.Context, n int) {}"]]
        default:
            return ["id": .string("x\(i)"), "kind": "assistant", "time": iso(t), "text": .string(richReply(turn))]
        }
    }

    static func richReply(_ turn: Int) -> String {
        """
        Turn \(turn) is done. The watcher woke the poll loop on **every** file event, including the ones it writes itself, so an idle pane still polled twice a second.

        - The loop now ignores events under `.git/` and its own cache directory.
        - `git status` is cached between polls and read again only when the index changes.
        - An idle pane polls every 5 s instead of every 500 ms.

        ```go
        if strings.HasPrefix(ev.Name, cacheDir) || strings.Contains(ev.Name, "/.git/") {
            continue
        }
        ```

        All 214 tests pass, and Activity Monitor shows the daemon at 0.4% while idle. The rest of the work is unchanged; next I'll look at the reconnect path, which still re-reads the whole tree on every wake.
        """
    }

    /// One page of the rich chat: the 60 before `before` (the latest, without).
    static func richPage(_ n: Int, before: Int?, limit: Int? = nil) -> JSONValue {
        let size = max(1, min(limit ?? 60, 400))
        let end = min(before ?? n, n), start = max(0, end - size)
        return ["start": .number(Double(start)), "end": .number(Double(before == nil ? 1_000_000 : end)),
                "items": .array((start..<end).map(richItem))]
    }

    /// What the agent at work in the rich chat writes next: thinking, a
    /// call, a reply, over and over.
    static func richLive(_ k: Int) -> JSONValue {
        let id = JSONValue.string("live-\(k)")
        switch k % 3 {
        case 0: return ["id": id, "kind": "thinking", "time": iso(0), "text": "Checking the reconnect path next."]
        case 1: return ["id": id, "kind": "tool", "time": iso(0), "tool": ["id": .string("live-k\(k)"), "name": "Bash", "done": true,
                        "input": ["command": .string("go test ./internal/gateway/... # \(k)")], "result": "ok  \tinternal/gateway\t1.2s"]]
        default: return ["id": id, "kind": "assistant", "time": iso(0), "text": .string(richReply(100_000 + k))]
        }
    }

    static var railChat: JSONValue {
        let asks = [
            "Can you improve the performance of the hook generally? Right now when we are working the CPU sits at 10% to 20%. Can you lower that to 5% or less, with everything working as it is now?",
            "Commit",
            "feels still at 10% from activity monitor",
            "Is the new hook running now?",
            "Profile it with sample for 8 seconds",
            "What about the fsevents watcher?",
            "Cache the git status between polls",
            "Run the whole test suite",
            "Fix the flaky watcher test",
            "Push it",
            "Did you leave the handoff WIP alone?",
            "still sometimes high… can you push more",
        ]
        var items: [JSONValue] = []
        for (i, ask) in asks.enumerated() {
            let t = Double(3600 - i * 280)
            items.append(["id": .string("r\(i)u"), "kind": "user", "time": iso(t), "text": .string(ask)])
            items.append(["id": .string("r\(i)t"), "kind": "thinking", "time": iso(t - 20), "text": "Looking at where the time goes."])
            items.append(["id": .string("r\(i)b"), "kind": "tool", "time": iso(t - 30), "tool": ["id": .string("r\(i)k"), "name": "Bash", "done": true, "input": ["command": "rg -n \"poll\" internal/gateway"], "result": "internal/gateway/watch.go:88: poll"]])
            items.append(["id": .string("r\(i)a"), "kind": "assistant", "time": iso(t - 60), "text": .string("Done with step \(i + 1). The daemon now polls less and caches what it read, so an idle pane costs next to nothing; the rest of the work is unchanged.")])
        }
        return ["start": 0, "end": 4000, "items": .array(items)]
    }

    /// A chat (p3, ALMA_DEV_HERDR_THOUGHTS=1) with an interleaved steps group
    /// containing two Bash commands and two multiline thinking segments, for
    /// verifying per-thought collapse/re-expand taps inside an expanded rail.
    static var stepThoughtsChat: JSONValue {
        [
            "start": 0, "end": 4000,
            "items": [
                ["id": "st-u1", "kind": "user", "time": iso(300), "text": "Inspect the truncation logic in the binary."],
                ["id": "st-b1", "kind": "tool", "time": iso(280), "tool": ["id": "st-k1", "name": "Bash", "done": true,
                    "input": ["command": "objdump -d --start-address=0x1000 /tmp/sample"], "result": "0x1000: ret"]],
                ["id": "st-t1", "kind": "thinking", "time": iso(261),
                    "text": "Discovered exact string matches referencing truncation messages within the target binary. These strings mirror the output truncation notices observed during previous tool executions.\n\nRealization strikes: the truncation messages match the exact size limits experienced throughout the session."],
                ["id": "st-b2", "kind": "tool", "time": iso(259), "tool": ["id": "st-k2", "name": "Bash", "done": true,
                    "input": ["command": "python3 -c 'print(9828)'"], "result": "9828"]],
                ["id": "st-t2", "kind": "thinking", "time": iso(237),
                    "text": "The binary points directly to the output truncation logic inside the tool decorators. Locating all sibling functions will expose the exact limits."],
                ["id": "st-a1", "kind": "assistant", "time": iso(220), "text": "Found the truncation ceiling at 9828 bytes."],
            ],
        ]
    }

    /// A chat (p3, ALMA_DEV_HERDR_CODEURL=1) whose answer and command
    /// output name the server's addresses in code: those open, the rest
    /// stays code (CodeURL).
    static var codeURLChat: JSONValue {
        [
            "start": 0, "end": 4000,
            "items": [
                ["id": "u1", "kind": "user", "time": iso(900), "text": "Start the preview server so I can open it from my phone."],
                ["id": "t1", "kind": "tool", "time": iso(880), "tool": ["id": "k1", "name": "Bash", "done": true, "input": ["command": "pnpm dev --host", "description": "Start the preview server"], "result": "VITE ready in 412 ms\n  ➜  Local:   http://localhost:8788/\n  ➜  Network: http://10.0.0.111:8788/ (my.local:8788)\n  logs in ~/logs/yield.log"]],
                ["id": "a1", "kind": "assistant", "time": iso(860), "text": "已启动，在手机上打开：\n\n- `http://10.0.0.111:8788/`\n- `http://my.local:8788/`\n- 或者 `my.local:8788`，本机是 `localhost:3000`\n\n不会变成链接的：`curl http://x`、`~/path/to/file`、`*:8788`、`0.0.0.0:8788`、`app.py:3`。"],
            ],
        ]
    }

    /// When the app started, for fixtures that change as time passes.
    static let launched = Date.now

    /// The chat of the agent at work (p4): a finished turn, then one under
    /// way with a plan and a test run going.
    static var workingChat: JSONValue {
        let todos: JSONValue = [
            ["content": "Reproduce the flake 20 times", "status": "completed", "activeForm": "Reproducing"],
            ["content": "Read the menu test and its waits", "status": "completed", "activeForm": "Reading"],
            ["content": "Wait for the menu to settle before tapping", "status": "in_progress", "activeForm": "Fixing the wait"],
            ["content": "Run the UI tests 20 times again", "status": "pending", "activeForm": "Running"],
            ["content": "Commit the fix", "status": "pending", "activeForm": "Committing"],
        ]
        var items: [JSONValue] = [
                ["id": "w1", "kind": "user", "time": iso(1900), "text": "Which UI tests failed on the last CI run?"],
                ["id": "w2", "kind": "tool", "time": iso(1880), "tool": ["id": "a1", "name": "Bash", "done": true, "input": ["command": "gh run view 1834 --log-failed", "description": "Read the failed run"], "result": "MenuUITests.testOpensSettings failed"]],
                ["id": "w3", "kind": "tool", "time": iso(1700), "tool": ["id": "a2", "name": "Grep", "done": true, "input": ["pattern": "testOpensSettings"], "result": "AlmaUITests/MenuUITests.swift"]],
                ["id": "w4", "kind": "assistant", "time": iso(1648), "text": "Only `MenuUITests.testOpensSettings` failed, and it passed on the rerun, so it looks flaky rather than broken."],
                ["id": "w5", "kind": "user", "time": iso(260), "text": "Find why it flakes and fix it."],
                ["id": "w6", "kind": "tool", "time": iso(250), "tool": ["id": "a3", "name": "TodoWrite", "done": true, "input": ["todos": todos], "result": "ok"]],
                ["id": "w7", "kind": "tool", "time": iso(200), "tool": ["id": "a4", "name": "Bash", "done": true, "input": ["command": "for i in $(seq 20); do xcodebuild test -only-testing:AlmaUITests/MenuUITests; done", "description": "Reproduce the flake 20 times"], "result": "3 of 20 failed"]],
                ["id": "w8", "kind": "tool", "time": iso(120), "tool": ["id": "a5", "name": "Read", "done": true, "input": ["file_path": "/Users/me/alma/ios-native/AlmaUITests/MenuUITests.swift"], "result": "…"]],
                ["id": "w9", "kind": "tool", "time": iso(90), "tool": ["id": "a6", "name": "Grep", "done": true, "input": ["pattern": "waitForExistence"], "result": "…"]],
                ["id": "w10", "kind": "tool", "time": iso(40), "tool": ["id": "a7", "name": "Edit", "done": false, "input": ["file_path": "/Users/me/alma/ios-native/AlmaUITests/MenuUITests.swift", "old_string": "app.buttons[\"Settings\"].tap()", "new_string": "XCTAssertTrue(app.buttons[\"Settings\"].waitForExistence(timeout: 2))\napp.buttons[\"Settings\"].tap()"]]],
        ]
        // Codex between calls (ALMA_DEV_HERDR_CODEX=1): every call has
        // finished and a note follows; the turn's steps keep their tail.
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_CODEX"] == "1" {
            items[items.count - 1] = ["id": "w10", "kind": "tool", "time": iso(40), "tool": ["id": "a7", "name": "Edit", "done": true, "input": ["file_path": "/Users/me/alma/ios-native/AlmaUITests/MenuUITests.swift", "old_string": "app.buttons[\"Settings\"].tap()", "new_string": "XCTAssertTrue(app.buttons[\"Settings\"].waitForExistence(timeout: 2))\napp.buttons[\"Settings\"].tap()"]]]
            items.append(["id": "w13", "kind": "assistant", "time": iso(20), "text": "Waiting for the button before tapping it; running the test again."])
        }
        // A finished subagent among the live steps: ALMA_DEV_HERDR_SUBAGENT_CARD=1.
        // 20 s in, four more steps push it out of the live tail.
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_SUBAGENT_CARD"] == "1" {
            items.append(["id": "w12", "kind": "tool", "time": iso(35), "tool": ["id": "a8", "name": "Agent", "done": true, "input": ["subagent_type": "Explore", "description": "Find every menu test"], "result": "Four menu tests, all in MenuUITests."]])
            if Date.now.timeIntervalSince(launched) > 20 {
                for i in 0..<4 {
                    items.append(["id": .string("w2\(i)"), "kind": "tool", "time": iso(Double(30 - i)), "tool": ["id": .string("b\(i)"), "name": "Bash", "done": .bool(i < 3), "input": ["command": .string("xcodebuild test -only-testing:AlmaUITests/MenuUITests # \(i)")], "result": "ok"]])
                }
            }
        }
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LONG"] == "1" {
            // Enough text to run under the composer's glass.
            items.append(
                ["id": "w11", "kind": "assistant", "time": iso(30), "text": "The menu test taps Settings before the menu has finished opening, so on a slow runner the tap lands on nothing.\n\n- **What fails:** `MenuUITests.testOpensSettings`, 3 runs in 20, only on CI.\n- **Why:** the menu animates in for 0.25 s and the test taps the button as soon as the menu exists, not when it can be hit.\n- **Fix:** wait for the button itself with `waitForExistence(timeout: 2)` before tapping it.\n  - The other menu tests already wait this way.\n  - No sleep, so a fast runner pays nothing.\n- **Check:** 20 runs in a row, all green, before committing.\n\nNext I'll run the whole UI suite once to make sure nothing else taps a menu too early."])
        }
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_MIXED"] == "1" {
            // English and Chinese blocks in one reply, for live translation:
            // only the blocks not already in the target get a translation.
            // The fence has no language: highlight.js in JSC crashes on the
            // simulator now and then (Highlighter.run), which is not what
            // these shots are about.
            items.append(
                ["id": "w12", "kind": "assistant", "time": iso(31), "text": "I traced the flicker to the reset broadcast: the sidebar re-sorts the whole list on every `thread_generating:false`, even a reset.\n\n我先确认了一下：这个问题只在线程结束流式输出时出现，重新进入会话不会复现。\n\n- The reset broadcast now carries `reason: 'reset'`, and nothing re-sorts on it.\n- 侧边栏只在真正的回合切换时才重新排序，`src/lib/threadStateLedger.ts` 里加了测试。\n\n```\nif (!generating && reason !== 'reset') {\n  onTurnDone(threadId);\n}\n```\n\nAll 48 tests pass now, and the row no longer jumps when a thread finishes."])
        }
        return ["start": 0, "end": 4000, "items": .array(items)]
    }

    /// A finished chat (p3, ALMA_DEV_HERDR_MERMAID=1) whose reply draws a
    /// flowchart with CJK labels.
    static var mermaidChat: JSONValue {
        let md = "架构如下：\n\n```mermaid\nflowchart TB\n  C[下游客户端] --> G[nv-model-gateway<br/>无状态数据面]\n  G --> DC[data-center<br/>控制面]\n  G --> R[(调度 Redis)]\n  DC --> PG[(PostgreSQL)]\n  DC --> R\n  subgraph 日志\n    K[CKafka] --> CLS[CLS 实时检索]\n  end\n  G -.-> K\n```\n\n网关只读投影，控制面唯一写方。"
        return [
            "start": 0, "end": 4000,
            "items": [
                ["id": "g1", "kind": "user", "time": iso(300), "text": "画一下架构图"],
                ["id": "g2", "kind": "assistant", "time": iso(240), "text": .string(md)],
            ],
        ]
    }

    /// A finished chat (p3, ALMA_DEV_HERDR_SENT=1) whose agent sent the
    /// user files with `alma send`: one gone since, then a PDF and a picture
    /// through a variable, so only what the send printed names them.
    static var sentChat: JSONValue {
        [
            "start": 0, "end": 4000,
            "items": [
                ["id": "f1", "kind": "user", "time": iso(1200), "text": "Send me last week's build."],
                ["id": "f2", "kind": "tool", "time": iso(1180), "tool": ["id": "m1", "name": "Bash", "done": true, "input": ["command": "alma send file /Users/me/alma/dist/Alma-0.4.669.zip", "description": "Send the build"], "result": "Sent."]],
                ["id": "f3", "kind": "assistant", "time": iso(1170), "text": "Sent it to your phone."],
                ["id": "f4", "kind": "user", "time": iso(300), "text": "Export the release notes as a PDF and send it to me, with the downloads chart."],
                ["id": "f5", "kind": "tool", "time": iso(280), "tool": ["id": "m2", "name": "Bash", "done": true, "input": ["command": "pandoc NOTES.md -o \"/Users/me/alma/out/Release notes 0.4.670.pdf\"", "description": "Export the notes"], "result": ""]],
                ["id": "f6", "kind": "tool", "time": iso(260), "tool": ["id": "m3", "name": "Bash", "done": true, "input": ["command": "A=$(command -v alma || echo ~/.local/bin/alma); \"$A\" send file \"/Users/me/alma/out/Release notes 0.4.670.pdf\" \"$NOTES\"; \"$A\" send photo ~/alma/out/downloads.png \"$CHART\"; \"$A\" send video ~/alma/out/handoff.mp4 \"$CLIP\"; echo \"exit $?\"", "description": "Send the notes and the chart"], "result": "✅ Sent /Users/me/alma/out/Release notes 0.4.670.pdf to the user: it shows in their Alma chat as a file they can open.\nCaption: What changed in 0.4.670, for users: sent files, faster search, and the fixes\n✅ Sent /Users/me/alma/out/downloads.png to the user: it shows in their Alma chat as a file they can open.\nCaption: Downloads by platform in the last 30 days\n✅ Sent /Users/me/alma/out/handoff.mp4 to the user: it shows in their Alma chat as a file they can open.\nCaption: Handing a chat from the desktop to the phone, twelve seconds, no sound\nexit 0"]],
                ["id": "f6w", "kind": "tool", "time": iso(250), "tool": ["id": "m4", "name": "Bash", "done": true, "input": ["command": "alma send widget /Users/me/alma/out/downloads.html \"Downloads by platform\"", "description": "Send a live chart"], "result": "Sent."]],
                ["id": "f7", "kind": "assistant", "time": iso(240), "text": "Sent you the release notes as a PDF, and the downloads chart."],
            ],
        ]
    }

    /// The page sentChat sends with `alma send widget`: bars and a button
    /// that asks the agent for more (sendPrompt).
    static let sentWidget = """
    <style>
    .w { font-family: var(--font-sans); color: var(--foreground); display: grid; gap: 10px; }
    .row { display: grid; grid-template-columns: 64px 1fr 48px; align-items: center; gap: 8px; font-size: 13px; }
    .bar { height: 10px; border-radius: 5px; background: var(--chart-1); }
    .n { color: var(--muted-foreground); text-align: right; font-variant-numeric: tabular-nums; }
    button { justify-self: start; font: inherit; font-size: 13px; padding: 6px 12px; border-radius: var(--radius); border: 1px solid var(--border); background: var(--card); color: var(--foreground); }
    </style>
    <div class="w">
      <div class="row"><span>macOS</span><div class="bar" style="width:92%"></div><span class="n">18.4k</span></div>
      <div class="row"><span>Windows</span><div class="bar" style="width:61%;background:var(--chart-2)"></div><span class="n">12.2k</span></div>
      <div class="row"><span>Linux</span><div class="bar" style="width:24%;background:var(--chart-3)"></div><span class="n">4.8k</span></div>
      <div class="row"><span>iOS</span><div class="bar" style="width:47%;background:var(--chart-4)"></div><span class="n">9.4k</span></div>
      <button onclick="sendPrompt('Break the macOS downloads down by version')">By version</button>
    </div>
    """

    /// A stand-in for the Mac's widget document (server-go/internal/genui):
    /// the page with the theme's variables, sendPrompt, and its height.
    static func widgetDocument(_ html: String, dark: Bool) -> String {
        let fg = dark ? "#e6e8eb" : "#1c1f24", muted = dark ? "#9aa1ab" : "#6b7280", card = dark ? "#23272e" : "#ffffff", border = dark ? "#353a42" : "#e3e6ea"
        return """
        <!DOCTYPE html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"><style>
        :root { --foreground: \(fg); --muted-foreground: \(muted); --card: \(card); --border: \(border); --radius: 8px;
          --chart-1: #3b82f6; --chart-2: #10b981; --chart-3: #f59e0b; --chart-4: #8b5cf6; --chart-5: #ef4444;
          --font-sans: -apple-system, system-ui, sans-serif; }
        html, body { margin: 0; background: transparent; }
        </style></head><body>\(html)<script>
        function sendPrompt(text) { window.parent.postMessage({ type: 'send-prompt', text: text }, '*'); }
        new ResizeObserver(function () { window.parent.postMessage({ type: 'widget-resize', height: document.documentElement.scrollHeight }, '*'); }).observe(document.body);
        </script></body></html>
        """
    }

    /// What `/api/herdr/sent` answers for the files sentChat sent.
    static func sentFile(_ path: String) -> Data? {
        if path.hasSuffix(".html") { return Data(sentWidget.utf8) }
        if path.hasSuffix(".pdf") {
            let page = CGRect(x: 0, y: 0, width: 612, height: 792)
            return UIGraphicsPDFRenderer(bounds: page).pdfData { c in
                c.beginPage()
                ("Alma 0.4.670" as NSString).draw(at: CGPoint(x: 72, y: 72), withAttributes: [.font: UIFont.boldSystemFont(ofSize: 28)])
                ("Release notes\n\n• Agents' sent files open from the phone.\n• Faster thread search.\n• Fixes for the menu test flake." as NSString)
                    .draw(in: CGRect(x: 72, y: 124, width: 468, height: 400), withAttributes: [.font: UIFont.systemFont(ofSize: 16)])
            }
        }
        if path.hasSuffix("-shot.jpg") {
            // An iPad screenshot as uploads hold it: 2853 x 2007, dark.
            let size = CGSize(width: 2853, height: 2007)
            let fmt = UIGraphicsImageRendererFormat()
            fmt.scale = 1
            return UIGraphicsImageRenderer(size: size, format: fmt).jpegData(withCompressionQuality: 0.8) { c in
                UIColor(white: 0.07, alpha: 1).setFill()
                c.fill(CGRect(origin: .zero, size: size))
                UIColor(white: 0.16, alpha: 1).setFill()
                c.fill(CGRect(x: 0, y: 0, width: 720, height: size.height))
                UIColor.systemBlue.setFill()
                c.fill(CGRect(x: 1840, y: 1060, width: 720, height: 860))
            }
        }
        if path.hasSuffix(".png") {
            let size = CGSize(width: 960, height: 540)
            let fmt = UIGraphicsImageRendererFormat()
            fmt.scale = 1
            return UIGraphicsImageRenderer(size: size, format: fmt).pngData { c in
                UIColor(white: 0.97, alpha: 1).setFill()
                c.fill(CGRect(origin: .zero, size: size))
                let bars: [CGFloat] = [0.35, 0.5, 0.42, 0.66, 0.58, 0.8, 0.92]
                for (i, h) in bars.enumerated() {
                    UIColor.systemTeal.withAlphaComponent(0.5 + 0.07 * CGFloat(i)).setFill()
                    c.fill(CGRect(x: 80 + CGFloat(i) * 120, y: 480 - 400 * h, width: 80, height: 400 * h))
                }
            }
        }
        return nil
    }

    /// The asking agent's chat (p1) when what it asks is to edit a file.
    static var editChat: JSONValue {
        [
            "start": 0, "end": 4000,
            "items": [
                ["id": "c1", "kind": "user", "time": iso(300), "text": "The archive fails on CI since the deployment target went to 17. Find out why and fix it."],
                ["id": "c2", "kind": "tool", "time": iso(280), "tool": ["id": "k1", "name": "Bash", "done": true, "input": ["command": "gh run view --log-failed | tail -40", "description": "Read the failed run"], "result": "ld: framework 'SQLite' not found for architecture arm64"]],
                ["id": "c3", "kind": "tool", "time": iso(260), "tool": ["id": "k2", "name": "Read", "done": true, "input": ["file_path": "/Users/me/alma/ios-native/project.yml"], "result": "…"]],
                ["id": "c4", "kind": "assistant", "time": iso(240), "text": "project.yml still links the iOS 15 build of SQLite. I'll point it at the one built for 17."],
                ["id": "c5", "kind": "tool", "time": iso(230), "tool": ["id": "k3", "name": "Edit", "done": false, "input": [
                    "file_path": "/Users/me/alma/ios-native/project.yml",
                    "old_string": "    deploymentTarget:\n      iOS: \"15.0\"\n    dependencies:\n      - framework: Vendor/SQLite-ios15.xcframework",
                    "new_string": "    deploymentTarget:\n      iOS: \"17.0\"\n    dependencies:\n      - framework: Vendor/SQLite.xcframework"]]],
            ],
        ]
    }

    static let editScreen = """
    ╭────────────────────────────────────────────────────────────────────────╮
    │ Edit file                                                              │
    │ ╭────────────────────────────────────────────────────────────────────╮ │
    │ │ ios-native/project.yml                                             │ │
    │ │                                                                    │ │
    │ │ 14      deploymentTarget:                                          │ │
    │ │ 15 -      iOS: "15.0"                                              │ │
    │ │ 15 +      iOS: "17.0"                                              │ │
    │ ╰────────────────────────────────────────────────────────────────────╯ │
    │ Do you want to make this edit to project.yml?                          │
    │ ❯ 1. Yes                                                               │
    │   2. Yes, allow all edits during this session (shift+tab)              │
    │   3. No, and tell Claude what to do differently (esc)                  │
    ╰────────────────────────────────────────────────────────────────────────╯
    """

    /// Claude Code started in a folder it hasn't been trusted with.
    static let trustScreen = """
    ────────────────────────────────────────────────────────────────────────
     Accessing workspace:

     /Users/me/new-project

     Quick safety check: Is this a project you created or one you trust? (Like your own code, a well-known open source project, or work from your
     team). If not, take a moment to review what's in this folder first.

     Claude Code'll be able to read, edit, and execute files here.

     Security guide

     ❯ No, exit
       Yes, I trust this folder

     Enter to confirm · Esc to cancel
    """

    /// ALMA_DEV_HERDR_APPROVAL=ask: Claude Code's AskUserQuestion of two
    /// questions, the first open, then the second once the first is answered.
    static let askScreens = ["""
     ←  ☐ Database  ☐ Tests  ✔ Submit  →

    Which database should the sync use?

    ❯ 1. SQLite
      2. Postgres
      3. Type something.
      4. Chat about this

    Enter to select · Tab/Arrow keys to navigate · Esc to cancel
    """, """
     ←  ☒ Database  ☐ Tests  ✔ Submit  →

    Run the tests before each sync?

    ❯ 1. Every time
      2. Never
      3. Type something.
      4. Chat about this

    Enter to select · Tab/Arrow keys to navigate · Esc to cancel
    """]

    /// Background agents asking in turn (ALMA_DEV_HERDR_APPROVAL=queue):
    /// the same question with the same choices, each about its own command,
    /// the pane blocked throughout; then the main agent waiting on them.
    static let queueScreens: [String] = (1...4).map { i in
        [
            "✻ Waiting for 4 background agents to finish",
            "",
            String(repeating: "─", count: 72),
            " Bash command · from the general-purpose agent",
            " \(i) of 4 Prepare check dir \(i)",
            String(repeating: "╌", count: 72),
            " │ mkdir -p ~/scratch/check-\(i) && git -C ~/alma show origin/main:README.md > ~/scratch/check-\(i)/README.md",
            String(repeating: "╌", count: 72),
            "",
            " Do you want to proceed?",
            " ❯ 1. Yes",
            "   2. No",
            "",
            " Esc to cancel · Tab to amend · ctrl+x ctrl+k twice to stop background agents",
        ].joined(separator: "\n")
    } + ["✻ Waiting for 4 background agents to finish\n\n❯ "]

    /// The AskUserQuestion call `askScreens` draws, still waiting.
    static var askCall: JSONValue {
        ["id": "c9", "kind": "tool", "time": iso(20), "tool": ["id": "q1", "name": "AskUserQuestion", "done": false, "input": ["questions": [
            ["question": "Which database should the sync use?", "header": "Database", "multiSelect": false,
             "options": [["label": "SQLite", "description": "One file beside the app"], ["label": "Postgres", "description": "A server to run"]]],
            ["question": "Run the tests before each sync?", "header": "Tests", "multiSelect": false,
             "options": [["label": "Every time"], ["label": "Never"]]],
        ]]]]
    }

    /// The terminal while Claude Code asks to run it.
    static let screen = """
    ╭────────────────────────────────────────────────────────────────────────╮
    │ Bash command                                                           │
    │                                                                        │
    │   rm -rf Vendor/SQLite.xcframework && ./scripts/build-sqlite.sh        │
    │   Rebuild the vendored SQLite                                          │
    │                                                                        │
    │ Do you want to proceed?                                                │
    │ ❯ 1. Yes                                                               │
    │   2. Yes, and don't ask again for rm commands in ~/alma                │
    │   3. No, and tell Claude what to do differently (esc)                  │
    ╰────────────────────────────────────────────────────────────────────────╯
    """
}

/// A Mac that answers herdr's routes from the fixtures, or never answers.
final class FakeHerdrBackend: Backend, @unchecked Sendable {
    let reachable: Bool
    /// What herdr holds on this Mac.
    let snapshot: JSONValue
    let displayName: String
    init(reachable: Bool, snapshot: JSONValue = DevHerdrFixture.snapshot, name: String = "Mac mini") {
        self.reachable = reachable
        self.snapshot = snapshot
        displayName = name
    }
    /// The Mac's pinned chats and workspaces.
    private var pins: [String] = []
    private var workspacePins: [String] = []
    /// The Mac's synced Later map (tabId -> unix ms).
    private var laterTabs: [String: Double] = {
        guard let tab = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LATER"], !tab.isEmpty,
              let day = Calendar.current.date(byAdding: .day, value: 1, to: .now),
              let morning = Calendar.current.date(bySettingHour: 9, minute: 0, second: 0, of: day) else { return [:] }
        return [tab: (morning.timeIntervalSince1970 * 1000).rounded()]
    }()
    /// The chats marked Done on the Mac (tabId -> unix ms); nil: too old.
    private var doneTabs: [String: Double]? = {
        let set = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_DONE"] ?? ""
        if set == "none" { return nil }
        let now = (Date.now.timeIntervalSince1970 * 1000).rounded()
        return Dictionary(set.split(separator: ",").enumerated().map { (String($1), now - Double($0) * 60_000) }, uniquingKeysWith: { a, _ in a })
    }()
    /// The Mac's archived chats, newest first.
    private var archived: [JSONValue] = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_ARCHIVED"] == "0" ? [] : DevHerdrFixture.archived
    /// The archive's settings: when idle chats sleep (Settings → Advanced).
    private var archiveSettings: [String: JSONValue] = ["enabled": false, "sleep_enabled": true, "sleep_minutes": 30, "reap_enabled": true, "reap_minutes": 10]
    /// The herdr events socket, told when the archive changes.
    private weak var events: FakeSocket?
    /// Folders made from the phone (POST /api/fs/mkdir), by parent.
    private var madeFolders: [String: [String]] = [:]
    /// Each pane's echo of what the phone typed: lines sent, then the input.
    private var typed: [String: (sent: [String], input: String)] = [:]
    /// Wheel turns a pane got (ALMA_DEV_HERDR_FULLSCREEN=1: p1 scrolls
    /// itself), shown on its screen as "wheel ↑n ↓m".
    private var wheel: [String: (up: Int, down: Int)] = [:]
    /// ALMA_DEV_HERDR_APPROVAL=ask|ask-mac|ask-stall: which of p1's two
    /// questions it asks, and when its screen was first read (ask-mac: the
    /// first is answered in the Mac's terminal 5s on; ask-stall: the
    /// transcript holds the AskUserQuestion call, and the screen's reads
    /// hang for 20s, as behind a link that drops).
    private var askStage = 0
    private var askFirstRead: Date?
    /// ALMA_DEV_HERDR_CODEX=1: p5, Codex at work, takes `/model` as Codex
    /// 0.180 does and answers on its screen; it knows no `gpt-gone`.
    private static let codex = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_CODEX"] == "1"
    /// ALMA_DEV_HERDR_OPENCODE=1: p5 is OpenCode 2, whose `/model` and
    /// `/effort` the computer takes (`mine/locked` it refuses); =old: an
    /// Alma, or an OpenCode, that can't switch it.
    static let openCode = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_OPENCODE"] ?? ""
    /// ALMA_DEV_HERDR_ACCOUNTS=1: further logins of Claude Code and Codex,
    /// and a workspace (hc:w7) whose new chats can start on them.
    private static let accounts = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_ACCOUNTS"] == "1"
    /// ALMA_DEV_HERDR_MOVE=tui: three chats in the herdr TUI, for the note
    /// that offers to move them; =core: six on Herdr Core, moved before, that
    /// can go back. A move ends at once; its route goes to the prompt log.
    private static let move = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_MOVE"] ?? ""
    private var migration: JSONValue = FakeHerdrBackend.move == "core"
        ? ["type": "migrate", "legacy": 0, "core": "running", "on_core": 6,
           "state": ["running": false, "total": 6, "done": 6, "moved": 6, "skipped": [], "finished_at": 1]]
        : ["type": "migrate", "legacy": 3, "core": "running"]
    private var openCodeRuns: [String: JSONValue] = ["model": "claude-opus-5-5", "modelProvider": "work", "contextTokens": 48200]
    /// What the stand-in Mac's settings start as (ALMA_DEV_HERDR_FOLD).
    static let macSettings: [String: JSONValue] = {
        guard let fold = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_FOLD"]?.split(separator: "+") else { return [:] }
        return ["ui": ["toolCardDefaultExpand": .string(String(fold[0]))], "chat": ["autoCollapseReasoning": .bool(fold.count > 1)]]
    }()
    private var settings = macSettings
    private var codexNotes: [String] = []
    private var codexModel = "gpt-6-sol"
    /// The agent dock's git (AgentDockSheet): what is staged, by path, and
    /// the shells opened under the chat.
    private var gitStaged: Set<String> = ["ios-native/project.yml"]
    private var gitCommitted = false
    private var shells: [String] = ["Terminal 1"]
    /// ALMA_DEV_HERDR_ECHO: what each pane's transcript gained since the
    /// fixture, its status now, and its open chat stream.
    private var echoed: [String: [JSONValue]] = [:]
    /// ALMA_DEV_HERDR_BLOCK=<seconds>: p1 is working when the page opens and
    /// stops to ask that many seconds on (the prompt card's entrance).
    private var echoStatus: [String: String] = FakeHerdrBackend.blockAfter == nil ? [:] : ["p1": "working"]
    private static let blockAfter = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_BLOCK"].flatMap(Double.init)
    private var blockScheduled = false
    private var chatStreams: [String: FakeSocket] = [:]
    /// A test's own chats: each open one's socket waits for say(_:in:end:).
    var keepsChats = false

    /// Something new in a pane's chat, as its computer sends it.
    func say(_ item: JSONValue, in pane: String, end: Double) {
        let msg: JSONValue = ["type": "items", "end": .number(end), "items": .array([item])]
        lock.withLock { chatStreams[pane] }?.push(String(decoding: msg.encoded(), as: UTF8.self))
    }
    private var snapshotSeq: Double = 1
    private let lock = NSLock()
    private static let echoQueues = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_ECHO"] == "queue"
    private static let echo = echoQueues || ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_ECHO"] == "1"
    /// What waits for each pane's agent (ALMA_DEV_HERDR_ECHO=queue).
    private var echoWaits: [String: [HerdrQueuedMessage]] = [:]

    /// A pane's queue, as its computer sends it.
    func queue(_ list: [HerdrQueuedMessage], in pane: String) {
        let msg: JSONValue = ["type": "queued", "queued": .array(list.map { ["id": .string($0.id), "text": .string($0.text), "editable": .bool($0.editable)] })]
        lock.withLock { chatStreams[pane] }?.push(String(decoding: msg.encoded(), as: UTF8.self))
    }
    /// ALMA_DEV_HERDR_WT_FAIL has failed its one try.
    nonisolated(unsafe) private static var wtFailed = false
    /// ALMA_DEV_HERDR_LONG_RICH=1: p4's long chat is a Claude Code session
    /// of whole turns, paged as the Mac pages it (DevHerdrFixture.richPage),
    /// the agent writing on every ALMA_DEV_HERDR_LONG_MS (500 by default).
    static let richLong = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LONG_RICH"] == "1"

    /// ALMA_DEV_HERDR_CORE_RESTART=1: four seconds after a pin, the Mac's
    /// herdr restarts as Herdr Core does: its snapshot leaves the pinned tab
    /// out until the tab's terminals are back, eight seconds on.
    private static let coreRestart = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_CORE_RESTART"] == "1"
    private var awayTabs: Set<String> = []

    /// What the agent was sent, one JSON string a line, for a UI test on the
    /// Mac to read back: ALMA_DEV_HERDR_PROMPT_LOG.
    private func log(prompt text: String) {
        guard let log = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_PROMPT_LOG"], !log.isEmpty,
              let line = try? JSONEncoder().encode(text) else { return }
        lock.withLock {
            if !FileManager.default.fileExists(atPath: log) { FileManager.default.createFile(atPath: log, contents: nil) }
            if let h = FileHandle(forWritingAtPath: log) { h.seekToEndOfFile(); h.write(line + Data("\n".utf8)); try? h.close() }
        }
    }

    /// Each pane's scheduled send, as the Mac decorates its pane with it.
    private var scheduledSends: [String: JSONValue] = {
        guard let pane = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_SCHEDSEND"]?.split(separator: ":").first else { return [:] }
        let now = Date.now.timeIntervalSince1970 * 1000
        return [String(pane): ["text": "Continue, then run the iPad tests once the build is green", "at": .number(now + 2 * 3_600_000), "created_at": .number(now)]]
    }()

    /// GET, PUT and DELETE /api/herdr/scheduled-send, as the Mac answers.
    private func scheduledSendRoute(_ method: String, _ path: String, body: JSONValue?) -> (Int, JSONValue) {
        let query = URLComponents(string: path)?.queryItems?.first { $0.name == "pane_id" }?.value
        switch method {
        case "PUT":
            guard let pane = body?["pane_id"]?.string, let text = body?["text"]?.string,
                  !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty, let at = body?["at"]?.double else {
                return (400, ["error": ["code": "bad_request", "message": "pane_id, text and at are required"]])
            }
            let send: JSONValue = ["text": .string(text), "at": .number(at), "created_at": .number(Date.now.timeIntervalSince1970 * 1000)]
            lock.withLock { scheduledSends[pane] = send }
            pushSnapshot()
            return (200, ["result": send])
        case "DELETE":
            let gone = lock.withLock { query.flatMap { scheduledSends.removeValue(forKey: $0) } } != nil
            pushSnapshot()
            return (200, ["cancelled": .bool(gone)])
        default:
            return (200, ["result": lock.withLock { query.flatMap { scheduledSends[$0] } } ?? .null])
        }
    }

    /// The snapshot as the Mac sends it: tabs away left out.
    private var liveSnapshot: JSONValue {
        var snap = echoSnapshot
        let sends = lock.withLock { scheduledSends }
        if !sends.isEmpty, case .object(var o) = snap {
            o["panes"] = .array((snap["panes"]?.array ?? []).map { p in
                guard case .object(var q) = p, let id = p["pane_id"]?.string, let send = sends[id] else { return p }
                q["scheduled_send"] = send
                return .object(q)
            })
            snap = .object(o)
        }
        let away = lock.withLock { awayTabs }
        guard !away.isEmpty, case .object(var o) = snap else { return snap }
        o["tabs"] = .array((snap["tabs"]?.array ?? []).filter { !away.contains($0["tab_id"]?.string ?? "") })
        o["panes"] = .array((snap["panes"]?.array ?? []).filter { !away.contains($0["tab_id"]?.string ?? "") })
        return .object(o)
    }

    /// A restart of Herdr Core, as the phone sees it (coreRestart).
    private func restartCore(away tab: String) {
        Task {
            try? await Task.sleep(for: .seconds(4))
            lock.withLock { _ = awayTabs.insert(tab) }
            pushSnapshot()
            try? await Task.sleep(for: .seconds(8))
            lock.withLock { _ = awayTabs.remove(tab) }
            pushSnapshot()
        }
    }

    /// The snapshot with the statuses the echo set.
    private var echoSnapshot: JSONValue {
        lock.withLock {
            guard !echoStatus.isEmpty, case .object(var o) = snapshot else { return snapshot }
            let tabOf = Dictionary((snapshot["panes"]?.array ?? []).compactMap { p in
                p["pane_id"]?.string.flatMap { id in p["tab_id"]?.string.map { (id, $0) } }
            }, uniquingKeysWith: { a, _ in a })
            var tabStatus: [String: String] = [:]
            for (pane, status) in echoStatus { if let t = tabOf[pane] { tabStatus[t] = status } }
            o["panes"] = .array((snapshot["panes"]?.array ?? []).map { p in
                guard case .object(var q) = p, let id = p["pane_id"]?.string, let st = echoStatus[id] else { return p }
                q["agent_status"] = .string(st)
                return .object(q)
            })
            o["tabs"] = .array((snapshot["tabs"]?.array ?? []).map { t in
                guard case .object(var q) = t, let id = t["tab_id"]?.string, let st = tabStatus[id] else { return t }
                q["agent_status"] = .string(st)
                return .object(q)
            })
            return .object(o)
        }
    }

    private func pushSnapshot() {
        let snap = liveSnapshot
        guard let events = lock.withLock({ events }) else { return }
        let seq = lock.withLock { snapshotSeq += 1; return snapshotSeq }
        events.push(String(decoding: (["type": "snapshot", "seq": .number(seq), "snapshot": snap] as JSONValue).encoded(), as: UTF8.self))
    }

    /// A new chat's first message, as a Mac's launch goes with it: the steps
    /// on the way, then the agent at work on it in p3.
    private func launch(_ body: JSONValue?) async -> JSONValue {
        let env = ProcessInfo.processInfo.environment
        let id = body?["id"]?.string ?? "", text = body?["prompt"]?.string ?? ""
        let steps = body?["worktree"]?.bool == true
            ? [("repo", "alma"), ("fetch", "origin"), ("base", "main"), ("dir", "~/dev/wt/alma-claude-3f2a"), ("branch", "claude/3f2a"), ("open", ""), ("agent", "Claude"), ("send", "")]
            : [("open", ""), ("agent", "Claude"), ("send", "")]
        for (step, detail) in steps {
            let msg: JSONValue = ["type": "worktree_progress", "id": .string(id), "step": .string(step), "detail": .string(detail)]
            lock.withLock { events }?.push(String(decoding: msg.encoded(), as: UTF8.self))
            try? await Task.sleep(for: .milliseconds((Int(env["ALMA_DEV_HERDR_WT_MS"] ?? "") ?? 2400) / steps.count))
        }
        if let fail = env["ALMA_DEV_HERDR_WT_FAIL"], !fail.isEmpty, !Self.wtFailed {
            Self.wtFailed = true
            return ["state": "failed", "error": ["message": .string(fail)]]
        }
        echo(text, pane: "p3")
        return ["state": "done", "pane_id": "p3"]
    }

    /// A message the phone sent, played out as a Mac's agent would.
    private func echo(_ text: String, pane: String) {
        if Self.echoQueues { return echoQueue(text, pane: pane) }
        Task {
            try? await Task.sleep(for: .seconds(1.5))
            lock.withLock { echoStatus[pane] = "working" }
            pushSnapshot()
            try? await Task.sleep(for: .seconds(1.5))
            let n = lock.withLock { echoed[pane, default: []].count }
            append(["id": .string("echo-u\(n)"), "kind": "user", "time": DevHerdrFixture.iso(0), "text": .string(text)], pane: pane)
            try? await Task.sleep(for: .seconds(2.5))
            append(["id": .string("echo-a\(n)"), "kind": "assistant", "time": DevHerdrFixture.iso(0), "text": "Done. The row keeps its place now."], pane: pane)
            try? await Task.sleep(for: .seconds(0.4))
            lock.withLock { echoStatus[pane] = "done" }
            pushSnapshot()
        }
    }

    private func echoQueue(_ text: String, pane: String) {
        Task {
            func say(_ kind: String, _ text: String) {
                let n = lock.withLock { echoed[pane, default: []].count }
                append(["id": .string("echo-\(n)"), "kind": .string(kind), "time": DevHerdrFixture.iso(0), "text": .string(text)], pane: pane)
            }
            func change(_ body: (inout [HerdrQueuedMessage]) -> Void) {
                queue(lock.withLock { body(&echoWaits[pane, default: []]); return echoWaits[pane]! }, in: pane)
            }
            if lock.withLock({ echoStatus[pane] == "working" }) {
                try? await Task.sleep(for: .seconds(0.7))
                // Done meanwhile: then it is one sent at rest.
                guard lock.withLock({ echoStatus[pane] == "working" }) else { return echoQueue(text, pane: pane) }
                return change { $0.append(.init(id: UUID().uuidString, text: text, editable: true)) }
            }
            try? await Task.sleep(for: .seconds(1))
            lock.withLock { echoStatus[pane] = "working" }
            pushSnapshot()
            try? await Task.sleep(for: .seconds(0.8))
            say("user", text)
            try? await Task.sleep(for: .seconds(2))
            say("assistant", "On it. Reading the list's layout first.")
            // At work long enough for more to be typed and to wait.
            try? await Task.sleep(for: .seconds(Double(ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_ECHO_BUSY"] ?? "") ?? 2))
            while true {
                try? await Task.sleep(for: .seconds(2.5))
                // Over only with nothing waiting, or that would wait for ever.
                guard let next = lock.withLock({ () -> HerdrQueuedMessage? in
                    let next = echoWaits[pane]?.first
                    if next == nil { echoStatus[pane] = "done" }
                    return next
                }) else { break }
                say("user", next.text)
                try? await Task.sleep(for: .seconds(0.06))
                change { $0.removeAll { $0.id == next.id } }
                try? await Task.sleep(for: .seconds(1.5))
                say("assistant", "Done. The row keeps its place now.")
            }
            pushSnapshot()
        }
    }

    /// What a test's agent answers to the queue taken back, in place of what
    /// waits in echoWaits.
    var gives: (@Sendable () async throws -> JSONValue)?

    /// POST /api/herdr/queue/take: the queue is empty a moment before the
    /// words are here, as on a real Mac.
    private func takeQueue(_ pane: String) async throws -> JSONValue {
        if let gives { return try await gives() }
        try? await Task.sleep(for: .seconds(0.4))
        let all = lock.withLock { echoWaits.removeValue(forKey: pane) ?? [] }
        guard !all.isEmpty else { return ["error": ["code": "queue_empty", "message": "the agent has taken the message in already"]] }
        queue([], in: pane)
        try? await Task.sleep(for: .seconds(0.8))
        var files: [JSONValue] = [], words: [String] = []
        for m in all {
            var parts = m.text.split(separator: " ", omittingEmptySubsequences: false)[...]
            while let path = parts.first, path.contains("/uploads/") { files.append(.string(String(parts.removeFirst()))) }
            if !parts.isEmpty { words.append(parts.joined(separator: " ")) }
        }
        return ["ok": true, "text": .string(words.joined(separator: "\n")), "attachments": .array(files)]
    }

    private func append(_ item: JSONValue, pane: String) {
        let (socket, end) = lock.withLock { () -> (FakeSocket?, Int) in
            echoed[pane, default: []].append(item)
            return (chatStreams[pane], 4000 + echoed[pane]!.count * 10)
        }
        let msg: JSONValue = ["type": "items", "end": .number(Double(end)), "items": [item]]
        socket?.push(String(decoding: msg.encoded(), as: UTF8.self))
    }

    var isEncrypted: Bool { true }

    /// The chat a pane shows, by the flags the run was started with.
    private static func page(_ pane: String, edit: Bool) -> JSONValue {
        let env = ProcessInfo.processInfo.environment
        let cite = pane == "p3" && env["ALMA_DEV_HERDR_CITE"] == "1"
        let sent = pane == "p3" && env["ALMA_DEV_HERDR_SENT"] == "1"
        let mermaid = pane == "p3" && env["ALMA_DEV_HERDR_MERMAID"] == "1"
        let codeURL = pane == "p3" && env["ALMA_DEV_HERDR_CODEURL"] == "1"
        if pane == "p3" && env["ALMA_DEV_HERDR_THOUGHTS"] == "1" { return DevHerdrFixture.stepThoughtsChat }
        if pane == "p3" && env["ALMA_DEV_HERDR_RAIL"] == "1" { return DevHerdrFixture.railChat }
        if pane == "p4", let n = Int(env["ALMA_DEV_HERDR_LONG"] ?? "") { return DevHerdrFixture.longChat(n) }
        return codeURL ? DevHerdrFixture.codeURLChat : mermaid ? DevHerdrFixture.mermaidChat : pane == "p9" ? DevHerdrFixture.agyChat : pane == "p4" ? DevHerdrFixture.workingChat : cite ? DevHerdrFixture.citeChat : sent ? DevHerdrFixture.sentChat : edit ? DevHerdrFixture.editChat : DevHerdrFixture.chat
    }

    /// Rewind (AgentRewind.swift): every message the user sent in the
    /// pane's chat is a point; the first has no snapshot of the code, so
    /// only its conversation goes back. The code would change seven files.
    /// A rewind takes a moment and gives the message back.
    private func rewindRoute(_ method: String, _ path: String, body: JSONValue?, edit: Bool) -> JSONValue {
        let query = URLComponents(string: path)?.queryItems ?? []
        let pane = query.first { $0.name == "pane" }?.value ?? body?["pane_id"]?.string ?? "p1"
        let users = (Self.page(pane, edit: edit)["items"]?.array ?? []).filter { $0["kind"]?.string == "user" }
        if path.hasPrefix("/api/herdr/rewind/points") {
            return ["supported": true, "conversation": true, "code": true, "agent": "claude",
                    "points": .array(users.enumerated().map { i, item in
                        ["id": item["id"] ?? "", "text": item["text"] ?? "", "time": item["time"] ?? .null, "code": .bool(i > 0),
                         "modes": i > 0 ? ["both", "conversation", "code"] : ["conversation"]]
                    })]
        }
        if path.hasPrefix("/api/herdr/rewind/preview") {
            return ["changes": ["files": 7, "insertions": 42, "deletions": 18,
                                "paths": ["project.yml", "scripts/build-sqlite.sh", "Alma/Chat/ChatView.swift", "Vendor/SQLite.xcframework/Info.plist", "Alma/App/AlmaApp.swift"]]]
        }
        let id = body?["message_id"]?.string
        let said = users.first { $0["id"]?.string == id }?["text"]?.string ?? ""
        return ["ok": true, "text": .string(said), "conversation": .bool(body?["mode"]?.string != "code"), "code": .bool(body?["mode"]?.string != "conversation"),
                "files": 7, "session_id": .string("s-" + pane + "-rewound")]
    }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        // A chat read before the link dropped: ALMA_DEV_HERDR_KEEP_CHAT=1.
        let keep = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_KEEP_CHAT"] == "1" && (path.hasPrefix("/api/herdr/chat") || path.hasPrefix("/api/herdr/rpc"))
        guard reachable || keep else { throw URLError(.timedOut) }
        // A legion operation (ALMA_DEV_LEGION).
        if path.hasPrefix("/api/legion/") {
            let (status, json) = DevLegionFixture.handle(method, path, body: body)
            return HTTPResponse(status: status, headers: ["content-type": "application/json"], body: json.encoded())
        }
        // ALMA_DEV_HERDR_ALMA_LEAD=1: three of the chats work for an Alma chat.
        if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_ALMA_LEAD"] == "1", ["/api/lead/all", "/api/herdr/swarms"].contains(path) {
            let lead: JSONValue = ["ref": "alma:release", "title": "Ship the spring release", "active": true, "children": ["herdr:p1", "herdr:p2", "herdr:p4"]]
            return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: JSONValue.object(["leads": .array([lead]), "swarms": []]).encoded())
        }
        // Lead links (ALMA_DEV_LEAD).
        if path.hasPrefix("/api/lead/") {
            let (status, json) = DevLeadFixture.enabled ? DevLeadFixture.handle(method, path, body: body) : (404, ["error": "Not found"])
            return HTTPResponse(status: status, headers: ["content-type": "application/json"], body: json.encoded())
        }
        // Live translation goes to a real Alma (ALMA_DEV_TRANSLATE_URL); without
        // one the stand-in answers as an older Mac does.
        if path.hasPrefix("/api/translate/live") {
            let env = ProcessInfo.processInfo.environment
            if let hold = env["ALMA_DEV_TRANSLATE_HOLD"].flatMap(Double.init) { try await Task.sleep(for: .seconds(hold)) }
            if env["ALMA_DEV_TRANSLATE_URL"] == "fake", path == "/api/translate/live" {
                let texts = body.flatMap { JSONValue.parse($0) }?["segments"]?.array?.compactMap(\.string) ?? []
                let json: JSONValue = ["translations": .array(texts.map { .string("（译）" + $0) })]
                return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: json.encoded())
            }
            guard let base = env["ALMA_DEV_TRANSLATE_URL"], let url = URL(string: base + path) else {
                return HTTPResponse(status: 404, headers: [:], body: Data())
            }
            var req = URLRequest(url: url)
            req.httpMethod = method
            req.httpBody = body
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            let (data, resp) = try await URLSession.shared.data(for: req)
            return HTTPResponse(status: (resp as? HTTPURLResponse)?.statusCode ?? 502, headers: ["content-type": "application/json"], body: data)
        }
        let edit = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_APPROVAL"] == "edit"
        // ALMA_DEV_HERDR_APPROVAL=trust: Claude in a new folder asks to trust
        // it before it has a session, so there is no chat yet.
        let trust = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_APPROVAL"] == "trust"
        if path.hasPrefix("/api/herdr/scheduled-send") {
            let (status, json) = scheduledSendRoute(method, path, body: body.flatMap { JSONValue.parse($0) })
            return HTTPResponse(status: status, headers: ["content-type": "application/json"], body: json.encoded())
        }
        let json: JSONValue
        if path.hasPrefix("/api/workspaces/") || path.hasPrefix("/api/terminal/") {
            json = dockRoute(method, path, body: body.flatMap { JSONValue.parse($0) })
        } else if path.hasPrefix("/api/herdr/info") {
            json = ["online": true]
        } else if path == "/api/settings", method == "PUT" || !Self.macSettings.isEmpty {
            // Merged a group at a time and answered whole, as the Mac does.
            if method == "PUT", ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_SETTINGS_FAIL"] == "1" { throw URLError(.networkConnectionLost) }
            let put = method == "PUT" ? body.flatMap { JSONValue.parse($0)?.object } : nil
            json = lock.withLock {
                for (k, v) in put ?? [:] { settings[k] = .object((settings[k]?.object ?? [:]).merging(v.object ?? [:]) { $1 }) }
                return .object(settings)
            }
        } else if path.hasPrefix("/api/herdr/mutes") {
            json = ["workspaces": [], "tabs": []]
        } else if path.hasPrefix("/api/herdr/worktree-settings") {
            // As sent, the way the Mac keeps it.
            let put = body.flatMap { JSONValue.parse($0) }
            json = ["workspace": put?["workspace"] ?? .null, "on": put?["on"] ?? true, "base": put?["base"] ?? "main"]
        } else if path.hasPrefix("/api/herdr/workspace-dirs") {
            // The folders as sent, `~` spelled out, as the Mac keeps them.
            let put = body.flatMap { JSONValue.parse($0) }
            let dirs = (put?["dirs"]?.array ?? []).compactMap(\.string).map { $0.hasPrefix("~/") ? "/Users/me" + $0.dropFirst() : $0 }
            json = ["workspace": put?["workspace"] ?? .null, "dirs": .array(dirs.map(JSONValue.string))]
        } else if path.hasPrefix("/api/herdr/pins") {
            let put = method == "PUT" ? body.flatMap { JSONValue.parse($0) } : nil
            let (tabs, workspaces): ([JSONValue], [JSONValue]) = lock.withLock {
                if let tab = put?["tab"]?.string {
                    if put?["pinned"]?.bool == false {
                        pins.removeAll { $0 == tab }
                    } else if !pins.contains(tab) {
                        pins.append(tab)
                    }
                } else if let tabs = put?["tabs"]?.array {
                    pins = tabs.compactMap(\.string)
                }
                if let ws = put?["workspace"]?.string {
                    if put?["pinned"]?.bool == false {
                        workspacePins.removeAll { $0 == ws }
                    } else if !workspacePins.contains(ws) {
                        workspacePins.append(ws)
                    }
                } else if let wss = put?["workspaces"]?.array {
                    workspacePins = wss.compactMap(\.string)
                }
                return (pins.map(JSONValue.string), workspacePins.map(JSONValue.string))
            }
            json = ["tabs": .array(tabs), "workspaces": .array(workspaces)]
            if Self.coreRestart, let tab = put?["tab"]?.string, put?["pinned"]?.bool != false { restartCore(away: tab) }
        } else if path.hasPrefix("/api/herdr/later") {
            let put = method == "PUT" ? body.flatMap { JSONValue.parse($0) } : nil
            let nowMs = Date.now.timeIntervalSince1970 * 1000
            let tabsObj: [String: JSONValue] = lock.withLock {
                laterTabs = laterTabs.filter { $0.value > nowMs }
                if let map = put?["tabs"]?.object {
                    var next: [String: Double] = [:]
                    for (k, v) in map {
                        if let ms = v.double, ms.isFinite, ms > nowMs { next[k] = ms.rounded() }
                    }
                    laterTabs = next
                } else if let tab = put?["tab"]?.string, !tab.isEmpty {
                    if let ms = put?["until"]?.double, ms.isFinite, ms > nowMs {
                        laterTabs[tab] = ms.rounded()
                        doneTabs?[tab] = nil
                    } else {
                        laterTabs.removeValue(forKey: tab)
                    }
                }
                var out: [String: JSONValue] = [:]
                for (k, v) in laterTabs { out[k] = .number(v) }
                return out
            }
            json = ["tabs": .object(tabsObj)]
        } else if path.hasPrefix("/api/herdr/done") {
            let put = method == "PUT" ? body.flatMap { JSONValue.parse($0) } : nil
            let kept: [String: JSONValue]? = lock.withLock {
                if let tab = put?["tab"]?.string, !tab.isEmpty, doneTabs != nil {
                    let now = (Date.now.timeIntervalSince1970 * 1000).rounded()
                    let at = put?["done"]?.double.map { min($0, now) } ?? (put?["done"]?.bool == true ? now : 0)
                    doneTabs?[tab] = at > 0 ? at : nil
                    if at > 0 { laterTabs.removeValue(forKey: tab) }
                }
                return doneTabs?.mapValues { .number($0) }
            }
            guard let kept else { return HTTPResponse(status: 404, headers: [:], body: Data()) }
            json = ["tabs": .object(kept)]
        } else if path.hasPrefix("/api/herdr/archive") {
            json = archiveRoute(method, path, body: body.flatMap { JSONValue.parse($0) })
        } else if path.hasPrefix("/api/fs/mkdir") {
            let req = body.flatMap { JSONValue.parse($0) }
            let parent = req?["parent"]?.string ?? "/Users/me", name = (req?["name"]?.string ?? "").trimmingCharacters(in: .whitespaces)
            guard !name.isEmpty, !name.contains("/") else {
                return HTTPResponse(status: 400, headers: ["content-type": "application/json"], body: (["error": "Not a valid folder name", "code": "EINVAL"] as JSONValue).encoded())
            }
            lock.withLock { madeFolders[parent, default: []].append(name) }
            json = ["path": .string(parent + "/" + name)]
        } else if path.hasPrefix("/api/fs/browse") {
            // The Mac's folders, for the New Workspace folder walk.
            let q = URLComponents(string: path)?.queryItems?.first { $0.name == "path" }?.value
            let home = "/Users/me"
            let dir = q == nil || q == "~" ? home : (q!.hasPrefix("~/") ? home + q!.dropFirst(1) : q!)
            let tree: [String: [String]] = [
                "/": ["Applications", "Library", "System", "Users"],
                "/Users": ["me", "Shared"],
                home: ["Desktop", "Documents", "Downloads", "Movies", "Music", "Pictures", "workspace"],
                home + "/workspace": ["projects", "scratch"],
                home + "/workspace/projects": ["alma", "avante.nvim", "Eragon_s", "magpie", "website"],
            ]
            let parent = (dir as NSString).deletingLastPathComponent
            let made = lock.withLock { madeFolders[dir] ?? [] }
            json = ["path": .string(dir), "parent": dir == "/" ? .null : .string(parent), "home": .string(home), "truncated": false,
                    "entries": .array(((tree[dir] ?? []) + made).sorted { $0.localizedStandardCompare($1) == .orderedAscending }.map { ["name": .string($0), "path": .string(dir == "/" ? "/" + $0 : dir + "/" + $0)] })]
        } else if path.hasPrefix("/api/herdr/search") {
            // What the chats said: one hit, in a chat whose name doesn't match.
            let q = URLComponents(string: path)?.queryItems?.first { $0.name == "q" }?.value ?? ""
            json = ["hits": .array(q.isEmpty ? [] : [["pane": "p6", "snippet": .string("…so the \(q) lands after the build step, and the notes list it under Fixes. I'll draft the rest once…")]])]
        } else if path.hasPrefix("/api/herdr/ongoing") {
            let pane = URLComponents(string: path)?.queryItems?.first { $0.name == "pane" }?.value
            var map = (ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_GOAL"] ?? "").isEmpty ? [:] : DevHerdrFixture.ongoing.object ?? [:]
            if let pane { map = map.filter { $0.key == pane } }
            json = ["ongoing": .object(map), "now": .number(Date.now.timeIntervalSince1970 * 1000)]
        } else if Self.codex, path.hasPrefix("/api/herdr/models"), path.contains("agent=codex") {
            json = ["models": [["id": "gpt-6-sol", "label": "GPT-6 Sol"], ["id": "gpt-5.5", "label": "GPT-5.5"], ["id": "gpt-gone", "label": "GPT Gone"]],
                    "efforts": ["low", "medium", "high"],
                    "launch": ["model": ["--model", "{model}"], "effort": ["-c", "model_reasoning_effort={effort}"]],
                    "current": ["model": "gpt-6-sol", "effort": "medium"]]
        } else if !Self.openCode.isEmpty, path.hasPrefix("/api/herdr/models"), path.contains("agent=opencode") {
            let efforts: JSONValue = ["low", "medium", "high"]
            json = ["models": [["id": "anthropic/claude-opus-5-5", "label": "Claude Opus 5.5", "group": "Anthropic", "efforts": efforts],
                               ["id": "work/claude-opus-5-5", "label": "Opus at Work", "group": "Work", "efforts": efforts],
                               ["id": "zai/glm-5", "label": "GLM 5", "group": "Z.AI"],
                               ["id": "mine/locked", "label": "Locked", "group": "Mine"]],
                    "launch": ["model": ["--model", "{model}"], "effort": ["--variant", "{effort}"]],
                    "current": ["model": "anthropic/claude-opus-5-5", "effort": "high"], "switch": .bool(Self.openCode != "old")]
        } else if !Self.openCode.isEmpty, path == "/api/herdr/launch" {
            // A new chat's first message: what it starts with goes to the
            // prompt log, and it opens as p5.
            log(prompt: "launch " + (body.flatMap { JSONValue.parse($0) }?["args"]?.array ?? []).compactMap(\.string).joined(separator: " "))
            json = ["state": "done", "pane_id": "p5"]
        } else if Self.echo, path == "/api/herdr/launch" {
            json = await launch(body.flatMap { JSONValue.parse($0) })
        } else if !Self.move.isEmpty, path == "/api/herdr/migrate" || path == "/api/herdr/move-to-tui" {
            log(prompt: path + (body.map { " " + String(decoding: $0, as: UTF8.self) } ?? ""))
            json = path.hasSuffix("migrate")
                ? ["type": "migrate", "legacy": 0, "core": "running", "on_core": 3,
                   "state": ["running": false, "total": 3, "done": 3, "moved": 3, "skipped": [], "finished_at": 1]]
                : ["type": "migrate", "legacy": 5, "core": "running", "on_core": 1, "stay": true,
                   "back": ["running": false, "total": 6, "done": 6, "moved": 5, "finished_at": 1,
                            "skipped": [["pane_id": "p1", "title": "Fix the iOS archive", "reason": "busy"]]]]
            lock.withLock { migration = json }
        } else if Self.accounts, path == "/api/herdr/agents" {
            json = ["installed": ["claude", "codex"],
                    "accounts": [["id": "acc1", "name": "Work", "agent": "claude"], ["id": "acc2", "name": "Personal", "agent": "codex"]]]
        } else if Self.accounts, path == "/api/herdr/launch" {
            log(prompt: "launch on " + (body.flatMap { JSONValue.parse($0) }?["account"]?.string ?? "the default"))
            json = ["state": "done", "pane_id": "p5"]
        } else if path.hasPrefix("/api/herdr/models") {
            // A new chat's model and level (AgentModelButton), as a current
            // Mac lists Claude Code's, starting on Opus at high with no
            // flags; ALMA_DEV_HERDR_LAUNCH=none: an older Mac, models only,
            // so no pickers.
            let old = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LAUNCH"] == "none"
            json = old ? ["models": .array(DevHerdrFixture.launchModels)] : [
                "models": .array(DevHerdrFixture.launchModels),
                "efforts": ["low", "medium", "high", "xhigh", "max"],
                "launch": ["model": ["--model", "{model}"], "effort": ["--effort", "{effort}"]],
                "current": ["model": "opus", "effort": "high"],
            ]
        } else if path.hasPrefix("/api/herdr/recap") {
            let recap = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_RECAP"] ?? ""
            if recap.isEmpty || recap == "none" { return HTTPResponse(status: 404, headers: [:], body: Data()) }
            let sent = body.flatMap { JSONValue.parse($0) }
            let pane = URLComponents(string: path)?.queryItems?.first { $0.name == "pane" }?.value ?? sent?["pane_id"]?.string ?? "p1"
            if method == "POST" { try await Task.sleep(for: .seconds(2)) }
            var recaps = DevHerdrFixture.recaps
            if method != "POST" { recaps.removeLast() }
            json = ["session_id": .string("s-" + pane), "recaps": .array(recaps), "made": .bool(method == "POST")]
        } else if path.hasPrefix("/api/herdr/workspace-icons"), ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_ICONS"] == "1" {
            json = ["icons": ["w1": .string(await DevHerdrFixture.logo())]]
        } else if path.hasPrefix("/api/herdr/landed") {
            if ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LANDED"] == "none" { return HTTPResponse(status: 404, headers: [:], body: Data()) }
            json = ["landed": DevHerdrFixture.landed]
        } else if path.hasPrefix("/api/herdr/prs") {
            json = ["prs": DevHerdrFixture.prs]
        } else if path.hasPrefix("/api/herdr/pr/merge") {
            json = ["ok": true]
        } else if path.hasPrefix("/api/herdr/swarm") {
            // A swarm for p4's chat: ALMA_DEV_HERDR_SWARM=1 (DevSwarmFixture).
            let pane = URLComponents(string: path)?.queryItems?.first { $0.name == "pane" }?.value
            json = DevSwarmFixture.enabled && (pane == nil || pane == "p4") ? DevSwarmFixture.handle(method, path, body: body) : ["swarm": .null]
        } else if path.hasPrefix("/api/herdr/chat"), trust {
            json = ["error": ["code": "no_agent_session"]]
        } else if path == "/api/herdr/queue/take" {
            json = try await takeQueue(body.flatMap { JSONValue.parse($0) }?["pane_id"]?.string ?? "")
        } else if path.hasPrefix("/api/herdr/rewind") {
            if method == "POST" { try await Task.sleep(for: .seconds(1.5)) }
            json = rewindRoute(method, path, body: body.flatMap { JSONValue.parse($0) }, edit: edit)
        } else if path.hasPrefix("/api/herdr/chat/turns"), let n = Int(ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LONG"] ?? "") {
            // A weeks-long loop's rail: thousands of messages sent before the
            // page, as a real Mac lists them (ALMA_DEV_HERDR_LONG_TURNS=k).
            let older = Int(ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LONG_TURNS"] ?? "") ?? 4000
            let held = Self.richLong
                ? stride(from: 0, to: n, by: 5).map { DevHerdrFixture.richItem($0) }
                : (DevHerdrFixture.longChat(n)["items"]?.array ?? []).filter { $0["kind"]?.string == "user" }
            let turns: [JSONValue] = (0..<older).map { ["id": .string("old\($0)"), "text": .string("check the job and continue #\($0)")] }
                + held.map { ["id": $0["id"] ?? .null, "text": $0["text"] ?? .null] }
            json = ["session_id": "s-p4", "turns": .array(turns)]
        } else if path.hasPrefix("/api/herdr/chat?"), Self.richLong, let n = Int(ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LONG"] ?? ""),
                  URLComponents(string: path)?.queryItems?.first(where: { $0.name == "pane" })?.value == "p4" {
            // The rich long chat, a page at a time as the Mac serves it.
            let q = URLComponents(string: path)?.queryItems ?? []
            if q.contains(where: { $0.name == "since" }) {
                json = ["page": ["start": .number(Double(n)), "end": 1_000_000, "items": []], "session_id": "s-p4"]
            } else {
                // ALMA_DEV_HERDR_OLDER_MS: how long an earlier page takes.
                if q.contains(where: { $0.name == "before" }), let ms = Int(ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_OLDER_MS"] ?? "") {
                    try await Task.sleep(for: .milliseconds(ms))
                }
                json = ["page": DevHerdrFixture.richPage(
                    n,
                    before: q.first { $0.name == "before" }?.value.flatMap(Int.init),
                    limit: q.first { $0.name == "limit" }?.value.flatMap(Int.init)
                ), "session_id": "s-p4"]
            }
        } else if path.hasPrefix("/api/herdr/chat"), let file = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_CHAT_FILE"],
                  let data = FileManager.default.contents(atPath: file) {
            // A real Mac's /api/herdr/chat answer, saved to a file: that chat
            // as it is, for whichever agent opens. A file of every page of
            // one ({"latest": answer, "<before>": answer, …}) answers "Load
            // earlier" page by page, as the Mac does.
            if let pages = JSONValue.parse(data), let latest = pages["latest"] {
                let before = URLComponents(string: path)?.queryItems?.first { $0.name == "before" }?.value
                return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: (before.flatMap { pages[$0] } ?? latest).encoded())
            }
            return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: data)
        } else if path.hasPrefix("/api/herdr/chat") {
            let pane = URLComponents(string: path)?.queryItems?.first { $0.name == "pane" }?.value ?? "p1"
            var page = Self.page(pane, edit: edit)
            if pane == "p1", ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_APPROVAL"] == "ask-stall", case .object(var o) = page {
                o["items"] = .array((page["items"]?.array ?? []) + [DevHerdrFixture.askCall])
                page = .object(o)
            }
            if Self.echo, ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_ECHO_NEW"] == "1", case .object(var o) = page {
                o["items"] = .array([])
                page = .object(o)
            }
            if Self.echo, let more = lock.withLock({ echoed[pane] }), case .object(var o) = page {
                o["items"] = .array((page["items"]?.array ?? []) + more)
                o["end"] = .number(Double(4000 + more.count * 10))
                page = .object(o)
            }
            var out: [String: JSONValue] = ["page": page, "session_id": .string("s-" + pane)]
            // What Claude Code runs on (the composer's model and level chips);
            // ALMA_DEV_HERDR_LAUNCH=none: an older Mac, which says nothing.
            if ["p1", "p3", "p4", "p6", "p8"].contains(pane), ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LAUNCH"] != "none" {
                out["settings"] = ["model": "claude-opus-5-5", "effort": "high", "models": ["aliases": [:], "configured": [], "start": "opus", "effort": "high"],
                                   "contextTokens": 48200]
            }
            if Self.codex, pane == "p5" { out["settings"] = ["model": .string(lock.withLock { codexModel }), "effort": "medium", "contextTokens": 48200] }
            if !Self.openCode.isEmpty, pane == "p5" { out["settings"] = .object(lock.withLock { openCodeRuns }) }
            if pane == "p4", ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_QUEUED"] == "1" {
                out["queued"] = [["id": "q1", "text": "Then run the whole UI suite once."]]
            }
            json = .object(out)
        } else if path.hasPrefix("/api/herdr/file?"), let root = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_FILE_ROOT"] {
            // The pictures a saved chat (ALMA_DEV_HERDR_CHAT_FILE) shows, by
            // file name, from a folder beside it.
            let file = URLComponents(string: path)?.queryItems?.first { $0.name == "path" }?.value ?? ""
            let name = (file as NSString).lastPathComponent
            guard let data = FileManager.default.contents(atPath: (root as NSString).appendingPathComponent(name)) else {
                return HTTPResponse(status: 404, headers: [:], body: Data())
            }
            return HTTPResponse(status: 200, headers: ["content-type": "image/png"], body: data)
        } else if path.hasPrefix("/api/herdr/sent") {
            // Only what sentChat sent and is still there; the build is gone.
            let file = URLComponents(string: path)?.queryItems?.first { $0.name == "path" }?.value ?? ""
            if file.hasSuffix(".mp4") {
                return HTTPResponse(status: 200, headers: ["content-type": "video/mp4"], body: try await FakeChatFilesBackend.clip())
            }
            guard let data = DevHerdrFixture.sentFile(file) else { return HTTPResponse(status: 404, headers: [:], body: Data()) }
            let type = file.hasSuffix(".pdf") ? "application/pdf" : file.hasSuffix(".html") ? "text/html" : "image/png"
            return HTTPResponse(status: 200, headers: ["content-type": type], body: data)
        } else if path.hasPrefix("/api/generative-ui/document") {
            let req = body.flatMap { JSONValue.parse($0) }
            json = ["document": .string(DevHerdrFixture.widgetDocument(req?["html"]?.string ?? "", dark: req?["isDark"]?.bool ?? false))]
        } else if path.hasPrefix("/api/herdr/subagent") {
            json = ["page": ["start": 0, "end": 2, "items": [
                ["id": "s1", "kind": "user", "time": .string(Date.now.addingTimeInterval(-60).ISO8601Format()), "text": "Find every menu test"],
                ["id": "s2", "kind": "assistant", "time": .string(Date.now.addingTimeInterval(-30).ISO8601Format()), "text": "Four menu tests, all in MenuUITests."],
            ]], "agent": ["type": "Explore", "finished": true]]
        } else if path.hasPrefix("/api/herdr/commands"), path.contains("kind=mentions") {
            // Claude Code's subagents, the "@" list (X: @Michael25651150).
            json = ["commands": [
                ["name": "code-reviewer", "description": "Reviews the diff for bugs before a commit", "source": "agent"],
                ["name": "tools:tester", "description": "Writes and runs the tests", "source": "agent"],
                ["name": "general-purpose", "description": "Researches complex questions, searches code and runs multi-step tasks", "source": "agent"],
                ["name": "Explore", "description": "Explores a codebase fast: finds files, searches code, answers questions about it", "source": "agent"],
            ]]
        } else if path.hasPrefix("/api/herdr/commands") {
            json = ["commands": [
                ["name": "ship", "description": "Bump the version, tag and release", "source": "command"],
                ["name": "tf", "description": "Build and upload to TestFlight", "source": "command"],
                ["name": "skill:design-mockups", "description": "Render before/after mockups in the simulator", "source": "skill"],
            ]]
        } else if path.hasPrefix("/api/herdr/files/content") {
            // The pane's folder (AgentFilesModel): one Markdown file, for
            // Quote and Add as Reference from its preview.
            let file = URLComponents(string: path)?.queryItems?.first { $0.name == "path" }?.value ?? ""
            guard file == "NOTES.md" else { return HTTPResponse(status: 404, headers: ["content-type": "application/json"], body: Data(#"{"error":"Not found"}"#.utf8)) }
            json = ["content": .string(DevHerdrFixture.notes), "language": "markdown", "size": .number(Double(DevHerdrFixture.notes.utf8.count))]
        } else if path.hasPrefix("/api/herdr/files/binary") {
            return HTTPResponse(status: 200, headers: ["content-type": "text/markdown"], body: Data(DevHerdrFixture.notes.utf8))
        } else if path.hasPrefix("/api/herdr/files") {
            json = ["files": [["name": "NOTES.md", "path": "NOTES.md", "type": "file", "size": .number(Double(DevHerdrFixture.notes.utf8.count))]]]
        } else if path.hasPrefix("/api/herdr/rpc") {
            let method = body.flatMap { JSONValue.parse($0) }?["method"]?.string
            let params = body.flatMap { JSONValue.parse($0) }?["params"]
            if method == "agent.prompt", let text = params?["text"]?.string { log(prompt: text) }
            let paneID = params?["pane_id"]?.string ?? ""
            // ALMA_DEV_HERDR_READ_MS=<ms>: each screen read takes that long, as over the relay.
            if method == "pane.read", let ms = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_READ_MS"].flatMap(Int.init) {
                try? await Task.sleep(for: .milliseconds(ms))
            }
            if Self.codex, method == "agent.prompt", params?["target"]?.string == "p5", let text = params?["text"]?.string, text.hasPrefix("/model ") {
                let id = text.split(separator: " ")[1]
                lock.withLock {
                    if id != "gpt-gone" { codexModel = String(id) }
                    codexNotes.append(id == "gpt-gone" ? "■ Model '\(id)' is unavailable. Use /model to see available\nmodels." : "• Model changed to \(id) medium for this session only")
                }
            }
            if !Self.openCode.isEmpty, method == "agent.prompt", params?["target"]?.string == "p5", let text = params?["text"]?.string {
                let words = text.split(separator: " ").map(String.init)
                if text == "/model mine/locked" {
                    json = ["error": ["code": "opencode_model", "message": "OpenCode has no model mine/locked"]]
                    return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: json.encoded())
                }
                lock.withLock {
                    if words.count == 2, words[0] == "/model", let slash = words[1].firstIndex(of: "/") {
                        openCodeRuns["modelProvider"] = .string(String(words[1][..<slash]))
                        openCodeRuns["model"] = .string(String(words[1][words[1].index(after: slash)...]))
                        openCodeRuns["effort"] = nil
                    }
                    if words.count == 2, words[0] == "/effort" { openCodeRuns["effort"] = words[1] == "default" ? nil : .string(words[1]) }
                }
            }
            if Self.codex, method == "pane.read", paneID == "p5" {
                let notes = lock.withLock { codexNotes }
                json = ["result": ["read": ["text": .string((notes + ["› Ask Codex to do anything"]).joined(separator: "\n\n"))]]]
                return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: json.encoded())
            }
            // ALMA_DEV_HERDR_ECHO_FAIL: the agent gets nothing.
            if Self.echo, method == "agent.prompt", let fail = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_ECHO_FAIL"]?.split(separator: ":", maxSplits: 1),
               let wait = fail.first.flatMap({ Double($0) }), fail.count == 1 || params?["text"]?.string?.contains(fail[1]) == true {
                try? await Task.sleep(for: .seconds(wait))
                json = ["error": ["message": "No such pane", "code": "gone"]]
                return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: json.encoded())
            }
            if Self.echo, method == "agent.prompt", let pane = params?["target"]?.string, let text = params?["text"]?.string {
                echo(text, pane: pane)
            }
            // A new tab: in a worktree it takes the Mac seconds
            // (ALMA_DEV_HERDR_WT_MS, 4000 by default), telling its steps
            // over that time to a progress id, and fails with
            // ALMA_DEV_HERDR_WT_FAIL's message, once; it opens as p1.
            if method == "tab.create" {
                let env = ProcessInfo.processInfo.environment
                let wt = params?["worktree"]
                if wt?.bool == true || wt?["progress"] != nil {
                    let total = Int(env["ALMA_DEV_HERDR_WT_MS"] ?? "") ?? 4000
                    let fails = env["ALMA_DEV_HERDR_WT_FAIL"].map { !$0.isEmpty && !Self.wtFailed } ?? false
                    var steps: [(String, String)] = [("repo", "alma"), ("fetch", "origin"), ("base", "origin/main"),
                                                     ("dir", "~/alma/worktrees/alma/brave-otter"), ("branch", "brave-otter")]
                    if fails { steps.removeLast() }
                    let progress = wt?["progress"]?.string
                    let say = { [lock, weak self] (step: String, detail: String) in
                        guard let progress, let events = lock.withLock({ self?.events }) else { return }
                        let msg: JSONValue = ["type": "worktree_progress", "id": .string(progress), "step": .string(step), "detail": .string(detail)]
                        events.push(String(decoding: msg.encoded(), as: UTF8.self))
                    }
                    for (step, detail) in steps {
                        say(step, detail)
                        try? await Task.sleep(for: .milliseconds(total / steps.count))
                    }
                    if fails, let fail = env["ALMA_DEV_HERDR_WT_FAIL"] {
                        Self.wtFailed = true
                        return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: (["error": ["message": .string(fail)]] as JSONValue).encoded())
                    }
                    say("open", "brave-otter")
                    try? await Task.sleep(for: .milliseconds(600))
                }
                return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: (["result": ["tab": ["tab_id": "t1"], "root_pane": ["pane_id": "p1"]]] as JSONValue).encoded())
            }
            let ask = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_APPROVAL"] ?? ""
            if paneID == "p1", ask == "queue" {
                let stage = lock.withLock { () -> Int in
                    let keys = method == "pane.send_keys" ? params?["keys"]?.array ?? [] : []
                    if keys.contains(where: { $0.string == "enter" }) || (method == "pane.send_text" && params?["text"]?.string?.first?.isNumber == true) {
                        askStage = min(askStage + 1, DevHerdrFixture.queueScreens.count - 1)
                    }
                    return askStage
                }
                let text = DevHerdrFixture.queueScreens[stage]
                let rows = text.components(separatedBy: "\n")
                let cursor: JSONValue = ["row": .number(Double(rows.firstIndex { $0.contains("❯") } ?? 0)), "col": 2, "visible": true]
                json = method == "pane.read" ? ["result": ["read": ["text": .string(text), "cursor": cursor]]]
                    : method == "pane.get" ? ["result": ["pane": ["pane_id": .string(paneID), "agent": "claude", "scroll": ["max_offset_from_bottom": 0, "offset_from_bottom": 0, "viewport_rows": 37]]]]
                    : ["result": .null]
                return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: json.encoded())
            }
            if paneID == "p1", ask == "ask" || ask == "ask-mac" || ask == "ask-stall" {
                if ask == "ask-stall", method == "pane.read" {
                    let first = lock.withLock { () -> Date in
                        let first = askFirstRead ?? Date()
                        askFirstRead = first
                        return first
                    }
                    if Date().timeIntervalSince(first) < 20 { try await Task.sleep(for: .seconds(60)) }
                }
                let stage = lock.withLock { () -> Int in
                    let keys = method == "pane.send_keys" ? params?["keys"]?.array ?? [] : []
                    if keys.contains(where: { $0.string == "enter" }) || (method == "pane.send_text" && params?["text"]?.string?.first?.isNumber == true) {
                        askStage = 1
                    }
                    // Left and right go between the questions, as the row over them says.
                    for key in keys {
                        if key.string == "left" { askStage = max(0, askStage - 1) }
                        if key.string == "right" { askStage = min(DevHerdrFixture.askScreens.count - 1, askStage + 1) }
                    }
                    if method == "pane.read" {
                        let first = askFirstRead ?? Date()
                        askFirstRead = first
                        if ask == "ask-mac", Date().timeIntervalSince(first) > 5 { askStage = 1 }
                    }
                    return askStage
                }
                let text = DevHerdrFixture.askScreens[stage]
                let rows = text.components(separatedBy: "\n")
                let cursor: JSONValue = ["row": .number(Double(rows.firstIndex { $0.contains("❯") } ?? 0)), "col": 2, "visible": true]
                json = method == "pane.read" ? ["result": ["read": ["text": .string(text), "cursor": cursor]]]
                    : method == "pane.get" ? ["result": ["pane": ["pane_id": .string(paneID), "agent": "claude", "scroll": ["max_offset_from_bottom": 0, "offset_from_bottom": 0, "viewport_rows": 37]]]]
                    : ["result": .null]
                return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: json.encoded())
            }
            // ALMA_DEV_HERDR_SCREEN: p1's screen as given (a permission-screens
            // fixture, from HerdrShotsUITests).
            let given = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_SCREEN"]
            // ALMA_DEV_HERDR_LONG: p4's terminal keeps printing, a line every half second.
            let longScreen: String? = paneID == "p4" && ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LONG"] != nil
                ? { let t = Int(Date().timeIntervalSince1970 * 2); return (0..<37).map { "  ⏺ Bash(step \(t - 36 + $0)) ⎿ ok · \(String(repeating: "▪", count: (t + $0) % 40))" }.joined(separator: "\n") }() : nil
            if paneID == "p1", DevScrollingPane.on, method == "pane.read" || method == "pane.layout" {
                if method == "pane.layout" {
                    json = ["result": ["layout": ["panes": [["pane_id": "p1", "rect": ["width": 80, "height": .number(Double(DevScrollingPane.rows))]]]]]]
                } else {
                    let recent = params?["source"]?.string == "recent"
                    let text = recent ? DevScrollingPane.recent(Int(params?["lines"]?.double ?? 500)) : DevScrollingPane.screen()
                    json = ["result": ["read": ["text": .string(text)]]]
                }
                return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: json.encoded())
            }
            var screen = longScreen ?? (paneID == "p9" ? DevHerdrFixture.agyScreen : paneID == "p1" ? (given ?? (trust ? DevHerdrFixture.trustScreen : edit ? DevHerdrFixture.editScreen : DevHerdrFixture.screen)) : "")
            // What the phone typed, echoed as a shell would: a line per
            // Enter, then the input line ("❯ "), so a UI test reads it back.
            let echo = lock.withLock { () -> (sent: [String], input: String) in
                var e = typed[paneID] ?? ([], "")
                if method == "pane.send_text", let text = params?["text"]?.string, text.hasPrefix("\u{1B}[<6") {
                    var w = wheel[paneID] ?? (0, 0)
                    w.up += text.components(separatedBy: "\u{1B}[<64;").count - 1
                    w.down += text.components(separatedBy: "\u{1B}[<65;").count - 1
                    wheel[paneID] = w
                } else if method == "pane.send_text" { e.input += params?["text"]?.string ?? "" }
                for key in method == "pane.send_keys" ? params?["keys"]?.array ?? [] : [] {
                    switch key.string {
                    case "backspace": if !e.input.isEmpty { e.input.removeLast() }
                    case "enter": e.sent.append(e.input); e.input = ""
                    case let k?: e.sent.append("<\(k)>")
                    default: break
                    }
                }
                typed[paneID] = e
                return e
            }
            // The cursor, for a reader that asks: after the input, as a shell
            // leaves it.
            var cursor: JSONValue = .null
            if !echo.sent.isEmpty || !echo.input.isEmpty {
                screen += (screen.isEmpty ? "" : "\n") + (echo.sent.map { "sent: " + $0 } + ["❯ " + echo.input]).joined(separator: "\n")
                if params?["cursor"]?.bool == true {
                    let row = screen.components(separatedBy: "\n").count - 1
                    cursor = ["row": .number(Double(row)), "col": .number(Double(2 + TerminalCells.width(of: echo.input))), "visible": true]
                }
            }
            if paneID == "p1", ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_TICK"] == "1" {
                screen += (screen.isEmpty ? "" : "\n") + "tick \(Int(Date().timeIntervalSince1970 * 4) % 10000)"
            }
            if method == "pane.read", paneID == "p1", params?["source"]?.string == "recent",
               let n = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_HISTORY"].flatMap(Int.init) {
                let want = Int(params?["lines"]?.double ?? 500)
                let all = (0..<n).map { String(format: "hist %04d", $0) } + screen.components(separatedBy: "\n")
                screen = all.suffix(want).joined(separator: "\n")
            }
            if let w = lock.withLock({ wheel[paneID] }) {
                screen += (screen.isEmpty ? "" : "\n") + "wheel ↑\(w.up) ↓\(w.down)"
            }
            if method == "pane.get" {
                let fullscreen = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_FULLSCREEN"] == "1" && paneID == "p1"
                json = ["result": ["pane": ["pane_id": .string(paneID), "agent": "claude",
                                            "scroll": ["max_offset_from_bottom": .number(fullscreen ? 0 : 240), "offset_from_bottom": 0, "viewport_rows": 37]]]]
            } else {
                json = method == "pane.read" ? ["result": ["read": ["text": .string(screen), "cursor": cursor]]] : ["result": .null]
            }
        } else {
            return HTTPResponse(status: 404, headers: [:], body: Data())
        }
        return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: json.encoded())
    }

    /// What a card or a player fetches a sent file with: the whole answer in
    /// one piece.
    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        guard path.hasPrefix("/api/herdr/sent") else { throw URLError(.unsupportedURL) }
        let r = try await request(method, path, headers: headers, body: body)
        let head = RelayResponseHead(status: r.status, headers: r.headers.merging(["content-length": "\(r.body.count)"]) { $1 })
        return (head, AsyncThrowingStream { c in
            c.yield(r.body)
            c.finish()
        })
    }

    func socket(path: String) async throws -> any BackendSocket {
        guard reachable else {
            try await Task.sleep(for: .seconds(30))
            throw URLError(.timedOut)
        }
        if path.hasPrefix("/ws/herdr/chat"), Self.echo || keepsChats {
            let pane = URLComponents(string: path)?.queryItems?.first { $0.name == "pane" }?.value ?? ""
            let socket = FakeSocket(first: nil)
            lock.withLock { chatStreams[pane] = socket }
            return socket
        }
        if path.hasPrefix("/ws/herdr/chat"), ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LONG"] != nil {
            // An agent that never stops: a step every half second, for the
            // profile of a weeks-long pane (X: @Orz_C).
            let socket = FakeSocket(first: nil)
            if Self.richLong {
                let every = Int(ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_LONG_MS"] ?? "") ?? 500
                Task {
                    for k in 0..<100_000 {
                        try? await Task.sleep(for: .milliseconds(every))
                        let msg: JSONValue = ["type": "items", "end": .number(Double(1_000_000 + k * 100)), "items": [DevHerdrFixture.richLive(k)]]
                        socket.push(String(decoding: msg.encoded(), as: UTF8.self))
                    }
                }
                return socket
            }
            Task {
                for n in 0..<100_000 {
                    try? await Task.sleep(for: .milliseconds(500))
                    let item: JSONValue = ["id": .string("live-\(n)"), "kind": "tool", "time": DevHerdrFixture.iso(0),
                                           "tool": ["id": .string("live-k\(n)"), "name": "Bash", "done": true,
                                                    "input": ["command": .string("rg -n \"step \(n)\" src")], "result": "src/a.ts:1: step"]]
                    let msg: JSONValue = ["type": "items", "end": .number(Double(1_000_000 + n * 100)), "items": [item]]
                    socket.push(String(decoding: msg.encoded(), as: UTF8.self))
                }
            }
            return socket
        }
        if path.hasPrefix("/ws/herdr/chat") {
            guard ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_REPLY"] == "1" else { return FakeSocket(first: nil) }
            let text = "Found it. The list jumped because **every row** rebuilt its height on each tick, so the end slid under the composer.\n\n- Rows keep their measured height now\n- The tail follows only while you are at the bottom\n\nTests pass on both machines."
            let reply: JSONValue = ["type": "items", "end": 4100, "items": [["id": "live-reply", "kind": "assistant", "time": DevHerdrFixture.iso(0), "text": .string(text)]]]
            return FakeSocket(first: nil, later: String(decoding: reply.encoded(), as: UTF8.self))
        }
        if path.hasPrefix("/ws/herdr/screen"), DevScrollingPane.on {
            return DevScrollingPane.socket()
        }
        if path.hasPrefix("/ws/terminal/") {
            // A shell in the chat's folder, as the dock's Terminal shows it.
            let prompt = "\u{1b}[1;32mme@mac-mini\u{1b}[0m \u{1b}[1;34m~/alma\u{1b}[0m (fix-ios-archive) $ git status -sb\r\n## fix-ios-archive...origin/fix-ios-archive [ahead 1]\r\nM  ios-native/project.yml\r\n M ios-native/Alma/Chat/ChatView.swift\r\n?? scripts/build-sqlite.sh\r\n\u{1b}[1;32mme@mac-mini\u{1b}[0m \u{1b}[1;34m~/alma\u{1b}[0m (fix-ios-archive) $ "
            let out: JSONValue = ["type": "terminal_output", "data": .string(prompt)]
            return FakeSocket(first: String(decoding: out.encoded(), as: UTF8.self))
        }
        let hello: JSONValue = ["type": "snapshot", "seq": .number(lock.withLock { snapshotSeq }), "snapshot": liveSnapshot]
        let socket = FakeSocket(first: String(decoding: hello.encoded(), as: UTF8.self))
        lock.withLock { events = socket }
        socket.push(archivedEvent())
        if !Self.move.isEmpty { socket.push(String(decoding: lock.withLock { migration }.encoded(), as: UTF8.self)) }
        if let after = Self.blockAfter, lock.withLock({ () -> Bool in defer { blockScheduled = true }; return !blockScheduled }) {
            Task {
                try? await Task.sleep(for: .seconds(after))
                lock.withLock { echoStatus["p1"] = "blocked" }
                pushSnapshot()
            }
        }
        return socket
    }

    /// The agent dock's workspace, git and shells (AgentDockSheet): a branch
    /// a commit ahead, one file staged and two not; a shell or two.
    private func dockRoute(_ method: String, _ path: String, body: JSONValue?) -> JSONValue {
        let all: [(String, String)] = [
            ("ios-native/project.yml", "modified"),
            ("ios-native/Alma/Chat/ChatView.swift", "modified"),
            ("scripts/build-sqlite.sh", "untracked"),
        ]
        let paths = body?["paths"]?.array?.compactMap(\.string) ?? []
        return lock.withLock {
            if path.hasPrefix("/api/workspaces/resolve-path") {
                return ["id": "ws-alma", "name": "alma", "path": "/Users/me/alma"]
            } else if path.contains("/git/status") {
                let left = gitCommitted ? all.filter { !gitStaged.contains($0.0) && $0.0 != "ios-native/project.yml" } : all
                func file(_ f: (String, String)) -> JSONValue { ["path": .string(f.0), "status": .string(f.1)] }
                return ["isGitRepo": true, "branch": "fix-ios-archive", "upstream": "origin/fix-ios-archive",
                        "ahead": .number(gitCommitted ? 2 : 1), "behind": 0,
                        "staged": .array(left.filter { gitStaged.contains($0.0) }.map(file)),
                        "unstaged": .array(left.filter { !gitStaged.contains($0.0) }.map(file)), "conflicted": []]
            } else if path.contains("/git/log") {
                var commits: [JSONValue] = [
                    ["hash": "9f1c2ab7d0", "shortHash": "9f1c2ab", "message": "Raise the deployment target to iOS 17", "author": "me", "date": DevHerdrFixture.iso(900)],
                    ["hash": "41be09ce55", "shortHash": "41be09c", "message": "Drop the iOS 16 availability checks", "author": "me", "date": DevHerdrFixture.iso(86_400)],
                ]
                if gitCommitted { commits.insert(["hash": "c0ffee1234", "shortHash": "c0ffee1", "message": "Rebuild the vendored SQLite for every slice", "author": "me", "date": DevHerdrFixture.iso(5)], at: 0) }
                return ["commits": .array(commits)]
            } else if path.contains("/git/diff") {
                let file = URLComponents(string: path)?.queryItems?.first { $0.name == "path" }?.value ?? ""
                return ["diff": .string(file.hasSuffix(".sh") ? DevHerdrFixture.newFileDiff : DevHerdrFixture.yamlDiff)]
            } else if path.contains("/git/stage-all") {
                gitStaged.formUnion(all.map(\.0))
            } else if path.contains("/git/unstage-all") {
                gitStaged.removeAll()
            } else if path.contains("/git/stage") {
                gitStaged.formUnion(paths)
            } else if path.contains("/git/unstage") {
                gitStaged.subtract(paths)
            } else if path.contains("/git/commit") {
                gitCommitted = true
            } else if path.contains("/git/generate-commit-message") {
                return ["message": "Rebuild the vendored SQLite for every slice"]
            } else if path.hasPrefix("/api/terminal/sessions") {
                return ["sessions": .array(shells.enumerated().map { i, name in ["id": .string("sh\(i + 1)"), "name": .string(name), "cols": 60, "rows": 24] })]
            } else if path.hasPrefix("/api/terminal/create") {
                shells.append(body?["name"]?.string ?? "Terminal")
                return ["sessionId": .string("sh\(shells.count)")]
            }
            return ["success": true]
        }
    }

    private func archivedEvent() -> String {
        let count = lock.withLock { archived.count }
        return String(decoding: (["type": "archived", "count": .number(Double(count))] as JSONValue).encoded(), as: UTF8.self)
    }

    /// /api/herdr/archive and its routes, as electron/herdr/index.ts answers them.
    private func archiveRoute(_ method: String, _ path: String, body: JSONValue?) -> JSONValue {
        var changed = false
        let out: JSONValue = lock.withLock {
            if path.hasPrefix("/api/herdr/archive/reopen") {
                let id = body?["id"]?.string
                guard let i = archived.firstIndex(where: { $0["id"]?.string == id }) else {
                    return ["error": ["code": "not_found", "message": "no such archived chat"]]
                }
                let chat = archived.remove(at: i)
                changed = true
                return ["ok": true, "id": chat["id"] ?? .null, "pane_id": "p-reopened", "tab_id": "t-reopened",
                        "workspace_id": chat["workspace_id"] ?? .null, "workspace": chat["workspace"] ?? .null]
            }
            if path.hasPrefix("/api/herdr/archive/search") {
                // What was said: one hit, in a chat whose name doesn't match.
                return ["hits": [["id": "a5", "snippet": .string("…so the \(body?["q"]?.string ?? "") moves to the next version, and the notes say why in one line…")]], "cut": false]
            }
            if method == "PUT", path.hasPrefix("/api/herdr/archive/settings") {
                for (k, v) in body?.object ?? [:] where k != "enabled" { archiveSettings[k] = v }
                return ["settings": .object(archiveSettings)]
            }
            if method == "DELETE" {
                let id = String(path.dropFirst("/api/herdr/archive/".count)).removingPercentEncoding
                let before = archived.count
                archived.removeAll { $0["id"]?.string == id }
                changed = archived.count != before
                return ["ok": .bool(changed)]
            }
            if method == "POST" {
                let paneID = body?["pane"]?.string
                guard let pane = snapshot["panes"]?.array?.first(where: { $0["pane_id"]?.string == paneID }),
                      let agent = pane["agent"]?.string else {
                    return ["error": ["code": "unsupported_agent", "message": "a shell can't be opened again later, so it can't be archived"]]
                }
                let tab = snapshot["tabs"]?.array?.first { $0["tab_id"] == pane["tab_id"] }
                let ws = snapshot["workspaces"]?.array?.first { $0["workspace_id"] == pane["workspace_id"] }
                let chat: JSONValue = ["id": .string("a-\(UUID().uuidString.prefix(8))"), "archived_at": .number(Date.now.timeIntervalSince1970 * 1000),
                                       "reason": "manual", "workspace_id": pane["workspace_id"] ?? .null, "workspace": ws?["label"] ?? "",
                                       "tab": tab?["label"] ?? "", "title": pane["turn_title"] ?? "", "agent": .string(agent),
                                       "session": .string("s-" + (paneID ?? "")), "cwd": pane["cwd"] ?? .null, "args": []]
                archived.insert(chat, at: 0)
                changed = true
                return ["chat": chat]
            }
            return ["settings": .object(archiveSettings), "chats": .array(archived)]
        }
        if changed, let events = lock.withLock({ events }) { events.push(archivedEvent()) }
        return out
    }

    func shutdown() async {}
}

/// ALMA_DEV_HERDR_TICK=scroll: p1, an agent printing a line four times a
/// second. Its screen is the last `rows` lines printed; the phone's `size`
/// asks for fewer rows while its keyboard is up and `release` gives the 60
/// back — the screen grows by the lines above it again, as a Mac's does.
enum DevScrollingPane {
    static let on = ProcessInfo.processInfo.environment["ALMA_DEV_HERDR_TICK"] == "scroll"
    private static let start = Date()
    private static let lock = NSLock()
    nonisolated(unsafe) private static var askedRows: Int?
    static var rows: Int { lock.withLock { askedRows } ?? 60 }

    private static func lines(_ last: Int) -> String {
        let n = 80 + Int(Date().timeIntervalSince(start) * 4)
        return (max(0, n - last)..<n).map { String(format: "out %04d ", $0) + String(repeating: "·", count: $0 % 20) }
            .joined(separator: "\n")
    }

    static func screen() -> String { lines(rows) }
    static func recent(_ want: Int) -> String { lines(want) }

    /// The phone's size (`{"type":"size","rows":n}`) or `release`.
    fileprivate static func heard(_ text: String) {
        guard let j = JSONValue.parse(text) else { return }
        lock.withLock {
            switch j["type"]?.string {
            case "size": askedRows = j["rows"]?.double.map { Int($0) }
            case "release": askedRows = nil
            default: break
            }
        }
    }

    /// A screen push every quarter second, at the rows asked.
    static func socket() -> any BackendSocket {
        let socket = FakeSocket(first: nil, onSend: heard)
        Task {
            var seq = 0
            while !socket.closed {
                seq += 1
                let msg: JSONValue = ["type": "screen", "seq": .number(Double(seq)), "cols": 80, "rows": .number(Double(rows)),
                                      "read": ["text": .string(screen())]]
                socket.push(String(decoding: msg.encoded(), as: UTF8.self))
                try? await Task.sleep(for: .milliseconds(250))
            }
        }
        return socket
    }
}

/// Says one thing, then stays open and quiet.
private final class FakeSocket: BackendSocket, @unchecked Sendable {
    let messages: AsyncStream<SocketMessage>
    private let cont: AsyncStream<SocketMessage>.Continuation

    private let onSend: ((String) -> Void)?
    private let closedLock = NSLock()
    private var isClosed = false
    var closed: Bool { closedLock.withLock { isClosed } }

    init(first: String?, later: String? = nil, onSend: ((String) -> Void)? = nil) {
        self.onSend = onSend
        (messages, cont) = AsyncStream.makeStream()
        if let first { cont.yield(.text(first)) }
        if let later {
            let cont = cont
            Task {
                try? await Task.sleep(for: .seconds(2.5))
                cont.yield(.text(later))
            }
        }
    }

    /// Says something more, as the Mac does when its state changes.
    func push(_ text: String) { cont.yield(.text(text)) }

    func send(text: String) async throws { onSend?(text) }
    func close() async {
        closedLock.withLock { isClosed = true }
        cont.finish()
    }
}
#endif
