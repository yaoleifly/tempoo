#if DEBUG
import Foundation

/// ALMA_DEV_SIDE_CHAT=1 (with ALMA_DEV_SCREEN=herdr or threads): a stand-in
/// Mac that keeps side chats and answers their questions a word at a time.
/// What it does not know goes to the stand-in Mac behind it.
final class FakeSideChatBackend: Backend, @unchecked Sendable {
    static var enabled: Bool { ProcessInfo.processInfo.environment["ALMA_DEV_SIDE_CHAT"] == "1" }

    private let behind: (any Backend)?
    private let lock = NSLock()
    private var made: [String: [String: JSONValue]] = [:]

    init(behind: (any Backend)?) { self.behind = behind }

    var displayName: String { behind?.displayName ?? "Mac mini" }
    var isEncrypted: Bool { true }

    /// What it answers with; another computer's says which it is, so a shot
    /// shows where the side chat ran, and links a file that is there.
    var reply: String {
        displayName == "Mac mini" ? Self.reply : "On \(displayName): " + Self.reply + "\n\nAll of it: [archive.md](/work/alma/archive.md)"
    }

    private func file(_ path: String) -> Data? {
        path.contains("archive.md") ? Data("# The archive\n\nFrom the disk of \(displayName).\n".utf8) : nil
    }

    static let reply = "Only the archive script: it writes to `build/` now, beside the script, "
        + "because the sandbox refuses `/tmp` on CI.\n\n- `scripts/archive.sh` has the new path\n- The workflow uploads from there"

    private static func answer(_ v: JSONValue, _ status: Int = 200) -> HTTPResponse {
        HTTPResponse(status: status, headers: ["content-type": "application/json"], body: v.encoded())
    }

    private func make(_ said: JSONValue?, copies: [String], side: [String: JSONValue], about: JSONValue? = nil) -> HTTPResponse {
        let id = "side-" + String(lock.withLock { made.count + 1 })
        let now = JSONValue.string(Date().ISO8601Format())
        var side = side
        side["run"] = said?["side"]?["run"] ?? false
        var meta: [String: JSONValue] = ["side": .object(side), "activePath": .array(copies.map(JSONValue.string))]
        if let about { meta["sideChat"] = about }
        let row: [String: JSONValue] = ["id": .string(id), "title": said?["title"] ?? "", "createdAt": now, "updatedAt": now, "metadata": .object(meta)]
        lock.withLock { made[id] = row }
        return Self.answer(.object(row), 201)
    }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        if let file = file(path) { return HTTPResponse(status: 200, headers: ["content-type": "text/markdown"], body: file) }
        let said = body.flatMap { JSONValue.parse($0) }
        let plain = String(path.prefix { $0 != "?" })
        switch (method, plain) {
        case ("GET", "/api/side-chats"):
            let parent = URLComponents(string: path)?.queryItems?.first { $0.name == "parent" }?.value
            let rows = lock.withLock { made.values }.filter { $0["metadata"]?["side"]?["parent"]?.string == parent }
            return Self.answer(.array(rows.map { row in
                var o = row["metadata"]?["side"]?.object ?? [:]
                for k in ["id", "title", "updatedAt"] { o[k] = row[k] }
                o["isGenerating"] = false
                return .object(o)
            }))
        case ("GET", "/api/models") where behind?.displayName != "Mac mini":
            return Self.answer(["data": [["id": "sonnet", "providerId": "dev", "providerName": "Claude", "name": "Sonnet"]]])
        case ("GET", "/api/settings") where behind?.displayName != "Mac mini":
            return Self.answer(["chat": ["defaultModel": "dev:sonnet"]])
        case ("GET", "/api/herdr/chat/context"):
            return Self.answer(["session_id": "s-1", "text": "# The session so far", "items": 2])
        case ("POST", "/api/threads"):
            guard let a = said?["sideChat"], let agent = SideAgent(a) else { break }
            return make(said, copies: [], side: ["parent": .string(agent.parent), "base": 0], about: a)
        case ("POST", _) where plain.hasSuffix("/branch"):
            let parent = plain.replacingOccurrences(of: "/api/threads/", with: "").replacingOccurrences(of: "/branch", with: "")
            return make(said, copies: ["c1", "c2"], side: ["parent": .string(parent), "base": 2])
        case ("POST", "/api/refs/snippets"):
            return Self.answer(["id": "s1", "uri": "alma://snippet/s1"], 201)
        default:
            let id = plain.replacingOccurrences(of: "/api/threads/", with: "")
            guard var row = lock.withLock({ made[id] }) else { break }
            switch method {
            case "GET":
                row["messages"] = []
                row["messagesTotal"] = 0
                row["messagesOffset"] = 0
            case "PUT":
                var meta = row["metadata"]?.object ?? [:]
                meta.merge(said?["metadata"]?.object ?? [:]) { _, new in new }
                row["metadata"] = .object(meta)
                lock.withLock { made[id] = row }
            case "DELETE":
                lock.withLock { made[id] = nil }
                return Self.answer(["success": true])
            default: break
            }
            return Self.answer(.object(row))
        }
        guard let behind else { return HTTPResponse(status: 404, headers: [:], body: Data(#"{"error":"Route not found"}"#.utf8)) }
        return try await behind.request(method, path, headers: headers, body: body)
    }

    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        guard let behind else { throw URLError(.unsupportedURL) }
        return try await behind.stream(method, path, headers: headers, body: body)
    }

    func socket(path: String) async throws -> any BackendSocket {
        if path.hasPrefix("/ws/threads") {
            return Wire { [weak self] wire, frame in self?.heard(frame, on: wire) }
        }
        guard let behind else { throw URLError(.unsupportedURL) }
        return try await behind.socket(path: path)
    }

    func shutdown() async {}

    private func heard(_ frame: JSONValue, on wire: Wire) {
        guard frame["type"]?.string == "generate_response", let turn = frame["data"], let id = turn["threadId"]?.string else { return }
        let n = String(UInt32.random(in: 1000...9999))
        func row(_ mid: String, _ role: String, _ text: String, _ meta: JSONValue, _ state: String = "done") -> JSONValue {
            ["id": .string(mid), "threadId": .string(id), "createdAt": .string(Date().ISO8601Format()), "metadata": meta,
             "message": ["role": .string(role), "parts": [["type": "text", "text": .string(text), "state": .string(state)]]]]
        }
        let words = turn["userMessage"]?["parts"]?.array?.compactMap { $0["text"]?.string }.joined() ?? ""
        let mine = turn["userMessageMetadata"]?["optimisticId"] ?? .null
        Task {
            wire.say(["type": "thread_generating", "data": ["threadId": .string(id), "isGenerating": true]])
            wire.say(["type": "message_added", "data": row("u" + n, "user", words, ["optimisticId": mine])])
            try? await Task.sleep(for: .milliseconds(500))
            let reply = self.reply, all = reply.split(separator: " ", omittingEmptySubsequences: false)
            wire.say(["type": "message_added", "data": row("a" + n, "assistant", String(all[0]), [:], "streaming")])
            for i in stride(from: 4, to: all.count, by: 4) {
                try? await Task.sleep(for: .milliseconds(60))
                wire.say(["type": "message_updated", "data": row("a" + n, "assistant", all[...i].joined(separator: " "), [:], "streaming")])
            }
            wire.say(["type": "message_updated", "data": row("a" + n, "assistant", reply, [:])])
            wire.say(["type": "thread_generating", "data": ["threadId": .string(id), "isGenerating": false]])
        }
    }

    private final class Wire: BackendSocket, @unchecked Sendable {
        let messages: AsyncStream<SocketMessage>
        private let out: AsyncStream<SocketMessage>.Continuation
        private let heard: @Sendable (Wire, JSONValue) -> Void
        init(_ heard: @escaping @Sendable (Wire, JSONValue) -> Void) {
            self.heard = heard
            (messages, out) = AsyncStream.makeStream()
        }
        func say(_ v: JSONValue) { out.yield(.text(String(decoding: v.encoded(), as: UTF8.self))) }
        func send(text: String) async throws { if let f = JSONValue.parse(text) { heard(self, f) } }
        func close() async { out.finish() }
    }
}
#endif
