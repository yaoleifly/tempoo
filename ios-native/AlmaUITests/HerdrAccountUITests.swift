import XCTest

/// The login a new agent chat starts on (X: @denia37x), picked in its More
/// menu where the computer has more than one. PNGs go to DESIGN_SHOTS_DIR.
@MainActor
final class HerdrAccountUITests: XCTestCase {
    private var app: XCUIApplication!
    private var log = ""

    private func save(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func newChat(in workspace: String) {
        log = NSTemporaryDirectory() + "account-\(UUID().uuidString).log"
        app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_HERDR_PROMPT_LOG": log,
                                 "ALMA_DEV_HERDR_ACCOUNTS": "1", "ALMA_DEV_HERDR_NEWTAB": workspace]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        XCTAssertTrue(app.textViews.firstMatch.waitForExistence(timeout: 30), "no new chat")
    }

    private var more: XCUIElement { app.buttons["composerMore"].firstMatch }
    private func row(_ title: String) -> XCUIElement { app.buttons[title].firstMatch }

    private func pick(_ title: String, shot: String? = nil) {
        XCTAssertTrue(more.waitForExistence(timeout: 10), "no More button")
        more.tap()
        XCTAssertTrue(row(title).waitForExistence(timeout: 5), "no such login")
        if let shot { sleep(1); save(shot) }
        row(title).tap()
    }

    private func saysMessage(_ to: String) {
        let there = app.descendants(matching: .any).matching(NSPredicate(format: "label == %@ OR placeholderValue == %@ OR value == %@", "Message \(to)", "Message \(to)", "Message \(to)")).firstMatch
        XCTAssertTrue(there.waitForExistence(timeout: 6), "the message box doesn't say \(to)")
    }

    func testANewChatStartsOnThePickedLogin() {
        newChat(in: "hc:w7")
        // The one picked last is kept: back to the default first.
        pick("Default account")
        saysMessage("Claude")
        pick("Work", shot: "account-1-menu")
        saysMessage("Claude (Work)")
        save("account-2-picked")
        let input = app.textViews.firstMatch
        input.tap()
        input.typeText("Index the docs")
        app.descendants(matching: .any).matching(NSPredicate(format: "identifier == 'composerSend' OR label == 'Send'")).firstMatch.tap()
        let sent = XCTNSPredicateExpectation(predicate: NSPredicate { [self] _, _ in
            MainActor.assumeIsolated { ((try? String(contentsOfFile: log, encoding: .utf8)) ?? "").contains("launch on acc1") }
        }, object: nil)
        XCTAssertEqual(XCTWaiter.wait(for: [sent], timeout: 10), .completed, "started on another login")
    }

    /// Accounts are Herdr Core's: elsewhere the menu says nothing of them.
    func testNoLoginsWhereTheyCantBeUsed() {
        newChat(in: "w2")
        XCTAssertTrue(more.waitForExistence(timeout: 10), "no More button")
        more.tap()
        sleep(2)
        XCTAssertFalse(row("Work").exists)
        XCTAssertFalse(row("Default account").exists)
    }
}
