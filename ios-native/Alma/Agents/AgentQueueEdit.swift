import SwiftUI

// Edit on the queued messages (the desktop's hdc_queue_edit.go): sent while
// the agent works they wait in the agent, and a slip in one went along with
// it. The computer has the agent give them back, all at once, and they go
// into the field to be changed and sent again.

extension HerdrQueue {
    /// What an agent gave back out of its queue: the words, and the files sent
    /// with them by their paths on its computer.
    struct Taken: Equatable, Sendable {
        var text: String
        var files: [String]
    }

    struct Failure: LocalizedError, Equatable {
        let message: String
        /// The agent has the message already: nothing went wrong.
        var taken = false
        var errorDescription: String? { message }
    }

    /// They come back together, so one that can't keeps them all.
    static func canEdit(_ queued: [HerdrQueuedMessage]) -> Bool {
        !queued.isEmpty && queued.allSatisfy(\.editable)
    }

    /// The answer to POST /api/herdr/queue/take.
    static func taken(status: Int, json: JSONValue?) throws -> Taken {
        if let e = json?["error"], e.object != nil {
            switch e["code"]?.string {
            case "queue_empty":
                throw Failure(message: String(localized: "The agent already has this message, so it can't be changed any more."), taken: true)
            case "agent_blocked":
                throw Failure(message: String(localized: "The agent is waiting for your answer. Answer it first."))
            default:
                if let said = e["message"]?.string, !said.isEmpty { throw Failure(message: said) }
            }
        }
        guard (200..<300).contains(status), let text = json?["text"]?.string else {
            throw Failure(message: String(localized: "The computer answered with HTTP \(status)."))
        }
        return Taken(text: text, files: (json?["attachments"]?.array ?? []).compactMap(\.string))
    }

    /// Has the pane's agent give back what waits. Keyed: the words are out of
    /// the agent by the time the answer comes, so a link that drops under it
    /// asks for the same answer again rather than losing them.
    static func take(_ backend: any Backend, pane: String, patience: Duration = .seconds(45)) async throws -> Taken {
        let key = Idempotency.newKey()
        let deadline = ContinuousClock.now + patience
        while true {
            do {
                let r = try await backend.post("/api/herdr/queue/take", json: ["pane_id": .string(pane)], idempotencyKey: key)
                return try taken(status: r.status, json: r.json)
            } catch let failure as Failure {
                throw failure
            } catch {
                guard error.isLinkDrop, ContinuousClock.now < deadline else { throw error }
                try? await Task.sleep(for: .seconds(1))
            }
        }
    }
}

extension AgentComposer.Attachment {
    /// A file that went out with a message and is back with it.
    init(sent path: String) {
        let name = path.split { $0 == "/" || $0 == "\\" }.last.map(String.init) ?? path
        self.init(name: name, path: path)
        fetches = HerdrMedia.extensions.contains((name as NSString).pathExtension.lowercased())
    }
}
