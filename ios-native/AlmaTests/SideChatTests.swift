import XCTest
@testable import Alma

/// Side chats: what one is, what its turns may do, what is asked of the
/// computer, and what goes back to the chat it is beside. Same cases as
/// Android's SideChatTest and SideChatFlowTest.
@MainActor
final class SideChatTests: XCTestCase {
    private let session = SideAgent(host: "local", pane: "p1", session: "s-1", agent: "Claude", cwd: "/work/app", title: "Fix the archive")

    // MARK: what one is

    func testWhatAThreadIsBeside() throws {
        XCTAssertNil(SideChat(metadata: ["labelIds": ["l1"]]))
        XCTAssertNil(SideChat(metadata: nil))
        XCTAssertEqual(SideChat(metadata: ["side": ["parent": "t1", "base": 4, "run": true]]), SideChat(record: SideRecord(parent: "t1", base: 4, run: true)))
        // Made by a desktop from before the record was shared: its session
        // still says what it is beside, and it runs nothing.
        XCTAssertEqual(SideChat(metadata: ["sideChat": session.json]), SideChat(record: SideRecord(parent: "agent:local:s-1"), agent: session))
        XCTAssertEqual(session.parent, "agent:local:s-1")
        XCTAssertEqual(SideRecord(["parent": "t1", "base": -3]), SideRecord(parent: "t1"))
    }

    private func turn(_ side: SideChat, _ context: String? = nil) -> [String: JSONValue] {
        var data: [String: JSONValue] = ["tools": ["__auto__"]]
        side.turn(context: context).apply(to: &data)
        return data
    }

    func testATurnReadsUnlessItMayRun() {
        let reads = turn(SideChat(record: SideRecord(parent: "t1")))
        XCTAssertEqual(reads, ["readOnly": true, "tools": ["Read", "Grep", "Glob"], "enabledMCPServerIds": []])
        XCTAssertEqual(turn(SideChat(record: SideRecord(parent: "t1", run: true))), ["tools": ["__auto__"]])
    }

    func testASessionOnAnotherComputerHasNoToolsWhateverItsSwitchSays() {
        var a = session
        a.host = "mac2"
        a.away = true
        let away = SideChat(record: SideRecord(parent: "agent:mac2:s-1", run: true), agent: a)
        XCTAssertFalse(away.canRun)
        XCTAssertEqual(turn(away, "the session"), ["noTools": true, "tools": [], "enabledMCPServerIds": [], "ephemeralContext": "the session"])
    }

    func testTheCopiesAreNotItsOwn() {
        let s = SideChat(record: SideRecord(parent: "t1", base: 6))
        XCTAssertEqual(s.copies(earlier: 0, held: 9), 6)
        XCTAssertEqual(s.copies(earlier: 4, held: 5), 2)
        XCTAssertEqual(s.copies(earlier: 8, held: 5), 0)
        XCTAssertEqual(s.copies(earlier: 0, held: 3), 3)
    }

    func testTheCommand() {
        XCTAssertEqual(SideChat.command("/side"), "")
        XCTAssertEqual(SideChat.command("  /side why this port? "), "why this port?")
        XCTAssertEqual(SideChat.command("/btw\nwhy"), "why")
        for other in ["", "side", "/sides", "/side-by-side", "say /side", "/bt"] { XCTAssertNil(SideChat.command(other), other) }
        // An agent has a /btw of its own.
        XCTAssertNil(SideChat.command("/btw why", names: ["/side"]))
    }

    func testItsTitleIsTheFirstLineWithWords() {
        XCTAssertEqual(SideChat.name(of: "\n  \n## Why   this port?\nmore"), "Why this port?")
        XCTAssertEqual(SideChat.name(of: " \n"), "")
        XCTAssertEqual(SideChat.name(of: String(repeating: "🐙", count: 80)), String(repeating: "🐙", count: 60) + "…")
    }

    func testASessionThatCannotBeReadIsSaidSo() {
        let never = SideChat.unread(session, last: nil)
        XCTAssertTrue(never.contains("Claude, \"Fix the archive\", in the folder /work/app"), never)
        XCTAssertTrue(never.contains("could not be read just now"))
        XCTAssertTrue(SideChat.unread(session, last: "as it was").hasSuffix("\n\nas it was"))
        XCTAssertTrue(SideChat.backed(String(repeating: "y", count: SideChat.backMax + 5)).hasSuffix("y…"))
    }

    func testAnAgentsCommandsHaveItOnce() {
        let own = [AgentCommand("compact", "Compact"), AgentCommand("side", "its own")]
        XCTAssertEqual(AgentCommand.withSide(own, false).map(\.name), ["compact", "side"])
        let with = AgentCommand.withSide(own, true)
        XCTAssertEqual(with.map(\.name), ["compact", "side"])
        XCTAssertEqual(with.last?.description, String(localized: "Ask about this session without interrupting the agent"))
    }

    func testItSpeaksEveryLanguage() throws {
        let keys = [
            "Side Chat", "Side Chats", "Side chat: %@", "New Side Chat", "Earlier Side Chats", "Delete Side Chat", "Delete this side chat?",
            "Bring Back", "Can run commands", "Ask in Side Chat", "Ask a side question…",
            "Ask a side question with this chat's context, apart from it",
            "Ask follow-up questions here without interrupting the main chat", "Ask about this session without interrupting %@",
            "Ask about this session without interrupting the agent", "Side chats cannot start side chats.",
            "Side chats start after the first message.", "The rest of this side chat couldn't be loaded.",
            "Update Alma on your computer to use side chats here.",
        ]
        for l in ["zh-Hans", "zh-Hant", "ko"] {
            let b = try XCTUnwrap(Bundle.main.path(forResource: l, ofType: "lproj").flatMap(Bundle.init(path:)), l)
            for k in keys { XCTAssertNotEqual(b.localizedString(forKey: k, value: k, table: nil), k, "\(l): \(k)") }
        }
    }

    // MARK: the computer

    /// A computer with a chat of two messages, and Claude done in a pane.
    private final class Computer: Backend, @unchecked Sendable {
        var knowsSideChats = true
        var refusesChanges = false
        var asked: [(method: String, path: String, body: JSONValue?)] = []
        var frames: [JSONValue] = []
        var made: [String: JSONValue] = [:]
        var displayName: String { "Mac mini" }
        var isEncrypted: Bool { true }

        private static let at: JSONValue = "2026-12-28T00:00:00.000Z"
        private static func message(_ id: String, _ thread: String, _ role: String, _ text: String) -> JSONValue {
            ["id": .string(id), "threadId": .string(thread), "createdAt": at, "metadata": [:],
             "message": ["role": .string(role), "parts": [["type": "text", "text": .string(text), "state": "done"]]]]
        }
        private static func row(_ id: String, _ title: String, _ path: [String], _ meta: [String: JSONValue]) -> [String: JSONValue] {
            ["id": .string(id), "title": .string(title), "createdAt": at, "updatedAt": at,
             "metadata": .object(meta.merging(["activePath": .array(path.map(JSONValue.string))]) { a, _ in a })]
        }
        private static func answer(_ v: JSONValue, _ status: Int = 200) -> HTTPResponse {
            HTTPResponse(status: status, headers: ["content-type": "application/json"], body: v.encoded())
        }
        private static func with(_ row: [String: JSONValue], _ messages: [JSONValue]) -> HTTPResponse {
            var row = row
            row["messages"] = .array(messages)
            row["messagesTotal"] = .number(Double(messages.count))
            row["messagesOffset"] = 0
            return answer(.object(row))
        }

        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            await MainActor.run { reply(method, path, body.flatMap { JSONValue.parse($0) }) }
        }

        @MainActor private func reply(_ method: String, _ path: String, _ said: JSONValue?) -> HTTPResponse {
            asked.append((method, path, said))
            let plain = String(path.prefix { $0 != "?" })
            let runs = JSONValue.bool(said?["side"]?["run"]?.bool ?? false)
            switch (method, plain) {
            case ("POST", "/api/threads/main/branch"):
                let meta: [String: JSONValue] = knowsSideChats ? ["side": ["parent": "main", "base": 2, "run": runs]] : [:]
                let t = JSONValue.object(Self.row("side-1", said?["title"]?.string ?? "", ["c1", "c2"], meta))
                made["side-1"] = t
                return Self.answer(t, 201)
            case ("POST", "/api/threads"):
                var meta: [String: JSONValue] = [:]
                if knowsSideChats, let about = said?["sideChat"], let a = SideAgent(about) {
                    meta = ["sideChat": about, "side": ["parent": .string(a.parent), "base": 0, "run": runs]]
                }
                let t = JSONValue.object(Self.row("side-2", said?["title"]?.string ?? "", [], meta))
                made["side-2"] = t
                return Self.answer(t, 201)
            case ("GET", "/api/threads/main"):
                return Self.with(Self.row("main", "Release notes", ["m1", "m2"], [:]), [
                    Self.message("m1", "main", "user", "Why does the archive fail on CI?"),
                    Self.message("m2", "main", "assistant", "The script writes to /tmp, which the sandbox refuses."),
                ])
            case ("GET", "/api/side-chats") where knowsSideChats:
                return Self.answer([["id": "side-0", "title": "Which folder is it?", "parent": "main", "base": 2, "run": false,
                                     "isGenerating": true, "updatedAt": "2026-12-27T00:00:00.000Z"], ["title": "no id", "parent": "main"]])
            case ("GET", "/api/settings"):
                return Self.answer(["chat": ["defaultModel": "p:there"]])
            case ("GET", "/api/models"):
                return Self.answer(["data": [["id": "there", "providerId": "p", "providerName": "P", "name": "There"]]])
            case ("POST", "/api/refs/snippets"):
                return Self.answer(["id": "s1", "uri": "alma://snippet/s1"], 201)
            case ("GET", "/api/herdr/chat/context"):
                return Self.answer(["session_id": "s-p3", "text": " # The session so far ", "items": 2])
            default:
                let id = plain.replacingOccurrences(of: "/api/threads/", with: "")
                guard let t = made[id]?.object else { break }
                if method == "GET" {
                    return Self.with(t, id == "side-1" ? [
                        Self.message("c1", id, "user", "Why does the archive fail on CI?"),
                        Self.message("c2", id, "assistant", "The script writes to /tmp."),
                    ] : [])
                }
                if method == "PUT" { return refusesChanges ? Self.answer(["error": "The database is locked"], 500) : Self.answer(.object(t)) }
                if method == "DELETE" {
                    made[id] = nil
                    return Self.answer(["success": true])
                }
            }
            return HTTPResponse(status: 404, headers: [:], body: Data(#"{"error":"Route not found"}"#.utf8))
        }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw RelayError.notConnected
        }
        var sockets: [String] = []
        func socket(path: String) async throws -> any BackendSocket {
            await MainActor.run { sockets.append(path) }
            guard path.hasPrefix("/ws/threads") else { throw RelayError.notConnected }
            return Wire(self)
        }
        func shutdown() async {}

        private final class Wire: BackendSocket, @unchecked Sendable {
            let messages: AsyncStream<SocketMessage>
            private let end: AsyncStream<SocketMessage>.Continuation
            private weak var to: Computer?
            init(_ to: Computer) {
                self.to = to
                (messages, end) = AsyncStream.makeStream()
            }
            func send(text: String) async throws {
                guard let f = JSONValue.parse(text) else { return }
                await MainActor.run { to?.frames.append(f) }
            }
            func close() async { end.finish() }
        }

        var turns: [JSONValue] { frames.filter { $0["type"]?.string == "generate_response" }.compactMap { $0["data"] } }
        func asked(_ method: String, _ path: String) -> [JSONValue?] {
            asked.filter { $0.method == method && $0.path.prefix { $0 != "?" } == path }.map(\.body)
        }
    }

    private var apps: [AppModel] = []
    private var peers: [AgentsModel] = []

    override func tearDown() async throws {
        for a in apps { a.agents?.stop() }
        for a in peers { a.stop() }
        peers = []
        apps = []
    }

    private func until(_ what: String, _ ok: () -> Bool) async throws {
        let end = Date().addingTimeInterval(8)
        while !ok() {
            guard Date() < end else { return XCTFail(what) }
            try await Task.sleep(for: .milliseconds(20))
        }
    }

    private func app(on c: Computer) async throws -> AppModel {
        let app = AppModel()
        apps.append(app)
        app.useBackendForTesting(c)
        app.devListen(c)
        let live = try XCTUnwrap(app.socket)
        let end = Date().addingTimeInterval(8)
        while await !live.isConnected, Date() < end { try await Task.sleep(for: .milliseconds(20)) }
        return app
    }

    private func chat(_ app: AppModel) async throws -> ThreadModel {
        let m = app.threadModel(for: "main")
        try await until("the chat is read") { m.loaded && m.messages.count == 2 }
        return m
    }

    private func answered(_ m: ThreadModel, _ id: String, _ text: String, to words: String) throws {
        let mine = try XCTUnwrap(m.messages.last { $0.role == .user }?.id)
        func row(_ id: String, _ role: String, _ text: String, _ meta: JSONValue) -> ThreadEvent {
            .local("message_added", ["id": .string(id), "threadId": .string(m.threadId), "createdAt": .string(Date().ISO8601Format()), "metadata": meta,
                                     "message": ["role": .string(role), "parts": [["type": "text", "text": .string(text), "state": "done"]]]])
        }
        m.handle(row("u-" + id, "user", words, ["optimisticId": .string(mine)]))
        m.handle(row(id, "assistant", text, [:]))
        m.handle(.local("thread_generating", ["isGenerating": false]))
    }

    func testTheOnesThereAre() async throws {
        let c = Computer()
        let there = try await AlmaAPI(backend: c).sideChats(of: "agent:local:s-1")
        let rows = try XCTUnwrap(there)
        XCTAssertEqual(c.asked.map(\.path), ["/api/side-chats?parent=agent%3Alocal%3As-1"])
        XCTAssertEqual(rows.map(\.id), ["side-0"], "one with no id is skipped")
        XCTAssertEqual(rows[0].side, SideChat(record: SideRecord(parent: "main", base: 2)))
        XCTAssertTrue(rows[0].isGenerating)
        // An Alma that keeps no such list is not a failure.
        c.knowsSideChats = false
        let none = try await AlmaAPI(backend: c).sideChats(of: "main")
        XCTAssertNil(none)
    }

    func testBesideAChat() async throws {
        let c = Computer()
        let app = try await app(on: c)
        let main = try await chat(app)
        let ask = SideChatAsk(app, beside: main)
        let side = try XCTUnwrap(ask.first?.model)
        XCTAssertTrue(side.isSideDraft)
        XCTAssertTrue(c.made.isEmpty, "nothing is made until something is asked")

        await side.send(text: "Which folder is that?", files: [])
        try await until("the question went out") { !c.turns.isEmpty }
        let branch = try XCTUnwrap(c.asked("POST", "/api/threads/main/branch").first ?? nil)
        XCTAssertEqual(branch, ["targetMessageId": "m2", "title": "Which folder is that?", "side": ["run": false]])
        XCTAssertEqual(c.turns[0]["threadId"], "side-1")
        XCTAssertEqual(c.turns[0]["readOnly"], true)
        XCTAssertEqual(c.turns[0]["tools"], ["Read", "Grep", "Glob"])
        XCTAssertTrue(app.openThreadModel("side-1") === side)

        try answered(side, "a1", "The build folder.", to: "Which folder is that?")
        XCTAssertEqual(side.sideMessages.map(\.id), ["u-a1", "a1"], "the copies are not its own")
        let said = SideChat.transcript(side.sideMessages)
        XCTAssertEqual(said.text, "User: Which folder is that?\n\nAssistant: The build folder.")
        XCTAssertEqual(said.question, "Which folder is that?")
        XCTAssertEqual(said.lastId, "a1")

        // Let it run commands: kept with the thread, and the next turn is free.
        await side.allowCommands(true)
        let put = try XCTUnwrap(c.asked("PUT", "/api/threads/side-1").last ?? nil)
        XCTAssertEqual(put, ["skipUpdatedAt": true, "metadata": ["side": ["parent": "main", "base": 2, "run": true]]])
        await side.send(text: "List it", files: [])
        try await until("the second question went out") { c.turns.count == 2 }
        XCTAssertNil(c.turns[1]["readOnly"])

        // The last one looked at opens again.
        app.lastSideChats["main"] = ("side-1", try XCTUnwrap(side.side))
        XCTAssertTrue(SideChatAsk(app, beside: main).first?.model === side)
        XCTAssertFalse(SideChatAsk(app, beside: main, question: "And?").first?.model === side, "a question asked at once starts its own")
    }

    func testASwitchThatIsNotKeptGoesBack() async throws {
        let c = Computer()
        let app = try await app(on: c)
        let main = try await chat(app)
        let side = try XCTUnwrap(SideChatAsk(app, beside: main).first?.model)
        await side.send(text: "Why?", files: [])
        try await until("the question went out") { !c.turns.isEmpty }
        c.refusesChanges = true
        await side.allowCommands(true)
        XCTAssertEqual(side.side?.canRun, false)
        XCTAssertEqual(side.lastError, "The database is locked")
    }

    private static func snapshot(machine: String? = nil) -> JSONValue {
        var space: [String: JSONValue] = ["workspace_id": "w1", "label": "alma", "tab_count": 1]
        if let machine { space["machine"] = .string(machine) }
        return [
            "version": "0.9.0",
            "workspaces": [.object(space)],
            "tabs": [["tab_id": "t3", "workspace_id": "w1", "number": 1, "label": "Archive", "agent_status": "done"]],
            "panes": [["pane_id": "p3", "tab_id": "t3", "workspace_id": "w1", "agent": "claude", "agent_status": "done", "cwd": "/work/alma",
                       "turn_title": "Fix the archive", "agent_session": ["agent": "claude", "kind": "id", "value": "s-p3"]]],
        ]
    }

    private func pane(_ app: AppModel, _ c: Computer) throws -> HerdrPane {
        let agents = AgentsModel(backend: c)
        app.devUseAgents(agents, snapshot: Self.snapshot())
        return try XCTUnwrap(agents.snapshot.panes.first)
    }

    private func ask(_ app: AppModel, _ pane: HerdrPane, on computer: String? = nil, question: String? = nil) throws -> SideChatAsk {
        try XCTUnwrap(app.sideAsk(pane, on: computer, title: "Fix the archive", question: question) { _, _ in })
    }

    /// `c` as a paired computer beside the one on screen, with that agent.
    private func peer(_ app: AppModel, _ c: Computer, machine: String? = nil) throws -> HerdrPane {
        let link = PairingLink(target: try XCTUnwrap(URL(string: "https://peer.local")), e2e: false, code: "")
        let agents = AgentsModel(backend: c)
        app.devUsePeer(Pairing(id: "mac2", link: link, pairedAt: .now, name: "Studio"), agents, snapshot: Self.snapshot(machine: machine))
        peers.append(agents)
        return try XCTUnwrap(agents.snapshot.panes.first)
    }

    func testAboutAnAgent() async throws {
        let c = Computer()
        let app = try await app(on: c)
        let ask = try ask(app, try pane(app, c), question: "What did it change?")
        let first = try XCTUnwrap(ask.first)
        let about = try XCTUnwrap(first.home.agent)
        XCTAssertEqual(about.parent, "agent:local:s-p3")
        ask.begin(in: first)
        try await until("the question went out") { !c.turns.isEmpty }
        let made = try XCTUnwrap(c.asked("POST", "/api/threads").first ?? nil)
        XCTAssertEqual(SideAgent(made["sideChat"]), about)
        XCTAssertEqual(c.turns[0]["threadId"], "side-2")
        XCTAssertEqual(c.turns[0]["ephemeralContext"], "# The session so far")
        XCTAssertEqual(c.turns[0]["readOnly"], true)
        XCTAssertTrue(c.asked.contains { $0.path == "/api/herdr/chat/context?pane=p3&files=1" })
        XCTAssertFalse(c.asked.contains { $0.path.hasPrefix("/api/herdr/rpc") }, "the agent is not told")
        ask.begin(in: first)
        try await Task.sleep(for: .milliseconds(200))
        XCTAssertEqual(c.turns.count, 1, "asked once, however often the page appears")
    }

    /// An Alma that knows no side chats makes an ordinary chat of it, which
    /// would stand in the list and run anything.
    func testAComputerTooOldForOne() async throws {
        let c = Computer()
        c.knowsSideChats = false
        let app = try await app(on: c)
        let side = try XCTUnwrap(try ask(app, try pane(app, c)).first?.model)
        await side.send(text: "What did it change?", files: [])
        XCTAssertEqual(c.asked("DELETE", "/api/threads/side-2").count, 1)
        XCTAssertEqual(side.lastError, String(localized: "Update Alma on your computer to use side chats here."))
        XCTAssertTrue(c.turns.isEmpty)
    }

    // MARK: an agent on another computer

    /// Its session and folder are there, so the side chat is too: made,
    /// asked and answered by that computer's Alma, as its own desktop does.
    func testAboutAnAgentOnAnotherComputer() async throws {
        let here = Computer(), there = Computer()
        let app = try await app(on: here)
        let ask = try ask(app, try peer(app, there), on: "mac2", question: "What did it change?")
        XCTAssertNil(ask.first, "not known yet where it runs")
        let settled = await ask.settle()
        let shown = try XCTUnwrap(settled)
        XCTAssertTrue(shown.home.app !== app)
        XCTAssertTrue(shown.home.app.root === app)
        XCTAssertEqual(ask.homes.map(\.parent), ["agent:local:s-p3", "agent:mac2:s-p3"], "those from before are still listed")
        XCTAssertTrue(ask.homes[1].app === app)
        ask.begin(in: shown)
        try await until("the question went out") { !there.turns.isEmpty }

        let made = try XCTUnwrap(there.asked("POST", "/api/threads").first ?? nil)
        let about = try XCTUnwrap(SideAgent(made["sideChat"]))
        XCTAssertEqual(about.host, "local")
        XCTAssertFalse(about.away)
        XCTAssertEqual(there.turns[0]["readOnly"], true, "it reads that computer's files")
        XCTAssertEqual(there.turns[0]["tools"], ["Read", "Grep", "Glob"])
        XCTAssertEqual(there.turns[0]["ephemeralContext"], "# The session so far")
        XCTAssertEqual(shown.home.app.selectedModel, "p:there")
        XCTAssertTrue(there.asked.contains { $0.path == "/api/herdr/chat/context?pane=p3&files=1" })
        XCTAssertTrue(here.made.isEmpty)
        XCTAssertTrue(here.turns.isEmpty)
        XCTAssertFalse(here.asked.contains { $0.path.hasPrefix("/api/herdr/chat/context") })

        // The computer on screen is as it was.
        XCTAssertNil(app.selectedModel)
        XCTAssertNil(app.openThreadModel("side-2"))
        XCTAssertTrue(app.threads.isEmpty)

        // It opens again at once, and it is the same one.
        ask.remember(shown)
        let again = try self.ask(app, try XCTUnwrap(app.agents(on: "mac2")?.snapshot.panes.first), on: "mac2")
        XCTAssertTrue(again.first?.model === shown.model)
    }

    /// Its Alma is older than side chats: as it was, from the computer on
    /// screen, with the session's words and no tools.
    func testThatComputersAlmaIsTooOld() async throws {
        let here = Computer(), there = Computer()
        there.knowsSideChats = false
        let app = try await app(on: here)
        let ask = try ask(app, try peer(app, there), on: "mac2", question: "What did it change?")
        let settled = await ask.settle()
        let shown = try XCTUnwrap(settled)
        XCTAssertTrue(shown.home.app === app)
        XCTAssertEqual(ask.homes.map(\.parent), ["agent:mac2:s-p3"])
        ask.begin(in: shown)
        try await until("the question went out") { !here.turns.isEmpty }
        XCTAssertEqual(here.turns[0]["noTools"], true)
        XCTAssertEqual(here.turns[0]["ephemeralContext"], "# The session so far")
        XCTAssertTrue(there.made.isEmpty)
        XCTAssertTrue(there.turns.isEmpty)
    }

    /// A machine that Herdr alone is connected to has no Alma: as it was,
    /// and nothing is asked first.
    func testAMachineWithoutAlma() async throws {
        let here = Computer(), there = Computer()
        let app = try await app(on: here)
        let pane = try peer(app, there, machine: "build-box")
        let first = try XCTUnwrap(try ask(app, pane, on: "mac2").first)
        XCTAssertTrue(first.home.app === app)
        XCTAssertEqual(first.home.agent?.away, true)
        XCTAssertFalse(there.asked.contains { $0.path.hasPrefix("/api/side-chats") })
    }

    /// Commands there are asked about there, and only then does the phone
    /// say it can answer; closed, it stops listening until the next one.
    func testItListensOnlyWhileOneIsOpen() async throws {
        let here = Computer(), there = Computer()
        let app = try await app(on: here)
        let ask = try ask(app, try peer(app, there), on: "mac2")
        let settled = await ask.settle()
        let shown = try XCTUnwrap(settled)
        let far = shown.home.app
        far.holdThreadModel(shown.model)
        try await until("it listens") { there.sockets.contains("/ws/threads") }
        XCTAssertFalse(there.sockets.contains { !$0.hasPrefix("/ws/threads") }, "\(there.sockets)")
        await shown.model.send(text: "What did it change?", files: [])
        try await until("the question went out") { !there.turns.isEmpty }
        await shown.model.allowCommands(true)
        try await until("it answers for commands") { there.sockets.contains { $0.contains("approval") } }
        XCTAssertFalse(here.sockets.contains { $0.contains("approval") })

        AppModel.asideRests = .milliseconds(50)
        defer { AppModel.asideRests = .seconds(30) }
        XCTAssertNotNil(far.socket)
        try answered(shown.model, "a1", "The build folder.", to: "What did it change?")
        far.dropThreadModel(shown.model)
        try await until("it stopped") { far.socket == nil }
        XCTAssertTrue(app.aside(on: "mac2") === far)
        XCTAssertNotNil(far.socket)
    }
}
