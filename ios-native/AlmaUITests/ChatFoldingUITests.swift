import XCTest

/// Settings → Tool calls and Fold thinking in Alma's own chat
/// (ALMA_DEV_SCREEN=design): how a run of steps starts, live and in
/// history, and that a tap wins (X: @elespitter). PNGs go to
/// DESIGN_SHOTS_DIR.
@MainActor
final class ChatFoldingUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() async throws { continueAfterFailure = false }

    private func save(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(_ fold: String, _ env: [String: String]) {
        app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "design", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_HERDR_FOLD": fold].merging(env) { $1 }
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        XCTAssertTrue(app.textViews.firstMatch.waitForExistence(timeout: 30))
    }

    private func shows(_ words: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", words)).firstMatch
    }

    private func lowest(_ label: String) throws -> XCUIElement {
        try XCTUnwrap(app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", label)).allElementsBoundByIndex.max { $0.frame.minY < $1.frame.minY }, label)
    }

    func testExpandedOpensHistory() throws {
        launch("always", ["ALMA_DEV_DESIGN_FOLD": "1"])
        XCTAssertTrue(shows("the lock belongs in Get").waitForExistence(timeout: 5), "a run starts open")
        sleep(1)
        save("chat-1-always")
        try lowest("Collapse activity").tap()
        sleep(1)
        XCTAssertFalse(shows("the lock belongs in Get").exists, "a tap folds it")
    }

    func testFoldedKeepsALiveRunToItsLine() throws {
        launch("never", ["ALMA_DEV_DESIGN_THINK": "1"])
        sleep(10)
        XCTAssertFalse(shows("List private chat logs").exists, "a live run starts as its line")
        save("chat-2-never-live")
        try lowest("Expand activity").tap()
        XCTAssertTrue(shows("List private chat logs").waitForExistence(timeout: 5), "a tap opens it")
        save("chat-3-never-opened")
    }

    /// On Automatic it folds the running turn whole, as it did before the
    /// setting had a row here; with the calls expanded, only the thoughts.
    func testFoldThinkingKeepsAThoughtForATap() throws {
        launch("auto+thinking", ["ALMA_DEV_DESIGN_THINK": "1"])
        sleep(10)
        XCTAssertFalse(shows("List private chat logs").exists, "the running turn is its line")
        app.terminate()

        launch("always+thinking", ["ALMA_DEV_DESIGN_THINK": "1"])
        XCTAssertTrue(shows("List private chat logs").waitForExistence(timeout: 20), "the calls show")
        sleep(3)
        XCTAssertFalse(shows("richest source for reflections").exists, "a thought waits for a tap")
        save("chat-4-thinking-folded")
        let run = try lowest("Collapse activity").frame.minY
        let thoughts = app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Thought'")).allElementsBoundByIndex.filter { $0.frame.minY > run }
        try XCTUnwrap(thoughts.min { $0.frame.minY < $1.frame.minY }, "no thought to tap").tap()
        XCTAssertTrue(shows("richest source for reflections").waitForExistence(timeout: 5), "a tap shows it")
        save("chat-5-thinking-opened")
    }
}
