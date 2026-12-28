import XCTest

/// Projects keeps where it was scrolled to across a switch to Recents and
/// back (Discord: Been), and its projects menu stands at the end of the
/// titles' line.
/// Shots go to DESIGN_SHOTS_DIR when set.
final class ProjectsScrollMemoryUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private var dir: String? { ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] }

    private func shot(_ name: String) {
        guard let dir else { return }
        let png = XCUIScreen.main.screenshot().pngRepresentation
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? png.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(_ lang: String, _ locale: String, many: Bool = true) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(\(lang))", "-AppleLocale", locale]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1",
                                 "ALMA_DEV_THREADS_LAYOUT": "projects", "ALMA_DEV_THREADS_MANY": many ? "1" : "0"]
        app.launch()
        return app
    }

    func testProjectsKeepsItsPlace() throws {
        let app = launch("en", "en_US")
        let first = app.buttons["alma"].firstMatch
        XCTAssertTrue(first.waitForExistence(timeout: 30))
        sleep(1)
        shot("projects-top-en")

        // The menu ends the titles' line.
        let seg = app.buttons["threadsLayout.projects"].firstMatch
        let menu = app.buttons["threadsProjectScope"].firstMatch
        XCTAssertTrue(menu.exists, "projects menu")
        print("TITLE \(seg.frame) MENU \(menu.frame)")
        XCTAssertEqual(menu.frame.midY, seg.frame.midY, accuracy: 3, "the menu isn't on the titles' line")
        XCTAssertGreaterThan(menu.frame.minX, app.buttons["threadsLayout.gtd"].firstMatch.frame.maxX, "the menu stands on a title")

        // Scroll down a few screens' worth.
        let list = app.collectionViews.firstMatch
        list.swipeUp(velocity: .slow)
        list.swipeUp(velocity: .slow)
        sleep(2)
        // A project header now on screen, under the titles.
        let switchBottom = seg.frame.maxY
        guard let name = (0..<8).map({ "project-\($0)" }).first(where: {
            let e = app.buttons[$0].firstMatch
            return e.exists && e.isHittable && e.frame.minY > switchBottom + 20
        }) else { return XCTFail("no project header on screen after scrolling") }
        let marker = app.buttons[name].firstMatch
        print("MARKER \(name) at \(marker.frame.minY)")
        let before = marker.frame.minY
        shot("projects-scrolled-en")

        app.buttons["threadsLayout.recents"].firstMatch.tap()
        sleep(1)
        app.buttons["threadsLayout.projects"].firstMatch.tap()
        sleep(2)
        shot("projects-back-en")
        XCTAssertTrue(marker.waitForExistence(timeout: 5), "\(name) back on screen")
        let after = marker.frame.minY
        print("PLACE before=\(before) after=\(after)")
        XCTAssertEqual(after, before, accuracy: 4, "Projects came back where it was")

        // GTD and back keeps it too.
        app.buttons["threadsLayout.gtd"].firstMatch.tap()
        sleep(1)
        app.buttons["threadsLayout.projects"].firstMatch.tap()
        sleep(2)
        XCTAssertEqual(marker.frame.minY, before, accuracy: 4, "after GTD")

        // Through both other layouts before coming back, either way round
        // (Discord: Been, "Projects 切 Recents 再切 GTD 回 Projects").
        for hops in [["recents", "gtd"], ["gtd", "recents"]] {
            for h in hops {
                app.buttons["threadsLayout.\(h)"].firstMatch.tap()
                sleep(1)
            }
            app.buttons["threadsLayout.projects"].firstMatch.tap()
            sleep(2)
            XCTAssertTrue(marker.waitForExistence(timeout: 5), "\(name) back after \(hops)")
            print("PLACE \(hops) after=\(marker.frame.minY)")
            XCTAssertEqual(marker.frame.minY, before, accuracy: 4, "after \(hops)")
        }

        menu.tap()
        XCTAssertTrue(app.buttons["All Projects"].firstMatch.waitForExistence(timeout: 5), "the menu opened")
        shot("projects-menu-en")
        app.terminate()

        let zh = launch("zh-Hans", "zh_CN")
        XCTAssertTrue(zh.buttons["alma"].firstMatch.waitForExistence(timeout: 30))
        sleep(1)
        shot("projects-top-zh")
        zh.terminate()
    }

    /// Which projects show, ticked in the menu at the end of the titles.
    func testFilterProjects() throws {
        let app = launch("en", "en_US", many: false)
        XCTAssertTrue(app.buttons["website"].firstMatch.waitForExistence(timeout: 30))
        let filter = app.buttons["threadsProjectScope"].firstMatch
        XCTAssertTrue(filter.exists, "no projects menu")
        filter.tap()
        let all = app.buttons["All Projects"].firstMatch
        XCTAssertTrue(all.waitForExistence(timeout: 8), "no filter in the menu")
        sleep(1)
        shot("phone-projects-menu")
        // Two in one go: the menu stays after a tick.
        for name in ["alma", "No project"] {
            // The menu's, not the project's own line in the list behind it:
            // the menu stands at the right end.
            let same = app.buttons.matching(identifier: name).allElementsBoundByIndex
            print("TICK \(name) \(same.map { $0.frame })")
            let item = try XCTUnwrap(same.max { $0.frame.minX < $1.frame.minX }, "no \(name) in the menu")
            XCTAssertGreaterThan(item.frame.minX, 60, "\(name) is the list's, not the menu's")
            item.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).tap()
            sleep(1)
            XCTAssertTrue(all.exists, "the menu closed at the tick on \(name)")
        }
        shot("phone-filter-ticked")
        // Beside the menu, clear of the tab bar.
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.06, dy: 0.6)).tap()
        XCTAssertTrue(filter.waitForExistence(timeout: 8), "the menu did not close")
        XCTAssertTrue(app.buttons["alma"].firstMatch.waitForExistence(timeout: 8), "a ticked project is gone")
        XCTAssertTrue(app.buttons["No project"].firstMatch.exists, "a ticked group is gone")
        XCTAssertFalse(app.buttons["website"].firstMatch.exists, "the project not ticked still shows")
        shot("phone-filtered")
        // Leave every project shown for the tests after this one.
        filter.tap()
        XCTAssertTrue(all.waitForExistence(timeout: 8))
        all.tap()
        XCTAssertTrue(app.buttons["website"].firstMatch.waitForExistence(timeout: 8), "All Projects brings it back")
    }

    /// Scrolled, the rows pass under the titles' band without a block of
    /// another grey around it (Discord: Been, "对话列表上滑之后…区块分隔").
    func testScrolledBandShots() throws {
        for (look, name) in [("dark", "dark"), ("light", "light")] {
            let app = XCUIApplication()
            app.launchArguments = ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN", "-AppleInterfaceStyle", look == "dark" ? "Dark" : "Light"]
            app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_APPEARANCE": look,
                                     "ALMA_DEV_THREADS_LAYOUT": "projects", "ALMA_DEV_THREADS_MANY": "1", "ALMA_DEV_THREADS_PERSONAL": "1"]
            app.launch()
            // Been's way in: Alma's home, then its Chats button. There the
            // list draws its own header and the bar above it is hidden. On
            // the Duo and the iPad the list is there from the start.
            let title = app.buttons["threadsLayout.projects"].firstMatch
            let chats = app.buttons.matching(NSPredicate(format: "label IN {'Chats and search', '对话和搜索'}")).firstMatch
            for _ in 0..<30 where !title.exists && !chats.exists { sleep(1) }
            if !title.exists {
                XCTAssertTrue(chats.exists, "neither the list nor a Chats button on Alma's home")
                chats.tap()
            }
            XCTAssertTrue(app.buttons["alma"].firstMatch.waitForExistence(timeout: 30))
            sleep(1)
            shot("band-\(name)-0")
            // Over the list: on the iPad it is the left third.
            let x = title.exists ? title.frame.midX / app.frame.width : 0.5
            app.coordinate(withNormalizedOffset: CGVector(dx: x, dy: 0.7))
                .press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: x, dy: 0.35)), withVelocity: .slow, thenHoldForDuration: 0.3)
            sleep(2)
            shot("band-\(name)-1")
            // An iPad's sidebar is glass, which hides no row: the list begins
            // under the titles there (23 pt letters in a taller button), or its
            // rows show through them.
            if UIDevice.current.userInterfaceIdiom == .pad {
                XCTAssertGreaterThanOrEqual(app.collectionViews.firstMatch.frame.minY, title.frame.midY + 12, "rows pass behind the titles")
            }
            app.terminate()
        }
    }

    /// The Duo opened out, stood in for by an iPad on its side: the list has
    /// a column of its own there, and rows that had gone behind the titles
    /// came out again above them, over the clock.
    func testNoRowsAboveTheTitlesOnAnOpenDuo() throws {
        try XCTSkipUnless(UIDevice.current.userInterfaceIdiom == .pad, "an iPad stands in for the Duo")
        XCUIDevice.shared.orientation = .landscapeLeft
        defer { XCUIDevice.shared.orientation = .portrait }
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN", "-AppleInterfaceStyle", "Light"]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_APPEARANCE": "light", "ALMA_DEV_DUO": "1",
                                 "ALMA_DEV_THREADS_LAYOUT": "projects", "ALMA_DEV_THREADS_MANY": "1", "ALMA_DEV_THREADS_PERSONAL": "1"]
        app.launch()
        let title = app.buttons["threadsLayout.projects"].firstMatch
        XCTAssertTrue(title.waitForExistence(timeout: 40))
        sleep(1)
        let x = title.frame.midX / app.frame.width
        app.coordinate(withNormalizedOffset: CGVector(dx: x, dy: 0.8))
            .press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: x, dy: 0.35)), withVelocity: .slow, thenHoldForDuration: 0.3)
        sleep(2)
        shot("duo-open-scrolled")
        // Between the clock and the titles, left of the buttons: page only.
        let strip = CGRect(x: 20, y: 34, width: 200, height: title.frame.minY - 34)
        XCTAssertGreaterThan(strip.height, 30, "the titles went up with the rows")
        XCTAssertEqual(darkPixels(app, strip), 0, "rows show above the titles")
    }

    /// How many pixels of a light screen's `rect` are as dark as text.
    private func darkPixels(_ app: XCUIApplication, _ rect: CGRect) -> Int {
        let image = XCUIScreen.main.screenshot().image
        var rect = rect
        var k = app.frame.width / image.size.width
        if (image.size.width > image.size.height) != (app.frame.width > app.frame.height) {
            // A device on its left side: the picture is the upright screen,
            // the app's top along its right edge.
            k = app.frame.height / image.size.width
            rect = CGRect(x: app.frame.height - rect.maxY, y: rect.minX, width: rect.height, height: rect.width)
        }
        let w = Int(rect.width), h = Int(rect.height)
        var px = [UInt8](repeating: 255, count: w * h)
        px.withUnsafeMutableBytes { buf in
            guard let c = CGContext(data: buf.baseAddress, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w,
                                    space: CGColorSpaceCreateDeviceGray(), bitmapInfo: CGImageAlphaInfo.none.rawValue) else { return }
            c.translateBy(x: 0, y: CGFloat(h)); c.scaleBy(x: 1, y: -1)
            UIGraphicsPushContext(c)
            image.draw(in: CGRect(x: -rect.minX, y: -rect.minY, width: image.size.width * k, height: image.size.height * k))
            UIGraphicsPopContext()
        }
        return px.count { $0 < 150 }
    }
}
