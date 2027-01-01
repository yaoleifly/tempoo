import XCTest

/// A reply that sent a video and a PDF (`alma send video|file`: file parts
/// whose url is the Mac's gallery cache) shows both. The reply used to drop
/// every file part that wasn't a picture, so the video never showed on the
/// phone at all (yetone, 2026-12-21). A tap plays the video full screen,
/// on a page of its own (Discord: TheSiren); the PDF opens in the file preview. With DESIGN_SHOTS_DIR set,
/// screenshots go there.
final class ChatFilePartsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    func testReplyShowsVideoAndFile() throws {
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1",
                                 "ALMA_DEV_THREADS_OPEN": "c2", "ALMA_DEV_THREADS_FILES": "1"]
        app.launch()

        let video = app.buttons["chat.video"]
        let lead = app.staticTexts.matching(NSPredicate(format: "label CONTAINS 'Here is the clip'")).firstMatch
        _ = lead.waitForExistence(timeout: 20)
        for _ in 0..<6 where !video.exists || !video.isHittable { app.swipeUp(); sleep(1) }
        if !video.exists {
            shot("chat-file-parts-missing")
            print("FILEPARTS tree \(app.debugDescription)")
        }
        XCTAssertTrue(video.waitForExistence(timeout: 5), "the reply's video is not there")
        XCTAssertTrue(video.isHittable, "the video card can't be tapped")
        XCTAssertEqual(video.label, "dev-clip.mp4")
        let file = app.buttons["chat.file"]
        XCTAssertTrue(file.exists, "the reply's PDF is not there")
        XCTAssertTrue(file.label.contains("dev-report.pdf"), "the file card is \(file.label.debugDescription)")
        shot("chat-file-parts")

        // A tap brings the clip over and plays it full screen.
        video.tap()
        let player = app.descendants(matching: .any)["chat.video.fullscreen"]
        XCTAssertTrue(player.waitForExistence(timeout: 20), "no full-screen player after the tap")
        sleep(1)
        shot("chat-file-parts-playing")
        // Its own close button takes it away, back to the chat.
        let close = app.buttons.matching(NSPredicate(format: "label IN {'Close', 'Done', 'Close video'}")).firstMatch
        if close.waitForExistence(timeout: 3) { close.tap() } else { app.swipeDown(velocity: .fast) }
        XCTAssertTrue(video.waitForExistence(timeout: 10), "the chat did not come back")

        // The PDF opens in the file preview. Its link breaks off halfway, with
        // the app away for a moment; the card says how far it is meanwhile.
        file.tap()
        let far = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS ' / '")).firstMatch
        XCTAssertTrue(far.waitForExistence(timeout: 5), "the card doesn't say how far the file is")
        shot("chat-file-parts-coming")
        XCUIDevice.shared.press(.home)
        sleep(2)
        app.activate()
        XCTAssertTrue(app.navigationBars["dev-report.pdf"].waitForExistence(timeout: 20), "the PDF did not open")
        shot("chat-file-parts-pdf")
    }

    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        let suffix = ProcessInfo.processInfo.environment["DESIGN_SHOTS_SUFFIX"] ?? ""
        try? XCUIScreen.main.screenshot().pngRepresentation
            .write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name)\(suffix).png"))
    }
}
