import XCTest

/// The agents list and an agent's page against a stand-in Mac
/// (ALMA_DEV_SCREEN=herdr), written as PNGs to DESIGN_SHOTS_DIR (pass it as
/// TEST_RUNNER_DESIGN_SHOTS_DIR) to look over a change. Skipped without it.
final class HerdrShotsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private var dir: String? { ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] }
    private var suffix: String { ProcessInfo.processInfo.environment["DESIGN_SHOTS_SUFFIX"] ?? "" }

    private func shot(_ name: String) {
        guard let dir else { return }
        let png = XCUIScreen.main.screenshot().pngRepresentation
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? png.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name)\(suffix).png"))
    }

    private func herdr(_ env: [String: String], wait: String = "Fix the iOS archive") -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_NO_SAFE_MODE": "1"].merging(env) { $1 }
        app.launch()
        XCTAssertTrue(app.staticTexts[wait].firstMatch.waitForExistence(timeout: 30))
        sleep(3)
        return app
    }

    /// Drags a row part way open, so its swipe actions show.
    private func swipeOpen(_ app: XCUIApplication, _ row: String, leading: Bool) {
        let text = app.staticTexts[row].firstMatch
        let y = text.frame.midY + 8
        let x: CGFloat = leading ? 30 : app.frame.width - 30
        let start = app.coordinate(withNormalizedOffset: .zero).withOffset(CGVector(dx: x, dy: y))
        start.press(forDuration: 0.1, thenDragTo: start.withOffset(CGVector(dx: leading ? 170 : -170, dy: 0)))
        sleep(2)
    }

    func testShots() throws {
        try XCTSkipIf(dir == nil, "no DESIGN_SHOTS_DIR")
        var app = herdr(["ALMA_DEV_HERDR_LATER": "t8"])
        XCTAssertTrue(app.staticTexts["Exited"].exists || app.staticTexts["已退出"].exists)
        shot("1-list")
        app.swipeUp(velocity: .slow)
        sleep(2)
        shot("2-list-scrolled")
        app.swipeDown(velocity: .slow)
        sleep(2)
        swipeOpen(app, "Fix the iOS archive", leading: true)
        shot("3-swipe-leading")
        // Handled: the row leaves Needs You, and the toast offers it back.
        app.buttons.matching(NSPredicate(format: "label IN {'Handled', '已处理'}")).firstMatch.tap()
        sleep(1)
        shot("4-handled-toast")
        app.buttons.matching(NSPredicate(format: "label IN {'Undo', '撤销'}")).firstMatch.tap()
        sleep(2)
        shot("5-undone")
        swipeOpen(app, "Settings redesign", leading: false)
        shot("6-swipe-trailing")
        app.terminate()

        app = herdr([:])
        swipeOpen(app, "Ship relay 1.4", leading: true)
        app.buttons.matching(NSPredicate(format: "label IN {'Later', '稍后'}")).firstMatch.tap()
        sleep(2)
        shot("7-later-choices")
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Tomorrow' OR label BEGINSWITH '明早'")).firstMatch.tap()
        sleep(1)
        shot("8-later-toast")
        app.terminate()

        app = herdr(["ALMA_DEV_HERDR_LINK": "reconnecting"])
        shot("9-reconnecting")
        app.terminate()

        app = herdr(["ALMA_DEV_HERDR_OPEN": "p1"], wait: "Do you want to proceed?")
        shot("10-approval")
        app.terminate()
    }

    /// A permission prompt read off a real pane (desktop-native's
    /// testdata/permission-screens): a command taller than the pane, its
    /// title off the top, then the whole panel; folded, then unfolded.
    func testPromptContextShots() throws {
        try XCTSkipIf(dir == nil, "no DESIGN_SHOTS_DIR")
        let fixtures = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
            .appendingPathComponent("desktop-native/internal/herdr/testdata/permission-screens")
        let style = ProcessInfo.processInfo.environment["DESIGN_SHOTS_STYLE"] ?? "light"
        for (name, file) in [("clipped", "screenshot-2026-11-30-112x33.txt"), ("full", "heredoc-full-120x75.txt")] {
            let screen = try String(contentsOf: fixtures.appendingPathComponent(file), encoding: .utf8)
            let app = herdr(["ALMA_DEV_HERDR_OPEN": "p1", "ALMA_DEV_HERDR_SCREEN": screen], wait: "Do you want to proceed?")
            shot("prompt-\(name)-collapsed-\(style)")
            let toggle = app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Show all' OR label BEGINSWITH '展开全部'")).firstMatch
            if toggle.waitForExistence(timeout: 3) {
                let question = app.staticTexts["Do you want to proceed?"].firstMatch
                let top = question.frame.minY
                toggle.tap()
                sleep(1)
                shot("prompt-\(name)-expanded-\(style)")
                // Unfolded, the card grows up to the header (the clipped one
                // has room to); one already there keeps its place and scrolls.
                if name == "clipped" {
                    XCTAssertLessThan(question.frame.minY, top - 40, "the card didn't grow")
                } else {
                    XCTAssertLessThanOrEqual(question.frame.minY, top + 1, "the card shrank")
                }
                XCTAssertGreaterThan(question.frame.minY, app.buttons.firstMatch.frame.maxY - 1, "the card went under the header")
                XCTAssertTrue(app.buttons.matching(NSPredicate(format: "label IN {'Show less', '收起'}")).firstMatch.exists)
            } else {
                print("SHOTS: \(file) fits in 12 lines, no Show all")
            }
            app.terminate()
        }
    }

    /// A row's pull request, and its actions in the row's menu. A row that
    /// waits for you says so instead of its number.
    func testPRShots() throws {
        try XCTSkipIf(dir == nil, "no DESIGN_SHOTS_DIR")
        let app = herdr([:])
        XCTAssertTrue(app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS '815'")).firstMatch.waitForExistence(timeout: 15))
        shot("pr-1-list")
        app.staticTexts["Fix the iOS archive"].firstMatch.press(forDuration: 1.2)
        sleep(2)
        shot("pr-2-menu-failing")
        XCTAssertTrue(app.descendants(matching: .any).matching(NSPredicate(format: "label IN {'Fix CI', '修复 CI'}")).firstMatch.exists)
        // Out of the menu: a tap on the dimmed list beside it.
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.5)).tap()
        sleep(2)
        app.staticTexts["Settings redesign"].firstMatch.press(forDuration: 1.2)
        sleep(2)
        shot("pr-3-menu-green")
        let merge = app.descendants(matching: .any).matching(NSPredicate(format: "label BEGINSWITH 'Merge' OR label BEGINSWITH '合并'")).firstMatch
        XCTAssertTrue(merge.exists)
        merge.tap()
        sleep(2)
        shot("pr-4-merge-confirm")
        app.terminate()
    }
}
