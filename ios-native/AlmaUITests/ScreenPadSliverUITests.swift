import XCTest

/// The full page in mouse mode, upright, keys bar shown: the trackpad under
/// the picture is its least height or not there at all, never a sliver,
/// with "Fit to phone screen" on or off, the keyboard up or down. A Duo
/// showed a strip 6 points tall above the keys bar, a grey line across the
/// page (photo, 2026-11-29). Wherever the pad is, or the picture when it
/// isn't, a slide moves the pointer. Shots and rects go to DESIGN_SHOTS_DIR
/// when it is set.
@MainActor
final class ScreenPadSliverUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private func launch(fit: Bool, mouse: Bool = true) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = [
            // "touch": the stand-in Mac, mouse mode off.
            "ALMA_DEV_SCREEN_MOUSE": mouse ? "cursor" : "touch", "ALMA_DEV_SCREEN_CURSOR_SHAPE": "1", "ALMA_DEV_SCREEN_FULL": "1",
            "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_SCREEN_PHONE_DISPLAY": "1",
        ]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US",
                                "-screen.keysShown", "YES", "-screen.fitPhone", fit ? "YES" : "NO",
                                // The pad under the picture, not the keys-and-trackpad panel.
                                "-screen.keysPad", "NO",
                                "-screen.mouseHintSeen", "YES", "-screen.touchHintSeen", "YES"]
        app.launch()
        return app
    }

    private var dir: String? { ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] }

    private func save(_ name: String) {
        add(XCTAttachment(screenshot: XCUIScreen.main.screenshot()))
        guard let dir else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation
            .write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func note(_ line: String) {
        print("pad-sliver: \(line)")
        guard let dir else { return }
        let url = URL(fileURLWithPath: dir).appendingPathComponent("rects.txt")
        let data = Data((line + "\n").utf8)
        if let h = try? FileHandle(forWritingTo: url) {
            h.seekToEndOfFile(); h.write(data); try? h.close()
        } else {
            try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
            try? data.write(to: url)
        }
    }

    private static func text(_ r: CGRect) -> String {
        String(format: "%.0f,%.0f %.0f×%.0f", r.minX, r.minY, r.width, r.height)
    }

    private func frontStage(_ app: XCUIApplication) -> XCUIElement? {
        let stages = app.otherElements.matching(identifier: "screen.stage")
        XCTAssertTrue(stages.firstMatch.waitForExistence(timeout: 30), "no stage")
        sleep(2)
        let all = stages.allElementsBoundByIndex
        return all.last { $0.isHittable } ?? all.last
    }

    /// The pointer drawn over `stage`'s picture (the page under the cover
    /// keeps its own, out of sight: a pointer belongs to the nearest stage).
    private func pointer(_ app: XCUIApplication, on stage: XCUIElement) -> CGRect? {
        let s = stage.frame
        let others = app.otherElements.matching(identifier: "screen.stage").allElementsBoundByIndex
            .map(\.frame).filter { $0 != s }
        func dist(_ r: CGRect, _ p: CGPoint) -> CGFloat { hypot(r.midX - p.x, r.midY - p.y) }
        return (app.images.matching(identifier: "screen.cursorShape").allElementsBoundByIndex
            + app.otherElements.matching(identifier: "screen.cursorArrow").allElementsBoundByIndex)
            .map(\.frame)
            .first { f in
                let p = CGPoint(x: f.midX, y: f.midY)
                return s.contains(p) && !others.contains { dist($0, p) < dist(s, p) }
            }
    }

    /// The pad as it is now, if there is one in sight.
    private func pad(_ app: XCUIApplication) -> CGRect? {
        let p = app.otherElements.matching(identifier: "screen.trackpad").allElementsBoundByIndex
            .filter { $0.exists && $0.frame.height > 0 && $0.frame.width > 0 }
        return p.last?.frame
    }

    /// Slides a finger across `area` and says how far the pointer went.
    /// A slow stroke, tried up to three times: on a loaded host the app's
    /// main thread is often busy answering this test's own snapshot
    /// queries (the told room read 16 times just before), and a quick
    /// stroke then reached the pan in one burst, down to up, with no
    /// movement in it (2026-12-31, a test Mac at load 90 to 150 on 12 cores).
    /// A pad that is really dead fails all three.
    private func slide(_ app: XCUIApplication, in area: CGRect, stage: XCUIElement, what: String) -> CGFloat {
        let w = app.windows.firstMatch.frame
        let origin = app.windows.firstMatch.coordinate(withNormalizedOffset: .zero)
        let start = origin.withOffset(CGVector(dx: area.midX + 40 - w.minX, dy: area.midY - w.minY))
        var moved: CGFloat = 0
        for attempt in 1...3 {
            let before = pointer(app, on: stage)
            start.press(forDuration: 0.1, thenDragTo: start.withOffset(CGVector(dx: -90, dy: area.height > 80 ? -30 : 0)),
                        withVelocity: XCUIGestureVelocity(300), thenHoldForDuration: 0.2)
            sleep(1)
            let after = pointer(app, on: stage)
            moved = before.flatMap { b in after.map { hypot($0.midX - b.midX, $0.midY - b.midY) } } ?? 0
            note("  slide \(attempt) on \(what) \(Self.text(area)): pointer \(before.map(Self.text) ?? "-") → \(after.map(Self.text) ?? "-") moved \(Int(moved))")
            if moved > 10 { break }
        }
        return moved
    }

    /// The room told the Mac and the display it made ("told WxH mac WxH
    /// container …", ScreenFullView.probe).
    private func told(_ app: XCUIApplication) -> String? {
        let els = app.otherElements.matching(identifier: "screen.fitProbe").allElementsBoundByIndex.filter(\.exists)
        guard let parts = els.last?.label.split(separator: " "), parts.count == 6 else { return nil }
        return "\(parts[1]) \(parts[3])"
    }

    /// Samples the told room and the Mac's display every 0.25 s for `seconds`.
    private func told(_ app: XCUIApplication, over seconds: Double) -> [String] {
        var seen: [String] = []
        for _ in 0..<Int(seconds * 4) {
            if let t = told(app), seen.last != t { seen.append(t) }
            usleep(250_000)
        }
        return seen
    }

    private func check(fit: Bool, mouse: Bool = true) {
        let tag = (fit ? "fit-on" : "fit-off") + (mouse ? "" : "-touch")
        let app = launch(fit: fit, mouse: mouse)
        guard let stage = frontStage(app) else { return }
        let window = app.windows.firstMatch.frame
        sleep(2)

        // Keys bar shown, keyboard down.
        let keysStage = stage.frame
        let before = fit ? told(app, over: 4).last : nil
        let keysPad = pad(app)
        note("\(tag) keys: window \(Self.text(window)) picture \(Self.text(keysStage)) pad \(keysPad.map(Self.text) ?? "none")")
        save("\(tag)-keys")
        if !mouse {
        } else if let keysPad {
            XCTAssertGreaterThanOrEqual(keysPad.height, 140, "\(tag): a sliver of a pad \(keysPad) under \(keysStage)")
            XCTAssertGreaterThan(slide(app, in: keysPad, stage: stage, what: "pad"), 10, "\(tag): the pad moved no pointer")
        } else {
            XCTAssertGreaterThan(slide(app, in: keysStage, stage: stage, what: "picture"), 10, "\(tag): the picture moved no pointer")
        }

        // The keyboard up, from the keys bar.
        // The page under the cover keeps its own keys bar, out of sight.
        let keyboards = app.buttons.matching(identifier: "Show Keyboard")
        XCTAssertTrue(keyboards.firstMatch.waitForExistence(timeout: 5), "\(tag): no Keyboard button")
        guard let keyboard = keyboards.allElementsBoundByIndex.last(where: { $0.isHittable }) else {
            XCTFail("\(tag): no Keyboard button in sight"); return
        }
        keyboard.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 8), "\(tag): no keyboard came up")
        if fit {
            // The room told the Mac (and so its display) stays as it was:
            // a keyboard coming up remade the Mac's display each time, a
            // slow, jumpy reshape (photo, an open Duo, 2026-12-02 14:24).
            let during = told(app, over: 5)
            note("\(tag) told: before \(before ?? "-") with the keyboard \(during)")
            XCTAssertNotNil(before, "\(tag): no room told")
            XCTAssertEqual(during, before.map { [$0] } ?? [], "\(tag): the keyboard reshaped the Mac's display")
        } else {
            sleep(2)
        }
        let upStage = stage.frame
        let upPad = pad(app)
        note("\(tag) keyboard: window \(Self.text(window)) picture \(Self.text(upStage)) pad \(upPad.map(Self.text) ?? "none") keyboard \(Self.text(app.keyboards.firstMatch.frame))")
        save("\(tag)-keyboard")
        if let upPad {
            XCTAssertGreaterThanOrEqual(upPad.height, 140, "\(tag): a sliver of a pad \(upPad) over the keyboard")
        }
        if fit, mouse {
            // The Mac's display is laid out to the page with the keyboard
            // down: the keyboard doesn't reshape it. (In touch mode the
            // picture rises above the keys bar; its size is what's told.)
            XCTAssertEqual(upStage, keysStage, "\(tag): the keyboard moved the picture")
        }
        guard mouse else { return }
        let visible = upStage.intersection(CGRect(x: window.minX, y: window.minY, width: window.width,
                                                   height: app.keyboards.firstMatch.frame.minY - window.minY - 60))
        XCTAssertGreaterThan(slide(app, in: upPad ?? visible, stage: stage, what: upPad == nil ? "picture" : "pad"), 10,
                             "\(tag): with the keyboard up nothing moves the pointer")
    }

    func testFitOn() { check(fit: true) }
    /// Touch mode, the picture between the bars: the same, no pad.
    func testFitOnTouch() { check(fit: true, mouse: false) }
    func testFitOff() { check(fit: false) }
}
