// The swarm sheet a chat's swarm strip opens: Overview (the goal, how far
// it got, each thread's tasks), Board (the posts, and a field to post as
// the person), Members (who is in it; open one's chat, or kill it) and
// Graph (AgentSwarmGraph.swift). Monochrome, as the desktop's panel: the
// accent only for what is about the person.

import SwiftUI

enum SwarmTab: String, CaseIterable, Identifiable {
    case overview, board, members, graph
    var id: String { rawValue }

    var label: String {
        switch self {
        case .overview: String(localized: "swarm.tab.overview", defaultValue: "Overview")
        case .board: String(localized: "swarm.tab.board", defaultValue: "Board")
        case .members: String(localized: "swarm.tab.members", defaultValue: "Members")
        case .graph: String(localized: "swarm.tab.graph", defaultValue: "Graph")
        }
    }
}

struct AgentSwarmSheet: View {
    let model: SwarmModel
    /// Opens a member's pane; the sheet goes first.
    let openPane: (String) -> Void
    @State private var tab: SwarmTab
    @Environment(\.dismiss) private var dismiss

    init(model: SwarmModel, tab: SwarmTab, openPane: @escaping (String) -> Void) {
        self.model = model
        self.openPane = openPane
        _tab = State(initialValue: tab)
    }

    var body: some View {
        NavigationStack {
            Group {
                if let snap = model.snap {
                    VStack(spacing: 0) {
                        Picker(String(localized: "swarm.untitled", defaultValue: "Swarm"), selection: $tab) {
                            ForEach(SwarmTab.allCases) { t in
                                Text(t == .board && snap.mentions > 0 ? "\(t.label) · \(snap.mentions)" : t.label).tag(t)
                            }
                        }
                        .pickerStyle(.segmented)
                        .padding(.horizontal, Theme.Spacing.gutter)
                        .padding(.bottom, 8)
                        switch tab {
                        case .overview: SwarmOverview(model: model, snap: snap, open: open)
                        case .board: SwarmBoard(model: model, snap: snap)
                        case .members: SwarmMembers(model: model, snap: snap, open: open)
                        case .graph: SwarmGraph(model: model, snap: snap, open: open)
                        }
                    }
                } else {
                    ContentUnavailableView(String(localized: "swarm.over", defaultValue: "This swarm is over"), systemImage: "circle.hexagongrid")
                }
            }
            .background(Theme.Surface.background)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .principal) {
                    if let snap = model.snap { header(snap) }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button(String(localized: "Done")) { dismiss() }
                }
            }
        }
    }

    private func header(_ snap: SwarmSnapshot) -> some View {
        VStack(spacing: 1) {
            Text(snap.title)
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(Theme.Text.primary)
                .lineLimit(1)
            Text(meta(snap))
                .font(.caption2)
                .foregroundStyle(Theme.Text.secondary)
                .lineLimit(1)
        }
    }

    private func meta(_ snap: SwarmSnapshot) -> String {
        let n = snap.workers.count
        var parts = [String(localized: "swarm.workers", defaultValue: "\(n) workers"),
                     String(localized: "swarm.posts", defaultValue: "\(snap.total) posts")]
        if let at = snap.info.createdAt {
            let time = Swarm.clock.string(from: at)
            parts.append(String(localized: "swarm.since", defaultValue: "since \(time)"))
        }
        return parts.joined(separator: " · ")
    }

    private func open(_ m: SwarmSnapshot.Member) {
        guard !m.pane.isEmpty, !m.isKilled else { return }
        openPane(m.pane)
    }
}

// MARK: - Overview

private struct SwarmOverview: View {
    let model: SwarmModel
    let snap: SwarmSnapshot
    let open: (SwarmSnapshot.Member) -> Void
    /// End was tapped once: a second tap within three seconds ends it.
    @State private var armed = false

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 24) {
                goal
                if let done = snap.info.done { finished(done) }
                if !snap.workers.isEmpty { SwarmProgress(snap: snap) }
                VStack(alignment: .leading, spacing: 0) {
                    let sections = snap.sections()
                    ForEach(sections) { sec in
                        section(sec, first: sec.id == sections.first?.id)
                    }
                }
                if snap.info.done == nil { endButton }
            }
            .padding(.horizontal, 20)
            .padding(.top, 14)
            .padding(.bottom, 28)
            .readableColumn()
        }
    }

    /// What it is for. The bar says its name: only a goal by another name
    /// is said again.
    @ViewBuilder private var goal: some View {
        let title = snap.plan?.goalTitle ?? "", line = snap.plan?.goalLine ?? ""
        let named = !title.isEmpty && title != snap.title
        if named || !line.isEmpty {
            VStack(alignment: .leading, spacing: 4) {
                if named {
                    Text(title)
                        .font(.headline)
                        .foregroundStyle(Theme.Text.primary)
                }
                if !line.isEmpty {
                    Text(line)
                        .font(.subheadline)
                        .foregroundStyle(named ? Theme.Text.secondary : Theme.Text.primary.opacity(0.88))
                        .lineSpacing(2)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    private func finished(_ done: SwarmSnapshot.Done) -> some View {
        HStack(alignment: .top, spacing: 10) {
            SwarmTick(size: 16)
                .frame(height: 20)
            VStack(alignment: .leading, spacing: 3) {
                Text(String(localized: "swarm.finished", defaultValue: "Finished"))
                    .font(.subheadline.weight(.semibold))
                    .foregroundStyle(Theme.Text.primary)
                if !done.summary.isEmpty {
                    Text(done.summary)
                        .font(.subheadline)
                        .foregroundStyle(Theme.Text.secondary)
                        .lineSpacing(2)
                }
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 12)
        .background(Swarm.fill, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
    }

    private func section(_ sec: SwarmSnapshot.Section, first: Bool) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            if !first {
                Rectangle()
                    .fill(Swarm.line)
                    .frame(height: 1)
                    .padding(.top, 10)
                    .padding(.bottom, 16)
            }
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(sec.title)
                    .font(.footnote.weight(.medium))
                    .foregroundStyle(Theme.Text.secondary)
                    .lineLimit(1)
                    .layoutPriority(1)
                if !sec.goal.isEmpty {
                    Text(sec.goal)
                        .font(.footnote)
                        .foregroundStyle(Theme.Text.tertiary)
                        .lineLimit(1)
                }
            }
            .padding(.bottom, 4)
            .accessibilityElement(children: .combine)
            .accessibilityAddTraits(.isHeader)
            ForEach(sec.members) { m in taskRow(m) }
        }
    }

    /// A worker and what it has to do; while it works, what it does now.
    private func taskRow(_ m: SwarmSnapshot.Member) -> some View {
        let task = m.state == "working" && !m.activity.isEmpty ? m.activity : snap.task(for: m)
        return Button { open(m) } label: {
            HStack(alignment: .top, spacing: 12) {
                Group {
                    if m.done {
                        SwarmTick(size: 14)
                    } else {
                        SwarmDot(state: m.state, size: 7, phase: Double(m.name.count) * 0.13)
                    }
                }
                .frame(width: 14, height: 20)
                VStack(alignment: .leading, spacing: 2) {
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text(m.name)
                            .font(.subheadline.weight(.semibold))
                            .foregroundStyle(Theme.Text.primary)
                            .lineLimit(1)
                        Spacer(minLength: 0)
                        SwarmStateNote(member: m)
                    }
                    if !task.isEmpty {
                        Text(task)
                            .font(.footnote)
                            .foregroundStyle(m.done ? Theme.Text.tertiary : Theme.Text.secondary)
                            .lineLimit(2)
                            .multilineTextAlignment(.leading)
                    }
                }
            }
            .padding(.vertical, 9)
            .contentShape(Rectangle())
        }
        .buttonStyle(.pressableRow)
        .accessibilityElement(children: .combine)
        .accessibilityValue(m.done ? String(localized: "swarm.done", defaultValue: "Done") : Swarm.stateLabel(m.state))
        .accessibilityHint(String(localized: "swarm.openChat", defaultValue: "Open \(m.name)'s chat"))
    }

    private var endButton: some View {
        Button {
            if armed {
                armed = false
                Haptics.impact(.medium)
                Task { await model.end() }
            } else {
                Haptics.selection()
                armed = true
            }
        } label: {
            Text(armed ? String(localized: "swarm.endConfirm", defaultValue: "Tap again to end") : String(localized: "swarm.end", defaultValue: "End swarm"))
                .font(.footnote.weight(.semibold))
                .foregroundStyle(armed ? Theme.Text.destructive : Theme.Text.primary)
                .padding(.horizontal, 16)
                .frame(height: 34)
                .background(armed ? Theme.Text.destructive.opacity(0.1) : Swarm.fill, in: Capsule())
                .contentShape(Capsule())
        }
        .buttonStyle(.pressable)
        .disabled(model.sending)
        .frame(maxWidth: .infinity, alignment: .trailing)
        .animation(Swarm.enter, value: armed)
        .task(id: armed) {
            guard armed else { return }
            try? await Task.sleep(for: .seconds(3))
            if !Task.isCancelled { armed = false }
        }
    }
}

/// How far the swarm is: a bar with a piece for every worker, and beneath it
/// how many stand where. Nobody waiting on the person or stopped is not said.
private struct SwarmProgress: View {
    let snap: SwarmSnapshot

    var body: some View {
        let ws = snap.workers
        let pieces = Swarm.standings.flatMap { k in ws.filter { Swarm.standing($0) == k }.map { _ in k } }
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: ws.count > 24 ? 1 : 3) {
                ForEach(Array(pieces.enumerated()), id: \.offset) { _, k in
                    Capsule().fill(Swarm.standingColor(k))
                }
            }
            .frame(height: 4)
            .animation(Swarm.morph, value: pieces)
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 14) {
                    key(pieces)
                    Spacer(minLength: 0)
                    ofDone(ws.count)
                }
                VStack(alignment: .leading, spacing: 6) {
                    ofDone(ws.count)
                    HStack(spacing: 14) { key(pieces) }
                }
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel(String(localized: "swarm.progress", defaultValue: "Progress"))
        .accessibilityValue(String(localized: "swarm.ofDone", defaultValue: "\(snap.doneCount) of \(ws.count) done"))
    }

    private func key(_ pieces: [String]) -> some View {
        ForEach(Swarm.standings.dropFirst().filter(pieces.contains), id: \.self) { k in
            HStack(spacing: 6) {
                Circle().fill(Swarm.standingColor(k)).frame(width: 6, height: 6)
                Text(Swarm.stateLabel(k))
                    .foregroundStyle(Theme.Text.secondary)
                Text("\(pieces.filter { $0 == k }.count)")
                    .fontWeight(.medium)
                    .monospacedDigit()
                    .foregroundStyle(Theme.Text.primary)
                    .contentTransition(.numericText())
            }
            .font(.footnote)
            .lineLimit(1)
            .fixedSize()
        }
    }

    private func ofDone(_ total: Int) -> some View {
        Text(String(localized: "swarm.ofDone", defaultValue: "\(snap.doneCount) of \(total) done"))
            .font(.footnote.monospacedDigit())
            .foregroundStyle(Theme.Text.secondary)
            .lineLimit(1)
            .fixedSize()
    }
}

/// A member's state in a word, when it is news: one at work shows its
/// breathing dot and what it does, one done its tick.
private struct SwarmStateNote: View {
    let member: SwarmSnapshot.Member

    var body: some View {
        if !member.done, member.state != "working" {
            Text(Swarm.stateLabel(member.state))
                .font(.caption)
                .foregroundStyle(Swarm.stateLabelColor(member.state))
                .lineLimit(1)
                .fixedSize()
        }
    }
}

/// Done: a tick cut out of a solid disc.
private struct SwarmTick: View {
    var size: CGFloat = 13

    var body: some View {
        ZStack {
            Circle().fill(Theme.Text.primary)
            Image(systemName: "checkmark")
                .font(.system(size: size * 0.5, weight: .bold))
                .foregroundStyle(Theme.Surface.background)
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

// MARK: - Board

private struct SwarmBoard: View {
    let model: SwarmModel
    let snap: SwarmSnapshot
    @State private var channel = ""
    @State private var draft = ""
    @State private var atBottom = true
    @State private var expanded: Set<Int> = []
    /// The width a post's text has, to tell a long one by.
    @State private var textWidth: CGFloat = 0
    @FocusState private var focused: Bool
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var extraChannels: [String] { snap.channels.filter { $0 != "main" } }

    private var posts: [SwarmSnapshot.Post] {
        guard !channel.isEmpty else { return snap.posts }
        return snap.posts.filter { ($0.channel.isEmpty ? "main" : $0.channel) == channel }
    }

    var body: some View {
        let posts = posts
        VStack(spacing: 0) {
            if !extraChannels.isEmpty { chips }
            ScrollViewReader { proxy in
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        if posts.isEmpty {
                            Text(String(localized: "swarm.noPosts", defaultValue: "Nothing on the board yet"))
                                .font(.subheadline)
                                .foregroundStyle(Theme.Text.secondary)
                                .frame(maxWidth: .infinity)
                                .padding(.vertical, 60)
                        }
                        if let first = posts.first, first.seq > 1, snap.total > snap.posts.count {
                            Text(String(localized: "swarm.older", defaultValue: "Earlier posts are on the computer: alma swarm read --since 0"))
                                .font(.caption)
                                .foregroundStyle(Theme.Text.tertiary)
                                .frame(maxWidth: .infinity)
                                .multilineTextAlignment(.center)
                                .padding(.vertical, 6)
                        }
                        ForEach(Array(posts.enumerated()), id: \.element.seq) { i, p in
                            SwarmPostRow(post: p, grouped: i > 0 && Swarm.grouped(posts[i - 1], p), width: textWidth, expanded: expanded.contains(p.seq)) {
                                withAnimation(Swarm.enter) { expanded.formSymmetricDifference([p.seq]) }
                            }
                            .transition(reduceMotion ? .opacity : .asymmetric(insertion: .opacity.combined(with: .offset(y: 8)), removal: .opacity))
                        }
                        Color.clear
                            .frame(height: 1)
                            .id("end")
                            .onAppear { atBottom = true }
                            .onDisappear { atBottom = false }
                    }
                    .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { textWidth = $0 - SwarmPostRow.inset }
                    .padding(.horizontal, 8)
                    .padding(.top, 2)
                    .padding(.bottom, 14)
                    .animation(Swarm.enter, value: posts.last?.seq)
                    .readableColumn()
                }
                .scrollDismissesKeyboard(.interactively)
                .defaultScrollAnchor(.bottom)
                .onChange(of: posts.last?.seq) {
                    guard atBottom else { return }
                    withAnimation(reduceMotion ? nil : Swarm.enter) { proxy.scrollTo("end", anchor: .bottom) }
                }
                .onChange(of: channel) { proxy.scrollTo("end", anchor: .bottom) }
            }
            .safeAreaInset(edge: .bottom, alignment: .trailing, spacing: 0) {
                if HideKeyboardButton.shows {
                    HideKeyboardButton(identifier: "swarmHideKeyboard")
                        .padding(.trailing, 12)
                        .padding(.bottom, 8)
                }
            }
            .animation(Motion.snappy, value: HideKeyboardButton.shows)
            composer
        }
    }

    private var chips: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 2) {
                ForEach([""] + ["main"] + extraChannels, id: \.self) { ch in
                    let on = channel == ch
                    Button {
                        Haptics.selection()
                        channel = ch
                    } label: {
                        Text(ch.isEmpty ? String(localized: "swarm.allChannels", defaultValue: "All") : "#\(ch)")
                            .font(.footnote.weight(.medium))
                            .foregroundStyle(on ? Theme.Text.primary : Theme.Text.secondary)
                            .padding(.horizontal, 12)
                            .frame(height: 28)
                            .background(on ? Swarm.picked : .clear, in: Capsule())
                            .contentShape(Capsule())
                    }
                    .buttonStyle(.pressable)
                }
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 4)
        }
        .animation(.easeOut(duration: 0.15), value: channel)
    }

    private var canSend: Bool { !draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && !model.sending }

    private var composer: some View {
        VStack(alignment: .leading, spacing: 6) {
            if let error = model.error {
                Text(error)
                    .font(.caption)
                    .foregroundStyle(Theme.Text.destructive)
                    .padding(.horizontal, 6)
            }
            HStack(alignment: .bottom, spacing: 8) {
                TextField(channel.isEmpty || channel == "main" ? String(localized: "swarm.placeholder", defaultValue: "Post to the board — @name wakes them")
                                                               : String(localized: "swarm.placeholderIn", defaultValue: "Post to #\(channel)"),
                          text: $draft, axis: .vertical)
                    .font(.subheadline)
                    .lineLimit(1...5)
                    .focused($focused)
                    .padding(.vertical, 8)
                    .padding(.leading, 14)
                Button(action: send) {
                    ZStack {
                        Circle().fill(canSend ? Theme.Text.primary : Swarm.fill)
                        if model.sending {
                            ProgressView().controlSize(.mini)
                        } else {
                            Image(systemName: "arrow.up")
                                .font(.footnote.weight(.bold))
                                .foregroundStyle(canSend ? Theme.Surface.background : Theme.Text.tertiary)
                        }
                    }
                    .frame(width: 30, height: 30)
                }
                .buttonStyle(.pressable)
                .disabled(!canSend)
                .padding(4)
                .accessibilityLabel(String(localized: "swarm.send", defaultValue: "Post"))
                .animation(.easeOut(duration: 0.15), value: canSend)
            }
            .background(Theme.Surface.composer, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
        }
        .padding(.horizontal, 16)
        .padding(.top, 10)
        .padding(.bottom, 10)
        .readableColumn()
        .background(alignment: .top) { Rectangle().fill(Swarm.line).frame(height: 1) }
    }

    private func send() {
        let text = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty, !model.sending else { return }
        draft = ""
        atBottom = true
        Haptics.impact(.light)
        Task {
            if !(await model.post(text, channel: channel.isEmpty ? nil : channel)) && draft.isEmpty { draft = text }
        }
    }
}

/// A member's monogram: the coordinator solid, the person in the accent,
/// the monitor an hourglass, every worker the same quiet disc.
struct SwarmAvatar: View {
    let name: String
    var size: CGFloat = 26
    /// Its state, on the disc's shoulder (the Members tab).
    var member: SwarmSnapshot.Member?
    /// On a filled row, whose fill is the plain disc's own colour: the disc
    /// takes the page's instead.
    var onFill = false

    var body: some View {
        let (bg, fg): (Color, Color) = switch name {
        case Swarm.coordinator: (Theme.Text.primary, Theme.Surface.background)
        case Swarm.you: (Theme.accent, Theme.Palette.primaryForeground)
        default: (onFill ? Theme.Surface.background : Theme.Palette.muted, Theme.Text.primary.opacity(0.85))
        }
        ZStack {
            Circle().fill(bg)
            if name == Swarm.monitor {
                Image(systemName: "hourglass")
                    .font(.system(size: size * 0.4, weight: .medium))
                    .foregroundStyle(Theme.Text.secondary)
            } else {
                Text(Swarm.initial(name))
                    .font(.system(size: size * 0.42, weight: .semibold))
                    .foregroundStyle(fg)
            }
        }
        .frame(width: size, height: size)
        .overlay {
            if let member, !member.isKilled {
                SwarmMark(member: member)
                    .position(x: size * 0.85, y: size * 0.85)
            }
        }
        .accessibilityHidden(true)
    }
}

/// A member's state on the shoulder of its disc, cut out of the page: a dot
/// that breathes while it works, a tick once it is done.
private struct SwarmMark: View {
    let member: SwarmSnapshot.Member

    var body: some View {
        if member.done {
            SwarmTick(size: 13)
                .background(Circle().fill(Theme.Surface.background).padding(-2))
        } else {
            SwarmDot(state: member.state, size: 8, phase: Double(member.name.count) * 0.11)
                .background(Circle().fill(Theme.Surface.background).frame(width: 12, height: 12))
        }
    }
}

private struct SwarmPostRow: View {
    let post: SwarmSnapshot.Post
    /// Under the same author's last one: headed once, its number in the
    /// avatar's place.
    let grouped: Bool
    let width: CGFloat
    let expanded: Bool
    let toggle: () -> Void

    private static let avatar: CGFloat = 28
    /// What the row takes beside its text.
    static let inset: CGFloat = avatar + 10 + 16

    private var mine: Bool { post.names(Swarm.you) }
    private var quiet: Bool { ["stall", "nudge", "system"].contains(post.kind) }

    var body: some View {
        let text = post.text.trimmingCharacters(in: .whitespacesAndNewlines)
        let long = Swarm.isLong(text, width: width, font: UIFont.preferredFont(forTextStyle: .subheadline).pointSize)
        HStack(alignment: .top, spacing: 10) {
            if grouped {
                number
                    .frame(width: Self.avatar, height: 20)
            } else {
                SwarmAvatar(name: post.agent, size: Self.avatar, onFill: mine)
            }
            VStack(alignment: .leading, spacing: 3) {
                if !grouped { head }
                Text(SwarmRichText.make(text))
                    .font(.subheadline)
                    .lineSpacing(2)
                    .foregroundStyle(quiet ? Theme.Text.secondary : Theme.Text.primary.opacity(0.9))
                    .lineLimit(long && !expanded ? Swarm.clamp : nil)
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                if long {
                    Button(action: toggle) {
                        Text(expanded ? String(localized: "Show less") : String(localized: "swarm.more", defaultValue: "More"))
                            .font(.footnote.weight(.medium))
                            .foregroundStyle(Theme.Text.secondary)
                            .padding(.vertical, 5)
                            .padding(.trailing, 24)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.pressable)
                }
            }
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 6)
        .background(mine ? Swarm.fill : .clear, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .padding(.top, grouped ? 2 : 12)
        .accessibilityElement(children: .combine)
    }

    private var head: some View {
        HStack(alignment: .firstTextBaseline, spacing: 7) {
            Text(Swarm.displayName(post.agent))
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(Theme.Text.primary)
                .lineLimit(1)
            if let badge { badgeView(badge) }
            if !post.channel.isEmpty, post.channel != "main" {
                Text("#\(post.channel)")
                    .font(.caption)
                    .foregroundStyle(Theme.Text.secondary)
                    .lineLimit(1)
            }
            if let t = post.time {
                Text(Swarm.clock.string(from: t))
                    .font(.caption.monospacedDigit())
                    .foregroundStyle(Theme.Text.tertiary)
                    .fixedSize()
            }
            Spacer(minLength: 0)
            number
        }
    }

    /// What a #ref in another post means.
    private var number: some View {
        Text("#\(post.seq)")
            .font(.caption2.monospacedDigit())
            .foregroundStyle(Theme.Text.secondary.opacity(0.6))
            .lineLimit(1)
            .fixedSize()
    }

    private var badge: String? {
        switch post.kind {
        case "done": String(localized: "swarm.badge.done", defaultValue: "Done")
        case "brief": String(localized: "swarm.badge.brief", defaultValue: "Brief")
        case "stall": String(localized: "swarm.badge.stall", defaultValue: "Stalled")
        default: nil
        }
    }

    private func badgeView(_ text: String) -> some View {
        let done = post.kind == "done"
        return HStack(spacing: 3) {
            if done {
                Image(systemName: "checkmark").font(.system(size: 8, weight: .bold))
            }
            Text(text).font(.caption2.weight(.medium))
        }
        .foregroundStyle(done ? Theme.Text.primary : Theme.Text.secondary)
        .padding(.horizontal, 6)
        .padding(.vertical, 1.5)
        .background(Swarm.fill, in: RoundedRectangle(cornerRadius: 5, style: .continuous))
        .fixedSize()
    }
}

/// A post's text with its mentions and refs set apart: @names bold, @you
/// in the accent, #refs muted; [done]/[stall] become the badge.
enum SwarmRichText {
    private static let token = try! NSRegularExpression(pattern: #"@#?[a-z0-9][a-z0-9_-]*|#\d+\b|\[done\] ?|\[stall\] ?"#, options: [.caseInsensitive])

    static func make(_ text: String) -> AttributedString {
        var out = AttributedString()
        let ns = text as NSString
        var at = 0
        for m in token.matches(in: text, range: NSRange(location: 0, length: ns.length)) {
            if m.range.location > at { out += AttributedString(ns.substring(with: NSRange(location: at, length: m.range.location - at))) }
            let tok = ns.substring(with: m.range)
            let low = tok.lowercased()
            if low.hasPrefix("[done]") || low.hasPrefix("[stall]") {
                // shown as the post's badge
            } else if low.hasPrefix("@") {
                var s = AttributedString(tok)
                s.font = .subheadline.weight(.semibold)
                s.foregroundColor = low == "@you" ? Theme.accent : Theme.Text.primary
                out += s
            } else {
                var s = AttributedString(tok)
                s.foregroundColor = Theme.Text.secondary
                s.underlineStyle = Text.LineStyle(pattern: .dot, color: Theme.Text.secondary.opacity(0.5))
                out += s
            }
            at = m.range.location + m.range.length
        }
        if at < ns.length { out += AttributedString(ns.substring(from: at)) }
        return out
    }
}

// MARK: - Members

private struct SwarmMembers: View {
    let model: SwarmModel
    let snap: SwarmSnapshot
    let open: (SwarmSnapshot.Member) -> Void
    @State private var killing: SwarmSnapshot.Member?

    var body: some View {
        List {
            ForEach(snap.tree(), id: \.member.name) { row in
                let m = row.member
                let canKill = !m.isKilled && !m.isCoordinator && snap.info.done == nil
                Button { open(m) } label: {
                    SwarmMemberRow(member: m)
                        // A helper's disc under its worker's name.
                        .padding(.leading, CGFloat(min(row.depth, 3)) * SwarmMemberRow.step)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.pressableRow)
                .disabled(m.isKilled)
                .listRowInsets(EdgeInsets(top: 9, leading: Theme.Spacing.gutter, bottom: 9, trailing: Theme.Spacing.gutter))
                .listRowSeparator(.hidden)
                .listRowBackground(Color.clear)
                .swipeActions(edge: .trailing) {
                    if canKill {
                        Button(String(localized: "swarm.killConfirm", defaultValue: "Kill"), systemImage: "xmark") { killing = m }
                            .tint(Theme.Swipe.destructive)
                    }
                }
                .contextMenu {
                    if !m.isKilled && !m.pane.isEmpty {
                        Button(String(localized: "swarm.openChat", defaultValue: "Open \(m.name)'s chat"), systemImage: "bubble.left") { open(m) }
                    }
                    if canKill {
                        Button(String(localized: "swarm.kill", defaultValue: "Kill \(m.name)"), systemImage: "xmark", role: .destructive) { killing = m }
                    }
                }
            }
        }
        .listStyle(.plain)
        .scrollContentBackground(.hidden)
        .alert(killing.map { String(localized: "swarm.killAsk", defaultValue: "Kill \($0.name)?") } ?? "",
               isPresented: Binding(get: { killing != nil }, set: { if !$0 { killing = nil } }), presenting: killing) { m in
            Button(String(localized: "swarm.killConfirm", defaultValue: "Kill"), role: .destructive) {
                Haptics.impact(.medium)
                Task { await model.kill(m.name) }
            }
            Button(String(localized: "Cancel"), role: .cancel) {}
        } message: { _ in
            Text(String(localized: "swarm.killMessage", defaultValue: "Its pane closes and it leaves the swarm."))
        }
    }
}

private struct SwarmMemberRow: View {
    let member: SwarmSnapshot.Member

    private static let avatar: CGFloat = 34
    static let step: CGFloat = avatar + 12

    var body: some View {
        let m = member
        let line = m.state == "working" && !m.activity.isEmpty ? m.activity : m.brief
        let runs = [m.agent, m.model].filter { !$0.isEmpty }.joined(separator: " · ")
        HStack(spacing: 12) {
            SwarmAvatar(name: m.name, size: Self.avatar, member: m)
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline, spacing: 7) {
                    Text(m.name)
                        .font(.subheadline.weight(.semibold))
                        .foregroundStyle(Theme.Text.primary)
                        .strikethrough(m.isKilled)
                        .lineLimit(1)
                        .layoutPriority(1)
                    if m.isCoordinator && m.name != Swarm.coordinator {
                        Text(String(localized: "swarm.coordinator", defaultValue: "coordinator"))
                            .font(.caption)
                            .foregroundStyle(Theme.Text.secondary)
                            .lineLimit(1)
                    }
                    SwarmStateNote(member: m)
                    if m.unread > 0 && !m.isKilled {
                        Text("\(m.unread)")
                            .font(.caption2.weight(.semibold).monospacedDigit())
                            .foregroundStyle(Theme.Text.primary)
                            .padding(.horizontal, 5)
                            .frame(minWidth: 17, minHeight: 17)
                            .background(Swarm.picked, in: Capsule())
                            .fixedSize()
                    }
                    Spacer(minLength: 0)
                    if !runs.isEmpty {
                        Text(runs)
                            .font(.caption)
                            .foregroundStyle(Theme.Text.tertiary)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }
                }
                HStack(alignment: .firstTextBaseline, spacing: 10) {
                    Text(line)
                        .font(.footnote)
                        .foregroundStyle(Theme.Text.secondary)
                        .lineLimit(1)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    if m.posts > 0 {
                        Label("\(m.posts)", systemImage: "bubble.left")
                            .labelStyle(SwarmCountLabel())
                            .font(.caption.monospacedDigit())
                            .foregroundStyle(Theme.Text.tertiary)
                            .fixedSize()
                    }
                }
            }
        }
        .opacity(m.isKilled ? 0.45 : 1)
        .accessibilityElement(children: .combine)
        .accessibilityValue(m.done ? String(localized: "swarm.done", defaultValue: "Done") : Swarm.stateLabel(m.state))
    }
}

private struct SwarmCountLabel: LabelStyle {
    func makeBody(configuration: Configuration) -> some View {
        HStack(spacing: 3) {
            configuration.icon.imageScale(.small)
            configuration.title
        }
    }
}

extension View {
    /// A form sheet on iPad (iOS 18+); the large detent on iPhone either way.
    @ViewBuilder
    func swarmFormSizing() -> some View {
        if #available(iOS 18, *) {
            presentationSizing(.form)
        } else {
            self
        }
    }
}
