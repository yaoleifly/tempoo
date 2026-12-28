import XCTest

/// Choosing a model in a chat opens from a window of its own on a phone
/// (postmortem/605): the chat's button, its field and its keyboard have to be
/// there as before once the sheet has gone, however it went.
final class ModelSheetUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() async throws { continueAfterFailure = false }

    @MainActor private func launch(_ look: String = "light") {
        app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_THREADS_OPEN": "c1", "ALMA_DEV_THREADS_MODELS": "340", "ALMA_DEV_NO_SAFE_MODE": "1"]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-home.personal", "0", "-appearance", look]
        app.launch()
        XCTAssertTrue(button.waitForExistence(timeout: 20), "no model button")
    }

    @MainActor private var button: XCUIElement { app.buttons["composerModel"].firstMatch }
    @MainActor private var bar: XCUIElement { app.navigationBars["Model"].firstMatch }
    @MainActor private var close: XCUIElement { bar.buttons["Close"].firstMatch }
    @MainActor private var field: XCUIElement { app.textViews.firstMatch.exists ? app.textViews.firstMatch : app.textFields.firstMatch }

    @MainActor private func open(_ step: String) {
        button.tap()
        XCTAssertTrue(close.waitForExistence(timeout: 5), "\(step): the models didn't open")
    }

    @MainActor private func gone(_ step: String) {
        XCTAssertTrue(bar.waitForNonExistence(timeout: 5), "\(step): the models stayed")
    }

    @MainActor private func save(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("model-\(name).png"))
    }

    @MainActor private func pull(_ dy: CGFloat) {
        let top = bar.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2))
        top.press(forDuration: 0.05, thenDragTo: top.withOffset(CGVector(dx: 0, dy: dy)))
    }

    @MainActor func testItOpensAndClosesEveryWay() {
        launch()
        open("first")
        sleep(1)
        save("half")
        let half = bar.frame.minY
        XCTAssertGreaterThan(half, app.frame.height * 0.3, "it comes halfway")
        close.tap()
        gone("the cross")
        open("again at once")
        pull(-400)
        sleep(1)
        XCTAssertLessThan(bar.frame.minY, half - 200, "pulled up it fills the screen")
        save("full")
        pull(700)
        gone("the pull")
        open("after the pull")
        // The dimmed chat above it.
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2)).tap()
        gone("a tap beside it")
        XCTAssertTrue(button.isHittable, "the chat has its touches back")
    }

    @MainActor func testChoosingAModel() {
        launch()
        XCTAssertTrue(button.label.contains("Model number 3"), button.label)
        open("first")
        app.buttons["Model number 2"].firstMatch.tap()
        gone("a model that doesn't think")
        XCTAssertTrue(button.label.contains("Model number 2"), button.label)
        open("again")
        let search = app.searchFields.firstMatch
        XCTAssertTrue(search.waitForExistence(timeout: 3))
        search.tap()
        search.typeText("number 301")
        sleep(1)
        save("search")
        app.buttons["Model number 301"].firstMatch.tap()
        let effort = app.descendants(matching: .any).matching(identifier: "effortDone").firstMatch
        XCTAssertTrue(effort.waitForExistence(timeout: 5), "a model that thinks asks how hard")
        save("effort")
        effort.tap()
        XCTAssertTrue(effort.waitForNonExistence(timeout: 5), "Done closes it")
        XCTAssertTrue(button.label.contains("Model number 301"), button.label)
    }

    @MainActor func testTheFieldIsThereAfterwards() {
        launch("dark")
        field.tap()
        field.typeText("abc")
        save("typing")
        open("over the keyboard")
        sleep(1)
        save("over-keyboard")
        close.tap()
        gone("the cross")
        sleep(1)
        save("back")
        // The keyboard comes back by itself, or with a tap.
        if !app.keyboards.firstMatch.exists { field.tap() }
        field.typeText("def")
        XCTAssertTrue((field.value as? String ?? "").contains("def"), "\(field.value ?? "nothing")")
        XCTAssertTrue((field.value as? String ?? "").contains("abc"))
    }
}
