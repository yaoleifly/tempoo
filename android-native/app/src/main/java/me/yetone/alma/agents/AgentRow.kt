// One line of the Agents list: a mark at the left, the title, and one thing
// at the right. Port of ios-native AgentRow.swift.

package me.yetone.alma.agents

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Theme
import me.yetone.alma.design.pitch

/** The measures every row of the Agents list shares. iOS: `AgentRowMetrics`. */
object AgentRowMetrics {
    /** The column the mark stands in the middle of: an agent's, a workspace's
     *  or a folder's, so that every title starts on one line. */
    val mark = 20.dp
    val gap = 11.dp
    /** Where a title starts; an agent under its chat stands this far in. */
    val lead = mark + gap
    /** An agent's logo in the column. */
    val logo = 17.dp
    /** A row at the default text size. */
    val height = 44.dp
}

/** What stands at the left of a chat's row: in a list of every workspace's
 *  chats, whose it is; within one, what runs it. */
sealed interface RowMark {
    data object Agent : RowMark
    data class Workspace(val icon: ImageBitmap?, val name: String) : RowMark
}

/** What a chat's row says at its right: one thing, the most telling. Words
 *  for one that waits on you leave no room for more; the galaxy of one at
 *  work and the dot of one unread take the time's place. */
data class RowSlot(val pr: Boolean = false, val loop: Boolean = false, val time: Boolean = false) {
    companion object {
        fun of(status: AgentStatus, note: RowNote?, hasPR: Boolean, hasLoop: Boolean, hasTime: Boolean): RowSlot {
            if (note != null || status == AgentStatus.Blocked) return RowSlot()
            return RowSlot(
                pr = hasPR,
                loop = hasLoop,
                time = hasTime && !hasLoop && (status == AgentStatus.Idle || status == AgentStatus.Unknown),
            )
        }
    }
}

/** An agent's logo in the mark column; a terminal for a plain shell or an
 *  agent this version doesn't know. */
@Composable
fun AgentRowMark(agent: String?) {
    if (AgentKind.of(agent) != null) AgentGlyph(agent, Theme.Text.primary, AgentRowMetrics.logo)
    else Sym("terminal", 15.dp, Theme.Text.secondary, contentDescription = agent ?: "Terminal")
}

/** A workspace in the mark column: the project's own logo, or its letter on
 *  a quiet tile (`WorkspaceMark` is the one beside small type). */
@Composable
fun WorkspaceTile(icon: ImageBitmap?, name: String, modifier: Modifier = Modifier, size: Dp = AgentRowMetrics.mark) {
    val shape = RoundedCornerShape(size / 4)
    if (icon != null) {
        Image(
            icon, contentDescription = name,
            modifier = modifier.size(size).clip(shape),
            contentScale = ContentScale.Fit, filterQuality = FilterQuality.High,
        )
        return
    }
    // As large as the tile, whatever the phone's text size.
    val letter = with(LocalDensity.current) { (size * 0.55f).toSp() }
    Box(modifier.size(size).clip(shape).background(Theme.Text.primary.copy(alpha = 0.08f)), contentAlignment = Alignment.Center) {
        Text(
            spaceLetter(name),
            color = Theme.Text.secondary,
            style = IosFont.footnote.copy(fontSize = letter, lineHeight = letter, fontWeight = FontWeight.SemiBold),
            maxLines = 1,
        )
    }
}

/** One line of the list: the mark, the title with its small marks, and what
 *  it says at the right. With very large text that goes under the title,
 *  which would be left no room beside it. */
@Composable
internal fun RowScope.AgentRowLine(
    title: String,
    strong: Boolean = false,
    modifier: Modifier = Modifier,
    mark: @Composable () -> Unit,
    marks: @Composable RowScope.() -> Unit = {},
    slot: @Composable RowScope.() -> Unit = {},
    /** A second line, of the words a search found. */
    under: (@Composable () -> Unit)? = null,
) {
    val big = LocalDensity.current.fontScale >= 1.5f

    @Composable
    fun head(m: Modifier) = Row(m, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
        Text(
            title,
            Modifier.weight(1f, fill = false),
            color = Theme.Text.primary,
            // SF's own line height: a line trimmed to the font's grows with a
            // fallback font, so Chinese made rows taller than Latin.
            style = IosFont.callout.copy(fontWeight = if (strong) FontWeight.Medium else FontWeight.Normal).pitch((16 * 1.193f).sp),
            maxLines = if (big) 2 else 1, overflow = TextOverflow.Ellipsis,
        )
        marks()
    }

    Row(modifier.weight(1f), verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.size(AgentRowMetrics.mark), contentAlignment = Alignment.Center) { mark() }
        Spacer(Modifier.width(AgentRowMetrics.gap))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            if (big) {
                head(Modifier.fillMaxWidth())
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(9.dp), content = slot)
            } else Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                head(Modifier.weight(1f))
                Spacer(Modifier.width(10.dp))
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(9.dp), content = slot)
            }
            under?.invoke()
        }
    }
}
