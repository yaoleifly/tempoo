import XCTest
@testable import Alma

/// The bots and rooms in the strip over the iOS chat list: which show, and
/// which chats the list then leaves out (BotsSidebar).
@MainActor
final class BotsSidebarTests: XCTestCase {
    private func bot(_ id: String, enabled: Bool = true, isDefault: Bool? = nil, dm: String? = nil) -> BotProfile {
        var j: [String: JSONValue] = ["id": .string(id), "slug": .string(id), "name": .string(id.capitalized), "enabled": .bool(enabled)]
        if let isDefault { j["isDefault"] = .bool(isDefault) }
        if let dm { j["dmThreadId"] = .string(dm) }
        return BotProfile(.object(j))!
    }

    private func room(_ id: String, members: [String]) -> BotRoom {
        BotRoom(.object([
            "threadId": .string(id), "title": .string(id), "mode": "group",
            "members": .array(members.map { .object(["botId": .string($0), "slug": .string($0), "name": .string($0)]) }),
        ]))!
    }

    func testListsEnabledBotsWithAlmaFirst() {
        let bots = [bot("writer"), bot("alma"), bot("off", enabled: false), bot("designer")]
        XCTAssertEqual(BotsSidebar.shownBots(bots).map(\.id), ["alma", "writer", "designer"])
    }

    /// With her own face leading the strip she isn't a bot there too.
    func testHidesAlmaUnderHerCard() {
        let bots = [bot("writer"), bot("alma"), bot("designer")]
        XCTAssertEqual(BotsSidebar.shownBots(bots, hidingAlma: true).map(\.id), ["writer", "designer"])
    }

    /// Bots a person put in order keep it, whoever spoke last, with the
    /// rooms after them; without one, whoever spoke last is first
    /// (X: @ycyc0421).
    func testFacesKeepTheOrderTheyWereGiven() {
        let bots = [bot("alma", dm: "t-alma"), bot("writer", dm: "t-w"), bot("designer", dm: "t-d"), bot("pm")]
        let rooms = [room("r1", members: ["pm"]), room("r2", members: ["pm"])]
        let spoke = ["t-w": Date(timeIntervalSince1970: 1), "r2": Date(timeIntervalSince1970: 2), "t-d": Date(timeIntervalSince1970: 3)]
        func ids(_ arranged: Bool, _ spoke: [String: Date]) -> [String] {
            BotsSidebar.faces(bots: bots, rooms: rooms, arranged: arranged, spoke: spoke).map(\.id)
        }
        XCTAssertEqual(ids(false, spoke), ["bot:alma", "bot:designer", "room:r2", "bot:writer", "bot:pm", "room:r1"])
        XCTAssertEqual(ids(true, spoke), ["bot:alma", "bot:writer", "bot:designer", "bot:pm", "room:r2", "room:r1"])
        XCTAssertEqual(ids(true, [:]), ["bot:alma", "bot:writer", "bot:designer", "bot:pm", "room:r1", "room:r2"])
    }

    /// Only the bots named change places; one that is gone, or named twice,
    /// takes nobody's.
    func testOrderMovesOnlyTheBotsNamed() {
        let bots = [bot("alma"), bot("a"), bot("off", enabled: false), bot("b"), bot("c")]
        XCTAssertEqual(BotsSidebar.inOrder(bots, ["c", "gone", "a", "c", "b"]).map(\.id), ["alma", "c", "off", "a", "b"])
        XCTAssertEqual(BotsSidebar.inOrder(bots, []).map(\.id), bots.map(\.id))
    }

    /// The chat list leaves out what the strip holds: every room's chat and
    /// each listed bot's 1:1 chat, never a disabled bot's (it has no face)
    /// nor Alma's (her conversation has its own).
    func testCardThreadsLeaveTheChatList() {
        let bots = [bot("alma", dm: "t-alma"), bot("designer", dm: "t-d"), bot("pm"), bot("off", enabled: false, dm: "t-off")]
        let ids = BotsSidebar.cardThreadIds(bots: bots, rooms: [room("r1", members: ["designer", "pm"]), room("r2", members: ["pm"])])
        XCTAssertEqual(ids, ["t-d", "r1", "r2"])
        XCTAssertEqual(BotsSidebar.cardThreadIds(bots: [], rooms: []), [])
    }

    /// Nothing to show until the Mac has answered for bots, nor on a Mac
    /// that predates them.
    func testShowsOnlyOnceTheMacHasBots() {
        XCTAssertFalse(BotsSidebar.shows(supported: true, loaded: false, bots: [bot("alma")]))
        XCTAssertFalse(BotsSidebar.shows(supported: false, loaded: true, bots: []))
        XCTAssertFalse(BotsSidebar.shows(supported: true, loaded: true, bots: [bot("x", enabled: false)]))
        XCTAssertTrue(BotsSidebar.shows(supported: true, loaded: true, bots: [bot("alma")]))
    }

    /// A room's row counts its bots; a blank name is the bots' names, in
    /// the order picked, as the desktop names it.
    func testRoomTitleAndMembers() {
        let r = room("r1", members: ["alma", "writer", "designer"])
        XCTAssertEqual(r.members.count, 3)
        XCTAssertEqual(botGroupRoomTitle([]), "")
        XCTAssertEqual(botGroupRoomTitle(["Writer"]), "Writer")
        XCTAssertFalse(botGroupRoomTitle(["Writer", "Designer"]).contains("%@"))
    }
}
