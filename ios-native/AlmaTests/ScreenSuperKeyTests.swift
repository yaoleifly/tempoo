import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// On a Linux computer the phone's keys have Super where a Mac's have ⌘.
@MainActor
final class ScreenSuperKeyTests: XCTestCase {
    private struct Keys: View {
        let live: ScreenLiveModel
        @State private var more = false
        var body: some View {
            VStack(alignment: .leading, spacing: 16) {
                ScreenQuickRow(live: live, keyboardUp: true, composing: "", moreShown: $more) { EmptyView() }
                HStack(spacing: 6) {
                    ForEach(ScreenModifier.on(live.resolvedShortcutPlatform)) { ScreenModifierKey(live: live, modifier: $0) }
                }
                ScreenLaptopKeyboard(live: live, metrics: ScreenLaptopMetrics(size: CGSize(width: 520, height: 330)))
            }
            .padding(12)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .background(Color(uiColor: .systemBackground))
        }
    }

    private func shot(_ live: ScreenLiveModel, _ name: String) throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let size = CGSize(width: 560, height: 480)
        let host = UIHostingController(rootView: Keys(live: live))
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(origin: .zero, size: size)
        window.overrideUserInterfaceStyle = .dark
        window.rootViewController = host
        window.makeKeyAndVisible()
        window.layoutIfNeeded()
        RunLoop.main.run(until: Date().addingTimeInterval(0.6))
        let image = UIGraphicsImageRenderer(size: size).image { _ in
            window.drawHierarchy(in: window.bounds, afterScreenUpdates: true)
        }
        let a = XCTAttachment(image: image)
        a.name = name
        a.lifetime = .keepAlways
        add(a)
        window.isHidden = true
    }

    func testLinuxHasSuperAndTradingPlacesLetsGo() throws {
        let live = ScreenLiveModel(app: AppModel())
        let before = live.shortcutPreset
        defer { live.setShortcutPreset(before) }
        live.setShortcutPreset(.linux)
        XCTAssertEqual(ScreenModifier.main(live.resolvedShortcutPlatform), .sup)
        try shot(live, "super-off")
        live.modifiers.tap(.sup)
        XCTAssertEqual(live.modifiers.held, [.sup])
        try shot(live, "super-held")
        live.modifiers.tap(.sup)
        try shot(live, "super-locked")
        // The other keys come back: nothing stays held out of sight.
        live.setShortcutPreset(.mac)
        XCTAssertTrue(live.modifiers.held.isEmpty)
        try shot(live, "super-mac")
    }
}
