import Observation
import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// Both lists sort by what the chats are doing, and a row moved just as the
/// thumb came down on it (X: @typebymarco, postmortem/621): no row changes
/// places while a hand is on the list.
@MainActor
final class ListHoldTests: XCTestCase {
    private final class Finger: UITouch {}

    private final class Gliding: UIScrollView {
        var drags = false, glides = false
        override var isDragging: Bool { drags }
        override var isDecelerating: Bool { glides }
    }

    private func pause(_ seconds: TimeInterval) { RunLoop.main.run(until: Date().addingTimeInterval(seconds)) }

    private func rig() throws -> (ListHold, Gliding, HandWatch) {
        let hold = ListHold(), list = Gliding()
        hold.follow(list)
        return (hold, list, try XCTUnwrap(Self.watch(on: list)))
    }

    private static func watch(on list: UIView) -> HandWatch? {
        list.gestureRecognizers?.compactMap { $0 as? HandWatch }.first
    }

    // MARK: When the order stands

    func testATapHoldsUntilItLifts() throws {
        let (hold, _, watch) = try rig(), f = Finger()
        var told = 0
        XCTAssertFalse(hold.held)
        watch.touchesBegan([f], with: UIEvent())
        XCTAssertTrue(hold.held)
        hold.missed("a") { told += 1 }
        hold.missed("a") { told += 1 }
        pause(1.2)
        XCTAssertTrue(hold.held, "a resting finger let the order go")
        XCTAssertEqual(told, 0)
        watch.touchesEnded([f], with: UIEvent())
        XCTAssertFalse(hold.held, "what the tap did must show at once")
        XCTAssertEqual(told, 0, "told before the tap was handled")
        pause(0.05)
        XCTAssertEqual(told, 1)
    }

    func testAScrollHoldsUntilTheReaderHadTimeToAim() throws {
        let (hold, list, watch) = try rig(), f = Finger()
        var told = 0
        watch.touchesBegan([f], with: UIEvent())
        list.drags = true
        watch.touchesMoved([f], with: UIEvent())
        hold.missed("a") { told += 1 }
        list.drags = false
        list.glides = true
        watch.touchesEnded([f], with: UIEvent())
        pause(0.5)
        XCTAssertTrue(hold.held)
        list.glides = false
        pause(0.4)
        XCTAssertTrue(hold.held, "moved as the reader aimed")
        // The tap itself, within that time.
        watch.touchesBegan([f], with: UIEvent())
        pause(1)
        XCTAssertEqual(told, 0, "moved under the thumb")
        watch.touchesEnded([f], with: UIEvent())
        pause(0.05)
        XCTAssertEqual(told, 1)
    }

    func testLeftAloneItCatchesUpByItself() throws {
        let (hold, list, watch) = try rig(), f = Finger()
        var told = 0
        watch.touchesBegan([f], with: UIEvent())
        list.drags = true
        watch.touchesMoved([f], with: UIEvent())
        list.drags = false
        watch.touchesEnded([f], with: UIEvent())
        hold.missed("a") { told += 1 }
        pause(ListHold.beat + 0.4)
        XCTAssertFalse(hold.held)
        XCTAssertEqual(told, 1)
        // A trackpad's scroll: no finger at all.
        list.glides = true
        hold.missed("b") { told += 1 }
        pause(0.4)
        XCTAssertEqual(told, 1)
        list.glides = false
        pause(ListHold.beat + 0.4)
        XCTAssertEqual(told, 2)
    }

    /// The system took the touch (a row's menu), or the list is gone.
    func testATouchTakenAwayNeverSticks() throws {
        let (hold, _, watch) = try rig(), f = Finger()
        watch.touchesBegan([f], with: UIEvent())
        watch.touchesCancelled([f], with: UIEvent())
        pause(ListHold.beat + 0.3)
        XCTAssertFalse(hold.held)
        watch.touchesBegan([f], with: UIEvent())
        watch.reset()
        pause(ListHold.beat + 0.3)
        XCTAssertFalse(hold.held)
        watch.touchesBegan([f], with: UIEvent())
        let next = Gliding()
        hold.follow(next)
        XCTAssertFalse(hold.held, "held by a list that is gone")
        XCTAssertNotNil(Self.watch(on: next))
    }

    // MARK: What is kept for it

    @Observable final class Chats { var order = [1, 2, 3] }

    func testTheMemoHandsBackItsOrderUnderAHand() throws {
        let (hold, _, watch) = try rig(), f = Finger()
        let chats = Chats(), memo = ObservedMemo<Int, [Int]>()
        func ask(_ key: Int = 0) -> [Int] { memo(key, hold: hold) { chats.order } }
        XCTAssertEqual(ask(), [1, 2, 3])
        watch.touchesBegan([f], with: UIEvent())
        chats.order = [3, 1, 2]
        XCTAssertEqual(ask(), [1, 2, 3])
        // The reader's own doing (a fold, a search) shows at once.
        XCTAssertEqual(ask(1), [3, 1, 2])
        chats.order = [2, 3, 1]
        XCTAssertEqual(ask(1), [3, 1, 2])
        watch.touchesEnded([f], with: UIEvent())
        XCTAssertEqual(ask(1), [2, 3, 1])
    }

    /// Changed a moment before the finger landed, asked for after: the view
    /// must be told again, or the list stays behind until the next change.
    func testAChangeJustBeforeTheFingerIsNotLost() throws {
        let (hold, _, watch) = try rig(), f = Finger()
        let chats = Chats(), memo = ObservedMemo<Int, [Int]>()
        let ask = { memo(0, hold: hold) { chats.order } }
        _ = ask()
        chats.order = [3, 1, 2]
        watch.touchesBegan([f], with: UIEvent())
        final class Told: @unchecked Sendable { var n = 0 }
        let told = Told()
        withObservationTracking { XCTAssertEqual(ask(), [1, 2, 3]) } onChange: { told.n += 1 }
        watch.touchesEnded([f], with: UIEvent())
        pause(0.05)
        XCTAssertEqual(told.n, 1)
        XCTAssertEqual(ask(), [3, 1, 2])
    }

    // MARK: The lists themselves

    /// The lists that are watched, under `view`.
    private static func watched(in view: UIView) -> [UICollectionView] {
        if let list = view as? UICollectionView, watch(on: list) != nil { return [list] }
        return view.subviews.flatMap(watched)
    }

    /// What the reader sees of the list.
    private func picture(_ list: UIView) -> Data? {
        let r = UIGraphicsImageRenderer(bounds: list.bounds)
        return r.image { list.layer.render(in: $0.cgContext) }.pngData()
    }

    private func thread(_ id: Int, rank: Int) -> ChatThread {
        let at = Date(timeIntervalSince1970: 1_800_000_000 - Double(rank) * 60).ISO8601Format()
        return ChatThread(.object(["id": .string("t\(id)"), "title": .string("Chat \(id)"),
                                   "createdAt": .string(at), "updatedAt": .string(at)]))!
    }

    private func show(_ root: some View, _ body: (UIWindow) throws -> Void) throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: root)
        window.makeKeyAndVisible()
        window.layoutIfNeeded()
        defer { window.isHidden = true; window.rootViewController = nil }
        pause(1.5)
        try body(window)
    }

    func testTheChatListStandsUnderAFinger() throws {
        let keys = ["home.personal", "threads.layout"]
        let saved = keys.map { UserDefaults.standard.object(forKey: $0) }
        defer { for (k, v) in zip(keys, saved) { UserDefaults.standard.set(v, forKey: k) } }
        UserDefaults.standard.set(false, forKey: "home.personal")
        UserDefaults.standard.set("recents", forKey: "threads.layout")
        let app = AppModel()
        app.devSeedThreads((0..<60).map { thread($0, rank: $0) }, workspaces: [], labels: [])
        try show(ThreadsView().environment(app)) { window in
            let list = try XCTUnwrap(Self.watched(in: window).first, "nothing watches the chats' list")
            let watch = try XCTUnwrap(Self.watch(on: list))
            XCTAssertGreaterThan(list.visibleCells.count, 5)
            let first = picture(list)
            pause(0.5)
            XCTAssertEqual(picture(list), first, "the list doesn't stand still by itself")
            let f = Finger()
            watch.touchesBegan([f], with: UIEvent())
            // The last chat replies: it goes to the top.
            app.devSeedThreads([thread(59, rank: -1)] + (0..<59).map { thread($0, rank: $0) }, workspaces: [], labels: [])
            pause(1)
            XCTAssertEqual(picture(list), first, "a row moved under the finger")
            watch.touchesEnded([f], with: UIEvent())
            pause(0.8)
            let after = picture(list)
            XCTAssertNotEqual(after, first, "the list never caught up")
            // Left alone, a change shows as before.
            app.devSeedThreads([thread(58, rank: -2), thread(59, rank: -1)] + (0..<58).map { thread($0, rank: $0) }, workspaces: [], labels: [])
            pause(0.8)
            XCTAssertNotEqual(picture(list), after, "a change no longer shows")
        }
    }

    /// Drawn as a phone's page and as an iPad's sidebar: two lists.
    func testTheAgentsListStandsUnderAFinger() throws {
        for sidebar in [false, true] {
            let app = AppModel()
            let snap = DuoSideSwitchCostTests.bigSnapshot(tabs: 60)
            let backend = FakeHerdrBackend(reachable: true, snapshot: snap)
            app.useBackendForTesting(backend)
            let agents = AgentsModel(backend: backend)
            app.devUseAgents(agents, snapshot: snap)
            let page = NavigationStack { AgentsHomeView() }.environment(app)
            let root = sidebar ? AnyView(page.environment(\.agentSidebarSelection, .constant(nil))) : AnyView(page)
            try show(root) { window in
                let list = try XCTUnwrap(Self.watched(in: window).first, "nothing watches the agents' list, sidebar \(sidebar)")
                let watch = try XCTUnwrap(Self.watch(on: list))
                let f = Finger()
                watch.touchesBegan([f], with: UIEvent())
                pause(0.2)
                let live = BodyStats.agentsListLive
                agents.devShow(DuoSideSwitchCostTests.bigSnapshot(tabs: 63))
                pause(0.8)
                XCTAssertEqual(BodyStats.agentsListLive, live, "drawn again under the finger, sidebar \(sidebar)")
                watch.touchesEnded([f], with: UIEvent())
                pause(0.3)
                XCTAssertGreaterThan(BodyStats.agentsListLive, live, "the list never caught up, sidebar \(sidebar)")
                // Left alone, a change shows as before.
                let caught = BodyStats.agentsListLive
                agents.devShow(DuoSideSwitchCostTests.bigSnapshot(tabs: 64))
                pause(0.3)
                XCTAssertGreaterThan(BodyStats.agentsListLive, caught, "a change no longer shows, sidebar \(sidebar)")
            }
        }
    }

    /// What the fleet hands a held list: the agents as they were.
    func testAHeldFleetShowsWhatWasThere() {
        let a = AgentsModel(backend: FakeHerdrBackend(reachable: true, snapshot: DuoSideSwitchCostTests.bigSnapshot(tabs: 16)))
        a.devShow(DuoSideSwitchCostTests.bigSnapshot(tabs: 16))
        var fleet = AgentFleet([.init(id: "a", title: "A", model: a, scope: nil)])
        fleet.held = fleet.snapshots
        let asked = fleet.needsYou.map(\.id)
        XCTAssertFalse(asked.isEmpty)
        a.devShow(DuoSideSwitchCostTests.bigSnapshot(tabs: 40))
        XCTAssertEqual(fleet.snapshot.tabs.count, 16)
        XCTAssertEqual(fleet.needsYou.map(\.id), asked)
        fleet.held = nil
        XCTAssertEqual(fleet.snapshot.tabs.count, 40)
        XCTAssertGreaterThan(fleet.needsYou.count, asked.count)
    }
}
