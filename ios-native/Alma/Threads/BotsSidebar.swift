// Which bots and rooms stand in the strip of faces over the chat list
// (FaceStrip), as on the desktop's sidebar
// (desktop-native/internal/app/bots_chat.go sbBotsGroups).

import Foundation

enum BotsSidebar {
    /// The bots listed: the enabled ones, Alma (the main one) first; none
    /// of her when her own face already leads the strip.
    static func shownBots(_ bots: [BotProfile], hidingAlma: Bool = false) -> [BotProfile] {
        let on = bots.filter(\.enabled)
        return (hidingAlma ? [] : on.filter(\.isDefault)) + on.filter { !$0.isDefault }
    }

    /// `bots` with the ones named put in that order, each into a place one of
    /// them had: the others (the main one, those switched off) stay put.
    static func inOrder(_ bots: [BotProfile], _ ids: [String]) -> [BotProfile] {
        var moved: Set<String> = []
        let named = ids.compactMap { id in bots.first { $0.id == id } }.filter { moved.insert($0.id).inserted }
        var next = named.makeIterator()
        return bots.map { moved.contains($0.id) ? next.next() ?? $0 : $0 }
    }

    /// The strip from its start: the main bot, then whoever spoke last. Bots
    /// a person put in order (`arranged`) keep it, with the rooms after them.
    static func faces(bots: [BotProfile], rooms: [BotRoom], arranged: Bool, spoke: [String: Date]) -> [BotFaceItem] {
        let items = bots.map { BotFaceItem.bot($0) } + rooms.map { BotFaceItem.room($0) }
        if spoke.isEmpty { return items }
        // `sorted` keeps no order between equals; the computer's own is the tie.
        let rank = items.enumerated().map { at, item in
            (at, item, arranged && item.isBot || item.first ? Date.distantFuture : item.threadId.flatMap { spoke[$0] } ?? .distantPast)
        }
        return rank.sorted { $0.2 != $1.2 ? $0.2 > $1.2 : $0.0 < $1.0 }.map(\.1)
    }

    /// Chats the chat list leaves to the faces above it, so none is there
    /// twice: every room's, and each listed bot's 1:1 chat (Alma's is her
    /// conversation, which has a row of its own). A search finds them all.
    static func cardThreadIds(bots: [BotProfile], rooms: [BotRoom]) -> Set<String> {
        Set(rooms.map(\.threadId)).union(shownBots(bots).filter { !$0.isDefault }.compactMap(\.dmThreadId))
    }

    /// They show once the Mac answers for bots and has one on.
    static func shows(supported: Bool, loaded: Bool, bots: [BotProfile]) -> Bool {
        supported && loaded && !shownBots(bots).isEmpty
    }
}

/// One face of the strip.
enum BotFaceItem: Identifiable {
    case bot(BotProfile), room(BotRoom)

    var id: String {
        switch self {
        case let .bot(b): "bot:" + b.id
        case let .room(r): "room:" + r.threadId
        }
    }
    /// The computer's main bot leads whatever was said last.
    var first: Bool { if case let .bot(b) = self { b.isDefault } else { false } }
    var isBot: Bool { if case .bot = self { true } else { false } }
    var threadId: String? {
        switch self {
        case let .bot(b): b.dmThreadId
        case let .room(r): r.threadId
        }
    }
}

/// The New Room sheet, from the strip's + (no bot) or a bot's "New Room
/// with @slug".
struct NewRoomRequest: Identifiable {
    let id = UUID()
    let botId: String?
}
