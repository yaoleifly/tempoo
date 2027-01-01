// Wire models for threads and messages. Parts are decoded tolerantly from
// AI SDK v5 UIMessage JSON; unknown part types survive as `.other`.

import Foundation

/// What a `ChatThread` holds. A field added here gets its line in
/// `ChatThread` below.
private struct ChatThreadFields: Sendable, Equatable {
    let id: String
    var title: String
    var model: String?
    /// The chat's own thinking level, as the Mac composer last set it.
    var reasoningEffort: String?
    /// The chat's own Fast (priority tier) choice; nil: the model's default.
    var fastMode: Bool?
    var isGenerating: Bool
    var isFavorited: Bool
    /// Project this thread lives in (a workspace id); nil or a session
    /// workspace means "no project".
    var workspaceId: String?
    /// Desktop sidebar pin slot 1…3, nil when not pinned.
    var sidebarPinSlot: Int?
    /// Explicit artifact workspace (desktop "enable artifacts" toggle).
    var artifactWorkspaceId: String?
    var enableArtifacts: Bool
    /// Explicit skill selection for the thread; empty means "let the Mac pick".
    var skillIds: [String]
    var activePath: [String]
    var createdAt: Date
    var updatedAt: Date
    /// The row as the server sent it, without the fields that say nothing
    /// (`JSONValue.saying`): every reader takes a missing one the same way.
    var raw: JSONValue
    /// A chat Alma started for a background task (a dispatched run, a
    /// herdr follow-up): `metadata.personalRun` on the server. The list
    /// keeps these off the main page, one row away.
    /// Read once from `raw`: the list asks for every chat on each render.
    var isBackgroundRun: Bool
    /// No conversation of the person's, so in no list, search or count: the
    /// hidden thread a bot room's member thinks in (`metadata.botLane`,
    /// "Room lane · …"), a team channel, a side chat about a coding agent's
    /// session (`metadata.sideChat`, SideChat.swift), or a routine's run you
    /// never wrote in. `AppModel.threads` never holds one (postmortem/450).
    var isHidden: Bool
    /// The bot this is (or was) the 1:1 chat of (metadata.botDm).
    var botDmId: String?
    /// The desktop GTD sidebar's status (`metadata.gtdStatus`): inbox,
    /// todo, in_progress, done or archived. Inbox when unset.
    var gtdStatus: String
    /// Thread labels it carries (`metadata.labelIds`).
    var labelIds: [String]
    /// Pinned among the favorites (the GTD sidebar's top), and its order there.
    var isFavoritePinned: Bool
    var favoritePinnedOrder: Double
    /// Renamed by the person, not named by Alma (`metadata.titleByUser`).
    var titleByUser: Bool
    /// Last read on any device (`metadata.readAt`): a reply that ended
    /// before it is not new here either.
    var readAt: Date?
    /// Sidebar thread group (`metadata.threadGroup = {id, name}`).
    var threadGroup: ThreadGroup?
    /// Persisted parent Lead thread (`metadata.leadParentId`), used to nest
    /// Lead child threads under their main conversation and cascade done/archived.
    var leadParentId: String?
    /// The conversation a routine's run belongs to (`metadata.cronFor`).
    var cronFor: String?
    /// The chat this one sits under in the list: its Lead, or the conversation
    /// of a routine's run you wrote in (`metadata.cronFollowUp`, X: @bxgz233).
    var nestParentId: String?

    init?(_ json: JSONValue) {
        guard let id = json["id"]?.string else { return nil }
        self.id = id
        title = json["title"]?.string ?? ""
        model = json["model"]?.string
        reasoningEffort = json["reasoningEffort"]?.string
        fastMode = json["fastMode"]?.bool
        isGenerating = json["isGenerating"]?.bool ?? false
        isFavorited = json["isFavorited"]?.bool ?? false
        workspaceId = json["workspaceId"]?.string
        sidebarPinSlot = json["sidebarPinSlot"]?.int
        artifactWorkspaceId = json["artifactWorkspaceId"]?.string
        enableArtifacts = json["enableArtifacts"]?.bool ?? false
        skillIds = json["skillIds"]?.array?.compactMap(\.string) ?? []
        activePath = json["metadata"]?["activePath"]?.array?.compactMap(\.string) ?? []
        createdAt = Date.fromISO(json["createdAt"]?.string) ?? Date()
        updatedAt = Date.fromISO(json["updatedAt"]?.string) ?? createdAt
        raw = json.saying(flags: ChatThread.flags)
        isBackgroundRun = !(json["metadata"]?["personalRun"]?.isNull ?? true)
        isHidden = !(json["metadata"]?["botLane"]?.isNull ?? true) || json["metadata"]?["teamChannel"]?.truthy == true
            || json["metadata"]?["sideChat"]?.object != nil
            || (json["metadata"]?["isCron"]?.truthy == true && json["metadata"]?["cronFollowUp"]?.truthy != true)
        botDmId = json["metadata"]?["botDm"]?["botId"]?.string
        let status = json["metadata"]?["gtdStatus"]?.string ?? ""
        gtdStatus = status.isEmpty ? "inbox" : status
        labelIds = json["metadata"]?["labelIds"]?.array?.compactMap(\.string) ?? []
        isFavoritePinned = json["isFavoritePinned"]?.bool ?? false
        favoritePinnedOrder = json["favoritePinnedOrder"]?.double ?? 0
        titleByUser = json["metadata"]?["titleByUser"]?.bool ?? false
        readAt = json["metadata"]?["readAt"]?.double.map { Date(timeIntervalSince1970: $0 / 1000) }
        if let g = json["metadata"]?["threadGroup"]?.object,
           let gid = g["id"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines), !gid.isEmpty,
           let gname = g["name"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines), !gname.isEmpty {
            threadGroup = ThreadGroup(id: gid, name: gname)
        } else {
            threadGroup = nil
        }
        if let lp = json["metadata"]?["leadParentId"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines),
           !lp.isEmpty, lp != id {
            leadParentId = lp
        } else {
            leadParentId = nil
        }
        if json["metadata"]?["isCron"]?.truthy == true, let to = json["metadata"]?["cronFor"]?.string, !to.isEmpty, to != id {
            cronFor = to
        } else {
            cronFor = nil
        }
        nestParentId = leadParentId ?? (json["metadata"]?["cronFollowUp"]?.truthy == true ? cronFor : nil)
    }
}

/// A chat. One reference to its fields, copied when a shared one is written:
/// the list sorts, sections and compares every chat it has, and handing 300
/// bytes and 20 references from hand to hand for each was most of that work
/// (postmortem 677).
struct ChatThread: Identifiable, Sendable, Equatable {
    private final class Box: @unchecked Sendable {
        var fields: ChatThreadFields
        init(_ fields: ChatThreadFields) { self.fields = fields }
    }

    private var box: Box
    private var own: ChatThreadFields {
        _read { yield box.fields }
        _modify {
            if !isKnownUniquelyReferenced(&box) { box = Box(box.fields) }
            yield &box.fields
        }
    }

    /// The server only auto-names threads whose title is exactly this
    /// sentinel (see scheduleThreadTitleGeneration in electron/server.ts),
    /// so the phone must create threads with it verbatim.
    static let untitled = "New Chat"

    /// The row's switches that are off when they are missing. Not
    /// `fastMode`: its false is the person's choice, its null is none.
    static let flags: Set<String> = ["isGenerating", "isFavorited", "isFavoritePinned", "isIncognito", "enableArtifacts"]

    init?(_ json: JSONValue) {
        guard let fields = ChatThreadFields(json) else { return nil }
        box = Box(fields)
    }

    mutating func apply(_ json: JSONValue) {
        guard let next = ChatThread(json) else { return }
        self = next
    }

    static func == (a: ChatThread, b: ChatThread) -> Bool { a.box === b.box || a.box.fields == b.box.fields }

    /// What to show for a thread that has not been named yet.
    var displayTitle: String { Self.displayTitle(title) }
    static func displayTitle(_ title: String) -> String {
        let t = title.trimmingCharacters(in: .whitespaces)
        return t.isEmpty || t == untitled ? String(localized: "New chat") : t
    }
    /// Archived on the computer: off Chats and Projects, under Archived.
    var isArchived: Bool { gtdStatus == "archived" }

    var id: String { _read { yield box.fields.id } }
    var isBackgroundRun: Bool { _read { yield box.fields.isBackgroundRun } }
    var isHidden: Bool { _read { yield box.fields.isHidden } }
    var botDmId: String? { _read { yield box.fields.botDmId } }
    var gtdStatus: String { _read { yield box.fields.gtdStatus } }
    var labelIds: [String] { _read { yield box.fields.labelIds } }
    var isFavoritePinned: Bool { _read { yield box.fields.isFavoritePinned } }
    var favoritePinnedOrder: Double { _read { yield box.fields.favoritePinnedOrder } }
    var titleByUser: Bool { _read { yield box.fields.titleByUser } }
    var readAt: Date? { _read { yield box.fields.readAt } }
    var threadGroup: ThreadGroup? { _read { yield box.fields.threadGroup } }
    var leadParentId: String? { _read { yield box.fields.leadParentId } }
    var cronFor: String? { _read { yield box.fields.cronFor } }
    var nestParentId: String? { _read { yield box.fields.nestParentId } }
    var title: String { _read { yield box.fields.title } _modify { yield &own.title } }
    var model: String? { _read { yield box.fields.model } _modify { yield &own.model } }
    var reasoningEffort: String? { _read { yield box.fields.reasoningEffort } _modify { yield &own.reasoningEffort } }
    var fastMode: Bool? { _read { yield box.fields.fastMode } _modify { yield &own.fastMode } }
    var isGenerating: Bool { _read { yield box.fields.isGenerating } _modify { yield &own.isGenerating } }
    var isFavorited: Bool { _read { yield box.fields.isFavorited } _modify { yield &own.isFavorited } }
    var workspaceId: String? { _read { yield box.fields.workspaceId } _modify { yield &own.workspaceId } }
    var sidebarPinSlot: Int? { _read { yield box.fields.sidebarPinSlot } _modify { yield &own.sidebarPinSlot } }
    var artifactWorkspaceId: String? { _read { yield box.fields.artifactWorkspaceId } _modify { yield &own.artifactWorkspaceId } }
    var enableArtifacts: Bool { _read { yield box.fields.enableArtifacts } _modify { yield &own.enableArtifacts } }
    var skillIds: [String] { _read { yield box.fields.skillIds } _modify { yield &own.skillIds } }
    var activePath: [String] { _read { yield box.fields.activePath } _modify { yield &own.activePath } }
    var createdAt: Date { _read { yield box.fields.createdAt } _modify { yield &own.createdAt } }
    var updatedAt: Date { _read { yield box.fields.updatedAt } _modify { yield &own.updatedAt } }
    var raw: JSONValue { _read { yield box.fields.raw } _modify { yield &own.raw } }

    /// One of its metadata set here, as the computer will send it back.
    mutating func setMetadata(_ key: String, _ value: JSONValue) {
        var o = raw.object ?? [:]
        var meta = o["metadata"]?.object ?? [:]
        meta[key] = value
        o["metadata"] = .object(meta)
        raw = .object(o)
    }
}

/// The chat list as the server sent it, in its order, with the ETag it had:
/// what the next fetch asks with, and what a difference applies to
/// (server-go/internal/threadshttp/listdelta.go). The list on screen is
/// edited as events come in and can't stand in for it.
struct ThreadListing: Sendable {
    let etag: String?
    let threads: [ChatThread]
    /// The difference it was made with from the list before it, when that
    /// was small, for the disk copy to add (`ThreadCache.save`).
    let change: JSONValue?
    /// Rows of the largest difference worth keeping as `change`.
    private static let smallChange = 32

    init(etag: String?, threads: [ChatThread], change: JSONValue? = nil) {
        self.etag = etag
        self.threads = threads
        self.change = change
    }

    /// With no ETag when a row is not a chat: a difference counts rows.
    init(_ json: JSONValue?, etag: String?) {
        let rows = json?.array
        threads = (rows ?? []).compactMap(ChatThread.init)
        self.etag = threads.count == rows?.count ? etag : nil
        change = nil
    }

    /// This list with the server's difference applied: its rows at `gone`
    /// dropped, each of `rows` put at its index. Nil when `delta` is not a
    /// difference from this list.
    func with(_ delta: JSONValue, etag: String?) -> ThreadListing? {
        guard let base = delta["base"]?.string, base == self.etag,
              let count = delta["count"]?.int, count >= 0 else { return nil }
        let gone = delta["gone"]?.array ?? []
        let rows = delta["rows"]?.array ?? []
        var out: [ChatThread] = []
        out.reserveCapacity(threads.count + rows.count)
        var g = 0
        var r = 0
        func put() -> Bool {
            while r < rows.count, rows[r][0]?.int == out.count {
                guard let t = rows[r][1].flatMap(ChatThread.init) else { return false }
                out.append(t)
                r += 1
            }
            return true
        }
        for i in threads.indices {
            guard put() else { return nil }
            if g < gone.count, gone[g].int == i { g += 1 } else { out.append(threads[i]) }
        }
        guard put(), g == gone.count, r == rows.count, out.count == count else { return nil }
        return ThreadListing(etag: etag, threads: out, change: rows.count <= Self.smallChange ? delta : nil)
    }
}

/// A collapsible sidebar group shared by threads carrying the same ID.
struct ThreadGroup: Identifiable, Sendable, Equatable, Hashable {
    let id: String
    var name: String
}

/// A thread label from GET /api/thread-labels (the desktop GTD sidebar's
/// Labels section).
struct ThreadLabel: Identifiable, Sendable, Equatable {
    let id: String
    var name: String
    var color: String
    var sortOrder: Int

    init?(_ json: JSONValue) {
        guard let id = json["id"]?.string else { return nil }
        self.id = id
        name = json["name"]?.string ?? ""
        color = json["color"]?.string ?? ""
        sortOrder = json["sortOrder"]?.int ?? 0
    }
}

/// A workspace row from GET /api/workspaces. Projects are the root
/// workspaces; worktrees hang off a parent and fold into it in the list.
struct Workspace: Identifiable, Sendable, Equatable {
    let id: String
    var name: String
    var path: String
    var isTemporary: Bool
    var isSession: Bool
    var isWorktree: Bool
    var parentWorkspaceId: String?
    var threadCount: Int
    /// The folders the project spans besides its own (`path` stays the
    /// working directory). The server sends them JSON-encoded in a string.
    var folders: [String]
    /// Set for a project on another host (SSH): its folders are typed, not
    /// walked on the computer.
    var remoteHostId: String?

    /// Mirrors src/lib/workspaceDisplay.ts: session workspaces and names
    /// that are really paths show as the folder's basename.
    var displayName: String {
        if isSession || name.contains("/") || name.contains("\\") {
            let base = (path.isEmpty ? name : path).split(whereSeparator: { $0 == "/" || $0 == "\\" }).last.map(String.init) ?? name
            return base.isEmpty ? name : base
        }
        return name
    }

    init?(_ json: JSONValue) {
        guard let id = json["id"]?.string else { return nil }
        self.id = id
        name = json["name"]?.string ?? ""
        path = json["path"]?.string ?? ""
        isTemporary = json["isTemporary"]?.bool ?? false
        isSession = json["isSession"]?.bool ?? false
        isWorktree = json["isWorktree"]?.bool ?? false
        parentWorkspaceId = json["parentWorkspaceId"]?.string
        threadCount = json["threadCount"]?.int ?? 0
        folders = Self.folders(json["additionalPaths"])
        remoteHostId = json["remoteHostId"]?.string.flatMap { $0.isEmpty ? nil : $0 }
    }

    /// `additionalPaths` as a list: a JSON-encoded string (or, should a
    /// server ever send it so, an array), repeats and blanks dropped.
    static func folders(_ raw: JSONValue?) -> [String] {
        let list: [JSONValue]
        if let text = raw?.string, let parsed = JSONValue.parse(text)?.array {
            list = parsed
        } else if let array = raw?.array {
            list = array
        } else {
            return []
        }
        var out: [String] = []
        for case let .string(p) in list where !p.isEmpty && !out.contains(p) { out.append(p) }
        return out
    }
}

enum MessageRole: String, Sendable { case user, assistant, system }

struct StreamingOutput: Sendable, Equatable {
    var stdout = ""
    var stderr = ""
}

/// One UIMessage part.
struct Part: Sendable, Equatable, Identifiable {
    enum Kind: Sendable, Equatable {
        case text, reasoning, file, stepStart, tool, other(String)
    }

    var id: String { toolCallId ?? "\(index)" }
    var index: Int = 0
    var kind: Kind
    var text: String = ""
    var state: String?
    // file
    var mediaType: String?
    var url: String?
    var filename: String?
    // tool
    var toolName: String?
    var toolCallId: String?
    var input: JSONValue = .null
    var output: JSONValue = .null
    var errorText: String?
    var streamingOutput: StreamingOutput?
    /// Server-stamped thinking time for a reasoning part, in seconds.
    var reasoningDuration: Double?
    var raw: JSONValue

    init(_ json: JSONValue, index: Int = 0) {
        self.index = index
        raw = json
        let type = json["type"]?.string ?? ""
        switch type {
        case "text": kind = .text
        case "reasoning": kind = .reasoning
        case "file": kind = .file
        case "step-start": kind = .stepStart
        case "dynamic-tool":
            kind = .tool
            toolName = Self.cutName(json["toolName"]?.string ?? "tool")
        default:
            if type.hasPrefix("tool-") {
                kind = .tool
                toolName = Self.cutName(type.dropFirst(5))
            } else {
                kind = .other(type)
            }
        }
        text = json["text"]?.string ?? ""
        state = json["state"]?.string
        mediaType = json["mediaType"]?.string
        url = json["url"]?.string
        filename = json["filename"]?.string
        toolCallId = json["toolCallId"]?.string
        input = json["input"] ?? json["rawInput"] ?? .null
        // The model-only "[alma compacted …]" markers never reach the screen.
        output = ToolOutputMarkers.strip(json["output"] ?? .null)
        errorText = json["errorText"]?.string
        if let ms = json["reasoningDurationMs"]?.double { reasoningDuration = ms / 1000 }
        if let so = json["streamingOutput"] {
            streamingOutput = StreamingOutput(stdout: so["stdout"]?.string ?? "", stderr: so["stderr"]?.string ?? "")
        }
    }

    /// An ACP agent's title for a shell call is the whole script, up to
    /// 100 KB of it, and a name is read at every step of a scroll (#814).
    /// One line is all that ever shows; `input` and `raw` keep the script.
    static let nameMax = 1000

    static func cutName(_ s: some StringProtocol) -> String {
        s.utf8.count <= nameMax ? String(s) : String(s.prefix(nameMax)) + "…"
    }

    /// Set by the row that renders the part; parts don't carry their thread.
    var threadIdHint: String?

    func withThread(_ id: String) -> Part { var p = self; p.threadIdHint = id; return p }

    var isTool: Bool { if case .tool = kind { return true }; return false }

    /// AttemptCompletion's `result` is the turn's final answer, shown as text.
    var isCompletion: Bool { isTool && toolName == "AttemptCompletion" }
    var completionResult: String? {
        guard isCompletion else { return nil }
        let r = input["result"]?.string ?? output["result"]?.string
        return (r?.isEmpty ?? true) ? nil : r
    }
    var isDone: Bool { state == "done" || state == nil }
}

/// The message a user message answers (Telegram-style reply), as the Mac
/// stores it in `metadata.replyTo` (shared/lib/messageReply.ts). The excerpt is
/// a snapshot: the original may since have been compacted away.
struct ReplyTo: Sendable, Equatable {
    var messageId: String
    var threadId: String
    var role: MessageRole
    var excerpt: String
    /// A quoted passage (Quote on a selection): sent beside the reply as
    /// `metadata.cite`, never inside `replyTo`, so older clients still read
    /// a plain reply.
    var cite: Cite?

    /// Characters of the original kept (the Mac trims to the same length).
    static let excerptMax = 280

    init(messageId: String, threadId: String, role: MessageRole, excerpt: String) {
        self.messageId = messageId
        self.threadId = threadId
        self.role = role
        self.excerpt = excerpt
    }

    init?(_ json: JSONValue?) {
        guard let j = json, let id = j["messageId"]?.string, !id.isEmpty else { return nil }
        messageId = id
        threadId = j["threadId"]?.string ?? ""
        role = j["role"]?.string == "user" ? .user : .assistant
        excerpt = j["excerpt"]?.string ?? ""
    }

    /// Replying to `message`, whose visible text is `text`; nil for a bubble
    /// the Mac has not stored yet (its id is about to change).
    init?(replyingTo message: ChatMessage, text: String) {
        guard !message.isOptimistic, message.role != .system else { return nil }
        self.init(messageId: message.id, threadId: message.threadId, role: message.role, excerpt: Self.excerpt(of: text))
    }

    /// `text` on one line, as much of it as is kept.
    static func excerpt(of text: String) -> String {
        let oneLine = text.split(whereSeparator: \.isWhitespace).joined(separator: " ")
        return oneLine.count > excerptMax ? String(oneLine.prefix(excerptMax - 1)) + "…" : oneLine
    }

    var json: JSONValue {
        ["messageId": .string(messageId), "threadId": .string(threadId), "role": .string(role.rawValue), "excerpt": .string(excerpt)]
    }
}

struct MessageMetadata: Sendable, Equatable {
    var slotId: String?
    var depth: Int?
    var versionIndex: Int?
    var versionCount: Int?
    var optimisticId: String?
    var turnEndReason: String?
    var reasoningDuration: Double?
    /// The server folded earlier turns into a summary: this row marks the
    /// fold, and the summary row itself is context for the model only.
    var isCompactionIndicator: Bool
    var isCompactionSummary: Bool
    var compactedMessageCount: Int?
    var originalTokens: Int?
    var compactedTokens: Int?
    var compactionSummary: String?
    var replyTo: ReplyTo?
    /// `metadata.cite`: the passage a reply quotes, with a little context.
    var cite: Cite?
    /// Emoji the user put on this message, in the order first added.
    var reactions: [MessageReaction]
    var raw: JSONValue

    /// The skills picked with `/` in the desktop composer
    /// (`metadata.slashSelectedSkills`): their `<name>` tokens in the text
    /// show as skill chips, as desktop's segmentUserText does.
    var slashSelectedSkills: Set<String> {
        Set(raw["slashSelectedSkills"]?.array?.compactMap { $0["name"]?.string }.filter { !$0.isEmpty } ?? [])
    }

    init(_ json: JSONValue?) {
        let j = json ?? .object([:])
        raw = j
        slotId = j["slotId"]?.string
        depth = j["depth"]?.int
        versionIndex = j["versionIndex"]?.int
        versionCount = j["versionCount"]?.int
        optimisticId = j["optimisticId"]?.string
        turnEndReason = j["turnEndReason"]?.string
        reasoningDuration = j["reasoningDuration"]?.double
        isCompactionIndicator = j["isCompactionIndicator"]?.bool ?? false
        isCompactionSummary = j["isCompactionSummary"]?.bool ?? false
        compactedMessageCount = j["compactedMessageCount"]?.int
        originalTokens = j["originalTokens"]?.int
        compactedTokens = j["compactedTokens"]?.int
        compactionSummary = j["compactionSummary"]?.string
        replyTo = ReplyTo(j["replyTo"])
        cite = Cite(j["cite"])
        if let c = cite, replyTo?.messageId == c.messageId { replyTo?.cite = c }
        reactions = MessageReaction.list(j["reactions"])
    }

    mutating func merge(_ json: JSONValue) {
        self = MessageMetadata(raw.merging(json))
    }
}

struct ChatMessage: Identifiable, Sendable, Equatable {
    let id: String
    let threadId: String
    var role: MessageRole
    var parts: [Part]
    var metadata: MessageMetadata
    var createdAt: Date
    var isOptimistic: Bool { id.hasPrefix("optimistic-") }

    init?(_ json: JSONValue) {
        guard let id = json["id"]?.string else { return nil }
        self.id = id
        threadId = json["threadId"]?.string ?? ""
        let m = json["message"] ?? .object([:])
        role = MessageRole(rawValue: m["role"]?.string ?? "assistant") ?? .assistant
        parts = (m["parts"]?.array ?? []).enumerated().map { Part($1, index: $0) }
        metadata = MessageMetadata(json["metadata"])
        createdAt = Date.fromISO(json["createdAt"]?.string) ?? Date.fromISO(json["timestamp"]?.string) ?? Date()
    }

    init(optimisticId: String, threadId: String, text: String, files: [(mediaType: String, dataURL: String, filename: String)], replyTo: ReplyTo? = nil, voice: VoiceNote? = nil) {
        id = optimisticId
        self.threadId = threadId
        role = .user
        var ps: [Part] = []
        for f in files {
            ps.append(Part(.object(["type": "file", "mediaType": .string(f.mediaType), "url": .string(f.dataURL), "filename": .string(f.filename)]), index: ps.count))
        }
        ps.append(Part(.object(["type": "text", "text": .string(text)]), index: ps.count))
        parts = ps
        var meta: [String: JSONValue] = [:]
        if let replyTo { meta["replyTo"] = replyTo.json }
        if let cite = replyTo?.cite { meta["cite"] = cite.json }
        if let voice { meta["voice"] = voice.json }
        metadata = MessageMetadata(.object(meta))
        createdAt = Date()
    }

    /// Concatenated visible text (for copy / share / previews).
    var plainText: String {
        let texts = parts.compactMap { $0.kind == .text ? $0.text : $0.completionResult }
        // The Christmas marker is the stocking, never words.
        return (role == .assistant ? texts.map { Christmas.words($0) } : texts).joined(separator: "\n\n")
    }

    var slotId: String { metadata.slotId ?? id }

    mutating func reindexParts() {
        for i in parts.indices { parts[i].index = i }
    }
}

struct ModelInfo: Identifiable, Sendable, Hashable {
    let providerId: String
    let providerName: String
    let modelId: String
    let name: String
    let reasoning: Bool
    let vision: Bool
    let reasoningLevels: [String]
    /// It has a Fast mode: a priority service tier, or an ACP agent's own
    /// Fast switch (the desktop composer's cmpSupportsFast).
    let fast: Bool
    /// Codex offers Ultrafast above Fast (Discord: jimmy).
    let ultrafast: Bool
    /// Fast is on when the chat never chose (defaultServiceTier priority).
    let fastByDefault: Bool
    /// An ACP agent rather than a provider's model.
    let agent: Bool
    var id: String { "\(providerId):\(modelId)" }

    init?(_ json: JSONValue) {
        guard let p = json["providerId"]?.string, let m = json["id"]?.string else { return nil }
        providerId = p
        modelId = m
        providerName = json["providerName"]?.string ?? p
        name = ModelInfo.displayName(json["name"]?.string, id: m)
        let caps = json["capabilities"]
        reasoning = caps?["reasoning"]?.bool ?? false
        vision = caps?["vision"]?.bool ?? false
        reasoningLevels = caps?["reasoningLevels"]?.array?.compactMap(\.string) ?? []
        let tiers = caps?["serviceTiers"]?.array?.compactMap(\.string) ?? []
        agent = json["providerType"]?.string == "acp"
        fast = tiers.contains("priority") || (agent && caps?["acpFastMode"]?.bool == true)
        ultrafast = agent && caps?["acpFastMode"]?.bool == true && caps?["acpUltrafast"]?.bool == true
        fastByDefault = caps?["defaultServiceTier"]?.string == "priority"
    }

    /// The name a picker shows for a model: `name` as the server lists it, or
    /// the model `id` in place of a blank one or of a name that is only the
    /// " · <source>" half — a Magpie routing group with no name of its own
    /// reached Alma as " · routing group", three groups as three identical
    /// rows (X: @Orz_C). A group shows its own id ("fast" of group/fast)
    /// before "· routing group". Mirrors electron/model-display-name.ts.
    static func displayName(_ name: String?, id: String) -> String {
        let n = (name ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        if n.isEmpty { return shortName(id) }
        guard n.hasPrefix("·") else { return shortName(n) }
        let source = n.dropFirst().trimmingCharacters(in: .whitespacesAndNewlines)
        if source.isEmpty { return shortName(id) }
        var base = shortName(id)
        if source.caseInsensitiveCompare("routing group") == .orderedSame,
           let slash = id.lastIndex(of: "/"), id.index(after: slash) < id.endIndex {
            base = String(id[id.index(after: slash)...])
        }
        return "\(base) · \(source)"
    }

    /// A name without its resource path: Fireworks lists its models as
    /// "accounts/fireworks/models/<name>" and its routers as
    /// "accounts/fireworks/routers/<name>", so a narrow row was cut before the
    /// part that tells two models apart (Discord: jjb). A router says that it
    /// is one, as a model may have the same name; another account's model
    /// keeps the account. Any other name is returned as it is.
    static func shortName(_ name: String) -> String {
        guard name.hasPrefix("accounts/") else { return name }
        let parts = name.split(separator: "/", maxSplits: 3, omittingEmptySubsequences: false)
        guard parts.count == 4, !parts[1].isEmpty, !parts[3].isEmpty,
              parts[2] == "models" || parts[2] == "routers" else { return name }
        let model = parts[1] == "fireworks" ? String(parts[3]) : "\(parts[1])/\(parts[3])"
        return parts[2] == "routers" ? "\(model) · router" : model
    }
}
