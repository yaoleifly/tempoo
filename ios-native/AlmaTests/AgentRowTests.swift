import XCTest
@testable import Alma

/// A row of the agents list says one thing at its end, and Unread Only keeps
/// what is new with whatever it is under.
final class AgentRowTests: XCTestCase {
    func testUnreadOnlyKeepsWhatIsUnreadOrOverIt() {
        let read = AgentAttention.read(["a", "b", "b1", "b2", "c", "c1"], unread: ["a", "b2"], under: ["b1": "b", "b2": "b", "c1": "c"])
        // b2 is unread: its lead stays, with the others under it.
        XCTAssertEqual(read, ["c", "c1"])
    }

    func testUnreadOnlyWithNothingUnreadLeavesNothing() {
        XCTAssertEqual(AgentAttention.read(["a", "b"], unread: [], under: [:]), ["a", "b"])
        XCTAssertEqual(AgentAttention.read(["a", "b"], unread: ["gone"], under: [:]), ["a", "b"])
    }

    func testRowEnd() {
        let idle = RowSlot(status: .idle, note: nil, hasPR: true, hasLoop: false, hasTime: true)
        XCTAssertTrue(idle.pr && idle.time && !idle.loop)
        // The next run stands where the time would.
        let loop = RowSlot(status: .idle, note: nil, hasPR: false, hasLoop: true, hasTime: true)
        XCTAssertTrue(loop.loop && !loop.time)
        // At work, the spinner says when; finished and unread, the dot does.
        XCTAssertFalse(RowSlot(status: .working, note: nil, hasPR: true, hasLoop: false, hasTime: true).time)
        XCTAssertFalse(RowSlot(status: .done, note: nil, hasPR: true, hasLoop: false, hasTime: true).time)
        // What waits on you says only that.
        for slot in [RowSlot(status: .blocked, note: nil, hasPR: true, hasLoop: true, hasTime: true),
                     RowSlot(status: .idle, note: .approval, hasPR: true, hasLoop: true, hasTime: true)] {
            XCTAssertFalse(slot.pr || slot.loop || slot.time)
        }
    }
}
