import XCTest

/// A folded iPhone Duo: an agent's page left for the list, by a swipe or by
/// the rail's tab, however hurried, must open again on a tap. After a tap on
/// the tab already on show the page was gone from the screen but still "open"
/// to the app, so its row, and every other one, did nothing (postmortem/789).
final class DuoRowAfterSwipeUITests: XCTestCase {
    // Several touches in one record, at exact times: XCUITest's own calls
    // wait for the app to stand still between two of them.
    private typealias InitName = @convention(c) (AnyObject, Selector, NSString, Int) -> Unmanaged<AnyObject>
    private typealias InitTouch = @convention(c) (AnyObject, Selector, CGPoint, Double) -> Unmanaged<AnyObject>
    private typealias Move = @convention(c) (AnyObject, Selector, CGPoint, Double) -> Void
    private typealias Lift = @convention(c) (AnyObject, Selector, Double) -> Void
    private typealias Synth = @convention(c) (AnyObject, Selector, UnsafeMutablePointer<NSError?>?) -> Bool

    struct Touch { var from: CGPoint; var to: CGPoint; var start: Double; var ms: Double }

    private func alloc(_ name: String) -> AnyObject {
        (NSClassFromString(name) as! NSObject.Type as AnyObject).perform(NSSelectorFromString("alloc")).takeUnretainedValue()
    }

    private func play(_ touches: [Touch]) {
        let raw = alloc("XCSynthesizedEventRecord")
        let s = NSSelectorFromString("initWithName:interfaceOrientation:")
        let r = unsafeBitCast(raw.method(for: s), to: InitName.self)(raw, s, "finger", 1).takeUnretainedValue()
        for t in touches {
            let rawPath = alloc("XCPointerEventPath")
            let i = NSSelectorFromString("initForTouchAtPoint:offset:")
            let p = unsafeBitCast(rawPath.method(for: i), to: InitTouch.self)(rawPath, i, t.from, t.start).takeUnretainedValue()
            let m = NSSelectorFromString("moveToPoint:atOffset:")
            let steps = t.from == t.to ? 0 : max(2, Int(t.ms / 8))
            for k in 0..<steps {
                let f = Double(k + 1) / Double(steps)
                unsafeBitCast(p.method(for: m), to: Move.self)(p, m, CGPoint(x: t.from.x + (t.to.x - t.from.x) * f, y: t.from.y + (t.to.y - t.from.y) * f), t.start + 0.03 + f * t.ms / 1000)
            }
            let l = NSSelectorFromString("liftUpAtOffset:")
            unsafeBitCast(p.method(for: l), to: Lift.self)(p, l, t.start + 0.034 + t.ms / 1000)
            _ = r.perform(NSSelectorFromString("addPointerEventPath:"), with: p)
        }
        let y = NSSelectorFromString("synthesizeWithError:")
        var e: NSError?
        XCTAssertTrue(unsafeBitCast(r.method(for: y), to: Synth.self)(r, y, &e), "\(String(describing: e))")
    }

    private var app: XCUIApplication!
    private var row = CGPoint.zero

    private func mark(_ s: String) { print("ROWSWIPE \(s)") }

    private func launch() throws {
        app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "board", "ALMA_DEV_BOARD_REAL": "1", "ALMA_DEV_BOARD_HOME": "1", "ALMA_DEV_NO_SAFE_MODE": "1"]
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-appearance", "dark"]
        app.launch()
        let r = app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Flaky UI tests'")).firstMatch
        XCTAssertTrue(r.waitForExistence(timeout: 10), "no row on the list")
        sleep(1)
        row = CGPoint(x: r.frame.minX + 80, y: r.frame.midY)
        try XCTSkipUnless(app.windows.firstMatch.frame.size == CGSize(width: 466, height: 678), "a folded Duo only")
    }

    private var pageShown: Bool { app.buttons["Back"].firstMatch.exists }
    private func tap(_ at: Double) -> Touch { Touch(from: row, to: row, start: at, ms: 30) }
    private func swipe(_ at: Double, to x: CGFloat = 400, ms: Double = 180) -> Touch {
        Touch(from: CGPoint(x: 2, y: 380), to: CGPoint(x: x, y: 380), start: at, ms: ms)
    }

    /// `fromPage`: the page is open and still when the touches start.
    private func check(_ name: String, _ gaps: [Double], fromPage: Bool, _ touches: (Double) -> [Touch]) throws {
        try launch()
        var stuck: [String] = []
        for gap in gaps {
            if fromPage != pageShown {
                if fromPage { play([tap(0)]) } else { app.buttons["Back"].firstMatch.tap() }
                usleep(900_000)
            }
            guard fromPage == pageShown else { stuck.append("\(gap): couldn't start"); mark("no start"); try launch(); continue }
            mark("\(name) \(gap)")
            play(touches(gap))
            usleep(1_200_000)
            if pageShown { mark("page"); continue }
            play([tap(0)])
            usleep(900_000)
            mark("list, row opens \(pageShown)")
            if !pageShown { stuck.append("\(gap)"); try launch() }
        }
        XCTAssertTrue(stuck.isEmpty, "\(name): the row did nothing after \(stuck)")
    }

    private let gaps = [0.02, 0.06, 0.1, 0.16, 0.24, 0.34, 0.46]

    func testShortSwipeThenAnother() throws {
        try check("short, long", gaps, fromPage: true) { [swipe(0, to: 90, ms: 60), swipe(0.1 + $0)] }
    }
    func testSwipeThenRow() throws {
        try check("swipe, row", gaps, fromPage: true) { [swipe(0), tap(0.22 + $0)] }
    }
    func testRowThenSwipe() throws {
        try check("row, swipe", gaps, fromPage: false) { [tap(0), swipe(0.07 + $0)] }
    }
    func testSwipeTwice() throws {
        try check("swipe, swipe", gaps, fromPage: true) { [swipe(0), swipe(0.22 + $0)] }
    }

    /// The rail's tab the page is already under: the system pops the page
    /// by itself. The same row then, and another one.
    func testTheTabOnShowThenRow() throws {
        try launch()
        let other = app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Ship relay'")).firstMatch.frame
        for (name, at) in [("same", row), ("other", CGPoint(x: other.minX + 80, y: other.midY)), ("same again", row)] {
            if !pageShown { play([tap(0)]); usleep(1_200_000) }
            XCTAssertTrue(pageShown, "\(name): the row opens at all")
            app.sideTab("herdr").tap()
            usleep(1_200_000)
            XCTAssertFalse(pageShown, "\(name): the tab goes back to the list")
            shot("tab-list-\(name)")
            play([Touch(from: at, to: at, start: 0, ms: 30)])
            usleep(1_200_000)
            shot("tab-page-\(name)")
            XCTAssertTrue(pageShown, "\(name): the row did nothing")
        }
    }

    /// The row while the page still slides away.
    func testTheTabThenRowInAHurry() throws {
        try launch()
        play([tap(0)])
        usleep(1_200_000)
        let tab = app.sideTab("herdr").frame
        let at = CGPoint(x: tab.midX, y: tab.midY)
        try check("tab, row", [0.1, 0.2, 0.35, 0.5, 0.7], fromPage: true) { [Touch(from: at, to: at, start: 0, ms: 30), tap(0.06 + $0)] }
    }

    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }
}
