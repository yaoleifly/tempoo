import XCTest

/// The steps of a turn still going fold to their line on a tap, and open on
/// the next (X: @elespitter: the chevron turned and the Bash rows stayed),
/// and Settings → Tool calls and Fold thinking say how they start. PNGs to
/// DESIGN_SHOTS_DIR.
@MainActor
final class HerdrStepsFoldUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func save(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        sleep(1)
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(_ env: [String: String], language: String = "en") -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_NO_SAFE_MODE": "1"].merging(env) { $1 }
        app.launchArguments += ["-AppleLanguages", "(\(language))", "-AppleLocale", language == "en" ? "en_US" : "zh_CN"]
        app.launch()
        return app
    }

    /// The run p4's turn is on, by its words: an earlier turn has one too,
    /// and the buttons don't come in the order they stand in.
    private func liveSteps(_ app: XCUIApplication) -> XCUIElement {
        let live = app.buttons.matching(NSPredicate(format: "identifier == 'agent.steps' AND label CONTAINS 'read 1 file'")).firstMatch
        XCTAssertTrue(live.waitForExistence(timeout: 30))
        sleep(1)
        return live
    }

    /// The run's Bash and Grep rows. Its Edit, still going, has the bar over
    /// the composer say Edit too, and every reply has a Read Aloud.
    private func rows(_ app: XCUIApplication) -> Int {
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Bash' OR label BEGINSWITH 'Grep'"))
            .allElementsBoundByIndex.filter { $0.identifier != "agent.steps" }.count
    }

    func testALiveRunFoldsAndOpens() {
        let app = launch(["ALMA_DEV_HERDR_OPEN": "p4"])
        let steps = liveSteps(app)
        XCTAssertEqual(rows(app), 2, "the latest steps are there")
        save("fold-1-live")
        steps.tap()
        sleep(1)
        XCTAssertEqual(rows(app), 0, "folded, no step is left under the line")
        save("fold-2-live-folded")
        liveSteps(app).tap()
        sleep(1)
        XCTAssertEqual(rows(app), 2)
        save("fold-3-live-open")
        liveSteps(app).tap()
        sleep(1)
        XCTAssertEqual(rows(app), 0)
    }

    func testStepsStartFolded() {
        let app = launch(["ALMA_DEV_HERDR_OPEN": "p4", "ALMA_DEV_HERDR_FOLD": "never"])
        let steps = liveSteps(app)
        XCTAssertEqual(rows(app), 0)
        save("fold-4-never")
        steps.tap()
        sleep(1)
        XCTAssertEqual(rows(app), 2)
    }

    func testStepsStartOpen() {
        let app = launch(["ALMA_DEV_HERDR_OPEN": "p4", "ALMA_DEV_HERDR_FOLD": "always"])
        _ = liveSteps(app)
        XCTAssertGreaterThanOrEqual(rows(app), 2)
        save("fold-5-always")
        app.swipeDown()
        save("fold-6-always-up")
    }

    private func openRows(_ app: XCUIApplication) -> (tools: XCUIElement, thinking: XCUIElement) {
        let tools = app.buttons["settings.toolCalls"].firstMatch
        let thinking = app.switches["settings.foldThinking"].firstMatch
        XCTAssertTrue(app.collectionViews.firstMatch.waitForExistence(timeout: 30))
        for _ in 0..<12 where !(thinking.exists && thinking.isHittable) { app.swipeUp(velocity: .slow) }
        XCTAssertTrue(tools.exists)
        XCTAssertTrue(thinking.exists)
        return (tools, thinking)
    }

    func testTheSettings() {
        let app = launch(["ALMA_DEV_HERDR_SETTINGS": "1", "ALMA_DEV_HERDR_PAIRED": "1", "ALMA_DEV_HERDR_FOLD": "auto"])
        let (tools, thinking) = openRows(app)
        save("settings-1-en")
        tools.tap()
        let folded = app.buttons["Folded"].firstMatch
        XCTAssertTrue(folded.waitForExistence(timeout: 5))
        XCTAssertTrue(app.buttons["Automatic"].firstMatch.exists)
        XCTAssertTrue(app.buttons["Expanded"].firstMatch.exists)
        save("settings-2-en-menu")
        folded.tap()
        sleep(1)
        XCTAssertTrue((tools.label + (tools.value as? String ?? "")).contains("Folded"), "\(tools.label) \(tools.value ?? "")")
        XCTAssertEqual(thinking.value as? String, "0")
        thinking.switches.firstMatch.exists ? thinking.switches.firstMatch.tap() : thinking.tap()
        sleep(1)
        XCTAssertEqual(thinking.value as? String, "1")
        save("settings-3-en-changed")
    }

    func testTheSettingsInChinese() {
        let app = launch(["ALMA_DEV_HERDR_SETTINGS": "1", "ALMA_DEV_HERDR_PAIRED": "1", "ALMA_DEV_HERDR_FOLD": "auto"], language: "zh-Hans")
        let (tools, _) = openRows(app)
        tools.tap()
        XCTAssertTrue(app.buttons["折叠"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertTrue(app.buttons["展开"].firstMatch.exists)
        save("settings-4-zh-menu")
    }

    func testAChangeTheComputerDidntTake() {
        let app = launch(["ALMA_DEV_HERDR_SETTINGS": "1", "ALMA_DEV_HERDR_PAIRED": "1", "ALMA_DEV_HERDR_FOLD": "auto", "ALMA_DEV_HERDR_SETTINGS_FAIL": "1"])
        let (_, thinking) = openRows(app)
        thinking.switches.firstMatch.exists ? thinking.switches.firstMatch.tap() : thinking.tap()
        XCTAssertTrue(app.alerts["Couldn't save"].waitForExistence(timeout: 5))
        save("settings-5-en-failed")
        app.alerts.buttons["OK"].tap()
        sleep(1)
        XCTAssertEqual(thinking.value as? String, "0", "the switch is back")
    }
}
