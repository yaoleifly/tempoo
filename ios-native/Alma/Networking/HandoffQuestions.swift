// AskUserQuestion on the phone. The Mac raises a question while a turn is
// blocked on it; the phone learns about it over /ws/handoff/user-questions
// (frames `{type:"show", request}` / `{type:"resolved", decision}`), lists
// what is already pending over GET /api/handoff/user-questions, and answers
// with POST {requestId, response}. Same contract the desktop handoff uses.

import Foundation

struct UserQuestion: Sendable, Equatable, Identifiable {
    struct Option: Sendable, Equatable, Identifiable {
        var id: String { label }
        let label: String
        let description: String?
    }

    let id: Int
    let header: String
    let question: String
    let multiSelect: Bool
    let allowCustomAnswer: Bool
    let isSecret: Bool
    let options: [Option]

    init(_ json: JSONValue, index: Int) {
        id = index
        header = json["header"]?.string ?? ""
        question = json["question"]?.string ?? ""
        multiSelect = json["multiSelect"]?.bool ?? false
        allowCustomAnswer = json["allowCustomAnswer"]?.bool ?? true
        isSecret = json["isSecret"]?.bool ?? false
        options = (json["options"]?.array ?? []).compactMap { o in
            guard let label = o["label"]?.string, !label.isEmpty else { return nil }
            return Option(label: label, description: o["description"]?.string)
        }
    }
}

struct PendingQuestion: Sendable, Equatable, Identifiable {
    var id: String { requestId }
    let requestId: String
    let threadId: String?
    let toolCallId: String?
    let source: String
    let questions: [UserQuestion]

    init?(_ json: JSONValue) {
        guard let rid = json["requestId"]?.string else { return nil }
        requestId = rid
        threadId = json["threadId"]?.string
        toolCallId = json["metadata"]?["toolCallId"]?.string
        source = json["source"]?.string ?? ""
        questions = (json["questions"]?.array ?? []).enumerated().map { UserQuestion($1, index: $0) }
    }
}

struct QuestionAnswer: Sendable, Equatable {
    var selected: [String] = []
    var custom: String = ""
    var isAnswered: Bool { !selected.isEmpty || !custom.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }

    var json: JSONValue {
        var o: [String: JSONValue] = ["selected": .array(selected.map(JSONValue.string))]
        let c = custom.trimmingCharacters(in: .whitespacesAndNewlines)
        if !c.isEmpty { o["custom"] = .string(c) }
        return .object(o)
    }
}

/// A frame of /ws/handoff/user-questions or /ws/handoff/tool-approvals.
enum HandoffEvent: Sendable {
    case connected
    case show(JSONValue)
    case resolved(requestId: String)
    /// A chat's permission mode changed (ToolModes).
    case mode(threadId: String, mode: String)
}

/// Long-lived subscription to the Mac's pending questions (or tool
/// approvals). Reconnects like ThreadSocket; every (re)connect is followed
/// by a fresh GET so nothing raised while the socket was down is missed.
actor HandoffSocket {
    private let backend: any Backend
    private let path: String
    private var socket: (any BackendSocket)?
    private var loop: Task<Void, Never>?
    private var backoff: Task<Void, Never>?
    private var stopped = false
    private var subscribers: [UUID: AsyncStream<HandoffEvent>.Continuation] = [:]

    init(backend: any Backend, path: String) {
        self.backend = backend
        self.path = path
    }

    func events() -> AsyncStream<HandoffEvent> {
        let id = UUID()
        let (stream, c) = AsyncStream<HandoffEvent>.makeStream(bufferingPolicy: .unbounded)
        subscribers[id] = c
        c.onTermination = { [weak self] _ in Task { await self?.unsubscribe(id) } }
        return stream
    }

    private func unsubscribe(_ id: UUID) { subscribers[id] = nil }
    private func publish(_ e: HandoffEvent) { for c in subscribers.values { c.yield(e) } }

    func start() {
        guard loop == nil else { return }
        stopped = false
        loop = Task { [weak self] in await self?.run() }
    }

    func stop() async {
        stopped = true
        backoff?.cancel()
        backoff = nil
        loop?.cancel()
        loop = nil
        await socket?.close()
        socket = nil
    }

    func redialNow() { backoff?.cancel() }

    func kick() async {
        backoff?.cancel()
        await socket?.close()
    }

    /// A session that lasted this long ended because the link dropped (a
    /// tunnel teardown, a resume, a kick), not because the Mac refuses it:
    /// the next dial goes at once (ThreadSocket's rule). One that keeps
    /// ending sooner backs off.
    static let healthySession: Duration = .seconds(5)

    private func run() async {
        var delay: Double = 1
        while !stopped && !Task.isCancelled {
            do {
                let s = try await backend.socket(path: path)
                socket = s
                publish(.connected)
                let opened = ContinuousClock.now
                for await m in s.messages {
                    guard case .text(let text) = m, let json = JSONValue.parse(text) else { continue }
                    switch json["type"]?.string {
                    case "show":
                        if let r = json["request"] { publish(.show(r)) }
                    case "resolved":
                        if let rid = json["decision"]?["requestId"]?.string { publish(.resolved(requestId: rid)) }
                    case "mode":
                        if let id = json["threadId"]?.string, let mode = json["mode"]?.string { publish(.mode(threadId: id, mode: mode)) }
                    default:
                        break
                    }
                }
                socket = nil
                // A dropped link used to cost a flat second before the
                // redial even began, on top of the dial itself.
                if ContinuousClock.now - opened >= Self.healthySession { delay = 0 }
            } catch {
                socket = nil
            }
            guard !stopped else { return }
            if AppPresence.inBackground {
                await AppPresence.waitUntilActive()
                delay = 0
                continue
            }
            if delay > 0 {
                let seconds = delay
                let wait = Task { _ = try? await Task.sleep(for: .seconds(seconds)) }
                backoff = wait
                await wait.value
                backoff = nil
            }
            delay = delay == 0 ? 1 : min(delay * 2, 8)
        }
    }
}

extension AlmaAPI {
    /// Throws when the Mac did not answer OK, so a refresh can tell a failed
    /// read from "nothing is waiting" and keep the list it had.
    func pendingQuestions() async throws -> [PendingQuestion] {
        let r = try check(await backend.get("/api/handoff/user-questions"))
        return (r.json?.array ?? []).compactMap(PendingQuestion.init)
    }

    /// `answers` is index-aligned with the request's questions. Returns false
    /// when the Mac no longer has the question (answered elsewhere / timed out).
    func respond(to requestId: String, action: String, answers: [QuestionAnswer]?) async throws -> Bool {
        var response: [String: JSONValue] = ["action": .string(action)]
        if let answers { response["answers"] = .array(answers.map(\.json)) }
        let r = try await backend.post("/api/handoff/user-questions", json: ["requestId": .string(requestId), "response": .object(response)])
        return r.isOK
    }
}
