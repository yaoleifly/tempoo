package me.yetone.alma.agents

import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.Measurable
import androidx.compose.ui.layout.MeasurePolicy
import androidx.compose.ui.layout.MeasureResult
import androidx.compose.ui.layout.MeasureScope
import androidx.compose.ui.layout.Placeable
import androidx.compose.ui.layout.layoutId
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/** The parts of the prompt card that scroll past the room it has. */
internal enum class PromptCardScrolls {
    /** What the question is about: gives way first. */
    About,

    /** Its choices: after it. */
    Choices,
}

/**
 * The prompt card's rows, top to bottom, each its own height, except the two
 * that scroll ([PromptCardScrolls], by layoutId): as tall as their content,
 * down to what the room leaves them. What it is about gives way first (never
 * under 120dp), then the choices (never under 132dp), so the question and
 * Submit stay put. Mirrors iOS's PromptCardLayout.
 *
 * The room ends [ceiling] short of the page's top, where the header is; the
 * least heights may reach under it, never past what the parent gives.
 */
@Composable
internal fun PromptCardLayout(spacing: Dp, ceiling: Dp, modifier: Modifier = Modifier, content: @Composable () -> Unit) {
    Layout(content, modifier, remember(spacing, ceiling) { PromptCardPolicy(spacing, ceiling) })
}

private class PromptCardPolicy(private val spacing: Dp, private val ceiling: Dp) : MeasurePolicy {
    override fun MeasureScope.measure(measurables: List<Measurable>, constraints: Constraints): MeasureResult {
        val gap = spacing.roundToPx()
        val free = constraints.copy(minHeight = 0, maxHeight = Constraints.Infinity)
        val rows = arrayOfNulls<Placeable>(measurables.size)
        val about = measurables.indexOfFirst { it.layoutId == PromptCardScrolls.About }
        val choices = measurables.indexOfFirst { it.layoutId == PromptCardScrolls.Choices }
        var used = gap * (measurables.size - 1).coerceAtLeast(0)
        measurables.forEachIndexed { i, m ->
            if (i != about && i != choices) rows[i] = m.measure(free).also { used += it.height }
        }
        // All there is, and what of it is clear of the header.
        val all = if (constraints.hasBoundedHeight) (constraints.maxHeight - used).coerceAtLeast(0) else null
        val clear = all?.let { it - ceiling.roundToPx() }
        fun upTo(most: Int?) = if (most == null) free else constraints.copy(minHeight = 0, maxHeight = most.coerceAtLeast(0))

        if (about >= 0) {
            // Asked, not measured: a row is measured once, and how much its
            // choices want decides what is left for it.
            val wants = if (choices >= 0) measurables[choices].maxIntrinsicHeight(constraints.maxWidth) else 0
            val most = if (all == null || clear == null) null
            else maxOf(LEAST_ABOUT.roundToPx(), clear - wants).coerceAtMost(all - minOf(wants, LEAST_CHOICES.roundToPx()))
            rows[about] = measurables[about].measure(upTo(most)).also { used += it.height }
        }
        if (choices >= 0) {
            val taken = if (about >= 0) rows[about]!!.height else 0
            val most = if (all == null || clear == null) null
            else maxOf(LEAST_CHOICES.roundToPx(), clear - taken).coerceAtMost(all - taken)
            rows[choices] = measurables[choices].measure(upTo(most)).also { used += it.height }
        }
        val width = constraints.constrainWidth(rows.maxOfOrNull { it!!.width } ?: 0)
        return layout(width, constraints.constrainHeight(used)) {
            var y = 0
            rows.forEach {
                it!!.placeRelative(0, y)
                y += it.height + gap
            }
        }
    }

    private fun Constraints.constrainWidth(w: Int) = w.coerceIn(minWidth, maxWidth)
    private fun Constraints.constrainHeight(h: Int) = h.coerceIn(minHeight, maxHeight)

    private companion object {
        val LEAST_ABOUT = 120.dp
        val LEAST_CHOICES = 132.dp
    }
}
