import UIKit
import XCTest

/// Recents, Projects and GTD keep one column: the faces, the titles, the
/// chats and the search field stand at the same place on all three, so
/// switching the layout moves nothing (Discord: yetone, "太可怕了").
final class SidebarInsetsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private struct Edges: CustomStringConvertible {
        var x: [String: (CGFloat, CGFloat)] = [:]
        var description: String { x.keys.sorted().map { "\($0)=\(x[$0]!.0)…\($0 == "" ? 0 : x[$0]!.1)" }.joined(separator: " ") }
    }

    /// The left and right edges of what tops the list, a chat's row, and
    /// the search field where it shows.
    private func edges(_ app: XCUIApplication) -> Edges {
        var e = Edges()
        let designer = app.buttons["Designer"].firstMatch
        XCTAssertTrue(designer.waitForExistence(timeout: 30), "the faces are over the list")
        sleep(2)
        let all: [(String, XCUIElement)] = [
            ("designer", designer),
            ("alma", app.buttons["Alma, your conversation"].firstMatch),
            ("recents", app.buttons["threadsLayout.recents"].firstMatch),
            ("projects", app.buttons["threadsLayout.projects"].firstMatch),
            ("gtd", app.buttons["threadsLayout.gtd"].firstMatch),
            ("chat", app.staticTexts["Fix the iOS archive on CI"].firstMatch),
            ("search", app.descendants(matching: .any)["threadsSearch"].firstMatch),
        ]
        for (name, el) in all where el.exists && el.frame.width > 0 {
            // A title's button reaches half the gap to the next one, and a
            // face's half a column past the face: what is drawn starts there.
            let reach: CGFloat = name == "designer" || name == "alma" ? 10 : ["recents", "projects", "gtd"].contains(name) ? 9 : 0
            e.x[name] = (el.frame.minX + reach, el.frame.maxX - reach)
        }
        for name in ["recents", "projects", "gtd", "chat"] { XCTAssertNotNil(e.x[name], "no \(name) on the list") }
        // The titles and the chats under them start on one line. (A narrow
        // column's titles are smaller, and reach 8 to the side, not 9.)
        if let t = e.x["recents"], let c = e.x["chat"] { XCTAssertEqual(t.0, c.0, accuracy: 2.5, "the titles and the chats don't line up: \(e)") }
        return e
    }

    /// Each layout as it opens (ALMA_DEV_THREADS_LAYOUT).
    func testLayoutsShareOneColumn() throws {
        XCUIDevice.shared.orientation = .portrait
        var seen: [(String, Edges)] = []
        for layout in ["recents", "projects", "gtd"] {
            let app = XCUIApplication()
            app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_THREADS_BOTS": "1",
                                     "ALMA_DEV_THREADS_LAYOUT": layout,
                                     // Alma's face leads beside a page; a phone opens on her home instead.
                                     "ALMA_DEV_THREADS_PERSONAL": UIDevice.current.userInterfaceIdiom == .pad ? "1" : "0"]
            app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
            app.launch()
            let e = edges(app)
            print("EDGES \(layout): \(e)")
            seen.append((layout, e))
            let shot = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
            shot.name = "ios-sidebar-insets-\(layout)"
            shot.lifetime = .keepAlways
            add(shot)
            app.terminate()
        }

        let first = seen[0].1
        for (layout, e) in seen.dropFirst() {
            for (name, x) in first.x {
                guard let y = e.x[name] else { continue }
                XCTAssertEqual(x.0, y.0, accuracy: 0.5, "\(name)'s left edge moved on \(layout): \(x.0) → \(y.0)")
                // The row's words give way to its time in a group.
                if name == "chat" { continue }
                XCTAssertEqual(x.1, y.1, accuracy: 0.5, "\(name)'s right edge moved on \(layout): \(x.1) → \(y.1)")
            }
        }
    }
}
