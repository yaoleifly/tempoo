import XCTest

/// A squad's questions, answered where they show (X: @GoodMan_Lee): first in
/// the sheet, in any words; only what an agent itself waits with sends to its
/// conversation. PNGs go to DESIGN_SHOTS_DIR.
@MainActor
final class LegionAskUITests: XCTestCase {
    private var app: XCUIApplication!
    private var log = ""

    private func save(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func sheet(_ mode: String) {
        log = NSTemporaryDirectory() + "legion-\(UUID().uuidString).log"
        app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_HERDR_OPEN": "p1",
                                 "ALMA_DEV_LEGION": mode, "ALMA_DEV_LEGION_SHEET": "1", "ALMA_DEV_HERDR_PROMPT_LOG": log]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
    }

    private func text(_ part: String) -> XCUIElement {
        app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", part)).firstMatch
    }

    private func gone(_ e: XCUIElement, _ what: String) {
        XCTAssertTrue(e.waitForNonExistence(timeout: 8), "\(what) still shows")
    }

    private func sent(_ part: String) -> Bool {
        ((try? String(contentsOfFile: log, encoding: .utf8)) ?? "").contains(part)
    }

    func testQuestionsAreAnsweredInTheSheet() {
        sheet("1")
        let webhook = text("Should the v1 webhook route stay")
        XCTAssertTrue(webhook.waitForExistence(timeout: 40), "no question in the sheet")
        sleep(1)
        save("legion-asks-1")

        // Typed and sent.
        let own = app.descendants(matching: .any)["legionAskOwn"].firstMatch
        XCTAssertTrue(own.exists, "nowhere to type an answer")
        own.tap()
        own.typeText("It can go")
        sleep(1)
        save("legion-asks-2-typed")
        app.buttons["legionAskSend"].firstMatch.tap()
        gone(webhook, "the answered question")
        XCTAssertTrue(sent("It can go"), "the words didn't go out")

        // Options, or one's own words; closed instead.
        let test = text("Run the leap-year test now?")
        XCTAssertTrue(test.exists)
        app.buttons["Other…"].firstMatch.tap()
        XCTAssertTrue(app.descendants(matching: .any)["legionAskOwn"].firstMatch.waitForExistence(timeout: 5), "Other… gives no field")
        sleep(1)
        save("legion-asks-3-other")
        app.buttons["legionAskClose"].firstMatch.tap()
        gone(test, "the closed question")
        XCTAssertTrue(sent("\"dismiss\":true"), "not closed: \((try? String(contentsOfFile: log, encoding: .utf8)) ?? "")")

        // The rework keeps its two answers alone.
        XCTAssertTrue(text("sent billing back twice").exists)
        XCTAssertFalse(app.buttons["Other…"].exists)
        XCTAssertFalse(app.buttons["legionAskClose"].exists)
        // What bravo's own agent waits with is on top too, above the members.
        XCTAssertLessThan(text("Allow go test").frame.minY, text("X-Ray").frame.minY)
        save("legion-asks-4")
    }

    func testThePlanSaysItWaits() {
        sheet("briefing")
        XCTAssertTrue(text("To confirm").waitForExistence(timeout: 40), "nothing says the plan waits")
        sleep(1)
        save("legion-asks-5-plan")
    }
}
