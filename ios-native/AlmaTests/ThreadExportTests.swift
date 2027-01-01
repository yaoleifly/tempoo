import XCTest
@testable import Alma

/// The same cases as Android's ThreadExportTest.kt and the desktop's
/// ex_thread_export_test.go.
final class ThreadExportTests: XCTestCase {
    private func message(_ role: String, _ parts: String) throws -> ChatMessage {
        let json = try XCTUnwrap(JSONValue.parse(#"{"id":"m-\#(role)","threadId":"t1","message":{"id":"m-\#(role)","role":"\#(role)","parts":\#(parts)}}"#))
        return try XCTUnwrap(ChatMessage(json))
    }

    private func chat() throws -> [ChatMessage] {
        let long = String(repeating: "x", count: ThreadExport.toolOutputMax + 5)
        let name = String(repeating: "n", count: 1200)
        return [
            try message("system", #"[{"type":"text","text":"Rules"}]"#),
            try message("user", #"[{"type":"text","text":" Why does it fail? "},{"type":"file","mediaType":"image/png","filename":"shot.png","url":"data:image/png;base64,AAAA"},{"type":"file","mediaType":"text/plain","url":"https://example.com/a.txt"}]"#),
            try message("assistant", #"[{"type":"step-start"},{"type":"reasoning","text":"Look at the log."},"#
                + #"{"type":"tool-Bash","toolCallId":"c1","state":"output-available","input":{"list":[1,{}],"command":"make a/b"},"output":"\#(long)"},"#
                + #"{"type":"dynamic-tool","toolName":"\#(name)","toolCallId":"c2","state":"output-error","input":{},"errorText":"no `such` file"},"#
                + #"{"type":"text","text":"It needs ``` fixed."}]"#),
        ]
    }

    func testWordsOnly() throws {
        XCTAssertEqual(ThreadExport.markdown(title: " Fix it ", try chat(), full: false),
                       "# Fix it\n\n## You\n\nWhy does it fail?\n\n## Assistant\n\nIt needs ``` fixed.\n")
        XCTAssertEqual(ThreadExport.markdown(title: "", try chat(), full: false).prefix(6), "## You")
    }

    func testEveryPart() throws {
        let got = ThreadExport.markdown(title: "Fix it", try chat(), full: true)
        let name = String(repeating: "n", count: 1200)
        let want = "# Fix it\n\n## You\n\nWhy does it fail?\n\nFile: shot.png\n\n[text/plain](https://example.com/a.txt)\n\n## Assistant\n\n"
            + "<details>\n<summary>Thinking</summary>\n\nLook at the log.\n\n</details>\n\n"
            + "**Tool: Bash**\n\n```json\n{\n  \"command\": \"make a/b\",\n  \"list\": [\n    1,\n    {}\n  ]\n}\n```\n\nOutput:\n\n```\n"
            + String(repeating: "x", count: ThreadExport.toolOutputMax) + "\n… (5 more characters)\n```\n\n"
            + "**Tool: \(name)**\n\n```json\n{}\n```\n\nError:\n\n```\nno `such` file\n```\n\nIt needs ``` fixed.\n"
        XCTAssertEqual(got, want)
    }

    /// A fence is longer than any run of backticks in what it holds.
    func testFence() throws {
        let m = try message("assistant", #"[{"type":"tool-Read","toolCallId":"c1","state":"output-available","input":null,"output":"a ```` b"}]"#)
        XCTAssertEqual(ThreadExport.markdown(title: "", [m], full: true), "## Assistant\n\n**Tool: Read**\n\nOutput:\n\n`````\na ```` b\n`````\n")
    }

    func testFileName() throws {
        for (title, want) in [("Fix: the build / again", "Fix the build again.md"), ("  ", "Conversation.md"), ("..hidden", "hidden.md"),
                              ("对话：一\n二", "对话：一 二.md"), (String(repeating: "长", count: 90), String(repeating: "长", count: 80) + ".md")] {
            XCTAssertEqual(ThreadExport.fileName(title), want)
        }
        let url = try ThreadExport.write("words\n", title: "a/b")
        XCTAssertEqual(url.lastPathComponent, "a b.md")
        XCTAssertEqual(try String(contentsOf: url, encoding: .utf8), "words\n")
    }
}
