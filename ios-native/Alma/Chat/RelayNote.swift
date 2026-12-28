import SwiftUI

/// Alma writes to a lead's chat when its threads stop (`<lead-report>`) and
/// to a commander's as its operation goes (`<legion-op>`). The agent must get
/// those as a message, and its transcript has them as one the user sent; but
/// the user never typed them, so they are no bubble of theirs. Each is a
/// quiet chip in the middle, named for what it brings, with the threads'
/// last words under it (X: KoKoQwQ46). The computer's twin is relay_note.go.
struct RelayNote: Equatable, Sendable {
    /// One thread in a lead's report.
    struct Thread: Equatable, Sendable {
        let number: String
        let title: String
        let state: LeadState
        /// Its last reply, what it asks, its pull request.
        var body: String = ""
    }

    /// From an operation; otherwise a lead's report.
    var fromOperation = false
    /// The operation's opening brief.
    var isBrief = false
    var threads: [Thread] = []
    /// An operation's words, or a report worded another way.
    var body = ""

    private static let reportOpen = "<lead-report>"
    private static let reportClose = "</lead-report>"
    private static let opOpen = "<legion-op "
    private static let opClose = "</legion-op>"
    private static let briefStart = "You command the squad "

    private static let head = regex(#"^#(\d+) "(.*)" \([^()]*(?:\([^()]*\)[^()]*)*\) (is starting|is working|needs the user \(a permission prompt or a question\)|finished|stopped with an error|stopped|was stopped|is gone \(its chat was closed\))\.$"#)
    private static let count = regex(#"^<lead-report> (?:A thread|(\d+) threads) of yours stopped\."#)
    private static let pull = regex(#"^PR #\d+ (?:merged|closed|draft|open)[^(]*\(https?://"#)
    private static let op = regex(#"^<legion-op id="[^"]*">\n?"#)

    private static func regex(_ pattern: String) -> NSRegularExpression {
        // swiftlint:disable:next force_try
        try! NSRegularExpression(pattern: pattern)
    }

    /// The groups of a match, nil where one took no part.
    private static func groups(_ re: NSRegularExpression, _ s: String) -> [String?]? {
        let ns = s as NSString
        guard let m = re.firstMatch(in: s, range: NSRange(location: 0, length: ns.length)) else { return nil }
        return (0..<m.numberOfRanges).map { i in
            let r = m.range(at: i)
            return r.location == NSNotFound ? nil : ns.substring(with: r)
        }
    }

    private static func state(_ words: String) -> LeadState {
        switch words {
        case "is starting": .starting
        case "is working": .working
        case "finished": .done
        case "stopped": .idle
        case "stopped with an error": .error
        case "was stopped": .stopped
        case "is gone (its chat was closed)": .missing
        default: .needsYou
        }
    }

    private final class Kept { let note: RelayNote?; init(_ note: RelayNote?) { self.note = note } }
    // NSCache is safe to use from any thread.
    private nonisolated(unsafe) static let kept: NSCache<NSString, Kept> = {
        let c = NSCache<NSString, Kept>()
        c.countLimit = 256
        return c
    }()

    /// Whether a text could be a note at all: every message is asked.
    private static func starts(_ text: String) -> Bool {
        guard let i = text.firstIndex(where: { !$0.isWhitespace }), text[i] == "<" else { return false }
        return text[i...].hasPrefix(reportOpen) || text[i...].hasPrefix(opOpen)
    }

    /// The note a message is, nil for one the user wrote. The whole message
    /// must be Alma's: words before or after it are the user's.
    static func of(_ text: String) -> RelayNote? {
        guard starts(text) else { return nil }
        let t = text.trimmingCharacters(in: .whitespacesAndNewlines)
        if let hit = kept.object(forKey: t as NSString) { return hit.note }
        let note = t.hasPrefix(opOpen) ? operation(t) : report(t)
        kept.setObject(Kept(note), forKey: t as NSString)
        return note
    }

    private static func report(_ t: String) -> RelayNote? {
        guard t.hasSuffix(reportClose) else { return nil }
        let inner = t.dropFirst(reportOpen.count).dropLast(reportClose.count).trimmingCharacters(in: .whitespacesAndNewlines)
        let lines = inner.components(separatedBy: "\n")
        var note = RelayNote()
        var body: [String] = []
        func flush() {
            if !note.threads.isEmpty { note.threads[note.threads.count - 1].body = said(body) }
            body = []
        }
        // The last two lines are the count still at work and what the lead
        // is to do next: words for the lead.
        var end = lines.count
        for i in stride(from: end - 1, through: max(1, end - 3), by: -1) where i < lines.count {
            if lines[i] == "No other thread is working." || lines[i].hasSuffix(" still working.") {
                end = i
                break
            }
        }
        if end > 1 {
            for i in 1..<end {
                if lines[i - 1].isEmpty, let g = groups(head, lines[i]) {
                    flush()
                    note.threads.append(Thread(number: g[1] ?? "", title: g[2] ?? "", state: state(g[3] ?? "")))
                    continue
                }
                body.append(lines[i])
            }
        }
        flush()
        // Another version's wording: what it says, whole.
        if note.threads.isEmpty { note.body = inner }
        return note
    }

    /// A thread's part of a report without the labels it carries for the lead.
    private static func said(_ lines: [String]) -> String {
        lines.compactMap { l in
            switch l {
            case "Its last reply:": nil
            case "It asks the user:": ""
            // Alma's own line on the pull request, not a part of a list
            // that ends the reply.
            default: groups(pull, l) == nil ? l : "\n" + l
            }
        }
        .joined(separator: "\n")
        .trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// One or more operation messages sent together.
    private static func operation(_ text: String) -> RelayNote? {
        var t = text
        var parts: [String] = []
        while !t.isEmpty {
            guard let open = groups(op, t)?.first ?? nil else { return nil }
            let rest = t.dropFirst(open.count)
            guard let close = rest.range(of: opClose) else { return nil }
            let part = rest[..<close.lowerBound].trimmingCharacters(in: .whitespacesAndNewlines)
            if !part.isEmpty { parts.append(part) }
            t = rest[close.upperBound...].trimmingCharacters(in: .whitespacesAndNewlines)
        }
        let body = parts.joined(separator: "\n\n")
        return RelayNote(fromOperation: true, isBrief: body.hasPrefix(briefStart), body: body)
    }

    /// What the chip says.
    var title: String {
        if isBrief { return String(localized: "relay.brief", defaultValue: "Operation brief") }
        if fromOperation { return String(localized: "relay.update", defaultValue: "Operation update") }
        if threads.count == 1 { return "\(threads[0].title) · \(Lead.stateLabel(threads[0].state))" }
        if threads.count > 1 { return String(localized: "relay.threads", defaultValue: "\(threads.count) threads reported") }
        return String(localized: "relay.report", defaultValue: "Thread report")
    }

    /// A sent message as a list names it: a note by its title.
    static func shown(_ text: String) -> String {
        guard starts(text) else { return text }
        return of(text)?.title ?? cut(text)?.title ?? text
    }

    /// A note whose end is missing, as far as its title goes: the computer
    /// lists the messages of a chat's rail by their first 400 characters.
    private static func cut(_ text: String) -> RelayNote? {
        let t = text.trimmingCharacters(in: .whitespacesAndNewlines)
        if let open = groups(op, t)?.first ?? nil {
            guard !t.contains(opClose) else { return nil }
            let words = t.dropFirst(open.count).trimmingCharacters(in: .whitespacesAndNewlines)
            return RelayNote(fromOperation: true, isBrief: words.hasPrefix(briefStart))
        }
        guard let g = groups(count, t), !t.contains(reportClose) else { return nil }
        var note = RelayNote()
        if let n = g[1].flatMap({ Int($0) }) {
            note.threads = (0..<min(n, 999)).map { Thread(number: "\($0 + 1)", title: "", state: .idle) }
        } else {
            let lines = t.components(separatedBy: "\n")
            if lines.count > 2, let h = groups(head, lines[2]) {
                note.threads = [Thread(number: h[1] ?? "", title: h[2] ?? "", state: state(h[3] ?? ""))]
            }
        }
        return note
    }

    /// The note an Alma chat's message is, nil for one with anything of the
    /// user's own (a file, a voice note, more words).
    static func of(_ message: ChatMessage) -> RelayNote? {
        guard message.role == .user, starts(message.plainText), message.metadata.voice == nil,
              !message.parts.contains(where: { $0.kind == .file }),
              message.parts.count(where: { $0.kind == .text && !($0.text ?? "").allSatisfy(\.isWhitespace) }) == 1
        else { return nil }
        return of(message.plainText)
    }
}

/// The chip, centred in the column, and its card on a tap.
struct RelayNoteRow: View {
    let note: RelayNote
    @KeptFold("relay") private var open = false

    var body: some View {
        VStack(spacing: 8) {
            Button {
                Haptics.selection()
                withAnimation(.timingCurve(0.23, 1, 0.32, 1, duration: 0.2)) { open.toggle() }
            } label: {
                HStack(spacing: 6) {
                    Image(systemName: note.fromOperation ? "flag" : "point.3.connected.trianglepath.dotted")
                        .font(.caption.weight(.medium))
                    Text(verbatim: note.title)
                        .font(.caption.weight(.semibold))
                    Image(systemName: "chevron.down")
                        .font(.caption2.weight(.semibold))
                        .rotationEffect(.degrees(open ? 180 : 0))
                        .foregroundStyle(Theme.Text.tertiary)
                }
                .foregroundStyle(Theme.Text.secondary)
                .lineLimit(1)
                .padding(.horizontal, 12)
                .padding(.vertical, 6)
                .background(Theme.Surface.code, in: Capsule())
                .contentShape(Capsule())
            }
            .buttonStyle(.plain)
            .zIndex(1)
            .accessibilityIdentifier("relay-note")
            .accessibilityValue(open ? Text("Shown") : Text("Hidden"))
            if open {
                card.transition(.opacity)
            }
        }
        .frame(maxWidth: .infinity)
    }

    private var card: some View {
        VStack(alignment: .leading, spacing: 16) {
            if note.threads.isEmpty {
                MarkdownText(text: note.body)
            }
            ForEach(note.threads.indices, id: \.self) { i in
                let t = note.threads[i]
                VStack(alignment: .leading, spacing: 6) {
                    HStack(alignment: .firstTextBaseline, spacing: 10) {
                        Text(verbatim: t.title)
                            .font(.subheadline.weight(.semibold))
                            .foregroundStyle(Theme.Text.primary)
                            .frame(maxWidth: .infinity, alignment: .leading)
                        Text(verbatim: Lead.stateLabel(t.state))
                            .font(.caption)
                            .foregroundStyle(Theme.Text.tertiary)
                            .fixedSize()
                    }
                    if !t.body.isEmpty { MarkdownText(text: t.body) }
                }
            }
        }
        .foregroundStyle(Theme.Text.secondary)
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 14)
        .padding(.vertical, 12)
        .background(Theme.Surface.code.opacity(0.5), in: RoundedRectangle(cornerRadius: 14, style: .continuous))
    }
}
