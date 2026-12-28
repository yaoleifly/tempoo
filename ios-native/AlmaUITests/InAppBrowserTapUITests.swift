import Network
import XCTest

/// The round buttons over a page take a finger anywhere on them, not only
/// on the glyph's own strokes, and none of it reaches the page beneath: X's
/// pages have an "Open in the app" button right there, and a tap on the ×
/// pressed that instead (Discord: Cccc).
@MainActor
final class InAppBrowserTapUITests: XCTestCase {
    private var server: OnePage!

    override func setUp() async throws {
        continueAfterFailure = true
        server = try OnePage(html: """
        <!doctype html><meta name=viewport content="width=device-width,initial-scale=1">
        <body style="margin:0;height:400vh;font:20px sans-serif"><p>A page</p><a href="/two" style="font-size:40px">next page</a>
        <button aria-label="under" onclick="this.setAttribute('aria-label','pressed')"
          style="position:fixed;left:0;right:0;bottom:0;height:160px;width:100%;border:0;background:#111;color:#fff">Open in the app</button>
        """)
    }

    override func tearDown() async throws { server.stop() }

    private func open(effects: Bool = true) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1",
                                 "ALMA_DEV_OPEN_URL": "http://127.0.0.1:\(server.port)/"]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        if !effects { app.launchArguments += ["-chat.water", "NO"] }
        app.launch()
        XCTAssertTrue(app.webViews.buttons["under"].firstMatch.waitForExistence(timeout: 40), "the page didn't load")
        sleep(1)
        return app
    }

    /// Where on the 44pt circle a finger lands.
    private static let places: [(String, CGVector)] = [
        ("the middle", CGVector(dx: 0.5, dy: 0.5)),
        ("left of the glyph", CGVector(dx: 0.16, dy: 0.5)),
        ("over the glyph", CGVector(dx: 0.5, dy: 0.14)),
        ("between its strokes", CGVector(dx: 0.5, dy: 0.36)),
        ("the lower right", CGVector(dx: 0.78, dy: 0.78)),
    ]

    func testCloseTakesATapAnywhereOnIt() { closeEverywhere(effects: true) }

    /// Visual effects off (or Reduce Motion): the glass holds still, and
    /// must still be the button.
    func testCloseTakesATapWithVisualEffectsOff() { closeEverywhere(effects: false) }

    private func closeEverywhere(effects: Bool) {
        for (name, at) in Self.places {
            let app = open(effects: effects)
            let close = app.buttons["inAppBrowserClose"].firstMatch
            XCTAssertEqual(close.frame.minX, 16, accuracy: 1, "the × left its place")
            if name == Self.places[0].0 { shoot("open, effects \(effects)") }
            close.coordinate(withNormalizedOffset: at).tap()
            let gone = close.waitForNonExistence(timeout: 4)
            print("TAP_CLOSE effects \(effects) \(name) closed \(gone), the page took it: \(app.webViews.buttons["pressed"].exists)")
            XCTAssertTrue(gone, "a tap on \(name) of the × did nothing")
            if !gone { shoot("close: \(name)") }
        }
    }

    func testMoreTakesATapAnywhereOnIt() { moreEverywhere(effects: true) }
    func testMoreTakesATapWithVisualEffectsOff() { moreEverywhere(effects: false) }

    private func moreEverywhere(effects: Bool) {
        let app = open(effects: effects)
        let more = app.buttons["inAppBrowserMore"].firstMatch
        for (name, at) in Self.places {
            more.coordinate(withNormalizedOffset: at).tap()
            let shown = app.buttons["Copy Link"].firstMatch.waitForExistence(timeout: 4)
            print("TAP_MORE effects \(effects) \(name) opened \(shown)")
            XCTAssertTrue(shown, "a tap on \(name) of the … did nothing")
            if shown {
                app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.25)).tap()
                _ = app.buttons["Copy Link"].firstMatch.waitForNonExistence(timeout: 4)
            } else { shoot("more: \(name)") }
        }
    }

    /// A finger is not a point: it rolls a little, stays a while, comes down
    /// right after a scroll, or on a page reached from another.
    func testCloseTakesAFingerNotOnlyATap() {
        func press(_ c: XCUIElement, _ hold: TimeInterval, _ dx: CGFloat, _ dy: CGFloat) {
            let a = c.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
            a.press(forDuration: hold, thenDragTo: a.withOffset(CGVector(dx: dx, dy: dy)),
                    withVelocity: .slow, thenHoldForDuration: 0)
        }
        let ways: [(String, (XCUIApplication, XCUIElement) -> Void)] = [
            ("rolls 4 pt", { _, c in press(c, 0.05, 3, 3) }),
            ("rolls 10 pt", { _, c in press(c, 0.05, 7, 7) }),
            ("rolls 14 pt down", { _, c in press(c, 0.05, 0, 14) }),
            ("stays half a second", { _, c in c.press(forDuration: 0.5) }),
            ("stays over a second", { _, c in c.press(forDuration: 1.2) }),
            ("after a scroll down and up", { app, c in
                app.webViews.firstMatch.swipeUp()
                app.webViews.firstMatch.swipeDown()
                usleep(400_000)
                c.tap()
            }),
            ("right after a flick up", { app, c in
                app.webViews.firstMatch.swipeUp(velocity: .fast)
                app.webViews.firstMatch.swipeUp(velocity: .fast)
                app.webViews.firstMatch.swipeDown(velocity: .fast)
                c.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).tap()
            }),
            ("on a second page", { app, c in
                app.webViews.links["next page"].firstMatch.tap()
                _ = app.buttons["inAppBrowserBack"].firstMatch.waitForExistence(timeout: 8)
                c.tap()
            }),
        ]
        for (name, act) in ways {
            let app = open()
            let close = app.buttons["inAppBrowserClose"].firstMatch
            act(app, close)
            let gone = close.waitForNonExistence(timeout: 4)
            let under = app.webViews.buttons["under"].firstMatch
            print("TAP_FINGER \(name) closed \(gone) page \(gone ? "-" : under.value as? String ?? under.label)")
            XCTAssertTrue(gone, "a finger that \(name) did nothing")
            if !gone { shoot("finger: \(name)") }
        }
    }

    private func shoot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }
}

/// Serves one page on a port of its own.
private final class OnePage: @unchecked Sendable {
    private let listener: NWListener
    var port: UInt16 { listener.port?.rawValue ?? 0 }

    init(html: String) throws {
        listener = try NWListener(using: .tcp, on: .any)
        let body = Data(html.utf8)
        let head = Data("HTTP/1.1 200 OK\r\nContent-Type: text/html; charset=utf-8\r\nContent-Length: \(body.count)\r\nConnection: close\r\n\r\n".utf8)
        let queue = DispatchQueue(label: "one-page")
        let ready = DispatchSemaphore(value: 0)
        listener.stateUpdateHandler = { if case .ready = $0 { ready.signal() } }
        listener.newConnectionHandler = { c in
            c.start(queue: queue)
            c.receive(minimumIncompleteLength: 1, maximumLength: 65536) { _, _, _, _ in
                c.send(content: head + body, completion: .contentProcessed { _ in c.cancel() })
            }
        }
        listener.start(queue: queue)
        _ = ready.wait(timeout: .now() + 10)
    }

    func stop() { listener.cancel() }
}
