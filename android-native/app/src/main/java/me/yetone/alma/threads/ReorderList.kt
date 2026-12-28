// An edit-mode list of any length: rows dragged by their trailing grip, the
// others making room, the list moving on when the finger rests at an end.
// What iOS's List with `.onMove` does by itself (postmortem 702).

package me.yetone.alma.threads

import androidx.compose.animation.core.animate
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.MutatePriority
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch
import me.yetone.alma.design.*
import me.yetone.alma.support.Haptics
import kotlin.math.abs
import kotlin.math.roundToInt

private val GRIP = 52.dp
/** How near an end the finger sets the list going. */
private val EDGE = 72.dp

/** Where the row taken from [from] would land with its top at [top]: the first row's top at [first], each [rowH] tall. */
internal fun landingPlace(top: Float, first: Float, rowH: Float, last: Int): Int =
    ((top - first) / rowH).roundToInt().coerceIn(0, last)

/** How many places row [i] makes way while the row [from] would land at [target]. */
internal fun makesWay(i: Int, from: Int, target: Int): Int = when {
    from < target && i in (from + 1)..target -> -1
    from > target && i in target until from -> 1
    else -> 0
}

/** -1 to 1: how fast the list moves on with the finger at [y], 0 away from its ends. */
internal fun edgePull(y: Float, height: Float, zone: Float): Float {
    val z = minOf(zone, height / 3)
    val up = ((z - y) / z).coerceIn(0f, 1f)
    val down = ((y - (height - z)) / z).coerceIn(0f, 1f)
    return down * down - up * up
}

/** The row in hand. What changes with every pixel ([finger], [gap]) is read while drawing only. */
@Stable
private class Hand(val list: LazyListState, val scope: CoroutineScope) {
    /** The row taken, until it has come to rest. */
    var id by mutableStateOf<String?>(null)
    var held by mutableStateOf(false)
    /** The others make way. */
    var open by mutableStateOf(false)
    var from by mutableIntStateOf(0)
    var target by mutableIntStateOf(0)
    var rowH by mutableFloatStateOf(1f)
    var finger by mutableFloatStateOf(0f)
    /** From its place to where the row was let go. */
    var gap by mutableFloatStateOf(0f)
    var items: List<Pair<String, String>> = emptyList()
    var onMove: (List<String>) -> Unit = {}
    var height = 0f
    var zone = 0f
    private var grab = 0f
    private var downAt = 0f
    private var moved = false
    private var rest: Job? = null

    /** Where row [i] is, or would be, in the list's own box. */
    fun slot(i: Int): Float {
        val info = list.layoutInfo
        val seen = info.visibleItemsInfo.firstOrNull { it.contentType == ROW } ?: return 0f
        return info.beforeContentPadding + seen.offset + (i - seen.index) * rowH
    }

    /** The row's top as drawn. */
    fun top(): Float = if (held) finger - grab else slot(target) + gap

    fun take(y: Float, slop: Float): Boolean {
        val info = list.layoutInfo
        val row = info.visibleItemsInfo.firstOrNull { it.contentType == ROW && y >= info.beforeContentPadding + it.offset && y < info.beforeContentPadding + it.offset + it.size } ?: return false
        val taken = items.getOrNull(row.index) ?: return false
        rest?.cancel()
        rowH = row.size.toFloat()
        from = row.index; target = row.index
        finger = y; grab = y - slot(row.index)
        downAt = y; moved = false; this.slop = slop
        id = taken.first; held = true; open = true
        return true
    }
    private var slop = 0f

    fun follow(y: Float) {
        finger = y
        if (abs(y - downAt) > slop) moved = true
        aim()
    }

    fun aim() { if (held) target = landingPlace(finger - grab, slot(0), rowH, items.lastIndex) }

    fun pull(): Float = if (held && finger.isFinite() && moved) edgePull(finger, height, zone) else 0f

    /** Let go: the order changes at once, and the row glides the rest of the way. */
    fun drop(keep: Boolean) {
        if (!held) return
        val at = top()
        held = false
        if (keep && target != from && items.getOrNull(from)?.first == id) {
            val ids = items.mapTo(ArrayList(items.size)) { it.first }
            ids.add(target, ids.removeAt(from))
            stay = list.firstVisibleItemIndex to list.firstVisibleItemScrollOffset
            onMove(ids)
        } else target = from
        open = false
        gap = at - slot(target)
        rest = scope.launch {
            animate(gap, 0f, animationSpec = Motion.snappy()) { v, _ -> gap = v }
            id = null; stay = null
        }
    }

    /**
     * The new order is in, not measured yet. A list follows its first row
     * wherever that goes, and here it is the place that stays. Asked for at
     * [drop], a layout before the new order came in had it follow the row again.
     */
    fun arrived() {
        val (place, by) = stay ?: return
        stay = null
        list.requestScrollToItem(place, by)
    }
    private var stay: Pair<Int, Int>? = null
}

private const val ROW = "row"

/**
 * [items] as one card of rows, with [footer] under it and [after] after it.
 * [face] stands before the name, a folder unless said otherwise.
 */
@Composable
internal fun ReorderList(
    items: List<Pair<String, String>>,
    faceWidth: Dp = 22.dp,
    footer: String? = null,
    contentPadding: PaddingValues = PaddingValues(0.dp),
    face: @Composable (String) -> Unit = { Sym("folder", 15.dp, Sys.secondaryLabel) },
    after: LazyListScope.() -> Unit = {},
    onMove: (List<String>) -> Unit,
) {
    val list = rememberLazyListState()
    val scope = rememberCoroutineScope()
    val hand = remember(list) { Hand(list, scope) }
    val density = LocalDensity.current
    val bottomInset = contentPadding.calculateBottomPadding()
    SideEffect {
        if (hand.items != items) hand.arrived()
        hand.items = items; hand.onMove = onMove; hand.zone = with(density) { EDGE.toPx() }
    }
    LaunchedEffect(hand.held) {
        if (hand.held) snapshotFlow { hand.pull() != 0f }.collectLatest { on ->
            if (on) list.scroll(MutatePriority.PreventUserInput) {
                val unit = with(density) { 900.dp.toPx() }
                val began = withFrameNanos { it }
                var last = began
                var moving = true
                // The longer it rests there the faster: 400 projects are 20,000dp.
                while (moving) withFrameNanos { now ->
                    val step = hand.pull() * unit * minOf(1f + (now - began) / 1e9f, 4f) * (now - last) / 1e9f
                    if (now > last && step != 0f) moving = scrollBy(step) != 0f
                    last = now
                    hand.aim()
                }
            }
        }
    }
    val fill = LocalSectionFill.current ?: Theme.Surface.cell
    val place = remember { arrayOfNulls<LayoutCoordinates>(1) }
    Box(
        Modifier.onGloballyPositioned { place[0] = it }.pointerInput(hand) {
            awaitEachGesture {
                val down = awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
                val right = size.width - SettingsGrid.pagePadX.toPx()
                // What there is to see of it: a sheet at half height has the rest below the screen.
                val seen = place[0]?.takeIf { it.isAttached }?.boundsInWindow()?.height ?: size.height.toFloat()
                hand.height = minOf(seen, size.height - bottomInset.toPx())
                // A touch on a gliding list stops it, as anywhere else on the row.
                if (down.position.x !in (right - GRIP.toPx())..right || list.isScrollInProgress) return@awaitEachGesture
                if (!hand.take(down.position.y, viewConfiguration.touchSlop)) return@awaitEachGesture
                // Taken before the list and the sheet see it: neither scrolls with it.
                down.consume()
                Haptics.impact(Haptics.Impact.Light)
                var kept = false
                try {
                    while (true) {
                        val c = awaitPointerEvent(PointerEventPass.Initial).changes.firstOrNull { it.id == down.id } ?: break
                        if (!c.pressed) { kept = !c.isConsumed; c.consume(); break }
                        hand.follow(c.position.y)
                        c.consume()
                    }
                } finally { hand.drop(kept) }
            }
        },
    ) {
        LazyColumn(
            Modifier.drawBehind {
                // The place left open shows the card, not the page.
                if (hand.id == null) return@drawBehind
                val r = SettingsGrid.cardRadius.toPx(); val x = SettingsGrid.pagePadX.toPx()
                val top = hand.slot(0).coerceAtLeast(-2 * r); val end = hand.slot(items.size).coerceAtMost(size.height + 2 * r)
                if (end > top) drawRoundRect(fill, Offset(x, top), Size(size.width - 2 * x, end - top), CornerRadius(r))
            },
            state = list,
            contentPadding = contentPadding,
        ) {
            val seen = HashSet<String>(items.size * 2)
            val keys = items.mapIndexed { i, r -> r.first.takeIf(seen::add) ?: i }
            itemsIndexed(items, key = { i, _ -> keys[i] }, contentType = { _, _ -> ROW }) { i, (id, name) ->
                val way by remember(hand, i) { derivedStateOf { if (hand.open) makesWay(i, hand.from, hand.target) else 0 } }
                val glide = remember(hand) { Glide(i + way) }
                glide.to(i + way, hand, id)
                val place = i + way
                val shape = remember(place == 0, place == items.lastIndex) { cardEnds(place == 0, place == items.lastIndex) }
                Box(
                    Modifier.padding(horizontal = SettingsGrid.pagePadX).fillMaxWidth()
                        .graphicsLayer {
                            translationY = way * hand.rowH + glide.left
                            alpha = if (hand.id == id) 0f else 1f
                            if (shape != null) { clip = true; this.shape = shape }
                        }
                        .background(Theme.Surface.cell),
                ) { ReorderRow(id, name, faceWidth, line = i < items.lastIndex, face) }
            }
            item(contentType = "foot") { SectionFoot(footer, Modifier.padding(horizontal = SettingsGrid.pagePadX)) }
            after()
        }
        // A picture of the row in the list, which is the one a screen reader finds.
        Box(Modifier.matchParentSize().clipToBounds().clearAndSetSemantics {}) {
            val held = hand.id?.let { id -> items.firstOrNull { it.first == id } }
            if (held != null) {
                val lift by animateFloatAsState(if (hand.held) 1.03f else 1f, Motion.snappy(), label = "lift")
                Box(
                    Modifier.padding(horizontal = SettingsGrid.pagePadX).fillMaxWidth()
                        .graphicsLayer { translationY = hand.top(); scaleX = lift; scaleY = lift }
                        .lift(12.dp)
                        .background(Theme.Surface.cell),
                ) { ReorderRow(held.first, held.second, faceWidth, line = false, face) }
            }
        }
    }
}

/** A row on its way to the place it has made way to: [left] is what remains. */
@Stable
private class Glide(private var place: Int) {
    var left by mutableFloatStateOf(0f)
    private var run: Job? = null

    /** Read by place, so a row the list has moved to where it already stood doesn't jump. */
    @Composable
    fun to(now: Int, hand: Hand, id: String) = SideEffect {
        if (now == place) return@SideEffect
        val by = (place - now) * hand.rowH
        place = now
        run?.cancel()
        // Only a hand moves rows one by one; a new order from elsewhere is just there.
        if (hand.id == null || hand.id == id) { left = 0f; return@SideEffect }
        left += by
        run = hand.scope.launch { animate(left, 0f, animationSpec = Motion.snappy()) { v, _ -> left = v } }
    }
}

private fun cardEnds(first: Boolean, last: Boolean) = if (!first && !last) null else {
    val top = if (first) SettingsGrid.cardRadius else 0.dp
    val bottom = if (last) SettingsGrid.cardRadius else 0.dp
    RoundedCornerShape(top, top, bottom, bottom)
}

@Composable
private fun ReorderRow(id: String, name: String, faceWidth: Dp, line: Boolean, face: @Composable (String) -> Unit) {
    Box {
        Row(
            Modifier.fillMaxWidth().heightIn(min = GRIP).padding(start = 14.5.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Box(Modifier.width(faceWidth), contentAlignment = Alignment.Center) { face(id) }
            T(name, IosFont.body, Theme.Text.primary, maxLines = 1, modifier = Modifier.weight(1f))
            Box(Modifier.size(GRIP), contentAlignment = Alignment.Center) {
                // UIKit's reorder control: three 20pt bars, 1.33pt thick, 4.67pt apart.
                val ink = Sys.tertiaryLabel
                Canvas(Modifier.size(20.dp, 11.dp)) {
                    val t = 1.33.dp.toPx(); val gap = 4.67.dp.toPx(); val c = size.height / 2
                    for (k in -1..1) drawLine(ink, Offset(t / 2, c + k * gap), Offset(size.width - t / 2, c + k * gap), t, StrokeCap.Round)
                }
            }
        }
        if (line) Hairline(Modifier.align(Alignment.BottomStart).padding(start = 26.5.dp + faceWidth))
    }
}
