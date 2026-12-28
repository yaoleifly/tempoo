// Side chats: a quick conversation beside a chat, or beside a coding agent's
// session, that has its context and never interrupts it. The computer keeps
// the record (`metadata.side`, server-go/internal/sidechat), so a side chat
// started on the desktop is here too, and the other way round.
//
//   - Beside a chat: a branch of it. The copied messages are not shown;
//   - Beside an agent's session: a thread of its own, left out of the chat
//     list (`metadata.sideChat`). Each question carries the session as it
//     stands at that moment; the agent is not asked, told or interrupted;
//   - It reads and answers. It runs commands only with its switch on, and
//     about a session whose files are on another computer it has no tools.

import Foundation

/// `metadata.side`: what a side chat is beside, how many of its first
/// messages are copies, and whether it may run commands.
struct SideRecord: Equatable, Sendable {
    var parent: String
    var base = 0
    var run = false

    var json: JSONValue { ["parent": .string(parent), "base": .number(Double(base)), "run": .bool(run)] }

    init(parent: String, base: Int = 0, run: Bool = false) {
        self.parent = parent
        self.base = base
        self.run = run
    }

    init?(_ json: JSONValue?) {
        guard let parent = json?["parent"]?.string, !parent.isEmpty else { return nil }
        self.init(parent: parent, base: max(0, json?["base"]?.int ?? 0), run: json?["run"]?.bool ?? false)
    }
}

/// `metadata.sideChat`: the agent session a side chat is about.
struct SideAgent: Equatable, Sendable {
    var host: String
    var pane: String
    var session: String
    /// Its name: Claude, Codex.
    var agent = ""
    var cwd = ""
    var title = ""
    /// It runs on another computer than the one the side chat is on, whose
    /// files are not there.
    var away = false

    /// The computer's own name for itself (herdr.LocalHostID).
    static let localHost = "local"
    static let prefix = "agent:"

    var parent: String { Self.prefix + host + ":" + session }

    var json: JSONValue {
        var o: [String: JSONValue] = ["host": .string(host), "pane": .string(pane), "session": .string(session)]
        if !agent.isEmpty { o["agent"] = .string(agent) }
        if !cwd.isEmpty { o["cwd"] = .string(cwd) }
        if !title.isEmpty { o["title"] = .string(title) }
        if away { o["away"] = true }
        return .object(o)
    }

    init(host: String, pane: String, session: String, agent: String = "", cwd: String = "", title: String = "", away: Bool = false) {
        self.host = host
        self.pane = pane
        self.session = session
        self.agent = agent
        self.cwd = cwd
        self.title = title
        self.away = away
    }

    init?(_ json: JSONValue?) {
        guard let host = json?["host"]?.string, !host.isEmpty, let session = json?["session"]?.string, !session.isEmpty else { return nil }
        self.init(host: host, pane: json?["pane"]?.string ?? "", session: session, agent: json?["agent"]?.string ?? "",
                  cwd: json?["cwd"]?.string ?? "", title: json?["title"]?.string ?? "", away: json?["away"]?.bool ?? false)
    }
}

/// A side chat as its page and its turns know it.
struct SideChat: Equatable, Sendable {
    var record: SideRecord
    var agent: SideAgent?

    /// Whether its turns may run commands: never about a session whose files
    /// are on another computer.
    var canRun: Bool { record.run && agent?.away != true }

    /// The thread's own, nil for any other thread.
    init?(metadata: JSONValue?) {
        let agent = SideAgent(metadata?["sideChat"])
        guard let record = SideRecord(metadata?["side"]) ?? agent.map({ SideRecord(parent: $0.parent) }) else { return nil }
        self.record = record
        self.agent = agent
    }

    init(record: SideRecord, agent: SideAgent? = nil) {
        self.record = record
        self.agent = agent
    }

    /// How many of the messages held are copies: the first `base` of the
    /// chat, less those still on the computer.
    func copies(earlier: Int, held: Int) -> Int {
        min(held, max(0, record.base - earlier))
    }

    /// What its turns may do. `context`: the session, for one about an agent.
    func turn(context: String? = nil) -> SideTurn {
        if agent?.away == true { return SideTurn(limits: .noTools, context: context) }
        return SideTurn(limits: record.run ? .open : .readOnly, context: context)
    }

    /// The first line with words in it, as the side chat's title: without
    /// the marks of a heading, a quote or a list.
    static func name(of question: String) -> String {
        let line = question.split(whereSeparator: \.isNewline).lazy
            .map { $0.drop { "#>*- \t".contains($0) }.split(whereSeparator: \.isWhitespace).joined(separator: " ") }
            .first { !$0.isEmpty } ?? ""
        return line.count > nameMax ? String(line.prefix(nameMax)) + "…" : line
    }

    /// `/side` or `/btw` at the head of a message (`names`): the question
    /// behind it, "" for none; nil for any other message.
    static func command(_ text: String, names: [String] = ["/side", "/btw"]) -> String? {
        let t = text.trimmingCharacters(in: .whitespacesAndNewlines)
        for name in names where t.hasPrefix(name) {
            let rest = t.dropFirst(name.count)
            guard rest.first.map(\.isWhitespace) ?? true else { continue }
            return rest.trimmingCharacters(in: .whitespacesAndNewlines)
        }
        return nil
    }

    static let nameMax = 60

    /// The most characters of a side chat brought back to an agent.
    static let backMax = 20000

    /// A side chat's words as an agent is given them.
    static func backed(_ text: String) -> String {
        let cut = text.count > backMax ? String(text.prefix(backMax)) + "…" : text
        return "From a side chat about this session:\n\n" + cut
    }

    /// What the side chat said, as the main chat's model will read it.
    static func transcript(_ added: some Sequence<ChatMessage>) -> (text: String, question: String, lastId: String?) {
        var said: [String] = [], question = "", last: String?
        for m in added where (m.role == .user || m.role == .assistant) && !m.isOptimistic && !m.metadata.isCompactionSummary {
            let t = m.plainText.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !t.isEmpty else { continue }
            if m.role == .user, question.isEmpty { question = t }
            said.append((m.role == .user ? "User: " : "Assistant: ") + t)
            last = m.id
        }
        return (said.joined(separator: "\n\n"), question, last)
    }

    /// What a question carries when its session could not be read: how it
    /// last stood, or that it cannot be seen.
    static func unread(_ a: SideAgent, last: String?) -> String {
        if let last, !last.isEmpty {
            return "(The session could not be read just now. This is how it stood when it was last read.)\n\n" + last
        }
        var s = "# Side chat about a coding agent's session\nThe user is asking about a session of " + (a.agent.isEmpty ? "a coding agent" : a.agent)
        if !a.title.isEmpty { s += ", \"" + a.title + "\"" }
        if !a.cwd.isEmpty { s += ", in the folder " + a.cwd }
        return s + ". You are not that agent. The session's record could not be read just now: "
            + "answer from what was said in this chat, and when the question needs the session itself, say plainly that you cannot see it right now."
    }
}

/// What a turn is limited to, and told for itself alone. Any other chat's
/// turn has neither.
struct SideTurn: Equatable, Sendable {
    enum Limits: Equatable, Sendable { case open, readOnly, noTools }
    var limits = Limits.open
    var context: String?

    func apply(to data: inout [String: JSONValue]) {
        switch limits {
        case .open:
            break
        case .readOnly:
            data["readOnly"] = true
            data["tools"] = ["Read", "Grep", "Glob"]
            data["enabledMCPServerIds"] = []
        case .noTools:
            data["noTools"] = true
            data["tools"] = []
            data["enabledMCPServerIds"] = []
        }
        if let context, !context.isEmpty { data["ephemeralContext"] = .string(context) }
    }
}

/// A side chat in its parent's list (GET /api/side-chats).
struct SideChatRow: Identifiable, Equatable, Sendable {
    var id: String
    var title: String
    var model: String?
    var side: SideChat
    var isGenerating: Bool
    var updatedAt: Date

    init?(_ json: JSONValue) {
        guard let id = json["id"]?.string, let record = SideRecord(json) else { return nil }
        self.id = id
        title = json["title"]?.string ?? ""
        model = json["model"]?.string
        side = SideChat(record: record, agent: SideAgent(json["sideChat"]))
        isGenerating = json["isGenerating"]?.bool ?? false
        updatedAt = Date.fromISO(json["updatedAt"]?.string) ?? .distantPast
    }
}

extension AlmaAPI {
    /// The side chats beside `parent`, the latest first; nil from a computer
    /// whose Alma keeps no such list.
    func sideChats(of parent: String) async throws -> [SideChatRow]? {
        let r = try await backend.get("/api/side-chats" + Self.query([("parent", parent)]))
        if r.status == 404 { return nil }
        return try check(r).json?.array?.compactMap(SideChatRow.init) ?? []
    }

    /// Whether this Alma keeps side chats at all.
    func keepsSideChats() async throws -> Bool { try await sideChats(of: SideAgent.prefix + SideAgent.localHost + ":") != nil }

    /// A side chat beside thread `id`: a branch of it up to `messageId`.
    func branchSideChat(_ id: String, at messageId: String, title: String, run: Bool) async throws -> ChatThread {
        let r = try check(await backend.post("/api/threads/\(id)/branch", json: [
            "targetMessageId": .string(messageId), "title": .string(title), "side": ["run": .bool(run)],
        ]))
        guard let t = r.json.flatMap(ChatThread.init) else { throw APIError(status: r.status, message: "Bad thread payload") }
        return t
    }

    /// A side chat about an agent's session, in that session's project when
    /// its folder is one on this computer.
    func createSideChat(about a: SideAgent, title: String, model: String?, run: Bool, workspaceId: String?) async throws -> ChatThread {
        var body: [String: JSONValue] = ["title": .string(title), "sideChat": a.json, "side": ["run": .bool(run)]]
        if let model { body["model"] = .string(model) }
        if let workspaceId { body["workspaceId"] = .string(workspaceId) } else { body["noProject"] = true }
        let r = try check(await backend.post("/api/threads", json: .object(body)))
        guard let t = r.json.flatMap(ChatThread.init) else { throw APIError(status: r.status, message: "Bad thread payload") }
        return t
    }

    func saveSide(_ id: String, _ record: SideRecord) async throws {
        try await updateThread(id, fields: ["skipUpdatedAt": true, "metadata": ["side": record.json]])
    }

    /// Keeps text as a snippet; the reference that names it.
    func createSnippet(threadId: String, messageId: String?, text: String, title: String) async throws -> String {
        let r = try check(await backend.post("/api/refs/snippets", json: [
            "threadId": .string(threadId), "messageId": messageId.map(JSONValue.string) ?? .null, "text": .string(text), "title": .string(title),
        ]))
        guard let uri = r.json?["uri"]?.string, !uri.isEmpty else { throw APIError(status: r.status, message: "Bad snippet payload") }
        return uri
    }
}

/// Reads an agent's session for a side chat's question.
enum SideContext {
    /// How long a question waits for it.
    static let waits: Duration = .seconds(8)

    /// The session in `pane` as a side chat's model reads it; nil when the
    /// computer cannot say: a read that failed or took too long, or an Alma
    /// older than the route. `files`: name the record on disk, for a model
    /// that can open it.
    static func read(_ backend: any Backend, pane: String, files: Bool) async -> String? {
        await withTaskGroup(of: String?.self) { group in
            group.addTask {
                let q = AlmaAPI.query([("pane", pane), ("files", files ? "1" : nil)])
                guard let r = try? await backend.get("/api/herdr/chat/context" + q), (200..<300).contains(r.status),
                      r.json?["error"]?.string == nil else { return nil }
                let text = r.json?["text"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                return text.isEmpty ? nil : text
            }
            group.addTask {
                try? await Task.sleep(for: waits)
                return nil
            }
            defer { group.cancelAll() }
            return await group.next() ?? nil
        }
    }
}
