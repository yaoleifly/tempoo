// iOS system components, drawn in Compose so ported screens look the way
// SwiftUI renders them on iOS 26: the activity spinner, alerts, the inline
// navigation bar, inset-grouped lists, menus, sheets, toggles and the
// ContentUnavailableView. Every leaf screen builds on these.

package me.yetone.alma.design

import androidx.compose.runtime.DisposableEffect
import androidx.compose.ui.unit.round
import androidx.compose.runtime.getValue
import androidx.compose.ui.composed
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalWindowInfo
import dev.chrisbanes.haze.hazeEffect
import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.togetherWith
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.core.animateFloat
import androidx.compose.ui.graphics.drawscope.Stroke
import kotlin.math.roundToInt
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.RectangleShape
import androidx.compose.ui.graphics.addOutline
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.layout.onPlaced
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.offset
import androidx.compose.material3.SheetValue
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.foundation.layout.statusBars
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupProperties
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.sin
import me.yetone.alma.support.sharedStateListOf

// MARK: - Text helpers

/** `Text` with an iOS text style and colour, in the UI language (`L10n`). */
@Composable
fun T(
    text: String,
    style: TextStyle = IosFont.body,
    color: Color = Color.Unspecified,
    modifier: Modifier = Modifier,
    maxLines: Int = Int.MAX_VALUE,
    align: TextAlign? = null,
    overflow: TextOverflow = TextOverflow.Ellipsis,
) {
    // Android grows a line to fit a fallback font's extents (CJK runs come
    // out ~3.7dp taller than the fixed lineHeight); SwiftUI keeps SF's line
    // height for every script, so one-line labels are clamped to it, centred.
    val lh = style.lineHeight
    val m = if (maxLines == 1 && lh.isSp) {
        val dp = with(androidx.compose.ui.platform.LocalDensity.current) { lh.toDp() }
        modifier.heightIn(max = dp).wrapContentHeight(Alignment.CenterVertically, unbounded = true)
    } else modifier
    Text(
        me.yetone.alma.support.L10n.tr(text), m, color = if (color == Color.Unspecified) LocalContentColor.current else color,
        style = style, maxLines = maxLines, overflow = overflow, textAlign = align,
    )
}

// MARK: - ProgressView

/** UIActivityIndicatorView: eight rounded spokes with a fading tail, turning. */
@Composable
fun Spinner(size: Dp = 20.dp, color: Color = Sys.secondaryLabel, modifier: Modifier = Modifier) {
    // The spokes turn smoothly, a turn in 0.9 s: stepping them one by one
    // (ten jumps a second) read as a stutter on Android's high-refresh
    // screens (Discord: tangcuyu). Only the layer turns; nothing redraws.
    val at = rememberAmbient(Ambient.Move)
    Canvas(modifier.size(size).graphicsLayer { rotationZ = 360f * ambientLoop(at.longValue, 900) }) {
        val r = this.size.minDimension / 2
        val w = r * 0.25f
        for (i in 0 until 8) {
            val a = (i * 45 - 90) * PI / 180
            val age = (7 - i)
            val alpha = 1f - age * 0.11f
            val inner = r * 0.46f
            val outer = r - w / 2
            drawLine(
                color.copy(alpha = color.alpha * alpha.coerceIn(0.2f, 1f)),
                center + androidx.compose.ui.geometry.Offset((cos(a) * inner).toFloat(), (sin(a) * inner).toFloat()),
                center + androidx.compose.ui.geometry.Offset((cos(a) * outer).toFloat(), (sin(a) * outer).toFloat()),
                strokeWidth = w, cap = StrokeCap.Round,
            )
        }
    }
}

/** `ProgressView().controlSize(.mini)` and `.small`/regular/`.large`. */
object SpinnerSize { val mini = 12.dp; val small = 16.dp; val regular = 20.dp; val large = 34.dp }

// MARK: - Alert

class AlertButton(
    val title: String,
    val role: Role = Role.Default,
    val action: () -> Unit = {},
) {
    enum class Role { Default, Cancel, Destructive }
}

/**
 * `.alert(title, isPresented:) { buttons } message: {}` in iOS 26's look:
 * a rounded glass card over a light (20%) dim, title and gray message set
 * left, capsule buttons side by side when two fit, stacked otherwise; Cancel
 * takes the tint. An optional text field sits above.
 */
@Composable
fun IosAlert(
    title: String,
    message: String? = null,
    buttons: List<AlertButton>,
    onDismiss: () -> Unit,
    field: AlertField? = null,
) {
    // Its field needs the keyboard, and in the page's window that would lift the page too.
    AskOver(0.2f, onDismiss, window = field != null) {
        val arriving = rememberArriving()
        AnimatedVisibility(
            arriving,
            enter = fadeIn(tween(160, easing = Motion.enter)) + scaleIn(iosSpring(0.3, 0.75), initialScale = 1.12f),
            exit = fadeOut(tween(120, easing = Motion.enter)) + scaleOut(tween(120, easing = Motion.enter), targetScale = 0.95f),
        ) {
            val dark = LocalDark.current
            Column(
                Modifier
                    .padding(horizontal = 44.dp)
                    .widthIn(max = 320.dp)
                    .fillMaxWidth()
                    .lift(30.dp, RoundedCornerShape(34.dp), ambientColor = Color.Black.copy(alpha = 0.2f))
                    .clip(RoundedCornerShape(34.dp))
                    .background(Theme.Palette.popover)
                    // A tap on the words is not one beside the card.
                    .pointerInput(Unit) { detectTapGestures {} }
                    .padding(start = 16.dp, end = 16.dp, top = 20.dp, bottom = 16.dp),
            ) {
                Column(Modifier.fillMaxWidth().padding(horizontal = 14.dp)) {
                    T(title, IosFont.headline, Sys.label)
                    if (!message.isNullOrEmpty()) {
                        Spacer(Modifier.height(6.dp))
                        T(message, IosFont.subheadline, Sys.secondaryLabel)
                    }
                }
                if (field != null) {
                    Spacer(Modifier.height(14.dp))
                    AlertTextField(field)
                }
                Spacer(Modifier.height(18.dp))
                val side = buttons.size == 2 && buttons.all { it.title.length <= 12 }
                val ordered = if (side) buttons.sortedBy { if (it.role == AlertButton.Role.Cancel) 0 else 1 } else
                    buttons.sortedBy { if (it.role == AlertButton.Role.Cancel) 1 else 0 }
                val primaryIndex = ordered.indexOfLast { it.role == AlertButton.Role.Default }
                if (side) {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        ordered.forEachIndexed { i, b -> AlertCapsule(b, i == primaryIndex && ordered.size > 1, onDismiss, Modifier.weight(1f)) }
                    }
                } else {
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        ordered.forEachIndexed { i, b -> AlertCapsule(b, i == primaryIndex && ordered.size > 1, onDismiss, Modifier.fillMaxWidth()) }
                    }
                }
            }
        }
    }
}

/**
 * `.confirmationDialog(title, titleVisibility: .visible) { buttons } message: {}`
 * as iOS 26 shows it for a dialog on a whole page: a narrow glass card that
 * drops in near the top, title and gray message set left, then full-width
 * capsule buttons. No Cancel button and no dim: tapping outside cancels.
 * It is a popover, so a tail points down out of the card's bottom centre at
 * the page it was raised from, and a hairline rims the dark glass.
 */
@Composable
fun IosConfirmationDialog(
    title: String,
    message: String? = null,
    buttons: List<AlertButton>,
    onDismiss: () -> Unit,
) {
    AskOver(0f, onDismiss) {
        val arriving = rememberArriving()
        Box(Modifier.fillMaxSize().clickable(remember { MutableInteractionSource() }, null) { onDismiss() }, contentAlignment = Alignment.TopCenter) {
            AnimatedVisibility(
                arriving,
                enter = fadeIn(tween(160, easing = Motion.enter)) + scaleIn(iosSpring(0.32, 0.8), initialScale = 0.9f, transformOrigin = TransformOrigin(0.5f, 0f)),
                exit = fadeOut(tween(120, easing = Motion.enter)) + scaleOut(tween(120, easing = Motion.enter), targetScale = 0.9f, transformOrigin = TransformOrigin(0.5f, 0f)),
            ) {
                val dark = LocalDark.current
                val actions = buttons.filter { it.role != AlertButton.Role.Cancel }
                val shape = PopoverTailShape
                // A popover fits its content: 240 wide, wider when a button's
                // title would not fit ("Tomorrow Morning · 9:00 AM").
                val measurer = androidx.compose.ui.text.rememberTextMeasurer()
                val density = androidx.compose.ui.platform.LocalDensity.current
                val screen = androidx.compose.ui.platform.LocalConfiguration.current.screenWidthDp.dp
                val label = IosFont.body.copy(fontWeight = FontWeight.Medium)
                val widest = actions.maxOfOrNull { b ->
                    with(density) { measurer.measure(me.yetone.alma.support.L10n.tr(b.title), label, maxLines = 1).size.width.toDp() }
                } ?: 0.dp
                val cardWidth = (widest + 72.dp).coerceIn(240.dp, maxOf(240.dp, screen - 32.dp))
                Column(
                    Modifier
                        .statusBarsPadding()
                        .padding(top = 10.dp)
                        .width(cardWidth)
                        .lift(30.dp, shape, ambientColor = Color.Black.copy(alpha = 0.2f), edge = false)
                        .clip(shape)
                        .background(Theme.Palette.popover)
                        .border(hairlineWidth, Theme.Palette.border, shape)
                        .clickable(remember { MutableInteractionSource() }, null) {}
                        .padding(start = 16.dp, end = 16.dp, top = 24.dp, bottom = 16.dp + PopoverTail),
                ) {
                    // An empty title with no message is `titleVisibility: .hidden`
                    // (the default): the card holds only its buttons.
                    if (title.isNotEmpty() || !message.isNullOrEmpty()) {
                        Column(Modifier.fillMaxWidth().padding(horizontal = 14.dp)) {
                            if (title.isNotEmpty()) T(title, IosFont.headline, Sys.label)
                            if (!message.isNullOrEmpty()) {
                                if (title.isNotEmpty()) Spacer(Modifier.height(8.dp))
                                // Glass lifts the gray: measured 163 on the dark card, not 132.
                                T(message, IosFont.subheadline, if (dark) Color(0xFFA3A4A4) else Sys.secondaryLabel)
                            }
                        }
                        Spacer(Modifier.height(18.dp))
                    }
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        actions.forEach { b ->
                            AlertCapsule(b, false, onDismiss, Modifier.fillMaxWidth(), fill = if (dark) Color.White.copy(alpha = 0.12f) else null)
                        }
                    }
                }
            }
        }
    }
}

/** How far a popover's tail reaches below its card. */
private val PopoverTail = 13.dp

/** A 32pt-cornered card with iOS 26's popover tail under its centre:
 *  29pt across where it leaves the card, eased shoulders, a rounded tip. */
private val PopoverTailShape = object : androidx.compose.ui.graphics.Shape {
    override fun createOutline(
        size: Size,
        layoutDirection: androidx.compose.ui.unit.LayoutDirection,
        density: androidx.compose.ui.unit.Density,
    ) = androidx.compose.ui.graphics.Outline.Generic(Path().apply { tailPath(size, density.density) })
}

private fun Path.tailPath(size: Size, d: Float) {
    val t = PopoverTail.value * d
    val b = size.height - t
    val cx = size.width / 2
    val body = Path().apply {
        addRoundRect(androidx.compose.ui.geometry.RoundRect(0f, 0f, size.width, b, androidx.compose.ui.geometry.CornerRadius(32 * d)))
    }
    val tail = Path().apply {
        moveTo(cx - 15 * d, b - 1 * d)
        lineTo(cx - 15 * d, b)
        quadraticTo(cx - 12 * d, b, cx - 9.5f * d, b + 3.2f * d)
        lineTo(cx - 2 * d, b + 11.4f * d)
        quadraticTo(cx, b + 13.4f * d, cx + 2 * d, b + 11.4f * d)
        lineTo(cx + 9.5f * d, b + 3.2f * d)
        quadraticTo(cx + 12 * d, b, cx + 15 * d, b)
        lineTo(cx + 15 * d, b - 1 * d)
        close()
    }
    op(body, tail, androidx.compose.ui.graphics.PathOperation.Union)
}

/** For what comes in as soon as it is composed, a window's content above
 *  all: there in the first composition, its entrance already under way.
 *  A flag that a LaunchedEffect turns on opened an empty window, filled it
 *  a frame later and made the system size it twice (postmortem 440). */
@Composable
internal fun rememberArriving(): androidx.compose.animation.core.MutableTransitionState<Boolean> =
    remember { androidx.compose.animation.core.MutableTransitionState(false).apply { targetState = true } }

/** A window of its own runs as fast as the page under it only if it asks
 *  (HighRefresh). First thing in every Dialog, sheet and focusable Popup;
 *  [DialogDim] and [DialogBarGlyphs] bring it along. */
@Composable
internal fun FullRateWindow() {
    val view = androidx.compose.ui.platform.LocalView.current
    DisposableEffect(view) {
        val dialog = (view.parent as? androidx.compose.ui.window.DialogWindowProvider)?.window
        if (dialog != null) me.yetone.alma.support.HighRefresh.dialog(dialog) else me.yetone.alma.support.HighRefresh.window(view)
        onDispose {}
    }
}

/**
 * What an alert or a confirmation stands in: the page's own window where
 * that will do (PageLayer, postmortem 445), else a Dialog, its place and
 * its dim the same in both. A tap beside the card dismisses.
 *
 * Unlike a menu, which only a touch on the page can open, a question may
 * come by itself while a sheet is up over the page: the page's window is
 * then not the one in front, and a layer in it would be under the sheet.
 */
@Composable
private fun AskOver(dim: Float, onDismiss: () -> Unit, window: Boolean = false, card: @Composable () -> Unit) {
    val view = androidx.compose.ui.platform.LocalView.current
    val host = remember(view) { if (window || !view.hasWindowFocus()) null else PageLayers.host(view) }
    if (host == null) {
        Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false)) {
            DialogDim(dim)
            AtTextSize(card)
        }
        return
    }
    // The page's own bars: a new layer hears of them only after its first frame.
    val room = WindowInsets.systemBars.union(WindowInsets.displayCutout).asPaddingValues()
    PageLayer(host, true, onDismiss) {
        val shade = androidx.compose.animation.core.rememberTransition(rememberArriving(), label = "ask")
            .animateFloat({ tween(200, easing = Motion.enter) }, label = "ask-dim") { if (it) dim else 0f }
        Box(Modifier.fillMaxSize()) {
            Box(
                Modifier.fillMaxSize()
                    .drawBehind { if (dim > 0f) drawRect(Color.Black, alpha = shade.value) }
                    .clickable(remember { MutableInteractionSource() }, null) { onDismiss() },
            )
            // Between the bars, as the Dialog's window: the card has no bars of its own to keep clear of.
            Box(Modifier.fillMaxSize().padding(room).consumeWindowInsets(room), contentAlignment = Alignment.Center) { card() }
        }
    }
}

/** The window dim behind a Dialog: iOS alerts dim lightly, popovers not at all. */
@Composable
private fun DialogDim(amount: Float) {
    FullRateWindow()
    val window = (androidx.compose.ui.platform.LocalView.current.parent as? androidx.compose.ui.window.DialogWindowProvider)?.window
    SideEffect { window?.setDimAmount(amount) }
}

/** A sheet, a cover or a menu is a window of its own, and it takes the
 *  system bars over from the activity: their glyphs then follow the
 *  *system* theme (M3's sheet reads isSystemInDarkTheme), not the one
 *  picked in Settings, so a Light pin under a dark system put white glyphs
 *  on a light page. And Android lays a contrast scrim over a transparent
 *  three-button bar in such a window, a band that isn't the sheet's colour.
 *  The glyphs go by what lies under each bar; no scrim. */
@Composable
internal fun DialogBarGlyphs(darkTop: Boolean, darkBottom: Boolean = darkTop) {
    FullRateWindow()
    val window = (androidx.compose.ui.platform.LocalView.current.parent as? androidx.compose.ui.window.DialogWindowProvider)?.window
    SideEffect {
        window ?: return@SideEffect
        if (android.os.Build.VERSION.SDK_INT >= 29) window.isNavigationBarContrastEnforced = false
        androidx.core.view.WindowCompat.getInsetsController(window, window.decorView).apply {
            isAppearanceLightStatusBars = !darkTop
            isAppearanceLightNavigationBars = !darkBottom
        }
    }
}

class AlertField(val placeholder: String, val value: String, val onChange: (String) -> Unit, val secure: Boolean = false, val autocap: Boolean = true)

@Composable
private fun AlertTextField(f: AlertField) {
    val focus = remember { FocusRequester() }
    LaunchedEffect(Unit) { runCatching { focus.requestFocus() } }
    Box(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(Sys.tertiaryFill)
            .padding(horizontal = 12.dp, vertical = 11.dp),
    ) {
        if (f.value.isEmpty()) T(f.placeholder, IosFont.body, Sys.tertiaryLabel, maxLines = 1)
        BasicTextField(
            f.value, f.onChange, Modifier.fillMaxWidth().focusRequester(focus),
            textStyle = IosFont.body.copy(color = Sys.label), singleLine = true,
            cursorBrush = SolidColor(Theme.accent),
            keyboardOptions = KeyboardOptions(capitalization = if (f.autocap) KeyboardCapitalization.Sentences else KeyboardCapitalization.None, autoCorrectEnabled = f.autocap),
        )
    }
}

@Composable
private fun AlertCapsule(b: AlertButton, prominent: Boolean, dismiss: () -> Unit, modifier: Modifier, fill: Color? = null) {
    val fg = when {
        prominent -> Color.White
        b.role == AlertButton.Role.Destructive -> Sys.red
        b.role == AlertButton.Role.Cancel -> Theme.accent
        else -> Sys.label
    }
    val bg = when {
        prominent && b.role == AlertButton.Role.Destructive -> Sys.red
        prominent -> Sys.blue
        else -> fill ?: Sys.fill
    }
    Box(
        modifier.height(48.dp).clip(CircleShape).background(bg)
            .pressable(scale = 0.97f) { dismiss(); b.action() },
        contentAlignment = Alignment.Center,
    ) {
        T(b.title, IosFont.body.copy(fontWeight = if (prominent) FontWeight.SemiBold else FontWeight.Medium), fg, maxLines = 1)
    }
}

// MARK: - Navigation bar

/**
 * The inline navigation bar (`.navigationBarTitleDisplayMode(.inline)`):
 * 44pt tall under the status bar, title centred in `headline`, iOS 26
 * glass circle buttons at the edges. Content scrolls under it.
 */
@Composable
fun NavBar(
    title: (@Composable () -> Unit)?,
    modifier: Modifier = Modifier,
    leading: @Composable RowScope.() -> Unit = {},
    trailing: @Composable RowScope.() -> Unit = {},
    background: Color? = null,
    /** The page colour content washes out to under the bar (iOS 26 scroll edge). */
    scrollEdge: Color? = null,
    /** A `ToolbarItem(placement: .principal)` title (chat, agent pane): off
     *  centre it sits in the middle of the room between the sides. A plain
     *  `navigationTitle` sits flush after the back button instead. */
    principal: Boolean = false,
    /** Always after the back button, never in the middle (the chat list's). */
    titleLeads: Boolean = false,
    /** In a sheet, whose page starts below the status bar and has consumed
     *  its inset: the scroll edge is only as tall as the bar. */
    inSheet: Boolean = false,
    /** Whether the bar had room for the title: a narrow one leaves it out. */
    onTitleShown: ((Boolean) -> Unit)? = null,
) {
    val bar = @Composable { m: Modifier ->
        Box(
            m.statusBarsPadding()
                .padding(top = LocalSheetToolbarInset.current)
                .height(54.dp)
                .padding(horizontal = 16.dp),
        ) {
            NavBarLayout(
                leading = { CompositionLocalProvider(LocalToolbarGlass provides true) { Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp), content = leading) } },
                // The title capsule is bar glass too, the same shade as
                // the circles either side.
                title = { Box { CompositionLocalProvider(LocalToolbarGlass provides true) { title?.invoke() } } },
                trailing = { CompositionLocalProvider(LocalToolbarGlass provides true) { Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp), content = trailing) } },
                principal = principal,
                leads = titleLeads,
                onTitleShown = onTitleShown,
            )
        }
    }
    if (scrollEdge == null) {
        bar(modifier.fillMaxWidth().then(if (background != null) Modifier.background(background) else Modifier))
        return
    }
    // iOS 26 soft scroll edge: content under the bar washes out to the page
    // and is blurred. The wash stays solid to just above the bar's bottom, so
    // a title block (title + subtitle) keeps ~13dp of clean page under it,
    // then eases out below the bar, ending NAV_EDGE_SPILL lower. It must not
    // rely on the blur: without RenderEffect (emulators) haze is a flat scrim.
    Box(modifier.fillMaxWidth()) {
        val d = androidx.compose.ui.platform.LocalDensity.current
        val barPx = with(d) {
            (if (inSheet) 0 else androidx.compose.foundation.layout.WindowInsets.statusBars.getTop(this)) +
                (LocalSheetToolbarInset.current + 54.dp).toPx()
        }
        val spill = with(d) { NAV_EDGE_SPILL.toPx() }
        val h = barPx + spill
        fun at(dp: Float) = (barPx + with(d) { dp.dp.toPx() }) / h
        val blurEnd = at(-4f)
        Box(
            Modifier.fillMaxWidth().height(with(d) { h.toDp() })
                .navEdgeBlur(blurEnd, h, scrollEdge)
                .drawBehind {
                    drawRect(
                        androidx.compose.ui.graphics.Brush.verticalGradient(
                            0f to scrollEdge,
                            at(-2f) to scrollEdge,
                            at(2f) to scrollEdge.copy(alpha = 0.6f),
                            at(6f) to scrollEdge.copy(alpha = 0.22f),
                            at(10f) to scrollEdge.copy(alpha = 0.05f),
                            1f to scrollEdge.copy(alpha = 0f),
                        ),
                    )
                },
        )
        bar(Modifier.fillMaxWidth())
    }
}

/** How far the scroll edge's fade reaches below the bar. */
private val NAV_EDGE_SPILL = 12.dp

private fun Modifier.navEdgeBlur(solidUntil: Float, height: Float, base: Color): Modifier = composed {
    val state = LocalHaze.current ?: return@composed this
    val opaqueBase = base.copy(alpha = 1f)
    val style = remember(opaqueBase) {
        dev.chrisbanes.haze.HazeStyle(
            // A list without a background of its own records only its glyphs:
            // blurred on a clear base, the sharp text under the bar showed
            // through the gaps (the chat header read as unblurred). iOS blurs
            // the page, so the blur sits on the page colour.
            backgroundColor = opaqueBase,
            blurRadius = 12.dp,
            noiseFactor = 0f,
            tints = emptyList(),
        )
    }
    val edgeMask = remember(solidUntil, height) {
        androidx.compose.ui.graphics.Brush.verticalGradient(
            0f to Color.Black, solidUntil to Color.Black, 1f to Color.Transparent, startY = 0f, endY = height,
        )
    }
    // The blur thins out with the wash, or its bottom edge reads as a seam.
    this.hazeEffect(state, style) {
        mask = edgeMask
    }
}

/**
 * UINavigationBar's inline title: centred on the bar while it clears both
 * sides' items, otherwise centred in the room between them, and truncated
 * when even that is too narrow (measured: 12pt after a back button,
 * ellipsis before the trailing group).
 */
@Composable
private fun NavBarLayout(leading: @Composable () -> Unit, title: @Composable () -> Unit, trailing: @Composable () -> Unit, principal: Boolean, leads: Boolean, onTitleShown: ((Boolean) -> Unit)? = null) {
    androidx.compose.ui.layout.Layout(
        contents = listOf(leading, title, trailing),
        modifier = Modifier.fillMaxSize(),
    ) { (lead, tit, trail), c ->
        val w = c.maxWidth
        val h = c.maxHeight
        val loose = c.copy(minWidth = 0, minHeight = 0)
        val l = lead.first().measure(loose)
        val r = trail.first().measure(loose)
        val gap = 12.dp.roundToPx()
        val lw = if (l.width > 0) l.width + gap else 0
        val rw = if (r.width > 0) r.width + gap else 0
        val t0 = tit.first()
        val natural = t0.maxIntrinsicWidth(h)
        val side = maxOf(lw, rw)
        // A principal title (a chat's) stays in the middle of the bar even
        // when too long for it: cut to the room either side leaves, it
        // runs (Discord: Alex). Off-centre only when that room is too
        // narrow to read.
        val centred = !leads && (natural <= w - 2 * side || (principal && w - 2 * side >= minOf(natural, 120.dp.roundToPx())))
        val room = if (centred) (w - 2 * side).coerceAtLeast(0) else (w - lw - rw).coerceAtLeast(0)
        // Too little room for even a short title (a narrow phone with a back
        // button and two groups): leave it out rather than squeeze its
        // trailing glyphs into the gap between the groups (OnePlus 13T).
        val t = if (room < minOf(natural, 44.dp.roundToPx())) null else t0.measure(loose.copy(maxWidth = room))
        layout(w, h) {
            onTitleShown?.invoke(t != null)
            l.place(0, (h - l.height) / 2)
            r.place(w - r.width, (h - r.height) / 2)
            // Off-centre (no room for it in the middle) a principal item
            // sits in the middle of the room between the sides; a plain
            // title sits flush after the back button (measured: a file
            // preview's name beside its three actions).
            if (t != null) {
                val x = when { centred -> (w - t.width) / 2; principal -> lw + (room - t.width) / 2; leads && lw == 0 -> 4.dp.roundToPx(); else -> lw }
                t.place(x, (h - t.height) / 2)
            }
        }
    }
}

/**
 * Extra room above a NavBar inside a sheet: iOS 26 sheet toolbars sit 16pt
 * under the sheet's top edge (measured), 11pt lower than a 54pt bar centres
 * its 44pt buttons. Sheets with a grabber already clear that with the handle.
 */
val LocalSheetToolbarInset = staticCompositionLocalOf { 0.dp }

@Composable
fun NavTitle(text: String) = T(text, IosFont.headline, Sys.label, maxLines = 1)

/** A toolbar button on iOS 26: a 44pt glass circle holding a 17pt symbol. */
@Composable
fun NavCircleButton(symbol: String, contentDescription: String? = null, tint: Color = Theme.Text.primary, enabled: Boolean = true, onLongClick: (() -> Unit)? = null, badge: Color? = null, onClick: () -> Unit) {
    Box(
        Modifier.size(44.dp).floatingChrome(CircleShape).pressable(enabled, onLongClick = onLongClick) { onClick() },
        contentAlignment = Alignment.Center,
    ) {
        // Over glass iOS lifts the label: the dark back chevron reads
        // (241,244,249) where body text is (220,223,228).
        val ink = if (!enabled) Sys.tertiaryLabel else if (LocalDark.current && tint == Theme.Text.primary) Color(0xFFF1F4F9) else tint
        Box {
            Sym(if (symbol == "chevron.left") "chevron.left.toolbar" else symbol, toolbarSymbolSize(symbol), ink, contentDescription = contentDescription)
            if (badge != null) Box(Modifier.align(Alignment.TopEnd).offset(3.dp, (-2).dp).size(7.dp).clip(CircleShape).background(badge))
        }
    }
}

/** A text toolbar button in a glass capsule ("Done", "Cancel"). */
@Composable
fun NavTextButton(text: String, prominent: Boolean = false, enabled: Boolean = true, weight: FontWeight? = null, onClick: () -> Unit) {
    Box(
        Modifier.height(44.dp)
            .then(if (prominent) Modifier.clip(CircleShape).background(if (enabled) Theme.accent else Sys.fill) else Modifier.floatingChrome(CircleShape))
            .pressable(enabled) { onClick() }
            .padding(horizontal = 16.dp),
        contentAlignment = Alignment.Center,
    ) {
        T(
            text, IosFont.body.copy(fontWeight = weight ?: if (prominent) FontWeight.SemiBold else FontWeight.Medium),
            when { !enabled -> Sys.tertiaryLabel; prominent -> Theme.Palette.primaryForeground; else -> Theme.Text.primary },
        )
    }
}

// MARK: - Inset grouped list

/** The page behind an inset-grouped List. */
val groupedBackground: Color @Composable get() = Theme.Surface.grouped

/**
 * A grouped list's row fill where it differs from `Theme.Surface.cell`.
 * iOS's settings sheet leaves rows at the system's elevated grouped fill
 * (measured white / #2C2C2E dark), not the app's page colour.
 */
val LocalSectionFill = androidx.compose.runtime.compositionLocalOf<Color?> { null }

@Composable
fun IosSection(
    header: String? = null,
    footer: String? = null,
    modifier: Modifier = Modifier,
    content: @Composable ColumnScope.() -> Unit,
) {
    if (LocalStages.current?.turn() == false) return
    Column(modifier.fillMaxWidth().padding(horizontal = SettingsGrid.pagePadX)) {
        if (header != null) SectionHead(header)
        Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(SettingsGrid.cardRadius)).background(LocalSectionFill.current ?: Theme.Surface.cell), content = content)
        SectionFoot(footer)
    }
}

/**
 * iOS 26 section headers: headline-sized, sentence case, grey (measured 17pt;
 * 20.5pt from the text's centre to the card).
 */
@Composable
private fun SectionHead(header: String, modifier: Modifier = Modifier) {
    T(header, IosFont.headline.copy(fontWeight = FontWeight.Medium), Theme.Text.secondary, modifier.padding(start = SettingsGrid.cardPadX, end = SettingsGrid.cardPadX, bottom = SettingsGrid.headerBottom, top = SettingsGrid.headerTop))
}

/** What follows a card: its footer, and the way to the next one. */
@Composable
internal fun SectionFoot(footer: String?, modifier: Modifier = Modifier) {
    Column(modifier) {
        if (footer != null) {
            // Grey, 16pt pitch, and nearer its own card than the next one.
            // 7.67: with Inter on SF's metrics the footnote sets 0.2pt higher
            // in its line; footers measured 0.4-1.2pt above iOS at 7.
            T(footer, IosFont.footnote.pitch(16.sp), Theme.Text.secondary, Modifier.padding(start = SettingsGrid.cardPadX, end = SettingsGrid.cardPadX, top = SettingsGrid.footerTop))
        }
        // Measured in Settings: card to card is 58pt across a header on iOS 26.
        Spacer(Modifier.height(SettingsGrid.sectionGap))
    }
}

/**
 * An [IosSection] of any number of rows, as items of a lazy list: only the rows
 * near the screen are made, each with its piece of the card (postmortem 568).
 * A section with an [id] glides to its new place when the list above it changes.
 */
fun <T> LazyListScope.iosSection(rows: List<T>, key: (T) -> String, footer: String? = null, header: String? = null, id: String? = null, row: @Composable (Int, T) -> Unit) {
    if (header != null) item(id?.let { "$it-head" }, contentType = "head") { SectionHead(header, (if (id != null) Modifier.animateItem() else Modifier).padding(horizontal = SettingsGrid.pagePadX)) }
    // A lazy list stops the app at a key it has seen: a second one goes by its place.
    val seen = HashSet<String>(rows.size * 2)
    val keys = rows.mapIndexed { i, r -> key(r).takeIf(seen::add) ?: i }
    itemsIndexed(rows, key = { i, _ -> keys[i] }, contentType = { _, _ -> "row" }) { i, r ->
        val top = if (i == 0) SettingsGrid.cardRadius else 0.dp
        val bottom = if (i == rows.lastIndex) SettingsGrid.cardRadius else 0.dp
        val ends = if (i == 0 || i == rows.lastIndex) Modifier.clip(RoundedCornerShape(top, top, bottom, bottom)) else Modifier
        Box((if (id != null) Modifier.animateItem() else Modifier).padding(horizontal = SettingsGrid.pagePadX).fillMaxWidth().then(ends).background(LocalSectionFill.current ?: Theme.Surface.cell)) { row(i, r) }
    }
    item(id?.let { "$it-foot" }, contentType = "foot") { SectionFoot(footer, (if (id != null) Modifier.animateItem() else Modifier).padding(horizontal = SettingsGrid.pagePadX)) }
}

/**
 * An inset-grouped List row on iOS 26: 52pt minimum, 16pt side and ~15pt
 * vertical insets (a two-line model row measures 68.5pt), and a 1pt faint
 * separator inset 16pt from both card edges under all but the last.
 */
@Composable
fun IosRow(
    modifier: Modifier = Modifier,
    onClick: (() -> Unit)? = null,
    onLongClick: (() -> Unit)? = null,
    separator: Boolean = true,
    separatorInset: Dp = SettingsGrid.cardPadX,
    contentPadding: PaddingValues = SettingsGrid.rowPadding,
    content: @Composable RowScope.() -> Unit,
) {
    val boxMod: Modifier
    val rowClickMod: Modifier
    if (onClick != null) {
        val source = remember { MutableInteractionSource() }
        val highlightAlpha = remember { androidx.compose.animation.core.Animatable(0f) }
        LaunchedEffect(source) {
            source.interactions.collect { interaction ->
                if (interaction is androidx.compose.foundation.interaction.PressInteraction.Press) {
                    highlightAlpha.snapTo(1f)
                } else if (
                    interaction is androidx.compose.foundation.interaction.PressInteraction.Release ||
                    interaction is androidx.compose.foundation.interaction.PressInteraction.Cancel
                ) {
                    highlightAlpha.animateTo(0f, tween(150, easing = Motion.enter))
                }
            }
        }
        val highlight = Sys.gray4
        boxMod = modifier.fillMaxWidth().drawBehind {
            val a = highlightAlpha.value
            if (a > 0f) drawRect(highlight.copy(alpha = highlight.alpha * a))
        }
        rowClickMod = Modifier.androidxCombined(source, onClick, onLongClick)
    } else {
        boxMod = modifier.fillMaxWidth()
        rowClickMod = Modifier
    }
    Box(boxMod) {
        Row(
            Modifier.fillMaxWidth().heightIn(min = SettingsGrid.rowMinH)
                .then(rowClickMod)
                .padding(contentPadding),
            verticalAlignment = Alignment.CenterVertically,
            content = content,
        )
        if (separator) {
            ListSeparator(Modifier.align(Alignment.BottomStart).padding(start = separatorInset, end = SettingsGrid.cardPadX))
        }
    }
}

@OptIn(androidx.compose.foundation.ExperimentalFoundationApi::class)
private fun Modifier.androidxCombined(source: MutableInteractionSource, onClick: () -> Unit, onLongClick: (() -> Unit)?) =
    this.then(Modifier.combinedClickable(source, null, onLongClick = onLongClick, onClick = onClick))

/** The trailing disclosure chevron of a NavigationLink row. */
@Composable
fun Disclosure() = DisclosureChevron()

// MARK: - Toggle

/** UISwitch: 51×31 track, 27pt knob; on is systemGreen; disabled, half faded. */
@Composable
fun IosToggle(checked: Boolean, onChange: (Boolean) -> Unit, enabled: Boolean = true) {
    val trackState = animateColorAsState(if (checked) Sys.green else Sys.fill, Motion.snappy(), label = "track")
    val density = LocalDensity.current
    val targetX = with(density) { (if (checked) 24.dp else 2.dp).toPx() }
    val xState = animateFloatAsState(targetX, Motion.snappy(), label = "knob")
    Box(
        Modifier.size(width = 63.dp, height = 28.dp).alpha(if (enabled) 1f else 0.5f).clip(CircleShape)
            .drawBehind { drawRect(trackState.value) }
            .clickable(remember { MutableInteractionSource() }, null, enabled) { onChange(!checked) },
    ) {
        Box(
            Modifier.padding(top = 2.dp)
                .graphicsLayer { translationX = xState.value }
                .size(width = 37.dp, height = 24.dp)
                .lift(2.dp, CircleShape).clip(CircleShape).background(Color.White),
        )
    }
}

// MARK: - Menu

class MenuItem(
    val title: String,
    val symbol: String? = null,
    val destructive: Boolean = false,
    val checked: Boolean = false,
    val enabled: Boolean = true,
    val subtitle: String? = null,
    /** A nested `Menu`: tapping the row opens these in place of the menu. */
    val children: List<MenuItem>? = null,
    /** A `Section("…")` title: small grey text, not a row. */
    val header: Boolean = false,
    /** `Label(_, image:)`: a custom mark in the symbol's place, drawn in the row's colour. */
    val icon: (@Composable (Color) -> Unit)? = null,
    /** A tick among several (`.menuActionDismissBehavior(.disabled)`): the menu stays to take the next. */
    val keepOpen: Boolean = false,
    val action: () -> Unit = {},
) {
    companion object {
        val Divider = MenuItem("—")
        fun Header(title: String) = MenuItem(title, header = true)
    }
}

/**
 * Open or closed, for a menu its button toggles. A non-focusable menu (the
 * composer's, which leaves the keyboard up) lets the outside tap through: a
 * tap on its own button closed it, then reached the button and opened it
 * again, so the button never closed its menu (X: @iamforu_). A tap that
 * comes right on the heels of such a close is the closing tap.
 */
@Stable
class MenuToggle {
    var open by mutableStateOf(false)
        private set
    private var closedAt = 0L

    fun toggle() {
        if (open) { open = false; return }
        if (android.os.SystemClock.uptimeMillis() - closedAt < CLOSING_TAP_MS) return
        open = true
    }

    fun show() { open = true }

    fun dismiss() {
        if (open) closedAt = android.os.SystemClock.uptimeMillis()
        open = false
    }

    private companion object { const val CLOSING_TAP_MS = 450L }
}

@Composable
fun rememberMenuToggle(): MenuToggle = remember { MenuToggle() }

/**
 * A `Menu` / `.contextMenu` popover in iOS 26's look: a rounded glass panel,
 * rows of 17pt text with the symbol leading, checkmarks for pickers, and a
 * thick gap between groups (`MenuItem.Divider`).
 */
@Composable
fun IosMenu(
    expanded: Boolean,
    onDismiss: () -> Unit,
    items: List<MenuItem>,
    offset: DpOffset = DpOffset(0.dp, 0.dp),
    alignment: Alignment = Alignment.TopStart,
    width: Dp = 250.dp,
    /** The glyphs' colour: the accent unless the menu wears `.tint(...)`. */
    tint: Color? = null,
    /**
     * Whether the menu takes the window's focus. A focusable popup takes it
     * from the text field, and the keyboard drops before the menu shows; a
     * composer's menu leaves it up, as iOS does (X: @Xezn_w). A tap outside
     * still closes either; Back needs the caller's BackHandler when false.
     */
    focusable: Boolean = true,
) {
    if (!expanded) return
    val density = androidx.compose.ui.platform.LocalDensity.current
    // The popup window is grown by `bleed` on every side so the panel's
    // shadow fades out inside it instead of ending on a hard window edge.
    val bleed = 40.dp
    // A menu that opens upward lists its items from the source up, as iOS's
    // `.automatic` menu order does: measured on the composer's "+", the first
    // item ("Photos & Videos") is the row nearest the button, at the bottom.
    val upward = alignment == Alignment.BottomStart || alignment == Alignment.BottomEnd || alignment == Alignment.BottomCenter
    // Sectioned menus keep their order (measured: the brain menu's Model
    // section stays on top, Effort under it, though it opens upward).
    val ordered = if (upward && items.none { it.header }) items.asReversed() else items
    val dx = when (alignment) {
        Alignment.TopEnd, Alignment.BottomEnd, Alignment.CenterEnd -> bleed
        Alignment.TopStart, Alignment.BottomStart, Alignment.CenterStart -> -bleed
        else -> 0.dp
    }
    // A menu anchored by its bottom (one opening upward) grows the window
    // downward by `bleed`, so the bleed pushes the other way.
    val placed = with(density) { androidx.compose.ui.unit.IntOffset((offset.x + dx).roundToPx(), (offset.y + if (upward) bleed else -bleed).roundToPx()) }
    val bleedPx = with(density) { bleed.roundToPx() }
    val gapPx = with(density) { 8.dp.roundToPx() }
    val position = remember(alignment, placed, bleedPx, gapPx, upward) { MenuPosition(alignment, placed, bleedPx, gapPx, upward) }
    val panel: @Composable () -> Unit = {
        AnimatedVisibility(
            rememberArriving(),
            enter = fadeIn(tween(120, easing = Motion.enter)) + scaleIn(iosSpring(0.35, 0.8), initialScale = 0.9f,
                transformOrigin = if (alignment == Alignment.TopEnd || alignment == Alignment.BottomEnd) TransformOrigin(1f, if (upward) 1f else 0f) else TransformOrigin(0f, if (upward) 1f else 0f)),
            exit = fadeOut(tween(100, easing = Motion.enter)),
        ) {
            CompositionLocalProvider(LocalMenuTint provides tint) { MenuPanel(ordered, width, onDismiss) }
        }
    }
    val view = androidx.compose.ui.platform.LocalView.current
    val host = remember(view) { PageLayers.host(view) }
    if (host != null) return MenuLayer(view, host, position, onDismiss, focusable, panel)
    Popup(
        popupPositionProvider = position,
        onDismissRequest = onDismiss,
        properties = PopupProperties(focusable = focusable, clippingEnabled = false),
    ) {
        FullRateWindow()
        // The shadow margin is part of the popup's window, so a tap there
        // reached nothing: just beside the menu, nothing answered (Discord:
        // tangcuyu). There it is a tap outside, and closes the menu.
        val dismiss by androidx.compose.runtime.rememberUpdatedState(onDismiss)
        Box(
            Modifier.pointerInput(bleedPx) {
                detectTapGestures { p ->
                    if (inMenuMargin(p.x, p.y, size.width, size.height, bleedPx)) dismiss()
                }
            }.padding(bleed),
        ) { AtTextSize(panel) }
    }
}

/**
 * The menu over the page in the page's own window (PageLayer), where a Popup
 * would put it: the window alone was two thirds of what opening a menu took
 * (postmortem 444).
 */
@Composable
private fun MenuLayer(view: android.view.View, host: android.view.ViewGroup, position: MenuPosition, onDismiss: () -> Unit, modal: Boolean, panel: @Composable () -> Unit) {
    // Its source, as a Popup's: the layout it is called in.
    var source by remember { mutableStateOf<androidx.compose.ui.unit.IntRect?>(null) }
    Layout({}, Modifier.onGloballyPositioned { c ->
        val p = c.parentLayoutCoordinates ?: return@onGloballyPositioned
        source = androidx.compose.ui.unit.IntRect(p.positionInWindow().round(), p.size)
    }) { _, _ -> layout(0, 0) {} }
    val screen = androidx.compose.ui.platform.LocalConfiguration.current
    PageLayer(host, true, onDismiss, modal, leaveMs = 100) {
        Layout(panel) { measurables, c ->
            // The room a Popup's window would have had.
            val margin = 2 * position.bleed
            val p = measurables.firstOrNull()?.measure(
                androidx.compose.ui.unit.Constraints(
                    maxWidth = (screen.screenWidthDp.dp.roundToPx() - margin).coerceAtLeast(0),
                    maxHeight = (screen.screenHeightDp.dp.roundToPx() - margin).coerceAtLeast(0),
                ),
            )
            val room = android.graphics.Rect().also(view::getWindowVisibleDisplayFrame)
            layout(c.maxWidth, c.maxHeight) {
                val from = source ?: return@layout
                val here = coordinates?.positionInWindow()?.round() ?: return@layout
                if (p == null) return@layout
                val at = position.calculatePosition(
                    from, androidx.compose.ui.unit.IntSize(room.width(), room.height()), layoutDirection,
                    androidx.compose.ui.unit.IntSize(p.width + margin, p.height + margin),
                )
                p.place(at.x + position.bleed - here.x, at.y + position.bleed - here.y)
            }
        }
    }
}

/** Whether a tap at (x, y) in the menu's popup window falls in its shadow margin, off the panel. */
internal fun inMenuMargin(x: Float, y: Float, width: Int, height: Int, margin: Int): Boolean =
    x < margin || y < margin || x > width - margin || y > height - margin

/**
 * Where `Popup(alignment, offset)` would put the menu, kept on screen: a menu
 * that would run off the bottom (a picker low in a sheet, on a short window)
 * opens upward from its source instead, one off the top opens downward, and
 * either is then held inside the window, as iOS keeps its menus on screen.
 */
internal class MenuPosition(
    val alignment: Alignment,
    val offset: androidx.compose.ui.unit.IntOffset,
    /** The shadow margin around the panel, inside the popup window. */
    val bleed: Int,
    val gap: Int,
    val upward: Boolean,
) : androidx.compose.ui.window.PopupPositionProvider {
    override fun calculatePosition(
        anchorBounds: androidx.compose.ui.unit.IntRect,
        windowSize: androidx.compose.ui.unit.IntSize,
        layoutDirection: androidx.compose.ui.unit.LayoutDirection,
        popupContentSize: androidx.compose.ui.unit.IntSize,
    ): androidx.compose.ui.unit.IntOffset {
        val ltr = layoutDirection == androidx.compose.ui.unit.LayoutDirection.Ltr
        val a = alignment.align(androidx.compose.ui.unit.IntSize.Zero, anchorBounds.size, layoutDirection)
        val p = alignment.align(androidx.compose.ui.unit.IntSize.Zero, popupContentSize, layoutDirection)
        var x = anchorBounds.left + a.x - p.x + offset.x * (if (ltr) 1 else -1)
        var y = anchorBounds.top + a.y - p.y + offset.y
        val h = popupContentSize.height
        // The panel itself, without its shadow margin.
        val top = y + bleed
        val bottom = y + h - bleed
        if (!upward && bottom > windowSize.height - gap) {
            // Up from the source: the panel's bottom just above the anchor.
            val flipped = anchorBounds.top - gap - (h - bleed)
            if (flipped + bleed >= gap) y = flipped
        } else if (upward && top < gap) {
            val flipped = anchorBounds.bottom + gap - bleed
            if (flipped + h - bleed <= windowSize.height - gap) y = flipped
        }
        // Whatever room is left, the panel stays inside the window.
        y = y.coerceIn(gap - bleed, maxOf(gap - bleed, windowSize.height - gap - (h - bleed)))
        x = x.coerceIn(gap - bleed, maxOf(gap - bleed, windowSize.width - gap - (popupContentSize.width - bleed)))
        return androidx.compose.ui.unit.IntOffset(x, y)
    }
}

private val LocalMenuTint = androidx.compose.runtime.staticCompositionLocalOf<Color?> { null }

/** The menu's glass panel: rows, dividers, headers and in-place submenus. */
@Composable
private fun MenuPanel(items: List<MenuItem>, width: Dp, onDismiss: () -> Unit, header: (@Composable (dismiss: () -> Unit) -> Unit)? = null) {
    val dark = LocalDark.current
    // The open submenu, if any: iOS 26 expands it inside the same
    // panel, the parent row on top as its header (tap to go back).
    var open by remember { mutableStateOf<MenuItem?>(null) }
    Column(
        Modifier.width(width)
            .lift(24.dp, RoundedCornerShape(26.dp), ambientColor = Color.Black.copy(alpha = 0.25f))
            .clip(RoundedCornerShape(26.dp))
            // Magpie's --popover; dark keeps a lighter 1pt rim.
            .background(Theme.Palette.popover)
            .then(if (dark) Modifier.border(1.dp, Color.White.copy(alpha = 0.12f), RoundedCornerShape(26.dp)) else Modifier)
            .animateContentSize(iosSpring(0.3, 0.9))
            // Taller than the room it is given (a message's reactions and
            // ten actions on a phone, more so with the preview above), the
            // panel scrolls: the items under the fold were out of reach
            // (Discord: flyingcrp).
            .verticalScroll(rememberScrollState())
            .padding(top = 9.dp, bottom = 11.dp),
    ) {
        androidx.compose.animation.AnimatedContent(
            open,
            transitionSpec = { fadeIn(tween(160, easing = Motion.enter)) togetherWith fadeOut(tween(100, easing = Motion.enter)) },
            label = "submenu",
        ) { sub ->
            Column {
                if (sub == null && header != null) {
                    header(onDismiss)
                    Box(Modifier.fillMaxWidth().padding(horizontal = 24.dp, vertical = 10.dp).height(0.5.dp).background(Sys.separator))
                }
                if (sub != null) {
                    MenuRow(sub, Sys.label, bold = true, trailing = "chevron.down") { open = null }
                    Box(Modifier.fillMaxWidth().padding(vertical = 4.dp).height(8.dp).background(Sys.label.copy(alpha = 0.05f)))
                }
                val list = sub?.children ?: items
                val leading = list.any { it.symbol != null || it.icon != null || it.checked }
                // A bare Picker (checkmarks, no glyphs) sits tighter on iOS 26:
                // the check centred 18.5pt in, the titles at 39pt.
                val checksOnly = leading && list.none { it.symbol != null || it.icon != null }
                list.forEach { item ->
                    when {
                        item === MenuItem.Divider ->
                            // Measured: inset 24pt, ~31pt from the row centres either side.
                            Box(Modifier.fillMaxWidth().padding(horizontal = 24.dp, vertical = 10.dp).height(0.5.dp).background(Sys.separator))
                        item.header ->
                            T(item.title, IosFont.footnote, Sys.secondaryLabel, Modifier.padding(start = 18.dp, end = 18.dp, top = 3.dp, bottom = 11.dp), maxLines = 1)
                        else -> {
                            val color = when {
                                !item.enabled -> Sys.tertiaryLabel
                                item.destructive -> Sys.red
                                else -> Sys.label
                            }
                            MenuRow(item, color, leading = leading, checksOnly = checksOnly, trailing = if (item.children != null) "chevron.right" else null) {
                                if (item.children != null) open = item else if (item.keepOpen) item.action() else { onDismiss(); item.action() }
                            }
                        }
                    }
                }
            }
        }
    }
}

/**
 * iOS `.contextMenu` on a row: the page dims, the row lifts out in place as
 * a rounded card, and the menu hangs under it from the card's leading edge.
 * Measured on iOS 26 (Recents, light): white dims to (206,206,210); the
 * card is the row inset 16pt each side, 13pt corners; the menu 16pt below
 * it. When the menu would run off the bottom, both rise together.
 */
@Composable
fun IosContextMenu(
    expanded: Boolean,
    onDismiss: () -> Unit,
    items: List<MenuItem>,
    anchor: ContextMenuAnchor,
    inset: Dp = 16.dp,
    previewBackground: Color = Theme.Surface.card,
    previewShape: androidx.compose.ui.graphics.Shape = RoundedCornerShape(14.dp),
    /** Grow the card past the source on both sides (a header inside a card's padding). */
    expand: Dp = 0.dp,
    /** A button's menu centres under it; a list row's starts at its leading edge. */
    menuCentered: Boolean = false,
    width: Dp = 250.dp,
    /** `.contextMenu { } preview: { }`: the preview keeps its own size (up to
     *  the screen less [inset]), over the source, its top [previewTop] from
     *  the source's, at the leading inset or, with [previewEnd], the trailing. */
    ownSize: Boolean = false,
    previewEnd: Boolean = false,
    previewTop: Dp = 0.dp,
    /** A custom row over the items (the reaction palette); it gets the dismiss. */
    menuHeader: (@Composable (dismiss: () -> Unit) -> Unit)? = null,
    preview: @Composable () -> Unit,
) {
    // Made ready while the finger that will open it still rests on the source,
    // then only shown: a window can't be, so there it opens as asked.
    if (!expanded && (!anchor.nearing || anchor.spent)) return
    val view = androidx.compose.ui.platform.LocalView.current
    val host = remember(view) { PageLayers.host(view) }
    if (!expanded && host == null) return
    SideEffect { if (expanded) anchor.spent = true }
    val density = LocalDensity.current
    // The page's own bars: a new layer hears of them only after its first frame.
    val bottomLimit = with(density) { WindowInsets.navigationBars.getBottom(this) + 12.dp.roundToPx() }
    val topLimit = with(density) { WindowInsets.statusBars.getTop(this) + 8.dp.roundToPx() }
    val menu: @Composable () -> Unit = {
        val dark = LocalDark.current
        val there = remember { androidx.compose.animation.core.MutableTransitionState(false) }
        there.targetState = expanded
        val arriving = androidx.compose.animation.core.rememberTransition(there, label = "context")
        val dimState = arriving.animateFloat({ tween(200, easing = Motion.enter) }, label = "context-dim") { if (it) 1f else 0f }
        val liftState = arriving.animateFloat({ iosSpring(0.35, 0.8) }, label = "context-lift") { if (it) 1f else 0.97f }
        val scrimBase = if (dark) Color(0xFF070725) else Color(0xFF0A0A1E)
        val scrimMaxAlpha = if (dark) 0.12f else 0.19f
        val b = with(density) { anchor.bounds.let { it.copy(left = it.left - expand.toPx(), right = it.right + expand.toPx()) } }
        Layout(
            content = {
                Box(
                    Modifier.fillMaxSize()
                        .drawBehind { drawRect(scrimBase.copy(alpha = scrimMaxAlpha * dimState.value)) }
                        .clickable(remember { MutableInteractionSource() }, null) { onDismiss() },
                )
                Box(Modifier.clip(previewShape).background(previewBackground).padding(horizontal = expand)) { preview() }
                // Always laid out at its full size, so the layout below
                // splits the room between preview and menu on the first
                // frame too; only its look animates in.
                val menuAlphaState = arriving.animateFloat({ tween(120, easing = Motion.enter) }, label = "context-menu-alpha") { if (it) 1f else 0f }
                val menuScaleState = arriving.animateFloat({ iosSpring(0.35, 0.8) }, label = "context-menu-scale") { if (it) 1f else 0.9f }
                Box(
                    Modifier.graphicsLayer {
                        val ms = menuScaleState.value
                        alpha = menuAlphaState.value; scaleX = ms; scaleY = ms
                        transformOrigin = TransformOrigin(if (menuCentered) 0.5f else 0f, 0f)
                    },
                ) { MenuPanel(items, width, onDismiss, menuHeader) }
            },
        ) { measurables, c ->
            val W = c.maxWidth; val H = c.maxHeight
            val gap = 16.dp.roundToPx(); val inset0 = inset.roundToPx()
            val scrim = measurables[0].measure(androidx.compose.ui.unit.Constraints.fixed(W, H))
            // The room between the bars. The menu takes what it needs of it
            // but leaves the preview [minPreview]; past that it scrolls.
            val room = (H - bottomLimit - topLimit).coerceAtLeast(0)
            val minPreview = 96.dp.roundToPx()
            if (ownSize) {
                val menu = measurables[2].measure(androidx.compose.ui.unit.Constraints(maxWidth = W, maxHeight = contextMenuHeightCap(room, gap, minPreview)))
                // A long message's preview gives way to the menu (it cuts off with a fade).
                val pv = measurables[1].measure(androidx.compose.ui.unit.Constraints(maxWidth = W - 2 * inset0, maxHeight = (room - gap - menu.height).coerceAtLeast(minOf(minPreview, room))))
                val px = if (previewEnd) W - inset0 - pv.width else inset0
                var top = (b.top.roundToInt() + previewTop.roundToPx()).coerceAtLeast(topLimit)
                val over = top + pv.height + gap + menu.height - (H - bottomLimit)
                if (over > 0) top = (top - over).coerceAtLeast(topLimit)
                return@Layout layout(W, H) {
                    scrim.place(0, 0)
                    pv.placeWithLayer(px, top) { val l = liftState.value; scaleX = l; scaleY = l }
                    val mx = when {
                        menuCentered -> px + pv.width / 2 - menu.width / 2
                        previewEnd -> px + pv.width - menu.width
                        else -> px
                    }
                    menu.place(mx.coerceAtMost(W - menu.width - inset0).coerceAtLeast(inset0), top + pv.height + gap)
                }
            }
            // The source laid out at its own size and shrunk to the card's
            // width, the way iOS shows it (a 402pt row at 370pt: x0.92).
            val bw = b.width.roundToInt().coerceAtLeast(1); val bh = b.height.roundToInt().coerceAtLeast(0)
            // A smaller source (a chip, a button) lifts out at its own size.
            val scale = if (bw >= W - 1) ((bw - 2 * inset0).toFloat() / bw).coerceIn(0.5f, 1f) else 1f
            val ins = if (scale < 1f) inset0 else 0
            val pv = measurables[1].measure(androidx.compose.ui.unit.Constraints.fixed(bw, bh))
            val menu = measurables[2].measure(androidx.compose.ui.unit.Constraints(maxWidth = W, maxHeight = contextMenuHeightCap(room, gap, (bh * scale).roundToInt())))
            val vh = (bh * scale).roundToInt()
            val px = b.left.roundToInt() + ins
            var top = b.top.roundToInt() + (bh - vh) / 2 // the card's visible top
            val over = top + vh + gap + menu.height - (H - bottomLimit)
            if (over > 0) top = (top - over).coerceAtLeast(0)
            layout(W, H) {
                scrim.place(0, 0)
                pv.placeWithLayer(b.left.roundToInt(), top - (bh - vh) / 2) { val s = scale * liftState.value; scaleX = s; scaleY = s }
                val mx = if (menuCentered) b.center.x.roundToInt() - menu.width / 2 else px
                menu.place(mx.coerceAtMost(W - menu.width - inset0).coerceAtLeast(inset0), top + vh + gap)
            }
        }
    }
    if (host != null) return PageLayer(host, expanded, onDismiss, content = menu)
    androidx.compose.ui.window.Dialog(
        onDismissRequest = onDismiss,
        properties = androidx.compose.ui.window.DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false),
    ) {
        DialogDim(0f)
        DialogBarGlyphs(LocalDark.current)
        AtTextSize(menu)
    }
}

/** The most a context menu's panel may take of [room] (the window less its
 *  bars): all of it but the [gap] and a [minPreview] of the lifted source,
 *  and never under half the room. Past that the panel scrolls. */
internal fun contextMenuHeightCap(room: Int, gap: Int, minPreview: Int): Int =
    maxOf(room - gap - minPreview, room / 2, 0)

@Composable
private fun MenuRow(item: MenuItem, color: Color, bold: Boolean = false, leading: Boolean = true, checksOnly: Boolean = false, trailing: String? = null, onClick: () -> Unit) {
    // Measured on iOS 26 (composer "+"): 42pt rows, the symbol centred 35pt
    // in from the panel's edge in the app's tint, the title at 60pt.
    // iOS 26 keeps the tint on a destructive item's glyph: only its title turns red.
    val iconColor = if (item.enabled && !item.checked && (color == Sys.label || item.destructive)) (LocalMenuTint.current ?: Theme.accent) else color
    Row(
        Modifier.fillMaxWidth().heightIn(min = 42.dp)
            .pressableRow(item.enabled) { onClick() }
            .padding(start = if (leading) 0.dp else 20.dp, end = 18.dp, top = 9.dp, bottom = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (checksOnly) Box(Modifier.width(39.dp)) {
            if (item.checked) Box(Modifier.padding(start = 11.dp).width(15.dp), contentAlignment = Alignment.Center) { Sym("checkmark", 14.dp, color) }
        } else if (leading) Box(Modifier.width(60.dp)) {
            Box(Modifier.padding(start = 23.dp).width(24.dp), contentAlignment = Alignment.Center) {
                when {
                    item.checked -> Sym("checkmark", 15.dp, color)
                    item.symbol != null -> Sym(item.symbol, 16.dp, iconColor)
                    item.icon != null -> item.icon.invoke(iconColor)
                }
            }
        }
        Column(Modifier.weight(1f)) {
            // UIMenu wraps a long title rather than cutting it ("Open Pull Request #1291").
            T(item.title, if (bold) IosFont.body.semibold else IosFont.body, color, maxLines = if (item.enabled) 2 else 3)
            if (item.subtitle != null) T(item.subtitle, IosFont.footnote, Sys.secondaryLabel, maxLines = 2)
        }
        if (trailing != null) Sym(trailing, IosFont.body.semibold, color)
    }
}

// MARK: - Sheet

/**
 * `.sheet` with `.presentationDetents`: the iOS 26 floating sheet, inset
 * from the screen edges at medium height and full-bleed at large, with the
 * grabber when `grabber` is set.
 */
/** The sheets presented on top of a sheet. iOS doesn't scrim the page
 *  twice for a sheet over a sheet: the one underneath darkens and the new
 *  one rests 10pt lower (measured dark: the lower sheet (40,44,52) to
 *  (23,26,31), the page staying (21,23,27); top 62 to 72pt). */
object SheetStack { val open = sharedStateListOf<Any>() }

@Composable
fun IosSheet(
    onDismiss: () -> Unit,
    state: IosSheetState = rememberSheetState(),
    background: Color = Theme.Surface.background,
    grabber: Boolean = true,
    medium: Boolean = false,
    /** `[.medium, .large]`: pass with a state that keeps its partial detent. */
    twoDetents: Boolean = false,
    /** A page with no background of its own (a ScrollView) shows the sheet's
     *  glass itself, lighter than a List's fill: measured (62,64,67) dark,
     *  (245,245,245) light. */
    clearGlass: Boolean = false,
    /** `.pageSheet`: a page of its own. On a regular-width window (a
     *  tablet, an open foldable) it covers the whole screen; there M3's
     *  sheet is a 640dp card in the middle, which shrinks a remote desktop
     *  to a postage stamp. A phone gets the usual sheet. */
    page: Boolean = false,
    content: @Composable ColumnScope.() -> Unit,
) {
    if (page && isRegularWidth()) {
        FullScreenCover(true, onDismiss) {
            CompositionLocalProvider(LocalSheetGlass provides null, LocalSheetToolbarInset provides 0.dp) {
                Column(Modifier.fillMaxSize().background(background)) { content() }
            }
        }
        return
    }
    // `.presentationDetents([.medium, …])` floats: measured on iOS 26, 8pt
    // in from the sides and bottom, every corner rounded, and 51.6% of the
    // screen tall whatever the content (a short list leaves room below).
    val window = LocalWindowInfo.current.containerSize
    val mediumHeight = with(LocalDensity.current) { (window.height * 0.516f).toDp() }
    val twoDetent = !medium && twoDetents
    val dark = LocalDark.current
    // Floating, the card is glass over the dimmed page: measured on iOS 26
    // (235,235,236) light, (35,36,38) dark; docked it is the sheet's own colour.
    val floatingFill = if (clearGlass) (if (dark) Color(0xFF3E4043) else Color(0xFFF5F5F5)) else if (dark) Color(0xFF232426) else Color(0xFFEBEBEC)
    // Over another sheet already in its first frame: its place in the stack
    // is only taken after it.
    val token = remember { Any() }
    val nested = SheetStack.open.indexOf(token).let { if (it < 0) SheetStack.open.isNotEmpty() else it > 0 }
    DisposableEffect(token) { SheetStack.open.add(token); onDispose { SheetStack.open.remove(token) } }
    val covered = SheetStack.open.indexOf(token).let { it >= 0 && it < SheetStack.open.size - 1 }
    val stackDim = animateFloatAsState(if (covered) (if (dark) 0.42f else 0.1f) else 0f, label = "sheet-stack-dim")
    // In the page's own window where that will do, as alerts do (AskOver).
    val view = androidx.compose.ui.platform.LocalView.current
    val host = remember(view) { if (view.hasWindowFocus()) PageLayers.host(view) else null }
    if (host != null) PageSheet(host, state, onDismiss, background, floatingFill, mediumHeight, medium, twoDetent, grabber, nested, stackDim, content)
    // At the phone's own size outside: Material makes the window anew for a new density.
    else CompositionLocalProvider(LocalDensity provides phoneDensity()) {
        WindowSheet(state, onDismiss, background, floatingFill, mediumHeight, medium, twoDetent, grabber, nested, stackDim, content)
    }
}

/** Measured on iOS 26: white dims to ~204 (20%); #282C34 to (21,23,27), ~48%. */
internal fun sheetDim(dark: Boolean) = if (dark) 0.48f else 0.2f

@Composable
internal fun SheetGrabber() {
    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
        Box(Modifier.padding(top = 5.dp, bottom = 4.dp).size(36.dp, 5.dp).clip(CircleShape).background(Sys.tertiaryLabel))
    }
}

/** What a sheet's content finds around it, in either kind of sheet. */
@Composable
internal fun SheetInside(grabber: Boolean, medium: Boolean, floating: Boolean, floatingFill: Color, background: Color, content: @Composable () -> Unit) {
    val dark = LocalDark.current
    // Glass here must not sample the page under the sheet (dark buttons came
    // out lifted to (55,61,72) against iOS's (42,47,57) from the chat behind
    // showing through). Without a blur source the chrome takes its plain
    // glass fill, which is what iOS shows over the sheet's flat background.
    CompositionLocalProvider(
        androidx.compose.material3.LocalContentColor provides Sys.label,
        LocalSheetToolbarInset provides if (grabber) 0.dp else 11.dp,
        LocalHaze provides null,
        LocalSheetGlass provides if (floating) SheetGlass(true, floatingFill, lightChrome = Color(0xFFE7E7E7)) else SheetGlass(medium, background),
        // On the floating glass card, inset-grouped rows are a grey film
        // rather than white cells: measured (207–217) light, (50,51,53) dark.
        LocalSectionFill provides if (floating) (if (dark) Color(0xFF323335) else Color(0xFFD6D6D6)) else LocalSectionFill.current,
        content = { AtTextSize(content) },
    )
}

/** A sheet that is a window over the page: Material's. With the keyboard up,
 *  a hardware keyboard or TalkBack, or over another window ([PageLayers]). */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun WindowSheet(
    held: IosSheetState, onDismiss: () -> Unit, background: Color, floatingFill: Color, mediumHeight: Dp,
    medium: Boolean, twoDetent: Boolean, grabber: Boolean, nested: Boolean, stackDimState: androidx.compose.runtime.State<Float>,
    content: @Composable ColumnScope.() -> Unit,
) {
    val state = rememberModalBottomSheetState(held.skipPartial) { it != SheetValue.Hidden || held.mayClose() }
    held.window = state
    val scope = rememberCoroutineScope()
    val window = LocalWindowInfo.current.containerSize
    // A [.medium, .large] sheet floats the same way while it rests at
    // medium, and docks edge to edge once pulled up to large. M3 lays such a
    // sheet out at full height and slides it partly off the screen, so the
    // card is drawn here: the sheet's own surface is clear, and the
    // background (and content) is clipped to the part on screen, 8pt short
    // of the bottom, every corner rounded.
    // Not `state.hasPartiallyExpandedState`: M3 only knows that after layout,
    // and a short sheet laid out docked never gains the partial anchor.
    val floating = twoDetent && state.targetValue != SheetValue.Expanded
    val inset by animateDpAsState(if (floating) 8.dp else 0.dp, label = "sheet-inset")
    val bottomCornerState = animateDpAsState(if (floating) 38.dp else 0.dp, label = "sheet-corner")
    val density = LocalDensity.current
    val dark = LocalDark.current
    val cardFillState = animateColorAsState(if (floating) floatingFill else background, label = "sheet-fill")
    // M3 rests a partial sheet with half its height showing; iOS's medium
    // card is 51.6% of the screen, 8pt off the bottom. The lift raises it to
    // iOS's spot, and follows the sheet's own offset: none while hidden, all
    // of it at the partial detent, none again docked at large. It used to be
    // measured once the sheet had settled at partial and then applied in one
    // go, so every such sheet slid up, stopped, and jumped up a little more
    // (Discord: tangcuyu, the subagent page). `sheetTop` is the top of the
    // sheet's layout in the window, the line M3's anchors count from:
    // hidden at the window's bottom, partial halfway there, large where the
    // sheet's height puts it.
    val sheetTop = remember { mutableFloatStateOf(Float.NaN) }
    val sheetHeight = remember { mutableFloatStateOf(0f) }
    val lift: () -> Float = lift@{
        val t = sheetTop.floatValue
        if (t.isNaN()) return@lift 0f
        val off = runCatching { state.requireOffset() }.getOrNull() ?: return@lift 0f
        val hidden = window.height - t
        val partial = hidden / 2f
        val expanded = (hidden - sheetHeight.floatValue).coerceAtLeast(0f)
        val want = window.height * (1f - 0.516f) - with(density) { 8.dp.toPx() }
        val most = (t + partial - want).coerceAtLeast(0f)
        val opening = if (hidden > partial) ((hidden - off) / (hidden - partial)).coerceIn(0f, 1f) else 1f
        val docking = if (partial > expanded) ((off - expanded) / (partial - expanded)).coerceIn(0f, 1f) else 1f
        most * opening * docking
    }
    val nestTop = if (nested) 10.dp else 0.dp
    ModalBottomSheet(
        onDismissRequest = onDismiss,
        // The large detent stops at the status bar, like iOS (measured: the
        // sheet's top edge sits on the safe-area top).
        modifier = (if (medium) Modifier.statusBarsPadding().padding(top = nestTop, start = 8.dp, end = 8.dp, bottom = 8.dp)
        else Modifier.statusBarsPadding().padding(top = nestTop).padding(horizontal = inset)
            .then(if (twoDetent) Modifier.offset { IntOffset(0, -lift().roundToInt()) } else Modifier))
            .then(if (twoDetent) Modifier else Modifier.drawWithContent { drawContent(); val d = stackDimState.value; if (d > 0f) drawRect(Color.Black.copy(alpha = d)) }),
        sheetState = state,
        shape = if (medium) RoundedCornerShape(38.dp) else if (twoDetent) RectangleShape else RoundedCornerShape(topStart = 38.dp, topEnd = 38.dp),
        containerColor = if (twoDetent) Color.Transparent else background,
        contentColor = Sys.label,
        scrimColor = if (nested) Color.Transparent else Color.Black.copy(alpha = sheetDim(dark)),
        tonalElevation = 0.dp,
        dragHandle = if (grabber && !twoDetent) ({ SheetGrabber() }) else null,
        contentWindowInsets = { WindowInsets(0, 0, 0, 0) },
        // Asked for by itself, below: from Android 13 on Material's own is ahead
        // of every handler in the sheet, and Back on a page pushed in Settings
        // closed Settings (postmortem 495).
        properties = androidx.compose.material3.ModalBottomSheetProperties(shouldDismissOnBackPress = false),
    ) {
        val column = this
        BackHandler {
            if (twoDetent && state.currentValue == SheetValue.Expanded) scope.launch { state.partialExpand() }
            else if (held.mayClose()) scope.launch { state.hide() }.invokeOnCompletion { if (!state.isVisible) onDismiss() }
        }
        DialogBarGlyphs(dark)
        KeyboardAsLeft()
        SheetInside(grabber, medium, floating, floatingFill, background) {
            // The fixed height goes on the content: on the sheet itself it
            // broke the anchors and the sheet sat at the top of the screen.
            if (medium) Column(Modifier.height(mediumHeight - if (grabber) 14.dp else 0.dp)) { content() }
            else if (twoDetent) {
                val placed = remember { arrayOfNulls<LayoutCoordinates>(1) }
                val windowHeight = window.height.toFloat()
                val clipShapePath = remember { Path() }
                LaunchedEffect(state) {
                    if (!sheetTop.floatValue.isNaN()) return@LaunchedEffect
                    val baseTop = snapshotFlow {
                        val c = placed[0]?.takeIf { it.isAttached } ?: return@snapshotFlow null
                        val off = runCatching { state.requireOffset() }.getOrNull() ?: return@snapshotFlow null
                        c.positionInWindow().y - off
                    }.first { it != null }
                    if (baseTop != null && sheetTop.floatValue.isNaN()) {
                        sheetTop.floatValue = baseTop
                    }
                }
                Column(
                    Modifier.onPlaced { coords ->
                        placed[0] = coords
                        sheetHeight.floatValue = coords.size.height.toFloat()
                        if (sheetTop.floatValue.isNaN() && coords.isAttached) {
                            val off = runCatching { state.requireOffset() }.getOrNull()
                            if (off != null) sheetTop.floatValue = coords.positionInWindow().y - off
                        }
                    }.drawWithContent {
                        // Reading the offset subscribes this draw to the drag.
                        runCatching { state.requireOffset() }.getOrNull()
                        val top = placed[0]?.takeIf { it.isAttached }?.positionInWindow()?.y ?: 0f
                        val shown = (windowHeight - top - inset.toPx()).coerceAtLeast(0f)
                        val cardH = minOf(size.height, shown)
                        val topR = 38.dp.toPx()
                        val botR = bottomCornerState.value.toPx()
                        clipShapePath.reset()
                        clipShapePath.addRoundRect(
                            androidx.compose.ui.geometry.RoundRect(
                                left = 0f,
                                top = 0f,
                                right = size.width,
                                bottom = cardH,
                                topLeftCornerRadius = androidx.compose.ui.geometry.CornerRadius(topR, topR),
                                topRightCornerRadius = androidx.compose.ui.geometry.CornerRadius(topR, topR),
                                bottomRightCornerRadius = androidx.compose.ui.geometry.CornerRadius(botR, botR),
                                bottomLeftCornerRadius = androidx.compose.ui.geometry.CornerRadius(botR, botR),
                            ),
                        )
                        clipPath(clipShapePath) {
                            drawRect(cardFillState.value)
                            this@drawWithContent.drawContent()
                            // Dark glass has a 1pt light rim (measured (78,81,89)
                            // at the edge); it fades as the card docks.
                            if (dark && inset > 0.dp) drawPath(clipShapePath, Color(0xFF4A4D55).copy(alpha = inset / 8.dp), style = Stroke(2.dp.toPx()))
                            val d = stackDimState.value
                            if (d > 0f) drawRect(Color.Black.copy(alpha = d))
                        }
                    }
                        // A short list still rests at iOS's medium height (empty
                        // below), and keeps M3's partial detent, which it drops
                        // for a sheet under half the screen.
                        .heightIn(min = mediumHeight + 16.dp),
                ) {
                    if (grabber) SheetGrabber()
                    content()
                }
            }
            else column.content()
        }
    }
}

/** iOS's regular horizontal size class: a window 600dp wide or more (a
 *  tablet, an open foldable), the width the chats list splits at. Read
 *  from the configuration, which follows the window as a foldable opens.
 *  Not the width alone: a phone held sideways is 600dp wide and more, and
 *  turning it swapped the chats list for the split view and the Computer
 *  sheet for a cover, building their pages anew, so the full-screen
 *  computer screen closed as the phone turned and its rotate button
 *  turned it back upright (Discord: fengweilin). A phone stays compact
 *  either way, as an iPhone does. */
@Composable
fun isRegularWidth(): Boolean {
    val c = androidx.compose.ui.platform.LocalConfiguration.current
    return c.screenWidthDp >= 600 && c.smallestScreenWidthDp >= 600
}

/** A full-screen cover: slides up over everything, back closes it.
 *  [darkTop]/[darkBottom]: the cover is black under that system bar (a
 *  photo, a camera), so its glyphs are light in either theme.
 *  [inPage]: in the page's own window where that will do, as sheets are;
 *  one with a video or a camera of its own keeps a window ([PageCover]). */
@Composable
fun FullScreenCover(visible: Boolean, onDismiss: () -> Unit, darkTop: Boolean = false, darkBottom: Boolean = darkTop, inPage: Boolean = false, content: @Composable () -> Unit) {
    if (!visible) return
    val view = androidx.compose.ui.platform.LocalView.current
    val host = remember(view) { if (inPage && view.hasWindowFocus()) PageLayers.host(view) else null }
    if (host != null) return PageCover(host, onDismiss, darkTop, darkBottom, content)
    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false)) {
        BackHandler(onBack = onDismiss)
        val dark = LocalDark.current
        DialogBarGlyphs(dark || darkTop, dark || darkBottom)
        KeyboardAsLeft()
        // Its own window, like a sheet: no blurring of the page underneath.
        CompositionLocalProvider(LocalHaze provides null) { AtTextSize { Box(Modifier.fillMaxSize()) { content() } } }
    }
}

// MARK: - ContentUnavailableView

@Composable
fun ContentUnavailable(
    title: String,
    symbol: String? = null,
    description: String? = null,
    modifier: Modifier = Modifier,
    actions: (@Composable ColumnScope.() -> Unit)? = null,
) {
    Column(
        modifier.fillMaxWidth().padding(horizontal = 32.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        if (symbol != null) {
            Sym(symbol, 46.dp, Sys.secondaryLabel)
            Spacer(Modifier.height(12.dp))
        }
        T(title, IosFont.title2.bold, Sys.label, align = TextAlign.Center)
        if (description != null) {
            // Measured: the description takes RootView's foreground, not
            // secondaryLabel; 28pt from title top to description top.
            Spacer(Modifier.height(2.dp))
            T(description, IosFont.subheadline.pitch(20.sp), Theme.Text.primary, align = TextAlign.Center)
        }
        if (actions != null) {
            Spacer(Modifier.height(20.dp))
            actions()
        }
    }
}

// MARK: - Buttons

/** `.buttonStyle(.borderedProminent)`: accent fill, the inherited foreground. */
@Composable
fun ProminentButton(
    modifier: Modifier = Modifier,
    radius: Dp = 14.dp,
    height: Dp = 50.dp,
    enabled: Boolean = true,
    color: Color = Theme.accent,
    padding: Dp = 16.dp,
    onClick: () -> Unit,
    content: @Composable RowScope.() -> Unit,
) {
    Row(
        modifier.height(height).clip(RoundedCornerShape(radius)).background(if (enabled) color else Sys.fill)
            .pressable(enabled) { onClick() }.padding(horizontal = padding),
        horizontalArrangement = Arrangement.Center,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        // On the graphite accent: Magpie's --on-accent (white light, near-black dark).
        val fg = if (color == Theme.accent) Theme.Palette.primaryForeground else Theme.Text.primary
        CompositionLocalProvider(LocalContentColor provides if (enabled) fg else Sys.tertiaryLabel) { content() }
    }
}

/** `.buttonStyle(.bordered)`: a tinted fill at low opacity. */
@Composable
fun BorderedButton(
    text: String,
    modifier: Modifier = Modifier,
    tint: Color = Theme.accent,
    /** The title's colour: the tint, unless the view inherits a foreground (RootView's). */
    label: Color = tint,
    fill: Float = 0.15f,
    onClick: () -> Unit,
) {
    Box(
        modifier.clip(CircleShape).background(tint.copy(alpha = fill)).pressable { onClick() }
            .padding(horizontal = 14.dp, vertical = 7.dp),
        contentAlignment = Alignment.Center,
    ) { T(text, IosFont.subheadline.medium, label) }
}

/**
 * A bare `Button("…")` in ContentUnavailableView's actions: no fill, 15pt, the
 * view's inherited foreground. Measured on iOS: its cap top sits 38pt below the
 * description's, 2pt closer than the 20pt actions spacer leaves.
 */
@Composable
fun UnavailableActionButton(text: String, onClick: () -> Unit) {
    Box(Modifier.offset(y = (-2).dp).pressable { onClick() }) {
        T(text, IosFont.subheadline.pitch(20.sp), Theme.Text.primary)
    }
}

/** `Label(title, systemImage:)`: symbol then text, 8pt apart. */
@Composable
fun IosLabel(text: String, symbol: String, style: TextStyle = IosFont.body, color: Color = Color.Unspecified, listRow: Boolean = false) {
    if (listRow) {
        // A `Label` as a List row: the icon centred in a leading column and
        // the title on the row's text inset. Measured on Settings' Add a
        // Device: the plus 17pt wide from 3.3pt in, the title 40.7pt in.
        Row(verticalAlignment = Alignment.CenterVertically) {
            // The glyph overhangs; the row keeps the title's height.
            Box(Modifier.width(23.6.dp).height(20.dp), contentAlignment = Alignment.Center) {
                Sym(symbol, 20.6.dp, color, Modifier.wrapContentSize(unbounded = true))
            }
            Spacer(Modifier.width(17.1.dp))
            T(text, style, color, maxLines = 1)
        }
        return
    }
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Sym(symbol, style, color)
        T(text, style, color, maxLines = 1)
    }
}

/** A 1px hairline (`Divider()`). */
@Composable
fun Hairline(modifier: Modifier = Modifier, color: Color = Sys.separator) =
    Box(modifier.fillMaxWidth().height(0.5.dp).background(color))

/**
 * A plain `List` row separator on iOS 26: a full point thick but faint
 * (measured #E8E8E8 on white), inset to the row's leading and trailing
 * content edges.
 */
@Composable
fun ListSeparator(modifier: Modifier = Modifier) =
    Box(modifier.fillMaxWidth().height(1.dp).background(if (LocalDark.current) Color.White.copy(alpha = 0.11f) else Color.Black.copy(alpha = 0.09f)))

/**
 * The chevron a `NavigationLink` adds to a List row: 7.3×11.7pt, a 1.9pt
 * round-capped stroke in tertiaryLabel, 2pt inside the trailing inset.
 */
@Composable
fun DisclosureChevron(modifier: Modifier = Modifier, color: Color = Sys.tertiaryLabel) {
    androidx.compose.foundation.Canvas(modifier.padding(end = 2.dp).size(width = 7.3.dp, height = 11.7.dp)) {
        val w = 1.9.dp.toPx()
        val h = w / 2
        val path = androidx.compose.ui.graphics.Path().apply {
            moveTo(h, h); lineTo(size.width - h, size.height / 2); lineTo(h, size.height - h)
        }
        drawPath(path, color, style = androidx.compose.ui.graphics.drawscope.Stroke(w, cap = androidx.compose.ui.graphics.StrokeCap.Round, join = androidx.compose.ui.graphics.StrokeJoin.Round))
    }
}


// MARK: - Bottom safe area

/**
 * iOS's bottom safe area on a Face ID iPhone is 34pt (the home indicator);
 * Android's gesture bar reserves 24dp. Chrome pinned to the bottom (the
 * composer, the desktop key bar, sheet lists) sits on iOS's 34pt, or on the
 * real inset when that is larger (three-button navigation). Keyboard insets
 * still win: an `imePadding()` before or after consumes this one.
 */
val iosBottomInsets: androidx.compose.foundation.layout.WindowInsets
    @Composable get() = androidx.compose.foundation.layout.WindowInsets.navigationBars
        .union(androidx.compose.foundation.layout.WindowInsets(bottom = 34.dp))

fun Modifier.iosBottomSafeArea(): Modifier = composed { this.windowInsetsPadding(iosBottomInsets) }

/** The same inset as a value, for content padding. */
val iosBottomInset: androidx.compose.ui.unit.Dp
    @Composable get() = iosBottomInsets.asPaddingValues().calculateBottomPadding()
