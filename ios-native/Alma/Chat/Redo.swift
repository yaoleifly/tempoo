import Foundation

/// A retry or an edit under way in a chat. From the press on, the reply being
/// replaced (and all that followed it) is off the screen and "Thinking…"
/// stands in for it: it used to stay until the new one was written, seconds
/// later (postmortem/803). `ThreadModel.messages` still holds it, so a press
/// that fails brings it back. Same rules as the desktop's y2_retry.go and
/// Android's Redo.kt.
struct Redo: Equatable {
    /// The message being replaced.
    let id: String
    /// An edit: the message itself stays, what follows it goes.
    let after: Bool
    /// What the press took off the screen; nil until the list holds `id`.
    /// Whatever comes later is shown, wherever it lands: hiding by position
    /// would hide the new reply too when its row comes without its slot.
    private(set) var hides: Set<String>?

    init(_ id: String, after: Bool = false, in messages: [ChatMessage]) {
        self.id = id
        self.after = after
        hold(messages)
    }

    mutating func hold(_ messages: [ChatMessage]) {
        guard hides == nil, let i = messages.firstIndex(where: { $0.id == id }) else { return }
        hides = Set(messages[(after ? i + 1 : i)...].map(\.id))
    }

    func shown(_ messages: [ChatMessage]) -> [ChatMessage] {
        guard let hides, !hides.isEmpty else { return messages }
        return messages.filter { !hides.contains($0.id) }
    }

    /// The message a turn in `thread` replaces, by the server's
    /// `generating_snapshot`: a retry pressed on another device, or before
    /// this page was open.
    static func replaced(in thread: String, snapshot: JSONValue) -> String? {
        snapshot["replacing"]?[thread]?.string.flatMap { $0.isEmpty ? nil : $0 }
    }
}
