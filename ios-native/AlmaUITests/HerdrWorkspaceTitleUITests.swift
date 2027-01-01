import XCTest

/// The agents list with its workspaces in the title (agents.workspaceStyle
/// title, the default) against the stand-in Mac: the title's menu picks one
/// and goes back to all. PNGs go to DESIGN_SHOTS_DIR when it is set (pass it
/// as TEST_RUNNER_DESIGN_SHOTS_DIR).
final class HerdrWorkspaceTitleUITests: XCTestCase {
    private var dir: String? { ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] }

    override func setUp() { continueAfterFailure = false }

    func testPicksAWorkspace() { run("light") }

    func testPicksAWorkspaceInDark() throws {
        try XCTSkipIf(dir == nil, "no DESIGN_SHOTS_DIR")
        run("dark")
    }

    private func run(_ look: String) {
        let app = XCUIApplication()
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-agents.workspaceStyle", "title"]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_APPEARANCE": look]
        app.launch()
        let alma = app.staticTexts["Fix the iOS archive"].firstMatch
        let magpie = app.staticTexts["Ship relay 1.4"].firstMatch
        XCTAssertTrue(alma.waitForExistence(timeout: 60))
        XCTAssertTrue(magpie.exists)
        sleep(1)
        shot("title-all-\(look)")

        title(app, "Agents").tap()
        let pick = item(app, "magpie")
        XCTAssertTrue(pick.waitForExistence(timeout: 10), "the title's menu lists the workspaces")
        XCTAssertTrue(item(app, "New Workspace…").exists)
        sleep(1)
        shot("title-menu-\(look)")
        pick.tap()
        XCTAssertTrue(alma.waitForNonExistence(timeout: 10), "only the chosen workspace's chats stay")
        XCTAssertTrue(magpie.exists)
        sleep(1)
        shot("title-one-\(look)")

        app.buttons["More"].firstMatch.tap()
        XCTAssertTrue(item(app, "Group and Sort").waitForExistence(timeout: 10))
        sleep(1)
        shot("title-more-\(look)")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.9)).tap()
        sleep(1)

        title(app, "magpie").tap()
        let all = app.buttons["All"].firstMatch
        XCTAssertTrue(all.waitForExistence(timeout: 10))
        all.tap()
        XCTAssertTrue(alma.waitForExistence(timeout: 10), "All brings the others back")
        app.terminate()
    }

    /// The bar's title, whose button opens the menu: nothing else by that
    /// name is as near the top.
    private func title(_ app: XCUIApplication, _ name: String) -> XCUIElement {
        app.buttons.matching(NSPredicate(format: "label CONTAINS %@", name)).allElementsBoundByIndex
            .first { $0.frame.minY < 130 && $0.isHittable } ?? app.buttons[name].firstMatch
    }

    private func item(_ app: XCUIApplication, _ label: String) -> XCUIElement {
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", label)).firstMatch
    }

    private func shot(_ name: String) {
        guard let dir else { return }
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }
}
