import XCTest

/// A row that others stand under has its fold button before what the row
/// says at its end, so the galaxies, dots and times of all rows stand on one
/// line down the list. The button only folds; the rest of the row opens the
/// chat, its very end too. Shots go to DESIGN_SHOTS_DIR when set.
@MainActor
final class FoldBeforeStatusUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func launch(_ env: [String: String], _ args: [String] = []) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_NO_SAFE_MODE": "1"].merging(env) { $1 }
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"] + args
        app.launch()
        return app
    }

    func testAgents() { agents("agents") }

    /// Very large text puts the row's end under its title; the button goes along.
    func testAgentsInVeryLargeText() {
        agents("agents-large", ["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityL"], large: true)
    }

    private func agents(_ name: String, _ args: [String] = [], large: Bool = false) {
        let app = launch(["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_HERDR_TREE": "1"], ["-agents.workspace", "w1"] + args)
        let fold = app.buttons["agentsParentFold:t4"].firstMatch, kid = app.staticTexts["Fix iPad scroll"].firstMatch
        XCTAssertTrue(fold.waitForExistence(timeout: 60), app.debugDescription)
        for _ in 0..<6 where fold.frame.maxY > app.frame.maxY - 80 { app.swipeUp(velocity: .slow) }
        sleep(2)
        if fold.label.hasPrefix("Show") { fold.tap(); sleep(1) }
        XCTAssertTrue(kid.exists)
        shot("\(name)-open")
        if !large { XCTAssertLessThan(fold.frame.maxX, app.frame.maxX - 36, "nothing stands after the fold button") }

        press(fold)
        XCTAssertTrue(kid.waitForNonExistence(timeout: 5), "the button didn't fold")
        sleep(1)
        shot("\(name)-folded")
        print("FOLD hittable=\(fold.isHittable) frame=\(fold.frame)")
        if !fold.isHittable { print("FOLDTREE", app.debugDescription) }
        // A finger on the folded pill unfolds, and folds again.
        press(fold)
        XCTAssertTrue(kid.waitForExistence(timeout: 5), "the pill didn't unfold")
        sleep(1)
        press(fold)
        XCTAssertTrue(kid.waitForNonExistence(timeout: 5), "the button didn't fold again")
        sleep(1)
        XCTAssertFalse(app.buttons["composerMore"].exists, "the button opened the chat")

        // Right of the button is the row again.
        fold.coordinate(withNormalizedOffset: CGVector(dx: 1, dy: 0.5)).withOffset(CGVector(dx: 16, dy: 0)).tap()
        let chat = app.buttons["composerMore"].firstMatch
        XCTAssertTrue(chat.waitForExistence(timeout: 10), "the row's end doesn't open the chat")
    }

    func testChats() {
        let app = launch(["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_THREADS_LED": "c2,c6", "ALMA_DEV_THREADS_WORKING": "c4"])
        // The row is one button to accessibility: the pill is where its count is.
        let row = app.buttons["threads.leadFold"].firstMatch, fold = row.staticTexts["2"].firstMatch, kid = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS 'Flaky UI tests'")).firstMatch
        XCTAssertTrue(fold.waitForExistence(timeout: 60), app.debugDescription)
        sleep(2)
        shot("chats-start")
        print("FOLD row=\(row.frame) pill=\(fold.frame)")
        let was = kid.exists
        XCTAssertLessThan(fold.frame.maxX, app.frame.maxX - 36, "nothing stands after the fold button")
        press(fold)
        sleep(1)
        shot("chats-flipped")
        XCTAssertNotEqual(kid.exists, was, "the button didn't fold")
        XCTAssertFalse(app.buttons["composerMore"].exists, "the button opened the chat")
        press(fold)
        sleep(1)
        XCTAssertEqual(kid.exists, was, "the button didn't fold back")

        // Right of the button is the row again.
        row.coordinate(withNormalizedOffset: CGVector(dx: 1, dy: 0.5)).withOffset(CGVector(dx: -28, dy: 0)).tap()
        XCTAssertTrue(app.buttons["composerMore"].firstMatch.waitForExistence(timeout: 10), "the row's end doesn't open the chat")
    }

    /// A finger on the middle of `e`, whatever accessibility says is there.
    private func press(_ e: XCUIElement) {
        e.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).tap()
    }

    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }
}
