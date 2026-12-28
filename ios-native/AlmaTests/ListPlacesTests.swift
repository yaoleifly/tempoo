import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// The chat list's layouts share one list, each with its own place in it. A
/// switch draws the rows at the new place only: it used to draw a screenful
/// where the old layout had been first, then move (postmortem/611).
@MainActor
final class ListPlacesTests: XCTestCase {
    @Observable
    final class Rows {
        var layout = "a"
        /// The rows drawn since it was last emptied.
        @ObservationIgnored var drawn: Set<String> = []
        var count: Int { layout == "a" ? 600 : 400 }
    }

    private struct Row: View {
        let id: String
        let rows: Rows
        var body: some View {
            let _ = rows.drawn.insert(id)
            Text(id).frame(maxWidth: .infinity, minHeight: 41, alignment: .leading)
        }
    }

    private struct Page: View {
        let rows: Rows
        var body: some View {
            List {
                Section { Color.clear.frame(height: 260).listRowInsets(EdgeInsets()) }
                // Rows of its own in each layout: a row both had would be kept and brought up to date where it stands.
                Section { ForEach((0..<rows.count).map { "\(rows.layout)\($0)" }, id: \.self) { Row(id: $0, rows: rows) } }
            }
            .listStyle(.plain)
            .environment(\.defaultMinListRowHeight, 0)
        }
    }

    private func settle(_ s: Double) { RunLoop.main.run(until: Date().addingTimeInterval(s)) }

    private func list(in view: UIView) -> UICollectionView? {
        (view as? UICollectionView) ?? view.subviews.lazy.compactMap { self.list(in: $0) }.first
    }

    private func numbers(_ rows: Rows) -> [Int] { rows.drawn.filter { $0.hasPrefix(rows.layout) }.compactMap { Int($0.dropFirst()) }.sorted() }

    private func go(_ to: String, _ rows: Rows, _ places: ListPlaces, _ cv: UICollectionView) {
        places.leave(rows.layout, cv)
        rows.drawn = []
        rows.layout = to
        places.enter(to, cv)
        settle(0.5)
    }

    func testASwitchDrawsTheRowsWhereItLands() throws {
        guard #available(iOS 18.0, *) else { throw XCTSkip("placed after the drawing before iOS 18") }
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let rows = Rows(), places = ListPlaces()
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: Page(rows: rows))
        window.makeKeyAndVisible()
        defer { window.isHidden = true; window.rootViewController = nil }
        settle(0.5)
        let cv = try XCTUnwrap(list(in: window))

        cv.contentOffset.y = 6000
        settle(0.3)
        let read = try XCTUnwrap(cv.indexPathsForVisibleItems.min())
        XCTAssertGreaterThan(read.item, 80)
        let at = try XCTUnwrap(cv.cellForItem(at: read)).frame.minY - cv.contentOffset.y

        // Never opened: its own top, under the faces.
        go("b", rows, places, cv)
        XCTAssertEqual(cv.contentOffset.y + cv.adjustedContentInset.top, 260, accuracy: 1)
        XCTAssertEqual(numbers(rows).first, 0)
        XCTAssertLessThan(try XCTUnwrap(numbers(rows).last), 60, "drew where the other layout had been: \(numbers(rows))")

        // Back to the row it was left at.
        go("a", rows, places, cv)
        XCTAssertEqual(cv.indexPathsForVisibleItems.min(), read)
        XCTAssertEqual(try XCTUnwrap(cv.cellForItem(at: read)).frame.minY - cv.contentOffset.y, at, accuracy: 1)
        XCTAssertGreaterThan(try XCTUnwrap(numbers(rows).first), 60, "drew where the other layout had been: \(numbers(rows))")
    }

    func testEachLayoutKeepsItsRowsWorkedOut() {
        let memos = LayoutMemos<Int, String>()
        for _ in 0..<3 {
            for layout in ThreadsLayout.allCases { XCTAssertEqual(memos[layout](1) { layout.rawValue }, layout.rawValue) }
        }
        for layout in ThreadsLayout.allCases {
            XCTAssertEqual(memos[layout].computed, 1)
            // What the rows came from changed: worked out again.
            XCTAssertEqual(memos[layout](2) { "new" }, "new")
            XCTAssertEqual(memos[layout].computed, 2)
        }
    }
}
