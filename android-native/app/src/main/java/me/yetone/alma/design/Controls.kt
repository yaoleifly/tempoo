// More iOS controls: the segmented Picker, the navigation-bar search
// field, swipe actions on list rows and the toolbar's grouped glass pill.

package me.yetone.alma.design

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.drag
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.input.pointer.util.VelocityTracker
import androidx.compose.ui.layout.layout
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.Haptics
import kotlin.math.abs
import kotlin.math.roundToInt
import me.yetone.alma.support.sharedStateOf

/** `Picker(...).pickerStyle(.segmented)` on iOS 26: a capsule track, the selection a raised pill. */
@Composable
fun <T> SegmentedPicker(
    options: List<T>, selection: T, label: (T) -> String, onSelect: (T) -> Unit, modifier: Modifier = Modifier,
    /** Drawn at the picked segment's end, for an option that has one (the
     *  chat list's projects menu in Projects, Discord: Been); a tap on the
     *  picked segment then goes to [onReselect]. */
    accessory: (@Composable (T) -> Unit)? = null,
    onReselect: ((T) -> Unit)? = null,
    /** An icon before an option's title (the side switch's, Discord: Alex). */
    icon: (@Composable (T) -> Unit)? = null,
) {
    // A selection outside the options (the thread's "medium" against a
    // model offering low/high/max) shows no segment selected, as on iOS.
    val index = options.indexOf(selection)
    var width by remember { mutableIntStateOf(0) }
    val density = LocalDensity.current
    val segmentPx = ((width - with(density) { 4.dp.roundToPx() }).coerceAtLeast(0) / options.size.coerceAtLeast(1)).toFloat()
    val segment = with(density) { segmentPx.toDp() }
    val xState = animateFloatAsState(segmentPx * index.coerceAtLeast(0), Motion.snappy(), label = "seg")
    val dark = LocalDark.current
    Box(
        modifier.fillMaxWidth().height(31.dp).clip(CircleShape).background(Theme.Palette.secondary)
            .onSizeChanged { width = it.width }.padding(2.dp),
    ) {
        if (index >= 0) Box(
            Modifier.graphicsLayer { translationX = xState.value }.width(segment).fillMaxHeight()
                .lift(if (dark) 0.dp else 3.dp, CircleShape)
                .clip(CircleShape).background(if (dark) Theme.P.pillHover.dark else Color.White),
        )
        Row(Modifier.fillMaxSize()) {
            options.forEachIndexed { i, o ->
                Box(
                    Modifier.weight(1f).fillMaxHeight()
                        .clickable(remember { MutableInteractionSource() }, null) { if (i != index) onSelect(o) else onReselect?.invoke(o) },
                    contentAlignment = Alignment.Center,
                ) {
                    // UISegmentedControl insets each title ~4.5pt and truncates past it:
                    // the workspace "Changes · 8" reads "Changes…" in a fifth of a phone.
                    // Inter sets ~4% wider than SF, so the inset here is 3dp: at
                    // 4.5 the semibold selection lost a letter ("Change…").
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        if (icon != null) { icon(o); Spacer(Modifier.width(5.dp)) }
                        T(
                            label(o), IosFont.footnote.copy(fontWeight = if (i == index) FontWeight.SemiBold else FontWeight.Medium), Sys.label,
                            Modifier.padding(horizontal = 3.dp), maxLines = 1,
                        )
                    }
                    if (i == index && accessory != null) Box(Modifier.align(Alignment.CenterEnd)) { accessory(o) }
                }
            }
        }
    }
}

/** `.searchable(placement: .navigationBarDrawer(displayMode: .always))`. */
@Composable
fun SearchField(
    query: String, onChange: (String) -> Unit, prompt: String = "Search", modifier: Modifier = Modifier, height: Dp = 44.dp,
    /** Floating at the bottom: the button beside it only lets go of the
     *  keyboard (the query stays), and Esc does too. */
    hidesKeyboard: Boolean = false,
    onFocus: (Boolean) -> Unit = {},
    /** To focus the field from elsewhere (Ctrl+F). */
    focusRequester: androidx.compose.ui.focus.FocusRequester? = null,
) {
    var focused by remember { mutableStateOf(false) }
    val focus = LocalFocusManager.current
    // The search bar is navigation-bar chrome: the bar's lighter glass.
    CompositionLocalProvider(LocalToolbarGlass provides true) {
    Row(modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Row(
            Modifier.weight(1f).height(height).floatingChrome(CircleShape).padding(horizontal = 14.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Sym("magnifyingglass", 15.dp, if (LocalDark.current) Color(0xFFF4F5F5) else Sys.label)
            Box(Modifier.weight(1f)) {
                if (query.isEmpty()) T(prompt, IosFont.body, if (LocalDark.current) Color(0xFFAAACB0) else Color(0xFF727272), maxLines = 1) // glass vibrancy shifts the placeholder (measured both modes)
                BasicTextField(
                    query, onChange, Modifier.fillMaxWidth()
                        .then(if (focusRequester != null) Modifier.focusRequester(focusRequester) else Modifier)
                        .onFocusChanged { focused = it.isFocused; onFocus(it.isFocused) }
                        .onPreviewKeyEvent { e ->
                            if (hidesKeyboard && e.key == androidx.compose.ui.input.key.Key.Escape) { focus.clearFocus(); true } else false
                        },
                    singleLine = true, textStyle = IosFont.body.copy(color = Sys.label),
                    cursorBrush = SolidColor(Theme.accent),
                    keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                    keyboardActions = KeyboardActions(onSearch = { focus.clearFocus() }),
                )
            }
            if (query.isNotEmpty()) {
                Box(Modifier.clickable(remember { MutableInteractionSource() }, null) { onChange("") }) {
                    Sym("xmark.circle.fill", 15.dp, Sys.tertiaryLabel)
                }
            }
        }
        if (focused) {
            Spacer(Modifier.width(8.dp))
            if (hidesKeyboard) {
                Box(Modifier.size(height).floatingChrome(CircleShape).pressable { focus.clearFocus() }
                    .semantics { contentDescription = "Hide Keyboard" }, contentAlignment = Alignment.Center) {
                    Sym("keyboard.chevron.compact.down", 17.dp, Sys.label)
                }
            } else Box(Modifier.size(height).floatingChrome(CircleShape).pressable { onChange(""); focus.clearFocus() }, contentAlignment = Alignment.Center) {
                Sym("xmark", 16.dp, Sys.label)
            }
        }
    }
    }
}

class SwipeAction(
    val title: String,
    val symbol: String,
    val color: Color,
    /** The row is still there afterwards (marked read, starred): swiped all
     *  the way it comes back to its place, where one that goes slides out. */
    val stays: Boolean,
    val action: () -> Unit,
) {
    constructor(title: String, symbol: String, color: Color, action: () -> Unit) : this(title, symbol, color, false, action)
}

/**
 * `.swipeActions`: drag a row sideways to reveal buttons. Past the middle
 * (allowsFullSwipe, [SwipeRule]) the phone ticks, the first button takes the
 * whole width, and letting go runs it; sliding back before that calls it off.
 *
 * The row only takes a drag that is plainly sideways: 24dp across and twice
 * as far across as down. Anything steeper, or anything the list starts
 * scrolling first, stays a scroll, so a slightly slanted flick through the
 * list no longer opens Delete or Favorite (Discord: SleepyJoe).
 *
 * A drag that starts in a screen edge's back-gesture strip belongs to the
 * system: swiping in from the left edge to go back used to pull Favorite
 * open on the row under the finger as well (Discord: SleepyJoe). Only a drag
 * that starts inside the row, away from both edges, reveals its buttons.
 */
/**
 * Settings → Swipe actions. Off, list rows ignore sideways drags entirely, so
 * a swipe meant as back never pulls out a row's buttons first; the same
 * actions stay in each row's long-press menu (Discord: SleepyJoe).
 */
object SwipeActions {
    const val KEY = "list.swipeActions"
    var on by sharedStateOf(!Defaults.contains(KEY) || Defaults.bool(KEY))
        private set

    fun set(v: Boolean) { on = v; Defaults.set(KEY, v) }
}

@Composable
fun SwipeRow(
    leading: List<SwipeAction> = emptyList(),
    trailing: List<SwipeAction> = emptyList(),
    fullSwipe: Boolean = true,
    modifier: Modifier = Modifier,
    /** Swipes even with Swipe actions off: rows whose actions have no long-press menu. */
    always: Boolean = false,
    content: @Composable () -> Unit,
) {
    val density = LocalDensity.current
    val button = with(density) { 74.dp.toPx() }
    val lockDistance = with(density) { 24.dp.toPx() }
    val flingSpeed = with(density) { 1200.dp.toPx() }
    val offset = remember { Animatable(0f) }
    val scope = rememberCoroutineScope()
    // Plain refs instead of Compose state: width and rowLeft are only read in
    // pointerInput/settle, so layout passes during scroll never trigger recomposition.
    val rowWidth = remember { IntArray(1) { 1 } }
    val rowLeft = remember { FloatArray(1) }
    val edges = WindowInsets.systemGestures
    val layoutDirection = LocalLayoutDirection.current
    val view = LocalView.current
    val minEdge = with(density) { 24.dp.toPx() }
    val rule = with(density) { remember(this) { SwipeRule(button, flingSpeed, far = 240.dp.toPx(), past = 40.dp.toPx()) } }
    // 1 once the row is far enough to run its first action, 0 before: how
    // much of the width that button has taken.
    val spread = remember { Animatable(0f) }
    // The side that runs if let go now (SwipeRule.armed), and whether one is
    // running. Plain refs: only the gesture reads them.
    val armed = remember { IntArray(1) }
    val running = remember { BooleanArray(1) }
    // The gesture outlives a recomposition: a chat marked read has one
    // action less on that side than when its row was first drawn.
    val leads by rememberUpdatedState(leading)
    val trails by rememberUpdatedState(trailing)
    val full by rememberUpdatedState(fullSwipe)
    if (!always && !SwipeActions.on) {
        LaunchedEffect(Unit) { offset.snapTo(0f) }
        Box(modifier.fillMaxWidth()) { content() }
        return
    }
    /** Crossing the point where letting go runs the action, either way. */
    fun arm(side: Int) {
        if (armed[0] == side) return
        armed[0] = side
        if (side != 0) Haptics.impact(Haptics.Impact.Medium) else Haptics.selection()
        scope.launch { spread.animateTo(if (side != 0) 1f else 0f, Motion.easeOut(150)) }
    }
    /** Runs a side's first action: a decision once the finger is up, so a row
     *  that leaves the screen on the way out still does it. */
    suspend fun run(a: SwipeAction, side: Int) {
        running[0] = true
        try {
            if (!a.stays) offset.animateTo(side * rowWidth[0].toFloat(), Motion.snappy())
        } finally {
            a.action()
        }
        // The list closes over a row that went. Only one still there after
        // that (the computer said no) comes back.
        if (!a.stays) delay(600)
        offset.animateTo(0f, Motion.snappy())
        spread.snapTo(0f)
        running[0] = false
    }
    fun settle(v: Float) = scope.launch {
        val end = rule.end(offset.value, v, rowWidth[0].toFloat(), leads.size, trails.size, full)
        armed[0] = 0
        when (end) {
            SwipeEnd.RunLeading -> run(leads.first(), 1)
            SwipeEnd.RunTrailing -> run(trails.first(), -1)
            else -> {
                if (spread.value != 0f) launch { spread.animateTo(0f, Motion.easeOut(150)) }
                offset.animateTo(when (end) {
                    SwipeEnd.Leading -> button * leads.size
                    SwipeEnd.Trailing -> -button * trails.size
                    else -> 0f
                }, Motion.snappy())
            }
        }
    }
    val showLead by remember { derivedStateOf { offset.value > 0f } }
    val showTrail by remember { derivedStateOf { offset.value < 0f } }
    Box(modifier.fillMaxWidth().onSizeChanged { rowWidth[0] = it.width.coerceAtLeast(1) }.onGloballyPositioned { rowLeft[0] = it.positionInWindow().x }.clip(RoundedCornerShape(0.dp))) {
        // The buttons' widths follow the finger in the layout pass: read
        // here, the offset recomposed the row on every frame of a drag.
        if (showLead) Row(Modifier.matchParentSize()) {
            leading.forEachIndexed { i, a ->
                Box(Modifier.swipeShare(offset, spread, leading.size, i, 1f).background(a.color)
                    .clickable { scope.launch { offset.animateTo(0f, Motion.snappy()) }; a.action() }, contentAlignment = Alignment.Center) {
                    SwipeLabel(a, if (i == 0) Modifier.besideRow(offset, spread, button) else Modifier)
                }
            }
        }
        if (showTrail) Row(Modifier.matchParentSize(), horizontalArrangement = Arrangement.End) {
            trailing.forEachIndexed { i, a ->
                Box(Modifier.swipeShare(offset, spread, trailing.size, i, -1f).background(a.color)
                    .clickable { scope.launch { offset.animateTo(0f, Motion.snappy()) }; a.action() }, contentAlignment = Alignment.Center) {
                    SwipeLabel(a, if (i == 0) Modifier.besideRow(offset, spread, button) else Modifier)
                }
            }
        }
        val hasLead = leading.isNotEmpty()
        val hasTrail = trailing.isNotEmpty()
        Box(
            Modifier.offset { IntOffset(offset.value.roundToInt(), 0) }
                .pointerInput(hasLead, hasTrail, fullSwipe) {
                    val slop = viewConfiguration.touchSlop
                    awaitEachGesture {
                        val down = awaitFirstDown(requireUnconsumed = false)
                        // On its way out, or back: not to be caught halfway.
                        if (running[0]) return@awaitEachGesture
                        // A closed row leaves edge drags to the system's back gesture.
                        if (offset.value == 0f && startsInBackEdge(
                                x = rowLeft[0] + offset.value + down.position.x,
                                windowWidth = view.rootView.width.toFloat(),
                                leftEdge = maxOf(edges.getLeft(this, layoutDirection).toFloat(), minEdge),
                                rightEdge = maxOf(edges.getRight(this, layoutDirection).toFloat(), minEdge),
                            )) return@awaitEachGesture
                        val tracker = VelocityTracker()
                        tracker.addPosition(down.uptimeMillis, down.position)
                        var dx = 0f
                        var dy = 0f
                        // Decide: sideways enough to be ours, or the list's scroll.
                        while (true) {
                            val c = awaitPointerEvent().changes.firstOrNull { it.id == down.id } ?: return@awaitEachGesture
                            if (!c.pressed || c.isConsumed) return@awaitEachGesture
                            val d = c.positionChange()
                            dx += d.x; dy += d.y
                            tracker.addPosition(c.uptimeMillis, c.position)
                            if (abs(dy) > slop && abs(dx) < 2 * abs(dy)) return@awaitEachGesture
                            if (abs(dx) > lockDistance && abs(dx) > 2 * abs(dy)) { c.consume(); break }
                        }
                        val w = rowWidth[0]
                        var cur = offset.value
                        // An open row swiped back closes, and stops there: the
                        // other side's buttons take a swipe of their own.
                        val low = if (!hasTrail || cur > 0f) 0f else if (fullSwipe) -w.toFloat() else -button * trails.size * 1.4f
                        val high = if (!hasLead || cur < 0f) 0f else if (fullSwipe) w.toFloat() else button * leads.size * 1.4f
                        drag(down.id) { c ->
                            tracker.addPosition(c.uptimeMillis, c.position)
                            cur = (cur + c.positionChange().x).coerceIn(low, high)
                            c.consume()
                            scope.launch(start = kotlinx.coroutines.CoroutineStart.UNDISPATCHED) { offset.snapTo(cur) }
                            arm(rule.armed(cur, w.toFloat(), leads.size, trails.size, full))
                        }
                        settle(tracker.calculateVelocity().x)
                    }
                },
        ) { content() }
    }
}

private typealias SwipeValue = Animatable<Float, androidx.compose.animation.core.AnimationVector1D>

/** One action's share of the swiped-open width, the row's full height. */
private fun Modifier.swipeShare(offset: SwipeValue, spread: SwipeValue, count: Int, index: Int, sign: Float): Modifier =
    layout { m, c ->
        val wanted = swipeShareOf(sign * offset.value, count, index, spread.value).roundToInt().coerceAtLeast(0)
        val w = if (c.hasBoundedWidth) wanted.coerceAtMost(c.maxWidth) else wanted
        val h = if (c.hasBoundedHeight) c.maxHeight else c.minHeight
        val p = m.measure(androidx.compose.ui.unit.Constraints.fixed(w, h))
        layout(p.width, p.height) { p.place(0, 0) }
    }

/** As its button takes the whole width, the label goes to the row's own edge
 *  and rides along with it, rather than stay behind in the middle. */
private fun Modifier.besideRow(offset: SwipeValue, spread: SwipeValue, button: Float): Modifier =
    graphicsLayer { translationX = spread.value * (offset.value - (if (offset.value < 0) -button else button)) / 2 }

/** Whether a touch at window x lands in the left or right back-gesture strip. */
internal fun startsInBackEdge(x: Float, windowWidth: Float, leftEdge: Float, rightEdge: Float): Boolean =
    x < leftEdge || (windowWidth > 0f && x > windowWidth - rightEdge)

@Composable
private fun SwipeLabel(a: SwipeAction, modifier: Modifier = Modifier) {
    androidx.compose.ui.layout.Layout({
        Sym(a.symbol, 17.dp, Color.White)
        T(a.title, IosFont.caption.semibold, Color.White, maxLines = 1)
    }, modifier) { ms, c ->
        val loose = c.copy(minWidth = 0, minHeight = 0)
        val sym = ms[0].measure(loose)
        val name = ms[1].measure(loose)
        val gap = 3.dp.roundToPx()
        val both = sym.height + gap + name.height
        // A one-line row has room for the symbol alone.
        val named = !c.hasBoundedHeight || both + 12.dp.roundToPx() <= c.maxHeight
        val w = if (named) maxOf(sym.width, name.width) else sym.width
        layout(w, if (named) both else sym.height) {
            sym.place((w - sym.width) / 2, 0)
            if (named) name.place((w - name.width) / 2, sym.height + gap)
        }
    }
}

/** iOS 26 groups adjacent toolbar buttons into one glass capsule. */
@Composable
fun NavButtonGroup(spacing: Dp = 5.dp, content: @Composable RowScope.() -> Unit) {
    // Measured on iOS 26: the settings + screen capsule is 110pt wide (glyphs ~59pt apart);
    // a capsule of narrower glyphs is narrower (agents + compose: 104pt, 56pt apart).
    Row(Modifier.height(44.dp).floatingChrome(CircleShape), horizontalArrangement = Arrangement.spacedBy(spacing), verticalAlignment = Alignment.CenterVertically, content = content)
}

/** One symbol inside a NavButtonGroup. */
@Composable
fun NavGroupIcon(symbol: String, enabled: Boolean = true, contentDescription: String? = null, onLongClick: (() -> Unit)? = null, badge: Color? = null, tint: Color = Theme.Text.primary, width: Dp = 52.dp, onClick: () -> Unit) {
    Box(Modifier.size(width = width, height = 44.dp).pressable(enabled, onLongClick = onLongClick) { onClick() }, contentAlignment = Alignment.Center) {
        Box {
            Sym(symbol, toolbarSymbolSize(symbol), if (enabled) tint else Sys.tertiaryLabel, contentDescription = contentDescription)
            if (badge != null) Box(Modifier.align(Alignment.TopEnd).offset(3.dp, (-2).dp).size(7.dp).clip(CircleShape).background(badge))
        }
    }
}

