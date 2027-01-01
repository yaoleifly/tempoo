import XCTest

/// Moving every chat between the herdr TUI and Herdr Core (X: @darkodeve):
/// it asks first, and there is a way back. PNGs go to DESIGN_SHOTS_DIR.
@MainActor
final class HerdrMoveAllUITests: XCTestCase {
    private var app: XCUIApplication!
    private var log = ""

    private func save(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(_ move: String, _ language: String = "en") {
        log = NSTemporaryDirectory() + "moveall-\(UUID().uuidString).log"
        app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_SCREEN": "herdr",
                                 "ALMA_DEV_HERDR_PROMPT_LOG": log, "ALMA_DEV_HERDR_MOVE": move]
        app.launchArguments += ["-AppleLanguages", "(\(language))", "-AppleLocale", language == "en" ? "en_US" : "zh_CN",
                                "-agents.migrateClosed", ""]
        app.launch()
    }

    private func button(_ title: String) -> XCUIElement { app.buttons[title].firstMatch }
    private var asked: String { (try? String(contentsOfFile: log, encoding: .utf8)) ?? "" }

    private func waitAsked(_ words: String) {
        let sent = XCTNSPredicateExpectation(predicate: NSPredicate { [self] _, _ in
            MainActor.assumeIsolated { asked.contains(words) }
        }, object: nil)
        XCTAssertEqual(XCTWaiter.wait(for: [sent], timeout: 10), .completed, "the computer wasn't asked for \(words)")
    }

    func testMovingIntoHerdrCoreAsksFirst() {
        launch("tui")
        XCTAssertTrue(button("Move to Herdr Core…").waitForExistence(timeout: 30), "no note")
        save("move-1-note")
        button("Move to Herdr Core…").tap()
        let alert = app.alerts.firstMatch
        XCTAssertTrue(alert.waitForExistence(timeout: 5), "it didn't ask")
        sleep(1)
        save("move-2-asks")
        XCTAssertTrue(alert.label.contains("Move 3 chats to Herdr Core?"), alert.label)
        alert.buttons["Cancel"].tap()
        sleep(1)
        XCTAssertEqual(asked, "", "Cancel moved the chats")
        button("Move to Herdr Core…").tap()
        XCTAssertTrue(alert.waitForExistence(timeout: 5))
        alert.buttons["Move"].tap()
        waitAsked("migrate")
        XCTAssertTrue(button("Move back…").waitForExistence(timeout: 5), "no way back")
        save("move-3-moved")
    }

    func testMoreMovesEverythingBack() {
        launch("core")
        let more = app.descendants(matching: .any)["herdrMore"].firstMatch
        XCTAssertTrue(more.waitForExistence(timeout: 30), "no More")
        more.tap()
        XCTAssertTrue(button("This Computer").waitForExistence(timeout: 5), "no This Computer in More")
        button("This Computer").tap()
        XCTAssertTrue(button("Move All to herdr TUI…").waitForExistence(timeout: 5), "not in the menu")
        sleep(1)
        save("back-1-menu")
        button("Move All to herdr TUI…").tap()
        let alert = app.alerts.firstMatch
        XCTAssertTrue(alert.waitForExistence(timeout: 5), "it didn't ask")
        sleep(1)
        save("back-2-asks")
        alert.buttons["Move"].tap()
        waitAsked("move-to-tui")
        XCTAssertTrue(asked.contains("all"), asked)
        XCTAssertTrue(app.staticTexts["Moved 5 to the herdr TUI"].waitForExistence(timeout: 5), "the note doesn't say how it went")
        save("back-3-moved")
    }

    func testInChinese() {
        launch("core", "zh-Hans")
        XCTAssertTrue(button("移回去…").waitForExistence(timeout: 30), "no note")
        save("zh-1-note")
        button("移回去…").tap()
        XCTAssertTrue(app.alerts.firstMatch.waitForExistence(timeout: 5), "it didn't ask")
        sleep(1)
        save("zh-2-asks")
    }
}
