package me.yetone.alma.personal

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant
import java.time.ZoneOffset

/** The Today page as the lines its list draws (postmortem/703). */
class TodayLinesTest {
    private val noon = Instant.parse("2026-12-20T12:00:00Z")

    private fun row(id: String, hoursAgo: Long = 0) =
        TodayRow(id = id, kind = "routine", title = id, status = "done", summary = "", at = noon.minusSeconds(hoursAgo * 3600))

    private fun rows(n: Int, name: String, step: Long = 1) = (0 until n).map { row("$name$it", it * step) }

    private fun lines(page: TodayPage, span: TodaySpan, quietFrom: Int? = null) =
        TodayLine.lines(page, span, quietFrom, ZoneOffset.UTC)

    /** Every card opens once and closes once, and a title is never inside one. */
    private fun assertCardsClosed(lines: List<TodayLine>) {
        var open = false
        for (l in lines) {
            val card = l.kind is TodayLine.Kind.Row || l.kind == TodayLine.Kind.Quiet || l.kind == TodayLine.Kind.Empty
            if (!card) {
                assertFalse("a title inside a card: ${l.key}", open)
                continue
            }
            assertEquals("first strip of ${l.key}", !open, l.first)
            open = !l.last
        }
        assertFalse("the last card is closed", open)
    }

    @Test fun everyRunIsALineAndEveryCardIsClosed() {
        val page = TodayPage(rows(5, "a"), rows(74, "i", step = 2), rows(204, "q"), running = 0)
        val shut = lines(page, TodaySpan.Earlier)
        assertCardsClosed(shut)
        assertEquals(5 + 74, shut.count { it.kind is TodayLine.Kind.Row })
        assertEquals(TodayModel.byDay(page.items, ZoneOffset.UTC).size, shut.count { it.kind is TodayLine.Kind.Day })
        assertTrue(shut.last().kind == TodayLine.Kind.Quiet && shut.last().last)

        // Unfolded: the first 16 stay in the fold's own line, the rest follow it.
        val open = lines(page, TodaySpan.Earlier, quietFrom = 16)
        assertCardsClosed(open)
        assertEquals(5 + 74 + 204 - 16, open.count { it.kind is TodayLine.Kind.Row })
        assertEquals("quiet/q16", open[shut.size].key)
        assertTrue((open.last().kind as TodayLine.Kind.Row).dim)
        // What was there keeps its place and its name.
        assertEquals(shut.map { it.key }, open.take(shut.size).map { it.key })
    }

    @Test fun aFewQuietOnesStayInTheFold() {
        val page = TodayPage(emptyList(), rows(3, "i"), rows(3, "q"), running = 0)
        assertEquals(lines(page, TodaySpan.Today), lines(page, TodaySpan.Today, quietFrom = 16))
        assertCardsClosed(lines(page, TodaySpan.Today))
    }

    @Test fun nothingYetIsACardOfItsOwn() {
        val page = TodayPage(emptyList(), emptyList(), rows(2, "q"), running = 0)
        val l = lines(page, TodaySpan.Today)
        assertEquals(listOf(TodayLine.Kind.Empty, TodayLine.Kind.Quiet), l.map { it.kind })
        assertCardsClosed(l)
    }

    /** A list throws on a key it has already: the same run in two places, or twice in one. */
    @Test fun noKeyComesTwice() {
        val twice = listOf(row("x"), row("x", 1), row("x#2", 2), row("x", 3))
        val page = TodayPage(twice, twice, twice, running = 0)
        for (span in TodaySpan.entries) for (from in listOf(null, 0, 1, 9)) {
            val keys = lines(page, span, from).map { it.key }
            assertEquals("$span $from", keys.size, keys.toSet().size)
            assertCardsClosed(lines(page, span, from))
        }
    }
}
