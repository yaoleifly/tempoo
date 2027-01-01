// The boards of the computer the agents list shows, and the cards of the
// one open. Fetched on demand and again whenever the Mac broadcasts
// `board_changed`; a fetch that started before one of the phone's own edits
// is dropped and asked again, so a card just dragged never jumps back for a
// moment.
//
// Whether the computer has boards at all is its last answer, kept across
// launches per pairing: a fetch that fails (the link still coming up, a
// relay hiccup) changes nothing, and is asked again (`probe`). Only the
// Mac's own "no such route" hides them (X: @JonahFu).

import Foundation
import Observation

@MainActor
@Observable
final class BoardStore {
    /// Whose boards these are: nil for the computer on screen, else a
    /// paired computer's id (HerdrScope), the one the agents list shows.
    private(set) var computer: String?
    /// Whether this Mac's Alma has boards: its last answer, this launch or
    /// an earlier one; nil until it has ever answered.
    private(set) var available: Bool?
    /// How many boards it has: the list once fetched, else what it had
    /// last time.
    private(set) var knownCount: Int?
    private(set) var boards: [Board] = []
    private(set) var listLoaded = false
    /// The board open, as last fetched, and its cards (in column, then order).
    private(set) var board: Board?
    private(set) var cards: [BoardCard] = []
    /// Why the open board couldn't be fetched, while it can't.
    private(set) var loadError: String?
    /// Each herdr pane started from a card: the card and its board, as last
    /// looked up (a pane known not to be a card's is absent).
    private(set) var panes: [String: PaneBoard] = [:]
    /// Cached `GET /api/herdr/models?agent=` catalogs for the current computer,
    /// by agent raw value (`""` = the computer's default coding agent) and folder.
    private(set) var models: [String: AgentLaunch] = [:]

    /// What `agent` can start on in `cwd` ("" = no folder known), once asked.
    func launch(_ agent: String, cwd: String = "") -> AgentLaunch? { models[Self.modelsKey(agent, cwd)] }

    private static func modelsKey(_ agent: String, _ cwd: String) -> String { agent + "\u{0}" + cwd }

    /// Bumped on every `board_changed`, so an open chat looks its card up again.
    private(set) var revision = 0
    /// Autopilot runs overview for the open board, and detail of the selected run card.
    private(set) var runsOverview: BoardRunsOverview?
    private(set) var runDetail: BoardRunDetail?
    private(set) var selectedRunCardID: String?
    private(set) var runRevision = 0

    @ObservationIgnored private var openID: String?
    @ObservationIgnored private var refetch: Task<Void, Never>?
    /// Bumped as each edit starts; edits still on their way.
    @ObservationIgnored private var editEpoch = 0
    @ObservationIgnored private var editsInFlight = 0
    /// The pairing whose answers are kept, under `memory`.
    @ObservationIgnored private var pairing: String?
    private let memory: UserDefaults?

    init(memory: UserDefaults? = .standard) {
        self.memory = memory
    }

    func reset() {
        refetch?.cancel()
        refetch = nil
        computer = nil
        pairing = nil
        available = nil
        knownCount = nil
        clearList()
        panes = [:]
    }

    private func clearList() {
        boards = []
        listLoaded = false
        board = nil
        cards = []
        loadError = nil
        openID = nil
        models = [:]
        runsOverview = nil
        runDetail = nil
        selectedRunCardID = nil
    }

    /// The boards of `computer` (nil: the one on screen), whose pairing is
    /// `pairing`: another computer's list is dropped, and what this one
    /// said last time stands until it answers again.
    func show(computer: String?, pairing: String?) {
        guard computer != self.computer || pairing != self.pairing else { return }
        refetch?.cancel()
        refetch = nil
        self.computer = computer
        self.pairing = pairing
        clearList()
        let kept = pairing.flatMap { memory?.object(forKey: Self.memoryKey($0)) as? Int }
        available = kept.map { $0 >= 0 }
        knownCount = kept.flatMap { $0 >= 0 ? $0 : nil }
    }

    static func memoryKey(_ pairing: String) -> String { "boards.known.\(pairing)" }

    /// -1: no boards on this Mac's Alma; else how many it has.
    private func remember(_ value: Int) {
        guard let pairing else { return }
        memory?.set(value, forKey: Self.memoryKey(pairing))
    }

    func cards(in column: BoardColumn) -> [BoardCard] { cards.filter { $0.column == column } }

    func card(_ id: String) -> BoardCard? { cards.first { $0.id == id } }

    /// Fetches and caches `GET /api/herdr/models?agent=` for the current computer
    /// (`""` = its default coding agent) in `cwd`. Failures and still-loading responses
    /// are not cached so the next open retries.
    @discardableResult
    func loadModels(agent: String, cwd: String = "", api: AlmaAPI?) async -> AgentLaunch? {
        if let hit = launch(agent, cwd: cwd) { return hit }
        guard let api else { return nil }
        let asked = (computer, pairing)
        guard let launch = try? await BoardAPI(backend: api.backend).models(agent: agent, cwd: cwd),
              asked == (computer, pairing) else { return nil }
        if !launch.loading { models[Self.modelsKey(agent, cwd)] = launch }
        return launch
    }

    // MARK: Fetching

    enum Answer: Equatable {
        /// The list came.
        case boards
        /// The Mac's Alma predates boards.
        case unsupported
        /// No answer (no link yet, a relay hiccup, a timeout): ask again.
        case unreachable
    }

    @discardableResult
    func refreshList(api: AlmaAPI?) async -> Answer {
        guard let api else { return .unreachable }
        let asked = (computer, pairing)
        do {
            let list = try await BoardAPI(backend: api.backend).boards()
            // The list moved to another computer meanwhile.
            guard asked == (computer, pairing) else { return .unreachable }
            boards = list
            listLoaded = true
            available = true
            knownCount = list.count
            remember(list.count)
            return .boards
        } catch let e as BoardError where e.unsupported {
            guard asked == (computer, pairing) else { return .unreachable }
            available = false
            knownCount = nil
            remember(-1)
            return .unsupported
        } catch {
            // Unreachable for now: say nothing new about it.
            return .unreachable
        }
    }

    /// Waits between asks that found no answer: the link coming up after a
    /// launch or a reconnect takes seconds, a relay route longer.
    static let retries: [Duration] = [.seconds(2), .seconds(5), .seconds(15), .seconds(30), .seconds(60)]

    /// Asks for the list until the Mac answers, either way: an ask that
    /// failed is made again after each of `retries`, with the computer's
    /// client read afresh (the link may have been dialled again).
    func probe(retries: [Duration] = BoardStore.retries, api: () -> AlmaAPI?) async {
        if await refreshList(api: api()) != .unreachable { return }
        for wait in retries {
            try? await Task.sleep(for: wait)
            if Task.isCancelled { return }
            if await refreshList(api: api()) != .unreachable { return }
        }
    }

    /// Show this board (nil: none) and fetch it.
    func open(_ id: String?, api: AlmaAPI?) async {
        if openID != id {
            openID = id
            board = boards.first { $0.id == id }
            cards = []
            loadError = nil
        }
        guard let id else { return }
        await fetch(id, api: api)
    }

    private func fetch(_ id: String, api: AlmaAPI?) async {
        guard let api else { return }
        let epoch = editEpoch
        do {
            let (b, c) = try await BoardAPI(backend: api.backend).board(id)
            guard openID == id else { return }
            // An edit started meanwhile: this answer may be from before it.
            guard epoch == editEpoch, editsInFlight == 0 else { return changed(boardId: id, api: api, computer: computer) }
            board = b
            cards = c
            loadError = nil
            if let i = boards.firstIndex(where: { $0.id == id }) { boards[i] = b }
        } catch {
            guard openID == id, !error.isCancellation else { return }
            if cards.isEmpty { loadError = error.localizedDescription }
        }
    }

    // Board issue sync (X: @JonahFu)
    /// A refresh of a board that syncs issues asks the Mac to sync them now
    /// (its own sync waits minutes). The board comes back with
    /// `issuesError` when the CLI failed; any other failure says nothing new.
    func syncIssues(_ id: String?, api: AlmaAPI?) async {
        guard let id, let api else { return }
        // The list is the newest (a refresh fetches it first), then the board open.
        let known = boards.first { $0.id == id } ?? (board?.id == id ? board : nil)
        guard known?.issues != nil else { return }
        guard let b = try? await BoardAPI(backend: api.backend).syncIssues(board: id) else { return }
        if let i = boards.firstIndex(where: { $0.id == id }) { boards[i] = b }
        if openID == id { board = b }
    }

    // Board project sync (X: @JonahFu)
    /// The same for a board linked to a project: the Mac syncs it now, and
    /// the board comes back with `projectSyncError` when that failed.
    func syncProject(_ id: String?, api: AlmaAPI?) async {
        guard let id, let api else { return }
        let known = boards.first { $0.id == id } ?? (board?.id == id ? board : nil)
        guard known?.projectSync != nil else { return }
        guard let b = try? await BoardAPI(backend: api.backend).syncProject(board: id) else { return }
        if let i = boards.firstIndex(where: { $0.id == id }) { boards[i] = b }
        if openID == id { board = b }
    }

    /// The projects a board can sync with; the Mac's message when it can't
    /// list them (the `project` scope missing, say).
    func projects(_ id: String, api: AlmaAPI?) async throws -> [BoardProject] {
        guard let api else { throw BoardError(status: 0, code: nil, message: String(localized: "Not connected")) }
        return try await BoardAPI(backend: api.backend).projects(board: id)
    }

    /// Which card's chat the pane is, if any. A failed lookup keeps what was known.
    func lookUp(pane: String, api: AlmaAPI?) async {
        guard let api else { return }
        do {
            let found = try await BoardAPI(backend: api.backend).byPane(pane)
            if panes[pane] != found { panes[pane] = found }
        } catch {}
    }

    /// The Mac says a board changed (nil: the list), or the link came back.
    /// `computer` is whose word it is (nil: the one on screen); another
    /// computer's says nothing about the boards shown. Any of it is asked
    /// about, even before the Mac has answered: a Mac that broadcasts
    /// boards has them.
    func changed(boardId: String?, api: AlmaAPI?, computer: String? = nil) {
        revision &+= 1
        guard computer == self.computer else { return }
        refetch?.cancel()
        refetch = Task { [weak self] in
            try? await Task.sleep(for: .milliseconds(200))
            guard let self, !Task.isCancelled else { return }
            await self.refreshList(api: api)
            if let open = self.openID, boardId == nil || boardId == open { await self.fetch(open, api: api) }
        }
    }

    func runChanged(boardId: String?, cardId: String?, api: AlmaAPI?, computer: String? = nil) {
        runRevision &+= 1
        guard computer == self.computer else { return }
        Task { [weak self] in
            guard let self else { return }
            if let open = self.openID, boardId == nil || boardId == open {
                await self.refreshRuns(boardId: open, api: api)
                if let cid = cardId ?? self.selectedRunCardID {
                    await self.loadRun(cardId: cid, api: api)
                }
            }
        }
    }

    func refreshRuns(boardId: String?, api: AlmaAPI?) async {
        guard let boardId, let api else { return }
        guard let ov = try? await BoardAPI(backend: api.backend).boardRuns(board: boardId) else { return }
        guard openID == boardId else { return }
        runsOverview = ov
        if selectedRunCardID == nil, let first = ov.runs.first?.cardId {
            selectedRunCardID = first
            await loadRun(cardId: first, api: api)
        }
    }

    func selectRunCard(_ cardId: String, api: AlmaAPI?) async {
        selectedRunCardID = cardId
        runDetail = nil
        await loadRun(cardId: cardId, api: api)
    }

    func loadRun(cardId: String, api: AlmaAPI?) async {
        guard let api else { return }
        let etag = (runDetail?.run?.cardId == cardId) ? runDetail?.run?.etag : nil
        guard let det = try? await BoardAPI(backend: api.backend).cardRun(card: cardId, etag: etag) else { return }
        guard selectedRunCardID == cardId || selectedRunCardID == nil else { return }
        selectedRunCardID = cardId
        if !det.unchanged { runDetail = det }
    }

    func startRun(cardId: String, api: AlmaAPI?) async throws {
        guard let api else { throw BoardError(status: 0, code: nil, message: String(localized: "Not connected")) }
        try await BoardAPI(backend: api.backend).startRun(card: cardId)
        selectedRunCardID = cardId
        if let open = openID { await refreshRuns(boardId: open, api: api) }
        await loadRun(cardId: cardId, api: api)
    }

    func pauseRun(cardId: String, resume: Bool, api: AlmaAPI?) async throws {
        guard let api else { return }
        try await BoardAPI(backend: api.backend).pauseRun(card: cardId, resume: resume)
        await loadRun(cardId: cardId, api: api)
        if let open = openID { await refreshRuns(boardId: open, api: api) }
    }

    func stopRun(cardId: String, api: AlmaAPI?) async throws {
        guard let api else { return }
        try await BoardAPI(backend: api.backend).stopRun(card: cardId)
        await loadRun(cardId: cardId, api: api)
        if let open = openID { await refreshRuns(boardId: open, api: api) }
    }

    func checkRun(cardId: String, trackId: String?, api: AlmaAPI?) async throws {
        guard let api else { return }
        try await BoardAPI(backend: api.backend).checkRun(card: cardId, trackId: trackId)
        await loadRun(cardId: cardId, api: api)
    }

    func queueIdea(cardId: String, text: String? = nil, removeId: String? = nil, api: AlmaAPI?) async throws {
        guard let api else { return }
        try await BoardAPI(backend: api.backend).queueIdea(card: cardId, text: text, removeId: removeId)
        await loadRun(cardId: cardId, api: api)
    }

    func attemptDetail(cardId: String, attemptId: String, api: AlmaAPI?) async throws -> BoardAttemptDetail? {
        guard let api else { return nil }
        return try await BoardAPI(backend: api.backend).attemptDetail(card: cardId, attemptId: attemptId)
    }

    func landRun(cardId: String, trackId: String?, strategy: String, markDone: Bool, api: AlmaAPI?) async throws -> String {
        guard let api else { throw BoardError(status: 0, code: nil, message: String(localized: "Not connected")) }
        let res = try await BoardAPI(backend: api.backend).landRun(card: cardId, trackId: trackId, strategy: strategy, markDone: markDone)
        await loadRun(cardId: cardId, api: api)
        if let open = openID { await fetch(open, api: api) }
        return res
    }

    // MARK: Edits

    private func editing<T>(_ api: AlmaAPI?, _ work: (BoardAPI) async throws -> T) async throws -> T {
        guard let api else { throw BoardError(status: 0, code: nil, message: String(localized: "Not connected")) }
        editEpoch &+= 1
        editsInFlight += 1
        defer {
            editsInFlight -= 1
            if editsInFlight == 0, let open = openID { changed(boardId: open, api: api, computer: computer) }
        }
        return try await work(BoardAPI(backend: api.backend))
    }

    private func put(_ card: BoardCard?) {
        guard let card, card.boardId == openID || card.boardId.isEmpty else { return }
        if let i = cards.firstIndex(where: { $0.id == card.id }) {
            if cards[i].column == card.column { cards[i] = card; return }
            cards.remove(at: i)
        }
        place(card, at: nil)
    }

    /// Into its column at `index` (nil: the bottom).
    private func place(_ card: BoardCard, at index: Int?) {
        let column = cards.indices.filter { cards[$0].column == card.column }
        if let index, column.indices.contains(index) {
            cards.insert(card, at: column[index])
        } else if let last = column.last {
            cards.insert(card, at: last + 1)
        } else {
            // Columns keep their order in the array: before the first card
            // of a later column.
            let later = BoardColumn.allCases.drop { $0 != card.column }.dropFirst()
            let at = cards.firstIndex { later.contains($0.column) } ?? cards.endIndex
            cards.insert(card, at: at)
        }
    }

    func createBoard(_ fields: JSONValue, api: AlmaAPI?) async throws -> Board {
        let b = try await editing(api) { try await $0.createBoard(fields) }
        if !boards.contains(where: { $0.id == b.id }) { boards.append(b) }
        return b
    }

    func updateBoard(_ id: String, _ fields: JSONValue, api: AlmaAPI?) async throws {
        let b = try await editing(api) { try await $0.updateBoard(id, fields) }
        if let b {
            if let i = boards.firstIndex(where: { $0.id == id }) { boards[i] = b }
            if openID == id { board = b }
        }
    }

    func deleteBoard(_ id: String, api: AlmaAPI?) async throws {
        try await editing(api) { try await $0.deleteBoard(id) }
        boards.removeAll { $0.id == id }
        if openID == id { board = nil; cards = [] }
    }

    /// Returns why it couldn't start, when it was added into In progress.
    @discardableResult
    func addCard(_ fields: JSONValue, api: AlmaAPI?) async throws -> String? {
        guard let id = openID else { return nil }
        let (card, error) = try await editing(api) { try await $0.addCard(board: id, fields) }
        put(card)
        return error
    }

    func updateCard(_ id: String, _ fields: JSONValue, api: AlmaAPI?) async throws {
        let (card, _) = try await editing(api) { try await $0.updateCard(id, fields) }
        put(card)
    }

    /// Moves it now, then tells the Mac. Returns why it couldn't start,
    /// when it was moved into In progress and the Mac put it back.
    @discardableResult
    func move(_ id: String, to column: BoardColumn, index: Int? = nil, api: AlmaAPI?) async throws -> String? {
        guard let i = cards.firstIndex(where: { $0.id == id }) else { return nil }
        var card = cards.remove(at: i)
        let was = card.column
        card.column = column
        // Its own slot counts while it is taken out of the same column.
        place(card, at: index)
        var fields: [String: JSONValue] = ["column": .string(column.rawValue)]
        if let index { fields["index"] = .number(Double(index)) }
        do {
            let (fresh, error) = try await editing(api) { try await $0.updateCard(id, .object(fields)) }
            put(fresh)
            return error
        } catch {
            if let j = cards.firstIndex(where: { $0.id == id }) {
                var back = cards.remove(at: j)
                back.column = was
                place(back, at: nil)
            }
            throw error
        }
    }

    /// Returns why it couldn't start (it is back in To do).
    @discardableResult
    func run(_ id: String, api: AlmaAPI?) async throws -> String? {
        let (card, error) = try await editing(api) { try await $0.run(id) }
        put(card)
        return error
    }

    @discardableResult
    func send(_ id: String, text: String, api: AlmaAPI?) async throws -> String? {
        let (card, error) = try await editing(api) { try await $0.send(id, text: text) }
        put(card)
        return error
    }

    /// Opens an issue for the card in its board's repo (Board issue sync, X: @JonahFu).
    func createIssue(_ id: String, api: AlmaAPI?) async throws {
        let card = try await editing(api) { try await $0.createIssue(card: id) }
        put(card)
    }

    // Sync from Agents (X: @Orz_C)
    /// Every agent chat on the Mac no card holds becomes a card on this
    /// board; the board is fetched again after. Returns why the chat that
    /// words the cards couldn't be sent. A Mac on an older Alma has no such
    /// call: that is said as such.
    @discardableResult
    func gather(_ id: String, api: AlmaAPI?) async throws -> String? {
        let result: BoardGather
        do {
            result = try await editing(api) { try await $0.gather(board: id) }
        } catch let e as BoardError where e.unsupported {
            throw BoardError(status: e.status, code: e.code, message: String(localized: "Update Alma on your computer to do this from here."))
        }
        if let b = result.board {
            if let i = boards.firstIndex(where: { $0.id == id }) { boards[i] = b }
            if openID == id { board = b }
        }
        return result.error
    }

    /// Puts the card in its board's project (Board project sync, X: @JonahFu).
    /// A 409 (already in it, or being added) only refetches the board.
    func addToProject(_ id: String, api: AlmaAPI?) async throws {
        do {
            let card = try await editing(api) { try await $0.addToProject(card: id) }
            put(card)
        } catch let e as BoardError where e.status == 409 {}
    }

    func deleteCard(_ id: String, api: AlmaAPI?) async throws {
        let had = cards
        cards.removeAll { $0.id == id }
        do {
            try await editing(api) { try await $0.deleteCard(id) }
        } catch {
            cards = had
            throw error
        }
    }
}
