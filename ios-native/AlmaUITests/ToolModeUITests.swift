import XCTest

/// The permission mode of one of Alma's own chats, in the composer: behind
/// More while the chat asks, a button of its own once it doesn't. And what
/// Settings shows first. Shots go to DESIGN_SHOTS_DIR when it is set.
final class ToolModeUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ name: String) {
        sleep(1)
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(_ env: [String: String], zh: Bool = false, dark: Bool = false) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_PAIR": "alma://connect?u=http://127.0.0.1:9"].merging(env) { $1 }
        app.launchArguments = zh ? ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN"] : ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        if dark { app.launchArguments += ["-appearance", "dark"] }
        app.launch()
        return app
    }

    func testAskSitsBehindMore() throws {
        let app = launch(["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_THREADS_OPEN": "c2", "ALMA_DEV_THREADS_FILES": "1", "ALMA_DEV_TOOL_MODE": "ask"])
        let more = app.buttons["composerMore"].firstMatch
        XCTAssertTrue(more.waitForExistence(timeout: 20))
        XCTAssertFalse(app.buttons["composerPermission"].exists)
        more.tap()
        let row = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Permission mode")).firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 5), "More has no permission mode")
        shot("tm-more")
    }

    func testOtherModesShowTheirOwnButton() throws {
        let app = launch(["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_THREADS_OPEN": "c2", "ALMA_DEV_THREADS_FILES": "1", "ALMA_DEV_TOOL_MODE": "auto"], zh: true, dark: true)
        let button = app.buttons["composerPermission"].firstMatch
        XCTAssertTrue(button.waitForExistence(timeout: 20))
        button.tap()
        XCTAssertTrue(app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "完全授权")).firstMatch.waitForExistence(timeout: 5))
        shot("tm-auto")
    }

    func testTheDefaultIsInSettings() throws {
        let app = launch(["ALMA_DEV_SCREEN": "settings", "ALMA_DEV_TOOL_MODE": "auto"], zh: true)
        let row = app.descendants(matching: .any).matching(identifier: "settings.defaultPermissionMode").firstMatch
        for _ in 0..<6 where !(row.exists && row.isHittable) { app.swipeUp(velocity: .slow) }
        XCTAssertTrue(row.exists, "no default permission mode")
        shot("tm-default")
        row.tap()
        XCTAssertTrue(app.buttons["完全授权"].firstMatch.waitForExistence(timeout: 5))
        shot("tm-default-menu")
    }

    func testQuotaAndUsageOpenWithSettings() throws {
        let app = launch(["ALMA_DEV_SCREEN": "settings"], zh: true)
        for id in ["settings.quota", "settings.usage"] {
            let row = app.descendants(matching: .any).matching(identifier: id).firstMatch
            XCTAssertTrue(row.waitForExistence(timeout: 20), id)
            XCTAssertLessThan(row.frame.maxY, app.windows.firstMatch.frame.height / 2, "\(id) isn't at the top")
        }
        shot("tm-settings")
    }
}
