import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// A tool's output is laid out only as far as its box shows it, and stands
/// where the Text it was before stood (postmortem/574).
@MainActor
final class ToolOutputTests: XCTestCase {
    private var font: UIFont { TerminalFont.current.uiFont(size: 12) }

    private func view(_ text: String, width: CGFloat = 330) -> OutputView {
        let view = OutputView()
        view.show(text, color: .primary, font: font)
        view.frame = CGRect(x: 0, y: 0, width: width, height: view.height(for: width))
        view.layoutIfNeeded()
        return view
    }

    private func log(_ lines: Int) -> String {
        (0..<lines).map { "--- PASS: TestRowNumber\($0) (0.\($0 % 90)s) wrote Sources/App/File\($0).swift" }.joined(separator: "\n")
    }

    private static let texts = [
        "ok",
        "one\ntwo\n",
        "\n\nafter two empty lines",
        "a line that is a good deal longer than the box is wide and so goes on in the next row, and the one after",
        "/Users/me/projects/a-folder/another-folder/and-one-more-folder/with-a-file-in-it/that-has-a-long-name.swift",
        "中文的一行输出，写得比较长，所以会在这里换到下一行继续显示，后面还有一些字。\nmixed 中文 and English ✅ done",
        "tab\tseparated\tcolumns\nsecond\tline\there",
        "{\"id\":1,\"name\":\"row\",\"values\":[1,2,3,4,5,6,7,8,9],\"nested\":{\"key\":\"value\",\"other\":\"value\"}}",
        "error: listening on http://localhost:3000/ failed (see https://example.com/docs)",
    ]

    func testItIsAsHighAsTheTextWas() {
        for text in Self.texts {
            for width in [250, 311, 345.5, 700] as [CGFloat] {
                let was = UIHostingController(rootView: Text(CodeURL.linked(text, color: .primary)).font(.terminalFace(size: 12))
                    .fixedSize(horizontal: false, vertical: true)).sizeThatFits(in: CGSize(width: width, height: 5000)).height
                XCTAssertEqual(view(text, width: width).height(for: width), min(260, was), accuracy: 0.5, "\(text.prefix(20)) at \(width)")
            }
        }
    }

    func testALongOneIsTheBoxAndOnlyItsTopIsLaidOut() throws {
        let long = view(log(400))
        XCTAssertEqual(long.bounds.height, 260)
        let manager = try XCTUnwrap(long.textLayoutManager)
        var laid = 0
        manager.enumerateTextLayoutFragments(from: manager.documentRange.location, options: []) {
            if $0.state == .layoutAvailable { laid += 1 }
            return true
        }
        XCTAssertGreaterThan(laid, 5)
        XCTAssertLessThan(laid, 100, "of 400 lines")
    }

    func testItGrowsWithItsText() {
        let box = view("one")
        let small = box.height(for: 330)
        box.show("one\ntwo", color: .primary, font: font)
        XCTAssertGreaterThan(box.height(for: 330), small)
        box.show(log(400), color: .primary, font: font)
        XCTAssertEqual(box.height(for: 330), 260)
    }

    func testOnlyALongOneScrollsAndTheRestLeavesTheDragToThePage() {
        XCTAssertFalse(view(log(8)).isScrollEnabled)
        XCTAssertTrue(view(log(400)).isScrollEnabled)
    }

    /// A chat's row is made again with every word that arrives below it.
    func testWhatWasPickedStaysPicked() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let text = log(60)
        func page(_ text: String) -> some View { ToolOutput(text: text, color: Theme.Text.secondary).frame(width: 330) }
        let host = UIHostingController(rootView: page(text))
        let window = UIWindow(windowScene: scene)
        window.rootViewController = host
        window.isHidden = false
        defer { window.isHidden = true }
        window.layoutIfNeeded()
        func box(_ view: UIView) -> OutputView? { (view as? OutputView) ?? view.subviews.lazy.compactMap(box).first }
        let output = try XCTUnwrap(box(host.view))
        output.selectedRange = NSRange(location: 40, length: 20)
        output.contentOffset.y = 90
        host.rootView = page(text)
        window.layoutIfNeeded()
        XCTAssertEqual(output.selectedRange, NSRange(location: 40, length: 20))
        host.rootView = page(text + "\nand more")
        window.layoutIfNeeded()
        XCTAssertTrue(output.text.hasSuffix("and more"))
        XCTAssertEqual(output.selectedRange, NSRange(location: 40, length: 20))
        XCTAssertEqual(output.contentOffset.y, 90, accuracy: 0.5)
    }

    func testAnAddressIsALinkThePageOpens() throws {
        let box = view("listening on localhost:3000 now\n" + log(30))
        var links: [URL] = []
        box.attributedText.enumerateAttribute(.link, in: NSRange(location: 0, length: box.attributedText.length)) { value, _, _ in
            if let url = value as? URL { links.append(url) }
        }
        XCTAssertEqual(links.map(\.absoluteString), ["http://localhost:3000"])
        XCTAssertTrue(box.isSelectable)
        XCTAssertFalse(box.isEditable)
    }

    func testShortOnesFitHoweverTheyFall() {
        XCTAssertTrue(ToolOutput.short("ok\nfine"))
        XCTAssertTrue(ToolOutput.short(log(2)))
        XCTAssertFalse(ToolOutput.short(log(12)))
        XCTAssertFalse(ToolOutput.short(String(repeating: "\n", count: 9)))
        XCTAssertFalse(ToolOutput.short(String(repeating: "a", count: 401)))
        for text in [String(repeating: "aaaaaaaaaaaaaaaaaaa ", count: 15), String(repeating: "\u{4E2D}", count: 100),
                     "\n\n\n\n\n\n\n\n" + String(repeating: "w", count: 34), String(repeating: "\u{1F600}", count: 76)] {
            XCTAssertTrue(ToolOutput.short(text), "\(text.prefix(20))")
            XCTAssertLessThan(view(text, width: 250).height(for: 250), 260, "\(text.prefix(20))")
        }
    }

    func testTheQuickLookMissesNoAddress() {
        for text in Self.texts + ["PASS: TestA (0.1s)", "http://a.b", "see [::1]:8080.", "10.0.0.2:80", "a:b", "12:30:45", "std::vector<int>", ":", "x:"] where !CodeURL.mayHold(text) {
            XCTAssertFalse(text.contains("://"))
            for word in text.split(whereSeparator: \.isWhitespace) { XCTAssertNil(CodeURL.url(String(word))) }
        }
        XCTAssertFalse(CodeURL.mayHold("--- PASS: TestA wrote std::vector"))
        XCTAssertTrue(CodeURL.mayHold("on localhost:3000"))
    }
}
