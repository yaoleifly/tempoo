import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// A page opened on a phone moves in. LeadingPush, which brings the chat
/// list in from the left, had taken the place of SwiftUI's own navigation
/// delegate, and SwiftUI then asked for every push and pop of its own
/// without animation: a tapped chat was simply there, and so was the list
/// (postmortem 426).
@MainActor
final class StackPushMovesTests: XCTestCase {
    private var window: UIWindow?
    private var app: AppModel!

    override func tearDown() async throws {
        window?.isHidden = true
        window?.rootViewController = nil
        window = nil
        app = nil
        UserDefaults.standard.removeObject(forKey: "home.personal")
    }

    private func thread(_ id: String) -> ChatThread {
        let at = Date(timeIntervalSince1970: 1_800_000_000).ISO8601Format()
        return ChatThread(.object([
            "id": .string(id), "title": .string("Chat \(id)"),
            "createdAt": .string(at), "updatedAt": .string(at), "metadata": .object([:]),
        ]))!
    }

    private func stacks(_ vc: UIViewController?) -> [UINavigationController] {
        guard let vc else { return [] }
        return ((vc as? UINavigationController).map { [$0] } ?? []) + vc.children.flatMap { stacks($0) }
    }

    private func wait(_ s: Double) { RunLoop.main.run(until: Date().addingTimeInterval(s)) }

    private func start(personal: Bool) throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        try XCTSkipIf(scene.traitCollection.horizontalSizeClass == .regular, "the phone's stack only")
        UserDefaults.standard.set(personal, forKey: "home.personal")
        app = AppModel()
        app.seedThreadsForTesting([thread("t1"), thread("t2")])
        let w = UIWindow(windowScene: scene)
        w.rootViewController = UIHostingController(rootView: ThreadsView().environment(app))
        w.makeKeyAndVisible()
        window = w
        wait(1)
        // The run's first chat takes the main thread for longer than the
        // move lasts: made once before anything is looked at.
        app.open(threadId: "t2", push: true)
        wait(1.5)
        let nav = try XCTUnwrap(stacks(w.rootViewController).first)
        XCTAssertEqual(nav.viewControllers.count, 2)
        nav.popViewController(animated: false)
        wait(0.5)
        XCTAssertEqual(nav.viewControllers.count, 1)
    }

    /// On its way at the right of its place, seen at two points at least.
    private func right(_ xs: [CGFloat]) -> Bool { Set(xs.filter { $0 > 5 }).count > 1 }
    private func left(_ xs: [CGFloat]) -> Bool { Set(xs.filter { $0 < -5 }).count > 1 && !xs.contains { $0 > 5 } }

    /// Where `page`'s left edge is on the screen at this moment, 0 at rest.
    private func x(_ page: UIViewController) -> CGFloat {
        guard let w = window, let v = page.viewIfLoaded else { return .nan }
        return (v.layer.presentation() ?? v.layer).convert(CGPoint.zero, to: w.layer.presentation() ?? w.layer).x
    }

    /// Does `act`, and says where `page` was in the first moments of it.
    private func move(_ page: (UINavigationController) -> UIViewController?, _ act: (UINavigationController) -> Void) throws -> (animated: Bool, xs: [CGFloat]) {
        let nav = try XCTUnwrap(stacks(window?.rootViewController).first)
        let before = page(nav)
        act(nav)
        var animated = false, xs: [CGFloat] = []
        // Until it has moved: the first page of a run can take most of a
        // second to make, and a page that never moves is given that long.
        let end = Date().addingTimeInterval(1.5)
        while Date() < end {
            wait(0.01)
            guard nav.transitionCoordinator?.isAnimated == true else {
                if animated { break }
                continue
            }
            animated = true
            if let p = before ?? page(nav) { xs.append(x(p)) }
        }
        wait(0.3)
        return (animated, xs)
    }

    private func opened(_ id: String) throws -> (animated: Bool, xs: [CGFloat]) {
        let depth = try XCTUnwrap(stacks(window?.rootViewController).first).viewControllers.count
        let moved = try move({ $0.viewControllers.count > depth ? $0.topViewController : nil }) { _ in app.open(threadId: id, push: true) }
        XCTAssertEqual(stacks(window?.rootViewController).first?.viewControllers.count, depth + 1, "\(id) is open")
        return moved
    }

    func testAChatOverTheListComesInFromTheRight() throws {
        try start(personal: false)
        let chat = try opened("t1")
        XCTAssertTrue(chat.animated, "opening a chat moves")
        XCTAssertTrue(right(chat.xs), "from the right: \(chat.xs)")

        let back = try move({ $0.topViewController }) { $0.popViewController(animated: true) }
        XCTAssertTrue(back.animated)
        XCTAssertTrue(right(back.xs), "and out to the right: \(back.xs)")
    }

    /// UIKit has no swipe back while its delegate says it has transitions
    /// of its own to give: only the list may have it say so (postmortem 427).
    func testTheSystemsSwipeBackIsLeftOnOverEveryPageButTheList() throws {
        let animator = #selector(UINavigationControllerDelegate.navigationController(_:animationControllerFor:from:to:))
        func offers() throws -> Bool {
            let nav = try XCTUnwrap(stacks(window?.rootViewController).first)
            return try XCTUnwrap(nav.delegate).responds(to: animator)
        }
        try start(personal: false)
        _ = try opened("t1")
        XCTAssertFalse(try offers(), "a chat over a list that is home")
        window?.isHidden = true

        try start(personal: true)
        XCTAssertTrue(try offers(), "home: the list may come")
        _ = try opened(PersonalRoute.threads)
        XCTAssertTrue(try offers(), "the list: it may leave")
        _ = try opened("t1")
        XCTAssertFalse(try offers(), "a chat over the list")
        _ = try move({ $0.topViewController }) { $0.popViewController(animated: true) }
        XCTAssertTrue(try offers(), "the list again")
        _ = try opened(PersonalRoute.trash)
        XCTAssertFalse(try offers(), "a page with the system's bar")
    }

    func testTheListOverHomeComesInFromTheLeftAndAChatOverItFromTheRight() throws {
        try start(personal: true)
        let list = try opened(PersonalRoute.threads)
        XCTAssertTrue(list.animated, "opening the list moves")
        XCTAssertTrue(left(list.xs), "from the left: \(list.xs)")

        let chat = try opened("t1")
        XCTAssertTrue(chat.animated, "opening a chat over it moves")
        XCTAssertTrue(right(chat.xs), "from the right: \(chat.xs)")

        // The app's own way back (a notification for the page under it).
        let under = try move({ $0.topViewController }) { _ in app.open(threadId: PersonalRoute.threads) }
        XCTAssertTrue(under.animated, "and so does going back by the path")
        XCTAssertTrue(right(under.xs), "out to the right: \(under.xs)")

        let away = try move({ $0.topViewController }) { $0.popViewController(animated: true) }
        XCTAssertTrue(away.animated)
        XCTAssertTrue(left(away.xs), "the list leaves to the left: \(away.xs)")
        XCTAssertEqual(stacks(window?.rootViewController).first?.viewControllers.count, 1)
    }

    // MARK: The swipe to the right over the conversation (Discord: Kayphoon)

    private func front() throws -> (nav: UINavigationController, front: LeadingPush.Front) {
        let nav = try XCTUnwrap(stacks(window?.rootViewController).first)
        return (nav, try XCTUnwrap(LeadingPush.Front.of(nav)))
    }

    /// The finger goes down and on to `way`; the list is on its way by then.
    private func pull(to way: CGFloat) throws -> (nav: UINavigationController, front: LeadingPush.Front) {
        let (nav, front) = try front()
        front.pull(.began, by: 0.02, speed: 100)
        for step in 1...5 {
            wait(0.1)
            front.pull(.changed, by: way * CGFloat(step) / 5, speed: 100)
        }
        wait(0.1)
        return (nav, front)
    }

    func testASwipeToTheRightBringsTheListInUnderTheFinger() throws {
        try start(personal: true)
        let (nav, front) = try pull(to: 0.5)
        let list = try XCTUnwrap(nav.transitionCoordinator?.viewController(forKey: .to))
        let width = nav.view.bounds.width
        XCTAssertEqual(x(list), -width * 0.5, accuracy: width * 0.06, "half in, where the finger is")
        front.pull(.changed, by: 0.7, speed: 100)
        wait(0.1)
        XCTAssertEqual(x(list), -width * 0.3, accuracy: width * 0.06, "and on with it")
        front.pull(.ended, by: 0.7, speed: 100)
        wait(0.8)
        XCTAssertTrue(nav.topViewController === list, "let go there, the list is open")
        XCTAssertEqual(x(list), 0, accuracy: 0.5)
        let chat = try opened("t1")
        XCTAssertTrue(right(chat.xs), "a chat over it comes from the right: \(chat.xs)")
    }

    func testLetGoTooSoonAndTheConversationStays() throws {
        try start(personal: true)
        // Twice: the first must leave nothing behind that stops the next.
        for _ in 0..<2 {
            let (nav, front) = try pull(to: 0.15)
            XCTAssertNotNil(nav.transitionCoordinator, "on its way")
            front.pull(.ended, by: 0.15, speed: 0)
            wait(0.8)
            XCTAssertEqual(nav.viewControllers.count, 1, "home again")
            XCTAssertNil(nav.transitionCoordinator)
            XCTAssertTrue(front.list.mayCome(), "and the path says so")
        }
        // By its button it still comes, and so does a chat.
        let list = try opened(PersonalRoute.threads)
        XCTAssertTrue(left(list.xs), "from the left: \(list.xs)")
        let chat = try opened("t1")
        XCTAssertTrue(right(chat.xs), "from the right: \(chat.xs)")
    }

    /// Over before the list's page was made.
    func testAFlickBringsTheListAndATwitchDoesNot() throws {
        try start(personal: true)
        let (nav, front) = try front()
        front.pull(.began, by: 0.02, speed: 100)
        front.pull(.ended, by: 0.03, speed: 0)
        wait(1)
        XCTAssertEqual(nav.viewControllers.count, 1, "a twitch")
        XCTAssertTrue(front.list.mayCome())
        front.pull(.began, by: 0.02, speed: 900)
        front.pull(.ended, by: 0.1, speed: 900)
        wait(1.5)
        XCTAssertEqual(nav.viewControllers.count, 2, "a flick")
        XCTAssertNil(nav.transitionCoordinator)
        // Not over the list itself, nor where the list is home.
        XCTAssertFalse(front.list.mayCome())
        window?.isHidden = true
        try start(personal: false)
        XCTAssertFalse(try self.front().front.list.mayCome(), "the list is home already")
    }

    /// A wide table or code block keeps its own sideways scroll.
    func testWhatScrollsSidewaysKeepsTheSwipe() {
        let top = UIView(frame: CGRect(x: 0, y: 0, width: 400, height: 800))
        let chat = UIScrollView(frame: top.bounds)
        chat.contentSize = CGSize(width: 400, height: 4_000)
        let code = UIScrollView(frame: CGRect(x: 0, y: 0, width: 360, height: 200))
        code.contentSize = CGSize(width: 900, height: 200)
        let line = UILabel()
        top.addSubview(chat)
        chat.addSubview(code)
        code.addSubview(line)
        XCTAssertTrue(LeadingPush.Front.ownsSideways(line, in: top), "wide code")
        XCTAssertFalse(LeadingPush.Front.ownsSideways(chat, in: top), "the chat itself")
        code.contentSize.width = 360
        XCTAssertFalse(LeadingPush.Front.ownsSideways(line, in: top), "code that fits")
        let slider = UISlider()
        chat.addSubview(slider)
        XCTAssertTrue(LeadingPush.Front.ownsSideways(slider, in: top))
    }
}
