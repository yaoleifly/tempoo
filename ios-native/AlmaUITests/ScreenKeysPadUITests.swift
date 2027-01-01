import XCTest

/// The keys-and-trackpad panel (a user's email, 2026-12-30): on the phone
/// upright a keyboard and a trackpad were never there at once. The phone's
/// keyboard came up over the pad and the pad went; the laptop deck shows
/// keys or the pad. The keys bar's laptop button puts the computer's keys
/// under the picture and a trackpad of their own under them: one finger
/// moves the pointer, a tap clicks, two fingers tap a right-click and slide
/// to scroll, hold then slide drags. Shots and rects go to DESIGN_SHOTS_DIR
/// when it is set.
@MainActor
final class ScreenKeysPadUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private func launch(fit: Bool, panel: Bool) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN_MOUSE": "cursor", "ALMA_DEV_SCREEN_CURSOR_SHAPE": "1", "ALMA_DEV_SCREEN_FULL": "1",
            "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_SCREEN_PHONE_DISPLAY": "1",
        ]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US",
                                "-screen.fitPhone", fit ? "YES" : "NO",
                                "-screen.mouseHintSeen", "YES", "-screen.touchHintSeen", "YES"]
        // Neither "-screen.keysPad" nor "-screen.keysShown": the argument
        // domain beats the app's own write, so the laptop button and the
        // bar's hide button would switch nothing. Both as the last run left
        // them, set by their buttons.
        app.launch()
        if !app.otherElements["screen.keysBar"].waitForExistence(timeout: 5) {
            button(app, "screen.keyboardButton")?.tap()
            _ = app.otherElements["screen.keysBar"].waitForExistence(timeout: 5)
            // Without the panel the corner button brings the phone's keyboard too.
            if app.keyboards.firstMatch.waitForExistence(timeout: 2) {
                button(app, "screen.keyboardToggle")?.tap()
                sleep(1)
            }
        }
        if let toggle = button(app, "screen.keysPadToggle"), (toggle.label == "Hide Keys and Trackpad") != panel {
            toggle.tap()
            sleep(1)
        }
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
        print("keys-pad: \(line)")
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

    private func pointer(_ app: XCUIApplication, on stage: XCUIElement) -> CGRect? {
        let s = stage.frame
        return (app.images.matching(identifier: "screen.cursorShape").allElementsBoundByIndex
            + app.otherElements.matching(identifier: "screen.cursorArrow").allElementsBoundByIndex)
            .map(\.frame)
            .first { s.contains(CGPoint(x: $0.midX, y: $0.midY)) }
    }

    /// The pad in sight, if there is one.
    private func pad(_ app: XCUIApplication) -> XCUIElement? {
        app.otherElements.matching(identifier: "screen.trackpad").allElementsBoundByIndex
            .last { $0.exists && $0.isHittable && $0.frame.height > 0 }
    }

    private func probe(_ app: XCUIApplication, _ id: String) -> String {
        app.otherElements.matching(identifier: id).allElementsBoundByIndex.last(where: \.exists)?.label ?? ""
    }

    /// What was sent since `mark` (ScreenLiveModel.debugSent, newest last).
    private func sent(_ app: XCUIApplication) -> [String] {
        probe(app, "screen.sentProbe").split(separator: " ").map(String.init)
    }

    private func told(_ app: XCUIApplication) -> String? {
        let parts = probe(app, "screen.fitProbe").split(separator: " ")
        return parts.count == 6 ? "\(parts[1]) \(parts[3])" : nil
    }

    private func point(_ app: XCUIApplication, _ p: CGPoint) -> XCUICoordinate {
        let w = app.windows.firstMatch.frame
        return app.windows.firstMatch.coordinate(withNormalizedOffset: .zero)
            .withOffset(CGVector(dx: p.x - w.minX, dy: p.y - w.minY))
    }

    private func button(_ app: XCUIApplication, _ id: String) -> XCUIElement? {
        let all = app.buttons.matching(identifier: id)
        _ = all.firstMatch.waitForExistence(timeout: 5)
        return all.allElementsBoundByIndex.last { $0.isHittable }
    }

    /// Mouse mode upright before the panel: the phone's keyboard comes up
    /// over the pad and the pad goes (the report).
    func testBeforeTheKeyboardTakesThePad() {
        let app = launch(fit: true, panel: false)
        guard frontStage(app) != nil else { return }
        sleep(2)
        let before = pad(app)?.frame
        note("before keys: pad \(before.map(Self.text) ?? "none")")
        save("before-keys")
        button(app, "screen.keyboardToggle")?.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 8), "no keyboard came up")
        sleep(2)
        let after = pad(app)?.frame
        note("before keyboard: pad \(after.map(Self.text) ?? "none") keyboard \(Self.text(app.keyboards.firstMatch.frame))")
        save("before-keyboard")
        XCTAssertFalse(app.buttons["laptop.key.1"].exists, "computer keys without the panel")
    }

    private func check(fit: Bool) {
        let tag = fit ? "fit-on" : "fit-off"
        let app = launch(fit: fit, panel: false)
        guard let stage = frontStage(app) else { return }
        let window = app.windows.firstMatch.frame

        // The bar's laptop button: the panel comes, the phone's keyboard stays down.
        guard let toggle = button(app, "screen.keysPadToggle") else { XCTFail("\(tag): no laptop button"); return }
        XCTAssertEqual(toggle.label, "Keys and Trackpad")
        toggle.tap()
        XCTAssertTrue(app.buttons["laptop.key.1"].waitForExistence(timeout: 8), "\(tag): no computer keys")
        sleep(2)
        XCTAssertFalse(app.keyboards.firstMatch.exists, "\(tag): the phone's keyboard came up with the panel")
        XCTAssertTrue(probe(app, "screen.padProbe").contains("panel=true"), "\(tag): \(probe(app, "screen.padProbe"))")
        guard let padEl = pad(app) else { XCTFail("\(tag): no pad"); return }
        let picture = stage.frame
        let pad = padEl.frame
        let keys = app.buttons["laptop.key.1"].frame
        let bar = app.otherElements["screen.keysBar"].frame
        let toldBefore = told(app)
        note("\(tag) panel: window \(Self.text(window)) picture \(Self.text(picture)) key1 \(Self.text(keys)) pad \(Self.text(pad)) bar \(Self.text(bar)) told \(toldBefore ?? "-")")
        save("\(tag)-panel")
        // Picture, keys, pad, bar: top to bottom, none over another.
        XCTAssertLessThanOrEqual(picture.maxY, keys.minY + 0.5, "\(tag): keys over the picture")
        XCTAssertLessThan(keys.maxY, pad.minY, "\(tag): pad over the keys")
        XCTAssertLessThanOrEqual(pad.maxY, bar.minY, "\(tag): bar over the pad")
        XCTAssertGreaterThanOrEqual(pad.height, 140, "\(tag): a sliver of a pad")
        XCTAssertGreaterThanOrEqual(picture.height, 100, "\(tag): a sliver of a picture")

        // One finger moves the pointer.
        let from = pointer(app, on: stage)
        let mid = CGPoint(x: pad.midX, y: pad.midY)
        point(app, CGPoint(x: mid.x + 40, y: mid.y)).press(forDuration: 0.05, thenDragTo: point(app, CGPoint(x: mid.x - 50, y: mid.y - 30)))
        sleep(1)
        let to = pointer(app, on: stage)
        let moved = from.flatMap { a in to.map { hypot($0.midX - a.midX, $0.midY - a.midY) } } ?? 0
        note("\(tag) slide: pointer \(from.map(Self.text) ?? "-") → \(to.map(Self.text) ?? "-") moved \(Int(moved))")
        XCTAssertGreaterThan(moved, 10, "\(tag): the pad moved no pointer")

        // A tap clicks.
        padEl.tap()
        sleep(1)
        XCTAssertEqual(sent(app).last, "click", "\(tag): tap sent \(sent(app))")
        // Two fingers tap a right-click.
        padEl.twoFingerTap()
        sleep(1)
        XCTAssertEqual(sent(app).last, "right", "\(tag): two-finger tap sent \(sent(app))")
        // Hold, then slide: a drag, pressed then released where it ends.
        point(app, mid).press(forDuration: 0.9, thenDragTo: point(app, CGPoint(x: mid.x - 60, y: mid.y + 20)))
        sleep(1)
        let drag = sent(app).suffix(2)
        note("\(tag) drag: \(sent(app))")
        XCTAssertEqual(Array(drag), ["down", "up"], "\(tag): hold-and-slide sent \(sent(app))")
        // The computer's keys type.
        app.buttons["laptop.key.1"].tap()
        sleep(1)
        XCTAssertTrue(sent(app).last?.hasPrefix("key:") == true, "\(tag): a key sent \(sent(app))")

        // The phone's keyboard over the panel: the keys go, the pad moves
        // into their place above the keys bar, the picture keeps its place
        // and the Mac's display its shape.
        button(app, "screen.keyboardToggle")?.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 8), "\(tag): no keyboard came up")
        sleep(2)
        let typingPad = self.pad(app)?.frame
        let barUp = app.otherElements["screen.keysBar"].frame
        let keyboard = app.keyboards.firstMatch.frame
        note("\(tag) keyboard: picture \(Self.text(stage.frame)) pad \(typingPad.map(Self.text) ?? "hidden") bar \(Self.text(barUp)) keyboard \(Self.text(keyboard)) told \(told(app) ?? "-")")
        save("\(tag)-panel-keyboard")
        XCTAssertEqual(stage.frame, picture, "\(tag): the keyboard moved the picture")
        XCTAssertFalse(app.buttons["laptop.key.1"].isHittable, "\(tag): the computer's keys over the phone's")
        if let typingPad {
            XCTAssertEqual(typingPad.minY, keys.minY, accuracy: 1, "\(tag): the pad isn't in the keys' place")
            XCTAssertEqual(typingPad.minX, pad.minX, accuracy: 1, "\(tag): the pad moved sideways")
            XCTAssertLessThanOrEqual(typingPad.maxY, barUp.minY + 0.5, "\(tag): bar over the pad")
            XCTAssertLessThanOrEqual(typingPad.maxY, keyboard.minY, "\(tag): the keyboard over the pad")
            XCTAssertGreaterThanOrEqual(typingPad.height, 88, "\(tag): a sliver of a pad")
            // It still moves the pointer while typing.
            let a = pointer(app, on: stage)
            let m = CGPoint(x: typingPad.midX, y: typingPad.midY)
            point(app, CGPoint(x: m.x + 40, y: m.y)).press(forDuration: 0.05, thenDragTo: point(app, CGPoint(x: m.x - 50, y: m.y - 20)))
            sleep(1)
            let b = pointer(app, on: stage)
            let d = a.flatMap { a in b.map { hypot($0.midX - a.midX, $0.midY - a.midY) } } ?? 0
            XCTAssertGreaterThan(d, 10, "\(tag): the pad over the keyboard moved no pointer")
            XCTAssertTrue(app.keyboards.firstMatch.exists, "\(tag): the pad put the keyboard down")
        } else {
            XCTFail("\(tag): no pad over the phone's keyboard")
        }
        if fit { XCTAssertEqual(told(app), toldBefore, "\(tag): the keyboard reshaped the Mac's display") }
        button(app, "screen.keyboardToggle")?.tap()
        sleep(2)
        XCTAssertFalse(app.keyboards.firstMatch.exists, "\(tag): the keyboard stayed")
        XCTAssertNotNil(self.pad(app), "\(tag): the pad didn't come back")
        XCTAssertEqual(self.pad(app)?.frame, pad, "\(tag): the pad came back elsewhere")

        // Keys put away, then back by the corner button: the panel again,
        // not the phone's keyboard.
        button(app, "screen.keysHide")?.tap()
        sleep(2)
        XCTAssertFalse(app.buttons["laptop.key.1"].isHittable, "\(tag): keys stayed with the bar hidden")
        save("\(tag)-hidden")
        button(app, "screen.keyboardButton")?.tap()
        XCTAssertTrue(app.buttons["laptop.key.1"].waitForExistence(timeout: 8), "\(tag): the corner button brought no keys")
        sleep(2)
        XCTAssertFalse(app.keyboards.firstMatch.exists, "\(tag): the corner button raised the phone's keyboard")
        XCTAssertEqual(self.pad(app)?.frame, pad, "\(tag): the corner button moved the pad")

        // Sideways: the picture is the trackpad, as before; upright again, the panel.
        XCUIDevice.shared.orientation = .landscapeLeft
        sleep(3)
        save("\(tag)-landscape")
        XCTAssertFalse(app.buttons["laptop.key.1"].exists && app.buttons["laptop.key.1"].isHittable, "\(tag): the panel sideways")
        XCUIDevice.shared.orientation = .portrait
        sleep(3)
        XCTAssertTrue(app.buttons["laptop.key.1"].waitForExistence(timeout: 8), "\(tag): no panel upright again")
        save("\(tag)-portrait-again")

        // Off: the page as it was.
        button(app, "screen.keysPadToggle")?.tap()
        sleep(2)
        XCTAssertFalse(app.buttons["laptop.key.1"].exists, "\(tag): keys stayed with the panel off")
        XCTAssertFalse(probe(app, "screen.padProbe").contains("panel=true"), "\(tag): \(probe(app, "screen.padProbe"))")
        save("\(tag)-off")
    }

    func testPanelFitOn() { check(fit: true) }
    func testPanelFitOff() { check(fit: false) }
}
