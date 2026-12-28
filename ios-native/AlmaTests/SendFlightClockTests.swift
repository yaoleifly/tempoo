import SwiftUI
import XCTest
@testable import Alma

/// The send flight's frame clock (Design/SendFlight.swift): the words move
/// from the first frame, keep to time through the long frames right after
/// a send, and blend onto a bubble found mid-way instead of jumping.
final class SendFlightClockTests: XCTestCase {
    /// Frames of `dt` seconds from 0, each ticked with `found`.
    private func run(_ clock: SendFlightClock, frames: [TimeInterval], held: (Int) -> Bool = { _ in false }, found: (Int) -> Bool) -> [SendFlightClock.Time] {
        var now: TimeInterval = 100
        return frames.enumerated().map { i, dt in
            now += dt
            return clock.tick(now, found: found(i), held: held(i))
        }
    }

    func testSpringIsFastWithoutOvershoot() {
        XCTAssertEqual(SendFlightClock.spring(0, response: 0.34), 0, accuracy: 0.0001)
        XCTAssertEqual(SendFlightClock.spring(0.1, response: 0.34), 0.55, accuracy: 0.03)
        XCTAssertEqual(SendFlightClock.spring(0.25, response: 0.34), 0.94, accuracy: 0.03)
        var last: CGFloat = 0
        for i in 1...200 {
            let p = SendFlightClock.spring(Double(i) * 0.01, response: 0.34)
            XCTAssertGreaterThanOrEqual(p, last)
            XCTAssertLessThanOrEqual(p, 1)
            last = p
        }
    }

    func testLongFramesKeepTimeAndAStallCountsShort() {
        let clock = SendFlightClock()
        // The first tick only starts the clock; two ~90ms frames (the row
        // laying out, the keyboard going down) still move the words on.
        let out = run(clock, frames: [0, 0.09, 0.09], found: { _ in true })
        XCTAssertEqual(out[0].rise, 0, accuracy: 0.0001)
        XCTAssertEqual(out[2].rise, SendFlightClock.spring(0.1, response: 0.34), accuracy: 0.0001,
                       "each long frame counts 50ms at most")
        // A second's stall does not jump them home.
        let after = run(clock, frames: [1], found: { _ in true })
        XCTAssertLessThan(after[0].rise, 0.9)
    }

    func testLandsAfterAboutAThirdOfASecond() {
        let clock = SendFlightClock()
        let out = run(clock, frames: [0] + Array(repeating: 1.0 / 60, count: 60), found: { _ in true })
        let landed = out.firstIndex { $0.landed }
        XCTAssertNotNil(landed)
        XCTAssertLessThan(landed!, 50, "down within ~0.8s at 60fps")
        XCTAssertGreaterThan(landed!, 15, "not before ~0.25s")
    }

    func testBubbleFoundAtTheStartNeedsNoBlend() {
        let clock = SendFlightClock()
        let out = run(clock, frames: [0, 1.0 / 60], found: { _ in true })
        XCTAssertEqual(out[0].joined, 1)
        XCTAssertEqual(out[1].joined, 1)
    }

    func testBubbleFoundMidFlightBlendsIn() {
        let clock = SendFlightClock()
        let frames = [0] + Array(repeating: 1.0 / 60, count: 40)
        let out = run(clock, frames: frames, found: { $0 >= 6 })
        XCTAssertEqual(out[5].joined, 0)
        // Found at frame 6: joined starts at 0 and rises without a jump.
        XCTAssertEqual(out[6].joined, 0, accuracy: 0.0001)
        for i in 7..<out.count {
            XCTAssertGreaterThanOrEqual(out[i].joined, out[i - 1].joined)
            XCTAssertLessThan(out[i].joined - out[i - 1].joined, 0.3)
        }
        XCTAssertEqual(out.last!.joined, 1)
    }

    // MARK: Where the words are

    /// Alma's own conversation on an iPhone 17 Pro, as drawn: the field at
    /// 503 with the keyboard up and 805 with it down, the bubble's words
    /// 57pt above it all the way. The keyboard starts down at `after`.
    private func fall(after: TimeInterval, lines: CGFloat = 1, falls: Bool) -> [(words: CGRect, row: CGRect)] {
        let clock = SendFlightClock()
        let line: CGFloat = 22
        let from = CGRect(x: 60, y: 525 - line * lines, width: 280, height: line * lines)
        var out: [(CGRect, CGRect)] = []
        for i in 0..<90 {
            let t = Double(i) / 60
            let foot = 525 + 302 * SendFlightClock.spring(max(0, t - after), response: 0.37)
            let field = CGRect(x: 60, y: foot - line, width: 280, height: line)
            let row = CGRect(x: 200, y: foot - line - 35 - line * lines, width: 170, height: line * lines)
            let time = clock.tick(100 + t, found: i >= 3, held: falls && foot < 526)
            out.append((SendFlightPath.box(time, from: from, field: field, row: i >= 3 ? row : nil, falls: falls), row))
            if time.landed { break }
        }
        return out
    }

    /// They used to stop at the height the field was sent from and wait
    /// there, 280pt over a bubble that had gone down with the keyboard.
    func testLandsOnTheBubbleOnceTheKeyboardIsAway() {
        for lines: CGFloat in [1, 2, 5] {
            for falls in [true, false] {
                let end = fall(after: 0.08, lines: lines, falls: falls).last!
                XCTAssertEqual(end.words.minX, end.row.minX, accuracy: 0.5)
                XCTAssertEqual(end.words.minY, end.row.minY, accuracy: 0.5, "\(lines) lines, falls \(falls)")
                XCTAssertGreaterThan(end.words.minY, 600, "the page has fallen by then")
            }
        }
    }

    func testNeverRisesOnlyToComeDownAgain() {
        for after in [0.05, 0.08, 0.15] {
            let way = fall(after: after, falls: true).map(\.words.minY)
            for i in 1..<way.count {
                XCTAssertGreaterThanOrEqual(way[i], way[i - 1] - 0.5, "frame \(i), keyboard after \(after)s")
            }
        }
    }

    func testHeldWordsStillGoAcrossAndNeverWaitLong() {
        let clock = SendFlightClock()
        let out = run(clock, frames: [0] + Array(repeating: 1.0 / 60, count: 60), held: { _ in true }, found: { _ in true })
        XCTAssertGreaterThan(out[6].across, 0.4)
        XCTAssertEqual(out[6].rise, 0)
        // The keyboard never went: they rise all the same.
        XCTAssertGreaterThan(out[20].rise, 0)
        XCTAssertLessThan(out.firstIndex { $0.landed } ?? .max, 60)
    }

    func testARowStillUnderTheKeyboardIsNotFollowedThere() {
        let field = CGRect(x: 60, y: 503, width: 280, height: 22)
        let done = SendFlightClock.Time(across: 1, rise: 1, joined: 1)
        let box = SendFlightPath.box(done, from: field, field: field, row: CGRect(x: 200, y: 700, width: 170, height: 22), falls: false)
        XCTAssertLessThan(box.maxY, field.minY)
    }

    /// The page takes the bubble to its top while the field falls: up from
    /// the first frame on.
    func testABubbleAtTheTopIsNeverReachedByDippingFirst() {
        let clock = SendFlightClock()
        let from = CGRect(x: 36, y: 461, width: 280, height: 22)
        var last = from.minY
        for i in 0..<60 {
            let k = SendFlightClock.spring(max(0, Double(i) / 60 - 0.05), response: 0.37)
            let field = from.offsetBy(dx: 0, dy: 302 * k)
            let row = CGRect(x: 278, y: 23 + 119 * k, width: 90, height: 22)
            XCTAssertFalse(SendFlightPath.together(field: field, row: row))
            let time = clock.tick(100 + Double(i) / 60, found: true)
            let y = SendFlightPath.box(time, from: from, field: field, row: row, falls: false).minY
            XCTAssertLessThanOrEqual(y, last + 0.5, "frame \(i)")
            last = y
        }
        XCTAssertEqual(last, 142, accuracy: 0.5)
    }

    /// A two-line draft clears from its foot up before the field falls.
    func testAClearingDraftDoesNotLiftTheWords() {
        let from = CGRect(x: 84, y: 481, width: 280, height: 44)
        let field = CGRect(x: 84, y: 465, width: 280, height: 22)
        let row = CGRect(x: 91, y: 379, width: 260, height: 44)
        let time = SendFlightClock().tick(100, found: true, held: true)
        XCTAssertEqual(SendFlightPath.box(time, from: from, field: field, row: row, falls: true).minY, 481, accuracy: 0.5)
    }

    func testTogetherOnlyRightAboveTheField() {
        let field = CGRect(x: 60, y: 503, width: 280, height: 22)
        XCTAssertTrue(SendFlightPath.together(field: field, row: CGRect(x: 200, y: 446, width: 170, height: 22)))
        XCTAssertTrue(SendFlightPath.together(field: field, row: nil))
        XCTAssertFalse(SendFlightPath.together(field: field, row: CGRect(x: 200, y: 200, width: 170, height: 22)))
    }

    // MARK: A bubble in smaller type

    /// A bot chat's words are set at 14, the composer's at 17: they leave at
    /// the field's size and arrive at the bubble's (postmortem 622).
    func testWordsShrinkIntoASmallerBubble() {
        XCTAssertEqual(SendFlightBubble.scale(takeoff: 17 / 14, rise: 0) * 14, 17, accuracy: 0.0001)
        XCTAssertEqual(SendFlightBubble.scale(takeoff: 17 / 14, rise: 1), 1, accuracy: 0.0001)
        let chat = SendFlightBubble(inset: CGSize(width: 15, height: 10), radius: 20, fill: .gray)
        XCTAssertEqual(chat.takeoff, 1, "the chat's own bubble is in the field's type")
    }

    /// A line that just fits its bubble keeps to one line all the way, and
    /// the words, drawn larger, never reach past the bubble's right edge.
    func testWordsKeepTheirLinesAndTheBubblesEdge() {
        let from = CGRect(x: 36, y: 700, width: 341, height: 22)
        let takeoff: CGFloat = 17 / 14
        for (width, foundAt) in [(CGFloat(132), 0), (132, 6), (268, 0), (268, 6)] {
            let row = CGRect(x: 384 - width, y: 150, width: width, height: 17)
            let clock = SendFlightClock()
            var last = CGRect.null
            for i in 0..<90 {
                let found = i >= foundAt
                let time = clock.tick(Double(i) / 60, found: found)
                let box = SendFlightPath.box(time, from: from, field: from, row: found ? row : nil, falls: false, takeoff: takeoff)
                XCTAssertGreaterThanOrEqual(box.width, width - 0.01, "frame \(i): the words wrap anew")
                if found {
                    let scale = SendFlightBubble.scale(takeoff: takeoff, rise: time.rise)
                    XCTAssertLessThanOrEqual(box.minX + width * scale, row.maxX + 0.01, "frame \(i): past the bubble's edge")
                }
                last = box
            }
            XCTAssertEqual(last.minX, row.minX, accuracy: 0.01)
            XCTAssertEqual(last.width, row.width, accuracy: 0.01)
        }
    }

    /// The bot's own bubble finds its flight, and under a quote the words
    /// alone do, with no pill of the flight's round them.
    @MainActor func testABotBubbleIsFoundByItsFlight() async throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        for bare in [false, true] {
            let flight = SendFlight()
            let origin = SendFlightOrigin()
            let window = UIWindow(windowScene: scene)
            window.rootViewController = UIHostingController(rootView: VStack {
                Text("hello").sendFlightTarget(nil)
                Text("hello").sendFlightTarget("sent", bare: bare)
                Text("hello").sendFlightOrigin(origin)
            }.environment(flight))
            window.isHidden = false
            defer { window.isHidden = true }
            window.layoutIfNeeded()
            CATransaction.flush()
            flight.start(text: "hello", from: origin)
            XCTAssertNotNil(flight.launch)
            flight.claim("sent", text: "hello")
            for _ in 0..<20 where flight.row == nil { try await Task.sleep(for: .milliseconds(20)) }
            XCTAssertNotNil(flight.row)
            XCTAssertEqual(flight.bare, bare)
            flight.land()
        }
    }

    // MARK: The mark

    /// Half way through an animation, half way there; the view's own frame
    /// is at the end from the start.
    @MainActor func testDrawnFrameIsWhereTheScreenIs() async throws {
        // On the app's scene: a window without one doesn't animate.
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 300, height: 800)
        window.isHidden = false
        defer { window.isHidden = true }
        let page = UIView(frame: CGRect(x: 0, y: 0, width: 300, height: 100))
        let field = UIView(frame: CGRect(x: 10, y: 20, width: 100, height: 22))
        page.addSubview(field)
        XCTAssertNil(field.drawnFrame)
        window.addSubview(page)
        CATransaction.flush()
        let enabled = UIView.areAnimationsEnabled
        UIView.setAnimationsEnabled(true)
        defer { UIView.setAnimationsEnabled(enabled) }
        UIView.animate(withDuration: 4, delay: 0, options: .curveLinear) { page.frame.origin.y = 400 }
        CATransaction.flush()
        try await Task.sleep(for: .seconds(1))
        XCTAssertEqual(field.convert(field.bounds, to: window).minY, 420)
        let y = try XCTUnwrap(field.drawnFrame).minY
        XCTAssertGreaterThan(y, 30)
        XCTAssertLessThan(y, 400)
    }
}
