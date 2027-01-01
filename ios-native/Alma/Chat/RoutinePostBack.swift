import SwiftUI

// A routine writes each run in a conversation of its own and posts the result
// in the one it belongs to. What is asked and answered in the run after that
// stays there; a reply's menu sends one of those on, cards and all, when the
// person wants it over there too. The desktop's is cron_postback.go.

enum PostBackNotice: Equatable {
    case sending
    case sent(threadId: String, name: String?)
    case failed(String)
}

extension AlmaAPI {
    /// Sends a reply written in a routine's run to the conversation the
    /// routine belongs to, and says which one that was.
    func postBack(messageId: String) async throws -> String {
        let r = try await backend.post("/api/cron/post-back", json: ["messageId": .string(messageId)])
        if r.isOK, let id = r.json?["threadId"]?.string { return id }
        let why = switch r.status {
        // A computer that doesn't know the route says no more than 404.
        case 404 where r.json?["error"]?.string != nil: String(localized: "The conversation was deleted")
        case 404: String(localized: "Update Alma on your computer to do this from here.")
        case 409: String(localized: "The conversation is busy, try again in a moment")
        default: String(localized: "Couldn't send the reply")
        }
        throw APIError(status: r.status, message: why)
    }
}

extension AppModel {
    /// What a conversation is called in this menu: its bot's name or its
    /// title, cut short. Nil when it is not among the chats the phone has.
    func postBackName(of id: String) -> String? {
        let name = bots.bots.first { $0.dmThreadId == id }?.name ?? threads.first { $0.id == id }?.displayTitle
        guard let name, !name.isEmpty else { return nil }
        return name.count > 40 ? name.prefix(39) + "…" : name
    }
}

/// Send to "…" in the menu of a reply in a routine's run.
struct PostBackMenuItem: View {
    let thread: ThreadModel
    let message: ChatMessage
    @Environment(AppModel.self) private var app: AppModel?

    var body: some View {
        if let target = thread.postBackTarget, !message.isOptimistic {
            Button {
                Task { await thread.postBack(message.id) }
            } label: {
                if let name = app?.postBackName(of: target) {
                    Label("Send to “\(name)”", systemImage: "paperplane")
                } else {
                    Label("Send to its conversation", systemImage: "paperplane")
                }
            }
            .disabled(thread.postBackNotice == .sending)
        }
    }
}

/// How it went, above the composer.
struct PostBackStrip: View {
    let state: PostBackNotice
    let open: (String) -> Void

    private var text: String {
        switch state {
        case .sending: String(localized: "Sending…")
        case .sent(_, let name?): String(localized: "Sent to “\(name)”")
        case .sent: String(localized: "Sent to its conversation")
        case .failed(let why): why
        }
    }

    var body: some View {
        HStack(spacing: 8) {
            switch state {
            case .sending: ProgressView().controlSize(.small)
            case .sent: Image(systemName: "checkmark").font(.caption.weight(.semibold)).foregroundStyle(Theme.accent)
            case .failed:
                Image(systemName: "exclamationmark.triangle").font(.caption.weight(.semibold))
                    .foregroundStyle(Theme.Text.destructive)
            }
            Text(text).font(.caption).foregroundStyle(Theme.Text.secondary).lineLimit(2)
            Spacer(minLength: 0)
            if case .sent(let id, _) = state {
                Button("Open") { open(id) }
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(Theme.accent)
                    .buttonStyle(.plain)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .contentShape(Rectangle())
                    .padding(.horizontal, -10)
                    .padding(.vertical, -8)
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(Theme.Surface.code, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .padding(.horizontal, Theme.Spacing.gutter)
        .padding(.top, 6)
    }
}
