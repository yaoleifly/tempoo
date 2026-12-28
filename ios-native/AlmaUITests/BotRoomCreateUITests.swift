import XCTest

/// A new bot is made from a room's member list and joins the room
/// (X: @Tom75921632 had to make it on the Bots page first), and each member
/// says which model it answers with.
final class BotRoomCreateUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ name: String) {
        let png = XCUIScreen.main.screenshot().pngRepresentation
        if let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] {
            try? png.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
        }
    }

    func testANewBotJoinsTheRoom() {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "bots", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_ROOM": "1"]
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()

        let members = app.buttons["Manage room members"]
        XCTAssertTrue(members.waitForExistence(timeout: 30), "no members button")
        members.tap()

        XCTAssertTrue(app.staticTexts["@ann · GPT-5.6"].waitForExistence(timeout: 10), "Ann's own model")
        XCTAssertTrue(app.staticTexts["@ben · Claude Opus 5.6"].exists, "Ben's is the default one")
        shot("room-members")

        let create = app.buttons["room-create-bot"]
        if !create.isHittable { app.swipeUp() }
        create.tap()
        let name = app.textFields.firstMatch
        XCTAssertTrue(name.waitForExistence(timeout: 10), "no name field")
        shot("room-create")
        name.tap()
        name.typeText("Zoe")
        // The members' own button of that name is under this sheet.
        let make = app.buttons.matching(NSPredicate(format: "label == 'Create Bot' AND identifier != 'room-create-bot'")).firstMatch
        XCTAssertTrue(make.waitForExistence(timeout: 5), "no Create Bot")
        make.tap()

        XCTAssertTrue(app.staticTexts["@zoe · Claude Opus 5.6"].waitForExistence(timeout: 10), "Zoe did not join")
        shot("room-joined")
    }
}
