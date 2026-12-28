import SwiftUI
import UIKit

/// A new chat's page (WorktreeCreatingView) giving its place to the agent's
/// own once the agent runs. The two are one conversation to the reader: the
/// first message, the composer and the keyboard stand where they stood, and
/// only what differs (the steps, the title) goes from one to the other.
@MainActor
final class ChatHandOver {
    /// On the page that leaves.
    weak var mark: UIView?

    nonisolated init() {}

    static let fade: TimeInterval = 0.22

    /// Called in the turn the stack swaps the two pages, before it does.
    func begin(to paneID: String, draft: String, blank: FieldSelection?) {
        guard let stack = mark?.navigationStack else { return }
        // The stack swaps the pages at once. Drawn from one to the other,
        // what both have in the same place doesn't change at all.
        let move = CATransition()
        move.type = .fade
        move.duration = Self.fade
        move.timingFunction = CAMediaTimingFunction(controlPoints: 0.23, 1, 0.32, 1)
        stack.layer.add(move, forKey: kCATransition)
        if let field = TextComposition.firstResponder as? PastingTextView, field.isDescendant(of: stack) {
            // The saved text drops outer whitespace and may start with attachment paths.
            let selected = blank.flatMap { request -> FieldSelection? in
                guard field.text == request.text, field.selectedRange == request.range else { return nil }
                return FieldSelection(blankOf: request.text, in: draft)
            }
            ComposerFocus.give(paneID, blank: selected)
        }
    }
}

/// The keyboard, handed from one page's composer to another's. The one that
/// takes it does so as it comes on screen, before the first is gone: asked
/// for any later, the keyboard goes down and comes back up.
@MainActor
struct ComposerFocus {
    private static var given: ComposerFocus?
    private let pane: String
    private let at = Date()
    let blank: FieldSelection?

    static func give(_ paneID: String, blank: FieldSelection?) {
        given = ComposerFocus(pane: paneID, blank: blank)
    }

    static func take(_ paneID: String) -> ComposerFocus? {
        guard let g = given, g.pane == paneID else { return nil }
        given = nil
        return Date().timeIntervalSince(g.at) < 2 ? g : nil
    }
}

private extension UIView {
    /// The view of the navigation stack this one is in.
    var navigationStack: UIView? {
        sequence(first: self as UIResponder, next: \.next).lazy.compactMap { $0 as? UINavigationController }.first?.view
    }
}
