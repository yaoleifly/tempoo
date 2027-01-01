import SwiftUI

// The chat list as lines: every row there is, worked out ahead as plain
// values (ThreadsView.listLines) and drawn by one kind of cell. A list whose
// rows may be one of several views builds all of them to count them
// (postmortem/541).

/// A chat in the list.
struct ChatLine: Equatable, Sendable {
    /// What stands at the end of the row when the chat has nothing to say.
    enum Tail: Equatable, Sendable { case none, time, project, later(Date) }

    let thread: ChatThread
    /// The group it is listed in: a pinned chat is in its project too.
    let place: String
    var tail: Tail = .none
    var unread = false
    var depth = 0
    /// How many chats nest under it (a Lead's, a conversation's routine runs).
    var kids = 0
    var isLead = false
}

/// A project or a GTD section: a heading that folds.
struct GroupLine: Equatable, Sendable {
    enum Kind: Equatable, Sendable {
        case project(real: Bool, filter: ProjectChatFilter)
        /// With a label's own colour.
        case section(tint: String?)
        /// AI-grouped smart category (categoryId == nil for Uncategorized).
        case smart(categoryId: String?, symbol: String)
    }

    let key: String
    let title: String
    let kind: Kind
    let count: Int
    let collapsed: Bool
    /// What it holds for you, while folded.
    var news: FaceMark?
    /// Every group is folded: the menu offers to open them all.
    var allFolded = false
}

enum ListLabel: Equatable, Sendable {
    /// `today`: 今天 is another day's name after midnight.
    case day(Date, today: Date)
    case pinned, later
    case group(GroupLine)

    var id: String {
        switch self {
        case let .day(d, _): "#d\(Int(d.timeIntervalSince1970))"
        case .pinned: "#pinned"
        case .later: "#later"
        case let .group(g): "#g\(g.key)"
        }
    }
}

enum ListEmpty: Equatable, Sendable { case search, filter, none }

enum SmartBannerKind: Equatable, Sendable {
    case classifying
    case noToolModel
    case failed(String)
}

/// The rows at the foot of the list: what it leaves out, and a new project.
enum ListFoot: Equatable, Sendable {
    case newProject, sessions(Int), archived(Int), trash

    /// The page it opens.
    var route: String? {
        switch self {
        case .newProject: nil
        case .sessions: PersonalRoute.sessions
        case .archived: PersonalRoute.archived
        case .trash: PersonalRoute.trash
        }
    }

    var title: LocalizedStringKey {
        switch self {
        case .newProject: "New Project…"
        case .sessions: "Background sessions"
        case .archived: "Archived"
        case .trash: "Recently Deleted"
        }
    }

    var count: Int? {
        switch self {
        case let .sessions(n), let .archived(n): n
        case .newProject, .trash: nil
        }
    }
}

/// What one row of the list shows, and all it is made from.
enum ThreadListLine: Equatable, Identifiable, Sendable {
    case chat(ChatLine)
    case group(ThreadGroup, count: Int, collapsed: Bool, place: String)
    case label(ListLabel, first: Bool)
    case more(String, hidden: Int, revealed: Bool)
    case filterEmpty(String)
    case foot(ListFoot, first: Bool)
    case skeleton(Int)
    case empty(ListEmpty)
    case smartBanner(SmartBannerKind)

    var chat: ChatLine? {
        if case let .chat(c) = self { return c }
        return nil
    }

    /// The chat or page a tap on it opens.
    var openId: String? {
        switch self {
        case let .chat(c): c.thread.id
        case let .foot(f, _): f.route
        default: nil
        }
    }

    var id: String {
        switch self {
        case let .chat(c): "\(c.place)|\(c.thread.id)"
        case let .group(g, _, _, place): "\(place)|\(ThreadGrouping.threadGroupKey(g.id))"
        case let .label(l, _): l.id
        case let .more(key, _, _): "#more\(key)"
        case let .filterEmpty(key): "#none\(key)"
        case let .foot(f, _): "#foot\(f.route ?? "new")"
        case let .skeleton(i): "#s\(i)"
        case .empty: "#empty"
        case .smartBanner: "#smartBanner"
        }
    }
}

/// What a row takes from the page rather than from its chat.
struct LineLook: Equatable, Sendable {
    /// The page beside the list is this one.
    var picked = false
    /// Select mode: whether this one is ticked; nil out of it.
    var picking: Bool?
    /// Put off by hand, wherever it is listed.
    var later = false
    var kidsFolded = false
    var layout: ThreadsLayout = .recents
    var split = false
    var today: Date = .distantPast
    /// On a ticked row: its menu is for every ticked chat.
    var pickMenu: ThreadPickMenu?
}

struct ThreadPickMenu: Equatable, Sendable { let allFavorited, canArchive: Bool }

// MARK: Views

/// A chat's row: its title, and at the end what it wants from you. A chat
/// with nothing to say shows only its title (and its time in a group).
struct ChatLineRow<Fold: View>: View {
    let thread: ChatThread
    var tail: ChatLine.Tail = .none
    var project: String?
    var favorite = false
    /// A favorite change the computer hasn't confirmed.
    var favoritePending = false
    var unread = false
    var working = false
    var waiting: ThreadWaitingKind?
    /// A Lead's fold, before what the row says at its end: that stands on
    /// one line down the list.
    @ViewBuilder let fold: () -> Fold
    @ScaledMetric(relativeTo: .callout) private var titleSize: CGFloat = 16.5
    @ScaledMetric(relativeTo: .footnote) private var stateSize: CGFloat = 12.5

    /// Read here, not handed in: a draft then builds its own row again, not
    /// the list.
    private var hasDraft: Bool { ComposerDrafts.hasDraft(thread.id, mac: MacScope.current) }
    private var putOff: Date? {
        if case let .later(d) = tail { return d }
        return nil
    }

    var body: some View {
        HStack(spacing: 14) {
            HStack(spacing: 7) {
                if favorite || favoritePending {
                    // Outlined while the change is on its way.
                    Image(systemName: favoritePending ? "star" : "star.fill")
                        .font(.system(size: stateSize * 0.84))
                        .foregroundStyle(Theme.Text.tertiary)
                        .accessibilityLabel(Text("Favorite"))
                }
                Text(thread.displayTitle)
                    .font(.system(size: titleSize, weight: waiting != nil || unread ? .semibold : .regular))
                    .foregroundStyle(Theme.Text.primary)
                    .lineLimit(1)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            fold()
            end
                .font(.system(size: stateSize))
                .foregroundStyle(Theme.Text.tertiary)
                .lineLimit(1)
                .layoutPriority(1)
        }
        .padding(.vertical, 6)
        .frame(minHeight: 41)
        .opacity(putOff == nil ? 1 : 0.6)
    }

    @ViewBuilder
    private var end: some View {
        if let putOff {
            Text(LaterChoice.when(putOff))
        } else if let waiting {
            Text(waiting == .approval ? "Your approval" : "Your answer")
                .fontWeight(.medium)
                .foregroundStyle(Theme.Status.waiting)
        } else if working {
            WorkingGrid()
        } else if unread {
            Circle()
                .fill(Theme.Personal.blue)
                .frame(width: 8, height: 8)
                .accessibilityElement()
                .accessibilityLabel(Text("Unread"))
        } else if hasDraft {
            Text("Draft")
        } else {
            switch tail {
            case .time: Text(ChatDays.short(thread.updatedAt)).monospacedDigit()
            case .project: if let project { WidthCap(width: 130) { Text(project) } }
            case .none, .later: EmptyView()
            }
        }
    }
}

/// A group's name over its chats: a day, Pinned, a project, a GTD section.
struct ListLabelText: View {
    let label: ListLabel
    let first: Bool
    @ScaledMetric(relativeTo: .footnote) private var size: CGFloat = 12.5

    var body: some View {
        HStack(spacing: 6) {
            if case let .group(g) = label {
                if case let .section(tint?) = g.kind, let color = ThreadsView.labelColor(tint) {
                    Circle().fill(color).frame(width: 6, height: 6).accessibilityHidden(true)
                }
                if case let .smart(_, symbol) = g.kind {
                    GlyphColumn(symbol: symbol, size: size * 0.88).foregroundStyle(Theme.Text.secondary)
                }
                Text(g.title)
                if case let .project(_, filter) = g.kind, !filter.isEmpty {
                    Image(systemName: "line.3.horizontal.decrease").font(.system(size: size * 0.8, weight: .semibold))
                        .accessibilityLabel(Text("Filter Chats"))
                }
                if g.collapsed {
                    Text(g.count, format: .number).monospacedDigit().fontWeight(.regular)
                    Image(systemName: "chevron.right").font(.system(size: size * 0.72, weight: .semibold))
                        .accessibilityHidden(true)
                }
                Spacer(minLength: 8)
                if let news = g.news {
                    Circle().fill(news.color).frame(width: 8, height: 8)
                        .accessibilityElement()
                        .accessibilityLabel(Text(news.spoken))
                }
            } else {
                name
                Spacer(minLength: 0)
            }
        }
        .font(.system(size: size, weight: .medium))
        .foregroundStyle(Theme.Text.tertiary)
        .lineLimit(1)
        .frame(minHeight: 18)
        .padding(.top, first ? 12 : 16)
        .padding(.bottom, 3)
        .contentShape(Rectangle())
    }

    @ViewBuilder
    private var name: some View {
        switch label {
        case let .day(d, today): Text(ChatDays.title(d, now: today))
        case .pinned: Text("Pinned")
        case .later: Text("Later")
        case .group: EmptyView()
        }
    }
}

/// A row that says one quiet thing: how many more there are, the way to the
/// archived chats.
struct QuietLine: View {
    let title: Text
    var count: Int?
    var height: CGFloat = 38
    @ScaledMetric(relativeTo: .subheadline) private var size: CGFloat = 14

    var body: some View {
        HStack(spacing: 7) {
            title.foregroundStyle(Theme.Text.secondary)
            if let count { Text(count, format: .number).monospacedDigit().foregroundStyle(Theme.Text.tertiary) }
            Spacer(minLength: 0)
        }
        .font(.system(size: size))
        .lineLimit(1)
        .frame(minHeight: height)
        .contentShape(Rectangle())
    }
}

/// The list before the computer has answered.
struct ChatLineSkeleton: View {
    let index: Int

    var body: some View {
        RoundedRectangle(cornerRadius: 5, style: .continuous)
            .fill(Theme.Personal.mascotDisc)
            .frame(maxWidth: [210, 150, 240, 180][index % 4])
            .frame(height: 11)
            .frame(maxWidth: .infinity, minHeight: 41, alignment: .leading)
            .accessibilityHidden(true)
    }
}
