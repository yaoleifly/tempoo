// NavigationStack(path:) for Compose: pages pushed by string id, the iOS
// push (new page slides in from the trailing edge, the one below shifts a
// third left under a dim) and an interactive pop driven by Android's
// predictive back gesture, so swiping back tracks the finger like iOS's
// edge swipe.

package me.yetone.alma.design

import androidx.activity.compose.PredictiveBackHandler
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.listSaver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.util.VelocityTracker
import kotlin.math.abs
import kotlin.math.max

/** The stack's path. Mutate it to push and pop; changes animate. */
open class NavPath(initial: List<String> = emptyList()) {
    private var stored by mutableStateOf(initial)
    open var ids: List<String>
        get() = stored
        set(v) { stored = v }
    open fun push(id: String) { ids = ids + id }
    open fun pop() { if (ids.isNotEmpty()) ids = ids.dropLast(1) }
    open fun set(list: List<String>) { ids = list }
    /** The next change shows at once, no slide: a switch between two
     *  sides of one page (Alma | herdr) rather than a page pushed. */
    open var cut: Boolean = false
    /** Runs `change` as a cut; a change that moved nothing leaves no cut behind. */
    fun cut(change: NavPath.() -> Unit) {
        val before = ids
        cut = true
        change()
        if (ids == before) cut = false
    }
    /** The page that gives its place to another now, both of them drawn. */
    open var handOver: HandOver? by mutableStateOf(null)
    /** Puts the page [to] in the place of [from], on top, as a cut; but the
     *  two are one page to the reader (a new chat's, and the chat it became):
     *  what stands in both stays as it is, and only the rest goes over from
     *  one to the other. */
    fun handOver(from: String, to: String) {
        handOver = HandOver(from, to)
        cut { set(ids.dropLast(1) + to) }
    }
    val isEmpty get() = ids.isEmpty()
    /** A page here has somewhere to go back to (its bar shows Back). */
    open val canPop: Boolean get() = ids.isNotEmpty()
}

/** [from] gives its place to [to]: the page that comes is drawn over the one
 *  that goes, and shows more and more, [shown] of it by now. What is the same
 *  in both doesn't change at all that way. */
class HandOver(val from: String, val to: String) {
    internal val shown = Animatable(0f)

    /** Draws the one over the other, then lets go of [path]'s hand-over. */
    internal suspend fun run(path: NavPath) {
        try {
            // Its first frames are the page's composition and what its
            // effects bring; the clock starts after them.
            repeat(2) { withFrameNanos {} }
            shown.animateTo(1f, tween(MS, easing = Motion.enter))
        } finally {
            if (path.handOver === this) path.handOver = null
        }
    }

    companion object {
        const val MS = 220

        /** The pages [pages] with the one that goes still under the top one,
         *  once that has its place. */
        internal fun layers(pages: List<String>, handOver: HandOver?): List<String> =
            if (handOver == null || pages.lastOrNull() != handOver.to || handOver.from in pages) pages
            else pages.dropLast(1) + handOver.from + handOver.to
    }
}

/** The pages after the first `keep` on `parent`: a split view's page
 *  column, whose first page is its root (no Back on it). */
class SubPath(private val parent: NavPath, private val keep: Int) : NavPath() {
    override var ids: List<String>
        get() = parent.ids.drop(keep)
        set(v) { parent.ids = parent.ids.take(keep) + v }
}

/** A split view's list: a pick opens the page beside it, alone after
 *  `prefix`; Back leaves the list (the agents' list back to the chats). */
class SidebarPath(private val parent: NavPath, private val prefix: List<String>, private val leave: () -> Unit) : NavPath() {
    override var ids: List<String>
        get() = emptyList()
        set(v) { if (v.isNotEmpty()) parent.ids = prefix + v }
    override fun push(id: String) { parent.ids = prefix + id }
    override fun pop() = leave()
    /** The page beside the list, for whoever draws it. */
    override var handOver: HandOver?
        get() = parent.handOver
        set(v) { parent.handOver = v }
    override fun set(list: List<String>) { parent.ids = prefix + list }
    override val canPop: Boolean get() = true
    /** The page open beside the list, picked from it. */
    val shown: String? get() = if (parent.ids.take(prefix.size) == prefix) parent.ids.getOrNull(prefix.size) else null
}

val LocalNav = staticCompositionLocalOf<NavPath?> { null }

/** Whether the current NavStack layer is visible on screen (top layer, or top-1 mid-transition). */
val LocalLayerActive = compositionLocalOf { true }

/**
 * Renders `root` and every page on `path`. Only the top two layers are
 * composed visible; the others stay composed (and keep their state) but
 * hidden, like UIKit keeping the view controllers below.
 */
@Composable
fun NavStack(
    path: NavPath,
    modifier: Modifier = Modifier,
    background: Color = Theme.Surface.background,
    root: @Composable () -> Unit,
    /** Pages that come in from the leading edge and leave back to it: a
     *  list opened by a button at the top left (Discord: 顺子). */
    leading: (String) -> Boolean = { false },
    page: @Composable (String) -> Unit,
) {
    val scope = rememberCoroutineScope()
    // The layers as drawn: lags `path` while a pop animates out.
    var shown by remember { mutableStateOf(path.ids) }
    val progress = remember { Animatable(1f) } // top layer: 0 = off screen trailing, 1 = in place
    var popping by remember { mutableStateOf(false) }
    // The page just pushed, composed off screen and not yet sliding, and how
    // much of what it holds is laid out ([LocalArrival]).
    var arriving by remember { mutableStateOf<String?>(null) }
    var arrived by remember { mutableFloatStateOf(1f) }
    var waiting by remember { mutableStateOf(false) }
    // Which back gesture owns `progress`. A drag from the left is the content
    // swipe's and, once the system claims it, the system back's too: both
    // popped, two pages at once, and the list was left half on screen over
    // her conversation (Discord: 许浩然). The later one takes over; the
    // other lets go without popping.
    val backOwner = remember { java.util.concurrent.atomic.AtomicInteger() }

    // A page pushed is composed in the very frame its tap is answered in, off
    // screen, and its slide starts on the next one. Taken up by the effect
    // below instead, it was composed a frame later, and the slide then waited
    // out one more (postmortem/424).
    val asked = path.ids
    // Unobserved: read and then written, it had this composed over again
    // on the next frame, and the page with it.
    val held = Snapshot.withoutReadObservation { shown }
    if (!path.cut && !(Snapshot.withoutReadObservation { popping } && asked.size == held.size)) {
        pushed(held, asked)?.let {
            shown = it
            arriving = it.last()
            arrived = 0f
            waiting = true
        }
    }

    LaunchedEffect(path.ids) {
        val target = path.ids
        // Left again before it was all there.
        if (path.handOver.let { it != null && it.to != target.lastOrNull() }) path.handOver = null
        if (path.cut) {
            path.cut = false
            waiting = false
            arriving = null
            arrived = 1f
            shown = target
            progress.snapTo(1f)
            popping = false
            return@LaunchedEffect
        }
        if (waiting && arriving != target.lastOrNull()) {
            // Gone again before it began to slide.
            progress.snapTo(0f)
            waiting = false
            arriving = null
            arrived = 1f
        }
        if (waiting) {
            // Off screen, composed and drawn. The spring's clock starts on
            // the next frame: in the frame of the page's composition it
            // counted that too, and the slide began a third of the way in
            // (postmortem/377). UIKit lays a pushed controller out before
            // animating too.
            progress.snapTo(0f)
            waiting = false
            try {
                coroutineScope {
                    // The rows from the slide's second frame on: its first
                    // has what the page's effects bring to lay out.
                    val rows = launch {
                        var before = withFrameNanos { it }
                        while (arrived < 1f) {
                            val now = withFrameNanos { it }
                            arrived = arrivedAfter(arrived, now - before)
                            before = now
                        }
                    }
                    progress.animateTo(1f, iosSpring(0.35, 1.0))
                    rows.cancel()
                }
            } finally {
                // Unless another page was pushed over it on its way in.
                if (!waiting) {
                    arrived = 1f
                    arriving = null
                }
            }
            // One page in place of another: the old one drops out from
            // under it once covered.
            shown = target
            popping = false
            return@LaunchedEffect
        }
        when {
            target.size < shown.size && shown.take(target.size) == target && !popping -> {
                // Programmatic pop: slide the top out, then drop it.
                if (target.size == shown.size - 1) {
                    progress.animateTo(0f, iosSpring(0.35, 1.0))
                }
                shown = target
                progress.snapTo(1f)
            }
            else -> {
                shown = target
                progress.snapTo(1f)
            }
        }
        popping = false
    }

    PredictiveBackHandler(enabled = path.ids.isNotEmpty()) { events ->
        val mine = backOwner.incrementAndGet()
        path.handOver = null
        val from = path.ids
        var lastP = 1f
        var lastT = 0L
        var vel = 0f
        try {
            events.collect { e ->
                val nextP = 1f - e.progress * 0.9f
                val now = System.nanoTime()
                if (lastT != 0L) {
                    val dt = (now - lastT) / 1e9f
                    if (dt > 0.001f) vel = ((nextP - lastP) / dt).coerceIn(-12f, 12f)
                }
                lastP = nextP
                lastT = now
                if (path.ids == from) progress.snapTo(nextP)
            }
            if (backOwner.get() != mine || path.ids != from) {
                // Popped already: the page under it is in place.
                progress.snapTo(1f)
                return@PredictiveBackHandler
            }
            popping = true
            progress.animateTo(0f, iosSpring(0.28, 1.0), initialVelocity = vel.coerceAtMost(0f))
            val target = path.ids.dropLast(1)
            shown = target
            path.set(target)
            progress.snapTo(1f)
        } catch (e: CancellationException) {
            val cancelVel = vel.coerceAtLeast(0f)
            scope.launch { progress.animateTo(1f, iosSpring(0.28, 1.0), initialVelocity = cancelVel) }
            throw e
        }
    }

    val handing = path.handOver
    LaunchedEffect(handing) { handing?.run(path) }

    val outerHaze = LocalHaze.current
    val outerLayerActive = LocalLayerActive.current
    val transitioning by remember { derivedStateOf { waiting || progress.value < 0.999f } }
    CompositionLocalProvider(LocalNav provides path) {
        // Clipped to the stack, as UIKit's navigation controller clips its
        // transition. The page under a sliding one shifts a third of the
        // stack's width to the leading side; in a split view's page column
        // (a tablet, an unfolded Galaxy Z Fold 7) that third was drawn over
        // the list beside it, Alma's conversation with its composer and cards
        // across the sidebar while an agent chat opened over it slid away
        // (X: @jimlee0824v2). A stack that fills the window loses nothing:
        // what it cuts was off screen.
        BoxWithConstraints(modifier.fillMaxSize().clipToBounds().background(background)) {
            val width = with(LocalDensity.current) { maxWidth.toPx() }
            val dark = LocalDark.current
            val edge = Theme.Palette.border
            val pages = shown
            // A page on its way out stays drawn, just under the one that
            // takes its place, until that shows in full.
            val drawn = HandOver.layers(pages, handing)
            val over = handing?.takeIf { drawn.size > pages.size }
            val layers = listOf<String?>(null) + drawn
            val top = layers.size - 1
            // The top page's side: +1 in from the trailing edge, -1 from the leading.
            val side = if (top > 0 && layers[top]?.let(leading) == true) -1f else 1f
            val shadowPx = with(LocalDensity.current) { 16.dp.toPx() }
            layers.forEachIndexed { i, id ->
                key(id ?: "\u0000root") {
                    val visible = i >= top - 1
                    val layerActive = outerLayerActive && (i == top || (i == top - 1 && transitioning))
                    Box(
                        Modifier.fillMaxSize()
                            // Outside the layer: the finger is measured on the
                            // screen, not on the page sliding under it.
                            // A page in from the leading edge has no content-wide
                            // pop: a leftward drag on it is its rows' swipe
                            // (herdr's row actions), which the pop took first and
                            // threw the list back to her conversation (Discord:
                            // 许浩然). Back, or the system's edge swipe, takes it
                            // away, as iOS's list leaves only by an edge swipe.
                            .then(
                                if (i == top && top > 0 && side > 0f && over == null) Modifier.contentPopGesture(width, side, progress, scope, backOwner) {
                                    popping = true
                                    val target = path.ids.dropLast(1)
                                    // In place before the frame that draws the
                                    // new top: snapped later, that frame had it
                                    // off screen (a flash of the page under it).
                                    progress.snapTo(1f)
                                    shown = target
                                    path.set(target)
                                } else Modifier
                            )
                            // All transition progress reads live in graphicsLayer and
                            // drawWithContent so NavStack never recomposes pages during
                            // pushes, pops, or 1:1 swipe-back drags.
                            .graphicsLayer {
                                if (over != null) {
                                    alpha = if (i == top) over.shown.value else if (i == top - 1) 1f else 0f
                                    return@graphicsLayer
                                }
                                // A page handed over leaves the stack a
                                // composition before the one that takes its
                                // place is laid over it. slide() has a page no
                                // longer in the stack off screen: for that
                                // frame there was nothing to see.
                                val leaving = path.handOver?.from
                                val p = if (leaving != null && leaving == drawn.lastOrNull()) 1f else slide(drawn, shown, waiting, progress.value)
                                // The page under the top one shows only while
                                // the top one slides: at rest the opaque top
                                // covers it, and drawing it anyway (its list,
                                // its glass's blur) doubled every frame's fill.
                                alpha = if (i == top || (visible && p < 1f)) 1f else 0f
                                translationX = when (i) {
                                    top -> if (top == 0) 0f else side * (1f - p) * width
                                    top - 1 -> -side * p * width * 0.3f
                                    else -> 0f
                                }
                                shadowElevation = if (i == top && top > 0 && dark && p < 1f) shadowPx else 0f
                            }
                            .then(
                                when {
                                    over != null -> Modifier
                                    i == top && top > 0 && !dark -> Modifier.drawWithContent {
                                        drawContent()
                                        if (slide(drawn, shown, waiting, progress.value) < 1f) {
                                            drawRect(
                                                edge,
                                                topLeft = androidx.compose.ui.geometry.Offset(if (side < 0f) size.width - 1f else 0f, 0f),
                                                size = androidx.compose.ui.geometry.Size(1f, size.height),
                                            )
                                        }
                                    }
                                    i == top - 1 -> Modifier.drawWithContent {
                                        drawContent()
                                        val p = slide(drawn, shown, waiting, progress.value)
                                        if (p > 0f) drawRect(Color.Black.copy(alpha = 0.1f * p))
                                    }
                                    else -> Modifier
                                },
                            )
                            .background(background),
                    ) {
                        // Each layer blurs only itself: with one shared state a
                        // chat's composer glass drew the Recents list sliding
                        // under it (its rows read through around the + button).
                        // Sheets that turned glass off (null) keep it off.
                        val arrivedHere = if (id == null) LocalArrival.current else remember { Arrival { if (arriving == id) arrived else 1f } }
                        if (outerHaze == null) {
                            CompositionLocalProvider(LocalLayerActive provides layerActive, LocalArrival provides arrivedHere) {
                                if (id == null) root() else page(id)
                            }
                        } else {
                            val own = remember { dev.chrisbanes.haze.HazeState() }
                            CompositionLocalProvider(LocalHaze provides own, LocalLayerActive provides layerActive, LocalArrival provides arrivedHere) {
                                if (id == null) root() else page(id)
                            }
                        }
                    }
                }
            }
        }
    }
}

/**
 * The layers to draw when the path goes from [shown] to [asked] and that
 * slides a page in; null for any other change. One page in place of another
 * at the same depth (a chat opened from the Chats page over Alma's home)
 * slides in over the old one, as a push does; swapped outright it was a cut.
 */
internal fun pushed(shown: List<String>, asked: List<String>): List<String>? = when {
    asked.size > shown.size && asked.take(shown.size) == shown -> asked
    asked.isNotEmpty() && asked.size == shown.size && asked.dropLast(1) == shown.dropLast(1) && asked.last() !in shown -> shown + asked.last()
    else -> null
}

/**
 * How far in the top one of the layers [drawn] is, 1 in place and 0 off
 * screen. The end of a pop puts [progress] back to 1 for the page now on
 * top, and takes the page that slid away out of [shown] with it; a layer
 * takes a new value at once, but goes with the next composition only. Drawn
 * in between, the page just left would stand over the whole list for a frame,
 * the flash alma-releases #1106 (yuukana1) shows. So a page no longer in the
 * stack stays off screen, and one about to be covered stays in place, whatever
 * [progress] says by then.
 */
internal fun slide(drawn: List<String>, shown: List<String>, waiting: Boolean, progress: Float): Float {
    val top = drawn.lastOrNull()
    return when {
        top == shown.lastOrNull() -> if (waiting) 0f else progress
        top != null && top !in shown -> 0f
        else -> 1f
    }
}

/**
 * iOS 26's content swipe: a rightward drag that starts anywhere on the page
 * (not just the edge) pulls it back with the finger. Watches the Final pass
 * so anything inside that scrolls or swipes sideways keeps its gesture:
 * once a child consumes the drag, this one stands down.
 */
private fun Modifier.contentPopGesture(
    width: Float,
    side: Float,
    progress: Animatable<Float, androidx.compose.animation.core.AnimationVector1D>,
    scope: kotlinx.coroutines.CoroutineScope,
    owner: java.util.concurrent.atomic.AtomicInteger,
    onPop: suspend () -> Unit,
): Modifier = this.pointerInput(width, side) {
    val slop = viewConfiguration.touchSlop
    awaitEachGesture {
        val down = awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Final)
        val tracker = VelocityTracker()
        tracker.addPosition(down.uptimeMillis, down.position)
        var dragging = false
        var mine = 0
        var dx = 0f
        while (true) {
            val event = awaitPointerEvent(PointerEventPass.Final)
            if (event.changes.size > 1) { if (dragging) break else return@awaitEachGesture }
            val change = event.changes.firstOrNull { it.id == down.id } ?: break
            if (!change.pressed) break
            tracker.addPosition(change.uptimeMillis, change.position)
            val total = (change.position - down.position).let { androidx.compose.ui.geometry.Offset(it.x * side, it.y) }
            if (!dragging) {
                if (change.isConsumed) return@awaitEachGesture
                if (abs(total.y) > slop && abs(total.y) > abs(total.x)) return@awaitEachGesture
                if (total.x < -slop) return@awaitEachGesture
                if (total.x > slop && total.x > abs(total.y) * 1.5f) {
                    dragging = true
                    mine = owner.incrementAndGet()
                } else continue
            }
            change.consume()
            if (owner.get() != mine) continue
            dx = max(0f, total.x - slop)
            scope.launch(start = kotlinx.coroutines.CoroutineStart.UNDISPATCHED) { progress.snapTo(1f - dx / width) }
        }
        // The system's back took the drag over: it pops, or puts the page back.
        if (!dragging || owner.get() != mine) return@awaitEachGesture
        val v = tracker.calculateVelocity().x * side
        val commit = v > 1000.dp.toPx() || (dx > width / 2 && v > -300.dp.toPx())
        val initVel = (-v / width.coerceAtLeast(1f)).coerceIn(-12f, 12f)
        scope.launch {
            if (commit) {
                progress.animateTo(0f, iosSpring(0.28, 1.0), initialVelocity = initVel)
                if (owner.get() == mine) onPop()
            } else {
                progress.animateTo(1f, iosSpring(0.28, 1.0), initialVelocity = initVel)
            }
        }
    }
}

@Composable
fun rememberNavPath(
    vararg inputs: Any?,
    initial: () -> List<String> = { emptyList() },
    restore: (List<String>) -> List<String> = { it },
): NavPath = rememberSaveable(
    inputs = inputs,
    saver = listSaver(
        save = { it.ids },
        restore = { NavPath(restore(it)) },
    ),
) { NavPath(initial()) }

