// Motion and chrome primitives, the port of Design/Motion.swift. SwiftUI
// springs are (response, dampingFraction); Compose wants stiffness, which
// for unit mass is (2π / response)².

package me.yetone.alma.design

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.AnimationSpec
import androidx.compose.animation.core.FiniteAnimationSpec
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.addOutline
import androidx.compose.ui.graphics.asAndroidPath
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.node.DrawModifierNode
import androidx.compose.ui.node.ModifierNodeElement
import androidx.compose.ui.node.invalidateDraw
import androidx.compose.ui.platform.InspectorInfo
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import dev.chrisbanes.haze.HazeState
import dev.chrisbanes.haze.HazeStyle
import dev.chrisbanes.haze.HazeTint
import dev.chrisbanes.haze.hazeEffect
import dev.chrisbanes.haze.hazeSource
import kotlinx.coroutines.launch
import kotlin.math.PI
import kotlin.math.ceil
import kotlin.math.max
import kotlin.math.min

/** SwiftUI's `.spring(response:dampingFraction:)`. */
fun <T> iosSpring(response: Double, damping: Double, visibility: T? = null): FiniteAnimationSpec<T> {
    val w = 2 * PI / response
    return if (visibility != null) spring(dampingRatio = damping.toFloat(), stiffness = (w * w).toFloat(), visibilityThreshold = visibility)
    else spring(dampingRatio = damping.toFloat(), stiffness = (w * w).toFloat())
}

object Motion {
    /**
     * A frame loop's step for ambient motion on a 120 Hz screen (a little
     * under 1/60 s, so the 2nd of two 8.3 ms vsyncs passes): 60 fps, the cap
     * iOS uses for its shimmer and orb (postmortem 371).
     */
    const val FRAME_60_NANOS: Long = 15_000_000L
    /** Crisp touch-down response. */
    fun <T> press(): FiniteAnimationSpec<T> = iosSpring(0.18, 0.92)
    /** Direct-manipulation / gesture hand-off spring. */
    fun <T> interactive(): FiniteAnimationSpec<T> = iosSpring(0.24, 0.86)
    /** Default for state changes: settles fast, no overshoot. */
    fun <T> snappy(): FiniteAnimationSpec<T> = iosSpring(0.28, 1.0)
    /** Layout/size changes that should feel weighty but still not bounce. */
    fun <T> settle(): FiniteAnimationSpec<T> = iosSpring(0.36, 1.0)
    /** Only after a flick or drag hand-off, where momentum is expected. */
    fun <T> bouncy(): FiniteAnimationSpec<T> = iosSpring(0.4, 0.8)
    /** Small stateful confirmations (copy checkmarks, icon morphs), synced with desktop mcSpringPop. */
    fun <T> pop(): FiniteAnimationSpec<T> = iosSpring(0.30, 0.86)
    fun <T> spring(response: Double, damping: Double): FiniteAnimationSpec<T> = iosSpring(response, damping)

    /** Restrained desaturated sage matching desktop msgGreen (#62846d / #8db19a). */
    fun copiedTint(dark: Boolean): Color = if (dark) Color(0xFF8DB19A) else Color(0xFF62846D)

    const val SWEEP_CASCADE_MS = 340f
    const val SWEEP_LINE_FADE_MS = 110f
    const val SWEEP_HOLD_MS = 200f
    const val SWEEP_OUT_MS = 420f
    const val SWEEP_TOTAL_MS = SWEEP_CASCADE_MS + SWEEP_HOLD_MS + SWEEP_OUT_MS
    const val SWEEP_REDUCE_TOTAL_MS = 320f
    const val SWEEP_MAX_BANDS = 48

    /** Normalized opacity [0, 1] for band [index] of [count] at [elapsedMs] after copying. */
    fun copySweepAlpha(elapsedMs: Float, index: Int, count: Int, reduce: Boolean): Float {
        if (elapsedMs < 0f || count <= 0) return 0f
        if (reduce) {
            if (elapsedMs >= SWEEP_REDUCE_TOTAL_MS) return 0f
            return 0.55f * (1f - enter.transform((elapsedMs / SWEEP_REDUCE_TOTAL_MS).coerceIn(0f, 1f)))
        }
        if (elapsedMs >= SWEEP_TOTAL_MS) return 0f
        val inWindow = SWEEP_CASCADE_MS - SWEEP_LINE_FADE_MS
        val start = if (count > 1) inWindow * index.toFloat() / (count - 1).toFloat() else 0f
        if (elapsedMs <= start) return 0f
        val fadeIn = if (elapsedMs < start + SWEEP_LINE_FADE_MS) {
            enter.transform(((elapsedMs - start) / SWEEP_LINE_FADE_MS).coerceIn(0f, 1f))
        } else 1f
        val fadeStart = SWEEP_CASCADE_MS + SWEEP_HOLD_MS
        if (elapsedMs <= fadeStart) return fadeIn
        val fadeOut = 1f - enter.transform(((elapsedMs - fadeStart) / SWEEP_OUT_MS).coerceIn(0f, 1f))
        return fadeIn * fadeOut
    }

    val snappyOffset: FiniteAnimationSpec<IntOffset> = iosSpring(0.28, 1.0, IntOffset(1, 1))
    val snappySize: FiniteAnimationSpec<IntSize> = iosSpring(0.28, 1.0, IntSize(1, 1))
    val settleSize: FiniteAnimationSpec<IntSize> = iosSpring(0.36, 1.0, IntSize(1, 1))
    /** `.easeOut(duration:)`, as the strong ease-out [enter]: Material's
     *  FastOutSlowIn starts slow (0.4, 0), and that read as lag. */
    fun <T> easeOut(ms: Int): AnimationSpec<T> = tween(ms, easing = enter)
    /** Entering, leaving, and what the user started: a strong ease-out,
     *  `.timingCurve(0.23, 1, 0.32, 1)`. */
    val enter = androidx.compose.animation.core.CubicBezierEasing(0.23f, 1f, 0.32f, 1f)
    /** Moving or morphing on screen: a strong ease-in-out,
     *  `.timingCurve(0.77, 0, 0.175, 1)`. */
    val move = androidx.compose.animation.core.CubicBezierEasing(0.77f, 0f, 0.175f, 1f)
}

/** Reduce Motion (Android's "Remove animations"), resolved once per activity. */
val LocalReduceMotion = staticCompositionLocalOf { false }

/**
 * Touch-down feedback for any tappable surface (`PressableStyle`): a small
 * scale + dim that starts the instant the finger lands. No ripple, as on iOS.
 */
fun Modifier.pressable(
    enabled: Boolean = true,
    scale: Float = 0.96f,
    dim: Float = 0.85f,
    onLongClick: (() -> Unit)? = null,
    onClick: () -> Unit,
): Modifier = composed {
    val source = remember { MutableInteractionSource() }
    val reduce = LocalReduceMotion.current
    val s = remember { Animatable(1f) }
    val a = remember { Animatable(1f) }
    val scaleNow by rememberUpdatedState(scale)
    val dimNow by rememberUpdatedState(dim)
    val reduceNow by rememberUpdatedState(reduce)
    LaunchedEffect(source) {
        val pressed = mutableSetOf<androidx.compose.foundation.interaction.PressInteraction.Press>()
        var down = false
        source.interactions.collect { i ->
            when (i) {
                is androidx.compose.foundation.interaction.PressInteraction.Press -> pressed += i
                is androidx.compose.foundation.interaction.PressInteraction.Release -> pressed -= i.press
                is androidx.compose.foundation.interaction.PressInteraction.Cancel -> pressed -= i.press
                else -> return@collect
            }
            val nextDown = pressed.isNotEmpty()
            if (nextDown == down) return@collect
            down = nextDown
            val red = reduceNow
            val spec: AnimationSpec<Float> = if (red) tween(120, easing = Motion.enter) else if (down) Motion.press() else Motion.snappy()
            val targetScale = if (down && !red) scaleNow else 1f
            val targetAlpha = if (down) dimNow else 1f
            // Always, not only when the target differs: a quick tap in a list
            // tells its press and its release together, and the press's
            // animation hasn't set its target yet when the release comes.
            launch { s.animateTo(targetScale, spec) }
            launch { a.animateTo(targetAlpha, spec) }
        }
    }
    this
        .graphicsLayer {
            val sv = s.value
            scaleX = sv
            scaleY = sv
            alpha = a.value
        }
        .then(
            if (onLongClick != null) Modifier.combinedClickable(source, null, enabled, onLongClick = onLongClick, onClick = onClick)
            else Modifier.clickable(source, null, enabled, onClick = onClick)
        )
}

/** For rows and cells: no scale, just a quiet dim (`.pressableRow`). */
fun Modifier.pressableRow(enabled: Boolean = true, onLongClick: (() -> Unit)? = null, onClick: () -> Unit) =
    pressable(enabled, 1f, 0.7f, onLongClick, onClick)

/**
 * A soft, jelly-like press for cards: squashes a little wider than tall on
 * touch-down, anchored at the bottom, and wobbles back on release.
 */
fun Modifier.jelly(enabled: Boolean = true, onLongClick: (() -> Unit)? = null, onClick: () -> Unit): Modifier = composed {
    val source = remember { MutableInteractionSource() }
    val plain = plainEffects
    val plainNow by rememberUpdatedState(plain)
    val sx = remember { Animatable(1f) }
    val sy = remember { Animatable(1f) }
    LaunchedEffect(source) {
        val pressed = mutableSetOf<androidx.compose.foundation.interaction.PressInteraction.Press>()
        var down = false
        source.interactions.collect { i ->
            when (i) {
                is androidx.compose.foundation.interaction.PressInteraction.Press -> pressed += i
                is androidx.compose.foundation.interaction.PressInteraction.Release -> pressed -= i.press
                is androidx.compose.foundation.interaction.PressInteraction.Cancel -> pressed -= i.press
                else -> return@collect
            }
            val nextDown = pressed.isNotEmpty() && !plainNow // Visual effects off: no wobble
            if (nextDown == down) return@collect
            down = nextDown
            val spec: AnimationSpec<Float> = if (down) iosSpring(0.18, 0.7) else iosSpring(0.45, 0.45)
            launch { sx.animateTo(if (down) 0.97f else 1f, spec) }
            launch { sy.animateTo(if (down) 0.93f else 1f, spec) }
        }
    }
    this
        .graphicsLayer { scaleX = sx.value; scaleY = sy.value; transformOrigin = TransformOrigin(0.5f, 1f) }
        .then(
            if (onLongClick != null) Modifier.combinedClickable(source, null, enabled, onLongClick = onLongClick, onClick = onClick)
            else Modifier.clickable(source, null, enabled, onClick = onClick)
        )
}

/** The page's blur source. Screens mark their scrolling content with `glassSource()`. */
val LocalHaze = staticCompositionLocalOf<HazeState?> { null }

@Composable
fun ProvideGlass(content: @Composable () -> Unit) {
    val state = remember { HazeState() }
    CompositionLocalProvider(LocalHaze provides state, content = content)
}

/**
 * Whether [this] page has anything registered to blur. Haze draws nothing
 * at all for a state with no source, not even its tint or background, so
 * glass over it was clear and the rows under it read through the field (a
 * chat holding a widget keeps its list out of the blur, see ChatView).
 * Read in composition: it follows sources as they come and go.
 */
val HazeState.hasSource: Boolean get() = areas.isNotEmpty()

/** Content that floating chrome may blur. */
fun Modifier.glassSource(): Modifier = composed {
    val s = LocalHaze.current
    if (s == null) this else this.hazeSource(s)
}

/**
 * Floating chrome that content scrolls under (`floatingChrome`): a frosted
 * pane in `shape`, iOS 26's regular glass tint, or a solid tint when given.
 * On Android before 12 (no RenderEffect) Haze falls back to a scrim.
 */
/**
 * Dark glass inside a sheet, where there is nothing to blur. Measured on
 * iOS 26: at the large detent it lifts the sheet's colour, (33,37,43) to
 * (37,42,50) and (40,44,52) to (42,47,57), with a full 1pt rim; at the floating
 * medium detent it is a flat (31,33,37) with no rim.
 */
data class SheetGlass(
    val medium: Boolean,
    val background: Color,
    /** Flat (31,33,37), no rim: the medium detent, and a bar over content
     *  that does not scroll (the desktop sheet, measured (30,32,38)). */
    val flat: Boolean = medium,
    /** Light, medium detent: the flat glass chrome. (238,240,242) over a
     *  grouped sheet; (231,231,231) over a floating [.medium, .large] card. */
    val lightChrome: Color = Color(0xFFF1F1F4), // --pill
    /** Large detent over a page with nothing scrolling under the bar (the
     *  file error page): iOS draws plain content glass there, measured
     *  (30,33,38) over (39,43,51) with a full 1pt (59,66,77) rim. */
    val still: Boolean = false,
)
val LocalSheetGlass = androidx.compose.runtime.compositionLocalOf<SheetGlass?> { null }

/**
 * Set inside a navigation bar's item slots. iOS 26 draws toolbar items
 * with the bar's glass, which over the #282C34 page reads (42,47,57); a
 * `.glassEffect` placed in content reads darker, (30,33,38) (measured on
 * the composer, its buttons and the agents chips).
 */
val LocalToolbarGlass = androidx.compose.runtime.compositionLocalOf { false }

fun Modifier.floatingChrome(shape: Shape, tint: Color? = null): Modifier = composed {
    val dark = LocalDark.current
    val state = LocalHaze.current
    // Light, at the floating medium detent: a flat grey glass, (238,240,242)
    // over the (248,250,252) sheet. At the large detent it stays white.
    val lightSheet = if (!dark && tint == null && state == null) LocalSheetGlass.current else null
    if (lightSheet != null && lightSheet.medium) return@composed this.clip(shape).background(lightSheet.lightChrome)
    val sheet = if (dark && tint == null && state == null) LocalSheetGlass.current else null
    if (sheet != null && sheet.still && !sheet.flat) {
        return@composed this.clip(shape).background(Color(0xFF232327)).border(1.dp, Color(0xFF333339), shape) // --card, --line
    }
    if (sheet != null) {
        val fill = if (sheet.flat) Color(0xFF232327) else androidx.compose.ui.graphics.lerp(sheet.background, Color(0xFF36363D), 0.28f)
        return@composed this.clip(shape).background(fill).then(
            // A full 1pt rim: measured on the Settings sheet's Done, peaking
            // (69,81,100) top, (65,78,94) bottom, (64,75,93) at the sides.
            if (!sheet.flat) Modifier.border(1.dp, Color(0xFF333339), shape)
            else Modifier,
        )
    }
    // Measured on the iOS 26 simulator: light glass over a white page is pure
    // white, lifted by a wide, low shadow (below).
    // Dark: over the #282C34 page it reads (42,47,57) with a 1pt bluish rim.
    // In content: base * 0.62 + page * 0.38 = (30,33,38) over (40,44,52).
    val toolbar = LocalToolbarGlass.current
    // A page whose content scrolls under this glass but stays out of the
    // blur: the glass covers it outright. So does visual effects off: the
    // blur was redrawn each time what is under it moved (a streaming reply).
    val unsourced = state != null && (!state.hasSource || plainEffects)
    // Toolbar glass is denser: over chat text iOS lifts only ~3 levels
    // (45,50,60), where a 0.62 tint let the blurred text through (53,59,69).
    // Light content glass (the agents chips) reads 253 on iOS, toolbar glass 255.
    // Magpie: --popover / --card-2 in dark, neutral greys (no blue cast).
    val base = if (!dark) (if (toolbar) Color.White else Color(0xFFFCFCFC)) else if (toolbar) Color(0xFF26262B) else Color(0xFF1F1F23)
    // The lift, fitted on the light Recents toolbar and the Agents back
    // button (iOS 26), then swept against their edge profiles: ~9.5% black,
    // blur radius 37dp (Skia sigma = 0.577 * radius, ~21pt), dropped 12dp.
    // Magpie's light look casts no shadow: a hairline in --line (below) parts it.
    val clipped = this.clip(shape)
    // No blur source: the colour the blurred page would have given.
    val plain = tint ?: if (!dark) base.copy(alpha = if (unsourced) 1f else 0.94f)
        else if (base == Color(0xFF1F1F23)) Color(0xFF1F1F23) else Color(0xFF26262B)
    when {
        tint != null && tint.alpha >= 0.99f -> clipped.background(tint)
        // The plain fill goes under the blur too: where Haze draws nothing
        // (the agents list in a foldable's left panel, keyboard up) the
        // glass was clear and the rows read straight through the search
        // field (X: @Orz_C). Where it does draw, its opaque backdrop hides it.
        state != null && !unsourced -> {
            val bg = if (dark) Theme.Surface.background else base
            val style = remember(bg, tint, base, dark, toolbar) {
                HazeStyle(
                    // Where nothing was drawn behind (a chip inside the scrolling
                    // source itself), blend over the page, not the bare tint:
                    // the agents chips came out (24,26,29) against iOS (30,33,38).
                    backgroundColor = bg,
                    // Light toolbar glass sits over the bar's scroll-edge wash on iOS, so
                    // it reads pure white (255) with a bubble or text scrolled under;
                    // Haze samples the content beneath that wash, so it must hide it.
                    tints = listOf(HazeTint(tint ?: base.copy(alpha = if (dark) (if (toolbar) 0.82f else 0.62f) else if (toolbar) 0.95f else 0.55f))),
                    // Light glass on iOS 26 barely blurs: text scrolled under the
                    // working bar still reads, its strokes at ~219 over a ~250 pane.
                    blurRadius = if (dark) 22.dp else 3.dp,
                    noiseFactor = 0f,
                )
            }
            // A wide blur is sampled at half size (a 3pt one would come out blocky).
            clipped.background(plain).hazeEffect(state, style) { if (dark) inputScale = WideBlurInput }
        }
        else -> clipped.background(plain)
    }.then(
        // The rim: toolbar glass's reads (63,72,93) across its middle; content
        // glass (chips, cards) a dimmer, greyer (50,56,65).
        // A mid-tone tint (the accent send button) has a bright 1pt rim on
        // iOS 26, the tint pushed toward cyan: dark (96,174,239) rims
        // (79,211,246), light (114,152,159) rims (152,199,203).
        if (tint != null && tint.alpha >= 0.99f && tint.luminance() >= 0.05f) Modifier.border(
            1.dp,
            androidx.compose.ui.graphics.lerp(tint, if (dark) Color(0xFF3CFFFF) else Color(0xFFC8FFFF), 0.45f),
            shape,
        )
        else if (dark) Modifier.border(
            1.dp,
            if (toolbar) DarkToolbarRim else DarkContentRim,
            shape,
        )
        // A near-black tinted glass lifts by ~10% white (measured: the
        // #1A1A1A-tinted space chip reads #303030 on iOS 26); a mid-tone
        // tint shows as itself (the accent send button reads the accent).
        else if (tint != null && tint.alpha >= 0.99f) {
            if (tint.luminance() < 0.05f) Modifier.background(Color.White.copy(alpha = 0.1f), shape) else Modifier
        } else Modifier.background(Color.White.copy(alpha = 0.25f), shape).border(hairlineWidth, Theme.P.border.light, shape),
    )
}

/**
 * [floatingChrome]'s glass as something to draw, for a bubble on its way
 * whose size changes with each frame (agents/BubbleHandover.kt): what the
 * glass comes out as over the page, without the blur.
 */
class GlassPaint(private val fill: Color, private val sheen: Color, private val rim: Brush, private val rimWidth: Float) {
    /** At the drawing's origin, [size] large, [alpha] of it there. */
    fun DrawScope.draw(size: Size, radius: CornerRadius, alpha: Float) {
        if (alpha <= 0f) return
        drawRoundRect(fill, size = size, cornerRadius = radius, alpha = fill.alpha * alpha)
        if (sheen.alpha > 0f) drawRoundRect(sheen, size = size, cornerRadius = radius, alpha = sheen.alpha * alpha)
        // Inside its edge, as a border is drawn.
        val half = rimWidth / 2
        drawRoundRect(
            rim, topLeft = Offset(half, half), size = Size(size.width - rimWidth, size.height - rimWidth),
            cornerRadius = CornerRadius(radius.x - half, radius.y - half), alpha = alpha, style = Stroke(rimWidth),
        )
    }
}

@Composable
fun glassPaint(): GlassPaint {
    val dark = LocalDark.current
    val state = LocalHaze.current
    val blurred = state != null && state.hasSource && !plainEffects
    val page = Theme.Surface.background
    val edge = Theme.P.border.light
    val density = LocalDensity.current
    return remember(dark, blurred, page, edge, density) {
        if (dark) {
            val base = Color(0xFF1F1F23)
            GlassPaint(
                if (blurred) androidx.compose.ui.graphics.lerp(page, base, 0.62f) else base,
                Color.Transparent, DarkContentRim, with(density) { 1.dp.toPx() },
            )
        } else {
            val base = Color(0xFFFCFCFC)
            GlassPaint(
                if (blurred) androidx.compose.ui.graphics.lerp(page, base, 0.55f) else base,
                Color.White.copy(alpha = 0.25f), SolidColor(edge), 1f,
            )
        }
    }
}

private val DarkToolbarRim = Brush.verticalGradient(listOf(Color(0xFF3A3A41), Color(0xFF333339)))
private val DarkContentRim = Brush.verticalGradient(listOf(Color(0xFF333339), Color(0xFF2C2C32)))
/**
 * A blur 16dp or wider reads the same from content sampled at half size, and
 * costs a quarter of the pixels on every frame the page scrolls under it.
 */
internal val WideBlurInput = dev.chrisbanes.haze.HazeInputScale.Fixed(0.5f)

private val BackdropGlassStyle = HazeStyle(
    backgroundColor = Color.Black,
    // The lightbox's chrome over its black ground: iOS reads (19,19,19).
    tints = listOf(HazeTint(Color.White.copy(alpha = 0.075f))),
    blurRadius = 16.dp,
    noiseFactor = 0f,
)

/**
 * Glass over arbitrary content (the image viewer's buttons): like iOS 26's
 * glass it takes its colour from what is behind it, so over a bright image it
 * reads near-white (measured (253,251,251) over a white screenshot) and over
 * the black backdrop it stays dark.
 */
fun Modifier.backdropGlass(shape: Shape, state: HazeState): Modifier =
    this.softShadow(shape, 0.04f).clip(shape).hazeEffect(state, BackdropGlassStyle) { inputScale = WideBlurInput }

/**
 * Outer shadow around [shape] pre-rendered once per (size, shape, color, radius, dy)
 * into an offscreen bitmap and clipped strictly outside [shape] (PM-313).
 */
internal fun Modifier.cachedOuterShadow(shape: Shape, color: Color, radius: Dp, dy: Dp): Modifier =
    if (color.alpha <= 0f) this else this then CachedOuterShadowElement(shape, color, radius, dy)

private data class CachedOuterShadowElement(
    val shape: Shape,
    val color: Color,
    val radius: Dp,
    val dy: Dp,
) : ModifierNodeElement<CachedOuterShadowNode>() {
    override fun create(): CachedOuterShadowNode = CachedOuterShadowNode(shape, color, radius, dy)
    override fun update(node: CachedOuterShadowNode) {
        node.update(shape, color, radius, dy)
    }
    override fun InspectorInfo.inspectableProperties() {
        name = "cachedOuterShadow"
        properties["shape"] = shape
        properties["color"] = color
        properties["radius"] = radius
        properties["dy"] = dy
    }
}

private class CachedOuterShadowNode(
    private var shape: Shape,
    private var color: Color,
    private var radius: Dp,
    private var dy: Dp,
) : Modifier.Node(), DrawModifierNode {
    private var cached: ShadowPicture? = null
    private var cachedLayoutDirection: LayoutDirection? = null
    private var cachedDensity: Float = Float.NaN
    private var dirty: Boolean = true

    /** The shape changed (not the shadow's own look): the geometry may be animating. */
    private var shapeMoved = false
    /** When the size or shape last changed, and the size it changed to. */
    private var movedAt = 0L
    private var seenSize: Size = Size.Unspecified
    private var settleJob: kotlinx.coroutines.Job? = null

    fun update(shape: Shape, color: Color, radius: Dp, dy: Dp) {
        if (this.color != color || this.radius != radius || this.dy != dy) {
            dirty = true
        } else if (this.shape != shape) {
            shapeMoved = true
            movedAt = System.nanoTime()
        } else {
            return
        }
        this.shape = shape
        this.color = color
        this.radius = radius
        this.dy = dy
        invalidateDraw()
    }

    override fun onDetach() {
        settleJob?.cancel()
        settleJob = null
        cached = null
        dirty = true
    }

    override fun androidx.compose.ui.graphics.drawscope.ContentDrawScope.draw() {
        val w = size.width
        val h = size.height
        if (w > 0f && h > 0f && color.alpha > 0f) {
            val now = System.nanoTime()
            if (size != seenSize) {
                seenSize = size
                movedAt = now
            }
            val was = cached
            val same = was != null && !dirty && cachedLayoutDirection == layoutDirection && cachedDensity == density
            val moved = was?.size != size || shapeMoved
            if (same && moved && now - movedAt < SETTLE_NANOS) {
                // The size or shape is animating (a composer growing, a card
                // opening): blurring a new bitmap on the CPU every frame of it
                // dropped frames. The last shadow is stretched over the new
                // bounds, its corners kept, and drawn again once it settles.
                was!!.drawStretched(this, size)
                if (settleJob?.isActive != true) {
                    settleJob = coroutineScope.launch {
                        while (System.nanoTime() - movedAt < SETTLE_NANOS) kotlinx.coroutines.delay(SETTLE_NANOS / 1_000_000 + 8)
                        invalidateDraw()
                    }
                }
            } else {
                if (!same || moved) {
                    cached = shadowPicture(shape, color, radius, dy, size)
                    cachedLayoutDirection = layoutDirection
                    cachedDensity = density
                    dirty = false
                    shapeMoved = false
                }
                cached?.draw(this)
            }
        }
        drawContent()
    }

    private companion object {
        /** A size or shape that holds this long has settled. */
        const val SETTLE_NANOS = 90_000_000L
    }
}

/** An outer shadow drawn once into a bitmap, and where that bitmap goes. */
internal class ShadowPicture(
    private val image: ImageBitmap,
    val size: Size,
    private val padX: Int,
    private val padTop: Int,
    private val padBottom: Int,
    private val scale: Float,
) {
    /** Over the bounds it was made for. */
    fun draw(scope: DrawScope) = scope.drawImage(
        image = image,
        dstOffset = IntOffset(-padX, -padTop),
        dstSize = IntSize(ceil(size.width).toInt() + padX * 2, ceil(size.height).toInt() + padTop + padBottom),
        filterQuality = FilterQuality.Low,
    )

    /** Over other bounds than it was made for: corners as drawn, edges and middle stretched. */
    fun drawStretched(scope: DrawScope, over: Size) = with(scope) {
        val cw = this@ShadowPicture.size.width
        val ch = this@ShadowPicture.size.height
        val nw = ceil(over.width).toInt()
        val nh = ceil(over.height).toInt()
        val corner = (minOf(cw, ch, over.width, over.height) / 2f).toInt()
        val dstW = nw + padX * 2
        val dstH = nh + padTop + padBottom
        val srcW = image.width
        val srcH = image.height
        val sc = scale
        // Column and row edges, in the bitmap and on screen.
        val sx = intArrayOf(0, ((padX + corner) * sc).toInt(), srcW - ((padX + corner) * sc).toInt(), srcW)
        val sy = intArrayOf(0, ((padTop + corner) * sc).toInt(), srcH - ((padBottom + corner) * sc).toInt(), srcH)
        val dx = intArrayOf(0, padX + corner, dstW - padX - corner, dstW)
        val dy = intArrayOf(0, padTop + corner, dstH - padBottom - corner, dstH)
        for (r in 0..2) for (c in 0..2) {
            val sw = sx[c + 1] - sx[c]
            val sh = sy[r + 1] - sy[r]
            val dw = dx[c + 1] - dx[c]
            val dh = dy[r + 1] - dy[r]
            if (sw <= 0 || sh <= 0 || dw <= 0 || dh <= 0) continue
            drawImage(
                image = image,
                srcOffset = IntOffset(sx[c], sy[r]),
                srcSize = IntSize(sw, sh),
                dstOffset = IntOffset(dx[c] - padX, dy[r] - padTop),
                dstSize = IntSize(dw, dh),
                filterQuality = FilterQuality.Low,
            )
        }
    }
}

/**
 * The shadow around [shape] at [size], outside it only. One picture made for a
 * small shape can stand for every larger one through [ShadowPicture.drawStretched].
 */
internal fun DrawScope.shadowPicture(shape: Shape, color: Color, radius: Dp, dy: Dp, size: Size): ShadowPicture {
    val w = size.width
    val h = size.height
    val radiusPx = radius.toPx().coerceAtLeast(0.5f)
    val dyPx = dy.toPx()
    val padX = ceil(radiusPx * 2f + 2f).toInt().coerceAtLeast(2)
    val padTop = ceil(radiusPx * 2f + max(0f, -dyPx) + 2f).toInt().coerceAtLeast(2)
    val padBottom = ceil(radiusPx * 2f + max(0f, dyPx) + 2f).toInt().coerceAtLeast(2)
    val fullW = ceil(w).toInt() + padX * 2
    val fullH = ceil(h).toInt() + padTop + padBottom
    val baseScale = if (radiusPx >= 24f) 0.5f else 1f
    val maxDim = max(fullW, fullH)
    val scale = if (maxDim * baseScale > 2048f) 2048f / maxDim else baseScale
    val bmpW = max(1, ceil(fullW * scale).toInt())
    val bmpH = max(1, ceil(fullH * scale).toInt())
    val scaleX = bmpW.toFloat() / fullW.toFloat()
    val scaleY = bmpH.toFloat() / fullH.toFloat()

    val outline = shape.createOutline(size, layoutDirection, this)
    val composePath = androidx.compose.ui.graphics.Path().apply { addOutline(outline) }
    val androidPath = android.graphics.Path(composePath.asAndroidPath())
    val matrix = android.graphics.Matrix().apply {
        postTranslate(padX.toFloat(), padTop.toFloat())
        postScale(scaleX, scaleY)
    }
    androidPath.transform(matrix)

    val bitmap = android.graphics.Bitmap.createBitmap(bmpW, bmpH, android.graphics.Bitmap.Config.ARGB_8888)
    val canvas = android.graphics.Canvas(bitmap)
    val scaledRadius = (radiusPx * ((scaleX + scaleY) * 0.5f)).coerceAtLeast(0.5f)
    val shadowArgb = color.toArgb()
    val shadowPaint = android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG).apply {
        this.color = shadowArgb
        maskFilter = android.graphics.BlurMaskFilter(scaledRadius, android.graphics.BlurMaskFilter.Blur.NORMAL)
    }
    canvas.save()
    canvas.translate(0f, dyPx * scaleY)
    canvas.drawPath(androidPath, shadowPaint)
    canvas.restore()

    // Strictly outside the shape: under translucent glass the shadow would
    // grey the fill (PM-313).
    val clearPaint = android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG).apply {
        xfermode = android.graphics.PorterDuffXfermode(android.graphics.PorterDuff.Mode.CLEAR)
    }
    canvas.drawPath(androidPath, clearPaint)

    return ShadowPicture(bitmap.asImageBitmap(), size, padX, padTop, padBottom, scale)
}

/** A blurred, slightly lowered shadow the shape of `shape` (iOS glass lift). */
fun Modifier.softShadow(shape: Shape, alpha: Float, radius: androidx.compose.ui.unit.Dp = 12.dp, dy: androidx.compose.ui.unit.Dp = 2.dp): Modifier =
    if (alpha <= 0f) this else cachedOuterShadow(shape, Color(0f, 0f, 0f, alpha.coerceIn(0f, 1f)), radius, dy)

/**
 * The press look of every `clickable` that names no indication of its own:
 * the tapped thing dims, as a UIButton does, instead of Material's grey
 * ripple spreading over the whole hit area (the tap flash). Down is
 * immediate; up eases back. Provided at the root over MaterialTheme's ripple.
 */
object IosIndication : androidx.compose.foundation.IndicationNodeFactory {
    private const val DIM = 0.6f

    override fun create(interactionSource: androidx.compose.foundation.interaction.InteractionSource): androidx.compose.ui.node.DelegatableNode =
        Node(interactionSource)

    override fun equals(other: Any?) = other === this
    override fun hashCode() = 0x105

    private class Node(private val source: androidx.compose.foundation.interaction.InteractionSource) :
        Modifier.Node(), androidx.compose.ui.node.DrawModifierNode {
        private val alpha = androidx.compose.animation.core.Animatable(1f)
        private val paint = androidx.compose.ui.graphics.Paint()

        override fun onAttach() {
            coroutineScope.launch {
                val pressed = mutableSetOf<androidx.compose.foundation.interaction.PressInteraction.Press>()
                source.interactions.collect { i ->
                    when (i) {
                        is androidx.compose.foundation.interaction.PressInteraction.Press -> pressed += i
                        is androidx.compose.foundation.interaction.PressInteraction.Release -> pressed -= i.press
                        is androidx.compose.foundation.interaction.PressInteraction.Cancel -> pressed -= i.press
                        else -> return@collect
                    }
                    val down = pressed.isNotEmpty()
                    launch {
                        if (down) alpha.snapTo(DIM).also { invalidateDraw() }
                        else alpha.animateTo(1f, tween(200, easing = Motion.enter)) { invalidateDraw() }
                    }
                }
            }
        }

        override fun androidx.compose.ui.graphics.drawscope.ContentDrawScope.draw() {
            val a = alpha.value
            if (a >= 1f) { drawContent(); return }
            paint.alpha = a
            drawContext.canvas.saveLayer(androidx.compose.ui.geometry.Rect(androidx.compose.ui.geometry.Offset.Zero, size), paint)
            drawContent()
            drawContext.canvas.restore()
        }
    }
}

/**
 * Flat monochrome top-to-bottom line cascade painted over a copied code block.
 * Runs strictly once per positive increment of [triggerSeq] (zero idle work).
 */
fun Modifier.copySweep(
    triggerSeq: Int,
    dark: Boolean,
    padY: Dp = 10.dp,
    linePitch: Dp = 20.dp,
): Modifier = composed {
    val reduce = LocalReduceMotion.current || plainEffects
    val elapsed = remember { Animatable(-1f) }
    val totalMs = if (reduce) Motion.SWEEP_REDUCE_TOTAL_MS else Motion.SWEEP_TOTAL_MS
    LaunchedEffect(triggerSeq, reduce) {
        if (triggerSeq <= 0) return@LaunchedEffect
        elapsed.snapTo(0f)
        elapsed.animateTo(totalMs, tween(totalMs.toInt(), easing = LinearEasing))
        elapsed.snapTo(-1f)
    }
    drawWithContent {
        drawContent()
        val ms = elapsed.value
        if (ms < 0f || ms >= totalMs || size.width <= 0f || size.height <= 0f) return@drawWithContent
        val tint = if (dark) Color.White else Color.Black
        val peak = if (dark) 0.125f else 0.105f
        if (reduce) {
            val a = Motion.copySweepAlpha(ms, 0, 1, reduce = true)
            if (a > 0.004f) drawRect(tint.copy(alpha = peak * a))
            return@drawWithContent
        }
        val padYPx = padY.toPx()
        val hasInset = size.height - 2f * padYPx >= 12.dp.toPx()
        val usableH = if (hasInset) size.height - 2f * padYPx else size.height
        val top = if (hasInset) padYPx else 0f
        val pitchPx = max(linePitch.toPx(), 16.dp.toPx())
        val count = min(Motion.SWEEP_MAX_BANDS, max(1, ceil(usableH / pitchPx).toInt()))
        val bandH = usableH / count.toFloat()
        val padXPx = min(8.dp.toPx(), size.width * 0.04f)
        val w = size.width - 2f * padXPx
        val gap = if (bandH > 6.dp.toPx()) 1.dp.toPx() else 0f
        val radius = CornerRadius(4.dp.toPx(), 4.dp.toPx())
        for (i in 0 until count) {
            val a = Motion.copySweepAlpha(ms, i, count, reduce = false)
            if (a <= 0.004f) continue
            val y = top + i * bandH
            val h = min(bandH - gap, top + usableH - y)
            if (h <= 0f) continue
            drawRoundRect(
                color = tint.copy(alpha = peak * a),
                topLeft = Offset(padXPx, y),
                size = Size(w, h),
                cornerRadius = radius,
            )
        }
    }
}
