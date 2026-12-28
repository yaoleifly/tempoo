import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// Today's page is a lazy stack of single rows (postmortem/703): a week of
/// runs costs what the screen shows.
@MainActor
final class TodayPageTests: XCTestCase {
    private func run(_ i: Int, status: String = "done") -> PersonalTodayRow {
        PersonalTodayRow(.object([
            "id": .string("r\(i)"), "kind": .string("routine"), "title": .string("Run \(i)"), "status": .string(status),
            "summary": .string("What came of run \(i)"),
            "at": .string(Date(timeIntervalSince1970: 1_800_000_000 - Double(i) * 3600).ISO8601Format()),
        ]))!
    }

    private func page(waiting: Int = 5, items: Int = 74, quiet: Int = 204) -> PersonalToday {
        var p = PersonalToday()
        p.items = (0..<items).map { run($0) }
        // Waiting ones are the day's too, under the same ids.
        p.attention = (0..<waiting).map { run($0, status: "failed") }
        p.quiet = (1000..<1000 + quiet).map { run($0) }
        return p
    }

    private func rows(_ lines: [TodayLine]) -> Int {
        lines.filter { if case .row = $0.kind { true } else { false } }.count
    }

    func testEveryRunIsALineAndEveryCardIsClosed() {
        for span in TodaySpan.allCases {
            let shut = TodayLine.lines(page(), span: span, quietOpen: false)
            XCTAssertEqual(rows(shut), 79)
            XCTAssertEqual(shut.last?.kind, .quiet(count: 204))
            XCTAssertEqual(shut.last?.last, true)
            let open = TodayLine.lines(page(), span: span, quietOpen: true)
            XCTAssertEqual(rows(open), 283)
            for lines in [shut, open] {
                XCTAssertEqual(Set(lines.map(\.id)).count, lines.count, "two lines share an id")
                // A card opens after a header or at the quiet line, and what
                // follows its end is a new section.
                var inCard = false
                for l in lines {
                    if case .header = l.kind { XCTAssertFalse(inCard); continue }
                    XCTAssertEqual(l.first, !inCard, l.id)
                    inCard = !l.last
                }
                XCTAssertFalse(inCard)
            }
        }
        XCTAssertEqual(TodayLine.lines(PersonalToday(), span: .today, quietOpen: false).map(\.kind), [.empty(.today)])
    }

    func testAWeekOfRunsMakesOnlyTheRowsNearTheScreen() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let app = AppModel(), model = PersonalTodayModel()
        model.devSeed(page())
        let from = BodyStats.todayRows
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: TodayView(model: model) { _ in }.environment(app))
        window.makeKeyAndVisible()
        window.layoutIfNeeded()
        defer { window.isHidden = true; window.rootViewController = nil }
        RunLoop.main.run(until: Date().addingTimeInterval(0.5))
        let made = BodyStats.todayRows - from
        print("TODAYROWS made \(made)")
        XCTAssertGreaterThan(made, 5, "the page isn't on screen")
        XCTAssertLessThan(made, 45, "the page made its rows far from the screen")
    }
}
