import XCTest

/// Done, by finger, against a stand-in Mac (ALMA_DEV_SCREEN=herdr): a chat
/// that has stopped is swiped there, Undo and Back to List bring it back, and
/// one still at work offers no Done. Shots go to DESIGN_SHOTS_DIR when set.
final class HerdrDoneUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        let png = XCUIScreen.main.screenshot().pngRepresentation
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? png.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(_ env: [String: String] = [:]) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_NO_SAFE_MODE": "1"].merging(env) { $1 }
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        XCTAssertTrue(app.staticTexts["Fix the iOS archive"].firstMatch.waitForExistence(timeout: 60))
        sleep(2)
        return app
    }

    /// Slides a row to the right by its title, far enough for its buttons but
    /// not for the first of them to go off by itself.
    private func slide(_ row: XCUIElement) {
        let from = row.coordinate(withNormalizedOffset: CGVector(dx: 0.1, dy: 0.5))
        from.press(forDuration: 0.05, thenDragTo: from.withOffset(CGVector(dx: 150, dy: 0)), withVelocity: 500, thenHoldForDuration: 0.1)
    }

    func testDoneUndoAndBackToList() throws {
        let app = launch()
        let row = app.staticTexts["Release notes"].firstMatch
        let header = app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Done'")).firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 10))
        XCTAssertFalse(header.exists, "a Done section with nothing in it")

        slide(row)
        let done = app.buttons["Done"].firstMatch
        XCTAssertTrue(done.waitForExistence(timeout: 5), "no Done in the row's swipe")
        shot("done-1-swipe")
        done.tap()
        XCTAssertTrue(app.staticTexts["Marked as Done"].firstMatch.waitForExistence(timeout: 5), "no note")
        XCTAssertTrue(row.waitForNonExistence(timeout: 5), "still in the list")
        shot("done-2-note")
        app.buttons["Undo"].firstMatch.tap()
        XCTAssertTrue(row.waitForExistence(timeout: 5), "Undo didn't bring it back")

        slide(row)
        XCTAssertTrue(done.waitForExistence(timeout: 5))
        done.tap()
        XCTAssertTrue(row.waitForNonExistence(timeout: 5))
        for _ in 0..<4 where !(header.exists && header.isHittable) { app.swipeUp() }
        XCTAssertTrue(header.waitForExistence(timeout: 5), "no Done section")
        shot("done-3-folded")
        header.tap()
        XCTAssertTrue(row.waitForExistence(timeout: 5), "not under Done")
        app.swipeUp()
        sleep(1)
        shot("done-4-open")
        row.press(forDuration: 1)
        let back = app.buttons["Back to List"].firstMatch
        XCTAssertTrue(back.waitForExistence(timeout: 5), "no way back in the menu")
        sleep(1)
        shot("done-5-menu")
        back.tap()
        XCTAssertTrue(header.waitForNonExistence(timeout: 5), "the section stayed with nothing in it")
        XCTAssertTrue(row.waitForExistence(timeout: 5), "not back in the list")
    }

    func testNoDoneWhileItWorksOrOnAnOlderMac() throws {
        var app = launch()
        slide(app.staticTexts["Flaky UI tests"].firstMatch)
        XCTAssertTrue(app.buttons["Later"].firstMatch.waitForExistence(timeout: 5), "the swipe didn't open")
        XCTAssertFalse(app.buttons["Done"].firstMatch.exists, "Done for a chat at work")
        app.terminate()

        app = launch(["ALMA_DEV_HERDR_DONE": "none"])
        slide(app.staticTexts["Release notes"].firstMatch)
        XCTAssertTrue(app.buttons["Later"].firstMatch.waitForExistence(timeout: 5), "the swipe didn't open")
        XCTAssertFalse(app.buttons["Done"].firstMatch.exists, "Done on a Mac that keeps none")
    }
}
