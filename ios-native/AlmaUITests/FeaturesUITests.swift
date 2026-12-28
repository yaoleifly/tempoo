import XCTest

/// Settings → Features to Show against a scratch server (SHOTS_BASE, as a
/// TEST_RUNNER_ variable): a switch turned off there is off on the computer,
/// and its row is gone from the app (X: @Ecc1esia_).
final class FeaturesUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private func shot(_ app: XCUIApplication, _ name: String) {
        let a = XCTAttachment(screenshot: app.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }

    private func hidden(_ base: String) throws -> [String] {
        let data = try Data(contentsOf: XCTUnwrap(URL(string: base + "/api/settings")))
        let json = try JSONSerialization.jsonObject(with: data) as? [String: Any]
        return (json?["general"] as? [String: Any])?["hiddenFeatures"] as? [String] ?? []
    }

    private func launch(_ base: String, _ screen: String, zh: Bool = false) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments = zh ? ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN"] : ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launchEnvironment = ["ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_BASE_URL": base, "ALMA_DEV_SCREEN": screen]
        app.launch()
        let springboard = XCUIApplication(bundleIdentifier: "com.apple.springboard")
        for label in ["Allow", "Don’t Allow", "Don't Allow"] {
            let b = springboard.alerts.buttons[label].firstMatch
            if b.waitForExistence(timeout: 2) { b.tap(); break }
        }
        return app
    }

    private func openFeatures(_ app: XCUIApplication) {
        let row = app.descendants(matching: .any).matching(identifier: "settings.features").firstMatch
        sleep(3)
        for _ in 0..<12 where !(row.exists && row.isHittable) { app.swipeUp(velocity: .slow) }
        XCTAssertTrue(row.waitForExistence(timeout: 5), "no Features to Show row in Settings")
        shot(app, "settings")
        row.tap()
        sleep(2)
    }

    func testASwitchTurnedOffHidesItsRow() throws {
        guard let base = ProcessInfo.processInfo.environment["SHOTS_BASE"] else { throw XCTSkip("SHOTS_BASE not set") }
        var app = launch(base, "threads")
        XCTAssertTrue(app.buttons["threadsNewBot"].firstMatch.waitForExistence(timeout: 30), "no bots over the list to begin with")
        shot(app, "list-all")
        app.terminate()

        app = launch(base, "settings")
        openFeatures(app)
        shot(app, "features")
        for id in ["bots", "terminal"] {
            let toggle = app.switches["features.\(id)"].firstMatch
            for _ in 0..<4 where !(toggle.exists && toggle.isHittable) { app.swipeUp(velocity: .slow) }
            XCTAssertEqual(toggle.value as? String, "1", "\(id) starts shown")
            // The control itself: a tap on the row's words does nothing.
            toggle.coordinate(withNormalizedOffset: CGVector(dx: 0.93, dy: 0.5)).tap()
            sleep(1)
            XCTAssertEqual(toggle.value as? String, "0", "\(id) stayed on")
        }
        shot(app, "features-two-off")
        XCTAssertEqual(try hidden(base).sorted(), ["bots", "terminal"], "the computer's list")
        app.terminate()

        app = launch(base, "threads")
        XCTAssertTrue(app.buttons["Recently Deleted"].firstMatch.waitForExistence(timeout: 30), "the list never came up")
        sleep(3)
        XCTAssertFalse(app.buttons["threadsNewBot"].firstMatch.exists, "the bots are still over the list")
        shot(app, "list-hidden")
        app.terminate()

        app = launch(base, "settings", zh: true)
        openFeatures(app)
        shot(app, "features-zh")
    }

    /// Ship over an agent chat's composer, on the stand-in Mac: there until
    /// its check is off, and only it goes.
    func testShipLeavesTheAgentChat() {
        func chat(_ hidden: String?) -> XCUIApplication {
            let app = XCUIApplication()
            app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
            app.launchEnvironment = ["ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_HERDR_OPEN": "p3"]
            if let hidden { app.launchEnvironment["ALMA_DEV_HERDR_HIDDEN"] = hidden }
            app.launch()
            XCTAssertTrue(app.descendants(matching: .any).matching(identifier: "composerMore").firstMatch.waitForExistence(timeout: 30), "the chat's composer")
            return app
        }
        var app = chat(nil)
        XCTAssertTrue(app.buttons["More Ways to Ship"].firstMatch.waitForExistence(timeout: 10), "Ship shows to begin with")
        shot(app, "ship-shown")
        app.terminate()

        app = chat("ship")
        sleep(4)
        XCTAssertFalse(app.buttons["More Ways to Ship"].firstMatch.exists, "Ship is still over the composer")
        shot(app, "ship-hidden")
    }
}
