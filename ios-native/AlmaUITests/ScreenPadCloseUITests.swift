import XCTest

/// The full page in mouse mode, upright: the trackpad under the picture
/// shuts with its ×, the picture takes its room (and is itself the
/// trackpad), and the mode button's long press brings the pad back. Shots
/// go to DESIGN_SHOTS_DIR when it is set.
@MainActor
final class ScreenPadCloseUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func launch(fit: Bool) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN_MOUSE": "cursor", "ALMA_DEV_SCREEN_CURSOR_SHAPE": "1", "ALMA_DEV_SCREEN_FULL": "1",
            "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_SCREEN_PHONE_DISPLAY": "1",
        ]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US",
                                "-screen.keysShown", "YES", "-screen.fitPhone", fit ? "YES" : "NO",
                                // The pad under the picture, not the keys-and-trackpad panel.
                                "-screen.keysPad", "NO",
                                "-screen.mouseHintSeen", "YES", "-screen.touchHintSeen", "YES"]
        app.launch()
        return app
    }

    private func save(_ name: String) {
        add(XCTAttachment(screenshot: XCUIScreen.main.screenshot()))
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation
            .write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func stage(_ app: XCUIApplication) -> XCUIElement {
        let stages = app.otherElements.matching(identifier: "screen.stage")
        if !stages.firstMatch.waitForExistence(timeout: 60) { save("no-stage") }
        XCTAssertTrue(stages.firstMatch.exists, "no stage")
        let all = stages.allElementsBoundByIndex
        return all.last { $0.isHittable } ?? all.last!
    }

    private func pad(_ app: XCUIApplication) -> CGRect? {
        app.otherElements.matching(identifier: "screen.trackpad").allElementsBoundByIndex
            .filter { $0.exists && $0.frame.height > 0 && $0.frame.width > 0 }.last?.frame
    }

    private func setPad(_ app: XCUIApplication, on: Bool) {
        let mode = ScreenFill.barButton(app, "Mouse mode")
        XCTAssertTrue(mode.waitForExistence(timeout: 10), "no mouse mode button")
        mode.press(forDuration: 1.0)
        let item = app.buttons["Trackpad"].firstMatch
        XCTAssertTrue(item.waitForExistence(timeout: 5), "no Trackpad in the mode button's menu")
        save("menu-\(on)")
        item.tap()
        sleep(2)
        ScreenFill.hideBar(app)
        save("after-menu-\(on)")
        print("pad-close: probe \(app.otherElements["screen.padProbe"].firstMatch.label)")
        XCTAssertEqual(pad(app) != nil, on, "the pad is not \(on ? "back" : "gone") after the menu")
    }

    private func check(fit: Bool) {
        let tag = fit ? "fit-on" : "fit-off"
        let app = launch(fit: fit)
        let s = stage(app)
        sleep(3)
        if pad(app) == nil { setPad(app, on: true) }
        guard let shown = pad(app) else { return XCTFail("\(tag): no pad to shut") }
        let before = s.frame
        save("\(tag)-pad")

        let close = app.buttons["screen.trackpadClose"].firstMatch
        XCTAssertTrue(close.waitForExistence(timeout: 5), "\(tag): no × on the pad")
        XCTAssertTrue(shown.contains(CGPoint(x: close.frame.midX, y: close.frame.midY)), "\(tag): the × is not on the pad")
        close.tap()
        sleep(3)
        save("\(tag)-shut")
        print("pad-close: shut probe \(app.otherElements["screen.padProbe"].firstMatch.label)")
        XCTAssertNil(pad(app), "\(tag): the pad is still there after its ×")
        let after = stage(app).frame
        print("pad-close: \(tag) picture \(before) → \(after), pad was \(shown)")
        if fit {
            // The Mac's display is made at the taller room.
            XCTAssertGreaterThan(after.height, before.height + 100, "\(tag): the picture did not take the pad's room")
        }

        setPad(app, on: true)
        save("\(tag)-back")
        app.terminate()
    }

    func testPadCloseFitOn() { check(fit: true) }
    func testPadCloseFitOff() { check(fit: false) }
}
