import XCTest

/// A phone's chat list laid out as the desktop sidebar (Discord: Alex): the
/// side switch on top, Settings and the layout at the foot, the search
/// field shown by a pull. PNGs go to DESIGN_SHOTS_DIR; skipped without it.
final class SidebarLikeShotsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private var dir: String? { ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] }

    private func shot(_ name: String) {
        guard let dir else { return }
        let png = XCUIScreen.main.screenshot().pngRepresentation
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? png.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    func testSidebarLikeList() throws {
        try XCTSkipIf(dir == nil, "no DESIGN_SHOTS_DIR")
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN"]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1"]
        app.launch()
        XCTAssertTrue(app.tabBars.buttons["Alma"].firstMatch.waitForExistence(timeout: 30), "tab bar")
        XCTAssertTrue(app.buttons["threadsSettings"].firstMatch.exists, "settings in the header")
        XCTAssertTrue(app.buttons["threadsLayout.recents"].firstMatch.exists, "the layouts' titles over the list")
        XCTAssertFalse(app.textFields["threadsSearch"].firstMatch.exists, "search hidden at first")
        sleep(1)
        shot("sidebar-list")
        let list = app.collectionViews.firstMatch.exists ? app.collectionViews.firstMatch : app.scrollViews.firstMatch
        let start = list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2))
        start.press(forDuration: 0.05, thenDragTo: list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.32)))
        XCTAssertTrue(app.textFields["threadsSearch"].firstMatch.waitForExistence(timeout: 5), "search shown by a pull")
        sleep(1)
        shot("sidebar-search")
        app.buttons["threadsLayout.projects"].firstMatch.tap()
        sleep(1)
        app.buttons["threadsProjectScope"].firstMatch.tap()
        sleep(1)
        shot("sidebar-projects-menu")
        app.terminate()
    }

    /// herdr's side laid out as the chats' (Discord: Alex): the computer's
    /// name on top, the switch, More and New Tab at the foot.
    func testHerdrSideLikeList() throws {
        try XCTSkipIf(dir == nil, "no DESIGN_SHOTS_DIR")
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN"]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_THREADS_HERDR": "1"]
        app.launch()
        XCTAssertTrue(app.tabBars.buttons["herdr"].firstMatch.waitForExistence(timeout: 30), "tab bar")
        sleep(1)
        shot("herdr-0-alma")
        app.tabBars.buttons["herdr"].firstMatch.tap()
        sleep(2)
        shot("herdr-1-list")
        XCTAssertTrue(app.buttons["herdrMore"].firstMatch.exists, "More in the header")
        XCTAssertTrue(app.buttons["herdrNewTab"].firstMatch.exists, "New Tab in the header")
        XCTAssertTrue(app.buttons["threadsSettings"].firstMatch.exists, "Settings in the header")
        XCTAssertFalse(app.textFields["herdrSearch"].firstMatch.exists, "search hidden at first")
        let list = app.collectionViews.firstMatch
        if list.exists {
            let start = list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.25))
            start.press(forDuration: 0.05, thenDragTo: list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.37)))
            sleep(1)
            XCTAssertTrue(app.textFields["herdrSearch"].firstMatch.waitForExistence(timeout: 5), "search shown by a pull")
            shot("herdr-2-search")
        }
        // The chats' switch stays in the tree under herdr's page: the one on screen.
        app.tabBars.buttons["Alma"].firstMatch.tap()
        sleep(1)
        XCTAssertTrue(app.buttons["threadsLayout.recents"].firstMatch.waitForExistence(timeout: 5), "back on the chats")
        shot("herdr-3-back")
        app.tabBars.buttons["herdr"].firstMatch.tap()
        sleep(1)
        app.buttons["herdrMore"].firstMatch.tap()
        sleep(1)
        shot("herdr-4-more")
        app.terminate()
    }
}
