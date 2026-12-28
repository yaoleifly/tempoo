import XCTest

/// A new chat opens with the keyboard up and nothing to tap or drag to put
/// it away; an iPhone keyboard has no key for it. A button over the
/// composer's corner does, and goes with the keyboard.
@MainActor
final class ChatHideKeyboardUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }

    func testNewChatKeyboardHides() {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1"]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        let compose = app.buttons.matching(identifier: "threadsNewChat").firstMatch
        XCTAssertTrue(compose.waitForExistence(timeout: 30), "no New Chat button")
        compose.tap()

        let field = app.descendants(matching: .any).matching(identifier: "composerField").firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 15), "no composer")
        let hide = app.buttons.matching(identifier: "chatHideKeyboard").firstMatch
        XCTAssertFalse(hide.exists, "a hide button with no keyboard up")
        field.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5), "no keyboard")
        XCTAssertTrue(hide.waitForExistence(timeout: 3), "no Hide Keyboard button over the keyboard")
        XCTAssertTrue(hide.isHittable, "Hide Keyboard can't be tapped")
        // Above the composer, not under the keyboard.
        XCTAssertLessThan(hide.frame.maxY, app.keyboards.firstMatch.frame.minY)
        shot("keyboard up")

        hide.tap()
        let gone = NSPredicate(format: "exists == false")
        expectation(for: gone, evaluatedWith: app.keyboards.firstMatch)
        expectation(for: gone, evaluatedWith: hide)
        waitForExpectations(timeout: 5)
        shot("keyboard put away")

        // And it comes back with the keyboard.
        field.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5), "no keyboard the second time")
        XCTAssertTrue(hide.waitForExistence(timeout: 3), "no Hide Keyboard button the second time")

        // With words typed, the mic sits beside Hide Keyboard, above the
        // composer and away from Send, not at the field's end (Discord: Been).
        let mic = app.descendants(matching: .any).matching(identifier: "composerMic").firstMatch
        XCTAssertFalse(mic.exists, "a mic with nothing typed")
        field.typeText("hello")
        XCTAssertTrue(mic.waitForExistence(timeout: 3), "no mic once words are typed")
        XCTAssertTrue(mic.isHittable, "the mic can't be tapped")
        XCTAssertEqual(mic.frame.midY, hide.frame.midY, accuracy: 2, "the mic isn't in Hide Keyboard's row")
        XCTAssertLessThan(mic.frame.maxX, hide.frame.minX, "the mic isn't beside Hide Keyboard")
        XCTAssertLessThanOrEqual(mic.frame.maxY, field.frame.minY + 1, "the mic is still in the field")
        let send = app.buttons.matching(identifier: "composerSend").firstMatch
        if send.exists { XCTAssertFalse(mic.frame.intersects(send.frame), "the mic overlaps Send") }
        shot("mic beside hide keyboard")
    }

    /// The empty field has a mic of its own: one tap dictates into it, no
    /// word typed first (Discord: watsonldac).
    func testEmptyFieldMicDictates() {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_DICTATION_SAMPLE": "1"]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        let compose = app.buttons.matching(identifier: "threadsNewChat").firstMatch
        XCTAssertTrue(compose.waitForExistence(timeout: 30), "no New Chat button")
        compose.tap()

        let field = app.descendants(matching: .any).matching(identifier: "composerField").firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 15), "no composer")
        let mic = app.descendants(matching: .any).matching(identifier: "composerFieldMic").firstMatch
        XCTAssertTrue(mic.waitForExistence(timeout: 3), "no mic in the empty field")
        let send = app.buttons.matching(identifier: "composerSend").firstMatch
        if send.exists { XCTAssertFalse(mic.frame.intersects(send.frame), "the mic overlaps Send") }
        shot("mic in the empty field")

        // Words typed: the field's end is theirs, the mic goes above.
        field.tap()
        field.typeText("h")
        let gone = NSPredicate(format: "exists == false")
        expectation(for: gone, evaluatedWith: mic)
        waitForExpectations(timeout: 3)
        field.typeText(XCUIKeyboardKey.delete.rawValue)
        XCTAssertTrue(mic.waitForExistence(timeout: 3), "no mic once the field is empty again")

        // One tap: it listens, and nothing is sent.
        mic.tap()
        expectation(for: gone, evaluatedWith: field)
        waitForExpectations(timeout: 5)
        shot("dictating")
    }
}
