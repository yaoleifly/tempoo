package me.yetone.alma.design

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.spring
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.requiredWidth
import androidx.compose.foundation.layout.offset
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.unit.toSize
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.math.max
import kotlin.math.roundToInt

/**
 * The words of a send fly from the composer to where their bubble lands,
 * as one piece of text (ChatGPT does this): the composer clears, the same
 * glyphs lift off, the bubble's pill grows in around them on the way, and
 * they settle exactly where the real bubble is drawn, which then takes
 * their place in the same frame. Nothing fades in, nothing jumps.
 * (iOS: Design/SendFlight.swift.)
 *
 * It only draws ([SendFlightLayer], over the whole chat, composer
 * included); the row stays where layout puts it, hidden while the words
 * fly ([sendFlightTarget]), and reports where it is on every layout, so
 * the flight follows the pin's scroll and the keyboard going down.
 *
 * Rows are keyed by their send key (`ChatMessage.sendKey`, postmortem/364),
 * never by an id the server swaps in.
 *
 * A flight that never finds its bubble (an edit, a send that didn't add
 * a row, a chat closed mid-way) lands on its own: the words never hang.
 */
@Stable
class SendFlight {
    data class Launch(val id: Int, val text: String, /** The composer's text box, in window coordinates. */ val from: Rect)

    var launch by mutableStateOf<Launch?>(null); private set
    /** The row the words land in, hidden until they do. */
    var key by mutableStateOf<String?>(null); private set
    /** Where that row's bubble is now, in window coordinates. */
    var target by mutableStateOf<Rect?>(null); private set
    /** [target] is the words' own box, in a bubble that shows already (one
     *  with a quote over them): no pill comes in round these. */
    var bare by mutableStateOf(false); private set
    /** The field the words left, where it is now. */
    internal var field: SendFlightOrigin? = null; private set
    /** The words and their pill as last drawn: where another bubble takes
     *  over from them mid-way (agents/BubbleHandover.kt). */
    internal var drawn: Drawn? = null
    private var seq = 0

    /** [box]: the pill, in window coordinates. [grown]: how much of its
     *  padding it has. [filled]: how much of its fill has come in. */
    data class Drawn(val box: Rect, val grown: Float, val filled: Float)

    /** The composer is sending [text] from [field]. The send then claims it
     *  for its row ([claim]) in the same turn the row is added. */
    fun start(text: String, field: SendFlightOrigin) {
        val from = field.rect
        if (!flies(text) || from.width <= 1f) return land()
        seq += 1
        this.field = field
        drawn = null
        launch = Launch(seq, text, from)
        key = null
        target = null
        bare = false
    }

    /** The row [key] shows these words. */
    fun claim(key: String, text: String) {
        val launch = launch ?: return
        if (this.key != null || launch.text != text) return
        this.key = key
    }

    /** Returns with the words down, or in the time that takes at most. */
    suspend fun down() {
        if (launch != null) withTimeoutOrNull(CAP_MS) { snapshotFlow { launch }.first { it == null } }
    }

    fun hides(key: String): Boolean = launch != null && this.key == key

    fun report(key: String, frame: Rect, bare: Boolean = false) {
        if (launch == null || key != this.key || frame.width <= 1f || frame == target) return
        this.bare = bare
        target = frame
    }

    /** The row went away mid-flight (a real message replaced the shown
     *  one): the words go with it. */
    fun vanished(key: String) {
        if (launch != null && key == this.key) land()
    }

    /** The words are down: the row shows in the same frame they go. */
    fun land(id: Int? = null) {
        val launch = launch ?: return
        if (id != null && launch.id != id) return
        this.launch = null
        key = null
        target = null
        field = null
        drawn = null
    }

    companion object {
        /** Words worth flying: typed, not a paste of pages. */
        fun flies(text: String): Boolean = text.isNotEmpty() && text.length <= 600

        /** No bubble to fly to by then: the words drop rather than wait. */
        const val FIND_MS = 450L
        /** However the flight goes, it is down by then. */
        const val CAP_MS = 2_000L
    }
}

/** The chat's flight, for the rows that can be its target. */
val LocalSendFlight = staticCompositionLocalOf<SendFlight?> { null }

/** The flight's bubble: what the row draws around its words. [type]: the
 *  bubble's type, where it isn't the field's; the words shrink into it on
 *  their way. [glass]: drawn as glass instead of [fill]. */
data class SendFlightBubble(val insetX: Dp, val insetY: Dp, val radius: Dp, val fill: Color, val type: TextStyle? = null, val glass: GlassPaint? = null) {
    /** How much larger than the bubble's the field's type is. */
    val takeoff: Float get() = type?.let { IosFont.message.fontSize.value / it.fontSize.value } ?: 1f

    /** How large the words are drawn against their own type, [p] of the way. */
    fun scale(p: Float): Float = 1f + (takeoff - 1f) * (1f - p)

    /** The words' left edge on the way from [from] to [end], [p] of the way.
     *  Across leads up: they swing over to the bubble's side early, then
     *  rise (as in ChatGPT's). Drawn larger than they will be, they reach
     *  further right, so it is their right edge that swings over: led by
     *  the left one, a wide bubble touched the screen's edge. */
    fun left(from: Float, end: Rect, p: Float): Float {
        val across = 1 - (1 - p) * (1 - p) * (1 - p)
        return from + (end.left - from) * across - end.width * (takeoff - 1) * (across - p)
    }

    /** The room from line to line of a wrapped message, [p] of the way: the
     *  field's as they leave it, as drawn at [scale], the bubble's own at the
     *  end. In quarter points, so the words are set anew a dozen times and
     *  not on every frame. */
    fun lineHeight(p: Float): TextUnit {
        val end = type?.lineHeight ?: return TextUnit.Unspecified
        if (p >= 1f) return end
        val start = IosFont.message.lineHeight.value / takeoff
        return ((start + (end.value - start) * p) * 4).roundToInt().div(4f).sp
    }

    companion object {
        /** How much of its padding the pill has, [p] of the way. */
        fun grown(p: Float): Float = smoothstep(0.3f, 0.8f, p)

        /** And of its fill. */
        fun filled(p: Float): Float = smoothstep(0.25f, 0.6f, p)
    }
}

/** A sent bubble the words fly into: hidden while they do, and telling the
 *  flight where it is. Put it before the bubble's own background and
 *  padding, so it measures the whole pill. null: not one words fly into.
 *  [bare]: on the words alone, whose bubble shows already. */
fun Modifier.sendFlightTarget(key: String?, bare: Boolean = false): Modifier = if (key == null) this else composed {
    val flight = LocalSendFlight.current ?: return@composed this
    DisposableEffect(flight, key) { onDispose { flight.vanished(key) } }
    // Never a branch: the row's text stays the same node, only its layer
    // goes see-through, so landing swaps nothing in.
    this
        .graphicsLayer { alpha = if (flight.hides(key)) 0f else 1f }
        .onGloballyPositioned { if (flight.hides(key)) flight.report(key, it.windowRect(), bare) }
}

/** Where a node is in the window, unclipped: `boundsInWindow` cuts a row
 *  that is partly under the list's edge, which would squash the bubble. */
fun LayoutCoordinates.windowRect(): Rect = Rect(positionInWindow(), size.toSize())

/** Where a text field's words are, for a flight to start from: written on
 *  every layout, read only on a send, so it never recomposes anything. */
class SendFlightOrigin {
    var rect: Rect = Rect.Zero
}

/** Draws the flight over the chat. Put it over the view that holds both
 *  the conversation and the composer. */
@Composable
fun SendFlightLayer(
    flight: SendFlight,
    bubble: SendFlightBubble,
    modifier: Modifier = Modifier,
    /** How far the page still glides to its end, the row with it: the words
     *  make for where it will be. */
    toCome: () -> Float = { 0f },
    /** The words, at a line height of their own when the bubble has a type. */
    words: @Composable (String, TextUnit) -> Unit,
) {
    val origin = remember { SendFlightOrigin() }
    DisposableEffect(flight) { onDispose { flight.land() } }
    Box(
        modifier.fillMaxSize().clearAndSetSemantics {}
            .onGloballyPositioned { origin.rect = it.windowRect() },
    ) {
        val launch = flight.launch ?: return@Box
        key(launch.id) {
            LaunchedEffect(Unit) {
                delay(SendFlight.FIND_MS)
                if (flight.target == null) return@LaunchedEffect flight.land(launch.id)
                delay(SendFlight.CAP_MS - SendFlight.FIND_MS)
                flight.land(launch.id)
            }
            val at = origin.rect.topLeft
            SendFlightWords(
                launch.from.translate(-at),
                flight.target?.translate(-at),
                bubble,
                flight.bare,
                { flight.field?.rect?.top?.minus(at.y) },
                toCome,
                { box, grown, filled -> if (flight.launch === launch) flight.drawn = SendFlight.Drawn(box.translate(at), grown, filled) },
                { words(launch.text, it) },
            ) { flight.land(launch.id) }
        }
    }
}

/** Fast and without overshoot: iOS's `.spring(response: 0.34,
 *  dampingFraction: 1)`, stiffness (2π / 0.34)². Measured off ChatGPT's
 *  recording, the words are ~55% of the way at 100ms and ~94% at 250ms. */
private val curve = spring<Float>(dampingRatio = 1f, stiffness = 340f, visibilityThreshold = 0.002f)

@Composable
private fun SendFlightWords(
    from: Rect,
    target: Rect?,
    bubble: SendFlightBubble,
    bare: Boolean,
    /** The top of the field, as it is now. */
    field: () -> Float?,
    toCome: () -> Float,
    /** The pill as drawn in this frame, how much of its padding and of its
     *  fill it has. */
    drawn: (Rect, Float, Float) -> Unit,
    words: @Composable (TextUnit) -> Unit,
    landed: () -> Unit,
) {
    val progress = remember { Animatable(0f) }
    // Held where the composer had them until the bubble is laid out (a
    // frame or two), then off.
    val ready = target != null
    LaunchedEffect(ready) {
        if (!ready || progress.value != 0f) return@LaunchedEffect
        progress.animateTo(1f, curve)
        landed()
    }
    val density = LocalDensity.current
    val insetX = if (bare) 0f else with(density) { bubble.insetX.toPx() }
    val insetY = if (bare) 0f else with(density) { bubble.insetY.toPx() }
    val radius = with(density) { bubble.radius.toPx() }
    // The words' box at the end: the bubble less its padding.
    val end = target?.let {
        Rect(it.left + insetX, it.top + insetY, it.right - insetX, it.bottom - insetY)
    } ?: from
    // Never down: a new row can first be laid out at the end of the list,
    // below the field (under the keyboard), and only then come up into
    // place; aimed at it there, the words sank behind the keyboard for a
    // moment. Until the row comes up past the field they make for a line
    // just above it: the field as it is now. As it was, a draft of several
    // lines went up past its bubble by all but one of them, and the bubble
    // showed that much lower.
    val gap = with(density) { 16.dp.toPx() }
    fun top(p: Float): Float {
        val floor = (field() ?: from.top) - (if (ready) end.height else from.height) - gap
        val y = if (ready) minOf(end.top - toCome(), floor) else from.top
        return from.top + (y - from.top) * p
    }
    // Set in the bubble's type and drawn larger on the way, not set anew at
    // each size: the letters keep their places, and the last frame is the
    // bubble's own.
    val width = with(density) { max(1f, if (ready) end.width else end.width / bubble.takeoff).toDp() }
    val lineHeight by remember(bubble) { derivedStateOf { bubble.lineHeight(progress.value.coerceIn(0f, 1f)) } }
    Box(
        Modifier
            // Read while placing and drawing only: a frame of the flight
            // recomposes nothing.
            .offset {
                val p = progress.value.coerceIn(0f, 1f)
                IntOffset(
                    bubble.left(from.left, end, p).roundToInt(),
                    top(p).roundToInt(),
                )
            }
            .drawBehind {
                val p = progress.value.coerceIn(0f, 1f)
                // The pill comes in round the words once they are under
                // way, and has its full padding by the time they arrive.
                val grow = SendFlightBubble.grown(p)
                val shown = SendFlightBubble.filled(p)
                if (bare) return@drawBehind
                val scale = bubble.scale(p)
                val x = insetX * grow
                val y = insetY * grow
                val pill = Size(size.width * scale + 2 * x, size.height * scale + 2 * y)
                drawn(Rect(Offset(bubble.left(from.left, end, p) - x, top(p) - y), pill), grow, shown)
                if (shown <= 0f) return@drawBehind
                if (bubble.glass != null) translate(-x, -y) { with(bubble.glass) { draw(pill, CornerRadius(radius), shown) } }
                else drawRoundRect(
                    bubble.fill.copy(alpha = bubble.fill.alpha * shown),
                    topLeft = Offset(-x, -y),
                    size = pill,
                    cornerRadius = CornerRadius(radius),
                )
            }
            .graphicsLayer {
                val scale = bubble.scale(progress.value.coerceIn(0f, 1f))
                scaleX = scale
                scaleY = scale
                transformOrigin = TransformOrigin(0f, 0f)
            }
            .requiredWidth(width),
    ) { words(lineHeight) }
}

internal fun smoothstep(a: Float, b: Float, x: Float): Float {
    val t = ((x - a) / (b - a)).coerceIn(0f, 1f)
    return t * t * (3 - 2 * t)
}
