import XCTest

/// What an iPhone on iOS 17 could not do (postmortem/619): a Markdown file
/// closed the app, and a conversation would not scroll. Run on the oldest
/// simulator there is; it passes on the newest as well.
final class OldSystemUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func launch(_ env: [String: String], _ args: [String] = []) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-phone.use", "both"] + args
        app.launchEnvironment = env.merging(["ALMA_DEV_NO_SAFE_MODE": "1"]) { a, _ in a }
        app.launch()
        return app
    }

    private func text(_ app: XCUIApplication, _ words: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", words)).firstMatch
    }

    /// Every line of words in `list`, and how far down it is.
    @MainActor private func lines(_ list: XCUIElement) throws -> [(String, CGFloat)] {
        var out: [(String, CGFloat)] = []
        func walk(_ s: any XCUIElementSnapshot) {
            if s.elementType == .staticText, !s.label.isEmpty { out.append((s.label, s.frame.minY)) }
            s.children.forEach(walk)
        }
        walk(try list.snapshot())
        return out
    }

    /// How far the page went between two looks at it: the way most of its
    /// lines agree on (the same words may stand on it more than once).
    private func moved(_ before: [(String, CGFloat)], _ after: [(String, CGFloat)]) -> CGFloat? {
        var votes: [Int: Int] = [:]
        for (words, y) in before { for (same, to) in after where same == words { votes[Int((to - y).rounded()), default: 0] += 1 } }
        return votes.max { ($0.value, -abs($0.key)) < ($1.value, -abs($1.key)) }.map { CGFloat($0.key) }
    }

    func testAMarkdownFileOpensAndScrolls() throws {
        let dir = "/tmp/alma-old-system-\(UUID().uuidString)"
        try FileManager.default.createDirectory(atPath: dir + "/content", withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(atPath: dir) }
        var lines = ["# Notes on the release", "", "Some words before the list, enough of them to take two lines on a phone of any width."]
        for n in 1...30 {
            lines += ["", "## Part \(n)", "", "- one **bold** and `code`", "- two is long enough to go on to a second line, under the first word of it", "  - inner", "  1. a number", "- three",
                      "", "1. first", "2. second", "", "Then a paragraph with [a link](https://alma.now) in it.", "", "| a | b |", "|---|---|", "| \(n) | 2 |"]
        }
        lines += ["", "THE LAST LINE"]
        let file = try JSONSerialization.data(withJSONObject: ["content": lines.joined(separator: "\n"), "language": "markdown"])
        try file.write(to: URL(fileURLWithPath: dir + "/content/notes.md.json"))
        try Data(#"{"files":[{"name":"notes.md","path":"notes.md","type":"file","size":4210}]}"#.utf8).write(to: URL(fileURLWithPath: dir + "/tree.json"))

        let app = launch(["ALMA_DEV_SCREEN": "files", "ALMA_DEV_FILES_FIXTURE": dir])
        XCTAssertTrue(text(app, "notes.md").waitForExistence(timeout: 30))
        text(app, "notes.md").tap()
        XCTAssertTrue(text(app, "Notes on the release").waitForExistence(timeout: 15), "the file never showed")
        let end = text(app, "THE LAST LINE")
        for _ in 0..<40 where !(end.exists && end.isHittable) { app.swipeUp(velocity: .fast) }
        XCTAssertTrue(end.exists, "the end was never reached")
        for _ in 0..<4 { app.swipeDown(velocity: .fast) }
        app.navigationBars.buttons.firstMatch.tap()
        XCTAssertTrue(text(app, "notes.md").waitForExistence(timeout: 10))
        XCTAssertEqual(app.state, .runningForeground)
    }

    /// A chat opened over Alma's home, whose header is the page's own: the
    /// one that did not move, while Alma's own conversation did.
    @MainActor func testAChatOverTheHomeScrolls() throws {
        try scrolls(["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_THREADS_PERSONAL": "1", "ALMA_DEV_THREADS_OPEN": "c1"])
    }

    @MainActor func testAChatOverTheListScrolls() throws {
        try scrolls(["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_THREADS_OPEN": "c1"])
    }

    @MainActor func testALongChatScrolls() throws {
        try scrolls(["ALMA_DEV_SCREEN": "design", "ALMA_DEV_DESIGN_IDLE": "1", "ALMA_DEV_DESIGN_LONG": "12"])
    }

    @MainActor func testAnAgentsChatScrolls() throws {
        try scrolls(["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_HERDR_OPEN": "p4", "ALMA_DEV_HERDR_LONG": "20"], list: "agentChatList")
    }

    /// Anchors lie under the composer too, and leave its touches alone.
    @MainActor func testATapOnTheComposerWrites() throws {
        let app = launch(["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_THREADS_PERSONAL": "1", "ALMA_DEV_THREADS_OPEN": "c1"])
        let field = app.descendants(matching: .any)["composerField"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 30))
        field.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).tap()
        let focused = expectation(for: NSPredicate(format: "hasKeyboardFocus == YES"), evaluatedWith: field)
        wait(for: [focused], timeout: 5)
        app.typeText("hello")
        // The words are the field's value; iOS 17 keeps its label.
        let written = expectation(for: NSPredicate(format: "value CONTAINS 'hello'"), evaluatedWith: field)
        wait(for: [written], timeout: 5)
    }

    /// Opens at the end; a finger pulls the page down, twice, and what was
    /// on it goes along. With the water of a finger on the page, and without.
    @MainActor private func scrolls(_ env: [String: String], list id: String? = nil, line: UInt = #line) throws {
        for args in [["-chat.water", "YES"], ["-chat.water", "NO"]] {
            let app = launch(env, args)
            let list = id.map { app.collectionViews[$0] } ?? app.collectionViews.firstMatch
            XCTAssertTrue(list.waitForExistence(timeout: 30), line: line)
            sleep(2)
            for pull in 1...2 {
                let before = try lines(list)
                XCTAssertFalse(before.isEmpty, "no words on the page", line: line)
                app.coordinate(withNormalizedOffset: CGVector(dx: 0.45, dy: 0.4))
                    .press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.45, dy: 0.65)), withVelocity: 500, thenHoldForDuration: 0.2)
                let went = try XCTUnwrap(moved(before, lines(list)), "none of the words are left", line: line)
                XCTAssertGreaterThan(went, 80, "the page stayed where it was (pull \(pull), \(args))", line: line)
            }
            app.terminate()
        }
    }
}
