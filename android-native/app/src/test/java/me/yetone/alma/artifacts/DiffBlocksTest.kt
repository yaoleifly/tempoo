package me.yetone.alma.artifacts

import androidx.compose.ui.text.AnnotatedString
import me.yetone.alma.markdown.Highlighter
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** A change as a list shows it: eight lines to a text (postmortem 516). */
class DiffBlocksTest {
    private fun lines(d: DiffBlocks) = d.blocks.filterIsInstance<DiffBlock.Lines>()
    private fun copied(d: DiffBlocks) = SourceBlock.copied(lines(d).joinToString("") { it.code.text })

    @Test fun aFileWrittenWholeIsEightLinesToATextAndCopiesAsItself() {
        val text = (1..20).joinToString("\n") { "line $it" }
        val d = DiffSides("", text).plain(DIFF_ROWS)
        assertEquals(listOf(8, 8, 4), lines(d).map { it.ops.size })
        // Nothing was there before: no old number to show.
        assertTrue(lines(d).all { it.oldNumbers == null })
        assertEquals((9..16).joinToString("\n"), lines(d)[1].newNumbers)
        assertEquals(text, copied(d))
        assertEquals(text, DiffSides("", text).text())
        assertEquals(2, d.digits)
        assertEquals(7, d.width.columns)
        assertEquals(0, d.more)
    }

    @Test fun anEditCountsFromTheLineItStartsAt() {
        val d = DiffSides("a\nb\nc", "a\nB\nc", 99).plain(DIFF_ROWS)
        val b = lines(d).single()
        assertEquals(listOf(LineDiff.Op.Equal, LineDiff.Op.Delete, LineDiff.Op.Insert, LineDiff.Op.Equal), b.ops)
        assertEquals("99\n100\n\n101", b.oldNumbers)
        assertEquals("99\n\n100\n101", b.newNumbers)
        assertEquals(3, d.digits)
        assertEquals("a\nb\nB\nc", copied(d))
    }

    @Test fun aFoldedRunStandsBetweenTheTexts() {
        val old = (1..40).map { "l$it" }
        val d = DiffSides(old.joinToString("\n"), old.map { if (it == "l2" || it == "l38") "$it!" else it }.joinToString("\n")).plain(DIFF_ROWS)
        val gap = d.blocks.indexOfFirst { it is DiffBlock.Gap }
        assertTrue(gap in 1 until d.blocks.size - 1)
        assertEquals(old.size, lines(d).sumOf { b -> b.ops.count { it != LineDiff.Op.Insert } } + d.blocks.filterIsInstance<DiffBlock.Gap>().sumOf { it.count })
    }

    @Test fun rowsPastTheCapAreCounted() {
        val d = DiffSides("", (1..50).joinToString("\n") { "$it" }).plain(20)
        assertEquals(20, lines(d).sumOf { it.ops.size })
        assertEquals(30, d.more)
    }

    @Test fun aLineTooLongToLayOutEndsEarly() {
        val d = DiffSides("", "x".repeat(30_000) + "\nshort").plain(DIFF_ROWS)
        // The "…" may be wider than a column: its row is measured.
        assertEquals(4_001, d.width.mixed.length)
        assertEquals(5, d.width.columns)
        assertTrue(lines(d).single().code.text.startsWith("x".repeat(4_000) + "…\nshort"))
        // Not through the middle of an emoji.
        val e = DiffSides("", "x".repeat(3_999) + "😀😀").plain(DIFF_ROWS)
        assertTrue(lines(e).single().code.text.startsWith("x".repeat(3_999) + "…"))
    }

    private fun spans(t: AnnotatedString): List<Triple<Int, Int, Any>> = t.spanStyles.map { Triple(it.start, it.end, it.item) }

    /** Every character's last colour. */
    private fun colours(t: AnnotatedString): List<Any?> = t.text.indices.map { i -> spans(t).lastOrNull { i >= it.first && i < it.second }?.third }

    @Test fun theColoursAreTheOnesOfTheWholeFile() {
        val old = "package a\n\n/* a comment\n over lines */\nfun main() {\n    val x = \"hi\"\n}\n"
        val new = "package a\n\n/* a comment\r\n over more\n lines */\nfun main() {\n\tval x = \"ho\" // 中文\n    return\n}\n"
        val language = Highlighter.language("a.kt")
        val sides = DiffSides(old, new)
        val plain = sides.plain(DIFF_ROWS)
        val d = sides.colored(language, false, DIFF_ROWS)
        assertNotNull(d)
        assertEquals(lines(plain).map { it.code.text }, lines(d!!).map { it.code.text })
        assertEquals(lines(plain).map { it.newNumbers }, lines(d).map { it.newNumbers })
        fun side(text: String): List<List<Any?>> {
            val all = Highlighter.attributed(LineDiff.lines(text).joinToString("") { me.yetone.alma.markdown.expandTabs(it.removeSuffix("\r")) + "\n" }, language, false)
            var at = 0
            val c = colours(all)
            return all.text.dropLast(1).split("\n").map { l -> c.subList(at, at + l.length).also { at += l.length + 1 } }
        }
        val a = side(old); val b = side(new)
        for (block in lines(d)) {
            val c = colours(block.code)
            var at = 0
            val texts = block.code.text.removeSuffix("${SourceBlock.LINE}").split("\n")
            assertEquals(block.ops.size, texts.size)
            texts.forEachIndexed { i, t ->
                val removed = block.ops[i] == LineDiff.Op.Delete
                val n = (if (removed) block.oldNumbers else block.newNumbers)!!.split("\n")[i].toInt() - 1
                assertEquals(t, (if (removed) a else b)[n], c.subList(at, at + t.length))
                at += t.length + 1
            }
        }
    }

    @Test fun noColoursForALanguageUnknownOrASideTooLong() {
        assertNull(DiffSides("", "a").colored("", false, DIFF_ROWS))
        assertNull(DiffSides("", "a\n".repeat(20_001)).colored("kotlin", false, DIFF_ROWS))
    }

    // MARK: a command's output

    @Test fun anOutputCopiesAsItWasPrinted() {
        val long = "a".repeat(159) + "😀" + "b".repeat(400)
        val lines = (1..10).map { "row $it" } + long + "" + (1..9).map { "end $it" } + "z".repeat(160)
        val c = codeBlocks(lines.joinToString("\n"))
        assertTrue(c.blocks.dropLast(1).all { it.rows == 8 })
        c.blocks.forEach { b -> assertEquals(b.rows, b.text.text.count { it == '\n' } + 1) }
        assertEquals(lines.joinToString("\n"), SourceBlock.copied(c.blocks.joinToString("") { it.text.text }))
        // The emoji isn't cut in two.
        assertTrue(c.blocks.none { b -> b.text.text.split('\n').any { it.isNotEmpty() && it.first().isLowSurrogate() } })
        assertEquals(1, codeBlocks("").blocks.single().rows)
    }

    @Test fun anAddressCutInTwoRowsOpensFromBoth() {
        val url = "https://example.com/" + "p".repeat(200)
        val c = codeBlocks("see $url now")
        val text = c.blocks.single().text
        assertEquals(1, text.getLinkAnnotations(0, text.length).map { it.item }.distinctBy { (it as androidx.compose.ui.text.LinkAnnotation.Url).url }.size)
        assertTrue(text.getLinkAnnotations(170, 171).isNotEmpty() && text.getLinkAnnotations(20, 21).isNotEmpty())
    }

    @Test fun aHugeOutputEndsEarly() {
        val c = codeBlocks("0123456789\n".repeat(40_000))
        val text = SourceBlock.copied(c.blocks.joinToString("") { it.text.text })
        assertTrue(text.endsWith("\n…"))
        assertEquals(CODE_MOST + 2, text.length)
    }
}
