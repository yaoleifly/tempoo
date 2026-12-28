import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// A bar button's popover opens at the button in the bar, also when it is
/// presented from the one that stood there before.
@MainActor
final class BarAnchorTests: XCTestCase, UIPopoverPresentationControllerDelegate {
    private var window: UIWindow!

    override func tearDown() async throws {
        window?.rootViewController?.dismiss(animated: false)
        window?.isHidden = true
        window = nil
    }

    func adaptivePresentationStyle(for controller: UIPresentationController, traitCollection: UITraitCollection) -> UIModalPresentationStyle { .none }

    private func button() -> UIBarButtonItem {
        let item = UIBarButtonItem(image: UIImage(systemName: "square.grid.2x2"), style: .plain, target: nil, action: nil)
        item.accessibilityIdentifier = "agentApps"
        return item
    }

    /// In the bar as SwiftUI puts a toolbar's trailing buttons there.
    private func put(_ item: UIBarButtonItem, in page: UIViewController) {
        page.navigationItem.trailingItemGroups = [UIBarButtonItemGroup(barButtonItems: [item], representativeItem: nil)]
    }

    private func wait(_ what: String, until done: () -> Bool) async throws {
        for _ in 0..<500 {
            if done() { return }
            try await Task.sleep(for: .milliseconds(20))
        }
        XCTFail("never: \(what)")
    }

    func testAPopoverFromAReplacedButtonOpensAtTheOneInTheBar() async throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let page = UIViewController()
        let before = button()
        put(before, in: page)
        window = UIWindow(windowScene: scene)
        window.rootViewController = UINavigationController(rootViewController: page)
        window.makeKeyAndVisible()
        try await wait("the button in the bar") { (before.frame(in: window)?.midX ?? 0) > window.bounds.midX }

        let now = button()
        put(now, in: page)
        try await wait("the new button in the bar") { (now.frame(in: window)?.midX ?? 0) > window.bounds.midX }

        let menu = UIHostingController(rootView: Color.clear.frame(width: 248, height: 300).background(BarAnchor(button: "agentApps")))
        menu.modalPresentationStyle = .popover
        menu.preferredContentSize = CGSize(width: 248, height: 300)
        menu.popoverPresentationController?.barButtonItem = before
        menu.popoverPresentationController?.delegate = self
        page.present(menu, animated: false)
        try await wait("the menu on screen") { menu.view.window != nil && menu.view.bounds.width > 0 }
        window.layoutIfNeeded()

        XCTAssertTrue(menu.popoverPresentationController?.barButtonItem === now)
        let place = menu.view.convert(menu.view.bounds, to: nil), at = try XCTUnwrap(now.frame(in: window))
        XCTAssertGreaterThan(place.maxX, at.minX - 40, "the menu is at \(place), its button at \(at)")
    }
}
