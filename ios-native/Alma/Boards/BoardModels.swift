// Boards (docs/board.md): a kanban of coding tasks whose cards run in herdr
// chats on the Mac. The Mac's Alma starts cards, moves them as their chats
// work and stop, and sets `needsYou`; the phone only shows and edits.

import Foundation

enum BoardColumn: String, CaseIterable, Identifiable, Sendable {
    case todo, doing, review, done

    var id: String { rawValue }

    var title: String {
        switch self {
        case .todo: String(localized: "To do", comment: "Board column: not started")
        case .doing: String(localized: "In progress", comment: "Board column: its chat works or waits on you")
        case .review: String(localized: "Review", comment: "Board column: its chat stopped, the person checks the result")
        case .done: String(localized: "Done", comment: "Board column: accepted")
        }
    }

    var systemImage: String {
        switch self {
        case .todo: "circle"
        case .doing: "circle.dotted.circle"
        case .review: "eye"
        case .done: "checkmark.circle"
        }
    }
}

struct BoardCounts: Hashable, Sendable {
    var todo = 0, doing = 0, review = 0, done = 0, needsYou = 0

    init(_ j: JSONValue?) {
        todo = j?["todo"]?.int ?? 0
        doing = j?["doing"]?.int ?? 0
        review = j?["review"]?.int ?? 0
        done = j?["done"]?.int ?? 0
        needsYou = j?["needsYou"]?.int ?? 0
    }

    subscript(_ c: BoardColumn) -> Int {
        switch c {
        case .todo: todo
        case .doing: doing
        case .review: review
        case .done: done
        }
    }
}

struct Board: Identifiable, Hashable, Sendable {
    var id: String
    var name: String
    /// Where its cards' chats open: a herdr workspace (id, label or
    /// folder) or a folder. Either may be absent.
    var workspace: String?
    /// The folder that workspace had when it was picked: two can share a name.
    var workspaceFolder: String?
    var cwd: String?
    /// claude, codex or pi; nil = the user's coding agent setting.
    var agent: String?
    /// The model its cards start on (`--model`); nil = the agent's own default.
    var model: String?
    /// How many cards it keeps in progress by itself; 0 = only by hand.
    var parallel: Int
    /// The personal agent follows every chat the board starts.
    var follow: Bool
    /// The project folder whose `.alma/boards.json` keeps the board (shared
    /// through git); nil = kept only in Alma's own boards.json.
    var projectDir: String?
    var counts: BoardCounts
    // Board issue sync (X: @JonahFu)
    /// Its repo's issues come in as cards, and cards reaching Done close
    /// them; nil = off (or a Mac whose Alma predates it).
    var issues: BoardIssueSync?
    /// The GitHub or Gitea repo of its folder, whose issues it can sync;
    /// nil when it has none, so there is nothing to turn on.
    var issueRemote: IssueRemote?
    /// Why the last sync failed (the CLI missing or logged out), while it does.
    var issuesError: String?
    // Board project sync (X: @JonahFu)
    /// The GitHub Project or Gitea project board it syncs with; nil = none.
    var projectSync: BoardProjectSync?
    /// Why the last project sync failed, with the command that fixes it.
    var projectSyncError: String?
    /// Each card starts in its own git worktree.
    var worktrees: Bool
    /// Optional base git ref for new card worktrees.
    var worktreeBase: String?
    /// Board-level default verification contract.
    var verify: BoardVerifySpec?
    /// Board-level default autopilot policy.
    var autopilot: BoardAutopilotPolicy?

    init?(_ j: JSONValue) {
        guard let id = j["id"]?.string else { return nil }
        self.id = id
        name = j["name"]?.string ?? ""
        workspace = j["workspace"]?.string.trimmedNonEmpty
        workspaceFolder = j["workspaceFolder"]?.string.trimmedNonEmpty
        cwd = j["cwd"]?.string.trimmedNonEmpty
        agent = j["agent"]?.string.trimmedNonEmpty
        model = j["model"]?.string.trimmedNonEmpty
        parallel = j["parallel"]?.int ?? 0
        follow = j["follow"]?.bool ?? false
        projectDir = j["projectDir"]?.string.trimmedNonEmpty
        counts = BoardCounts(j["counts"])
        issues = BoardIssueSync(j["issues"])
        issueRemote = IssueRemote(j["issueRemote"])
        issuesError = j["issuesError"]?.string.trimmedNonEmpty
        projectSync = BoardProjectSync(j["projectSync"])
        projectSyncError = j["projectSyncError"]?.string.trimmedNonEmpty
        worktrees = j["worktrees"]?.bool ?? false
        worktreeBase = j["worktreeBase"]?.string.trimmedNonEmpty
        verify = BoardVerifySpec(j["verify"])
        autopilot = BoardAutopilotPolicy(j["autopilot"])
    }

    /// A project is reached through the folder's remote, so the control
    /// shows only with one (or while a link made elsewhere is on).
    var canSyncProject: Bool { issueRemote != nil || projectSync != nil }

    /// "Add to Project": a linked board's card that isn't in it yet.
    func canAddToProject(_ card: BoardCard) -> Bool { projectSync != nil && card.item == nil }

    /// Why its syncs failed, issues first: one quiet line each.
    var syncErrors: [String] {
        [issuesError, projectSyncError].compactMap { $0 }.reduce(into: []) { if !$0.contains($1) { $0.append($1) } }
    }
}

// Board issue sync (X: @JonahFu)
/// A repo on GitHub or a Gitea, as the Mac's `gh`, `gt` or `tea` reach it.
struct IssueRemote: Hashable, Sendable {
    /// github or gitea.
    var provider: String
    var host: String
    /// owner/name.
    var repo: String

    init?(_ j: JSONValue?) {
        guard let j, let repo = j["repo"]?.string.trimmedNonEmpty else { return nil }
        self.repo = repo
        provider = j["provider"]?.string ?? "github"
        host = j["host"]?.string ?? ""
    }
}

/// A board's issue sync: which repo, which label it takes, and whether a
/// card reaching Done closes its issue.
struct BoardIssueSync: Hashable, Sendable {
    var remote: IssueRemote
    /// Only issues with this label come in; nil = every open issue.
    var label: String?
    /// A card reaching Done closes its issue (the default).
    var close: Bool
    /// Issues whose cards were deleted: never taken again.
    var skip: [Int]

    init?(_ j: JSONValue?) {
        guard let j, let remote = IssueRemote(j) else { return nil }
        self.remote = remote
        label = j["label"]?.string.trimmedNonEmpty
        close = j["close"]?.bool ?? true
        skip = (j["skip"]?.array ?? []).compactMap(\.int)
    }

    /// What a board's settings send as `issues` when saved (nil: nothing
    /// changed): false turns it off; true, or the label and close that
    /// differ, turn it on or change it.
    static func patch(was: BoardIssueSync?, on: Bool, label: String, close: Bool) -> JSONValue? {
        guard on else { return was == nil ? nil : .bool(false) }
        let label = label.trimmingCharacters(in: .whitespacesAndNewlines)
        var o: [String: JSONValue] = [:]
        if label != (was?.label ?? "") { o["label"] = .string(label) }
        if close != (was?.close ?? true) { o["close"] = .bool(close) }
        if was == nil { return o.isEmpty ? .bool(true) : .object(o) }
        return o.isEmpty ? nil : .object(o)
    }
}

/// The issue a card stands for.
struct CardIssue: Hashable, Sendable {
    var remote: IssueRemote
    var number: Int
    var url: URL?
    /// What the card was last synced from.
    var sig: String?
    var closed: Bool

    init?(_ j: JSONValue?) {
        guard let j, let remote = IssueRemote(j), let number = j["number"]?.int else { return nil }
        self.remote = remote
        self.number = number
        url = j["url"]?.string.trimmedNonEmpty.flatMap(URL.init(string:))
        sig = j["sig"]?.string.trimmedNonEmpty
        closed = j["closed"]?.bool ?? false
    }

    /// "#123".
    var tag: String { "#\(number)" }
}

// Board project sync (X: @JonahFu)
/// The project a board syncs with: a GitHub Project (v2) of `owner`, or a
/// Gitea project board of `owner` or of `repo`.
struct BoardProjectSync: Hashable, Sendable {
    /// github or gitea.
    var provider: String
    var host: String
    var owner: String
    var number: Int
    /// owner/name, for a Gitea repo's project.
    var repo: String?
    var title: String?

    init?(_ j: JSONValue?) {
        guard let j, let owner = j["owner"]?.string.trimmedNonEmpty, let number = j["number"]?.int else { return nil }
        self.owner = owner
        self.number = number
        provider = j["provider"]?.string ?? "github"
        host = j["host"]?.string ?? ""
        repo = j["repo"]?.string.trimmedNonEmpty
        title = j["title"]?.string.trimmedNonEmpty
    }

    /// What a board's settings send as `projectSync` when saved (nil:
    /// nothing changed): false unlinks, the picked project links it.
    static func patch(was: BoardProjectSync?, picked: BoardProject?) -> JSONValue? {
        guard let picked else { return was == nil ? nil : .bool(false) }
        if let was, picked.isLinked(was) { return nil }
        return picked.link
    }
}

/// A project the board's owner has, as the Mac lists it.
struct BoardProject: Identifiable, Hashable, Sendable {
    var owner: String
    /// owner/name, for a Gitea repo's project.
    var repo: String?
    var number: Int
    var title: String
    var url: URL?
    var closed: Bool

    init?(_ j: JSONValue) {
        guard let owner = j["owner"]?.string.trimmedNonEmpty, let number = j["number"]?.int else { return nil }
        self.owner = owner
        self.number = number
        repo = j["repo"]?.string.trimmedNonEmpty
        title = j["title"]?.string.trimmedNonEmpty ?? ""
        url = j["url"]?.string.trimmedNonEmpty.flatMap(URL.init(string:))
        closed = j["closed"]?.bool ?? false
    }

    /// The one a board is linked to, as its settings show it.
    init(_ s: BoardProjectSync) {
        owner = s.owner
        repo = s.repo
        number = s.number
        title = s.title ?? ""
        closed = false
    }

    var id: String { ref }

    /// "owner/5", or "owner/repo/5" for a repo's.
    var ref: String { "\(repo ?? owner)/\(number)" }

    /// Its title, else its ref.
    var name: String { title.isEmpty ? ref : title }

    /// The `projectSync` that links a board to it.
    var link: JSONValue {
        var o: [String: JSONValue] = ["owner": .string(owner), "number": .number(Double(number))]
        if let repo { o["repo"] = .string(repo) }
        if !title.isEmpty { o["title"] = .string(title) }
        return .object(o)
    }

    func isLinked(_ s: BoardProjectSync?) -> Bool {
        guard let s else { return false }
        return s.owner == owner && s.number == number && s.repo == repo
    }
}

/// A card's item in its board's project.
struct CardItem: Hashable, Sendable {
    var id: String
    /// The status both sides last agreed on.
    var status: String?
    /// When the card last moved here.
    var movedAt: String?
    var sig: String?

    init?(_ j: JSONValue?) {
        guard let j, let id = j["id"]?.string.trimmedNonEmpty else { return nil }
        self.id = id
        status = j["status"]?.string.trimmedNonEmpty
        movedAt = j["movedAt"]?.string.trimmedNonEmpty
        sig = j["sig"]?.string.trimmedNonEmpty
    }
}

struct BoardToolProgress: Hashable, Sendable {
    var tool: String
    var target: String?
    var step: Int

    init?(_ j: JSONValue?) {
        guard let j, let tool = j["tool"]?.string.trimmedNonEmpty else { return nil }
        self.tool = tool
        target = j["target"]?.string.trimmedNonEmpty
        step = j["step"]?.int ?? 0
    }

    var line: String {
        if let target { return "\(tool) · \(target)" }
        return tool
    }
}

struct BoardMetricSpec: Hashable, Sendable {
    var name: String
    var unit: String?
    var parser: String
    var pattern: String?
    var direction: String
    var target: Double?

    init(name: String, unit: String? = nil, parser: String = "regex", pattern: String? = nil, direction: String = "lower", target: Double? = nil) {
        self.name = name
        self.unit = unit
        self.parser = parser
        self.pattern = pattern
        self.direction = direction
        self.target = target
    }

    init?(_ j: JSONValue?) {
        guard let j, let name = j["name"]?.string.trimmedNonEmpty else { return nil }
        self.name = name
        unit = j["unit"]?.string.trimmedNonEmpty
        parser = j["parser"]?.string.trimmedNonEmpty ?? "regex"
        pattern = j["pattern"]?.string.trimmedNonEmpty
        direction = j["direction"]?.string.trimmedNonEmpty ?? "lower"
        target = j["target"]?.double
    }

    var json: JSONValue {
        var o: [String: JSONValue] = ["name": .string(name), "parser": .string(parser), "direction": .string(direction)]
        if let unit { o["unit"] = .string(unit) }
        if let pattern { o["pattern"] = .string(pattern) }
        if let target { o["target"] = .number(target) }
        return .object(o)
    }

    func format(_ v: Double) -> String {
        let s = v.rounded() == v ? String(Int(v)) : String(format: "%.3f", v).replacingOccurrences(of: #"\.?0+$"#, with: "", options: .regularExpression)
        return unit.map { "\(s)\($0)" } ?? s
    }
}

struct BoardVerifySpec: Hashable, Sendable {
    var goal: String
    var command: String
    var timeoutSec: Int
    var metric: BoardMetricSpec?
    var frozenPaths: [String]
    var simplicityBias: Bool
    var reviewGateEnabled: Bool
    var autoGenerated: Bool
    var autoSummary: String

    init(goal: String = "", command: String = "", timeoutSec: Int = 300, metric: BoardMetricSpec? = nil, frozenPaths: [String] = [], simplicityBias: Bool = false, reviewGateEnabled: Bool = false, autoGenerated: Bool = false, autoSummary: String = "") {
        self.goal = goal
        self.command = command
        self.timeoutSec = timeoutSec
        self.metric = metric
        self.frozenPaths = frozenPaths
        self.simplicityBias = simplicityBias
        self.reviewGateEnabled = reviewGateEnabled
        self.autoGenerated = autoGenerated
        self.autoSummary = autoSummary
    }

    init?(_ j: JSONValue?) {
        guard let j, !j.isNull else { return nil }
        let g = (j["goal"]?.string ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let cmd = (j["command"]?.string ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let m = BoardMetricSpec(j["metric"])
        let fp = (j["frozenPaths"]?.array ?? []).compactMap(\.string)
        let rg = j["reviewGate"]?["enabled"]?.bool ?? false
        let ag = j["autoGenerated"]?.bool ?? false
        if g.isEmpty && cmd.isEmpty && m == nil && fp.isEmpty && !rg && !ag { return nil }
        goal = g
        command = cmd
        timeoutSec = j["timeoutSec"]?.int ?? 300
        metric = m
        frozenPaths = fp
        simplicityBias = j["simplicityBias"]?.bool ?? false
        reviewGateEnabled = rg
        autoGenerated = ag
        autoSummary = j["autoSummary"]?.string ?? ""
    }

    var json: JSONValue {
        var o: [String: JSONValue] = ["command": .string(command)]
        if !goal.isEmpty { o["goal"] = .string(goal) }
        if timeoutSec > 0 { o["timeoutSec"] = .number(Double(timeoutSec)) }
        if let metric { o["metric"] = metric.json }
        if !frozenPaths.isEmpty { o["frozenPaths"] = .array(frozenPaths.map { .string($0) }) }
        if simplicityBias { o["simplicityBias"] = .bool(true) }
        if reviewGateEnabled { o["reviewGate"] = .object(["enabled": .bool(true)]) }
        if autoGenerated { o["autoGenerated"] = .bool(true) }
        if !autoSummary.isEmpty { o["autoSummary"] = .string(autoSummary) }
        return .object(o)
    }
}

struct BoardAutopilotPolicy: Hashable, Sendable {
    var enabled: Bool
    var keepOrRevert: Bool?
    var tracksCount: Int
    var syncMode: String
    var maxAttempts: Int
    var maxWallMinutes: Int
    var maxCostUsd: Double

    init(enabled: Bool, keepOrRevert: Bool? = nil, tracksCount: Int = 1, syncMode: String = "independent", maxAttempts: Int = 30, maxWallMinutes: Int = 0, maxCostUsd: Double = 0) {
        self.enabled = enabled
        self.keepOrRevert = keepOrRevert
        self.tracksCount = tracksCount
        self.syncMode = syncMode
        self.maxAttempts = maxAttempts
        self.maxWallMinutes = maxWallMinutes
        self.maxCostUsd = maxCostUsd
    }

    init?(_ j: JSONValue?) {
        guard let j, !j.isNull else { return nil }
        enabled = j["enabled"]?.bool ?? false
        keepOrRevert = j["keepOrRevert"]?.bool
        tracksCount = max(1, j["tracks"]?.array?.count ?? 1)
        syncMode = j["syncMode"]?.string.trimmedNonEmpty ?? "independent"
        maxAttempts = j["maxAttempts"]?.int ?? 0
        maxWallMinutes = j["maxWallMinutes"]?.int ?? 0
        maxCostUsd = j["maxCostUsd"]?.double ?? 0
    }

    var json: JSONValue {
        var o: [String: JSONValue] = ["enabled": .bool(enabled)]
        if let keepOrRevert { o["keepOrRevert"] = .bool(keepOrRevert) }
        if tracksCount > 1 {
            o["tracks"] = .array((1...min(8, tracksCount)).map { .object(["id": .string("t\($0)")]) })
        }
        if !syncMode.isEmpty { o["syncMode"] = .string(syncMode) }
        if maxAttempts > 0 { o["maxAttempts"] = .number(Double(maxAttempts)) }
        if maxWallMinutes > 0 { o["maxWallMinutes"] = .number(Double(maxWallMinutes)) }
        if maxCostUsd > 0 { o["maxCostUsd"] = .number(maxCostUsd) }
        return .object(o)
    }
}

struct BoardRunSummary: Identifiable, Hashable, Sendable {
    var id: String { runId }
    var runId: String
    var cardId: String
    var boardId: String
    var cardTitle: String
    var status: String
    var statusReason: String?
    var metricName: String?
    var metricUnit: String?
    var direction: String?
    var baselineMetric: Double?
    var bestMetric: Double?
    var totalAttempts: Int
    var keptCount: Int
    var undoneCount: Int
    var activeTracks: Int
    var costUsd: Double

    init?(_ j: JSONValue?) {
        guard let j, let runId = j["runId"]?.string.trimmedNonEmpty, let cardId = j["cardId"]?.string.trimmedNonEmpty else { return nil }
        self.runId = runId
        self.cardId = cardId
        boardId = j["boardId"]?.string ?? ""
        cardTitle = j["cardTitle"]?.string ?? ""
        status = j["status"]?.string ?? "running"
        statusReason = j["statusReason"]?.string.trimmedNonEmpty
        metricName = j["metricName"]?.string.trimmedNonEmpty
        metricUnit = j["metricUnit"]?.string.trimmedNonEmpty
        direction = j["direction"]?.string.trimmedNonEmpty
        baselineMetric = j["baselineMetric"]?.double
        bestMetric = j["bestMetric"]?.double
        totalAttempts = j["totalAttempts"]?.int ?? 0
        keptCount = j["keptCount"]?.int ?? 0
        undoneCount = j["undoneCount"]?.int ?? 0
        activeTracks = j["activeTracks"]?.int ?? 0
        costUsd = j["costUsd"]?.double ?? 0
    }
}

struct BoardRunsOverview: Hashable, Sendable {
    var boardId: String
    var activeRuns: Int
    var needsYouRuns: Int
    var completedRuns: Int
    var totalAttempts: Int
    var totalKept: Int
    var totalUndone: Int
    var totalCostUsd: Double
    var runs: [BoardRunSummary]

    init(_ j: JSONValue) {
        boardId = j["boardId"]?.string ?? ""
        activeRuns = j["activeRuns"]?.int ?? 0
        needsYouRuns = j["needsYouRuns"]?.int ?? 0
        completedRuns = j["completedRuns"]?.int ?? 0
        totalAttempts = j["totalAttempts"]?.int ?? 0
        totalKept = j["totalKept"]?.int ?? 0
        totalUndone = j["totalUndone"]?.int ?? 0
        totalCostUsd = j["totalCostUsd"]?.double ?? 0
        runs = (j["runs"]?.array ?? []).compactMap(BoardRunSummary.init)
    }
}

struct BoardDiffStat: Hashable, Sendable {
    var files: Int
    var insertions: Int
    var deletions: Int

    init(_ j: JSONValue?) {
        files = j?["files"]?.int ?? 0
        insertions = j?["insertions"]?.int ?? 0
        deletions = j?["deletions"]?.int ?? 0
    }
}

struct BoardAttemptRecord: Identifiable, Hashable, Sendable {
    var id: String
    var seq: Int
    var trackId: String
    var agent: String?
    var status: String
    var hypothesis: String?
    var metric: Double?
    var diffStat: BoardDiffStat
    var reason: String?
    var reviewSummary: String?
    var reviewPass: Bool?

    init?(_ j: JSONValue) {
        guard let id = j["id"]?.string.trimmedNonEmpty else { return nil }
        self.id = id
        seq = j["seq"]?.int ?? 0
        trackId = j["trackId"]?.string ?? ""
        agent = j["agent"]?.string.trimmedNonEmpty
        status = j["status"]?.string ?? "undone"
        hypothesis = j["hypothesis"]?.string.trimmedNonEmpty
        metric = j["metric"]?.double
        diffStat = BoardDiffStat(j["diffStat"])
        reason = j["reason"]?.string.trimmedNonEmpty
        reviewSummary = j["review"]?["summary"]?.string.trimmedNonEmpty
        reviewPass = j["review"]?["pass"]?.bool
    }
}

struct BoardNextIdea: Identifiable, Hashable, Sendable {
    var id: String
    var text: String
    var tag: String?

    init?(_ j: JSONValue) {
        guard let id = j["id"]?.string.trimmedNonEmpty, let text = j["text"]?.string.trimmedNonEmpty else { return nil }
        self.id = id
        self.text = text
        tag = j["tag"]?.string.trimmedNonEmpty
    }
}

struct BoardTrackState: Identifiable, Hashable, Sendable {
    var id: String
    var label: String
    var agent: String?
    var paneId: String?
    var branch: String?
    var state: String
    var progress: BoardToolProgress?
    var error: String?

    init?(_ j: JSONValue) {
        guard let id = j["id"]?.string.trimmedNonEmpty else { return nil }
        self.id = id
        label = j["label"]?.string.trimmedNonEmpty ?? id
        agent = j["agent"]?.string.trimmedNonEmpty
        paneId = j["paneId"]?.string.trimmedNonEmpty
        branch = j["branch"]?.string.trimmedNonEmpty
        state = j["state"]?.string ?? "queued"
        progress = BoardToolProgress(j["progress"])
        error = j["error"]?.string.trimmedNonEmpty
    }
}

struct BoardRunState: Identifiable, Hashable, Sendable {
    var id: String
    var boardId: String
    var cardId: String
    var cardTitle: String
    var status: String
    var statusReason: String?
    var verify: BoardVerifySpec?
    var baselineMetric: Double?
    var bestMetric: Double?
    var bestTrackId: String?
    var totalAttempts: Int
    var keptCount: Int
    var undoneCount: Int
    var costUsd: Double
    var tracks: [BoardTrackState]
    var nextQueue: [BoardNextIdea]
    var etag: String

    init?(_ j: JSONValue?) {
        guard let j, let id = j["id"]?.string.trimmedNonEmpty else { return nil }
        self.id = id
        boardId = j["boardId"]?.string ?? ""
        cardId = j["cardId"]?.string ?? ""
        cardTitle = j["cardTitle"]?.string ?? ""
        status = j["status"]?.string ?? "running"
        statusReason = j["statusReason"]?.string.trimmedNonEmpty
        verify = BoardVerifySpec(j["verify"])
        baselineMetric = j["baselineMetric"]?.double
        bestMetric = j["bestMetric"]?.double
        bestTrackId = j["bestTrackId"]?.string.trimmedNonEmpty
        totalAttempts = j["totalAttempts"]?.int ?? 0
        keptCount = j["keptCount"]?.int ?? 0
        undoneCount = j["undoneCount"]?.int ?? 0
        costUsd = j["costUsd"]?.double ?? 0
        tracks = (j["tracks"]?.array ?? []).compactMap(BoardTrackState.init)
        nextQueue = (j["nextQueue"]?.array ?? []).compactMap(BoardNextIdea.init)
        etag = j["etag"]?.string ?? ""
    }
}

struct BoardRunDetail: Hashable, Sendable {
    var run: BoardRunState?
    var attempts: [BoardAttemptRecord]
    var unchanged: Bool

    init(_ j: JSONValue) {
        unchanged = j["unchanged"]?.bool ?? false
        run = BoardRunState(j["run"])
        attempts = (j["attempts"]?.array ?? []).compactMap(BoardAttemptRecord.init)
    }
}

struct BoardAttemptDetail: Hashable, Sendable {
    var attempt: BoardAttemptRecord
    var diff: String
    var log: String

    init?(_ j: JSONValue) {
        guard let att = j["attempt"].flatMap(BoardAttemptRecord.init) else { return nil }
        attempt = att
        diff = j["diff"]?.string ?? ""
        log = j["log"]?.string ?? ""
    }
}

struct BoardChat: Hashable, Sendable {
    var paneId: String
    var workspace: String?
    var agent: String?
    /// herdr's live status of the pane (working, blocked, done, idle,
    /// unknown), or gone once the pane no longer exists.
    var status: String
    /// The pane's current turn title, when known.
    var title: String?
    /// Live tool-level activity (#252).
    var progress: BoardToolProgress?

    init?(_ j: JSONValue?) {
        guard let j, let pane = j["paneId"]?.string else { return nil }
        paneId = pane
        workspace = j["workspace"]?.string.trimmedNonEmpty
        agent = j["agent"]?.string.trimmedNonEmpty
        status = j["status"]?.string ?? "unknown"
        title = j["title"]?.string.trimmedNonEmpty
        progress = BoardToolProgress(j["progress"])
    }
}

/// A file on a card (docs/board.md, Attachments). It lives on the
/// computer the server runs on; the phone only shows it, fetched through
/// the backend: a thumbnail for an image, the file itself to open.
struct BoardAttachment: Identifiable, Hashable, Sendable {
    var id: String
    var name: String
    /// Where it is on the server's computer (what the card's chat opens).
    var path: String
    var isImage: Bool
    var bytes: Int
    var mime: String?

    init?(_ j: JSONValue) {
        guard let id = j["id"]?.string else { return nil }
        self.id = id
        name = j["name"]?.string ?? ""
        path = j["path"]?.string ?? ""
        isImage = j["kind"]?.string == "image"
        bytes = j["bytes"]?.int ?? 0
        mime = j["mime"]?.string.trimmedNonEmpty
    }

    /// "1.2 MB".
    var size: String { ByteCountFormatter.string(fromByteCount: Int64(bytes), countStyle: .file) }
}

struct BoardCard: Identifiable, Hashable, Sendable {
    var id: String
    var boardId: String
    var title: String
    var body: String
    var column: BoardColumn
    var order: Int
    var workspace: String?
    var workspaceFolder: String?
    var cwd: String?
    var agent: String?
    var model: String?
    /// The thinking level its agent starts on; nil = the agent's or model's own.
    var reasoningEffort: String?
    var chat: BoardChat?
    var needsYou: Bool
    var lastReply: String?
    var error: String?
    /// Oldest first; empty from a Mac whose Alma predates them.
    var attachments: [BoardAttachment]
    /// The GitHub or Gitea issue it came from or made (Board issue sync, X: @JonahFu).
    var issue: CardIssue?
    /// Its item in the board's project (Board project sync, X: @JonahFu).
    var item: CardItem?
    /// Card-level verify override.
    var verify: BoardVerifySpec?
    /// Card-level autopilot override.
    var autopilot: BoardAutopilotPolicy?
    /// Compact live/completed Autopilot summary.
    var runSummary: BoardRunSummary?

    init?(_ j: JSONValue) {
        guard let id = j["id"]?.string else { return nil }
        self.id = id
        boardId = j["boardId"]?.string ?? ""
        title = j["title"]?.string ?? ""
        body = j["body"]?.string ?? ""
        column = j["column"]?.string.flatMap(BoardColumn.init(rawValue:)) ?? .todo
        order = j["order"]?.int ?? 0
        workspace = j["workspace"]?.string.trimmedNonEmpty
        workspaceFolder = j["workspaceFolder"]?.string.trimmedNonEmpty
        cwd = j["cwd"]?.string.trimmedNonEmpty
        agent = j["agent"]?.string.trimmedNonEmpty
        model = j["model"]?.string.trimmedNonEmpty
        reasoningEffort = j["reasoningEffort"]?.string.trimmedNonEmpty
        chat = BoardChat(j["chat"])
        needsYou = j["needsYou"]?.bool ?? false
        lastReply = j["lastReply"]?.string.trimmedNonEmpty
        error = j["error"]?.string.trimmedNonEmpty
        attachments = (j["attachments"]?.array ?? []).compactMap(BoardAttachment.init)
        issue = CardIssue(j["issue"])
        item = CardItem(j["item"])
        verify = BoardVerifySpec(j["verify"])
        autopilot = BoardAutopilotPolicy(j["autopilot"])
        runSummary = BoardRunSummary(j["runSummary"])
    }

    /// What its chat is doing, as the card shows it.
    var chatState: BoardChatState {
        guard let chat else { return .none }
        if chat.status == "gone" { return .closed }
        if needsYou || chat.status == "blocked" { return .waiting }
        switch chat.status {
        case "working": return .working
        case "done", "idle": return .stopped
        default: return .none
        }
    }
}

enum BoardChatState: Sendable {
    case none, working, waiting, stopped, closed

    var label: String? {
        switch self {
        case .none: nil
        case .working: String(localized: "Working")
        case .waiting: String(localized: "Waits on you", comment: "A board card's chat waits on a prompt")
        case .stopped: String(localized: "Stopped")
        case .closed: String(localized: "Chat closed", comment: "A board card's herdr chat no longer exists")
        }
    }
}

extension Optional where Wrapped == String {
    /// Nil for nil and for "" (the Mac sends null, a form sends "").
    var trimmedNonEmpty: String? {
        guard let s = self?.trimmingCharacters(in: .whitespacesAndNewlines), !s.isEmpty else { return nil }
        return s
    }
}

/// Model validation and inheritance for boards and cards (matching
/// `server-go/internal/board/board.go`'s `modelOf` and `CardModel`).
enum BoardModelRules {
    /// Matches server `modelMax = 100`.
    static let maxLength = 100

    /// Whether `raw` is a single model identifier accepted by the board API
    /// (trimmed non-empty, <= 100 UTF-16 units, no leading `-`, no whitespace/controls).
    static func validModel(_ raw: String) -> Bool {
        let s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return !s.isEmpty && s.utf16.count <= maxLength && !s.hasPrefix("-") && !s.unicodeScalars.contains {
            CharacterSet.whitespacesAndNewlines.contains($0) || CharacterSet.controlCharacters.contains($0)
        }
    }

    /// Which agent's models to fetch for a card (`""` = computer's default coding agent).
    static func effectiveAgent(card: String?, board: String?) -> String {
        card.trimmedNonEmpty ?? board.trimmedNonEmpty ?? ""
    }

    /// Whether a card uses the board's agent (so leaving model blank inherits `board.model`).
    static func inheritsBoard(cardAgent: String?, boardAgent: String?) -> Bool {
        guard let ca = cardAgent.trimmedNonEmpty else { return true }
        return ca == boardAgent.trimmedNonEmpty
    }

    /// The model a card inherits when its own model is unset: the board's
    /// model while the card runs the board's agent, else nil.
    static func inheritedModel(cardAgent: String?, board: Board?) -> String? {
        guard let board, inheritsBoard(cardAgent: cardAgent, boardAgent: board.agent) else { return nil }
        return board.model
    }

    /// The folder a form's agent would start in: the place it names, else its
    /// board's. "" when that isn't known. One inside WSL has the distro's
    /// agents and models, not Windows' (Discord: jym, krin).
    static func folder(workspace: String, folder: String, board: Board?, in snapshot: HerdrSnapshot?) -> String {
        var place = Optional(workspace).trimmedNonEmpty ?? Optional(folder).trimmedNonEmpty
        if place == nil, let board { place = Optional(Self.place(board.workspace, board.workspaceFolder)).trimmedNonEmpty ?? board.cwd.trimmedNonEmpty }
        guard let place else { return "" }
        let (name, kept) = split(placeNow(place, in: snapshot))
        if let snapshot, let ws = snapshot.workspaces.first(where: { ($0.label == name || $0.id == name) && (kept.isEmpty || $0.folder == kept) }) {
            return AgentsModel.modelsFolder(snapshot.workspaceFolder(for: ws)) ?? ""
        }
        return AgentsModel.modelsFolder(kept.isEmpty ? name : kept) ?? ""
    }

    // Two workspaces can share a name, so a form keeps the one picked as its
    // name with the folder it has, on a second line.

    static func place(_ workspace: String?, _ folder: String?) -> String {
        guard let workspace = workspace.trimmedNonEmpty else { return "" }
        guard let folder = folder.trimmedNonEmpty else { return workspace }
        return workspace + "\n" + folder
    }

    static func split(_ place: String) -> (workspace: String, folder: String) {
        guard let cut = place.firstIndex(of: "\n") else { return (place, "") }
        return (String(place[..<cut]), String(place[place.index(after: cut)...]))
    }

    /// The place as the list has it: a workspace set by its name alone, or
    /// its id, is the open one it names.
    static func placeNow(_ place: String, in snapshot: HerdrSnapshot?) -> String {
        guard let snapshot, !place.isEmpty, !place.contains("\n") else { return place }
        if let at = snapshot.workspaces.first(where: { $0.id == place }) { return Self.place(at.label, at.folder) }
        let named = Set(snapshot.workspaces.filter { $0.label == place }.map { Self.place($0.label, $0.folder) })
        return named.count == 1 ? named.first! : place // more: which one isn't known
    }

    struct PlaceChoice: Hashable, Identifiable {
        var title: String
        var id: String
    }

    /// The computer's workspaces to pick from; those that share a name say
    /// their folder too.
    static func places(in snapshot: HerdrSnapshot?) -> [PlaceChoice] {
        var seen = Set<String>()
        let all = (snapshot?.workspaces ?? []).filter { !$0.label.isEmpty && seen.insert(place($0.label, $0.folder)).inserted }
        let names = Dictionary(grouping: all, by: \.label)
        return all.map { ws in
            let short = names[ws.label]!.count > 1 ? ws.shortFolder : nil
            return PlaceChoice(title: short.map { "\(ws.label) · \($0)" } ?? ws.label, id: place(ws.label, ws.folder))
        }
    }

    /// What a request says for a place: "" clears it.
    static func fields(_ place: String) -> [String: JSONValue] {
        let (name, folder) = split(place)
        var f: [String: JSONValue] = ["workspace": .string(name)]
        if !folder.isEmpty { f["workspaceFolder"] = .string(folder) }
        return f
    }

    /// Summary shown on the form's Model row.
    static func displayName(model: String, inheritedModel: String?, inheritLabel: String, catalog: AgentLaunch?) -> String {
        if let m = Optional(model).trimmedNonEmpty {
            return catalog?.name(of: m) ?? m
        }
        if let inh = inheritedModel.trimmedNonEmpty {
            return "\(inheritLabel) · \(catalog?.name(of: inh) ?? inh)"
        }
        return inheritLabel
    }

    /// Title of the default (unset) row inside the model picker.
    static func defaultRowLabel(inheritedModel: String?, inheritLabel: String, catalog: AgentLaunch?) -> String {
        if let inh = inheritedModel.trimmedNonEmpty {
            return "\(inheritLabel) · \(catalog?.name(of: inh) ?? inh)"
        }
        if let cur = catalog?.current?.model?.trimmingCharacters(in: .whitespacesAndNewlines), !cur.isEmpty {
            return "\(inheritLabel) · \(catalog?.name(of: cur) ?? cur)"
        }
        return inheritLabel
    }
}

/// What the Mac's Alma adds under a card's task when it starts the card's
/// chat or sends it more work: which board and column the chat is on, the
/// cards beside it and the `alma board` commands. The agent reads it; the
/// person sees their own words, the rest folded under the bubble.
enum BoardContext {
    static let marker = "\n\n---\n[Board context]"

    /// The text before the marker, and what follows it (nil when there's none).
    static func split(_ text: String) -> (text: String, context: String?) {
        guard let r = text.range(of: marker) else { return (text, nil) }
        let context = text[r.upperBound...].trimmingCharacters(in: .whitespacesAndNewlines)
        return (String(text[..<r.lowerBound]), context.isEmpty ? nil : context)
    }
}

/// A chat started from a card: the card and its board.
struct PaneBoard: Hashable, Sendable {
    let card: BoardCard
    let board: Board
}

/// What Sync from Agents did (`POST /api/boards/:id/gather`, X: @Orz_C).
struct BoardGather: Sendable {
    let board: Board?
    /// Cards new on the board.
    let added: Int
    /// The cards handed to the chat that words them.
    let cards: [String]
    /// That chat.
    let paneId: String?
    /// Why that chat couldn't be sent; the cards still came.
    let error: String?
}

/// The Mac's answer when a board call fails: `{ error: { code, message } }`.
struct BoardError: Error, LocalizedError, Sendable {
    let status: Int
    let code: String?
    let message: String
    var errorDescription: String? { message }

    /// A Mac on an older Alma has no boards at all.
    var unsupported: Bool { status == 404 && code == nil }
}

/// The REST calls of docs/board.md.
struct BoardAPI: Sendable {
    let backend: any Backend

    private func call(_ method: String, _ path: String, _ body: JSONValue? = nil) async throws -> JSONValue {
        let r = try await backend.request(method, path, headers: body == nil ? [:] : ["content-type": "application/json"], body: body?.encoded())
        let json = r.json
        guard r.isOK else {
            let err = json?["error"]
            let message = err?["message"]?.string ?? err?.string ?? "HTTP \(r.status)"
            throw BoardError(status: r.status, code: err?["code"]?.string, message: message)
        }
        return json ?? .object([:])
    }

    private static func id(_ s: String) -> String { s.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed.subtracting(CharacterSet(charactersIn: "/"))) ?? s }

    func boards() async throws -> [Board] {
        let j = try await call("GET", "/api/boards")
        guard let list = j["boards"]?.array else { throw BoardError(status: 404, code: nil, message: "no boards") }
        return list.compactMap(Board.init)
    }

    func board(_ id: String) async throws -> (Board, [BoardCard]) {
        let j = try await call("GET", "/api/boards/\(Self.id(id))")
        guard let board = j["board"].flatMap(Board.init) else { throw BoardError(status: 404, code: "not_found", message: String(localized: "This board is gone.")) }
        return (board, (j["cards"]?.array ?? []).compactMap(BoardCard.init))
    }

    func createBoard(_ fields: JSONValue) async throws -> Board {
        let j = try await call("POST", "/api/boards", fields)
        guard let b = j["board"].flatMap(Board.init) else { throw BoardError(status: 500, code: nil, message: "no board") }
        return b
    }

    func updateBoard(_ id: String, _ fields: JSONValue) async throws -> Board? {
        try await call("PATCH", "/api/boards/\(Self.id(id))", fields)["board"].flatMap(Board.init)
    }

    func deleteBoard(_ id: String) async throws {
        _ = try await call("DELETE", "/api/boards/\(Self.id(id))")
    }

    /// The new card, and why it couldn't start when it was added into In progress.
    func addCard(board: String, _ fields: JSONValue) async throws -> (BoardCard?, String?) {
        let j = try await call("POST", "/api/boards/\(Self.id(board))/cards", fields)
        return (j["card"].flatMap(BoardCard.init), Self.message(j["error"]))
    }

    /// The card as the Mac left it, and why it couldn't start, when it
    /// was moved into In progress and didn't.
    func updateCard(_ id: String, _ fields: JSONValue) async throws -> (BoardCard?, String?) {
        let j = try await call("PATCH", "/api/boards/cards/\(Self.id(id))", fields)
        return (j["card"].flatMap(BoardCard.init), Self.message(j["error"]))
    }

    /// Where a card's file is fetched: the file, or a JPEG of an image whose
    /// long side is at most `thumb` (256, 512 or 1024).
    static func attachmentPath(card: String, _ attachment: String, thumb: Int? = nil) -> String {
        "/api/boards/cards/\(id(card))/attachments/\(id(attachment))" + (thumb.map { "?thumb=\($0)" } ?? "")
    }

    func deleteCard(_ id: String) async throws {
        _ = try await call("DELETE", "/api/boards/cards/\(Self.id(id))")
    }

    /// Starts it now. An error beside the card: it couldn't start and is back in To do.
    func run(_ id: String) async throws -> (BoardCard?, String?) {
        let j = try await call("POST", "/api/boards/cards/\(Self.id(id))/run", .object([:]))
        return (j["card"].flatMap(BoardCard.init), Self.message(j["error"]))
    }

    /// Sends its chat a follow-up; the card goes back to In progress.
    func send(_ id: String, text: String) async throws -> (BoardCard?, String?) {
        let j = try await call("POST", "/api/boards/cards/\(Self.id(id))/send", ["text": .string(text)])
        return (j["card"].flatMap(BoardCard.init), Self.message(j["error"]))
    }

    // Board issue sync (X: @JonahFu)
    /// Syncs the board's issues now (a refresh): the board as it is after,
    /// with `issuesError` when the CLI failed.
    func syncIssues(board: String) async throws -> Board? {
        try await call("POST", "/api/boards/\(Self.id(board))/issues/sync", .object([:]))["board"].flatMap(Board.init)
    }

    /// Opens an issue for the card in its board's repo: the card, now with its `issue`.
    func createIssue(card: String) async throws -> BoardCard? {
        try await call("POST", "/api/boards/cards/\(Self.id(card))/issue", .object([:]))["card"].flatMap(BoardCard.init)
    }

    // Board project sync (X: @JonahFu)
    /// The models `agent` (empty = the computer's default coding agent) can
    /// start on here, in `cwd` where it is known (`GET /api/herdr/models?agent=`).
    func models(agent: String, cwd: String = "") async throws -> AgentLaunch {
        var c = URLComponents()
        c.path = "/api/herdr/models"
        c.queryItems = [URLQueryItem(name: "agent", value: agent)] + (cwd.isEmpty ? [] : [URLQueryItem(name: "cwd", value: cwd)])
        // A "+" in a folder's name would read as a space.
        c.percentEncodedQuery = c.percentEncodedQuery?.replacingOccurrences(of: "+", with: "%2B")
        let j = try await call("GET", c.string ?? "/api/herdr/models")
        return AgentLaunch(j)
    }

    /// The projects of the board's repo owner it can sync with.
    func projects(board: String) async throws -> [BoardProject] {
        try await call("GET", "/api/boards/\(Self.id(board))/projects")["projects"]?.array?.compactMap(BoardProject.init) ?? []
    }

    /// Syncs the board with its project now: the board as it is after,
    /// with `projectSyncError` when that failed.
    func syncProject(board: String) async throws -> Board? {
        try await call("POST", "/api/boards/\(Self.id(board))/project/sync", .object([:]))["board"].flatMap(Board.init)
    }

    // Sync from Agents (X: @Orz_C)
    /// Every agent chat no card holds becomes a card on the board, and a
    /// chat is sent to word them: the board after, and why that chat
    /// couldn't be sent (the cards still came).
    func gather(board: String) async throws -> BoardGather {
        let j = try await call("POST", "/api/boards/\(Self.id(board))/gather", .object([:]))
        return BoardGather(board: j["board"].flatMap(Board.init),
                           added: j["added"]?.int ?? 0,
                           cards: j["cards"]?.array?.compactMap(\.string) ?? [],
                           paneId: j["paneId"]?.string,
                           error: Self.message(j["error"]))
    }

    /// Puts the card in its board's project: the card, now with its `item`.
    func addToProject(card: String) async throws -> BoardCard? {
        try await call("POST", "/api/boards/cards/\(Self.id(card))/item", .object([:]))["card"].flatMap(BoardCard.init)
    }

    /// The card whose chat is this pane, and its board; nil when the pane
    /// isn't a card's, or the Mac's Alma predates the lookup.
    func byPane(_ pane: String) async throws -> PaneBoard? {
        let j: JSONValue
        do {
            j = try await call("GET", "/api/boards/by-pane/\(Self.id(pane))")
        } catch let e as BoardError where e.status == 404 {
            return nil
        }
        guard let card = j["card"].flatMap(BoardCard.init), let board = j["board"].flatMap(Board.init) else { return nil }
        return PaneBoard(card: card, board: board)
    }

    // MARK: Autopilot Runs

    func boardRuns(board: String) async throws -> BoardRunsOverview {
        BoardRunsOverview(try await call("GET", "/api/boards/\(Self.id(board))/runs"))
    }

    func cardRun(card: String, etag: String? = nil, limit: Int = 200) async throws -> BoardRunDetail {
        var path = "/api/boards/cards/\(Self.id(card))/run?limit=\(limit)"
        if let etag, !etag.isEmpty, let enc = etag.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) {
            path += "&etag=\(enc)"
        }
        return BoardRunDetail(try await call("GET", path))
    }

    func startRun(card: String, body: JSONValue = .object([:])) async throws {
        _ = try await call("POST", "/api/boards/cards/\(Self.id(card))/run/start", body)
    }

    func pauseRun(card: String, resume: Bool) async throws {
        _ = try await call("POST", "/api/boards/cards/\(Self.id(card))/run/pause", .object(["resume": .bool(resume)]))
    }

    func stopRun(card: String) async throws {
        _ = try await call("POST", "/api/boards/cards/\(Self.id(card))/run/stop", .object([:]))
    }

    func checkRun(card: String, trackId: String? = nil) async throws {
        var o: [String: JSONValue] = [:]
        if let trackId, !trackId.isEmpty { o["trackId"] = .string(trackId) }
        _ = try await call("POST", "/api/boards/cards/\(Self.id(card))/run/check", .object(o))
    }

    func queueIdea(card: String, text: String? = nil, removeId: String? = nil) async throws {
        var o: [String: JSONValue] = [:]
        if let removeId { o["removeId"] = .string(removeId) }
        if let text { o["text"] = .string(text); o["source"] = .string("user") }
        _ = try await call("POST", "/api/boards/cards/\(Self.id(card))/run/queue", .object(o))
    }

    func attemptDetail(card: String, attemptId: String) async throws -> BoardAttemptDetail? {
        BoardAttemptDetail(try await call("GET", "/api/boards/cards/\(Self.id(card))/run/attempts/\(Self.id(attemptId))"))
    }

    func landRun(card: String, trackId: String?, strategy: String, markDone: Bool) async throws -> String {
        var o: [String: JSONValue] = ["strategy": .string(strategy), "markDone": .bool(markDone), "cleanOthers": .bool(true)]
        if let trackId, !trackId.isEmpty { o["trackId"] = .string(trackId) }
        let j = try await call("POST", "/api/boards/cards/\(Self.id(card))/run/land", .object(o))
        return j["result"]?.string ?? j["branch"]?.string ?? "ok"
    }

    private static func message(_ e: JSONValue?) -> String? {
        guard let e, !e.isNull else { return nil }
        return e["message"]?.string ?? e.string ?? e["code"]?.string
    }
}
