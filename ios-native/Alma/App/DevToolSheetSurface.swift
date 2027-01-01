#if DEBUG
import SwiftUI

/// What an agent changed, with no pairing (ALMA_DEV_SCREEN=toolsheet): an
/// edit of 40 lines, files of 600 and 2,900 written in one go and a
/// command's output, each in the chat's tool sheet, and 1,800 lines of git
/// diff in the agent dock.
struct DevToolSheetSurface: View {
    @State private var shown: Kind?
    private static let parts = made()
    @State private var dock = AgentDockModel(paneID: "p1", cwd: "/Users/me/alma", backend: DevGitBackend())

    enum Kind: String, CaseIterable, Identifiable {
        case edit, write, long, shell, git
        var id: String { rawValue }
    }

    var body: some View {
        VStack(spacing: 0) {
            ForEach(Kind.allCases) { kind in
                Button(kind.rawValue) { shown = kind }
                    .frame(maxWidth: .infinity, minHeight: 60)
            }
            Spacer()
        }
        .task {
            _ = Self.parts
            // ALMA_DEV_TOOLSHEET=<kind>: open at once, for shots without taps.
            shown = ProcessInfo.processInfo.environment["ALMA_DEV_TOOLSHEET"].flatMap(Kind.init)
        }
        .pageSheet(item: $shown) { kind in
            if kind == .git {
                AgentDockSheet(model: dock, title: "alma", tab: .git)
            } else if let part = Self.parts[kind] {
                ToolDetailSheet(part: part)
            }
        }
    }

    private static func made() -> [Kind: Part] {
        let code = code(2_900)
        func lines(_ n: Int) -> String { code.prefix(n).joined(separator: "\n") }
        func part(_ tool: String, _ input: JSONValue, _ output: JSONValue = "ok") -> Part {
            Part(["type": .string("tool-\(tool)"), "toolCallId": "c1", "state": "output-available", "input": input, "output": output])
        }
        let path: JSONValue = "/Users/me/alma/app/Rows.kt"
        let after = lines(40).replacingOccurrences(of: "i % 3", with: "i % 5")
            .replacingOccurrences(of: "ArrayList<String>()", with: "ArrayList<String>(at)")
        let found = code.prefix(900).enumerated().map { "app/Rows.kt:\($0):\($1.prefix(28))" }.joined(separator: "\n")
        return [
            .edit: part("Edit", ["file_path": path, "old_string": .string(lines(40)), "new_string": .string(after)]),
            .write: part("Write", ["file_path": path, "content": .string(lines(600))]),
            .long: part("Write", ["file_path": path, "content": .string(lines(2_900))]),
            .shell: part("Bash", ["command": "rg -n rows app"], ["stdout": .string(found), "stderr": "", "exitCode": 0]),
        ]
    }

    private static func code(_ count: Int) -> [String] {
        var out: [String] = []
        var n = 0
        while out.count < count {
            out += """
            /** Reads row \(n) of the list. */
            fun row\(n)(at: Int, name: String): List<String> {
                val out = ArrayList<String>()
                for (i in 0 until at) {
                    if (i % 3 == 0) out += "row \(n) of $name" // every third
                    else out.add(name.substring(0, minOf(name.length, i)))
                }
                return out
            }

            """.components(separatedBy: "\n")
            n += 1
        }
        return Array(out.prefix(count))
    }
}

private final class DevGitBackend: Backend, @unchecked Sendable {
    var displayName: String { "Mac mini" }
    var isEncrypted: Bool { true }

    private static let diff: String = {
        var out = "diff --git a/app/Rows.kt b/app/Rows.kt\n--- a/app/Rows.kt\n+++ b/app/Rows.kt\n"
        var old = 1, new = 1, made = 0
        while made < 1_800 {
            out += "@@ -\(old),40 +\(new),40 @@\n"
            for i in 0..<40 {
                switch i % 8 {
                case 2: out += "-    if (at % 3 == 0) out += \"row \(old) of $name\"\n"; old += 1
                case 3, 4: out += "+    if (at % 5 == 0) out.add(\"row \(new) of $name, after the change\") // every fifth\n"; new += 1
                default: out += "     val line\(made) = rows[at + \(i)].trim().take(40)\n"; old += 1; new += 1
                }
                made += 1
            }
            old += 60; new += 60
        }
        return out
    }()

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        func json(_ value: JSONValue, _ status: Int = 200) -> HTTPResponse {
            HTTPResponse(status: status, headers: ["content-type": "application/json"], body: value.encoded())
        }
        if path.hasPrefix("/api/workspaces/resolve-path") {
            return json(["id": "ws-alma", "name": "alma", "path": "/Users/me/alma"])
        } else if path.contains("/git/status") {
            return json(["isGitRepo": true, "branch": "main", "ahead": 0, "behind": 0, "staged": [], "conflicted": [], "untracked": [],
                         "unstaged": [["path": "app/Rows.kt", "status": "modified"]]])
        } else if path.contains("/git/diff") {
            return json(["diff": .string(Self.diff)])
        }
        return json(["error": "Route not found"], 404)
    }
    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        throw APIError(status: 404, message: "dev")
    }
    func socket(path: String) async throws -> any BackendSocket { throw APIError(status: 404, message: "dev") }
    func shutdown() async {}
}
#endif
