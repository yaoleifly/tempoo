import XCTest
@testable import Alma

/// Files an agent sends with `alma send file|photo …`, read from its shell
/// calls as server-go's SentFiles (internal/herdr/sent_test.go) and the
/// desktop's hdcSentFiles do. `~/…` stays as written: the Mac expands it.
final class HerdrSentTests: XCTestCase {
    func testSentFilesMirrorsTheServer() {
        let cases: [(String, [String])] = [
            (#"alma send file "/tmp/a b.pdf" "cap""#, ["/tmp/a b.pdf"]),
            (#"alma send photo /tmp/x.png && alma send file '/tmp/y.zip'"#, ["/tmp/x.png", "/tmp/y.zip"]),
            (#"~/.local/bin/alma send file ~/Downloads/r.pdf"#, ["~/Downloads/r.pdf"]),
            (#"alma send file relative.pdf"#, []),
            (#"echo alma send file /tmp/a.pdf"#, []),
            (#"alma send text hello"#, []),
            (#"alma send file --chat c1 /tmp/a.pdf"#, ["/tmp/a.pdf"]),
        ]
        for (cmd, want) in cases {
            XCTAssertEqual(HerdrSent.files(command: cmd), want, cmd)
        }
    }

    func testCommandsAroundTheSend() {
        XCTAssertEqual(HerdrSent.files(command: "cd /x && alma send file \"/Users/me/out/报告 (v2).pdf\" \"the report\""), ["/Users/me/out/报告 (v2).pdf"])
        XCTAssertEqual(HerdrSent.files(command: "make pdf; alma send document /tmp/r.pdf\nalma send video /tmp/v.mp4 | cat"), ["/tmp/r.pdf", "/tmp/v.mp4"])
        XCTAssertEqual(HerdrSent.files(command: "alma send file --text 'see this' /tmp/a\\ b.key"), ["/tmp/a b.key"])
        XCTAssertEqual(HerdrSent.files(command: "alma send file"), [])
        XCTAssertEqual(HerdrSent.files(command: "alma send file && ls /tmp"), [])
        XCTAssertEqual(HerdrSent.files(command: "xalma send file /tmp/a.pdf"), [])
    }

    func testWidget() {
        XCTAssertEqual(HerdrSent.sends(command: "alma send widget \"/tmp/w/sales.html\" Q3 sales && alma send file /tmp/r.pdf"),
                       [HerdrSent.Sent(path: "/tmp/w/sales.html", widget: true, title: "Q3 sales"), HerdrSent.Sent(path: "/tmp/r.pdf")])
        XCTAssertEqual(HerdrSent.files(command: "alma send widget '/tmp/w/chart.html'"), ["/tmp/w/chart.html"])
    }

    /// Where the command's output goes is no part of the widget's title.
    func testTitleWithoutRedirections() {
        for (cmd, title) in [
            (#"alma send widget "/tmp/demo.html" "交互预览标题" 2>&1"#, "交互预览标题"),
            (#"alma send widget /tmp/demo.html Q3 sales >/dev/null 2>&1"#, "Q3 sales"),
            (#"alma send widget /tmp/demo.html Q3 sales > /tmp/out.log"#, "Q3 sales"),
            (#"alma send widget /tmp/demo.html Q3 sales &>>/tmp/out.log && echo ok"#, "Q3 sales"),
            (#"alma send widget /tmp/demo.html Q3 sales 2>&1 | tail -1"#, "Q3 sales"),
            (#"alma send widget /tmp/demo.html Q3 sales &"#, "Q3 sales"),
            (#"2>/dev/null alma send widget /tmp/demo.html Top 10 </dev/null"#, "Top 10"),
            (#"alma send widget /tmp/demo.html "A > B & C < D" "2">&1"#, "A > B & C < D 2"),
        ] {
            XCTAssertEqual(HerdrSent.sends(command: cmd), [HerdrSent.Sent(path: "/tmp/demo.html", widget: true, title: title)], cmd)
        }
    }

    func testShellWords() {
        XCTAssertEqual(HerdrSent.shellWords(#"a "b \"c\" \$d \e" 'f\g'"#), ["a", #"b "c" $d \e"#, #"f\g"#])
        XCTAssertEqual(HerdrSent.shellWords("a&&b||c;d|e&f\ng"), ["a", "&&", "b", "||", "c", ";", "d", "|", "e", "&", "f", ";", "g"])
        XCTAssertEqual(HerdrSent.shellWords("a\\\nb \\ c \"\" x\\"), ["ab", " c", "", "x\\"])
    }

    func testOnlyAFinishedSuccessfulShellCallCounts() {
        func tool(name: String = "Bash", done: Bool = true, isError: Bool = false) -> HerdrToolCall {
            HerdrToolCall(["id": "t1", "name": .string(name), "done": .bool(done), "is_error": .bool(isError),
                           "input": ["command": "alma send file /tmp/a.pdf"]])!
        }
        XCTAssertEqual(HerdrSent.files(tool()), ["/tmp/a.pdf"])
        XCTAssertEqual(HerdrSent.files(tool(done: false)), [])
        XCTAssertEqual(HerdrSent.files(tool(isError: true)), [])
        XCTAssertEqual(HerdrSent.files(tool(name: "Read")), [])
    }

    private func ran(_ command: String, _ result: String, name: String = "Bash", done: Bool = true, isError: Bool = false) -> [HerdrSent.Sent] {
        HerdrToolCall(["id": "t1", "name": .string(name), "done": .bool(done), "is_error": .bool(isError),
                       "input": ["command": .string(command)], "result": .string(result)])!.sent
    }

    /// The line `alma send` prints says what was sent, whatever the command
    /// line looks like: a PDF sent with `"$A" send file` had no card, and
    /// was not under Artifacts.
    func testWhatTheSendPrinted() {
        let file = " to the user: it shows in their Alma chat as a file they can open."
        let widget = " to the user: their Alma chat draws it as a live widget."
        let pdf = "/Users/me/out/赞助方案（12 月版）.pdf"
        let sent = [HerdrSent.Sent(path: pdf)]
        XCTAssertEqual(ran("A=$(command -v alma || echo ~/.local/bin/alma); \"$A\" send file \"\(pdf)\" \"方案\"; echo \"exit $?\"",
                           "✅ Sent \(pdf)\(file)\nexit 0"), sent)
        XCTAssertEqual(ran("bash deliver.sh", "made it\r\n✅ Sent \(pdf)\(file)\r\n"), sent)
        XCTAssertEqual(ran("bash deliver.sh", "✅ Sent \(pdf)\(file)", name: "exec"), sent)
        // Sent, then a later step failed.
        XCTAssertEqual(ran("alma send file \"$F\" && false", "✅ Sent \(pdf)\(file)", isError: true), sent)
        XCTAssertEqual(ran("bash deliver.sh", "✅ Sent \(pdf)\(file)", done: false), [])
        // Not a line of its own, not a path, not sent.
        XCTAssertEqual(ran("grep -rn Sent .", "a.txt:3:✅ Sent \(pdf)\(file)"), [])
        XCTAssertEqual(ran("bash deliver.sh", "✅ Sent r.pdf\(file)"), [])
        XCTAssertEqual(ran("bash deliver.sh", "✅ Sent text to their Alma chat"), [])
        // An older CLI's words leave it to the command line.
        XCTAssertEqual(ran("alma send file /tmp/r.pdf", "✅ Sent r.pdf\(file)"), [HerdrSent.Sent(path: "/tmp/r.pdf")])
        // A widget has its title from the command, and is drawn only when
        // the command sent one.
        let page = "✅ Sent /tmp/w.html\(widget)"
        XCTAssertEqual(ran("alma send widget /tmp/w.html Q3 sales", page), [HerdrSent.Sent(path: "/tmp/w.html", widget: true, title: "Q3 sales")])
        XCTAssertEqual(ran("\"$A\" send widget \"$W\"", page), [HerdrSent.Sent(path: "/tmp/w.html", widget: true)])
        XCTAssertEqual(ran("cat notes.txt", page), [HerdrSent.Sent(path: "/tmp/w.html")])
    }

    func testRouteKeepsTheWholePath() throws {
        let url = HerdrSent.url(pane: "p1", path: "~/out/C++ & co=1.pdf")
        XCTAssertTrue(url.hasPrefix("/api/herdr/sent?"), url)
        XCTAssertFalse(url.contains("+"), url)
        let items = try XCTUnwrap(URLComponents(string: url)?.queryItems)
        XCTAssertEqual(items.first { $0.name == "pane" }?.value, "p1")
        XCTAssertEqual(items.first { $0.name == "path" }?.value, "~/out/C++ & co=1.pdf")
        XCTAssertEqual(HerdrSent.name("/Users/me/out/报告.pdf"), "报告.pdf")
        XCTAssertEqual(HerdrSent.name(#"C:\Users\me\r.pdf"#), "r.pdf")
    }
}
