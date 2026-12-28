package me.yetone.alma.agents

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** The same cases as the desktop's folder_tree_test.go and iOS's
 *  FolderTreeTests.swift. */
class FolderTreeTest {
    private fun text(f: FolderTree, indent: String = ""): String = buildString {
        for (d in f.folders) {
            append("$indent[${d.name}]${if (d.space.isEmpty()) "" else " @${d.space}"} ${d.count}\n")
            append(text(d, "$indent  "))
        }
        for (id in f.rows) append("$indent$id\n")
    }

    private fun check(
        name: String, rows: List<FolderTree.Row>, want: String,
        spaces: List<FolderTree.Space> = emptyList(), byName: Boolean = false,
    ) = assertEquals(name, want, text(FolderTree.of(rows, spaces, byName)))

    private fun row(id: String, dir: String, machine: String = "") = FolderTree.Row(id, dir, machine)

    @Test
    fun theTree() {
        check(
            "folders beside conversations, from where they part",
            listOf(row("a", "/Users/me/code/app"), row("b", "/Users/me/code/app/server"), row("c", "/Users/me/code/site/"), row("d", "/Users/me/code")),
            "[code] 4\n  [app] @w1 2\n    [server] 1\n      b\n    a\n  [site] @w2 1\n    c\n  d\n",
            spaces = listOf(FolderTree.Space("w1", "/Users/me/code/app"), FolderTree.Space("w2", "/Users/me/code/site")),
        )
        check(
            "a shared way down is left out",
            listOf(row("a", "/home/me/code/app"), row("b", "/home/me/code/site")),
            "[app] 1\n  a\n[site] 1\n  b\n",
        )
        check("home is the top", listOf(row("a", "/Users/me"), row("b", "/Users/me/code/app")), "[code/app] 1\n  b\na\n")
        check(
            "folders outside home are named whole",
            listOf(row("a", "/Users/me/code/app"), row("b", "/opt/tools/x"), row("c", "/Users/me/code/site")),
            "[~/code] 2\n  [app] 1\n    a\n  [site] 1\n    c\n[/opt/tools/x] 1\n  b\n",
        )
        check("one folder keeps its name", listOf(row("a", "/Users/me/code/app"), row("b", "/Users/me/code/app")), "[app] 2\n  a\n  b\n")
        check("by name", listOf(row("a", "/x/Zed"), row("b", "/x/alma")), "[alma] 1\n  b\n[Zed] 1\n  a\n", byName = true)
        check(
            "a workspace with nothing in it stays",
            listOf(row("a", "/x/app")),
            "[app] @w1 1\n  a\n[new] @w2 0\n",
            spaces = listOf(FolderTree.Space("w1", "/x/app"), FolderTree.Space("w2", "/x/new", empty = true), FolderTree.Space("w3", "/x/gone")),
        )
        check(
            "windows, whatever its slashes and capitals",
            listOf(row("a", "C:\\Users\\Me\\Code\\App"), row("b", "c:/users/me/code/site"), row("c", "D:\\work")),
            "[~\\Code] 2\n  [App] 1\n    a\n  [site] 1\n    b\n[D:\\work] 1\n  c\n",
        )
        check(
            "another machine is a row of its own",
            listOf(row("r", "/home/me/app", "wsl-ubuntu"), row("a", "/x/app"), row("s", "", "wsl-ubuntu")),
            "[app] 1\n  a\n[wsl-ubuntu] 2\n  [app] 1\n    r\n  s\n",
        )
        check("no folder known", listOf(row("a", ""), row("b", "somewhere")), "a\nb\n")
        check("nothing", emptyList(), "")
    }

    @Test
    fun theFoldersOverARow() {
        val tree = FolderTree.of(listOf(row("a", "/x/app/server"), row("b", "/x/app"), row("c", "/x/site"), row("d", "")))
        assertEquals(listOf("|/x/app", "|/x/app/server"), tree.around("a"))
        assertEquals(emptyList<String>(), tree.around("d"))
        assertNull(tree.around("x"))
    }
}
