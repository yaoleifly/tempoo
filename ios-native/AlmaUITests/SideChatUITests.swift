import XCTest

/// Side chats on the phone, against the stand-in Mac that keeps them
/// (ALMA_DEV_SIDE_CHAT=1): `/side` in a chat and in an agent's session, the
/// answer, letting it run commands, and bringing it back to the composer.
/// PNGs go to DESIGN_SHOTS_DIR (TEST_RUNNER_DESIGN_SHOTS_DIR);
/// DESIGN_SHOTS_APPEARANCE=dark|light picks the theme, DESIGN_SHOTS_LANG=zh-Hans the language.
final class SideChatUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private var env: [String: String] { ProcessInfo.processInfo.environment }
    private var appearance: String { env["DESIGN_SHOTS_APPEARANCE"] ?? "light" }
    private var language: String { env["DESIGN_SHOTS_LANG"] ?? "en" }

    private func shot(_ name: String) {
        guard let dir = env["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name)-\(appearance)-\(language).png"))
    }

    private func open(_ more: [String: String]) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments += ["-AppleLanguages", "(\(language))", "-AppleLocale", language == "en" ? "en_US" : "zh_CN"]
        app.launchEnvironment = ["ALMA_DEV_SIDE_CHAT": "1", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_APPEARANCE": appearance].merging(more) { $1 }
        app.launch()
        return app
    }

    private func text(_ app: XCUIApplication, _ part: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@ OR value CONTAINS %@", part, part)).firstMatch
    }

    /// Asks with `/side` from the page on screen and waits for the answer.
    private func ask(_ app: XCUIApplication, _ question: String, _ name: String) {
        let field = app.textViews.firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 40), "the composer")
        sleep(1)
        field.tap()
        field.typeText("/si")
        XCTAssertTrue(app.staticTexts["/side"].waitForExistence(timeout: 10), "/side among the commands")
        sleep(1)
        shot(name + "-1-command")
        field.typeText("de " + question)
        app.buttons.matching(NSPredicate(format: "label IN {'Send', '发送'}")).firstMatch.tap()

        let back = app.buttons["sideChatBringBack"]
        XCTAssertTrue(back.waitForExistence(timeout: 20), "the answer can be brought back")
        XCTAssertTrue(text(app, "The workflow uploads from there").waitForExistence(timeout: 10), "the whole answer")
        sleep(1)
        let bar = app.buttons.matching(NSPredicate(format: "label IN {'Done', '完成'}")).firstMatch.frame.maxY
        let rows = Set(app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", question)).allElementsBoundByIndex
            .map { $0.frame }.filter { $0.minY > bar && $0.height < 90 }.map { Int($0.midY / 20) })
        XCTAssertEqual(rows.count, 1, "the question stands there once: \(rows)")
        shot(name + "-2-answered")
    }

    func testBesideAChat() {
        let app = open(["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_THREADS_OPEN": "c2"])
        ask(app, "Which folder is that?", "chat")
        let runs = app.switches["sideChatRuns"]
        XCTAssertTrue(runs.exists)
        XCTAssertEqual(runs.value as? String, "0", "it only reads until told otherwise")
        (runs.switches.firstMatch.exists ? runs.switches.firstMatch : runs).tap()
        XCTAssertTrue(NSPredicate(format: "value == '1'").evaluate(with: runs) || runs.waitForExistence(timeout: 2))
        sleep(1)
        XCTAssertEqual(runs.value as? String, "1")
        app.buttons["sideChatMenu"].tap()
        sleep(1)
        shot("chat-3-menu")
        app.buttons.matching(NSPredicate(format: "label IN {'New Side Chat', '新建旁聊'}")).firstMatch.tap()
        sleep(1)
        shot("chat-4-new")
        let earlier = app.buttons["Which folder is that?"].firstMatch
        XCTAssertTrue(earlier.waitForExistence(timeout: 5), "the first is among the earlier ones")
        earlier.tap()
        XCTAssertTrue(app.buttons["sideChatBringBack"].waitForExistence(timeout: 10))
        sleep(1)
        app.buttons["sideChatBringBack"].tap()
        XCTAssertTrue(app.buttons["sideChatBringBack"].waitForNonExistence(timeout: 10), "back in the chat")
        sleep(1)
        shot("chat-5-back")
    }

    func testBesideAnAgent() {
        let app = open(["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_HERDR_OPEN": "p3"])
        ask(app, "What did it change?", "agent")
        app.buttons["sideChatBringBack"].tap()
        XCTAssertTrue(app.buttons["sideChatBringBack"].waitForNonExistence(timeout: 10), "back in the session")
        XCTAssertTrue(app.buttons["cancelReply"].waitForExistence(timeout: 5), "it waits as a quote over the composer")
        sleep(1)
        shot("agent-3-back")
    }

    /// An agent on the other paired computer: that computer's Alma answers.
    func testBesideAnAgentOnAnotherComputer() {
        let app = open(["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_HERDR_PEERS": "Studio", "ALMA_DEV_HERDR_OPEN": "@dev-peer-0/p3"])
        ask(app, "What did it change?", "far")
        XCTAssertTrue(text(app, "On Studio: Only the archive script").exists, "Studio's own Alma answered")
        let link = app.links["archive.md"].firstMatch
        XCTAssertTrue(link.waitForExistence(timeout: 5), "the file it names is a link")
        link.tap()
        XCTAssertTrue(text(app, "From the disk of Studio").waitForExistence(timeout: 10), "opened from Studio, where it is")
        sleep(1)
        shot("far-file")
        app.buttons.matching(NSPredicate(format: "label IN {'Done', '完成'}")).allElementsBoundByIndex.last?.tap()
        XCTAssertTrue(text(app, "From the disk of Studio").waitForNonExistence(timeout: 5))
        app.buttons["sideChatBringBack"].tap()
        XCTAssertTrue(app.buttons["sideChatBringBack"].waitForNonExistence(timeout: 10), "back in the session")
        XCTAssertTrue(app.buttons["cancelReply"].waitForExistence(timeout: 5), "it waits as a quote over the composer")
        sleep(1)
        shot("far-3-back")
    }

    func testFromAPassage() {
        let app = open(["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_THREADS_OPEN": "c2"])
        let reply = text(app, "Rebuild it for both slices")
        XCTAssertTrue(reply.waitForExistence(timeout: 40))
        sleep(1)
        reply.press(forDuration: 1.2)
        sleep(1)
        shot("passage-1-pressed")
        app.buttons.matching(NSPredicate(format: "label IN {'Select Text', '选择文本', '选取文字', '选择文字'}")).firstMatch.tap()
        let page = app.textViews.containing(NSPredicate(format: "value CONTAINS 'The vendored SQLite'")).firstMatch
        let words = page.exists ? page : app.textViews.element(boundBy: app.textViews.count - 1)
        XCTAssertTrue(words.waitForExistence(timeout: 10))
        sleep(1)
        words.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.05)).doubleTap()
        sleep(1)
        shot("passage-2-selected")
        app.buttons["askInSideChat"].firstMatch.tap()
        XCTAssertTrue(app.buttons["cancelReply"].waitForExistence(timeout: 10), "the passage waits in a side chat's composer")
        sleep(1)
        shot("passage-3-side")
    }
}
