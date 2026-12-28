// Allow / Deny for what a chat waits on, over its composer: one place, in
// every chat, whichever tool asked. A card under the step that asked came
// only where that step was drawn. The personal chat draws none of an ACP
// agent's or a script's, a subagent's call is on no row of the chat, and so
// the list said "Awaiting approval" over a chat with nothing to press
// (postmortem/540, Discord: fan). In the personal chat also what Alma's
// background runs wait on: they work in chats of their own, whose name above
// the card opens them.

import SwiftUI

struct ComposerApprovals: View {
    let threadId: String
    let personal: Bool
    @AppEnvironment private var app

    /// What waits over the composer of `threadId`: its own requests first,
    /// each one, then those of the chats `alsoOf` names.
    static func waiting(_ all: [PendingApproval], threadId: String, alsoOf: (String) -> Bool = { _ in false }) -> [PendingApproval] {
        guard !all.isEmpty else { return [] }
        return all.filter { $0.threadId == threadId }
            + all.filter { a in a.threadId.map { $0 != threadId && alsoOf($0) } ?? false }
    }

    var body: some View {
        let waiting = app.composerApprovals(threadId: threadId, personal: personal)
        if let a = waiting.first {
            let elsewhere = a.threadId == threadId ? nil : a.threadId
            VStack(alignment: .leading, spacing: 6) {
                if elsewhere != nil || waiting.count > 1 {
                    Button {
                        guard let elsewhere else { return }
                        Haptics.selection()
                        app.open(threadId: elsewhere, push: true)
                    } label: {
                        HStack(spacing: 4) {
                            if let elsewhere {
                                Text(title(elsewhere))
                                    .lineLimit(1)
                            }
                            if waiting.count > 1 {
                                Text(verbatim: "+\(waiting.count - 1)")
                            }
                            if elsewhere != nil {
                                Image(systemName: "chevron.right")
                                    .font(.system(size: 8, weight: .bold))
                                    .opacity(0.7)
                            }
                        }
                        .font(.footnote)
                        .foregroundStyle(Theme.Text.secondary)
                        .padding(.horizontal, 4)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .allowsHitTesting(elsewhere != nil)
                }
                ApprovalCard(request: a)
                    .id(a.requestId)
            }
            .transition(.opacity)
        }
    }

    private func title(_ tid: String) -> String {
        if let r = app.personalRuns.run(id: nil, thread: tid), !r.title.isEmpty { return r.title }
        if let t = app.threads.first(where: { $0.id == tid })?.displayTitle, !t.isEmpty { return t }
        return String(localized: "Session")
    }
}
