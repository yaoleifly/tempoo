import XCTest

/// Alma's home on an iPhone Duo stands six buttons down the rail, and the
/// rail has room for four or five. What doesn't fit goes into the system's
/// "…", which leaves out a button that has only a glyph: Running tasks and
/// About you were bare pictures, so the "…" was there with nothing in it,
/// and a tap on it did nothing (yetone: "点击这个没有反应"; postmortem 643).
/// Run on an iPhone Duo simulator; shots go to DESIGN_SHOTS_DIR.
final class DuoRailHomeMoreUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private static let all = ["Chat", "Today", "Routines", "Bots & Rooms", "Running tasks", "About you"]

    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func rail(_ app: XCUIApplication, _ name: String) -> [XCUIElement] {
        let window = app.windows.firstMatch.frame
        let found = app.buttons.allElementsBoundByIndex.filter {
            $0.exists && $0.frame.width > 10 && $0.frame.minX >= window.maxX - 90 && $0.frame.maxX <= window.maxX + 1 && $0.frame.minY > 0
        }
        print("DUOHOME \(name) window=\(window) rail=\(found.map { "\($0.label)@\(Int($0.frame.minY))-\(Int($0.frame.maxY))" })")
        return found
    }

    /// Every one of the six is on the rail, or named in its "…".
    private func checkReachable(_ app: XCUIApplication, _ name: String) {
        sleep(2)
        let buttons = rail(app, name)
        shot("duo-home-\(name)")
        let onRail = Set(buttons.map { $0.label })
        let folded = Self.all.filter { !onRail.contains($0) }
        guard let more = buttons.first(where: { $0.label == "More" }) else {
            XCTAssertEqual(folded, [], "\(name): not on the rail, and there is no …")
            return
        }
        more.tap()
        sleep(1)
        shot("duo-home-\(name)-more")
        print("DUOHOME \(name) folded=\(folded) shown=\(app.buttons.allElementsBoundByIndex.filter { $0.exists }.map { $0.label })")
        for label in folded {
            XCTAssertTrue(app.buttons[label].firstMatch.exists, "\(name): \(label) is neither on the rail nor in the …")
        }
    }

    private func launch() -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1",
                                 "ALMA_DEV_THREADS_PERSONAL": "1", "ALMA_DEV_PERSONAL_FILL": "run"]
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-appearance", "dark", "-home.personal", "YES", "-chat.water", "NO"]
        app.launch()
        return app
    }

    func testWhatTheRailFoldsIsInItsMenu() throws {
        let app = launch()
        let field = app.textViews.firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 40), "no composer")
        sleep(2)
        try XCTSkipIf(!rail(app, "start").contains { $0.label == "Chat" }, "an iPhone Duo's rail")
        checkReachable(app, "chat")

        // A row of the menu does what its button does.
        let about = app.buttons["About you"].firstMatch
        if about.exists {
            about.tap()
            sleep(2)
            shot("duo-home-about")
            XCTAssertFalse(app.textViews.firstMatch.isHittable, "About you didn't open")
        }
        app.terminate()
    }
}
