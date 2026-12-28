package me.yetone.alma.agents

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.AnnotatedString
import org.junit.Assert.assertEquals
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test
import kotlin.random.Random

/** The screen is drawn a row at a time, only the rows near it: each must look
 *  as it did when the whole text was one (postmortem/557). */
class TerminalPageTest {
    private val e = "\u001b"
    private val r = Random(7)

    /** Text as an agent writes it: colours that run on over the ends of
     *  lines, boxes, Chinese, links, a cursor. */
    private fun screen(rows: Int): String {
        val words = listOf("let", "页面", "│", "─────", "⏺", "error:", "  ", "日本語", "✓", "a_b", "█▀", "1.", "é")
        val escapes = listOf(
            "$e[0m", "$e[1m", "$e[2m", "$e[3;4m", "$e[7m", "$e[27m", "$e[31m", "$e[92m", "$e[39m", "$e[48;5;24m", "$e[38;2;200;100;0m",
            "$e[49m", "$e[104m", "$e[K", "$e]8;;https://a.b\u0007", "$e]8;;$e\\", "$e[m", "$e[22;24m",
        )
        return (0 until rows).joinToString("\n") {
            (0 until r.nextInt(9)).joinToString("") {
                (if (r.nextBoolean()) escapes[r.nextInt(escapes.size)] else "") + words[r.nextInt(words.size)] + (if (r.nextInt(3) == 0) " " else "")
            }
        }
    }

    /** What each character is drawn with. */
    private fun looks(line: AnnotatedString, from: Int = 0, to: Int = line.length): List<String> = (from until to).map { i ->
        val s = line.spanStyles.filter { it.start <= i && i < it.end }.map { it.item }
        "${line[i]} ${s.lastOrNull { it.color.isSpecified() }?.color} ${s.lastOrNull { it.background.isSpecified() }?.background} " +
            "${s.any { it.fontWeight != null }} ${s.any { it.fontStyle != null }} ${s.any { it.textDecoration != null }}"
    }
    private fun Color.isSpecified() = this != Color.Unspecified

    @Test fun aRowAloneLooksAsItDidInTheWholeText() {
        val colors = AnsiColors(Color(0xFFE0E1E2), Color(0x99E0E1E2), Color(0xFF101112))
        repeat(80) {
            val raw = screen(30)
            val page = TerminalPage.of(raw, 80, null)
            val whole = ANSIText.parse(raw, colors)
            var at = 0
            for (row in page.rows) {
                val end = whole.text.indexOf('\n', at).let { if (it < 0) whole.length else it }
                assertEquals("the row <${row.text}>", looks(whole, at, end), looks(ANSIText.parse(row.text, colors, row.style)))
                at = end + 1
            }
            assertEquals(whole.length + 1, at)
        }
    }

    /** The backgrounds told apart from the text are those it would have had. */
    @Test fun backgroundsAreTheSameBehindARow() {
        val colors = AnsiColors(Color(0xFFE0E1E2), Color(0x99E0E1E2), Color(0xFF101112))
        repeat(80) {
            for (row in TerminalPage.of(screen(30), 80, null).rows) {
                val inside = ANSIText.parse(row.text, colors, row.style)
                val behind = arrayOfNulls<Color>(inside.length)
                val bare = ANSIText.parse(row.text, colors, row.style, { start, end, color -> for (i in start until end) behind[i] = color })
                assertEquals(inside.text, bare.text)
                assertTrue(bare.spanStyles.none { it.item.background.isSpecified() })
                for (i in behind.indices) assertEquals(
                    inside.spanStyles.lastOrNull { it.start <= i && i < it.end && it.item.background.isSpecified() }?.item?.background, behind[i],
                )
            }
        }
    }

    private fun page(lines: IntRange) = TerminalPage.of(lines.joinToString("\n") { "line $it" }, 80, null)

    /** A line printed below, and a history read back above, leave the rows
     *  that were there with their numbers, so they are not made again. */
    @Test fun rowsKeepTheirNumbers() {
        val first = page(100..159)
        val printed = page(103..162).numbered(first)
        assertEquals(first.first + 3, printed.first)
        assertEquals(first.rows[3], printed.rows[0])
        val history = page(0..162).numbered(printed)
        assertEquals(printed.end, history.end)
        assertEquals(printed.rows[0], history.rows[history.rows.size - 60])
        val longer = page(0..1999).numbered(page(1500..1999).numbered(history))
        assertEquals(history.end, longer.end)
    }

    @Test fun onlyTheRowsNearTheScreenAreMade() {
        val long = page(0..4999)
        // 545 rows up from the end, on a screen 40 rows high.
        val near = TerminalRows.near(long, 500, 800, 100, 20)
        assertTrue(4460 in near && 4499 in near && near.count() < 60)
        assertEquals(4999, TerminalRows.near(long, 0, 800, 100, 20).last)
        assertEquals(0, TerminalRows.near(long, 4970, 800, 100, 20).first)
        // Numbers below zero: a history read above the first screen.
        val above = page(0..999).numbered(page(900..999))
        assertEquals(-900, above.first)
        assertTrue(-900 in TerminalRows.near(above, 960, 800, 100, 20))
        assertTrue(TerminalRows.near(TerminalPage(), 0, 800, 100, 20).isEmpty())
    }

    /** The page asked for again is the one there is; a long history laid out
     *  anew waits for [AgentScreenFeed.layOut]. */
    @Test fun aPageIsMadeOnce() {
        val feed = AgentScreenFeed()
        feed.apply("one\ntwo", null)
        val wide = AgentScreenFeed.Layout(80, null)
        val had = feed.page(wide)
        assertSame(had, feed.page(wide))
        assertEquals("one\ntwo", had.text)
        feed.apply("two\nthree", null)
        assertEquals(had.first + 1, feed.page(wide).first)
    }

    /** What is kept of the screens before gives the page the whole screen
     *  does, and only what changed is made again (postmortem 649). */
    @Test fun aScreenThatComesAgainIsLaidOutAsTheWhole() {
        val r = Random(51)
        repeat(60) {
            val kept = TerminalReflow.Reflower()
            val lines = screen(20).split("\n").toMutableList()
            var width: Int? = 24
            repeat(30) {
                when (r.nextInt(7)) {
                    0 -> { lines.removeAt(0); lines.add(screen(1)) }
                    1 -> lines.add(r.nextInt(lines.size), screen(1))
                    2 -> if (lines.size > 2) lines.removeAt(r.nextInt(lines.size))
                    3 -> width = listOf(null, 6, 14, 24, 50)[r.nextInt(5)]
                    else -> lines[r.nextInt(lines.size)] = screen(1)
                }
                val text = lines.joinToString("\n")
                val page = TerminalPage.of(text, 40, width, kept)
                val whole = TerminalPage.of(text, 40, width)
                assertEquals(whole.rows, page.rows)
                assertEquals(whole.widest, page.widest)
                assertEquals(TerminalReflow.widest(text.split("\n")), kept.widest(text))
            }
        }
        val kept = TerminalReflow.Reflower()
        val lines = (0 until 50).map { "\u001b[2m$it\u001b[0m ${"word ".repeat(12)}$it" }.toMutableList()
        val before = TerminalPage.of(lines.joinToString("\n"), 120, 40, kept)
        lines[20] = "\u001b[2m20\u001b[0m ${"other ".repeat(10)}"
        val after = TerminalPage.of(lines.joinToString("\n"), 120, 40, kept)
        assertEquals(before.rows.size, after.rows.size)
        assertEquals(2, before.rows.zip(after.rows).count { (a, b) -> a.text !== b.text })
    }
}
