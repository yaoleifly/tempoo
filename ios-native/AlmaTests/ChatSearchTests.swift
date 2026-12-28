import XCTest
@testable import Alma

final class ChatSearchTests: XCTestCase {
    /// One character of each kind there is, among them all that have a case,
    /// a second spelling or a hold on their neighbour.
    private static let pieces = [
        "a", "A", "b", "Z", "z", "i", "I", "k", "K", "s", "S", "f", "0", "9", " ", "-", "_", "/", ".", "\n", "\t", "@", "[", "`", "{",
        "é", "e\u{301}", "É", "ß", "ẞ", "ss", "ſ", "\u{212A}", "ı", "İ", "ﬁ", "fi", "µ", "μ", "Μ", "Å", "\u{212B}", "ø", "·", "°", "\u{AD}", "\u{A0}",
        "优", "化", "化优", "語", "が", "か", "か\u{3099}", "カ", "ガ", "ｶ", "っ", "つ", "ー", "한", "하", "ᄒ", "ᅡ", "ᆫ", "글", "가", "ㄱ", "\u{302A}",
        "，", "：", "？", "Ａ", "ａ", "１", "1", "、", "。", "「", "\u{3000}", "…", "—", "“", "’", "→", "↚", "←", "←\u{338}", "Ⅳ", "ⅳ", "Ⓐ", "ⓐ", "✅", "■",
        "🚀", "👍", "👍🏽", "🇨🇳", "🇨", "🇳", "👨‍👩‍👧", "👨", "👩", "\u{200D}", "⚠️", "⚠", "\u{FE0F}", "🅰", "Д", "д", "Ω", "ω", "ς", "σ", "א", "ا", "ก", "กิ", "\r\n", "\r",
        "\u{200B}", "\u{2028}", "\u{202E}", "𠀀", "Ꙁ", "ꙁ", "Ａ１", "㈱", "㎏", "가", "\u{F900}", "豈",
    ]

    /// Every pair of them as words, in every title made of three.
    func testFindsWhatTheSystemFinds() {
        var rng = SystemRandomNumberGenerator()
        var wrong: [String] = []
        var found = 0
        func check(_ words: String, _ title: String) {
            let system = title.localizedCaseInsensitiveContains(words)
            if system { found += 1 }
            if SearchWords(words).isIn(title) != system, wrong.count < 12 {
                wrong.append("\(words.debugDescription) in \(title.debugDescription): \(!system), the system says \(system)")
            }
        }
        for a in Self.pieces {
            for b in Self.pieces {
                check(a, b)
                check(a, a + b)
                check(a, b + a)
                check(a + b, "x" + a + b + "y")
                check(a, b + a + Self.pieces.randomElement(using: &rng)!)
            }
        }
        for _ in 0..<20_000 {
            let title = (0..<Int.random(in: 0...9)).map { _ in Self.pieces.randomElement(using: &rng)! }.joined()
            let words = (0..<Int.random(in: 1...2)).map { _ in Self.pieces.randomElement(using: &rng)! }.joined()
            check(words, title)
        }
        XCTAssertEqual(wrong, [])
        XCTAssertGreaterThan(found, 10_000)
    }

    /// Most titles must not need the system, or a search is slow again.
    /// To the system １, ❶, 〡 and 1 are the same digit. No character that is
    /// compared here may mean another one: each of them is looked for among
    /// the plain letters, and each of those among all of them.
    func testNoCharacterMeansAnother() {
        var all: [String] = []
        for v in UInt32(0x20)...0x1FFFF {
            guard let u = Unicode.Scalar(v) else { continue }
            let s = String(Character(u))
            if Array(s.utf8).withUnsafeBufferPointer(SearchWords.isPlain) { all.append(s) }
        }
        XCTAssertGreaterThan(all.count, 40_000)
        let letters = all.filter { $0.utf8.count == 1 }, others = all.filter { $0.utf8.count > 1 }
        let ascii = letters.joined(separator: "\n"), rest = others.joined(separator: "\n")
        XCTAssertEqual(others.filter { ascii.localizedCaseInsensitiveContains($0) }, [])
        XCTAssertEqual(letters.filter { rest.localizedCaseInsensitiveContains($0) }, [])
    }

    func testOrdinaryTitlesAreComparedHere() {
        for s in ["Fix the login page (#442)", "优化 iOS 列表的滚动性能", "設定を見直す、もう一度。", "한국어 제목", "Deploy → prod ✅ 🚀", "“引号”与——破折号…：好"] {
            XCTAssertTrue(Array(s.utf8).withUnsafeBufferPointer(SearchWords.isPlain), s)
        }
        for s in ["café", "straße", "Ａ", "⚠️", "👍🏽", "🇨🇳", "か\u{3099}", "Привет"] {
            XCTAssertFalse(Array(s.utf8).withUnsafeBufferPointer(SearchWords.isPlain), s)
        }
    }

    /// Turkish has two pairs of I: there the system answers.
    func testTurkishKeepsItsOwnI() {
        XCTAssertTrue(SearchWords("i", locale: Locale(identifier: "en_US")).isIn("I"))
        XCTAssertEqual(SearchWords("i", locale: Locale(identifier: "tr_TR")).isIn("I"), "I".localizedCaseInsensitiveContains("i"))
        XCTAssertFalse(SearchWords("").isIn("a"))
    }

    // MARK: Projects

    private func workspace(_ id: String, _ name: String, parent: String? = nil) -> Workspace {
        var w: [String: JSONValue] = ["id": .string(id), "name": .string(name), "path": .string("/w/" + id)]
        if let parent { w["parentWorkspaceId"] = .string(parent) }
        return Workspace(.object(w))!
    }

    private func chat(_ id: String, _ title: String, in workspace: String? = nil) -> ChatThread {
        var t: [String: JSONValue] = ["id": .string(id), "title": .string(title)]
        if let workspace { t["workspaceId"] = .string(workspace) }
        return ChatThread(.object(t))!
    }

    func testAChatIsFoundByItsProjectToo() {
        let projects = ThreadProjects([
            workspace("a", "Alma"), workspace("a1", "tmp-1", parent: "a"), workspace("a2", "tmp-2", parent: "a1"),
            workspace("m", "Magpie"), workspace("lost", "Alma copy", parent: "gone"),
            workspace("x", "Round", parent: "y"), workspace("y", "Round", parent: "x"),
        ])
        let chats = [
            chat("1", "Fix it", in: "a"), chat("2", "Fix it", in: "a2"), chat("3", "Fix it", in: "m"), chat("4", "alma, again", in: "m"),
            chat("5", "Fix it", in: "lost"), chat("6", "Fix it", in: "nowhere"), chat("7", "Fix it"), chat("8", "tmp-1 is my name", in: "x"),
        ]
        XCTAssertEqual(chats.map { projects.project(for: $0)?.id }, ["a", "a", "m", "m", nil, nil, nil, "x"])
        XCTAssertEqual(chats.filter(ChatSearch("ALMA", projects: projects).finds).map(\.id), ["1", "2", "4"])
        XCTAssertEqual(chats.filter(ChatSearch("tmp-1", projects: projects).finds).map(\.id), ["8"])
        XCTAssertEqual(chats.filter(ChatSearch("alma").finds).map(\.id), ["4"])
    }

    /// A letter typed goes over every chat: it once went over every workspace
    /// for each of them, a third of a second with these numbers.
    @MainActor func testALetterIsFarBelowAFrame() {
        let projects = ThreadProjects((0..<422).map { workspace("w\($0)", "Project \($0)", parent: $0 % 3 == 0 ? "w\($0 / 3)" : nil) })
        let chats = (0..<8_500).map { chat("t\($0)", $0 % 2 == 0 ? "优化第 \($0) 个页面的性能和内存占用" : "Look into the crash of build \($0) on launch", in: $0 % 6 == 0 ? nil : "w\($0 % 422)") }
        for words in ["a", "xylophone", "优化"] {
            let best = (0..<5).map { _ in
                let t = CACurrentMediaTime()
                XCTAssertGreaterThanOrEqual(chats.filter(ChatSearch(words, projects: projects).finds).count, words == "xylophone" ? 0 : 4_000)
                return (CACurrentMediaTime() - t) * 1_000
            }.min()!
            print("SEARCH \(words) \(best) ms")
            // A debug build on a busy Mac; a release build takes under 2.
            XCTAssertLessThan(best, 80, words)
        }
    }
}
