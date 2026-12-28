import XCTest

/// Settings opens from a window of its own on a phone (postmortem/593).
/// Everything a sheet does has to work the same from there, and the page
/// behind has to have its touches back afterwards.
final class SettingsSheetUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() async throws { continueAfterFailure = false }

    @MainActor private func launch() {
        app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_THREADS_MANY": "1", "ALMA_DEV_NO_SAFE_MODE": "1",
                                 "ALMA_DEV_PAIR": "alma://connect?u=http://127.0.0.1:9"]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-home.personal", "0", "-appearance", "light"]
        app.launch()
        XCTAssertTrue(gear.waitForExistence(timeout: 20), "no gear")
    }

    @MainActor private var gear: XCUIElement { app.buttons["threadsSettings"].firstMatch }
    @MainActor private var done: XCUIElement { app.navigationBars["Settings"].buttons["Done"] }

    @MainActor private func open(_ step: String) {
        gear.tap()
        XCTAssertTrue(done.waitForExistence(timeout: 5), "\(step): Settings didn't open")
    }

    @MainActor private func gone(_ step: String) {
        XCTAssertTrue(done.waitForNonExistence(timeout: 5), "\(step): Settings stayed")
    }

    @MainActor private func save(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("settings-\(name).png"))
    }

    @MainActor private func row(_ e: XCUIElement) -> XCUIElement {
        for _ in 0..<8 where !(e.exists && e.isHittable) { app.swipeUp() }
        return e
    }

    /// Done, a pull, a pull taken back, and the gear again at once.
    @MainActor func testItOpensAndClosesEveryWay() {
        launch()
        open("first")
        done.tap()
        gone("Done")
        open("again at once")
        let title = app.navigationBars["Settings"].coordinate(withNormalizedOffset: CGVector(dx: 0.4, dy: 0.3))
        title.press(forDuration: 0.05, thenDragTo: title.withOffset(CGVector(dx: 0, dy: 90)), withVelocity: .slow, thenHoldForDuration: 0.3)
        XCTAssertTrue(done.waitForExistence(timeout: 2) && done.isHittable, "a short pull doesn't close it")
        title.press(forDuration: 0.05, thenDragTo: title.withOffset(CGVector(dx: 0, dy: 620)))
        gone("pull")
        XCTAssertTrue(gear.isHittable, "the page behind has its touches back")
        open("after the pull")
        done.tap()
        gone("last")
    }

    /// What Settings itself shows over itself.
    @MainActor func testItsOwnPagesSheetsAndDialogs() {
        launch()
        open("first")
        app.buttons["Add a Device"].firstMatch.tap()
        sleep(2)
        save("add")
        app.swipeDown(velocity: .fast)
        XCTAssertTrue(done.waitForExistence(timeout: 5), "back on Settings")
        let theme = row(app.buttons["settings.appIcon"].firstMatch)
        theme.tap()
        sleep(1)
        save("icon")
        app.navigationBars.buttons.firstMatch.tap()
        XCTAssertTrue(done.waitForExistence(timeout: 5), "back from App Icon")
        row(app.buttons["settings.textSize"].firstMatch).tap()
        sleep(1)
        save("textsize")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.1, dy: 0.1)).tap()
        for _ in 0..<8 { app.swipeDown() ; if app.buttons["Add a Device"].firstMatch.isHittable { break } }
        done.tap()
        gone("Done")
    }

    /// Turned while it is up, and typed on the page behind once it is gone.
    @MainActor func testTurningThePhoneAndTypingAfterwards() {
        launch()
        open("first")
        XCUIDevice.shared.orientation = .landscapeLeft
        sleep(2)
        save("sideways")
        XCTAssertTrue(done.isHittable, "Done can be reached sideways")
        XCUIDevice.shared.orientation = .portrait
        sleep(2)
        save("upright")
        XCTAssertTrue(done.isHittable, "Done can be reached upright again")
        done.tap()
        gone("Done")
        app.coordinate(withNormalizedOffset: .zero).withOffset(CGVector(dx: 200, dy: 420)).tap()
        let place = app.staticTexts["composerPlaceholder"].firstMatch
        XCTAssertTrue(place.waitForExistence(timeout: 8), "no chat")
        sleep(1)
        place.tap()
        app.typeText("hello")
        save("typed")
let typed = app.textViews.matching(NSPredicate(format: "value == 'hello'")).firstMatch
        XCTAssertTrue(typed.waitForExistence(timeout: 3), "the page behind takes the typing")
    }

    /// Forgetting the computer on the screen takes both pages away.
    @MainActor func testForgettingTheComputer() {
        launch()
        open("first")
        row(app.buttons["Forget This Device"].firstMatch).tap()
        let sure = app.buttons["Forget"].firstMatch
        XCTAssertTrue(sure.waitForExistence(timeout: 5), "no question")
        save("forget")
        sure.tap()
        gone("forgotten")
        sleep(1)
        save("forgotten")
    }
}
