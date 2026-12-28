import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// A List makes only the rows near the screen as long as each element of its
/// ForEach is one row of one kind. An `if` or `switch` around a row, several
/// rows for an element or an `.id()` on a row has it make them all, at the
/// first look and again at each change (postmortem/541).
@MainActor
final class ListRowsBuiltTests: XCTestCase {
    private func settle(_ s: Double = 0.15) { RunLoop.main.run(until: Date().addingTimeInterval(s)) }

    private func chats(_ n: Int, groups: Bool) -> [ChatThread] {
        (0..<n).map { i in
            let at = Date(timeIntervalSince1970: 1_800_000_000 - Double(i) * 60).ISO8601Format()
            var o: [String: JSONValue] = ["id": .string("t\(i)"), "title": .string("Chat \(i)"), "createdAt": .string(at), "updatedAt": .string(at)]
            if groups, i % 7 == 3 { o["metadata"] = ["threadGroup": ["id": .string("g\(i % 3)"), "name": .string("Group \(i % 3)")]] }
            return ChatThread(.object(o))!
        }
    }

    private func withPhone(threads: [ChatThread], tabs: Int, _ body: (AppModel, AgentsModel, UIWindow) throws -> Void) throws {
        let keys = ["home.personal", "threads.layout", PhoneUse.key]
        let saved = keys.map { UserDefaults.standard.object(forKey: $0) }
        defer { for (k, v) in zip(keys, saved) { UserDefaults.standard.set(v, forKey: k) } }
        UserDefaults.standard.set(false, forKey: "home.personal")
        UserDefaults.standard.set("recents", forKey: "threads.layout")
        UserDefaults.standard.set(PhoneUse.both.rawValue, forKey: PhoneUse.key)
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let app = AppModel()
        app.devSeedThreads(threads, workspaces: [], labels: [])
        let snapshot = DuoSideSwitchCostTests.bigSnapshot(tabs: tabs)
        let backend = FakeHerdrBackend(reachable: false, snapshot: snapshot)
        app.useBackendForTesting(backend)
        let agents = AgentsModel(backend: backend)
        app.devUseAgents(agents, snapshot: snapshot)
        agents.devShow(snapshot, live: true)
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: ThreadsView().environment(app))
        window.makeKeyAndVisible()
        window.layoutIfNeeded()
        // Her face's page goes with this list, not a minute later under
        // the next test.
        MascotPage.patience = .milliseconds(100)
        defer {
            window.isHidden = true
            window.rootViewController = nil
            let end = Date().addingTimeInterval(5)
            while MascotPage.row != nil, Date() < end { settle(0.1) }
            MascotPage.patience = .seconds(60)
        }
        try body(app, agents, window)
    }

    func testTheChatListMakesOnlyTheRowsNearTheScreen() throws {
        for groups in [false, true] {
            let from = BodyStats.threadRows
            try withPhone(threads: chats(1200, groups: groups), tabs: 8) { _, _, window in
                settle(1.5); window.layoutIfNeeded()
                let made = BodyStats.threadRows - from
                print("LISTROWS chats 1200 groups \(groups): made \(made)")
                XCTAssertGreaterThan(made, 5, "the chat list isn't on screen")
                XCTAssertLessThan(made, 400, "the chat list made its rows far from the screen")
            }
        }
    }

    func testTheAgentsListMakesOnlyTheRowsNearTheScreen() throws {
        try withPhone(threads: chats(20, groups: false), tabs: 480) { app, agents, window in
            settle(1)
            let from = BodyStats.agentRows
            app.requestedThreadId = AgentRoute.home
            settle(1.5); window.layoutIfNeeded()
            let made = BodyStats.agentRows - from
            var spent = 0.0
            let before = BodyStats.agentRows
            for tick in 1...5 {
                guard case var .object(root) = DuoSideSwitchCostTests.bigSnapshot(tabs: 480), case var .array(panes) = root["panes"],
                      case var .object(p) = panes[100 + tick] else { return XCTFail() }
                p["turn_title"] = .string("Step \(tick)")
                panes[100 + tick] = .object(p); root["panes"] = .array(panes)
                agents.devShow(.object(root), live: true)
                let start = AgentPageSnapshotUpdateTests.mainCPU()
                settle(0.02); window.layoutIfNeeded(); settle(0.2)
                spent += AgentPageSnapshotUpdateTests.mainCPU() - start
            }
            let updates = BodyStats.agentRows - before
            print(String(format: "LISTROWS agents 480: first %d, 5 changes %d, main thread CPU of the changes %.1f ms", made, updates, spent * 1000))
            XCTAssertGreaterThan(made, 5, "the agents list isn't on screen")
            XCTAssertLessThan(made, 300, "the agents list made its rows far from the screen")
            XCTAssertLessThan(updates, 600, "a change made every row again")
        }
    }

    private func tallest(in view: UIView) -> UICollectionView? {
        let here = view as? UICollectionView
        return ([here].compactMap { $0 } + view.subviews.compactMap { tallest(in: $0) }).max { $0.contentSize.height < $1.contentSize.height }
    }

    /// The pill that stands in for Needs You comes and goes as a finger takes
    /// the list over its end: the pill's own affair, not one for every row
    /// (postmortem 689).
    func testPassingNeedsYouBuildsOnlyTheRowsComingIn() throws {
        try withPhone(threads: chats(20, groups: false), tabs: 480) { app, _, window in
            settle(1)
            app.requestedThreadId = AgentRoute.home
            settle(1.5); window.layoutIfNeeded()
            let list = try XCTUnwrap(tallest(in: window))
            XCTAssertGreaterThan(list.contentSize.height, 2000, "the agents list isn't on screen")
            @MainActor func go(_ y: CGFloat) -> Int {
                let from = BodyStats.agentRows
                list.setContentOffset(CGPoint(x: 0, y: y - list.adjustedContentInset.top), animated: false)
                settle(0.5)
                return BodyStats.agentRows - from
            }
            _ = go(500); _ = go(0)
            let passes = (0..<3).flatMap { _ in [go(500), go(0)] }
            print("LISTROWS over the tray: \(passes)")
            XCTAssertLessThan(passes.max() ?? 0, 8, "passing Needs You made the rows again")
        }
    }

    // MARK: - Lines

    private func tab(_ id: String) -> HerdrTab { HerdrSnapshot(DuoSideSwitchCostTests.bigSnapshot(tabs: 12)).tab(id)! }
    private func pane(_ id: String) -> HerdrPane { HerdrSnapshot(DuoSideSwitchCostTests.bigSnapshot(tabs: 12)).pane(id)! }

    func testAChatsAgentsFollowItAndEachLineHasItsOwnID() {
        let kids = KidVisibility(total: 4, shown: [pane("p5"), pane("p6")], folded: 2, hidden: 2, parentFolded: false)
        let lines = AgentLine.of(tab("t1"), id: "a", kids: kids) + AgentLine.of(tab("t2"), id: "b", kids: .empty)
        XCTAssertEqual(lines.map(\.id), ["a", "kid:t1:p5", "kid:t1:p6", "kid-fold:t1", "b"])
        XCTAssertEqual(lines.map(\.isChat), [true, false, false, false, true])
        XCTAssertEqual(lines.map { $0.kid?.id }, [nil, "p5", "p6", nil, nil])
        XCTAssertEqual(lines.map(\.isFold), [false, false, false, true, false])
    }

    func testTheLastAgentClosesTheTreeUnlessARowFollows() {
        func roles(folded: Int) -> [KidTreeRole] {
            AgentLine.of(tab("t1"), id: "a", kids: KidVisibility(total: 2, shown: [pane("p5"), pane("p6")], folded: folded, hidden: 0, parentFolded: false)).compactMap {
                if case .kid(_, let role) = $0.kind { role } else { nil }
            }
        }
        XCTAssertEqual(roles(folded: 0), [.middle, .last])
        XCTAssertEqual(roles(folded: 1), [.middle, .middle])
    }

    func testADragOverTheRowsMovesTheChatAmongTheChats() {
        let kids = KidVisibility(total: 2, shown: [pane("p5"), pane("p6")], folded: 0, hidden: 0, parentFolded: false)
        // a, its two agents, b, c.
        let lines = AgentLine.of(tab("t1"), id: "a", kids: kids) + AgentLine.of(tab("t2"), id: "b", kids: .empty) + AgentLine.of(tab("t3"), id: "c", kids: .empty)
        func move(_ from: Int, _ to: Int) -> [Int] { let m = AgentLine.chatMove(lines, from: [from], to: to, in: ["t1", "t2", "t3"].map(tab)); return Array(m.from) + [m.to] }
        XCTAssertEqual(move(4, 0), [2, 0], "c to the top")
        XCTAssertEqual(move(4, 2), [2, 1], "c let go among a's agents lands after a")
        XCTAssertEqual(move(0, 5), [0, 3], "a to the end")
        XCTAssertEqual(move(3, 5), [1, 3], "b to the end")
        XCTAssertTrue(AgentLine.chatMove(lines, from: [1], to: 5, in: ["t1", "t2", "t3"].map(tab)).from.isEmpty, "an agent's row doesn't move")
    }

    /// The chats of an Alma chat stand together under its row, folded away or
    /// not; a drag still says where among herdr's own order (Discord: jym).
    func testADragPastAnAlmaLeadsRowKeepsHerdrsOrder() {
        // herdr's order: t1 (the lead's), t2, t3 (the lead's), t4. Shown:
        // the lead's row, t1, t3, t2, t4.
        let tabs = ["t1", "t2", "t3", "t4"].map(tab)
        let lead = AgentAlmaLead(id: "T", title: "Ship it", panes: [])
        func head(open: Bool) -> AgentLine { AgentLine(id: "lead", tab: tabs[0], kids: .empty, kind: .lead(lead, 2, .init(open: open)), depth: nil) }
        func chat(_ i: Int) -> [AgentLine] { AgentLine.of(tabs[i], id: "c\(i)", kids: .empty) }
        let open = [head(open: true)] + chat(0) + chat(2) + chat(1) + chat(3)
        func move(_ lines: [AgentLine], _ from: Int, _ to: Int) -> [Int] { let m = AgentLine.chatMove(lines, from: [from], to: to, in: tabs); return Array(m.from) + [m.to] }
        XCTAssertEqual(move(open, 4, 0), [3, 0], "t4 above the lead's row: to the top")
        XCTAssertEqual(move(open, 4, 3), [3, 1], "t4 let go above t2")
        XCTAssertEqual(move(open, 3, 5), [1, 4], "t2 to the end")
        let folded = [head(open: false)] + chat(1) + chat(3)
        XCTAssertEqual(move(folded, 2, 0), [3, 0], "above the folded lead: before its first chat")
        XCTAssertEqual(move(folded, 2, 1), [3, 1], "t4 above t2")
        XCTAssertTrue(AgentLine.chatMove(folded, from: [0], to: 3, in: tabs).from.isEmpty, "the lead's row doesn't move")
    }
}
