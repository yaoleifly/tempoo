import XCTest

/// The full-screen viewer pages through Mac-sized screenshots without
/// keeping them, turns a page for each of two quick swipes, and zooms.
/// Its cost at each step goes to DESIGN_SHOTS_DIR/cost.txt, with shots.
final class ViewerPagesUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private var dir: String? { ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] }
    private var lines: [String] = []

    private func shot(_ name: String) {
        guard let dir else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    /// MB held, after a moment at rest.
    @discardableResult private func cost(_ step: String, _ app: XCUIApplication, rest: UInt32 = 2) -> Int {
        sleep(rest)
        let text = app.staticTexts["viewer.cost"].label
        lines.append("\(step): \(text)")
        return Int(text.split(separator: "/").first ?? "") ?? -1
    }

    /// Every iOS: glass in a button's label can let the tap through.
    func testCloseTakesATapAnywhereOnIt() {
        for at in [CGVector(dx: 0.5, dy: 0.5), CGVector(dx: 0.2, dy: 0.5), CGVector(dx: 0.5, dy: 0.2)] {
            let app = XCUIApplication()
            app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
            app.launchEnvironment = ["ALMA_DEV_SCREEN": "viewer", "ALMA_DEV_NO_SAFE_MODE": "1"]
            app.launch()
            let close = app.buttons["Close"].firstMatch
            XCTAssertTrue(close.waitForExistence(timeout: 60))
            sleep(1)
            close.coordinate(withNormalizedOffset: at).tap()
            let gone = close.waitForNonExistence(timeout: 4)
            print("TAP_VIEWER \(at) \(close.exists ? close.frame : .zero) closed \(gone)")
            XCTAssertTrue(gone, "a tap at \(at) of the × did nothing")
        }
    }

    func testPagingKeepsOnlyWhatThePagesShow() throws {
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "viewer", "ALMA_DEV_NO_SAFE_MODE": "1"]
        app.launch()
        XCTAssertTrue(app.staticTexts["viewer.cost"].waitForExistence(timeout: 60))
        let before = cost("before", app, rest: 0)
        XCTAssertTrue(app.staticTexts["Image 1 of 12"].waitForExistence(timeout: 20))
        cost("open", app)
        shot("1-open")
        // Nothing is looked up between swipes: a query is main-thread work too.
        let right = app.coordinate(withNormalizedOffset: CGVector(dx: 0.85, dy: 0.5))
        let left = app.coordinate(withNormalizedOffset: CGVector(dx: 0.15, dy: 0.5))
        for _ in 2...11 {
            right.press(forDuration: 0, thenDragTo: left, withVelocity: .fast, thenHoldForDuration: 0)
        }
        XCTAssertTrue(app.staticTexts["Image 11 of 12"].waitForExistence(timeout: 5), "a swipe turned no page")
        let paged = cost("paged 10", app)
        shot("2-paged")
        XCTAssertLessThan(paged - before, 90, "pages swiped past are still held")

        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).doubleTap()
        cost("zoomed", app)
        shot("3-zoomed")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).doubleTap()
        let rested = cost("back", app)
        XCTAssertLessThan(rested - before, 90, "the zoomed picture is still held")
        shot("4-back")

        app.buttons["Annotate and edit"].firstMatch.tap()
        cost("marking up", app)
        shot("5-annotate")
        if let dir { try? lines.joined(separator: "\n").write(toFile: dir + "/cost.txt", atomically: true, encoding: .utf8) }
    }

    /// Turned sideways, the page takes the new width and the next swipe
    /// still turns one page.
    func testTurningThePhoneKeepsThePage() throws {
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "viewer", "ALMA_DEV_NO_SAFE_MODE": "1"]
        app.launch()
        defer { XCUIDevice.shared.orientation = .portrait }
        XCTAssertTrue(app.staticTexts["Image 1 of 12"].waitForExistence(timeout: 80))
        XCUIDevice.shared.orientation = .landscapeLeft
        sleep(3)
        shot("6-sideways")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.85, dy: 0.5))
            .press(forDuration: 0, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.15, dy: 0.5)), withVelocity: .fast, thenHoldForDuration: 0)
        XCTAssertTrue(app.staticTexts["Image 2 of 12"].waitForExistence(timeout: 5), "a swipe turned no page")
        sleep(1)
        shot("7-sideways-next")
        XCUIDevice.shared.orientation = .portrait
        sleep(3)
        shot("8-upright")
        XCTAssertTrue(app.staticTexts["Image 2 of 12"].exists)
    }
}
