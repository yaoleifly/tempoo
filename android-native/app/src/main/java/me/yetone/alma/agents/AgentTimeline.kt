// Time in the Agents list: when each chat last moved, the sections the
// settled chats fall into by it, and the time × project grid the scrubber
// at the list's right edge opens. Port of Agents/AgentTimeline.swift.

package me.yetone.alma.agents

import me.yetone.alma.support.L10n
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.chrono.IsoChronology
import java.time.format.DateTimeFormatter
import java.time.format.DateTimeFormatterBuilder
import java.time.format.FormatStyle
import java.util.Locale

/** The locale dates are written in: the app's language when it is set
 *  apart from the system's. */
internal fun uiLocale(): Locale = when {
    L10n.chinese -> L10n.chineseLocale
    L10n.korean -> Locale.KOREA
    else -> Locale.getDefault()
}

/** The sections of the settled chats, newest first. Titles are English
 *  keys, translated where drawn. */
enum class AgentTimeSection(val title: String, val foldKey: String) {
    Today("Today", "settled"),
    Yesterday("Yesterday", "yesterday"),
    Week("Previous 7 Days", "week"),
    Earlier("Earlier", "earlier");

    companion object {
        /** A chat with no time (a shell, or no session file) is in Earlier. */
        fun of(date: Instant?, now: Instant = Instant.now(), zone: ZoneId = ZoneId.systemDefault()): AgentTimeSection {
            date ?: return Earlier
            val today = now.atZone(zone).toLocalDate()
            val day = date.atZone(zone).toLocalDate()
            return when {
                !day.isBefore(today) -> Today
                !day.isBefore(today.minusDays(1)) -> Yesterday
                !day.isBefore(today.minusDays(6)) -> Week
                else -> Earlier
            }
        }

        /** The list row's time: the clock today, then "Yesterday", the
         *  weekday within the week, the month and day after that (the whole
         *  date in another year). `hour24` null follows the locale. */
        fun rowTime(
            date: Instant,
            now: Instant = Instant.now(),
            zone: ZoneId = ZoneId.systemDefault(),
            locale: Locale = Locale.getDefault(),
            hour24: Boolean? = null,
        ): String {
            val at = date.atZone(zone)
            return when (of(date, now, zone)) {
                Today -> when (hour24) {
                    true -> DateTimeFormatter.ofPattern("H:mm", locale)
                    false -> DateTimeFormatter.ofPattern("h:mm a", locale)
                    null -> DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT).withLocale(locale)
                }.format(at)
                Yesterday -> "Yesterday"
                Week -> DateTimeFormatter.ofPattern("EEE", locale).format(at)
                Earlier -> if (at.year == now.atZone(zone).year) {
                    DateTimeFormatter.ofPattern(monthDayPattern(locale), locale).format(at)
                } else {
                    DateTimeFormatter.ofLocalizedDate(FormatStyle.SHORT).withLocale(locale).format(at)
                }
            }
        }

        private val yearStripRe = Regex("^y+[^A-Za-z']*|[^A-Za-z']*y+$")

        /** The locale's short date with the year taken out: "M/d", "dd/MM",
         *  Chinese "M月d日", Korean "M월 d일". */
        internal fun monthDayPattern(locale: Locale): String {
            if (locale.language == "zh" || locale.language == "ja") return "M月d日"
            if (locale.language == "ko") return "M월 d일"
            val full = DateTimeFormatterBuilder.getLocalizedDateTimePattern(FormatStyle.SHORT, null, IsoChronology.INSTANCE, locale)
            val stripped = full.replace(yearStripRe, "").trim()
            return stripped.ifEmpty { "M/d" }
        }
    }
}

/** The scrubber's grid: a row for each stretch of time, finer near now
 *  (today, yesterday, each day of the week, then each month); a column
 *  for every chat, then one per project, the busiest first. */
class AgentScrubGrid private constructor(
    val rows: List<Row>,
    val columns: List<Column>,
    /** counts[row][column] */
    val counts: List<IntArray>,
    /** For each row and column, the newest chat there, the one the list lands on. */
    val first: List<Array<String?>>,
) {
    /** A stretch of time, [start, end) in epoch seconds; the title is an
     *  English key ("Today") or a date already written out. */
    data class Row(val id: String, val title: String, val start: Long, val end: Long) {
        fun contains(d: Instant): Boolean = d.epochSecond in start until end
    }

    /** A project's column; null for every project. */
    data class Column(val workspaceID: String?, val title: String) {
        val id: String get() = workspaceID ?: ""
    }

    data class Item(val tabID: String, val workspaceID: String, val date: Instant?)

    val maxCount: Int get() = counts.maxOfOrNull { r -> r.maxOrNull() ?: 0 } ?: 0

    /** The row in `column` nearest to `row` that has a chat: empty cells
     *  are passed over. */
    fun nearestFilled(row: Int, column: Int): Int? {
        if (rows.isEmpty() || column !in columns.indices) return null
        val r0 = row.coerceIn(0, rows.lastIndex)
        for (d in 0 until rows.size) {
            for (r in intArrayOf(r0 - d, r0 + d)) if (r in rows.indices && counts[r][column] > 0) return r
        }
        return null
    }

    companion object {
        fun of(
            items: List<Item>,
            workspaces: List<HerdrWorkspace>,
            maxColumns: Int = 6,
            now: Instant = Instant.now(),
            zone: ZoneId = ZoneId.systemDefault(),
            locale: Locale = Locale.getDefault(),
        ): AgentScrubGrid {
            val all = stretches(items.mapNotNull { it.date }.minOrNull(), items.any { it.date == null }, now, zone, locale)
            val perSpace = LinkedHashMap<String, Int>()
            for (item in items) perSpace[item.workspaceID] = (perSpace[item.workspaceID] ?: 0) + 1
            val names = HashMap<String, String>()
            for (ws in workspaces) names.putIfAbsent(ws.id, ws.title)
            val spaces = perSpace.entries
                .sortedWith(compareByDescending<Map.Entry<String, Int>> { it.value }.thenBy { names[it.key] ?: "" })
                .take(if (perSpace.size > 1) maxColumns else 0)
                .map { Column(it.key, names[it.key] ?: it.key) }
            val cols = listOf(Column(null, "All")) + spaces
            val counts = List(all.size) { IntArray(cols.size) }
            val first = List(all.size) { arrayOfNulls<String>(cols.size) }
            // Newest first, so the first chat met in a cell is its newest.
            val sorted = items.sortedByDescending { it.date ?: Instant.MIN }
            for (item in sorted) {
                val d = item.date ?: Instant.MIN
                val r = all.indexOfFirst { if (item.date == null) it.start == Long.MIN_VALUE else it.contains(d) }
                if (r < 0) continue
                cols.forEachIndexed { c, col ->
                    if (col.workspaceID == null || col.workspaceID == item.workspaceID) {
                        counts[r][c] += 1
                        if (first[r][c] == null) first[r][c] = item.tabID
                    }
                }
            }
            // Stretches with no chat at all stay out: the grid is for finding.
            val kept = all.indices.filter { counts[it][0] > 0 }
            return AgentScrubGrid(kept.map { all[it] }, cols, kept.map { counts[it] }, kept.map { first[it] })
        }

        private fun stretches(oldest: Instant?, hasUndated: Boolean, now: Instant, zone: ZoneId, locale: Locale): List<Row> {
            val today: LocalDate = now.atZone(zone).toLocalDate()
            fun day(n: Long): Long = today.minusDays(n).atStartOfDay(zone).toEpochSecond()
            val out = mutableListOf<Row>()
            out += Row("today", "Today", day(0), Long.MAX_VALUE)
            out += Row("yesterday", "Yesterday", day(1), day(0))
            val weekday = DateTimeFormatter.ofPattern("EEEE", locale)
            for (n in 2L..6L) {
                out += Row("day$n", weekday.format(today.minusDays(n)), day(n), day(n - 1))
            }
            // Then a row per month, back to the oldest chat.
            var end = day(6)
            var month = today.minusDays(7).withDayOfMonth(1)
            val floor = oldest?.epochSecond ?: end
            val (monthOnly, monthAndYear) = when (locale.language) {
                "zh", "ja" -> "M月" to "y年M月"
                "ko" -> "M월" to "y년 M월"
                else -> "LLLL" to "MMM y"
            }
            val thisYear = DateTimeFormatter.ofPattern(monthOnly, locale)
            val otherYear = DateTimeFormatter.ofPattern(monthAndYear, locale)
            var guard = 0
            while (end > floor && guard < 120) {
                val start = month.atStartOfDay(zone).toEpochSecond()
                val title = (if (month.year == today.year) thisYear else otherYear).format(month)
                out += Row("m$start", title, start, end)
                end = start
                month = month.minusMonths(1)
                guard++
            }
            if (hasUndated) out += Row("undated", "Earlier", Long.MIN_VALUE, end)
            return out
        }
    }
}

/** A project's name in a column 30dp wide: two characters of Chinese or
 *  Japanese, three letters otherwise, the first in capitals. */
internal fun scrubShortName(name: String): String {
    val wide = name.codePoints().anyMatch { cp ->
        Character.isIdeographic(cp) || cp in 0x3040..0x30FF
    }
    val s = StringBuilder()
    name.codePoints().limit(if (wide) 2L else 3L).forEach { s.appendCodePoint(it) }
    return if (wide) s.toString() else s.toString().replaceFirstChar { it.titlecase(Locale.ROOT) }
}
