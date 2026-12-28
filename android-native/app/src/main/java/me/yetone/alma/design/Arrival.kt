package me.yetone.alma.design

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.Measurable
import androidx.compose.ui.layout.MeasureResult
import androidx.compose.ui.layout.MeasureScope
import androidx.compose.ui.node.CompositionLocalConsumerModifierNode
import androidx.compose.ui.node.LayoutModifierNode
import androidx.compose.ui.node.ModifierNodeElement
import androidx.compose.ui.node.currentValueOf
import androidx.compose.ui.platform.InspectorInfo
import androidx.compose.ui.unit.Constraints
import kotlin.math.roundToInt

/**
 * How much of its long content a page sliding in lays out by now: a [share]
 * of 0 in the frame that composes the page, 1 once all of it is there (and
 * always, for a page that didn't slide in). [NavStack] steps it while the
 * page is still off screen or barely in, so that no one frame carries the
 * whole page.
 *
 * A chat's page was composed, its rows laid out and all of it drawn in the
 * one frame after the tap (postmortem/424).
 */
@Stable
class Arrival(private val read: () -> Float) {
    val share: Float get() = read()

    /** Past the first frame, the bars' alone. For what lists the rows: by
     *  [share] it would list them again at every step. */
    val begun: Boolean by derivedStateOf { read() > 0f }
}

val LocalArrival = staticCompositionLocalOf { Arrival { 1f } }

/** Where [share] of a page has arrived, and [nanos] more have passed: all of
 *  it in some 32 ms, four frames at 120 Hz and two at 60. A frame that came
 *  late brings no more than half with it. */
internal fun arrivedAfter(share: Float, nanos: Long): Float =
    (share + (nanos / 32_000_000f).coerceIn(0.1f, 0.5f)).coerceAtMost(1f)

/**
 * A list whose rows are all others at once: another layout of the same page.
 * Half of its height is laid out in the frame that turns it over, the rest in
 * the next, where frames are too short for anyone to see the one between
 * (postmortem/673). At 60 a second there is time for all of it.
 */
@Stable
class ListTurn {
    private var share by mutableFloatStateOf(1f)
    val arrival = Arrival { share }

    /** Together with whatever changes the rows; [hz] is the screen's rate. */
    fun begin(hz: Float) { if (hz >= 90f) share = 0.5f }

    @Composable
    fun Steps() {
        LaunchedEffect(this) {
            snapshotFlow { share < 1f }.collect { half ->
                if (!half) return@collect
                // The frame with the first half, then this one.
                withFrameNanos {}
                share = 1f
            }
        }
    }
}

/**
 * A list read from its end is laid out in as much of its height as has
 * arrived ([LocalArrival]), from the bottom up. Last among the modifiers, so
 * the ones before it see the list at its full size throughout.
 */
fun Modifier.arrivesFromEnd(): Modifier = this then ArrivesElement(fromEnd = true, null)

/** As [arrivesFromEnd] for a list read from its top, which is also laid out
 *  bit by bit when it is turned over ([turn]). */
fun Modifier.arrivesFromStart(turn: ListTurn? = null): Modifier = this then ArrivesElement(fromEnd = false, turn?.arrival)

private data class ArrivesElement(val fromEnd: Boolean, val also: Arrival?) : ModifierNodeElement<ArrivesNode>() {
    override fun create() = ArrivesNode(fromEnd, also)
    override fun update(node: ArrivesNode) { node.fromEnd = fromEnd; node.also = also }
    override fun InspectorInfo.inspectableProperties() { name = if (fromEnd) "arrivesFromEnd" else "arrivesFromStart" }
}

private class ArrivesNode(var fromEnd: Boolean, var also: Arrival?) : Modifier.Node(), LayoutModifierNode, CompositionLocalConsumerModifierNode {
    override fun MeasureScope.measure(measurable: Measurable, constraints: Constraints): MeasureResult {
        val full = constraints.maxHeight
        val share = minOf(currentValueOf(LocalArrival).share, also?.share ?: 1f)
        val height = if (constraints.hasBoundedHeight) arrivedHeight(share, full) else full
        val placeable = measurable.measure(
            if (height == full) constraints else constraints.copy(minHeight = height, maxHeight = height),
        )
        val shown = if (height == full) placeable.height else full
        return layout(placeable.width, shown) { placeable.place(0, if (fromEnd) shown - placeable.height else 0) }
    }
}

/** The part of [full] laid out once [share] of the page has arrived. */
internal fun arrivedHeight(share: Float, full: Int): Int =
    if (share >= 1f) full else (full * share.coerceAtLeast(0f)).roundToInt()
