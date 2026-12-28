import XCTest
@testable import Alma

/// The note about moving old herdr chats into Herdr Core (X: @Orz_C).
final class HerdrMigrationTests: XCTestCase {
    private func j(_ s: String) -> JSONValue { JSONValue.parse(Data(s.utf8))! }

    func testBeforeAnyMoveItOffersTheButton() {
        let m = HerdrMigration(j(#"{"type":"migrate","legacy":3,"core":"running"}"#))
        XCTAssertTrue(m.shown(closed: false))
        XCTAssertFalse(m.shown(closed: true))
        XCTAssertFalse(m.started)
        XCTAssertEqual(m.button?.way, .core)
        XCTAssertEqual(m.button?.asks, true, "a tap must not move every chat by itself")
        XCTAssertEqual(m.question(.core).title, String(localized: "Move \(3) chats to Herdr Core?"))
        XCTAssertNotNil(m.detail)
    }

    func testTheRestMovesWithoutAskingAgain() {
        let m = HerdrMigration(j(#"{"legacy":1,"core":"running","state":{"running":false,"total":3,"done":3,"moved":2,"finished_at":1,"skipped":[{"pane_id":"p1","title":"pi","reason":"busy"}]}}"#))
        XCTAssertEqual(m.button?.way, .core)
        XCTAssertEqual(m.button?.asks, false)
    }

    // Everything back into the herdr TUI (X: @darkodeve).

    func testAfterAMoveItOffersTheWayBack() {
        let m = HerdrMigration(j(#"{"legacy":0,"core":"running","on_core":6,"state":{"running":false,"total":6,"done":6,"moved":6,"finished_at":1}}"#))
        XCTAssertTrue(m.canReturn)
        XCTAssertEqual(m.button?.way, .tui)
        XCTAssertEqual(m.button?.asks, true)
        XCTAssertEqual(m.question(.tui).title, String(localized: "Move \(6) chats to the herdr TUI?"))
    }

    func testMovingBackShowsProgressThenWhatStayed() {
        let going = HerdrMigration(j(#"{"legacy":2,"core":"running","on_core":4,"stay":true,"back":{"running":true,"total":6,"done":2,"moved":2,"current":"fix tests"}}"#))
        XCTAssertTrue(going.busy)
        XCTAssertTrue(going.shown(closed: false))
        XCTAssertFalse(going.canReturn)
        XCTAssertFalse(going.canStart)
        XCTAssertNil(going.button)
        XCTAssertEqual(going.title, String(localized: "Moving to the herdr TUI… \(2)/\(6)"))
        XCTAssertEqual(going.detail, "fix tests")
        let done = HerdrMigration(j(#"{"legacy":5,"core":"running","on_core":1,"stay":true,"back":{"running":false,"total":6,"done":6,"moved":5,"finished_at":1,"skipped":[{"pane_id":"hc:p1","title":"pi","reason":"busy"}]}}"#))
        XCTAssertEqual(done.title, String(localized: "Moved \(5) to the herdr TUI"))
        XCTAssertTrue(done.showsLeft)
        XCTAssertEqual(done.left.map(\.paneID), ["hc:p1"])
        XCTAssertEqual(done.button?.way, .tui)
        XCTAssertEqual(done.button?.asks, false)
    }

    /// Someone who keeps their chats in the TUI isn't asked to leave it.
    func testStayingInTheTUIShowsNoNote() {
        let m = HerdrMigration(j(#"{"legacy":5,"core":"running","stay":true}"#))
        XCTAssertFalse(m.shown(closed: false))
        XCTAssertTrue(m.canStart, "the More menu still can")
    }

    func testAComputerWithoutHerdrCoreShowsNothing() {
        XCTAssertFalse(HerdrMigration(j(#"{"legacy":3,"core":"unsupported"}"#)).shown(closed: false))
        XCTAssertFalse(HerdrMigration(j(#"{"legacy":3,"core":""}"#)).shown(closed: false))
    }

    func testNothingLeftAndNothingRunShowsNothing() {
        XCTAssertFalse(HerdrMigration(j(#"{"legacy":0,"core":"running"}"#)).shown(closed: false))
    }

    func testRunningShowsProgressAndNoButton() {
        let m = HerdrMigration(j(#"{"legacy":3,"core":"running","state":{"running":true,"total":3,"done":1,"moved":1,"current":"fix tests"}}"#))
        XCTAssertTrue(m.running)
        XCTAssertNil(m.button)
        XCTAssertEqual(m.detail, "fix tests")
    }

    func testOnceAskedTheBusyOnesWaitAndTheStuckAreListed() {
        let m = HerdrMigration(j(#"{"legacy":3,"core":"running","auto":true,"stuck":[{"pane_id":"p1","title":"pi","reason":"unsupported"}],"state":{"running":false,"total":3,"done":3,"moved":0,"finished_at":1}}"#))
        XCTAssertEqual(m.waiting, 2)
        XCTAssertNil(m.button)
        XCTAssertTrue(m.showsLeft)
        XCTAssertEqual(m.left.map(\.paneID), ["p1"])
    }

    func testAllMoved() {
        let m = HerdrMigration(j(#"{"legacy":0,"core":"running","state":{"running":false,"total":2,"done":2,"moved":2,"finished_at":1}}"#))
        XCTAssertTrue(m.allMoved)
        XCTAssertTrue(m.shown(closed: false))
        XCTAssertNil(m.button)
    }

    func testMoved() {
        let m = HerdrMoved(j(#"{"type":"moved","moved":{"from_pane":"a","from_tab":"t1","from_workspace":"w1","to_pane":"b","to_tab":"t2","to_workspace":"w2"}}"#))
        XCTAssertEqual(m?.toTab, "t2")
        XCTAssertNil(HerdrMoved(j(#"{"type":"moved","moved":{"from_pane":"a"}}"#)))
    }
}
