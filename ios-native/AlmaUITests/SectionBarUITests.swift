import XCTest

/// The dock's sections (Design/SectionBar.swift) stand in the navigation bar
/// where they fit, and the page takes the room they left.
@MainActor
final class SectionBarUITests: XCTestCase {
    override func setUp() async throws { continueAfterFailure = true }

    private func dock(_ tab: String, language: String, _ env: [String: String] = [:]) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(\(language))"]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_NO_SAFE_MODE": "1",
                                 "ALMA_DEV_HERDR_OPEN": "p1", "ALMA_DEV_DOCK": tab].merging(env) { $1 }
        app.launch()
        XCTAssertTrue(app.segmentedControls.firstMatch.waitForExistence(timeout: 40), "no sections")
        sleep(3)
        return app
    }

    private func shot(_ name: String) {
        let png = XCUIScreen.main.screenshot()
        let a = XCTAttachment(screenshot: png); a.name = name; a.lifetime = .keepAlways; add(a)
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? png.pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    /// Level with the bar's two buttons and clear of both.
    private func assertInBar(_ app: XCUIApplication, file: StaticString = #filePath, line: UInt = #line) {
        let bar = app.segmentedControls.firstMatch.frame
        // A sheet leaves the chat's own bar under it: the panel's is the one with Done.
        let done = NSPredicate(format: "label IN %@", ["Done", "完成"])
        let nav = app.navigationBars.allElementsBoundByIndex.last { $0.buttons.matching(done).count > 0 }
        let buttons = (nav?.buttons.allElementsBoundByIndex ?? []).map(\.frame)
            .filter { !bar.contains(CGPoint(x: $0.midX, y: $0.midY)) }
        XCTAssertGreaterThanOrEqual(buttons.count, 2, "no buttons in the bar", file: file, line: line)
        for b in buttons {
            XCTAssertEqual(b.midY, bar.midY, accuracy: 8, "the sections are not in the bar", file: file, line: line)
            XCTAssertFalse(b.intersects(bar), "\(bar) runs into \(b)", file: file, line: line)
        }
        XCTAssertGreaterThan(bar.width, 200, "the sections are squeezed", file: file, line: line)
    }

    /// An iPad held upright stands in for an iPhone Duo opened out.
    func testOpenedOut() throws {
        try XCTSkipIf(UIDevice.current.userInterfaceIdiom != .pad, "a wide screen")
        XCUIDevice.shared.orientation = .portrait
        for lang in ["zh-Hans", "en"] {
            let app = dock("terminal", language: lang, ["ALMA_DEV_DUO": "1"])
            shot("wide-terminal-\(lang)")
            assertInBar(app)
            // The page is the whole screen: no strip of the chat above it.
            XCTAssertLessThan(app.segmentedControls.firstMatch.frame.minY, 60)
            app.terminate()
        }
    }

    func testPhone() throws {
        try XCTSkipIf(UIDevice.current.userInterfaceIdiom == .pad, "a phone")
        var app = dock("terminal", language: "zh-Hans")
        shot("phone-terminal-zh")
        assertInBar(app)
        app.terminate()
        // Longer words keep a row of their own, and the title above them.
        app = dock("terminal", language: "en")
        shot("phone-terminal-en")
        let sections = app.segmentedControls.firstMatch.frame
        XCTAssertGreaterThan(sections.minY, app.buttons["Done"].firstMatch.frame.maxY - 6)
        XCTAssertGreaterThan(sections.width, 300)
    }

    /// A page pushed and popped gives the sections their width back.
    func testBackFromAFile() throws {
        let pad = UIDevice.current.userInterfaceIdiom == .pad
        let app = dock("files", language: "zh-Hans", pad ? ["ALMA_DEV_DUO": "1"] : [:])
        XCTAssertTrue(app.staticTexts["NOTES.md"].firstMatch.waitForExistence(timeout: 20))
        shot("files-\(pad ? "wide" : "phone")")
        let before = app.segmentedControls.firstMatch.frame
        assertInBar(app)
        app.staticTexts["NOTES.md"].firstMatch.tap()
        sleep(2)
        shot("file-\(pad ? "wide" : "phone")")
        app.navigationBars.buttons.element(boundBy: 0).tap()
        sleep(2)
        shot("files-back-\(pad ? "wide" : "phone")")
        assertInBar(app)
        XCTAssertEqual(app.segmentedControls.firstMatch.frame.width, before.width, accuracy: 1)
        // And every section still answers.
        app.segmentedControls.firstMatch.buttons.element(boundBy: 2).tap()
        XCTAssertTrue(app.staticTexts["project.yml"].firstMatch.waitForExistence(timeout: 10))
        shot("git-\(pad ? "wide" : "phone")")
    }
}
