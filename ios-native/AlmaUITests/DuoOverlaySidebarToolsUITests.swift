import XCTest

/// An open iPhone Duo held upright: the list slides in over the page.
/// With the list away, Settings, Devices and Control Computer are on the
/// page and work from there, the pairing sheet included. With the list
/// over the page they are in its gear menu: on the page under the list's
/// dimming a tap only closed the list (Discord: Axel Burks). An iPad
/// simulator held upright stands in for the Duo (ALMA_DEV_DUO). Shots go
/// to DESIGN_SHOTS_DIR when it is set.
final class DuoOverlaySidebarToolsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        let png = XCUIScreen.main.screenshot().pngRepresentation
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? png.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch() -> XCUIApplication {
        XCUIDevice.shared.orientation = .portrait
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN": "board", "ALMA_DEV_BOARD_REAL": "1", "ALMA_DEV_BOARD_HOME": "chats",
            "ALMA_DEV_DUO": "1", "ALMA_DEV_NO_SAFE_MODE": "1",
        ]
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-appearance", "dark"]
        app.launch()
        XCTAssertTrue(app.buttons["Show Sidebar"].firstMatch.waitForExistence(timeout: 30), "no sidebar button on the page")
        sleep(1)
        return app
    }

    private func settingsShown(_ app: XCUIApplication) -> Bool {
        app.descendants(matching: .any)["settings.textSize"].waitForExistence(timeout: 10)
            || app.navigationBars["Settings"].waitForExistence(timeout: 2)
    }

    func testToolsOnThePageWithTheListAway() throws {
        let app = launch()
        shot("duo-overlay-closed")
        let gear = app.buttons["Settings"].firstMatch
        XCTAssertTrue(gear.exists && gear.isHittable, "no Settings on the page with the list away")
        XCTAssertGreaterThan(gear.frame.midX, 400, "Settings isn't on the page: \(gear.frame)")
        XCTAssertTrue(app.buttons["Control Computer"].exists, "no Control Computer on the page")

        // Devices → Add a Device: the pairing sheet, hung off the page now.
        let devices = app.buttons.matching(NSPredicate(format: "label CONTAINS 'Devices'")).firstMatch
        XCTAssertTrue(devices.exists, "no Devices on the page")
        devices.tap()
        let add = app.buttons["Add a Device"].firstMatch
        XCTAssertTrue(add.waitForExistence(timeout: 5), "no Add a Device in the menu")
        add.tap()
        let pairing = app.staticTexts["On your computer, open Alma → Settings → Remote Access."].firstMatch
        XCTAssertTrue(pairing.waitForExistence(timeout: 10), "the pairing sheet didn't open from the page")
        shot("duo-overlay-pairing")
    }

    func testSettingsFromThePage() throws {
        let app = launch()
        app.buttons["Settings"].firstMatch.tap()
        sleep(1)
        shot("duo-overlay-page-settings")
        XCTAssertTrue(settingsShown(app), "Settings didn't open from the page")
    }

    func testSettingsFromTheOverlaidList() throws {
        let app = launch()
        app.buttons["Show Sidebar"].firstMatch.tap()
        sleep(2)
        shot("duo-overlay-open")
        // The list's own gear, inside the list's frame; none left on the page.
        let gears = app.buttons.matching(identifier: "Settings").allElementsBoundByIndex.filter { $0.exists && $0.isHittable }
        let gear = gears.min { $0.frame.minX < $1.frame.minX }
        XCTAssertNotNil(gear, "no Settings button with the list open")
        guard let gear else { return }
        XCTAssertLessThan(gear.frame.midX, 400, "Settings is not in the list: \(gear.frame)")
        // At the top, over the list's first rows: pushed down it is the same
        // fault as an empty panel, only by less (postmortem 552).
        XCTAssertLessThan(gear.frame.midY, 110, "the list is pushed down: \(gear.frame)")
        XCTAssertTrue(app.staticTexts["Recently Deleted"].firstMatch.isHittable || app.buttons["Recently Deleted"].firstMatch.isHittable,
                      "the list's rows don't show")
        XCTAssertFalse(gears.contains { $0.frame.midX > 700 }, "Settings still on the dimmed page")
        // Where it stands now: once the menu is open the same query finds the
        // menu's own Settings row.
        let gearFrame = gear.frame
        gear.tap()
        // A narrow list's gear is a menu: its Settings row lines up with
        // its Control Computer row.
        let control = app.buttons["Control Computer"].firstMatch
        XCTAssertTrue(control.waitForExistence(timeout: 5), "the list's gear menu didn't open")
        sleep(1)
        let cc = control.frame
        let all = app.descendants(matching: .any).matching(NSPredicate(format: "label == 'Settings'")).allElementsBoundByIndex
        let row = all.filter { $0.exists && $0.frame != gearFrame && abs($0.frame.minX - cc.minX) < 40 && $0.frame.height > 0 }.first
        XCTAssertNotNil(row, "no Settings row in the menu: control \(cc), gear \(gearFrame), candidates \(all.map { "\($0.elementType.rawValue) \($0.frame)" })")
        guard let row else { return }
        if row.isHittable { row.tap() } else { row.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).tap() }
        sleep(1)
        shot("duo-overlay-settings")
        XCTAssertTrue(settingsShown(app), "Settings didn't open")
    }

    /// The slid-in list's side switch: herdr's page comes in over the chats
    /// inside the column, and the chats come back (the two pages stand side
    /// by side, SidePager).
    func testTheSidesSwitchInsideTheOverlaidList() throws {
        let app = launch()
        app.buttons["Show Sidebar"].firstMatch.tap()
        let empty = app.staticTexts["No chats yet"].firstMatch
        XCTAssertTrue(empty.waitForExistence(timeout: 10), "the list doesn't show")
        XCTAssertLessThan(empty.frame.maxX, 330, "the list is not in its column: \(empty.frame)")
        sleep(2)
        let agents = app.buttons.matching(identifier: "Agents").allElementsBoundByIndex.first { $0.isHittable && $0.frame.midX < 330 }
        XCTAssertNotNil(agents, "no Agents button in the list: \(app.buttons.allElementsBoundByIndex.map { $0.label })")
        agents?.tap()
        sleep(1)
        shot("duo-overlay-herdr")
        XCTAssertFalse(empty.isHittable, "the chat list is still on show under herdr")
        let chats = app.buttons.matching(NSPredicate(format: "label IN {'Chats', 'Alma'}")).allElementsBoundByIndex.first { $0.isHittable && $0.frame.midX < 330 }
        XCTAssertNotNil(chats, "no way back to the chats: \(app.buttons.allElementsBoundByIndex.map { $0.label })")
        chats?.tap()
        XCTAssertTrue(empty.waitForExistence(timeout: 5), "the chat list didn't come back")
        sleep(1)
        XCTAssertTrue(empty.isHittable, "the chat list isn't back on show")
        shot("duo-overlay-chats-again")
    }
}
