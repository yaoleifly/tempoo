import XCTest
@testable import Alma

/// A file sent from the phone goes to the computer the chat runs on: left on
/// the one the phone is connected to, the agent can't open it
/// (postmortem/798).
@MainActor
final class HerdrUploadTests: XCTestCase {
    private final class Uploads: Backend, @unchecked Sendable {
        var asked: [URLComponents] = []
        var bytes = 0

        var displayName: String { "fake" }
        var isEncrypted: Bool { true }
        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            let c = URLComponents(string: path)!
            guard c.path == "/api/herdr/upload" else { return HTTPResponse(status: 404, headers: [:], body: Data()) }
            asked.append(c)
            bytes += body?.count ?? 0
            let whole = value("upload", c) == nil || value("done", c) == "1"
            let answer: JSONValue = whole ? .object(["path": "/far/uploads/a.png"]) : .object(["received": 1])
            return HTTPResponse(status: 200, headers: [:], body: answer.encoded())
        }
        func value(_ name: String, _ c: URLComponents) -> String? { c.queryItems?.first { $0.name == name }?.value }
        func values(_ name: String) -> [String?] { asked.map { value(name, $0) } }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw RelayError.notConnected
        }
        func socket(path: String) async throws -> any BackendSocket { throw RelayError.notConnected }
        func shutdown() async {}
    }

    func testOneRequestNamesTheComputer() async throws {
        let b = Uploads(), agents = AgentsModel(backend: b)
        let path = try await agents.upload(Data([1]), mimeType: "image/png", machine: "studio")
        XCTAssertEqual(path, "/far/uploads/a.png")
        _ = try await agents.upload(Data([1]), mimeType: "text/plain", name: "a+b &c.txt", machine: "studio")
        XCTAssertEqual(b.values("machine"), ["studio", "studio"])
        XCTAssertEqual(b.asked.last?.percentEncodedQuery, "name=a%2Bb%20%26c.txt&machine=studio")
    }

    /// As it was for a chat on the computer the phone is connected to.
    func testNoneForAChatRightThere() async throws {
        let b = Uploads(), agents = AgentsModel(backend: b)
        _ = try await agents.upload(Data([1]), mimeType: "image/png", machine: nil)
        _ = try await agents.upload(Data([1]), mimeType: "text/plain", name: "a.txt", machine: "")
        XCTAssertEqual(b.asked.map(\.string), ["/api/herdr/upload", "/api/herdr/upload?name=a.txt"])
    }

    func testEveryPartNamesTheComputer() async throws {
        let b = Uploads(), agents = AgentsModel(backend: b)
        let file = FileManager.default.temporaryDirectory.appendingPathComponent("up-\(UUID().uuidString).mp4")
        let size = 17 * 1024 * 1024
        try Data(count: size).write(to: file)
        defer { try? FileManager.default.removeItem(at: file) }
        _ = try await agents.upload(file: file, mimeType: "video/mp4", name: "clip.mp4", machine: "studio")
        XCTAssertEqual(b.values("machine"), ["studio", "studio", "studio"])
        XCTAssertEqual(b.values("offset"), ["0", "8388608", "16777216"])
        XCTAssertEqual(b.values("done"), [nil, nil, "1"])
        XCTAssertEqual(b.bytes, size)
    }

    /// A chat not made yet: its workspace says where, on its own computer.
    func testANewChatsFilesGoWhereItsWorkspaceIs() async throws {
        let here = Uploads(), studio = Uploads()
        func model(_ b: Uploads) -> AgentsModel {
            let m = AgentsModel(backend: b)
            m.devShow(.object([
                "workspaces": .array([
                    .object(["workspace_id": "hc:w1", "label": "alma", "machine": "mini"]),
                    .object(["workspace_id": "hc:w2", "label": "site"]),
                ]),
                "tabs": .array([]), "panes": .array([]),
            ]))
            return m
        }
        let fleet = AgentFleet([
            .init(id: "mac", title: "Mac mini", model: model(here), scope: nil),
            .init(id: "studio-id", title: "Studio", model: model(studio), scope: "studio-id"),
        ])
        for ws in fleet.snapshot.workspaces {
            _ = try await fleet.upload(Data([1]), mimeType: "image/png", for: ws)
        }
        XCTAssertEqual(here.values("machine"), ["mini", nil])
        XCTAssertEqual(studio.values("machine"), ["mini", nil])
    }
}
