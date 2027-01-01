// Root screen: the thread list. Search, swipe actions, a new-chat button
// and a quiet connection line under the title.

import SwiftUI
import UIKit

enum ThreadsLayout: String, CaseIterable {
    case recents, projects
    /// The desktop GTD sidebar's arrangement: Favorites, the statuses, the labels.
    case gtd
    /// Tool-model semantic grouping of sessions.
    case smart
    var label: String {
        switch self {
        case .recents: String(localized: "Recents")
        case .projects: String(localized: "Projects")
        case .gtd: "GTD"
        case .smart: String(localized: "Smart")
        }
    }
}

/// A chat's page as the navigation stack makes it, for the reason `PanePage`
/// has: the same chat is the same page, however often the stack makes it.
private struct ThreadPage: View {
    let model: ThreadModel

    var body: some View { ChatView(model: model) }
}

struct ThreadsView: View {
    @AppEnvironment private var app
    @Environment(\.horizontalSizeClass) private var sizeClass
    /// The open pages: on a phone the whole stack; on an iPad (two
    /// columns) the first is the page beside the list and the rest are
    /// stacked over it in the detail column.
    @State private var path: [String] = []
    @State private var query = ""
    /// Chats deleted a moment ago: off the list while Undo is still on
    /// offer; the Mac deletes them when the toast goes.
    @State private var removed: Set<String> = []
    /// The list's sections, kept across renders that change nothing in
    /// them (a push, a pop, a toast): postmortem/374.
    @State private var listMemo = LayoutMemos<ListKey, ListSections>()
    /// The finger on the list, under which no row changes places.
    @State private var listHold = ListHold()
    /// Select mode: the chats picked, nil when it is off (ThreadPickBar).
    @State private var picking: Set<String>?
    @State private var pickMemo = ObservedMemo<Set<String>, ThreadPickMenu>()
    @AppStorage(MacScope.active("threads.later")) private var laterRaw = ""
    @State private var snoozing: ChatThread?
    @State private var toast: UndoNote?
    @State private var nextToast: UndoNote?
    @State private var renamingSmartCategory: SmartCategory?
    @State private var smartCategoryDraftName = ""
    /// ⌘K's panel is up.
    @State private var palette = false
    /// Bumped by ⌘F: the search field takes the keyboard.
    @State private var searchFocus = 0
    /// On a phone the search field waits above the list until the list is
    /// pulled down past its top (Discord: Alex).
    @State private var searchShown = false
    /// The field going with the rows as they scroll up from it.
    @State private var searchCollapse = BandCollapse(room: ThreadsView.searchRoom)
    /// Settings is shown by RootView, above this view's per-computer
    /// identity: another computer picked in it leaves Settings open.
    private var showSettings: Bool {
        get { app.settingsOpen }
        nonmutating set { app.settingsOpen = newValue }
    }
    /// The computer's desktop, a tap away rather than inside an agent pane.
    @State private var desktop: ScreenLiveModel?
    /// The phone's tab on show (SideTabs) and herdr's own stack, held out
    /// of this view's state: this body builds Alma's whole chat list, and
    /// each tab switch or agent page pushed ran it again (PM-393). Read in
    /// SideTabs and PhoneHerdrStack only.
    @State private var phoneTabs = PhoneTabsNav(side: ThreadsView.keptShown == .herdr ? .herdr : .alma)
    /// The phone's tab on show: Alma's stack or herdr's.
    private var phoneSide: SidebarSide {
        get { phoneTabs.side }
        nonmutating set { phoneTabs.side = newValue }
    }
    /// A phone's herdr tab: its own stack over herdr's list, as each tab of
    /// the system's tab bar has.
    private var herdrPath: [String] {
        get { phoneTabs.herdrPath }
        nonmutating set { phoneTabs.herdrPath = newValue }
    }
    /// The computer, opened from the tab bar's Remote Desktop.
    @State private var tabDesktop: ScreenLiveModel?
    /// True once the off-screen herdr list has mounted (either pre-warmed after
    /// first idle frame or immediately on first switch/drag).
    @State private var herdrWarmed = ThreadsView.keptShown == .herdr
    /// A Duo's herdr page goes live (and back to its frozen rows) once the
    /// slide has landed, not on the tap: going live rebuilds the whole list
    /// and its bar's menus, and on the tap that stalled the slide's first
    /// frames, half a second with a few hundred chats (PM-376). Nil until
    /// the list first shows: then it starts as the side does.
    @State private var duoHerdrLive: Bool?
    /// The bar stands along the right edge (iPhone Duo's outer display).
    @State private var rail = false
    @State private var reordering = false
    @State private var railNewTabs = HerdrNewTabState()
    @State private var creatingProject = false
    /// The project whose more folders are being edited.
    @State private var foldersOf: Workspace?
    /// Pairing another computer, from the device switcher.
    @State private var addingMac = false
    @State private var rename = RenameDraft()
    /// Alma's past conversations, for her row's menu.
    @State private var personalPast: [PersonalPastThread] = []
    /// Bots and rooms: their Manage and New Room sheets.
    @State private var managingBots = false
    @State private var orderingBots = false
    @State private var newRoom: NewRoomRequest?
    @State private var botsError: String?

    /// A tapped notification lands on its conversation, whatever was open:
    /// the stack becomes that one page, a sheet over it goes away.
    private func openRequestedThread() {
        guard let id = app.requestedThreadId else { return }
        app.requestedThreadId = nil
        let push = app.requestedPush
        app.requestedPush = false
        showSettings = false
        // Already open (the reply's notification, tapped after waiting on
        // the chat with the phone locked): stay where it is, the way back
        // with it. Made the one page over home, Back skipped the list.
        // On a phone, the tab on show first, then the other one.
        if sidebarLike, phoneSide == .herdr || herdrOnly, let kept = Self.stack(herdrPath, landingOn: id) {
            if herdrPath != kept { herdrPath = kept }
            return
        }
        if let kept = Self.stack(path, landingOn: id), !(sidebarLike && herdrOnly) {
            if sidebarLike { phoneSide = .alma }
            if path != kept { path = kept }
            return
        }
        if sidebarLike, let kept = Self.stack(herdrPath, landingOn: id) {
            phoneSide = .herdr
            if herdrPath != kept { herdrPath = kept }
            return
        }
        // Opened from a page (a card in Alma's conversation): over that
        // page, so Back returns to it.
        if push {
            if sidebarLike, phoneSide == .herdr {
                if herdrPath.last != id { herdrPath.append(id) }
            } else if path.last != id {
                path.append(id)
            }
            return
        }
        // Use herdr only: herdr's tab is the phone's one stack.
        if sidebarLike, herdrOnly {
            phoneSide = .herdr
            let target = id == AgentRoute.home ? [] : [id]
            if herdrPath != target { herdrPath = target }
            return
        }
        // The personal conversation is home itself, not a page over it.
        if personalHomeShown, id == PersonalThread.stored(for: app.pairing?.id) {
            phoneSide = .alma
            if !path.isEmpty { path = [] }
            return
        }
        // Beside the list it is the pinned Alma row's page.
        if personalEntryShown, id == PersonalThread.stored(for: app.pairing?.id) {
            if path != [PersonalRoute.home] { path = [PersonalRoute.home] }
            return
        }
        // herdr's list itself (All Computers, from the device menu): as
        // the switch over the list opens it.
        if id == AgentRoute.home {
            if sidebarLike {
                phoneSide = .herdr
                if !herdrPath.isEmpty { herdrPath = [] }
            } else {
                path = Self.agentsPath(path, overList: personalHomeShown)
            }
            return
        }
        // An agent's notification opens it over the agents list.
        // The agents' indexes, opened from the agents page's menu, too.
        let overAgents = id.hasPrefix(AgentRoute.panePrefix) || id.hasPrefix(AgentRoute.creatingPrefix) || id == AgentRoute.spaces || id == AgentRoute.allAgents || id == AgentRoute.boards || id == AgentRoute.legion || id == AgentRoute.archived || id.hasPrefix(AgentRoute.archivedPrefix)
        // A phone: over herdr's list, in its own tab.
        if sidebarLike {
            if overAgents {
                phoneSide = .herdr
                if herdrPath != [id] { herdrPath = [id] }
                return
            }
            phoneSide = .alma
        }
        let target = overAgents ? [AgentRoute.home, id] : overList(id)
        if path != target { path = target }
    }
    /// The stack for a chat opened while the chat list is showing. On a
    /// phone whose home is Alma's conversation the list is a page over it:
    /// the chat goes over the list, so Back returns to Recents, Projects or
    /// GTD, not to home (Discord: deentu). Elsewhere the chat takes the stack.
    private func overList(_ id: String) -> [String] {
        personalHomeShown && !Self.folds && path.first == PersonalRoute.threads ? [PersonalRoute.threads, id] : [id]
    }
    /// The stack for a requested page that is already on it: up to and
    /// including that page, the pages under it kept. nil when it isn't open.
    static func stack(_ path: [String], landingOn id: String) -> [String]? {
        guard let i = path.firstIndex(of: id) else { return nil }
        return Array(path.prefix(through: i))
    }

    /// A shortcut (Siri, the Action Button) lands on its page, whatever
    /// was open, the way a tapped notification does. Voice and Send go to
    /// Alma's conversation, whose composer then listens or sends.
    private func openPendingIntent() {
        guard let p = app.pendingIntent else { return }
        app.pendingIntent = nil
        guard !p.expired else { return }
        showSettings = false
        switch p.action {
        case .newChat:
            if sidebarLike { phoneSide = .alma }
            path = [app.newDraftThread()]
            app.composerIntent = p
        case .personalChat, .voiceChat, .send:
            if sidebarLike { phoneSide = .alma }
            openPersonal()
            app.composerIntent = p
        case .agents:
            if sidebarLike {
                phoneSide = .herdr
                herdrPath = []
            } else {
                path = Self.agentsPath(path, overList: personalHomeShown)
            }
        }
    }

    /// A reply's compose link (ComposeLink): its chat opens over the page
    /// the link was tapped on, so Back returns there, with the words in its
    /// composer after any draft of its own (takeShare), to read and send.
    private func openComposeLink() {
        guard let c = app.composeLink else { return }
        app.composeLink = nil
        showSettings = false
        let here = chatOnScreen
        let id: String
        switch c.target {
        case .new: id = app.newDraftThread()
        case .thread(let t): id = t
        case .here: id = here ?? app.newDraftThread()
        }
        if !c.text.isEmpty {
            let words = ShareInbox.Payload(id: "compose-\(c.id.uuidString)", text: c.text, files: [], at: Date())
            app.shareDraft = ShareDraft(threadId: id, payload: words)
        }
        // The chat on screen takes the words where it is.
        if id == here { return }
        app.requestedPush = true
        app.requestedThreadId = id
    }

    /// The chat whose page is on top, Alma's conversation as home too.
    private var chatOnScreen: String? {
        if let last = path.last, app.openThreadModel(last) != nil { return last }
        let personal = PersonalThread.stored(for: app.pairing?.id)
        if path.isEmpty && personalHomeShown || path.last == PersonalRoute.home { return personal }
        return nil
    }

    /// A share picked for a chat: that chat opens, and its composer takes
    /// the text and files (ComposerView.takeShare).
    private func placeShare(_ p: ShareInbox.Payload, in id: String?) {
        Haptics.impact(.light)
        let target = id ?? app.newDraftThread()
        app.shareDraft = ShareDraft(threadId: target, payload: p)
        app.pendingShare = nil
        showSettings = false
        if id == nil {
            path = [target]
        } else {
            app.requestedThreadId = target
        }
    }

    private func openPersonal() {
        if personalHomeShown {
            if !path.isEmpty { path = [] }
        } else if path != [PersonalRoute.home] {
            path = [PersonalRoute.home]
        }
    }

    @AppStorage("threads.layout") private var layout: ThreadsLayout = .recents
    /// Each project's chat filters (ProjectChatFilter), per paired computer:
    /// workspace ids are each computer's own.
    @AppStorage(MacScope.active(ProjectChatFilter.key)) private var projectFiltersRaw = ""
    @AppStorage(ChatListSort.projectsKey) private var projectsSortRaw: String?
    @AppStorage(ChatListSort.gtdKey) private var gtdSortRaw: String?
    private var projectsSort: ChatListSort { ChatListSort.projects(raw: projectsSortRaw, mac: app.projectThreadSort) }
    /// The projects the Projects layout keeps to, comma-joined ids (the
    /// desktop sidebar's footer filter, Discord: EC); empty shows them all.
    @AppStorage(MacScope.active("threads.projectScope")) private var projectScopeRaw = ""
    private var projectScope: Set<String> { Set(projectScopeRaw.split(separator: ",").map(String.init)) }
    /// The Mac sidebar's workspace the Projects layout keeps to (its id,
    /// "" for all), per paired computer: the strip under the layout switch
    /// (Discord: EC, the desktop's workspaces were missing on the phone).
    @AppStorage(MacScope.active("threads.space")) private var spaceRaw = ""
    private var currentSpace: SidebarSpace? { spaceRaw.isEmpty ? nil : app.settings.spaces.first { $0.id == spaceRaw } }
    /// The projects the list keeps to: a picked workspace's that are still
    /// on this computer (none left keeps it to nothing, as the desktop
    /// does, rather than reading as All), else the projects menu's.
    private var listScope: Set<String> {
        guard let sp = currentSpace else { return projectScope }
        let known = Set(app.workspaces.map(\.id) + [ThreadGrouping.uncategorized])
        let ids = Set(sp.projects).intersection(known)
        return ids.isEmpty ? [Self.noProjects] : ids
    }
    private static let noProjects = "\u{0}none"
    /// Where each layout was left.
    @State private var places = ListPlaces()
    /// The day the list's day names are told from.
    @State private var today = Calendar.current.startOfDay(for: .now)
    @State private var linesMemo = LayoutMemos<LinesKey, ListLines>()
    @State private var openLinesMemo = ObservedMemo<LinesKey, ListLines>()
    @State private var sectionsVersion = Counter()
    @State private var creatingBot = false
    @Namespace private var spaceMark
    /// Collapsed project ids, kept per phone (it is a reading preference,
    /// not something to sync with the Mac's sidebar).
    /// Folded projects, per paired computer (MacScope): workspace ids are each computer's own.
    private let collapsedKey = MacScope.active("threads.collapsedProjects")
    @State private var collapsed: Set<String> = Set(UserDefaults.standard.stringArray(forKey: MacScope.active("threads.collapsedProjects")) ?? [])
    /// Groups showing every chat rather than the recent five ("Show all").
    /// Only for this look at the card: collapsing the project, or leaving
    /// the list, folds it back to the recent five.
    @State private var revealed: Set<String> = []
    /// Leads whose fold was flipped by hand this run; the rest follow the
    /// computer's ui.foldLeadThreads (Discord: jym).
    @State private var leadFlips: [String: Bool] = [:]
    @State private var revealCoveredAt: Date?
    /// Pull-to-refresh, by hand: the system control would sit above the
    /// title, but the list is what is reloading, so the spinner belongs at
    /// the top of the list, and only the list moves under the fixed
    /// chrome (title, search, layout switch). The first row reports where
    /// it sits against the bottom of that chrome; past the threshold the
    /// pull is armed, and letting go (the offset falling back) starts the
    /// refresh.
    @State private var listTop: CGFloat = 0
    @State private var pullArmed = false
    @State private var refreshing = false
    @State private var refreshRound = 0
    private let pullThreshold: CGFloat = 84
    /// How far past the list's top a pull shows a phone's search field:
    /// well short of a refresh, which a longer pull still starts.
    private static let searchRevealPull: CGFloat = 36
    /// The room a phone's search field takes over the list: the field and
    /// the gap under it.
    static let searchRoom: CGFloat = 42
    /// A phone's search field is over the list, and the list keeps room
    /// for it at its top.
    private var searchInList: Bool { sidebarLike && (searchShown || searching) }
    @FocusState private var phoneSearchFocused: Bool

    /// A phone's search field, over the list once pulled down to.
    private var phoneSearchField: some View {
        SidebarSearchField(query: $query, focused: $phoneSearchFocused, identifier: "threadsSearch") {
            query = ""
            phoneSearchFocused = false
            withAnimation(Motion.snappy) { searchShown = false }
        }
        .onChange(of: phoneSearchFocused) { _, focused in
            if !focused, query.isEmpty { withAnimation(Motion.snappy) { searchShown = false } }
        }
        .onChange(of: path.last) { _, _ in if phoneSearchFocused { phoneSearchFocused = false } }
    }
    private let refreshRoom: CGFloat = 36

    /// Tap: a new chat. Hold: a new chat in a project.
    private var composeMenu: some View { composeMenu(titled: false) }

    /// `titled` down a rail: folded into the system's "…", it goes by its
    /// title (postmortem 643).
    private func composeMenu(titled: Bool) -> some View {
        Menu {
            ForEach(projects) { ws in
                Button { newChat(in: ws.id) } label: { Label { Text(ws.displayName) } icon: { MenuGlyph.folder } }
            }
            Button { newChat(in: nil, noProject: true) } label: { Label("No project", systemImage: "tray") }
            Divider()
            Button { newLead() } label: {
                Label(String(localized: "lead.new", defaultValue: "New Lead"), systemImage: "point.3.connected.trianglepath.dotted")
            }
            .accessibilityIdentifier("threadsNewLead")
            Button { creatingProject = true } label: { Label("New Project…", systemImage: "folder.badge.plus") }
        } label: {
            if titled {
                Label("New Chat", systemImage: "square.and.pencil")
            } else {
                Label("New Chat", systemImage: "square.and.pencil").labelStyle(.iconOnly)
            }
        } primaryAction: {
            newChat(in: nil)
        }
        .accessibilityIdentifier("threadsNewChat")
        .disabled(!app.status.isOnline)
    }

    /// The list over Alma's home on a phone draws its header as part of
    /// the page, its bar hidden like the home's. In the bar, iOS 26 moved
    /// the leading group (back, gear, the computer's name) in a layer of
    /// its own: on a swipe the rows went with the finger and the group
    /// followed half a beat behind (Discord: Been, "只有这组元素慢半拍").
    private var headerInPage: Bool { personalHomeShown && !split }

    /// Back, Settings and the computer's name; then the screen, herdr and
    /// (before iOS 26) the new-chat menu. The home's round glass buttons.
    private var listHeader: some View {
        HStack(spacing: 8) {
            headerButton("Back", symbol: "chevron.left") { if !path.isEmpty { path.removeLast() } }
            // The computer whose chats these are, by name; a tap switches
            // to another (Discord: Alex). Settings, the screen and herdr
            // went to the foot and to the switch under this.
            RouteTitleMenu(title: deviceTitle, quiet: true) {
                MacSwitcherItems(showsRoute: true) { addingMac = true }
            }
            .padding(.leading, 4)
            Spacer(minLength: 8)
            // Settings and a new chat, as herdr's tab has its
            // More and New Tab: the foot is the tab bar's.
            PageHeaderGroup {
                settingsButton.pageHeaderGlyph()
                composeMenu.pageHeaderGlyph()
            }
        }
        .padding(.leading, Theme.Spacing.gutter)
        .padding(.trailing, Theme.Spacing.gutter)
        .padding(.top, 2)
        .padding(.bottom, 8)
    }

    /// A list beside the page has no title of its own, its bar holding only
    /// buttons: the computer's name and how the link to it stands head the
    /// list, as they head a phone's. Opened out, a foldable said nowhere
    /// whether the computer was reached (Discord: CHENTUOYAN).
    private var computerRow: some View {
        RouteTitleMenu(title: deviceTitle, quiet: true) {
            MacSwitcherItems(showsRoute: true) { addingMac = true }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, ChatHome.margin)
        .padding(.bottom, 4)
    }

    private var settingsButton: some View {
        Button {
            Haptics.selection()
            showSettings = true
        } label: {
            Label { Text("Settings") } icon: { Image(systemName: "gearshape").desktopUpdateDot() }
        }
        .accessibilityIdentifier("threadsSettings")
    }

    private func headerButton(_ label: LocalizedStringKey, symbol: String, _ action: @escaping () -> Void) -> some View {
        headerButton(label, action: action) { Image(systemName: symbol) }
    }

    private func headerButton<Glyph: View>(_ label: LocalizedStringKey, action: @escaping () -> Void, @ViewBuilder glyph: () -> Glyph) -> some View {
        Button {
            Haptics.selection()
            action()
        } label: {
            glyph()
                .font(.system(size: 17, weight: .medium))
                .foregroundStyle(Theme.Personal.ink)
                .frame(width: 44, height: 44)
                .personalGlass(Circle())
                .contentShape(Circle())
        }
        .buttonStyle(.pressable)
        .accessibilityLabel(label)
    }

    /// The system's search field along the bottom, with the new-chat
    /// button beside it, as Mail does (a phone's list only).
    private var bottomBar: Bool {
        if #available(iOS 26.0, *) { return !usesSplit }
        return false
    }

    /// A phone's list is laid out as the desktop's sidebar (Discord: Alex,
    /// SideSwitch.swift): the computer's name on top and the side switch
    /// under it, Settings and the layout at the foot on the left, the new
    /// chat on the right, and the search field only once pulled down to.
    private var sidebarLike: Bool { !usesSplit }

    /// The computer whose chats these are.
    private var deviceTitle: String { app.switcherTitle ?? app.pairing?.title ?? "Alma" }

    /// Goes to a side: on a phone, its tab (SideTabs); on a Duo, an iPad,
    /// the agents' list in the list's place, or the chats back.
    private func pickSide(_ side: SidebarSide) {
        switch side {
        case .screen:
            openTabDesktop()
        case .herdr:
            if sidebarLike {
                phoneSide = .herdr
                return
            }
            var t = Transaction()
            t.disablesAnimations = true
            withTransaction(t) { path = Self.agentsPath(path, overList: personalHomeShown) }
        case .alma:
            if herdrOnly { return }
            if sidebarLike {
                phoneSide = .alma
                return
            }
            var t = Transaction()
            t.disablesAnimations = true
            withTransaction(t) {
                if path.last == AgentRoute.home, path.count >= 2, path[path.count - 2] == PersonalRoute.threads {
                    path.removeLast()
                } else {
                    path = personalHomeShown ? [PersonalRoute.threads] : []
                }
            }
        }
    }

    /// The tab bar's Remote Desktop: the computer, over whichever tab.
    private func openTabDesktop() {
        guard app.status.isOnline, app.hasScreen() else { return }
        Haptics.selection()
        tabDesktop = ScreenLiveModel(app: app)
    }

    /// Projects a new chat can be started in: root, durable workspaces.
    private var projects: [Workspace] {
        app.orderedProjects
    }

    private var searching: Bool { !query.trimmingCharacters(in: .whitespaces).isEmpty }

    private var filtered: [ChatThread] {
        let q = query.trimmingCharacters(in: .whitespaces)
        // Beside the list the personal conversation has its own row on top.
        let personal = personalEntryShown ? PersonalThread.stored(for: app.pairing?.id) : nil
        let all = personal.map { id in app.threads.filter { $0.id != id } } ?? app.threads
        let later = later
        // A chat put off is under Later, but a search still finds it.
        // One that asks for you, or has answered, is always listed, with what
        // it wants at the end of its row (Discord: Been: a chat that left its
        // group while a reply waited read as lost).
        let calls = Set((needsYou + newReplies).map(\.id))
        // An archived chat is off Chats and Projects, as on the desktop: GTD
        // lists it under Archived, the Archived row at the foot opens the
        // rest, and a search still finds it (Discord: Shrimp).
        let keepsArchived = layout == .gtd
        // Rooms and bots' 1:1 chats are in the cards on top (Discord: yetone,
        // "为什么有两个 all").
        let inCards = q.isEmpty && botsListed ? BotsSidebar.cardThreadIds(bots: app.bots.bots, rooms: app.bots.rooms) : []
        let base = all.filter { t in
            !removed.contains(t.id) && !inCards.contains(t.id)
                && (!q.isEmpty || calls.contains(t.id) || (later[t.id] == nil && (keepsArchived || !t.isArchived)))
        }
        // Background runs are off the list (the foot has a row for them),
        // unless the reader kept one; a search finds them.
        guard !q.isEmpty else { return base.filter { calls.contains($0.id) || !Self.tucked($0, favorited: app.isFavorited($0)) } }
        let search = ChatSearch(q, projects: app.threadProjects)
        return base.filter(search.finds)
    }

    /// What `rows` lays out, worked out over every chat.
    struct ListSections {
        /// Which working-out this is: a new one, new lines (`listLines`).
        var version = 0
        var shown: [ChatThread] = []
        var needs: [ChatThread] = []
        var replies: [ChatThread] = []
        var scope: Set<String> = []
        var grouped: [ThreadGrouping.Group] = []
        var gtd: [ThreadGrouping.GTDSection] = []
        var smart: [SmartSection] = []
        var pinned: [ChatThread] = []
        /// Each project card's chats, nested (no filter on it).
        var nestedGroups: [String: [ThreadGrouping.NestedThread]] = [:]
        /// Recents' chats, nested.
        var nestedShown: [ThreadGrouping.NestedThread] = []
        var backgroundCount = 0
        var archivedCount = 0
        /// The Later section's chats, soonest first.
        var laterShown: [ChatThread] = []
        /// When each bot's and room's chat last moved: the faces' order.
        var spoke: [String: Date] = [:]
    }

    struct SmartSection: Equatable {
        let id: String
        let category: SmartCategory?
        let title: String
        let symbol: String
        let threads: [ChatThread]
    }

    /// The view's own state `ListSections` reads; the model's is tracked.
    struct ListKey: Equatable {
        var query: String
        var removed: Set<String>
        var later: [String: Date]
        var layout: ThreadsLayout
        var personalEntryShown: Bool
        var personalId: String?
        var projectScopeRaw: String
        var spaceRaw: String
        var projectsSortRaw: String?
        var gtdSortRaw: String?
        var smartState: SmartCategoriesState
    }

    private var listSections: ListSections {
        let key = ListKey(query: query, removed: removed, later: later, layout: layout,
                          personalEntryShown: personalEntryShown,
                          personalId: personalEntryShown ? PersonalThread.stored(for: app.pairing?.id) : nil,
                          projectScopeRaw: projectScopeRaw, spaceRaw: spaceRaw,
                          projectsSortRaw: projectsSortRaw, gtdSortRaw: gtdSortRaw,
                          smartState: layout == .smart ? app.smartCategories : .empty)
        return listMemo[layout](key, hold: listHold) { workOutSections() }
    }

    private func workOutSections() -> ListSections {
        var s = ListSections()
        sectionsVersion.bump()
        s.version = sectionsVersion.value
        let faces = Set(app.bots.bots.compactMap(\.dmThreadId) + app.bots.rooms.map(\.threadId))
        if !faces.isEmpty { for t in app.threads where faces.contains(t.id) { s.spoke[t.id] = t.updatedAt } }
        let later = later
        if !later.isEmpty {
            s.laterShown = app.threads.filter { later[$0.id] != nil && !removed.contains($0.id) }.sorted { later[$0.id]! < later[$1.id]! }
        }
        s.shown = filtered
        s.needs = needsYou
        s.replies = newReplies
        s.scope = searching ? [] : listScope
        if layout == .projects {
            let scope = s.scope
            s.grouped = ThreadGrouping.groups(threads: s.shown, workspaces: app.workspaces, order: app.projectOrder, threadOrder: app.settings.projectThreadOrder, threadSort: app.projectThreadSort, sort: projectsSort, isFavorited: app.isFavorited)
                .filter { scope.isEmpty || scope.contains($0.id) }
            s.pinned = pinned
            if s.grouped.contains(where: \.isProject) || !scope.isEmpty {
                for g in s.grouped { s.nestedGroups[g.id] = ThreadGrouping.nested(g.threads) }
            } else {
                s.nestedShown = ThreadGrouping.nested(s.shown)
            }
        } else if layout == .gtd {
            s.gtd = ThreadGrouping.gtdSections(threads: s.shown, labels: app.threadLabels, sort: ChatListSort.gtd(raw: gtdSortRaw), isFavorited: app.isFavorited, activeLeadIds: app.activeLeadIds, subagentWorkingIds: app.subagentWorkingIds)
        } else if layout == .smart {
            let grouped = app.smartCategories.group(s.shown, id: \.id)
            var secs: [SmartSection] = grouped.buckets.map { b in
                SmartSection(id: b.category.id, category: b.category, title: b.category.name, symbol: b.category.symbol, threads: b.items)
            }
            if !grouped.uncategorized.isEmpty {
                secs.append(SmartSection(id: "__uncategorized__", category: nil, title: String(localized: "Uncategorized"), symbol: "square.stack.3d.up", threads: grouped.uncategorized))
            }
            s.smart = secs
        } else {
            s.nestedShown = ThreadGrouping.nested(s.shown)
        }
        s.backgroundCount = searching ? 0 : backgroundSessions.count
        s.archivedCount = archivedCount
        return s
    }

    /// Whether a Lead's chats are folded under it in the list.
    private func leadFolded(_ id: String, isLead: Bool) -> Bool { leadFlips[id] ?? (isLead && app.foldLeadThreads) }

    /// `items` with each folded Lead's chats left out; a search lists every
    /// match, with no fold to flip.
    private func foldLeads(_ items: [ThreadGrouping.NestedThread], openId: String?, keep: Set<String>) -> [ThreadGrouping.NestedThread] {
        if searching { return items.map { var n = $0; n.kids = 0; return n } }
        return ThreadGrouping.foldLeads(items, isFolded: { leadFolded($0.thread.id, isLead: $0.isLead) }, openId: openId, keep: keep)
    }

    /// Off the main list: a background run nobody favorited or pinned.
    fileprivate static func tucked(_ t: ChatThread, favorited: Bool) -> Bool {
        t.isBackgroundRun && !favorited && t.sidebarPinSlot == nil
    }

    /// What the Archived row counts: off the list outside GTD.
    private var archivedCount: Int {
        layout == .gtd ? 0 : app.threads.lazy.filter(\.isArchived).count
    }

    /// What the "Background sessions" row opens.
    private var backgroundSessions: [ChatThread] {
        app.threads.filter { Self.tucked($0, favorited: app.isFavorited($0)) }
    }

    private func isFolded(_ g: ThreadGrouping.Group) -> Bool { collapsed.contains(g.id) && !searching }

    private var pinned: [ChatThread] { searching ? [] : ThreadGrouping.pinned(app.threads) }

    private func setCollapsed(_ id: String, _ on: Bool) {
        Haptics.selection()
        withAnimation(Motion.snappy) {
            if on { collapsed.insert(id) } else { collapsed.remove(id) }
            // Reopened, the card starts again from the recent five.
            if on { revealed.remove(id) }
        }
        UserDefaults.standard.set(Array(collapsed).sorted(), forKey: collapsedKey)
    }

    private func setAllCollapsed(_ ids: [String], _ on: Bool) {
        Haptics.selection()
        withAnimation(Motion.snappy) {
            if on { collapsed.formUnion(ids); revealed.subtract(ids) } else { collapsed.subtract(ids) }
        }
        UserDefaults.standard.set(Array(collapsed).sorted(), forKey: collapsedKey)
    }

    /// `noProject`: start it in the "No project" group. A plain nil lets
    /// the Mac file it under its default project, if one is set.
    private func newChat(in workspaceId: String?, noProject: Bool = false) {
        // Open the page now; the server row is created behind it so a
        // slow relay never holds the tap.
        Haptics.impact(.light)
        // Whatever was open beside the list on an iPad gives way; on a
        // phone the list only shows with nothing open.
        path = overList(app.newDraftThread(workspaceId: workspaceId, noProject: noProject))
    }

    /// A new lead: a chat in Lead mode, which splits the goal it is given
    /// into threads. Lead mode goes on as its row is made.
    private func newLead() {
        Haptics.impact(.light)
        let id = app.newDraftThread()
        app.openThreadModel(id)?.startsLead = true
        path = overList(id)
    }

    /// A new chat in a group's card: its project, or no project at all.
    /// The list went off screen (a chat pushed over it on a phone, the
    /// agents list in its place): back within a minute the cards stay as
    /// they were; later, every card folds back to the recent five.
    private func forgetRevealed() {
        if revealCoveredAt == nil { revealCoveredAt = Date() }
    }

    private func listUncovered() {
        if !ThreadGrouping.keepsRevealed(coveredAt: revealCoveredAt), !revealed.isEmpty { revealed = [] }
        revealCoveredAt = nil
    }

    private func toggleRevealed(_ id: String) {
        Haptics.selection()
        withAnimation(Motion.snappy) {
            if revealed.contains(id) { revealed.remove(id) } else { revealed.insert(id) }
        }
    }

    private func pulled(to y: CGFloat) {
        guard listTop > 0 else { return }
        // From where the rows rest: under the band, or under the search
        // field over the list's top.
        let d = y - listTop - (searchInList ? Self.searchRoom : 0)
        // A phone's search field: pulled down to past the list's top it
        // shows; scrolled away from unused, it goes again (Discord: Alex),
        // up with the rows, as a system search bar goes (BandCollapse).
        // It was in the band and went with an animation: the band's foot
        // slid up under a held finger and every row lurched ahead of it
        // (X: @Alex540545947, "向上滑动搜索框会消失卡顿").
        if sidebarLike {
            if !searchShown, d > Self.searchRevealPull, searchCollapse.pulledByFinger {
                Haptics.selection()
                searchCollapse.reset()
                searchCollapse.makeRoom(true)
                withAnimation(Motion.snappy) { searchShown = true }
                return
            }
            if searchShown, !phoneSearchFocused, query.isEmpty {
                if searchCollapse.follow(d) {
                    // All the way under the band: it goes, and the list's
                    // room for it with it, the rows staying where they are.
                    searchCollapse.makeRoom(false)
                    withoutAnimation {
                        searchShown = false
                        searchCollapse.reset()
                    }
                }
            } else {
                searchCollapse.reset()
            }
        }
        guard !refreshing else { return }
        if !pullArmed, d > pullThreshold {
            pullArmed = true
            Haptics.impact(.light)
        } else if pullArmed, d < pullThreshold - 24 {
            pullArmed = false
            startRefresh()
        }
    }

    private func withoutAnimation(_ change: () -> Void) {
        var t = Transaction()
        t.disablesAnimations = true
        withTransaction(t, change)
    }

    private func startRefresh() {
        refreshRound += 1
        let round = refreshRound
        withAnimation(Motion.snappy) { refreshing = true }
        Task {
            let started = Date()
            await app.refreshThreads()
            // Long enough to read as "it refreshed", even on a fast relay.
            let remaining = 0.7 - Date().timeIntervalSince(started)
            if remaining > 0 { try? await Task.sleep(for: .seconds(remaining)) }
            endRefresh(round)
        }
        // A fetch stuck on a stalled link must not leave the spinner up:
        // the list still updates when the fetch lands.
        Task {
            try? await Task.sleep(for: .seconds(15))
            endRefresh(round)
        }
    }

    private func endRefresh(_ round: Int) {
        guard round == refreshRound, refreshing else { return }
        withAnimation(Motion.snappy) { refreshing = false }
    }

    /// Two columns: a regular-width window (an iPad, an open iPhone Duo),
    /// the list beside the open page.
    private var split: Bool { sizeClass == .regular }
    /// An iPhone Duo: its home is UIKit's own fold-aware containers
    /// (DuoHome), whatever it is held as.
    private static var folds: Bool { OrientationLock.isDuo }
    /// The list picks rows by their tags, the page shown beside it or
    /// pushed over it by the container.
    private var usesSplit: Bool { split || Self.folds }
    @State private var duo = DuoState()
    /// The window's width, for the list column: an open iPhone Duo held
    /// upright is regular width at under 700 points, where a full-width
    /// list would leave the page half the screen.
    @State private var width: CGFloat = 1024
    /// A sidebar with no room for all its buttons (an open iPhone Duo's,
    /// an iPad's): past that iOS folds the ones on the right, the Agents
    /// button first, into a "…" of its own. Read off the column as laid
    /// out: the split view can set it narrower than asked (an open Duo held
    /// sideways got 260 for 340).
    private var narrowBar: Bool {
        guard split else { return false }
        switch shownListRoom ?? BarRoom(listWidth) {
        case .tight: return true
        // Room for five, and all six are there: the computer's screen and
        // the agents. 340, an iPad's own width for the list, is in here, and
        // the Agents button was nowhere (Discord: Ian).
        case .five: return app.hasScreen() && herdrShown && !sidebarLike && !duoTabs
        case .all: return false
        }
    }

    /// How many buttons the list's bar has room for. Kept instead of the
    /// width: a width here changed on every frame of a resize and rebuilt
    /// the whole page each time.
    enum BarRoom {
        case tight, five, all
        init(_ width: CGFloat) { self = width < 330 ? .tight : width < 380 ? .five : .all }
    }
    @State private var shownListRoom: BarRoom?
    private var defaultListWidth: CGFloat { width < 820 ? max(260, (width * 0.4).rounded(.down)) : 340 }
    /// As wide as the list may be dragged: 40% of the window. Give the
    /// page less than the other 60% and the split view stops setting it
    /// beside the list, lays it full-window beneath the list instead, and
    /// doesn't come back when the list narrows again.
    private var maxListWidth: CGFloat { max(260, min(520, (width * 0.4).rounded(.down))) }
    /// The width the reader dragged the list to (0: never dragged), kept
    /// across launches; and, before iPadOS 26, the width while a drag is
    /// under way (from 26 on the drag goes to the split view directly).
    @AppStorage("threadListWidth") private var draggedListWidth: Double = 0
    @State private var dragListWidth: CGFloat?
    /// The split view under the list, given its width by hand (see
    /// SplitColumnWidth).
    @State private var listColumn = SplitColumnWidth()
    private var listWidth: CGFloat {
        let chosen: CGFloat = dragListWidth ?? (draggedListWidth > 0 ? CGFloat(draggedListWidth) : defaultListWidth)
        return min(max(chosen, 260), maxListWidth)
    }
    /// Whether the list is showing. Held here: left to itself, the split
    /// view hid the sidebar on every pick and then slid it straight back.
    @State private var columns: NavigationSplitViewVisibility = .all

    /// The list's highlighted row on an iPad: the page beside it. Picking
    /// a row opens that page alone, like the phone's list does.
    private var selection: Binding<String?> {
        Binding(get: { path.first }, set: { id in
            // On a Duo the list lets go of its row as it moves between
            // containers (folding, unfolding): that is not closing the page.
            if Self.folds, id == nil { return }
            steady { path = id.map { [$0] } ?? [] }
            if Self.folds { DuoHomeController.current?.bringPage() }
        })
    }

    /// The split view's visibility as shown or hidden only. On a pick the
    /// system writes `.doubleColumn` over `.all`, which mean the same with
    /// two columns, and iPadOS 27 animates that change as the sidebar
    /// shrinking and growing back. Only a real show or hide gets through.
    private var columnsShown: Binding<NavigationSplitViewVisibility> {
        Binding(get: { columns }, set: { v in
            let shown = v != .detailOnly
            if shown != (columns != .detailOnly) { columns = shown ? .all : .detailOnly }
        })
    }

    /// Swaps the page beside the list in place, the way Mail does: no
    /// animation for the columns to pick up and play out.
    private func steady(_ change: () -> Void) {
        var t = Transaction()
        t.disablesAnimations = true
        withTransaction(t, change)
    }

    /// The pages stacked over the first one in the detail column.
    private var detailPath: Binding<[String]> {
        Binding(get: { Array(path.dropFirst()) }, set: { path = Array(path.prefix(1)) + $0 })
    }

    @ViewBuilder
    private func page(_ id: String) -> some View {
        if id == PersonalRoute.threads {
            // A slide, not a zoom out of the search button: the zoom's
            // swipe-down dismiss starts on a scroll at the list's edge, and
            // when it is cancelled the home page's hidden bar sticks, so the
            // list is left with no title and no back button (Discord: deentu).
            // In from the left, where the button is (LeadingPush).
            threadList
        } else if id == PersonalRoute.home {
            // On a phone's stack (home set to the list, and a shortcut
            // opened Alma's conversation) the page has no bar to go back
            // with: its search circle leads to the list.
            let stacked = !usesSplit
            PersonalHomeView(onSearch: stacked ? { path = [] } : nil, onMemory: { path.append(PersonalRoute.memory) },
                             columnButton: stacked ? nil : personalColumnButton)
        } else if id == PersonalRoute.memory {
            MemoryView()
        } else if id == PersonalRoute.sessions {
            BackgroundSessionsView()
        } else if id == PersonalRoute.trash {
            RecentlyDeletedView()
        } else if id == PersonalRoute.archived {
            ArchivedThreadsView()
        } else if AgentRoute.isAgentPage(id) {
            // herdr's pages draw their headers too: pushed over the list's,
            // a bar of their own came in apart from the page.
            AgentRoute.page(for: id)
                .environment(\.agentsListCovered, path.last != id)
                .environment(\.chatHeaderInPage, headerInPage)
                .environment(\.sidebarSidePick, sidebarLike && id == AgentRoute.home ? { pickSide($0) } : nil)
                .environment(\.sidebarSettings, sidebarLike ? SidebarAction { showSettings = true } : nil)
                .environment(\.sidebarAddMac, sidebarLike ? SidebarAction { addingMac = true } : nil)
        } else {
            ThreadPage(model: app.threadModel(for: id))
                .environment(\.chatHeaderInPage, headerInPage)
        }
    }

    /// On an iPad the agents take the list's place: herdr's spaces and
    /// tabs beside the agent that's open, `[home, page, …]` in `path`.
    private var inAgents: Bool { path.first == AgentRoute.home }

    /// The stack the herdr button opens. On a phone whose home is Alma's
    /// conversation the chat list is a page over it: herdr goes over the
    /// list, so Back returns there, not to home (Discord: tangcuyu).
    /// Elsewhere the list is the root and herdr takes the stack.
    static func agentsPath(_ path: [String], overList: Bool) -> [String] {
        overList && path.first == PersonalRoute.threads ? [PersonalRoute.threads, AgentRoute.home] : [AgentRoute.home]
    }

    /// A row tapped in the agents list opens its page beside it, alone.
    private var agentsListPath: Binding<[String]> {
        Binding(get: { [] }, set: { ids in if let id = ids.last { path = [AgentRoute.home, id] } })
    }

    private var agentSelection: Binding<String?> {
        Binding(get: { path.count > 1 ? path[1] : nil }, set: { id in
            if Self.folds, id == nil { return }
            steady { path = [AgentRoute.home] + (id.map { [$0] } ?? []) }
            if Self.folds { DuoHomeController.current?.bringPage() }
        })
    }

    private var agentsDetailPath: Binding<[String]> {
        Binding(get: { Array(path.dropFirst(2)) }, set: { path = Array(path.prefix(2)) + $0 })
    }

    var body: some View {
        let _ = BodyStats.threadsPage &+= 1
        Group {
            if Self.folds {
                // The tabs down the outer display's rail; opened out, the
                // list's own Agents and Chats buttons, as an iPad's. The
                // home is built in the tab on show only: one DuoHome, its
                // side read off `path`.
                // One DuoHome, under the side picked; the other tab holds an
                // empty stack (an empty page would drop its tab).
                SideTabs(side: duoSide, alma: !herdrOnly || !duoHerdrTab, herdr: herdrShown, desktop: app.hasScreen(), screen: openTabDesktop) {
                    ZStack { if !duoHerdrTab { duoHome } }
                } herdrPage: {
                    ZStack { if duoHerdrTab { duoHome } }
                }
                .computerCover(item: $tabDesktop) { desktop in
                    ComputerSheet(live: desktop) { tabDesktop = nil }
                }
                .cut()
            } else if split {
                NavigationSplitView(columnVisibility: columnsShown) {
                    Group {
                        if inAgents { agentsList } else { threadList }
                    }
                    .overlay(alignment: .trailing) {
                        // The system's divider doesn't drag by touch: this does.
                        ColumnResizeHandle(width: listWidth, range: 260...maxListWidth) { w in
                            // Under the finger, every frame: straight onto
                            // the split view, not through this view's state.
                            // A state change here rebuilt the whole page
                            // (the list, and the chat beside it laid out
                            // again) per touch, and with herdr's list the
                            // edge moved a few times a second.
                            if #available(iOS 26, *) {
                                if !listColumn.live {
                                    listColumn.live = true
                                    listColumn.hold.inset = listColumn.hold.leading
                                }
                                listColumn.apply(w / max(width, 1))
                            } else {
                                dragListWidth = w
                            }
                        } commit: { w in
                            if listColumn.live {
                                listColumn.live = false
                                listColumn.hold.inset = nil
                                shownListRoom = BarRoom(w)
                            }
                            if w == 0 { listColumn.animateNext = true }
                            draggedListWidth = w
                            dragListWidth = nil
                        }
                    }
                    .background { SplitViewFinder(column: listColumn) }
                    .navigationSplitViewColumnWidth(listWidth)
                    .onChange(of: listWidth / max(width, 1), initial: true) { _, f in listColumn.apply(f) }
                    .onGeometryChange(for: BarRoom.self) { BarRoom($0.size.width) } action: { room in
                        // Folding the bar rebuilds the page: not under a
                        // moving finger, where it held the edge still for
                        // a beat. It folds when the finger lifts.
                        if !listColumn.live { shownListRoom = room }
                    }
                } detail: {
                    HeldDetail(hold: listColumn.hold) { detailColumn }
                }
                // The list stays beside the page, in portrait too, instead
                // of a panel over it.
                .navigationSplitViewStyle(.balanced)
                .cut()
            } else {
                // A phone: Alma's stack and herdr's, each its own tab. The
                // bar shows over the lists only: Alma's conversation and
                // every page pushed over a list have their own foot.
                let foot = path == (personalHomeShown ? [PersonalRoute.threads] : []) && (herdrShown || app.hasScreen())
                PhoneSideTabs(nav: phoneTabs, alma: !herdrOnly, herdr: herdrShown, herdrUnknown: shownLive == nil, desktop: app.hasScreen(), screen: openTabDesktop) {
                    NavigationStack(path: $path) {
                        rootPage
                            .navigationDestination(for: String.self) { id in page(id) }
                            // The chat list over her conversation comes in from
                            // the left, where its button is (Discord: 顺子).
                            .background(LeadingPush(firstIsLeading: { [personalHomeShown, path = $path] in
                                personalHomeShown && path.wrappedValue.first == PersonalRoute.threads
                            }, list: LeadingPush.List(mayCome: { [personalHomeShown, path = $path] in
                                personalHomeShown && path.wrappedValue.isEmpty
                            }, set: { [path = $path] on in
                                let to = on ? [PersonalRoute.threads] : []
                                if path.wrappedValue != to { path.wrappedValue = to }
                            })).frame(width: 0, height: 0))
                    }
                    // The tabs only over the list: her conversation and an
                    // open chat have their composer at the foot. Set on the
                    // stack, as a root page's own setting doesn't take. No
                    // bar for Alma alone: a server with no herdr either.
                    .toolbar(foot ? .visible : .hidden, for: .tabBar)
                    .onChange(of: foot, initial: true) { [phoneTabs] _, now in
                        if phoneTabs.almaFoot != now { phoneTabs.almaFoot = now }
                    }
                } herdrPage: {
                    herdrStack
                }
                .computerCover(item: $tabDesktop) { desktop in
                    ComputerSheet(live: desktop) { tabDesktop = nil }
                }
                .cut()
            }
        }
        .tint(Theme.accent)
        .overlay { paletteLayer }
        .onChange(of: app.keyRequest) { _, r in if let r { keyCommand(r.command) } }
        #if DEBUG
        .onChange(of: app.devSideRequest) { _, s in
            guard let s else { return }
            app.devSideRequest = nil
            pickSide(s)
        }
        .onAppear { app.devPhoneTabs = phoneTabs }
        #endif
        .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width = $0 }
        .cut()
        // A notification or a menu opens its page while the list is showing.
        // On a Duo the list can be off screen (an opened-out Duo held
        // upright hides it), and its own watch for these isn't running.
        .onChange(of: app.requestedThreadId) { _, _ in if (usesSplit && inAgents) || Self.folds || sidebarLike { openRequestedThread() } }
        // A shortcut's page; on a cold launch the intent ran before this.
        .task { openPendingIntent() }
        .onChange(of: app.pendingIntent) { _, _ in openPendingIntent() }
        .onChange(of: app.composeLink) { _, _ in openComposeLink() }
        // On a phone set to herdr only Alma's side, which watches for these
        // too, isn't there: its agents' notifications opened herdr's list and
        // no further (PM-423).
        .task { if Self.folds || sidebarLike { openRequestedThread() } }
        // Set to open on herdr, a cold launch goes straight to the agent
        // that was open last, over herdr's list (back leads there); set to
        // Chats, on the chat list over Alma's conversation.
        .task {
            guard !Self.launched else { return }
            Self.launched = true
            // Safe mode restores nothing: the page open last may be what
            // kept the app from opening.
            // herdr is no launch page while the phone uses Alma only.
            let page: LaunchPage = shown == .alma && launchPage == .herdr ? .home : launchPage
            guard !LaunchGuard.shared.safeMode, page != .home, app.requestedThreadId == nil, app.pendingIntent == nil, app.composerIntent == nil, path.isEmpty else { return }
            if page == .chats {
                if personalHomeShown { path = [PersonalRoute.threads] }
                return
            }
            if sidebarLike {
                phoneSide = .herdr
                if personalHomeShown { path = [PersonalRoute.threads] }
                herdrPath = lastAgentPage.isEmpty ? [] : [lastAgentPage]
            } else {
                path = [AgentRoute.home] + (lastAgentPage.isEmpty ? [] : [lastAgentPage])
            }
        }
        // Use herdr only, set on the computer (or once its settings arrive):
        // herdr's list is home; Alma's conversation and list are not shown.
        // Alma only: back to her side. Only once the computer has said so:
        // an agent's page asked for at launch (its notification) waits for
        // the answer on herdr's side (PM-423).
        .cut()
        .task(id: [shown, shownLive]) {
            if shownLive == .alma, sidebarLike, phoneSide == .herdr { phoneSide = .alma }
            guard herdrOnly else { return }
            if sidebarLike {
                phoneSide = .herdr
            } else if path.isEmpty {
                path = [AgentRoute.home]
            }
        }
        // Another computer picked while the chat list was open: its list,
        // not its home (this view is new for each computer).
        .task {
            if app.landOnChatList {
                app.landOnChatList = false
                if personalHomeShown, path.isEmpty { path = [PersonalRoute.threads] }
            }
            app.chatListOpen = path.first == PersonalRoute.threads
        }
        .onChange(of: shownLive, initial: true) { _, now in
            if let now, now != shownKept { shownKept = now }
        }
        .onChange(of: path) { old, now in
            // A page laid over Alma's home lets go of its keyboard. Left with
            // the focus, UIKit raises it again as home comes back, SwiftUI
            // isn't told, and the composer stays behind it (PM-701).
            if personalHomeShown, old.isEmpty, !now.isEmpty { hideKeyboard() }
            app.chatListOpen = now.first == PersonalRoute.threads
            // Written only when it changes: each write tells every
            // @AppStorage in the app, and herdr's list (with a dozen of them)
            // was built again on every switch (PM-376).
            var page: String?
            if let home = now.firstIndex(of: AgentRoute.home) {
                page = now[home...].last { $0.hasPrefix(AgentRoute.panePrefix) || $0.hasPrefix(AgentRoute.tabPrefix) } ?? ""
            }
            if let page, page != lastAgentPage { lastAgentPage = page }
        }
        #if DEBUG && targetEnvironment(simulator)
        // ALMA_DEV_AGENTS: start on the herdr list (screenshot runs), or on
        // a pane over it when set to its `herdr:<pane>` id.
        .task {
            guard let v = ProcessInfo.processInfo.environment["ALMA_DEV_AGENTS"] else { return }
            if sidebarLike {
                phoneSide = .herdr
                herdrPath = v.hasPrefix(AgentRoute.panePrefix) ? [v] : []
                return
            }
            path = [AgentRoute.home] + (v.hasPrefix(AgentRoute.panePrefix) ? [v] : [])
        }
        #endif
    }

    /// Home is the personal conversation (search opens the chat list); off,
    /// the list is home, as before. A phone's stack only: an iPad or a Duo
    /// keeps the list beside the page.
    @AppStorage("home.personal") private var personalHome = true
    @Namespace private var searchZoom
    @AppStorage(LaunchPage.key) private var launchPage: LaunchPage = .home
    /// The herdr pane or tab open last, for a launch that opens on herdr.
    /// Per paired computer: herdr's pane and tab ids are each computer's own.
    @AppStorage(MacScope.active("launch.lastAgentPage")) private var lastAgentPage = ""
    /// The launch page is opened once a run, not each time the list returns.
    private static var launched = false
    /// Safe mode (see LaunchGuard) opens on the list: Alma's conversation
    /// is the heaviest first page, and the one that hung iOS 27.0 at launch.
    private var personalHomeShown: Bool { personalHome && !usesSplit && !LaunchGuard.shared.safeMode && !herdrOnly }
    /// herdr is set up on the computer and not turned off in its Use setting.
    private var herdrShown: Bool { shown != .alma }
    /// The computer is set to Use herdr only (desktop hds_off.go; Discord:
    /// royce): the phone opens on herdr and has no Alma side. Only while
    /// herdr is there to show, so the app never opens on nothing.
    private var herdrOnly: Bool { shown == .herdr }
    @AppStorage(PhoneUse.key) private var phoneUse: PhoneUse = .computer
    /// Alma, herdr or both, as last seen on this computer until this
    /// launch's settings and herdr's answer are in: the app opens on the
    /// page it will stay on, not Alma's with every tab and then a jump
    /// (Discord: royce). Never seen: Alma's, as before herdr answers.
    private var shown: PhoneUse { shownLive ?? shownKept ?? .alma }
    private var shownLive: PhoneUse? {
        if phoneUse == .computer, !app.settingsKnown { return nil }
        return phoneUse.shown(app.settings, herdrAvailable: app.agents?.available)
    }
    @AppStorage(MacScope.active(PhoneUse.shownKey)) private var shownKept: PhoneUse?
    /// `shownKept`, read before the first frame for the side it opens on.
    private static var keptShown: PhoneUse? {
        if UserDefaults.standard.string(forKey: PhoneUse.key) == PhoneUse.alma.rawValue { return .alma }
        return UserDefaults.standard.string(forKey: MacScope.active(PhoneUse.shownKey)).flatMap(PhoneUse.init(rawValue:))
    }
    /// Two columns (an iPad, a Duo): the list stays home and the personal
    /// conversation is its first row, so it is never out of reach.
    private var personalEntryShown: Bool { personalHome && usesSplit }

    /// A Duo's home, in whichever tab is on show.
    private var duoHome: some View {
        DuoHome(list: duoList, detail: detailColumn,
                open: inAgents ? path.count > 1 : !path.isEmpty,
                deep: path.count > (inAgents ? 2 : 1),
                onPop: closePage, onState: { duo = $0 })
            .ignoresSafeArea()
            // The tab bar's own showing is DuoHomeController's: SwiftUI's
            // `.toolbar(_, for: .tabBar)` here never reached it (the bar
            // stayed up over an opened-out Duo's page).
    }

    /// A Duo's tab: the side its list column shows.
    private var duoSide: Binding<SidebarSide> {
        Binding(get: { duoHerdrTab ? .herdr : .alma }, set: { side in
            switch side {
            case .herdr: if !inAgents { path = [AgentRoute.home] }
            case .alma: if inAgents, !herdrOnly { path = [] }
            case .screen: openTabDesktop()
            }
        })
    }

    /// The tab bar on a Duo's rail: held shut, and opened out on its side
    /// (the rail down the right edge). It is the way between the sides
    /// there, and the bars leave their herdr, Chats and Control Computer
    /// buttons out, which said each thing twice beside it (photo,
    /// 2026-12-23 03:32). Opened out upright the system lays it across the
    /// bottom, over the page's composer, so there it is hidden
    /// (DuoHomeController) and those buttons are back. The same in a low
    /// window, half of a split screen.
    private var duoTabs: Bool { Self.folds && duo.tabs }
    /// The herdr tab holds the Duo's home. Without the tabs (opened out
    /// upright) one home stays in the Alma tab and its list slides between
    /// the sides (DuoSidePager): moved to the herdr tab, a fresh split came
    /// up with its overlaid list put away, so the list's herdr button left
    /// the list it was tapped in for an empty page.
    private var duoHerdrTab: Bool { inAgents && duoTabs }

    /// A phone's herdr tab: herdr's list, laid out as the chats' (the
    /// computer's name on top), with its pages pushed over it.
    private var herdrStack: some View {
        PhoneHerdrStack(nav: phoneTabs, headerInPage: headerInPage, lastPageKey: MacScope.active("launch.lastAgentPage"),
                        onBack: personalHomeShown && !herdrOnly ? { [phoneTabs, path = $path] in phoneTabs.side = .alma; path.wrappedValue = [] } : nil,
                        settings: { showSettings = true }, addMac: { addingMac = true }) { id in page(id) }
    }

    @ViewBuilder
    private var rootPage: some View {
        if personalHomeShown {
            PersonalHomeView(onSearch: { path.append(PersonalRoute.threads) }, searchZoom: searchZoom,
                             onMemory: { path.append(PersonalRoute.memory) })
                // The list's own watch isn't running under home: a tapped
                // notification (cold launch too) still lands on its chat.
                .task { openRequestedThread() }
                .onChange(of: app.requestedThreadId) { _, _ in openRequestedThread() }
        } else {
            threadList
        }
    }

    /// The page column: the open page, and the pages stacked over it.
    @ViewBuilder
    private var detailColumn: some View {
        if inAgents {
            NavigationStack(path: agentsDetailPath) {
                Group {
                    if path.count > 1 {
                        page(path[1]).id(path[1])
                    } else {
                        ContentUnavailableView {
                            Label {
                                Text("No agent open")
                            } icon: {
                                Image("HerdrMark").resizable().scaledToFit().frame(width: 48, height: 48)
                            }
                        } description: {
                            Text("Pick a chat on the left.")
                        }
                        .background(Theme.Surface.background.ignoresSafeArea())
                    }
                }
                .toolbar { duoLeading }
                .toolbar { herdrRailTools }
                .navigationDestination(for: String.self) { page($0).toolbar { herdrRailTools } }
            }
            // Here, not on the list: the sidebar may be put away.
            .modifier(HerdrNewTabAlerts(state: railNewTabs))
        } else {
            NavigationStack(path: detailPath) {
                Group {
                    if let first = path.first {
                        page(first).id(first)
                    } else {
                        ContentUnavailableView("No chat open", systemImage: "bubble.left.and.text.bubble.right",
                                               description: Text("Pick a chat, or start a new one."))
                            .background(Theme.Surface.background.ignoresSafeArea())
                    }
                }
                .toolbar { duoLeading }
                // The rail's order: of two toolbars the outer one's
                // buttons come first, and New Chat stands under the gear
                // here as it does with a chat open.
                .toolbar { railTools }
                .toolbar { emptyPageTools }
                .navigationDestination(for: String.self) { page($0).toolbar { railTools } }
            }
            .computerCover(item: held($desktop, onPage: true)) { desktop in
                ComputerSheet(live: desktop) { self.desktop = nil }
            }
            .addMacSheet(held($addingMac, onPage: true))
            .apartSheet(isPresented: held($creatingProject, onPage: true)) { newProjectSheet }
        }
    }

    /// A Duo's list column: the chats and the agents both kept alive, slid
    /// between as the phone's sidebar is (SidePager). Swapping one for the
    /// other built the whole agents page on the tap that opened it, and the
    /// whole chat list (its avatars, its badges) on the tap back: a frozen
    /// beat each way, then a cut.
    @ViewBuilder private var duoList: some View {
        if duoTabs {
            // Under the rail's tabs each tab holds its own list alone: the
            // other one kept alive beside it stood its bar's buttons in
            // the rail too, herdr's More and New Tab over the chats.
            if inAgents {
                agentsColumn(active: true)
            } else {
                NavigationStack { threadList }
                    .background { ThreadCacheWarmer() }
                    .onGeometryChange(for: BarRoom.self) { BarRoom($0.size.width) } action: { shownListRoom = $0 }
            }
        } else {
            pagedDuoList
        }
    }

    private var pagedDuoList: some View {
        DuoSidePager(side: inAgents ? .herdr : .alma, herdrShown: herdrWarmed || inAgents) {
            NavigationStack { threadList }
        } herdr: {
            // Re-run only when what the column shows changes: the side's
            // switch re-runs this view a handful of times, and each handed
            // the list a new selection binding, so all of herdr's rows were
            // built again per pass (PM-376).
            let active = duoHerdrLive ?? inAgents
            Stable(key: [AnyHashable(active), AnyHashable(path.count > 1 ? path[1] : nil)]) {
                agentsColumn(active: active)
            }
            .equatable()
        }
        .task(id: inAgents) {
            // Once opened it stays built: torn down on the way back, the
            // next switch built all of it again, every row (PM-376).
            if inAgents, !herdrWarmed { herdrWarmed = true }
            guard let live = duoHerdrLive else { duoHerdrLive = inAgents; return }
            guard live != inAgents else { return }
            // Motion.snappy's spring (response 0.28) is within a pixel.
            try? await Task.sleep(for: .milliseconds(350))
            guard !Task.isCancelled else { return }
            duoHerdrLive = inAgents
        }
        // Built once the chats have settled, so the first tap finds it laid out.
        .task(id: herdrShown) {
            guard herdrShown, !herdrWarmed else { return }
            try? await Task.sleep(for: .milliseconds(350))
            guard !Task.isCancelled else { return }
            herdrWarmed = true
        }
        .onGeometryChange(for: BarRoom.self) { BarRoom($0.size.width) } action: { shownListRoom = $0 }
        .background { ThreadCacheWarmer() }
    }

    /// The personal page has no navigation bar: the column's button that
    /// `duoLeading` (or the split view's own toggle) would have put there.
    private var personalColumnButton: PersonalColumnButton? {
        if Self.folds {
            if duo.collapsed { return PersonalColumnButton(symbol: "chevron.backward", label: "Back") { duoBack() } }
            if duo.layout == .book { return nil }
            return PersonalColumnButton(symbol: "sidebar.left", label: duo.sidebarShown ? "Hide Sidebar" : "Show Sidebar") {
                DuoHomeController.current?.toggleSidebar()
            }
        }
        let hidden = columns == .detailOnly
        return PersonalColumnButton(symbol: "sidebar.left", label: hidden ? "Show Sidebar" : "Hide Sidebar") {
            withAnimation(Motion.snappy) { columns = hidden ? .all : .detailOnly }
        }
    }

    private func closePage() { path = inAgents ? [AgentRoute.home] : [] }

    private func duoBack() {
        guard let controller = DuoHomeController.current else { return closePage() }
        controller.closePage { closePage() }
    }

    /// A narrow list keeps Settings, the devices and the computer in its
    /// gear menu; with no chat open the page beside it stood empty, so they
    /// move out here, a tap each, and the list keeps just its sidebar button.
    /// Only in the chats. With the list hidden they stay on the page, the
    /// only way to them then, and the page holds the list's sheets
    /// (pageHoldsSheets). Not while the list slides in over the page (an
    /// open Duo held upright): the page lies under the dimming then, and a
    /// tap on its buttons only closed the list, which had given its gear
    /// menu up; the list keeps them in its gear menu until it slides away
    /// again (Discord: Axel Burks).
    private var toolsBeside: Bool {
        (narrowBar || listRaised) && path.isEmpty && !inAgents && (Self.folds ? !duo.collapsed && (!duo.sidebarShown || duo.layout.sideBySide) : true)
    }

    /// A Duo opened out on its side, the list beside the page and the rail
    /// down the right edge. The list's bar held one button, New Chat, over a
    /// blank strip as tall as a row and a half, while the rail stood empty
    /// between its buttons and the tabs. There New Chat goes down the rail,
    /// and the list goes up into the strip. The same with a chat open, its
    /// gear on the rail as well: a bar that came and went with the page
    /// moved the whole list on every tap.
    private var listRaised: Bool { duoTabs && !duo.collapsed && duo.layout == .wide }

    /// The list is out of sight, and a sheet hung off it wouldn't show: the
    /// page shows the computer and the pairing sheet instead.
    private var pageHoldsSheets: Bool {
        Self.folds ? !duo.collapsed && !duo.sidebarShown : split && columns == .detailOnly
    }

    /// One presenter's view of a sheet's binding: the list's while it is in
    /// sight, the page's while it isn't, so the sheet shows once.
    private func held<T>(_ b: Binding<T?>, onPage: Bool) -> Binding<T?> {
        Binding(get: { pageHoldsSheets == onPage ? b.wrappedValue : nil }, set: { b.wrappedValue = $0 })
    }

    private func held(_ b: Binding<Bool>, onPage: Bool) -> Binding<Bool> {
        Binding(get: { pageHoldsSheets == onPage && b.wrappedValue }, set: { b.wrappedValue = $0 })
    }

    @ToolbarContentBuilder
    private var emptyPageTools: some ToolbarContent {
        if toolsBeside {
            // The computer by name: a second monitor glyph beside the
            // display button read as one icon twice.
            ToolbarItem(placement: .topBarTrailing) {
                Menu {
                    MacSwitcherItems { addingMac = true }
                } label: {
                    HStack(spacing: 4) {
                        Text(app.switcherTitle ?? String(localized: "Devices")).lineLimit(1)
                        Image(systemName: "chevron.down").font(.caption.weight(.semibold))
                    }
                    .padding(.horizontal, 6)
                }
            }
            if #available(iOS 26.0, *) { ToolbarSpacer(.fixed, placement: .topBarTrailing) }
            ToolbarItemGroup(placement: .topBarTrailing) {
                // Down the rail the computer is the tab bar's Remote Desktop.
                if !duoTabs, app.hasScreen() {
                    Button {
                        Haptics.selection()
                        desktop = ScreenLiveModel(app: app)
                    } label: {
                        Label("Control Computer", systemImage: "display")
                    }
                    .accessibilityLabel("Control Computer")
                    .disabled(!app.status.isOnline)
                }
                Button { showSettings = true } label: { SettingsBarLabel() }
                    .accessibilityLabel("Settings")
                    .accessibilityIdentifier("threadsSettings")
            }
        }
    }

    /// What the raised list's bar had (listRaised), down the rail: New Chat,
    /// and with a page open the gear, which an empty page has already.
    /// New Chat is the last to fold when the rail runs short.
    @ToolbarContentBuilder
    private var railTools: some ToolbarContent {
        if listRaised {
            if !toolsBeside {
                ToolbarItem(placement: .topBarTrailing) {
                    Menu {
                        Button { showSettings = true } label: { Label("Settings", systemImage: "gearshape") }
                        devicesMenu
                    } label: {
                        SettingsBarLabel()
                    }
                    .accessibilityLabel("Settings")
                }
            }
            #if compiler(>=6.4)
            if #available(iOS 27.0, *) {
                ToolbarSpacer(.fixed, placement: .topBarTrailing)
                ToolbarItem(placement: .topBarTrailing) { composeMenu(titled: true) }
                    .visibilityPriority(.high)
            } else {
                ToolbarItem(placement: .topBarTrailing) { composeMenu(titled: true) }
            }
            #else
            ToolbarItem(placement: .topBarTrailing) { composeMenu(titled: true) }
            #endif
        }
    }

    /// herdr's New Tab, down the rail for the same reason (listRaised). The
    /// list's More is beside its heading: an open agent has a More of its
    /// own on the rail, and two alike would say nothing of which is which.
    @ToolbarContentBuilder
    private var herdrRailTools: some ToolbarContent {
        if listRaised {
            ToolbarItem(placement: .topBarTrailing) { HerdrRailNewTab(state: railNewTabs) }
            if #available(iOS 26.0, *) { ToolbarSpacer(.fixed, placement: .topBarTrailing) }
        }
    }

    private var devicesMenu: some View {
        Menu {
            MacSwitcherItems { addingMac = true }
        } label: {
            Label(app.switcherTitle ?? String(localized: "Devices"), systemImage: "desktopcomputer")
        }
    }

    /// On a Duo the page's way back to the list, or the sidebar button.
    @ToolbarContentBuilder
    private var duoLeading: some ToolbarContent {
        if Self.folds, duo.collapsed {
            ToolbarItem(placement: .topBarLeading) {
                Button { duoBack() } label: { Label("Back", systemImage: "chevron.backward") }
                    .accessibilityLabel("Back")
            }
        } else if Self.folds, duo.layout != .book {
            ToolbarItem(placement: .topBarLeading) {
                Button { DuoHomeController.current?.toggleSidebar() } label: { Label(duo.sidebarShown ? "Hide Sidebar" : "Show Sidebar", systemImage: "sidebar.left") }
                    .accessibilityLabel(duo.sidebarShown ? "Hide Sidebar" : "Show Sidebar")
            }
        }
    }

    /// The agents' own list in the sidebar, with the way back to the chats.
    private var agentsList: some View { agentsColumn(active: true) }

    private func agentsColumn(active: Bool) -> some View {
        NavigationStack(path: agentsListPath) {
            AgentsHomeView(isActive: active)
                .environment(\.agentSidebarSelection, agentSelection)
                .environment(\.herdrRailNewTab, listRaised ? railNewTabs : nil)
                // No Alma | herdr | Remote Desktop tabs up here: the title
                // already names the side, and the bar (down a Duo's rail)
                // holds the way back to the chats. Tabs under the title said
                // it twice (Discord: yetone, "这两块又感觉很冗余").
                // On a Duo the list sits in a plain navigation column with no
                // sidebar glass behind it: paint the same sidebar tone as the
                // chats list, or the column's black shows through.
                .background { if Self.folds { Theme.Surface.grouped.ignoresSafeArea() } }
                .navigationDestination(for: String.self) { _ in EmptyView() }
                .toolbar {
                    if !duoTabs {
                        ToolbarItem(placement: .topBarLeading) {
                            Button { path = [] } label: { Label("Chats", systemImage: "chevron.backward") }
                                .labelStyle(.titleAndIcon)
                        }
                    }
                }
        }
    }

    private var desktopButton: some View {
        Button {
            Haptics.selection()
            desktop = ScreenLiveModel(app: app)
        } label: {
            Image(systemName: "display").modifier(RouteBadge())
        }
        .accessibilityLabel("Control Computer")
        .disabled(!app.status.isOnline)
    }

    private var almaListBody: some View {
        ScrollViewReader { proxy in
            Group {
                if usesSplit {
                    List(selection: selection) { rows }.cut()
                } else {
                    List { rows }.cut()
                }
            }
            // Let go with the search field part way under: it settles.
            .onScrollMovement { if !$0, sidebarLike { searchCollapse.settle() } }
            // Back from a chat by the dots at its back button: the list opens
            // at the first one they counted, wherever it was left (Discord: Been, "不是回到对话列表的
            // Replies 位置").
            .onChange(of: app.revealRepliesTick) {
                guard !needsYou.isEmpty || !newReplies.isEmpty else { return }
                let waiting = Set((needsYou + newReplies).map(\.id))
                let lines = listLines
                guard let at = lines.firstIndex(where: { $0.chat.map { waiting.contains($0.thread.id) } ?? false }) else { return }
                // A long way is cut: every row a slide passes is built in its
                // first frame, here in the middle of the page sliding away
                // (postmortem 689).
                withAnimation(listHold.nearTop && at < 30 ? Motion.snappy : nil) { proxy.scrollTo(lines[at].id, anchor: .center) }
            }
        }
        .threadsListStyle(sidebar: inSidebar)
        .onChange(of: searchInList, initial: true) { _, on in searchCollapse.makeRoom(on) }
        // A plain list pads every row up to 44pt and centres it, which
        // gave each title line a different gap above and below; the
        // rows here size themselves.
        .environment(\.defaultMinListRowHeight, 0)
        .environment(\.defaultMinListHeaderHeight, 0)
        .scrollContentBackground(.hidden)
        // A phone's search field, at the band's foot over the rows
        // (BandCollapse).
        .overlay(alignment: .top) {
            if searchInList {
                SearchFieldSlot(collapse: searchCollapse, fill: pageFill) {
                    phoneSearchField
                        .padding(.horizontal, ChatHome.margin)
                        .padding(.bottom, 6)
                }
                .transition(.opacity.animation(.timingCurve(0.23, 1, 0.32, 1, duration: 0.2)))
            }
        }
    }

    private var threadList: some View {
        almaListBody.cut()
        // In an iPad's sidebar the system's glass panel is the background.
        .background {
            if !split {
                (personalHomeShown ? Theme.Personal.page : Theme.Surface.background).ignoresSafeArea()
            }
            // A Duo's list paints its own sidebar tone, as lody's does: no
            // system material behind it to go black in the book posture.
            else if Self.folds { Theme.Surface.grouped.ignoresSafeArea() }
        }
        .onReceive(NotificationCenter.default.publisher(for: UIApplication.significantTimeChangeNotification)) { _ in
            let now = Calendar.current.startOfDay(for: .now)
            if now != today { today = now }
        }
        .task {
            #if DEBUG
            // Headless screenshot runs: open a thread straight away.
            if path.isEmpty, let id = ProcessInfo.processInfo.environment["ALMA_DEV_OPEN_THREAD"], !id.isEmpty { app.requestedThreadId = id }
            if ProcessInfo.processInfo.environment["ALMA_DEV_SCROLL_STRESS_LIST"] == "1" { ScrollStress.startIfAsked() }
            // ALMA_DEV_PERSONAL_FILL: Alma's conversation on show, beside the list too.
            if ProcessInfo.processInfo.environment["ALMA_DEV_PERSONAL_FILL"] != nil { openPersonal() }
            if ProcessInfo.processInfo.environment["ALMA_DEV_SCREEN"] == "settings" || ProcessInfo.processInfo.environment["ALMA_DEV_SCREEN"] == "addmac" { showSettings = true }
            // ALMA_DEV_THREADS_QUERY="word": the list with that searched for.
            if let words = ProcessInfo.processInfo.environment["ALMA_DEV_THREADS_QUERY"], !words.isEmpty { query = words }
            if ProcessInfo.processInfo.environment["ALMA_DEV_SCREEN"] == "projectorder" { reordering = true }
            if ProcessInfo.processInfo.environment["ALMA_DEV_SCREEN"] == "newproject" { creatingProject = true }
            // ALMA_DEV_PROJECT_FOLDERS=<project id>: its More Folders sheet opens.
            if let id = ProcessInfo.processInfo.environment["ALMA_DEV_PROJECT_FOLDERS"], !id.isEmpty {
                Task {
                    try? await Task.sleep(for: .seconds(1.5))
                    foldersOf = app.workspaces.first { $0.id == id }
                }
            }
            // Stand-in for tapping a notification (the headless simulator
            // shows no banners): the same call the delegate makes.
            if let id = ProcessInfo.processInfo.environment["ALMA_DEV_NOTIFY_THREAD"], !id.isEmpty {
                Task { try? await Task.sleep(for: .seconds(2)); app.open(threadId: id) }
            }
            #endif
            // A notification tapped before this list existed (cold launch).
            openRequestedThread()
        }
        .onChange(of: app.requestedThreadId) { _, _ in openRequestedThread() }
        .onDisappear { forgetRevealed() }
        .onAppear { if path.isEmpty || usesSplit { listUncovered() } }
        // On a phone an open page covers the list, whether or not the root
        // of the stack hears about it.
        .onChange(of: path.isEmpty) { _, empty in
            if !empty, !usesSplit { forgetRevealed() } else if empty { listUncovered() }
        }
        .cut()
        .modifier(GlassEdges(on: inSidebar))
        .modifier(ListSearch(query: $query, openPage: path.last, on: !bottomBar && !sidebarLike, focusRequest: searchFocus,
                             fadeColor: inSidebar ? nil : pageFill))
        // A sidebar's bar has no room for the title beside its buttons,
        // and the road glyph alone between the groups looked stranded:
        // there the title heads the list instead (computerRow).
        // The title names the computer whose conversations these are, and
        // switches to another one (or pairs one more).
        // Beside the Duo's rail the buttons go down the side and leave the
        // top strip to the title, or the top of the screen stands blank.
        // Over Alma's home the list has a back button: the title stands
        // beside it and the gear so a swipe back from a chat brings them
        // in as one (see RouteTitle.leading).
        .routeTitle(deviceTitle, menuShown: true, inHeading: split, leading: !split, quiet: true) {
            MacSwitcherItems(showsRoute: true) { addingMac = true }
        }
        .navigationBarTitleDisplayMode(.inline)
        .cut()
        .toolbar {
            // With no chat open the gear menu's tools are on the empty page
            // (emptyPageTools), and the split view's own sidebar button stays.
            // Raised, the list has no bar at all (railTools).
            if narrowBar, !toolsBeside, !listRaised {
                // Settings, the computer and hiding the list share one
                // menu, the sidebar button steps out (below), so the Agents
                // and new-chat buttons keep their place in the bar: at 260
                // points there is room for three things, not four.
                ToolbarItem(placement: .topBarLeading) {
                    Menu {
                        Button { showSettings = true } label: { Label("Settings", systemImage: "gearshape") }
                        devicesMenu
                        if app.hasScreen() {
                            Button {
                                Haptics.selection()
                                desktop = ScreenLiveModel(app: app)
                            } label: {
                                Label("Control Computer", systemImage: "display")
                            }
                            .disabled(!app.status.isOnline)
                        }
                        Button {
                            if Self.folds { DuoHomeController.current?.toggleSidebar() } else { withAnimation(Motion.snappy) { columns = .detailOnly } }
                        } label: {
                            Label("Hide Sidebar", systemImage: "sidebar.left")
                        }
                    } label: {
                        SettingsBarLabel()
                    }
                    .accessibilityLabel("Settings")
                }
            } else if rail, !narrowBar, !listRaised {
                // With the bar stood up along the right edge, a leading
                // button stays alone up top while the rest go down the
                // side: all of them go to the side. The computer goes
                // without its road badge here (the title shows the road):
                // an overlaid label keeps a button out of the rail, up top.
                // No device button: the title over the list is the switcher,
                // and a "desktopcomputer" over a "display" read as one icon twice.
                ToolbarItemGroup(placement: .topBarTrailing) {
                    Button { showSettings = true } label: { SettingsBarLabel() }
                    // Down the rail the computer is the tab bar's Remote Desktop.
                    if !duoTabs, app.hasScreen() {
                        Button {
                            Haptics.selection()
                            desktop = ScreenLiveModel(app: app)
                        } label: {
                            Label("Control Computer", systemImage: "display")
                        }
                        .accessibilityLabel("Control Computer")
                        .disabled(!app.status.isOnline)
                    }
                }
            } else if split, !narrowBar, !listRaised {
                ToolbarItem(placement: .topBarLeading) {
                    Button { showSettings = true } label: { SettingsBarLabel() }
                        .accessibilityLabel("Settings")
                        .accessibilityIdentifier("threadsSettings")
                }
                if app.hasScreen() { ToolbarItem(placement: .topBarLeading) { desktopButton } }
            } else if !split, !sidebarLike {
                // A phone: one circle a side of the title, so it sits in
                // the middle. Settings and the computer in one capsule on
                // the left, beside the back button, pushed the title off
                // centre, and the road glyph showed on the screen icon
                // and again beside the title.
                ToolbarItem(placement: .topBarLeading) {
                    Button { showSettings = true } label: { SettingsBarLabel() }
                        .accessibilityLabel("Settings")
                        .accessibilityIdentifier("threadsSettings")
                }
                if app.hasScreen() {
                    ToolbarItem(placement: .topBarTrailing) {
                        Button {
                            Haptics.selection()
                            desktop = ScreenLiveModel(app: app)
                        } label: {
                            Label("Control Computer", systemImage: "display")
                        }
                        .accessibilityLabel("Control Computer")
                        .disabled(!app.status.isOnline)
                    }
                }
                if herdrShown, #available(iOS 26.0, *) {
                    ToolbarSpacer(.fixed, placement: .topBarTrailing)
                }
            }
            if sidebarLike, !headerInPage {
                // A phone whose home is the list: its bar has what the
                // header over Alma's home has (listHeader).
                ToolbarItem(placement: .topBarLeading) { settingsButton.labelStyle(.iconOnly) }
                ToolbarItem(placement: .topBarTrailing) { composeMenu }
            }
            if herdrShown, !sidebarLike, !duoTabs {
                ToolbarItem(placement: .topBarTrailing) {
                    Button { path = Self.agentsPath(path, overList: personalHomeShown) } label: {
                        // The herdr ram (herdr.dev logo), cut to a circle.
                        // With its name: iOS leaves a button without one out
                        // of the "…" it folds a full bar into.
                        Label {
                            Text("Agents")
                        } icon: {
                            Image("HerdrMark")
                                .overlay(alignment: .topTrailing) {
                                    HerdrBlockedDot()
                                }
                        }
                        .labelStyle(.iconOnly)
                    }
                    .accessibilityLabel("Agents")
                }
            }
            if !bottomBar, !sidebarLike, !listRaised {
                ToolbarItem(placement: .topBarTrailing) { composeMenu }
            }
        }
        .cut()
        // Over Alma's home the header is the page's own (listHeader): the
        // bar's items, moved by iOS in a layer of their own, came in half a
        // beat behind the page on every swipe.
        .toolbar(headerInPage || listRaised ? .hidden : .automatic, for: .navigationBar)
        // …and a hidden bar takes the edge swipe back with it: keep it.
        .background { if headerInPage { EdgeSwipeBack().frame(width: 0, height: 0) } }
        .modifier(BottomBarSearch(on: bottomBar && !sidebarLike, query: $query, compose: composeMenu))
        .confirmationDialog("Later", isPresented: Binding { snoozing != nil } set: { if !$0 { snoozing = nil } }, presenting: snoozing) { t in
            ForEach(LaterChoice.all(from: .now), id: \.date) { choice in
                Button(choice.title) { setLater(t, choice.date) }
            }
        }
        .overlay(alignment: .bottom) {
            if let picked = picking, toast == nil {
                ThreadPickBar(count: picked.count, allFavorited: pickedAllFavorited, canArchive: canArchivePicked, favorite: favoritePicked, archive: archivePicked, delete: deletePicked) {
                    Haptics.selection()
                    withAnimation(Motion.snappy) { picking = nil }
                }
                .padding(.bottom, 8)
            }
            if let toast {
                UndoToast(text: toast.text, undo: toast.undo.map { undo in {
                    Haptics.selection()
                    withAnimation(Motion.snappy) {
                        undo()
                        self.toast = nil
                    }
                } })
                .id(toast.id)
                .padding(.bottom, 8)
            }
        }
        .cut()
        .onAppear(perform: devPick)
        .task(id: toast?.id) {
            guard toast != nil else {
                if let next = nextToast {
                    nextToast = nil
                    withAnimation(Motion.snappy) { toast = next }
                }
                return
            }
            try? await Task.sleep(for: .seconds(ProcessInfo.processInfo.environment["ALMA_DEV_TOAST_HOLD"] != nil ? 60 : 4))
            guard !Task.isCancelled else { return }
            toast?.commit?()
            withAnimation(Motion.snappy) { toast = nil }
        }
        // Leaving the list ends the chance to undo.
        .onDisappear {
            toast?.commit?()
            toast = nil
            nextToast = nil
        }
        // The toggle steps out only while the list is on show, its place
        // taken by the gear menu's Hide Sidebar. Hidden, the list's menu
        // is gone with it, and the toggle is the only way back.
        .toolbar(removing: narrowBar && columns != .detailOnly && !toolsBeside ? .sidebarToggle : nil)
        .background(RailProbe(rail: $rail))
        .cut()
        .modifier(ListTop(apart: inSidebar) {
            // Chrome above the list: a phone's header, an iPad's faces and
            // titles, and while refreshing the spinner in the room it opens
            // up. Pulling moves the list underneath, not this.
            VStack(spacing: 0) {
                // No bar over the list: some air, which the titles keep
                // once they are stuck at the top.
                if listRaised { Color.clear.frame(height: RaisedList.air) }
                if headerInPage { listHeader }
                if split { computerRow }
                if inSidebar {
                    if facesShown { faces.padding(.top, 4).padding(.bottom, 12) }
                    titlesHeader
                }
                if refreshing {
                    ProgressView().controlSize(.small).tint(Theme.Text.secondary)
                        .frame(maxWidth: .infinity)
                        .frame(height: refreshRoom)
                        .transition(.opacity)
                }
            }
            .frame(maxWidth: .infinity)
            // Rows scroll under this band, and it fills the bar strip above
            // it (the Duo's column by the rail too): with the titles stuck
            // under the bar, rows that had gone behind them came out again
            // above (Discord: Been, "上滑之后…明显的区块分隔").
            .background(pageFill, ignoresSafeAreaEdges: inSidebar ? [] : rail ? [.top, .trailing] : [.top])
            .onGeometryChange(for: CGFloat.self) { $0.frame(in: .global).maxY } action: { listTop = $0 }
        })
        .sheet(item: Binding(get: { app.pendingShare }, set: { if $0 == nil { app.pendingShare = nil } })) { p in
            ShareTargetSheet(payload: p) { id in placeShare(p, in: id) }
        }
        .computerCover(item: held($desktop, onPage: false)) { desktop in
            ComputerSheet(live: desktop) { self.desktop = nil }
        }
        .apartSheet(isPresented: $reordering, size: .half) { ProjectOrderView() }
        .apartSheet(isPresented: $managingBots) { BotsDirectorySheet() }
        .apartSheet(isPresented: $orderingBots, size: .half) { BotsOrderView() }
        .apartSheet(isPresented: $creatingBot) { CreateBotSheet() }
        .alert(botsError ?? "", isPresented: Binding(get: { botsError != nil }, set: { if !$0 { botsError = nil } })) {
            Button("OK", role: .cancel) {}
        }
        .apartSheet(item: $newRoom) { r in
            // The new room opens, as the desktop's New room does.
            CreateRoomSheet(preselect: r.botId) { tid in app.requestedThreadId = tid }
        }
        .addMacSheet(held($addingMac, onPage: false))
        .apartSheet(isPresented: held($creatingProject, onPage: false)) { newProjectSheet }
        .apartSheet(item: $foldersOf, size: .half) { ws in
            // A project on another host: its folders are typed, as the
            // phone can only walk this computer's.
            MoreFoldersSheet(title: ws.displayName, initial: ws.folders, browsable: ws.remoteHostId == nil) { paths in
                try await app.setProjectFolders(ws.id, paths)
            }
        }
        .renameThreadSheet($rename)
        .alert(String(localized: "Rename Category"), isPresented: Binding(get: { renamingSmartCategory != nil }, set: { if !$0 { renamingSmartCategory = nil } })) {
            TextField(String(localized: "Category name"), text: $smartCategoryDraftName)
            Button("Cancel", role: .cancel) { renamingSmartCategory = nil }
            Button("Rename") {
                if let cat = renamingSmartCategory {
                    let name = smartCategoryDraftName.trimmingCharacters(in: .whitespacesAndNewlines)
                    if !name.isEmpty {
                        Task { await app.renameSmartCategory(id: cat.id, name: name) }
                    }
                }
                renamingSmartCategory = nil
            }
        }
        .task(id: "\(layout.rawValue)|\(app.connectionGeneration)|\(app.threadsLoaded)") {
            guard layout == .smart, app.threadsLoaded, app.status.isOnline else { return }
            await app.loadSmartCategories(autoClassify: true)
        }
    }

    /// The new project opens as a new chat in it, and shows in the list.
    private var newProjectSheet: some View { NewProjectSheet { ws in newChat(in: ws.id) } }

    private var personalOnTop: Bool { personalEntryShown && !searching }

    /// An iPad's sidebar: the system's glass panel.
    private var inSidebar: Bool { split && !Self.folds }

    /// The page's left edge as a row inset: the sidebar style keeps
    /// `sidebarMargin` of its own.
    private var listMargin: CGFloat { inSidebar ? ChatHome.margin - Self.sidebarMargin : ChatHome.margin }
    /// What the list stands on.
    private var pageFill: Color {
        split ? (Self.folds ? Theme.Surface.grouped : .clear) : personalHomeShown ? Theme.Personal.page : Theme.Surface.background
    }

    /// The faces, then the chats under the layout switch, their title. The
    /// list is the same one in every layout: a switch changes its rows and
    /// moves nothing above them.
    @ViewBuilder
    private var rows: some View {
        let lines = listLines
        let open = split ? path.first : nil
        topRow
        if inSidebar {
            // The titles are above the list there (ListTop): the glass has
            // no page to pin a header on, and rows would show through it.
            Section { ForEach(lines) { listRow($0, open: open) } }
        } else {
            Section {
                ForEach(lines) { listRow($0, open: open) }
            } header: {
                titlesHeader
            }
        }
    }

    /// Always there, and the only row that reports the pull: a second probe
    /// further down reads as a pull the moment the list lays out, and the
    /// two together refresh over and over.
    private var topRow: some View {
        VStack(spacing: 0) {
            if facesShown, !inSidebar {
                faces.padding(.top, 10).padding(.bottom, 14)
            } else {
                Color.clear.frame(height: 1)
            }
        }
        .frame(maxWidth: .infinity)
        .pullProbe(true, scroll: searchCollapse, hold: listHold) { pulled(to: $0) }
        .listRowInsets(EdgeInsets())
        .listRowSeparator(.hidden)
        .listRowBackground(Color.clear)
        .selectionDisabled()
    }

    private var titlesHeader: some View {
        VStack(alignment: .leading, spacing: 0) {
            LayoutTitles(selection: layoutChoice) {
                if layout == .smart, !app.threads.isEmpty {
                    smartReclassifyButton
                } else if layout != .recents, !app.threads.isEmpty {
                    arrangeMenu
                }
            }
            .padding(.horizontal, ChatHome.margin)
            .padding(.vertical, 4)
            if layout == .projects && !app.settings.spaces.isEmpty && !searching && !app.threads.isEmpty {
                spaceStrip
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(pageFill)
        // Stuck at the top, the rows go out under it over a few points
        // rather than being cut through.
        .background(alignment: .bottom) {
            if !inSidebar {
                LinearGradient(colors: [pageFill, pageFill.opacity(0)], startPoint: .top, endPoint: .bottom)
                    .frame(height: 10).offset(y: 10).allowsHitTesting(false)
            }
        }
        .textCase(nil)
        .listRowInsets(EdgeInsets())
    }

    /// The faces stay where they are, and each layout comes back to where
    /// it was left (ListPlaces).
    private var layoutChoice: Binding<ThreadsLayout> {
        Binding(get: { layout }, set: { new in
            guard new != layout else { return }
            let list = searchCollapse.scrollView
            places.leave(layout.rawValue, list)
            withoutAnimation { layout = new }
            places.enter(new.rawValue, list)
            if new == .smart {
                app.resetSmartAutoTrigger()
            }
        })
    }

    @ViewBuilder
    private var smartReclassifyButton: some View {
        Button {
            Haptics.selection()
            Task { await app.classifySmartCategories(mode: "recluster") }
        } label: {
            Group {
                if app.smartCategories.running {
                    ProgressView().controlSize(.small)
                } else {
                    Image(systemName: "arrow.clockwise")
                        .font(.system(size: 15, weight: .medium))
                        .foregroundStyle(Theme.Text.secondary)
                }
            }
            .frame(width: 44, height: 32, alignment: .trailing)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(app.smartCategories.running || !app.status.isOnline)
        .accessibilityLabel(Text("Reclassify"))
        .accessibilityIdentifier("threadsSmartReclassify")
    }

    /// Which projects show, and the order: at the end of the titles' line.
    private var arrangeMenu: some View {
        let scoped = layout == .projects && !projectScope.isEmpty
        return Menu {
            if layout == .projects, projects.count > 1 {
                projectScopeItems
                Divider()
            }
            ChatSortPicker(layout: layout)
        } label: {
            Image(systemName: scoped ? "line.3.horizontal.decrease.circle.fill" : "line.3.horizontal.decrease")
                .font(.system(size: 16, weight: .medium))
                .foregroundStyle(scoped ? Theme.Text.primary : Theme.Text.secondary)
                .frame(width: 44, height: 32, alignment: .trailing)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(layout == .projects ? Text("Show Projects") : Text("Sort Chats"))
        .accessibilityIdentifier("threadsProjectScope")
    }

    // MARK: Lines

    /// The list's rows, one line each, kept until something they are made
    /// from changes (ObservedMemo): a push or a pop runs this page's body.
    ///
    /// The open chat stays in the list whatever a fold or a filter says.
    /// Most are in it anyway, and opening one of those works nothing out
    /// again (postmortem/374).
    private var listLines: [ThreadListLine] {
        let sections = listSections
        var key = LinesKey(version: sections.version, layout: layout, searching: searching, query: query.isEmpty, openId: nil,
                           collapsed: collapsed, revealed: revealed, leadFlips: leadFlips, projectFiltersRaw: projectFiltersRaw, later: later, today: today)
        let plain = linesMemo[layout](key, hold: listHold) { workOutLines(sections, openId: nil) }
        guard let open = path.first, !plain.chats.contains(open), sections.shown.contains(where: { $0.id == open }) else { return plain.lines }
        key.openId = open
        return openLinesMemo(key, hold: listHold) { workOutLines(sections, openId: open) }.lines
    }

    struct ListLines {
        let lines: [ThreadListLine]
        /// The chats among them.
        let chats: Set<String>

        init(_ lines: [ThreadListLine]) {
            self.lines = lines
            chats = Set(lines.lazy.compactMap { $0.chat?.thread.id })
        }
    }

    struct LinesKey: Equatable {
        var version: Int
        var layout: ThreadsLayout
        var searching: Bool
        var query: Bool
        var openId: String?
        var collapsed: Set<String>
        var revealed: Set<String>
        var leadFlips: [String: Bool]
        var projectFiltersRaw: String
        var later: [String: Date]
        var today: Date
    }

    private func workOutLines(_ sections: ListSections, openId: String?) -> ListLines {
        var out: [ThreadListLine] = []
        // Asking for you, or answered: these never go under a fold.
        let waiting = Set(sections.needs.map(\.id))
        if !app.threadsLoaded && app.threads.isEmpty {
            out = (0..<8).map { .skeleton($0) }
        } else if sections.shown.isEmpty {
            // A list a filter emptied is not one with no chats yet.
            out.append(.empty(!query.isEmpty ? .search : !app.threads.isEmpty ? .filter : .none))
        } else if layout == .gtd {
            let allFolded = sections.gtd.allSatisfy { collapsed.contains("gtd:" + $0.id) }
            for sec in sections.gtd {
                let key = "gtd:" + sec.id
                let folded = collapsed.contains(key) && !searching
                var tint: String?
                if case let .label(hex) = sec.kind { tint = hex }
                out.append(.label(.group(GroupLine(key: key, title: sec.title, kind: .section(tint: tint), count: sec.threads.count, collapsed: folded,
                                                   news: folded ? news(sec.threads, waiting) : nil, allFolded: allFolded)), first: out.isEmpty))
                guard !folded else { continue }
                // The first twenty, then the rest at a tap, as the desktop's
                // sections do. A search lists every match.
                appendChats(ThreadGrouping.nested(sec.threads), key: key, limit: ThreadGrouping.gtdLimit, waiting: waiting, openId: openId, to: &out)
            }
        } else if layout == .smart {
            let sc = app.smartCategories
            if sc.running {
                out.append(.smartBanner(.classifying))
            } else if sc.errorCode == "no_tool_model" {
                out.append(.smartBanner(.noToolModel))
            } else if !sc.error.isEmpty {
                out.append(.smartBanner(.failed(sc.error)))
            }
            let allFolded = !sections.smart.isEmpty && sections.smart.allSatisfy { collapsed.contains("smart:" + $0.id) }
            for sec in sections.smart {
                let key = "smart:" + sec.id
                let folded = collapsed.contains(key) && !searching
                out.append(.label(.group(GroupLine(key: key, title: sec.title, kind: .smart(categoryId: sec.category?.id, symbol: sec.symbol), count: sec.threads.count, collapsed: folded,
                                                   news: folded ? news(sec.threads, waiting) : nil, allFolded: allFolded)), first: out.isEmpty))
                guard !folded else { continue }
                appendChats(ThreadGrouping.nested(sec.threads), key: key, limit: ThreadGrouping.gtdLimit, waiting: waiting, openId: openId, to: &out)
            }
        } else if sections.grouped.contains(where: \.isProject) || (layout == .projects && !sections.scope.isEmpty) {
            let filters = ProjectChatFilter.decode(projectFiltersRaw)
            let allFolded = sections.grouped.allSatisfy { collapsed.contains($0.id) }
            if !sections.pinned.isEmpty {
                out.append(.label(.pinned, first: true))
                for t in sections.pinned { out.append(.chat(ChatLine(thread: t, place: "pinned", tail: .time, unread: isUnread(t)))) }
            }
            for g in sections.grouped {
                let folded = isFolded(g)
                // The open chat stays, so reading it does not pull it away.
                let filter = g.isProject ? filters[g.id] ?? [] : []
                let threads = filter.isEmpty ? g.threads : g.threads.filter {
                    $0.id == openId || filter.matches($0, waiting: waiting.contains($0.id), unread: isUnread($0))
                }
                out.append(.label(.group(GroupLine(key: g.id, title: g.title, kind: .project(real: g.isProject, filter: filter), count: threads.count, collapsed: folded,
                                                   news: folded ? news(threads, waiting) : nil, allFolded: allFolded)), first: out.isEmpty))
                guard !folded else { continue }
                // The recent five, then the rest at a tap, as on the desktop.
                let nested = filter.isEmpty ? sections.nestedGroups[g.id] ?? ThreadGrouping.nested(threads) : ThreadGrouping.nested(threads)
                appendChats(nested, key: g.id, limit: ThreadGrouping.recentLimit, waiting: waiting, openId: openId, to: &out)
                if threads.isEmpty && !filter.isEmpty { out.append(.filterEmpty(g.id)) }
            }
        } else {
            let nested = ThreadGrouping.gatherThreadGroups(foldLeads(sections.nestedShown, openId: openId, keep: waiting))
            for day in ChatDays.days(groupedRows(nested, shown: nil, openId: openId), groupDates: ChatDays.groupDates(nested)) {
                out.append(.label(.day(day.start, today: today), first: out.isEmpty))
                for r in day.rows { out.append(line(r, place: "r", tail: searching ? .project : .none)) }
            }
        }
        if !searching {
            let later = sections.laterShown.filter { !waiting.contains($0.id) }
            if !later.isEmpty {
                out.append(.label(.later, first: out.isEmpty))
                for t in later { out.append(.chat(ChatLine(thread: t, place: "later", tail: .later(self.later[t.id] ?? .now)))) }
            }
        }
        // The foot: quiet ways to what the list leaves out.
        var foot: [ListFoot] = []
        // A folder on the computer as a new project.
        if layout == .projects, !searching, app.threadsLoaded, app.status.isOnline { foot.append(.newProject) }
        if app.threadsLoaded, sections.backgroundCount > 0 { foot.append(.sessions(sections.backgroundCount)) }
        if app.threadsLoaded, !searching, sections.archivedCount > 0 { foot.append(.archived(sections.archivedCount)) }
        if app.threadsLoaded, !searching { foot.append(.trash) }
        for (i, f) in foot.enumerated() { out.append(.foot(f, first: i == 0)) }
        return ListLines(out)
    }

    /// A group's chats: Leads folded, thread groups gathered, cut to the
    /// recent few unless it is let out.
    private func appendChats(_ nested: [ThreadGrouping.NestedThread], key: String, limit: Int, waiting: Set<String>, openId: String?, to out: inout [ThreadListLine]) {
        let nested = ThreadGrouping.gatherThreadGroups(foldLeads(nested, openId: openId, keep: waiting))
        let folded = ThreadGrouping.folded(nested.map(\.thread), revealed: searching || revealed.contains(key), openId: openId, keep: waiting, limit: limit)
        for r in groupedRows(nested, shown: folded.shown, openId: openId) { out.append(line(r, place: key, tail: searching ? .project : .time)) }
        if let hidden = folded.hidden, !searching {
            out.append(.more(key, hidden: hidden, revealed: revealed.contains(key)))
        }
    }

    private func line(_ r: ThreadGrouping.GroupedRow, place: String, tail: ChatLine.Tail) -> ThreadListLine {
        switch r {
        case let .header(g, count, isCollapsed): .group(g, count: count, collapsed: isCollapsed, place: place)
        case let .thread(n, indent): .chat(ChatLine(thread: n.thread, place: place, tail: tail, unread: isUnread(n.thread), depth: n.depth + indent, kids: n.kids, isLead: n.isLead))
        }
    }

    private func isUnread(_ t: ChatThread) -> Bool {
        app.unseenReplies[t.id] != nil && !app.shouldSuppressLeadChildUnread(t) && !app.isThreadWorking(t)
    }

    /// What a folded group holds for you.
    private func news(_ threads: [ChatThread], _ waiting: Set<String>) -> FaceMark? {
        if !waiting.isEmpty, threads.contains(where: { waiting.contains($0.id) }) { return .waiting }
        if !app.unseenReplies.isEmpty, threads.contains(where: isUnread) { return .unread }
        return nil
    }

    // MARK: Faces

    private var facesShown: Bool { personalOnTop || botsShown }

    /// Alma, then her bots and their rooms (BotsSidebar.faces).
    private var faces: some View {
        let bots = botsShown ? BotsSidebar.shownBots(app.bots.bots, hidingAlma: personalOnTop) : []
        let rooms = botsShown ? app.bots.rooms : []
        let items = BotsSidebar.faces(bots: bots, rooms: rooms, arranged: app.bots.arranged == true, spoke: listSections.spoke)
        return FaceStrip {
            if personalOnTop { almaFace }
            ForEach(items) { item in
                switch item {
                case let .bot(bot): botFace(bot)
                case let .room(room): roomFace(room)
                }
            }
            if botsShown, app.status.isOnline {
                FaceAdd(proposals: app.bots.pendingProposals.count) {
                    Button { creatingBot = true } label: { Label("New Bot", systemImage: "face.smiling") }
                    Button { newRoom = NewRoomRequest(botId: nil) } label: { Label("New Room", systemImage: "number") }
                    Divider()
                    Button { managingBots = true } label: { Label("Manage Bots", systemImage: "person.2") }
                }
            }
        }
        .environment(\.chatPage, pageFill)
        .environment(\.faceDisc, inSidebar ? Theme.Personal.sidebarDisc : Theme.Personal.mascotDisc)
        .environment(\.faceRing, inSidebar ? Theme.Personal.sidebarRing : Theme.Personal.hairline)
    }

    private func faceMark(_ threadId: String?) -> FaceMark? {
        guard let threadId else { return nil }
        if app.waitingKind(for: threadId) != nil { return .waiting }
        if app.generatingIds.contains(threadId) { return nil }
        return app.unseenReplies[threadId] != nil && !app.shouldSuppressLeadChildUnread(threadId) && app.visibleThread?.threadId != threadId ? .unread : nil
    }

    /// Alma beside a page: her conversation, which has no row in the list.
    private var almaFace: some View {
        let id = PersonalThread.stored(for: app.pairing?.id)
        return FaceButton(name: "Alma", mark: faceMark(id), picked: split && path.first == PersonalRoute.home,
                          ready: { app.readyThread(PersonalRoute.home) }, action: { openFromCard(PersonalRoute.home) }) {
            MascotBadge(model: id.map { app.threadModel(for: $0) }, size: ChatHome.face, keepsPage: true)
                .allowsHitTesting(false)
        } menu: {
            // Her chat's, as her card's on the desktop (X: @iamforu_).
            PersonalChatMenu(threadId: id, past: personalPast)
        }
        .accessibilityLabel("Alma, your conversation")
        .task(id: app.status.isOnline ? id : nil) { await loadPersonalPast() }
    }

    private func loadPersonalPast() async {
        guard app.status.isOnline, let api = app.api else { return }
        if let list = try? await api.personalPast() { personalPast = list }
    }

    /// A bot: a tap opens its 1:1 chat (Alma's is her conversation), made
    /// on the Mac the first time.
    private func botFace(_ bot: BotProfile) -> some View {
        let dm = bot.dmThreadId
        let target: String? = bot.isDefault && personalEntryShown ? PersonalRoute.home : bot.isDefault && personalHomeShown ? nil : dm
        // The dot at the corner says there is something new; the face says
        // what it is doing.
        let mood = app.botMood(bot)
        return FaceButton(name: bot.name, mark: faceMark(dm), picked: split && target != nil && path.first == target,
                          ready: { if let target { app.readyThread(target) } },
                          action: { if let target { openFromCard(target) } else { openBotChat(bot) } }) {
            BotAvatarCircle(avatar: bot.avatar, fallback: bot.slug, colorHex: bot.color, size: ChatHome.face, mood: mood == .notify ? .idle : mood)
        } menu: {
            if app.status.isOnline {
                BotChatsMenu(bot: bot, almaPast: bot.isDefault ? personalPast : []) { botsError = $0 }
                Button { newRoom = NewRoomRequest(botId: bot.id) } label: {
                    Label(String(format: String(localized: "New Room with @%@"), bot.slug), systemImage: "number")
                }
            }
            if app.canOrderBots {
                Button { orderingBots = true } label: { Label("Arrange Bots", systemImage: "arrow.up.arrow.down") }
            }
            Button { managingBots = true } label: { Label("Manage Bots", systemImage: "person.2") }
        }
        // Alma's past conversations, for her menu.
        .task(id: bot.isDefault && app.status.isOnline ? dm : nil) { if bot.isDefault { await loadPersonalPast() } }
    }

    private func roomFace(_ room: BotRoom) -> some View {
        FaceButton(name: room.title, mark: faceMark(room.threadId) ?? (app.generatingIds.contains(room.threadId) ? .working : nil),
                   picked: split && path.first == room.threadId,
                   ready: { app.readyThread(room.threadId) }, action: { openFromCard(room.threadId) }) {
            RoomFace(members: room.members)
        } menu: {
            Button { managingBots = true } label: { Label("Manage Bots", systemImage: "person.2") }
        }
    }

    // MARK: Row

    /// One row of the list. Every row goes through here, and none through a
    /// `switch` or an `if` in its ForEach (postmortem/541): what a line
    /// shows is chosen inside its cell.
    ///
    /// The list reads a row's insets, separator, swipe actions, tag and
    /// background from outside the cell: put inside `.equatable()` it never
    /// sees them, and every chat came out on the system's own cell colour,
    /// black in dark mode, with no swipe actions (postmortem/375).
    private func listRow(_ line: ThreadListLine, open: String?) -> some View {
        #if DEBUG
        BodyStats.threadRows &+= 1
        #endif
        let chat = line.chat
        let openId = line.openId
        let picked = openId != nil && openId == open
        let look = LineLook(picked: picked, picking: chat.flatMap { c in picking.map { $0.contains(c.thread.id) } },
                            later: chat.map { later[$0.thread.id] != nil } ?? false,
                            kidsFolded: chat.map { $0.kids > 0 && leadFolded($0.thread.id, isLead: $0.isLead) } ?? false,
                            layout: layout, split: split, today: today, pickMenu: chat.flatMap { pickMenu($0.thread.id) })
        // Every closure below keeps what it names, and naming this page keeps
        // a copy of all of it: once a row, not once a button (postmortem/523).
        let page = Kept(self)
        return ThreadListCell(line: line, look: look) { page.it.lineContent(line, look, page) }
            .equatable()
            .listRowInsets(EdgeInsets(top: 0, leading: listMargin + CGFloat(min(chat?.depth ?? 0, 3)) * 16, bottom: 0, trailing: listMargin))
            .listRowSeparator(.hidden)
            // Only a chat has something to swipe to.
            .swipeActions(edge: .trailing, allowsFullSwipe: true) {
                if let chat {
                    let t = chat.thread
                    Button(role: .destructive) { page.it.delete(t) } label: { Label("Delete", systemImage: "trash") }
                        .tint(Theme.Swipe.destructive)
                    if !look.later {
                        Button {
                            Haptics.selection()
                            page.it.snoozing = t
                        } label: { Label("Later", systemImage: "clock") }
                        .tint(Theme.Swipe.neutral)
                    } else {
                        Button {
                            page.it.setLater(t, nil)
                        } label: { Label("Back to List", systemImage: "arrow.uturn.backward") }
                        .tint(Theme.Swipe.neutral)
                    }
                }
            }
            .swipeActions(edge: .leading) {
                if let chat {
                    let t = chat.thread
                    if chat.unread {
                        Button {
                            Haptics.selection()
                            withAnimation(Motion.snappy) { page.it.app.markReplySeen(t.id) }
                        } label: { Label("Mark as Read", systemImage: "checkmark.message") }
                        .tint(Theme.Swipe.neutral)
                    }
                    Button {
                        Haptics.selection()
                        Task { await page.it.app.toggleFavorite(t) }
                    } label: { Label(app.isFavorited(t) ? "Unfavorite" : "Favorite", systemImage: app.isFavorited(t) ? "star.slash" : "star") }
                    .tint(Theme.Swipe.pin)
                }
            }
            .listRowBackground(rowBackground(picked: picked))
            // An iPad's list picks a row by its tag; a Duo's rows are buttons.
            .tag(Self.folds ? line.id : openId ?? line.id)
            .selectionDisabled(Self.folds || openId == nil)
    }

    /// An iPad's sidebar draws its rows itself, but not the picked one: the
    /// system fills that with the accent colour, almost black in light and
    /// almost white in dark, and the title on it is the same.
    private func rowBackground(picked: Bool) -> ThreadListRowBackground? {
        if inSidebar && !picked { return nil }
        return ThreadListRowBackground(picked: picked, inset: Self.folds ? 8 : 0)
    }

    @ViewBuilder
    private func lineContent(_ line: ThreadListLine, _ look: LineLook, _ page: Kept<ThreadsView>) -> some View {
        switch line {
        case let .chat(c): chatRow(c, look, page)
        case let .group(g, count, isCollapsed, _): threadGroupRow(g, count: count, collapsed: isCollapsed, page)
        case let .label(l, first): labelRow(l, first: first, page)
        case let .more(key, hidden, open):
            Button { page.it.toggleRevealed(key) } label: { QuietLine(title: open ? Text("Show recent only") : Text("\(hidden) more")) }
                .buttonStyle(.pressableRow)
        case let .filterEmpty(id): filterEmptyRow(id, page)
        case let .foot(f, first): footRow(f, first: first, page)
        case let .skeleton(i): ChatLineSkeleton(index: i)
        case let .empty(e): emptyRow(e)
        case let .smartBanner(kind): smartBannerRow(kind, page)
        }
    }

    @ViewBuilder
    private func smartBannerRow(_ kind: SmartBannerKind, _ page: Kept<ThreadsView>) -> some View {
        switch kind {
        case .classifying:
            HStack(spacing: 10) {
                ProgressView().controlSize(.small)
                Text("Classifying…")
                    .font(.footnote)
                    .foregroundStyle(Theme.Text.secondary)
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 10)
            .background(Theme.Surface.card, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .padding(.top, 8)
            .padding(.bottom, 4)
        case .noToolModel:
            VStack(alignment: .leading, spacing: 8) {
                Text("Configure a Tool Model in Settings to enable smart classification.")
                    .font(.footnote)
                    .foregroundStyle(Theme.Text.secondary)
                Button {
                    page.it.showSettings = true
                } label: {
                    Label("Open Settings", systemImage: "gearshape")
                        .font(.footnote.weight(.medium))
                        .padding(.horizontal, 12)
                        .padding(.vertical, 6)
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(12)
            .background(Theme.Surface.card, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .padding(.top, 8)
            .padding(.bottom, 4)
        case let .failed(msg):
            HStack(spacing: 10) {
                Text(msg.isEmpty ? String(localized: "Smart classification failed.") : msg)
                    .font(.footnote)
                    .foregroundStyle(Theme.Text.secondary)
                    .lineLimit(2)
                Spacer(minLength: 0)
                Button("Retry") {
                    Task { await page.it.app.classifySmartCategories(mode: "recluster") }
                }
                .font(.footnote.weight(.medium))
                .buttonStyle(.bordered)
                .controlSize(.small)
            }
            .padding(12)
            .background(Theme.Surface.card, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .padding(.top, 8)
            .padding(.bottom, 4)
        }
    }

    private func chatRow(_ c: ChatLine, _ look: LineLook, _ page: Kept<ThreadsView>) -> some View {
        let t = c.thread
        return pickOrLink(t.id, look.picking, page) {
            ChatLineRow(thread: t, tail: c.tail, project: c.tail == .project ? app.workspace(for: t)?.displayName : nil,
                        favorite: app.isFavorited(t), favoritePending: app.pendingFavorites[t.id] != nil,
                        unread: c.unread, working: app.isThreadWorking(t), waiting: app.waitingKind(for: t.id)) {
                if c.kids > 0 && look.picking == nil {
                    LeadFoldToggle(kids: c.kids, folded: look.kidsFolded) {
                        withAnimation(Motion.snappy) { page.it.leadFlips[t.id] = !page.it.leadFolded(t.id, isLead: c.isLead) }
                    }
                }
            }
        }
        .contextMenu {
            if let m = look.pickMenu { pickedItems(m, page) } else { chatMenu(t, c, look, page) }
        }
    }

    @ViewBuilder
    private func pickedItems(_ m: ThreadPickMenu, _ page: Kept<ThreadsView>) -> some View {
        Button { page.it.favoritePicked() } label: { Label(m.allFavorited ? "Unfavorite" : "Favorite", systemImage: m.allFavorited ? "star.slash" : "star") }
        Button { page.it.archivePicked() } label: { Label("Archive", systemImage: "archivebox") }.disabled(!m.canArchive)
        Button(role: .destructive) { page.it.deletePicked() } label: { Label("Delete", systemImage: "trash") }
    }

    @ViewBuilder
    private func labelRow(_ label: ListLabel, first: Bool, _ page: Kept<ThreadsView>) -> some View {
        if case let .group(g) = label {
            Button { page.it.setCollapsed(g.key, !g.collapsed) } label: { ListLabelText(label: label, first: first) }
                .buttonStyle(.pressableRow)
                .accessibilityAddTraits(.isHeader)
                .accessibilityValue(g.collapsed ? "Collapsed" : "Expanded")
                .contextMenu { groupMenu(g, page) }
        } else {
            ListLabelText(label: label, first: first).accessibilityAddTraits(.isHeader)
        }
    }

    @ViewBuilder
    private func groupMenu(_ g: GroupLine, _ page: Kept<ThreadsView>) -> some View {
        switch g.kind {
        case let .project(real, filter):
            let ws = real ? app.workspaces.first { $0.id == g.key } : nil
            if app.status.isOnline {
                Button { page.it.newChat(in: real ? g.key : nil, noProject: !real) } label: { Label("New Chat", systemImage: "square.and.pencil") }
            }
            Button { page.it.foldAll(!g.allFolded) } label: {
                Label(g.allFolded ? "Expand All Projects" : "Collapse All Projects", systemImage: g.allFolded ? "chevron.down" : "chevron.up")
            }
            if real { projectFilterMenu(g.key, filter) }
            ChatSortPicker(layout: .projects)
            if let ws, app.status.isOnline {
                Button { page.it.foldersOf = ws } label: { Label("More Folders…", systemImage: "folder.badge.gearshape") }
            }
            if real, projects.count > 1 {
                Button { page.it.reordering = true } label: { Label("Reorder Projects…", systemImage: "arrow.up.arrow.down") }
            }
            if app.status.isOnline {
                Button { page.it.creatingProject = true } label: { Label("New Project…", systemImage: "folder.badge.plus") }
            }
        case .section:
            Button { page.it.foldAll(!g.allFolded) } label: {
                Label(g.allFolded ? "Expand All" : "Collapse All", systemImage: g.allFolded ? "chevron.down" : "chevron.up")
            }
            ChatSortPicker(layout: .gtd)
        case let .smart(categoryId, _):
            Button { page.it.foldAll(!g.allFolded) } label: {
                Label(g.allFolded ? "Expand All" : "Collapse All", systemImage: g.allFolded ? "chevron.down" : "chevron.up")
            }
            Button {
                Task { await page.it.app.classifySmartCategories(mode: "recluster") }
            } label: {
                Label("Reclassify", systemImage: "arrow.clockwise")
            }
            .disabled(!app.status.isOnline || app.smartCategories.running)
            if let cid = categoryId, let cat = app.smartCategories.categories.first(where: { $0.id == cid }) {
                Divider()
                Button {
                    page.it.smartCategoryDraftName = cat.name
                    page.it.renamingSmartCategory = cat
                } label: {
                    Label("Rename Category…", systemImage: "pencil")
                }
                .disabled(!app.status.isOnline)
                Button(role: .destructive) {
                    Task { await page.it.app.removeSmartCategory(id: cid) }
                } label: {
                    Label("Delete Category", systemImage: "trash")
                }
                .disabled(!app.status.isOnline)
            }
        }
    }

    private func foldAll(_ on: Bool) {
        let s = listSections
        let keys: [String] = switch layout {
        case .gtd: s.gtd.map { "gtd:" + $0.id }
        case .smart: s.smart.map { "smart:" + $0.id }
        default: s.grouped.map(\.id)
        }
        setAllCollapsed(keys, on)
    }

    @ViewBuilder
    private func footRow(_ f: ListFoot, first: Bool, _ page: Kept<ThreadsView>) -> some View {
        let line = QuietLine(title: Text(f.title), count: f.count).padding(.top, first ? 18 : 0)
        if let route = f.route {
            rowLink(route, page) { line }
                .accessibilityElement(children: .ignore)
                .accessibilityLabel(Text(f.title))
                .accessibilityValue(f.count.map { Text("\($0) chats") } ?? Text(verbatim: ""))
                .accessibilityHint(route == PersonalRoute.sessions ? Text("Chats Alma started for background tasks") : Text(verbatim: ""))
                .accessibilityAddTraits(.isButton)
        } else {
            Button { page.it.creatingProject = true } label: { line }.buttonStyle(.pressableRow)
        }
    }

    private func emptyRow(_ e: ListEmpty) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(e == .search ? "No results" : e == .filter ? "No chats here" : "No chats yet")
                .font(.callout)
                .foregroundStyle(Theme.Text.secondary)
            if e == .filter {
                Text("Clear or switch the filter to see other chats.")
                    .font(.footnote)
                    .foregroundStyle(Theme.Text.tertiary)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.vertical, 14)
        .accessibilityElement(children: .combine)
    }

    /// A label's "#rrggbb" color.
    static func labelColor(_ hex: String) -> Color? {
        var h = hex.trimmingCharacters(in: .whitespaces)
        if h.hasPrefix("#") { h.removeFirst() }
        if h.count == 3 { h = h.map { "\($0)\($0)" }.joined() }
        guard h.count == 6, let v = UInt32(h, radix: 16) else { return nil }
        return Color(red: Double((v >> 16) & 0xFF) / 255, green: Double((v >> 8) & 0xFF) / 255, blue: Double(v & 0xFF) / 255)
    }

    // MARK: Later

    /// A new toast; the one it replaces can no longer be undone.
    fileprivate func show(_ note: UndoNote) {
        toast?.commit?()
        toast = note
    }

    private func showAfter(_ note: UndoNote) { if toast?.commit == nil { show(note) } else { nextToast = note } }

    /// In select mode a row is a check, not a way in.
    @ViewBuilder
    private func pickOrLink<L: View>(_ id: String, _ on: Bool?, _ page: Kept<ThreadsView>, @ViewBuilder label: () -> L) -> some View {
        if let on {
            Button {
                Haptics.selection()
                if on { page.it.picking?.remove(id) } else { page.it.picking?.insert(id) }
            } label: {
                HStack(spacing: 12) {
                    Image(systemName: on ? "checkmark.circle.fill" : "circle")
                        .font(.title3)
                        .foregroundStyle(on ? Theme.accent : Theme.Text.tertiary)
                        .contentTransition(.symbolEffect(.replace))
                    label()
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.pressableRow)
            .accessibilityAddTraits(on ? .isSelected : [])
        } else {
            rowLink(id, page, label: label)
        }
    }

    /// ALMA_DEV_THREADS_PICK="c1,c3": the list opens in select mode with
    /// those picked.
    private func devPick() {
        #if DEBUG
        if let ids = ProcessInfo.processInfo.environment["ALMA_DEV_THREADS_PICK"] {
            picking = Set(ids.split(separator: ",").map(String.init))
        }
        #endif
    }

    private var pickedThreads: [ChatThread] {
        guard let picked = picking else { return [] }
        return app.threads.filter { picked.contains($0.id) }
    }

    private func pickMenu(_ id: String) -> ThreadPickMenu? {
        guard let picked = picking, picked.contains(id) else { return nil }
        return pickMemo(picked) { ThreadPickMenu(allFavorited: pickedAllFavorited, canArchive: canArchivePicked) }
    }

    private var pickedAllFavorited: Bool {
        let ts = pickedThreads
        return !ts.isEmpty && ts.allSatisfy { app.isFavorited($0) }
    }

    /// Favorites every picked chat, or unfavorites them when all already are.
    fileprivate func favoritePicked() {
        let ts = pickedThreads
        guard !ts.isEmpty else { return }
        let target = !pickedAllFavorited
        Haptics.selection()
        withAnimation(Motion.snappy) { picking = nil }
        Task {
            for t in ts where app.isFavorited(t) != target { await app.toggleFavorite(t) }
        }
    }

    private var canArchivePicked: Bool { app.status.isOnline && pickedThreads.contains { app.canArchive($0) } }

    fileprivate func archivePicked() {
        guard let ids = picking, canArchivePicked else { return }
        Haptics.selection()
        withAnimation(Motion.snappy) { picking = nil }
        Task {
            let done = await app.archiveThreads(ids)
            guard !done.undo.isEmpty else { return }
            showAfter(UndoNote(text: done.count == 1 ? String(localized: "Chat archived") : String(localized: "\(done.count) chats archived")) {
                Task { for id in done.undo { await app.unarchiveThread(id) } }
            })
        }
    }

    /// The picked chats off the list at once, as one Undo.
    fileprivate func deletePicked() {
        guard let ids = picking, !ids.isEmpty else { return }
        Haptics.impact(.medium)
        withAnimation(Motion.snappy) {
            removed.formUnion(ids)
            picking = nil
        }
        show(UndoNote(text: ids.count == 1 ? String(localized: "Chat deleted") : String(localized: "\(ids.count) chats deleted")) {
            removed.subtract(ids)
        } commit: {
            Task {
                for id in ids { await app.deleteThread(id) }
                removed.subtract(ids)
            }
        })
    }

    /// Off the list at once, deleted on the Mac when Undo is no longer on
    /// offer.
    fileprivate func delete(_ t: ChatThread) {
        Haptics.impact(.medium)
        withAnimation(Motion.snappy) { _ = removed.insert(t.id) }
        show(UndoNote(text: String(localized: "Chat deleted")) {
            removed.remove(t.id)
        } commit: {
            Task {
                await app.deleteThread(t.id)
                removed.remove(t.id)
            }
        })
    }

    /// Chats put off until later, and until when; the ones whose time has
    /// come are back on the list.
    private var later: [String: Date] {
        Self.decodedLater(laterRaw).filter { $0.value > .now }
    }

    /// `laterRaw` decoded once per change: every row asks.
    @MainActor private static var laterCache: (raw: String, value: [String: Date]) = ("", [:])
    @MainActor private static func decodedLater(_ raw: String) -> [String: Date] {
        if laterCache.raw != raw { laterCache = (raw, ThreadLater.decode(raw)) }
        return laterCache.value
    }

    fileprivate func setLater(_ t: ChatThread, _ date: Date?) {
        let before = later[t.id]
        withAnimation(Motion.snappy) { storeLater(t.id, date) }
        if let date {
            show(UndoNote(text: String(localized: "Moved to Later · \(LaterChoice.when(date))")) {
                storeLater(t.id, before)
            })
        }
    }

    /// Kept on this phone only, one "id<TAB>epoch" a line; chats gone from
    /// the Mac drop out.
    private func storeLater(_ id: String, _ date: Date?) {
        var all = later
        all[id] = date
        let known = Set(app.threads.map(\.id))
        laterRaw = ThreadLater.encode(all.filter { known.contains($0.key) })
    }

    // MARK: New Replies

    /// Chats waiting on tool approval or a user question (always surfaces
    /// Lead child sessions even when completed children are hidden from Unread).
    private var needsYou: [ChatThread] {
        guard !searching else { return [] }
        return app.needsYouThreads.filter { !removed.contains($0.id) }
    }

    /// Replies that ended while their chat was closed, newest on top.
    private var newReplies: [ChatThread] {
        guard !searching else { return [] }
        return app.shownUnseenReplies.filter { !removed.contains($0.id) }
    }

    // MARK: Keyboard

    private func keyCommand(_ command: KeyRequest.Command) {
        app.keyRequest = nil
        switch command {
        case .newChat:
            closePalette()
            newChat(in: nil)
        case .palette:
            if palette { closePalette() } else {
                withAnimation(.timingCurve(0.23, 1, 0.32, 1, duration: 0.22)) { palette = true }
            }
        case .search:
            closePalette()
            if inAgents { path = [] }
            searchFocus &+= 1
            if sidebarLike {
                searchCollapse.reset()
                withAnimation(Motion.snappy) { searchShown = true }
                phoneSearchFocused = true
            }
        case .open(let i):
            closePalette()
            let chats = app.recentChats
            if chats.indices.contains(i) { app.requestedThreadId = chats[i].id }
        }
    }

    private func closePalette() {
        guard palette else { return }
        withAnimation(.timingCurve(0.23, 1, 0.32, 1, duration: 0.15)) { palette = false }
    }

    @ViewBuilder
    private var paletteLayer: some View {
        if palette {
            ZStack(alignment: .top) {
                Color.black.opacity(0.14)
                    .ignoresSafeArea()
                    .onTapGesture { closePalette() }
                    .transition(.opacity)
                ChatPalette(chats: app.recentChats, projects: app.threadProjects,
                            onOpen: { id in closePalette(); app.requestedThreadId = id },
                            onNewChat: { closePalette(); newChat(in: nil) },
                            onClose: closePalette)
                    .padding(.horizontal, 16)
                    .padding(.top, 72)
                    .transition(.scale(scale: 0.96, anchor: .top).combined(with: .opacity))
            }
        }
    }

    // MARK: Bots & Rooms

    /// The groups on top; hidden (Settings/Features.swift), the bots' chats
    /// still stay out of the list under them, as on the desktop.
    private var botsShown: Bool { botsListed && app.settings.shows(.bots) }

    private var botsListed: Bool {
        !searching && BotsSidebar.shows(supported: app.bots.supported, loaded: app.bots.loaded, bots: app.bots.bots)
    }

    /// Opens a chat from the list or the faces: picked beside it, pushed
    /// over it on a phone.
    private func openFromCard(_ id: String) {
        if usesSplit || Self.folds {
            var t = Transaction()
            t.disablesAnimations = true
            withTransaction(t) { selection.wrappedValue = id }
        } else if path.last != id {
            path.append(id)
        }
    }

    /// Alma's row on a phone whose home is her conversation goes home; a
    /// bot with no 1:1 chat yet gets one from the Mac, then opens it.
    private func openBotChat(_ bot: BotProfile) {
        if bot.isDefault, personalHomeShown { return openPersonal() }
        if let dm = bot.dmThreadId { app.requestedThreadId = dm; return }
        guard let api = app.api else { return }
        Task {
            do {
                let tid = try await api.openBotDM(bot.id)
                await app.bots.refresh(api)
                app.requestedThreadId = tid
            } catch {
                botsError = error.localizedDescription
            }
        }
    }

}

extension ThreadsView {
    /// What an iPad's sidebar list keeps of its own on each side, for the
    /// picked row's highlight (threadsListStyle).
    static let sidebarMargin: CGFloat = 8

    /// On an iPad a plain row that the list selects by its tag. A
    /// NavigationLink there is a navigation too, and iPadOS answers every
    /// tap on one with the split view's column transition: the whole
    /// sidebar shrinks and grows back.
    @ViewBuilder
    private func rowLink<Label: View>(_ id: String, _ page: Kept<ThreadsView>, @ViewBuilder label: () -> Label) -> some View {
        let label = label().frame(maxWidth: .infinity, alignment: .leading).contentShape(Rectangle())
            .beforeTap { page.it.app.readyThread(id) }
        if usesSplit && !Self.folds {
            label
        } else {
            // A Duo's list moves between the split view's sidebar and the
            // half-open arrangement, and the system draws a picked row
            // differently in each: the row is a button and the highlight
            // is drawn here. A phone's pushes the page; a NavigationLink
            // would put the system's chevron at the end of every row.
            Button { page.it.openFromCard(id) } label: { label }
                .buttonStyle(.pressableRow)
        }
    }

    @ViewBuilder
    private func chatMenu(_ t: ChatThread, _ c: ChatLine, _ look: LineLook, _ page: Kept<ThreadsView>) -> some View {
        Button { page.it.rename.begin(t.id, title: t.title) } label: { Label("Rename", systemImage: "pencil") }
            .disabled(!app.status.isOnline)
        if c.unread {
            Button { withAnimation(Motion.snappy) { page.it.app.markReplySeen(t.id) } } label: { Label("Mark as Read", systemImage: "checkmark.message") }
        }
        Button { page.it.copyReference(t) } label: { Label("Copy Reference", systemImage: "at") }
        if look.layout == .gtd {
            Menu {
                ForEach(ThreadGrouping.gtdStatuses, id: \.id) { st in
                    Button {
                        Haptics.selection()
                        Task { await page.it.app.setThreadStatus(t.id, to: st.id) }
                    } label: {
                        if t.gtdStatus == st.id {
                            Label(st.title, systemImage: "checkmark")
                        } else {
                            Label(st.title, systemImage: st.symbol)
                        }
                    }
                    .disabled(st.id == "archived" && app.archiveBlocked(t))
                }
            } label: {
                Label("Set Status", systemImage: "checklist")
            }
            .disabled(!app.status.isOnline)
        } else if t.isArchived {
            Button { Task { await page.it.app.unarchiveThread(t.id) } } label: { Label("Unarchive", systemImage: "tray") }
                .disabled(!app.status.isOnline)
        } else if app.canArchive(t) {
            Button { Task { await page.it.app.archiveThread(t.id) } } label: { Label("Archive", systemImage: "archivebox") }
                .disabled(!app.status.isOnline)
        }
        Button { Task { await page.it.app.toggleFavorite(t) } } label: {
            Label(app.isFavorited(t) ? "Unfavorite" : "Favorite", systemImage: app.isFavorited(t) ? "star.slash" : "star")
        }
        if look.layout == .smart || !app.smartCategories.categories.isEmpty {
            let curCat = app.smartCategories.assignments[t.id]?.categoryId
            Menu {
                ForEach(app.smartCategories.orderedCategories) { cat in
                    Button {
                        Haptics.selection()
                        Task { await page.it.app.assignSmartCategory(threadId: t.id, categoryId: cat.id) }
                    } label: {
                        if curCat == cat.id {
                            Label(cat.name, systemImage: "checkmark")
                        } else {
                            Label(cat.name, systemImage: cat.symbol)
                        }
                    }
                }
                if curCat != nil {
                    Divider()
                    Button {
                        Haptics.selection()
                        Task { await page.it.app.assignSmartCategory(threadId: t.id, categoryId: "") }
                    } label: {
                        Label("Move to Uncategorized", systemImage: "square.stack.3d.up")
                    }
                }
            } label: {
                Label("Smart Category", systemImage: "sparkles")
            }
            .disabled(!app.status.isOnline)
        }
        if look.picking == nil {
            Button {
                Haptics.selection()
                withAnimation(Motion.snappy) { page.it.picking = [t.id] }
            } label: { Label("Select", systemImage: "checkmark.circle") }
        }
        Button(role: .destructive) { page.it.delete(t) } label: { Label("Delete", systemImage: "trash") }
    }

    /// Which projects the Projects layout shows: a tick per project, as
    /// the desktop sidebar's footer filter (Discord: EC).
    @ViewBuilder
    private var projectScopeItems: some View {
        let scope = projectScope
        Button { projectScopeRaw = ""; spaceRaw = "" } label: {
            if scope.isEmpty && currentSpace == nil { Label("All Projects", systemImage: "checkmark") } else { Text("All Projects") }
        }
        Divider()
        ForEach(projects) { ws in
            Toggle(isOn: Binding(get: { scope.contains(ws.id) }, set: { _ in toggleProjectScope(ws.id) })) {
                Text(ws.displayName)
            }
            // Several projects ticked in one go: the menu stays (Discord: jym).
            .menuActionDismissBehavior(.disabled)
        }
        Toggle(isOn: Binding(get: { scope.contains(ThreadGrouping.uncategorized) }, set: { _ in toggleProjectScope(ThreadGrouping.uncategorized) })) {
            Text("No project")
        }
        .menuActionDismissBehavior(.disabled)
    }

    /// The Mac's workspaces, All first, in a strip that scrolls sideways:
    /// a tap keeps the list to that workspace's projects.
    private var spaceStrip: some View {
        ScrollViewReader { proxy in
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 18) {
                    spaceTab(id: "", title: String(localized: "All"))
                    ForEach(app.settings.spaces) { sp in
                        spaceTab(id: sp.id, title: sp.name.isEmpty ? String(localized: "Workspace") : sp.name)
                    }
                }
                .padding(.horizontal, ChatHome.margin)
            }
            .scrollClipDisabled()
            .onAppear { if currentSpace != nil { proxy.scrollTo(spaceRaw, anchor: .center) } }
            .onChange(of: spaceRaw) { _, id in withAnimation(Motion.snappy) { proxy.scrollTo(id, anchor: .center) } }
        }
        .frame(height: 30)
        .padding(.bottom, 6)
        .accessibilityIdentifier("threadsSpaces")
    }

    private func spaceTab(id: String, title: String) -> some View {
        let on = (currentSpace?.id ?? "") == id
        return Button {
            guard !on else { return }
            Haptics.selection()
            withAnimation(Motion.snappy) {
                spaceRaw = id
                // A workspace replaces any one-off pick from the menu, as on the desktop.
                projectScopeRaw = ""
            }
        } label: {
            Text(title)
                .font(.subheadline.weight(on ? .semibold : .regular))
                .foregroundStyle(on ? Theme.Text.primary : Theme.Text.secondary)
                .lineLimit(1)
                .padding(.vertical, 5)
                .overlay(alignment: .bottom) {
                    if on {
                        Capsule().fill(Theme.Text.primary).frame(height: 2)
                            .matchedGeometryEffect(id: "spaceMark", in: spaceMark)
                    }
                }
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .id(id)
        .accessibilityAddTraits(on ? .isSelected : [])
    }

    private func toggleProjectScope(_ id: String) {
        Haptics.selection()
        // A one-off pick steps out of the workspace, as on the desktop.
        spaceRaw = ""
        var s = projectScope
        if s.contains(id) { s.remove(id) } else { s.insert(id) }
        // Only ids still on this computer; picking every one is All.
        let known = Set(projects.map(\.id) + [ThreadGrouping.uncategorized])
        s.formIntersection(known)
        if s == known { s = [] }
        withAnimation(Motion.snappy) { projectScopeRaw = s.sorted().joined(separator: ",") }
    }

    /// A project's chat filters, in its menu (ProjectChatFilter).
    @ViewBuilder
    fileprivate func projectFilterMenu(_ id: String, _ filter: ProjectChatFilter) -> some View {
        Menu {
            projectFilterToggle(id, filter, .unrenamed, "Not Renamed", "pencil.slash")
            projectFilterToggle(id, filter, .waiting, "Waiting for Me", "clock")
            projectFilterToggle(id, filter, .unread, "Unread Replies", "envelope.badge")
            if !filter.isEmpty {
                Button { setProjectFilter(id, []) } label: { Label("Show All Chats", systemImage: "line.3.horizontal.decrease.circle") }
            }
        } label: {
            Label("Filter Chats", systemImage: "line.3.horizontal.decrease.circle")
        }
    }

    fileprivate func projectFilterToggle(_ id: String, _ filter: ProjectChatFilter, _ bit: ProjectChatFilter, _ title: LocalizedStringKey, _ symbol: String) -> some View {
        Toggle(isOn: Binding(get: { filter.contains(bit) }, set: { _ in toggleProjectFilter(id, bit) })) {
            Label(title, systemImage: symbol)
        }
    }

    fileprivate func toggleProjectFilter(_ id: String, _ bit: ProjectChatFilter) {
        var f = ProjectChatFilter.decode(projectFiltersRaw)[id] ?? []
        f.formSymmetricDifference(bit)
        setProjectFilter(id, f)
    }

    fileprivate func setProjectFilter(_ id: String, _ f: ProjectChatFilter) {
        var all = ProjectChatFilter.decode(projectFiltersRaw)
        all[id] = f.isEmpty ? nil : f
        let known = Set(app.workspaces.map(\.id))
        withAnimation(Motion.snappy) { projectFiltersRaw = ProjectChatFilter.encode(all.filter { known.contains($0.key) }) }
    }

    /// A filtered project with no chat left: says so, and how back.
    private func filterEmptyRow(_ id: String, _ page: Kept<ThreadsView>) -> some View {
        Button { page.it.setProjectFilter(id, []) } label: {
            HStack(spacing: 7) {
                Text("No matching chats").foregroundStyle(Theme.Text.tertiary)
                Text("Show All Chats").foregroundStyle(Theme.Text.secondary)
                Spacer(minLength: 0)
            }
            .font(.system(size: 14))
            .lineLimit(1)
            .frame(minHeight: 38)
            .contentShape(Rectangle())
        }
        .buttonStyle(.pressableRow)
    }

    /// nested's rows with the computer's thread groups (ThreadGroupRows.swift),
    /// cut to shown when the list folds to its recent few.
    fileprivate func groupedRows(_ nested: [ThreadGrouping.NestedThread], shown: [ChatThread]?, openId: String?) -> [ThreadGrouping.GroupedRow] {
        let items: [ThreadGrouping.NestedThread]
        if let shown {
            let ids = Set(shown.map(\.id))
            items = nested.filter { ids.contains($0.id) }
        } else {
            items = nested
        }
        return ThreadGrouping.threadGroupRows(items, counts: ThreadGrouping.threadGroupCounts(nested),
                                              isCollapsed: { collapsed.contains(ThreadGrouping.threadGroupKey($0)) && !searching },
                                              openId: openId)
    }

    /// A thread group's heading in a list: its name and count, tapped to
    /// fold its chats (the desktop sidebar's group row).
    private func threadGroupRow(_ g: ThreadGroup, count: Int, collapsed isCollapsed: Bool, _ page: Kept<ThreadsView>) -> some View {
        let key = ThreadGrouping.threadGroupKey(g.id)
        return Button { page.it.setCollapsed(key, !isCollapsed) } label: {
            HStack(spacing: 7) {
                Image(systemName: isCollapsed ? "folder" : "folder.fill")
                    .font(.system(size: 13))
                    .foregroundStyle(Theme.Text.tertiary)
                Text(g.name)
                    .font(.callout)
                    .foregroundStyle(Theme.Text.secondary)
                    .lineLimit(1)
                Spacer(minLength: 8)
                Text(count, format: .number)
                    .font(.footnote.monospacedDigit())
                    .foregroundStyle(Theme.Text.tertiary)
                Image(systemName: "chevron.right")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(Theme.Text.tertiary)
                    .rotationEffect(.degrees(isCollapsed ? 0 : 90))
            }
            .frame(minHeight: 41)
            .contentShape(Rectangle())
        }
        .buttonStyle(.pressableRow)
        .accessibilityAddTraits(.isHeader)
        .accessibilityValue(isCollapsed ? "Collapsed" : "Expanded")
    }

}

/// On a Lead's row: how many chats it holds, and a chevron that folds them
/// under it or lets them out (the desktop sidebar's fold, lead_nest.go).
/// Down while folded, up while open.
private struct LeadFoldToggle: View {
    let kids: Int
    let folded: Bool
    let action: () -> Void

    var body: some View {
        Button {
            Haptics.selection()
            action()
        } label: {
            HStack(spacing: 4) {
                Text(kids, format: .number)
                    .font(.footnote.monospacedDigit())
                Image(systemName: "chevron.down")
                    .font(.caption2.weight(.semibold))
                    .rotationEffect(.degrees(folded ? 0 : 180))
            }
            .foregroundStyle(Theme.Text.secondary)
            .padding(.horizontal, 8)
            .padding(.vertical, 4)
            .background(Capsule().fill(Color(uiColor: .tertiarySystemFill)))
            .contentShape(Capsule())
        }
        .buttonStyle(.borderless)
        .accessibilityLabel(folded ? Text("Show its threads") : Text("Hide its threads"))
        .accessibilityIdentifier("threads.leadFold")
    }
}

/// A row rebuilt only when its line changes, or what it read from the
/// model does (its body tracks that itself).
private struct ThreadListCell<Content: View>: View, Equatable {
    let line: ThreadListLine
    let look: LineLook
    @ViewBuilder let content: () -> Content

    nonisolated static func == (a: Self, b: Self) -> Bool { a.line == b.line && a.look == b.look }

    var body: some View { content().frame(maxWidth: .infinity, alignment: .leading) }
}

private struct ThreadListRowBackground: View {
    let picked: Bool
    let inset: CGFloat

    var body: some View {
        if picked {
            RoundedRectangle(cornerRadius: 10, style: .continuous).fill(Theme.Surface.composer).padding(.horizontal, inset)
        } else {
            Color.clear
        }
    }
}

private extension View {
    /// Reports where this row sits on screen, for pull detection. Only
    /// the first row probes; the rest resolve to a constant. Global
    /// coordinates, because the chrome above the list is measured in the
    /// same space and a named space does not reach into a safe-area inset.
    func pullProbe(_ enabled: Bool, scroll: BandCollapse, hold: ListHold, _ report: @escaping (CGFloat) -> Void) -> some View {
        onGeometryChange(for: CGFloat.self) { enabled ? $0.frame(in: .global).minY : 0 } action: { if enabled { report($0) } }
            // The list's scroll view, for the search field's room at its
            // top (BandCollapse).
            .background {
                if enabled {
                    ScrollViewFinder {
                        if scroll.scrollView !== $0 { scroll.scrollView = $0 }
                        hold.follow($0)
                    }
                }
            }
    }

    /// One list for every layout: a switch changes its rows, and nothing
    /// moves sideways (Discord: yetone, "太可怕了").
    @ViewBuilder
    func threadsListStyle(sidebar: Bool) -> some View {
        if sidebar {
            // The sidebar style's own margins put the rows a gutter inside
            // the search field; a thin one is left for the picked row's
            // highlight.
            listStyle(.sidebar).contentMargins(.horizontal, ThreadsView.sidebarMargin, for: .scrollContent)
        } else {
            listStyle(.plain).listSectionSpacing(0).noTopEdge()
        }
    }
}

/// A list on the system's glass ends where the titles and the search field
/// begin, its rows fading out over the last few points: there is no page
/// colour to cover them with, and they read through both.
private struct GlassEdges: ViewModifier {
    let on: Bool

    @ViewBuilder
    func body(content: Content) -> some View {
        if on {
            content.mask {
                VStack(spacing: 0) {
                    LinearGradient(colors: [.clear, .black], startPoint: .top, endPoint: .bottom).frame(height: 10)
                    Color.black
                    LinearGradient(colors: [.black, .clear], startPoint: .top, endPoint: .bottom).frame(height: 10)
                }
                .ignoresSafeArea(edges: .horizontal)
            }
        } else {
            content
        }
    }
}

/// What stands over the list. On a page it is a band the rows pass under,
/// hidden by its fill. An iPad's sidebar is the system's glass, which has no
/// fill to hide them with: there the list begins under the band (GlassEdges).
private struct ListTop<Band: View>: ViewModifier {
    let apart: Bool
    @ViewBuilder let band: () -> Band

    func body(content: Content) -> some View {
        if apart {
            VStack(spacing: 0) {
                band()
                content
            }
        } else {
            content.topBand(band)
        }
    }
}

/// A chat in the archived and the background lists: its title and when it
/// last moved, its project under them.
struct ThreadRow: View {
    let thread: ChatThread
    var project: String? = nil
    /// A favorite change the Mac hasn't confirmed: the state asked for.
    var favoritePending: Bool? = nil

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            HStack(alignment: .center, spacing: 8) {
                HStack(spacing: 5) {
                    // Outlined while the change is on its way, filled once the Mac has it.
                    if favoritePending != nil {
                        Image(systemName: "star").font(.caption2).foregroundStyle(Theme.Personal.amber)
                    } else if thread.isFavorited {
                        Image(systemName: "star.fill").font(.caption2).foregroundStyle(Theme.Personal.amber)
                    }
                    Text(thread.displayTitle)
                        .font(.callout.weight(.medium))
                        .foregroundStyle(Theme.Text.primary)
                        .lineLimit(1)
                }
                Spacer(minLength: 6)
                HStack(spacing: 5) {
                    if thread.isGenerating {
                        BotActivityDot()
                        Text("Working…")
                            .font(.caption.weight(.medium))
                            .foregroundStyle(Theme.Personal.teal)
                    } else {
                        Text(thread.updatedAt, format: .relative(presentation: .named))
                            .font(.caption.monospacedDigit())
                            .foregroundStyle(Theme.Text.tertiary)
                    }
                }
                .lineLimit(1)
                .layoutPriority(1)
            }
            if let project {
                Text(project)
                    .font(.caption)
                    .foregroundStyle(Theme.Text.secondary)
                    .lineLimit(1)
            }
        }
        .padding(.vertical, 1)
    }
}

extension ThreadsView {
    /// `@[title](alma://thread/<id>)`: pasted into a composer (here or on the
    /// Mac) it becomes an @ reference to this chat.
    func copyReference(_ t: ChatThread) {
        let label = ComposerReferences.sanitizeLabel(t.title.isEmpty ? "Untitled" : t.title)
        UIPasteboard.general.string = "@[\(label)](alma://thread/\(t.id))"
        Haptics.selection()
    }
}

/// A grip on the list column's trailing edge: drag it to make the list
/// wider or narrower, double-tap it for the standard width again. Each
/// width under the finger goes to `live`; the last lands in `commit` when
/// the finger lifts (0 for the standard one).
private struct ColumnResizeHandle: View {
    let width: CGFloat
    let range: ClosedRange<CGFloat>
    let live: (CGFloat) -> Void
    let commit: (Double) -> Void
    @State private var start: CGFloat?
    @State private var last: CGFloat?
    /// Down until the drag ends or the system takes the touch away; a
    /// taken touch never reaches `onEnded`.
    @GestureState private var held = false

    var body: some View {
        let dragging = start != nil
        Color.clear
            .frame(width: 14)
            .frame(maxHeight: .infinity)
            .contentShape(Rectangle())
            .overlay(alignment: .trailing) {
                Capsule()
                    .fill(Theme.Text.secondary.opacity(dragging ? 0.7 : 0.25))
                    .frame(width: dragging ? 4 : 3, height: dragging ? 44 : 32)
                    .padding(.trailing, 3)
                    .animation(Motion.snappy, value: dragging)
            }
            .gesture(
                DragGesture(minimumDistance: 2, coordinateSpace: .global)
                    .updating($held) { _, held, _ in held = true }
                    .onChanged { g in
                        if start == nil {
                            start = width
                            Haptics.selection()
                        }
                        let w = min(max((start ?? width) + g.translation.width, range.lowerBound), range.upperBound).rounded()
                        guard w != last else { return }
                        last = w
                        live(w)
                    }
                    .onEnded { _ in finish() }
            )
            .onChange(of: held) { _, down in if !down { finish() } }
            .onTapGesture(count: 2) {
                Haptics.selection()
                commit(0)
            }
            .accessibilityLabel("Resize list")
            .accessibilityHint("Drag sideways to resize; double-tap for the standard width.")
    }

    private func finish() {
        guard start != nil else { return }
        commit(Double(last ?? width))
        start = nil
        last = nil
    }
}

/// Gives the list column its width on the split view itself, as a share
/// of the window. On iPadOS 26 and later `navigationSplitViewColumnWidth`
/// never reaches the column (it stays at the system's 320), and widths
/// set on the split view are put back to automatic by SwiftUI on its next
/// update, so a drag moved nothing under the finger. The fraction is left
/// alone; set in the gesture's own update and laid out at once, the column
/// moves in the same frame as the finger.
@MainActor
final class SplitColumnWidth {
    weak var split: UISplitViewController? {
        didSet { apply(fraction) }
    }
    private(set) var fraction: CGFloat = 0
    /// The next change moves, rather than jumps (double-tap back to the
    /// standard width).
    var animateNext = false
    /// A finger is moving the edge: the width goes on here frame by frame
    /// and reaches the view's state only when it lifts.
    var live = false
    /// The page beside the list keeps its leading inset while `live` (see
    /// `HeldDetail`).
    let hold = ColumnHold()

    func apply(_ fraction: CGFloat) {
        self.fraction = fraction
        guard let split, fraction > 0, abs(split.preferredPrimaryColumnWidthFraction - fraction) > 0.0001 else { return }
        let set = {
            split.preferredPrimaryColumnWidthFraction = fraction
            split.view.layoutIfNeeded()
        }
        if animateNext {
            animateNext = false
            UIViewPropertyAnimator(duration: 0.25, controlPoint1: CGPoint(x: 0.77, y: 0), controlPoint2: CGPoint(x: 0.175, y: 1), animations: set)
                .startAnimation()
        } else {
            UIView.performWithoutAnimation(set)
        }
    }
}

@Observable
final class ColumnHold {
    /// The page's leading inset, kept while a finger moves the list's edge.
    var inset: CGFloat?
    /// The page's leading inset as it is now: where a hold starts from.
    @ObservationIgnored var leading: CGFloat = 0
}

/// The page beside the list. The split lays it out across the whole
/// window and tells it where the list ends only through its leading
/// safe-area inset, so moving the list's edge changed that inset on every
/// frame. Everything in the page that reads its place (the title, the
/// composer, the rows) wrote it back each time and the chat page was built
/// again about once a frame: on a device the edge fell behind the finger.
/// While a finger is on the edge the page keeps the inset it had (the
/// list slides over it, or uncovers its background), and it's laid out at
/// the new one once, when the finger lifts. Only this view reads `hold`.
private struct HeldDetail<Content: View>: View {
    let hold: ColumnHold
    @ViewBuilder let content: Content

    var body: some View {
        let inset = hold.inset
        content
            .safeAreaPadding(.leading, inset ?? 0)
            .ignoresSafeArea(.container, edges: inset == nil ? [] : .leading)
            .background(Theme.Surface.background.ignoresSafeArea())
            .onGeometryChange(for: CGFloat.self) { $0.safeAreaInsets.leading } action: { hold.leading = $0 }
    }
}

/// Hands the split view the list sits in to `column`, once in a window.
private struct SplitViewFinder: UIViewRepresentable {
    let column: SplitColumnWidth

    func makeUIView(context: Context) -> Probe {
        let v = Probe()
        v.isUserInteractionEnabled = false
        v.column = column
        return v
    }

    func updateUIView(_ uiView: Probe, context: Context) { uiView.column = column }

    final class Probe: UIView {
        var column: SplitColumnWidth?
        override func didMoveToWindow() {
            super.didMoveToWindow()
            guard window != nil else { return }
            var r: UIResponder? = self
            while let n = r?.next {
                if let split = n as? UISplitViewController {
                    // Not inside the layout pass that put this view here.
                    DispatchQueue.main.async { [weak self] in self?.column?.split = split }
                    return
                }
                r = n
            }
        }
    }
}

/// The search field floats along the bottom of the list, in reach of the
/// thumb and out of the way of the list's buttons up top. The system's
/// search won't go there in a sidebar (an iPad, an open Duo): it pins it
/// under the bar, so the list keeps a field of its own.
struct ListSearch: ViewModifier {
    @Binding var query: String
    /// The page on top of the stack: a new one means a chat was picked.
    var openPage: String?
    var on = true
    /// Bumped from outside (⌘F) to put the keyboard in the field.
    var focusRequest = 0
    /// Page color faded behind the floating search capsule so scrolling rows
    /// melt cleanly instead of colliding sharply through its glass.
    var fadeColor: Color? = nil
    @FocusState private var focused: Bool
    /// The window's bottom safe-area inset: the home indicator's band.
    @State private var bottomSafe: CGFloat = 0
    @State private var keyboard = false

    /// Under the field: BottomLine's, which the composer beside it keeps too.
    private var gap: CGFloat { BottomLine.gap(homeInset: bottomSafe, keyboard: keyboard) }

    func body(content: Content) -> some View {
        if on { applied(content) } else { content }
    }

    private func applied(_ content: Content) -> some View {
        content
            // A floating or split iPad keyboard (and many third-party ones)
            // has no hide key, so the field needs ways to let go of its own:
            // scrolling the list, the search key, Esc, and the button below.
            .scrollDismissesKeyboard(.immediately)
            // Picking a chat from the results lets go of the field too. Not
            // by a tap gesture on the list: a recognized tap there cancels
            // the touch the list's own row selection waits for, and tapping a
            // chat opened nothing.
            .onChange(of: openPage) { _, _ in if focused { focused = false } }
            .onChange(of: focusRequest) { _, _ in focused = true }
            .safeAreaInset(edge: .bottom, spacing: 0) {
                HStack(spacing: 10) {
                    field
                    if focused {
                        Button {
                            focused = false
                        } label: {
                            Image(systemName: "keyboard.chevron.compact.down")
                                .font(.system(size: 17, weight: .medium))
                                .foregroundStyle(.primary)
                                .frame(width: 44, height: 44)
                                .contentShape(Circle())
                        }
                        .buttonStyle(.plain)
                        .floatingChrome(Circle())
                        .accessibilityLabel("Hide Keyboard")
                        .transition(.scale(scale: 0.6).combined(with: .opacity))
                    }
                }
                .animation(Motion.snappy, value: focused)
                .padding(.horizontal, 16)
                .padding(.top, 8)
                .padding(.bottom, max(0, gap))
                .animation(Motion.snappy, value: gap)
                .background(alignment: .top) {
                    if let fadeColor {
                        ListSearchBottomFade(color: fadeColor)
                    }
                }
            }
            // Sunk into the home indicator's band the way the composer
            // beside it sinks (ChatView, AgentPaneView): the band given up
            // and the part kept given back as safe area, not a negative
            // padding. So a keyboard lifting the page lifts both from one
            // edge and they stay level, and the field's lowest points stay
            // in the safe area, where iOS 26.1+ still hands them taps.
            .safeAreaPadding(.bottom, gap < 0 ? max(0, bottomSafe + gap) : 0)
            .ignoresSafeArea(.container, edges: gap < 0 ? .bottom : [])
            // The list's own geometry says nothing of the band (it scrolls
            // under it): the window tells.
            .background { WindowBottomInset(inset: $bottomSafe) }
            .modifier(KeyboardDocked(docked: $keyboard))
    }

    private var field: some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass").foregroundStyle(.secondary)
            TextField("Search", text: $query)
                .focused($focused)
                .submitLabel(.search)
                .autocorrectionDisabled()
                .textInputAutocapitalization(.never)
                .onSubmit { focused = false }
                .onKeyPress(.escape) {
                    focused = false
                    return .handled
                }
            if !query.isEmpty {
                Button {
                    query = ""
                } label: {
                    Image(systemName: "xmark.circle.fill").foregroundStyle(.secondary)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("Clear Search")
            }
        }
        .padding(.horizontal, 14)
        .frame(height: 44)
        .contentShape(Capsule())
        .onTapGesture { focused = true }
        .floatingChrome(Capsule(), interactive: false)
    }
}

/// The system's search field in the bottom toolbar, the new-chat button
/// beside it.
private struct BottomBarSearch<Compose: View>: ViewModifier {
    let on: Bool
    @Binding var query: String
    let compose: Compose

    func body(content: Content) -> some View {
        if on, #available(iOS 26.0, *) {
            content
                .searchable(text: $query, prompt: Text("Search"))
                .toolbar {
                    DefaultToolbarItem(kind: .search, placement: .bottomBar)
                    ToolbarSpacer(.fixed, placement: .bottomBar)
                    ToolbarItem(placement: .bottomBar) { compose }
                }
        } else {
            content
        }
    }
}

/// Isolated leaf view for the herdr blocked badge so `ThreadsView.body` does
/// not observe herdr snapshot ticks every 1-2s.
private struct HerdrBlockedDot: View {
    @AppEnvironment private var app

    var body: some View {
        if app.anyAgentBlocked {
            Circle().fill(Theme.Status.waiting).frame(width: 7, height: 7).offset(x: 3, y: -2)
        }
    }
}

/// Where a bar at the foot of the window ends: the sidebar's search field
/// (ListSearch) and the composer beside it, a chat's or a herdr chat's,
/// end on this one line, so on an iPad the two columns' bars sit level.
/// Over the home indicator's band a bar would float a full inset plus its
/// margin above the edge, higher than the system's own bottom bars: it
/// sinks part way into the band. On the keyboard it keeps its margin.
/// A folded iPhone Duo stands the system's tab bar in the rail beside the
/// composer, its foot on this same line (24pt off the edge, over a 34pt
/// band): a composer there ends on it too.
@MainActor
enum BottomLine {
    static let margin: CGFloat = 8

    /// Whether a composer has a neighbour to end level with: a sidebar's
    /// search field (regular width), or the tabs down a Duo's rail (`rail`,
    /// a RailProbe's answer). A phone held upright has neither.
    static func applies(_ sizeClass: UserInterfaceSizeClass?, rail: Bool) -> Bool {
        sizeClass == .regular || rail
    }

    /// How far a page sinks into the band for a composer that keeps its own
    /// `margin` under it to end on the line; 0 where it stays put.
    static func sink(_ sizeClass: UserInterfaceSizeClass?, rail: Bool, keyboard: Bool) -> CGFloat {
        guard applies(sizeClass, rail: rail), !keyboard else { return 0 }
        return max(0, margin - gap(homeInset: homeInset, keyboard: false))
    }

    /// From the bar's lower edge down to the safe area's, in a window whose
    /// bottom inset (the home indicator, never the keyboard) is `homeInset`;
    /// negative where the bar sinks into the band. An iPad's 20pt band:
    /// -4, the bar 16pt off the screen's edge.
    static func gap(homeInset: CGFloat, keyboard: Bool) -> CGFloat {
        keyboard ? margin : margin - min(18, max(0, homeInset - margin))
    }

    /// The key window's bottom safe area: the home indicator, never the keyboard.
    static var homeInset: CGFloat {
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        let window = scenes.lazy.compactMap(\.keyWindow).first ?? scenes.first?.windows.first
        return window?.safeAreaInsets.bottom ?? 0
    }
}

/// Whether a docked keyboard (a software one, or a hardware keyboard's
/// bar) holds up the foot of the window. Every bar on BottomLine asks
/// this, the sidebar's search and the composer beside it alike, and all
/// of them get one answer: the window's own keyboard layout guide, which
/// moves with the keyboard safe area SwiftUI lifts the bars on. A
/// floating or split keyboard leaves the guide on the safe area: not
/// docked.
///
/// Not from a safe area measured in the page, which the bar's own gap
/// feeds back into (iOS 27.0 laid a chat out for ever as the keyboard
/// went down: ChatView's `composerBottomGap`). Nor from the keyboard's
/// notices, their frame against the screen's edge: a third-party
/// keyboard on an iPad failed that test while SwiftUI still lifted the
/// page, so the sidebar's search sank 4pt into the keyboard and a herdr
/// composer beside it stood 16pt above it; and a view that came in
/// with the keyboard already up never heard a notice at all.
struct KeyboardDocked: ViewModifier {
    @Binding var docked: Bool

    func body(content: Content) -> some View {
        content.background { KeyboardDockProbe(docked: $docked).frame(width: 0, height: 0) }
    }
}

private struct KeyboardDockProbe: UIViewRepresentable {
    @Binding var docked: Bool

    func makeUIView(context: Context) -> Probe {
        let probe = Probe()
        probe.isUserInteractionEnabled = false
        return probe
    }

    func updateUIView(_ probe: Probe, context: Context) {
        probe.report = { value in if docked != value { docked = value } }
        probe.send()
    }

    final class Probe: UIView {
        var report: ((Bool) -> Void)?

        override func didMoveToWindow() {
            super.didMoveToWindow()
            NotificationCenter.default.removeObserver(self)
            guard let window else { return }
            guard let guide = KeyboardGuideTracker.install(in: window) else { return }
            NotificationCenter.default.addObserver(self, selector: #selector(changed), name: KeyboardGuideTracker.changed, object: guide)
            send()
        }

        @objc private func changed() { send() }

        func send() {
            guard let docked = window.flatMap(KeyboardGuideTracker.find)?.docked else { return }
            DispatchQueue.main.async { [weak self] in self?.report?(docked) }
        }
    }
}

/// A point-wide strip from the keyboard layout guide's top to the foot of
/// the window's root view: taller than the root's bottom safe area, a
/// docked keyboard stands there. One per window, shared by every probe in
/// it. The root view's guide, not the window's: a UIWindow's own guide
/// stays at its foot, 0pt tall, whatever the keyboard does.
final class KeyboardGuideTracker: UIView {
    static let changed = Notification.Name("AlmaKeyboardGuideChanged")
    private(set) var docked = false

    static func find(in window: UIWindow) -> KeyboardGuideTracker? {
        window.rootViewController?.view.subviews.lazy.compactMap { $0 as? KeyboardGuideTracker }.first
    }

    static func install(in window: UIWindow) -> KeyboardGuideTracker? {
        if let tracker = find(in: window) { return tracker }
        guard let root = window.rootViewController?.view else { return nil }
        let tracker = KeyboardGuideTracker()
        tracker.isUserInteractionEnabled = false
        tracker.accessibilityElementsHidden = true
        tracker.translatesAutoresizingMaskIntoConstraints = false
        root.insertSubview(tracker, at: 0)
        NSLayoutConstraint.activate([
            tracker.leadingAnchor.constraint(equalTo: root.leadingAnchor),
            tracker.widthAnchor.constraint(equalToConstant: 1),
            tracker.topAnchor.constraint(equalTo: root.keyboardLayoutGuide.topAnchor),
            tracker.bottomAnchor.constraint(equalTo: root.bottomAnchor),
        ])
        root.layoutIfNeeded()
        return tracker
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        update()
    }

    override func safeAreaInsetsDidChange() {
        super.safeAreaInsetsDidChange()
        update()
    }

    private func update() {
        guard let root = superview else { return }
        var now = bounds.height > root.safeAreaInsets.bottom + 1
        #if DEBUG
        // UI tests: every bar told "no keyboard" while one is up, the
        // misreading that once split the two columns' bars.
        if ProcessInfo.processInfo.environment["ALMA_DEV_KB_UNDOCKED"] == "1" { now = false }
        #endif
        guard now != docked else { return }
        docked = now
        NotificationCenter.default.post(name: Self.changed, object: self)
    }
}

/// The window's bottom safe-area inset (the home indicator's band).
private struct WindowBottomInset: UIViewRepresentable {
    @Binding var inset: CGFloat

    func makeUIView(context: Context) -> Probe {
        let probe = Probe()
        probe.isUserInteractionEnabled = false
        updateUIView(probe, context: context)
        return probe
    }

    func updateUIView(_ probe: Probe, context: Context) {
        probe.report = { value in if inset != value { inset = value } }
    }

    final class Probe: UIView {
        var report: ((CGFloat) -> Void)?
        override func didMoveToWindow() { super.didMoveToWindow(); send() }
        override func safeAreaInsetsDidChange() { super.safeAreaInsetsDidChange(); send() }
        override func layoutSubviews() { super.layoutSubviews(); send() }
        private func send() {
            guard let value = window?.safeAreaInsets.bottom else { return }
            DispatchQueue.main.async { [weak self] in self?.report?(value) }
        }
    }
}

/// Where the app opens: Alma's home, or herdr for those who come to drive
/// their agents.
enum LaunchPage: String {
    /// Chats opens on the chat list over Alma's conversation, for those
    /// who don't use her page (Discord: flydreamu2).
    case home, chats, herdr
    static let key = "launch.page"
}

/// Use on this phone: Alma, herdr or both, or the same as the computer's
/// Settings → General → Use (the default). The phone's own choice, kept
/// here and never sent to the computer (Discord: royce).
enum PhoneUse: String, CaseIterable {
    case computer, both, alma, herdr
    static let key = "phone.use"

    var label: LocalizedStringKey {
        switch self {
        case .computer: "Same as computer"
        case .both: "Alma and herdr"
        case .alma: "Alma only"
        case .herdr: "herdr only"
        }
    }

    func alma(_ s: AppSettings) -> Bool {
        switch self {
        case .computer: s.almaEnabled
        case .both, .alma: true
        case .herdr: false
        }
    }

    func herdr(_ s: AppSettings) -> Bool {
        switch self {
        case .computer: s.herdrEnabled
        case .both, .herdr: true
        case .alma: false
        }
    }

    /// What the phone shows: both, Alma only or herdr only (never
    /// .computer). herdr only while herdr is there, so the app never
    /// opens on nothing; nil while herdr has yet to answer.
    func shown(_ s: AppSettings, herdrAvailable: Bool?) -> PhoneUse? {
        guard herdr(s) else { return .alma }
        guard let herdrAvailable else { return nil }
        guard herdrAvailable else { return .alma }
        return alma(s) ? .both : .herdr
    }

    /// Where `shown` was last read, per computer.
    static let shownKey = "launch.shown"
}

/// Chats put off until later, as kept in the phone's defaults.
enum ThreadLater {
    static func decode(_ raw: String) -> [String: Date] {
        var out: [String: Date] = [:]
        for line in raw.split(separator: "\n") {
            let f = line.split(separator: "\t")
            if f.count == 2, let s = Double(f[1]) { out[String(f[0])] = Date(timeIntervalSince1970: s) }
        }
        return out
    }

    static func encode(_ later: [String: Date]) -> String {
        later.sorted { $0.key < $1.key }.map { "\($0.key)\t\(Int($0.value.timeIntervalSince1970))" }.joined(separator: "\n")
    }
}


/// The edge swipe back on a page that hides its navigation bar: UIKit's own
/// edge recognizer never even gets the touch while the bar is hidden.
///
/// A view in the page finds its navigation controller up the responder
/// chain once it's in a window and gives it, once and for good, a pan of
/// its own from the left edge (`Delegate`), armed only while the bar is
/// hidden; with the bar showing UIKit's own swipe does the work. The earlier
/// per-page delegate on UIKit's recognizer left the chat over the list
/// without a swipe back at all (Discord: Been).
struct EdgeSwipeBack: UIViewRepresentable {
    func makeUIView(context: Context) -> Probe { Probe() }
    func updateUIView(_ view: Probe, context: Context) { view.install() }

    final class Probe: UIView {
        override func didMoveToWindow() {
            super.didMoveToWindow()
            install()
        }

        override func layoutSubviews() {
            super.layoutSubviews()
            install()
        }

        func install() {
            guard window != nil else { return }
            var next: UIResponder? = self
            while let r = next, !(r is UINavigationController) { next = r.next }
            guard let nav = next as? UINavigationController else { return }
            Delegate.install(on: nav)
        }
    }

    /// With the bar hidden UIKit's own edge recognizer never gets the touch
    /// at all, whatever its delegate says; so the swipe is a pan of ours on
    /// the navigation view, from the left edge, that drives UIKit's own
    /// interactive pop (the same transition, the same follow-the-finger).
    @MainActor final class Delegate: NSObject, UIGestureRecognizerDelegate {
        private static var key: UInt8 = 0
        weak var nav: UINavigationController?
        private var pan: UIPanGestureRecognizer?
        /// How far in from the left edge a swipe back may start.
        private let edgeWidth: CGFloat = 28

        static func install(on nav: UINavigationController) {
            guard let edge = nav.interactivePopGestureRecognizer, let view = edge.view else { return }
            if objc_getAssociatedObject(nav, &key) is Delegate { return }
            let mine = Delegate()
            mine.nav = nav
            objc_setAssociatedObject(nav, &key, mine, .OBJC_ASSOCIATION_RETAIN_NONATOMIC)
            guard let targets = edge.value(forKey: "targets") as? [NSObject],
                  let target = targets.first?.value(forKey: "target") as AnyObject? else { return }
            let pan = UIPanGestureRecognizer(target: target, action: NSSelectorFromString("handleNavigationTransition:"))
            pan.maximumNumberOfTouches = 1
            pan.delegate = mine
            view.addGestureRecognizer(pan)
            mine.pan = pan
        }

        private var armed: Bool {
            guard let nav else { return false }
            return nav.isNavigationBarHidden && nav.viewControllers.count > 1 && nav.transitionCoordinator == nil && !LeadingPush.leadingOnTop(nav)
        }

        func gestureRecognizer(_ g: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
            guard armed, let view = g.view else { return false }
            return touch.location(in: view).x <= edgeWidth
        }

        func gestureRecognizerShouldBegin(_ g: UIGestureRecognizer) -> Bool {
            guard armed, let pan = g as? UIPanGestureRecognizer else { return false }
            let v = pan.velocity(in: pan.view)
            return v.x > 0 && abs(v.x) > abs(v.y)
        }

        // A swipe from the edge wins over the page's own scrolling.
        func gestureRecognizer(_ g: UIGestureRecognizer, shouldBeRequiredToFailBy other: UIGestureRecognizer) -> Bool {
            other is UIPanGestureRecognizer && other.view is UIScrollView
        }

        // The chat's own drag (the one that lets go of the stream's bottom)
        // starts sooner than a pan does, and would keep this one from ever
        // being asked to begin: from the edge they both run.
        func gestureRecognizer(_ g: UIGestureRecognizer, shouldRecognizeSimultaneouslyWith other: UIGestureRecognizer) -> Bool {
            !(other is UIPanGestureRecognizer && other.view is UIScrollView)
        }
    }
}

/// A face in the strip: a bot, or a room of them.
/// Counts up; held by a view without being its state.
final class Counter {
    private(set) var value = 0
    func bump() { value &+= 1 }
}

/// Where each layout was left, for the one list they share. The faces above
/// the titles stay put on a switch; a list scrolled past them comes back to
/// the chat it was left at (Discord: Been), never to rows further up than
/// its own top.
@MainActor
final class ListPlaces {
    /// The top visible row, how far above the viewport's top it sits, and
    /// the offset. Rows not drawn yet are laid out by estimate, so an offset
    /// alone lands on other rows.
    private typealias Place = (y: CGFloat, row: IndexPath?, delta: CGFloat)
    private var left: [String: Place] = [:]
    /// Where the last switch put the list. Still there: nobody has scrolled
    /// since, up to the faces least of all.
    private var rested: CGFloat?
    /// The place to go to, taken before the new rows are drawn.
    private var ahead: AnyObject?

    func leave(_ layout: String, _ list: UIScrollView?) {
        guard let list else { return }
        let top = Self.topRow(list)
        left[layout] = (list.contentOffset.y, top?.0, top?.1 ?? 0)
    }

    /// The new layout's rows are in the list after this turn of the loop.
    /// They are drawn at the end of it, so by then the list has to be at its
    /// new place: moved only afterwards, it drew a screenful where the old
    /// layout had been, then another where this one belongs
    /// (postmortem/611). The look after that stays: rows sized by estimate
    /// until then can move the place by a little.
    func enter(_ layout: String, _ list: UIScrollView?) {
        guard let cv = list as? UICollectionView, let pin = Self.pin(cv) else { return }
        let y = cv.contentOffset.y
        let facesInView = pin > -cv.adjustedContentInset.top && y <= pin + 0.5
        guard !facesInView || rested.map({ abs(y - $0) < 1 }) ?? false else { return rested = nil }
        let place = left[layout]
        if #available(iOS 18.0, *) { placeBeforeDrawing(cv, place, pin: pin) }
        DispatchQueue.main.async { [weak self, weak cv] in
            guard let self, let cv, cv.window != nil else { return }
            // Once for the rows, once more for those the first drew.
            for _ in 0..<2 {
                cv.layoutIfNeeded()
                Self.restore(cv, place, pin: pin)
            }
            rested = cv.contentOffset.y
        }
    }

    /// Between SwiftUI's update, which puts the new rows in the list, and
    /// the commit, which sizes and draws those in view.
    @available(iOS 18.0, *)
    private func placeBeforeDrawing(_ cv: UICollectionView, _ place: Place?, pin: CGFloat) {
        let link = UIUpdateLink(view: cv)
        let before = Self.rowCounts(cv)
        link.addAction(to: .beforeCATransactionCommit) { [weak self, weak cv] link, _ in
            link.isEnabled = false
            self?.ahead = nil
            // Still the old layout's rows: they must not be seen moving.
            guard let cv, cv.window != nil, Self.rowCounts(cv) != before else { return }
            cv.contentOffset.y = Self.target(cv, place, pin: pin)
        }
        ahead = link
        link.isEnabled = true
    }

    private static func rowCounts(_ cv: UICollectionView) -> [Int] {
        (0..<cv.numberOfSections).map { cv.numberOfItems(inSection: $0) }
    }

    /// The offset at which the titles reach the top: the end of the row
    /// above their section, or the list's own top with no faces in it.
    private static func pin(_ cv: UICollectionView) -> CGFloat? {
        guard cv.numberOfSections > 1, cv.numberOfItems(inSection: 0) > 0,
              let top = cv.layoutAttributesForItem(at: IndexPath(item: 0, section: 0)) else { return nil }
        return (top.frame.height > 20 ? top.frame.maxY : 0) - cv.adjustedContentInset.top
    }

    private static func topRow(_ s: UIScrollView) -> (IndexPath, CGFloat)? {
        guard let cv = s as? UICollectionView else { return nil }
        let top = s.contentOffset.y + s.adjustedContentInset.top
        let rows = cv.indexPathsForVisibleItems.compactMap { ip in cv.layoutAttributesForItem(at: ip).map { (ip, $0.frame) } }
        guard let (ip, f) = rows.filter({ $0.1.maxY > top }).min(by: { $0.1.minY < $1.1.minY }) else { return nil }
        return (ip, f.minY - s.contentOffset.y)
    }

    private static func restore(_ cv: UICollectionView, _ place: Place?, pin: CGFloat) {
        guard abs(target(cv, place, pin: pin) - cv.contentOffset.y) >= 0.5 else { return }
        if let place, place.y > pin, let ip = place.row, has(cv, ip) {
            cv.scrollToItem(at: ip, at: .top, animated: false)
            cv.layoutIfNeeded()
        }
        cv.setContentOffset(CGPoint(x: cv.contentOffset.x, y: target(cv, place, pin: pin)), animated: false)
    }

    /// The offset that puts the row it was left at back where it was, or
    /// the titles at the top.
    private static func target(_ cv: UICollectionView, _ place: Place?, pin: CGFloat) -> CGFloat {
        var y = pin
        if let place, place.y > pin {
            y = place.y
            if let ip = place.row, has(cv, ip), let a = cv.layoutAttributesForItem(at: ip) { y = max(pin, a.frame.minY - place.delta) }
        }
        let height = cv.collectionViewLayout.collectionViewContentSize.height
        return min(y, max(-cv.adjustedContentInset.top, height + cv.adjustedContentInset.bottom - cv.bounds.height))
    }

    private static func has(_ cv: UICollectionView, _ ip: IndexPath) -> Bool {
        ip.section < cv.numberOfSections && ip.item < cv.numberOfItems(inSection: ip.section)
    }
}

/// The side switch's drag, as `SidePager` reads it.
@Observable
@MainActor
final class SideDrag {
    var progress: CGFloat?
}

/// A Duo's list column: the chats and the agents in a SidePager, slid by
/// the Agents and Chats buttons. The change reaches here through DuoHome's
/// UIKit hosting, which sets the new root without the animation: only the
/// first switch slid, the rest cut. The pager takes the side up itself,
/// animated, the frame after it changes.
/// A view run again only when its key changes, not each time its parent's
/// body runs (closures and bindings made fresh each pass are never equal).
private struct Stable<Content: View>: View, Equatable {
    let key: [AnyHashable]
    @ViewBuilder let content: () -> Content

    nonisolated static func == (a: Self, b: Self) -> Bool { a.key == b.key }
    var body: some View { content() }
}

private struct DuoSidePager<Alma: View, Herdr: View>: View {
    let side: SidebarSide
    let herdrShown: Bool
    @ViewBuilder let alma: Alma
    @ViewBuilder let herdr: Herdr
    @State private var drag = SideDrag()
    @State private var shown: SidebarSide?

    var body: some View {
        let at = shown ?? side
        SidePager(drag: drag, side: at, herdrShown: herdrShown || at == .herdr) { alma } herdr: { herdr }
            .onChange(of: side) { _, now in
                withAnimation(Motion.snappy) { shown = now }
            }
    }
}

/// The Alma list and the agents page side by side, slid by the side switch:
/// the only view that reads the drag's every frame, so a drag moves the two
/// pages and re-runs neither.
private struct SidePager<Alma: View, Herdr: View>: View {
    let drag: SideDrag
    let side: SidebarSide
    let herdrShown: Bool
    @ViewBuilder let alma: Alma
    @ViewBuilder let herdr: Herdr

    var body: some View {
        GeometryReader { geo in
            // Beside a Duo's rail each page's bar stands its buttons down
            // the rail, right of the page, so a page off to the side goes a
            // rail further: neither its rows nor its buttons show.
            let rail = geo.safeAreaInsets.trailing
            let w = max(geo.size.width, 1)
            let step = w + rail
            let dragging = drag.progress != nil
            let p = drag.progress ?? (side == .herdr ? 1 : 0)
            ZStack {
                alma
                    .offset(x: -p * step)
                    .opacity(1 - p * 0.12)
                    .allowsHitTesting(side == .alma && !dragging)
                    .accessibilityHidden(side != .alma)
                if herdrShown {
                    herdr
                        .offset(x: (1 - p) * step)
                        .opacity(p <= 0.001 ? 0 : 0.88 + 0.12 * p)
                        .allowsHitTesting(side == .herdr && !dragging)
                        .accessibilityHidden(side != .herdr)
                }
            }
            // Not clipped here: the column's own view cuts what is off to
            // the side (DuoHomeController, `listHost.view.clipsToBounds`),
            // at its edges, so the rail's buttons and what a list sinks
            // into the home indicator's band are drawn whole. A clip shape
            // reaching past the top moved both pages down by as much in a
            // column slid in over the page: an upright Duo's list opened
            // as an empty grey panel (Discord: qbasic44; postmortem 552).
            .animation(dragging ? nil : Motion.snappy, value: side)
        }
    }
}

/// Decodes the newest chats' cached copies ahead, in the background, so
/// opening one shows it at once without reading a file in the tap's frame
/// (postmortem/378). Its own view: it reads every chat, and the list page's
/// body must not (PM-374).
private struct ThreadCacheWarmer: View {
    @AppEnvironment private var app

    var body: some View {
        let threads = app.threads
        var seen = Set<String>()
        let ids = (Array(threads.lazy.filter { $0.sidebarPinSlot != nil }.prefix(4)) + threads.prefix(8))
            .map(\.id).filter { seen.insert($0).inserted }
        Color.clear.task(id: ids) {
            try? await Task.sleep(for: .milliseconds(800))
            guard !Task.isCancelled else { return }
            app.threadCache?.prewarm(ids)
        }
    }
}
