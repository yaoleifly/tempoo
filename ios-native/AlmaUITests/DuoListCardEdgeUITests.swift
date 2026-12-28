import UIKit
import XCTest

/// An opened Duo held upright stands the list's bar down the rail at the
/// right edge, and every row of the list ends short of it, on all three
/// layouts at the same place. What stood here before came out cut off at
/// the rail (Discord: yetone, "被裁了"). Run on an iPhone Duo simulator;
/// shots go to DESIGN_SHOTS_DIR.
final class DuoListCardEdgeUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ image: XCUIScreenshot, _ name: String) {
        let a = XCTAttachment(screenshot: image)
        a.name = name
        a.lifetime = .keepAlways
        add(a)
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? image.pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    @MainActor func testRowsEndInsideTheRail() throws {
        XCUIDevice.shared.orientation = .portrait
        var ends: [String: CGFloat] = [:]
        for layout in ["gtd", "projects", "recents"] {
            let app = XCUIApplication()
            app.launchEnvironment = [
                "ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_DUO": "1",
                "ALMA_DEV_THREADS_BOTS": "1", "ALMA_DEV_THREADS_LAYOUT": layout,
                "ALMA_DEV_THREADS_UNSEEN": "c4,c6", "ALMA_DEV_THREADS_PERSONAL": "1",
            ]
            app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-appearance", "dark"]
            app.launch()
            defer { app.terminate() }
            let show = app.buttons["Show Sidebar"].firstMatch
            if show.waitForExistence(timeout: 15) {
                sleep(1)
                show.tap()
            }
            sleep(3)
            let image = XCUIScreen.main.screenshot()
            shot(image, "duo-list-\(layout)")
            let window = app.windows.firstMatch.frame
            // The rail's buttons stand right of the list: the leftmost one's
            // edge is where the rail starts.
            let railButtons = app.buttons.allElementsBoundByIndex.filter {
                $0.exists && $0.frame.minX >= window.maxX - 90 && $0.frame.minY > 100 && $0.frame.width > 10 && $0.frame.maxX <= window.maxX + 1
            }
            let railEdge = try XCTUnwrap(railButtons.map { $0.frame.minX }.min(), "\(layout): no buttons down the rail")
            // What a row says, not the row: rows, buttons and all, go on
            // under the glass.
            let titles = app.buttons["threadsLayout.gtd"].firstMatch.frame
            func said(_ e: any XCUIElementSnapshot) -> [CGRect] {
                let own = !e.label.isEmpty && e.children.isEmpty && e.frame.width > 0 && e.frame.minY >= titles.minY && e.frame.maxY < window.maxY ? [e.frame] : []
                return own + e.children.flatMap(said)
            }
            let says = said(try app.collectionViews.firstMatch.snapshot()).filter { $0.width < window.width }
            print("DUOLIST \(layout) window=\(window) rail=\(railEdge) says=\(says.map { "\($0)" })")
            XCTAssertGreaterThan(says.count, 8, "\(layout): no rows")
            for r in says {
                XCTAssertLessThanOrEqual(r.maxX, railEdge - 8, "\(layout): a row runs under the rail: \(r)")
            }
            ends[layout] = says.map(\.maxX).max()
        }
        XCTAssertEqual(Set(ends.values.map { $0.rounded() }).count, 1, "the rows end at another place on another layout: \(ends)")
    }
}
