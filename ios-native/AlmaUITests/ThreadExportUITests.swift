import XCTest

/// Export in a chat's More menu (X: @Karmiator): both kinds are offered,
/// and one opens the system's share sheet. PNGs go to DESIGN_SHOTS_DIR.
final class ThreadExportUITests: XCTestCase {
    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    func testExportInTheMoreMenu() {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_THREADS_OPEN": "c2", "ALMA_DEV_CONTEXT": "42", "ALMA_DEV_THREADS_LIVE": "50",
                                 "ALMA_DEV_NO_SAFE_MODE": "1"]
        app.launchArguments = ["-AppleLanguages", "(en)"]
        app.launch()
        let more = app.buttons["composerMore"]
        XCTAssertTrue(more.waitForExistence(timeout: 30))
        sleep(1)
        more.tap()
        sleep(1)
        shot("more")
        let export = app.buttons["Export"].firstMatch
        XCTAssertTrue(export.waitForExistence(timeout: 5))
        XCTAssertTrue(export.isEnabled)
        export.tap()
        sleep(1)
        shot("export")
        let words = app.buttons["Markdown"].firstMatch
        XCTAssertTrue(words.waitForExistence(timeout: 5))
        XCTAssertTrue(app.buttons["Markdown with thinking and tools"].exists)
        words.tap()
        // The system's share sheet, with the file by its name.
        let sheet = app.otherElements["ActivityListView"].firstMatch
        XCTAssertTrue(sheet.waitForExistence(timeout: 15))
        sleep(1)
        shot("share")
        XCTAssertFalse(app.staticTexts["Couldn't export the chat"].exists)
    }
}
