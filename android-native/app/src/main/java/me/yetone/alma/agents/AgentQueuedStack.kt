package me.yetone.alma.agents

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.MutableTransitionState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleOut
import androidx.compose.animation.slideInVertically
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.layoutId
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.constrainHeight
import androidx.compose.ui.unit.dp
import kotlin.math.roundToInt
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.LocalSendFlight
import me.yetone.alma.design.Motion
import me.yetone.alma.design.PageWay
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.medium
import me.yetone.alma.design.sendFlightTarget
import me.yetone.alma.design.settlesHeight
import me.yetone.alma.support.Haptics

/** A message waiting, as the stack shows it. [key]: the message's own, the
 *  same as its row's in the chat has or will have ([AgentRow.key]). */
@Immutable
data class QueuedChip(val key: String, val text: String)

/** Messages waiting for the agent to finish its turn, stacked above the
 *  composer the way Claude Code shows them under its prompt.
 *
 *  It stands on its foot, by the composer: a message more or less moves only
 *  what is above it. Given its chips by value: on its way out it shows what it
 *  last held, whatever the model has forgotten by then. */
@Composable
fun AgentQueuedStack(
    queued: List<QueuedChip>,
    /** The agent's send-now key: what waits goes in at its next step rather
     *  than after its turn (Discord: xy). null for an agent without one. */
    sendNow: (suspend () -> Unit)? = null,
    /** Everything that waits, back in the field to be changed; null for an
     *  agent that doesn't give it back. */
    edit: (suspend () -> Unit)? = null,
) {
    val scope = rememberCoroutineScope()
    var sending by remember { mutableStateOf(false) }
    var taking by remember { mutableStateOf(false) }
    val still = LocalReduceMotion.current
    val handover = LocalBubbleHandover.current
    val flight = LocalSendFlight.current
    val rise = with(LocalDensity.current) { 10.dp.roundToPx() }
    // A removed message stays on screen while it scales away. With motion
    // reduced it is in the chat in that very frame, and goes from here in it.
    val held = remember { HeldChips() }
    var gone by remember { mutableStateOf(emptySet<String>()) }
    val shown = stackChips(held.chips, queued) { still || it in gone || handover != null && it in handover.left }
    val first = !held.shown
    SideEffect {
        held.chips = shown
        held.shown = true
        if (gone.isNotEmpty() && queued.any { it.key in gone }) gone = gone - queued.map { it.key }.toSet()
    }
    FootStack(6.dp, still, Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter).padding(start = 48.dp)) {
        Row(
            Modifier.layoutId(FootSpot("", going = false)),
            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            Sym("clock", IosFont.caption.medium, Theme.Text.secondary)
            T(if (queued.size == 1) "Queued" else "${queued.size} queued", IosFont.caption.medium, Theme.Text.secondary)
            // One at a time: the agent's box holds the words on their way back.
            val busy = sending || taking
            if (sendNow != null) QueuedAction("Send now", busy) {
                sending = true
                scope.launch {
                    sendNow()
                    // A second press doesn't go out while the first is
                    // on its way; the stack goes once taken in.
                    delay(3000)
                    sending = false
                }
            }
            if (edit != null) QueuedAction("Edit", busy) {
                taking = true
                scope.launch {
                    try { edit() } finally { taking = false }
                }
            }
        }
        shown.forEach { q ->
            key(q.chip.key) {
                val id = q.chip.key
                // Its bubble brings it in, or the stack itself does.
                val state = remember {
                    val brought = first || flight?.hides(id) == true || handover?.hides(BubbleHandover.Spot(BubbleHandover.Place.Queue, id)) == true
                    MutableTransitionState(brought)
                }
                state.targetState = !q.going
                AnimatedVisibility(
                    state,
                    Modifier.layoutId(FootSpot(id, q.going)),
                    // The ones above are on their way up from here still.
                    enter = fadeIn(tween(220, 70, Motion.enter)).let { fade ->
                        if (still) fade else fade + slideInVertically(tween(220, 70, Motion.enter)) { rise }
                    },
                    exit = fadeOut(Motion.snappy()) + scaleOut(Motion.snappy(), 0.9f, TransformOrigin(1f, 1f)),
                ) {
                    T(
                        AgentQueued.display(q.chip.text),
                        IosFont.subheadline,
                        Theme.Text.secondary,
                        Modifier.sendFlightTarget(id).bubbleSpot(BubbleHandover.Place.Queue, id, leaves = true)
                            .floatingChrome(RoundedCornerShape(16.dp)).padding(horizontal = 12.dp, vertical = 8.dp),
                        maxLines = 3,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                if (q.going && state.isIdle && !state.currentState) LaunchedEffect(Unit) { gone = gone + id }
                DisposableEffect(handover) { onDispose { handover?.forget(id) } }
            }
        }
    }
}

@Composable
private fun QueuedAction(label: String, busy: Boolean, run: () -> Unit) {
    androidx.compose.material3.Text("·", style = IosFont.caption.medium, color = Theme.Text.tertiary)
    T(
        label,
        IosFont.caption.medium,
        if (busy) Theme.Text.tertiary else Theme.Text.primary,
        Modifier.clickable(remember { MutableInteractionSource() }, null, enabled = !busy) {
            Haptics.selection()
            run()
        }.padding(vertical = 6.dp),
    )
}

/** What the stack drew last. */
private class HeldChips {
    var chips: List<StackChip> = emptyList()
    var shown = false
}

/** A chip of the stack. [going]: the queue is without it, and it is on its
 *  way out. */
internal data class StackChip(val chip: QueuedChip, val going: Boolean)

/** The stack's chips: those [queued], and each of [before] that is on its way
 *  out where it was. [over]: it is gone already, or left as a bubble. */
internal fun stackChips(before: List<StackChip>, queued: List<QueuedChip>, over: (String) -> Boolean): List<StackChip> {
    val live = queued.mapTo(HashSet()) { it.key }
    val out = queued.distinctBy { it.key }.mapTo(ArrayList(queued.size + 1)) { StackChip(it, going = false) }
    before.forEachIndexed { i, c ->
        if (c.chip.key !in live && !over(c.chip.key)) out.add(minOf(i, out.size), StackChip(c.chip, going = true))
    }
    return out
}

private data class FootSpot(val key: String, val going: Boolean)

/** One thing of the stack: how far its foot is above the stack's, and still
 *  has to go there. */
private class Foot(var at: Int) { val way = PageWay() }

private class Feet : HashMap<String, Foot>() {
    var run: Job? = null
    /** Moved: what stands on them is placed again. */
    var moves by mutableIntStateOf(0)
}

/**
 * A column that hangs from its foot. Its height is the new one at once, which
 * the band around it goes to by itself ([settlesHeight]); what stands in it
 * moves there by the same spring, so the head stays at the band's edge. What is going takes no
 * room any more and stays where it was.
 */
@Composable
private fun FootStack(gap: Dp, still: Boolean, modifier: Modifier, content: @Composable () -> Unit) {
    val feet = remember { Feet() }
    val scope = rememberCoroutineScope()
    Layout(content, modifier) { measurables, constraints ->
        val loose = constraints.copy(minWidth = 0, minHeight = 0)
        val spots = measurables.map { it.layoutId as FootSpot }
        val placed = measurables.map { it.measure(loose) }
        feet.keys.retainAll(spots.mapTo(HashSet()) { it.key })
        val space = gap.roundToPx()
        var top = 0
        for (i in placed.indices.reversed()) {
            if (spots[i].going) continue
            val foot = feet.getOrPut(spots[i].key) { Foot(top) }
            if (still) foot.way.rest() else foot.way.off((foot.at - top).toFloat())
            foot.at = top
            top += placed[i].height + space
        }
        if (feet.run?.isActive != true && feet.values.any { it.way.left != 0f }) feet.run = PageWay.run(scope, { feet.values.map { it.way } }) { feet.moves += 1 }
        val height = constraints.constrainHeight(maxOf(0, top - space))
        layout(constraints.maxWidth, height) {
            feet.moves
            placed.forEachIndexed { i, p ->
                val foot = feet[spots[i].key]?.let { it.at + it.way.left.roundToInt() } ?: 0
                p.placeRelative(constraints.maxWidth - p.width, height - foot - p.height)
            }
        }
    }
}
