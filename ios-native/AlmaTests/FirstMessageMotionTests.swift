import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// The first message of a new chat goes from the composer to its place as
/// every later one does, and the page gives way to the agent's own without
/// a jump (postmortem/629).
@MainActor
final class FirstMessageMotionTests: XCTestCase {
    private var window: UIWindow?
    private var made: [String] = []

    override func tearDown() async throws {
        for id in made { if let c = WorktreeCreations.shared.items[id] { WorktreeCreations.shared.left(c) } }
        made = []
        window?.isHidden = true
        window?.rootViewController = nil
        window = nil
    }

    private func settle(_ s: Double) { RunLoop.main.run(until: Date().addingTimeInterval(s)) }

    private func field(in view: UIView?) -> PastingTextView? {
        guard let view else { return nil }
        return view as? PastingTextView ?? view.subviews.lazy.compactMap { self.field(in: $0) }.first
    }

    /// A new chat's page, which `answer` makes 0.6 s after the first message.
    private func open(_ answer: Result<(paneID: String, promptError: String?), AgentError>,
                      opened: @escaping (String) -> Void = { _ in }) throws -> WorktreeCreation {
        let route = WorktreeCreations.shared.begin(
            title: "alma", agentName: "Claude", base: "", lazy: true,
            make: { _, _, _ in
                try await Task.sleep(for: .milliseconds(600))
                return try answer.get()
            },
            open: { pane, _ in opened(pane) },
            failedAway: { _ in })
        let id = String(route.dropFirst(AgentRoute.creatingPrefix.count))
        made.append(id)
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let w = UIWindow(windowScene: scene)
        w.rootViewController = UIHostingController(rootView: NavigationStack { WorktreeCreatingView(id: id) }.environment(AppModel()))
        w.makeKeyAndVisible()
        window = w
        settle(0.6)
        return try XCTUnwrap(WorktreeCreations.shared.items[id])
    }

    /// Typed, and sent by a hardware keyboard's Return.
    private func send(_ text: String) throws {
        let field = try XCTUnwrap(field(in: window), "no composer")
        field.becomeFirstResponder()
        field.insertText(text)
        settle(0.1)
        field.hardwareReturn = true
        XCTAssertEqual(field.delegate?.textView?(field, shouldChangeTextIn: NSRange(location: 0, length: 0), replacementText: "\n"), false)
    }

    /// Keep creation pending until the follow-up has actually reached the
    /// field. The destination mounts empty and loads its draft on appear.
    private func followUp(_ before: (PastingTextView, String) -> Void = { _, _ in },
                          check: (PastingTextView) -> Void) throws {
        let pane = try XCTUnwrap(HerdrPane(JSONValue.parse(#"{"pane_id":"blank-\#(UUID().uuidString)","workspace_id":"w","tab_id":"t","agent":"claude"}"#)!))
        let agents = AgentsModel(backend: DirectBackend(base: URL(string: "http://127.0.0.1:1")!))
        var ready = false, opened = false
        let route = WorktreeCreations.shared.begin(
            title: "alma", agentName: "Claude", base: "", lazy: true,
            make: { _, _, _ in
                while !ready { try await Task.sleep(for: .milliseconds(10)) }
                return (pane.id, nil)
            },
            open: { id, text in
                if let text { AgentFleet([]).saveDraft(text, forScopedPane: id) }
                opened = true
            }, failedAway: { _ in })
        let id = String(route.dropFirst(AgentRoute.creatingPrefix.count))
        made.append(id)
        let c = try XCTUnwrap(WorktreeCreations.shared.items[id])
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let w = UIWindow(windowScene: scene)
        window = w
        defer {
            ready = true
            w.rootViewController = nil
            AgentComposerDrafts.save(pane.id, text: "", attachments: [], mac: MacScope.current)
        }
        w.rootViewController = UIHostingController(rootView: NavigationStack { WorktreeCreatingView(id: id) }.environment(AppModel()))
        w.makeKeyAndVisible()
        for _ in 0..<200 where field(in: w) == nil { settle(0.02) }
        try send("First")
        XCTAssertTrue(c.busy)
        let source = try XCTUnwrap(field(in: w))
        let prompt = try XCTUnwrap(PromptInfo(.object(["id": "p", "name": "Review", "content": "  😀 fix {{file}} on {{branch}}  "])))
        // A pick requests focus in the source field before the handover.
        w.makeKey()
        XCTAssertTrue(source.becomeFirstResponder())
        c.pickPrompt(prompt)
        for _ in 0..<200 where source.selectedRange.length != 8 { settle(0.02) }
        XCTAssertTrue(TextComposition.firstResponder === source)
        XCTAssertEqual(source.selectedRange, NSRange(location: 9, length: 8))
        before(source, pane.id)
        ready = true
        for _ in 0..<200 where !opened { settle(0.02) }
        XCTAssertTrue(opened)
        w.rootViewController = UIHostingController(rootView: AgentComposer(agents: agents, pane: pane, calls: AgentComposerCalls(),
                                                                          bound: .init(quotes: [], file: nil, editing: nil)))
        for _ in 0..<200 where field(in: w)?.text?.isEmpty != false { settle(0.02) }
        let target = try XCTUnwrap(field(in: w))
        XCTAssertTrue(target.isFirstResponder)
        check(target)
    }

    func testTypingInTheNewChatFillsTheSelectedFollowUpBlank() throws {
        try followUp { target in
            target.insertText("a.swift")
            XCTAssertEqual(target.text, "😀 fix a.swift on {{branch}}")
        }
    }

    func testMovingAwayFromTheBlankBeforeTheChatOpensKeepsItUnselected() throws {
        try followUp({ source, _ in source.selectedRange = NSRange(location: 0, length: 0) }) { target in
            XCTAssertEqual(target.text, "😀 fix {{file}} on {{branch}}")
            XCTAssertEqual(target.selectedRange.length, 0)
        }
    }

    func testTheFollowUpDoesNotReplaceANewerDraftInTheChat() throws {
        try followUp({ _, pane in AgentComposerDrafts.saveText(pane, "newer {{file}}", mac: MacScope.current) }) { target in
            XCTAssertEqual(target.text, "newer {{file}}")
            XCTAssertEqual(target.selectedRange.length, 0)
        }
    }

    func testTheFirstMessageFliesToItsBubble() throws {
        try XCTSkipIf(UIAccessibility.isReduceMotionEnabled)
        let c = try open(.success(("p9", nil)))
        try send("Fix the flaky test")
        XCTAssertEqual(c.pendingText, "Fix the flaky test")
        XCTAssertTrue(c.flight.hides(c.bubble), "it stood in the chat at once, with no way there")
        let from = try XCTUnwrap(c.flight.launch?.from)
        settle(0.12)
        let row = try XCTUnwrap(c.flight.row, "the words have no bubble to fly to")
        XCTAssertLessThan(row.rest.maxY, from.minY, "the bubble is up the page from the field")
        XCTAssertEqual(row.drawn.minY, row.rest.minY, accuracy: 1, "the bubble itself never moves")
    }

    /// Another after one that failed is another bubble, and flies too.
    func testTheNextAfterAFailureFliesToo() throws {
        try XCTSkipIf(UIAccessibility.isReduceMotionEnabled)
        let c = try open(.failure(AgentError(message: "branch exists")))
        try send("Fix the flaky test")
        let first = c.bubble
        settle(1.6)
        XCTAssertEqual(c.error, "branch exists")
        XCTAssertNil(c.flight.launch)
        try send("Try it on main")
        XCTAssertNotEqual(c.bubble, first)
        XCTAssertTrue(c.flight.hides(c.bubble))
        settle(0.12)
        XCTAssertNotNil(c.flight.row)
    }

    /// The agent's page takes over in place: drawn from one to the other,
    /// the keyboard handed on.
    func testThePageHandsOver() throws {
        var pane: String?
        var fades = false
        let c = try open(.success(("p9", nil))) { [weak self] in
            pane = $0
            func stack(_ v: UIViewController?) -> UINavigationController? {
                v as? UINavigationController ?? v?.children.lazy.compactMap { stack($0) }.first
            }
            fades = stack(self?.window?.rootViewController)?.view.layer.animation(forKey: kCATransition) != nil
        }
        try send("Fix the flaky test")
        XCTAssertTrue(field(in: window)?.isFirstResponder == true, "the keyboard stays up while the chat is made")
        settle(1.2)
        XCTAssertEqual(pane, "p9")
        XCTAssertTrue(fades)
        XCTAssertEqual(c.pendingText, "Fix the flaky test", "still drawn until the other page is there")
        XCTAssertNil(ComposerFocus.take("p8"))
        XCTAssertNil(ComposerFocus.take("@other/p9"))
        XCTAssertNotNil(ComposerFocus.take("p9"))
        XCTAssertNil(ComposerFocus.take("p9"), "given once")
    }
}
