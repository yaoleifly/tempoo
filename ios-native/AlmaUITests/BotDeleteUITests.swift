import XCTest

/// A bot of the user's own can be deleted from the Bots & Rooms list
/// (X: @AXmake110 found no way to): a swipe shows Delete, a long press
/// shows Delete Bot, and both ask first. The default bot's menu has no delete.
final class BotDeleteUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }

    func testSwipeAndMenuDeleteAskFirst() {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "bots", "ALMA_DEV_NO_SAFE_MODE": "1"]
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()

        let writer = app.staticTexts["Writer"]
        XCTAssertTrue(writer.waitForExistence(timeout: 30), "no Writer row")
        let alma = app.staticTexts["Alma"].firstMatch
        XCTAssertTrue(alma.exists, "no Alma row")
        let almaRow = app.buttons["Alma, Default, @alma"]

        // Swipe → Delete → the question; Cancel keeps the bot.
        // Across the whole row, from its trailing edge: a swipe that starts
        // on the label alone can read as a tap.
        let w = app.windows.firstMatch.frame.width
        let y = writer.frame.midY + 8
        let from = app.coordinate(withNormalizedOffset: .zero).withOffset(CGVector(dx: w - 30, dy: y))
        let to = app.coordinate(withNormalizedOffset: .zero).withOffset(CGVector(dx: 60, dy: y))
        from.press(forDuration: 0.05, thenDragTo: to, withVelocity: .fast, thenHoldForDuration: 0.1)
        let swipeDelete = app.buttons["Delete"]
        XCTAssertTrue(swipeDelete.waitForExistence(timeout: 5), "no Delete after a swipe")
        shot("ios-bots-swipe-delete")
        swipeDelete.tap()
        let confirm = app.buttons["Delete Bot"]
        XCTAssertTrue(confirm.waitForExistence(timeout: 5), "no confirmation after swipe Delete")
        XCTAssertTrue(app.staticTexts["Delete “Writer”?"].exists, "confirmation doesn't name the bot")
        shot("ios-bots-delete-confirm")
        // The dialog is a popover with no Cancel: a tap outside it cancels.
        let title = app.staticTexts["Delete “Writer”?"]
        let cancel = app.buttons["Cancel"]
        if cancel.exists { cancel.tap() } else { app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.85)).tap() }
        let closed = XCTNSPredicateExpectation(predicate: NSPredicate(format: "exists == false"), object: title)
        XCTAssertEqual(XCTWaiter().wait(for: [closed], timeout: 5), .completed, "the question stayed up")
        XCTAssertTrue(writer.waitForExistence(timeout: 5), "Cancel deleted the bot")

        // Long press → Delete Bot → the question → Delete Bot removes it.
        writer.press(forDuration: 1.2)
        let menuDelete = app.buttons["Delete Bot"]
        XCTAssertTrue(menuDelete.waitForExistence(timeout: 5), "no Delete Bot in the context menu")
        shot("ios-bots-context-menu")
        menuDelete.tap()
        XCTAssertTrue(title.waitForExistence(timeout: 5), "no confirmation after the menu's Delete Bot")
        shot("ios-bots-menu-delete-confirm")
        app.buttons["Delete Bot"].firstMatch.tap()
        let gone = XCTNSPredicateExpectation(predicate: NSPredicate(format: "exists == false"), object: writer)
        XCTAssertEqual(XCTWaiter().wait(for: [gone], timeout: 5), .completed, "Writer still listed after Delete Bot")
        XCTAssertTrue(alma.exists, "the default bot went too")

        // The default bot's menu has no Delete Bot.
        almaRow.press(forDuration: 1.2)
        XCTAssertTrue(app.buttons["Open 1:1 Chat"].waitForExistence(timeout: 5), "no menu on the default bot")
        XCTAssertFalse(app.buttons["Delete Bot"].exists, "the default bot offers Delete Bot")
    }
}
