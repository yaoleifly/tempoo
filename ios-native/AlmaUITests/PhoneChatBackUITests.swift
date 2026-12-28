import XCTest
import UIKit

/// Back to the list with the keyboard still up, from a chat pushed over
/// it (Discord: Ian, iPhone on iOS 27.0 — typed words in the composer,
/// Back froze the whole app; with the keyboard put away first, Back was
/// fine). Popping the page takes the keyboard down during the pop.
@MainActor
final class PhoneChatBackUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func launch() -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1"]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        return app
    }

    private func shot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }

    private func input(_ app: XCUIApplication) -> XCUIElement {
        app.textViews.firstMatch.exists ? app.textViews.firstMatch : app.textFields.firstMatch
    }

    private let rowTitle = "Why is Friday's TestFlight build missing"

    private func openChat(_ app: XCUIApplication) {
        // The row reads as one element: its title, then what else it says.
        let row = app.descendants(matching: .any).matching(NSPredicate(format: "label BEGINSWITH %@", rowTitle)).firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 30), "no chat row")
        row.tap()
    }

    /// Put the cursor in the composer, keyboard up.
    private func focusComposer(_ app: XCUIApplication, _ tag: String) {
        let field = app.descendants(matching: .any).matching(identifier: "composerField").firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 15), "no composer (\(tag))")
        field.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5), "no keyboard (\(tag))")
    }

    /// Tap the bar's Back with the keyboard up: the list comes back and
    /// the app keeps answering.
    private func backWithKeyboardUp(_ app: XCUIApplication, _ tag: String) {
        XCTAssertTrue(app.keyboards.firstMatch.exists, "the keyboard went down before Back (\(tag))")
        let bar = app.navigationBars.firstMatch
        let back = bar.buttons["BackButton"].exists ? bar.buttons["BackButton"] : bar.buttons.element(boundBy: 0)
        XCTAssertTrue(back.waitForExistence(timeout: 5), "no Back (\(tag))")
        shot("\(tag) before back")
        let started = Date()
        back.tap()
        // A main thread that hangs fails here: XCUITest cannot snapshot it.
        let compose = app.buttons.matching(identifier: "threadsNewChat").firstMatch
        XCTAssertTrue(compose.waitForExistence(timeout: 15), "the list never came back (\(tag))")
        XCTAssertLessThan(Date().timeIntervalSince(started), 15, "the app hung after Back (\(tag))")
        sleep(1)
        shot("\(tag) after back")
        // And it still answers: open the chat again and type.
        openChat(app)
        focusComposer(app, "\(tag) again")
        XCTAssertLessThan(Date().timeIntervalSince(started), 30, "the app stopped answering after Back (\(tag))")
        XCTAssertEqual(app.state, .runningForeground)
    }

    /// Words typed, not sent, then Back with the keyboard up.
    func testBackWithTypedWords() {
        let app = launch()
        openChat(app)
        focusComposer(app, "typed")
        input(app).typeText("Back check \(Int.random(in: 1000...9999))")
        sleep(1)
        backWithKeyboardUp(app, "typed")
    }

    /// Words typed, then the edge swipe back with the keyboard up.
    func testSwipeBackWithTypedWords() {
        let app = launch()
        openChat(app)
        focusComposer(app, "swipe")
        input(app).typeText("Swipe check \(Int.random(in: 1000...9999))")
        sleep(1)
        shot("swipe before back")
        let started = Date()
        let window = app.windows.firstMatch
        window.coordinate(withNormalizedOffset: CGVector(dx: 0.005, dy: 0.4))
            .press(forDuration: 0.05, thenDragTo: window.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.4)))
        let compose = app.buttons.matching(identifier: "threadsNewChat").firstMatch
        XCTAssertTrue(compose.waitForExistence(timeout: 15), "the list never came back (swipe)")
        XCTAssertLessThan(Date().timeIntervalSince(started), 15, "the app hung after swiping back")
        openChat(app)
        focusComposer(app, "swipe again")
        XCTAssertEqual(app.state, .runningForeground)
    }

    /// A page with the system's own bar, over Alma's conversation: the edge
    /// swipe back takes it away (postmortem 427).
    func testSwipeBackFromRecentlyDeleted() {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_THREADS_PERSONAL": "1", "ALMA_DEV_THREADS_TRASH": "1"]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        let bar = app.navigationBars["Recently Deleted"]
        XCTAssertTrue(bar.waitForExistence(timeout: 30), "Recently Deleted isn't open")
        sleep(1)
        let window = app.windows.firstMatch
        window.coordinate(withNormalizedOffset: CGVector(dx: 0.005, dy: 0.5))
            .press(forDuration: 0.05, thenDragTo: window.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.5)))
        XCTAssertTrue(bar.waitForNonExistence(timeout: 5), "the swipe left it there")
    }

    /// Alma's conversation: a swipe to the right brings the list in, from
    /// anywhere on it; one up or down doesn't (Discord: Kayphoon).
    func testSwipeRightOverTheConversationOpensTheList() {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_THREADS_PERSONAL": "1"]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        let compose = app.buttons.matching(identifier: "threadsNewChat").firstMatch
        let field = app.descendants(matching: .any).matching(identifier: "composerField").firstMatch
        XCTAssertTrue(app.buttons["Chats and search"].firstMatch.waitForExistence(timeout: 30), "no conversation")
        sleep(2)
        shot("home")
        let window = app.windows.firstMatch
        func drag(_ from: CGVector, _ to: CGVector, _ speed: XCUIGestureVelocity = .default, hold: TimeInterval = 0) {
            window.coordinate(withNormalizedOffset: from)
                .press(forDuration: 0.02, thenDragTo: window.coordinate(withNormalizedOffset: to), withVelocity: speed, thenHoldForDuration: hold)
        }
        drag(CGVector(dx: 0.5, dy: 0.6), CGVector(dx: 0.55, dy: 0.3))
        sleep(1)
        XCTAssertFalse(compose.exists && compose.isHittable, "scrolling opened the list")
        drag(CGVector(dx: 0.3, dy: 0.4), CGVector(dx: 0.45, dy: 0.4), .slow, hold: 0.5)
        sleep(1)
        shot("let go too soon")
        XCTAssertFalse(compose.exists && compose.isHittable, "a short pull opened the list")
        drag(CGVector(dx: 0.35, dy: 0.4), CGVector(dx: 0.9, dy: 0.42))
        XCTAssertTrue(compose.waitForExistence(timeout: 5), "the swipe didn't open the list")
        sleep(1)
        shot("list")
        XCTAssertTrue(compose.isHittable)
        openChat(app)
        XCTAssertTrue(field.waitForExistence(timeout: 15), "no chat over it")
    }

    /// Words typed, the keyboard put away by a tap on the conversation,
    /// then Back (Ian: this way round was always fine).
    func testTapAwayThenBack() {
        let app = launch()
        openChat(app)
        focusComposer(app, "tapaway")
        input(app).typeText("Tap away \(Int.random(in: 1000...9999))")
        sleep(1)
        let started = Date()
        app.windows.firstMatch.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.3)).tap()
        let nav = app.navigationBars.firstMatch
        XCTAssertTrue(nav.waitForExistence(timeout: 15), "the app hung after the tap")
        XCTAssertLessThan(Date().timeIntervalSince(started), 15, "the app hung putting the keyboard away")
        sleep(1)
        XCTAssertFalse(app.keyboards.firstMatch.exists, "the tap left the keyboard up")
        let back = nav.buttons["BackButton"].exists ? nav.buttons["BackButton"] : nav.buttons.element(boundBy: 0)
        back.tap()
        let compose = app.buttons.matching(identifier: "threadsNewChat").firstMatch
        XCTAssertTrue(compose.waitForExistence(timeout: 15), "the list never came back (tapaway)")
    }

    /// An opened chat, keyboard up, nothing typed.
    func testBackWithEmptyField() {
        let app = launch()
        openChat(app)
        focusComposer(app, "empty")
        sleep(1)
        backWithKeyboardUp(app, "empty")
    }

    /// A new chat: the keyboard comes up by itself, nothing typed.
    func testBackFromEmptyNewChat() {
        let app = launch()
        let compose = app.buttons.matching(identifier: "threadsNewChat").firstMatch
        XCTAssertTrue(compose.waitForExistence(timeout: 30), "no New Chat button")
        compose.tap()
        let field = app.descendants(matching: .any).matching(identifier: "composerField").firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 15), "no composer (new)")
        if !app.keyboards.firstMatch.waitForExistence(timeout: 5) { field.tap() }
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5), "no keyboard (new)")
        sleep(1)
        backWithKeyboardUp(app, "new")
    }

    /// Sent, the keyboard still up (iOS 27.0 keeps it), then Back.
    func testBackAfterSend() {
        let app = launch()
        openChat(app)
        focusComposer(app, "sent")
        let words = "Back after send \(Int.random(in: 1000...9999))"
        input(app).typeText(words)
        sleep(1)
        let send = app.buttons.matching(identifier: "composerSend").firstMatch
        XCTAssertTrue(send.waitForExistence(timeout: 5), "no Send")
        send.tap()
        let bubble = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@ AND identifier != 'composerField'", words)).firstMatch
        XCTAssertTrue(bubble.waitForExistence(timeout: 10), "the sent message never showed")
        sleep(1)
        // Elsewhere the keyboard goes down after Send: bring it back.
        if !app.keyboards.firstMatch.exists {
            input(app).tap()
            XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5), "no keyboard after send")
        }
        backWithKeyboardUp(app, "sent")
    }
}
