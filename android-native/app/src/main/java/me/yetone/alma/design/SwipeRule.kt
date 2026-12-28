package me.yetone.alma.design

import kotlin.math.max
import kotlin.math.min

/** Where a swiped row goes when the finger lifts. */
internal enum class SwipeEnd {
    /** Back over its buttons. */
    Closed,
    /** Open at the buttons of that side. */
    Leading, Trailing,
    /** That side's first action runs. */
    RunLeading, RunTrailing,
}

/**
 * How a swiped row decides, in pixels, apart from Compose so it can be tested.
 *
 * A row pulled past [runAt] runs its first action when let go, as Mail's do.
 * Only where the finger lifts counts, never how fast it went: a flick through
 * the list can open the buttons, not delete a chat (Discord: SleepyJoe).
 */
internal class SwipeRule(
    /** One button's width. */
    private val button: Float,
    /** From this speed a flick opens a side, or throws the row back. */
    private val fling: Float,
    /** The most a wide row asks for. */
    private val far: Float,
    /** How much further than its open buttons a row must go to run. */
    private val past: Float,
) {
    /**
     * How far a row [width] wide with [count] buttons on a side is pulled for
     * the first of them to run by itself: half its width, no further than
     * [far] on a tablet, and always clearly past the place it stays open at.
     */
    fun runAt(width: Float, count: Int): Float =
        min(max(min(width / 2, far), button * count + past), width * 0.8f)

    /** The side whose first action runs if the finger lifts here: 1 leading, -1 trailing, 0 neither. */
    fun armed(offset: Float, width: Float, lead: Int, trail: Int, full: Boolean): Int = when {
        !full -> 0
        lead > 0 && offset >= runAt(width, lead) -> 1
        trail > 0 && -offset >= runAt(width, trail) -> -1
        else -> 0
    }

    /** [velocity] in pixels a second, positive to the right. */
    fun end(offset: Float, velocity: Float, width: Float, lead: Int, trail: Int, full: Boolean): SwipeEnd {
        val maxLead = button * lead
        val maxTrail = button * trail
        return when (armed(offset, width, lead, trail, full)) {
            // Thrown back at the last moment: a change of mind.
            1 -> if (velocity < -fling) SwipeEnd.Closed else SwipeEnd.RunLeading
            -1 -> if (velocity > fling) SwipeEnd.Closed else SwipeEnd.RunTrailing
            else -> when {
                trail > 0 && (offset < -maxTrail / 2 || (offset < -button / 4 && velocity < -fling)) -> SwipeEnd.Trailing
                lead > 0 && (offset > maxLead / 2 || (offset > button / 4 && velocity > fling)) -> SwipeEnd.Leading
                else -> SwipeEnd.Closed
            }
        }
    }
}

/**
 * What the buttons of one side make of [total] pixels: equal shares, and as
 * [spread] goes to 1 the first takes them all, which is how a row says it
 * will run that one.
 */
internal fun swipeShareOf(total: Float, count: Int, index: Int, spread: Float): Float {
    if (total <= 0f || count <= 0) return 0f
    val even = total / count
    return even + ((if (index == 0) total else 0f) - even) * spread.coerceIn(0f, 1f)
}
