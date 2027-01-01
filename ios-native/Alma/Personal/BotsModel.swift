// Live multi-bot, room, group-membership, and speaking-bot state kept in sync
// with the Mac over /ws/threads events (`bot_state_changed`, `room_state_changed`,
// `thread_generating`).

import Foundation
import Observation

@MainActor
@Observable
final class BotsModel {
    private(set) var bots: [BotProfile] = []
    /// Whether `bots` stand in an order a person gave them, on any device;
    /// nil from a computer whose Alma predates that, which can't keep one.
    private(set) var arranged: Bool?
    /// An order on its way to the computer: a list read meanwhile may still
    /// be the old one.
    @ObservationIgnored private var ordering: [String]?
    private(set) var templates: [BotTemplate] = []
    private(set) var proposals: [BotProposal] = []
    private(set) var rooms: [BotRoom] = []
    private(set) var groupTargets: [GroupTarget] = []
    private(set) var groupMemberships: [BotGroupMembership] = []
    private(set) var channelBindings: [BotChannelBinding] = []
    private(set) var speakingByThread: [String: BotAuthorMeta] = [:]
    /// Each room's members thinking now, as the newest room_state_changed
    /// said, and when: they light up at once, and a refresh that began
    /// before it cannot put back an older set.
    private(set) var thinkingByRoom: [String: [String]] = [:]
    private var thinkingAt: [String: Date] = [:]
    private(set) var supported = true
    private(set) var loaded = false
    private(set) var lastError: String?
    /// Why the bots or the rooms themselves could not be read, for their page
    /// to say: with nothing said, a read that fails looks like having none.
    private(set) var listError: String?

    @ObservationIgnored private var reloadTask: Task<Void, Never>?
    /// Asked for again while a read was under way: one more follows it.
    @ObservationIgnored private var reloadAgain = false
    /// `reloadTask` only waits to try a failed read again.
    @ObservationIgnored private var reloadWaiting = false
    @ObservationIgnored private var reloadAPI: AlmaAPI?
    /// Grows as the phone turns to another Mac: a read begun before it
    /// belongs to the last one.
    @ObservationIgnored private var generation = 0

    /// Where the bots and rooms are kept between launches.
    @ObservationIgnored var cache: ThreadCache?
    @ObservationIgnored private var saved: JSONValue?
    /// The waits before a failed read is tried again; then the next event,
    /// or coming back to the app, asks.
    @ObservationIgnored var retryDelays: [Duration] = [.seconds(1), .seconds(3), .seconds(10), .seconds(30)]

    var pendingProposals: [BotProposal] {
        proposals.filter { $0.status == "pending" }
    }

    #if DEBUG
    /// Bots with no Mac behind them (ALMA_DEV_SCREEN=bots); a delete
    /// drops the row here instead of asking the server.
    private(set) var devSeeded = false
    func devSeed(_ bots: [BotProfile], rooms: [BotRoom] = [], arranged: Bool? = nil) {
        self.bots = bots
        self.arranged = arranged
        self.rooms = rooms
        devSeeded = true
        loaded = true
    }
    func devDelete(_ id: String) { bots.removeAll { $0.id == id } }
    #endif

    func room(for threadId: String) -> BotRoom? {
        rooms.first { $0.threadId == threadId }
    }

    func bot(for id: String) -> BotProfile? {
        bots.first { $0.id == id || $0.slug == id }
    }

    /// The picture chosen for Alma herself, nil while she has her own face.
    var defaultPicture: String? {
        guard let bot = bots.first(where: { $0.isDefault && $0.enabled }) else { return nil }
        let id = BotAvatarSpec.resolve(avatar: bot.avatar, seed: bot.slug).picture
        return id.isEmpty ? nil : id
    }

    func memberships(for botId: String) -> [BotGroupMembership] {
        groupMemberships.filter { $0.botId == botId }
    }

    func speakingBot(for threadId: String) -> BotAuthorMeta? {
        speakingByThread[threadId]
    }

    /// The bot chat this thread is, if it is one: a room, or a bot's own 1:1.
    /// Those read as a messenger (BotIMStream), not as an agent's work log.
    func imKind(for threadId: String) -> BotIMKind? {
        if rooms.contains(where: { $0.threadId == threadId }) { return .room }
        return dmBot(for: threadId) == nil ? nil : .dm
    }

    /// The bot whose own 1:1 chat this thread is. The default bot's is Alma's
    /// own conversation, not a bot DM.
    func dmBot(for threadId: String) -> BotProfile? {
        bots.first { !$0.isDefault && $0.dmThreadId == threadId }
    }

    /// Who in a room is thinking now, longest first: what the newest
    /// room_state_changed said, else the room as last read, else the one bot
    /// a Mac from before concurrent rooms says is speaking. Members only,
    /// each once.
    func thinkingBots(in threadId: String) -> [BotAuthorMeta] {
        guard let room = room(for: threadId) else { return [] }
        let ids = thinkingByRoom[threadId] ?? room.thinkingBotIds
            ?? speakingByThread[threadId].map { [$0.botId] } ?? []
        var seen: Set<String> = []
        return ids.compactMap { id in
            guard seen.insert(id).inserted else { return nil }
            return room.members.first { $0.botId == id || $0.slug == id }?.author
        }
    }

    /// A room's change, as the Mac sends it: who is thinking comes with it.
    func handleRoomChanged(_ data: JSONValue) {
        guard let id = data["threadId"]?.string, !id.isEmpty,
              let list = data["thinkingBotIds"]?.array else { return }
        let ids = list.compactMap(\.string).filter { !$0.isEmpty }
        if thinkingByRoom[id] != ids { thinkingByRoom[id] = ids }
        thinkingAt[id] = Date()
    }

    func handleThreadGenerating(threadId: String, isGenerating: Bool, data: JSONValue) {
        // Written only on a change: every chat's start and stop comes
        // through here, and a write, even of nothing, re-runs each view that
        // read the map (the chat list's bot cards among them).
        if !isGenerating {
            if speakingByThread[threadId] != nil { speakingByThread.removeValue(forKey: threadId) }
            // A room stops generating when none of its members thinks.
            if room(for: threadId) != nil {
                if thinkingByRoom[threadId] != [] { thinkingByRoom[threadId] = [] }
                thinkingAt[threadId] = Date()
            }
            return
        }
        if let author = BotAuthorMeta(data["botAuthor"]) {
            if speakingByThread[threadId] != author { speakingByThread[threadId] = author }
        } else if let botId = data["botId"]?.string, !botId.isEmpty {
            let name = data["botName"]?.string ?? bot(for: botId)?.name ?? botId
            let slug = data["botSlug"]?.string ?? bot(for: botId)?.slug ?? botId
            let existing = bot(for: botId)
            let author = BotAuthorMeta(
                .object([
                    "botId": .string(botId),
                    "slug": .string(slug),
                    "name": .string(name),
                    "avatar": .string(existing?.avatar ?? ""),
                    "color": .string(existing?.color ?? ""),
                ])
            )
            if speakingByThread[threadId] != author { speakingByThread[threadId] = author }
        }
    }

    /// Reads the bots and rooms again. Asked for while a read is under way,
    /// one more follows it: a room at work sends an event every few hundred
    /// milliseconds, and starting over at each left a slow link without the
    /// lists for as long as the room talked. `restart` is for a link that is
    /// new, where the read under way may never be answered.
    func scheduleRefresh(_ api: AlmaAPI?, restart: Bool = false) {
        guard let api else { return }
        if reloadTask != nil, !restart, !reloadWaiting, reloadAPI === api {
            reloadAgain = true
            return
        }
        reloadTask?.cancel()
        reloadAPI = api
        reloadAgain = false
        reloadWaiting = false
        reloadTask = Task { [weak self] in
            var failures = 0
            while let self, !Task.isCancelled {
                self.reloadAgain = false
                let read = await self.refresh(api)
                guard !Task.isCancelled else { return }
                if read {
                    failures = 0
                    if self.reloadAgain { continue }
                } else if failures < self.retryDelays.count {
                    self.reloadWaiting = true
                    try? await Task.sleep(for: self.retryDelays[failures])
                    guard !Task.isCancelled else { return }
                    self.reloadWaiting = false
                    failures += 1
                    continue
                }
                self.reloadTask = nil
                self.reloadAPI = nil
                return
            }
        }
    }

    /// Whether everything was read. The bots, the rooms and the chat apps'
    /// groups are three requests, and one that fails leaves the other two
    /// standing: together, a failed list of groups kept every bot and room
    /// off the chat list, and their chats fell into the projects under it
    /// (Discord: Elon#24).
    @discardableResult
    func refresh(_ api: AlmaAPI?) async -> Bool {
        guard let api else { return false }
        let started = Date(), generation = generation
        async let roomsReq = api.rooms()
        async let groupsReq = api.groupTargets()
        var failure: Error?, listFailure: Error?
        do {
            let overview = try await api.botsOverview()
            // Their page shows the bots at once; only the chat list waits
            // for the rooms too (`loaded`), or a room's chat would be
            // anybody's for that long.
            if let overview, generation == self.generation, !Task.isCancelled {
                supported = true
                bots = ordering.map { BotsSidebar.inOrder(overview.bots, $0) } ?? overview.bots
                if ordering == nil, arranged != overview.arranged { arranged = overview.arranged }
                templates = overview.templates
                proposals = overview.proposals
            }
            let fetchedRooms: (rooms: [BotRoom], raw: JSONValue)?
            do { fetchedRooms = try await roomsReq } catch { fetchedRooms = nil; failure = error; listFailure = error }
            guard generation == self.generation, !Task.isCancelled else { return false }
            guard let overview else {
                lastError = nil
                say(String(localized: "Alma on this computer doesn't answer for bots right now. Restart Alma there; if that doesn't help, install its latest version again."))
                // An Alma from before bots, unless it had some before: then
                // the part that answers for them isn't running, and what the
                // phone has is all there is of whose chats are whose.
                if bots.isEmpty {
                    supported = false
                    loaded = true
                    keep(nil)
                }
                return true
            }
            if let fetchedRooms {
                rooms = fetchedRooms.rooms
                // The rooms as read are newer than an event they began after.
                for (id, at) in thinkingAt where at < started {
                    thinkingAt.removeValue(forKey: id)
                    thinkingByRoom.removeValue(forKey: id)
                }
                keep((overview.raw, fetchedRooms.raw, overview.arranged))
            }
            loaded = true
        } catch {
            failure = error
            listFailure = error
            // The rooms stand on their own too.
            if let fetched = try? await roomsReq, generation == self.generation, !Task.isCancelled { rooms = fetched.rooms }
        }
        do {
            let fetchedGroups = try await groupsReq
            guard generation == self.generation, !Task.isCancelled else { return false }
            groupTargets = fetchedGroups.targets
            groupMemberships = fetchedGroups.memberships
            channelBindings = fetchedGroups.bindings
        } catch {
            failure = failure ?? error
        }
        guard generation == self.generation, !Task.isCancelled else { return false }
        lastError = failure?.localizedDescription
        say(listFailure?.localizedDescription)
        return failure == nil
    }

    /// Puts the bots in the order given, on every device: here at once, and
    /// as they were if the computer can't keep it, which `failed` hears of.
    /// No ids: the order they were made in.
    func order(_ ids: [String], _ api: AlmaAPI?, failed: @escaping (String) -> Void) {
        let before = (bots, arranged), generation = generation
        if !ids.isEmpty { bots = BotsSidebar.inOrder(bots, ids) }
        arranged = !ids.isEmpty
        guard let api else { return }
        ordering = ids
        Task {
            var failure: Error?
            do { try await api.orderBots(ids) } catch { failure = error }
            // Another drag has its own order under way.
            guard generation == self.generation, ordering == ids else { return }
            ordering = nil
            if let failure {
                (bots, arranged) = before
                failed(failure.localizedDescription)
            }
            scheduleRefresh(api)
        }
    }

    /// Each reason once in the connection log: a read that fails is tried
    /// again and again.
    private func say(_ reason: String?) {
        guard listError != reason else { return }
        listError = reason
        if let reason { Log.app.error("bots and rooms not read: \(reason)") }
    }

    // MARK: The phone's copy

    /// The bots and rooms as they were last time, until the Mac answers:
    /// the chat list has a copy of its own, and without this one the bots'
    /// and rooms' chats were in it as anybody's, under their project, for
    /// as long as the Mac took, or was away.
    func restore(_ copy: JSONValue?) {
        guard !loaded, let copy, let list = copy["bots"]?.array else { return }
        saved = copy
        bots = list.compactMap(BotProfile.init)
        rooms = (copy["rooms"]?.array ?? []).compactMap(BotRoom.init)
        arranged = copy["arranged"]?.bool
        supported = true
        loaded = true
    }

    private func keep(_ read: (bots: JSONValue, rooms: JSONValue, arranged: Bool?)?) {
        let copy = read.map { read in
            var o: [String: JSONValue] = ["bots": read.bots, "rooms": .array((read.rooms.array ?? []).map { room in
                // Who was thinking then says nothing about later.
                guard var o = room.object else { return room }
                o["runtime"] = nil
                return .object(o)
            })]
            if let arranged = read.arranged { o["arranged"] = .bool(arranged) }
            return JSONValue.object(o)
        }
        guard copy != saved || copy == nil else { return }
        saved = copy
        cache?.save(bots: copy)
    }

    func clear() {
        generation += 1
        reloadTask?.cancel()
        reloadTask = nil
        reloadAPI = nil
        reloadAgain = false
        reloadWaiting = false
        cache = nil
        saved = nil
        supported = true
        bots = []
        arranged = nil
        ordering = nil
        templates = []
        proposals = []
        rooms = []
        groupTargets = []
        groupMemberships = []
        channelBindings = []
        speakingByThread = [:]
        thinkingByRoom = [:]
        thinkingAt = [:]
        loaded = false
        lastError = nil
        listError = nil
    }
}

/// One bot's routines and memory, for its page. A Mac whose Alma predates
/// them answers 404, and the page leaves those sections out.
@MainActor
@Observable
final class BotPageModel {
    let botId: String
    /// The default bot's "Text you first" is the personal agent's rule.
    let isDefault: Bool
    /// "Text you first"; nil leaves the switch out (a Mac that predates it).
    private(set) var proactive: Bool?
    private(set) var routines: [Routine] = []
    private(set) var routinesLoaded = false
    private(set) var routinesSupported = true
    private(set) var memory: BotMemory?
    private(set) var memorySupported = true
    private(set) var hits: [BotMemoryHit] = []
    /// The query `hits` answer (nil before the first search).
    private(set) var searched: String?
    var error: String?
    /// The routine form (an existing routine, or a new one) and the delete
    /// question, shown by BotRoutinePresentations.
    var editing: Routine?
    var creating = false
    var pendingDelete: Routine?

    init(botId: String, isDefault: Bool = false, proactive: Bool? = nil) {
        self.botId = botId
        self.isDefault = isDefault
        self.proactive = proactive
    }

    static func sorted(_ list: [Routine]) -> [Routine] {
        list.sorted { a, b in
            if a.enabled != b.enabled { return a.enabled }
            return RoutineSchedule.sortKey(a) < RoutineSchedule.sortKey(b)
        }
    }

    func load(_ api: AlmaAPI?) async {
        #if DEBUG
        if devSeeded { return }
        #endif
        async let r: Void = loadRoutines(api)
        async let m: Void = loadMemory(api)
        async let p: Void = loadProactive(api)
        _ = await (r, m, p)
    }

    /// The default bot reads it from the personal agent's rules; the others
    /// came with their profile.
    func loadProactive(_ api: AlmaAPI?) async {
        guard isDefault, let api else { return }
        if let o = try? await api.personalOverview() { proactive = o.rules.proactive }
    }

    /// Turns "Text you first" on or off. The Mac adds or removes the bot's
    /// check-in routine with it, so the routines are read again.
    func setProactive(_ on: Bool, api: AlmaAPI?) async {
        let before = proactive
        proactive = on
        #if DEBUG
        if devSeeded {
            routines.removeAll { $0.botCheckIn }
            if on, let r = Self.devCheckIn(botId) { routines = Self.sorted(routines + [r]) }
            return
        }
        #endif
        guard let api else { return }
        do {
            if isDefault {
                proactive = try await api.updatePersonalRules(["proactive": .bool(on)]).rules.proactive
            } else {
                proactive = try await api.updateBot(botId, body: ["proactive": .bool(on)]).proactive ?? on
            }
        } catch {
            proactive = before
            Haptics.notify(.error)
            return
        }
        await loadRoutines(api)
    }

    func loadRoutines(_ api: AlmaAPI?) async {
        guard let api else { return }
        do {
            if let list = try await api.botRoutines(botId) {
                routines = Self.sorted(list)
                routinesSupported = true
            } else {
                routinesSupported = false
            }
        } catch {
            if error.isCancellation { return }
            self.error = error.localizedDescription
        }
        routinesLoaded = true
    }

    func loadMemory(_ api: AlmaAPI?) async {
        guard let api else { return }
        do {
            if let m = try await api.botMemory(botId) {
                memory = m
                memorySupported = true
            } else {
                memorySupported = false
            }
        } catch {
            if error.isCancellation { return }
            self.error = error.localizedDescription
        }
    }

    func set(_ r: Routine, enabled: Bool, api: AlmaAPI?) async {
        guard let i = routines.firstIndex(where: { $0.id == r.id }) else { return }
        routines[i].enabled = enabled
        #if DEBUG
        if devSeeded { return }
        #endif
        guard let api else { return }
        do {
            if let fresh = try await api.setRoutine(r.id, enabled: enabled), let j = routines.firstIndex(where: { $0.id == r.id }) {
                routines[j] = fresh
            }
        } catch {
            // The Mac said no: put the switch back.
            if let j = routines.firstIndex(where: { $0.id == r.id }) { routines[j].enabled = !enabled }
            Haptics.notify(.error)
        }
    }

    func delete(_ r: Routine, api: AlmaAPI?) async {
        let before = routines
        routines.removeAll { $0.id == r.id }
        // Without its check-in routine the bot no longer texts first.
        if r.botCheckIn { proactive = false }
        #if DEBUG
        if devSeeded { return }
        #endif
        guard let api else { return }
        do { try await api.deleteRoutine(r.id) } catch {
            routines = before
            if r.botCheckIn { proactive = true }
            self.error = error.localizedDescription
        }
    }

    /// Creates the routine, or saves `editing` with the form's values.
    func save(_ draft: BotRoutineDraft, editing: Routine?, api: AlmaAPI?) async throws {
        #if DEBUG
        if devSeeded {
            var r = draft.asRoutine(id: editing?.id ?? "dev-\(routines.count)")
            r.enabled = editing?.enabled ?? true
            routines = Self.sorted(routines.filter { $0.id != r.id } + [r])
            return
        }
        #endif
        guard let api else { throw APIError(status: 0, message: String(localized: "Not connected")) }
        if let editing {
            _ = try await api.updateRoutine(editing.id, patch: draft.patchBody(botId: botId, original: editing))
        } else {
            _ = try await api.createRoutine(draft.createBody(botId: botId))
        }
        await loadRoutines(api)
    }

    func runNow(_ r: Routine, api: AlmaAPI?) async {
        #if DEBUG
        if devSeeded { return }
        #endif
        guard let api else { return }
        do {
            try await api.runRoutineNow(r.id)
            Haptics.notify(.success)
        } catch {
            self.error = error.localizedDescription
            Haptics.notify(.error)
        }
        await loadRoutines(api)
    }

    func saveMemory(_ content: String, api: AlmaAPI?) async throws {
        #if DEBUG
        if devSeeded { memory?.memory = content; return }
        #endif
        guard let api else { throw APIError(status: 0, message: String(localized: "Not connected")) }
        memory = try await api.saveBotMemory(botId, content: content)
    }

    func note(_ date: String, api: AlmaAPI?) async throws -> String {
        #if DEBUG
        if devSeeded { return Self.devNote }
        #endif
        guard let api else { return "" }
        return try await api.botMemoryNote(botId, date: date)
    }

    /// Searches the bot's memory; an empty query clears the results.
    func search(_ query: String, api: AlmaAPI?) async {
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !q.isEmpty else { hits = []; searched = nil; return }
        #if DEBUG
        if devSeeded {
            let lines = (memory?.memory ?? "").split(separator: "\n").enumerated()
            hits = lines.filter { $0.element.localizedCaseInsensitiveContains(q) }.map {
                BotMemoryHit(.object(["source": "file", "path": "/x/MEMORY.md", "line": .number(Double($0.offset + 1)), "text": .string(String($0.element))]), index: $0.offset)!
            }
            searched = q
            return
        }
        #endif
        guard let api else { return }
        do {
            let found = try await api.searchBotMemory(botId, query: q)
            guard !Task.isCancelled else { return }
            hits = found
            searched = q
        } catch {
            if error.isCancellation { return }
            hits = []
            searched = q
        }
    }

    #if DEBUG
    /// Routines and memory with no Mac behind them (ALMA_DEV_SCREEN=bots).
    private(set) var devSeeded = false
    static let devNote = "## Morning\n- Drafted the launch post; Yin wants it shorter.\n- Design review moved to Thursday.\n\n## Evening\n- Sent the weekly digest to Design review."

    /// The check-in routine the Mac keeps for a proactive bot.
    static func devCheckIn(_ botId: String) -> Routine? {
        Routine(["id": "check-in", "name": "Check in", "scheduleType": "cron", "schedule": "30 9,13,17,21 * * *", "enabled": true,
                 "payload": ["botId": .string(botId), "botCheckIn": true, "systemEvent": "[System: check-in.]"]])
    }

    func devSeed(channels: [BotChannelBinding]) {
        devSeeded = true
        let day: TimeInterval = 86_400
        let iso = ISO8601DateFormatter()
        let list: [JSONValue] = [
            ["id": "r1", "name": "Morning brief", "scheduleType": "cron", "schedule": "30 8 * * *", "enabled": true,
             "lastRunAt": .string(iso.string(from: .now.addingTimeInterval(-3 * 3600))),
             "payload": ["botId": .string(botId), "agentTurn": "Summarise what changed overnight", "timezone": "Asia/Shanghai"]],
            ["id": "r2", "name": "Weekly digest", "scheduleType": "cron", "schedule": "0 17 * * 5", "enabled": true,
             "payload": ["botId": .string(botId), "agentTurn": "Write the week's digest",
                         "deliverTo": .string(channels.first?.chatId ?? "oc_1"), "deliveryPlatform": .string(channels.first?.platform ?? "feishu")]],
            ["id": "r3", "name": "Check the inbox", "scheduleType": "every", "schedule": "2h", "enabled": false,
             "payload": ["botId": .string(botId), "agentTurn": "Look for anything urgent"]],
        ]
        proactive = true
        routines = Self.sorted(list.compactMap(Routine.init) + [Self.devCheckIn(botId)].compactMap { $0 })
        routinesLoaded = true
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.dateFormat = "yyyy-MM-dd"
        let notes: [JSONValue] = (0..<5).map { i in
            ["date": .string(f.string(from: .now.addingTimeInterval(-Double(i) * day))), "path": "/x/memory/n.md", "size": .number(Double(900 - i * 120))]
        }
        memory = BotMemory(.object([
            "dir": "~/.config/alma/bots/writer",
            "memoryPath": "~/.config/alma/bots/writer/MEMORY.md",
            "memory": "# Writer\n\n- Yin prefers short paragraphs and no emoji.\n- The launch post goes out on Mondays.\n- Design review is in Feishu, Thursdays 15:00.\n",
            "notes": .array(notes),
            "people": [["name": "yin", "path": "/x/people/yin.md"], ["name": "ari", "path": "/x/people/ari.md"]],
        ]))
    }
    #endif
}
