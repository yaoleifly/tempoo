package me.yetone.alma.threads

// A phone's chat list and herdr's list are laid out as the desktop's
// sidebar (Discord: Alex): the computer's name on top, then one switch for
// Alma, herdr and the computer's screen (the desktop's SidebarSideToggle),
// the list, and along the foot Settings on the left, a new chat on the
// right. Port of iOS SideSwitch.swift.

import androidx.compose.animation.core.Animatable
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.launch
import me.yetone.alma.design.*
import me.yetone.alma.support.Haptics
import kotlin.math.abs

enum class SidebarSide { Alma, Herdr, Screen }

/** Set over herdr's list on a phone: picks the other side of the switch. */
val LocalSidePick = compositionLocalOf<((SidebarSide) -> Unit)?> { null }

/** The tabs there are; the side shown always has its own. */
internal fun switchSides(side: SidebarSide, herdr: Boolean, alma: Boolean, desktop: Boolean): List<SidebarSide> = listOfNotNull(
    SidebarSide.Alma.takeIf { alma || side == SidebarSide.Alma },
    SidebarSide.Herdr.takeIf { herdr || side == SidebarSide.Herdr },
    SidebarSide.Screen.takeIf { desktop },
)

/** Alma | herdr | Remote Desktop. The side shown stays picked. Supports both
 *  tap and 1:1 finger-tracking horizontal drag across segments, with an
 *  optional live Alma↔herdr progress callback (0f = Alma, 1f = herdr). */
@Composable
fun SideSwitch(
    side: SidebarSide,
    modifier: Modifier = Modifier,
    herdr: Boolean = true,
    /** Alma's side: off when the computer is set to Use herdr only. */
    alma: Boolean = true,
    /** The computer has a screen to show (AppModel.hasScreen). */
    desktop: Boolean = true,
    onDragProgress: ((Float?) -> Unit)? = null,
    pick: (SidebarSide) -> Unit,
) {
    val sides = remember(side, herdr, alma, desktop) { switchSides(side, herdr, alma, desktop) }
    if (sides.size < 2) return // a server with no herdr: nothing to switch to
    val index = sides.indexOf(side).coerceAtLeast(0)
    val density = LocalDensity.current
    val insetPx = with(density) { 2.dp.toPx() }
    var trackWidthPx by remember { mutableIntStateOf(0) }
    val innerPx = (trackWidthPx - insetPx * 2f).coerceAtLeast(1f)
    val segPx = innerPx / sides.size.coerceAtLeast(1)
    val segDp = with(density) { segPx.toDp() }
    val thumbX = remember { Animatable(0f) }
    var dragging by remember { mutableStateOf(false) }
    var hoveredIndex by remember { mutableStateOf<Int?>(null) }
    val scope = rememberCoroutineScope()
    val currentSides by rememberUpdatedState(sides)
    val currentSide by rememberUpdatedState(side)
    val currentPick by rememberUpdatedState(pick)
    val currentOnDrag by rememberUpdatedState(onDragProgress)
    val dark = LocalDark.current

    // Keep thumb aligned with active segment on tap or track resize.
    LaunchedEffect(index, segPx, dragging) {
        if (dragging || trackWidthPx <= 0) return@LaunchedEffect
        val target = index * segPx
        if (thumbX.value == 0f && index == 0) thumbX.snapTo(target)
        else if (abs(thumbX.value - target) > 0.5f) thumbX.animateTo(target, Motion.snappy())
    }

    val highlighted = hoveredIndex ?: index
    Box(
        modifier.fillMaxWidth().height(31.dp).clip(CircleShape).background(Theme.Palette.secondary)
            .onSizeChanged {
                val prev = trackWidthPx
                trackWidthPx = it.width
                if (prev == 0 && it.width > 0) {
                    val seg = ((it.width - insetPx * 2f).coerceAtLeast(1f)) / sides.size.coerceAtLeast(1)
                    scope.launch(start = CoroutineStart.UNDISPATCHED) { thumbX.snapTo(index * seg) }
                }
            }
            .pointerInput(sides.size) {
                val slop = viewConfiguration.touchSlop
                awaitEachGesture {
                    val down = awaitFirstDown(requireUnconsumed = false)
                    var isDragging = false
                    var lastIdx = -1
                    while (true) {
                        val event = awaitPointerEvent()
                        val change = event.changes.firstOrNull { it.id == down.id } ?: break
                        if (!change.pressed) break
                        val dx = change.position.x - down.position.x
                        val dy = change.position.y - down.position.y
                        if (!isDragging) {
                            if (abs(dy) > slop && abs(dy) > abs(dx)) return@awaitEachGesture
                            if (abs(dx) > slop && abs(dx) >= abs(dy)) {
                                isDragging = true
                                dragging = true
                            } else {
                                continue
                            }
                        }
                        change.consume()
                        val list = currentSides
                        val w = (size.width - insetPx * 2f).coerceAtLeast(1f)
                        val seg = w / list.size.coerceAtLeast(1)
                        val maxX = (w - seg).coerceAtLeast(0f)
                        val x = (change.position.x - insetPx - seg / 2f).coerceIn(0f, maxX)
                        scope.launch(start = CoroutineStart.UNDISPATCHED) { thumbX.snapTo(x) }
                        val idx = ((change.position.x - insetPx) / seg).toInt().coerceIn(0, list.lastIndex)
                        if (idx != lastIdx) {
                            lastIdx = idx
                            hoveredIndex = idx
                            Haptics.selection()
                        }
                        if (list.firstOrNull() == SidebarSide.Alma && SidebarSide.Herdr in list && seg > 0f) {
                            currentOnDrag?.invoke((x / seg).coerceIn(0f, 1f))
                        }
                    }
                    if (!isDragging) return@awaitEachGesture
                    val list = currentSides
                    val targetIdx = (hoveredIndex ?: list.indexOf(currentSide)).coerceIn(0, list.lastIndex)
                    val target = list[targetIdx]
                    dragging = false
                    hoveredIndex = null
                    currentOnDrag?.invoke(null)
                    if (target != currentSide) {
                        currentPick(target)
                    } else {
                        val w = (size.width - insetPx * 2f).coerceAtLeast(1f)
                        val seg = w / list.size.coerceAtLeast(1)
                        scope.launch { thumbX.animateTo(targetIdx * seg, Motion.snappy()) }
                    }
                }
            }
            .padding(2.dp),
    ) {
        if (trackWidthPx > 0) Box(
            Modifier
                .graphicsLayer {
                    translationX = thumbX.value
                    val s = if (dragging) 1.03f else 1f
                    scaleX = s; scaleY = s
                }
                .width(segDp)
                .fillMaxHeight()
                .lift(if (dark) 0.dp else if (dragging) 5.dp else 3.dp, CircleShape)
                .clip(CircleShape)
                .background(if (dark) Theme.P.pillHover.dark else Color.White),
        )
        Row(Modifier.fillMaxSize()) {
            sides.forEachIndexed { i, s ->
                val on = i == highlighted
                Box(
                    Modifier.weight(1f).fillMaxHeight()
                        .clickable(remember { MutableInteractionSource() }, null) {
                            if (s != side) {
                                Haptics.selection()
                                pick(s)
                            }
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        when (s) {
                            SidebarSide.Alma -> androidx.compose.foundation.Image(
                                me.yetone.alma.app.appIconPainter(me.yetone.alma.app.AppIconManager.displayDrawableRes(dark), 16.dp),
                                null, Modifier.size(16.dp).clip(androidx.compose.foundation.shape.RoundedCornerShape(3.6.dp)),
                            )
                            SidebarSide.Herdr -> androidx.compose.material3.Icon(
                                androidx.compose.ui.res.painterResource(me.yetone.alma.R.drawable.herdr_mark), null, Modifier.size(15.dp), tint = Sys.label,
                            )
                            SidebarSide.Screen -> Sym("display", 13.dp, Sys.label)
                        }
                        Spacer(Modifier.width(5.dp))
                        T(
                            when (s) { SidebarSide.Alma -> "Alma"; SidebarSide.Herdr -> "herdr"; SidebarSide.Screen -> "Desktop" },
                            IosFont.footnote.copy(fontWeight = if (on) FontWeight.SemiBold else FontWeight.Medium),
                            if (on) Sys.label else Sys.secondaryLabel,
                            Modifier.padding(horizontal = 3.dp),
                            maxLines = 1,
                        )
                    }
                }
            }
        }
    }
}

/** Settings at the foot of a phone's list, on the left. */
@Composable
fun SidebarFootTools(updateDot: Color?, settings: () -> Unit) {
    NavButtonGroup(spacing = 8.dp) {
        NavGroupIcon("gearshape", contentDescription = "Settings", badge = updateDot, width = 48.dp) { settings() }
    }
}
