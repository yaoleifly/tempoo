#if DEBUG
import SwiftUI

/// The Bots & Rooms list with no pairing (ALMA_DEV_SCREEN=bots): the
/// default bot and one of the user's own, to swipe, long-press and delete.
/// ALMA_DEV_BOT=<id> opens that bot's page instead (its bound chats);
/// ALMA_DEV_ROOM=1 a room's banner, over a stand-in computer that takes new
/// bots and members; ALMA_DEV_ROOM=list that computer's bots, and
/// ALMA_DEV_ROOM=<id> one bot's page, each with what it runs on.
struct DevBotsSurface: View {
    @AppEnvironment private var app

    private static let seed: [BotProfile] = ([
        ["id": "alma", "slug": "alma", "name": "Alma", "isDefault": true, "enabled": true],
        ["id": "writer", "slug": "writer", "name": "Writer", "description": "Drafts and edits", "color": "#ec4899", "enabled": true,
         "channels": [
            ["platform": "feishu", "chatId": "oc_1", "name": "Design review", "botId": "writer"],
            ["platform": "weixin", "chatId": "wx_yin", "name": "Yin", "botId": "writer"],
         ]],
    ] as [JSONValue]).compactMap(BotProfile.init)

    private static let room = ProcessInfo.processInfo.environment["ALMA_DEV_ROOM"]
    private static let inRoom = room != nil

    var body: some View {
        NavigationStack {
            if Self.room == "list" {
                BotsDirectoryView()
            } else if let bot = app.bots.bots.first(where: { $0.id == Self.room }) {
                BotDetailView(bot: bot)
            } else if Self.inRoom {
                VStack {
                    if let room = app.bots.rooms.first { BotRoomBannerView(room: room) }
                    Spacer()
                }
            } else if let id = ProcessInfo.processInfo.environment["ALMA_DEV_BOT"],
               let bot = Self.seed.first(where: { $0.id == id }) {
                BotDetailView(bot: bot)
            } else {
                BotsDirectoryView()
            }
        }
        .onAppear { if !Self.inRoom { app.bots.devSeed(Self.seed) } }
        .task {
            guard Self.inRoom else { return }
            app.useBackendForTesting(DevRoomBackend())
            await app.refreshSettings()
            await app.refreshModels()
            await app.bots.refresh(app.api)
        }
    }
}

/// A computer with one room of three bots, one with a model of its own.
private final class DevRoomBackend: Backend, @unchecked Sendable {
    private let lock = NSLock()
    private var bots: [JSONValue] = [
        ["id": "ann", "slug": "ann", "name": "Ann", "color": "#3b82f6", "enabled": true, "model": "p2:gpt-5.6"],
        ["id": "ben", "slug": "ben", "name": "Ben", "color": "#10b981", "enabled": true, "model": "cc:opus"],
        ["id": "cleo", "slug": "cleo", "name": "Cleo", "color": "#ec4899", "enabled": true, "model": "a-very-long-local-model-name-instruct-q4_K_M"],
        ["id": "dan", "slug": "dan", "name": "Dan", "color": "#f59e0b", "enabled": true],
    ]
    private var members: [JSONValue] = [
        ["botId": "ann", "slug": "ann", "name": "Ann", "color": "#3b82f6", "role": "lead"],
        ["botId": "ben", "slug": "ben", "name": "Ben", "color": "#10b981", "role": "member"],
        ["botId": "cleo", "slug": "cleo", "name": "Cleo", "color": "#ec4899", "role": "member"],
    ]
    var displayName: String { "Dev" }
    var isEncrypted: Bool { false }

    private var room: JSONValue { ["threadId": "r", "title": "Design room", "mode": "group", "members": .array(members)] }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        let sent = body.flatMap { JSONValue.parse($0) }
        let answer: JSONValue? = lock.withLock {
            switch (method, path.split(separator: "?")[0]) {
            case ("GET", "/api/bots"): return ["bots": .array(bots), "templates": []]
            case ("GET", "/api/rooms"): return ["rooms": [room]]
            case ("GET", "/api/groups/targets"): return ["targets": [], "memberships": [], "bindings": []]
            case ("GET", "/api/settings"): return ["chat": ["defaultModel": "p1:claude-opus-5-6"]]
            case ("GET", "/api/models"):
                return ["data": [["providerId": "p1", "id": "claude-opus-5-6", "name": "Claude Opus 5.6"], ["providerId": "p2", "id": "gpt-5.6", "name": "GPT-5.6"],
                                 ["providerId": "cc", "providerType": "acp", "providerName": "Claude Code (ACP)", "id": "opus", "name": "Opus 5.6"]]]
            case ("POST", "/api/bots"):
                let name = sent?["name"]?.string ?? "Bot"
                let bot: JSONValue = ["id": "new", "slug": .string(name.lowercased()), "name": .string(name), "enabled": true]
                bots.append(bot)
                return bot
            case ("POST", "/api/rooms/r/members"):
                guard let bot = bots.first(where: { $0["id"]?.string == sent?["botId"]?.string }) else { return nil }
                members.append(["botId": bot["id"] ?? .null, "slug": bot["slug"] ?? .null, "name": bot["name"] ?? .null, "role": sent?["role"] ?? "member"])
                return room
            default: return nil
            }
        }
        guard let answer else { return HTTPResponse(status: 404, headers: [:], body: Data()) }
        return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: answer.encoded())
    }

    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        throw URLError(.timedOut)
    }
    func socket(path: String) async throws -> any BackendSocket { throw URLError(.timedOut) }
    func shutdown() async {}
}
#endif
