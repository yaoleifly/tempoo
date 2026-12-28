import SwiftUI
import UIKit
import UIKit.UIGestureRecognizerSubclass
import XCTest
@testable import Alma

/// Two fingers on the Mac screen in touch mode: sliding side by side they
/// scroll the page, zoomed in or not, and coming apart they zoom. What they
/// do is decided once (X: @sun76790508).
@MainActor
final class TwoFingerScrollTests: XCTestCase {
    private final class Slide: UIPanGestureRecognizer {
        var t = CGPoint.zero, v = CGPoint.zero, at = CGPoint.zero, st = State.possible
        override var state: State { get { st } set { st = newValue } }
        override func translation(in view: UIView?) -> CGPoint { t }
        override func velocity(in view: UIView?) -> CGPoint { v }
        override func location(in view: UIView?) -> CGPoint { at }
    }

    private final class Pinch: UIPinchGestureRecognizer {
        var s: CGFloat = 1, at = CGPoint.zero, st = State.possible
        override var state: State { get { st } set { st = newValue } }
        override var scale: CGFloat { get { s } set { s = newValue } }
        override func location(in view: UIView?) -> CGPoint { at }
    }

    private final class Box {
        var zoom = PageZoom()
        var scrolls: [(at: CGPoint, by: CGVector)] = []
        var others = 0
    }

    private let view = UIView(frame: CGRect(x: 0, y: 0, width: 200, height: 100))

    /// A 200×100 box showing a 1000×500 page, so a page point is 5× a box point.
    private func surface(zoom: PageZoom) -> (PageTouchSurface.Coordinator, Box, Slide, Pinch) {
        let box = Box()
        box.zoom = zoom
        let c = PageTouchSurface.Coordinator()
        c.size = CGSize(width: 200, height: 100)
        c.viewport = c.size
        c.pageSize = CGSize(width: 1000, height: 500)
        c.perAxis = true
        c.zoom = Binding(get: { box.zoom }, set: { box.zoom = $0 })
        c.onEvent = { e in
            if case .scroll(let at, let by) = e { box.scrolls.append((at, by)) } else { box.others += 1 }
        }
        let slide = Slide(), pinch = Pinch()
        view.addGestureRecognizer(slide)
        view.addGestureRecognizer(pinch)
        return (c, box, slide, pinch)
    }

    private func slide(_ c: PageTouchSurface.Coordinator, _ g: Slide, _ s: UIGestureRecognizer.State, y: CGFloat) {
        g.t = CGPoint(x: 0, y: y)
        g.at = CGPoint(x: 100, y: 50 + y)
        g.state = s
        c.twoPan(g)
    }

    private func pinch(_ c: PageTouchSurface.Coordinator, _ g: Pinch, _ s: UIGestureRecognizer.State, _ scale: CGFloat, at: CGPoint = CGPoint(x: 100, y: 50)) {
        g.s = scale
        g.at = at
        g.state = s
        c.pinch(g)
    }

    func testTwoFingersScrollTheZoomedInPageWithoutMovingThePicture() {
        // Twice as large, in the middle: one finger has room every way.
        let start = PageZoom(scale: 2, offset: CGSize(width: -100, height: -50))
        let (c, box, two, spread) = surface(zoom: start)
        pinch(c, spread, .began, 1)
        slide(c, two, .began, y: 0)
        slide(c, two, .changed, y: -6) // not yet clear what this is
        XCTAssertTrue(box.scrolls.isEmpty)
        slide(c, two, .changed, y: -20)
        pinch(c, spread, .changed, 1.05, at: CGPoint(x: 100, y: 30))
        slide(c, two, .changed, y: -30)
        XCTAssertEqual(box.zoom.offset, start.offset, "the picture stays")
        XCTAssertEqual(box.zoom.scale, 2)
        // Fingers up by 14 and 10 box points: the page scrolls down by as
        // much of itself, 5 page points a box point, half that at 2×.
        XCTAssertEqual(box.scrolls.map { $0.by.dy }, [35, 25])
        XCTAssertEqual(box.scrolls.last?.by.dx, 0)
        // Under the fingers: box (100, 20) shows page (500, 175) at this zoom.
        XCTAssertEqual(box.scrolls.last?.at.x ?? 0, 500, accuracy: 1)
        XCTAssertEqual(box.scrolls.last?.at.y ?? 0, 175, accuracy: 1)
        // Fingers spreading a little more now don't turn it into a zoom.
        pinch(c, spread, .changed, 1.3)
        XCTAssertEqual(box.zoom.scale, 2)
        slide(c, two, .ended, y: -30)
        pinch(c, spread, .ended, 1.3)
        XCTAssertEqual(box.zoom.scale, 2)
        XCTAssertEqual(box.others, 0)
    }

    func testTwoFingersScrollAtItsOwnSize() {
        let (c, box, two, _) = surface(zoom: PageZoom())
        slide(c, two, .began, y: 0)
        slide(c, two, .changed, y: 12)
        slide(c, two, .changed, y: 22)
        slide(c, two, .ended, y: 22)
        XCTAssertEqual(box.scrolls.map { $0.by.dy }, [-60, -50])
        XCTAssertEqual(box.zoom.scale, 1)
    }

    func testSpreadingFingersZoomAndDoNotScroll() {
        let (c, box, two, spread) = surface(zoom: PageZoom())
        pinch(c, spread, .began, 1)
        slide(c, two, .began, y: 0)
        pinch(c, spread, .changed, 1.1)
        pinch(c, spread, .changed, 2.2)
        slide(c, two, .changed, y: 14) // their middle drifts as they spread
        XCTAssertEqual(box.zoom.scale, 2, accuracy: 0.01, "from where the zoom was decided")
        XCTAssertTrue(box.scrolls.isEmpty)
        slide(c, two, .ended, y: 14)
        pinch(c, spread, .ended, 2.2)
        XCTAssertEqual(box.zoom.scale, 2, accuracy: 0.01)
        // The next two fingers decide anew.
        slide(c, two, .began, y: 0)
        slide(c, two, .changed, y: -20)
        XCTAssertEqual(box.scrolls.count, 1)
    }
}
