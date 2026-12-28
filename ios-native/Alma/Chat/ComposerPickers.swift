// The composer's two triggers. `/` opens skills, saved prompts and
// `/compact`; `@` opens the object search. Mentions stay `@label` in the
// field with a side table, and become `@[label](alma://…)` only when the
// message is sent (the desktop's materializeDraft does the same).

import SwiftUI

// MARK: - Trigger detection

enum ComposerTrigger: Equatable {
    /// `/query` up to the caret (no whitespace inside).
    case slash(query: String, start: Int)
    /// `@query` up to the caret; single spaces are allowed so a
    /// two-word title can be typed, a double space or a newline ends it.
    case at(query: String, start: Int)

    var start: Int {
        switch self {
        case .slash(_, let s), .at(_, let s): s
        }
    }

    /// `text` without the run: what is before it, and what follows it. A
    /// blank filled in with a mention has the rest of its prompt after it.
    func around(_ text: String) -> (head: String, tail: String) {
        let count = switch self {
        case .slash(let q, _), .at(let q, _): q.count + 1
        }
        let chars = Array(text)
        let from = min(start, chars.count), to = min(from + count, chars.count)
        return (String(chars[..<from]), String(chars[to...]))
    }

    /// Puts what followed the run back after a pick, a space between them
    /// unless one is there. The desktop's rule (cmpSlashJoinTail), but the
    /// pick's own space stays at the end of a line: the caret goes after it,
    /// and without it that is the next line.
    static func join(_ head: String, _ tail: String) -> String {
        guard let last = head.last, let first = tail.first else { return head + tail }
        if last == " ", first.isWhitespace, !first.isNewline { return head.dropLast() + tail }
        return last.isWhitespace || first.isWhitespace ? head + tail : head + " " + tail
    }

    /// The trigger the caret sits in, if any: `text` is what is before it.
    static func detect(in text: String) -> ComposerTrigger? {
        let chars = Array(text)
        guard let last = chars.last, !last.isNewline else { return nil }
        // Slash: the last whitespace-delimited word starts with `/`.
        var i = chars.count - 1
        while i >= 0, !chars[i].isWhitespace { i -= 1 }
        let wordStart = i + 1
        if wordStart < chars.count, chars[wordStart] == "/" {
            return .slash(query: String(chars[(wordStart + 1)...]), start: wordStart)
        }
        // At: the last `@` that begins a word; the run must hold no newline,
        // no double space, and be short enough to still be a search.
        guard let atIndex = chars.lastIndex(of: "@") else { return nil }
        guard atIndex == 0 || chars[atIndex - 1].isWhitespace else { return nil }
        let run = chars[(atIndex + 1)...]
        guard run.count <= 60, !run.contains(where: \.isNewline) else { return nil }
        let query = String(run)
        guard !query.contains("  ") else { return nil }
        return .at(query: query, start: atIndex)
    }

    /// The trigger to show for `text`, given the `/` the reader closed (Esc,
    /// a tap outside), and what to remember as closed from now on. A closed
    /// `/` stays closed while it begins the word being typed; it opens again
    /// only for a fresh `/` — the old one deleted, or a new word. Read from
    /// the text alone, the list came back on the next letter and went away
    /// only once the `/` was deleted (Discord: flyingcrp).
    static func open(in text: String, closedSlash: Int?) -> (trigger: ComposerTrigger?, closedSlash: Int?) {
        let found = detect(in: text)
        guard case .slash(_, let start) = found else { return (found, nil) }
        if start == closedSlash { return (nil, closedSlash) }
        return (found, nil)
    }

    /// The same for the `@` that `open` found. A run that begins with a
    /// picked reference's label is that reference (plus whatever follows it),
    /// not a new search, so text restored for editing, or typed after a pick,
    /// opens no list. Nor is it a closed one: with the label cut short, the
    /// list is back.
    static func openAt(_ found: ComposerTrigger?, closedAt: Int?, labels: [String]) -> (trigger: ComposerTrigger?, closedAt: Int?) {
        guard case .at(let query, let start) = found else { return (found, nil) }
        if labels.contains(where: { query == $0 || query.hasPrefix($0 + " ") }) { return (nil, nil) }
        return start == closedAt ? (nil, closedAt) : (found, nil)
    }
}

// MARK: - Mention tokens

/// A mention living in the draft as `@label`.
struct ComposerReferenceToken: Hashable, Sendable {
    let label: String
    let uri: String
    let kind: String
}

enum ComposerReferences {
    private static let multiSpaceRe = try! NSRegularExpression(pattern: #"\s{2,}"#)

    /// Labels may not contain the characters of the wire syntax.
    static func sanitizeLabel(_ raw: String) -> String {
        let base = raw
            .replacingOccurrences(of: "[", with: "")
            .replacingOccurrences(of: "]", with: "")
            .replacingOccurrences(of: "(", with: "")
            .replacingOccurrences(of: ")", with: "")
            .replacingOccurrences(of: "\n", with: " ")
        let cleaned = multiSpaceRe
            .stringByReplacingMatches(in: base, range: NSRange(base.startIndex..., in: base), withTemplate: " ")
            .trimmingCharacters(in: .whitespaces)
        let label = cleaned.isEmpty ? "reference" : cleaned
        return String(label.prefix(120))
    }

    /// A label that is not already used for a different object in the draft.
    static func allocateLabel(_ base: String, uri: String, existing: [ComposerReferenceToken]) -> String {
        let wanted = sanitizeLabel(base)
        if !existing.contains(where: { $0.label == wanted && $0.uri != uri }) { return wanted }
        var n = 2
        while existing.contains(where: { $0.label == "\(wanted) (\(n))" && $0.uri != uri }) { n += 1 }
        return "\(wanted) (\(n))"
    }

    /// The tokens whose `@label` is still in the text.
    static func prune(_ tokens: [ComposerReferenceToken], in text: String) -> [ComposerReferenceToken] {
        tokens.filter { text.contains("@" + $0.label) }
    }

    /// `@label` → `@[label](alma://…)` for every token, longest label first
    /// so `@foo bar` is not read as `@foo` followed by ` bar`. One pass over
    /// the characters, so the output is never re-scanned.
    static func materialize(_ text: String, tokens: [ComposerReferenceToken]) -> String {
        guard !tokens.isEmpty, text.contains("@") else { return text }
        let sorted = tokens.sorted { $0.label.count > $1.label.count }.map { (Array($0.label), $0) }
        let chars = Array(text)
        var out = ""
        out.reserveCapacity(text.count + tokens.count * 40)
        var i = 0
        while i < chars.count {
            let c = chars[i]
            if c == "@", i == 0 || boundaryBefore(chars[i - 1]) {
                var matched = false
                for (label, token) in sorted {
                    let end = i + 1 + label.count
                    guard end <= chars.count, Array(chars[(i + 1)..<end]) == label else { continue }
                    guard end == chars.count || boundaryAfter(chars[end]) else { continue }
                    out += "@[\(token.label)](\(token.uri))"
                    i = end
                    matched = true
                    break
                }
                if matched { continue }
            }
            out.append(c)
            i += 1
        }
        return out
    }

    /// The reverse, for editing a sent message: `@[label](uri)` → `@label` + tokens.
    static func unmaterialize(_ text: String) -> (text: String, tokens: [ComposerReferenceToken]) {
        var tokens: [ComposerReferenceToken] = []
        let plain = MessageText.segments(of: text).map { seg -> String in
            switch seg {
            case .text(let s): return s
            case .ref(let label, let uri):
                let kind = uri.dropFirst("alma://".count).split(separator: "/").first.map(String.init) ?? "file"
                if !tokens.contains(where: { $0.label == label && $0.uri == uri }) {
                    tokens.append(ComposerReferenceToken(label: label, uri: uri, kind: kind))
                }
                return "@" + label
            case .skill(let name): return "<" + name + ">"
            }
        }.joined()
        return (plain, tokens)
    }

    /// Where the reference `label` whose `@` is at `at` ends, when there is
    /// one, as `materialize` reads it.
    static func end(of label: String, at: String.Index, in text: String) -> String.Index? {
        if at > text.startIndex, !boundaryBefore(text[text.index(before: at)]) { return nil }
        let rest = text[text.index(after: at)...]
        guard rest.hasPrefix(label) else { return nil }
        let end = rest.index(rest.startIndex, offsetBy: label.count)
        return end == text.endIndex || boundaryAfter(text[end]) ? end : nil
    }

    private static func boundaryBefore(_ c: Character) -> Bool {
        c.isWhitespace || (c.isPunctuation && c != "@" && c != "[") || c == "(" || c == "\""
    }

    private static func boundaryAfter(_ c: Character) -> Bool {
        c.isWhitespace || c.isPunctuation || c.isSymbol
    }
}

// MARK: - Skill tokens

enum ComposerSkills {
    /// `<name>` as the desktop shows a selected skill in the draft.
    static func token(for skill: SkillInfo) -> String { "<\(skill.name)>" }

    static func contains(_ text: String, skill: SkillInfo) -> Bool {
        let tok = token(for: skill)
        var search = text.startIndex
        while let r = text.range(of: tok, range: search..<text.endIndex) {
            let leftOk = r.lowerBound == text.startIndex || text[text.index(before: r.lowerBound)].isWhitespace
            let rightOk = r.upperBound == text.endIndex || text[r.upperBound].isWhitespace
            if leftOk && rightOk { return true }
            search = r.upperBound
        }
        return false
    }

    /// One space goes with the token. Line breaks and indents stay: the
    /// text after the caret can be code.
    static func remove(_ text: String, skill: SkillInfo) -> String {
        let tok = token(for: skill)
        func isSpace(_ i: String.Index) -> Bool { text[i] == " " || text[i] == "\t" }
        var out = ""
        var cursor = text.startIndex
        var search = text.startIndex
        while let r = text.range(of: tok, range: search..<text.endIndex) {
            let leftOk = r.lowerBound == text.startIndex || text[text.index(before: r.lowerBound)].isWhitespace
            let rightOk = r.upperBound == text.endIndex || text[r.upperBound].isWhitespace
            search = r.upperBound
            guard leftOk && rightOk else { continue }
            var from = r.lowerBound
            if search < text.endIndex, isSpace(search) {
                search = text.index(after: search)
            } else if from > cursor, isSpace(text.index(before: from)) {
                from = text.index(before: from)
            }
            out += text[cursor..<from]
            cursor = search
        }
        return out + text[cursor...]
    }

    /// The draft on both sides of the caret after a skill is picked: its
    /// token goes from wherever it stands, or is added at the caret.
    static func toggle(_ skill: SkillInfo, head: String, tail: String) -> (head: String, tail: String) {
        let before = contains(head, skill: skill), after = contains(tail, skill: skill)
        if before || after {
            // What follows the caret starts mid-line: `join` puts a space there.
            let rest = after ? String(remove(tail, skill: skill).drop { $0 == " " || $0 == "\t" }) : tail
            return (before ? remove(head, skill: skill) : head, rest)
        }
        let sep = head.isEmpty || head.last!.isWhitespace ? "" : " "
        return (head + sep + token(for: skill) + " ", tail)
    }
}

// MARK: - Panel chrome

/// The floating panel both pickers sit in: the composer's own material,
/// a soft rounded shape, capped so the conversation keeps most of the screen.
private struct PickerPanel<Content: View>: View {
    let maxHeight: CGFloat
    @ViewBuilder let content: Content

    var body: some View {
        content
            // Scrolling the list keeps the keyboard up: putting it away
            // closes the panel.
            .scrollDismissesKeyboard(.never)
            .frame(maxWidth: .infinity)
            .frame(maxHeight: maxHeight)
            // Ideal height = content height, so one row makes a one-row panel;
            // the cap above still holds a long list to `maxHeight`.
            .fixedSize(horizontal: false, vertical: true)
            .clipShape(RoundedRectangle(cornerRadius: 18, style: .continuous))
            .floatingChrome(RoundedRectangle(cornerRadius: 18, style: .continuous), interactive: false)
            .padding(.horizontal, Theme.Spacing.gutter)
    }
}

/// A picker's rows. A hundred skills are common, and every letter typed goes
/// through them: past a panelful only the rows in sight are made
/// (postmortem/571). `most` is the panel's height then, as a lazy stack asked
/// for its own would have to guess it.
struct PickerScroll<Rows: View>: View {
    let rows: Int
    let most: CGFloat
    var top: CGFloat = 0
    var bottom: CGFloat = 6
    @ViewBuilder let content: Rows

    /// The least a row takes is 32 points: this many always fill the panel.
    private var long: Bool { CGFloat(rows) * 32 > most }

    var body: some View {
        ScrollView {
            Group {
                if long {
                    LazyVStack(alignment: .leading, spacing: 0) { content }
                } else {
                    VStack(alignment: .leading, spacing: 0) { content }
                }
            }
            .padding(.top, top)
            .padding(.bottom, bottom)
        }
        .frame(idealHeight: long ? most : nil)
    }
}

struct PickerSectionHeader: View {
    let title: String
    var detail: String? = nil
    var body: some View {
        HStack(spacing: 6) {
            Text(title.uppercased())
                .font(.caption2.weight(.semibold))
                .tracking(0.6)
                .foregroundStyle(Theme.Text.secondary)
            if let detail {
                Text(detail)
                    .font(.caption2)
                    .foregroundStyle(Theme.Text.tertiary)
                    .padding(.horizontal, 5).padding(.vertical, 1)
                    .background(Theme.Surface.code, in: Capsule())
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 14)
        .padding(.top, 10)
        .padding(.bottom, 4)
    }
}

struct PickerRow: View {
    let symbol: String
    let title: String
    var subtitle: String? = nil
    var selected = false
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 10) {
                Image(systemName: symbol)
                    .font(.subheadline.weight(.medium))
                    .foregroundStyle(selected ? Theme.accent : Theme.Text.secondary)
                    .frame(width: 22)
                VStack(alignment: .leading, spacing: 1) {
                    Text(title).font(.subheadline.weight(.medium)).foregroundStyle(Theme.Text.primary).lineLimit(1)
                    if let subtitle {
                        Text(subtitle).font(.caption).foregroundStyle(Theme.Text.secondary).lineLimit(1)
                    }
                }
                Spacer(minLength: 0)
                if selected {
                    Image(systemName: "checkmark").font(.caption.weight(.semibold)).foregroundStyle(Theme.accent)
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 8)
            .contentShape(Rectangle())
        }
        .buttonStyle(.pressableRow)
    }
}

private struct PickerEmpty: View {
    let text: String
    var body: some View {
        Text(text)
            .font(.caption)
            .foregroundStyle(Theme.Text.secondary)
            .frame(maxWidth: .infinity)
            .padding(.vertical, 18)
    }
}

// MARK: - Slash menu

struct SlashMenu: View {
    let query: String
    let skills: [SkillInfo]?
    let prompts: [PromptInfo]?
    let plugins: [PluginCommandInfo]?
    let selectedSkillIds: Set<String>
    let canCompact: Bool
    /// In a bot's 1:1 chat: /new starts it over (BotNewChat).
    let canNew: Bool
    /// /side: a question beside this chat (SideChatPage).
    var canSide = false
    let onSkill: (SkillInfo) -> Void
    let onPrompt: (PromptInfo) -> Void
    let onPlugin: (PluginCommandInfo) -> Void
    let onCompact: () -> Void
    let onNew: () -> Void
    var onSide: () -> Void = {}

    private var q: String { query.lowercased() }
    /// 0 = name prefix, 1 = name substring, 2 = body only, 3 = no match — the
    /// desktop's ranking, so "desi" puts `design` above a skill that merely
    /// mentions designing.
    nonisolated static func score(_ q: String, name: String, body: String) -> Int {
        if q.isEmpty { return 0 }
        let n = name.lowercased()
        if n.hasPrefix(q) { return 0 }
        if n.contains(q) { return 1 }
        if body.lowercased().contains(q) { return 2 }
        return 3
    }
    private func score(name: String, body: String) -> Int { Self.score(q, name: name, body: body) }
    private var matchedSkills: [SkillInfo] {
        (skills ?? []).map { ($0, score(name: $0.name, body: $0.description)) }
            .filter { $0.1 < 3 }
            .sorted { $0.1 < $1.1 }
            .map(\.0)
    }
    private var matchedPrompts: [PromptInfo] {
        PromptInfo.matching(query, in: prompts ?? [])
    }
    private var matchedPlugins: [PluginCommandInfo] {
        (plugins ?? []).map { ($0, score(name: $0.id, body: $0.title + "\n" + $0.description)) }
            .filter { $0.1 < 3 }
            .sorted { $0.1 < $1.1 }
            .map(\.0)
    }
    private var showCompact: Bool { canCompact && "compact".hasPrefix(q) }
    private var showNew: Bool { canNew && "new".hasPrefix(q) }
    private var showSide: Bool { canSide && ("side".hasPrefix(q) || "btw".hasPrefix(q)) }
    private var loading: Bool { skills == nil || prompts == nil || plugins == nil }

    var body: some View {
        let prompts = matchedPrompts, plugins = matchedPlugins, skills = matchedSkills
        PickerPanel(maxHeight: 300) {
            PickerScroll(rows: prompts.count + plugins.count + skills.count, most: 300) {
                if showNew || showCompact || showSide {
                    PickerSectionHeader(title: String(localized: "Commands"))
                }
                if showNew {
                    PickerRow(symbol: "square.and.pencil", title: "/new", subtitle: String(localized: "Start over with this bot in a new chat; this one is archived"), action: onNew)
                }
                if showCompact {
                    PickerRow(symbol: "rectangle.compress.vertical", title: "/compact", subtitle: String(localized: "Fold older turns into a summary"), action: onCompact)
                }
                if showSide {
                    PickerRow(symbol: "plus.bubble", title: "/side", subtitle: String(localized: "Ask a side question with this chat's context, apart from it"), action: onSide)
                }
                if !prompts.isEmpty {
                    PickerSectionHeader(title: String(localized: "Prompts"))
                    ForEach(prompts) { p in
                        PickerRow(symbol: "text.quote", title: p.name, subtitle: p.content) { onPrompt(p) }
                    }
                }
                if !plugins.isEmpty {
                    PickerSectionHeader(title: String(localized: "Plugins"))
                    ForEach(plugins) { c in
                        PickerRow(symbol: "puzzlepiece.extension", title: "/" + c.id, subtitle: c.subtitle) { onPlugin(c) }
                    }
                }
                if !skills.isEmpty {
                    PickerSectionHeader(title: String(localized: "Skills"))
                    ForEach(skills) { s in
                        PickerRow(symbol: "wand.and.rays", title: s.name, subtitle: s.description.isEmpty ? nil : s.description, selected: selectedSkillIds.contains(s.id)) { onSkill(s) }
                    }
                }
                if !showCompact && !showNew && !showSide && prompts.isEmpty && plugins.isEmpty && skills.isEmpty {
                    if loading {
                        HStack(spacing: 8) { ProgressView().controlSize(.small); Text("Loading…") }
                            .font(.caption).foregroundStyle(Theme.Text.secondary)
                            .frame(maxWidth: .infinity).padding(.vertical, 18)
                    } else {
                        PickerEmpty(text: String(localized: "No matches for /\(query)"))
                    }
                }
            }
        }
    }
}

extension PromptInfo {
    /// The saved prompts a `/` menu lists for what is typed after it.
    static func matching(_ query: String, in all: [PromptInfo]) -> [PromptInfo] {
        let q = query.lowercased()
        return all.map { ($0, SlashMenu.score(q, name: $0.name, body: $0.content)) }
            .filter { $0.1 < 3 }
            .sorted { $0.1 < $1.1 }
            .map(\.0)
    }
}

// MARK: - Reference picker

struct ReferencePanel: View {
    let query: String
    let kinds: [ReferenceKindInfo]
    let activeKind: ReferenceKindInfo?
    var matchingKinds: [ReferenceKindInfo] = []
    let results: [ReferenceCandidate]
    let searching: Bool
    let onKind: (ReferenceKindInfo) -> Void
    let onClearKind: () -> Void
    let onPick: (ReferenceCandidate) -> Void

    private var grouped: Bool { activeKind != nil || query.trimmingCharacters(in: .whitespaces).isEmpty }
    private var groups: [(kind: ReferenceKindInfo, items: [ReferenceCandidate])] {
        let byKind = Dictionary(grouping: results, by: \.kind)
        return kinds.compactMap { k in byKind[k.kind].map { (k, $0) } }
    }
    private var visibleKindPills: [ReferenceKindInfo] {
        guard activeKind == nil else { return [] }
        return query.isEmpty ? kinds.filter(\.available) : matchingKinds
    }

    var body: some View {
        PickerPanel(maxHeight: 320) {
            VStack(spacing: 0) {
                if let activeKind {
                    HStack(spacing: 6) {
                        Image(systemName: activeKind.symbol).font(.caption.weight(.medium))
                        Text(activeKind.localizedLabel).font(.caption.weight(.semibold))
                        Text(activeKind.scopeLabel)
                            .font(.caption2).foregroundStyle(Theme.Text.tertiary)
                            .padding(.horizontal, 5).padding(.vertical, 1)
                            .background(Theme.Surface.code, in: Capsule())
                        Spacer(minLength: 0)
                        if searching { ProgressView().controlSize(.mini) }
                        Button(action: onClearKind) {
                            Image(systemName: "xmark").font(.caption2.weight(.bold))
                                .frame(width: 24, height: 24).contentShape(Circle())
                        }
                        .buttonStyle(.pressable)
                        .accessibilityLabel("All kinds")
                    }
                    .foregroundStyle(Theme.Text.secondary)
                    .padding(.leading, 14).padding(.trailing, 6).padding(.top, 8)
                } else if !visibleKindPills.isEmpty {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 6) {
                            ForEach(visibleKindPills) { k in
                                Button {
                                    onKind(k)
                                } label: {
                                    HStack(spacing: 4) {
                                        Image(systemName: k.symbol).font(.caption2.weight(.medium))
                                        Text(k.localizedLabel).font(.caption.weight(.medium))
                                    }
                                    .foregroundStyle(Theme.Text.primary)
                                    .padding(.horizontal, 9).padding(.vertical, 5)
                                    .background(Theme.Surface.code, in: Capsule())
                                }
                                .buttonStyle(.pressable)
                            }
                        }
                        .padding(.horizontal, 12)
                        .padding(.top, 10)
                    }
                }
                PickerScroll(rows: results.count, most: 320, top: grouped ? 0 : 6) {
                    if grouped {
                        ForEach(groups, id: \.kind.kind) { g in
                            // The active kind already names itself in the panel's header.
                            if activeKind == nil {
                                PickerSectionHeader(title: g.kind.localizedLabel, detail: g.kind.scopeLabel)
                            }
                            ForEach(g.items) { c in
                                PickerRow(symbol: g.kind.symbol, title: c.title, subtitle: c.subtitle) { onPick(c) }
                            }
                        }
                    } else {
                        ForEach(results) { c in
                            PickerRow(symbol: ReferenceKindInfo.symbol(for: c.kind), title: c.title, subtitle: c.subtitle) { onPick(c) }
                        }
                    }
                    if results.isEmpty && visibleKindPills.isEmpty {
                        if searching {
                            HStack(spacing: 8) { ProgressView().controlSize(.small); Text("Searching…") }
                                .font(.caption).foregroundStyle(Theme.Text.secondary)
                                .frame(maxWidth: .infinity).padding(.vertical, 18)
                        } else {
                            PickerEmpty(text: query.isEmpty ? String(localized: "Type to search, or pick a kind") : String(localized: "Nothing matches “\(query)”"))
                        }
                    }
                }
            }
        }
    }
}

// MARK: - Compaction status

struct CompactionStrip: View {
    let state: ThreadModel.Compaction

    private var symbol: String {
        switch state {
        case .running: "rectangle.compress.vertical"
        case .done: "checkmark"
        case .nothing: "minus"
        case .failed: "exclamationmark.triangle"
        }
    }
    private var text: String {
        switch state {
        case .running: String(localized: "Compacting the conversation…")
        case .done(let saved): saved > 0 ? String(localized: "Compacted, about \(saved.formatted()) tokens saved") : String(localized: "Compacted")
        case .nothing: String(localized: "Nothing to compact yet")
        case .failed(let why): why
        }
    }

    var body: some View {
        HStack(spacing: 8) {
            if case .running = state {
                ProgressView().controlSize(.small)
            } else {
                Image(systemName: symbol).font(.caption.weight(.semibold))
                    .foregroundStyle({ if case .failed = state { Theme.Text.destructive } else { Theme.accent } }())
            }
            Text(text).font(.caption).foregroundStyle(Theme.Text.secondary).lineLimit(1)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(Theme.Surface.code, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .padding(.horizontal, Theme.Spacing.gutter)
        .padding(.top, 6)
    }
}

struct PluginStrip: View {
    let state: ThreadModel.PluginNotice

    private var failed: Bool { if case .failed = state { true } else { false } }
    private var text: String {
        switch state {
        case .running(let name): String(localized: "Running \(name) on your computer…")
        case .done(let name): String(localized: "Ran \(name) on your computer")
        case .failed(let why): why
        }
    }

    var body: some View {
        HStack(spacing: 8) {
            if case .running = state {
                ProgressView().controlSize(.small)
            } else {
                Image(systemName: failed ? "exclamationmark.triangle" : "checkmark").font(.caption.weight(.semibold))
                    .foregroundStyle(failed ? Theme.Text.destructive : Theme.accent)
            }
            Text(text).font(.caption).foregroundStyle(Theme.Text.secondary).lineLimit(failed ? 3 : 1)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(Theme.Surface.code, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .padding(.horizontal, Theme.Spacing.gutter)
        .padding(.top, 6)
    }
}

struct DedupeStrip: View {
    let state: ThreadModel.DedupeNotice

    private var symbol: String {
        switch state {
        case .running: "sparkles.rectangle.stack"
        case .removed: "checkmark"
        case .none: "minus"
        case .failed: "exclamationmark.triangle"
        }
    }
    private var text: String {
        switch state {
        case .running: String(localized: "Removing duplicate replies…")
        case .removed(let count):
            count == 1
                ? String(localized: "Removed 1 duplicate reply")
                : String(localized: "Removed \(count) duplicate replies")
        case .none: String(localized: "No duplicate replies found")
        case .failed(let why): why
        }
    }

    var body: some View {
        HStack(spacing: 8) {
            if case .running = state {
                ProgressView().controlSize(.small)
            } else {
                Image(systemName: symbol).font(.caption.weight(.semibold))
                    .foregroundStyle({ if case .failed = state { Theme.Text.destructive } else { Theme.accent } }())
            }
            Text(text).font(.caption).foregroundStyle(Theme.Text.secondary).lineLimit(1)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(Theme.Surface.code, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .padding(.horizontal, Theme.Spacing.gutter)
        .padding(.top, 6)
    }
}
