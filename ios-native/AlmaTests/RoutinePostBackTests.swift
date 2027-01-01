import SwiftUI
import XCTest
@testable import Alma

/// Send to "…" on a reply in a routine's run (Chat/RoutinePostBack.swift).
@MainActor
final class RoutinePostBackTests: XCTestCase {
    private func chat(_ metadata: String) -> ChatThread {
        ChatThread(JSONValue.parse(Data(#"{"id":"run","title":"A","metadata":\#(metadata)}"#.utf8))!)!
    }

    func testOnlyARoutinesRunHasSomewhereToSend() {
        XCTAssertEqual(chat(#"{"isCron":true,"cronFor":"home"}"#).cronFor, "home")
        XCTAssertNil(chat(#"{"isCron":true}"#).cronFor)
        XCTAssertNil(chat(#"{"cronFor":"home"}"#).cronFor)
        XCTAssertNil(chat(#"{"isCron":true,"cronFor":"run"}"#).cronFor)
        XCTAssertNil(chat("{}").cronFor)
    }

    func testARunYouWroteInIsListedUnderItsConversation() {
        let quiet = chat(#"{"isCron":true,"cronFor":"home"}"#)
        XCTAssertTrue(quiet.isHidden)
        XCTAssertNil(quiet.nestParentId)
        let yours = chat(#"{"isCron":true,"cronFor":"home","cronFollowUp":true}"#)
        XCTAssertFalse(yours.isHidden)
        XCTAssertEqual(yours.nestParentId, "home")
        XCTAssertNil(yours.leadParentId, "not a Lead's chat: its replies still count as unread")

        let home = ChatThread(JSONValue.parse(Data(#"{"id":"home","title":"H","metadata":{}}"#.utf8))!)!
        let rows = ThreadGrouping.nested([yours, home])
        XCTAssertEqual(rows.map { "\($0.thread.id):\($0.depth):\($0.kids):\($0.isLead)" }, ["home:0:1:false", "run:1:0:false"])
        XCTAssertEqual(ThreadGrouping.foldLeads(rows, isFolded: { $0.isLead }, openId: nil).count, 2, "starts in sight")
        XCTAssertEqual(ThreadGrouping.foldLeads(rows, isFolded: { _ in true }, openId: nil).map(\.thread.id), ["home"])
    }

    func testItAsksForTheMessageAndSaysWhereItWent() async throws {
        let b = PostBackend(200, #"{"threadId":"home","messageId":"m2","already":false}"#)
        let to = try await AlmaAPI(backend: b).postBack(messageId: "m1")
        XCTAssertEqual(to, "home")
        XCTAssertEqual(b.asked, [#"POST /api/cron/post-back {"messageId":"m1"}"#])
    }

    func testEachRefusalSaysWhatToDo() async {
        let outdated = await why(404, "Cannot POST /api/cron/post-back")
        let gone = await why(404, #"{"error":"The conversation was deleted"}"#)
        let busy = await why(409, #"{"error":"busy"}"#)
        let other = await why(500, #"{"error":"database is locked"}"#)
        XCTAssertEqual(outdated, String(localized: "Update Alma on your computer to do this from here."))
        XCTAssertEqual(gone, String(localized: "The conversation was deleted"))
        XCTAssertEqual(busy, String(localized: "The conversation is busy, try again in a moment"))
        XCTAssertEqual(other, String(localized: "Couldn't send the reply"))
    }

    private func why(_ status: Int, _ body: String) async -> String? {
        do { _ = try await AlmaAPI(backend: PostBackend(status, body)).postBack(messageId: "m1"); return nil }
        catch { return error.localizedDescription }
    }

    func testStrip() throws {
        let states: [PostBackNotice] = [
            .sending, .sent(threadId: "home", name: "Morning news"), .sent(threadId: "home", name: nil),
            .failed(String(localized: "The conversation is busy, try again in a moment")),
        ]
        for dark in [false, true] {
            let r = ImageRenderer(content: VStack(spacing: 4) {
                ForEach(0 ..< states.count, id: \.self) { i in PostBackStrip(state: states[i]) { _ in } }
            }
            .frame(width: 390).padding(.vertical, 10).background(Theme.Surface.background)
            .environment(\.colorScheme, dark ? .dark : .light))
            r.scale = 2
            let image = try XCTUnwrap(r.uiImage)
            // Four one-line strips: none of them grew or fell away.
            XCTAssertEqual(image.size.height, 4 * 40 + 12 + 20, accuracy: 24)
            if let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] {
                try image.pngData()?.write(to: URL(fileURLWithPath: dir).appendingPathComponent("postback-\(dark ? "dark" : "light").png"))
            }
        }
    }
}

private final class PostBackend: Backend, @unchecked Sendable {
    let displayName = "Test"
    let isEncrypted = false
    private let lock = NSLock()
    private let status: Int
    private let answer: String
    private var _asked: [String] = []
    var asked: [String] { lock.withLock { _asked } }

    init(_ status: Int, _ answer: String) { self.status = status; self.answer = answer }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        lock.withLock { _asked.append("\(method) \(path) \(String(decoding: body ?? Data(), as: UTF8.self))") }
        return HTTPResponse(status: status, headers: [:], body: Data(answer.utf8))
    }

    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        throw URLError(.timedOut)
    }

    func socket(path: String) async throws -> any BackendSocket { throw URLError(.timedOut) }
    func shutdown() async {}
}
