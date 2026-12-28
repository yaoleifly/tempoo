import XCTest

/// The chat list beside the page (an iPad, an unfolded iPhone) is headed by
/// the computer's name behind the dot of the link, as a phone's list
/// is: its bar holds only buttons, and nothing said whether the computer was
/// reached (Discord: CHENTUOYAN). PNGs go to DESIGN_SHOTS_DIR.
final class SidebarComputerUITests: XCTestCase {
    func testTheListIsHeadedByTheComputer() throws {
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN", "-threadListWidth", "0"]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_ROUTE": "direct", "ALMA_DEV_NO_SAFE_MODE": "1"]
        XCUIDevice.shared.orientation = .landscapeLeft
        app.launch()
        let dot = app.descendants(matching: .any).matching(identifier: "route.linkDot").firstMatch
        let found = dot.waitForExistence(timeout: 40)
        sleep(2)
        shot("sidebar-computer-wide")
        XCTAssertTrue(found, "no dot over the list")
        XCTAssertLessThan(dot.frame.maxX, app.windows.firstMatch.frame.width * 0.45, "the dot isn't over the list")

        // The dot and the name are one button, which answers to the dot's
        // identifier.
        dot.tap()
        let add = app.buttons.matching(NSPredicate(format: "label CONTAINS '添加' OR label CONTAINS '配对'")).firstMatch
        let opened = add.waitForExistence(timeout: 6)
        shot("sidebar-computer-menu")
        XCTAssertTrue(opened, "the name opened no menu")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.9)).tap()

        XCUIDevice.shared.orientation = .portrait
        sleep(3)
        shot("sidebar-computer-tall")
        XCUIDevice.shared.orientation = .landscapeLeft
    }

    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent(name + ".png"))
    }
}
