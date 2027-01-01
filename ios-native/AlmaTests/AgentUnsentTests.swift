import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// A message the agent never got goes back to its chat's field, also when
/// the next one was already being typed, or the chat was left before the
/// answer came (postmortem 559).
@MainActor
final class AgentUnsentTests: XCTestCase {
    /// Refuses every prompt, once `gate` opens.
    private final class RefusingBackend: Backend, @unchecked Sendable {
        @MainActor var open = false
        @MainActor var prompts: [String] = []
        var displayName: String { "fake" }
        var isEncrypted: Bool { true }
        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            let json = body.flatMap { try? JSONSerialization.jsonObject(with: $0) } as? [String: Any]
            guard json?["method"] as? String == "agent.prompt" else { return HTTPResponse(status: 200, headers: [:], body: Data("{}".utf8)) }
            let text = (json?["params"] as? [String: Any])?["text"] as? String ?? ""
            await MainActor.run { prompts.append(text) }
            while await !open { try await Task.sleep(for: .milliseconds(20)) }
            return HTTPResponse(status: 200, headers: [:], body: Data(#"{"error":{"message":"no such pane","code":"gone"}}"#.utf8))
        }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw RelayError.notConnected
        }
        func socket(path: String) async throws -> any BackendSocket { throw RelayError.notConnected }
        func shutdown() async {}
    }

    private final class Page: ObservableObject {
        @Published var shown = true
        @Published var editing: HerdrEdit?
        @Published var quotes: [AgentQuote] = []
    }

    private struct Host: View {
        @ObservedObject var page: Page
        let agents: AgentsModel
        let pane: HerdrPane
        var body: some View {
            VStack {
                Spacer()
                if page.shown {
                    AgentComposer(agents: agents, pane: pane, quotes: $page.quotes, editing: $page.editing, calls: AgentComposerCalls(),
                                  bound: .init(quotes: page.quotes, file: nil, editing: page.editing?.id))
                }
            }
        }
    }

    private let backend = RefusingBackend()
    private let page = Page()
    private var window: UIWindow!
    private var pane: HerdrPane!

    private func open() throws {
        pane = HerdrPane(JSONValue.parse(#"{"pane_id":"unsent-\#(UUID().uuidString)","workspace_id":"w1","tab_id":"t1","agent":"claude"}"#)!)!
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: Host(page: page, agents: AgentsModel(backend: backend), pane: pane))
        window.makeKeyAndVisible()
        spin()
    }

    override func tearDown() async throws {
        if let pane { AgentComposerDrafts.save(pane.id, text: "", attachments: [], mac: MacScope.current) }
        window?.isHidden = true
        window = nil
    }

    private func spin(_ s: TimeInterval = 0.3) { RunLoop.main.run(until: Date().addingTimeInterval(s)) }

    private func field() throws -> PastingTextView {
        func find(_ v: UIView) -> PastingTextView? { (v as? PastingTextView) ?? v.subviews.lazy.compactMap(find).first }
        return try XCTUnwrap(find(window))
    }

    private func type(_ words: String) throws {
        let tv = try field()
        XCTAssertTrue(tv.becomeFirstResponder())
        spin(0.1)
        tv.insertText(words)
        spin(0.1)
        XCTAssertEqual(tv.text, words)
    }

    /// As a hardware keyboard's Return.
    private func send() throws {
        let tv = try field()
        tv.hardwareReturn = true
        _ = tv.delegate?.textView?(tv, shouldChangeTextIn: tv.selectedRange, replacementText: "\n")
        for _ in 0..<50 where backend.prompts.isEmpty { spin(0.05) }
        XCTAssertEqual(try field().text, "")
    }

    private var draft: String { AgentComposerDrafts.load(pane.id, mac: MacScope.current).text }

    func testIntoAnEmptyField() throws {
        try open()
        try type("first message")
        try send()
        XCTAssertEqual(backend.prompts, ["first message"])
        XCTAssertEqual(draft, "")
        backend.open = true
        spin(0.5)
        XCTAssertEqual(try field().text, "first message")
    }

    /// A message taken back out of the queue has its files with it: a picture
    /// is a tile until it is here, then what it is, or its name without one.
    func testFilesComeBackWithTheWords() throws {
        try open()
        try type("and the next")
        AgentUnsent.giveBack(.init(text: "look at these", attachments: ["/d/uploads/1.png", "/d/uploads/9/a b.pdf"].map(AgentComposer.Attachment.init(sent:)), focuses: true),
                             to: pane.id, mac: MacScope.current)
        let back = AgentComposerDrafts.load(pane.id, mac: MacScope.current).attachments
        XCTAssertEqual(back.map(\.name), ["1.png", "a b.pdf"])
        XCTAssertEqual(back.map(\.fetches), [true, false])
        spin(0.5)
        XCTAssertEqual(try field().text, "look at these\nand the next")
        let kept = AgentComposerDrafts.load(pane.id, mac: MacScope.current).attachments
        XCTAssertEqual(kept.map(\.path), ["/d/uploads/1.png", "/d/uploads/9/a b.pdf"])
        XCTAssertEqual(kept.map(\.fetches), [false, false], "nothing to get it from here: its name")
        try send()
        XCTAssertEqual(backend.prompts, ["/d/uploads/1.png \"/d/uploads/9/a b.pdf\" look at these\nand the next"])
    }

    func testInFrontOfWhatWasTypedSince() throws {
        try open()
        try type("first message")
        try send()
        try type("and the next")
        backend.open = true
        spin(0.5)
        XCTAssertEqual(try field().text, "first message\nand the next")
        XCTAssertEqual(draft, "first message\nand the next")
        // Taken once.
        spin(0.3)
        XCTAssertEqual(try field().text, "first message\nand the next")
    }

    func testAChatLeftBeforeTheAnswerFindsItOnComingBack() throws {
        try open()
        try type("first message")
        try send()
        try type("and the next")
        page.shown = false
        spin()
        XCTAssertEqual(draft, "and the next")
        backend.open = true
        spin(0.5)
        XCTAssertEqual(draft, "first message\nand the next")
        XCTAssertTrue(AgentComposerDrafts.hasDraft(forScopedPane: pane.id))
        page.shown = true
        spin(0.5)
        XCTAssertEqual(try field().text, "first message\nand the next")
        XCTAssertNil(AgentUnsent.newest(pane.id, mac: MacScope.current))
    }

    func testAnEditKeepsTheFieldAndTheDraftTakesIt() throws {
        try open()
        try type("first message")
        try send()
        try type("and the next")
        page.editing = HerdrEdit(messageID: "u1", text: "an older one", quotes: [])
        spin()
        XCTAssertEqual(try field().text, "an older one")
        backend.open = true
        spin(0.5)
        XCTAssertEqual(try field().text, "an older one")
        page.shown = false
        spin()
        XCTAssertEqual(draft, "first message\nand the next")
    }

    func testFilesAndQuotes() {
        let id = "unsent-\(UUID().uuidString)"
        defer { AgentComposerDrafts.save(id, text: "", attachments: [], mac: nil) }
        let a = AgentComposer.Attachment(name: "a.txt", path: "/tmp/a.txt"), b = AgentComposer.Attachment(name: "b.txt", path: "/tmp/b.txt")
        AgentComposerDrafts.save(id, text: "next", attachments: [b], mac: nil)
        let quote = AgentQuote(cite: Cite(messageId: "m1", threadId: "t1", text: "the passage", prefix: "", suffix: ""), text: "the passage")
        AgentUnsent.giveBack(.init(text: "about this", attachments: [a], quotes: [quote], reason: "no"), to: id, mac: nil)
        let draft = AgentComposerDrafts.load(id, mac: nil)
        XCTAssertEqual(draft.text, HerdrQuote.compose(["the passage"], message: "about this") + "\nnext")
        XCTAssertEqual(draft.attachments.map(\.name), ["a.txt", "b.txt"])
        XCTAssertNotNil(AgentUnsent.newest(id, mac: nil))
        XCTAssertNil(AgentUnsent.newest(id, mac: "another-mac"))
        let given = AgentUnsent.last(id, mac: nil)
        XCTAssertEqual(given, AgentUnsent.newest(id, mac: nil))
        XCTAssertEqual(AgentUnsent.take(id, mac: nil).map(\.reason), ["no"])
        XCTAssertTrue(AgentUnsent.take(id, mac: nil).isEmpty)
        // Taken isn't in the field yet: the composer still knows of it.
        XCTAssertNil(AgentUnsent.newest(id, mac: nil))
        XCTAssertEqual(AgentUnsent.last(id, mac: nil), given)
    }
}
