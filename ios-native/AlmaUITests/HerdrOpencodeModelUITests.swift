import XCTest

/// OpenCode's model and level, picked for a new chat and switched in a
/// running one (X: @elespitter): only where the computer says it can, with
/// Default among the levels, and its refusal said. PNGs go to
/// DESIGN_SHOTS_DIR.
@MainActor
final class HerdrOpencodeModelUITests: XCTestCase {
    private var app: XCUIApplication!
    private var log = ""

    private func save(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(_ env: [String: String]) {
        log = NSTemporaryDirectory() + "opencode-\(UUID().uuidString).log"
        app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_HERDR_PROMPT_LOG": log].merging(env) { $1 }
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
    }

    /// What the agent was sent.
    private var sent: [String] {
        ((try? String(contentsOfFile: log, encoding: .utf8)) ?? "").split(separator: "\n")
            .compactMap { try? JSONDecoder().decode(String.self, from: Data($0.utf8)) }
    }

    private var picker: XCUIElement { app.buttons["agentPicker"].firstMatch }
    private var effort: XCUIElement { app.buttons["composerEffort"].firstMatch }

    private func says(_ button: XCUIElement, _ label: String, _ what: String) {
        let there = XCTNSPredicateExpectation(predicate: NSPredicate(format: "label == %@", label), object: button)
        XCTAssertEqual(XCTWaiter.wait(for: [there], timeout: 8), .completed, "\(what): the button says \(button.exists ? button.label : "nothing")")
        XCTAssertTrue(app.textViews.firstMatch.exists, "\(what): the chat gave way to the terminal")
    }

    private func pick(_ row: String, from button: XCUIElement, shot: String? = nil) {
        button.tap()
        let row = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", row)).firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 5), "no such row")
        if let shot { sleep(1); save(shot) }
        row.tap()
    }

    func testARunningChatSwitches() {
        launch(["ALMA_DEV_HERDR_OPENCODE": "1", "ALMA_DEV_HERDR_OPEN": "p5"])
        XCTAssertTrue(picker.waitForExistence(timeout: 30), "no model button")
        // Two providers have this model, and the session names no level: the
        // config's "high" isn't its.
        says(picker, "Model, Opus at Work", "at first")
        says(effort, "Reasoning effort, Default", "at first")
        save("opencode-1-chat")

        pick("High", from: effort, shot: "opencode-2-levels")
        says(effort, "Reasoning effort, High", "picked")
        pick("Default", from: effort)
        says(effort, "Reasoning effort, Default", "back")

        pick("Claude Opus 5.5", from: picker, shot: "opencode-3-models")
        says(picker, "Model, Claude Opus 5.5", "picked")
        sleep(3)
        says(picker, "Model, Claude Opus 5.5", "a while later")

        pick("Locked", from: picker)
        let refusal = app.staticTexts.matching(NSPredicate(format: "label CONTAINS 'OpenCode has no model mine/locked'")).firstMatch
        XCTAssertTrue(refusal.waitForExistence(timeout: 8), "the refusal isn't said")
        says(picker, "Model, Claude Opus 5.5", "refused")
        save("opencode-4-refused")

        pick("GLM 5", from: picker)
        says(picker, "Model, GLM 5", "without levels")
        XCTAssertTrue(effort.waitForNonExistence(timeout: 5), "levels for a model without any")
        save("opencode-5-no-levels")
        XCTAssertEqual(sent, ["/effort high", "/effort default", "/model anthropic/claude-opus-5-5", "/model mine/locked", "/model zai/glm-5"])
    }

    func testAnOlderComputerShowsNoPicker() {
        launch(["ALMA_DEV_HERDR_OPENCODE": "old", "ALMA_DEV_HERDR_OPEN": "p5"])
        XCTAssertTrue(app.textViews.firstMatch.waitForExistence(timeout: 30))
        sleep(4)
        XCTAssertFalse(picker.exists)
        XCTAssertFalse(effort.exists)
        save("opencode-6-older")
    }

    func testANewChatStartsOnThePick() {
        launch(["ALMA_DEV_HERDR_OPENCODE": "1", "ALMA_DEV_HERDR_NEWTAB": "w2"])
        XCTAssertTrue(picker.waitForExistence(timeout: 30), "no model button")
        says(picker, "Model, Claude Opus 5.5", "at first")
        pick("Opus at Work", from: picker, shot: "opencode-7-new-models")
        says(picker, "Model, Opus at Work", "picked")
        pick("Medium", from: effort)
        says(effort, "Reasoning effort, Medium", "picked")
        save("opencode-8-new")
        let input = app.textViews.firstMatch
        input.tap()
        input.typeText("Index the docs")
        app.descendants(matching: .any).matching(NSPredicate(format: "identifier == 'composerSend' OR label == 'Send'")).firstMatch.tap()
        let gone = XCTNSPredicateExpectation(predicate: NSPredicate { [self] _, _ in MainActor.assumeIsolated { !sent.isEmpty } }, object: nil)
        XCTAssertEqual(XCTWaiter.wait(for: [gone], timeout: 10), .completed, "nothing was started")
        XCTAssertEqual(sent.first, "launch --model work/claude-opus-5-5 --variant medium")
    }
}
