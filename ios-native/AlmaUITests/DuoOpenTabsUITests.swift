import XCTest

/// An iPhone Duo opened out (an iPad simulator stands in, ALMA_DEV_DUO).
/// On its side the Alma | herdr | Remote Desktop tabs are the rail down the
/// right edge, and the list's herdr button and the bar's Control Computer
/// are gone, which said each thing twice beside them (photo, 2026-12-23
/// 03:32). Upright the system lays the tabs across the bottom, over the
/// page's composer (03:33): hidden there, with the list's herdr button
/// back. Shots go to DESIGN_SHOTS_DIR when it is set.
final class DuoOpenTabsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(wide: Bool, more: [String: String] = [:]) -> XCUIApplication {
        XCUIDevice.shared.orientation = .portrait
        let app = XCUIApplication()
        var env = [
            "ALMA_DEV_SCREEN": "board", "ALMA_DEV_BOARD_REAL": "1", "ALMA_DEV_BOARD_HOME": "chats",
            "ALMA_DEV_DUO": "1", "ALMA_DEV_NO_SAFE_MODE": "1",
        ]
        if wide { env["ALMA_DEV_DUO_WIDE"] = "1" }
        env.merge(more) { $1 }
        app.launchEnvironment = env
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-appearance", "dark"]
        app.launch()
        return app
    }

    private func hittable(_ app: XCUIApplication, _ label: String) -> XCUIElement? {
        app.buttons.matching(NSPredicate(format: "label == %@", label)).allElementsBoundByIndex.first { $0.exists && $0.isHittable }
    }

    private func tabShown(_ app: XCUIApplication, _ label: String) -> Bool {
        let tab = app.sideTab(label)
        return tab.exists && tab.isHittable
    }

    func testOnItsSideTheTabsAloneSwitch() throws {
        let app = launch(wide: true)
        XCTAssertTrue(app.sideTab("herdr").waitForExistence(timeout: 30), "no herdr tab on the rail")
        sleep(2)
        shot("duo-open-wide-alma")
        XCTAssertTrue(tabShown(app, "Remote Desktop"), "no Remote Desktop tab")
        XCTAssertNil(hittable(app, "Agents"), "the list's herdr button is still there beside the tab")
        XCTAssertNil(hittable(app, "Control Computer"), "Control Computer is still on the bar beside the tab")

        app.sideTab("herdr").tap()
        sleep(2)
        shot("duo-open-wide-herdr")
        XCTAssertNil(hittable(app, "Chats"), "herdr's list has a Chats button beside the Alma tab")
        app.sideTab("Alma").tap()
        sleep(2)
        XCTAssertTrue(tabShown(app, "herdr"), "the tabs went away")
    }

    /// The list's bar held New Chat alone, a blank strip over the list. On
    /// the page's side now (a Duo's rail), and the list doesn't move as a
    /// chat opens; with the list put away New Chat is still there.
    func testOnItsSideNewChatIsThePagesAndTheListStaysPut() throws {
        let app = launch(wide: true)
        let titles = app.buttons["threadsLayout.gtd"].firstMatch
        XCTAssertTrue(titles.waitForExistence(timeout: 30), "no list")
        sleep(2)
        shot("duo-raised-empty")
        let news = app.buttons.matching(identifier: "threadsNewChat").allElementsBoundByIndex.filter { $0.exists && $0.isHittable }
        XCTAssertEqual(news.count, 1, "New Chat stands \(news.count) times")
        let new = try XCTUnwrap(news.first)
        XCTAssertGreaterThan(new.frame.minX, 320, "New Chat is still over the list: \(new.frame)")
        let before = titles.frame
        // Down the rail: the gear, then New Chat, with a chat open or not.
        let bare = try XCTUnwrap(hittable(app, "Settings"), "no Settings on the empty page")
        XCTAssertGreaterThan(new.frame.minX, bare.frame.minX, "New Chat stands before the gear on the empty page")
        new.tap()
        sleep(2)
        shot("duo-raised-new-chat")
        XCTAssertEqual(titles.frame.minY, before.minY, accuracy: 0.5, "the list moved as a chat opened")
        let again = app.buttons["threadsNewChat"].firstMatch
        XCTAssertTrue(again.exists && again.isHittable, "no New Chat with a chat open")

        // The gear's menu with a chat open: Settings and the devices.
        let gear = try XCTUnwrap(hittable(app, "Settings"), "no Settings with a chat open")
        XCTAssertGreaterThan(gear.frame.minX, 320, "Settings is over the list: \(gear.frame)")
        XCTAssertGreaterThan(again.frame.minX, gear.frame.minX, "New Chat stands before the gear with a chat open")
        gear.tap()
        sleep(1)
        shot("duo-raised-gear")
        let settings = try XCTUnwrap(app.buttons.matching(NSPredicate(format: "label == 'Settings'")).allElementsBoundByIndex.last { $0.isHittable })
        settings.tap()
        XCTAssertTrue(app.descendants(matching: .any)["settings.textSize"].waitForExistence(timeout: 10)
            || app.navigationBars["Settings"].waitForExistence(timeout: 2), "Settings didn't open")
    }

    func testNewProjectOpensWithTheListPutAway() throws {
        let app = launch(wide: true)
        let hide = app.buttons["Hide Sidebar"].firstMatch
        XCTAssertTrue(hide.waitForExistence(timeout: 30), "no sidebar button")
        sleep(2)
        hide.tap()
        sleep(1)
        let new = app.buttons["threadsNewChat"].firstMatch
        XCTAssertTrue(new.exists && new.isHittable, "no New Chat with the list put away")
        shot("duo-raised-no-list")
        new.press(forDuration: 1)
        let project = app.buttons["New Project…"].firstMatch
        XCTAssertTrue(project.waitForExistence(timeout: 5), "no New Project in the menu")
        project.tap()
        XCTAssertTrue(app.buttons["Cancel"].firstMatch.waitForExistence(timeout: 10), "the sheet didn't open")
        shot("duo-raised-new-project")
    }

    /// herdr's list the same: New Tab on the page's side, More beside the
    /// heading, no bar over it but while its chats are put in order.
    func testOnItsSideHerdrsNewTabIsThePages() throws {
        let app = launch(wide: true)
        XCTAssertTrue(app.sideTab("herdr").waitForExistence(timeout: 30), "no herdr tab on the rail")
        sleep(2)
        app.sideTab("herdr").tap()
        let new = app.buttons["herdrNewTab"].firstMatch, more = app.buttons["herdrMore"].firstMatch
        XCTAssertTrue(new.waitForExistence(timeout: 10), "no New Tab")
        sleep(2)
        shot("duo-raised-herdr")
        XCTAssertEqual(app.buttons.matching(identifier: "herdrNewTab").count, 1, "New Tab stands twice")
        XCTAssertGreaterThan(new.frame.minX, 320, "New Tab is still over the list: \(new.frame)")
        XCTAssertTrue(more.isHittable, "no More")
        XCTAssertLessThan(more.frame.maxX, 320, "More left the list: \(more.frame)")
        let row = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS 'Settings redesign'")).firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 5), "no agents")
        let before = (more: more.frame, row: row.frame)

        row.tap()
        sleep(2)
        shot("duo-raised-herdr-agent")
        XCTAssertEqual(more.frame.minY, before.more.minY, accuracy: 0.5, "the list moved as an agent opened")
        XCTAssertTrue(new.exists && new.isHittable, "no New Tab with an agent open")
        XCTAssertGreaterThan(new.frame.minX, 320, "New Tab went over the list: \(new.frame)")

        more.tap()
        let arrange = app.buttons["Group and Sort"].firstMatch
        XCTAssertTrue(arrange.waitForExistence(timeout: 5), "More didn't open")
        shot("duo-raised-herdr-more")
        arrange.tap()
        let reorder = app.buttons["Reorder Chats"].firstMatch
        XCTAssertTrue(reorder.waitForExistence(timeout: 5), "Group and Sort has no Reorder Chats")
        reorder.tap()
        let done = app.buttons["Done"].firstMatch
        XCTAssertTrue(done.waitForExistence(timeout: 5) && done.isHittable, "no Done while reordering")
        shot("duo-raised-herdr-reorder")
        done.tap()
        sleep(1)
        XCTAssertFalse(done.exists && done.isHittable, "Done stayed")
        XCTAssertEqual(more.frame.minY, before.more.minY, accuracy: 0.5, "the bar stayed after reordering")

        // The list put away: New Tab still there, its menu too.
        try XCTUnwrap(hittable(app, "Hide Sidebar"), "no sidebar button").tap()
        sleep(1)
        XCTAssertTrue(new.exists && new.isHittable, "no New Tab with the list put away")
        new.tap()
        let claude = app.buttons["Claude Code"].firstMatch
        XCTAssertTrue(claude.waitForExistence(timeout: 5) || app.buttons["Terminal"].firstMatch.exists, "New Tab's menu is empty")
        shot("duo-raised-herdr-no-list")
    }

    /// Without a bar the heading scrolled away with the rows, and with it
    /// the way to another workspace (photo, 2026-12-26). It stays now.
    func testOnItsSideHerdrsHeadingStaysAsTheListScrolls() throws {
        let app = launch(wide: true, more: ["ALMA_DEV_HERDR_MANY": "1"])
        XCTAssertTrue(app.sideTab("herdr").waitForExistence(timeout: 30), "no herdr tab on the rail")
        sleep(2)
        app.sideTab("herdr").tap()
        let more = app.buttons["herdrMore"].firstMatch
        XCTAssertTrue(more.waitForExistence(timeout: 10), "no More")
        sleep(2)
        shot("duo-raised-many")
        func title(_ said: String) -> XCUIElement? {
            app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", said)).allElementsBoundByIndex
                .first { $0.isHittable && $0.frame.maxX < 320 && abs($0.frame.midY - more.frame.midY) < 12 }
        }
        let at = more.frame
        XCTAssertNotNil(title("Agents"), "no heading beside More")

        func up() {
            let from = app.coordinate(withNormalizedOffset: .zero).withOffset(CGVector(dx: 150, dy: 800))
            from.press(forDuration: 0.05, thenDragTo: from.withOffset(CGVector(dx: 0, dy: -500)))
        }
        up(); up()
        sleep(1)
        shot("duo-raised-many-scrolled")
        XCTAssertEqual(more.frame, at, "the heading went away with the rows")
        XCTAssertTrue(more.isHittable, "rows over More")
        try XCTUnwrap(title("Agents"), "no heading once scrolled").tap()
        sleep(1)
        shot("duo-raised-many-menu")
        let space = app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'magpie'")).allElementsBoundByIndex.last { $0.isHittable }
        try XCTUnwrap(space, "no workspaces in the heading's menu").tap()
        sleep(2)
        shot("duo-raised-many-space")
        XCTAssertNotNil(title("magpie"), "the heading didn't follow to the workspace")
        XCTAssertEqual(more.frame, at, "the heading moved with the workspace")
    }

    func testUprightNoTabsOverThePage() throws {
        let app = launch(wide: false)
        let show = app.buttons["Show Sidebar"].firstMatch
        if show.waitForExistence(timeout: 30) {
            sleep(1)
            show.tap()
            sleep(1)
        }
        let herdr = try XCTUnwrap({ () -> XCUIElement? in
            for _ in 0..<10 { if let b = hittable(app, "Agents") { return b }; sleep(1) }
            return nil
        }(), "no herdr button in the list's bar")
        shot("duo-open-tall")
        XCTAssertFalse(tabShown(app, "Remote Desktop"), "the tab bar is up over the page")
        XCTAssertFalse(tabShown(app, "herdr"), "the tab bar is up over the page")
        herdr.tap()
        XCTAssertTrue(app.buttons["Chats"].firstMatch.waitForExistence(timeout: 10), "herdr's list didn't come in")
        sleep(1)
        shot("duo-open-tall-herdr")
        XCTAssertFalse(tabShown(app, "Remote Desktop"), "the tab bar came up on herdr's side")
    }
}
