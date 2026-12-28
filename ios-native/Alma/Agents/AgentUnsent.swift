import SwiftUI

/// Words written for an agent that it never got, on their way back to the
/// field they were written in: a send that failed, a message sent again that
/// didn't go, a prompt the agent gave back when stopped.
///
/// They used to be written straight into the composer that sent them, and
/// only when it was empty: with the next message already begun, or the chat
/// left before the answer came, the message was in neither the chat nor the
/// field. They go into the pane's draft first, whoever is looking, and a
/// composer that is open takes them in front of what it holds.
@MainActor
enum AgentUnsent {
    struct Message: Identifiable {
        let id = UUID()
        /// As it was typed, without its files and quotes.
        var text: String
        var attachments: [AgentComposer.Attachment] = []
        var quotes: [AgentQuote] = []
        /// Why it didn't go; nil for a prompt taken back by a stop.
        var reason: String?
        /// The agent waits on a question: the reason goes once it's answered.
        var blocked = false
        /// Brings the keyboard up, where the reader asked for the words.
        var focuses = false
    }

    private static var waiting: [String: [Message]] = [:]
    /// The last one given back to each field, taken or not.
    private static var given: [String: UUID] = [:]

    static func giveBack(_ message: Message, to pane: String, mac: String?) {
        let draft = AgentComposerDrafts.load(pane, mac: mac)
        // The draft holds no quotes: they go back as the words they are sent as.
        let words = message.quotes.isEmpty ? message.text : HerdrQuote.compose(message.quotes.map(\.text), message: message.text)
        AgentComposerDrafts.save(pane, text: inFront(words, of: draft.text), attachments: message.attachments + draft.attachments, mac: mac)
        AgentComposerDrafts.flush()
        waiting[MacScope.key(pane, mac), default: []].append(message)
        given[MacScope.key(pane, mac)] = message.id
        Watched.changed(name(pane, mac))
    }

    /// The last one no composer has taken; a `body` that read it follows it.
    static func newest(_ pane: String, mac: String?) -> UUID? {
        Watched.read(name(pane, mac))
        return waiting[MacScope.key(pane, mac)]?.last?.id
    }

    /// The last one of all. A composer that has it in its field knows it by
    /// this: `newest` is gone as soon as it is taken, and the field may be
    /// drawn once more before the words are in it.
    static func last(_ pane: String, mac: String?) -> UUID? {
        Watched.read(name(pane, mac))
        return given[MacScope.key(pane, mac)]
    }

    static func take(_ pane: String, mac: String?) -> [Message] {
        waiting.removeValue(forKey: MacScope.key(pane, mac)) ?? []
    }

    /// In front of anything typed since: it was written first.
    static func inFront(_ words: String, of typed: String) -> String {
        let typed = typed.trimmingCharacters(in: .whitespacesAndNewlines)
        if words.isEmpty { return typed }
        return typed.isEmpty ? words : words + "\n" + typed
    }

    private static func name(_ pane: String, _ mac: String?) -> String { "unsent." + MacScope.key(pane, mac) }
}
