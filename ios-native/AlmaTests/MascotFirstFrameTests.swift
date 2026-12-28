import SwiftUI
import WebKit
import XCTest
@testable import Alma

/// Alma's face is a picture until her page has drawn her, and the page is
/// not made with the screen she is on (postmortem/533).
@MainActor
final class MascotFirstFrameTests: XCTestCase {
    private var window: UIWindow!

    override func setUp() async throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 200, height: 200)
        window.rootViewController = UIViewController()
        window.isHidden = false
    }

    override func tearDown() async throws {
        window.isHidden = true
        window = nil
    }

    private func stage(shared: Bool = false) -> MascotStage {
        let s = MascotStage(shared: shared)
        s.look = .init(mood: .idle, pulse: 0, still: true, paused: false)
        s.frame = CGRect(x: 20, y: 60, width: 90, height: 90)
        return s
    }

    private func wait(_ what: String, _ seconds: Double = 15, until done: () -> Bool) async throws {
        let end = Date.now.addingTimeInterval(seconds)
        while !done() {
            if Date.now > end { return XCTFail("still waiting after \(seconds) s: \(what)") }
            try await Task.sleep(for: .milliseconds(20))
        }
    }

    private func pictureShown(_ s: MascotStage) -> Bool {
        s.layer.sublayers?.contains { $0.contents != nil && !$0.isHidden && $0.frame == s.bounds } ?? false
    }

    func testHerPictureStandsUntilHerPageHasDrawn() async throws {
        let s = stage()
        window.rootViewController!.view.addSubview(s)
        window.layoutIfNeeded()
        XCTAssertNil(s.page, "her page was made with the screen")
        XCTAssertTrue(pictureShown(s), "nothing of her in the first frame")

        try await wait("her page") { s.page != nil }
        XCTAssertTrue(pictureShown(s), "her picture went before her page had drawn her")
        try await wait("her page to draw her") { s.page?.drawn == true }
        XCTAssertFalse(pictureShown(s), "her picture still lies under her page")
        XCTAssertEqual(s.page?.web.frame, s.bounds)
    }

    /// A page without its art yet is a light page with a row of buttons in a
    /// browser. Over her picture it was a white flash each time her chat
    /// opened (postmortem/620).
    func testNothingButHerIsSeenWhileHerPageLoads() async throws {
        let root = window.rootViewController!.view!
        root.backgroundColor = .black
        let s = stage()
        root.addSubview(s)
        window.layoutIfNeeded()
        // The corner beside her head, where neither she nor her picture is.
        let corner = CGPoint(x: s.frame.minX + 4, y: s.frame.minY + 4)
        var frames = 0, light = 0, early = 0
        var last: Date?
        let end = Date.now.addingTimeInterval(15)
        while Date.now < end, last.map({ Date.now < $0 }) ?? true {
            if let page = s.page {
                frames += 1
                if brightness(at: corner) > 40 { light += 1 }
                if !page.drawn, page.web.alpha > 0 { early += 1 }
                if page.drawn, last == nil { last = Date.now.addingTimeInterval(0.4) }
            }
            try await Task.sleep(for: .milliseconds(4))
        }
        XCTAssertEqual(s.page?.drawn, true, "her page never drew her")
        XCTAssertEqual(s.page?.web.alpha, 1, "her page has drawn her and isn't seen")
        XCTAssertGreaterThan(frames, 10)
        XCTAssertEqual(light, 0, "her disc was a white page in \(light) of \(frames) looks")
        XCTAssertEqual(early, 0, "her page was over her picture before it had drawn her")
    }

    /// The page loads itself again when it loses its canvas: her picture is
    /// back until she is.
    func testHerPictureIsBackWhileHerPageLoadsAgain() async throws {
        let s = stage()
        window.rootViewController!.view.addSubview(s)
        try await wait("her page to draw her") { s.page?.drawn == true }
        let page = try XCTUnwrap(s.page)
        page.web.evaluateJavaScript("location.reload()", completionHandler: nil)
        try await wait("her page to go") { !page.drawn }
        XCTAssertTrue(pictureShown(s), "nothing of her while her page loads again")
        XCTAssertEqual(page.web.alpha, 0)
        try await wait("her page to draw her again") { page.drawn }
        XCTAssertFalse(pictureShown(s))
        XCTAssertEqual(page.web.alpha, 1)
    }

    /// The same, asked of the page: its art never comes here.
    func testHerPageIsBareBeforeHerArtLoads() async throws {
        let url = try XCTUnwrap(Bundle.main.url(forResource: "index", withExtension: "html", subdirectory: "Mascot"))
        let html = try String(contentsOf: url, encoding: .utf8)
        let waiting = html.replacingOccurrences(of: "<script type=\"module\">", with: "<script type=\"text/plain\">")
        XCTAssertNotEqual(html, waiting)
        let web = WKWebView(frame: CGRect(x: 0, y: 0, width: 90, height: 90))
        window.rootViewController!.view.addSubview(web)
        web.loadHTMLString(waiting, baseURL: URL(string: "https://alma.invalid/index.html?embed&bust"))
        try await wait("the page") { web.title?.isEmpty == false && !web.isLoading }
        let seen = try await web.evaluateJavaScript("""
        [getComputedStyle(document.documentElement).backgroundColor, getComputedStyle(document.body).backgroundColor,
         getComputedStyle(document.getElementById('moods')).display].join(' | ')
        """) as? String
        XCTAssertEqual(seen, "rgba(0, 0, 0, 0) | rgba(0, 0, 0, 0) | none")
    }

    /// 0–255, of what is on screen at a point of the window.
    private func brightness(at point: CGPoint) -> Int {
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        let shot = UIGraphicsImageRenderer(size: CGSize(width: 1, height: 1), format: format).image { _ in
            window.drawHierarchy(in: window.bounds.offsetBy(dx: -point.x, dy: -point.y), afterScreenUpdates: false)
        }
        var px = [UInt8](repeating: 0, count: 4)
        let ctx = CGContext(data: &px, width: 1, height: 1, bitsPerComponent: 8, bytesPerRow: 4,
                            space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)
        ctx?.draw(shot.cgImage!, in: CGRect(x: 0, y: 0, width: 1, height: 1))
        return (Int(px[0]) + Int(px[1]) + Int(px[2])) / 3
    }

    func testARowNobodySeesMakesNoPage() async throws {
        let s = stage(shared: true)
        window.layoutIfNeeded()
        try await Task.sleep(for: .seconds(1))
        XCTAssertNil(s.page, "a page for a row that isn't on screen")
        // Taken away before its page was due.
        window.rootViewController!.view.addSubview(s)
        s.removeFromSuperview()
        try await Task.sleep(for: .seconds(1))
        XCTAssertNil(s.page)
        // Back again: now it is.
        window.rootViewController!.view.addSubview(s)
        try await wait("the row's page") { s.page != nil }
    }

    /// Two rows up at once, the list and the one that replaces it: the new
    /// one takes the page as it is, drawn, and the old one has her picture.
    func testANewRowTakesTheSamePage() async throws {
        let old = stage(shared: true)
        window.rootViewController!.view.addSubview(old)
        try await wait("the row to draw her") { old.page?.drawn == true }
        let new = stage(shared: true)
        window.rootViewController!.view.addSubview(new)
        XCTAssertTrue(new.page === old.page)
        XCTAssertTrue(new.holdsPage)
        XCTAssertFalse(pictureShown(new))
        XCTAssertTrue(pictureShown(old), "the old row is blank")
        new.removeFromSuperview()
        XCTAssertTrue(old.holdsPage)
        XCTAssertFalse(pictureShown(old))
    }

    /// Under a chat her page is a web process nobody sees: it goes after a
    /// while, and her picture and then a new page are there on the way back
    /// (postmortem/534).
    func testHerPageGoesWhenNobodyHasSeenHerForAWhile() async throws {
        MascotPage.patience = .milliseconds(400)
        defer { MascotPage.patience = .seconds(60) }
        let s = stage(shared: true)
        window.rootViewController!.view.addSubview(s)
        try await wait("her page to draw her") { s.page?.drawn == true }
        weak var first = s.page
        weak var web = s.page?.web

        // A glance away and back: the same page.
        s.removeFromSuperview()
        try await Task.sleep(for: .milliseconds(100))
        window.rootViewController!.view.addSubview(s)
        try await Task.sleep(for: .milliseconds(700))
        XCTAssertNotNil(s.page)
        XCTAssertTrue(s.page === first, "a glance away cost her page")

        s.removeFromSuperview()
        try await wait("her page to go", 5) { s.page == nil && first == nil && web == nil }
        XCTAssertNil(MascotPage.row)
        XCTAssertTrue(pictureShown(s), "nothing of her when you come back")

        window.rootViewController!.view.addSubview(s)
        XCTAssertTrue(pictureShown(s))
        try await wait("the next page to draw her") { s.page?.drawn == true }
        XCTAssertFalse(pictureShown(s))
    }

    /// Her home opens before its conversation does. The chat arriving under
    /// her used to throw her face away and make a second one.
    func testTheChatArrivingKeepsHerFace() async throws {
        let app = AppModel()
        let chat = ThreadModel(threadId: "face-keeps", app: app)
        let host = UIHostingController(rootView: face(nil, app))
        window.rootViewController = host
        window.layoutIfNeeded()
        let before = try XCTUnwrap(stages(in: host.view).first)
        host.rootView = face(chat, app)
        host.view.setNeedsLayout()
        host.view.layoutIfNeeded()
        try await Task.sleep(for: .milliseconds(200))
        let after = stages(in: host.view)
        XCTAssertEqual(after.count, 1)
        XCTAssertTrue(after.first === before, "a new face for the same Alma")
    }

    private func face(_ model: ThreadModel?, _ app: AppModel) -> AnyView {
        AnyView(MascotBadge(model: model, size: 72, onPat: {}).environment(app))
    }

    private func stages(in view: UIView) -> [MascotStage] {
        (view as? MascotStage).map { [$0] } ?? view.subviews.flatMap(stages)
    }
}
