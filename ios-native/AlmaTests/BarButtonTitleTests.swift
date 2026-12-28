import XCTest

/// A full bar (an iPhone Duo's rail, a narrow iPad list) folds its buttons
/// into the system's "…", and that menu leaves out a button whose label is
/// only a picture; an accessibilityLabel doesn't count. With every folded
/// button untitled the "…" opens nothing at all. It happened three times
/// (postmortem 446, 490, 643), so a bar button's label is a `Label`.
final class BarButtonTitleTests: XCTestCase {
    /// The label closures in `text`'s top-bar items that start with a bare
    /// picture, as line numbers.
    static func bare(in text: String) throws -> [Int] {
        let item = try NSRegularExpression(pattern: #"ToolbarItem(?:Group)?\s*\(placement:[^\n]*(?:topBar|primaryAction)[^\n{]*\{"#)
        let picture = try NSRegularExpression(pattern: #"([^\n{}]*)\{\s*(?://[^\n]*\n\s*)*Image\("#)
        let ns = text as NSString
        var lines = Set<Int>()
        for m in item.matches(in: text, range: NSRange(location: 0, length: ns.length)) {
            let open = m.range.location + m.range.length - 1
            var depth = 0, end = open
            while end < ns.length {
                let c = ns.character(at: end)
                if c == 123 { depth += 1 } else if c == 125 { depth -= 1; if depth == 0 { break } }
                end += 1
            }
            for p in picture.matches(in: text, range: NSRange(location: open + 1, length: max(0, end - open - 1))) {
                let head = ns.substring(with: p.range(at: 1)).trimmingCharacters(in: .whitespaces)
                guard head.hasSuffix("label:") || head.hasSuffix("else") || head.hasPrefix("Button(")
                    || head.hasPrefix("ShareLink(") || head.hasPrefix("NavigationLink(") else { continue }
                let at = p.range.location + p.range.length
                lines.insert(ns.substring(to: at).components(separatedBy: "\n").count)
            }
        }
        return lines.sorted()
    }

    func testEveryTopBarButtonHasATitle() throws {
        let sources = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent().deletingLastPathComponent()
            .appendingPathComponent("Alma")
        var offenders: [String] = []
        var scanned = 0
        let files = FileManager.default.enumerator(at: sources, includingPropertiesForKeys: nil)
        while let url = files?.nextObject() as? URL {
            guard url.pathExtension == "swift", let text = try? String(contentsOf: url, encoding: .utf8) else { continue }
            scanned += 1
            offenders += try Self.bare(in: text).map { "\(url.lastPathComponent):\($0)" }
        }
        XCTAssertGreaterThan(scanned, 100, "the sources weren't found")
        XCTAssertEqual(offenders, [], "a bar button needs a Label: the system's … drops a bare picture")
    }

    func testTheCheckItself() throws {
        XCTAssertEqual(try Self.bare(in: """
        ToolbarItem(placement: .topBarTrailing) {
            Button { go() } label: { Image(systemName: "plus") }
        }
        ToolbarItemGroup(placement: .topBarTrailing) {
            Button(action: go) { Image(systemName: "person") }
            Button { go() } label: {
                // Why.
                Image(systemName: "gear")
            }
            Button { go() } label: { Label { Text("Agents") } icon: { Image("HerdrMark") } }
            Button { go() } label: { Label("Add", systemImage: "plus") }
        }
        ToolbarItem(placement: .cancellationAction) {
            Button { close() } label: { Image(systemName: "xmark") }
        }
        """), [2, 5, 8])
    }
}
