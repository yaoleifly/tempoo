import XCTest

/// The Swarm panel by hand: its tabs, a long post opened and folded again,
/// and ending a worker, which asks first however it was asked for.
final class SwarmPanelUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }

    private func open(_ tab: String) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_PAIR": "alma://connect?u=http://127.0.0.1:9", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_SCREEN": "herdr",
            "ALMA_DEV_HERDR_OPEN": "p4", "ALMA_DEV_HERDR_SWARM": "1", "ALMA_DEV_SWARM_TAB": tab, "ALMA_DEV_CHRISTMAS": "1764600000",
        ]
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        XCTAssertTrue(app.staticTexts["Rate-limit uploads"].firstMatch.waitForExistence(timeout: 40), "no panel")
        return app
    }

    func testKillAsksFirst() {
        let app = open("members")
        let docs = app.descendants(matching: .any).matching(NSPredicate(format: "label BEGINSWITH 'docs'")).firstMatch
        XCTAssertTrue(docs.waitForExistence(timeout: 10), "no docs row")
        let ask = app.alerts["Kill docs?"]

        docs.press(forDuration: 1.2)
        let item = app.buttons["Kill docs"]
        XCTAssertTrue(item.waitForExistence(timeout: 5), "no Kill in the menu")
        item.tap()
        XCTAssertTrue(ask.waitForExistence(timeout: 5), "the menu's Kill didn't ask")
        shot("ios-swarm-kill-ask")
        ask.buttons["Cancel"].tap()
        XCTAssertTrue(ask.waitForNonExistence(timeout: 5), "Cancel left the question up")

        let w = app.windows.firstMatch.frame.width, y = docs.frame.midY
        let o = app.coordinate(withNormalizedOffset: .zero)
        o.withOffset(CGVector(dx: w - 30, dy: y)).press(
            forDuration: 0.05, thenDragTo: o.withOffset(CGVector(dx: w * 0.55, dy: y)), withVelocity: .default, thenHoldForDuration: 0.1)
        let swipe = app.buttons["Kill"]
        XCTAssertTrue(swipe.waitForExistence(timeout: 5), "no Kill after a swipe")
        shot("ios-swarm-kill-swipe")
        swipe.tap()
        XCTAssertTrue(ask.waitForExistence(timeout: 5), "the swipe's Kill didn't ask")
        ask.buttons["Cancel"].tap()
        XCTAssertTrue(docs.waitForExistence(timeout: 5), "docs went after Cancel")
    }

    func testTabsAndALongPost() {
        let app = open("overview")
        XCTAssertTrue(app.buttons["End swarm"].waitForExistence(timeout: 10), "no End swarm on Overview")
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Board'")).firstMatch.tap()
        XCTAssertTrue(app.buttons["All"].waitForExistence(timeout: 5), "no channel chips on Board")
        // A post is one element, so its More is pressed by where it is: at the
        // foot of the text. The board opens at its end; the brief is on top.
        let brief = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS 'Read docs/limits.md'")).firstMatch
        let screen = app.windows.firstMatch.frame
        for _ in 0..<5 where !(brief.exists && brief.frame.minY > 150) { app.swipeDown(velocity: .slow) }
        XCTAssertTrue(brief.exists, "no brief on top of the board")
        let foot = { app.coordinate(withNormalizedOffset: .zero).withOffset(CGVector(dx: brief.frame.minX + 62, dy: brief.frame.maxY - 18)) }
        let folded = brief.frame.height
        shot("ios-swarm-post-folded")
        foot().tap()
        let opened = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in brief.frame.height > folded + 40 }, object: nil)
        XCTAssertEqual(XCTWaiter().wait(for: [opened], timeout: 5), .completed, "More didn't open the post")
        shot("ios-swarm-post-open")
        for _ in 0..<3 where brief.frame.maxY > screen.maxY - 130 { app.swipeUp(velocity: .slow) }
        foot().tap()
        let closed = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in abs(brief.frame.height - folded) < 2 }, object: nil)
        XCTAssertEqual(XCTWaiter().wait(for: [closed], timeout: 5), .completed, "Show less didn't fold it")
        app.buttons["Graph"].tap()
        XCTAssertTrue(app.buttons["Replay"].waitForExistence(timeout: 5), "no Replay on Graph")
    }
}
