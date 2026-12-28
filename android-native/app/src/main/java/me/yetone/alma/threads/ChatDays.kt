// The chat list's days: Recents stands under 今天, 昨天, 前天 and dates, and
// the grouped layouts say a chat's day or hour at the end of its row.
// Mirrors iOS ChatDays.swift.

package me.yetone.alma.threads

import android.icu.text.DateTimePatternGenerator
import android.icu.text.DisplayContext
import android.icu.text.NumberFormat
import android.icu.text.RelativeDateTimeFormatter
import android.icu.util.ULocale
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.temporal.ChronoUnit
import java.time.temporal.TemporalAccessor
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap

internal object ChatDays {
    /** One day of a list, its rows in the order they came. */
    data class Day(val date: LocalDate, val rows: List<GroupedRow>)

    /**
     * Rows gathered by day, the newest day first. A chat with chats nested
     * under it, or a thread group with its chats, stays in one piece, under
     * the day of its first chat; [groupDates] has a folded group's, whose
     * chats aren't in the rows.
     */
    fun days(rows: List<GroupedRow>, groupDates: Map<String, Instant> = emptyMap(), zone: ZoneId = ZoneId.systemDefault()): List<Day> {
        val out = LinkedHashMap<LocalDate, MutableList<GroupedRow>>()
        // The day the last chat fell on: a list is mostly in order, so most
        // chats are placed by two comparisons, not by the calendar.
        var from = Instant.MAX
        var to = Instant.MIN
        var last = LocalDate.MIN
        fun day(at: Instant): LocalDate {
            if (at >= from && at < to) return last
            last = at.atZone(zone).toLocalDate()
            from = last.atStartOfDay(zone).toInstant()
            to = last.plusDays(1).atStartOfDay(zone).toInstant()
            return last
        }
        var i = 0
        while (i < rows.size) {
            var end = i + 1
            val at = when (val r = rows[i]) {
                is GroupedRow.Header -> {
                    while (end < rows.size && (rows[end] as? GroupedRow.Thread)?.indent == 1) end++
                    groupDates[r.group.id] ?: (rows.getOrNull(i + 1) as? GroupedRow.Thread)?.takeIf { end > i + 1 }?.item?.thread?.updatedAt
                }
                is GroupedRow.Thread -> {
                    while (end < rows.size) {
                        val next = rows[end] as? GroupedRow.Thread ?: break
                        if (next.indent != 0 || next.item.depth == 0) break
                        end++
                    }
                    r.item.thread.updatedAt
                }
            }
            out.getOrPut(day(at ?: Instant.EPOCH)) { ArrayList() }.addAll(rows.subList(i, end))
            i = end
        }
        return out.map { Day(it.key, it.value) }.sortedByDescending { it.date }
    }

    /** Each thread group's newest chat, for [days]. */
    fun groupDates(items: List<ThreadGrouping.NestedThread>): Map<String, Instant> {
        val out = HashMap<String, Instant>()
        for (n in items) {
            if (n.depth != 0) continue
            val g = n.thread.threadGroup ?: continue
            val at = n.thread.updatedAt
            if (out[g.id]?.let { it >= at } != true) out[g.id] = at
        }
        return out
    }

    /** 今天, 昨天, 前天 (where the language has a word for it), else the date. */
    fun title(day: LocalDate, today: LocalDate = LocalDate.now(), locale: Locale = Locale.getDefault()): String =
        near(day, today, locale) ?: format(if (day.year == today.year) "MMMMd" else "yMMMMd", locale, day)

    /** The end of a row: the hour today, the day's name this week, else the
     *  date. [hour24] is the phone's own choice (Settings → Date & time). */
    fun short(at: Instant, today: LocalDate = LocalDate.now(), zone: ZoneId = ZoneId.systemDefault(), locale: Locale = Locale.getDefault(), hour24: Boolean = true): String {
        val time = at.atZone(zone)
        val day = time.toLocalDate()
        val away = ChronoUnit.DAYS.between(day, today)
        if (away <= 0) return format(if (hour24) "Hmm" else "hmma", locale, time)
        near(day, today, locale)?.let { return it }
        if (away < 7) return format("EEE", locale, day)
        return format(if (day.year == today.year) "MMMd" else "yMMMd", locale, day)
    }

    /** Today and the two days before it, in the words the system has. */
    private fun near(day: LocalDate, today: LocalDate, locale: Locale): String? {
        // A computer's clock a little ahead: a chat from tomorrow is today's.
        val away = ChronoUnit.DAYS.between(day, today).coerceAtLeast(0)
        if (away > 2) return null
        return words.getOrPut("$locale|$away") {
            val say = RelativeDateTimeFormatter.getInstance(
                ULocale.forLocale(locale), NumberFormat.getInstance(locale),
                RelativeDateTimeFormatter.Style.LONG, DisplayContext.CAPITALIZATION_FOR_BEGINNING_OF_SENTENCE,
            )
            val direction = when (away) {
                0L -> RelativeDateTimeFormatter.Direction.THIS
                1L -> RelativeDateTimeFormatter.Direction.LAST
                else -> RelativeDateTimeFormatter.Direction.LAST_2
            }
            // "2 days ago" is a count, not a day's name.
            say.format(direction, RelativeDateTimeFormatter.AbsoluteUnit.DAY)?.takeIf { it.isNotBlank() && it.none(Char::isDigit) }.orEmpty()
        }.ifEmpty { null }
    }

    // Making a formatter costs far more than using one, and each row asks.
    private val words = ConcurrentHashMap<String, String>()
    private val formatters = ConcurrentHashMap<String, DateTimeFormatter>()

    private fun format(skeleton: String, locale: Locale, at: TemporalAccessor): String =
        formatters.getOrPut("$locale|$skeleton") {
            DateTimeFormatter.ofPattern(DateTimePatternGenerator.getInstance(locale).getBestPattern(skeleton), locale)
        }.format(at)
}
