import XCTest

/// Settings → Voice → Engine: the computer's speech service can be chosen,
/// and the page then names it (or says where to set one up). Shots go to
/// DESIGN_SHOTS_DIR.
final class VoiceInputShotsUITests: XCTestCase {
    private func save(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    func testChooseTheComputer() throws {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "settings", "ALMA_DEV_NO_SAFE_MODE": "1"]
        app.launchArguments += ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN"]
        app.launch()
        XCTAssertTrue(app.navigationBars.firstMatch.waitForExistence(timeout: 20))
        let engine = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "引擎")).firstMatch
        for _ in 0..<10 where !(engine.exists && engine.isHittable) { app.swipeUp() }
        XCTAssertTrue(engine.exists, "no Engine row")
        save("voice-0-settings")
        engine.tap()
        let computer = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "你的电脑")).firstMatch
        XCTAssertTrue(computer.waitForExistence(timeout: 6), "no Your computer row")
        sleep(1)
        save("voice-1-engines")
        computer.tap()
        sleep(2)
        save("voice-2-computer")
        app.swipeUp()
        sleep(1)
        save("voice-3-computer-below")
        XCTAssertTrue(app.staticTexts["识别服务"].exists, "no Speech service row")
    }
}
