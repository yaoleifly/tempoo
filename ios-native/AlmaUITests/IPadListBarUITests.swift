import XCTest

/// An iPad's chat list, dragged to a middle width: its bar holds the sidebar
/// button, Settings, Control Computer, the computers, herdr and New Chat, and
/// what doesn't fit goes into the system's "…". herdr was a bare picture
/// there, which that menu leaves out, so nothing on the screen led to the
/// agents (Discord: Ian). At every width herdr and New Chat are in the bar.
/// Run on an iPad simulator.
final class IPadListBarUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private func shot(_ name: String) {
        let image = XCUIScreen.main.screenshot()
        let a = XCTAttachment(screenshot: image)
        a.name = name
        a.lifetime = .keepAlways
        add(a)
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? image.pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(_ width: Int) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN": "board", "ALMA_DEV_BOARD_REAL": "1", "ALMA_DEV_BOARD_HOME": "chats",
            "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_HERDR_MANY": "1",
        ]
        // Alma's face over the list is the row the last test opens, and another
        // test's screen leaves it off in the simulator's settings.
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-home.personal", "YES", "-threadListWidth", "<real>\(width)</real>"]
        app.launch()
        XCTAssertTrue(app.buttons["threadsNewChat"].firstMatch.waitForExistence(timeout: 30), "\(width): no New Chat")
        return app
    }

    /// The list's bar, left to right, the empty page's own buttons left out.
    private func bar(_ app: XCUIApplication, _ width: Int) -> [XCUIElement] {
        app.buttons.allElementsBoundByIndex.filter { $0.exists && $0.frame.minY < 90 && $0.frame.maxX < CGFloat(width) + 30 }
    }

    func testHerdrIsReachedAtEveryWidth() throws {
        try XCTSkipUnless(UIDevice.current.userInterfaceIdiom == .pad, "an iPad's split view")
        XCUIDevice.shared.orientation = .landscapeLeft
        for width in [300, 332, 345, 360, 378, 382, 410, 450] {
            let app = launch(width)
            sleep(3)
            shot("bar-\(width)")
            let bar = bar(app, width)
            print("IPADBAR \(width) \(bar.map { "\($0.label)@\(Int($0.frame.minX))-\(Int($0.frame.maxX))" })")
            for name in ["Agents", "New Chat"] {
                XCTAssertTrue(bar.contains { $0.label == name && $0.isHittable }, "\(width): no \(name) in the bar")
            }
            XCTAssertFalse(bar.contains { $0.label == "More" }, "\(width): the bar is over-full")
            XCTAssertTrue(app.buttons["Control Computer"].firstMatch.isHittable, "\(width): no way to the screen")
            app.terminate()
        }
    }

    /// A chat open at the width an iPad's list starts with: the tools left
    /// the bar for the gear's menu, and herdr's button still opens herdr.
    func testAnOpenChatKeepsTheToolsInTheGearMenu() throws {
        try XCTSkipUnless(UIDevice.current.userInterfaceIdiom == .pad, "an iPad's split view")
        XCUIDevice.shared.orientation = .landscapeLeft
        let app = launch(340)
        let row = app.cells.allElementsBoundByIndex.first { $0.isHittable && $0.frame.minY > 200 && $0.frame.maxX < 370 }
        try XCTUnwrap(row).tap()
        sleep(3)
        shot("open-340")
        let gear = app.buttons.matching(NSPredicate(format: "label == 'Settings'")).firstMatch
        XCTAssertTrue(gear.waitForExistence(timeout: 5) && gear.isHittable)
        gear.tap()
        XCTAssertTrue(app.buttons["Control Computer"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertTrue(app.buttons["Hide Sidebar"].firstMatch.exists)
        shot("menu-340")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.8, dy: 0.6)).tap()
        sleep(1)
        let agents = app.buttons["Agents"].firstMatch
        XCTAssertTrue(agents.isHittable)
        agents.tap()
        XCTAssertTrue(app.buttons["Chats"].firstMatch.waitForExistence(timeout: 5), "herdr's list didn't open")
        sleep(2)
        shot("herdr-340")
        print("IPADHERDR \(bar(app, 340).map { $0.label })")
    }
}
