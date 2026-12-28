import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// Recents, Projects and GTD are one list with other rows. The faces on top
/// (Alma, the bots, the rooms) stay through a switch: at the same height,
/// and with her face still up rather than loading again.
@MainActor
final class HomeCardLayoutSwitchTests: XCTestCase {
    private func settle(_ s: Double) { RunLoop.main.run(until: Date().addingTimeInterval(s)) }

    private func all<V: UIView>(_ type: V.Type, in view: UIView) -> [V] {
        ((view as? V).map { [$0] } ?? []) + view.subviews.flatMap { all(type, in: $0) }
    }

    private func withHome(_ body: @MainActor (UIWindow) throws -> Void) throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let keys = ["home.personal", "threads.layout", PhoneUse.key]
        let saved = keys.map { UserDefaults.standard.object(forKey: $0) }
        defer { for (k, v) in zip(keys, saved) { UserDefaults.standard.set(v, forKey: k) } }
        // Beside a page the faces start with Alma; a phone's home is hers.
        let wide = OrientationLock.isDuo || UIDevice.current.userInterfaceIdiom == .pad
        UserDefaults.standard.set(wide, forKey: "home.personal")
        UserDefaults.standard.set("recents", forKey: "threads.layout")
        UserDefaults.standard.removeObject(forKey: PhoneUse.key)
        let app = AppModel()
        app.devSeedThreads((0..<30).compactMap { i in
            let at = Date(timeIntervalSince1970: 1_800_000_000 - Double(i) * 60).ISO8601Format()
            var t: [String: JSONValue] = ["id": .string("t\(i)"), "title": .string("Chat \(i)"),
                                          "createdAt": .string(at), "updatedAt": .string(at)]
            if i % 3 != 0 { t["workspaceId"] = .string("w\(i % 3)") }
            return ChatThread(.object(t))
        }, workspaces: [["id": "w1", "name": "alma", "path": "/Users/me/alma", "threadCount": 10],
                        // Two projects: with more than one there is a filter
                        // to place, which must not push the faces down.
                        ["id": "w2", "name": "website", "path": "/Users/me/website", "threadCount": 10]].compactMap(Workspace.init), labels: [])
        let bots: [JSONValue] = [
            ["id": "alma", "slug": "alma", "name": "Alma", "isDefault": true, "enabled": true],
            ["id": "designer", "slug": "designer", "name": "Designer", "color": "#8b5cf6", "enabled": true, "dmThreadId": "t2"],
        ]
        let room: JSONValue = ["threadId": "t3", "title": "Design room", "mode": "group",
                               "members": [["botId": "designer", "slug": "designer", "name": "Designer", "color": "#8b5cf6"]]]
        app.bots.devSeed(bots.compactMap(BotProfile.init), rooms: [room].compactMap(BotRoom.init))
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: ThreadsView().environment(app))
        window.makeKeyAndVisible()
        window.layoutIfNeeded()
        // Her face's page outlives the last look at her by a minute: gone
        // with this home, not there for the next test.
        MascotPage.patience = .milliseconds(100)
        defer {
            window.isHidden = true
            window.rootViewController = nil
            let end = Date().addingTimeInterval(5)
            while MascotPage.row != nil, Date() < end { settle(0.1) }
            MascotPage.patience = .seconds(60)
            XCTAssertNil(MascotPage.row, "her page stayed after her home went")
        }
        settle(2)
        try body(window)
    }

    /// The faces' strip, the one row that scrolls sideways: in the list on a
    /// phone, above it in an iPad's sidebar.
    private func facesRow(_ window: UIWindow) -> CGRect? {
        all(UIScrollView.self, in: window)
            .filter { !($0 is UICollectionView) && $0.window != nil && (50...140).contains($0.bounds.height) }
            .map { $0.superview!.convert($0.frame, to: window) }
            .min { $0.minY < $1.minY }
    }

    private static let round = ["projects", "gtd", "recents", "gtd", "projects", "recents"]

    func testTheFacesStayWhereTheyAreAcrossLayouts() throws {
        try withHome { window in
            let start = try XCTUnwrap(facesRow(window), "no faces on top of the list")
            print("HOMEFACES recents \(start) window \(window.bounds)")
            for layout in Self.round {
                UserDefaults.standard.set(layout, forKey: "threads.layout")
                settle(1)
                let now = try XCTUnwrap(facesRow(window), "no faces on top of \(layout)")
                print("HOMEFACES \(layout) \(now)")
                XCTAssertEqual(now.minY, start.minY, accuracy: 0.5, "the faces moved up or down on \(layout)")
                XCTAssertEqual(now.minX, start.minX, accuracy: 0.5, "the faces moved sideways on \(layout)")
                XCTAssertEqual(now.width, start.width, accuracy: 0.5, "the faces changed width on \(layout)")
            }
        }
    }

    func testHerFaceIsTheSamePageAcrossLayouts() throws {
        try XCTSkipUnless(OrientationLock.isDuo || UIDevice.current.userInterfaceIdiom == .pad, "Alma's own face is beside a page only")
        try withHome { window in
            @MainActor func face() -> MascotWebView? { all(MascotWebView.self, in: window).first { $0.bounds.width < 50 } }
            let start = try XCTUnwrap(face(), "her face isn't there")
            for layout in Self.round {
                UserDefaults.standard.set(layout, forKey: "threads.layout")
                settle(1)
                let now = try XCTUnwrap(face(), "her disc is empty on \(layout)")
                XCTAssertTrue(now === start, "her page was loaded again on \(layout)")
                XCTAssertEqual(now.frame, now.superview?.bounds, "her page doesn't fill its place on \(layout)")
            }
        }
    }
}
