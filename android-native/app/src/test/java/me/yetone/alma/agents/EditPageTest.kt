package me.yetone.alma.agents

import me.yetone.alma.artifacts.SourceBlock
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import kotlin.random.Random

/** What an edit changes, as an agent's chat and its approval card show it (postmortem/559). */
class EditPageTest {
    private fun lines(old: String, new: String) = editPage(old, new).blocks.flatMap { it.text.split('\n') }

    /** The lines as a card had them when each was a text of its own. */
    private fun plain(old: String, new: String): List<String> {
        val a = old.split("\n")
        val b = new.split("\n")
        var head = 0
        while (head < a.size && head < b.size && a[head] == b[head]) head += 1
        var tail = 0
        while (tail < a.size - head && tail < b.size - head && a[a.size - 1 - tail] == b[b.size - 1 - tail]) tail += 1
        return a.subList(maxOf(0, head - 2), head).map { " $it" } + a.subList(head, a.size - tail).map { "-$it" } +
            b.subList(head, b.size - tail).map { "+$it" } + a.subList(a.size - tail, minOf(a.size, a.size - tail + 2)).map { " $it" }
    }

    @Test fun anEditShowsWhatChangedAndTwoLinesAround() {
        assertEquals(listOf(" b", " c", "-d", "+D", "+D2", " e", " f"), lines("a\nb\nc\nd\ne\nf\ng", "a\nb\nc\nD\nD2\ne\nf\ng"))
    }

    @Test fun linesAreTheOnesTheyWere() {
        val random = Random(7)
        val words = listOf("a", "b", "", "let x = 1", "中文", "🎉 ok", "  if")
        fun side() = List(1 + random.nextInt(30)) { words.random(random) }.joinToString("\n")
        repeat(500) {
            val old = side()
            val new = side()
            if (old.isNotEmpty() && new.isNotEmpty()) assertEquals(plain(old, new), lines(old, new))
        }
    }

    /** A new file has no old line, and one that is emptied no new one. */
    @Test fun anEmptySideHasNoLines() {
        assertEquals(listOf("+a", "+b"), lines("", "a\nb"))
        assertEquals(listOf("-a"), lines("a", ""))
        assertTrue(editPage("", "").blocks.isEmpty())
    }

    @Test fun blocksHoldEveryLineOnceInOrder() {
        val old = (1..21).joinToString("\n") { "old $it" }
        val new = (1..40).joinToString("\n") { "new $it" }
        val blocks = editPage("same\n$old\nend", "same\n$new\nend").blocks
        assertEquals(1 + 3 + 5 + 1, blocks.size)
        assertEquals(63, blocks.sumOf { it.rows })
        for (block in blocks) {
            val rows = block.text.split('\n')
            assertEquals(block.rows, rows.size)
            assertTrue(block.rows in 1..SourceBlock.ROWS)
            assertTrue(rows.all { it[0] == block.kind.sign })
        }
    }

    /** Only a line feed ends a line, and nothing else may begin one inside a
     *  block: the fills would stand beside the wrong lines. */
    @Test fun lineEnds() {
        assertEquals(listOf("+a", "+b c d"), lines("", "a\r\nb\u2028c\u000Bd\r"))
        assertEquals(listOf("-a", "+a", " b"), lines("a\nb", "a\r\nb"))
    }

    @Test fun aLongLineIsCut() {
        val line = lines("", "x".repeat(9_000))[0]
        assertEquals(1 + 4_000 + 2, line.length)
        assertTrue(line.endsWith(" …"))
        // Not through the middle of an emoji.
        val emoji = lines("", "a" + "🎉".repeat(3_000))[0]
        assertEquals(1 + 3_999 + 2, emoji.length)
        assertTrue(emoji[emoji.length - 3].isLowSurrogate())
    }

    /** The box is as wide as its widest line, its sign with it. */
    @Test fun width() {
        assertEquals(6, editPage("", "a\nabcde\nabc").width.columns)
        assertEquals("+中文", editPage("", "a\n中文").width.mixed)
    }
}
