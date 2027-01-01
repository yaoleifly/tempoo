// The question a chat waits on, over its composer: one place, in every chat,
// whichever tool asked. The card was hung on the step that asked, so it came
// only where that step is drawn: a bot's chat and a bot room draw no steps,
// and an ACP agent's question has none of the names we know. The computer
// waited, the list said so, and the chat had nothing to answer with
// (postmortem/782). Drawn from `app.pendingQuestions`, the same list the
// "waiting for you" marks are read from.

import SwiftUI

struct ComposerQuestions: View {
    let threadId: String
    let personal: Bool
    let room: QuestionRoom
    @AppEnvironment private var app
    /// What stands over the card in the composer's column.
    @State private var above: CGFloat = 0

    /// The composer's column, which `above` is measured in.
    static let column = "composer-column"

    var body: some View {
        let waiting = app.composerQuestions(threadId: threadId, personal: personal)
        if let q = waiting.first {
            VStack(alignment: .leading, spacing: 6) {
                ComposerAskHead(elsewhere: q.threadId == threadId ? nil : q.threadId, more: waiting.count - 1)
                PendingQuestionCard(request: q, room: room.height(under: above))
                    .id(q.requestId)
                    .onGeometryChange(for: CGFloat.self) { $0.frame(in: .named(Self.column)).minY.rounded() } action: { above = $0 }
            }
            .transition(.opacity)
        }
    }
}

/// Where the card may reach, on screen: from the header's end to the
/// composer's top. An object, so that a composer riding the keyboard draws
/// the card again and not the page.
@Observable
final class QuestionRoom {
    /// The header's bottom edge.
    var ceiling: CGFloat?
    /// The composer's top edge.
    var floor: CGFloat?

    /// The turn's own capsule floats over the column, clear of the header.
    static let clear: CGFloat = 48
    /// Under this the card shows little more than its question, so it takes
    /// the capsule's room first: a bot room with the keyboard up.
    static let useful: CGFloat = 188

    /// The card's height at most, with `above` standing over it in its
    /// column. Nil until both ends are measured.
    func height(under above: CGFloat) -> CGFloat? {
        guard let ceiling, let floor, floor > ceiling else { return nil }
        let all = floor - 8 - ceiling - above
        return max(0, all - Self.clear, min(all, Self.useful))
    }
}
