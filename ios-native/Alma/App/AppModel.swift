// Root observable state: pairing → backend → socket → threads. One instance
// lives for the app's lifetime and is injected into the environment.

import Foundation
import Observation
import SwiftUI
import UserNotifications

enum ConnectionStatus: Sendable, Equatable {
    case unpaired
    case connecting
    case online
    case offline(String)

    var isOnline: Bool { self == .online }
}

@MainActor
@Observable
final class AppModel {
    /// The Mac on screen. A phone can be paired with several; one is
    /// connected at a time.
    private(set) var pairing: Pairing?
    /// Every paired Mac, in the order they were paired.
    private(set) var pairings: [Pairing] = []
    private(set) var backend: (any Backend)? {
        didSet { if !isAside { LiveTranslator.shared.attach(backend) } } // Chat/LiveTranslate.swift
    }
    private(set) var api: AlmaAPI?

    /// Tests: answer requests from `backend` without pairing or a socket.
    func useBackendForTesting(_ backend: any Backend) {
        self.backend = backend
        api = AlmaAPI(backend: backend)
    }
    private(set) var socket: ThreadSocket?
    private var questionSocket: HandoffSocket?
    private var approvalSocket: HandoffSocket?
    /// The coding agents in herdr on this Mac, when its Alma serves them.
    private(set) var agents: AgentsModel?
    /// The agents on every other paired computer, kept connected beside the
    /// one on screen: the agents page lists them all together, and each
    /// one's actions go to its own computer (X: @Orz_C).
    private(set) var peerAgents: [String: AgentsModel] = [:]
    /// Stand-in computers beside the one on screen (ALMA_DEV_HERDR_PEERS).
    @ObservationIgnored var devPeers: [Pairing] = []
    @ObservationIgnored private var peerBackends: [String: any Backend] = [:]
    @ObservationIgnored private var peerAPIs: [String: AlmaAPI] = [:]
    /// This one only runs the side chats of another paired computer, beside
    /// the app whose computer is on screen (`root`): see `aside(on:)`.
    @ObservationIgnored let isAside: Bool
    @ObservationIgnored private(set) weak var root: AppModel?
    /// Kept once made: a side chat's model goes on naming its app.
    @ObservationIgnored private var asides: [String: AppModel] = [:]
    @ObservationIgnored private var asideReading: Task<Void, Never>?
    @ObservationIgnored private var asideRest: Task<Void, Never>?
    /// How long an aside listens on after its last side chat closed.
    @ObservationIgnored static var asideRests: Duration = .seconds(30)
    @ObservationIgnored private var asideRoute: UUID?
    /// Whether each other computer's Alma runs side chats, as it last said.
    @ObservationIgnored private var sideAnswers: [String: (yes: Bool, at: Date)] = [:]
    @ObservationIgnored private var sideAsking: [String: Task<Bool?, Never>] = [:]
    /// Questions the Mac is blocked on right now, newest last.
    private(set) var pendingQuestions: [PendingQuestion] = []
    /// Tool calls (a Bash command, say) waiting on the user's OK, newest last.
    private(set) var pendingApprovals: [PendingApproval] = []
    /// What Alma's own chats may do without asking.
    let toolModes = ToolModes()
    /// Answers begun and not sent yet, by question.
    @ObservationIgnored private var questionDrafts: [String: [QuestionAnswer]] = [:]
    /// One refresh of each pending list in flight at a time: a trigger that
    /// lands meanwhile asks for one more round, and the `show` / `resolved`
    /// frames that arrive meanwhile are kept to replay over the fetched
    /// list (see refreshPendingApprovals / refreshPendingQuestions).
    @ObservationIgnored private var refreshingQuestions = false
    @ObservationIgnored private var questionsRefreshAgain = false
    @ObservationIgnored private var questionEventsDuringRefresh: [HandoffEvent] = []
    @ObservationIgnored private var refreshingApprovals = false
    @ObservationIgnored private var approvalsRefreshAgain = false
    @ObservationIgnored private var approvalEventsDuringRefresh: [HandoffEvent] = []
    private(set) var status: ConnectionStatus = .unpaired
    /// The other paired computers: online or not, as the relay last said,
    /// for the device menus and Settings → Your Devices (Discord: jjb).
    private(set) var presence: [String: PairingPresence] = [:]
    @ObservationIgnored private var presenceAskedAt: ContinuousClock.Instant?
    /// Which road a relay pairing's tunnel is on right now: straight to the
    /// Mac on this network, or through the relay. Nil while not connected.
    /// Which direct road (the LAN, Tailscale, the internet); nil on the
    /// relay or while not connected.
    private(set) var road: DirectRoad?
    private(set) var route: TunnelRoute? {
        didSet {
            guard let route else { return }
            // Off the relay and onto the Mac's own network: worth a word (unless muted, Discord: Steven).
            if route == .direct, lastRoute == .relay, LocalRouteNotice.isEnabled { movedToLocal = .now }
            lastRoute = route
            for fn in redialers.values { fn() }
            agents?.redialNow()
            if let s = socket { Task { await s.redialNow() } }
            if let q = questionSocket { Task { await q.redialNow() } }
            if let ap = approvalSocket { Task { await ap.redialNow() } }
        }
    }
    /// Incremented whenever the app resumes into the foreground, so
    /// `ReconnectingNote` resets any elapsed time accrued while suspended.
    private(set) var foregroundTick: UInt64 = 0
    /// Monotonic counter bumped on every `sync_connected` event so an in-flight
    /// `bootstrapNow()` failure cannot clobber a newer `.online` transition.
    @ObservationIgnored private var syncConnectedGen: UInt64 = 0
    /// Monotonic counter bumped on `resume()` so a pre-background `holdBanner`
    /// wait does not expire immediately upon returning to the foreground.
    @ObservationIgnored private var resumeGeneration: UInt64 = 0
    /// Live sockets that redial the moment the tunnel comes back or moves
    /// between the relay and the LAN, rather than after their backoff.
    @ObservationIgnored private var redialers: [UUID: @MainActor () -> Void] = [:]

    func onRedial(_ fn: @escaping @MainActor () -> Void) -> UUID {
        let id = UUID()
        redialers[id] = fn
        return id
    }

    func removeRedial(_ id: UUID) { redialers[id] = nil }
    /// The road before the last one, through the gaps of a switch.
    @ObservationIgnored private var lastRoute: TunnelRoute?
    /// When the tunnel last moved from the relay onto the local network;
    /// the root shows a short note unless muted via LocalRouteNotice.
    var movedToLocal: Date?
    /// since; the root says so where the reader is.
    var herdrChatClosedAt: Date?
    /// Bumped each time a backend is stood up. A chat page on screen
    /// re-attaches and reloads on the change, so a page opened across a
    /// re-pair never keeps a spinner or an empty list from the old link.
    private(set) var connectionGeneration = 0

    private(set) var settings = AppSettings(nil) {
        didSet { if settings.folding != folding { folding = settings.folding } }
    }
    /// `settings.folding`, written only when it changes: every row of a chat
    /// reads it, and the settings are read anew all the time
    /// (postmortem/331, 371).
    private(set) var folding = ActivityFolding()
    private(set) var models: [ModelInfo] = [] {
        didSet { modelNames = nil }
    }
    /// What the composer's model button says for each model, worked out once
    /// per list: the button is drawn again with every letter typed, and each
    /// time the whole list was read for its name (postmortem/605).
    @ObservationIgnored private var modelNames: [String: ModelPickerView.ButtonName]?
    private(set) var threads: [ChatThread] = []
    @ObservationIgnored private var listedLeadParents: [String: String] = [:]
    @ObservationIgnored private var liveLeadParents: [String: String] = [:]
    @ObservationIgnored private var listedGenerating: Set<String> = []

    private func syncLeadParents() {
        listedLeadParents.removeAll(keepingCapacity: true)
        listedGenerating.removeAll(keepingCapacity: true)
        for t in threads {
            if let parent = t.leadParentId { listedLeadParents[t.id] = parent }
            if t.isGenerating { listedGenerating.insert(t.id) }
        }
        syncArchiveHolds()
    }

    private func replaceThreads(_ list: [ChatThread]) {
        threads = list
        syncLeadParents()
    }

    private func removeThreadRow(_ id: String) {
        guard threads.contains(where: { $0.id == id }) else { return }
        threads.removeAll { $0.id == id }
        syncLeadParents()
    }

    private(set) var generatingIds: Set<String> = []

    func modelName(_ id: String) -> ModelPickerView.ButtonName? {
        // Asked first, so whoever draws the name hears of a new list.
        let models = models
        if let modelNames { return modelNames[id] }
        let names = ModelPickerView.buttonNames(models)
        modelNames = names
        return names[id]
    }
    /// Chats compacting right now, open here or not; see
    /// `CompactionHeal.note(_:_:in:)`. No view reads it.
    @ObservationIgnored private var compactingIds: Set<String> = []
    /// Alma thread IDs with an active background subagent run still streaming.
    private(set) var subagentWorkingIds: Set<String> = []
    /// Alma thread IDs currently actively leading (Lead mode on or working/needs-you children).
    private(set) var activeLeadIds: Set<String> = []
    /// Alma thread IDs that are Leads with at least one actively working child.
    private(set) var workingLeadIds: Set<String> = []
    /// Busy chats and their Leads, including those above a waiting turn; every
    /// Lead while `leadsKnown` is false. A row menu observes this, not the list.
    private var leadIdsOverWork: Set<String> = []
    /// False until this computer has said which Leads work, and again once that
    /// may be out of date: until then a chat that leads others can't be archived.
    @ObservationIgnored private var leadsKnown = false
    /// Local Herdr pane IDs that are Leads with at least one actively working child.
    private(set) var workingHerdrLeadPaneIds: Set<String> = []
    /// Alma thread IDs currently linked as children of any Lead session.
    private(set) var leadChildIds: Set<String> = []
    /// Connect-time generating_snapshot subagent thread IDs, before individual runs are fetched.
    @ObservationIgnored private var subagentSnapshotIds: Set<String> = []
    /// Live subagent message IDs seen streaming per thread.
    @ObservationIgnored private var liveSubagentRuns: [String: Set<String>] = [:]
    /// `generatingIds` is the Mac's word only from the connect-time
    /// snapshot until the socket drops: a turn that ends while it is down
    /// stays in the set until the next snapshot.
    @ObservationIgnored private(set) var generatingIdsCurrent = false
    /// When each thread was last seen generating (live or in a snapshot),
    /// so a "reply finished" notification older than that is ignored.
    @ObservationIgnored private var generatingSeenAt: [String: Date] = [:]
    /// The personal agent's background runs, for the session chips on screen.
    let personalRuns = PersonalRunStore()
    /// The Mac's boards (docs/board.md), for the Boards page.
    let boards = BoardStore()
    private(set) var threadsLoaded = false
    private(set) var workspaces: [Workspace] = [] {
        didSet { rootProjects = ThreadProjects(workspaces) }
    }
    @ObservationIgnored private var rootProjects = ThreadProjects([])
    /// Which project each workspace belongs to (Threads/ChatSearch.swift).
    /// Read through `workspaces`, so that a view that asks follows them.
    var threadProjects: ThreadProjects {
        _ = workspaces
        return rootProjects
    }
    /// The GTD layout's labels (GET /api/thread-labels).
    private(set) var threadLabels: [ThreadLabel] = []
    /// The Smart layout's AI-generated categories (GET /api/smart-categories).
    private(set) var smartCategories = SmartCategoriesState.empty
    private(set) var smartCategoriesLoaded = false
    @ObservationIgnored private var smartCategoriesLoading = false
    @ObservationIgnored private var smartAutoTriggered = false
    /// This Mac's chats as the phone last saw them (see ThreadCache).
    var threadCache: ThreadCache? {
        #if DEBUG
        if let threadCacheForTesting { return threadCacheForTesting }
        #endif
        return ThreadCache(pairing: pairing?.id)
    }
    #if DEBUG
    @ObservationIgnored var threadCacheForTesting: ThreadCache?
    /// Tests: a tap on the side switch over the chat list (pickSide).
    var devSideRequest: SidebarSide?
    /// Tests: a phone's tabs and herdr stack, as a tap on the bar or a row
    /// changes them (PM-393).
    @ObservationIgnored weak var devPhoneTabs: PhoneTabsNav?
    #endif

    /// A pairing link that arrived from outside the app, awaiting confirmation.
    var pendingPairingLink: PairingLink?

    // Notifications (see PushNotifications.swift)

    /// APNs device token, hex. Arrives once per launch on an authorized phone.
    private(set) var pushToken: String?
    private(set) var notificationStatus: UNAuthorizationStatus = .notDetermined
    /// Whether the Mac can actually deliver a push: it needs a live relay
    /// tunnel, a LAN pairing has no road to a locked phone. Nil until the
    /// Mac has been asked.
    private(set) var pushCapable: Bool?
    /// Why a push can't travel when it isn't Remote Access being off:
    /// "relay" is a self-hosted relay without push keys.
    private(set) var pushBlocked: String?
    /// The computer's own Alma update, as its updater reports it (nil
    /// until asked, or from an Alma that doesn't say).
    private(set) var desktopUpdate: DesktopUpdate?
    /// How the computer's sign-in to the relay stands (nil until known).
    private(set) var relaySignIn: RelaySignIn?
    /// The phone is offline and that sign-in is why: the relay was reached
    /// and has no such computer.
    var relaySignInBlocks: Bool { signInBlocks && status != .online }
    private var signInBlocks = false
    /// Set while the computer restarts into an update this phone asked
    /// for: the connection note says so instead of "Connection lost".
    private(set) var desktopRestarting: DesktopRestart?
    @ObservationIgnored private var desktopUpdatePoll: Task<Void, Never>?
    /// Asks the computer until it is back from that restart.
    @ObservationIgnored private var desktopRestartPoll: Task<Void, Never>?
    /// The conversation on screen right now; its own notifications stay
    /// silent while the reader is looking at it. Compared by `threadId`,
    /// which follows a draft into its adopted server id.
    weak var visibleThread: ThreadModel? {
        // A side chat may be on another computer (`aside(on:)`).
        didSet { if let m = visibleThread, m.mac == pairing?.id { markReplySeen(m.threadId) } }
    }
    /// Replies that ended while their chat was off screen, and when: the
    /// list's New Replies, until the chat is opened. Kept on this phone.
    private(set) var unseenReplies: [String: Date] = [:]
    /// Chats whose last reply failed while they were not on screen; a bot's
    /// avatar shows it until the chat is read or its next turn starts.
    private(set) var failedReplies: Set<String> = []
    /// A hardware-keyboard command from the menu bar (AlmaCommands); the
    /// list carries it out.
    var keyRequest: KeyRequest?
    /// The agent pane on screen right now (chat or screen), likewise:
    /// its "finished" and "needs you" pushes stay silent while it is shown.
    @ObservationIgnored var visibleAgentPane: String?
    /// The chat list is open over Alma's home (ThreadsView keeps this).
    /// Another computer picked from there opens on its list too, not on
    /// its home (Discord: Been).
    @ObservationIgnored var chatListOpen = false
    /// Set by a switch made from the chat list; the new computer's
    /// ThreadsView takes it and opens its list.
    @ObservationIgnored var landOnChatList = false
    /// Settings is up (RootView shows it). It stays up across a switch
    /// to another computer made in it (Discord: Been).
    var settingsOpen = false
    /// A thread a tapped notification wants opened; the list consumes it.
    var requestedThreadId: String?
    /// Bumped when a chat's New Replies dots go back to the list, which
    /// then scrolls to the first chat that waits or has a new reply.
    var revealRepliesTick = 0
    /// What a shortcut (Siri, the Action Button) asked for; ThreadsView
    /// opens the page and hands the composer its part (AlmaIntents.swift).
    var pendingIntent: PendingIntent?
    /// Alma's conversation is on screen for a shortcut: its composer
    /// listens, or sends these words.
    var composerIntent: PendingIntent?
    /// Something shared to Alma from another app (the AlmaShare
    /// extension), waiting for the reader to pick its chat.
    var pendingShare: ShareInbox.Payload?
    /// A shared thing on its way into a chat's composer.
    var shareDraft: ShareDraft?
    /// A tapped compose link (ComposeLink) the chat list opens.
    var composeLink: ComposeLink?

    /// Picks up a share the extension left, if none is being placed.
    func takeShares() {
        guard pairing != nil, pendingShare == nil, shareDraft == nil else { return }
        pendingShare = ShareInbox.pending().last
    }
    /// Bumped when the Mac says its personal agent's runs or approvals
    /// changed: what the personal pages reload on instead of polling.
    private(set) var personalTick = 0
    /// Multi-bot personal agents, collaborative rooms, and speaking-bot state.
    let bots = BotsModel()
    /// Bumped when a legion operation on the Mac moved (`legion_changed`):
    /// the open chat's squad bar refetches.
    private(set) var legionTick = 0
    /// A tapped legion question: the chat showing that operation opens its
    /// battle sheet, and consumes this.
    var requestedLegion: LegionRequest?
    /// The request opens its page over the one showing (Back returns
    /// there), rather than making it the only page.
    var requestedPush = false
    /// A thread a tapped notification opened, whose page should land on the
    /// start of the last reply rather than its end; the chat consumes it.
    var landOnAnswerThreadId: String?
    /// When that was asked: the landing waits for a fetch requested since,
    /// not the rows an open page already held.
    private(set) var landOnAnswerAskedAt: Date?
    private var pushRegistrationTask: Task<Void, Never>?
    /// The `notify` the computers were last given (NotifyPrefs): a change
    /// to the settings or to the paired cores registers again.
    @ObservationIgnored private var toldNotify: JSONValue?
    @ObservationIgnored private var notifyResend: Task<Void, Never>?
    @ObservationIgnored private var mirrorsWatch: Task<Void, Never>?

    /// Model the composer uses for new threads, kept per paired computer:
    /// each has its own providers, and one computer's pick was reset
    /// whenever another lacked it.
    var selectedModel: String? {
        didSet { saveMacPref(selectedModel, "composer.model") }
    }
    var reasoningEffort: String? {
        didSet { saveMacPref(reasoningEffort, "composer.effort") }
    }
    /// Fast for new chats, the last one chosen (nil: never chosen).
    var fastMode: Bool? {
        didSet { saveMacPref(fastMode.map { $0 ? "on" : "off" }, "composer.fast") }
    }
    /// That Fast was Ultrafast (Codex offers it for some models).
    var ultrafast = false {
        didSet { saveMacPref(ultrafast ? "on" : nil, "composer.ultrafast") }
    }

    private func saveMacPref(_ value: String?, _ base: String) {
        // Nothing paired: nothing to keep it for.
        guard let id = pairing?.id else { return }
        UserDefaults.standard.set(value, forKey: MacScope.key(base, id))
    }

    /// The computer on screen's own preferences (MacScope), the ones kept
    /// before they were per computer moved into it first.
    private func loadMacPrefs() {
        MacScope.current = pairing?.id
        guard let id = pairing?.id else {
            selectedModel = nil
            reasoningEffort = nil
            fastMode = nil
            ultrafast = false
            return
        }
        MacScope.adoptLegacy(into: id)
        // Both project orders from the first frame, before the Mac answers
        // (Discord: Been): the list opened in the Mac's order and then
        // jumped to the phone's own.
        loadPhoneProjectOrder()
        readMacPrefs(id)
    }

    /// What was last picked in the composer for that computer.
    private func readMacPrefs(_ id: String) {
        selectedModel = UserDefaults.standard.string(forKey: MacScope.key("composer.model", id))
        reasoningEffort = UserDefaults.standard.string(forKey: MacScope.key("composer.effort", id))
        fastMode = UserDefaults.standard.string(forKey: MacScope.key("composer.fast", id)).map { $0 == "on" }
        ultrafast = UserDefaults.standard.string(forKey: MacScope.key("composer.ultrafast", id)) == "on"
    }

    /// Open per-thread models, kept alive while their views are on the stack.
    private var threadModels: [String: ThreadModel] = [:]
    private var eventTask: Task<Void, Never>?
    private var questionTask: Task<Void, Never>?
    private var approvalTask: Task<Void, Never>?
    private var observerToken: UUID?
    /// When the app last came to the foreground. iOS reclaims a frozen
    /// app's sockets, so the link usually drops right after, and its full
    /// redial (TLS, the E2E handshake through the relay, the socket open)
    /// takes a few seconds: the note used to flash on nearly every unlock.
    @ObservationIgnored private var resumedAt: ContinuousClock.Instant?
    static let resumeDropWindow: Duration = .seconds(10)
    /// A thread Alma opened to look at a herdr chat that stopped. Its result
    /// goes back to the main conversation, so the server leaves it out of the
    /// thread list and a live event must not bring it in (X: @khoilv). Older
    /// ones carry no flag and are told by their title.
    nonisolated static func isHerdrFollowUp(_ thread: JSONValue) -> Bool {
        guard let run = thread["metadata"]?["personalRun"] else { return false }
        if run["herdrFollowUp"]?.bool == true { return true }
        guard let title = thread["title"]?.string else { return false }
        return run["kind"]?.string == "dispatch" && (title == "herdr" || title.hasPrefix("herdr · "))
    }
    /// The server's list as `threads` holds it: newest first, without the
    /// threads that are no conversation (`ChatThread.isHidden`). The copy
    /// the next difference applies to (`ThreadListing`) keeps every row.
    nonisolated static func listed(_ list: [ChatThread]) -> [ChatThread] {
        list.filter { !$0.isHidden }.sorted { $0.updatedAt > $1.updatedAt }
    }
    /// How long an expected drop gets to come back before it is reported.
    static let expectedDropHold: Duration = .seconds(6)
    /// Any other drop: the Mac reconnecting to the relay, a phone network
    /// hiccup. Long enough for one to come back.
    static let dropHold: Duration = .seconds(5)
    /// When the threads socket last dropped, for the "back after" log line.
    @ObservationIgnored private var linkDownAt: ContinuousClock.Instant?
    @ObservationIgnored private var bootstrapRetry: Task<Void, Never>?
    @ObservationIgnored private var bootstrapRetryDelay: Double = 2

    init() {
        isAside = false
        Log.app.info("launch \(Log.deviceLine)")
        pairings = PairingStore.loadAll()
        pairing = pairings.first { $0.id == PairingStore.activeId } ?? pairings.first
        // Pairings saved before one computer was known by its id.
        let folded = PairingStore.duplicates(in: pairings, active: pairing?.id)
        if !folded.isEmpty {
            folded.forEach(PairingStore.remove)
            pairings = PairingStore.loadAll()
        }
        pendingIntent = IntentInbox.takeEarly()
        #if DEBUG
        if pairing == nil, let dev = ProcessInfo.processInfo.environment["ALMA_DEV_BASE_URL"], let link = PairingLink.parse("alma://connect?u=\(dev)") {
            pairing = Pairing(id: "dev", link: link, pairedAt: Date())
        }
        if let id = ProcessInfo.processInfo.environment["ALMA_DEV_SWITCH"] {
            // Headless runs: switch to another paired Mac 3s in.
            Task { [weak self] in
                try? await Task.sleep(for: .seconds(3))
                self?.switchTo(id)
            }
        }
        #endif
        loadMacPrefs()
        if pairing != nil { connect() }
        watchPushMirrors()
    }

    /// `aside(on:)`'s: nothing of this launch is its to take.
    private init(asideOf root: AppModel) {
        isAside = true
        self.root = root
    }

    // MARK: Pairing

    /// Pair with a Mac (again, if it is already on the list) and show it.
    func pair(with link: PairingLink) throws {
        let p = try PairingStore.save(link)
        pairings = PairingStore.loadAll()
        switchTo(p.id, force: true)
    }

    /// Show another paired Mac. Its conversations replace this one's; the
    /// Mac left behind keeps pushing, so its notifications still arrive.
    func switchTo(_ id: String, force: Bool = false) {
        guard let p = pairings.first(where: { $0.id == id }) else { return }
        guard force || p.id != pairing?.id else { return }
        Log.app.info("switch to Mac \(p.id)")
        landOnChatList = chatListOpen
        PairingStore.activeId = p.id
        disconnect()
        resetMacState()
        pairing = p
        loadMacPrefs()
        connect()
    }

    /// Forget the Mac on screen.
    func unpair() {
        if let id = pairing?.id { forget(id) }
    }

    /// Forget a paired Mac. The one on screen hands over to another
    /// paired Mac, or back to the pairing screen when it was the last.
    func forget(_ id: String) {
        let isActive = pairing?.id == id
        // Say goodbye first: that Mac must stop pushing to a phone that no
        // longer shows its conversations. Only the connected Mac can be
        // told; another one learns when a push to this phone bounces.
        if isActive, let api, let token = pushToken {
            Task { _ = try? await api.backend.delete("/api/mobile/push-devices/\(token)") }
        }
        PairingStore.remove(id)
        MacScope.forget(id)
        CardShareStore.shared.clear(computer: id)
        pairings = PairingStore.loadAll()
        guard isActive else { syncPeerAgents(); return }
        if let next = pairings.first {
            switchTo(next.id, force: true)
        } else {
            disconnect()
            resetMacState()
            pairing = nil
            settingsOpen = false
            loadMacPrefs()
        }
    }

    /// The Mac removed this phone in its Settings and refuses it now. Forget
    /// that pairing, and the id it knew us by: scanning its code again
    /// pairs afresh rather than being refused again.
    private func removedByMac(_ id: String) {
        guard let p = pairings.first(where: { $0.id == id }) else { return }
        Log.app.info("this phone was removed by the Mac; forgetting the pairing")
        DeviceIdentity.forget(p.link)
        forget(id)
    }

    /// Everything that belongs to the Mac being left.
    private func resetMacState() {
        pushCapable = nil
        pushBlocked = nil
        desktopUpdate = nil
        relaySignIn = nil
        signInBlocks = false
        desktopRestarting = nil
        desktopUpdatePoll?.cancel()
        desktopUpdatePoll = nil
        desktopRestartPoll?.cancel()
        desktopRestartPoll = nil
        replaceThreads([])
        unseenReplies = [:]
        settingsFresh = false
        workspaces = []
        threadLabels = []
        smartCategories = .empty
        smartCategoriesLoaded = false
        smartCategoriesLoading = false
        smartAutoTriggered = false
        threadsLoaded = false
        models = []
        generatingIds = []
        compactingIds = []
        subagentWorkingIds = []
        activeLeadIds = []
        workingLeadIds = []
        liveLeadParents = [:]
        if !leadIdsOverWork.isEmpty { leadIdsOverWork = [] }
        leadsKnown = false
        workingHerdrLeadPaneIds = []
        leadChildIds = []
        subagentSnapshotIds = []
        liveSubagentRuns = [:]
        generatingIdsCurrent = false
        generatingSeenAt = [:]
        personalRuns.reset()
        boards.reset()
        CardShareStore.shared.invalidate(computer: pairing?.id)
        CardShareStore.shared.clear(computer: nil)
        requestedThreadId = nil
        landOnAnswerThreadId = nil
        landOnAnswerAskedAt = nil
        composerIntent = nil
        status = .unpaired
    }

    // MARK: Connection

    func connect() {
        guard let pairing else { return }
        if backend != nil { return }
        let pairingId = pairing.id
        let identity = BackendIdentity(deviceId: DeviceIdentity.id(for: pairing.link)) { [weak self] in
            Task { @MainActor in self?.removedByMac(pairingId) }
        }
        let b: any Backend = pairing.link.e2e
            ? RelayBackend(origin: pairing.link.target, code: pairing.link.code, identity: identity)
            : DirectBackend(base: pairing.link.target, identity: identity)
        backend = b
        route = nil
        road = nil
        lastRoute = nil
        if let relay = b as? RelayBackend {
            let onRoute: @Sendable (TunnelRoute?, DirectRoad?) -> Void = { [weak self] r, d in
                guard let model = self else { return }
                Task { @MainActor in
                    guard model.backend === relay else { return }
                    model.road = d
                    if model.route != r { model.route = r }
                }
            }
            Task { _ = await relay.tunnel.observeRoute(onRoute) }
        }
        let api = AlmaAPI(backend: b, scope: pairingId)
        self.api = api
        status = .connecting
        listFetches = ListFetches()
        leadFetches = RetriedFetch()
        listen(to: b)
        // Whose chats the bots' and rooms' are, as last time: with the list
        // below, not after the Mac has answered.
        let known = threadCache
        bots.cache = known
        let knownBots = known.map { known in
            let mac = pairing.id
            return Task { [weak self] in
                let copy = await Task.detached(priority: .userInitiated) { known.bots() }.value
                guard let self, self.pairing?.id == mac else { return }
                self.bots.restore(copy)
            }
        }
        // The list as it was last time, until the Mac's own answer. Read
        // off the main thread: a Mac with a couple of thousand chats keeps a
        // list of megabytes, and parsing it here held the first frames of
        // every cold start.
        if !threadsLoaded, threads.isEmpty, let cache = threadCache {
            let mac = pairing.id
            let copy = Task.detached(priority: .userInitiated) { () -> ThreadCache.List? in
                guard var l = cache.list() else { return nil }
                l.threads.sort { $0.updatedAt > $1.updatedAt }
                return l
            }
            api.startFrom(Task.detached(priority: .userInitiated) { await copy.value?.listing })
            Task { [weak self] in
                let cached = await copy.value
                await knownBots?.value
                guard let self, let cached, self.pairing?.id == mac, !self.threadsLoaded, self.threads.isEmpty else { return }
                self.replaceThreads(Self.listed(cached.threads))
                if self.workspaces.isEmpty { self.workspaces = cached.workspaces }
            }
        }
        let agents = AgentsModel(backend: b, cache: AgentCache(pairing: pairing.id))
        agents.activity = AgentsActivity(backend: b, pairing: pairing.id)
        self.agents = agents
        agents.start()
        syncPeerAgents()
        Task { await self.bootstrap() }
    }

    /// The sockets a computer's news comes over.
    private func listen(to b: any Backend) {
        let socket = ThreadSocket(backend: b)
        self.socket = socket
        connectionGeneration &+= 1
        eventTask = Task { [weak self] in
            let events = await socket.events()
            await socket.start()
            for await e in events {
                guard let self, !Task.isCancelled else { return }
                self.handle(e)
            }
        }
        if !isAside { listenForAsks() }
    }

    /// What a turn there waits on the user for. An aside listens only once
    /// one of its side chats may run commands: the computer takes a phone
    /// that listens for one that shows what every chat of it asks.
    func listenForAsks() {
        guard questionSocket == nil, let b = backend else { return }
        let qs = HandoffSocket(backend: b, path: "/ws/handoff/user-questions")
        questionSocket = qs
        questionTask = Task { [weak self] in
            let events = await qs.events()
            await qs.start()
            for await e in events {
                guard let self, !Task.isCancelled else { return }
                self.handleQuestion(e)
            }
        }
        // While the phone listens here, a server with no desktop window
        // (a headless alma-server) asks the phone instead of refusing.
        let aps = HandoffSocket(backend: b, path: "/ws/handoff/tool-approvals")
        approvalSocket = aps
        approvalTask = Task { [weak self] in
            let events = await aps.events()
            await aps.start()
            for await e in events {
                guard let self, !Task.isCancelled else { return }
                self.handleApproval(e)
            }
        }
    }

    // MARK: Every computer's agents

    /// The agents of the computer a page belongs to: nil for the one on
    /// screen, else a pairing's id.
    func agents(on computer: String?) -> AgentsModel? {
        guard let computer else { return agents }
        return peerAgents[computer]
    }

    /// The backend of the computer a page belongs to.
    func backend(on computer: String?) -> (any Backend)? {
        guard let computer else { return backend }
        return peerAgents[computer]?.backend
    }

    /// Whether the computer a page belongs to has a screen Remote Desktop
    /// can show: a server said it has none.
    func hasScreen(on computer: String? = nil) -> Bool {
        guard let computer else { return pairing?.noDisplay != true }
        return pairings.first { $0.id == computer }?.noDisplay != true
    }

    /// The API client of the computer a page belongs to (nil for the active Mac).
    func api(on computer: String?) -> AlmaAPI? {
        guard let computer else { return api }
        guard let b = peerAgents[computer]?.backend else { return nil }
        if let existing = peerAPIs[computer], existing.backend === b { return existing }
        let created = AlmaAPI(backend: b, scope: computer)
        peerAPIs[computer] = created
        return created
    }

    /// The API client of the computer whose boards are shown (BoardStore.computer).
    var boardsAPI: AlmaAPI? { api(on: boards.computer) }

    /// Whether any connected computer has an agent waiting on user input,
    /// without allocating an `AgentFleet` or merging snapshots.
    var anyAgentBlocked: Bool {
        if agents?.snapshot.anyBlocked == true { return true }
        return peerAgents.values.contains { $0.available != false && $0.snapshot.anyBlocked }
    }

    /// The computers the agents page lists, the one on screen first: every
    /// paired one, or only `only`. Nil while nothing is connected.
    func agentFleet(only: String? = nil) -> AgentFleet? {
        guard let agents else { return nil }
        var members: [AgentFleet.Member] = []
        let here = pairing?.id ?? ""
        if only == nil || only == "" || only == here {
            members.append(.init(id: here, title: pairing?.title ?? agents.backend.displayName, model: agents, scope: nil))
        }
        for p in peerPairings where only == nil || only == "" || only == p.id {
            // A computer whose Alma has no herdr isn't listed.
            guard let m = peerAgents[p.id], m.available != false else { continue }
            members.append(.init(id: p.id, title: p.title, model: m, scope: p.id))
        }
        // A filter naming a computer gone since lists them all.
        if members.isEmpty { return agentFleet(only: nil) }
        return AgentFleet(members)
    }

    /// Every computer whose agents the list can show, the one on screen
    /// first: for the list's computer filter.
    var agentComputers: [(id: String, title: String)] {
        guard let agents else { return [] }
        var out: [(id: String, title: String)] = [(pairing?.id ?? "", pairing?.title ?? agents.backend.displayName)]
        for p in peerPairings where peerAgents[p.id].map({ $0.available != false }) == true { out.append((p.id, p.title)) }
        return out
    }

    /// The other paired computers, in the order they were paired.
    var peerPairings: [Pairing] {
        #if DEBUG
        if !devPeers.isEmpty { return devPeers }
        #endif
        return pairings.filter { $0.id != pairing?.id }
    }

    private func makeBackend(_ pairing: Pairing) -> any Backend {
        let pairingId = pairing.id
        let identity = BackendIdentity(deviceId: DeviceIdentity.id(for: pairing.link)) { [weak self] in
            Task { @MainActor in self?.removedByMac(pairingId) }
        }
        return pairing.link.e2e
            ? RelayBackend(origin: pairing.link.target, code: pairing.link.code, identity: identity)
            : DirectBackend(base: pairing.link.target, identity: identity)
    }

    /// One agents link per other paired computer: started for each new
    /// one, stopped for one forgotten or now on screen (it has the main
    /// link then).
    func syncPeerAgents() {
        #if DEBUG
        if !devPeers.isEmpty { return }
        #endif
        let want = Set(peerPairings.map(\.id))
        for (id, model) in peerAgents where !want.contains(id) {
            model.stop()
            peerAgents[id] = nil
            peerAPIs[id] = nil
            asides[id]?.closeAside()
            sideAnswers[id] = nil
            let b = peerBackends.removeValue(forKey: id)
            Task { await b?.shutdown() }
        }
        for p in peerPairings where peerAgents[p.id] == nil {
            let b = makeBackend(p)
            let model = AgentsModel(backend: b, cache: AgentCache(pairing: p.id))
            peerBackends[p.id] = b
            peerAgents[p.id] = model
            if let relay = b as? RelayBackend {
                // Back, or moved between the relay and the LAN: dial now.
                let onRoute: @Sendable (TunnelRoute?, DirectRoad?) -> Void = { [weak model] r, _ in
                    guard r != nil else { return }
                    Task { @MainActor in model?.redialNow() }
                }
                Task { _ = await relay.tunnel.observeRoute(onRoute) }
            }
            model.start()
            if let token = pushToken {
                let body = Self.pushDeviceBody(token: token, link: p.link, notify: notifyBody)
                Task { _ = try? await b.post("/api/mobile/push-devices", json: body) }
            }
        }
    }

    /// The pairing a push came from when it isn't the computer on screen.
    func peerPairing(pushKey mac: String?) -> Pairing? {
        guard let mac, pairing?.pushKey != mac else { return nil }
        return pairings.first { $0.pushKey == mac }
    }

    /// Foreground: each other computer's link is proved, or redialled.
    private func resumePeers() {
        for (id, model) in peerAgents {
            if let relay = peerBackends[id] as? RelayBackend {
                model.recheckIfUnavailable()
                Task { await relay.tunnel.checkAlive() }
            } else {
                model.kick()
            }
        }
        for a in asides.values where a.socket != nil { a.resume() }
    }

    /// Hangs up what `listen` opened.
    private func stopListening() -> Task<Void, Never> {
        eventTask?.cancel()
        eventTask = nil
        questionTask?.cancel()
        questionTask = nil
        approvalTask?.cancel()
        approvalTask = nil
        let s = socket
        let q = questionSocket
        let ap = approvalSocket
        socket = nil
        questionSocket = nil
        approvalSocket = nil
        pendingQuestions = []
        pendingApprovals = []
        toolModes.clear()
        return Task {
            await s?.stop()
            await q?.stop()
            await ap?.stop()
        }
    }

    func disconnect() {
        let b = backend
        let quiet = stopListening()
        Task {
            await quiet.value
            await b?.shutdown()
        }
        agents?.stop()
        agents = nil
        peerAPIs = [:]
        bootstrapRetry?.cancel()
        bootstrapRetry = nil
        bootstrapRetryDelay = 2
        leadFetches.stop()
        linkDownAt = nil
        backend = nil
        route = nil
        road = nil
        api = nil
        threadModels = [:]
        lastSideChats = [:]
        bots.clear()
    }

    /// Foreground / network change: the tunnel is usually dead by now.
    func resume() {
        guard pairing != nil else { return }
        AppPresence.becameActive()
        foregroundTick &+= 1
        resumeGeneration &+= 1
        Log.app.info("resume (backend \(self.backend == nil ? "absent" : "present"))")
        if backend == nil { connect(); return }
        resumedAt = .now
        resumePeers()
        if backend is RelayBackend {
            // `checkAlive` below proves the tunnel or tears it down, and a
            // teardown ends the agents' socket so it redials on its own.
            agents?.recheckIfUnavailable()
            agents?.redialNow()
        } else {
            agents?.kick()
        }
        Task { [weak self, backend, socket, questionSocket, approvalSocket] in
            if let relay = backend as? RelayBackend {
                // A dead tunnel is torn down here, which finishes its sockets
                // so they redial; a live one carries its sockets unharmed.
                await relay.tunnel.checkAlive()
                await socket?.redialNow()
                await questionSocket?.redialNow()
                await approvalSocket?.redialNow()
                if let self, self.backend === backend, let socket, await socket.isConnected, self.status != .online,
                   !(await relay.tunnel.pairingReplaced) {
                    self.status = .online
                }
            } else {
                await socket?.kick()
                await questionSocket?.kick()
                await approvalSocket?.kick()
            }
            guard let self, self.backend === backend else { return }
            await self.bootstrap()
            // The pages on the stack were built on the old link: any that
            // never loaded, or whose fetch failed, is loaded again now; so is
            // one still showing a turn, which may have ended while the app
            // was away (a tunnel that survived the resume redials nothing,
            // so no sync_connected would resync it).
            for m in self.openThreadModels() where m.needsLoad || m.isGenerating { m.load() }
            self.refreshContextUsage()
        }
        // What the Mac waits on may have changed while the phone was locked;
        // a link that stayed up across the resume sends no `connected` frame,
        // so the socket alone would never say so.
        Task { [weak self] in
            await self?.refreshPendingApprovals()
            await self?.refreshPendingQuestions()
        }
    }

    /// The composer's ring asks again for every chat that shows one: its
    /// window may have been changed on the computer while the phone was away
    /// (Settings → Providers → a model's context window), and a chat left
    /// open has nothing else that refetches it (Discord: Blues).
    private func refreshContextUsage() {
        for m in openThreadModels() where m.contextUsage != nil && !m.isGenerating {
            guard let model = m.thread?.model ?? selectedModel, !model.isEmpty else { continue }
            Task { await m.fetchContextUsage(model: model) }
        }
    }

    /// Explicit tap on the reconnecting banner: cancels any stalled dial,
    /// clears temporary LAN failure bans, and wakes every socket loop now.
    func retryConnection() {
        guard pairing != nil else { return }
        AppPresence.becameActive()
        resumeGeneration &+= 1
        if backend == nil { connect(); return }
        resumedAt = .now
        resumePeers()
        if backend is RelayBackend {
            agents?.recheckIfUnavailable()
            agents?.redialNow()
        } else {
            agents?.kick()
        }
        Task { [weak self, backend, socket, questionSocket, approvalSocket] in
            if let relay = backend as? RelayBackend {
                await relay.tunnel.retryNow()
                await socket?.redialNow()
                await questionSocket?.redialNow()
                await approvalSocket?.redialNow()
                if let self, self.backend === backend, let socket, await socket.isConnected, self.status != .online,
                   !(await relay.tunnel.pairingReplaced) {
                    self.status = .online
                }
            } else {
                await socket?.kick()
                await questionSocket?.kick()
                await approvalSocket?.kick()
            }
            guard let self, self.backend === backend else { return }
            await self.bootstrap()
            for m in self.openThreadModels() where m.needsLoad || m.isGenerating { m.load() }
        }
        Task { [weak self] in
            await self?.refreshPendingApprovals()
            await self?.refreshPendingQuestions()
        }
    }

    /// Every distinct open model (a draft keeps two slots for one model).
    private func openThreadModels() -> [ThreadModel] {
        var seen = Set<ObjectIdentifier>()
        return threadModels.values.filter { seen.insert(ObjectIdentifier($0)).inserted }
    }

    /// Replaced with each connection, so a fetch stuck on the old link is
    /// never waited on.
    @ObservationIgnored private var listFetches = ListFetches<ListFetch>()
    @ObservationIgnored private var leadFetches = RetriedFetch()

    private func bootstrap() async {
        if isAside { return await readAside() }
        await listFetches.run(.bootstrap) { [weak self] k in await self?.fetchList(k) }
        Task { await refreshActiveLeads() }
    }

    private func fetchList(_ kind: ListFetch) async {
        switch kind {
        case .bootstrap: await bootstrapNow()
        case .refresh: await refreshThreadsNow()
        }
    }

    private func bootstrapNow() async {
        guard let api else { return }
        do {
            async let s = api.settings()
            async let m = api.models()
            async let t = api.threads()
            async let w = api.workspaces()
            async let l = api.threadLabels()
            let (settings, models, threads) = try await (s, m, t)
            guard self.api === api else { return }
            adoptSettings(settings)
            loadPhoneProjectOrder()
            TerminalScheme.noteMacThemes(dark: settings.darkTheme, light: settings.lightTheme)
            self.models = models
            self.replaceThreads(Self.listed(threads))
            // Projects are decoration on the list; the list must not wait on them.
            self.workspaces = (try? await w) ?? self.workspaces
            self.threadLabels = (try? await l) ?? self.threadLabels
            threadsLoaded = true
            loadUnseenReplies()
            takeDeliveredReplies()
            if let sent = api.listing { threadCache?.save(listing: sent, workspaces: self.workspaces) }
            if selectedModel == nil || !models.contains(where: { $0.id == selectedModel }) {
                selectedModel = settings.defaultModel ?? models.first?.id
            }
            status = .online
            bootstrapRetryDelay = 2
            learnMacName(api)
            bots.scheduleRefresh(api, restart: true)
            Task { await self.refreshDesktopUpdate() }
            Task { await self.refreshRelaySignIn() }
            // This Mac is reachable: tell it where to push, and ask the
            // reader once, now that there is something worth hearing about.
            await refreshNotificationStatus()
            registerPushDevice()
            askForNotificationsOnce()
        } catch {
            guard self.api === api else { return }
            Log.app.error("bootstrap failed: \(error.localizedDescription)")
            if case RelayError.pairingReplaced = error {
                status = .offline(error.localizedDescription)
                return
            }
            takeDeliveredReplies()
            let genBefore = syncConnectedGen
            let socketUp: Bool
            if let socket { socketUp = await socket.isConnected } else { socketUp = false }
            guard self.api === api else { return }
            if socketUp || syncConnectedGen != genBefore {
                // The live socket says the Mac is there (or just reconnected
                // while we hopped to the actor): one request failing is not a
                // lost link. Reconcile `.online` and retry the load instead.
                if status != .online { status = .online }
                scheduleBootstrapRetry()
            } else if status == .online {
                // `holdBanner` already owns promoting an expected drop from
                // `.online` to `.offline` if the socket stays down past grace.
                holdBanner("bootstrap failed", for: Self.expectedDropHold)
            } else {
                status = .offline(error.localizedDescription)
            }
        }
    }

    // MARK: The computer's sign-in to the relay

    /// Asks the computer how its sign-in stands (on every connect and
    /// reconnect; `relay_sign_in` says when it changes). One too old to say
    /// is asked about at the relay, when the phone is here without it.
    func refreshRelaySignIn() async {
        signInBlocks = false
        // A phone paired on the LAN alone never goes through the relay.
        guard let api, pairing?.link.e2e != false else { return }
        do {
            let s = try await api.relaySignIn()
            guard self.api === api else { return }
            relaySignIn = s
        } catch let e as APIError where e.status == 404 {
            guard self.api === api else { return }
            guard let pairing, pairing.link.e2e, route == .direct else {
                // Here through the relay: it has let the computer in.
                relaySignIn = nil
                return
            }
            let r = await PairingPresenceProbe.probeWithIdentity(pairing.link)
            guard self.api === api else { return }
            relaySignIn = RelaySignIn.settle(relaySignIn, presence: r.presence, expired: r.signInExpired).known
        } catch {}
    }

    /// While the link is down: asks the relay whether it is the computer's
    /// sign-in that keeps the phone out, not the network.
    func checkRelaySignIn() async {
        guard let pairing, pairing.link.e2e, status != .online else { return }
        let r = await PairingPresenceProbe.probeWithIdentity(pairing.link)
        guard self.pairing?.id == pairing.id, status != .online, !Task.isCancelled else { return }
        takeRelayAnswer(presence: r.presence, signInExpired: r.signInExpired)
    }

    func takeRelayAnswer(presence: PairingPresence?, signInExpired: Bool) {
        let s = RelaySignIn.settle(relaySignIn, presence: presence, expired: signInExpired)
        if relaySignIn != s.known { relaySignIn = s.known }
        if signInBlocks != s.blocks { signInBlocks = s.blocks }
        if s.blocks, let known = s.known, case .offline(let m) = status, m != known.offlineReason {
            status = .offline(known.offlineReason)
        }
    }

    // MARK: The computer's Alma update

    /// Asks the computer what its updater has (on every connect, reconnect
    /// and resume).
    func refreshDesktopUpdate() async {
        guard let api, let u = try? await api.desktopUpdate(), self.api === api else { return }
        applyDesktopUpdate(u)
    }

    /// Every answer of the computer's updater lands here, so none can leave
    /// a finished restart on screen beside the version it brought.
    private func applyDesktopUpdate(_ u: DesktopUpdate) {
        desktopUpdate = u
        if let r = desktopRestarting, r.isOver(u) { desktopRestarting = nil }
        if u.downloading || u.checking { followDesktopDownload() }
    }

    /// Has the computer look for an update now. A download it starts is
    /// followed like one asked for; the message to show when the check
    /// failed, nil otherwise.
    func checkDesktopUpdate() async -> String? {
        guard let api, var u = desktopUpdate, u.canCheck, !u.checking else { return nil }
        u.status = "checking"
        desktopUpdate = u
        let failed: String?
        do {
            let r = try await api.checkDesktopUpdate()
            failed = r.status == "error" ? (r.message ?? String(localized: "Couldn't check for updates.")) : nil
        } catch {
            failed = error.localizedDescription
        }
        guard self.api === api else { return nil }
        await refreshDesktopUpdate()
        return failed
    }

    /// Starts the computer's download and follows it to the end.
    func downloadDesktopUpdate() {
        guard let api, var u = desktopUpdate, !u.downloading else { return }
        u.status = "downloading"
        u.percent = 0
        desktopUpdate = u
        Task {
            try? await api.downloadDesktopUpdate()
            await self.refreshDesktopUpdate()
        }
        followDesktopDownload()
    }

    private func followDesktopDownload() {
        guard desktopUpdatePoll == nil else { return }
        desktopUpdatePoll = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(1.5))
                guard let self, !Task.isCancelled, let api = self.api else { return }
                if let u = try? await api.desktopUpdate(), self.api === api, !Task.isCancelled { self.applyDesktopUpdate(u) }
                if self.desktopUpdate?.downloading != true, self.desktopUpdate?.checking != true { break }
            }
            self?.desktopUpdatePoll = nil
        }
    }

    enum DesktopInstall: Equatable {
        /// The computer is restarting into the update.
        case restarting
        /// Its Alma asked at the computer instead (an older Alma).
        case askedOnComputer
        case failed(String)
    }

    /// Restarts the computer's Alma into the downloaded update.
    func installDesktopUpdate() async -> DesktopInstall {
        guard let api, let u = desktopUpdate, u.ready else { return .failed(String(localized: "No update is ready on the computer.")) }
        do {
            switch try await api.installDesktopUpdate() {
            case "installing":
                let restart = DesktopRestart(from: u.current, at: .now)
                desktopRestarting = restart
                followDesktopRestart(restart)
                return .restarting
            case "not-ready":
                await refreshDesktopUpdate()
                return .failed(String(localized: "The update isn't downloaded on the computer yet."))
            default:
                return .askedOnComputer
            }
        } catch {
            return .failed(error.localizedDescription)
        }
    }

    // MARK: Updating every paired computer

    /// What Update All came to on one computer.
    enum DeviceUpdateOutcome: Equatable, Sendable {
        case restarting, upToDate, askedOnComputer, unsupported, unreachable, failed
    }

    struct UpdateAllProgress: Equatable {
        var done: Int
        var total: Int
    }

    /// Update All under way: how many computers are through of how many.
    private(set) var updatingAll: UpdateAllProgress?

    /// Brings every paired computer to its newest Alma at once, instead of
    /// one at a time from each one's own Settings (Discord: Been): each
    /// looks for its update, downloads it and restarts into it, side by
    /// side. The computer on screen is then followed through its restart as
    /// from its own row.
    func updateAllDevices() async -> [DeviceUpdateOutcome] {
        guard updatingAll == nil else { return [] }
        var targets: [(id: String, api: AlmaAPI)] = []
        var outcomes: [DeviceUpdateOutcome] = []
        for p in pairings {
            if p.id == pairing?.id, let api {
                targets.append((p.id, api))
            } else if let b = peerBackends[p.id] {
                targets.append((p.id, AlmaAPI(backend: b, scope: p.id)))
            } else {
                outcomes.append(.unreachable)
            }
        }
        updatingAll = UpdateAllProgress(done: outcomes.count, total: outcomes.count + targets.count)
        // Side by side: every computer starts at once, then each is waited for.
        var running: [(id: String, task: Task<(DeviceUpdateOutcome, String?), Never>)] = []
        for target in targets {
            let api = target.api
            running.append((target.id, Task { await Self.updateComputer(api) }))
        }
        for item in running {
            let (o, from) = await item.task.value
            outcomes.append(o)
            updatingAll?.done += 1
            if o == .restarting, item.id == pairing?.id {
                let restart = DesktopRestart(from: from, at: .now)
                desktopRestarting = restart
                followDesktopRestart(restart)
            }
        }
        updatingAll = nil
        if desktopRestarting == nil { await refreshDesktopUpdate() }
        return outcomes
    }

    /// One computer through Update All, and the version it ran.
    private static func updateComputer(_ api: AlmaAPI) async -> (DeviceUpdateOutcome, String?) {
        guard var u = try? await api.desktopUpdate() else { return (.unreachable, nil) }
        let from = u.current
        guard u.supported else { return (.unsupported, from) }
        if !u.ready, !u.available, !u.downloading {
            guard let r = try? await api.checkDesktopUpdate() else { return (.unreachable, from) }
            if r.status == "error" { return (.failed, from) }
            guard let v = try? await api.desktopUpdate() else { return (.unreachable, from) }
            u = v
        }
        // A check may start the download on its own; one it doesn't is
        // fired here (its answer comes only when it is done) and followed.
        let deadline = ContinuousClock.now + .seconds(20 * 60)
        var fetching = false
        while !u.ready {
            if u.status == "error" { return (.failed, from) }
            if u.available, !fetching {
                fetching = true
                Task { try? await api.downloadDesktopUpdate() }
            } else if !u.available, !u.downloading, !u.checking {
                return (.upToDate, from)
            }
            if ContinuousClock.now > deadline { return (.failed, from) }
            try? await Task.sleep(for: .seconds(2))
            if let v = try? await api.desktopUpdate() { u = v }
        }
        guard let s = try? await api.installDesktopUpdate() else { return (.unreachable, from) }
        switch s {
        case "installing": return (.restarting, from)
        case "not-ready", "error": return (.failed, from)
        default: return (.askedOnComputer, from)
        }
    }

    /// Asks the computer every two seconds until it is back from the
    /// restart: nothing else would. Through the relay the phone's own link
    /// may outlive the computer's restart, so no connect or resume comes to
    /// ask again, and Settings said "Restarting to update…" beside the old
    /// version long after the computer was back on the new one.
    private func followDesktopRestart(_ restart: DesktopRestart) {
        desktopRestartPoll?.cancel()
        desktopRestartPoll = Task { [weak self] in
            let deadline = ContinuousClock.now + .seconds(180)
            while !Task.isCancelled, ContinuousClock.now < deadline {
                try? await Task.sleep(for: .seconds(2))
                guard let self, !Task.isCancelled, self.desktopRestarting == restart else { return }
                // Down mid-restart: the request fails, and the next one asks.
                if let api = self.api, let u = try? await api.desktopUpdate(), self.api === api, !Task.isCancelled {
                    self.applyDesktopUpdate(u)
                }
                if self.desktopRestarting != restart { return }
            }
            // Never stuck on "Restarting": a computer that doesn't come back
            // is the plain connection note's to report.
            guard let self, !Task.isCancelled, self.desktopRestarting == restart else { return }
            self.desktopRestarting = nil
            await self.refreshDesktopUpdate()
        }
    }

    private func scheduleBootstrapRetry() {
        guard bootstrapRetry == nil else { return }
        let b = backend
        let delay = bootstrapRetryDelay
        bootstrapRetryDelay = min(delay * 2, 30)
        Log.app.info("bootstrap retry in \(delay)s (threads socket still connected)")
        bootstrapRetry = Task { [weak self] in
            try? await Task.sleep(for: .seconds(delay))
            guard let self, !Task.isCancelled else { return }
            self.bootstrapRetry = nil
            guard let b, self.backend === b else { return }
            await self.bootstrap()
        }
    }

    /// Label the pairing with the Mac's own name; every relay pairing
    /// shares the relay's host, so the host alone cannot tell two apart.
    ///
    /// The name goes on the pairing this connection was made for, and only
    /// while it is still the one in use: read from `pairing` after a
    /// bootstrap that outlived a switch, it named the newly chosen computer
    /// after the one left (Discord: Been: two computers both "公司电脑").
    private func learnMacName(_ api: AlmaAPI) {
        guard let id = api.scope ?? pairing?.id, self.api === api else { return }
        Task { [weak self] in
            guard let identity = try? await api.macIdentity(), let self, self.api === api else { return }
            self.learnIdentity(identity, for: id)
        }
    }

    /// Keep what /api/health said about a pairing's computer, then fold the
    /// pairings that reach the same computer into one row (Discord: Been).
    func learnIdentity(_ identity: MacIdentity, for id: String) {
        guard let i = pairings.firstIndex(where: { $0.id == id }) else { return }
        let name = identity.name ?? pairings[i].name
        let deviceId = identity.deviceId ?? pairings[i].deviceId
        let noDisplay = identity.noDisplay
        if pairings[i].name != name || pairings[i].deviceId != deviceId || pairings[i].noDisplay != noDisplay {
            PairingStore.setIdentity(name: name, deviceId: deviceId, noDisplay: noDisplay, for: id)
            pairings[i].name = name
            pairings[i].deviceId = deviceId
            pairings[i].noDisplay = noDisplay
            if pairing?.id == id {
                pairing?.name = name
                pairing?.deviceId = deviceId
                pairing?.noDisplay = noDisplay
            }
        }
        foldSameComputers()
    }

    /// One row per computer: drop the other pairings of the computer on
    /// screen (or of one not on screen, all but the newest).
    private func foldSameComputers() {
        let drop = PairingStore.duplicates(in: pairings, active: pairing?.id)
        guard !drop.isEmpty else { return }
        for id in drop {
            Log.app.info("pairing \(id) reaches a computer already paired; folded")
            PairingStore.remove(id)
        }
        pairings = PairingStore.loadAll()
        syncPeerAgents()
    }

    func refreshThreads() async {
        await listFetches.run(.refresh) { [weak self] k in await self?.fetchList(k) }
        Task { await refreshActiveLeads() }
    }

    func isThreadWorking(_ thread: ChatThread) -> Bool {
        thread.isGenerating || generatingIds.contains(thread.id) || subagentWorkingIds.contains(thread.id) || workingLeadIds.contains(thread.id)
    }

    private func syncSubagentWorkingIds() {
        var next = subagentSnapshotIds
        for (tid, runs) in liveSubagentRuns where !runs.isEmpty {
            next.insert(tid)
        }
        if subagentWorkingIds != next {
            subagentWorkingIds = next
            syncArchiveHolds()
        }
    }

    private func settleLiveSubagents(threadId: String) async {
        guard let api else { return }
        guard let live = try? await api.liveSubagents(threadId: threadId) else { return }
        guard self.api === api else { return }
        subagentSnapshotIds.remove(threadId)
        let ids = Set(live.map(\.message.id))
        if ids.isEmpty {
            liveSubagentRuns.removeValue(forKey: threadId)
        } else {
            liveSubagentRuns[threadId] = ids
        }
        syncSubagentWorkingIds()
    }

    func refreshActiveLeads() async {
        await leadFetches.run { [weak self] in await self?.refreshActiveLeadsNow() ?? true }
    }

    /// False: to be asked again in a while.
    private func refreshActiveLeadsNow() async -> Bool {
        guard let api else { return true }
        var answer: (leads: [LeadSummary], childThreads: [String]) = ([], [])
        do {
            answer = try await LeadAPI(backend: api.backend).all()
        } catch {
            guard self.api === api else { return true }
            // An older Alma has no leads (404): an empty answer.
            if (error as? APIError)?.status != 404 {
                leadsKnown = false
                syncArchiveHolds()
                // With the link down, the reconnect asks.
                return !status.isOnline
            }
        }
        guard self.api === api else { return true }
        applyLeads(answer)
        return true
    }

    private func applyLeads(_ answer: (leads: [LeadSummary], childThreads: [String])) {
        var ids: Set<String> = []
        var parents: [String: String] = [:]
        var workingAlma: Set<String> = []
        var workingHerdr: Set<String> = []
        // The ones a lead has put away or handed over are on no lead's list.
        var kids = Set(answer.childThreads)
        for l in answer.leads {
            for cid in l.childThreadIds { kids.insert(cid) }
            let active = l.active || l.working > 0 || l.needsYou > 0
            if l.ref.hasPrefix("alma:") {
                let tid = String(l.ref.dropFirst(5))
                if !tid.isEmpty {
                    for child in l.childThreadIds { parents[child] = tid }
                    if active { ids.insert(tid) }
                    if l.working > 0 { workingAlma.insert(tid) }
                }
            } else if l.working > 0, case let .herdr(pane, computer)? = LeadRef(l.ref), computer == nil, !pane.isEmpty {
                workingHerdr.insert(pane)
            }
        }
        if activeLeadIds != ids { activeLeadIds = ids }
        if workingLeadIds != workingAlma { workingLeadIds = workingAlma }
        liveLeadParents = parents
        leadsKnown = true
        syncArchiveHolds()
        if workingHerdrLeadPaneIds != workingHerdr { workingHerdrLeadPaneIds = workingHerdr }
        if leadChildIds != kids {
            leadChildIds = kids
            pruneSuppressedLeadChildUnseen()
        }
    }

    // Linearizability: monotonic sequences + API-instance identity fences so
    // an older/slower fetch (or one from a previous paired computer) can never
    // clobber newer settings, models, workspaces, or thread lists.
    private var settingsFetchSeq: UInt64 = 0
    private var modelsFetchSeq: UInt64 = 0
    private var workspacesFetchSeq: UInt64 = 0
    private var threadsFetchSeq: UInt64 = 0

    private func refreshThreadsNow() async {
        guard let api else { return }
        threadsFetchSeq &+= 1
        let tSeq = threadsFetchSeq
        settingsFetchSeq &+= 1
        let sSeq = settingsFetchSeq
        workspacesFetchSeq &+= 1
        let wSeq = workspacesFetchSeq
        async let w = api.workspaces()
        async let s = api.settings()
        async let l = api.threadLabels()
        let t = try? await api.threads()
        guard self.api === api else { return }
        if let t, threadsFetchSeq == tSeq { replaceThreads(Self.listed(t)) }
        if let w = try? await w, self.api === api, workspacesFetchSeq == wSeq { workspaces = w }
        if let l = try? await l, self.api === api, threadsFetchSeq == tSeq { threadLabels = l }
        if t != nil, self.api === api, threadsFetchSeq == tSeq {
            if let sent = api.listing { threadCache?.save(listing: sent, workspaces: workspaces) }
            loadUnseenReplies()
        }
        if let s = try? await s, self.api === api, settingsFetchSeq == sSeq { adoptSettings(s) }
        bots.scheduleRefresh(api)
    }

    /// Re-read settings alone (e.g. a star added on the Mac since launch).
    func refreshSettings() async {
        guard let api else { return }
        settingsFetchSeq &+= 1
        let seq = settingsFetchSeq
        guard let s = try? await api.settings(), self.api === api, settingsFetchSeq == seq else { return }
        adoptSettings(s)
    }

    /// The model list, again: it was only read when the Mac connected, so a
    /// provider added or enabled there since (or a list that came back
    /// empty while the Mac was still starting) left nothing to pick.
    func refreshModels() async {
        guard let api else { return }
        modelsFetchSeq &+= 1
        let seq = modelsFetchSeq
        guard let m = try? await api.models(), !m.isEmpty, self.api === api, modelsFetchSeq == seq else { return }
        models = m
        if selectedModel == nil || !m.contains(where: { $0.id == selectedModel }) {
            selectedModel = settings.defaultModel ?? m.first?.id
        }
    }

    func refreshWorkspaces() async {
        guard let api else { return }
        workspacesFetchSeq &+= 1
        let seq = workspacesFetchSeq
        guard let w = try? await api.workspaces(), self.api === api, workspacesFetchSeq == seq else { return }
        workspaces = w
    }

    // MARK: Project order

    /// This phone's own project order for the Mac on screen, or nil to
    /// follow the Mac's sidebar. Kept per Mac: workspace ids are per Mac,
    /// and so is the reader's sense of which projects matter there.
    private(set) var phoneProjectOrder: [String]?

    private var projectOrderKey: String? { pairing.map { "threads.projectOrder.\($0.id)" } }

    private func loadPhoneProjectOrder() {
        phoneProjectOrder = projectOrderKey.flatMap { UserDefaults.standard.stringArray(forKey: $0) }
    }

    /// The Mac's sidebar order as last read, kept per Mac: until this
    /// launch's settings arrive the list keeps the order it had, rather
    /// than sorting by name and then jumping (Discord: Been).
    private var macProjectOrderKey: String? { pairing.map { "threads.macProjectOrder.\($0.id)" } }
    private var macProjectThreadSortKey: String? { pairing.map { "threads.macProjectThreadSort.\($0.id)" } }
    private var macShowLeadChildrenInUnreadKey: String? { pairing.map { "threads.macShowLeadChildrenInUnread.\($0.id)" } }

    private func adoptSettings(_ s: AppSettings) {
        foldingSaved = s.folding
        var shown = s
        shown.folding = foldingShown
        settings = shown
        settingsFresh = true
        if let key = macProjectOrderKey { UserDefaults.standard.set(s.projectOrder, forKey: key) }
        if let key = macProjectThreadSortKey { UserDefaults.standard.set(s.projectThreadSort.rawValue, forKey: key) }
        if let key = macShowLeadChildrenInUnreadKey { UserDefaults.standard.set(s.showLeadChildrenInUnread, forKey: key) }
        if !s.showLeadChildrenInUnread { pruneSuppressedLeadChildUnseen() }
    }
    /// Settings were read from the Mac on screen (not left from another).
    private var settingsFresh = false
    /// This launch has read the computer's settings.
    var settingsKnown: Bool { settingsFresh }

    /// Root, durable workspaces: the projects a chat can be started in.
    var projectWorkspaces: [Workspace] {
        workspaces.filter { !$0.isSession && !$0.isTemporary && !$0.isWorktree && $0.parentWorkspaceId == nil }
    }
    /// The same in the order the list shows them. Kept until a project or
    /// the order changes: the chat list asks at every render.
    var orderedProjects: [Workspace] {
        projectsKept(0) { ThreadGrouping.ordered(projectWorkspaces, order: projectOrder, id: \.id, name: \.displayName) }
    }
    @ObservationIgnored private let projectsKept = ObservedMemo<Int, [Workspace]>()

    /// The order the list shows projects in: the phone's own once the
    /// reader has arranged them, the Mac's otherwise.
    var projectOrder: [String] {
        if let phoneProjectOrder { return phoneProjectOrder }
        if !settingsFresh, let key = macProjectOrderKey, let kept = UserDefaults.standard.stringArray(forKey: key) { return kept }
        return settings.projectOrder
    }

    /// How chats inside each project sort: recent activity (default) or manual order.
    /// Kept cached per paired computer so restarts stay consistent before settings arrive.
    var projectThreadSort: ProjectThreadSort {
        if !settingsFresh, let key = macProjectThreadSortKey, let raw = UserDefaults.standard.string(forKey: key) {
            return ProjectThreadSort(raw: raw)
        }
        return settings.projectThreadSort
    }

    func setProjectThreadSort(_ mode: ProjectThreadSort) {
        settings.projectThreadSort = mode
        settingsFresh = true
        if let key = macProjectThreadSortKey { UserDefaults.standard.set(mode.rawValue, forKey: key) }
        guard let api else { return }
        Task {
            if let updated = try? await api.setProjectThreadSort(mode), self.api === api {
                adoptSettings(updated)
            } else {
                await refreshSettings()
            }
        }
    }

    /// Whether completed Lead child sessions appear in Unread lists and badges (default false).
    /// Kept cached per paired computer so restarts stay consistent before settings arrive.
    var showLeadChildrenInUnread: Bool {
        if !settingsFresh, let key = macShowLeadChildrenInUnreadKey, UserDefaults.standard.object(forKey: key) != nil {
            return UserDefaults.standard.bool(forKey: key)
        }
        return settings.showLeadChildrenInUnread
    }

    func setShowLeadChildrenInUnread(_ on: Bool) {
        settings.showLeadChildrenInUnread = on
        settingsFresh = true
        if let key = macShowLeadChildrenInUnreadKey { UserDefaults.standard.set(on, forKey: key) }
        if !on { pruneSuppressedLeadChildUnseen() }
        guard let api else { return }
        Task {
            if let updated = try? await api.setShowLeadChildrenInUnread(on), self.api === api {
                adoptSettings(updated)
            } else {
                await refreshSettings()
            }
        }
    }

    /// Settings → Notifications: a Lead child's notifications, decided by the computer
    /// for its pushes and its own toasts alike (server lead_mute.go).
    var muteLeadChildNotifications: Bool { settings.muteLeadChildNotifications }
    var notifyLeadChildNeedsYou: Bool { settings.notifyLeadChildNeedsYou }

    func setMuteLeadChildNotifications(_ on: Bool) {
        settings.muteLeadChildNotifications = on
        saveUISwitch("muteLeadChildNotifications", on)
    }

    /// Whether a Lead's chats start folded under it in the chat list, the
    /// desktop sidebar's switch (settings.ui.foldLeadThreads).
    var foldLeadThreads: Bool { settings.foldLeadThreads }

    func setFoldLeadThreads(_ on: Bool) {
        settings.foldLeadThreads = on
        saveUISwitch("foldLeadThreads", on)
    }

    func setNotifyLeadChildNeedsYou(_ on: Bool) {
        settings.notifyLeadChildNeedsYou = on
        saveUISwitch("notifyLeadChildNeedsYou", on)
    }

    /// One feature on or off (Settings/Features.swift). Two switched in a
    /// row are two whole lists: an older one's answer is dropped, or it
    /// would switch the second back.
    func setFeature(_ f: Feature, shown: Bool) {
        settings.hiddenFeatures = Feature.setting(f, shown: shown, in: settings.hiddenFeatures)
        settingsFresh = true
        featureEdits += 1
        guard let api else { return }
        let edit = featureEdits, ids = settings.hiddenFeatures, before = featureSave
        featureSave = Task {
            await before?.value
            guard edit == featureEdits, self.api === api else { return }
            let updated = try? await api.setHiddenFeatures(ids)
            guard edit == featureEdits, self.api === api else { return }
            if let updated { adoptSettings(updated) } else { await refreshSettings() }
        }
    }
    @ObservationIgnored private var featureEdits = 0
    @ObservationIgnored private var featureSave: Task<Void, Never>?

    /// The computer's tool or translation model (Settings/BackgroundModel.swift);
    /// nil: none. Sent one after another; only the last answer is taken, or
    /// an older one would put the row back.
    func setBackgroundModel(_ m: BackgroundModel, _ id: String?) {
        settings.setBackgroundModel(m, id)
        settingsFresh = true
        backgroundModelEdits += 1
        guard let api else { return }
        let edit = backgroundModelEdits, before = backgroundModelSave
        backgroundModelSave = Task {
            await before?.value
            guard self.api === api else { return }
            let updated = try? await api.setBackgroundModel(m, id)
            guard edit == backgroundModelEdits, self.api === api else { return }
            if let updated { adoptSettings(updated) } else { await refreshSettings() }
            LiveTranslator.shared.refreshModel()
        }
    }
    @ObservationIgnored private var backgroundModelEdits = 0
    @ObservationIgnored private var backgroundModelSave: Task<Void, Never>?

    /// Settings → Tool calls and Fold thinking (Chat/ActivityFolding.swift),
    /// sent one after another. False: the computer didn't take it, and the
    /// row is back to what the computer last said.
    func setFolding(_ change: ActivityFolding.Change) async -> Bool {
        let id = UUID(), before = foldingSave, api = api
        foldingPending.append((id, change, api))
        settings.folding = foldingShown
        let save = Task {
            await before?.value
            let updated = self.api === api ? try? await api?.setFolding(change) : nil
            foldingPending.removeAll { $0.id == id }
            // Another computer's settings may be on screen by now.
            if self.api === api {
                if let updated { adoptSettings(updated) } else { settings.folding = foldingShown }
            }
            return updated != nil
        }
        foldingSave = save
        return await save.value
    }
    /// What the computer last said, and the changes on their way to it.
    @ObservationIgnored private var foldingSaved = ActivityFolding()
    @ObservationIgnored private var foldingPending: [(id: UUID, change: ActivityFolding.Change, api: AlmaAPI?)] = []
    @ObservationIgnored private var foldingSave: Task<Bool, Never>?
    private var foldingShown: ActivityFolding {
        foldingPending.reduce(into: foldingSaved) { if $1.api === api { $0.apply($1.change) } }
    }

    private func saveUISwitch(_ key: String, _ on: Bool) {
        settingsFresh = true
        guard let api else { return }
        Task {
            if let updated = try? await api.setUISwitch(key, on), self.api === api {
                adoptSettings(updated)
            } else {
                await refreshSettings()
            }
        }
    }

    func isLeadChildThread(_ id: String) -> Bool {
        if leadChildIds.contains(id) { return true }
        return threads.first(where: { $0.id == id })?.leadParentId != nil
    }

    func shouldSuppressLeadChildUnread(_ id: String) -> Bool {
        !showLeadChildrenInUnread && isLeadChildThread(id)
    }

    /// As above for a chat in hand: no search of `threads`, so a pass over
    /// every chat stays linear (postmortem/379).
    func shouldSuppressLeadChildUnread(_ t: ChatThread) -> Bool {
        !showLeadChildrenInUnread && (leadChildIds.contains(t.id) || t.leadParentId != nil)
    }

    func waitingKind(for threadId: String) -> ThreadWaitingKind? {
        if pendingApprovals.contains(where: { $0.threadId == threadId }) { return .approval }
        if pendingQuestions.contains(where: { $0.threadId == threadId }) { return .question }
        return nil
    }

    /// Threads currently waiting on tool approval or a user question.
    /// Always includes Lead child sessions even when completed Lead children
    /// are hidden from Unread.
    var needsYouThreads: [ChatThread] {
        guard !pendingApprovals.isEmpty || !pendingQuestions.isEmpty else { return [] }
        let ids = Set(pendingApprovals.compactMap(\.threadId) + pendingQuestions.compactMap(\.threadId))
        guard !ids.isEmpty else { return [] }
        return threads.filter { ids.contains($0.id) }
    }

    func setPhoneProjectOrder(_ ids: [String]?) {
        phoneProjectOrder = ids
        guard let key = projectOrderKey else { return }
        if let ids { UserDefaults.standard.set(ids, forKey: key) } else { UserDefaults.standard.removeObject(forKey: key) }
    }

    func workspace(for thread: ChatThread) -> Workspace? {
        threadProjects.project(for: thread)
    }

    // MARK: Threads

    func threadModel(for id: String) -> ThreadModel {
        if let m = threadModels[id] { return m }
        let m = ThreadModel(threadId: id, app: self)
        threadModels[id] = m
        if compactingIds.contains(id) { m.joinCompaction() }
        return m
    }

    /// A finger has come to rest on this chat's row (`beforeTap`): its model
    /// is made now, not in the frame of the tap, so the copy kept on this
    /// phone is in it and the Mac has been asked for the rest. A real model
    /// in its slot, not a page of messages put aside: what happens in the
    /// chat meanwhile reaches it as it would an open one. The page takes
    /// over the hold; a chat not opened after all is let go of.
    func readyThread(_ id: String) {
        guard threadModels[id] == nil, !id.hasPrefix("draft-"), !PersonalRoute.isPersonalPage(id), !AgentRoute.isAgentPage(id) else { return }
        dropReadied()
        let m = threadModel(for: id)
        holdThreadModel(m)
        readied = m
        readiedEnds = Task { [weak self] in
            try? await Task.sleep(for: Self.readiedStays)
            if !Task.isCancelled { self?.dropReadied() }
        }
    }

    static let readiedStays: Duration = .seconds(2)
    @ObservationIgnored private var readied: ThreadModel?
    @ObservationIgnored private var readiedEnds: Task<Void, Never>?

    /// Nobody opened it. It goes at once, a reply under way in it or not:
    /// the list has its own marks. One that found a message still to be sent
    /// goes as a closed page's does, once that is over.
    private func dropReadied() {
        guard let m = takeReadied() else { return }
        if m.hasUnsent { dropThreadModel(m); return }
        modelHolds[ObjectIdentifier(m)] = nil
        if threadModels[m.threadId] === m { threadModels[m.threadId] = nil }
    }

    @discardableResult
    private func takeReadied() -> ThreadModel? {
        readiedEnds?.cancel()
        readiedEnds = nil
        defer { readied = nil }
        return readied
    }

    /// Opens a new chat before the server row exists; the id returned is
    /// what the navigation path carries.
    /// `noProject`: a chat in the "No project" group, which the Mac's
    /// default project must not claim.
    func newDraftThread(workspaceId: String? = nil, noProject: Bool = false) -> String {
        let id = "draft-\(UUID().uuidString)"
        threadModels[id] = ThreadModel(draft: id, workspaceId: workspaceId, noProject: noProject, app: self)
        return id
    }

    /// The model open for `id`, if one is.
    func openThreadModel(_ id: String) -> ThreadModel? { threadModels[id] }

    /// The draft `id`'s model, made (a draft whose row waits for its first
    /// send) when there is none: a page that keeps a draft's id across its
    /// model being let go gets the draft back, not a model loading a
    /// thread the Mac never had.
    func lazyDraftModel(_ id: String, title: String, setUp: (ThreadModel) -> Void) -> ThreadModel {
        if let m = threadModels[id] { return m }
        let m = ThreadModel(draft: id, workspaceId: nil, title: title, lazy: true, app: self)
        setUp(m)
        threadModels[id] = m
        return m
    }

    /// The side chat last open beside each chat or agent session, by what it
    /// is beside: asked for again, that one opens (SideChatPage.swift).
    @ObservationIgnored var lastSideChats: [String: (id: String, side: SideChat)] = [:]

    /// The draft's server row landed: route its events under the real id.
    func adoptDraft(_ m: ThreadModel, as id: String) {
        threadModels[id] = m
    }

    /// A chat view on screen must own its registry slot: a release fired
    /// by a presentation change (or a sibling view's teardown) would
    /// otherwise leave a live page whose events route nowhere.
    func attach(_ m: ThreadModel) {
        threadModels[m.threadId] = m
        if let draft = m.draftId { threadModels[draft] = m }
    }

    /// How many chat pages hold each model (see `ThreadModelLease`).
    @ObservationIgnored private var modelHolds: [ObjectIdentifier: Int] = [:]

    /// A chat page took its model for as long as the page exists. Not for
    /// as long as it is visible: a page pushed over it (a session chip, a
    /// thread link) hides it without ending it, and releasing then made
    /// the parent build a fresh, empty model for the same thread; the
    /// page refilled from the Mac and landed at the end instead of where
    /// the reader left it.
    func holdThreadModel(_ m: ThreadModel) {
        if isAside { wakeAside() }
        // The page takes over the hold the touch had.
        if m === readied { takeReadied(); return }
        modelHolds[ObjectIdentifier(m), default: 0] += 1
        attach(m)
    }

    /// The page holding `m` is gone. The last one out releases it.
    func dropThreadModel(_ m: ThreadModel) {
        let key = ObjectIdentifier(m)
        let left = (modelHolds[key] ?? 0) - 1
        if left > 0 { modelHolds[key] = left; return }
        modelHolds[key] = nil
        releaseThreadModel(m)
        restAside()
    }

    func isHolding(_ m: ThreadModel) -> Bool { (modelHolds[ObjectIdentifier(m)] ?? 0) > 0 }

    /// Only the instance that owns the slot may vacate it: a page that was
    /// replaced by a fresh model for the same thread must not evict it.
    func releaseThreadModel(_ m: ThreadModel) {
        guard threadModels[m.threadId] === m else { return }
        // Still replying or sending: it goes once that is over (`releaseSettled`).
        if m.hasPendingWork { settling.insert(ObjectIdentifier(m)); return }
        settling.remove(ObjectIdentifier(m))
        threadModels[m.threadId] = nil
        if let draft = m.draftId, threadModels[draft] === m { threadModels[draft] = nil }
    }

    /// Models whose pages closed while they were still at work. Each used
    /// to stay for good, its whole conversation with it: a few sessions
    /// left generating took a 3 GB iPhone past its memory limit.
    @ObservationIgnored private var settling: Set<ObjectIdentifier> = []

    /// Let go of the closed pages' models that have finished their work.
    private func releaseSettled() {
        guard !settling.isEmpty else { return }
        for m in openThreadModels() where settling.contains(ObjectIdentifier(m)) {
            if isHolding(m) { settling.remove(ObjectIdentifier(m)); continue }
            if !m.hasPendingWork { releaseThreadModel(m) }
        }
        // Gone some other way (deleted, unpaired): nothing left to release.
        let open = Set(openThreadModels().map(ObjectIdentifier.init))
        settling.formIntersection(open)
        restAside()
    }

    func createThread(title: String, workspaceId: String? = nil, noProject: Bool = false) async throws -> ChatThread {
        guard let api else { throw RelayError.notConnected }
        var t = try await api.createThread(title: title, model: selectedModel, reasoningEffort: reasoningEffort,
                                           workspaceId: workspaceId, noProject: noProject)
        // A Mac from before `noProject` still files the chat under its
        // default project: take it back out.
        // Not fatal: the row exists, and a retry would make a second one.
        if noProject, workspaceId == nil, t.workspaceId != nil,
           (try? await api.updateThread(t.id, fields: ["workspaceId": .null, "skipUpdatedAt": .bool(true)])) != nil {
            t.workspaceId = nil
        }
        // The send says Fast; Ultrafast is the chat's own mark.
        if fastMode == true, ultrafast, models.first(where: { $0.id == selectedModel })?.ultrafast == true,
           (try? await api.updateThread(t.id, fields: .object(ComposerSpeed.ultrafast.fields))) != nil {
            t.speed = .ultrafast
        }
        upsert(t)
        return t
    }

    /// A row a side chat made with its first question.
    func takeCreated(_ t: ChatThread) { upsert(t) }

    /// Where an agent session a side chat is about runs now, on whichever
    /// computer has it: the pane it was started in, else any other one with
    /// that session. Nil once no pane has it open.
    func sidePane(_ a: SideAgent) -> (computer: String?, pane: HerdrPane, backend: any Backend)? {
        let named: String? = a.host == SideAgent.localHost ? nil : a.host
        // A name the desktop gave another computer says nothing here: the
        // session's id does.
        for computer in [named, nil] + peerAgents.keys.sorted().map(Optional.some) {
            guard let agents = agents(on: computer) else { continue }
            let panes = agents.snapshot.panes.filter { $0.hasChat && $0.sessionID == a.session }
            if let p = panes.first(where: { $0.id == a.pane }) ?? panes.first { return (computer, p, agents.backend) }
        }
        return nil
    }

    /// Make a folder on the computer a project (or find the project it
    /// already is), and have it in the list before returning.
    func createProject(path: String) async throws -> Workspace {
        guard let api else { throw RelayError.notConnected }
        let name = path.split(whereSeparator: { $0 == "/" || $0 == "\\" }).last.map(String.init) ?? path
        let ws = try await api.createProject(path: path, name: name.isEmpty ? path : name)
        if let i = workspaces.firstIndex(where: { $0.id == ws.id }) { workspaces[i] = ws } else { workspaces.append(ws) }
        await refreshWorkspaces()
        return ws
    }

    /// Saves a project's more folders and keeps the list's copy in step;
    /// the folders as the computer kept them.
    @discardableResult
    func setProjectFolders(_ id: String, _ paths: [String]) async throws -> [String] {
        guard let api else { throw RelayError.notConnected }
        let ws = try await api.setProjectFolders(id, paths: paths)
        if let i = workspaces.firstIndex(where: { $0.id == id }) { workspaces[i].folders = ws.folders }
        return ws.folders
    }

    /// Bumped when a chat is deleted here or on the Mac: Recently Deleted,
    /// if open, reads its list again.
    private(set) var deletedTick = 0

    func deleteThread(_ id: String) async {
        guard let api else { return }
        let previous = threads.first { $0.id == id }
        let previousModel = threadModels[id]
        threadsFetchSeq &+= 1
        removeThreadRow(id)
        threadModels[id] = nil
        do {
            try await api.deleteThread(id)
            deletedTick &+= 1
        } catch {
            // Optimistic rollback: if deletion didn't reach the Mac, restore
            // the row rather than pretending it's gone until next refresh.
            if self.api === api, let previous, !threads.contains(where: { $0.id == id }) {
                upsert(previous)
                if let previousModel { threadModels[id] = previousModel }
            }
            Log.app.error("deleteThread failed: \(error.localizedDescription)")
        }
    }

    /// Out of Recently Deleted and back on the list. The Mac broadcasts
    /// `thread_created` too; both land on the same row, whichever comes
    /// first, so a socket that is redialing still shows it.
    func restoreThread(_ id: String) async throws {
        guard let api else { throw APIError(status: 0, message: String(localized: "Not connected to the computer.")) }
        let t = try await api.restoreThread(id)
        upsert(t)
    }

    /// Set a chat's GTD status (`inbox`, `todo`, `in_progress`, `done`, `archived`).
    /// Optimistically cascades `done` / `archived` (and restores `leadStatusCascade`)
    /// across Lead descendants while the computer persists and broadcasts the same.
    func setThreadStatus(_ id: String, to status: String) async {
        guard let api, let i = threads.firstIndex(where: { $0.id == id }) else { return }
        let prev = threads[i].gtdStatus
        guard prev != status else { return }
        if status == "archived" && archiveBlocked(threads[i]) { return }
        let snapshots: [(String, JSONValue)] = [(id, threads[i].raw)] + leadDescendantIds(of: id).compactMap { cid in
            threads.first(where: { $0.id == cid }).map { (cid, $0.raw) }
        }
        var metaPatch: [String: JSONValue] = ["gtdStatus": .string(status)]
        if status == "archived" {
            metaPatch["archivedFrom"] = .string(prev)
        } else if prev == "archived" {
            metaPatch["archivedFrom"] = .null
        }
        applyLocalMetadataPatch(id: id, patch: metaPatch, clearCascade: true)
        applyLocalLeadStatusCascade(parentId: id, prevStatus: prev, newStatus: status)
        threadsFetchSeq &+= 1
        do {
            try await api.updateThread(id, fields: ["metadata": .object(metaPatch), "skipUpdatedAt": .bool(true)])
        } catch {
            if self.api === api {
                for (tid, raw) in snapshots {
                    if let j = threads.firstIndex(where: { $0.id == tid }) { threads[j].apply(raw) }
                }
                syncLeadParents()
            }
            Log.app.error("setThreadStatus failed: \(error.localizedDescription)")
        }
    }

    /// Archive a chat (same `gtdStatus = "archived"` + `archivedFrom` as desktop).
    func archiveThread(_ id: String) async {
        await setThreadStatus(id, to: "archived")
    }

    func canArchive(_ t: ChatThread) -> Bool { !t.isArchived && !archiveBlocked(t) }

    func archiveBlocked(_ t: ChatThread) -> Bool {
        isThreadWorking(t) || leadIdsOverWork.contains(t.id)
    }

    /// Archives picked chats Leads-first so cascade and Undo preserve original statuses.
    func archiveThreads(_ ids: Set<String>) async -> (undo: [String], count: Int) {
        let can = Set(threads.filter { ids.contains($0.id) && canArchive($0) }.map(\.id))
        var undo: [String] = []
        for id in Self.leadsFirst(threads, can) {
            guard let t = threads.first(where: { $0.id == id }), canArchive(t) else { continue }
            await archiveThread(id)
            if threads.first(where: { $0.id == id })?.isArchived == true { undo.append(id) }
        }
        return (undo, threads.filter { can.contains($0.id) && $0.isArchived }.count)
    }

    /// The server follows both persisted and live links. A waiting turn can
    /// still be generating even when the Lead reports zero working children.
    private func syncArchiveHolds() {
        var held = workingLeadIds.union(generatingIds).union(subagentWorkingIds).union(listedGenerating)
        if !leadsKnown { held.formUnion(listedLeadParents.values); held.formUnion(liveLeadParents.values) }
        var pending = Array(held)
        while let id = pending.popLast() {
            if let parent = listedLeadParents[id], held.insert(parent).inserted { pending.append(parent) }
            if let parent = liveLeadParents[id], held.insert(parent).inserted { pending.append(parent) }
        }
        if leadIdsOverWork != held { leadIdsOverWork = held }
    }

    static func leadsFirst(_ threads: [ChatThread], _ ids: Set<String>) -> [String] {
        let parents = Dictionary(threads.map { ($0.id, $0.leadParentId) }, uniquingKeysWith: { a, _ in a })
        func above(_ id: String) -> Int {
            var n = 0, seen: Set<String> = [id], up = parents[id] ?? nil
            while let lead = up, seen.insert(lead).inserted {
                if ids.contains(lead) { n += 1 }
                up = parents[lead] ?? nil
            }
            return n
        }
        return threads.filter { ids.contains($0.id) }.enumerated()
            .map { (id: $1.id, above: above($1.id), place: $0) }
            .sorted { ($0.above, $0.place) < ($1.above, $1.place) }.map(\.id)
    }

    /// Back out of Archived, under the GTD status it had before
    /// (`metadata.archivedFrom`, Inbox when unknown), as the desktop's
    /// Unarchive does. Applied here at once; the Mac's `thread_updated`
    /// broadcast confirms it.
    func unarchiveThread(_ id: String) async {
        guard let i = threads.firstIndex(where: { $0.id == id }), threads[i].isArchived else { return }
        let from = threads[i].raw["metadata"]?["archivedFrom"]?.string ?? ""
        let to = from.isEmpty || from == "archived" ? "inbox" : from
        await setThreadStatus(id, to: to)
    }

    private func leadDescendantIds(of parentId: String) -> [String] {
        var kidsByParent: [String: [String]] = [:]
        for t in threads {
            if let pid = t.leadParentId, !pid.isEmpty, pid != t.id {
                kidsByParent[pid, default: []].append(t.id)
            }
        }
        var seen: Set<String> = [parentId]
        var out: [String] = []
        var queue: [(String, Int)] = [(parentId, 0)]
        while !queue.isEmpty {
            let (cur, depth) = queue.removeFirst()
            if depth >= 8 { continue }
            for cid in kidsByParent[cur] ?? [] where seen.insert(cid).inserted {
                out.append(cid)
                queue.append((cid, depth + 1))
            }
        }
        return out
    }

    private func applyLocalMetadataPatch(id: String, patch: [String: JSONValue], clearCascade: Bool = false) {
        guard let i = threads.firstIndex(where: { $0.id == id }) else { return }
        var meta: [String: JSONValue] = [:]
        if case .object(let m)? = threads[i].raw["metadata"] { meta = m }
        if clearCascade && patch["leadStatusCascade"] == nil {
            meta["leadStatusCascade"] = nil
        }
        for (k, v) in patch {
            if v.isNull { meta[k] = nil } else { meta[k] = v }
        }
        var next: [String: JSONValue] = [:]
        if case .object(let o) = threads[i].raw { next = o }
        next["metadata"] = .object(meta)
        threads[i].apply(.object(next))
    }

    private func applyLocalLeadStatusCascade(parentId: String, prevStatus: String, newStatus: String) {
        let kids = leadDescendantIds(of: parentId)
        guard !kids.isEmpty else { return }
        if newStatus == "done" || newStatus == "archived" {
            for cid in kids {
                guard let idx = threads.firstIndex(where: { $0.id == cid }) else { continue }
                let child = threads[idx]
                let cs = child.gtdStatus
                if newStatus == "done" {
                    if cs == "done" || cs == "archived" { continue }
                } else {
                    if cs == "archived" || child.isGenerating || subagentWorkingIds.contains(cid) { continue }
                }
                var patch: [String: JSONValue] = [
                    "gtdStatus": .string(newStatus),
                    "leadStatusCascade": .object(["by": .string(parentId), "to": .string(newStatus), "from": .string(cs)]),
                ]
                if newStatus == "archived" { patch["archivedFrom"] = .string(cs) }
                applyLocalMetadataPatch(id: cid, patch: patch)
            }
            return
        }
        let restoringDone = prevStatus == "done" && newStatus != "done" && newStatus != "archived"
        let restoringArchived = prevStatus == "archived" && newStatus != "archived"
        guard restoringDone || restoringArchived else { return }
        for cid in kids {
            guard let idx = threads.firstIndex(where: { $0.id == cid }) else { continue }
            let child = threads[idx]
            guard child.gtdStatus == prevStatus,
                  let cas = child.raw["metadata"]?["leadStatusCascade"]?.object,
                  cas["by"]?.string == parentId,
                  cas["to"]?.string == prevStatus else { continue }
            let rawFrom = cas["from"]?.string ?? "inbox"
            let restoreTo = rawFrom.isEmpty || rawFrom == prevStatus ? "inbox" : rawFrom
            var patch: [String: JSONValue] = ["gtdStatus": .string(restoreTo), "leadStatusCascade": .null]
            if prevStatus == "archived" { patch["archivedFrom"] = .null }
            applyLocalMetadataPatch(id: cid, patch: patch)
        }
    }

    /// Name a chat. Applied here at once so the list and the open chat
    /// both show it; the Mac's `thread_updated` broadcast confirms it.
    func renameThread(_ id: String, to title: String) async {
        let name = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let api, !name.isEmpty else { return }
        let oldTitle = threads.first { $0.id == id }?.title
        threadsFetchSeq &+= 1
        if let i = threads.firstIndex(where: { $0.id == id }) { threads[i].title = name }
        threadModels[id]?.applyTitle(name)
        do {
            try await api.updateThread(id, fields: ["title": .string(name), "skipUpdatedAt": .bool(true)])
        } catch {
            if self.api === api, let oldTitle, let i = threads.firstIndex(where: { $0.id == id }), threads[i].title == name {
                threads[i].title = oldTitle
                threadModels[id]?.applyTitle(oldTitle)
            }
            Log.app.error("renameThread failed: \(error.localizedDescription)")
        }
    }

    /// Switch an existing chat's model. The chat's own model wins over the
    /// composer default when sending, so changing only `selectedModel` left
    /// an open chat on its old (possibly disabled) model.
    func setThreadModel(_ id: String, to model: String) async {
        guard let api else { return }
        if let i = threads.firstIndex(where: { $0.id == id }) { threads[i].model = model }
        threadModels[id]?.applyModel(model)
        guard !id.hasPrefix("draft-") else { return }
        do {
            try await api.updateThread(id, fields: ["model": .string(model), "skipUpdatedAt": .bool(true)])
        } catch {
            // Keep the local choice; the next send carries it explicitly too.
            Log.app.error("setThreadModel failed: \(error.localizedDescription)")
        }
    }

    /// Switch an existing chat's thinking level. Like the model, the chat
    /// keeps its own level (the Mac reads it when the chat is opened), so
    /// changing only the composer default left the two apps disagreeing.
    func setThreadEffort(_ id: String, to effort: String) async {
        guard let api else { return }
        if let i = threads.firstIndex(where: { $0.id == id }) { threads[i].reasoningEffort = effort }
        threadModels[id]?.applyEffort(effort)
        guard !id.hasPrefix("draft-") else { return }
        do {
            try await api.updateThread(id, fields: ["reasoningEffort": .string(effort), "skipUpdatedAt": .bool(true)])
        } catch {
            Log.app.error("setThreadEffort failed: \(error.localizedDescription)")
        }
    }

    /// Move a chat with no messages yet to another project (nil: No
    /// project), as the Mac composer's project chip does before the first
    /// message (Discord: xiaoyumuxi).
    func setThreadProject(_ id: String, to workspaceId: String?) async {
        if let i = threads.firstIndex(where: { $0.id == id }) { threads[i].workspaceId = workspaceId }
        threadModels[id]?.applyProject(workspaceId)
        guard let api, !id.hasPrefix("draft-") else { return }
        do {
            try await api.updateThread(id, fields: ["workspaceId": workspaceId.map(JSONValue.string) ?? .null, "skipUpdatedAt": .bool(true)])
        } catch {
            Log.app.error("setThreadProject failed: \(error.localizedDescription)")
        }
    }

    /// Set (or, with nil, cancel) a chat's scheduled send. False when the
    /// computer refused it, after showing why.
    @discardableResult
    func setScheduledSend(_ id: String, text: String?, at: Date = Date()) async -> Bool {
        guard let api else { return false }
        let before = threadModels[id]?.thread?.scheduledSend
        threadModels[id]?.applyScheduledSend(text.map { ScheduledSend(text: $0, at: max(at, Date())) })
        do {
            if let text { try await api.setScheduledSend(id, text: text, at: at) } else { try await api.cancelScheduledSend(id) }
            return true
        } catch {
            threadModels[id]?.applyScheduledSend(before)
            threadModels[id]?.report(error.localizedDescription)
            Log.app.error("setScheduledSend failed: \(error.localizedDescription)")
            return false
        }
    }

    /// Switch an existing chat's Fast mode, kept on the chat like its
    /// thinking level so the Mac shows the same (Discord: Blues). Ultrafast
    /// goes in the same request: the server takes `fastMode` alone as plain
    /// Fast.
    func setThreadSpeed(_ id: String, to speed: ComposerSpeed) async {
        guard let api else { return }
        if let i = threads.firstIndex(where: { $0.id == id }) { threads[i].speed = speed }
        threadModels[id]?.applySpeed(speed)
        guard !id.hasPrefix("draft-") else { return }
        do {
            try await api.updateThread(id, fields: .object(speed.fields))
        } catch {
            Log.app.error("setThreadSpeed failed: \(error.localizedDescription)")
        }
    }

    /// Favorites the phone asked for that the Mac hasn't confirmed yet, as
    /// thread → the state asked for. The row shows an outlined star meanwhile,
    /// so a tap over a slow relay isn't left looking like nothing happened
    /// (Discord: Been).
    private(set) var pendingFavorites: [String: Bool] = [:]

    /// Whether a thread is favorited, counting a change still on its way to the Mac.
    func isFavorited(_ t: ChatThread) -> Bool {
        pendingFavorites[t.id] ?? t.isFavorited
    }

    func toggleFavorite(_ t: ChatThread) async {
        guard let api else { return }
        let target = !isFavorited(t)
        pendingFavorites[t.id] = target
        do {
            try await api.updateThread(t.id, fields: ["isFavorited": .bool(target)])
            if let i = threads.firstIndex(where: { $0.id == t.id }) { threads[i].isFavorited = target }
        } catch {
            Log.app.error("toggleFavorite failed: \(error.localizedDescription)")
        }
        // A later tap owns the pending state now.
        if pendingFavorites[t.id] == target { pendingFavorites[t.id] = nil }
    }

    #if DEBUG
    /// Tests: a loaded list without a Mac.
    func seedThreadsForTesting(_ list: [ChatThread]) {
        replaceThreads(Self.listed(list))
        threadsLoaded = true
        loadUnseenReplies()
    }

    func handleForTesting(_ e: ThreadEvent) { handle(e) }
    #endif

    private func upsert(_ t: ChatThread) {
        // A bot room member's own thread, or a team channel: never listed,
        // and one that got in goes.
        if t.isHidden {
            removeThreadRow(t.id)
            return
        }
        let i = threads.firstIndex { $0.id == t.id }
        let oldParent = i.flatMap { threads[$0].leadParentId }
        if let i { threads[i] = t } else { threads.insert(t, at: 0) }
        if t.leadParentId != oldParent || t.isGenerating != listedGenerating.contains(t.id) { syncLeadParents() }
        threads.sort { $0.updatedAt > $1.updatedAt }
        if t.leadParentId != nil { pruneSuppressedLeadChildUnseen() }
        if let at = unseenReplies[t.id], let read = t.readAt, read >= at {
            unseenReplies[t.id] = nil
            UserDefaults.standard.set(ThreadLater.encode(unseenReplies), forKey: unseenKey)
            PushCenter.removeReplyNotifications(threadId: t.id)
        }
    }

    /// Activity newer than the row's `updatedAt` that was held back (see
    /// `bumpThreadActivity`'s `coalesce`).
    @ObservationIgnored private var heldActivity: [String: Date] = [:]

    /// A chat's latest activity, held-back writes included.
    func latestActivity(_ t: ChatThread) -> Date {
        max(t.updatedAt, heldActivity[t.id] ?? .distantPast)
    }

    /// Advance a thread's updatedAt monotonically on live conversation activity
    /// so recent-activity project lists move it to the top immediately (Discord: 不想睡觉).
    /// `coalesce`: a message added or updated while the chat already sits
    /// where the new time puts it is held back for up to
    /// `activityCoalesce`. Every write to `threads` re-runs every view that
    /// reads it — the whole chat list (thousands of rows on a busy Mac),
    /// even under the open chat — and an agent at work updates its
    /// messages several times a second.
    private func bumpThreadActivity(_ id: String, at given: Date, coalesce: Bool = false) {
        guard let i = threads.firstIndex(where: { $0.id == id }) else { return }
        let date = max(given, heldActivity[id] ?? .distantPast)
        guard date > threads[i].updatedAt else { return }
        // One move, not a sort of every chat: this runs on each message a
        // reply adds or updates.
        let to = threads[..<i].firstIndex(where: { $0.updatedAt < date }) ?? i
        if coalesce, to == i, date.timeIntervalSince(threads[i].updatedAt) < Self.activityCoalesce {
            heldActivity[id] = date
            return
        }
        heldActivity[id] = nil
        var t = threads[i]
        t.updatedAt = date
        if to == i {
            threads[i] = t
        } else {
            threads.remove(at: i)
            threads.insert(t, at: to)
        }
    }

    private static let activityCoalesce: TimeInterval = 20

    // MARK: Notifications

    func didReceivePushToken(_ hex: String) {
        guard pushToken != hex else { return }
        pushToken = hex
        registerPushDevice()
    }

    func refreshNotificationStatus() async {
        await PushCenter.shared.refresh()
        notificationStatus = PushCenter.shared.status
    }

    /// The system prompt, from the Settings button.
    func requestNotifications() async {
        _ = await PushCenter.shared.request()
        notificationStatus = PushCenter.shared.status
        UserDefaults.standard.set(true, forKey: "notifications.asked")
    }

    /// First successful connection on this phone: one system prompt, a
    /// beat after the list has drawn. A decline is final until the reader
    /// visits Settings; the app never nags on later launches.
    private func askForNotificationsOnce() {
        guard notificationStatus == .notDetermined, !UserDefaults.standard.bool(forKey: "notifications.asked") else { return }
        UserDefaults.standard.set(true, forKey: "notifications.asked")
        Task {
            try? await Task.sleep(for: .seconds(1.2))
            guard status.isOnline else { return }
            _ = await PushCenter.shared.request()
            notificationStatus = PushCenter.shared.status
        }
    }

    /// Hand the Mac our token. Idempotent on the Mac's side, so it runs on
    /// every connection and every token change; the answer says whether a
    /// push can travel at all (relay tunnel, not LAN).
    static func pushDeviceBody(token: String, link: PairingLink, notify: JSONValue?) -> JSONValue {
        #if DEBUG
        let environment = "development"
        #else
        let environment = "production"
        #endif
        var body: [String: JSONValue] = [
            "token": .string(token),
            "platform": .string("ios"),
            "environment": .string(environment),
            "deviceName": .string(UIDevice.current.name),
            "appVersion": .string(Bundle.main.versionString),
            "deviceId": .string(DeviceIdentity.id(for: link)),
        ]
        if let notify { body["notify"] = notify }
        return .object(body)
    }

    /// Every paired computer's Herdr Core id, from its agents list.
    var pushMirrors: [String] {
        NotifyPrefs.mirrors(([agents] + peerAgents.values.map(Optional.some)).compactMap { $0?.snapshot })
    }

    /// What the computers hear about how this phone wants notifications.
    var notifyBody: JSONValue {
        NotifyPrefs.body(NotifyPrefs.current(), mirrors: pushMirrors,
                         lang: NotifyPrefs.lang(Bundle.main.preferredLocalizations.first))
    }

    /// Settings changed how this phone is notified: every computer hears,
    /// once the picking has settled.
    func notifyPrefsChanged() {
        notifyResend?.cancel()
        notifyResend = Task { [weak self] in
            try? await Task.sleep(for: .seconds(1))
            guard !Task.isCancelled else { return }
            self?.registerPushIfNotifyChanged()
        }
    }

    private func registerPushIfNotifyChanged() {
        guard pushToken != nil, notifyBody != toldNotify else { return }
        registerPushDevice()
    }

    /// A computer's core first named (or gone): the others are told, at
    /// most every few seconds while snapshots stream in.
    private func watchPushMirrors() {
        guard mirrorsWatch == nil else { return }
        mirrorsWatch = Task { [weak self] in
            while !Task.isCancelled {
                guard await self?.pushMirrorsChange() != nil else { return }
                self?.registerPushIfNotifyChanged()
                try? await Task.sleep(for: .seconds(3))
            }
        }
    }

    /// Returns once something the mirrors are read from has changed.
    private func pushMirrorsChange() async {
        await withCheckedContinuation { (c: CheckedContinuation<Void, Never>) in
            withObservationTracking { _ = pushMirrors } onChange: { c.resume() }
        }
    }

    /// The other paired computers get the token too: their agents' alerts
    /// reach the phone whichever computer is on screen.
    private func registerPushOnPeers() {
        guard let token = pushToken else { return }
        let notify = notifyBody
        for p in peerPairings {
            guard let b = peerBackends[p.id] else { continue }
            let body = Self.pushDeviceBody(token: token, link: p.link, notify: notify)
            Task { _ = try? await b.post("/api/mobile/push-devices", json: body) }
        }
    }

    private func registerPushDevice() {
        guard let token = pushToken else { return }
        let notify = notifyBody
        toldNotify = notify
        registerPushOnPeers()
        guard let api, let link = pairing?.link else { return }
        pushRegistrationTask?.cancel()
        pushRegistrationTask = Task { [weak self] in
            #if DEBUG
            let environment = "development"
            #else
            let environment = "production"
            #endif
            let body = Self.pushDeviceBody(token: token, link: link, notify: notify)
            do {
                let r = try await api.backend.post("/api/mobile/push-devices", json: body)
                guard let self, !Task.isCancelled else { return }
                if r.isOK {
                    self.pushCapable = r.json?["pushCapable"]?.bool ?? false
                    self.pushBlocked = r.json?["pushBlocked"]?.string
                    Log.app.info("push device registered (\(environment), capable=\(self.pushCapable == true))")
                } else {
                    Log.app.error("push device registration rejected: HTTP \(r.status)")
                }
            } catch {
                Log.app.error("push device registration failed: \(error.localizedDescription)")
            }
        }
    }

    /// A tapped notification: the list shows this conversation next,
    /// switching first when it came from another paired Mac.
    /// `replyFinishedAt`: the tap was on a "reply finished" notification
    /// delivered then.
    func open(threadId: String, mac: String? = nil, push: Bool = false, replyFinishedAt: Date? = nil) {
        if isAside {
            guard let root else { return }
            if let id = pairing?.id, mac == nil || mac == pairing?.pushKey { root.switchTo(id) }
            root.open(threadId: threadId, push: push, replyFinishedAt: replyFinishedAt)
            return
        }
        var threadId = threadId
        if let mac, pairing?.pushKey != mac, let other = pairings.first(where: { $0.pushKey == mac }) {
            if threadId.hasPrefix(AgentRoute.panePrefix), peerAgents[other.id] != nil {
                // Another computer's agent opens beside this one's, with
                // no switch: the agents list holds every computer's.
                threadId = AgentRoute.pane(HerdrScope.scoped(String(threadId.dropFirst(AgentRoute.panePrefix.count)), other.id))
            } else {
                switchTo(other.id)
            }
        }
        let asked = Date()
        landOnAnswerAskedAt = asked
        if let replyFinishedAt { replyFinished(threadId: threadId, mac: mac, at: replyFinishedAt) }
        // The page shows what the Mac has now, whatever the notification
        // said: one already open (it waited on the chat with the phone
        // locked) holds what it had then, over a link that may have missed
        // the rest, so it fetches again (X: "点开却加载不出来新消息").
        if let m = threadModels[threadId], !m.loadAsked(since: asked) { m.resync() }
        requestedPush = push
        requestedThreadId = threadId
        landOnAnswerThreadId = threadId
        // A notification tap (or any way into a chat) pulls what the Mac is
        // waiting on now: the approval card may have been raised while the
        // link was reset or the phone locked, and its socket `show` frame is
        // then long gone.
        Task { [weak self] in
            await self?.refreshPendingApprovals()
            await self?.refreshPendingQuestions()
        }
    }

    /// A tapped herdr alert: its chat opens, unless herdr has closed it
    /// since, as when Alma's turn ran `alma herdr close` on the chat it had
    /// finished, along with the workspace it opened. The page then said
    /// only "Pane closed" (Discord: Lifesign); a note says so where the
    /// reader is instead. `mesh` is the terminal's key across the computers
    /// of an hc mesh (core-ids.ts meshOf): the list shows such a terminal
    /// once, under the computer it runs on, and the alert may have come from
    /// another computer of the mesh, by ids of its own the list doesn't hold,
    /// or from one this phone isn't paired with (X: @Orz_C).
    func openAgentAlert(paneID: String, threadId: String, mac: String?, mesh: String? = nil, delivered: Date) {
        if let mesh, !mesh.isEmpty, let fleet = agentFleet()?.snapshot {
            // Where the list would hold the alert's own id: as is for the
            // computer on screen, scoped for a paired one beside it.
            let scope = mac.flatMap { m in m == pairing?.pushKey ? nil : pairings.first(where: { $0.pushKey == m })?.id }
            let own = HerdrScope.scoped(paneID, scope)
            if fleet.pane(own) == nil, let listed = fleet.panes.first(where: { $0.meshKey?.key == mesh }) {
                open(threadId: AgentRoute.pane(listed.id))
                return
            }
        }
        guard mac == nil || pairing?.pushKey == mac, let agents, agents.snapshot.pane(paneID) == nil else {
            open(threadId: threadId, mac: mac)
            return
        }
        Task { [weak self] in
            // A phone woken by the tap redials: herdr's snapshot comes within
            // a moment, and only one sent after the alert can say it's gone.
            let deadline = ContinuousClock.now + .milliseconds(1500)
            while agents.snapshot.pane(paneID) == nil, (agents.snapshotAt ?? .distantPast) < delivered, ContinuousClock.now < deadline {
                try? await Task.sleep(for: .milliseconds(100))
            }
            guard let self else { return }
            if self.agents === agents, agents.chatClosed(paneID, since: delivered) {
                Log.app.info("notification tapped → herdr chat \(paneID), closed")
                self.herdrChatClosedAt = .now
            } else {
                self.open(threadId: threadId, mac: mac)
            }
        }
    }

    /// The Mac pushed "reply finished" for this thread. The socket that
    /// should have said so first may be down, or dead and not yet noticed
    /// (the push comes through APNs, not the tunnel): the list and an open
    /// page stop showing the turn as running, unless it was seen running
    /// after the push, and an open page fetches the reply. Before this the
    /// page opened from the notification sat on "Thinking…" with a stop
    /// button until the link came back, or for good if it never did
    /// (X: NobodyOrc).
    func replyFinished(threadId: String, mac: String?, at: Date) {
        guard mac == nil || pairing?.pushKey == mac else { return }
        if (generatingSeenAt[threadId] ?? .distantPast) < at {
            if generatingIds.contains(threadId) || threads.first(where: { $0.id == threadId })?.isGenerating == true { noteReplyEnded(threadId) }
            generatingIds.remove(threadId)
            if let i = threads.firstIndex(where: { $0.id == threadId }) { threads[i].isGenerating = false }
            listedGenerating.remove(threadId)
            syncArchiveHolds()
        }
        guard let m = threadModels[threadId] else { return }
        m.replyFinished(at: at)
        m.resync()
        releaseSettled()
    }

    // MARK: Questions

    func pendingQuestions(for threadId: String) -> [PendingQuestion] {
        pendingQuestions.filter { $0.threadId == threadId }
    }

    /// What the chat `threadId` shows over its composer to answer: all it
    /// waits on, and in the `personal` chat what Alma's background runs ask.
    func composerQuestions(threadId: String, personal: Bool) -> [PendingQuestion] {
        composerAsks(pendingQuestions, threadId: threadId, personal: personal)
    }

    private func composerAsks<T: AsksInChat>(_ all: [T], threadId: String, personal: Bool) -> [T] {
        guard !all.isEmpty else { return [] }
        guard personal else { return ComposerApprovals.waiting(all, threadId: threadId) }
        let runThreads = personalRuns.byThread
        return ComposerApprovals.waiting(all, threadId: threadId) { t in
            runThreads[t] != nil || threads.contains { $0.id == t && $0.isBackgroundRun }
        }
    }

    /// The answers begun for a question, one for each it asks.
    func questionDraft(_ q: PendingQuestion) -> [QuestionAnswer] {
        if let kept = questionDrafts[q.requestId], kept.count == q.questions.count { return kept }
        return q.questions.map { _ in QuestionAnswer() }
    }

    /// Kept until the question is over: leaving the chat, a lost link or a
    /// send that failed takes nothing away.
    func keepQuestionDraft(_ answers: [QuestionAnswer], for requestId: String) {
        questionDrafts[requestId] = answers.contains(where: \.isAnswered) ? answers : nil
    }

    private func handleQuestion(_ e: HandoffEvent) {
        switch e {
        case .connected:
            Task { await refreshPendingQuestions() }
        case .show(let json):
            if refreshingQuestions { questionEventsDuringRefresh.append(e) }
            guard let q = PendingQuestion(json) else { return }
            if let i = pendingQuestions.firstIndex(where: { $0.requestId == q.requestId }) { pendingQuestions[i] = q } else { pendingQuestions.append(q) }
        case .resolved(let rid):
            if refreshingQuestions { questionEventsDuringRefresh.append(e) }
            pendingQuestions.removeAll { $0.requestId == rid }
            questionDrafts[rid] = nil
        case .mode:
            break
        }
    }

    private func applyQuestionEvent(_ e: HandoffEvent, to list: inout [PendingQuestion]) {
        switch e {
        case .show(let json):
            guard let q = PendingQuestion(json) else { return }
            if let i = list.firstIndex(where: { $0.requestId == q.requestId }) { list[i] = q } else { list.append(q) }
        case .resolved(let rid):
            list.removeAll { $0.requestId == rid }
        case .connected, .mode:
            break
        }
    }

    /// Pulls the questions the Mac waits on now. A link that was just reset
    /// can fail the GET, so it is tried a few times; a trigger landing while
    /// a round is in flight queues another round; and events that arrived
    /// meanwhile are replayed over the fetched list, so an older answer can
    /// neither wipe a card just shown nor revive one just answered.
    private func refreshPendingQuestions() async {
        if refreshingQuestions {
            questionsRefreshAgain = true
            return
        }
        refreshingQuestions = true
        defer { refreshingQuestions = false }
        repeat {
            questionsRefreshAgain = false
            questionEventsDuringRefresh = []
            var list: [PendingQuestion]?
            var asked: AlmaAPI?
            for attempt in 0..<3 {
                if attempt > 0 {
                    try? await Task.sleep(for: .milliseconds(attempt == 1 ? 500 : 1500))
                }
                guard !Task.isCancelled, let api = self.api else { break }
                asked = api
                if let got = try? await api.pendingQuestions(), self.api === api {
                    list = got
                    break
                }
            }
            if let list, let asked, self.api === asked {
                var next = list
                let events = questionEventsDuringRefresh
                questionEventsDuringRefresh = []
                for e in events { applyQuestionEvent(e, to: &next) }
                pendingQuestions = next
                let waiting = Set(next.map(\.requestId))
                questionDrafts = questionDrafts.filter { waiting.contains($0.key) }
            }
            if self.api == nil { return }
        } while questionsRefreshAgain
    }

    /// Answer (or skip) a pending question. The row leaves the list at once;
    /// the socket's `resolved` frame is the authoritative confirmation.
    /// On a transport error (not a 404 / already-answered response), the card
    /// rolls back into `pendingQuestions` so the agent is never deadlocked.
    func answerQuestion(_ q: PendingQuestion, answers: [QuestionAnswer]?) async {
        guard let api else { return }
        let action = answers == nil ? "decline" : "accept"
        pendingQuestions.removeAll { $0.requestId == q.requestId }
        do {
            let ok = try await api.respond(to: q.requestId, action: action, answers: answers)
            if !ok { await refreshPendingQuestions() }
        } catch {
            if self.api === api, !pendingQuestions.contains(where: { $0.requestId == q.requestId }) {
                pendingQuestions.append(q)
            }
            await refreshPendingQuestions()
        }
    }

    // MARK: Tool approvals

    /// The approval waiting on one of these tool calls, if any.
    func pendingApproval(forToolCalls ids: [String]) -> PendingApproval? {
        pendingApprovals.first { a in a.toolCallId.map(ids.contains) ?? false }
    }

    /// What the chat `threadId` shows over its composer to Allow or Deny:
    /// all it waits on, and in the `personal` chat what Alma's background
    /// runs wait on too (Discord: fan).
    func composerApprovals(threadId: String, personal: Bool) -> [PendingApproval] {
        composerAsks(pendingApprovals, threadId: threadId, personal: personal)
    }

    private func handleApproval(_ e: HandoffEvent) {
        switch e {
        case .connected:
            Task { await refreshPendingApprovals() }
            toolModes.connected()
        case .show(let json):
            if refreshingApprovals { approvalEventsDuringRefresh.append(e) }
            guard let a = PendingApproval(json) else { return }
            if let i = pendingApprovals.firstIndex(where: { $0.requestId == a.requestId }) { pendingApprovals[i] = a } else { pendingApprovals.append(a) }
        case .resolved(let rid):
            if refreshingApprovals { approvalEventsDuringRefresh.append(e) }
            pendingApprovals.removeAll { $0.requestId == rid }
        case .mode(let id, let mode):
            guard let mode = ToolMode(rawValue: mode) else { return }
            // No chat: the default of them all.
            if id.isEmpty { toolModes.heardDefault(mode) } else { toolModes.heard(id, mode) }
        }
    }

    private func applyApprovalEvent(_ e: HandoffEvent, to list: inout [PendingApproval]) {
        switch e {
        case .show(let json):
            guard let a = PendingApproval(json) else { return }
            if let i = list.firstIndex(where: { $0.requestId == a.requestId }) { list[i] = a } else { list.append(a) }
        case .resolved(let rid):
            list.removeAll { $0.requestId == rid }
        case .connected, .mode:
            break
        }
    }

    /// Pulls the approvals the Mac waits on now. A link that was just reset
    /// can fail the GET, so it is tried a few times; a trigger landing while
    /// a round is in flight queues another round; and events that arrived
    /// meanwhile are replayed over the fetched list, so an older answer can
    /// neither wipe a card just shown nor revive one just answered.
    private func refreshPendingApprovals() async {
        if refreshingApprovals {
            approvalsRefreshAgain = true
            return
        }
        refreshingApprovals = true
        defer { refreshingApprovals = false }
        repeat {
            approvalsRefreshAgain = false
            approvalEventsDuringRefresh = []
            var list: [PendingApproval]?
            var asked: AlmaAPI?
            for attempt in 0..<3 {
                if attempt > 0 {
                    try? await Task.sleep(for: .milliseconds(attempt == 1 ? 500 : 1500))
                }
                guard !Task.isCancelled, let api = self.api else { break }
                asked = api
                if let got = try? await api.pendingApprovals(), self.api === api {
                    list = got
                    break
                }
            }
            if let list, let asked, self.api === asked {
                var next = list
                let events = approvalEventsDuringRefresh
                approvalEventsDuringRefresh = []
                for e in events { applyApprovalEvent(e, to: &next) }
                pendingApprovals = next
            }
            if self.api == nil { return }
        } while approvalsRefreshAgain
    }

    /// Allow or deny. The card leaves at once; the socket's `resolved` frame
    /// confirms it, and a request already gone brings the list back in line.
    /// "Run every tool without asking from now on": commits optimistically at
    /// once and runs auto-approve + allow concurrently (perceived latency).
    func approveAllTools(_ a: PendingApproval) async {
        guard let api else { return }
        pendingApprovals.removeAll { $0.requestId == a.requestId }
        async let autoTask: Void = { _ = try? await api.setAutoApproveToolRequests(true) }()
        async let allowTask = { try await api.respond(toApproval: a.requestId, action: "allow_once") }()
        _ = await autoTask
        do {
            let ok = try await allowTask
            if !ok { await refreshPendingApprovals() }
        } catch {
            if self.api === api, !pendingApprovals.contains(where: { $0.requestId == a.requestId }) {
                pendingApprovals.append(a)
            }
            await refreshPendingApprovals()
        }
    }

    func answerApproval(_ a: PendingApproval, action: String) async {
        guard let api else { return }
        pendingApprovals.removeAll { $0.requestId == a.requestId }
        do {
            let ok = try await api.respond(toApproval: a.requestId, action: action)
            if !ok { await refreshPendingApprovals() }
        } catch {
            // Optimistic rollback: keep the card reachable if the Mac never
            // heard the decision, preventing a deadlocked tool call.
            if self.api === api, !pendingApprovals.contains(where: { $0.requestId == a.requestId }) {
                pendingApprovals.append(a)
            }
            await refreshPendingApprovals()
        }
    }

    /// A drop we expect (a route or network switch, a return to the
    /// foreground) stays quiet while the socket redials; only one that is
    /// still down after `window` says so.
    private func holdBanner(_ why: String, for window: Duration) {
        Log.app.info("sync_disconnected (\(why)); holding the banner up to \(window)")
        guard let b = backend else { return }
        let resGen = resumeGeneration
        Task { [weak self] in
            await RelayTunnel.sleepAwake(for: window)
            guard let self, self.backend === b, self.status == .online, let socket = self.socket else { return }
            if await socket.isConnected { return }
            // Returning to the foreground started a fresh grace period: wait
            // out the remainder from resume rather than flashing immediately.
            if self.resumeGeneration != resGen, let r = self.resumedAt {
                let left = Self.expectedDropHold - (ContinuousClock.now - r)
                if left > .zero {
                    await RelayTunnel.sleepAwake(for: left)
                    guard self.backend === b, self.status == .online, let socket = self.socket else { return }
                    if await socket.isConnected { return }
                }
            }
            Log.app.info("link still down after the hold (\(why))")
            self.status = .offline(String(localized: "Reconnecting…"))
        }
    }

    // MARK: Events

    private func handle(_ e: ThreadEvent) {
        CompactionHeal.note(e.type, e.data, in: &compactingIds)
        switch e.type {
        case let type where isAside && Self.asideSkips.contains(type):
            break
        case "relay_sign_in":
            if pairing?.link.e2e != false, let s = RelaySignIn(e.data) { relaySignIn = s }
        case "sync_connected":
            syncConnectedGen &+= 1
            if let down = linkDownAt {
                Log.app.info("link back after \(ContinuousClock.now - down)")
                linkDownAt = nil
            }
            Log.app.info("sync_connected; resyncing \(self.threadModels.count) open threads")
            status = .online
            // The Leads may have moved on while the link was down.
            leadsKnown = false
            syncArchiveHolds()
            // A first load that failed (the phone had no network yet, as on
            // the first launch after an update) is redone in full: refreshing
            // the list alone left it on skeletons with no models, and with
            // the status online the banner's Retry was gone too, so only a
            // relaunch recovered (Been: "更新以后第一次连不上…不重启就不显示内容").
            Task { if threadsLoaded { await refreshThreads() } else { await bootstrap() } }
            // The computer may have restarted (into an update, or not)
            // while the link was down: its version and updater are asked
            // again, not kept from before.
            if threadsLoaded {
                Task { await refreshDesktopUpdate() }
                Task { await refreshRelaySignIn() }
            }
            if !isAside {
                // Runs may have moved on while the link was down.
                personalRuns.changed(api: api)
                // Cards too.
                boards.changed(boardId: nil, api: api)
                bots.scheduleRefresh(api, restart: true)
            }
            refreshContextUsage()
        case "sync_disconnected":
            Log.app.info("sync_disconnected")
            generatingIdsCurrent = false
            linkDownAt = linkDownAt ?? .now
            if status == .online {
                if let relay = backend as? RelayBackend, relay.tunnel.isSwitchingRoute {
                    // The tunnel moved between relay and direct on purpose,
                    // or the network under it changed; the socket is back in
                    // a moment. Only say so if not.
                    holdBanner("route or network switch", for: RelayTunnel.routeSwitchWindow)
                } else if let r = resumedAt, ContinuousClock.now - r < Self.resumeDropWindow {
                    holdBanner("just back in the foreground", for: Self.expectedDropHold)
                } else {
                    // The Mac's own link to the relay drops now and then and
                    // is back in about 2.5 s, and the relay closes every phone
                    // socket when it does; the full redial takes a few seconds
                    // more. Each one used to flash "Connection lost".
                    holdBanner("link dropped", for: Self.dropHold)
                }
            }
        case "generating_snapshot":
            let next = Set(e.data["ids"]?.array?.compactMap(\.string) ?? [])
            if generatingIdsCurrent { for id in generatingIds.subtracting(next) { noteReplyEnded(id) } }
            if generatingIds != next { generatingIds = next }
            if !generatingIdsCurrent { generatingIdsCurrent = true }
            for id in generatingIds { generatingSeenAt[id] = Date() }
            // Only the rows that changed: a write to any element re-runs
            // every view that read the list (postmortem 371).
            for i in threads.indices where threads[i].isGenerating != generatingIds.contains(threads[i].id) {
                threads[i].isGenerating.toggle()
            }
            listedGenerating = generatingIds
            syncArchiveHolds()
            let nextSub = Set(e.data["subagents"]?.array?.compactMap(\.string) ?? [])
            subagentSnapshotIds = nextSub
            for tid in Array(liveSubagentRuns.keys) where !nextSub.contains(tid) {
                Task { await settleLiveSubagents(threadId: tid) }
            }
            syncSubagentWorkingIds()
            for m in openThreadModels() { m.applyGeneratingSnapshot(e.data) }
        case "thread_generating":
            guard let id = e.data["id"]?.string else { break }
            let on = e.data["isGenerating"]?.bool ?? false
            let was = generatingIds.contains(id)
            if on {
                if !was { generatingIds.insert(id) }
                generatingSeenAt[id] = Date()
                if failedReplies.contains(id) { failedReplies.remove(id) }
            } else {
                // A room's round that ended with no one posting ends with
                // reason "reset": nothing new to read there.
                let quietRoom = e.data["reason"]?.string == "reset" && bots.room(for: id) != nil
                if was, !quietRoom { noteReplyEnded(id) }
                if was { generatingIds.remove(id) }
                if subagentWorkingIds.contains(id) {
                    Task { await settleLiveSubagents(threadId: id) }
                }
            }
            if let i = threads.firstIndex(where: { $0.id == id }), threads[i].isGenerating != on { threads[i].isGenerating = on }
            if on { listedGenerating.insert(id) } else { listedGenerating.remove(id) }
            syncArchiveHolds()
            bots.handleThreadGenerating(threadId: id, isGenerating: on, data: e.data)
            if e.data["reason"]?.string != "reset", on || was {
                bumpThreadActivity(id, at: e.timestamp)
            }
        case "message_added", "message_updated":
            if e.data["parentToolCallId"]?.string == nil, let tid = e.threadId {
                let at = Date.fromISO(e.data["updatedAt"]?.string) ?? Date.fromISO(e.data["timestamp"]?.string) ?? e.timestamp
                bumpThreadActivity(tid, at: at, coalesce: true)
            }
        case "generation_completed":
            if let tid = e.threadId {
                bumpThreadActivity(tid, at: e.timestamp)
            }
        case "generation_error":
            if let tid = e.threadId, visibleThread?.threadId != tid {
                failedReplies.insert(tid)
            }
        case "settings_changed":
            Task { await refreshSettings() }
        case "providers_changed":
            // A provider or one of its models was changed on the computer:
            // the list to pick from, and the window the ring counts against.
            Task { await refreshModels() }
            refreshContextUsage()
        case "subagent_message_added", "subagent_message_delta":
            let ctx = e.data["context"]
            let tid = ctx?["threadId"]?.string ?? e.threadId
            let subId = ctx?["subagentMessageId"]?.string
            if let tid, !tid.isEmpty, let subId, !subId.isEmpty {
                liveSubagentRuns[tid, default: []].insert(subId)
                syncSubagentWorkingIds()
            }
        case "subagent_message_completed":
            let ctx = e.data["context"]
            let tid = ctx?["threadId"]?.string ?? e.threadId
            let subId = ctx?["subagentMessageId"]?.string
            if let tid, !tid.isEmpty {
                if let subId, !subId.isEmpty {
                    liveSubagentRuns[tid]?.remove(subId)
                    if liveSubagentRuns[tid]?.isEmpty == true { liveSubagentRuns.removeValue(forKey: tid) }
                }
                if subagentSnapshotIds.contains(tid) && liveSubagentRuns[tid] == nil {
                    if api != nil {
                        Task { await settleLiveSubagents(threadId: tid) }
                    } else {
                        subagentSnapshotIds.remove(tid)
                    }
                }
                syncSubagentWorkingIds()
            }
        case "lead_changed":
            Task { await refreshActiveLeads() }
        case "thread_created", "thread_updated":
            if let t = ChatThread(e.data) {
                // A herdr follow-up posts back to the main conversation: not listed (X: @khoilv).
                if Self.isHerdrFollowUp(e.data) { break }
                if isAside, !threads.contains(where: { $0.id == t.id }) { break }
                upsert(t)
            }
        case "context_usage_update":
            if let id = e.data["threadId"]?.string, let u = ContextUsage(e.data) { threadModels[id]?.contextUsage = u }
        case "thread_workspace_set":
            if let id = e.data["id"]?.string, let ws = e.data["workspaceId"]?.string, !ws.isEmpty,
               let i = threads.firstIndex(where: { $0.id == id }) { threads[i].workspaceId = ws }
        case "thread_deleted":
            if let id = e.data["id"]?.string { removeThreadRow(id); threadModels[id] = nil }
            deletedTick &+= 1
        case "title_generated":
            if let id = e.data["id"]?.string, let title = e.data["title"]?.string,
               let i = threads.firstIndex(where: { $0.id == id }) { threads[i].title = title }
        case "tool_group_summary":
            ToolGroupSummaryStore.shared.applyJSON(key: e.data["segmentKey"]?.string, json: e.data["summaries"])
        case "personal_state_changed":
            // A run started, moved on, finished or is waiting: the chips and
            // the header's running-tasks list both refetch.
            personalRuns.changed(api: api)
            personalTick &+= 1
        case "bot_state_changed", "room_state_changed":
            if e.type == "room_state_changed" { bots.handleRoomChanged(e.data) }
            bots.scheduleRefresh(api)
        case "thread_read":
            // Read on another device: not a new reply here any more.
            if let tid = e.threadId { noteReadElsewhere(tid) }
        case "pats_updated":
            // A pat on her face from another device (PersonalPats).
            if let tid = e.threadId, let ms = e.data["pats"]?.array?.compactMap(\.double) { PersonalPats.shared.merge(tid, ms: ms) }
        case "legion_changed":
            legionTick &+= 1
        case "board_changed":
            // The payload names the board (none: the list); what's shown is refetched.
            boards.changed(boardId: e.data["boardId"]?.string, api: api)
        case "board_run_changed":
            boards.runChanged(boardId: e.data["boardId"]?.string, cardId: e.data["cardId"]?.string, api: api)
        case "card_share_updated":
            CardShareStore.shared.applyEvent(e.data, computer: pairing?.id)
        case "workspace_created", "workspace_updated", "workspace_deleted":
            // Same as the desktop hook: the payload is a hint, the list is the truth.
            Task { await refreshWorkspaces() }
        case "smart_categories_updated":
            smartCategories = SmartCategoriesState(e.data)
            smartCategoriesLoaded = true
        default:
            break
        }
        if let tid = e.threadId, let m = threadModels[tid] { m.handle(e) }
        releaseSettled()
        if e.type == "sync_connected" {
            for m in openThreadModels() { m.resync() }
        }
    }
}

// MARK: New Replies

extension AppModel {
    func resetSmartAutoTrigger() {
        smartAutoTriggered = false
    }

    func loadSmartCategories(autoClassify: Bool = false) async {
        guard let api, !smartCategoriesLoading else {
            if autoClassify, smartCategoriesLoaded {
                await maybeAutoClassifySmart()
            }
            return
        }
        smartCategoriesLoading = true
        defer { smartCategoriesLoading = false }
        if let state = try? await api.smartCategories(), self.api === api {
            smartCategories = state
            smartCategoriesLoaded = true
        }
        if autoClassify {
            await maybeAutoClassifySmart()
        }
    }

    private func maybeAutoClassifySmart() async {
        guard !smartAutoTriggered, !smartCategories.running, smartCategories.errorCode != "no_tool_model" else { return }
        let ids = threads.filter { !$0.isArchived && !$0.isBackgroundRun }.map(\.id)
        guard smartCategories.hasUnassigned(ids: ids) else { return }
        smartAutoTriggered = true
        await classifySmartCategories(mode: "incremental")
    }

    func classifySmartCategories(mode: String = "recluster") async {
        guard let api else { return }
        let lang = Locale.preferredLanguages.first ?? ""
        if let state = try? await api.classifySmartCategories(mode: mode, language: lang), self.api === api {
            smartCategories = state
            smartCategoriesLoaded = true
        }
    }

    func assignSmartCategory(threadId: String, categoryId: String) async {
        guard let api else { return }
        if let state = try? await api.assignSmartCategory(threadId: threadId, categoryId: categoryId), self.api === api {
            smartCategories = state
            smartCategoriesLoaded = true
        }
    }

    func renameSmartCategory(id: String, name: String) async {
        guard let api else { return }
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        if let state = try? await api.renameSmartCategory(id: id, name: trimmed), self.api === api {
            smartCategories = state
            smartCategoriesLoaded = true
        }
    }

    func removeSmartCategory(id: String) async {
        guard let api else { return }
        if let state = try? await api.removeSmartCategory(id: id), self.api === api {
            smartCategories = state
            smartCategoriesLoaded = true
        }
    }
}

extension AppModel {
    private var unseenKey: String { MacScope.active("threads.unseen") }

    func loadUnseenReplies() {
        guard !isAside else { return }
        let known = Set(threads.map(\.id))
        let stored = ThreadLater.decode(UserDefaults.standard.string(forKey: unseenKey) ?? "")
        unseenReplies = stored.filter { (known.isEmpty || known.contains($0.key)) && !shouldSuppressLeadChildUnread($0.key) }
        // Read on another device after the reply ended (metadata.readAt).
        var readDates: [String: Date]?
        var readChanged = false
        for t in threads {
            if let at = unseenReplies[t.id], let read = t.readAt, read >= at {
                unseenReplies[t.id] = nil
                PushCenter.removeReplyNotifications(threadId: t.id)
                var local = readDates ?? ThreadLater.decode(UserDefaults.standard.string(forKey: readKey) ?? "")
                let ceiled = Self.ceilToSecond(read)
                if ceiled > (local[t.id] ?? .distantPast) {
                    local[t.id] = ceiled
                    readChanged = true
                }
                readDates = local
            }
        }
        if readChanged, let readDates {
            UserDefaults.standard.set(ThreadLater.encode(readDates), forKey: readKey)
        }
        // A chat deleted or archived since its reply ended is gone for good:
        // dropped from the store too, not only hidden until the next launch.
        if unseenReplies.count != stored.count {
            UserDefaults.standard.set(ThreadLater.encode(unseenReplies), forKey: unseenKey)
        }
    }

    /// The chats New Replies lists, newest first: unread, still in the list
    /// and not running again. The count beside a chat's back button reads
    /// this too, so it never counts a chat the list can't show — a deleted,
    /// archived or long-running one counted there and could not be found
    /// to read (Discord: Been, "这标记 ·3 … 怎么找都找不回去").
    var shownUnseenReplies: [ChatThread] {
        let unseen = unseenReplies
        guard !unseen.isEmpty else { return [] }
        return threads.filter { unseen[$0.id] != nil && !isThreadWorking($0) && !shouldSuppressLeadChildUnread($0) && waitingKind(for: $0.id) == nil }
            .sorted { unseen[$0.id]! > unseen[$1.id]! }
    }

    func pruneSuppressedLeadChildUnseen() {
        guard !showLeadChildrenInUnread, !unseenReplies.isEmpty else { return }
        let filtered = unseenReplies.filter { !shouldSuppressLeadChildUnread($0.key) }
        if filtered.count != unseenReplies.count {
            unseenReplies = filtered
            UserDefaults.standard.set(ThreadLater.encode(unseenReplies), forKey: unseenKey)
        }
    }

    /// When each chat was last read, so a reply's notification still in
    /// Notification Center doesn't bring back one already read.
    private var readKey: String { MacScope.active("threads.readAt") }
    /// Notifications delivered before New Replies read them are left out:
    /// what they announce may have been read long since.
    private var notesSinceKey: String { MacScope.active("threads.unseenNotesSince") }

    /// A reply ended; unless its chat is on screen, it waits under New Replies.
    func noteReplyEnded(_ id: String, at: Date = .now) {
        guard !isAside else { return }
        // Ended in front of the person: read, on the other devices too.
        guard visibleThread?.threadId != id else { return postRead(id) }
        guard !shouldSuppressLeadChildUnread(id) else { return }
        if unseenReplies.isEmpty { loadUnseenReplies() }
        if let had = unseenReplies[id], had >= at { return }
        unseenReplies[id] = at
        UserDefaults.standard.set(ThreadLater.encode(unseenReplies), forKey: unseenKey)
    }

    private static func ceilToSecond(_ date: Date) -> Date {
        Date(timeIntervalSince1970: ceil(date.timeIntervalSince1970))
    }

    func markReplySeen(_ id: String) {
        guard !isAside else { return }
        var read = ThreadLater.decode(UserDefaults.standard.string(forKey: readKey) ?? "")
        read[id] = Self.ceilToSecond(.now)
        let known = Set(threads.map(\.id))
        if !known.isEmpty { read = read.filter { known.contains($0.key) } }
        UserDefaults.standard.set(ThreadLater.encode(read), forKey: readKey)
        PushCenter.removeReplyNotifications(threadId: id)
        // Read here, read on the computer and the other phones too
        // (Discord: Been, "已读的 Replies 电脑和移动端没有同步"): whenever
        // the chat changed since it was last read anywhere.
        let t = threads.first { $0.id == id }
        if unseenReplies[id] != nil || t.map({ ($0.readAt ?? .distantPast) < latestActivity($0) }) == true {
            postRead(id)
        }
        failedReplies.remove(id)
        guard unseenReplies[id] != nil else { return }
        unseenReplies[id] = nil
        UserDefaults.standard.set(ThreadLater.encode(unseenReplies), forKey: unseenKey)
    }

    private func postRead(_ id: String) {
        guard !id.hasPrefix("draft-"), let api else { return }
        Task { try? await api.markRead(id) }
    }

    /// thread_read: the chat was read on another device.
    func noteReadElsewhere(_ id: String) {
        var read = ThreadLater.decode(UserDefaults.standard.string(forKey: readKey) ?? "")
        read[id] = Self.ceilToSecond(.now)
        UserDefaults.standard.set(ThreadLater.encode(read), forKey: readKey)
        PushCenter.removeReplyNotifications(threadId: id)
        if unseenReplies.isEmpty { loadUnseenReplies() }
        guard unseenReplies[id] != nil else { return }
        unseenReplies[id] = nil
        UserDefaults.standard.set(ThreadLater.encode(unseenReplies), forKey: unseenKey)
    }

    /// Replies that ended while the app was closed or asleep: no code ran
    /// for their push, but the notification is still in Notification
    /// Center. Coming to the front, each one not yet read puts its chat
    /// under New Replies, as the live socket would have.
    func takeDeliveredReplies() {
        guard let mac = pairing?.pushKey else { return }
        UNUserNotificationCenter.current().getDeliveredNotifications { notes in
            let found: [DeliveredReply] = notes.compactMap { n in
                guard let info = PushInfo(n.request.content.userInfo), info.kind == "reply", info.paneId == nil, info.mac == nil || info.mac == mac else { return nil }
                return DeliveredReply(threadId: info.threadId, at: n.date)
            }
            DispatchQueue.main.async {
                MainActor.assumeIsolated {
                    guard let app = AppDelegate.app, app.pairing?.pushKey == mac else { return }
                    app.noteDeliveredReplies(found)
                }
            }
        }
    }

    func noteDeliveredReplies(_ found: [DeliveredReply]) {
        let defaults = UserDefaults.standard
        guard let since = defaults.object(forKey: notesSinceKey) as? Date else {
            defaults.set(Date.now, forKey: notesSinceKey)
            return
        }
        guard !found.isEmpty else { return }
        var read = ThreadLater.decode(defaults.string(forKey: readKey) ?? "")
        var readChanged = false
        let byId = Dictionary(threads.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
        for r in found where r.at > since {
            let thread = byId[r.threadId]
            if threadsLoaded && thread == nil {
                PushCenter.removeReplyNotifications(threadId: r.threadId)
                continue
            }
            let localRead = read[r.threadId] ?? .distantPast
            let serverRead = thread?.readAt ?? .distantPast
            if r.at <= max(localRead, serverRead) {
                PushCenter.removeReplyNotifications(threadId: r.threadId)
                let ceiled = Self.ceilToSecond(serverRead)
                if serverRead > localRead && ceiled > localRead {
                    read[r.threadId] = ceiled
                    readChanged = true
                }
                continue
            }
            noteReplyEnded(r.threadId, at: r.at)
        }
        if readChanged {
            UserDefaults.standard.set(ThreadLater.encode(read), forKey: readKey)
        }
    }
}

struct DeliveredReply: Sendable, Equatable {
    let threadId: String
    let at: Date
}

enum ThreadWaitingKind: Sendable, Equatable {
    case approval
    case question
}

#if DEBUG
extension AppModel {
    func devSeedUnseen(_ unseen: [String: Date]) {
        unseenReplies = unseen
    }

    func devSeedApprovals(_ threadIds: [String]) {
        pendingApprovals = threadIds.compactMap { PendingApproval(["requestId": .string("dev-\($0)"), "threadId": .string($0), "title": "Run a command"]) }
    }

    func devSeedSettings(_ json: JSONValue) {
        settings = AppSettings(json)
        foldingSaved = settings.folding
    }

    func devSeedPending(approvals: [PendingApproval] = [], questions: [PendingQuestion] = []) {
        pendingApprovals = approvals
        pendingQuestions = questions
    }

    /// Tests: deliver one handoff frame (a socket `show` / `resolved`) the
    /// way the approval / question socket task would.
    func devDeliverApproval(_ e: HandoffEvent) { handleApproval(e) }
    func devDeliverQuestion(_ e: HandoffEvent) { handleQuestion(e) }

    func devSeedLeadChildren(_ ids: Set<String>) {
        leadChildIds = ids
        pruneSuppressedLeadChildUnseen()
    }

    /// Design mockups: agents from a stand-in Mac, no pairing.
    /// A fixed chat list with no Mac behind it (DevThreadsSurface).
    func devSeedThreads(_ threads: [ChatThread], workspaces: [Workspace], labels: [ThreadLabel] = []) {
        replaceThreads(threads.filter { !$0.isHidden })
        self.workspaces = workspaces
        self.threadLabels = labels
        threadsLoaded = true
        status = .online
    }

    /// The model sheet with no Mac behind it (ALMA_DEV_SCREEN=models).
    func devSeedModels(_ models: [ModelInfo], selected: String, effort: String) {
        self.models = models
        selectedModel = selected
        reasoningEffort = effort
    }

    /// ALMA_DEV_HERDR_PAIRED=1: the stand-in Mac and its peers as paired
    /// computers, so the device menu lists them.
    func devSeedPairings(_ here: Pairing) {
        pairing = here
        pairings = [here] + devPeers
    }

    func devUsePeer(_ pairing: Pairing, _ model: AgentsModel, snapshot: JSONValue?) {
        devPeers.append(pairing)
        if let snapshot { model.devShow(snapshot) }
        peerAgents[pairing.id] = model
        model.start()
    }

    func devUseAgents(_ model: AgentsModel, snapshot: JSONValue?) {
        if let snapshot { model.devShow(snapshot) }
        agents?.stop()
        agents = model
        model.start()
    }

    /// The stand-in Mac's /ws/threads, read the way a paired Mac's is
    /// (ALMA_DEV_SCREEN=board: its `board_changed` events).
    func devListen(_ backend: any Backend) {
        let socket = ThreadSocket(backend: backend)
        self.socket = socket
        status = .online
        eventTask?.cancel()
        eventTask = Task { [weak self] in
            let events = await socket.events()
            await socket.start()
            for await e in events {
                guard let self, !Task.isCancelled else { return }
                self.handle(e)
            }
        }
    }
}
#endif

// MARK: - Side chats on another computer

/// A side chat about an agent on a paired computer that is not on screen
/// runs in that computer's own Alma: the session, its folder and the models
/// are there, and its desktop shows the same side chats. Its page has an
/// AppModel of its own (`isAside`) over the link the agents list keeps to
/// that computer. It knows the side chats open on it and nothing else: no
/// chat list, notifications, bots or boards.
extension AppModel {
    /// What that computer says about chats an aside does not show.
    nonisolated static let asideSkips: Set<String> = [
        "lead_changed", "personal_state_changed", "bot_state_changed", "room_state_changed", "thread_read", "pats_updated",
        "legion_changed", "board_changed", "board_run_changed", "workspace_created", "workspace_updated", "workspace_deleted", "relay_sign_in",
    ]
    /// An Alma without side chats is asked again after this: it updates.
    nonisolated static let sideAnswerStays: TimeInterval = 300

    /// Whether `computer`'s Alma runs side chats; nil until it has said.
    func runsSideChats(_ computer: String) -> Bool? {
        guard let a = sideAnswers[computer], a.yes || Date().timeIntervalSince(a.at) < Self.sideAnswerStays else { return nil }
        return a.yes
    }

    @discardableResult
    func askRunsSideChats(_ computer: String) async -> Bool? {
        if let known = runsSideChats(computer) { return known }
        if let asking = sideAsking[computer] { return await asking.value }
        guard let api = api(on: computer) else { return nil }
        let asking = Task { @MainActor [weak self] () -> Bool? in
            // Not to be reached now says nothing about it.
            guard let list = try? await api.keepsSideChats() else { return nil }
            self?.sideAnswers[computer] = (list, Date())
            return list
        }
        sideAsking[computer] = asking
        let said = await asking.value
        sideAsking[computer] = nil
        return said
    }

    /// Waits for that answer, a moment at the most.
    func settleRunsSideChats(_ computer: String, within: Duration = .seconds(4)) async {
        await Self.wait(for: Task { await askRunsSideChats(computer) }, within: within)
    }

    /// The app `computer`'s side chats have, listening to it from here on.
    func aside(on computer: String) -> AppModel? {
        guard !isAside, let agents = peerAgents[computer], let api = api(on: computer),
              let pairing = peerPairings.first(where: { $0.id == computer }) else { return nil }
        let there = asides[computer] ?? AppModel(asideOf: self)
        asides[computer] = there
        if there.backend !== api.backend {
            there.closeAside()
            there.openAside(pairing, api: api, agents: agents)
        }
        there.wakeAside()
        // The ask may open one kept on the computer on screen instead.
        there.restAside()
        return there
    }

    private func openAside(_ pairing: Pairing, api: AlmaAPI, agents: AgentsModel) {
        self.pairing = pairing
        pairings = [pairing]
        backend = api.backend
        self.api = api
        self.agents = agents
        status = .connecting
        readMacPrefs(pairing.id)
        if let relay = api.backend as? RelayBackend {
            // Back, or moved between the relay and the LAN: dial now.
            let onRoute: @Sendable (TunnelRoute?, DirectRoad?) -> Void = { [weak self] r, _ in
                guard r != nil else { return }
                Task { @MainActor in
                    guard let self else { return }
                    await self.socket?.redialNow()
                    await self.questionSocket?.redialNow()
                    await self.approvalSocket?.redialNow()
                }
            }
            Task { [weak self] in
                let id = await relay.tunnel.observeRoute(onRoute)
                if let self, self.backend === relay { self.asideRoute = id } else { await relay.tunnel.removeRouteObserver(id) }
            }
        }
    }

    private func wakeAside() {
        asideRest?.cancel()
        asideRest = nil
        guard socket == nil, let backend else { return }
        listen(to: backend)
        Task { await readAside() }
    }

    /// Its models and settings, until they are here.
    private func readAside() async {
        if let asideReading { return await asideReading.value }
        let reading = Task { @MainActor [weak self] in
            var pause = 1.0
            while let self, let api = self.api, self.socket != nil {
                async let settings = try? api.settings()
                async let models = try? api.models()
                if let s = await settings, let m = await models, self.api === api {
                    self.adoptSettings(s)
                    if !m.isEmpty { self.models = m }
                    if self.selectedModel == nil || !m.contains(where: { $0.id == self.selectedModel }) {
                        self.selectedModel = s.defaultModel ?? m.first?.id
                    }
                    self.status = .online
                    return
                }
                try? await Task.sleep(for: .seconds(pause))
                pause = min(pause * 2, 10)
            }
        }
        asideReading = reading
        await reading.value
        if asideReading == reading { asideReading = nil }
    }

    /// A question asked as the page opens waits for the computer's models: a
    /// side chat made without one would not have the one picked there.
    func asideReady() async {
        guard isAside, models.isEmpty else { return }
        await Self.wait(for: Task { await readAside() }, within: .seconds(8))
    }

    /// The last side chat on it was closed: it stops listening, unless one
    /// opens again soon.
    private func restAside() {
        guard isAside, socket != nil, threadModels.isEmpty, asideRest == nil else { return }
        asideRest = Task { @MainActor [weak self] in
            try? await Task.sleep(for: Self.asideRests)
            guard !Task.isCancelled, let self else { return }
            self.asideRest = nil
            if self.threadModels.isEmpty { _ = self.stopListening() }
        }
    }

    /// The computer is on screen now, or no longer paired.
    private func closeAside() {
        guard backend != nil else { return }
        asideRest?.cancel()
        asideRest = nil
        let quiet = stopListening()
        if let relay = backend as? RelayBackend, let id = asideRoute {
            Task { await quiet.value; await relay.tunnel.removeRouteObserver(id) }
        }
        asideRoute = nil
        // Its models reach nothing from here on.
        pairing = nil
        pairings = []
        agents = nil
        api = nil
        backend = nil
        threadModels = [:]
        lastSideChats = [:]
        status = .unpaired
    }

    /// Returns when `work` has, or after `within`.
    private static func wait<T: Sendable>(for work: Task<T, Never>, within: Duration) async {
        let (done, c) = AsyncStream<Void>.makeStream()
        let ends = [Task { _ = await work.value; c.finish() }, Task { try? await Task.sleep(for: within); c.finish() }]
        for await _ in done {}
        ends[1].cancel()
    }
}

// MARK: - Presence of the other computers

extension AppModel {
    /// Asks about the paired computers not on screen, unless that was done
    /// in the last `minGap`: the device menus and Settings share one answer.
    func probePresence(minGap: Duration = .seconds(10)) async {
        let now = ContinuousClock.now
        if let t = presenceAskedAt, now - t < minGap { return }
        presenceAskedAt = now
        // Stand-in computers (ALMA_DEV_HERDR_PEERS) have their state set.
        let others = pairings.filter { $0.id != pairing?.id && !$0.id.hasPrefix("dev-") }
        await withTaskGroup(of: (String, PairingPresence?, MacIdentity?).self) { group in
            for p in others {
                group.addTask {
                    let r = await PairingPresenceProbe.probeWithIdentity(p.link)
                    return (p.id, r.presence, r.identity)
                }
            }
            for await (id, state, identity) in group {
                presence[id] = state
                // A LAN pairing names its computer here: one reached over
                // the relay too folds into a single row.
                if let identity { learnIdentity(identity, for: id) }
            }
        }
    }

    /// The line under a computer in a device menu: the one on screen says
    /// how its link is, the others what the relay last said; nil while
    /// nothing is known yet.
    func presenceLine(_ p: Pairing) -> String? {
        if p.id == pairing?.id {
            switch status {
            case .online: return String(localized: "Online")
            case .connecting: return String(localized: "Connecting…")
            case .offline, .unpaired: return String(localized: "Offline")
            }
        }
        switch presence[p.id] {
        case .online?: return String(localized: "Online")
        case .offline?: return String(localized: "Offline")
        case nil: return nil
        }
    }

    func devSetPresence(_ id: String, _ state: PairingPresence) { presence[id] = state }
}
