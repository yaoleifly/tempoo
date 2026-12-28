// The rail at a conversation's right edge: a tick for each message the
// reader sent, the one being read lit. Hold it and a card shows the message
// under the finger, the ticks nearest it swelling; letting go lands the
// conversation on that message. Alma's chats and herdr agents both have it.
// Port of Chat/TurnRail.swift.

package me.yetone.alma.chat

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.snap
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.referentialEqualityPolicy
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.PointerEvent
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerId
import androidx.compose.ui.input.pointer.changedToDownIgnoreConsumed
import androidx.compose.ui.layout.layout
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.node.ModifierNodeElement
import androidx.compose.ui.node.PointerInputModifierNode
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.constrain
import androidx.compose.ui.unit.IntSize
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.Motion
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.softShadow
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n
import kotlin.math.abs
import kotlin.math.exp
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt

/** A message the reader sent, as the rail's card shows it: on one line. */
data class TurnRailMark(val id: String, val text: String) {
    companion object {
        fun of(id: String, text: String): TurnRailMark {
            // A lead's report or an operation's words go by their title.
            val line = firstLine(RelayNote.shown(text), 400)
            return TurnRailMark(id, line.ifEmpty { L10n.tr("Attachment") })
        }

        /** The first [max] characters of [text] with every run of white space
         *  one space, and none before the first word. Read only that far:
         *  every message sent was split whole each time its chat opened, a
         *  pasted log to its last line (postmortem/424). */
        internal fun firstLine(text: String, max: Int): String {
            val out = StringBuilder(minOf(text.length, max))
            var gap = false
            for (c in text) {
                if (c.isWhitespace()) { gap = out.isNotEmpty(); continue }
                if (gap) { gap = false; out.append(' ') }
                if (out.length >= max) break
                out.append(c)
                if (out.length >= max) break
            }
            return out.toString()
        }

        /** A long thread's rail: [loaded], the marks of the messages held
         *  (the latest part of the path), over [all], every message sent on
         *  the path as the computer lists them. The ones before the first
         *  held message it lists come first; then the held ones, in their
         *  order (one it lacks, sent since it was asked for, stays where it
         *  is). A list that has none of the held ones (another path), or
         *  none at all, leaves the held ones alone. */
        fun merged(loaded: List<TurnRailMark>, all: List<TurnRailMark>?): List<TurnRailMark> {
            if (all == null || loaded.isEmpty()) return loaded
            val pos = HashMap<String, Int>()
            all.forEachIndexed { i, m -> pos.putIfAbsent(m.id, i) }
            val first = loaded.mapNotNull { pos[it.id] }.minOrNull() ?: return loaded
            val held = loaded.mapTo(HashSet()) { it.id }
            return all.subList(0, first).filter { it.id !in held } + loaded
        }
    }
}

/**
 * The message being read, from where the list has its rows: the last one
 * whose top is above the upper part of the reading area; at the end, the
 * last one in view. [rowOf] gives a message's row in the list (null: not
 * loaded, before every row), [within] how far down that row it starts (rows
 * that hold more than one message). With none above the line, the one just
 * before the first that has a row.
 */
@Composable
fun rememberTurnRailCurrent(
    list: LazyListState,
    marks: List<TurnRailMark>,
    rowOf: (String) -> Int?,
    within: (String) -> Int = { 0 },
): Int? {
    val currentMarks by rememberUpdatedState(marks)
    // Held by identity: two references to one local function are equal
    // whatever each of them captured, so by equality the first one stayed,
    // looking rows up in the chat as it was when it opened (postmortem/411).
    val currentRowOf by remember { mutableStateOf(rowOf, referentialEqualityPolicy()) }.apply { value = rowOf }
    val currentWithin by remember { mutableStateOf(within, referentialEqualityPolicy()) }.apply { value = within }
    // Each mark's row, -1 without one: looked up when the marks or the rows
    // change, never by a frame of a scroll, which only reads them.
    val markRows by remember {
        derivedStateOf(referentialEqualityPolicy()) {
            val ms = currentMarks
            val row = currentRowOf
            ms to IntArray(ms.size) { row(ms[it].id) ?: -1 }
        }
    }
    val current by remember(list) {
        derivedStateOf {
            val (ms, rows) = markRows
            val info = list.layoutInfo
            val visible = info.visibleItemsInfo
            if (ms.isEmpty() || visible.isEmpty()) return@derivedStateOf null
            val first = visible.first().index
            val last = visible.last().index
            val atEnd = last >= info.totalItemsCount - 1 && !list.canScrollForward
            val height = info.viewportEndOffset - info.afterContentPadding
            val line = if (atEnd) height else (height * 0.4f).toInt()
            var found: Int? = null
            // The first message with a row: those before it aren't loaded
            // (older pages of a herdr chat), so they're above what's read.
            var firstPlaced: Int? = null
            for (i in ms.indices) {
                val row = rows[i]
                if (row < 0) continue
                if (firstPlaced == null) firstPlaced = i
                val top = when {
                    row < first -> Int.MIN_VALUE
                    row > last -> Int.MAX_VALUE
                    else -> (visible.firstOrNull { it.index == row }?.offset ?: continue) + currentWithin(ms[i].id)
                }
                if (top <= line) found = i else break
            }
            found ?: if (firstPlaced == null) ms.lastIndex else maxOf(0, firstPlaced - 1)
        }
    }
    return current
}

private val Gap = 15.dp
private val Edge = 4.dp
private val Tick = 6.dp
private val LitTick = 11.dp
private val Swell = 18.dp
private val Reach = 26.dp
internal const val TURN_RAIL_TOUCH_WIDTH_DP = 30f
private val TouchWidth = TURN_RAIL_TOUCH_WIDTH_DP.dp

/** Whether the chat pane currently shows a TurnRail scrubber on its right edge. */
internal val LocalHasTurnRail = androidx.compose.runtime.staticCompositionLocalOf<() -> Boolean> { { false } }
private val CardHeight = 112.dp
/** At rest a long chat shows this many ticks, the page holding the one
 *  being read; the whole rail, packed close, only while held. Hundreds of
 *  them at rest made a long grey bar down the edge (Discord: tangcuyu).
 *  iOS: TurnRail.restTicks. */
internal const val RestTicks = 21

/** Fewer where they don't fit: over a keyboard the page's two ends were cut
 *  off, and with them the lit tick at the end of the chat. In dp.
 *  iOS: TurnRail.restingTicks(fitting:). */
internal fun restingTicks(height: Float, gap: Float = 15f): Int =
    if (height <= 0f) RestTicks else min(RestTicks, max(3, ((height - 16f) / gap).toInt() + 1))
private val Radius = 18.dp

/** The turn rail over a conversation, when it has two messages sent or more. */
@Composable
fun TurnRail(
    marks: List<TurnRailMark>,
    current: Int?,
    modifier: Modifier = Modifier,
    jump: (String) -> Unit,
) {
    // Fading out (find opened, the chat emptied), it keeps the marks it had.
    val shown = remember { arrayOf(marks) }
    if (marks.size > 1) shown[0] = marks
    AnimatedVisibility(marks.size > 1, modifier.fillMaxSize().then(ShareTouches), enter = fadeIn(tween(200, easing = Motion.enter)), exit = fadeOut(tween(150, easing = Motion.enter))) {
        if (shown[0].size > 1) TurnRailBody(shown[0], current?.takeIf { it in shown[0].indices }, jump)
    }
}

@Composable
private fun TurnRailBody(marks: List<TurnRailMark>, current: Int?, jump: (String) -> Unit) {
    var pick by remember { mutableStateOf<Int?>(null) }
    var fingerY by remember { mutableStateOf<Float?>(null) }
    val reduceMotion = LocalReduceMotion.current
    val currentMarks by rememberUpdatedState(marks)
    val currentJump by rememberUpdatedState(jump)
    LaunchedEffect(pick) { if (pick != null) Haptics.selection() }
    // ALMA_DEV_TURN_RAIL=<index>: the card open on that message;
    // ALMA_DEV_TURN_RAIL_JUMP=<index>: a moment in, a jump to it.
    LaunchedEffect(Unit) {
        val i = me.yetone.alma.support.DevFlags.env("ALMA_DEV_TURN_RAIL")?.toIntOrNull()
        if (i != null && i in marks.indices) pick = i
        val j = me.yetone.alma.support.DevFlags.env("ALMA_DEV_TURN_RAIL_JUMP")?.toIntOrNull() ?: return@LaunchedEffect
        kotlinx.coroutines.delay(2_000)
        currentMarks.getOrNull(j)?.let { currentJump(it.id) }
    }

    // The box's size, read where the rail is drawn and laid out rather
    // than composed: the composer riding the keyboard resizes the rail on
    // every frame, and a BoxWithConstraints composed all of it again on
    // each of those. The width (the card's) only moves on rotation; the
    // height is composed only while a finger holds the rail.
    val boxW = remember { mutableIntStateOf(0) }
    val boxH = remember { mutableIntStateOf(0) }
    Box(Modifier.fillMaxSize().onSizeChanged { boxW.intValue = it.width; boxH.intValue = it.height }) {
        val density = LocalDensity.current
        val w = boxW.intValue.toFloat()
        val n = marks.size

        // The lit tick glides from one message to the next.
        val lit = pick ?: current
        val litAt by animateFloatAsState((lit ?: -10).toFloat(), if (reduceMotion || lit == null) snap() else tween(180, easing = Motion.move), label = "rail-lit")
        // The swell fades in under the finger and out after it.
        val swellOn by animateFloatAsState(if (fingerY != null) 1f else 0f, if (reduceMotion) snap() else tween(if (fingerY != null) 120 else 200, easing = Motion.enter), label = "rail-swell")
        // Where the finger last was, so the swell fades out in place.
        val lastFingerBox = remember { FloatArray(1) }
        fingerY?.let { lastFingerBox[0] = it }
        val lastFinger = lastFingerBox[0]
        val ink = Theme.Text.primary
        val resting = pick == null && fingerY == null && n > RestTicks
        Canvas(Modifier.fillMaxSize()) {
            val w = size.width
            val h = size.height
            val geo = RailGeometry(h, n, this)
            val step = geo.step
            fun tickY(i: Int) = geo.tickY(i)
            val tick = Tick.toPx()
            val litTick = LitTick.toPx()
            val swell = Swell.toPx()
            val reach = Reach.toPx()
            val edge = Edge.toPx()
            val thick = if (step < 5.dp.toPx()) 1.5.dp.toPx() else 2.dp.toPx()
            if (resting) {
                // A page of ticks around the one being read, at the usual
                // spacing; its ends fade where the chat goes on.
                val gap = Gap.toPx()
                val cap = restingTicks(h.toDp().value, Gap.value)
                val restStart = min(((current ?: (n - 1)) / cap) * cap, n - cap)
                val top = (h - gap * (cap - 1)) / 2
                for (k in 0 until cap) {
                    val i = restStart + k
                    val fromTop = if (restStart > 0) k else cap
                    val fromBottom = if (restStart + cap < n) cap - 1 - k else cap
                    val fade = min(1f, (min(fromTop, fromBottom) + 1) / 4f)
                    val on = (1f - abs(i - litAt)).coerceIn(0f, 1f)
                    val width = tick + (litTick - tick) * on
                    val alpha = 0.28f * fade * (1 - on) + 0.95f * on
                    val y = top + k * gap
                    drawRoundRect(
                        ink.copy(alpha = alpha),
                        topLeft = Offset(w - edge - width, y - 1.dp.toPx()),
                        size = Size(width, 2.dp.toPx()),
                        cornerRadius = CornerRadius(1.dp.toPx()),
                    )
                }
                return@Canvas
            }
            for (i in 0 until n) {
                val y = tickY(i)
                val d = (y - lastFinger) / reach
                val near = exp(-d * d) * swellOn
                val on = (1f - abs(i - litAt)).coerceIn(0f, 1f)
                val width = tick + (litTick - tick) * on + swell * near
                val alpha = (0.28f + 0.5f * near) * (1 - on) + 0.95f * on
                drawRoundRect(
                    ink.copy(alpha = alpha),
                    topLeft = Offset(w - edge - width, y - thick / 2),
                    size = Size(width, thick),
                    cornerRadius = CornerRadius(thick / 2),
                )
            }
        }

        // The card: the message under the finger, its place among them over
        // it; another card peeks out behind, the next ones in the pile.
        // The card keeps its message while it fades out.
        val lastPick = remember { IntArray(1) }
        pick?.let { lastPick[0] = it }
        val shown = lastPick[0].coerceIn(0, max(n - 1, 0))
        val cardH = with(density) { CardHeight.toPx() }
        val slidePx = with(density) { 12.dp.roundToPx() }
        // Let go, the card fades out where it was.
        val lastCy = remember { FloatArray(1) }
        if (pick != null) {
            val h = boxH.intValue.toFloat()
            val tickY = RailGeometry(h, n, density).tickY(shown)
            lastCy[0] = max(min(max(tickY, cardH / 2 + with(density) { 14.dp.toPx() }), h - cardH / 2 - with(density) { 8.dp.toPx() }), 0f)
        }
        val cy = lastCy[0]
        val cardY by animateFloatAsState(cy, if (reduceMotion || pick == null) snap() else tween(180, easing = Motion.move), label = "rail-card")
        val cardW = min(with(density) { 320.dp.toPx() }, w - with(density) { (16.dp + Edge + LitTick + Swell + 22.dp).toPx() }).coerceAtLeast(0f)
        val right = w - with(density) { (Edge + LitTick + Swell + 14.dp).toPx() }
        val shape = RoundedCornerShape(Radius)
        val enter = tween<Float>(220, easing = Motion.enter)
        val leave = tween<Float>(150, easing = Motion.enter)
        AnimatedVisibility(
            pick != null,
            Modifier.offset { androidx.compose.ui.unit.IntOffset((right - cardW).roundToInt(), (cardY - cardH / 2).roundToInt()) },
            enter = fadeIn(enter) + if (reduceMotion) fadeIn(snap()) else scaleIn(enter, initialScale = 0.95f, transformOrigin = TransformOrigin(1f, 0.5f)),
            exit = fadeOut(leave) + if (reduceMotion) fadeOut(snap()) else scaleOut(leave, targetScale = 0.95f, transformOrigin = TransformOrigin(1f, 0.5f)),
        ) {
            val cardWdp = with(density) { cardW.toDp() }
            Box(Modifier.width(cardWdp).height(CardHeight)) {
                // The pile: the ones before it, a few at most.
                val pile = min(shown, 3)
                for (k in 2 downTo 0) {
                    val there by animateFloatAsState(if (k < pile) 1f else 0f, if (reduceMotion) snap() else tween(180, easing = Motion.move), label = "rail-pile")
                    if (there > 0f) Box(
                        Modifier.fillMaxSize()
                            .graphicsLayer {
                                alpha = (0.6f - 0.12f * k) * there
                                scaleX = 1f - 0.035f * (k + 1)
                                translationY = -6.dp.toPx() * (k + 1)
                                transformOrigin = TransformOrigin(0.5f, 0f)
                            }
                            .floatingChrome(shape),
                    )
                }
                Column(
                    Modifier.fillMaxSize().softShadow(shape, 0.12f, 14.dp, 5.dp).floatingChrome(shape).clipToBounds()
                        .padding(horizontal = 16.dp, vertical = 13.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    T("${shown + 1} / $n", IosFont.caption2, Theme.Text.secondary, maxLines = 1)
                    AnimatedContent(
                        shown,
                        transitionSpec = {
                            val dir = if (targetState > initialState) 1 else -1
                            val inSpec = tween<androidx.compose.ui.unit.IntOffset>(220, easing = Motion.enter)
                            val outSpec = tween<androidx.compose.ui.unit.IntOffset>(150, easing = Motion.enter)
                            if (reduceMotion) fadeIn(tween(150)) togetherWith fadeOut(tween(120))
                            else (slideInVertically(inSpec) { slidePx * dir } + fadeIn(tween(220, easing = Motion.enter))) togetherWith
                                (slideOutVertically(outSpec) { -slidePx * dir } + fadeOut(tween(150, easing = Motion.enter)))
                        },
                        label = "rail-text",
                    ) { i ->
                        Text(
                            currentMarks.getOrNull(i)?.text.orEmpty(),
                            Modifier.fillMaxWidth(),
                            color = Theme.Text.primary,
                            style = IosFont.subheadline,
                            maxLines = 4,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
            }
        }

        // Where the finger takes hold: a strip at the edge over the rail,
        // well past its first and last ticks (a hold there picks the end
        // one), as on iOS. It used to reach 18dp past them, so a thumb a
        // little below the last tick scrolled the conversation instead
        // (Discord: Been). The scroll-to-end arrow is over it, and keeps
        // its own taps.
        // Where the strip was last laid out, for the finger on it.
        val laidOut = remember { FloatArray(2) }
        val now = current ?: (n - 1)
        fun follow(y: Float) {
            val at = laidOut[1] + y
            fingerY = at
            val i = RailGeometry(laidOut[0], n, density).index(at)
            if (i != pick) pick = i
        }
        Box(
            Modifier
                .layout { measurable, constraints ->
                    val bw = if (constraints.hasBoundedWidth) constraints.maxWidth else 0
                    val h = if (constraints.hasBoundedHeight) constraints.maxHeight.toFloat() else 0f
                    val geo = RailGeometry(h, n, this)
                    val touchTop = max(geo.railTop - 44.dp.toPx(), 0f)
                    val touchBottom = max(min(geo.railTop + geo.span + 44.dp.toPx(), h), touchTop + geo.span)
                    val touchH = max(touchBottom - touchTop, 0f)
                    laidOut[0] = h
                    laidOut[1] = touchTop
                    val p = measurable.measure(constraints.constrain(Constraints.fixed(TouchWidth.roundToPx(), touchH.toDp().roundToPx())))
                    layout(p.width, p.height) { p.place((bw - TouchWidth.toPx()).roundToInt(), touchTop.roundToInt()) }
                }
                .semantics {
                    contentDescription = L10n.tr("Your Messages")
                    stateDescription = "${now + 1} / $n"
                    customActions = listOf(
                        CustomAccessibilityAction(L10n.tr("Earlier Message")) { if (now > 0) { currentJump(currentMarks[now - 1].id); true } else false },
                        CustomAccessibilityAction(L10n.tr("Later Message")) { if (now < n - 1) { currentJump(currentMarks[now + 1].id); true } else false },
                    )
                }
                .railGrip(
                    slop = with(density) { 10.dp.toPx() },
                    onGrab = { y -> follow(y) },
                    onMove = { y -> follow(y) },
                    onRelease = { lifted ->
                        val at = pick
                        fingerY = null
                        pick = null
                        val ms = currentMarks
                        if (lifted && at != null && at in ms.indices) currentJump(ms[at].id)
                    },
                ),
        )
    }
}

/**
 * Where the ticks sit in a rail [h] pixels tall: one every 15dp, centred in
 * the reading area, closer together when there are more than fit; clear of
 * the scroll-to-end arrow.
 */
private class RailGeometry(h: Float, private val n: Int, density: androidx.compose.ui.unit.Density) {
    val step: Float
    val span: Float
    val railTop: Float

    init {
        val room = with(density) { max(h - 160.dp.toPx(), 40.dp.toPx()) }
        step = min(with(density) { Gap.toPx() }, room / max(n - 1, 1))
        span = step * (n - 1)
        railTop = (h - span) / 2
    }

    fun tickY(i: Int) = railTop + i * step

    fun index(y: Float): Int {
        val at = (y - railTop) / step
        return if (step <= 0f || !at.isFinite() || n < 1) 0 else at.coerceIn(0f, (n - 1).toFloat()).roundToInt()
    }
}

/** How long a finger rests on the rail's strip before it holds the rail. */
private const val HoldMillis = 220L

/**
 * How a finger takes hold of the rail: by resting a moment on the strip at
 * its edge, as a scroll indicator is grabbed. The strip used to take every
 * touch that landed on it, so a right thumb scrolling a long conversation
 * near the edge picked a message and jumped there on lifting (Discord:
 * Been). The strip shares the touch with the list under it: one that moves
 * before the hold is up is the list's and scrolls it; once held, the strip
 * consumes the moves, which the list's scrolling then leaves alone.
 */
private fun Modifier.railGrip(slop: Float, onGrab: (Float) -> Unit, onMove: (Float) -> Unit, onRelease: (Boolean) -> Unit): Modifier =
    this then RailGripElement(slop, onGrab, onMove, onRelease)

private data class RailGripElement(
    val slop: Float,
    val onGrab: (Float) -> Unit,
    val onMove: (Float) -> Unit,
    val onRelease: (Boolean) -> Unit,
) : ModifierNodeElement<RailGripNode>() {
    override fun create() = RailGripNode(slop, onGrab, onMove, onRelease)
    override fun update(node: RailGripNode) {
        node.slop = slop
        node.onGrab = onGrab
        node.onMove = onMove
        node.onRelease = onRelease
    }
}

private class RailGripNode(
    var slop: Float,
    var onGrab: (Float) -> Unit,
    var onMove: (Float) -> Unit,
    var onRelease: (Boolean) -> Unit,
) : Modifier.Node(), PointerInputModifierNode {
    private var finger: PointerId? = null
    private var start = Offset.Zero
    private var last = Offset.Zero
    private var held = false
    private var timer: Job? = null

    override fun sharePointerInputWithSiblings() = true

    override fun onPointerEvent(pointerEvent: PointerEvent, pass: PointerEventPass, bounds: IntSize) {
        if (pass != PointerEventPass.Initial) return
        // A finger whose lift never came (the touch went to a menu's window)
        // is let go when a new one lands, so the rail doesn't keep holding
        // a touch that is over.
        if (finger != null && pointerEvent.changes.none { it.id == finger } &&
            pointerEvent.changes.any { it.changedToDownIgnoreConsumed() }
        ) end(lifted = false)
        val id = finger
        if (id == null) {
            val down = pointerEvent.changes.firstOrNull { it.changedToDownIgnoreConsumed() } ?: return
            finger = down.id
            start = down.position
            last = down.position
            held = false
            timer = coroutineScope.launch {
                delay(HoldMillis)
                if (finger != null && !held) {
                    held = true
                    onGrab(last.y)
                }
            }
            return
        }
        val change = pointerEvent.changes.firstOrNull { it.id == id } ?: return
        if (!change.pressed) {
            if (held) change.consume()
            end(lifted = held)
            return
        }
        last = change.position
        if (held) {
            change.consume()
            onMove(last.y)
        } else if ((last - start).getDistance() > slop) {
            // Moved before the hold was up: a scroll, the list's.
            end(lifted = false)
        }
    }

    override fun onCancelPointerInput() = end(lifted = false)

    override fun onDetach() {
        timer?.cancel()
        timer = null
        finger = null
        held = false
    }

    private fun end(lifted: Boolean) {
        timer?.cancel()
        timer = null
        val was = held
        finger = null
        held = false
        if (was) onRelease(lifted)
    }
}

/**
 * The rail over the list lets the list have the touches the rail is under:
 * Compose hands a touch to the siblings below only when the topmost child
 * says so in its own modifiers, and the strip that does is a few layouts
 * down.
 */
private data object ShareTouches : ModifierNodeElement<ShareTouchesNode>() {
    override fun create() = ShareTouchesNode()
    override fun update(node: ShareTouchesNode) {}
}

private class ShareTouchesNode : Modifier.Node(), PointerInputModifierNode {
    override fun sharePointerInputWithSiblings() = true
    override fun onPointerEvent(pointerEvent: PointerEvent, pass: PointerEventPass, bounds: IntSize) {}
    override fun onCancelPointerInput() {}
}
