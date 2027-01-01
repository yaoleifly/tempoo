import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// What a chat is asked can be answered in it, whatever drew the step that
/// asked (postmortem/782): in a personal or a bot's chat, in an ordinary one,
/// and by an agent whose tool has a name we don't know.
@MainActor
final class ComposerQuestionsTests: XCTestCase {
    private static var apps: [AppModel] = []
    private var window: UIWindow?

    override func tearDown() {
        window?.isHidden = true
        window = nil
        super.tearDown()
    }

    private func ask(_ id: String, thread: String?, questions: Int = 1, options: Int = 3) throws -> PendingQuestion {
        var o: [String: JSONValue] = [
            "requestId": .string(id), "source": "acp",
            "questions": .array((0..<questions).map { q in
                ["header": "City", "question": .string("Which city, day \(q + 1)?"),
                 "options": .array((0..<options).map { ["label": .string("City \($0)"), "description": "Two days, by train"] })]
            }),
        ]
        if let thread { o["threadId"] = .string(thread) }
        return try XCTUnwrap(PendingQuestion(.object(o)))
    }

    func testAChatIsAskedAllItWaitsOnAndNothingElse() throws {
        let all = [try ask("run", thread: "r"), try ask("own", thread: "t"), try ask("else", thread: "x"), try ask("none", thread: nil)]
        XCTAssertEqual(ComposerApprovals.waiting(all, threadId: "t").map(\.requestId), ["own"])
        XCTAssertEqual(ComposerApprovals.waiting(all, threadId: "t") { $0 == "r" }.map(\.requestId), ["own", "run"])
        XCTAssertTrue(ComposerApprovals.waiting(all, threadId: "quiet").isEmpty)
    }

    func testWhatWasWrittenIsKeptUntilTheQuestionIsOver() throws {
        let app = AppModel()
        Self.apps.append(app)
        let q = try ask("q", thread: "t", questions: 2)
        app.devSeedPending(questions: [q])
        XCTAssertEqual(app.questionDraft(q), [QuestionAnswer(), QuestionAnswer()])
        let half = [QuestionAnswer(selected: ["City 1"]), QuestionAnswer(custom: "Nara, by")]
        app.keepQuestionDraft(half, for: "q")
        XCTAssertEqual(app.questionDraft(q), half)
        app.devDeliverQuestion(.resolved(requestId: "q"))
        XCTAssertTrue(app.pendingQuestions.isEmpty)
        XCTAssertEqual(app.questionDraft(q), [QuestionAnswer(), QuestionAnswer()], "answered elsewhere: over")
    }

    func testTheRoomEndsShortOfTheHeader() {
        let room = QuestionRoom()
        XCTAssertNil(room.height(under: 0), "nothing measured: as tall as it is")
        room.ceiling = 120
        room.floor = 760
        XCTAssertEqual(room.height(under: 0), 760 - 8 - 120 - QuestionRoom.clear)
        XCTAssertEqual(room.height(under: 40), 760 - 8 - 120 - 40 - QuestionRoom.clear)
        room.floor = 330
        XCTAssertEqual(room.height(under: 60), 330 - 8 - 120 - 60, "little room: the capsule's too")
        room.floor = 130
        XCTAssertEqual(room.height(under: 40), 0)
    }

    func testInAChatThatDrawsNoSteps() async throws {
        try await card(personal: true, tool: "AskUserQuestion")
    }

    func testAnAgentsQuestionUnderAnotherName() async throws {
        try await card(personal: false, tool: "mcp__alma__ask")
    }

    func testAnOrdinaryChatsQuestion() async throws {
        try await card(personal: false, tool: "AskUserQuestion")
    }

    /// Twelve questions of four choices: the card scrolls, clear of the
    /// header, and Skip and Submit stay over the composer.
    func testALongOneStaysOnTheScreen() async throws {
        let (app, cv, id) = try await chat(personal: true, tool: "AskUserQuestion")
        app.devSeedPending(questions: [try ask("long", thread: id, questions: 12, options: 4)])
        try await Task.sleep(for: .seconds(1.5))
        let window = try XCTUnwrap(window)
        let bottom = cv.adjustedContentInset.bottom
        XCTAssertGreaterThan(bottom, window.bounds.height / 2, "it takes the room there is")
        XCTAssertLessThan(bottom, window.bounds.height - cv.adjustedContentInset.top, "and no more")
    }

    /// The room over the page's end grows by the card, and goes back once
    /// it is answered.
    private func card(personal: Bool, tool: String) async throws {
        let (app, cv, id) = try await chat(personal: personal, tool: tool)
        let before = cv.adjustedContentInset.bottom
        app.devSeedPending(questions: [try ask("q1", thread: id)])
        try await Task.sleep(for: .seconds(1.5))
        XCTAssertGreaterThan(cv.adjustedContentInset.bottom, before + 180, "no question over the composer")
        app.devDeliverQuestion(.resolved(requestId: "q1"))
        try await Task.sleep(for: .seconds(1.5))
        XCTAssertEqual(cv.adjustedContentInset.bottom, before, accuracy: 1, "gone once answered")
    }

    private func chat(personal: Bool, tool: String) async throws -> (AppModel, ChatListCollectionView, String) {
        let app = AppModel()
        Self.apps.append(app)
        let id = "question-\(personal)-\(tool)-\(name.hashValue)"
        let model = app.threadModel(for: id)
        let thread = try XCTUnwrap(ChatThread(["id": .string(id), "title": "Ask", "createdAt": "2026-12-20T10:00:00.000Z",
                                               "updatedAt": "2026-12-20T10:00:00.000Z", "isGenerating": true]))
        let said = try XCTUnwrap(ChatMessage(["id": "u", "threadId": .string(id), "createdAt": "2026-12-20T10:00:00.000Z",
                                              "message": ["role": "user", "parts": .array([["type": "text", "text": "Plan a trip"]])]]))
        let step = try XCTUnwrap(ChatMessage(["id": "a", "threadId": .string(id), "createdAt": "2026-12-20T10:00:01.000Z",
                                              "message": ["role": "assistant", "parts": .array([[
                                                  "type": .string("tool-" + tool), "toolCallId": "c1", "state": "input-available",
                                                  "input": ["questions": .array([["header": "City", "question": "Which city, day 1?"]])],
                                              ]])]]))
        model.devSeed(thread: thread, messages: [said, step], generating: true)
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(
            rootView: NavigationStack { ChatView(model: model).environment(\.personalChat, personal) }.environment(app))
        window.makeKeyAndVisible()
        self.window = window
        window.layoutIfNeeded()
        func list(in view: UIView) -> ChatListCollectionView? {
            (view as? ChatListCollectionView) ?? view.subviews.lazy.compactMap(list).first
        }
        let cv = try XCTUnwrap(list(in: window))
        try await Task.sleep(for: .seconds(2))
        return (app, cv, id)
    }
}
