import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// Past its line cap the composer must scroll: text beyond the cap was cut
/// off with no way to reach it.
@MainActor
final class AgentComposerFieldTests: XCTestCase {
    private final class Box: ObservableObject { @Published var text = "" }

    private struct Host: View {
        @ObservedObject var box: Box
        var maxHeight: CGFloat? = nil
        var paneID: String? = nil
        var body: some View {
            VStack {
                Spacer()
                AgentComposerField(text: $box.text, placeholder: "Message", paneID: paneID, onPasteImages: { _ in })
                    .frame(maxHeight: maxHeight)
                    .padding(.horizontal, 14)
            }
        }
    }

    private func longText(_ lines: Int) -> String {
        (1...lines).map { "line \($0) some words to fill the width of the field" }.joined(separator: "\n")
    }

    private func check(_ view: PastingTextView, _ label: String) {
        print("COMPOSER \(label) scroll=\(view.isScrollEnabled) bounds=\(view.bounds.height) content=\(view.contentSize.height)")
        XCTAssertTrue(view.isScrollEnabled, "\(label): scrolling stays off past the cap")
        XCTAssertGreaterThan(view.contentSize.height, view.bounds.height + 20, "\(label): nothing to scroll to")
        // The end of the text can be reached.
        view.setContentOffset(CGPoint(x: 0, y: view.contentSize.height - view.bounds.height), animated: false)
        spin(0.1)
        XCTAssertGreaterThan(view.contentOffset.y, 20, "\(label): could not scroll down")
    }

    private func mount(maxHeight: CGFloat? = nil, paneID: String? = nil) throws -> (UIWindow, Box, PastingTextView) {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let window = UIWindow(windowScene: scene)
        let box = Box()
        window.rootViewController = UIHostingController(rootView: Host(box: box, maxHeight: maxHeight, paneID: paneID))
        window.makeKeyAndVisible()
        spin(0.3)
        let view = try XCTUnwrap(find(in: window))
        return (window, box, view)
    }

    func testTheDraftArrivesAfterTheFieldTakesTheKeyboard() throws {
        let text = "Review {{file}} today"
        let pane = UUID().uuidString
        ComposerFocus.give(pane, blank: FieldSelection(blankOf: text, in: text))
        let (window, box, view) = try mount(paneID: pane)
        defer { window.isHidden = true }
        XCTAssertTrue(view.isFirstResponder)
        XCTAssertEqual(view.text, "")
        box.text = text
        for _ in 0..<100 where view.text != text { spin(0.02) }
        view.insertText("a.swift")
        XCTAssertEqual(view.text, "Review a.swift today")
    }

    func testTypingPastTheCapScrolls() throws {
        let (window, _, view) = try mount()
        defer { window.isHidden = true }
        view.becomeFirstResponder()
        for line in longText(20).components(separatedBy: "\n") {
            view.insertText(line + "\n")
            spin(0.05)
        }
        spin(0.4)
        check(view, "typed")
    }

    func testPastingPastTheCapScrolls() throws {
        let (window, _, view) = try mount()
        defer { window.isHidden = true }
        view.becomeFirstResponder()
        view.insertText(longText(30))
        spin(0.4)
        check(view, "pasted")
    }

    func testTextSetFromOutsideScrolls() throws {
        let (window, box, view) = try mount()
        defer { window.isHidden = true }
        box.text = longText(30)
        spin(0.4)
        check(view, "set")
    }

    /// Less room than the cap (a keyboard up on a short screen): the text
    /// under the field's lower edge must still be reachable.
    func testSqueezedBelowTheCapScrolls() throws {
        let (window, box, view) = try mount(maxHeight: 60)
        defer { window.isHidden = true }
        box.text = longText(5)
        spin(0.4)
        check(view, "squeezed")
    }

    /// Cleared back to a line, it stops scrolling and shows from the top.
    func testShortAgainStopsScrolling() throws {
        let (window, box, view) = try mount()
        defer { window.isHidden = true }
        box.text = longText(30)
        spin(0.4)
        view.setContentOffset(CGPoint(x: 0, y: 200), animated: false)
        box.text = "short"
        spin(0.4)
        print("COMPOSER short scroll=\(view.isScrollEnabled) bounds=\(view.bounds.height) offset=\(view.contentOffset.y)")
        XCTAssertFalse(view.isScrollEnabled)
        XCTAssertEqual(view.contentOffset.y, 0, accuracy: 0.5)
    }

    private func find(in view: UIView) -> PastingTextView? {
        if let v = view as? PastingTextView { return v }
        for sub in view.subviews { if let v = find(in: sub) { return v } }
        return nil
    }

    private func spin(_ seconds: TimeInterval) {
        RunLoop.main.run(until: Date().addingTimeInterval(seconds))
    }
}
