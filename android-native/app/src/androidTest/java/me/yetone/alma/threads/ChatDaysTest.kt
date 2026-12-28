package me.yetone.alma.threads

import androidx.test.ext.junit.runners.AndroidJUnit4
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.util.Locale

/** The words the chat list has for a day, from the system's own. Mirrors iOS
 *  ChatDaysTests. */
@RunWith(AndroidJUnit4::class)
class ChatDaysTest {
    private val zone = ZoneId.of("Asia/Shanghai")
    private val today = LocalDate.of(2026, 12, 26) // a Saturday
    private val zh = Locale.SIMPLIFIED_CHINESE

    private fun title(d: LocalDate, l: Locale) = ChatDays.title(d, today, l)
    private fun short(d: LocalDate, l: Locale, hour24: Boolean = true): String {
        val at: Instant = d.atTime(8, 5).atZone(zone).toInstant()
        // Some versions put a narrow no-break space before AM.
        return ChatDays.short(at, today, zone, l, hour24).replace('\u202f', ' ')
    }

    @Test fun aDaysTitle() {
        assertEquals(listOf("今天", "昨天", "前天", "12月23日"), (0L..3L).map { title(today.minusDays(it), zh) })
        assertEquals(listOf("Today", "Yesterday", "December 24"), (0L..2L).map { title(today.minusDays(it), Locale.US) })
        assertEquals("2025年12月30日", title(LocalDate.of(2025, 12, 30), zh))
        assertEquals("December 30, 2025", title(LocalDate.of(2025, 12, 30), Locale.US))
        // The computer's clock is ahead.
        assertEquals("Today", title(today.plusDays(1), Locale.US))
    }

    @Test fun theEndOfARow() {
        assertEquals(
            listOf("08:05", "昨天", "前天", "周二", "12月19日"),
            listOf(0L, 1L, 2L, 4L, 7L).map { short(today.minusDays(it), zh) },
        )
        assertEquals(
            listOf("Yesterday", "Tue", "Dec 19", "Mar 1"),
            listOf(today.minusDays(1), today.minusDays(4), today.minusDays(7), LocalDate.of(2026, 3, 1)).map { short(it, Locale.US) },
        )
        assertEquals("Mar 1, 2025", short(LocalDate.of(2025, 3, 1), Locale.US))
        assertEquals("8:05 AM", short(today, Locale.US, hour24 = false))
    }
}
