import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// Folded, an iPhone Duo's page is pushed over the list. What is on top has to
/// be what the chat list says is open, however quickly one follows the other.
@MainActor
final class DuoOpenAfterBackTests: XCTestCase {
    private var window: UIWindow?
    private var duo: DuoHomeController!
    /// How often the page said it was closed by the system.
    private var pops = 0

    private func settle(_ s: Double) { RunLoop.main.run(until: Date().addingTimeInterval(s)) }

    private func shown() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        duo = DuoHomeController(list: AnyView(Color.red), detail: AnyView(Color.blue))
        duo.onPop = { [weak self] in
            // As ThreadsView does: the path is emptied, and the page redrawn.
            self?.pops += 1
            self?.duo.draw(AnyView(Color.green), open: false)
            self?.duo.update(open: false)
        }
        let w = UIWindow(windowScene: scene)
        w.traitOverrides.horizontalSizeClass = .compact
        w.rootViewController = duo
        w.makeKeyAndVisible()
        w.layoutIfNeeded()
        window = w
        settle(0.3)
    }

    override func tearDown() async throws {
        window?.isHidden = true
        window?.rootViewController = nil
        window = nil
        duo = nil
    }

    /// The page is what a finger would reach in the middle of the screen.
    private var pageOnTop: Bool {
        guard let w = window, let hit = w.hitTest(CGPoint(x: w.bounds.midX, y: w.bounds.midY), with: nil) else { return false }
        return hit.isDescendant(of: duo.detailHost.view)
    }

    private static let waits: [Double] = [0, 0.02, 0.05, 0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.8]

    private func check(_ name: String, waits: [Double] = DuoOpenAfterBackTests.waits, pops wanted: Int = 0, _ steps: (Double) -> Void) throws {
        var stuck: [String] = []
        for wait in waits {
            try shown()
            pops = 0
            duo.update(open: true)
            settle(1)
            XCTAssertTrue(pageOnTop, "\(name): opens at all")
            steps(wait)
            settle(1.2)
            XCTAssertEqual(pops, wanted, "\(name), \(wait)s: times the page was closed by the system")
            if !pageOnTop {
                duo.update(open: true)
                settle(1)
                stuck.append("\(wait)s\(pageOnTop ? "" : " for good")")
            }
            window?.isHidden = true
            window?.rootViewController = nil
        }
        print("DUOOPEN \(name): stuck \(stuck)")
        XCTAssertTrue(stuck.isEmpty, "\(name): the list stayed on top after \(stuck)")
    }

    /// The back button, then a row while the page still slides away.
    func testARowRightAfterBack() throws {
        try check("back, row") { wait in
            self.duo.closePage { self.duo.update(open: false) }
            self.settle(wait)
            self.duo.update(open: true)
        }
    }

    /// The same, closed from the list's side.
    func testARowRightAfterClosing() throws {
        try check("closed, row") { wait in
            self.duo.update(open: false)
            self.settle(wait)
            self.duo.update(open: true)
        }
    }

    /// The list redraws while the page slides away (an agent at work does so
    /// all the time) and still says the page is open. Then a row.
    func testARedrawDuringBack() throws {
        try check("back, redraw, row") { wait in
            self.duo.closePage { self.duo.update(open: false) }
            self.settle(wait)
            self.duo.update(open: true)
            self.settle(1)
            self.duo.update(open: false)
            self.settle(1)
            self.duo.update(open: true)
        }
    }

    /// Popped by the system: what a tap on the tab already on show does.
    func testAPopFromElsewhere() throws {
        try check("popped, row", pops: 1) { wait in
            let nav = self.duo.listHost.navigationController
            nav?.popToViewController(self.duo.listHost, animated: true)
            // It begins with the next layout pass.
            self.settle(max(wait, 0.05))
            self.duo.update(open: true)
        }
    }

    /// The page under the list with nobody told, however it came to that:
    /// the row still brings it up, and picking it twice is no harm.
    func testARowOverAnOpenPage() throws {
        try check("unheard, row", waits: [0, 0.05, 0.3, 0.6]) { wait in
            let nav = self.duo.listHost.navigationController
            nav?.popToViewController(self.duo.listHost, animated: false)
            self.settle(0.5)
            XCTAssertFalse(self.pageOnTop, "the list is on top")
            self.duo.bringPage()
            self.settle(wait)
            self.duo.bringPage()
        }
        XCTAssertEqual(duo.listHost.navigationController?.viewControllers.count, 2)
    }

    /// A page the system slides away keeps its picture until it is gone.
    func testThePageKeepsItsPictureOnItsWayOut() throws {
        func colour() -> String { String(describing: duo.detailHost.rootView) }
        try shown()
        duo.update(open: true)
        settle(1)
        let blue = colour()
        duo.listHost.navigationController?.popToViewController(duo.listHost, animated: true)
        settle(0.15)
        XCTAssertEqual(pops, 1)
        XCTAssertEqual(colour(), blue, "emptied while still in view")
        settle(1)
        XCTAssertNotEqual(colour(), blue, "never let go of")
        // A row picked meanwhile is drawn at once.
        duo.draw(AnyView(Color.blue), open: true)
        duo.update(open: true)
        settle(1)
        duo.listHost.navigationController?.popToViewController(duo.listHost, animated: true)
        settle(0.15)
        duo.draw(AnyView(Color.orange), open: true)
        duo.update(open: true)
        XCTAssertNotEqual(colour(), blue, "the picked chat waited")
        settle(1.2)
        XCTAssertTrue(pageOnTop)
    }

    /// Asked for while the page is off the screen (another tab, a full-screen
    /// page over it).
    func testAskedForOffScreen() throws {
        try check("off screen, row") { wait in
            self.duo.update(open: false)
            self.settle(0.8)
            let over = UIViewController()
            over.modalPresentationStyle = .fullScreen
            self.duo.present(over, animated: false)
            self.settle(0.3)
            self.duo.update(open: true)
            self.settle(wait)
            over.dismiss(animated: false)
        }
    }

    private static let wideOpen = CGSize(width: 951, height: 669), upright = CGSize(width: 669, height: 951)

    private func shut() { size(.compact, window!.windowScene!.coordinateSpace.bounds.size) }
    private func size(_ c: UIUserInterfaceSizeClass, _ s: CGSize) {
        window?.traitOverrides.horizontalSizeClass = c
        window?.frame = CGRect(origin: .zero, size: s)
    }

    /// Opened out and shut again, however fast and by whatever posture: the
    /// chat that was open is what the outer display shows.
    func testFoldingWide() throws { try folding(0..<3) }
    func testFoldingInSteps() throws { try folding(3..<5) }
    func testFoldingTheBook() throws { try folding(5..<8) }

    private func folding(_ which: Range<Int>) throws {
        setenv("ALMA_DEV_NO_FIT", "1", 1)
        defer { unsetenv("ALMA_DEV_NO_FIT") }
        let ways: [(String, (Double) -> Void)] = [
            ("wide", { t in self.size(.regular, Self.wideOpen); self.settle(t); self.shut() }),
            ("upright", { t in self.size(.regular, Self.upright); self.settle(t); self.shut() }),
            ("wide laid out", { t in self.size(.regular, Self.wideOpen); self.window?.layoutIfNeeded(); self.settle(t); self.shut(); self.window?.layoutIfNeeded() }),
            ("wide, size after class", { t in
                self.window?.traitOverrides.horizontalSizeClass = .regular
                self.settle(t)
                self.window?.frame.size = Self.wideOpen
                self.settle(t)
                self.window?.traitOverrides.horizontalSizeClass = .compact
                self.settle(t)
                self.shut()
            }),
            ("wide, class after size", { t in
                self.window?.frame.size = Self.wideOpen
                self.settle(t)
                self.window?.traitOverrides.horizontalSizeClass = .regular
                self.settle(t)
                self.window?.frame.size = self.window!.windowScene!.coordinateSpace.bounds.size
                self.settle(t)
                self.window?.traitOverrides.horizontalSizeClass = .compact
            }),
            ("book, shut, hinge", { t in
                self.size(.regular, Self.wideOpen)
                self.settle(0.6)
                self.duo.hinge(book: true)
                self.settle(t)
                self.shut()
                self.settle(t)
                self.duo.hinge(book: false)
            }),
            ("book, hinge, shut", { t in
                self.size(.regular, Self.wideOpen)
                self.settle(0.6)
                self.duo.hinge(book: true)
                self.settle(t)
                self.duo.hinge(book: false)
                self.settle(t)
                self.shut()
            }),
            ("hinge first, book, shut", { t in
                self.duo.hinge(book: true)
                self.settle(t)
                self.size(.regular, Self.wideOpen)
                self.settle(t)
                self.shut()
                self.settle(t)
                self.duo.hinge(book: false)
            }),
        ]
        for (name, way) in ways[which] {
            try check("fold \(name)", waits: [0, 0.05, 0.2, 0.6], way)
        }
    }

    /// Opened from the list while the phone is opened out, then shut.
    func testOpenedInTheBookThenShut() throws {
        setenv("ALMA_DEV_NO_FIT", "1", 1)
        defer { unsetenv("ALMA_DEV_NO_FIT") }
        for book in [true, false] {
            try check("picked in \(book ? "book" : "wide"), shut", waits: [0, 0.05, 0.2, 0.6]) { t in
                self.duo.update(open: false)
                self.settle(0.6)
                self.size(.regular, Self.wideOpen)
                self.settle(0.6)
                if book { self.duo.hinge(book: true) }
                self.settle(t)
                self.duo.update(open: true)
                self.settle(t)
                self.shut()
                self.settle(t)
                self.duo.hinge(book: false)
            }
        }
    }
}
