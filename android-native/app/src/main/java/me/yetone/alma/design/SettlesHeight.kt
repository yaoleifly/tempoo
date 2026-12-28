package me.yetone.alma.design

import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.layout.Measurable
import androidx.compose.ui.layout.MeasureResult
import androidx.compose.ui.layout.MeasureScope
import androidx.compose.ui.node.LayoutModifierNode
import androidx.compose.ui.node.ModifierNodeElement
import androidx.compose.ui.node.invalidateMeasurement
import androidx.compose.ui.platform.InspectorInfo
import androidx.compose.ui.unit.Constraints
import kotlin.math.abs
import kotlin.math.exp
import kotlin.math.roundToInt
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/**
 * The way something still has to where it is laid out: a spring with no
 * overshoot, [PAGE] its angular frequency.
 *
 * The page under a message sent, the band over the composer it stands on and
 * what stands in the band all move by this one, from the same frame on. Going
 * up as another comes down, together they are one way; with springs of their
 * own the page went up and came down again (postmortem/629).
 */
internal class PageWay {
    /** How far off it still is. */
    var left = 0f; private set
    private var speed = 0f

    /** Laid out [by] nearer to where it is drawn, or further off. */
    fun off(by: Float) { left += by }

    fun step(dt: Float) {
        val (x, v) = step(left, speed, dt)
        left = x
        speed = v
        if (abs(left) < 0.5f && abs(speed) < 8f) rest()
    }

    fun rest() { left = 0f; speed = 0f }

    companion object {
        const val PAGE = 25f
        /** The first frame of a way, which has none before it. */
        const val FIRST = 1f / 120f

        /** [dt] seconds on from [x] at the speed [v]: where, and how fast. */
        fun step(x: Float, v: Float, dt: Float): Pair<Float, Float> {
            val t = dt.coerceIn(0f, 0.05f)
            val a = v + PAGE * x
            val e = exp(-PAGE * t)
            return (x + a * t) * e to (v - PAGE * a * t) * e
        }

        /** Steps [ways] a frame at a time until all are there. */
        fun run(scope: CoroutineScope, ways: () -> Iterable<PageWay>, moved: () -> Unit): Job =
            scope.launch(start = CoroutineStart.UNDISPATCHED) {
                var last = 0L
                while (ways().any { it.left != 0f }) {
                    withFrameNanos { now ->
                        val dt = if (last == 0L) FIRST else (now - last) / 1e9f
                        last = now
                        ways().forEach { it.step(dt) }
                    }
                    moved()
                }
            }
    }
}

/** How tall a part of a band is drawn, one that goes to its height by itself. */
internal class SettledPart { var height = 0 }

/**
 * A band that stands on its foot and goes to a new height by a [PageWay], as
 * animateContentSize does by a spring and a first frame of its own.
 *
 * [part]: a part of another band. [of]: the part in this one, whose way is
 * the band's too. Going after it by a way of its own, the band came twice as
 * late as the page it stands on.
 */
internal fun Modifier.settlesHeight(still: Boolean, part: SettledPart? = null, of: SettledPart? = null): Modifier =
    clipToBounds().then(SettlesHeightElement(still, part, of))

private data class SettlesHeightElement(val still: Boolean, val part: SettledPart?, val of: SettledPart?) : ModifierNodeElement<SettlesHeightNode>() {
    override fun create() = SettlesHeightNode(still, part, of)
    override fun update(node: SettlesHeightNode) { node.still = still; node.part = part; node.of = of }
    override fun InspectorInfo.inspectableProperties() { name = "settlesHeight" }
}

private class SettlesHeightNode(var still: Boolean, var part: SettledPart?, var of: SettledPart?) : Modifier.Node(), LayoutModifierNode {
    private val way = PageWay()
    private var run: Job? = null
    private var height = -1
    private var ofHeight = 0

    override fun MeasureScope.measure(measurable: Measurable, constraints: Constraints): MeasureResult {
        val p = measurable.measure(constraints)
        val its = of?.height ?: 0
        if (still) way.rest() else if (height >= 0) way.off((height - ofHeight - p.height + its).toFloat())
        height = p.height
        ofHeight = its
        if (way.left != 0f && run?.isActive != true) run = PageWay.run(coroutineScope, { listOf(way) }) { if (isAttached) invalidateMeasurement() }
        val h = (p.height + way.left.roundToInt()).coerceIn(constraints.minHeight, constraints.maxHeight)
        part?.height = h
        return layout(p.width, h) { p.place(0, h - p.height) }
    }

    override fun onReset() { stop() }
    override fun onDetach() { stop() }
    private fun stop() { run?.cancel(); run = null; way.rest(); height = -1 }
}
