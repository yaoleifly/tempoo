import XCTest

/// A lead's thread opened in the sheet (docs/lead.md, The thread's ask): the
/// card says what it asks, a tap opens the thread there, and an option
/// answers it. ALMA_DEV_LEAD=1 answers the lead routes. Shots go to
/// DESIGN_SHOTS_DIR when it is set.
final class LeadThreadUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        let png = XCUIScreen.main.screenshot().pngRepresentation
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? png.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(sheet: String, _ env: [String: String] = [:], zh: Bool = false, dark: Bool = false) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_LEAD": "1",
                                 "ALMA_DEV_LEAD_SHEET": sheet, "ALMA_DEV_HERDR_OPEN": "p1"]
            .merging(env) { $1 }
        app.launchArguments = zh ? ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN"] : ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        if dark { app.launchArguments += ["-appearance", "dark"] }
        app.launch()
        return app
    }

    func testAnswersFromTheSheet() throws {
        let app = launch(sheet: "lead")
        let card = app.staticTexts["The archive step needs the App Store Connect key. Which one should CI use?"].firstMatch
        XCTAssertTrue(card.waitForExistence(timeout: 20), "the card doesn't say what the thread asks")
        sleep(1)
        shot("lead-list")
        card.tap()

        let ask = app.otherElements["leadAsk"].firstMatch
        XCTAssertTrue(ask.waitForExistence(timeout: 10), "the thread didn't open in the sheet")
        XCTAssertTrue(app.buttons["leadPR"].firstMatch.waitForExistence(timeout: 5))
        sleep(1)
        shot("lead-thread-question")

        app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "A new key for CI")).firstMatch.tap()
        XCTAssertTrue(ask.waitForNonExistence(timeout: 10), "the answered question stays")
        sleep(1)
        shot("lead-thread-answered")
        // Not brought back by the polls that follow.
        sleep(5)
        XCTAssertFalse(ask.exists)
    }

    /// A try that went nowhere leaves the lead for good, once asked (X: @T_t__biu).
    func testDeletesAThread() throws {
        let app = launch(sheet: "lead", ["ALMA_DEV_LEAD_ASK": "none"])
        let card = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", "Profile the cold start")).firstMatch
        XCTAssertTrue(card.waitForExistence(timeout: 20))
        for _ in 0..<4 where !card.isHittable { app.swipeUp() }
        card.press(forDuration: 1)
        let item = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Delete")).firstMatch
        XCTAssertTrue(item.waitForExistence(timeout: 5), "the menu has no Delete")
        sleep(1)
        shot("lead-delete-menu")
        item.tap()
        let alert = app.alerts.firstMatch
        XCTAssertTrue(alert.waitForExistence(timeout: 5))
        XCTAssertTrue(alert.label.contains("Profile the cold start"), alert.label)
        sleep(1)
        shot("lead-delete-alert")
        alert.buttons["Delete"].firstMatch.tap()
        XCTAssertTrue(card.waitForNonExistence(timeout: 10), "the deleted thread stays")
        sleep(1)
        shot("lead-deleted")
    }

    func testOwnWords() throws {
        let app = launch(sheet: "thread", ["ALMA_DEV_LEAD_ASK": "multi"])
        XCTAssertTrue(app.otherElements["leadAsk"].firstMatch.waitForExistence(timeout: 20))
        let submit = app.buttons["leadAskSubmit"].firstMatch
        XCTAssertTrue(submit.waitForExistence(timeout: 5))
        XCTAssertFalse(submit.isEnabled)
        shot("lead-thread-multi")
        let own = app.descendants(matching: .any).matching(identifier: "leadAskOwn").firstMatch
        own.tap()
        own.typeText("The team key")
        sleep(1)
        shot("lead-thread-multi-typing")
        app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "iPad")).firstMatch.tap()
        XCTAssertTrue(submit.isEnabled)
        submit.tap()
        XCTAssertTrue(app.otherElements["leadAsk"].firstMatch.waitForNonExistence(timeout: 10))
    }

    /// An Alma from before this: the card goes to the chat, as it did.
    func testOlderAlmaOpensTheChat() throws {
        let app = launch(sheet: "lead", ["ALMA_DEV_LEAD_OLD": "1"])
        let card = app.staticTexts["Fix the iOS archive on CI"].firstMatch
        XCTAssertTrue(card.waitForExistence(timeout: 20))
        card.tap()
        XCTAssertTrue(card.waitForNonExistence(timeout: 10), "the sheet stayed")
    }

    /// Threads at rest say where their pull requests stand; one whose CI
    /// still fails is first, and says so opened too.
    func testPullRequests() throws {
        for (name, zh, dark) in [("light", false, false), ("dark", true, true)] {
            let app = launch(sheet: "lead", ["ALMA_DEV_LEAD_PULLS": "1"], zh: zh, dark: dark)
            let failed = app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", zh ? "CI 仍未通过" : "CI still fails")).firstMatch
            let card = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", zh ? "CI 仍未通过" : "CI still fails")).firstMatch
            XCTAssertTrue(card.waitForExistence(timeout: 20) || failed.exists, "the card doesn't say why it waits")
            sleep(1)
            shot("lead-pulls-\(name)")
            (card.exists ? card : failed).tap()
            XCTAssertTrue(app.buttons["leadPR"].firstMatch.waitForExistence(timeout: 10))
            sleep(1)
            shot("lead-pull-thread-\(name)")
            app.terminate()
        }
    }

    func testLooks() throws {
        for (name, env, zh, dark) in [
            ("approval", ["ALMA_DEV_LEAD_ASK": "approval"], true, false),
            ("screen", ["ALMA_DEV_LEAD_ASK": "screen"], false, true),
            ("none", ["ALMA_DEV_LEAD_ASK": "none"], true, true),
        ] {
            let app = launch(sheet: "thread", env, zh: zh, dark: dark)
            XCTAssertTrue(app.buttons["leadOpenThread"].firstMatch.waitForExistence(timeout: 20))
            sleep(2)
            shot("lead-thread-\(name)")
            app.terminate()
        }
    }
}
