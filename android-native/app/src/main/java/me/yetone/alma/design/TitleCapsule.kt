package me.yetone.alma.design

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.layout.layout
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.LocalTextStyle
import kotlin.math.min
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.delay
import androidx.compose.ui.unit.constrainWidth
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.graphics.CompositingStrategy
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.remember
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.LaunchedEffect
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle

/**
 * A page's title in the middle of the bar, as Amp draws it on a phone (and
 * iOS's `TitleCapsule`): a glass capsule over the conversation, the name on
 * top and, under it, small marked tokens — where the page lives (a folder),
 * what answers (a model's or an agent's mark), whether it is pinned. The
 * marks read at a glance where one grey line joined by dots read as a
 * footnote. The capsule hugs its content and never grows past `maxWidth`.
 */
@Composable
fun TitleCapsule(
    title: String,
    maxWidth: Dp,
    modifier: Modifier = Modifier,
    chevron: Boolean = false,
    marquee: Boolean = false,
    /** A bot's own chat: its face ([TITLE_FACE]) before its name, as a messenger's header. */
    face: (@Composable () -> Unit)? = null,
    meta: @Composable RowScope.() -> Unit,
) {
    Column(
        // As tall as the bar's 44dp circle buttons either side, so the
        // three read as one row of glass.
        modifier.widthIn(max = maxWidth)
            .heightIn(min = 44.dp)
            .floatingChrome(CircleShape)
            // A face sits as far from the glass's end as from its top.
            .padding(start = if (face != null) (44.dp - TITLE_FACE) / 2 else 14.dp, end = 14.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(1.dp, Alignment.CenterVertically),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(3.dp)) {
            if (face != null) Box(Modifier.padding(end = 4.dp)) { face() }
            // marquee: the title alone, running right to left when it
            // doesn't fit (Discord: Alex); still under Reduce Motion.
            val run = if (marquee && !LocalReduceMotion.current) {
                Modifier.titleMarquee(title)
            } else Modifier
            T(title, IosFont.subheadline.semibold, Theme.Text.primary, Modifier.weight(1f, fill = false).then(run), maxLines = 1)
            if (chevron) Sym("chevron.down", 8.dp, Theme.Text.tertiary)
        }
        if (!marquee) CompositionLocalProvider(LocalContentColor provides Theme.Text.secondary, LocalTextStyle provides IosFont.caption2.medium) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp), content = meta)
        }
    }
}

/** A bot's face in the capsule. */
internal val TITLE_FACE = 26.dp

/** Laps a title that doesn't fit makes each time its page is shown. */
internal const val TITLE_LAPS = 2

/** Constant linear motion (32dp/s, a 36dp gap, 1.6s rest before each lap),
 *  as iOS's MarqueeText; soft 8dp edges so letters don't cut off sharp.
 *  On the ambient beat: `basicMarquee` redrew the window at the screen's rate
 *  for as long as a chat with a long title was open (postmortem 431).
 *  [TITLE_LAPS] laps to read it by, then it stands at its start and the page
 *  draws nothing (postmortem 535); it runs again when the page or the app
 *  comes back, or the title changes. */
@Composable
private fun Modifier.titleMarquee(title: String): Modifier {
    // A lap in px, the whole line and the gap; 0 while the title fits.
    val lap = remember { mutableIntStateOf(0) }
    val ran = remember { mutableFloatStateOf(0f) }
    val speed = with(LocalDensity.current) { 32.dp.toPx() }
    val shown = LocalLayerActive.current
    val owner = LocalLifecycleOwner.current
    LaunchedEffect(speed, shown, owner, title) {
        ran.floatValue = 0f
        if (!shown) return@LaunchedEffect
        owner.repeatOnLifecycle(Lifecycle.State.STARTED) {
            snapshotFlow { lap.intValue }.collectLatest { whole ->
                ran.floatValue = 0f
                if (whole == 0) return@collectLatest
                repeat(TITLE_LAPS) {
                    delay(1600)
                    var from = -1L
                    do {
                        ambientFrame(Ambient.Move, steady = true) { t ->
                            if (from < 0) from = t
                            ran.floatValue = min((t - from) / 1e9f * speed, whole.toFloat())
                        }
                        delay(Ambient.Move.restMs)
                    } while (ran.floatValue < whole)
                    ran.floatValue = 0f
                }
            }
        }
    }
    return this
        .graphicsLayer { compositingStrategy = if (lap.intValue > 0) CompositingStrategy.Offscreen else CompositingStrategy.Auto }
        .drawWithContent {
            val whole = lap.intValue
            if (whole == 0) { drawContent(); return@drawWithContent }
            val x = ran.floatValue
            val way = if (layoutDirection == LayoutDirection.Rtl) 1f else -1f
            clipRect {
                translate(left = way * x) { this@drawWithContent.drawContent() }
                // The next lap's line, once its start comes into view.
                if (whole - x < size.width) translate(left = way * (x - whole)) { this@drawWithContent.drawContent() }
            }
            val edge = 8.dp.toPx() / size.width
            drawRect(
                Brush.horizontalGradient(0f to Color.Transparent, edge to Color.Black, 1f - edge to Color.Black, 1f to Color.Transparent),
                blendMode = BlendMode.DstIn,
            )
        }
        .layout { m, c ->
            val p = m.measure(c.copy(maxWidth = Constraints.Infinity))
            val w = c.constrainWidth(p.width)
            lap.intValue = if (p.width > w) p.width + 36.dp.roundToPx() else 0
            // A layer of its own: a step moves the line, it isn't drawn anew.
            layout(w, p.height) { p.placeWithLayer(if (layoutDirection == LayoutDirection.Rtl) w - p.width else 0, 0) }
        }
}

/** One token under a capsule title: a small mark and, when there is one, a
 *  word, which gives way when the capsule runs out of room. A `firm` token
 *  (the agent's state, the model: iOS's `layoutPriority(1)`) keeps its
 *  word and the others shorten first. */
@Composable
fun RowScope.TitleToken(text: String?, modifier: Modifier = Modifier, firm: Boolean = false, icon: @Composable () -> Unit) {
    // Too narrow for a few letters, the word goes and the mark stays: an
    // ellipsis alone after a folder read as a stray dot.
    androidx.compose.ui.layout.Layout(
        content = {
            icon()
            if (!text.isNullOrEmpty()) T(text, IosFont.caption2.medium, Theme.Text.secondary, maxLines = 1)
        },
        modifier = if (firm) modifier else modifier.weight(1f, fill = false),
    ) { measurables, c ->
        val loose = c.copy(minWidth = 0)
        val mark = measurables[0].measure(loose)
        val gap = 3.dp.roundToPx()
        // The bar asks for intrinsic widths first, with no bound.
        val bounded = c.hasBoundedWidth
        val room = if (bounded) c.maxWidth - mark.width - gap else androidx.compose.ui.unit.Constraints.Infinity
        // A short word is narrower than the floor: it goes only when it
        // doesn't fit whole.
        val word = measurables.getOrNull(1)
            ?.takeIf { !bounded || room >= minOf(24.dp.roundToPx(), it.maxIntrinsicWidth(c.maxHeight)) }
            ?.measure(loose.copy(maxWidth = room))
        val w = mark.width + (word?.let { gap + it.width } ?: 0)
        val h = maxOf(mark.height, word?.height ?: 0)
        layout(w, h) {
            mark.place(0, (h - mark.height) / 2)
            word?.place(mark.width + gap, (h - word.height) / 2)
        }
    }
}

@Composable
fun RowScope.TitleToken(text: String?, symbol: String, modifier: Modifier = Modifier) =
    TitleToken(text, modifier) { Sym(symbol, 9.dp, Theme.Text.secondary) }

/** A model's mark for a title token: Claude's for Claude models, a plain
 *  sparkle for the rest. */
@Composable
fun ModelMark(modelId: String?) {
    val id = modelId?.lowercase()
    if (id != null && ("claude" in id || "anthropic" in id)) {
        androidx.compose.foundation.Image(
            androidx.compose.ui.res.painterResource(me.yetone.alma.R.drawable.agent_claude), null,
            Modifier.size(10.dp),
            colorFilter = androidx.compose.ui.graphics.ColorFilter.tint(Theme.Text.secondary),
        )
    } else {
        Sym("sparkle", 9.dp, Theme.Text.secondary)
    }
}
