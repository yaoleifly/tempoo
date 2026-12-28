import Foundation

/// The Tree workspace style: the conversations under the folders they are
/// really in, as a file tree shows them (Discord: 许浩然). The desktop has
/// the same rules in internal/herdr/folder_tree.go, Android in
/// agents/FolderTree.kt; their tests hold the same cases.
struct FolderTree: Equatable {
    /// One conversation to place: its row's id, and the folder its agent is
    /// in on `machine` ("" for this computer).
    struct Row: Equatable {
        var id: String
        var dir = ""
        var machine = ""
    }

    /// A workspace, whose own folder in the tree answers its menu. One with
    /// no conversation (`empty`) keeps its folder in the tree.
    struct Space: Equatable {
        var id: String
        var dir = ""
        var machine = ""
        var empty = false
    }

    /// What its fold is remembered by.
    var key = ""
    /// Folders that only lead to one other are drawn as one ("workspace/projects").
    var name = ""
    /// Set on another machine's own row, which has no path.
    var machine = ""
    /// The workspace whose folder this is, or empty.
    var space = ""
    var folders: [FolderTree] = []
    /// The conversations right in it, in the order given.
    var rows: [String] = []
    /// The conversations in it and below.
    var count = 0

    /// The tree of `rows`: the folders and conversations at its top are the
    /// returned folder's. `byName` sorts folders by name; otherwise they
    /// stand in the order their first conversation or workspace came.
    ///
    /// The way down that every conversation shares is left out, so the first
    /// rows are where they part. A conversation whose folder isn't known is
    /// at the top.
    static func of(_ rows: [Row], spaces: [Space] = [], byName: Bool = false) -> FolderTree {
        var trees: [Machine] = []
        func on(_ machine: String) -> Machine {
            if let t = trees.first(where: { $0.name == machine }) { return t }
            let t = Machine(machine)
            trees.append(t)
            return t
        }
        for r in rows {
            let t = on(r.machine)
            if let n = t.at(r.dir, add: true) { n.rows.append(r.id) } else { t.loose.append(r.id) }
        }
        for s in spaces where s.empty { on(s.machine).at(s.dir, add: true)?.keep = true }
        for s in spaces {
            if let n = on(s.machine).at(s.dir, add: false), n.space.isEmpty { n.space = s.id }
        }
        var top = FolderTree()
        for t in trees where t.name.isEmpty { t.fill(&top, byName: byName) }
        // Each other machine is a row of its own.
        for t in trees where !t.name.isEmpty && !(t.root.kids.isEmpty && t.loose.isEmpty) {
            var f = FolderTree(key: t.name, name: t.name, machine: t.name)
            t.fill(&f, byName: byName)
            top.folders.append(f)
        }
        top.total()
        return top
    }

    /// The keys of the folders that hold a row, from the top; nil when it
    /// isn't in the tree.
    func around(_ id: String) -> [String]? {
        if rows.contains(id) { return [] }
        for f in folders {
            if let inside = f.around(id) { return [f.key] + inside }
        }
        return nil
    }

    @discardableResult
    private mutating func total() -> Int {
        count = rows.count
        for i in folders.indices { count += folders[i].total() }
        return count
    }

    // MARK: Paths

    private struct Split {
        /// What the path hangs from: "/", "C:", `\\server\share` or "~".
        var root: String
        var segs: [String]
        var windows = false
        var isShare: Bool { root.hasPrefix(#"\\"#) }
    }

    /// Takes a folder's path apart; nil for what is no full path.
    private static func split(_ dir: String) -> Split? {
        let dir = dir.trimmingCharacters(in: .whitespacesAndNewlines)
        let head = Array(dir.utf8.prefix(2))
        var out: Split
        var rest = Substring(dir)
        if head.count == 2, head[1] == UInt8(ascii: ":"), (UInt8(ascii: "a")...UInt8(ascii: "z")).contains(head[0] | 0x20) {
            out = Split(root: dir.prefix(1).uppercased() + ":", segs: [], windows: true)
            rest = dir.dropFirst(2)
        } else if dir.hasPrefix(#"\\"#) {
            let parts = dir.split(whereSeparator: { $0 == "/" || $0 == "\\" }).map(String.init)
            guard parts.count >= 2 else { return nil }
            out = Split(root: #"\\"# + parts[0] + #"\"# + parts[1], segs: Array(parts.dropFirst(2)), windows: true)
            out.segs.removeAll { $0 == "." }
            return out
        } else if dir.hasPrefix("/") {
            out = Split(root: "/", segs: [])
        } else if dir == "~" || dir.hasPrefix("~/") {
            out = Split(root: "~", segs: [])
            rest = dir.dropFirst()
        } else {
            return nil
        }
        let windows = out.windows
        out.segs = rest.split(whereSeparator: { $0 == "/" || windows && $0 == "\\" }).map(String.init).filter { $0 != "." }
        return out
    }

    /// Whether a path is a home folder, and whether it is above one: both
    /// too common to be worth a row.
    private static func home(_ path: String) -> (home: Bool, above: Bool) {
        guard let p = split(path) else { return (false, path.isEmpty) }
        guard let first = p.segs.first else { return (p.root == "~", p.root != "~") }
        if p.root == "~" || p.isShare { return (false, false) }
        if p.windows ? same(first, "Users") : (first == "Users" || first == "home") {
            return (p.segs.count == 2, p.segs.count == 1)
        }
        return (!p.windows && first == "root" && p.segs.count == 1, false)
    }

    /// A full path as a top row says it: the home folder as ~.
    private static func title(_ path: String) -> String {
        guard let p = split(path), let first = p.segs.first, !p.isShare, p.root != "~" else { return path }
        let skip: Int
        if p.windows ? same(first, "Users") : (first == "Users" || first == "home") {
            skip = 2
        } else {
            skip = !p.windows && first == "root" ? 1 : 0
        }
        guard skip > 0, p.segs.count >= skip else { return path }
        return (["~"] + p.segs.dropFirst(skip)).joined(separator: p.windows ? #"\"# : "/")
    }

    private static func same(_ a: String, _ b: String) -> Bool { a.lowercased() == b.lowercased() }

    // MARK: Building

    private final class Node {
        let seg: String
        let path: String
        var space = ""
        /// An empty workspace's folder.
        var keep = false
        var kids: [Node] = []
        var rows: [String] = []

        init(_ seg: String, _ path: String) {
            self.seg = seg
            self.path = path
        }

        func kid(_ seg: String, _ path: String, fold: Bool, add: Bool) -> Node? {
            if let k = kids.first(where: { $0.seg == seg || fold && FolderTree.same($0.seg, seg) }) { return k }
            guard add else { return nil }
            let k = Node(seg, path)
            kids.append(k)
            return k
        }
    }

    /// One computer's folders, and its conversations in none known.
    private final class Machine {
        let name: String
        let root = Node("", "")
        var windows = false
        var loose: [String] = []

        init(_ name: String) { self.name = name }

        /// `dir`'s place, made when it isn't there yet and `add` says so.
        func at(_ dir: String, add: Bool) -> Node? {
            guard let p = FolderTree.split(dir) else { return nil }
            if p.windows { windows = true }
            var path = p.root
            guard var n = root.kid(p.root, path, fold: p.windows, add: add) else { return nil }
            for seg in p.segs {
                path += (p.windows ? #"\"# : path == "/" ? "" : "/") + seg
                guard let next = n.kid(seg, path, fold: p.windows, add: add) else { return nil }
                n = next
            }
            return n
        }

        /// What is on this computer into `f`, past the folders it all shares.
        func fill(_ f: inout FolderTree, byName: Bool) {
            var n = root
            while n.rows.isEmpty, !n.keep, n.kids.count == 1 {
                let k = n.kids[0]
                let at = FolderTree.home(k.path)
                if k.keep || !at.home && !at.above && (k.kids.isEmpty || !k.rows.isEmpty) { break }
                n = k
            }
            put(n, into: &f, byName: byName, whole: FolderTree.home(n.path).above)
            f.rows += loose
        }

        /// `n`'s conversations and folders into `f`; `whole` says to name the
        /// folders by their full path (nothing over them says where they are).
        private func put(_ n: Node, into f: inout FolderTree, byName: Bool, whole: Bool) {
            f.rows += n.rows
            for kid in n.kids {
                var k = kid, title = kid.seg, space = kid.space
                while k.rows.isEmpty, !k.keep, k.kids.count == 1 {
                    k = k.kids[0]
                    title += (windows ? #"\"# : "/") + k.seg
                    if !k.space.isEmpty { space = k.space }
                }
                var folder = FolderTree(key: name + "|" + k.path, name: whole ? FolderTree.title(k.path) : title, space: space)
                put(k, into: &folder, byName: byName, whole: false)
                f.folders.append(folder)
            }
            if byName {
                let names = f.folders.map { $0.name.lowercased() }
                f.folders = f.folders.indices.sorted { (names[$0], $0) < (names[$1], $1) }.map { [folders = f.folders] in folders[$0] }
            }
        }
    }
}
