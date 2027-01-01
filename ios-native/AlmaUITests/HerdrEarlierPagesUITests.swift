import XCTest

/// Scrolled up with a finger, an agent's chat brings its earlier messages by
/// itself, and what is being read doesn't move when they land
/// ("滚到顶部能否自动加载，而不需要主动去点击这里").
final class HerdrEarlierPagesUITests: XCTestCase {
    /// 150 items, five to a turn, sixty to a page: turns 0 to 29, the last
    /// twelve there from the start.
    private static let turns = 30
    private static let first = turns - 12

    override func setUp() { continueAfterFailure = false }

    @MainActor private func open(pageMs: Int) -> (XCUIApplication, XCUIElement) {
        let app = XCUIApplication()
        app.launchArguments += ["-chat.water", "NO", "-phone.use", "both"]
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN": "herdr",
            "ALMA_DEV_NO_SAFE_MODE": "1",
            "ALMA_DEV_HERDR_OPEN": "p4",
            "ALMA_DEV_HERDR_LONG": "\(Self.turns * 5)",
            "ALMA_DEV_HERDR_LONG_RICH": "1",
            "ALMA_DEV_HERDR_LONG_MS": "3600000",
            "ALMA_DEV_HERDR_OLDER_MS": "\(pageMs)",
        ]
        app.launch()
        let list = app.collectionViews["agentChatList"]
        XCTAssertTrue(list.waitForExistence(timeout: 30), "no transcript")
        XCTAssertTrue(app.staticTexts.matching(NSPredicate(format: "label CONTAINS 'is done. The watcher'")).firstMatch.waitForExistence(timeout: 20), "no messages")
        sleep(2)
        return (app, list)
    }

    /// The turns on the screen, and how far down each one's message is.
    @MainActor private func onScreen(_ list: XCUIElement) -> [Int: CGFloat] {
        var found: [Int: CGFloat] = [:]
        for (mark, y) in marks(list) where mark.asked { found[mark.turn] = y }
        return found
    }

    /// A turn's message, or the first line of its reply.
    private struct Mark: Hashable {
        let turn: Int
        let asked: Bool
    }

    /// What there is to tell a place in the chat by. Read in one go, so all
    /// of one moment.
    @MainActor private func marks(_ list: XCUIElement) -> [Mark: CGFloat] {
        guard let root = try? list.snapshot() else { return [:] }
        var found: [Mark: CGFloat] = [:]
        func walk(_ e: XCUIElementSnapshot) {
            if let m = e.label.firstMatch(of: /^Turn (\d+)(: the gateway| is done)/), let n = Int(m.1), e.frame.height > 0,
               e.frame.maxY > root.frame.minY, e.frame.minY < root.frame.maxY { found[Mark(turn: n, asked: m.2.hasPrefix(":"))] = e.frame.minY }
            e.children.forEach(walk)
        }
        walk(root)
        return found
    }

    /// The same, once a fling has run out: the app counts as idle before that.
    @MainActor private func still(_ list: XCUIElement) -> [Mark: CGFloat] {
        var at = marks(list)
        for _ in 0..<20 {
            usleep(250_000)
            let now = marks(list)
            if now == at { break }
            at = now
        }
        return at
    }

    @MainActor private func button(_ app: XCUIApplication) -> XCUIElement {
        app.buttons.matching(NSPredicate(format: "label IN {'Load earlier messages', '加载更早的消息'}")).firstMatch
    }

    /// Slow drags over the place where a page joins: each takes the list the
    /// finger's way, no less and no more, a page landing under it or not.
    /// Let go below 250 points a second a list doesn't glide on.
    @MainActor func testADragGoesAsFarAsTheFinger() {
        let (app, list) = open(pageMs: 700)
        // The page is asked for two screens ahead of its end, about turn 20.
        for _ in 0..<12 where (onScreen(list).keys.min() ?? .max) > Self.first + 5 { list.swipeDown(velocity: .fast) }
        let from = list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.32))
        var last = still(list)
        XCTAssertGreaterThan(last.keys.map(\.turn).min() ?? 0, Self.first + 2, "already past where the page is asked for")
        var compared = 0
        for k in 0..<40 {
            from.press(forDuration: 0.05, thenDragTo: from.withOffset(CGVector(dx: 0, dy: 200)), withVelocity: 300, thenHoldForDuration: 0)
            let now = still(list)
            let went = now.compactMap { mark, y in last[mark].map { y - $0 } }
            print("EARLIER drag \(k) went \(went) at turn \(now.keys.map(\.turn).min() ?? -1)")
            // The first few points are the drag being told from a press.
            for w in went { XCTAssertEqual(w, 190, accuracy: 15, "the list went \(w) under a finger that went 200") }
            // In the middle of a long reply there is no mark to go by.
            if !went.isEmpty { compared += 1 }
            last = now
            if (now.keys.map(\.turn).min() ?? .max) < Self.first - 2 { break }
        }
        XCTAssertGreaterThan(compared, 10, "too few drags to go by")
        XCTAssertLessThan(last.keys.map(\.turn).min() ?? .max, Self.first - 2, "nothing came above")
        XCTAssertFalse(button(app).exists)
    }

    /// Flung up again and again, over pages that take a moment: at the top
    /// the list waits for the page and goes on, nothing tapped, nothing
    /// jumped over.
    @MainActor func testFlingsUpReachTheFirstMessage() {
        let (app, list) = open(pageMs: 900)
        var lowest = Self.turns
        for k in 0..<60 {
            list.swipeDown(velocity: .fast)
            usleep(700_000)
            let now = onScreen(list)
            print("EARLIER fling \(k) turns \(now.sorted { $0.key < $1.key })")
            guard let low = now.keys.min() else { continue }
            XCTAssertGreaterThan(low, lowest - 9, "a fling went from turn \(lowest) to \(low)")
            lowest = min(lowest, low)
            if lowest == 0 { break }
        }
        XCTAssertEqual(lowest, 0, "the first message never came")
        XCTAssertFalse(button(app).exists)
    }

    /// A page on its way: the row at the top turns.
    @MainActor private func loading(_ list: XCUIElement) -> Bool {
        guard let root = try? list.snapshot() else { return false }
        func turns(_ e: XCUIElementSnapshot) -> Bool { e.elementType == .activityIndicator || e.children.contains(where: turns) }
        return turns(root)
    }

    /// At rest at the top as the page lands: nothing on the screen moves, and
    /// the way up goes on.
    @MainActor func testAPageLandingLeavesTheScreenAlone() {
        let (_, list) = open(pageMs: 20_000)
        for _ in 0..<12 where !loading(list) { list.swipeDown(velocity: .fast) }
        _ = still(list)
        let before = onScreen(list)
        print("EARLIER rest before \(before)")
        XCTAssertNotNil(before[Self.first], "the first message of the page isn't on the screen")
        XCTAssertTrue(loading(list), "no page is on its way")
        let limit = Date().addingTimeInterval(40)
        while loading(list), Date() < limit { usleep(300_000) }
        sleep(1)
        let after = onScreen(list)
        print("EARLIER rest after \(after)")
        XCTAssertFalse(loading(list), "the page never landed")
        for (turn, y) in before { XCTAssertEqual(after[turn] ?? -1, y, accuracy: 1, "turn \(turn) moved") }
        var low = Self.first
        for _ in 0..<4 where low == Self.first {
            list.swipeDown(velocity: .slow)
            low = onScreen(list).keys.min() ?? low
        }
        XCTAssertLessThan(low, Self.first, "nothing came above")
    }
}
