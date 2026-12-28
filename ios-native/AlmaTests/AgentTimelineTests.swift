import XCTest
@testable import Alma

/// A long Agents list is found by time and project: settled chats fall into
/// Today / Yesterday / Previous 7 Days / Earlier, and the scrubber's grid
/// counts them by stretch of time × project (2026-11-26, a list of 150 tabs).
@MainActor
final class AgentTimelineTests: XCTestCase {
    private var cal: Calendar = {
        var c = Calendar(identifier: .gregorian)
        c.timeZone = TimeZone(identifier: "UTC")!
        return c
    }()
    /// Thursday 2026-11-26 15:00 UTC.
    private let now = Date(timeIntervalSince1970: 1_795_705_200)

    private func ago(days: Double, hours: Double = 0) -> Date { now.addingTimeInterval(-(days * 86400 + hours * 3600)) }

    func testSectionsByDay() {
        XCTAssertEqual(AgentTimeSection.of(ago(days: 0, hours: 2), now: now, calendar: cal), .today)
        XCTAssertEqual(AgentTimeSection.of(ago(days: 1), now: now, calendar: cal), .yesterday)
        XCTAssertEqual(AgentTimeSection.of(ago(days: 4), now: now, calendar: cal), .week)
        XCTAssertEqual(AgentTimeSection.of(ago(days: 9), now: now, calendar: cal), .earlier)
        // No time (a shell, an older Mac): Earlier.
        XCTAssertEqual(AgentTimeSection.of(nil, now: now, calendar: cal), .earlier)
    }

    /// The list's sections are each tab's own section, newest first; tabs of
    /// one time, or of none, keep their order (postmortem/688).
    func testGroupsAsEachTabWouldBe() {
        let dates: [Date?] = [ago(days: 1), nil, ago(days: 0, hours: 2), ago(days: 9), ago(days: 0, hours: 1), nil, ago(days: 1), ago(days: 4), ago(days: 0, hours: 2), ago(days: 0, hours: -1)]
        let tabs = dates.indices.map { HerdrTab(.object(["tab_id": .string("\($0)"), "workspace_id": "w1"]))! }
        let at: (HerdrTab) -> Date? = { dates[Int($0.id)!] }
        let sorted = AgentTimeSection.group(tabs, inOrder: false, now: now, calendar: cal, at: at)
        XCTAssertEqual(sorted.mapValues { $0.map(\.id) }, [
            .today: ["9", "4", "2", "8"], .yesterday: ["0", "6"], .week: ["7"], .earlier: ["3", "1", "5"],
        ])
        for (section, list) in sorted {
            for tab in list { XCTAssertEqual(AgentTimeSection.of(at(tab), now: now, calendar: cal), section) }
        }
        let inOrder = AgentTimeSection.group(tabs, inOrder: true, now: now, calendar: cal, at: at)
        XCTAssertEqual(inOrder.mapValues { $0.map(\.id) }, [
            .today: ["2", "4", "8", "9"], .yesterday: ["0", "6"], .week: ["7"], .earlier: ["1", "3", "5"],
        ])
        XCTAssertTrue(AgentTimeSection.group([], inOrder: false, at: at).isEmpty)
    }

    func testGridCountsTimeByProject() {
        let items = [
            AgentScrubGrid.Item(tabID: "a", workspaceID: "w1", date: ago(days: 0, hours: 1)),
            AgentScrubGrid.Item(tabID: "b", workspaceID: "w1", date: ago(days: 0, hours: 3)),
            AgentScrubGrid.Item(tabID: "c", workspaceID: "w2", date: ago(days: 0, hours: 2)),
            AgentScrubGrid.Item(tabID: "d", workspaceID: "w1", date: ago(days: 40)),
            AgentScrubGrid.Item(tabID: "e", workspaceID: "w2", date: nil),
        ]
        let spaces = [HerdrWorkspace(.object(["workspace_id": "w1", "label": "alma"]))!, HerdrWorkspace(.object(["workspace_id": "w2", "label": "magpie"]))!]
        let grid = AgentScrubGrid(items: items, workspaces: spaces, now: now, calendar: cal)
        // All, then the busiest project first.
        XCTAssertEqual(grid.columns.map(\.workspaceID), [nil, "w1", "w2"])
        // Only stretches holding a chat: today, October, and the undated.
        XCTAssertEqual(grid.rows.count, 3)
        XCTAssertEqual(grid.rows.first?.id, "today")
        XCTAssertEqual(grid.rows.last?.id, "undated")
        XCTAssertEqual(grid.counts[0], [3, 2, 1])
        // Each cell lands on its newest chat.
        XCTAssertEqual(grid.first[0][0], "a")
        XCTAssertEqual(grid.first[0][2], "c")
        XCTAssertEqual(grid.first[2][2], "e")
        XCTAssertEqual(grid.counts.reduce(0) { $0 + $1[0] }, items.count)
    }

    func testEmptyCellGivesWayToNearestFilled() {
        let items = [
            AgentScrubGrid.Item(tabID: "a", workspaceID: "w1", date: ago(days: 0, hours: 1)),
            AgentScrubGrid.Item(tabID: "b", workspaceID: "w2", date: ago(days: 1)),
            AgentScrubGrid.Item(tabID: "c", workspaceID: "w1", date: ago(days: 3)),
        ]
        let grid = AgentScrubGrid(items: items, workspaces: [], now: now, calendar: cal)
        let w1 = grid.columns.firstIndex { $0.workspaceID == "w1" }!
        // Yesterday holds nothing of w1: the finger there lands on a row that does.
        XCTAssertNotNil(grid.nearestFilled(row: 1, column: w1))
        XCTAssertNotEqual(grid.nearestFilled(row: 1, column: w1), 1)
        XCTAssertEqual(grid.nearestFilled(row: 99, column: 0), grid.rows.count - 1)
    }

    func testTitleIsWhatTheChatIsAbout() {
        let snap = HerdrSnapshot(.object([
            "workspaces": .array([.object(["workspace_id": "w1", "label": "alma"])]),
            "tabs": .array([.object(["tab_id": "t1", "workspace_id": "w1", "number": 146, "label": "146"]),
                            .object(["tab_id": "t2", "workspace_id": "w1", "number": 2, "label": "Release"])]),
            "panes": .array([.object(["pane_id": "p1", "tab_id": "t1", "workspace_id": "w1", "agent": "claude", "turn_title": "Fix the login redirect", "last_active": 1_795_705_000_000]),
                             .object(["pane_id": "p2", "tab_id": "t2", "workspace_id": "w1", "agent": "claude", "turn_title": "Draft notes"])]),
        ]))
        // A tab herdr only numbered is called by what its chat is about.
        XCTAssertEqual(snap.title(of: snap.tab("t1")!), "Fix the login redirect")
        // A name someone gave stays.
        XCTAssertEqual(snap.title(of: snap.tab("t2")!), "Release")
        XCTAssertTrue(snap.knowsTimes)
        XCTAssertEqual(snap.lastActive(of: snap.tab("t1")!), Date(timeIntervalSince1970: 1_795_705_000))
    }
}
