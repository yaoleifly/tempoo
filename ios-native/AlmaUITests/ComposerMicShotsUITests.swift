import XCTest

/// The composer's mic stands in line with what is beside it: level with the
/// words in the field, and over Send where Send is under it (X: @LockUrLep).
/// With DESIGN_SHOTS_DIR the states are written there to look over.
@MainActor
final class ComposerMicShotsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(_ env: [String: String]) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_DICTATION_SAMPLE": "1"].merging(env) { $1 }
        app.launchArguments += ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN"]
        app.launch()
        return app
    }

    private func element(_ app: XCUIApplication, _ id: String) -> XCUIElement {
        app.descendants(matching: .any).matching(identifier: id).firstMatch
    }

    /// What an earlier run typed is still there: a draft outlives the app,
    /// and the mic only stands in an empty field.
    private func emptyField(_ app: XCUIApplication) {
        let field = element(app, "composerField")
        XCTAssertTrue(field.waitForExistence(timeout: 30))
        guard !element(app, "composerFieldMic").waitForExistence(timeout: 3) else { return }
        field.tap()
        app.typeText(String(repeating: XCUIKeyboardKey.delete.rawValue, count: 12))
        // Leaving the app writes the emptied draft down (ComposerDrafts.flush).
        XCUIDevice.shared.press(.home)
        sleep(2)
        app.terminate()
        app.launch()
    }

    /// Alma's own chat: +, the field and Send on one line.
    func testOneLineBar() {
        let app = launch(["ALMA_DEV_SCREEN": "design", "ALMA_DEV_DESIGN_IDLE": "1", "ALMA_DEV_DESIGN_PERSONAL": "1"])
        let mic = element(app, "composerFieldMic"), send = element(app, "composerSend")
        emptyField(app)
        XCTAssertTrue(mic.waitForExistence(timeout: 30), "no mic in the empty field")
        sleep(1)
        shot("bar-rest")
        XCTAssertEqual(mic.frame.midY, send.frame.midY, accuracy: 0.6, "the mic isn't level with Send")
        element(app, "composerField").tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        sleep(1)
        shot("bar-keyboard")
        app.typeText("hello")
        sleep(1)
        shot("bar-words")
    }

    /// A conversation: the field, and under it the tools row with Send.
    func testCard() {
        let app = launch(["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_THREADS_OPEN": "c2"])
        let mic = element(app, "composerFieldMic"), send = element(app, "composerSend")
        emptyField(app)
        XCTAssertTrue(mic.waitForExistence(timeout: 30), "no mic in the empty field")
        sleep(1)
        shot("card-rest")
        XCTAssertEqual(mic.frame.midX, send.frame.midX, accuracy: 0.6, "the mic isn't over Send")
        element(app, "composerField").tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        sleep(1)
        shot("card-keyboard")
        app.typeText("hello")
        sleep(1)
        shot("card-words")
        let above = element(app, "composerMic")
        if above.exists { above.tap(); sleep(2); shot("card-dictating") }
    }
}
