import XCTest

/// A send's words fly from the composer into their bubble (SendFlight) and
/// the bubble is there, whole, once they land: in Alma's chat (with and
/// without a reply starting) and in an agent's. scripts/send-flight-film.sh
/// films these to check the motion frame by frame.
@MainActor
final class SendFlightUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    func testDesignChat() { send(["ALMA_DEV_SCREEN": "design", "ALMA_DEV_DESIGN_IDLE": "1"]) }
    func testDesignChatTurn() { send(["ALMA_DEV_SCREEN": "design", "ALMA_DEV_DESIGN_IDLE": "1", "ALMA_DEV_DESIGN_TURN": "1"]) }
    func testDesignChatTwoLines() {
        send(["ALMA_DEV_SCREEN": "design", "ALMA_DEV_DESIGN_IDLE": "1"],
             words: "Flight check: look at why the archive fails again and tell me which step breaks first")
    }
    /// Alma's own conversation: the message lands at the foot, just above the
    /// composer, and the keyboard goes away as it is sent.
    func testPersonalChat() { send(Self.personal) }
    func testPersonalChatTwoLines() {
        send(Self.personal, words: "Flight check: look at why the archive fails again and tell me which step breaks first")
    }
    /// The first message of all, on an empty page.
    func testPersonalChatFirstMessage() { send(Self.personal.merging(["ALMA_DEV_DESIGN_NEW": "1"]) { $1 }) }
    private static let personal = ["ALMA_DEV_SCREEN": "design", "ALMA_DEV_DESIGN_IDLE": "1", "ALMA_DEV_DESIGN_TURN": "1",
                                   "ALMA_DEV_DESIGN_PERSONAL": "1", "ALMA_DEV_DESIGN_LONG": "6"]
    /// A bot's own chat and a room, whose bubbles are drawn by BotIMStream:
    /// the words flew off and vanished in mid-air, their bubble long there.
    func testBotChat() { send(Self.bot("dm")) }
    func testBotChatTwoLines() {
        send(Self.bot("dm"), words: "Flight check: look at why the archive fails again and tell me which step breaks first")
    }
    func testBotChatFirstMessage() { send(Self.bot("dm").merging(["ALMA_DEV_DESIGN_NEW": "1"]) { $1 }) }
    /// Under a quote the bubble shows at once and the words fly into it.
    func testBotChatReply() { send(Self.bot("dm").merging(["ALMA_DEV_DESIGN_REPLY": "1"]) { $1 }) }
    func testBotRoom() { send(Self.bot("room")) }
    private static func bot(_ kind: String) -> [String: String] {
        ["ALMA_DEV_SCREEN": "design", "ALMA_DEV_DESIGN_IDLE": "1", "ALMA_DEV_DESIGN_TURN": "1",
         "ALMA_DEV_DESIGN_BOT": kind, "ALMA_DEV_DESIGN_LONG": "6"]
    }
    func testHerdrChat() { send(["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_HERDR_OPEN": "p1"]) }

    private func send(_ env: [String: String], words: String = "Flight check") {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_NO_SAFE_MODE": "1"].merging(env) { $1 }
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        // Tap the composer to focus it, then type into the text view inside
        // (Alma's puts the identifier on its container, which takes no keys;
        // an agent's field has none).
        let deadline = Date().addingTimeInterval(30)
        let named = app.descendants(matching: .any).matching(identifier: "composerField").firstMatch
        while !named.exists, !app.textViews.firstMatch.exists, !app.textFields.firstMatch.exists, Date() < deadline { sleep(1) }
        let field = named.exists ? named : (app.textViews.firstMatch.exists ? app.textViews.firstMatch : app.textFields.firstMatch)
        XCTAssertTrue(field.exists, "no composer")
        field.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5), "no keyboard")
        let input = app.textViews.firstMatch.exists ? app.textViews.firstMatch : app.textFields.firstMatch
        input.typeText(words)
        sleep(2)
        let send = app.buttons.matching(NSPredicate(format: "identifier == 'composerSend' OR label IN {'Send', '发送'}")).firstMatch
        XCTAssertTrue(send.waitForExistence(timeout: 5), "no Send")
        let started = Date()
        send.tap()
        sleep(3)
        let bubble = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@ AND identifier != 'composerField'", String(words.prefix(12)))).firstMatch
        XCTAssertTrue(bubble.waitForExistence(timeout: 5), "the sent message never showed")
        XCTAssertLessThan(Date().timeIntervalSince(started), 15, "the app hung after Send")
        XCTAssertEqual(app.state, .runningForeground)
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = "landed"
        a.lifetime = .keepAlways
        add(a)
    }
}
