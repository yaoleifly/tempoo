import XCTest
@testable import Alma

/// The same cases are in the desktop's folder_tree_test.go and Android's
/// FolderTreeTest.kt.
final class FolderTreeTests: XCTestCase {
    /// A tree as text: what is in a folder stands in.
    private func text(_ f: FolderTree, _ pad: String = "") -> String {
        f.folders.map { k in
            "\(pad)[\(k.name)]\(k.space.isEmpty ? "" : " @" + k.space) \(k.count)\n" + text(k, pad + "  ")
        }.joined() + f.rows.map { pad + $0 + "\n" }.joined()
    }

    private func check(_ name: String, _ rows: [FolderTree.Row], spaces: [FolderTree.Space] = [], byName: Bool = false, _ want: String, line: UInt = #line) {
        XCTAssertEqual(text(FolderTree.of(rows, spaces: spaces, byName: byName)), want, name, line: line)
    }

    func testTree() {
        check("folders beside conversations, from where they part", [
            .init(id: "a", dir: "/Users/me/code/app"),
            .init(id: "b", dir: "/Users/me/code/app/server"),
            .init(id: "c", dir: "/Users/me/code/site/"),
            .init(id: "d", dir: "/Users/me/code"),
        ], spaces: [.init(id: "w1", dir: "/Users/me/code/app"), .init(id: "w2", dir: "/Users/me/code/site")],
              "[code] 4\n  [app] @w1 2\n    [server] 1\n      b\n    a\n  [site] @w2 1\n    c\n  d\n")
        check("a shared way down is left out",
              [.init(id: "a", dir: "/home/me/code/app"), .init(id: "b", dir: "/home/me/code/site")],
              "[app] 1\n  a\n[site] 1\n  b\n")
        check("home is the top",
              [.init(id: "a", dir: "/Users/me"), .init(id: "b", dir: "/Users/me/code/app")],
              "[code/app] 1\n  b\na\n")
        check("folders outside home are named whole",
              [.init(id: "a", dir: "/Users/me/code/app"), .init(id: "b", dir: "/opt/tools/x"), .init(id: "c", dir: "/Users/me/code/site")],
              "[~/code] 2\n  [app] 1\n    a\n  [site] 1\n    c\n[/opt/tools/x] 1\n  b\n")
        check("one folder keeps its name",
              [.init(id: "a", dir: "/Users/me/code/app"), .init(id: "b", dir: "/Users/me/code/app")],
              "[app] 2\n  a\n  b\n")
        check("by name", [.init(id: "a", dir: "/x/Zed"), .init(id: "b", dir: "/x/alma")], byName: true,
              "[alma] 1\n  b\n[Zed] 1\n  a\n")
        check("a workspace with nothing in it stays", [.init(id: "a", dir: "/x/app")],
              spaces: [.init(id: "w1", dir: "/x/app"), .init(id: "w2", dir: "/x/new", empty: true), .init(id: "w3", dir: "/x/gone")],
              "[app] @w1 1\n  a\n[new] @w2 0\n")
        check("windows, whatever its slashes and capitals",
              [.init(id: "a", dir: #"C:\Users\Me\Code\App"#), .init(id: "b", dir: "c:/users/me/code/site"), .init(id: "c", dir: #"D:\work"#)],
              "[~\\Code] 2\n  [App] 1\n    a\n  [site] 1\n    b\n[D:\\work] 1\n  c\n")
        check("another machine is a row of its own",
              [.init(id: "r", dir: "/home/me/app", machine: "wsl-ubuntu"), .init(id: "a", dir: "/x/app"), .init(id: "s", machine: "wsl-ubuntu")],
              "[app] 1\n  a\n[wsl-ubuntu] 2\n  [app] 1\n    r\n  s\n")
        check("no folder known", [.init(id: "a"), .init(id: "b", dir: "somewhere")], "a\nb\n")
        check("nothing", [], "")
    }

    func testAround() {
        let f = FolderTree.of([.init(id: "a", dir: "/x/app/server"), .init(id: "b", dir: "/x/app"), .init(id: "c", dir: "/x/site"), .init(id: "d")])
        XCTAssertEqual(f.around("a"), ["|/x/app", "|/x/app/server"])
        XCTAssertEqual(f.around("d"), [])
        XCTAssertNil(f.around("x"))
    }
}
