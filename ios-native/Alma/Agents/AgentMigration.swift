import SwiftUI

/// Where moving chats between the herdr TUI and Herdr Core stands on a
/// computer (server-go/internal/herdr/migration.go;
/// desktop-native/internal/herdr/migrate.go).
/// The computer's Alma does the moving and says how it goes on /ws/herdr:
/// {"type":"migrate"} for where it stands, {"type":"moved"} for each chat
/// that moved, with its old ids and new ones.
struct HerdrMigration: Equatable {
    /// A chat that stayed where it was, and why: "busy", "running",
    /// "unsupported", "account" or "failed".
    struct Skipped: Equatable, Identifiable {
        var paneID: String
        var title: String
        var reason: String
        var id: String { paneID }

        init?(_ j: JSONValue) {
            guard let pane = j["pane_id"]?.string else { return nil }
            paneID = pane
            title = j["title"]?.string ?? ""
            reason = j["reason"]?.string ?? "failed"
        }
    }

    /// A move of everything back into the herdr TUI.
    struct Back: Equatable {
        var running = false
        var total = 0
        var done = 0
        var moved = 0
        var current = ""
        var skipped: [Skipped] = []
        var error = ""
        var finished = false
    }

    /// How many chats the herdr TUI holds.
    var legacy = 0
    /// "running", or Herdr Core's setup phase.
    var core = ""
    /// A move ran or runs since the computer's Alma started.
    var started = false
    var running = false
    var total = 0
    var done = 0
    var moved = 0
    var current = ""
    var skipped: [Skipped] = []
    var error = ""
    var finished = false
    /// The user asked: the computer moves each chat once it settles.
    var auto = false
    /// Chats that won't move by themselves.
    var stuck: [Skipped] = []
    /// How many Herdr Core chats can go back into the herdr TUI; 0 while the
    /// TUI is closed, and from an Alma that can't move them all.
    var onCore = 0
    /// The user keeps chats in the herdr TUI, so nothing offers to move them.
    var stay = false
    /// The last move back; nil when none ran since the computer's Alma started.
    var back: Back?

    init() {}

    init(_ j: JSONValue) {
        legacy = j["legacy"]?.int ?? 0
        core = j["core"]?.string ?? ""
        auto = j["auto"]?.bool ?? false
        stuck = j["stuck"]?.array?.compactMap(Skipped.init) ?? []
        if let st = j["state"], case .object = st {
            started = true
            running = st["running"]?.bool ?? false
            total = st["total"]?.int ?? 0
            done = st["done"]?.int ?? 0
            moved = st["moved"]?.int ?? 0
            current = st["current"]?.string ?? ""
            error = st["error"]?.string ?? ""
            finished = st["finished_at"]?.double != nil
            skipped = st["skipped"]?.array?.compactMap(Skipped.init) ?? []
        }
        onCore = j["on_core"]?.int ?? 0
        stay = j["stay"]?.bool ?? false
        if let b = j["back"], case .object = b {
            back = Back(running: b["running"]?.bool ?? false, total: b["total"]?.int ?? 0,
                        done: b["done"]?.int ?? 0, moved: b["moved"]?.int ?? 0,
                        current: b["current"]?.string ?? "",
                        skipped: b["skipped"]?.array?.compactMap(Skipped.init) ?? [],
                        error: b["error"]?.string ?? "", finished: b["finished_at"]?.double != nil)
        }
    }

    /// Chats are on their way, either way.
    var busy: Bool { running || back?.running == true }

    /// There are chats that can go back into the herdr TUI.
    var canReturn: Bool { !busy && onCore > 0 }

    /// Herdr Core can run on the computer.
    var coreUsable: Bool { !core.isEmpty && core != "unsupported" }

    /// There is something to move and Herdr Core can run there.
    var canStart: Bool { !busy && legacy > 0 && coreUsable }

    /// How many chats will still move by themselves.
    var waiting: Int { auto ? max(legacy - stuck.count, 0) : 0 }

    /// Every chat made it.
    var allMoved: Bool { started && finished && error.isEmpty && legacy == 0 }

    /// Whether the note shows.
    func shown(closed: Bool) -> Bool {
        guard !closed, coreUsable else { return false }
        return busy || (legacy > 0 && !stay) || (started && finished) || back?.finished == true
    }

    /// The chats still left over: those that won't move by themselves once
    /// asked, else those the last move left.
    var left: [Skipped] { back.map(\.skipped) ?? (auto ? stuck : skipped) }

    var title: String {
        if let back {
            if back.running { return String(localized: "Moving to the herdr TUI… \(back.done)/\(back.total)") }
            if !back.error.isEmpty { return String(localized: "Couldn't move to the herdr TUI") }
            return String(localized: "Moved \(back.moved) to the herdr TUI")
        }
        if running { return String(localized: "Moving to Herdr Core… \(done)/\(total)") }
        if started && finished && !error.isEmpty { return String(localized: "Couldn't move to Herdr Core") }
        if allMoved { return String(localized: "Every chat is on Herdr Core") }
        if waiting > 0 { return String(localized: "\(waiting) chats will move to Herdr Core") }
        if auto { return String(localized: "\(left.count) chats can't move to Herdr Core") }
        if started && finished { return String(localized: "Moved \(moved) to Herdr Core") }
        return legacy == 1 ? String(localized: "1 chat is in the herdr TUI") : String(localized: "\(legacy) chats are in the herdr TUI")
    }

    var detail: String? {
        if let back {
            if back.running { return back.current.isEmpty ? nil : back.current }
            if !back.error.isEmpty { return back.error }
            return back.skipped.isEmpty ? nil : String(localized: "\(back.skipped.count) stayed on Herdr Core:")
        }
        if running { return current.isEmpty ? nil : current }
        if started && finished && !error.isEmpty { return error }
        if allMoved { return nil }
        if waiting > 0 { return String(localized: "Each moves once it has been idle for a few minutes.") }
        if auto { return nil }
        if started && finished && !skipped.isEmpty { return String(localized: "\(skipped.count) stayed; they can move once they're idle:") }
        if !started { return String(localized: "Herdr Core fits each terminal to the window, and each chat reopens with its conversation. Moved chats leave the herdr TUI: in a terminal, run hc to attach to them.") }
        return nil
    }

    /// The chats that stayed, listed under the title.
    var showsLeft: Bool {
        if let back { return back.finished && !left.isEmpty }
        return !running && !allMoved && (finished || auto) && !left.isEmpty
    }

    /// Where a move takes every chat.
    enum Way: String, Identifiable {
        case core, tui
        var id: String { rawValue }
    }

    /// The note's button: what it says, where it moves chats, and whether it
    /// asks first. A tap used to move every chat at once, and the user found
    /// their herdr TUI empty (X: @darkodeve).
    var button: (label: String, way: Way, asks: Bool)? {
        if back != nil {
            return canReturn ? (String(localized: "Move the rest"), .tui, false) : nil
        }
        if !auto, canStart {
            return started ? (String(localized: "Move the rest"), .core, false) : (String(localized: "Move to Herdr Core…"), .core, true)
        }
        if canReturn, started || auto { return (String(localized: "Move back…"), .tui, true) }
        return nil
    }

    /// What the question before a move of everything says.
    func question(_ way: Way) -> (title: String, why: String) {
        switch way {
        case .core:
            (legacy == 1 ? String(localized: "Move 1 chat to Herdr Core?") : String(localized: "Move \(legacy) chats to Herdr Core?"),
             String(localized: "They leave the herdr TUI, and each reopens on Herdr Core with its conversation. In a terminal, run hc to attach to them. You can move them back at any time."))
        case .tui:
            (onCore == 1 ? String(localized: "Move 1 chat to the herdr TUI?") : String(localized: "Move \(onCore) chats to the herdr TUI?"),
             String(localized: "Each reopens there with its conversation. Those at work stay on Herdr Core, and split panes come back as separate tabs."))
        }
    }

    static func why(_ reason: String) -> String {
        switch reason {
        case "busy": String(localized: "at work")
        case "running": String(localized: "running a program")
        case "unsupported": String(localized: "can't reopen its session")
        case "account": String(localized: "on another account")
        default: String(localized: "didn't move")
        }
    }
}

/// A chat that moved: its old ids and its new ones.
struct HerdrMoved: Equatable {
    var fromPane, fromTab, fromWorkspace: String
    var toPane, toTab, toWorkspace: String

    init?(_ j: JSONValue) {
        guard let o = j["moved"], let from = o["from_pane"]?.string, let to = o["to_pane"]?.string,
              !from.isEmpty, !to.isEmpty else { return nil }
        fromPane = from
        toPane = to
        fromTab = o["from_tab"]?.string ?? ""
        fromWorkspace = o["from_workspace"]?.string ?? ""
        toTab = o["to_tab"]?.string ?? ""
        toWorkspace = o["to_workspace"]?.string ?? ""
    }
}

extension AgentsModel {
    /// The pane a chat moved to, or nil; a chat moved twice ends where it ended.
    func movedTo(_ pane: String) -> String? {
        var seen = Set<String>()
        var to = moves[pane]
        while let t = to, let next = moves[t], seen.insert(t).inserted { to = next }
        return to
    }

    /// Has the computer's Alma move every chat, into Herdr Core (installing or
    /// starting it first) or back into the herdr TUI, where they then stay.
    /// /ws/herdr says how it goes.
    func moveAll(_ way: HerdrMigration.Way) async {
        var m = migration ?? HerdrMigration()
        switch way {
        case .core:
            m.started = true
            m.running = true
            m.done = 0
            m.moved = 0
            m.total = m.legacy
            m.skipped = []
            m.error = ""
            m.finished = false
            m.stay = false
            m.back = nil
        case .tui:
            m.started = false
            m.finished = false
            m.auto = false
            m.stuck = []
            m.stay = true
            m.back = .init(running: true, total: m.onCore)
        }
        migration = m
        var message: String
        do {
            let r = switch way {
            case .core: try await backend.post("/api/herdr/migrate", json: .object([:]))
            case .tui: try await backend.post("/api/herdr/move-to-tui", json: ["all": true])
            }
            if r.isOK {
                if let j = r.json, j["type"]?.string == "migrate" { migration = HerdrMigration(j) }
                return
            }
            message = r.json?["error"]?["message"]?.string ?? String(localized: "The computer answered with HTTP \(r.status).")
        } catch {
            message = error.localizedDescription
        }
        switch way {
        case .core:
            m.running = false
            m.error = message
            m.finished = true
        case .tui:
            m.back?.running = false
            m.back?.error = message
            m.back?.finished = true
        }
        migration = m
    }
}

/// A move of every chat of a computer, waiting for a yes. It keeps its
/// words: while the dialog leaves, the counts already change.
struct MoveAllAsk: Identifiable {
    /// The pairing's id.
    let member: String
    let model: AgentsModel
    let way: HerdrMigration.Way
    let title: String
    let why: String
    var id: String { "\(member) \(way.rawValue)" }

    /// `named`: the list holds several computers, so the title says which.
    @MainActor
    init(_ m: AgentFleet.Member, way: HerdrMigration.Way, named: Bool) {
        let q = (m.model.migration ?? HerdrMigration()).question(way)
        member = m.id
        model = m.model
        self.way = way
        title = named ? "\(m.title)\n\(q.title)" : q.title
        why = q.why
    }
}

/// Asks before every chat of a computer moves.
struct MoveAllDialog: ViewModifier {
    @Binding var ask: MoveAllAsk?
    let move: (MoveAllAsk) -> Void

    func body(content: Content) -> some View {
        content.alert(Text(verbatim: ask?.title ?? ""), isPresented: Binding { ask != nil } set: { if !$0 { ask = nil } }, presenting: ask) { a in
            Button("Cancel", role: .cancel) {}
            Button("Move") { move(a) }
        } message: { a in
            Text(verbatim: a.why)
        }
    }
}
