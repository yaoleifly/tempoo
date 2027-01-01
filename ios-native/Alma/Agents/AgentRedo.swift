import Foundation

/// A message sent to the agent again (Retry) or changed (Edit) takes the
/// place of itself and of all that came after it. The computer has to take
/// the conversation back first, which can be two minutes when the agent has
/// to be stopped and opened again; the old reply stayed on screen all that
/// time, and then everything changed at once (postmortem/803). So the chat
/// takes it away at the press and shows the message as sent. What was read
/// of the transcript isn't touched: when the computer refuses, all of it is
/// on screen again. As the desktop's herdr/chat_redo.go.
struct AgentRedo: Equatable {
    /// The message; it and what follows are away.
    let id: String
    /// What it shows as meanwhile, among the sent ones.
    let pending: String
    /// Those on their way before it: they go with the rest.
    let before: Set<String>
    /// When the turn it ends was asked for, for when it doesn't.
    let asked: Date?
    /// The last row there was when the computer had taken the conversation
    /// back: what comes after it is new, and shows. Nil until then.
    private(set) var last: String?

    init(_ id: String, pending: String, before: Set<String>, asked: Date?) {
        self.id = id
        self.pending = pending
        self.before = before
        self.asked = asked
    }

    /// The computer hasn't gone back yet: the same words in the transcript
    /// are the old message's, and a refusal puts everything back.
    var waits: Bool { last == nil }

    /// The computer took the conversation back; `last` was its end.
    mutating func went(back last: String) { self.last = last }

    /// The rows that are away. Nil: none are.
    func away(_ index: [String: Int], count: Int) -> Range<Int>? {
        guard let last else {
            guard let from = index[id], from < count else { return nil }
            return from..<count
        }
        guard let to = index[last], to < count else { return nil }
        // Only the end of the old transcript was read: all of it follows
        // the message.
        let from = index[id] ?? 0
        return from <= to ? from..<(to + 1) : nil
    }
}
