import XCTest
@testable import Alma

/// A chat is one shared reference to its fields (postmortem 677): it must
/// still behave as the plain value every reader takes it for.
final class ChatThreadTests: XCTestCase {
    private func chat(_ id: String = "t") -> ChatThread {
        ChatThread(try! XCTUnwrap(JSONValue.parse(Data(#"""
        {"id":"\#(id)","title":"A","model":"p:m","reasoningEffort":"high","fastMode":false,"isGenerating":true,
         "isFavorited":true,"workspaceId":"w","sidebarPinSlot":2,"artifactWorkspaceId":"a","enableArtifacts":true,
         "skillIds":["s"],"isFavoritePinned":true,"favoritePinnedOrder":3,
         "createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z",
         "metadata":{"activePath":["m"],"personalRun":{"x":1},"botLane":"b","botDm":{"botId":"bot"},"gtdStatus":"done",
           "labelIds":["l"],"titleByUser":true,"readAt":1000,"threadGroup":{"id":"g","name":"G"},"leadParentId":"lead"}}
        """#.utf8))))!
    }

    func testEveryFieldIsReadBack() {
        let t = chat()
        XCTAssertEqual(t.id, "t"); XCTAssertEqual(t.title, "A"); XCTAssertEqual(t.model, "p:m")
        XCTAssertEqual(t.reasoningEffort, "high"); XCTAssertEqual(t.fastMode, false)
        XCTAssertTrue(t.isGenerating); XCTAssertTrue(t.isFavorited); XCTAssertEqual(t.workspaceId, "w")
        XCTAssertEqual(t.sidebarPinSlot, 2); XCTAssertEqual(t.artifactWorkspaceId, "a"); XCTAssertTrue(t.enableArtifacts)
        XCTAssertEqual(t.skillIds, ["s"]); XCTAssertEqual(t.activePath, ["m"])
        XCTAssertEqual(t.createdAt, Date.fromISO("2026-01-01T00:00:00Z")); XCTAssertEqual(t.updatedAt, Date.fromISO("2026-01-02T00:00:00Z"))
        XCTAssertTrue(t.isBackgroundRun); XCTAssertTrue(t.isHidden); XCTAssertEqual(t.botDmId, "bot")
        XCTAssertEqual(t.gtdStatus, "done"); XCTAssertEqual(t.labelIds, ["l"]); XCTAssertTrue(t.isFavoritePinned)
        XCTAssertEqual(t.favoritePinnedOrder, 3); XCTAssertTrue(t.titleByUser)
        XCTAssertEqual(t.readAt, Date(timeIntervalSince1970: 1)); XCTAssertEqual(t.threadGroup?.name, "G")
        XCTAssertEqual(t.leadParentId, "lead"); XCTAssertEqual(t.raw["title"]?.string, "A")
    }

    func testACopyIsItsOwn() {
        let edits: [(inout ChatThread) -> Void] = [
            { $0.title = "B" }, { $0.model = nil }, { $0.reasoningEffort = nil }, { $0.fastMode = true },
            { $0.isGenerating = false }, { $0.isFavorited = false }, { $0.workspaceId = nil }, { $0.sidebarPinSlot = nil },
            { $0.artifactWorkspaceId = nil }, { $0.enableArtifacts = false }, { $0.skillIds.append("x") },
            { $0.activePath.removeAll() }, { $0.createdAt = .distantPast }, { $0.updatedAt = .distantFuture }, { $0.raw = .null },
        ]
        for (i, edit) in edits.enumerated() {
            let before = chat(), kept = [before, before]
            var after = before
            edit(&after)
            XCTAssertNotEqual(after, before, "edit \(i)")
            XCTAssertEqual(before, chat(), "edit \(i) reached the original")
            XCTAssertEqual(kept[0], kept[1])
            // Written again now that nobody shares it.
            let shared = after
            edit(&after); after.title = "C"
            XCTAssertNotEqual(shared.title, "C")
        }
        var list = [chat("a"), chat("b")]
        let old = list
        list[1].title = "new"
        XCTAssertEqual(list.map(\.title), ["A", "new"]); XCTAssertEqual(old.map(\.title), ["A", "A"])
        list[0].apply(chat("c").raw)
        XCTAssertEqual(list[0].id, "c"); XCTAssertEqual(old[0].id, "a")
    }

    /// Equal by what it says, however it came to be.
    func testEquality() {
        XCTAssertEqual(chat(), chat())
        XCTAssertNotEqual(chat("a"), chat("b"))
        var a = chat()
        a.title = "B"; XCTAssertNotEqual(a, chat())
        a.title = "A"; XCTAssertEqual(a, chat())
        XCTAssertLessThanOrEqual(MemoryLayout<ChatThread>.size, 8)
    }
}

final class ProjectOrderTests: XCTestCase {
    /// How projects were put in order when every comparison read the names.
    private func asBefore(_ items: [Workspace], order: [String]) -> [String] {
        let rank = Dictionary(order.enumerated().map { ($1, $0) }, uniquingKeysWith: { a, _ in a })
        return items.sorted { a, b in
            switch (rank[a.id], rank[b.id]) {
            case let (x?, y?): return x < y
            case (.some, nil): return true
            case (nil, .some): return false
            case (nil, nil): return a.displayName.localizedCaseInsensitiveCompare(b.displayName) == .orderedAscending
            }
        }.map(\.id)
    }

    private func project(_ id: String, _ name: String) -> Workspace {
        Workspace(.object(["id": .string(id), "name": .string(name), "path": .string("/w/\(id)")]))!
    }

    func testSameOrderAsBefore() {
        let names = ["/Users/me/Zeta", "alpha", "Beta", "beta", "优化", "Äther", "10 things", "9 things", "alpha", "", "gamma", "/a/b/Alpha"]
        var seed: UInt64 = 7
        func next(_ n: Int) -> Int { seed = seed &* 6364136223846793005 &+ 1442695040888963407; return Int((seed >> 33) % UInt64(n)) }
        for round in 0..<200 {
            let items = (0..<next(30)).map { project("p\($0)", names[next(names.count)]) }
            var order = (0..<next(12)).map { _ in "p\(next(40))" }
            if round % 5 == 0 { order = [] }
            XCTAssertEqual(ThreadGrouping.ordered(items, order: order, id: \.id, name: \.displayName).map(\.id), asBefore(items, order: order))
        }
    }

    @MainActor func testKeptUntilAProjectOrTheOrderChanges() {
        let app = AppModel()
        app.devSeedThreads([], workspaces: [project("b", "Beta"), project("a", "Alpha"), project("c", "Gamma")])
        let before = MemoStats.computed
        XCTAssertEqual(app.orderedProjects.map(\.id), ["a", "b", "c"])
        for _ in 0..<5 { _ = app.orderedProjects }
        XCTAssertEqual(MemoStats.computed, before + 1)
        app.setPhoneProjectOrder(["c"])
        XCTAssertEqual(app.orderedProjects.map(\.id), ["c", "a", "b"])
        app.devSeedThreads([], workspaces: [project("b", "Beta"), project("d", "Aaa")])
        XCTAssertEqual(app.orderedProjects.map(\.id), ["d", "b"])
        app.setPhoneProjectOrder(nil)
    }
}
