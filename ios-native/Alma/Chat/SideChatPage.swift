// The side chat's page: a sheet over the chat, or over a coding agent's
// session, it is about (SideChat.swift). Asked for from a passage's Ask in
// Side Chat, the chat's own menus and "/side"; the way out is Done, or
// Bring Back, which puts what was said into the main composer.

import GameController
import SwiftUI

/// Where side chats beside something are kept: the app they run in, and what
/// they are about as its computer knows it.
@MainActor
struct SideChatHome {
    let app: AppModel
    /// The thread's id, or the agent session's key (SideAgent.parent).
    let parent: String
    var agent: SideAgent?
}

/// A side chat on its page.
@MainActor
struct SideChatShown {
    let home: SideChatHome
    let model: ThreadModel
}

/// A side chat asked for: beside what, and what it opens with.
@MainActor
final class SideChatAsk: Identifiable {
    /// New ones are made in the first. One about an agent on another
    /// computer runs in that computer's Alma; those from before it could
    /// stay on the computer on screen, the second.
    private(set) var homes: [SideChatHome]
    /// The chat it is beside; nil for an agent's.
    let beside: ThreadModel?
    /// The one that opens: the last one open here, or a blank one. Nil until
    /// the agent's computer has said whether it runs side chats.
    private(set) var first: SideChatShown?
    private var find: (() async -> [SideChatHome])?
    /// Puts what was said where it goes: its words, and the last message's id.
    let bring: (_ text: String, _ lastId: String?) -> Void
    /// Asked as the page opens, once.
    private var question: String?
    private var quote: ReplyTo?

    init(_ app: AppModel, beside: ThreadModel, quote: ReplyTo? = nil, question: String? = nil) {
        homes = [SideChatHome(app: app, parent: beside.threadId)]
        self.beside = beside
        self.question = question.flatMap { $0.isEmpty ? nil : $0 }
        self.quote = quote
        bring = { _, _ in }
        first = opening()
    }

    /// About an agent's session. `find`: where its side chats are, when that
    /// is still to be asked.
    init(homes: [SideChatHome], find: (() async -> [SideChatHome])? = nil, quote: ReplyTo? = nil, question: String? = nil,
         bring: @escaping (String, String?) -> Void) {
        self.homes = homes
        self.find = find
        beside = nil
        self.question = question.flatMap { $0.isEmpty ? nil : $0 }
        self.quote = quote
        self.bring = bring
        if find == nil { first = opening() }
    }

    /// The one that opens, once it is known where.
    func settle() async -> SideChatShown? {
        if let find {
            let found = await find()
            if self.find != nil {
                self.find = nil
                if !found.isEmpty { homes = found }
                first = opening()
            }
        }
        return first
    }

    private func opening() -> SideChatShown? {
        let asks = question != nil
        guard let home = (asks ? nil : homes.first { $0.app.lastSideChats[$0.parent] != nil }) ?? homes.first else { return nil }
        return SideChatShown(home: home, model: home.app.sideChat(of: home.parent, agent: home.agent, beside: beside, blank: asks, asks: asks))
    }

    /// A blank one, where new ones go.
    func blank() -> SideChatShown {
        let home = homes[0]
        return SideChatShown(home: home, model: home.app.sideChat(of: home.parent, agent: home.agent, beside: beside, blank: true))
    }

    /// The one to open here next time.
    func remember(_ shown: SideChatShown) {
        guard let side = shown.model.side else { return }
        forget()
        shown.home.app.lastSideChats[shown.home.parent] = (shown.model.threadId, side)
    }

    func forget() {
        for home in homes { home.app.lastSideChats[home.parent] = nil }
    }

    /// What it opens with goes in once, however often the page appears.
    func begin(in shown: SideChatShown) {
        let model = shown.model
        guard model === first?.model else { return }
        let reply = quote
        quote = nil
        if let words = question {
            question = nil
            Task {
                await shown.home.app.asideReady()
                await model.send(text: words, files: [], replyTo: reply)
            }
        } else if let reply {
            model.beginQuote(from: reply)
        }
    }

}

/// Where a chat's page keeps the side chat asked for. Rows and the composer
/// have it from the environment (nil: no side chats here), and as one object
/// for the page's life it never draws them again.
@MainActor
@Observable
final class SideChatDoor {
    var ask: SideChatAsk?
    /// Makes the ask, from the page as it is now.
    @ObservationIgnored var make: (_ quote: ReplyTo?, _ question: String?) -> SideChatAsk? = { _, _ in nil }

    func open(quote: ReplyTo? = nil, question: String? = nil) {
        guard ask == nil, let made = make(quote, question) else { return }
        Haptics.selection()
        ask = made
    }

    /// From a sheet on its way out, which hands the keyboard back to the
    /// page as it starts to go: after that, so this one has it.
    func openNext(quote: ReplyTo) {
        Task {
            try? await Task.sleep(for: .milliseconds(80))
            open(quote: quote)
        }
    }
}

extension SideChatDoor {
    /// Ask in Side Chat over a passage of `message`, whose text the sheet
    /// shows as `shown`.
    func asks(about message: ChatMessage, shown: String) -> (QuotedSelection) -> Void {
        { [weak self] s in
            guard var quote = ReplyTo(replyingTo: message, text: s.text) else { return }
            quote.cite = Cite(quoting: s.text, in: SelectableText.styled(shown).string, selected: s.range,
                              messageId: message.id, threadId: message.threadId)
            self?.openNext(quote: quote)
        }
    }

    /// The same over a coding agent's message, `id` in `paneID`'s chat.
    func asks(about id: String, in paneID: String, role: MessageRole, shown: String) -> (QuotedSelection) -> Void {
        { [weak self] s in
            let text = s.text.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !text.isEmpty else { return }
            var quote = ReplyTo(messageId: id, threadId: paneID, role: role, excerpt: ReplyTo.excerpt(of: text))
            quote.cite = Cite(quoting: s.text, in: SelectableText.styled(shown).string, selected: s.range, messageId: id, threadId: paneID)
            self?.openNext(quote: quote)
        }
    }
}

extension ReplyTo {
    /// The passages an agent's composer held, as the one quote a message
    /// has: the first one's place, everyone's words.
    init?(_ quotes: [AgentQuote], paneID: String) {
        guard let first = quotes.first else { return nil }
        let text = quotes.map(\.text).joined(separator: "\n\n")
        self.init(messageId: first.cite.messageId, threadId: paneID, role: .assistant, excerpt: Self.excerpt(of: text))
        cite = quotes.count == 1 ? first.cite
            : Cite(messageId: first.cite.messageId, threadId: paneID, text: String(text.prefix(Cite.textMax)), prefix: "", suffix: "")
    }
}

extension EnvironmentValues {
    @Entry var sideChatDoor: SideChatDoor? = nil
}

extension View {
    /// Raises the side chats asked for at `door`; `make`: as SideChatDoor's.
    func sideChats(_ door: SideChatDoor, offered: Bool, make: @escaping (ReplyTo?, String?) -> SideChatAsk?) -> some View {
        door.make = make
        return modifier(SideChatSheets(door: door, offered: offered))
    }
}

private struct SideChatSheets: ViewModifier {
    @Bindable var door: SideChatDoor
    let offered: Bool

    func body(content: Content) -> some View {
        content
            .environment(\.sideChatDoor, offered ? door : nil)
            .apartSheet(item: $door.ask, size: .tall) { SideChatSheet(ask: $0) }
    }
}

extension AppModel {
    /// The side chat to show beside `parent`: the one last open here, else a
    /// blank one. `blank`: never one with something said in it. `asks`: its
    /// question is on its way, so it doesn't start from the kept draft.
    func sideChat(of parent: String, agent: SideAgent?, beside: ThreadModel?, blank: Bool, asks: Bool = false) -> ThreadModel {
        if !blank, let last = lastSideChats[parent] {
            if let m = openThreadModel(last.id) { return m }
            if !last.id.hasPrefix(Self.sideDraftPrefix) { return sideChat(last.id, last.side) }
        }
        let side = SideChat(record: SideRecord(parent: parent), agent: agent)
        return lazyDraftModel(Self.sideDraftPrefix + UUID().uuidString, title: String(localized: "Side Chat")) {
            $0.beginSide(side, beside: beside, asks: asks)
        }
    }

    /// One there already: told what it is before its messages are here, so
    /// its copies never show.
    func sideChat(_ id: String, _ side: SideChat) -> ThreadModel {
        let m = threadModel(for: id)
        m.expectSide(side)
        return m
    }

    nonisolated static let sideDraftPrefix = "draft-side-"

    /// The session open in `pane` of `computer` (nil: the one in use) as a
    /// side chat knows it; nil for one that has none to read. Reads all of
    /// herdr's state: for a tap, not for a page's body.
    func sideAgent(_ pane: HerdrPane, on computer: String?, title: String) -> SideAgent? {
        guard pane.takesSideChat, let session = pane.sessionID, let cwd = pane.cwd else { return nil }
        let machine = agents(on: computer)?.snapshot.workspace(pane.workspaceID)?.machine ?? ""
        return SideAgent(host: computer ?? SideAgent.localHost, pane: pane.id, session: session, agent: pane.agentName, cwd: cwd, title: title,
                         away: computer != nil || !machine.isEmpty)
    }

    /// A side chat about that session, wherever they are kept; nil when it
    /// has none to read. An agent on another paired computer has them in
    /// that computer's Alma. One whose Alma is older has them here, and so
    /// has a machine Herdr alone is connected to, which has no Alma.
    func sideAsk(_ pane: HerdrPane, on computer: String?, title: String, quote: ReplyTo? = nil, question: String? = nil,
                 bring: @escaping (String, String?) -> Void) -> SideChatAsk? {
        guard let agent = sideAgent(pane, on: computer, title: title) else { return nil }
        let here = SideChatHome(app: self, parent: agent.parent, agent: agent)
        guard let computer, agents(on: computer)?.snapshot.workspace(pane.workspaceID)?.machine?.isEmpty ?? true else {
            return SideChatAsk(homes: [here], quote: quote, question: question, bring: bring)
        }
        let homes: @MainActor () -> [SideChatHome] = { [self] in
            guard runsSideChats(computer) == true, let there = aside(on: computer),
                  let own = there.sideAgent(pane, on: nil, title: title) else { return [here] }
            return [SideChatHome(app: there, parent: own.parent, agent: own), here]
        }
        guard runsSideChats(computer) == nil else {
            return SideChatAsk(homes: homes(), quote: quote, question: question, bring: bring)
        }
        return SideChatAsk(homes: [here], find: { [self] in
            await settleRunsSideChats(computer)
            return homes()
        }, quote: quote, question: question, bring: bring)
    }
}

extension HerdrPane {
    /// It has a session a side chat can be about.
    var takesSideChat: Bool { hasChat && sessionID?.isEmpty == false && cwd?.isEmpty == false }
}

/// One of the side chats there are, and where it is.
struct SideChatListed: Identifiable {
    let home: SideChatHome
    let row: SideChatRow
    var id: String { row.id }
    var title: String { row.title.isEmpty ? String(localized: "Side Chat") : row.title }
}

/// The sheet: one side chat at a time, the others in its menu.
struct SideChatSheet: View {
    let ask: SideChatAsk
    @State private var shown: SideChatShown?
    /// The side chats there are beside this, the latest first.
    @State private var others: [SideChatListed] = []
    @State private var behind = PageBehind()
    @Environment(\.herdrComputer) private var herdrComputer
    @Environment(\.openOnComputer) private var openOnComputer
    @Environment(\.dismiss) private var dismiss

    /// The chat under the sheet, on screen again once it closes.
    @MainActor final class PageBehind {
        weak var model: ThreadModel?
        var known = false
    }

    init(ask: SideChatAsk) {
        self.ask = ask
        _shown = State(initialValue: ask.first)
    }

    var body: some View {
        NavigationStack {
            if let shown {
                SideChatPage(ask: ask, shown: shown, others: others.filter { $0.id != shown.model.threadId }, behind: behind, turn: turn, deleted: deleted)
                    .id(ObjectIdentifier(shown.model))
                    .environment(shown.home.app)
                    .environment(\.openURL, OpenURLAction { [weak app = shown.home.app] in ThreadLink.open($0, in: app) })
            } else {
                asking
            }
        }
        .presentationDetents([.large])
        // An agent's side chat is on the computer its app is of, whichever
        // one the agent is on.
        .environment(\.herdrComputer, ask.beside == nil ? nil : herdrComputer)
        .environment(\.openOnComputer, shown?.home.agent?.away == true ? nil : openOnComputer)
        .environment(\.personalChat, false)
        .environment(\.sideChatDoor, nil)
        .task { if shown == nil { shown = await ask.settle() } }
        .task(id: "\(shown?.model.threadId ?? "")|\(ask.homes.map { $0.app.connectionGeneration })") { await list() }
    }

    /// The agent's computer has not said yet whether it runs side chats.
    private var asking: some View {
        ProgressView()
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Theme.Personal.page.ignoresSafeArea())
            .navigationTitle("Side Chat")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("Done") { dismiss() } } }
    }

    private func list() async {
        guard shown != nil else { return }
        var found: [SideChatListed] = []
        for home in ask.homes {
            // One that can't say keeps what it said.
            if let api = home.app.api, let rows = try? await api.sideChats(of: home.parent) {
                found += rows.map { SideChatListed(home: home, row: $0) }
            } else {
                found += others.filter { $0.home.app === home.app }
            }
        }
        guard !Task.isCancelled else { return }
        others = found.sorted { $0.row.updatedAt > $1.row.updatedAt }
    }

    private func turn(to other: SideChatListed?) {
        Haptics.selection()
        shown = if let other {
            SideChatShown(home: other.home, model: other.home.app.sideChat(other.id, other.row.side))
        } else {
            ask.blank()
        }
    }

    private func deleted(_ id: String) {
        others.removeAll { $0.id == id }
        ask.forget()
        turn(to: nil)
    }
}

/// One side chat: what was said in it, and the composer.
private struct SideChatPage: View {
    let ask: SideChatAsk
    let shown: SideChatShown
    let others: [SideChatListed]
    let behind: SideChatSheet.PageBehind
    let turn: (SideChatListed?) -> Void
    let deleted: (String) -> Void

    private var model: ThreadModel { shown.model }
    private var app: AppModel { shown.home.app }
    /// The app on screen, which knows what is in front.
    private var front: AppModel { app.root ?? app }
    @Environment(\.dismiss) private var dismiss
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.openOnComputer) private var openOnComputer
    @Environment(\.herdrComputer) private var herdrComputer
    @StillWater private var stillWater

    @State private var follow = true
    @State private var unseenBelow = 0
    @State private var list = ChatCollectionController()
    @State private var railGrip = TurnRailGrip()
    @State private var lease = ThreadModelLease()
    /// Its own: the chat's would come up behind this sheet.
    @State private var lightbox = Lightbox()
    @State private var ripple = SendRipple()
    @State private var touchRipples = TouchRipples()
    @State private var composerFrame: CGRect = .zero
    @State private var questionRoom = QuestionRoom()
    @State private var keyboardDocked = false
    @State private var showSubagents = false
    @State private var showWorkspace = false
    @State private var workspaceTab: WorkspaceSheet.Tab = .files
    @State private var flashedRow: String?
    @State private var impactRow: String?
    @State private var impactToken = 0
    @State private var deleting = false

    /// What floats over the composer rides on its band, except from iOS
    /// 26.1, whose bar takes touches only inside itself
    /// (ChatView.composerInBar): there it is the page's.
    private static var onBand: Bool {
        if #available(iOS 26.1, *) { false } else { true }
    }

    var body: some View {
        page.cut()
            .modifier(UnseenBelowModifier(follow: follow, count: model.tail.count, loaded: model.loaded,
                                          lastIsUser: model.tail.lastRole == .user, unseenBelow: $unseenBelow))
            .environment(lightbox)
            .environment(model)
            .environment(model.workspace)
            .environment(model.flight)
            .fullScreenCover(item: $lightbox.item) { item in
                ImageLightboxView(item: item, dismiss: { lightbox.item = nil })
                    .presentationBackground(.clear)
            }
            .navigationTitle(model.isSideDraft || model.title.isEmpty ? String(localized: "Side Chat") : model.title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { bar }
            .alert("Delete this side chat?", isPresented: $deleting) {
                Button("Delete", role: .destructive, action: delete)
                Button("Cancel", role: .cancel) {}
            }
            .apartSheet(isPresented: $showSubagents, size: .half) { SubagentListSheet(threadId: model.threadId).environment(model) }
            .cut()
            .modifier(SideChatFiles(model: model, shown: $showWorkspace, tab: $workspaceTab))
            .onChange(of: model.isGenerating) { _, generating in
                if !generating { readSpokenReply() }
            }
            .cut()
            .onAppear(perform: appear)
            .onDisappear(perform: leave)
            .onChange(of: model.threadId) { _, _ in remember() }
            .onChange(of: app.connectionGeneration) { _, _ in
                app.attach(model)
                if model.needsLoad { model.load() }
            }
            .task {
                // A blank one is to be written in: the field, once it is up.
                guard model.isSideDraft else { return }
                try? await Task.sleep(for: .milliseconds(350))
                if !Task.isCancelled, model.tail.count == 0, !model.composerFocused { model.focusComposer() }
            }
    }

    // MARK: The page

    private var page: some View {
        reading.cut()
            .overlay { SideChatHint(model: model, agent: shown.home.agent, others: others, open: { turn($0) }) }
            .overlay(alignment: .bottom) {
                ZStack(alignment: .bottom) {
                    status(inBand: false).frame(maxWidth: .infinity, alignment: .leading)
                    toEnd(inBand: false).frame(maxWidth: .infinity, alignment: .trailing)
                }
                .readableColumn()
            }
            .bottomBand(page: Theme.Personal.page) {
                VStack(spacing: 8) {
                    ComposerApprovals(threadId: model.threadId, personal: false)
                        .padding(.horizontal, Theme.Spacing.gutter)
                    ComposerQuestions(threadId: model.threadId, personal: false, room: questionRoom)
                        .padding(.horizontal, Theme.Spacing.gutter)
                    SideChatStrip(model: model, bring: bringBack)
                    ComposerView(model: model, bottomGap: bottomGap, placeholder: String(localized: "Ask a side question…"))
                        .onGeometryChange(for: CGRect.self) { $0.frame(in: .global) } action: {
                            composerFrame = $0
                            questionRoom.floor = $0.minY
                        }
                }
                .coordinateSpace(.named(ComposerQuestions.column))
                .animation(Motion.snappy, value: app.composerApprovals(threadId: model.threadId, personal: false).map(\.requestId))
                .animation(Motion.snappy, value: app.composerQuestions(threadId: model.threadId, personal: false).map(\.requestId))
                .readableColumn()
                .overlay(alignment: .topTrailing) { toEnd(inBand: true) }
                .overlay(alignment: .topLeading) { status(inBand: true) }
            }
            .cut()
            .overlay {
                SendFlightLayer(flight: model.flight, bubble: SendFlightBubble(inset: CGSize(width: 15, height: 10), radius: 20, fill: Theme.Personal.glassLight)) { words in
                    MentionWords(segments: [.text(words)])
                        .font(.message)
                        .foregroundStyle(Theme.Personal.ink)
                }
                .ignoresSafeArea()
            }
            .modifier(KeyboardDocked(docked: $keyboardDocked))
    }

    /// The composer's room under it: on the home indicator's strip, else 8.
    private var bottomGap: CGFloat {
        PhoneWidth.applies && !keyboardDocked && BottomLine.homeInset > 0 ? 0 : 8
    }

    private var reading: some View {
        let env = ChatCellEnvironment(app: app, model: model, lightbox: lightbox, personalChat: false, openOnComputer: openOnComputer,
                                      herdrComputer: herdrComputer, citeJumper: nil, holdSettledActivity: true, botIM: nil,
                                      sideChatDoor: nil, openScreen: {})
        let highlights = ChatListHighlights(flashedRow: flashedRow, impactRow: impactRow, impactToken: impactToken,
                                            markedRow: nil, citeMark: nil, sendRipple: ripple)
        return ZStack(alignment: .bottom) {
            SideChatFeed(model: model) { messages, streamTick, earlier in
                ChatCollectionView(
                    controller: list,
                    env: env,
                    messages: messages,
                    isGenerating: model.isGenerating,
                    streamTick: streamTick,
                    earlierCount: earlier,
                    loadingEarlier: model.loadingEarlier,
                    patDates: [],
                    retryStatus: model.retryStatus,
                    compacting: model.compaction == .running,
                    lastError: model.lastError,
                    unsent: model.unsentId != nil,
                    stoppedSteerCount: model.stoppedUnprocessedSteerCount,
                    closedGuides: BrowserGuide.Closed.shared.ids,
                    highlights: highlights,
                    statusExtraBottomInset: model.isGenerating ? 44 : 0,
                    railHeld: false,
                    railGrip: railGrip,
                    touchRipples: touchRipples,
                    stillWater: stillWater,
                    onLoadEarlier: { await model.loadEarlier() > 0 },
                    onFollowChanged: { now in
                        if follow != now { withAnimation(Motion.snappy) { follow = now } }
                    },
                    onAtBottomChanged: { _ in },
                    onDraggingChanged: { _ in },
                    onViewportChanged: { _ in },
                    onPaneWidthChanged: { _ in },
                    onRailReport: { _, _ in }
                )
            }
            .ignoresSafeArea(.all)
            // What covers the list, read where it still counts (ChatView).
            Color.clear
                .allowsHitTesting(false)
                .accessibilityHidden(true)
                .onGeometryChange(for: EdgeInsets.self) { $0.safeAreaInsets } action: { list.safeArea = $0 }
                .onGeometryChange(for: CGFloat.self) { $0.frame(in: .global).minY.rounded() } action: { questionRoom.ceiling = $0 }
        }
        .background(Theme.Personal.page.ignoresSafeArea())
        .sendRippleHost(ripple)
        .touchRippleHost(touchRipples)
        .onChange(of: model.sendTick) { _, _ in
            ripple = SendRipple(id: ripple.id &+ 1, origin: CGPoint(x: composerFrame.midX, y: composerFrame.minY))
            list.onSend(holdsExchange: true)
        }
        .onChange(of: model.turnEndTick) { _, _ in list.onTurnEnd() }
        .onChange(of: model.jumpRequest) { _, request in
            guard let request else { return }
            let said = model.sideMessages
            guard said.contains(where: { $0.id == request.messageId }) else { return }
            list.jump(to: request.messageId, sendKey: RowKeys.key(of: request.messageId, in: said), top: request.top, animated: !reduceMotion)
            Task { @MainActor in
                try? await Task.sleep(for: .milliseconds(reduceMotion ? 60 : 320))
                guard model.jumpRequest == request else { return }
                impactRow = request.messageId
                impactToken &+= 1
                flashedRow = request.messageId
                try? await Task.sleep(for: .milliseconds(1060))
                if flashedRow == request.messageId { flashedRow = nil }
            }
        }
    }

    // MARK: Over the composer (ChatView.toEndButton, statusRow)

    @ViewBuilder private func toEnd(inBand: Bool) -> some View {
        if inBand == Self.onBand {
            HStack(spacing: 8) {
                if model.composerMicShown, let mic = model.composerMic {
                    ComposerMicButton(actions: mic, held: model.composerMicHeld)
                }
                if hidesKeyboard { HideKeyboardButton(identifier: "sideChatHideKeyboard") }
                if !follow {
                    let count = model.isGenerating ? 0 : unseenBelow
                    Button {
                        Haptics.selection()
                        unseenBelow = 0
                        withAnimation(Motion.snappy) { follow = true }
                        list.scrollToBottom(animated: !reduceMotion)
                    } label: {
                        HStack(spacing: 5) {
                            if model.isGenerating {
                                BreathingDot(color: Theme.Text.primary.opacity(0.65), size: 6, breathing: !reduceMotion)
                            }
                            Image(systemName: "arrow.down").font(.footnote.weight(.semibold))
                            if count > 0 { Text("\(count)").font(.caption.weight(.semibold).monospacedDigit()) }
                        }
                        .foregroundStyle(Theme.Text.primary)
                        .padding(.horizontal, count > 0 || model.isGenerating ? 12 : 0)
                        .frame(minWidth: 36, minHeight: 36)
                        .floatingChrome(Capsule(), interactive: false)
                        .contentShape(Capsule())
                    }
                    .buttonStyle(.pressable)
                    .transition(.scale(scale: 0.9).combined(with: .opacity))
                    .accessibilityLabel(model.isGenerating ? "Follow live reply" : count > 0 ? "Jump to \(count) new" : "Scroll to bottom")
                }
            }
            .animation(Motion.snappy, value: hidesKeyboard)
            .animation(Motion.snappy, value: model.composerMicShown)
            .padding(.trailing, 16)
            .padding(.bottom, inBand ? 0 : 8)
            .offset(y: inBand ? -(36 + 8) : 0)
        }
    }

    private var hidesKeyboard: Bool {
        guard model.composerFocused else { return false }
        if UIDevice.current.userInterfaceIdiom != .pad { return HideKeyboardButton.shows }
        return GCKeyboard.coalesced == nil && !keyboardDocked
    }

    @ViewBuilder private func status(inBand: Bool) -> some View {
        if inBand == Self.onBand {
            TurnStatusCapsules(model: model, hidesWorking: false) { showSubagents = true }
                .padding(.leading, 16)
                .padding(.bottom, inBand ? 0 : 8)
                .offset(y: inBand ? -(36 + 8) : 0)
        }
    }

    // MARK: The bar

    @ToolbarContentBuilder private var bar: some ToolbarContent {
        ToolbarItem(placement: .cancellationAction) {
            if !model.isSideDraft || !others.isEmpty {
                Menu {
                    if !model.isSideDraft {
                        Button { turn(nil) } label: { Label("New Side Chat", systemImage: "square.and.pencil") }
                    }
                    if !others.isEmpty {
                        Section("Earlier Side Chats") {
                            ForEach(others.prefix(12)) { row in
                                Button(row.title) { turn(row) }
                            }
                        }
                    }
                    if !model.isSideDraft {
                        Section {
                            Button(role: .destructive) { deleting = true } label: { Label("Delete Side Chat", systemImage: "trash") }
                                .disabled(!app.status.isOnline)
                        }
                    }
                } label: {
                    Label("Side Chats", systemImage: "ellipsis")
                }
                .accessibilityIdentifier("sideChatMenu")
            }
        }
        ToolbarItem(placement: .confirmationAction) {
            Button("Done") { dismiss() }
        }
    }

    private func delete() {
        let id = model.threadId
        Task { await app.deleteThread(id) }
        deleted(id)
    }

    // MARK: Coming and going

    private func appear() {
        lease.bind(model, app: app)
        app.attach(model)
        if !behind.known {
            behind.known = true
            behind.model = front.visibleThread
        }
        front.visibleThread = model
        remember()
        lightbox.gallery = { [model] in
            model.sideMessages
                .flatMap { MessagePicture.all(of: $0.parts.filter { $0.kind == .file }) }
                .flatMap { ImageCache.shared.isMissing($0.url, scope: app.api?.scope) ? $0.parts : [$0.url] }
                .filter { !$0.isEmpty }
        }
        if model.needsLoad { model.load() }
        ask.begin(in: shown)
    }

    private func leave() {
        VoiceOut.shared.leave(thread: model.threadId)
        ReadMarks.markSeen(model)
        // Another side chat of this sheet may have taken its place already.
        if front.visibleThread === model { front.visibleThread = behind.model }
    }

    /// A question spoken here has its answer read out, once the last words
    /// have landed.
    private func readSpokenReply() {
        guard VoiceOut.shared.isAwaitingReply(thread: model.threadId) else { return }
        Task { @MainActor in
            try? await Task.sleep(for: .milliseconds(400))
            guard !model.isGenerating else { return }
            VoiceOut.shared.turnEnded(thread: model.threadId, messages: model.sideMessages,
                                      source: app.api.map { MacVoice(backend: $0.backend) })
        }
    }

    private func remember() { ask.remember(shown) }

    // MARK: Bring back

    /// What was said here, in the main composer: the next message there
    /// carries it.
    private func bringBack() async {
        while model.sideEarlier > 0 {
            // One on its way already, asked for by the list.
            if model.loadingEarlier {
                try? await Task.sleep(for: .milliseconds(50))
                continue
            }
            guard await model.loadEarlier() > 0 else { break }
        }
        guard model.sideEarlier == 0 else {
            model.report(String(localized: "The rest of this side chat couldn't be loaded."))
            return
        }
        let said = SideChat.transcript(model.sideMessages)
        guard !said.text.isEmpty else { return }
        if let beside = ask.beside {
            guard let api = app.api else {
                model.report(RelayError.notConnected.localizedDescription)
                return
            }
            let first = SideChat.name(of: said.question)
            let short = first.count > 40 ? String(first.prefix(40)) + "…" : first
            let label = short.isEmpty ? String(localized: "Side Chat") : String(localized: "Side chat: \(short)")
            do {
                let uri = try await api.createSnippet(threadId: model.threadId, messageId: said.lastId, text: said.text, title: label)
                beside.bringIn("@[\(ComposerReferences.sanitizeLabel(label))](\(uri)) ")
            } catch {
                model.report(error.localizedDescription)
                return
            }
        } else {
            ask.bring(SideChat.backed(said.text), said.lastId)
        }
        Haptics.notify(.success)
        dismiss()
    }
}

/// A file named here opens as it does in the chat (ChatView).
private struct SideChatFiles: ViewModifier {
    let model: ThreadModel
    @Binding var shown: Bool
    @Binding var tab: WorkspaceSheet.Tab

    func body(content: Content) -> some View {
        content
            .pageSheet(isPresented: $shown, onDismiss: { tab = .files }) { WorkspaceSheet(ws: model.workspace, tab: $tab) }
            .task(id: model.thread?.artifactWorkspace) {
                model.workspace.bind(workspaceId: model.thread?.artifactWorkspace)
                await model.workspace.loadChanges()
            }
            .onChange(of: model.workspace.openRequest) { _, request in
                if request != nil { shown = true }
            }
            .onChange(of: model.workspace.sheetRequested, initial: true) { _, asked in
                guard asked else { return }
                model.workspace.sheetRequested = false
                shown = true
            }
            .onChange(of: model.isGenerating) { _, generating in
                if !generating { Task { await model.workspace.loadChanges() } }
            }
    }
}

/// The one view that reads the side chat's messages on every streamed delta.
private struct SideChatFeed<Content: View>: View {
    let model: ThreadModel
    @ViewBuilder let content: (_ messages: [ChatMessage], _ streamTick: Int, _ earlier: Int) -> Content

    var body: some View { content(model.sideMessages, model.streamTick, model.sideEarlier) }
}

/// Before the first question: what this is, and the ones asked before.
private struct SideChatHint: View {
    let model: ThreadModel
    let agent: SideAgent?
    let others: [SideChatListed]
    let open: (SideChatListed) -> Void
    @AppEnvironment private var app

    private var subtitle: String {
        guard let agent else { return String(localized: "Ask follow-up questions here without interrupting the main chat") }
        let name = agent.agent.isEmpty ? String(localized: "the agent") : agent.agent
        return String(localized: "Ask about this session without interrupting \(name)")
    }

    var body: some View {
        if !model.loaded, model.tail.count == 0 {
            if let error = model.loadError {
                ContentUnavailableView {
                    Label("Couldn't load", systemImage: "exclamationmark.triangle")
                } description: {
                    Text(error)
                } actions: {
                    Button("Try Again") { app.resume(); model.load() }.buttonStyle(.bordered)
                }
            } else {
                LoadingHint(status: app.status)
            }
        } else if model.sideMessages.isEmpty, model.lastError == nil {
            VStack(spacing: 8) {
                Image(systemName: "plus.bubble").font(.title2).foregroundStyle(.tertiary)
                Text(subtitle)
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .multilineTextAlignment(.center)
                if model.isSideDraft, !others.isEmpty {
                    VStack(spacing: 0) {
                        ForEach(others.prefix(4)) { row in
                            Button { open(row) } label: {
                                Text(row.title)
                                    .font(.subheadline)
                                    .foregroundStyle(Theme.Text.primary)
                                    .lineLimit(1)
                                    .frame(maxWidth: .infinity, minHeight: 44)
                                    .contentShape(Rectangle())
                            }
                            .buttonStyle(.pressable)
                        }
                    }
                    .padding(.top, 12)
                }
            }
            .padding(.horizontal, 32)
            .frame(maxWidth: 420)
        }
    }
}

/// Over the composer: back to the main chat with it at one end, whether it
/// may run commands at the other.
private struct SideChatStrip: View {
    let model: ThreadModel
    let bring: () async -> Void
    @State private var bringing = false

    /// Something was answered, and no answer is on its way.
    private var brings: Bool { !model.isGenerating && model.sideMessages.contains { $0.role == .assistant && !$0.isOptimistic } }

    var body: some View {
        let brings = brings
        let asks = model.side?.agent?.away != true
        if brings || asks {
            HStack(spacing: 10) {
                if brings {
                    Button {
                        guard !bringing else { return }
                        bringing = true
                        Haptics.impact(.light)
                        Task {
                            await bring()
                            bringing = false
                        }
                    } label: {
                        Label("Bring Back", systemImage: "arrow.turn.up.left")
                            .font(.subheadline.weight(.medium))
                            .foregroundStyle(Theme.Text.primary)
                            .frame(minHeight: 36)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.pressable)
                    .disabled(bringing)
                    .accessibilityIdentifier("sideChatBringBack")
                    .transition(.opacity)
                }
                Spacer(minLength: 0)
                if asks {
                    Text("Can run commands")
                        .font(.subheadline)
                        .foregroundStyle(Theme.Text.secondary)
                        .contentShape(Rectangle())
                        .onTapGesture { flip(!(model.side?.canRun ?? false)) }
                        .accessibilityHidden(true)
                    Toggle("Can run commands", isOn: Binding(get: { model.side?.canRun ?? false }, set: flip))
                        .labelsHidden()
                        .toggleStyle(.almaSwitch)
                        .accessibilityIdentifier("sideChatRuns")
                }
            }
            .lineLimit(1)
            .minimumScaleFactor(0.8)
            .padding(.horizontal, Theme.Spacing.gutter + 4)
            .animation(Motion.snappy, value: brings)
        }
    }

    private func flip(_ on: Bool) {
        Haptics.selection()
        Task { await model.allowCommands(on) }
    }
}
