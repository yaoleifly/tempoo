import XCTest

/// Messages sent to an agent, at rest and while it works: each goes from the
/// composer to the chat, or waits in the queue and comes up from there
/// (postmortem/629). What each frame looks like is SendMotionTests' part and
/// the eye's; here, that every one of them is there once in the end.
@MainActor
final class HerdrSendMotionUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    func testOneAfterAnother() {
        run(["Move it up a line", "Then the release notes", "And tell me when it is out"], ["ALMA_DEV_HERDR_ECHO_BUSY": "22"], rest: 26)
    }

    func testTwoLines() {
        run(["Look at why the archive fails again and tell me which step breaks first",
             "Then write the release notes for it, with the names of those who reported it"], ["ALMA_DEV_HERDR_ECHO_BUSY": "14"], rest: 22)
    }

    /// The first message of an empty chat.
    func testFirst() { run(["Move it up a line"], ["ALMA_DEV_HERDR_ECHO_NEW": "1"]) }

    /// The agent never got it: the words are the field's again, and only there.
    func testNotSent() { failing(["Move it up a line"]) }
    func testNotSentTwoLines() { failing(["Look at why the archive fails again and tell me which step breaks first"]) }
    /// Before its bubble was even there.
    func testNotSentAtOnce() { failing(["Move it up a line"], after: "0.12") }
    /// From the queue over the composer.
    func testNotSentAtWork() {
        failing(["Move it up a line", "Then the release notes", "And tell me when it is out"], after: "1.2:tell me",
                ["ALMA_DEV_HERDR_ECHO": "queue", "ALMA_DEV_HERDR_ECHO_BUSY": "30"])
    }

    /// Edit on what waits: the words are the field's again, ahead of what is
    /// typed there, and wait nowhere any more.
    func testEditQueued() {
        let app = say(["Move it up a line", "Then the release notes"], ["ALMA_DEV_HERDR_ECHO_BUSY": "60"], rest: 2)
        shot("queued")
        let edit = app.buttons["agent.queued.edit"]
        XCTAssertTrue(edit.waitForExistence(timeout: 5), "no Edit")
        XCTAssertTrue(edit.isHittable)
        app.textViews.firstMatch.typeText("and tell me")
        edit.tap()
        XCTAssertTrue(edit.waitForNonExistence(timeout: 8))
        sleep(1)
        shot("back in the field")
        XCTAssertEqual(app.textViews.firstMatch.value as? String, "Then the release notes\nand tell me")
        XCTAssertEqual(app.staticTexts.matching(NSPredicate(format: "label == %@", "Then the release notes")).count, 0)
        XCTAssertTrue(app.keyboards.firstMatch.exists)
    }

    private func shot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }

    private func failing(_ words: [String], after: String = "1.2", _ more: [String: String] = [:]) {
        let app = say(words, ["ALMA_DEV_HERDR_ECHO": "1", "ALMA_DEV_HERDR_ECHO_FAIL": after].merging(more) { $1 }, rest: 4)
        XCTAssertEqual(app.textViews.firstMatch.value as? String, words.last)
        XCTAssertEqual(app.staticTexts.matching(NSPredicate(format: "label == %@", words.last!)).count, 0)
        XCTAssertEqual(app.state, .runningForeground)
    }

    /// The first message of a new chat: from its page to the agent's own.
    func testNewChat() { run(["Move it up a line"], Self.newChat, rest: 9) }

    /// In a worktree of its own, which takes a few steps more to make.
    func testNewWorktreeChat() {
        run(["Look at why the archive fails again and tell me which step breaks first"],
            Self.newChat.merging(["ALMA_DEV_HERDR_NEWTAB": "w1", "ALMA_DEV_HERDR_WT_MS": "3200"]) { $1 }, rest: 10)
    }

    /// The first try fails: what was said stays on the page, and the next
    /// message goes the same way.
    func testNewChatFails() {
        run(["Move it up a line", "Then the release notes"], Self.newChat.merging(["ALMA_DEV_HERDR_WT_FAIL": "1"]) { $1 }, rest: 9)
    }

    private static let newChat = ["ALMA_DEV_HERDR_OPEN": "", "ALMA_DEV_HERDR_SPLIT": "1", "ALMA_DEV_HERDR_NEWTAB": "w2", "ALMA_DEV_HERDR_ECHO_NEW": "1"]

    private func say(_ words: [String], _ more: [String: String], rest: UInt32) -> XCUIApplication {
        let app = XCUIApplication()
        let env = ["ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_HERDR_OPEN": "p3", "ALMA_DEV_HERDR_ECHO": "queue"].merging(more) { $1 }
            .filter { !$1.isEmpty }
        app.launchEnvironment = env
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        for (i, text) in words.enumerated() {
            let field = app.textViews.firstMatch.waitForExistence(timeout: i == 0 ? 30 : 2) ? app.textViews.firstMatch : app.textFields.firstMatch
            XCTAssertTrue(field.waitForExistence(timeout: 5), "no composer")
            field.tap()
            XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5), "no keyboard")
            field.typeText(text)
            if i == 0 { sleep(1) }
            let send = app.buttons.matching(NSPredicate(format: "identifier == 'composerSend' OR label == 'Send'")).firstMatch
            XCTAssertTrue(send.waitForExistence(timeout: 5), "no Send")
            send.tap()
            // The first sets the agent to work; the rest find it at it.
            if i == 0 { sleep(3) }
        }
        sleep(rest)
        return app
    }

    private func run(_ words: [String], _ more: [String: String] = [:], rest: UInt32 = 6) {
        let app = say(words, more, rest: rest)
        for text in words {
            let shown = app.staticTexts.matching(NSPredicate(format: "label == %@", text))
            // The keyboard is up, and the first ones may be past the top.
            XCTAssertLessThanOrEqual(shown.count, 1, text)
            if text == words.last { XCTAssertEqual(shown.count, 1, text) }
        }
        XCTAssertEqual(app.state, .runningForeground)
    }
}
