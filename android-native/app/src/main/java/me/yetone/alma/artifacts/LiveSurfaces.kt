// The pieces a live Mac picture on the phone is made of, shared by the
// Browser tab (one page) and the Screen tab (the whole desktop): a GL
// surface for the WebRTC track, and a touch surface that turns fingers
// into taps, scrolls and a local pinch zoom.

package me.yetone.alma.artifacts

import android.content.Context
import android.graphics.SurfaceTexture
import android.view.TextureView
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerInputChange
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.PointerIcon
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.input.pointer.isPrimaryPressed
import androidx.compose.ui.input.pointer.isSecondaryPressed
import androidx.compose.ui.input.pointer.pointerHoverIcon
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalViewConfiguration
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.Velocity
import androidx.compose.ui.viewinterop.AndroidView
import kotlin.math.abs
import kotlin.math.hypot
import kotlin.math.max
import kotlin.math.min
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.input.pointer.util.VelocityTracker
import kotlin.math.pow
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.Log
import org.webrtc.EglBase
import org.webrtc.EglRenderer
import org.webrtc.GlRectDrawer
import org.webrtc.VideoFrame
import org.webrtc.VideoSink
import org.webrtc.VideoTrack

// MARK: - Video surface

/** A GL renderer for the Mac's video track, drawn into a TextureView so it
 *  clips, fades and stacks like any other layer (a SurfaceView would punch
 *  through). Reports the first drawn frame so the JPEG underneath can be
 *  dropped without a black flash. */
@Composable
fun RTCVideoSurface(
    track: VideoTrack,
    onFirstFrame: () -> Unit,
    modifier: Modifier = Modifier,
    onSize: ((Int, Int) -> Unit)? = null,
    onSurfaceRecreated: (() -> Unit)? = null,
    /** Counts the frames this surface puts on screen (the Screen tab's
     *  freeze watch), while it is `shown`. */
    counter: ScreenVideoCounter? = null,
    /** False while the surface sits hidden under a still. */
    shown: Boolean = true,
) {
    val first by rememberUpdatedState(onFirstFrame)
    val sized by rememberUpdatedState(onSize)
    val recreated by rememberUpdatedState(onSurfaceRecreated)
    var frameSize by remember { mutableStateOf<IntSize?>(null) }
    // `.scaleAspectFit`: the view takes the video's aspect inside the box.
    Box(modifier, contentAlignment = Alignment.Center) {
        val fs = frameSize
        AndroidView(
            factory = { ctx -> VideoTextureView(ctx) },
            modifier = if (fs != null && fs.width > 0 && fs.height > 0) Modifier.aspectRatio(fs.width.toFloat() / fs.height) else Modifier.fillMaxSize(),
            update = { v ->
                v.onFrameSize = { w, h ->
                    if (frameSize != IntSize(w, h)) {
                        frameSize = IntSize(w, h)
                        sized?.invoke(w, h)
                    }
                    if (!v.reported && w > 0 && h > 0) {
                        v.reported = true
                        Log.view.debug("[BrowserLive] video first frame ${w}x$h")
                        first()
                    }
                }
                v.onSurfaceRecreated = { recreated?.invoke() }
                v.count(counter, shown)
                v.attach(track)
            },
            onRelease = { v -> v.count(null, false); v.detach(); v.release() },
        )
    }
}

/** The pixels a video is drawn in for a view of [view] pixels showing frames
 *  of [frame]: the view's own, but never more than the frame has. A zoomed
 *  remote screen is laid out several times the phone's size, and a drawing
 *  buffer that followed it (up to 9696×5454, 210 MB each, made anew at every
 *  step of the pinch) is past what a phone's GPU draws (Discord: fan). The
 *  view stretches the buffer over itself, so it keeps the view's shape. */
internal fun videoBuffer(view: IntSize, frame: IntSize): IntSize {
    if (view.width <= 0 || view.height <= 0 || frame.width <= 0 || frame.height <= 0) return view
    val k = maxOf(frame.width.toFloat() / view.width, frame.height.toFloat() / view.height)
    if (k >= 1f) return view
    return IntSize(Math.round(view.width * k).coerceAtLeast(1), Math.round(view.height * k).coerceAtLeast(1))
}

/** TextureView + EglRenderer: what `RTCMTLVideoView` is on iOS. */
private class VideoTextureView(context: Context) : TextureView(context), TextureView.SurfaceTextureListener, VideoSink {
    private val renderer = EglRenderer("RTCVideoSurface")
    private var track: VideoTrack? = null
    private var lastW = 0
    private var lastH = 0
    private var hadSurface = false
    /** The frames' size as the main thread knows it, and the drawing
     *  buffer's (videoBuffer). */
    private var frameSize = IntSize.Zero
    private var buffer = IntSize.Zero
    @Volatile private var surfaceUp = false
    @Volatile private var counter: ScreenVideoCounter? = null
    @Volatile private var shown = true
    var reported = false
    var onFrameSize: ((Int, Int) -> Unit)? = null
    var onSurfaceRecreated: (() -> Unit)? = null

    init {
        renderer.init(WebRtcEnv.egl.eglBaseContext, EglBase.CONFIG_PLAIN, GlRectDrawer())
        surfaceTextureListener = this
        isOpaque = false
    }

    fun attach(t: VideoTrack) {
        if (track === t) return
        detach()
        track = t
        reported = false
        lastW = 0
        lastH = 0
        try { t.addSink(this) } catch (_: Throwable) {}
    }

    /** Counts the frames shown into `c` from now on (null: none). */
    fun count(c: ScreenVideoCounter?, isShown: Boolean) {
        val old = counter
        if (old != null && old !== c) old.surface(this, false)
        counter = c
        shown = isShown
        c?.surface(this, surfaceUp && isAttachedToWindow)
    }

    override fun onAttachedToWindow() {
        super.onAttachedToWindow()
        counter?.surface(this, surfaceUp)
    }

    override fun onDetachedFromWindow() {
        counter?.surface(this, false)
        super.onDetachedFromWindow()
    }

    fun detach() {
        val t = track ?: return
        try { t.removeSink(this) } catch (_: Throwable) {}
        track = null
    }

    /** Off the main thread: release waits for the render thread to finish
     *  the frame it is drawing. */
    fun release() {
        val r = renderer
        WebRtcEnv.teardown.execute { runCatching { r.release() } }
    }

    override fun onLayout(changed: Boolean, left: Int, top: Int, right: Int, bottom: Int) {
        super.onLayout(changed, left, top, right, bottom)
        if (width > 0 && height > 0) renderer.setLayoutAspectRatio(width.toFloat() / height)
    }

    override fun onFrame(frame: VideoFrame) {
        val w = frame.rotatedWidth
        val h = frame.rotatedHeight
        if (w != lastW || h != lastH) {
            lastW = w
            lastH = h
            post {
                frameSize = IntSize(w, h)
                surfaceTexture?.let(::fitBuffer)
                onFrameSize?.invoke(w, h)
            }
        }
        renderer.onFrame(frame)
        if (surfaceUp && shown) counter?.shown()
    }

    override fun onSurfaceTextureAvailable(surface: SurfaceTexture, width: Int, height: Int) {
        val recreated = hadSurface
        hadSurface = true
        buffer = IntSize(width, height)
        fitBuffer(surface)
        renderer.createEglSurface(surface)
        surfaceUp = true
        counter?.surface(this, isAttachedToWindow)
        if (recreated) post { onSurfaceRecreated?.invoke() }
    }

    /** The view has just set the buffer to its own size. */
    override fun onSurfaceTextureSizeChanged(surface: SurfaceTexture, width: Int, height: Int) {
        buffer = IntSize(width, height)
        fitBuffer(surface)
    }

    private fun fitBuffer(surface: SurfaceTexture) {
        val fit = videoBuffer(IntSize(width, height), frameSize)
        if (fit == buffer || fit.width <= 0 || fit.height <= 0) return
        buffer = fit
        surface.setDefaultBufferSize(fit.width, fit.height)
    }

    /** The texture stays ours (false) until the render thread has let go of
     *  it, then goes: nothing here waits on the main thread. */
    override fun onSurfaceTextureDestroyed(surface: SurfaceTexture): Boolean {
        surfaceUp = false
        counter?.surface(this, false)
        renderer.releaseEglSurface { surface.release() }
        return false
    }

    override fun onSurfaceTextureUpdated(surface: SurfaceTexture) {}
}

// MARK: - Touch surface

/** How far the streamed page is magnified on the phone, and where its
 *  top-left corner sits inside the box that shows it (points, never
 *  positive: the page always covers the box). Scale 1 with a zero offset
 *  is the page as the Mac shows it. */
data class PageZoom(val scale: Float = 1f, val offset: Offset = Offset.Zero)

object PageTouchSurface {
    /** The page point under `p`, a point in the box (`viewport`) showing
     *  the page drawn `size` big at 1×, through `zoom`: the touch's fraction
     *  of the picture as drawn, times the page's size. `perAxis` takes the
     *  fraction across and down each on its own (a picture stretched to its
     *  box: the Mac's screen), else one scale both ways, the width's (a web
     *  page taller than its box). */
    fun pagePoint(p: Offset, viewport: Size, size: Size, pageSize: Size, zoom: PageZoom, perAxis: Boolean): Offset {
        val x = (p.x.coerceIn(0f, max(0f, viewport.width)) - zoom.offset.x) / zoom.scale
        val y = (p.y.coerceIn(0f, max(0f, viewport.height)) - zoom.offset.y) / zoom.scale
        val kx = if (size.width > 0 && pageSize.width > 0) pageSize.width / size.width else 1f
        val ky = if (!perAxis) kx else if (size.height > 0 && pageSize.height > 0) pageSize.height / size.height else 1f
        return Offset(x.coerceIn(0f, max(0f, size.width)) * kx, y.coerceIn(0f, max(0f, size.height)) * ky)
    }

    sealed class Event {
        data class Tap(val at: Offset) : Event()
        /** A finger held still, then lifted without moving (the Mac
         *  screen's right-click). Held and then moved, it scrolls. */
        data class LongPress(val at: Offset) : Event()
        data class Scroll(val at: Offset, val by: Offset) : Event()
        /** Tap, then the same finger back down and dragging (`tapDrag`):
         *  the left button goes down here as a fresh single click, so the
         *  drag selects by character… */
        data class SelectStart(val at: Offset) : Event()
        /** …follows the finger… */
        data class SelectMove(val at: Offset) : Event()
        /** …and lets go where it lifts. */
        data class SelectEnd(val at: Offset) : Event()
        /** A mouse (`mouse`): the pointer over the page, button up or
         *  dragging… */
        data class MouseMove(val at: Offset) : Event()
        /** …its left button down… */
        data class MouseDown(val at: Offset) : Event()
        /** …and up… */
        data class MouseUp(val at: Offset) : Event()
        /** …its right button. */
        data class MouseRight(val at: Offset) : Event()
    }

    /** Taps this close in time and place are one place to the Mac. */
    const val tapAgainMillis = 450L
    const val tapAgainDistance = 28f

    const val maxScale = 4f
}

/** Turns finger gestures over the streamed page into page-coordinate
 *  events, and pinches into a local zoom. A tap clicks where it landed. A
 *  one-finger drag scrolls the page under the finger; once the page is
 *  zoomed in, it slides the zoomed view first and scrolls the page only
 *  when the view has reached an edge. Two fingers coming apart or together
 *  zoom about their midpoint; sliding side by side they scroll the page
 *  under them, zoomed in or not. With `momentum`, a drag let go
 *  while moving glides on and slows, as a page scrolls under a finger
 *  here; the next touch stops it. Every touch is consumed, so the
 *  sheet's drag-to-dismiss never moves with a finger scrolling the page.
 *
 *  `size`, `pageSize`, `viewport` and the zoom are in dp (points). */
@Composable
fun PageTouchSurface(
    size: Size,
    pageSize: Size,
    zoom: PageZoom,
    onZoom: (PageZoom) -> Unit,
    /** The box the zoomed page shows through, when it is allowed to grow
     *  past the 1× box (the Mac screen fills the room as it is zoomed);
     *  null keeps it the size of the page at 1×. */
    viewport: Size? = null,
    /** Where the box sits in this surface when the surface reaches past
     *  it (dp): the Mac screen's touch view covers the whole room, so the
     *  black beside a narrow picture takes a pinch too. A finger that lands
     *  there outside a pinch does nothing. */
    origin: Offset = Offset.Zero,
    /** Report a held finger as `LongPress` (off for the browser, whose
     *  pages have no right-click to speak of). */
    longPress: Boolean = false,
    /** Tap, then drag, holds the left button (the Mac screen's text
     *  selection); off, that drag scrolls like any other. */
    tapDrag: Boolean = false,
    /** A mouse is the computer's: its pointer moves the Mac's as it
     *  hovers, its buttons press and drag, its wheel scrolls. Off, a click
     *  is a tap and a click-drag a finger's drag. */
    mouse: Boolean = false,
    /** A flicked drag keeps scrolling after the finger lifts (the browser). */
    momentum: Boolean = false,
    /** The page is drawn stretched to the box, each way on its own
     *  (PageTouchSurface.pagePoint): the Mac's screen. */
    perAxis: Boolean = false,
    /** One finger held, another dragging: a drag from where the second
     *  landed (AnchorDrag). Off, the pair pinches as any two fingers do. */
    anchorDrag: Boolean = false,
    onEvent: (PageTouchSurface.Event) -> Unit,
    modifier: Modifier = Modifier,
) {
    // The last tap: when (uptime ms), where in the box, and the page point
    // it clicked. A tap close behind it clicks the same point (a finger
    // lands a few points off each time, and the Mac only counts a double
    // click within a few of its own); a drag starting there selects.
    val lastTap = remember { LastTap() }
    val sizeS = rememberUpdatedState(size)
    val pageS = rememberUpdatedState(pageSize)
    val viewportS = rememberUpdatedState(viewport ?: size)
    val originS = rememberUpdatedState(origin)
    val perAxisS = rememberUpdatedState(perAxis)
    val zoomS = rememberUpdatedState(zoom)
    val onZoomS = rememberUpdatedState(onZoom)
    val onEventS = rememberUpdatedState(onEvent)
    val slop = LocalViewConfiguration.current.touchSlop
    val glideScope = rememberCoroutineScope()
    val glide = remember { arrayOfNulls<Job>(1) }

    Box(
        modifier.then(if (mouse) Modifier.mouseInput(sizeS, pageS, viewportS, originS, zoomS, onEventS, perAxisS) else Modifier).pointerInput(longPress, tapDrag, mouse, momentum, anchorDrag) {
            val density = this.density
            awaitEachGesture {
                // The zoom as this gesture last set it: the parent's state
                // only catches up on the next frame.
                var z = zoomS.value
                fun setZoom(n: PageZoom) {
                    z = n
                    onZoomS.value(n)
                }
                val size = sizeS.value
                val viewport = viewportS.value
                val origin = originS.value
                val pageScale = if (size.width > 0 && pageS.value.width > 0) pageS.value.width / size.width else 1f
                // A finger's place in the box's own dp.
                fun at(c: PointerInputChange): Offset = c.position / density - origin

                fun pagePoint(p: Offset): Offset =
                    PageTouchSurface.pagePoint(p, viewport, size, pageS.value, z, perAxisS.value)

                fun clamp(offset: Offset, scale: Float) = Offset(
                    min(0f, max(viewport.width - size.width * scale, offset.x)),
                    min(0f, max(viewport.height - size.height * scale, offset.y)),
                )

                // The page follows a finger that moved by `d` at `p`.
                // Dragging it down means scrolling up; a box point is 1/scale
                // of a page point when zoomed.
                fun scroll(d: Offset, p: Offset) {
                    onEventS.value(PageTouchSurface.Event.Scroll(pagePoint(p), Offset(-d.x / z.scale * pageScale, -d.y / z.scale * pageScale)))
                }

                fun slide(d: Offset, p: Offset) {
                    val wanted = z.offset + d
                    val taken = clamp(wanted, z.scale)
                    val left = wanted - taken
                    if (taken != z.offset) setZoom(z.copy(offset = taken))
                    if (abs(left.x) > 0.01f || abs(left.y) > 0.01f) {
                        scroll(left, p)
                    }
                }

                // Lets go of a finger moving at `v` (px/s): `step` goes on by
                // itself, 5% slower each 1/60 s, as the iOS glide, until it
                // is under 20 dp/s.
                fun glideOn(v: Velocity, step: (Offset) -> Unit) {
                    val fling = Offset(v.x / density, v.y / density)
                    if (fling.getDistance() <= 250f) return
                    glide[0] = glideScope.launch {
                        var speed = fling
                        var prev = withFrameNanos { it }
                        while (speed.getDistance() > 20f) {
                            val now = withFrameNanos { it }
                            val dt = ((now - prev) / 1e9f).coerceIn(0f, 0.05f)
                            prev = now
                            speed *= 0.95f.pow(dt * 60f)
                            step(speed * dt)
                        }
                    }
                }

                val down = awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
                down.consume()
                glide[0]?.cancel()
                glide[0] = null
                if (mouse && down.type == PointerType.Mouse) {
                    // The mouse's own handler has it; wait for the buttons to lift.
                    while (awaitPointerEvent(PointerEventPass.Initial).changes.any { it.pressed }) Unit
                    return@awaitEachGesture
                }
                val start = at(down)
                val tapAgain = down.uptimeMillis - lastTap.at < PageTouchSurface.tapAgainMillis &&
                    (start - lastTap.box).getDistance() < PageTouchSurface.tapAgainDistance
                // Down beside the picture: only a pinch (a second finger) counts.
                val outside = !pageTouchInBox(start, viewport)
                val selectArmed = tapDrag && tapAgain && !outside
                var selecting = false
                var last = start
                var moved = false
                var pinching = false
                var pinched = false
                var holding = false
                var holdAt = Offset.Zero
                var pinchStartScale = 1f
                var pinchStartDist = 1f
                var pinchAnchor = Offset.Zero
                var pinchLeftover = Offset.Zero
                // What two fingers turned out to do: decided once, by the
                // first to pass 8% closer or further apart, or 10 dp of
                // sliding side by side (iOS: TwoFinger).
                var two = TwoFinger.Undecided
                var twoStart = Offset.Zero
                var twoLast = Offset.Zero
                val velocity = VelocityTracker()
                velocity.addPosition(down.uptimeMillis, down.position)
                val anchor = if (anchorDrag) AnchorDrag().also { it.began(down.id.value, start, down.uptimeMillis) } else null
                // The button is down on the Mac for it.
                var anchorPressed = false
                var anchorLast = start

                try {
                while (true) {
                    val waitHold = longPress && !selectArmed && !moved && !pinched && !holding && !outside
                    val event = if (waitHold) {
                        val elapsed = (currentEvent.changes.firstOrNull()?.uptimeMillis ?: down.uptimeMillis) - down.uptimeMillis
                        withTimeoutOrNull(max(1L, 450L - elapsed)) { awaitPointerEvent(PointerEventPass.Initial) }
                    } else {
                        awaitPointerEvent(PointerEventPass.Initial)
                    }
                    if (event == null) {
                        // Held still for the long-press time: armed. Lifted
                        // now, it right-clicks; moved, it still scrolls, as
                        // people press and hold before they start to drag.
                        holding = true
                        holdAt = pagePoint(last)
                        Haptics.impact(Haptics.Impact.Medium)
                        continue
                    }
                    val pressed = event.changes.filter { it.pressed }
                    val steps = anchor?.feed(event) { it / density - origin }.orEmpty()
                    event.changes.forEach { it.consume() }

                    if (anchor?.verdict == AnchorDrag.Verdict.Dragging) {
                        // One finger held, another dragging: the button
                        // follows the second finger, letting go where it
                        // lifts; back down while the first is still held,
                        // it presses again there.
                        var over = false
                        for (step in steps) when (step) {
                            is AnchorDrag.Step.Start, is AnchorDrag.Step.MoverBack -> {
                                val p = if (step is AnchorDrag.Step.Start) step.at else (step as AnchorDrag.Step.MoverBack).at
                                if (step is AnchorDrag.Step.Start) Haptics.selection()
                                anchorLast = p
                                if (!anchorPressed && pageTouchInBox(p, viewport)) {
                                    anchorPressed = true
                                    onEventS.value(PageTouchSurface.Event.MouseDown(pagePoint(p)))
                                }
                            }
                            is AnchorDrag.Step.Move -> {
                                anchorLast = step.at
                                if (anchorPressed) onEventS.value(PageTouchSurface.Event.MouseMove(pagePoint(step.at)))
                            }
                            is AnchorDrag.Step.MoverUp -> if (anchorPressed) {
                                anchorPressed = false
                                onEventS.value(PageTouchSurface.Event.MouseUp(pagePoint(step.at)))
                            }
                            AnchorDrag.Step.AnchorUp, AnchorDrag.Step.Done -> {
                                if (anchorPressed) {
                                    anchorPressed = false
                                    onEventS.value(PageTouchSurface.Event.MouseUp(pagePoint(anchorLast)))
                                }
                                if (step == AnchorDrag.Step.Done) over = true
                            }
                        }
                        if (over || pressed.isEmpty()) break
                        continue
                    }

                    if (pressed.size >= 2 && anchor?.verdict == AnchorDrag.Verdict.Pending) {
                        // A held finger and a second one down: a drag if the
                        // second moves first, else a pinch once the first
                        // moves too. Either way, no tap for the first.
                        pinched = true
                        continue
                    }

                    if (pressed.size >= 2) {
                        val a = at(pressed[0])
                        val b = at(pressed[1])
                        val mid = (a + b) / 2f
                        val dist = max(1f, hypot(a.x - b.x, a.y - b.y))
                        if (!pinching) {
                            pinching = true
                            pinched = true
                            two = TwoFinger.Undecided
                            twoStart = mid
                            pinchStartDist = dist
                            velocity.resetTracking()
                        } else if (two == TwoFinger.Undecided) {
                            if (abs(dist / pinchStartDist - 1f) > 0.08f) {
                                two = TwoFinger.Zoom
                                pinchStartScale = z.scale
                                pinchStartDist = dist
                                pinchAnchor = Offset((mid.x - z.offset.x) / z.scale, (mid.y - z.offset.y) / z.scale)
                                pinchLeftover = Offset.Zero
                            } else if ((mid - twoStart).getDistance() > 10f) {
                                two = TwoFinger.Scroll
                                scroll(mid - twoLast, mid)
                            }
                        } else if (two == TwoFinger.Scroll) {
                            scroll(mid - twoLast, mid)
                        } else {
                            val hasOverflow = size.width > viewport.width + 0.5f || size.height > viewport.height + 0.5f
                            val maxPinch = if (!hasOverflow) PageTouchSurface.maxScale else {
                                val base = maxOf(size.width, size.height)
                                val room = maxOf(viewport.width, viewport.height)
                                if (base > 0f && room > 0f) min(PageTouchSurface.maxScale, maxOf(1f, PageTouchSurface.maxScale * room / base))
                                else PageTouchSurface.maxScale
                            }
                            val scale = (pinchStartScale * dist / pinchStartDist).coerceIn(1f, maxPinch)
                            // Keep the anchor under the midpoint: offset = mid − anchor·scale.
                            val wanted = Offset(mid.x - pinchAnchor.x * scale, mid.y - pinchAnchor.y * scale)
                            val taken = clamp(wanted, scale)
                            setZoom(PageZoom(scale, taken))
                            // Movement the view could not take (at 1×, all of
                            // it) scrolls the page, as a growing leftover
                            // measured since the pinch began.
                            val left = wanted - taken
                            val d = left - pinchLeftover
                            pinchLeftover = left
                            if (abs(d.x) > 0.01f || abs(d.y) > 0.01f) {
                                onEventS.value(PageTouchSurface.Event.Scroll(pagePoint(mid), Offset(-d.x / scale * pageScale, -d.y / scale * pageScale)))
                            }
                        }
                        twoLast = mid
                        velocity.addPosition(pressed[0].uptimeMillis, mid * density)
                        continue
                    }

                    if (selecting) {
                        if (pressed.isEmpty()) {
                            val up = event.changes.firstOrNull()?.let(::at) ?: last
                            selecting = false
                            onEventS.value(PageTouchSurface.Event.SelectEnd(pagePoint(up)))
                            break
                        }
                        val p = at(pressed[0])
                        last = p
                        onEventS.value(PageTouchSurface.Event.SelectMove(pagePoint(p)))
                        continue
                    }

                    if (pinching) {
                        // The two fingers are done (one lifted).
                        pinching = false
                        if (two == TwoFinger.Scroll) {
                            val from = twoLast
                            if (momentum) glideOn(velocity.calculateVelocity()) { scroll(it, from) }
                        }
                        val zoomed = two == TwoFinger.Zoom
                        val hasOverflow = size.width > viewport.width + 0.5f || size.height > viewport.height + 0.5f
                        if (zoomed && z.scale < 1.03f) {
                            setZoom(if (hasOverflow) PageZoom(1f, clamp(z.offset, 1f)) else PageZoom())
                        }
                        if (zoomed && z.scale > 1f) Haptics.selection()
                    }

                    if (pressed.isEmpty()) {
                        val up = event.changes.firstOrNull()?.let(::at) ?: last
                        if (outside && !pinched) {
                            // Nothing there to click.
                        } else if (!moved && !pinched) {
                            if (holding) {
                                onEventS.value(PageTouchSurface.Event.LongPress(holdAt))
                            } else {
                                val upAt = event.changes.firstOrNull()?.uptimeMillis ?: down.uptimeMillis
                                val at = if (tapAgain) lastTap.page else pagePoint(up)
                                if (!tapAgain) lastTap.box = start
                                lastTap.at = upAt
                                lastTap.page = at
                                onEventS.value(PageTouchSurface.Event.Tap(at))
                            }
                        } else if (momentum && moved && !pinched) {
                            glideOn(velocity.calculateVelocity()) { slide(it, up) }
                        }
                        break
                    }

                    // One finger: after a pinch it is only lifting off.
                    velocity.addPosition(pressed[0].uptimeMillis, pressed[0].position)
                    val p = at(pressed[0])
                    if (pinched || outside) { last = p; continue }
                    if (!moved) {
                        if ((p - start).getDistance() * density < slop) continue
                        moved = true
                        last = p
                        if (selectArmed) {
                            selecting = true
                            lastTap.at = 0L
                            Haptics.selection()
                            onEventS.value(PageTouchSurface.Event.SelectStart(lastTap.page))
                            onEventS.value(PageTouchSurface.Event.SelectMove(pagePoint(p)))
                        }
                        continue
                    }
                    val d = p - last
                    last = p
                    slide(d, p)
                }
                } finally {
                    if (anchorPressed) {
                        anchorPressed = false
                        onEventS.value(PageTouchSurface.Event.MouseUp(pagePoint(anchorLast)))
                    }
                    if (selecting) {
                        selecting = false
                        onEventS.value(PageTouchSurface.Event.SelectEnd(pagePoint(last)))
                    }
                }
            }
        },
    )
}

/** Whether a point in the box's own dp is on the box the page shows through. */
internal fun pageTouchInBox(p: Offset, viewport: Size): Boolean =
    p.x >= 0f && p.y >= 0f && p.x <= viewport.width && p.y <= viewport.height

/** What PageTouchSurface's two fingers are doing. */
private enum class TwoFinger { Undecided, Zoom, Scroll }

/** PageTouchSurface's memory of the last tap, across gestures. */
private class LastTap {
    var at = 0L
    var box = Offset.Zero
    var page = Offset.Zero
}

/** A mouse over the page (PageTouchSurface's `mouse`): hover, buttons and
 *  wheel as the Mac's mouse, in page points. The iPad hides its own
 *  pointer here the same way: the Mac's is in the picture. */
private fun Modifier.mouseInput(
    sizeS: androidx.compose.runtime.State<Size>,
    pageS: androidx.compose.runtime.State<Size>,
    viewportS: androidx.compose.runtime.State<Size>,
    originS: androidx.compose.runtime.State<Offset>,
    zoomS: androidx.compose.runtime.State<PageZoom>,
    onEventS: androidx.compose.runtime.State<(PageTouchSurface.Event) -> Unit>,
    perAxisS: androidx.compose.runtime.State<Boolean>,
): Modifier = this.pointerHoverIcon(PointerIcon(android.view.PointerIcon.TYPE_NULL)).pointerInput(Unit) {
    var left = false
    awaitPointerEventScope {
        while (true) {
            val e = awaitPointerEvent(PointerEventPass.Initial)
            val ch = e.changes.firstOrNull() ?: continue
            if (ch.type != PointerType.Mouse) continue
            val size = sizeS.value
            val viewport = viewportS.value
            val z = zoomS.value
            val pageScale = if (size.width > 0 && pageS.value.width > 0) pageS.value.width / size.width else 1f
            val p = ch.position / density - originS.value
            val at = PageTouchSurface.pagePoint(p, viewport, size, pageS.value, z, perAxisS.value)
            val send = onEventS.value
            when (e.type) {
                PointerEventType.Press -> {
                    if (e.buttons.isSecondaryPressed) {
                        send(PageTouchSurface.Event.MouseRight(at))
                    } else if (e.buttons.isPrimaryPressed && !left) {
                        left = true
                        send(PageTouchSurface.Event.MouseDown(at))
                    }
                }
                PointerEventType.Release -> if (left && !e.buttons.isPrimaryPressed) {
                    left = false
                    send(PageTouchSurface.Event.MouseUp(at))
                }
                PointerEventType.Move, PointerEventType.Enter -> send(PageTouchSurface.Event.MouseMove(at))
                PointerEventType.Scroll -> {
                    // A wheel notch is one unit; about three lines of text.
                    val d = ch.scrollDelta * 48f
                    send(PageTouchSurface.Event.Scroll(at, Offset(d.x / z.scale * pageScale, d.y / z.scale * pageScale)))
                }
                else -> {}
            }
            e.changes.forEach { it.consume() }
        }
    }
}
