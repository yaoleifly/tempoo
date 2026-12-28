import XCTest
@testable import Alma

/// #814: an ACP agent's title for a shell call is the whole script.
final class LongToolNameTests: XCTestCase {
    private func part(_ name: String, kind: String = "tool-") -> Part {
        var o: [String: JSONValue] = ["toolCallId": "c1", "state": "output-available", "toolName": .string(name),
                                      "input": .object(["command": .string(name)])]
        o["type"] = .string(kind == "tool-" ? "tool-" + name : kind)
        return Part(.object(o))
    }

    func testTheNameIsCutAndTheScriptIsKept() {
        let script = "cat > notes.md <<'EOF'\n" + String(repeating: "一行 and more 👩‍💻\n", count: 4000) + "EOF"
        for kind in ["tool-", "dynamic-tool"] {
            let p = part(script, kind: kind)
            let name = p.toolName ?? ""
            XCTAssertEqual(name.count, Part.nameMax + 1, kind)
            XCTAssertTrue(script.hasPrefix(name.dropLast()), kind)
            XCTAssertEqual(p.input["command"]?.string, script, kind)
            XCTAssertEqual(p.raw["toolName"]?.string, script, kind)
        }
        XCTAssertEqual(part("Bash").toolName, "Bash")
    }

    func testATitleKeepsItsDashes() {
        XCTAssertEqual(ToolRowLabel.spoken("scp -o StrictHostKeyChecking=no\n  a_b.txt"), "scp -o StrictHostKeyChecking=no a_b.txt")
        XCTAssertEqual(ToolRowLabel.spoken("mcp_list-files"), "mcp list files")
        XCTAssertLessThanOrEqual(ToolRowLabel.spoken(String(repeating: "ab ", count: 5000)).count, 160)
    }
}
