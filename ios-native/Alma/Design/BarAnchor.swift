import SwiftUI
import UIKit

/// Hangs a popover from the bar button that is in the bar now.
///
/// SwiftUI presents a toolbar button's popover from the button's
/// `UIBarButtonItem`, and UIKit reads that item's place once, as the popover
/// comes up. When the bar's buttons were made again and the popover is still
/// given the item from before, the item has no place in the window: the
/// popover opens in the window's top left corner, far from its button (an
/// iPhone Duo's Apps menu, 2026-12-26).
///
/// Put it in the popover's content. `button` is the button's
/// `accessibilityIdentifier`, which SwiftUI hands on to its bar item.
struct BarAnchor: UIViewControllerRepresentable {
    let button: String

    func makeUIViewController(context: Context) -> Anchor { Anchor(button: button) }
    func updateUIViewController(_ anchor: Anchor, context: Context) {}

    final class Anchor: UIViewController {
        private let button: String

        init(button: String) {
            self.button = button
            super.init(nibName: nil, bundle: nil)
        }
        required init?(coder: NSCoder) { fatalError() }

        override func viewDidLoad() {
            super.viewDidLoad()
            view.isUserInteractionEnabled = false
        }

        // Before the popover is placed, and once more as it comes on screen.
        override func didMove(toParent parent: UIViewController?) {
            super.didMove(toParent: parent)
            if parent != nil { hang() }
        }

        override func viewWillAppear(_ animated: Bool) {
            super.viewWillAppear(animated)
            hang()
        }

        private func hang() {
            var shown: UIViewController = self
            while let up = shown.parent { shown = up }
            guard let popover = shown.popoverPresentationController, let from = popover.barButtonItem,
                  let window = popover.presentingViewController.viewIfLoaded?.window else { return }
            let items = Self.barItems(in: window)
            guard !items.contains(where: { $0 === from }),
                  let now = items.first(where: { $0.accessibilityIdentifier == button }) else { return }
            popover.barButtonItem = now
        }

        /// The trailing buttons of the bars on show.
        static func barItems(in view: UIView) -> [UIBarButtonItem] {
            if view.isHidden { return [] }
            if let bar = view as? UINavigationBar { return bar.topItem?.trailingItemGroups.flatMap(\.barButtonItems) ?? [] }
            return view.subviews.flatMap(barItems)
        }
    }
}
