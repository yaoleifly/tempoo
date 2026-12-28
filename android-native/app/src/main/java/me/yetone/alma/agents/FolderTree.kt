package me.yetone.alma.agents

/** The Tree workspace style: the conversations under the folders they are
 *  really in, as a file tree shows them (Discord: 许浩然). The desktop has
 *  the same rules in internal/herdr/folder_tree.go, iOS in
 *  Agents/FolderTree.swift; their tests hold the same cases. */
internal data class FolderTree(
    /** What its fold is remembered by. */
    val key: String = "",
    /** Folders that only lead to one other are drawn as one ("workspace/projects"). */
    val name: String = "",
    /** Set on another machine's own row, which has no path. */
    val machine: String = "",
    /** The workspace whose folder this is, or empty. */
    val space: String = "",
    val folders: List<FolderTree> = emptyList(),
    /** The conversations right in it, in the order given. */
    val rows: List<String> = emptyList(),
) {
    /** One conversation to place: its row's id, and the folder its agent is
     *  in on `machine` ("" for this computer). */
    data class Row(val id: String, val dir: String = "", val machine: String = "")

    /** A workspace, whose own folder in the tree answers its menu. One with
     *  no conversation (`empty`) keeps its folder in the tree. */
    data class Space(val id: String, val dir: String = "", val machine: String = "", val empty: Boolean = false)

    /** The conversations in it and below. */
    val count: Int = rows.size + folders.sumOf { it.count }

    /** The keys of the folders that hold a row, from the top; null when it
     *  isn't in the tree. */
    fun around(id: String): List<String>? {
        if (id in rows) return emptyList()
        for (f in folders) f.around(id)?.let { return listOf(f.key) + it }
        return null
    }

    companion object {
        /** The tree of `rows`: the folders and conversations at its top are
         *  the returned folder's. `byName` sorts folders by name; otherwise
         *  they stand in the order their first conversation or workspace came.
         *
         *  The way down that every conversation shares is left out, so the
         *  first rows are where they part. A conversation whose folder isn't
         *  known is at the top. */
        fun of(rows: List<Row>, spaces: List<Space> = emptyList(), byName: Boolean = false): FolderTree {
            val trees = LinkedHashMap<String, Machine>()
            fun on(machine: String) = trees.getOrPut(machine) { Machine(machine) }
            for (r in rows) {
                val t = on(r.machine)
                (t.at(r.dir, add = true)?.rows ?: t.loose) += r.id
            }
            for (s in spaces) if (s.empty) on(s.machine).at(s.dir, add = true)?.keep = true
            for (s in spaces) on(s.machine).at(s.dir, add = false)?.let { if (it.space.isEmpty()) it.space = s.id }
            val top = trees[""]?.fill(FolderTree(), byName) ?: FolderTree()
            // Each other machine is a row of its own.
            return top.copy(
                folders = top.folders + trees.values
                    .filter { it.name.isNotEmpty() && (it.root.kids.isNotEmpty() || it.loose.isNotEmpty()) }
                    .map { it.fill(FolderTree(key = it.name, name = it.name, machine = it.name), byName) },
            )
        }

        /** Takes a folder's path apart; null for what is no full path. */
        private fun split(path: String): Split? {
            val dir = path.trim()
            fun segs(s: String, windows: Boolean) = s.split('/', if (windows) '\\' else '/').filter { it.isNotEmpty() && it != "." }
            return when {
                dir.length >= 2 && dir[1] == ':' && (dir[0] in 'a'..'z' || dir[0] in 'A'..'Z') ->
                    Split(dir[0].uppercaseChar() + ":", segs(dir.substring(2), true), windows = true)
                dir.startsWith("\\\\") -> {
                    val parts = dir.split('/', '\\').filter { it.isNotEmpty() }
                    if (parts.size < 2) null
                    else Split("\\\\" + parts[0] + "\\" + parts[1], parts.drop(2).filter { it != "." }, windows = true)
                }
                dir.startsWith("/") -> Split("/", segs(dir, false))
                dir == "~" || dir.startsWith("~/") -> Split("~", segs(dir.substring(1), false))
                else -> null
            }
        }

        private fun same(a: String, b: String) = a.equals(b, ignoreCase = true)

        /** How many parts of a path lead to the home folder it is in; 0 when none does. */
        private fun homeDepth(p: Split): Int = when {
            p.segs.isEmpty() || p.root == "~" || p.isShare -> 0
            if (p.windows) same(p.segs[0], "Users") else p.segs[0] == "Users" || p.segs[0] == "home" -> 2
            !p.windows && p.segs[0] == "root" -> 1
            else -> 0
        }

        private fun isHome(path: String): Boolean {
            val p = split(path) ?: return false
            if (p.segs.isEmpty()) return p.root == "~"
            return homeDepth(p) == p.segs.size
        }

        /** Above every home folder: too common to be worth a row. */
        private fun isAboveHome(path: String): Boolean {
            val p = split(path) ?: return path.isEmpty()
            if (p.segs.isEmpty()) return p.root != "~"
            return homeDepth(p) == 2 && p.segs.size == 1
        }

        /** A full path as a top row says it: the home folder as ~. */
        private fun title(path: String): String {
            val p = split(path) ?: return path
            val skip = homeDepth(p)
            if (skip == 0 || p.segs.size < skip) return path
            return (listOf("~") + p.segs.drop(skip)).joinToString(if (p.windows) "\\" else "/")
        }
    }

    /** `root`: what the path hangs from: "/", "C:", `\\server\share` or "~". */
    private class Split(val root: String, val segs: List<String>, val windows: Boolean = false) {
        val isShare get() = root.startsWith("\\\\")
    }

    private class Node(val seg: String, val path: String) {
        var space = ""

        /** An empty workspace's folder. */
        var keep = false
        val kids = mutableListOf<Node>()
        val rows = mutableListOf<String>()

        /** Its only folder, when it holds nothing else. */
        val only: Node? get() = if (rows.isEmpty() && !keep) kids.singleOrNull() else null

        fun kid(seg: String, path: String, fold: Boolean, add: Boolean): Node? =
            kids.firstOrNull { it.seg == seg || fold && same(it.seg, seg) }
                ?: if (add) Node(seg, path).also { kids += it } else null
    }

    /** One computer's folders, and its conversations in none known. */
    private class Machine(val name: String) {
        val root = Node("", "")
        var windows = false
        val loose = mutableListOf<String>()

        /** `dir`'s place, made when it isn't there yet and `add` says so. */
        fun at(dir: String, add: Boolean): Node? {
            val p = split(dir) ?: return null
            if (p.windows) windows = true
            var path = p.root
            var n = root.kid(p.root, path, p.windows, add) ?: return null
            for (seg in p.segs) {
                path += (if (p.windows) "\\" else if (path == "/") "" else "/") + seg
                n = n.kid(seg, path, p.windows, add) ?: return null
            }
            return n
        }

        /** What is on this computer into `f`, past the folders it all shares. */
        fun fill(f: FolderTree, byName: Boolean): FolderTree {
            var n = root
            while (true) {
                val k = n.only ?: break
                if (k.keep || !isHome(k.path) && !isAboveHome(k.path) && (k.kids.isEmpty() || k.rows.isNotEmpty())) break
                n = k
            }
            return f.copy(folders = folders(n, byName, whole = isAboveHome(n.path)), rows = n.rows + loose)
        }

        /** `whole` says to name the folders by their full path: nothing over
         *  them says where they are. */
        private fun folders(n: Node, byName: Boolean, whole: Boolean): List<FolderTree> {
            val out = n.kids.map { kid ->
                var k = kid
                var title = kid.seg
                var space = kid.space
                while (true) {
                    k = k.only ?: break
                    title += (if (windows) "\\" else "/") + k.seg
                    if (k.space.isNotEmpty()) space = k.space
                }
                FolderTree(
                    key = "$name|${k.path}", name = if (whole) title(k.path) else title, space = space,
                    folders = folders(k, byName, whole = false), rows = k.rows.toList(),
                )
            }
            return if (byName) out.sortedBy { it.name.lowercase() } else out
        }
    }
}
