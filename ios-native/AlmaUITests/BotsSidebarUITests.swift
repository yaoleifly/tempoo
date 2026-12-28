import XCTest

/// The faces over the chat list: Alma (beside a page), every enabled bot and
/// their rooms in one row, then "+" for a new one. A tap opens the chat, a
/// long press has what can be done with it, and none of their chats is in
/// the list under them as well.
final class BotsSidebarUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private let room = "Designer & Product Manager"

    private func shot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }

    private func launch(layout: String = "recents", almaFace: Bool = false, bots: String = "1") -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_THREADS_BOTS": bots,
                                 "ALMA_DEV_THREADS_LAYOUT": layout, "ALMA_DEV_THREADS_PERSONAL": almaFace ? "1" : "0",
                                 // The computer, by a name nobody else on the page has.
                                 "ALMA_DEV_SWITCHER_TITLE": "Mac mini"]
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        return app
    }

    private func face(_ app: XCUIApplication, _ name: String) -> XCUIElement {
        app.buttons.matching(NSPredicate(format: "label == %@", name)).firstMatch
    }

    private func gone(_ e: XCUIElement, _ message: String) {
        let p = XCTNSPredicateExpectation(predicate: NSPredicate(format: "exists == false"), object: e)
        XCTAssertEqual(XCTWaiter().wait(for: [p], timeout: 5), .completed, message)
    }

    private func isTheListOf(_ app: XCUIApplication, _ title: String) -> Bool {
        app.descendants(matching: .any).matching(NSPredicate(format: "label == %@", title)).firstMatch.exists
    }

    /// The room's chat (c3) and Designer's 1:1 chat (c2) are faces, not in
    /// the chat list under them as well.
    private func assertNoFaceChatsInTheList(_ app: XCUIApplication) {
        for title in ["Landing page hero copy", "Why is Friday's TestFlight build missing"] {
            XCTAssertFalse(isTheListOf(app, title), "\(title) is in the chat list too")
        }
    }

    /// The bots used most go to the front: arranged from a bot's menu by
    /// dragging, and put back from the same page (X: @ycyc0421).
    func testArrangesTheBots() {
        let app = launch(bots: "4")
        let writer = face(app, "Writer"), designer = face(app, "Designer")
        XCTAssertTrue(designer.waitForExistence(timeout: 30), "no Designer")
        XCTAssertLessThan(designer.frame.midX, writer.frame.midX)
        designer.press(forDuration: 1.2)
        let arrange = app.buttons["Arrange Bots"]
        XCTAssertTrue(arrange.waitForExistence(timeout: 5), "no Arrange Bots in the bot's menu")
        shot("ios-bots-order-menu")
        arrange.tap()
        XCTAssertTrue(app.navigationBars["Arrange Bots"].waitForExistence(timeout: 5), "no page to arrange them on")
        let restore = app.buttons["Restore Default Order"]
        XCTAssertFalse(restore.isEnabled, "nothing to restore yet")
        func grip(_ name: String) -> XCUIElement {
            app.descendants(matching: .any).matching(NSPredicate(format: "label BEGINSWITH 'Reorder' AND label CONTAINS %@", name)).firstMatch
        }
        XCTAssertTrue(grip("Writer").waitForExistence(timeout: 5), "nothing to drag Writer by")
        grip("Writer").press(forDuration: 0.6, thenDragTo: grip("Designer"))
        XCTAssertLessThan(grip("Writer").frame.midY, grip("Designer").frame.midY, "Writer didn't go up")
        XCTAssertTrue(restore.isEnabled, "no way back to the default order")
        shot("ios-bots-order")
        app.buttons["Done"].tap()
        gone(restore, "Done left the page up")
        XCTAssertLessThan(writer.frame.midX, designer.frame.midX, "the faces aren't in the order given")
        shot("ios-bots-order-faces")
        designer.press(forDuration: 1.2)
        arrange.tap()
        XCTAssertTrue(restore.waitForExistence(timeout: 5))
        restore.tap()
        XCTAssertFalse(restore.isEnabled)
    }

    func testFacesOverTheList() {
        let app = launch()
        XCTAssertTrue(face(app, "Designer").waitForExistence(timeout: 30), "no Designer")
        XCTAssertTrue(face(app, "Product Manager").exists, "no Product Manager")
        XCTAssertTrue(face(app, room).exists, "no room")
        XCTAssertTrue(isTheListOf(app, "Fix the iOS archive on CI"), "the other chats went with the faces")
        XCTAssertFalse(isTheListOf(app, "Retired"), "a disabled bot is there")
        assertNoFaceChatsInTheList(app)
        // One row, on one line.
        XCTAssertEqual(face(app, "Designer").frame.midY, face(app, room).frame.midY, accuracy: 1, "the room isn't in the bots' row")
        shot("ios-faces")

        // + → New Room: a name and members, nothing else; Create waits for
        // a bot.
        let plus = app.buttons["threadsNewBot"].firstMatch
        XCTAssertTrue(plus.waitForExistence(timeout: 5), "no + at the end of the faces")
        for _ in 0..<3 where !plus.isHittable { face(app, room).swipeLeft() }
        plus.tap()
        let new = app.buttons["New Room"].firstMatch
        XCTAssertTrue(new.waitForExistence(timeout: 5), "no New Room in the + menu")
        XCTAssertTrue(app.buttons["New Bot"].exists, "no New Bot in the + menu")
        shot("ios-faces-new")
        new.tap()
        let create = app.buttons["Create"]
        XCTAssertTrue(create.waitForExistence(timeout: 5), "no New Room sheet")
        XCTAssertTrue(app.navigationBars["New Room"].exists, "the sheet isn't New Room")
        XCTAssertFalse(create.isEnabled, "Create with no bot picked")
        for word in ["Lead", "Roundtable", "Manual", "Mode", "Max turns", "Budget"] {
            XCTAssertFalse(isTheListOf(app, word), "New Room asks for \(word)")
        }
        app.buttons["Cancel"].tap()
        gone(create, "Cancel left New Room up")

        // Held, a bot's menu: New Room with it already picked, and the way
        // to all of them.
        let designer = face(app, "Designer")
        for _ in 0..<3 where !designer.isHittable { face(app, room).swipeRight() }
        designer.press(forDuration: 1.2)
        let with = app.buttons["New Room with @designer"]
        XCTAssertTrue(with.waitForExistence(timeout: 5), "no New Room with @designer in the bot's menu")
        shot("ios-faces-menu")
        with.tap()
        XCTAssertTrue(create.waitForExistence(timeout: 5), "no New Room sheet from the menu")
        XCTAssertTrue(create.isEnabled, "the bot wasn't picked")
        app.buttons["Cancel"].tap()
        gone(create, "Cancel left New Room up")
        designer.press(forDuration: 1.2)
        let manage = app.buttons["Manage Bots"]
        XCTAssertTrue(manage.waitForExistence(timeout: 5), "no Manage Bots in the bot's menu")
        manage.tap()
        XCTAssertTrue(app.navigationBars["Bots & Rooms"].waitForExistence(timeout: 5), "Manage Bots didn't open Bots & Rooms")
        app.buttons["Done"].tap()

        // A tap opens its 1:1 chat.
        XCTAssertTrue(designer.waitForExistence(timeout: 5))
        designer.tap()
        let title = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", "Why is Friday's TestFlight build missing")).firstMatch
        XCTAssertTrue(title.waitForExistence(timeout: 8), "Designer's face didn't open its chat")
        shot("ios-faces-dm")
    }

    /// The same faces over Projects.
    func testFacesOverProjects() {
        let app = launch(layout: "projects")
        XCTAssertTrue(face(app, "Designer").waitForExistence(timeout: 30), "no Designer")
        XCTAssertTrue(face(app, room).exists, "no room")
        assertNoFaceChatsInTheList(app)
        XCTAssertTrue(isTheListOf(app, "Fix the iOS archive on CI"), "the other chats went with them")
        shot("ios-faces-projects")
    }

    /// Alma's own face (beside a page): she isn't a bot's face too, and the
    /// room is there once (Discord: yetone, "为什么有两个 all").
    func testAlmaIsThereOnce() throws {
        let app = launch(almaFace: true)
        let alma = app.buttons["Alma, your conversation"].firstMatch
        XCTAssertTrue(app.buttons.firstMatch.waitForExistence(timeout: 30))
        guard alma.waitForExistence(timeout: 10) else { throw XCTSkip("a phone opens on her home instead") }
        XCTAssertTrue(face(app, "Designer").waitForExistence(timeout: 5), "no Designer")
        // In the faces' row: the Duo's rail has a tab of that name.
        let line = face(app, "Designer").frame
        let others = app.buttons.matching(NSPredicate(format: "label == 'Alma'")).allElementsBoundByIndex.filter { abs($0.frame.midY - line.midY) < 2 }
        XCTAssertTrue(others.isEmpty, "Alma is a bot's face beside her own")
        let rooms = app.buttons.matching(NSPredicate(format: "label == %@", room)).allElementsBoundByIndex
        XCTAssertEqual(Set(rooms.map { "\($0.frame)" }).count, 1, "the room is there twice: \(rooms.map { "\($0.frame) \($0.identifier)" })")
        assertNoFaceChatsInTheList(app)
        shot("ios-faces-alma")
    }
}
