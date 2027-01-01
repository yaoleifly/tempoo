// The permission mode of one of Alma's own chats (server-go
// internal/toolapproval/mode.go): what its tools do before they run. The
// desktop keeps the same three in More (composer_perm.go); an agent's chat
// has its own (AgentPaneView.permissionItems).

import SwiftUI

enum ToolMode: String, CaseIterable, Identifiable, Sendable {
    case ask, auto, bypass

    var id: String { rawValue }
    var label: String {
        switch self {
        case .ask: String(localized: "Ask every time")
        case .auto: String(localized: "Auto mode")
        case .bypass: String(localized: "Full access")
        }
    }
    var detail: String {
        switch self {
        case .ask: String(localized: "Tools ask before they run")
        case .auto: String(localized: "Only dangerous commands ask")
        case .bypass: String(localized: "Nothing asks in this chat")
        }
    }
    var symbol: String { PermissionMark.symbol(for: rawValue) }
}

@MainActor @Observable
final class ToolModes {
    struct Chat: Equatable, Sendable {
        var mode: ToolMode
        /// Whether a tool here would ask at all: not with "Auto-approve all
        /// tool requests" on, in a trusted project or a routine's chat.
        var asks: Bool
    }

    /// By chat, `newChat` for one with no row yet. None: not asked about yet,
    /// or a server older than the modes.
    private(set) var chats: [String: Chat] = [:]
    /// The computer's "Default permission mode", which every chat nobody
    /// picked a mode for follows. nil: not asked yet, or a server without it.
    private(set) var base: ToolMode?
    /// "Auto-approve all tool requests" is on over there: no chat asks,
    /// whatever its mode.
    private(set) var everything = false
    /// Goes up with each connection: what is on screen asks again.
    private(set) var connects = 0
    static let newChat = ""

    /// The default as Settings shows it; nil where there is none to pick.
    var shownDefault: ToolMode? {
        guard let base else { return nil }
        if everything { return .bypass }
        return chats[Self.newChat]?.asks == true ? base : nil
    }

    /// Changes heard or made, by chat: an answer asked for before one is old.
    @ObservationIgnored private var changes: [String: Int] = [:]
    @ObservationIgnored private var sending: [String: Int] = [:]
    @ObservationIgnored private var baseChanges = 0
    @ObservationIgnored private var baseSending = 0
    /// Another computer's chats after each `clear`.
    @ObservationIgnored private var epoch = 0

    func connected() { connects &+= 1 }

    func clear() {
        epoch &+= 1
        chats = [:]
        sending = [:]
        base = nil
        everything = false
        baseSending = 0
    }

    /// A new chat got its row: shown as before until it is asked about.
    func created(_ id: String) {
        if chats[id] == nil, let new = chats[Self.newChat] { chats[id] = new }
    }

    /// A chat's mode changed on the server: here, on the desktop, or by
    /// "Allow in This Chat".
    func heard(_ id: String, _ mode: ToolMode) {
        changes[id, default: 0] &+= 1
        if sending[id] == nil { put(id) { $0.mode = mode } }
    }

    /// The default changed on the computer: any chat may follow it, so what
    /// is on screen asks again.
    func heardDefault(_ mode: ToolMode) {
        baseChanges &+= 1
        if baseSending == 0 { adoptBase(mode) }
        connected()
    }

    /// A chat with no row yet has no mode of its own.
    private func adoptBase(_ mode: ToolMode) {
        if base != mode { base = mode }
        put(Self.newChat) { $0.mode = mode }
    }

    private func approveAll(_ on: Bool) {
        everything = on
        put(Self.newChat) { $0.asks = !on }
    }

    private func put(_ id: String, _ change: (inout Chat) -> Void) {
        guard var c = chats[id] else { return }
        change(&c)
        if chats[id] != c { chats[id] = c }
    }

    func refresh(_ id: String, api: AlmaAPI) async {
        let at = epoch
        for _ in 0..<3 {
            let seen = changes[id, default: 0], seenBase = baseChanges
            guard let answer = try? await api.toolMode(of: id), at == epoch else { return }
            // Set or heard meanwhile: the answer may be from before it.
            if changes[id, default: 0] != seen || sending[id] != nil || baseChanges != seenBase || baseSending > 0 { continue }
            if base != answer.base { base = answer.base }
            if everything != answer.everything { everything = answer.everything }
            if chats[id] != answer.chat { chats[id] = answer.chat }
            return
        }
    }

    /// Shown at once, and put back when the server didn't take it.
    func set(_ id: String, _ mode: ToolMode, api: AlmaAPI) async throws {
        let before = chats[id], at = epoch
        chats[id] = Chat(mode: mode, asks: before?.asks ?? true)
        changes[id, default: 0] &+= 1
        let turn = changes[id, default: 0]
        sending[id] = turn
        defer {
            changes[id, default: 0] &+= 1
            if at == epoch, sending[id] == turn { sending[id] = nil }
        }
        do {
            try await api.setToolMode(id, mode)
        } catch {
            if at == epoch, sending[id] == turn { chats[id] = before }
            throw error
        }
    }

    /// As `set`, for every chat with no mode of its own. "Auto-approve all"
    /// goes off with it: left on, it would outrank the mode just picked.
    func setDefault(_ mode: ToolMode, api: AlmaAPI) async throws {
        let before = base, at = epoch, all = everything
        baseChanges &+= 1
        baseSending += 1
        let turn = baseChanges
        adoptBase(mode)
        if all { approveAll(false) }
        defer {
            if at == epoch {
                baseChanges &+= 1
                baseSending -= 1
                // The chats that follow it are the computer's to say.
                connected()
            }
        }
        do {
            try await api.setDefaultToolMode(mode, approveAllOff: all)
        } catch {
            if at == epoch, baseChanges == turn, let before {
                adoptBase(before)
                if all { approveAll(true) }
            }
            throw error
        }
    }

    #if DEBUG
    func devSeed(_ id: String, _ chat: Chat?) { chats[id] = chat }
    func devSeed(base: ToolMode?) { self.base = base }
    #endif
}

extension AlmaAPI {
    struct ToolModeAnswer: Sendable { var chat: ToolModes.Chat?; var base: ToolMode?; var everything = false }

    /// The chat's mode; no `chat` from a server that has none. `newChat`
    /// asks for a chat not made yet.
    func toolMode(of threadId: String) async throws -> ToolModeAnswer {
        let path = "/api/handoff/tool-approvals/grants"
        let r = try check(await backend.get(threadId.isEmpty ? path : path + Self.query([("threadId", threadId)])))
        guard let modes = r.json?["modes"]?.object else { return ToolModeAnswer() }
        let base = r.json?["defaultMode"]?.string.flatMap(ToolMode.init)
        return ToolModeAnswer(chat: .init(mode: modes[threadId]?.string.flatMap(ToolMode.init) ?? base ?? .ask,
                                          asks: r.json?["asks"]?.bool ?? false), base: base,
                              everything: r.json?["autoApprove"]?.bool ?? false)
    }

    func setDefaultToolMode(_ mode: ToolMode, approveAllOff: Bool = false) async throws {
        var security: [String: JSONValue] = ["defaultToolMode": .string(mode.rawValue)]
        if approveAllOff { security["autoApproveToolRequests"] = .bool(false) }
        _ = try check(await backend.put("/api/settings", json: .object(["security": .object(security)])))
    }

    func setToolMode(_ threadId: String, _ mode: ToolMode) async throws {
        _ = try check(await backend.put("/api/handoff/tool-approvals/grants",
                                        json: ["threadId": .string(threadId), "mode": .string(mode.rawValue)]))
    }
}

extension AppModel {
    func refreshToolMode(_ id: String) async {
        guard let api else { return }
        await toolModes.refresh(id, api: api)
    }
}

/// Asks for the shown chat's mode, and again when the link comes back.
struct ToolModeRefresh: ViewModifier {
    @AppEnvironment private var app
    /// nil: a chat with none to pick.
    let id: String?

    private struct Ask: Equatable { var id: String?; var online: Bool; var connects: Int }

    func body(content: Content) -> some View {
        content.task(id: Ask(id: id, online: app.status.isOnline, connects: app.toolModes.connects)) {
            guard let id, app.status.isOnline else { return }
            await app.refreshToolMode(id)
        }
    }
}

/// Settings: what a chat does until a mode is picked in it. Not there while
/// nothing asks anyway, or on a computer without the setting.
struct DefaultToolModeRow: View {
    @AppEnvironment private var app

    var body: some View {
        if let mode = app.toolModes.shownDefault {
            Picker("Default permission mode", selection: Binding(get: { mode }, set: pick)) {
                ForEach(ToolMode.allCases) { Text($0.label).tag($0) }
            }
            .accessibilityIdentifier("settings.defaultPermissionMode")
        }
    }

    private func pick(_ mode: ToolMode) {
        Haptics.selection()
        guard mode != app.toolModes.shownDefault, let api = app.api else { return }
        Task { [app] in
            do { try await app.toolModes.setDefault(mode, api: api) } catch {
                Log.app.error("default permission mode failed: \(error.localizedDescription)")
            }
        }
    }
}

/// The composer's shield, there only while the chat doesn't ask every time:
/// what it may do shows without opening More, and a tap changes it.
struct ComposerPermissionButton: View {
    let mode: ToolMode
    let items: () -> [AttachMenuItem]
    @Binding var open: Bool
    @State private var pressed = false

    var body: some View {
        ToolFace { PermissionMark(mode: mode.rawValue, size: 14) }
            .opacity(pressed ? 0.7 : 1)
            .accessibilityHidden(true)
            .overlay {
                AttachMenuButton(label: String(localized: "Permission mode") + ", " + mode.label, identifier: "composerPermission",
                                 items: items, open: $open, pressed: $pressed)
            }
    }

    static func rows(_ mode: ToolMode, pick: @escaping (ToolMode) -> Void) -> [AttachMenuItem] {
        ToolMode.allCases.map { m in
            AttachMenuItem(title: m.label, image: m.symbol, subtitle: m.detail, checked: m == mode) { pick(m) }
        }
    }
}
