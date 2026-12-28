import XCTest

/// An agent's terminal screen, 170-odd columns wide as a Mac's window gives
/// it: a pinch makes its text larger, also over a program that takes the
/// wheel, the screen's menu has the text size, and Shrink to Fit stays readable
/// (X: @Orz_C — the text was tiny, nothing set it, and a pinch did nothing).
/// Screenshots go to DESIGN_SHOTS_DIR (TEST_RUNNER_DESIGN_SHOTS_DIR).
final class TerminalTextSizeUITests: XCTestCase {
    /// The build before the fix runs on past a failure, for its pictures.
    override func setUp() { continueAfterFailure = ProcessInfo.processInfo.environment["TERMFONT_BEFORE"] == "1" }

    private var env: [String: String] { ProcessInfo.processInfo.environment }
    private var dir: String? { env["DESIGN_SHOTS_DIR"] }
    private var suffix: String { env["DESIGN_SHOTS_SUFFIX"] ?? "" }

    private func shot(_ name: String) {
        guard let dir else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name)\(suffix).png"))
    }

    static let probe = "termfont-probe"

    /// Lines as wide as a Mac's pane, then a short one to measure. It is
    /// the last: the page opens at its end, and only the rows near the
    /// screen exist (postmortem/557).
    static var wideScreen: String {
        var lines: [String] = []
        for i in 0..<24 {
            lines.append(String(format: "%02d ", i) + String(repeating: "wide-pane-text ", count: 11))
        }
        return (lines + ["", "\(probe) ~/alma ❯ ls"]).joined(separator: "\n")
    }

    /// A pane narrow enough that Shrink to Fit draws it larger than 9 pt.
    static var narrowScreen: String {
        var lines = ["\(probe) ~/alma ❯ ls"]
        for i in 0..<24 { lines.append(String(format: "%02d ", i) + String(repeating: "narrow-text ", count: 3)) }
        return lines.joined(separator: "\n")
    }

    /// The pane's screen, opened fresh: the size and layout go back to the
    /// defaults first (ALMA_DEV_SCREEN_TEXT), or to `layout`.
    private func open(_ extra: [String: String] = [:], layout: String = "reset", screen: String = TerminalTextSizeUITests.wideScreen) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_NO_SAFE_MODE": "1",
            "ALMA_DEV_HERDR_OPEN": "p1", "ALMA_DEV_HERDR_MODE": "screen",
            "ALMA_DEV_HERDR_SCREEN": screen, "ALMA_DEV_SCREEN_TEXT": layout,
        ].merging(extra) { $1 }
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        // The build before ALMA_DEV_SCREEN_TEXT: the layout as an argument
        // (read-only, enough for a picture).
        if env["TERMFONT_BEFORE"] == "1", layout != "reset" { app.launchArguments += ["-agents.screen.layout", layout] }
        app.launch()
        XCTAssertTrue(probe(app).waitForExistence(timeout: 30), "the screen shows the pane")
        sleep(2)
        // The screen opened to type brings the keyboard up: put it away,
        // as a tap on the screen does.
        if app.keyboards.firstMatch.exists {
            app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.3)).tap()
            sleep(2)
        }
        return app
    }

    private func probe(_ app: XCUIApplication) -> XCUIElement {
        app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", Self.probe)).firstMatch
    }

    /// The probe line's height: the text's size, as drawn.
    private func lineHeight(_ app: XCUIApplication) -> CGFloat {
        let h = probe(app).frame.height
        print("TERMFONT line height \(h)")
        return h
    }

    private func screen(_ app: XCUIApplication) -> XCUIElement {
        let marked = app.descendants(matching: .any)["agentScreen"].firstMatch
        if marked.exists { return marked }
        // Before the screen carried an identifier: the scroll view the
        // probe is in.
        let p = probe(app).frame
        let views = app.scrollViews.allElementsBoundByIndex.filter { $0.frame.contains(CGPoint(x: p.midX, y: p.midY)) }
        return views.max { $0.frame.width * $0.frame.height < $1.frame.width * $1.frame.height } ?? app.scrollViews.firstMatch
    }

    private func pinchOut(_ app: XCUIApplication) {
        screen(app).pinch(withScale: 1.8, velocity: 1.5)
        sleep(2)
    }

    func testPinchEnlargesText() throws {
        let app = open()
        let before = lineHeight(app)
        shot("1-pinch-before")
        pinchOut(app)
        let after = lineHeight(app)
        shot("2-pinch-after")
        XCTAssertGreaterThan(after, before * 1.25, "a pinch out makes the text larger")
    }

    /// Claude Code full screen takes the wheel: a swipe turns it. A pinch
    /// still sizes the text.
    func testPinchEnlargesTextOverWheelProgram() throws {
        let app = open(["ALMA_DEV_HERDR_FULLSCREEN": "1"])
        let before = lineHeight(app)
        pinchOut(app)
        let after = lineHeight(app)
        shot("3-pinch-wheel-after")
        XCTAssertGreaterThan(after, before * 1.25, "a pinch out makes the text larger over a wheel program")
    }

    /// Shrink to Fit on a pane far wider than the phone stays readable, and
    /// a pinch leaves it for the pane's width at a larger size.
    func testFitStaysReadable() throws {
        let app = open(layout: "fit")
        let fitted = lineHeight(app)
        shot("4-fit")
        // 9 pt of JetBrains Mono is ~11.9 pt a line; the old fit drew
        // these 170 columns at ~4 pt (~5.3 pt a line).
        XCTAssertGreaterThanOrEqual(fitted, 10, "fitted text is no smaller than 9 pt")
        pinchOut(app)
        XCTAssertGreaterThan(lineHeight(app), fitted * 1.25, "a pinch on a fitted screen makes it larger")
        shot("5-fit-pinched")
    }

    /// A fitted screen that fills the phone's width: the pinch goes to the
    /// pane's width, which scrolls sideways. Changing the scroll view's axes
    /// mid-pinch used to end the pinch where it began.
    func testPinchOnAFittedScreenThatFillsTheWidth() throws {
        let app = open(layout: "fit", screen: Self.narrowScreen)
        let fitted = lineHeight(app)
        shot("10-fit-narrow")
        pinchOut(app)
        XCTAssertGreaterThan(lineHeight(app), fitted * 1.25, "a pinch on a fitted screen makes it larger")
        shot("11-fit-narrow-pinched")
    }

    /// The Terminal tab drew at a fixed 13 pt with no pinch: a pinch now
    /// sizes it, and the size is the one an agent's screen uses.
    func testPinchEnlargesTerminalTabText() throws {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "terminal", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_SCREEN_TEXT": "reset"]
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        let marked = app.descendants(matching: .any)["terminalHost"].firstMatch
        // Before the host carried an identifier: the terminal's scroll view.
        let host = marked.waitForExistence(timeout: env["TERMFONT_BEFORE"] == "1" ? 15 : 30) ? marked : app.scrollViews.firstMatch
        XCTAssertTrue(host.exists, "the Terminal tab's host")
        sleep(2)
        let before = host.value as? String
        print("TERMFONT terminal tab \(before ?? "nil")")
        shot("8-terminal-before")
        host.pinch(withScale: 1.8, velocity: 1.5)
        sleep(2)
        let after = host.value as? String
        print("TERMFONT terminal tab \(after ?? "nil")")
        shot("9-terminal-after")
        let points = { (s: String?) in Int(s?.split(separator: " ").first ?? "") ?? 0 }
        XCTAssertEqual(points(before), 13)
        XCTAssertGreaterThan(points(after), 17, "a pinch out makes the Terminal tab's text larger")
    }

    /// The screen's menu, in the page's header, has the text size, a step
    /// at a time.
    func testMenuSetsTextSize() throws {
        let app = open()
        let before = lineHeight(app)
        let menu = app.descendants(matching: .any)["agentScreenMenu"].firstMatch
        XCTAssertTrue(menu.waitForExistence(timeout: 5), "the screen's menu is in the header")
        menu.tap()
        let larger = app.buttons["Larger Text"].firstMatch
        XCTAssertTrue(larger.waitForExistence(timeout: 5), "the menu has the text size")
        sleep(1)
        shot("6-menu")
        larger.tap()
        sleep(1)
        if larger.exists && larger.isHittable { larger.tap(); sleep(1) }
        if app.buttons["Larger Text"].firstMatch.exists {
            app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.6)).tap()
            sleep(1)
        }
        let after = lineHeight(app)
        shot("7-menu-larger")
        XCTAssertGreaterThan(after, before, "Larger Text makes the text larger")
    }
}
