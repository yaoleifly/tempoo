// Later and Handled on the Agents list, as on iOS (AgentsHomeView.swift's
// RowNote, UndoNote, LaterChoice and UndoToast).

package me.yetone.alma.agents

import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.pressable
import me.yetone.alma.support.L10n
import java.time.Instant
import java.time.LocalTime
import java.time.ZoneId
import java.time.ZonedDateTime
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle
import java.util.Locale
import java.util.UUID

/** What a row says it waits for, in place of the agent's status. */
sealed interface RowNote {
    data object Approval : RowNote
    data object Answer : RowNote
    data object Exited : RowNote
    data object UsageLimit : RowNote
    data class Later(val until: Instant) : RowNote
    data class Snoozed(val until: Instant, val autoResume: Boolean) : RowNote

    /** Something is asked of you, rather than put off. */
    val waits: Boolean get() = when (this) {
        Approval, Answer, Exited, UsageLimit -> true
        is Later, is Snoozed -> false
    }
}

/** What a swipe just did, and how to take it back; no way back when it says
 *  why it didn't happen. */
class UndoNote(val text: String, val undo: (() -> Unit)?) {
    val id: String = UUID.randomUUID().toString()
}

/** When a chat put off comes back: in an hour, this evening, tomorrow morning. */
object LaterChoice {
    data class Choice(val title: String, val date: Instant)

    fun all(
        now: Instant,
        zone: ZoneId = ZoneId.systemDefault(),
        locale: Locale = Locale.getDefault(),
        tr: (String) -> String = L10n::tr,
    ): List<Choice> {
        val out = mutableListOf(Choice(tr("In 1 Hour"), now.plusSeconds(3600)))
        val today = now.atZone(zone)
        val evening = today.with(LocalTime.of(20, 0)).toInstant()
        if (evening.epochSecond - now.epochSecond > 2 * 3600) {
            out += Choice(tr("This Evening · ${`when`(evening, now, zone, locale, tr)}"), evening)
        }
        val morning = today.plusDays(1).with(LocalTime.of(9, 0)).toInstant()
        out += Choice(tr("Tomorrow Morning · ${time(morning, zone, locale)}"), morning)
        return out
    }

    /** "20:00" today, "Tomorrow 9:00", else the weekday and time. */
    fun `when`(
        date: Instant,
        now: Instant = Instant.now(),
        zone: ZoneId = ZoneId.systemDefault(),
        locale: Locale = Locale.getDefault(),
        tr: (String) -> String = L10n::tr,
    ): String {
        val time = time(date, zone, locale)
        val day = date.atZone(zone).toLocalDate()
        val today = now.atZone(zone).toLocalDate()
        if (day == today) return time
        if (day == today.plusDays(1)) return tr("Tomorrow $time")
        return DateTimeFormatter.ofPattern("EEE", locale).format(date.atZone(zone)) + " " + time
    }

    private fun time(date: Instant, zone: ZoneId, locale: Locale): String =
        DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT).withLocale(locale).format(ZonedDateTime.ofInstant(date, zone))
}

/** What a swipe just did, with a way back, as a glass capsule over the
 *  bottom of the list for a few seconds. */
@Composable
fun UndoToast(text: String, modifier: Modifier = Modifier, undo: (() -> Unit)?) {
    Row(
        modifier.height(44.dp).floatingChrome(CircleShape).padding(start = 18.dp, end = if (undo == null) 18.dp else 16.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        T(text, IosFont.subheadline, Theme.Text.primary, maxLines = 1, modifier = Modifier.weight(1f, fill = false))
        if (undo == null) return@Row
        Spacer(Modifier.width(12.dp))
        T("Undo", IosFont.subheadline.copy(fontWeight = FontWeight.SemiBold), Theme.accent, maxLines = 1,
            modifier = Modifier.pressable(onClick = undo))
    }
}
