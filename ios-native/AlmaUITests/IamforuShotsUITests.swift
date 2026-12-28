import XCTest

/// Screens of the X @iamforu_ round, for review: Settings → Providers
/// (against a scratch server: SHOTS_BASE, as a TEST_RUNNER_ variable), her
/// conversation's held menu, the list's sort, and the model picker over a
/// router whose models share names. Each shot is an attachment.
final class IamforuShotsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private func shot(_ app: XCUIApplication, _ name: String) {
        let a = XCTAttachment(screenshot: app.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }

    private func launch(_ env: [String: String], _ args: [String] = []) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"] + args
        app.launchEnvironment = ["ALMA_DEV_NO_SAFE_MODE": "1"].merging(env) { $1 }
        app.launch()
        for label in ["Allow", "Don’t Allow", "Don't Allow"] {
            let b = XCUIApplication(bundleIdentifier: "com.apple.springboard").alerts.buttons[label].firstMatch
            if b.waitForExistence(timeout: 3) { b.tap(); break }
        }
        return app
    }

    private var base: String? { ProcessInfo.processInfo.environment["SHOTS_BASE"] }

    func testProviders() throws {
        let base = try XCTUnwrap(base, "SHOTS_BASE not set")
        let app = launch(["ALMA_DEV_BASE_URL": base, "ALMA_DEV_SCREEN": "settings"])
        let row = app.descendants(matching: .any).matching(identifier: "settings.providers").firstMatch
        XCTAssertTrue(app.buttons["Done"].waitForExistence(timeout: 30), "no Settings")
        sleep(2)
        for _ in 0..<12 where !(row.exists && row.isHittable) { app.swipeUp(velocity: .slow) }
        XCTAssertTrue(row.waitForExistence(timeout: 5), "no Providers row in Settings")
        shot(app, "1-settings")
        row.tap()
        let mock = app.staticTexts["MockLLM"].firstMatch
        XCTAssertTrue(mock.waitForExistence(timeout: 15), "MockLLM not listed")
        sleep(1)
        shot(app, "2-providers")
        mock.tap()
        sleep(2)
        shot(app, "3-provider-detail")
        app.swipeUp()
        sleep(1)
        shot(app, "4-provider-detail-models")
        app.navigationBars.buttons.element(boundBy: 0).tap()
        sleep(1)
        let add = app.buttons["Add Provider"].firstMatch
        XCTAssertTrue(add.waitForExistence(timeout: 5), "no Add Provider")
        add.tap()
        sleep(2)
        shot(app, "5-add-provider")
    }

    func testPersonalMenuAndSort() throws {
        let app = launch(["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_PERSONAL_FILL": "run"])
        let tabs = app.descendants(matching: .any).matching(identifier: "personal.tabSwitch").firstMatch
        XCTAssertTrue(tabs.waitForExistence(timeout: 30), "her page never showed")
        sleep(3)
        // Her face sits on the switch, 72pt across.
        let f = tabs.frame
        app.coordinate(withNormalizedOffset: .zero).withOffset(CGVector(dx: f.midX, dy: f.minY - 30))
            .press(forDuration: 1.2)
        XCTAssertTrue(app.buttons["New Chat"].waitForExistence(timeout: 5), "her held menu has no New Chat")
        sleep(1)
        shot(app, "6-personal-menu")
        app.terminate()

        let list = launch(["ALMA_DEV_SCREEN": "threads"], ["-threads.layout", "projects"])
        let layout = list.buttons["threadsProjectScope"].firstMatch
        XCTAssertTrue(layout.waitForExistence(timeout: 30), "no projects menu")
        sleep(2)
        layout.tap()
        let sort = list.buttons["Sort Chats"].firstMatch
        XCTAssertTrue(sort.waitForExistence(timeout: 5), "no Sort Chats in the projects menu")
        sleep(1)
        shot(list, "7-projects-menu")
        sort.tap()
        sleep(1)
        shot(list, "8-sort-projects")
    }

    func testModelPickerSources() {
        let app = launch(["ALMA_DEV_SCREEN": "models", "ALMA_DEV_MODELS_ROUTER": "1"])
        sleep(4)
        shot(app, "9-models")
        app.swipeUp()
        sleep(1)
        shot(app, "10-models-router")
    }
}
