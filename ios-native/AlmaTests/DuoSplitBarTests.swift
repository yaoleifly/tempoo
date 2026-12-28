import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// A Duo's tab bar is a rail beside the page or it isn't shown: across the
/// bottom it floats over the list's search field and the page's composer.
/// It did so in the lower half of a split screen (Discord: ylorn), a window
/// wide enough to pass for the Duo opened out on its side.
///
/// The simulated Duo keeps its rail in a window of any shape, so the test
/// that lays the home out wants a phone whose bar is across the bottom,
/// told to be a Duo: an iPhone simulator with TEST_RUNNER_ALMA_DEV_DUO=1.
@MainActor
final class DuoSplitBarTests: XCTestCase {
    private func settle(_ s: Double) { RunLoop.main.run(until: Date().addingTimeInterval(s)) }

    private func views(_ v: UIView) -> [UIView] { [v] + v.subviews.flatMap(views) }

    private func shown(_ v: UIView) -> Bool {
        var at: UIView? = v
        while let c = at { if c.isHidden || c.alpha < 0.01 { return false }; at = c.superview }
        return v.window != nil
    }

    func testOnlyARailStays() {
        let rail = CGSize(width: 69, height: 669), across = CGSize(width: 669, height: 65)
        XCTAssertTrue(DuoLayout.wide.hasTabs(bar: rail))
        XCTAssertTrue(DuoLayout.book.hasTabs(bar: rail))
        XCTAssertFalse(DuoLayout.wide.hasTabs(bar: across), "a low window's bar is over the composer")
        XCTAssertFalse(DuoLayout.book.hasTabs(bar: across))
        XCTAssertFalse(DuoLayout.tall.hasTabs(bar: across))
        XCTAssertFalse(DuoLayout.tall.hasTabs(bar: rail))
        // Held shut the tabs are the only way between the sides.
        XCTAssertTrue(DuoLayout.compact.hasTabs(bar: rail))
        XCTAssertTrue(DuoLayout.compact.hasTabs(bar: across))
        // Not laid out yet: as the layout alone says.
        XCTAssertTrue(DuoLayout.wide.hasTabs(bar: .zero))
        XCTAssertFalse(DuoLayout.tall.hasTabs(bar: .zero))
    }

    /// Shown, hidden and resized while hidden, the bar says where it is: the
    /// answer can't flip with what was done about it.
    @available(iOS 18.0, *)
    func testAHiddenBarStillTellsItsShape() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let window = UIWindow(windowScene: scene)
        window.traitOverrides.horizontalSizeClass = .regular
        let tabs = UITabBarController()
        tabs.viewControllers = (0..<3).map { i in
            let c = UIViewController()
            c.tabBarItem = UITabBarItem(title: "T\(i)", image: UIImage(systemName: "star"), tag: i)
            return c
        }
        window.rootViewController = tabs
        window.makeKeyAndVisible()
        defer { window.isHidden = true; window.rootViewController = nil }
        for size in [CGSize(width: 669, height: 400), CGSize(width: 951, height: 330), CGSize(width: 951, height: 669)] {
            window.frame = CGRect(origin: .zero, size: size)
            tabs.setTabBarHidden(false, animated: false)
            settle(0.4)
            let bar = tabs.tabBar.frame.size
            XCTAssertGreaterThan(bar.width * bar.height, 0)
            tabs.setTabBarHidden(true, animated: false)
            settle(0.4)
            XCTAssertEqual(tabs.tabBar.frame.size, bar, "hidden, in \(size)")
        }
    }

    func testTheHomeInHalfAScreen() throws {
        try XCTSkipUnless(OrientationLock.isDuo && UIDevice.current.userInterfaceIdiom == .phone
                          && ProcessInfo.processInfo.environment["ALMA_DEV_DUO"] != nil, "an iPhone standing in for a Duo")
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let keys = ["home.personal", PhoneUse.key]
        let saved = keys.map { UserDefaults.standard.object(forKey: $0) }
        defer { for (k, v) in zip(keys, saved) { UserDefaults.standard.set(v, forKey: k) } }
        UserDefaults.standard.set(false, forKey: "home.personal")
        UserDefaults.standard.set(PhoneUse.both.rawValue, forKey: PhoneUse.key)
        setenv("ALMA_DEV_NO_FIT", "1", 1)
        defer { unsetenv("ALMA_DEV_NO_FIT") }
        let app = AppModel()
        app.devSeedThreads((0..<30).map { i in
            let at = Date(timeIntervalSinceNow: -Double(i) * 9000).ISO8601Format()
            return ChatThread(.object(["id": .string("t\(i)"), "title": .string("Chat number \(i) about the build"),
                                       "createdAt": .string(at), "updatedAt": .string(at)]))!
        }, workspaces: [], labels: [])
        let snap = DuoSideSwitchCostTests.bigSnapshot(tabs: 48)
        let backend = FakeHerdrBackend(reachable: true, snapshot: snap)
        app.useBackendForTesting(backend)
        app.devUseAgents(AgentsModel(backend: backend), snapshot: snap)
        let window = UIWindow(windowScene: scene)
        window.traitOverrides.horizontalSizeClass = .regular
        window.frame = CGRect(x: 0, y: 0, width: 669, height: 440)
        window.rootViewController = UIHostingController(rootView: ThreadsView().environment(app))
        window.makeKeyAndVisible()
        window.layoutIfNeeded()
        defer { app.agents?.stop(); window.isHidden = true; window.rootViewController = nil }
        settle(2)
        func bar() -> UITabBar? { views(window).compactMap { $0 as? UITabBar }.first { shown($0) && $0.bounds.width > $0.bounds.height } }
        shot(window, "duo-half-empty")
        XCTAssertNil(bar(), "the tab bar is over the page")
        app.requestedThreadId = "t3"
        settle(1.5)
        shot(window, "duo-half-chat")
        XCTAssertNil(bar(), "the tab bar is over the composer")
        // The list's own way to the other side is back.
        app.devSideRequest = .herdr
        settle(1.5)
        shot(window, "duo-half-herdr")
        XCTAssertNil(bar(), "the tab bar is over herdr's list")
    }

    private func shot(_ w: UIWindow, _ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        let image = UIGraphicsImageRenderer(size: w.bounds.size).image { _ in w.drawHierarchy(in: w.bounds, afterScreenUpdates: true) }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? image.pngData()?.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }
}
