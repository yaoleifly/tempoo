// Mouse mode for the Screen page: the phone as a trackpad. A tap that
// clicks where the finger lands is fine on a tablet, but on a phone the
// Mac's menus and buttons are a few points across; here the finger drives
// a pointer drawn over the picture instead, as remote-desktop apps do. One
// finger moves it (accelerated, finer when zoomed), a tap clicks under it,
// two fingers tap to right-click and drag to scroll, a hold then drag
// drags, and a pinch zooms the view as in touch mode, which then follows
// the pointer around.

package me.yetone.alma.artifacts

import android.os.SystemClock
import androidx.compose.ui.input.pointer.util.VelocityTracker
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Fill
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.graphics.drawscope.drawIntoCanvas
import androidx.compose.ui.graphics.asAndroidPath
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerId
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalViewConfiguration
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.medium
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import kotlin.math.abs
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import me.yetone.alma.support.JsonValue
import kotlin.math.hypot
import kotlin.math.roundToInt
import kotlin.math.max
import kotlin.math.min
import me.yetone.alma.support.sharedStateOf

/** Touch or mouse, for every Screen page at once, remembered across launches. */
internal object ScreenPointerMode {
    private const val MOUSE_KEY = "screen.mouseMode"
    private const val HINT_KEY = "screen.mouseHintShown"
    private const val PAD_KEY = "screen.trackpad"
    private const val KEYS_PAD_KEY = "screen.keysPad"

    var mouse by sharedStateOf(DevFlags.screenMouse || Defaults.bool(MOUSE_KEY))
        private set
    /** The gestures card, shown the first time mouse mode turns on. */
    var hint by sharedStateOf(DevFlags.screenMouse)
        private set

    fun toggle(live: ScreenLiveModel) {
        mouse = !mouse
        Defaults.set(MOUSE_KEY, mouse)
        // The pointer starts in the middle, where the eye already is.
        if (mouse) live.centerCursor()
        // The Mac hides its own cursor while the phone draws one.
        live.sendMouseMode()
        if (mouse && !Defaults.bool(HINT_KEY)) {
            Defaults.set(HINT_KEY, true)
            hint = true
        }
        if (!mouse) { hint = false; live.forgetScrollInfo() }
    }

    /** The pad under the picture (upright, mouse mode): shut with its ×,
     *  back from the mode button's long press. Shut, the picture takes its
     *  room and is itself the trackpad. */
    var pad by sharedStateOf(!Defaults.contains(PAD_KEY) || Defaults.bool(PAD_KEY))
        private set

    fun showPad(on: Boolean) {
        pad = on
        Defaults.set(PAD_KEY, on)
    }

    /** The keys-and-trackpad panel under the picture (mouse mode, upright):
     *  a computer's keys with a trackpad of its own under them, switched by
     *  the keys bar's laptop button. Off unless switched on. */
    var keysPad by sharedStateOf(Defaults.bool(KEYS_PAD_KEY))
        private set

    fun showKeysPad(on: Boolean) {
        keysPad = on
        Defaults.set(KEYS_PAD_KEY, on)
    }

    /** The gestures card again, from the Session sheet. */
    fun showHint() {
        hint = true
    }

    fun dismissHint() {
        hint = false
        Defaults.set(HINT_KEY, true)
    }
}

/** The mode switch: an arrow while the phone is a trackpad, a pointing
 *  hand while a tap clicks where it lands. */
@Composable
internal fun ScreenPointerModeButton(live: ScreenLiveModel) {
    val mouse = ScreenPointerMode.mouse
    Box(
        Modifier.size(28.dp)
            .clickable(remember { MutableInteractionSource() }, null) {
                Haptics.selection()
                ScreenPointerMode.toggle(live)
            }
            .semanticsLabel(pointerModeLabel(mouse)),
        contentAlignment = Alignment.Center,
    ) { Sym(pointerModeSymbol(mouse), IosFont.footnote.medium, if (mouse) Theme.accent else Theme.Text.primary) }
}

internal fun pointerModeSymbol(mouse: Boolean) = if (mouse) "cursorarrow" else "hand.point.up.left"
internal fun pointerModeLabel(mouse: Boolean) = if (mouse) "Mouse mode: switch to touch" else "Touch mode: switch to mouse"

// MARK: - Hint

private val mouseGestures = listOf(
    "Drag" to "Move the pointer",
    "Tap" to "Click",
    "Two-finger tap" to "Right-click",
    "Hold, then drag" to "Drag",
    "Two-finger drag" to "Scroll",
    "Pinch" to "Zoom",
)

/** The gestures, once, over the top of the picture; a tap puts it away and
 *  it goes by itself after a while. */
@Composable
internal fun ScreenMouseHint(modifier: Modifier = Modifier) {
    val shown = ScreenPointerMode.hint && ScreenPointerMode.mouse
    LaunchedEffect(shown) {
        // Screenshot runs keep it up.
        if (shown && !DevFlags.screenMouse) {
            delay(9000)
            ScreenPointerMode.dismissHint()
        }
    }
    AnimatedVisibility(
        visible = shown,
        modifier = modifier,
        enter = fadeIn(Motion.snappy()) + slideInVertically(Motion.snappy()) { -it / 3 },
        exit = fadeOut(Motion.snappy()) + slideOutVertically(Motion.snappy()) { -it / 3 },
    ) {
        Column(
            Modifier
                .padding(horizontal = Theme.Spacing.gutter)
                .padding(top = 12.dp)
                .widthIn(max = 440.dp)
                .fillMaxWidth()
                .floatingChrome(RoundedCornerShape(18.dp))
                .clickable(remember { MutableInteractionSource() }, null) {
                    Haptics.selection()
                    ScreenPointerMode.dismissHint()
                }
                .padding(start = 16.dp, end = 10.dp, top = 12.dp, bottom = 14.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Sym("cursorarrow", IosFont.subheadline.semibold, Theme.accent)
                T("Mouse mode", IosFont.subheadline.semibold, Theme.Text.primary, modifier = Modifier.weight(1f))
                Box(Modifier.size(28.dp).semanticsLabel("Dismiss"), contentAlignment = Alignment.Center) {
                    Sym("xmark", IosFont.footnote.semibold, Theme.Text.secondary)
                }
            }
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                for ((gesture, action) in mouseGestures) {
                    Row {
                        T(gesture, IosFont.footnote.medium, Theme.Text.primary, modifier = Modifier.width(128.dp), maxLines = 1)
                        T(action, IosFont.footnote, Theme.Text.secondary, maxLines = 1)
                    }
                }
            }
        }
    }
}

// MARK: - Cursor

/** dp per Mac point for the Mac's own cursor: the arrow comes out the size
 *  the drawn one below is. */
private const val MAC_POINT = 1.15f

/** The Mac's cursor as it is now, sent whenever it changes: the image at
 *  2×, with its size and hotspot in the Mac's points. */
class ScreenCursorShape(
    val id: String,
    val image: ImageBitmap,
    val width: Float,
    val height: Float,
    val hotX: Float,
    val hotY: Float,
) {
    companion object {
        fun from(json: JsonValue): ScreenCursorShape? {
            val id = json["id"]?.string ?: return null
            val b64 = json["png"]?.string ?: return null
            val w = json["width"]?.double ?: return null
            val h = json["height"]?.double ?: return null
            if (w <= 0 || h <= 0) return null
            val bytes = runCatching { android.util.Base64.decode(b64, android.util.Base64.DEFAULT) }.getOrNull() ?: return null
            val bitmap = android.graphics.BitmapFactory.decodeByteArray(bytes, 0, bytes.size) ?: return null
            return ScreenCursorShape(
                id, bitmap.asImageBitmap(), w.toFloat(), h.toFloat(),
                (json["hot_x"]?.double ?: 0.0).toFloat(), (json["hot_y"]?.double ?: 0.0).toFloat(),
            )
        }
    }
}

/** The macOS arrow, tip at the origin, in points of a 17pt-tall cursor. */
private val arrowPoints = listOf(
    0f to 0f, 0f to 15.6f, 3.7f to 12.2f, 6.2f to 17.6f,
    8.5f to 16.6f, 6.1f to 11.4f, 11f to 11.2f,
)

/** The pointer over the picture at `at` (dp inside the viewport), its tip
 *  the hotspot. A fixed size on the phone: zooming shows the Mac bigger,
 *  not the pointer. */
@Composable
internal fun ScreenCursor(at: Offset, shape: ScreenCursorShape?, modifier: Modifier = Modifier) {
    if (shape != null) {
        Canvas(modifier.fillMaxSize()) {
            // The Mac's own cursor, a Mac point to MAC_POINT dp.
            val u = MAC_POINT.dp.toPx()
            drawImage(
                shape.image,
                dstOffset = IntOffset(
                    (at.x * density - shape.hotX * u).roundToInt(),
                    (at.y * density - shape.hotY * u).roundToInt(),
                ),
                dstSize = IntSize((shape.width * u).roundToInt(), (shape.height * u).roundToInt()),
                filterQuality = FilterQuality.High,
            )
        }
        return
    }
    Canvas(modifier.fillMaxSize()) {
        val u = 1.15.dp.toPx()
        val path = Path().apply {
            arrowPoints.forEachIndexed { i, (x, y) -> if (i == 0) moveTo(x * u, y * u) else lineTo(x * u, y * u) }
            close()
        }
        translate(at.x * density, at.y * density) {
            // A soft shadow under it, as the Mac draws one, so it reads on
            // white windows and black ones alike.
            drawIntoCanvas { c ->
                val shadow = android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG).apply {
                    color = android.graphics.Color.argb(70, 0, 0, 0)
                    setShadowLayer(2.5f * density, 0f, 1f * density, android.graphics.Color.argb(110, 0, 0, 0))
                }
                c.nativeCanvas.drawPath(path.asAndroidPath(), shadow)
            }
            drawPath(path, Color.White, style = Fill)
            drawPath(path, Color.Black, style = Stroke(width = 1.1.dp.toPx(), join = StrokeJoin.Miter, miter = 3f))
        }
    }
}

// MARK: - Trackpad

/** Finger speed (dp/s) up to which the pointer follows 1:1, and from which
 *  it moves at the most it ever does (`MAX_GAIN`×). */
private const val SLOW_SPEED = 300f
private const val FAST_SPEED = 1400f
private const val MAX_GAIN = 2.5f
private const val HOLD_MS = 350L
private const val TWO_TAP_MS = 300L

/**
 * The picture as a trackpad. `size` is the picture at 1× and `viewport` the
 * box it shows through (dp); the zoom is the same one touch mode uses.
 * Every touch is consumed, so the sheet never moves with the pointer.
 *
 * One finger held and a second dragging hold the button down at the
 * pointer and move it with the second finger (AnchorDrag); the second may
 * lift and come back to drag on, and the button lets go when the first
 * lifts.
 */
@Composable
internal fun ScreenTrackpad(
    live: ScreenLiveModel,
    size: Size,
    viewport: Size,
    zoom: PageZoom,
    onZoom: (PageZoom) -> Unit,
    /** Where the box sits in this pad when the pad covers the whole room
     *  (dp): a pinch's middle is in the box's own dp. */
    origin: Offset = Offset.Zero,
    modifier: Modifier = Modifier,
    /** Two fingers sliding, in place of a scroll (the laptop deck's zoom
     *  pad): what they would scroll, in display points. */
    onScroll: ((Offset) -> Unit)? = null,
) {
    val sizeS = rememberUpdatedState(size)
    val onScrollS = rememberUpdatedState(onScroll)
    val viewportS = rememberUpdatedState(viewport)
    val originS = rememberUpdatedState(origin)
    val zoomS = rememberUpdatedState(zoom)
    val onZoomS = rememberUpdatedState(onZoom)
    val slop = LocalViewConfiguration.current.touchSlop

    Box(
        modifier.pointerInput(live) {
            val density = this.density
            val slopDp = slop / density
            awaitEachGesture {
                var z = zoomS.value
                fun setZoom(n: PageZoom) {
                    z = n
                    onZoomS.value(n)
                }
                val size = sizeS.value
                val viewport = viewportS.value
                val display = live.displaySize
                // Display points per dp of the 1× picture.
                val pageScale = if (size.width > 0 && display.width > 0) display.width / size.width else 1f

                fun clamp(offset: Offset, scale: Float) = Offset(
                    min(0f, max(viewport.width - size.width * scale, offset.x)),
                    min(0f, max(viewport.height - size.height * scale, offset.y)),
                )

                val hasOverflow = size.width > viewport.width + 0.5f || size.height > viewport.height + 0.5f

                /** Zoomed in (or overflowing in Fill / 1:1), slide the view
                 *  so the pointer stays a margin inside it. */
                fun follow() {
                    if (z.scale <= 1f && !hasOverflow) return
                    val c = live.cursor
                    val kx = if (display.width > 0) size.width / display.width else (1f / pageScale)
                    val ky = if (display.height > 0) size.height / display.height else kx
                    val vx = c.x * kx * z.scale + z.offset.x
                    val vy = c.y * ky * z.scale + z.offset.y
                    val mx = min(56f, viewport.width / 4)
                    val my = min(56f, viewport.height / 4)
                    var o = z.offset
                    if (vx < mx) o = o.copy(x = o.x + (mx - vx)) else if (vx > viewport.width - mx) o = o.copy(x = o.x - (vx - (viewport.width - mx)))
                    if (vy < my) o = o.copy(y = o.y + (my - vy)) else if (vy > viewport.height - my) o = o.copy(y = o.y - (vy - (viewport.height - my)))
                    val taken = clamp(o, z.scale)
                    if (taken != z.offset) setZoom(z.copy(offset = taken))
                }

                var speed = 0f
                var lastAt = 0L
                /** A finger moved `d` (dp) at `t`: the pointer moves with it,
                 *  faster the faster it goes, finer the more it is zoomed. */
                fun moveBy(d: Offset, t: Long) {
                    val dt = max(1L, t - lastAt)
                    lastAt = t
                    // Smoothed, so one jittery sample does not jolt it.
                    speed = speed * 0.5f + (d.getDistance() * 1000f / dt) * 0.5f
                    val k = ((speed - SLOW_SPEED) / (FAST_SPEED - SLOW_SPEED)).coerceIn(0f, 1f)
                    val gain = 1f + (MAX_GAIN - 1f) * k * k * (3f - 2f * k)
                    live.moveCursor(d * (gain * pageScale / z.scale))
                    follow()
                }

                val down = awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
                down.consume()
                // A finger down stops a scroll's glide, as on a trackpad.
                live.stopGlide()
                val twoVelocity = VelocityTracker()
                val primary: PointerId = down.id
                val start = (down.position / density - originS.value)
                var last = start
                lastAt = down.uptimeMillis

                // Pending → Moving | Holding → Dragging; Two → Scrolling | Pinching; Done.
                var phase = Phase.Pending
                var twoAt = 0L
                var twoMid = Offset.Zero
                var twoDist = 1f
                var lastMid = Offset.Zero
                var pinchScale = 1f
                var pinchAnchor = Offset.Zero
                val anchor = AnchorDrag().also { it.began(primary.value, start, down.uptimeMillis) }
                // The button is down for it, and where the dragging finger was.
                var anchorPressed = false
                var moverLast = Offset.Zero

                try {
                while (true) {
                    val event = if (phase == Phase.Pending) {
                        val elapsed = (currentEvent.changes.firstOrNull()?.uptimeMillis ?: down.uptimeMillis) - down.uptimeMillis
                        withTimeoutOrNull(max(1L, HOLD_MS - elapsed)) { awaitPointerEvent(PointerEventPass.Initial) }
                    } else {
                        awaitPointerEvent(PointerEventPass.Initial)
                    }
                    if (event == null) {
                        // Held still: the button goes down once the finger moves.
                        phase = Phase.Holding
                        Haptics.impact(Haptics.Impact.Medium)
                        continue
                    }
                    val pressed = event.changes.filter { it.pressed }
                    val steps = anchor.feed(event) { it / density - originS.value }
                    event.changes.forEach { it.consume() }
                    val now = event.changes.firstOrNull()?.uptimeMillis ?: SystemClock.uptimeMillis()

                    if (anchor.verdict == AnchorDrag.Verdict.Dragging) {
                        var over = false
                        for (step in steps) when (step) {
                            is AnchorDrag.Step.Start -> {
                                // A hold that crept may have pressed already.
                                anchorPressed = phase == Phase.Dragging
                                if (!anchorPressed) { anchorPressed = true; live.pointer("down") }
                                phase = Phase.Done
                                Haptics.selection()
                                moverLast = step.at
                                lastAt = now
                                speed = 0f
                            }
                            is AnchorDrag.Step.MoverBack -> { moverLast = step.at; lastAt = now; speed = 0f }
                            is AnchorDrag.Step.Move -> { moveBy(step.at - moverLast, now); moverLast = step.at }
                            // Lifted with the first still held: the button
                            // stays down, to drag on with a finger back.
                            is AnchorDrag.Step.MoverUp -> {}
                            AnchorDrag.Step.AnchorUp, AnchorDrag.Step.Done -> {
                                if (anchorPressed) { anchorPressed = false; live.pointer("up") }
                                if (step == AnchorDrag.Step.Done) over = true
                            }
                        }
                        if (over || pressed.isEmpty()) break
                        continue
                    }

                    if (pressed.isEmpty()) {
                        // The lift can carry the last bit of travel.
                        if (phase == Phase.Moving || phase == Phase.Dragging) {
                            event.changes.firstOrNull { it.id == primary }?.let { moveBy((it.position / density - originS.value) - last, now) }
                        }
                        when (phase) {
                            Phase.Pending, Phase.Holding -> {
                                if (phase == Phase.Pending) Haptics.impact(Haptics.Impact.Light)
                                live.pointer("click")
                            }
                            Phase.Dragging -> {
                                live.pointer("up")
                                // Let go: the finally's safety up is not owed.
                                phase = Phase.Done
                            }
                            Phase.Two -> if (now - twoAt < TWO_TAP_MS) rightClick(live)
                            Phase.Pinching -> endPinch(z, ::setZoom, ::follow)
                            Phase.Scrolling -> if (onScrollS.value == null) {
                                val v = twoVelocity.calculateVelocity()
                                live.glideScroll(Offset(-v.x / z.scale * pageScale, -v.y / z.scale * pageScale))
                            }
                            else -> {}
                        }
                        break
                    }

                    if (pressed.size >= 2 && phase in setOf(Phase.Pending, Phase.Moving, Phase.Two, Phase.Scrolling, Phase.Pinching)) {
                        val a = (pressed[0].position / density - originS.value)
                        val b = (pressed[1].position / density - originS.value)
                        val mid = (a + b) / 2f
                        val dist = max(1f, hypot(a.x - b.x, a.y - b.y))
                        when (phase) {
                            Phase.Pending, Phase.Moving -> {
                                phase = Phase.Two
                                twoAt = now
                                twoMid = mid
                                twoDist = dist
                                lastMid = mid
                            }
                            Phase.Two -> {
                                val spread = abs(dist - twoDist)
                                val travel = (mid - twoMid).getDistance()
                                if (spread > slopDp * 1.5f && spread > travel) {
                                    phase = Phase.Pinching
                                    pinchScale = z.scale / (dist / twoDist)
                                    pinchAnchor = Offset((mid.x - z.offset.x) / z.scale, (mid.y - z.offset.y) / z.scale)
                                } else if (travel > slopDp) {
                                    phase = Phase.Scrolling
                                    lastMid = mid
                                }
                            }
                            Phase.Scrolling -> {
                                // Natural, as touch mode: the content follows the fingers.
                                val d = mid - lastMid
                                lastMid = mid
                                twoVelocity.addPosition(now, mid)
                                val by = Offset(-d.x / z.scale * pageScale, -d.y / z.scale * pageScale)
                                onScrollS.value?.invoke(by) ?: live.scroll(live.cursor, by)
                            }
                            Phase.Pinching -> {
                                val maxPinch = if (!hasOverflow) PageTouchSurface.maxScale else {
                                    val base = maxOf(size.width, size.height)
                                    val room = maxOf(viewport.width, viewport.height)
                                    if (base > 0f && room > 0f) min(PageTouchSurface.maxScale, maxOf(1f, PageTouchSurface.maxScale * room / base))
                                    else PageTouchSurface.maxScale
                                }
                                val scale = (pinchScale * dist / twoDist).coerceIn(1f, maxPinch)
                                setZoom(PageZoom(scale, clamp(Offset(mid.x - pinchAnchor.x * scale, mid.y - pinchAnchor.y * scale), scale)))
                            }
                            else -> {}
                        }
                        continue
                    }

                    when (phase) {
                        Phase.Two -> {
                            // One of two fingers lifted: a quick, still pair is a right-click.
                            if (now - twoAt < TWO_TAP_MS) rightClick(live)
                            phase = Phase.Done
                            continue
                        }
                        Phase.Scrolling -> {
                            // Let go mid-flick: the scroll glides on.
                            val v = twoVelocity.calculateVelocity()
                            if (onScrollS.value == null) live.glideScroll(Offset(-v.x / z.scale * pageScale, -v.y / z.scale * pageScale))
                            phase = Phase.Done
                            continue
                        }
                        Phase.Pinching -> {
                            if (z.scale < 1.03f) {
                                setZoom(if (hasOverflow) PageZoom(1f, clamp(z.offset, 1f)) else PageZoom())
                            } else {
                                Haptics.selection()
                                follow()
                            }
                            phase = Phase.Done
                            continue
                        }
                        Phase.Done -> continue
                        else -> {}
                    }

                    // One finger: the first one, or whichever is left.
                    val change = pressed.firstOrNull { it.id == primary } ?: pressed[0]
                    val p = (change.position / density - originS.value)
                    when (phase) {
                        Phase.Pending -> if ((p - start).getDistance() > slopDp) {
                            phase = Phase.Moving
                            last = p
                            lastAt = now
                        }
                        Phase.Holding -> if ((p - start).getDistance() > slopDp) {
                            phase = Phase.Dragging
                            live.pointer("down")
                            last = p
                            lastAt = now
                        }
                        Phase.Moving, Phase.Dragging -> {
                            moveBy(p - last, now)
                            last = p
                        }
                        else -> {}
                    }
                }
                } finally {
                    if (anchorPressed || phase == Phase.Dragging) {
                        anchorPressed = false
                        live.pointer("up")
                    }
                }
            }
        },
    )
}

private enum class Phase { Pending, Moving, Holding, Dragging, Two, Scrolling, Pinching, Done }

private fun rightClick(live: ScreenLiveModel) {
    Haptics.impact(Haptics.Impact.Medium)
    live.pointer("right")
}

/** A pinch let go: an all-but-1× zoom snaps back, and the view finds the pointer. */
private fun endPinch(z: PageZoom, setZoom: (PageZoom) -> Unit, follow: () -> Unit) {
    if (z.scale < 1.03f) setZoom(PageZoom()) else { Haptics.selection(); follow() }
}

/**
 * The room the picture has on the full page, worked out in this one place
 * for every way the page is laid out (iOS: ScreenPictureArea): whatever
 * black is left above the picture or at its sides, and the keys and
 * trackpad under it, follow from it, and with "Fit to phone screen" on the
 * Mac's display is made at the picture's shape. In dp from the top of the
 * page the top bar leaves (its bottom edge), edge to edge: nothing of the
 * picture is ever under the bar (iOS photo, the bar over Chrome's tabs,
 * 2026-11-29 21:45), and nothing but the bar's own band is black above it
 * (a foldable half folded, fitting the phone, 16:57).
 */
internal data class ScreenPictureArea(
    val pictureTop: Float,
    val pictureHeight: Float,
    /** Where what is under the picture starts: the pad, or the keys below the fold. */
    val belowTop: Float,
    /** The pad's height. Null while the keyboard covers its room (no pad
     *  rather than a sliver of one; the picture is a trackpad as it is
     *  unsplit), and half folded, where the keys are under the fold. */
    val padHeight: Float?,
    /** The keys-and-trackpad panel's keys, between the picture and the
     *  pad; null in every other layout. */
    val keysTop: Float? = null,
) {
    /** The panel's pad while the phone's keyboard is up: in the keys'
     *  place, down to `floor` (the keys bar's top over the keyboard), so
     *  typing on the phone keeps a trackpad. Null outside the panel, or
     *  when that is under [TYPING_MIN_PAD]. */
    fun typingPad(floor: Float): Float? {
        val top = keysTop ?: return null
        val height = kotlin.math.floor(floor - GAP - top)
        return if (height >= TYPING_MIN_PAD) height else null
    }

    companion object {
        const val MIN_PAD = 140f
        /** The panel's pad over the phone's keyboard: lower than [MIN_PAD]
         *  (it is there only while typing), still well clear of a sliver. */
        const val TYPING_MIN_PAD = 88f
        const val GAP = 12f
        /** The panel: between the picture, the keys and the pad. */
        const val KEYS_GAP = 8f
        /** The panel fitting the phone: the pad's share of what the picture
         *  and the pad split between them (about two fifths, as a remote
         *  desktop app's). */
        const val PAD_SHARE = 0.4f

        /** Half folded on a desk, in the window's dp: the lid from the top
         *  bar's bottom edge (`barBottom`) down to the fold, the keys below it. */
        fun lid(barBottom: Float, foldTop: Float, foldBottom: Float): ScreenPictureArea {
            val top = maxOf(0f, barBottom)
            return ScreenPictureArea(top, maxOf(0f, foldTop - top), maxOf(top, foldTop, foldBottom), null)
        }

        /** Upright in mouse mode, the Mac's own shape: the picture across the
         *  top and a trackpad in what is left above the keys (`floor`), as a
         *  laptop's deck (Discord: 羡鱼). The shape is the Mac's: the
         *  picture right under the top bar, the Mac's menu bar in sight. Null
         *  when what is left is too short to drag a finger across. */
        fun shaped(width: Float, floor: Float, aspect: Float): ScreenPictureArea? {
            if (width <= 2 * GAP || floor <= 0f || aspect <= 0f || !aspect.isFinite()) return null
            val picture = kotlin.math.floor(width / aspect)
            if (floor - GAP - (picture + GAP) < MIN_PAD) return null
            return split(0f, picture, floor)
        }

        /** Upright in mouse mode, fitting the phone: the picture takes the
         *  page from its top (the top bar's bottom edge; `top` below that)
         *  down to the least pad, and the Mac's display is made at that
         *  shape, so the bar covers none of it (the top bar over the Mac's
         *  menu bar, iOS photo, a Duo half folded, 2026-11-30). (A split at the Mac's shape asked
         *  the Mac for the shape it already had: the display never left
         *  16:10, black bars and all.) It is laid out to `steadyFloor`,
         *  where the keys began before the keyboard came up: the keyboard
         *  covers the pad, it doesn't reshape the Mac's display. */
        fun fitted(width: Float, floor: Float, steadyFloor: Float, top: Float): ScreenPictureArea? {
            if (width <= 2 * GAP) return null
            val y = maxOf(0f, top)
            val picture = kotlin.math.floor(steadyFloor - GAP - MIN_PAD - GAP - y)
            if (picture < 100f) return null
            return split(y, picture, floor)
        }

        /** The keys-and-trackpad panel (mouse mode, the phone upright, its
         *  switch on in the keys bar): the picture on top, a computer's
         *  keys `keys` tall under it, and a trackpad of its own under those
         *  down to the keys bar (`steadyFloor`, where it rests with the
         *  keyboard down), so a thumb types and points with neither taking
         *  the other's place. (The phone's keyboard came up over the pad
         *  and the pad went: there was never a keyboard and a trackpad at
         *  once; a user's email, 2026-12-30.) Fitting the phone (`aspect`
         *  null) the picture is what the pad's share leaves and the Mac's
         *  display is made at that shape; else the Mac's shape across the
         *  top. The pad starts at `belowTop`, under the keys at
         *  `keysTop`. Null when the page is too short for all three: the
         *  page as it was. As iOS's `ScreenPictureArea.stacked`. */
        fun stacked(width: Float, top: Float, steadyFloor: Float, keys: Float, aspect: Float?): ScreenPictureArea? {
            if (width <= 2 * GAP || keys <= 0f) return null
            val y = maxOf(0f, top)
            // What the picture and the pad share: the room less the keys
            // and the gaps above them, between, and above the keys bar.
            val shared = steadyFloor - y - keys - 2 * KEYS_GAP - GAP
            val picture = if (aspect != null) {
                if (aspect <= 0f || !aspect.isFinite()) return null
                minOf(kotlin.math.floor(width / aspect), kotlin.math.floor(shared - MIN_PAD))
            } else {
                kotlin.math.floor(shared - maxOf(MIN_PAD, kotlin.math.floor(shared * PAD_SHARE)))
            }
            if (picture < 100f) return null
            val keysTop = y + picture + KEYS_GAP
            val padTop = keysTop + keys + KEYS_GAP
            val pad = kotlin.math.floor(steadyFloor - GAP - padTop)
            if (pad < MIN_PAD) return null
            return ScreenPictureArea(y, picture, padTop, pad, keysTop)
        }

        private fun split(top: Float, picture: Float, floor: Float): ScreenPictureArea {
            val padTop = top + picture + GAP
            val pad = floor - GAP - padTop
            return ScreenPictureArea(top, picture, padTop, if (pad < MIN_PAD) null else pad)
        }
    }
}
