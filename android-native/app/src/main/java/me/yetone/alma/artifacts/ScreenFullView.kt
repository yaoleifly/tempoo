// The computer's screen filling the phone: the one page that turns with it. A
// desktop is wider than it is tall, so the phone on its side shows it at
// about twice the size the portrait tab can. Flat, it is a real full screen,
// as Yosei's (2026-12-06), the same as on iOS: no status bar or navigation
// bar, no band of buttons, the picture edge to edge, the camera over its
// top as over any full-screen picture. The bar (close, status, pointer mode, rotate, mic, keys) waits
// behind a small handle at the top and comes down over the picture when it
// is tapped or pulled; a tap anywhere else puts it away. A keyboard button
// sits in the bottom-left corner. Held half-open, the bar keeps its band.

package me.yetone.alma.artifacts

import me.yetone.alma.design.iosBottomSafeArea
import me.yetone.alma.design.iosBottomInset
import android.content.res.Configuration
import android.view.View
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.input.pointer.pointerInput
import kotlinx.coroutines.delay
import androidx.compose.foundation.combinedClickable
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.contextMenuAnchor
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.medium
import me.yetone.alma.design.semibold
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.OrientationLock

@Composable
fun ScreenFullView(live: ScreenLiveModel, onClose: () -> Unit) {
    // `.preferredColorScheme(.dark)`
    CompositionLocalProvider(LocalDark provides true) {
        ScreenFullBody(live, onClose)
    }
}

@Composable
private fun ScreenFullBody(live: ScreenLiveModel, onClose: () -> Unit) {
    val landscape = LocalConfiguration.current.orientation == Configuration.ORIENTATION_LANDSCAPE
    var zoom by remember { mutableStateOf(PageZoom()) }
    /** The lid's picture room, for the laptop deck's zoom. */
    val lidGeometry = remember { ScreenLidGeometry() }
    /** The key bar as it was last left (shut until first opened), as on iOS. */
    var keysRemembered by remember { mutableStateOf(me.yetone.alma.support.Defaults.bool("screen.keysShown")) }
    /** Held half-open: chosen this visit only; null = the laptop's keys. */
    var tabletopKeys by remember { mutableStateOf<Boolean?>(null) }
    /** Tap the status pill: codec, frame rate and path instead of just the rate. */
    var linkDetail by remember { mutableStateOf(false) }
    /** The sheet choosing the whole screen or one window. */
    var picking by remember { mutableStateOf(false) }
    /** The \u2026 button's Session sheet. */
    var sessionShown by remember { mutableStateOf(false) }
    val game = ScreenGameMode.current
    /** A foldable propped half open on a desk: the computer's screen on the
     *  upper half and the keys on the lower one, like a laptop. */
    val tabletop = me.yetone.alma.support.LocalFold.current?.takeIf { it.tabletop }
    // Flat: as last left. Held half-open the keys are the laptop's.
    // Flat, also while the phone's keyboard or local input bar is up.
    val showsKeys = if (tabletop != null) tabletopKeys ?: true else keysRemembered || live.anyKeyboardShown
    /** A tablet or a foldable: the window turns with the device and has
     *  room either way, so no rotate button. Not the width: a phone held
     *  sideways is 600dp wide and more, and lost the button that turns it
     *  back (iOS asks the size class, compact on a phone either way). */
    val regular = LocalConfiguration.current.smallestScreenWidthDp >= 600 || OrientationLock.turnsFreely
    val windowHeight = androidx.compose.ui.platform.LocalWindowInfo.current.containerSize.height
    val density = androidx.compose.ui.platform.LocalDensity.current
    val dictating = live.dictation.state != Dictation.State.Idle
    /** Held half-open with the deck out: the deck has the pointer mode
     *  (its trackpad) and the mic, so the top bar leaves them out. */
    val lidBar = tabletop != null && showsKeys && live.bound
    /** Flat, not held half-open: the picture has the whole screen and the
     *  bar hides behind its handle. */
    val flat = tabletop == null
    /** The bar is over the picture: put down by hand, or while there is no
     *  picture to cover (connecting, an error: the status and Close matter). */
    val chromeUp = live.fullBarShown || !live.hasPicture
    /** Fitting the phone: the Mac's display is made at the whole screen's
     *  shape, and the keys float over its bottom. */
    val fits = ScreenFitPhone.on && live.phoneDisplayOffered
    /** The keys-and-trackpad panel can be had: a phone upright, flat. */
    val panelFits = live.bound && !landscape && !regular && tabletop == null
    /** The panel is switched on (the keys bar's laptop button) and can be:
     *  a computer's keys and a trackpad of its own under the picture. */
    val panelOn = ScreenPointerMode.keysPad && ScreenPointerMode.mouse && panelFits
    /** The keys bar floats over the page's bottom, the picture keeping its
     *  size under it: fitting the phone, or with the panel above it. */
    val barFloats = fits || panelOn
    /** Before the first picture, the page works out the room its stage
     *  will tell the Mac (the first socket asks with it): fitting the
     *  phone, flat, nothing under the picture. Not for the trackpad or
     *  the panel under it (mouse mode upright), whose room waits on the
     *  keys bar: the room remembered for this window asks then. */
    val firstRoom = ScreenFitPhone.on && flat && !live.hasPicture &&
        !(ScreenPointerMode.mouse && !landscape && (ScreenPointerMode.pad || (ScreenPointerMode.keysPad && showsKeys)))
    LaunchedEffect(flat) { if (!flat) live.fullBarShown = false }

    DisposableEffect(live) {
        live.retain()
        OrientationLock.allow(OrientationLock.base)
        onDispose {
            live.release()
            // Fallback for a dismissal that did not come through close().
            OrientationLock.allow(OrientationLock.base)
        }
    }
    LaunchedEffect(Unit) {
        if (DevFlags.screenLandscape) {
            delay(1200)
            OrientationLock.pin(OrientationLock.Mask.Landscape, OrientationLock.Mask.LandscapeRight)
        }
    }
    LaunchedEffect(Unit) {
        if (DevFlags.dictationSample) {
            delay(2500)
            live.dictation.startSample()
        }
    }
    LaunchedEffect(Unit) {
        if (DevFlags.screenWindows.isNotEmpty() && DevFlags.screenFull) {
            delay(1500)
            picking = true
        }
    }
    LaunchedEffect(Unit) {
        if (DevFlags.clipboardSample) {
            delay(3000)
            live.debugReceive(JsonValue.of("type" to "clipboard", "text" to "Copied on the Mac, now on the phone"))
        }
    }
    // Flat, nothing of the phone's own over the picture; a swipe from an
    // edge shows the system's bars for a moment.
    SystemBarsHidden(status = landscape || flat, navigation = flat)

    /** The rotate button, for a phone with its rotation lock on (it never
     *  turns by itself then). Sideways pins landscape until it is pressed
     *  again; upright hands the choice back to the phone. */
    fun turn() {
        Haptics.selection()
        if (OrientationLock.isSideways) {
            OrientationLock.pin(OrientationLock.Mask.AllButUpsideDown, OrientationLock.Mask.Portrait)
        } else {
            OrientationLock.pin(OrientationLock.Mask.Landscape, OrientationLock.Mask.LandscapeRight)
        }
    }

    /** Hand the orientation back before the cover goes: pinned sideways by
     *  the rotate button, a phone upright under its rotation lock turns the
     *  chat beneath upright during the dismissal; otherwise it simply
     *  follows the phone. */
    fun close() {
        Haptics.selection()
        live.fullBarShown = false
        live.setLocalInput(false)
        OrientationLock.allow(OrientationLock.base)
        onClose()
    }

    fun setKeys(shown: Boolean) {
        if (tabletop != null) tabletopKeys = shown
        else { keysRemembered = shown; me.yetone.alma.support.Defaults.set("screen.keysShown", shown) }
    }

    /** Where the top bar's band ends (dp from the screen's top edge). */
    var barBottom by remember { mutableStateOf(0f) }
    /** The top of the keys floating over the picture, in the window (dp). */
    var rowTop by remember { mutableStateOf<Float?>(null) }
    /** The picture area's top in the window (dp), to read the keys bar's top in it. */
    var roomTop by remember { mutableStateOf(0f) }
    /** The keys bar's laptop button: the panel on (with the pointer's mouse
     *  mode, the phone's keyboard put down: the panel's keys are the
     *  keyboard) or off. */
    fun toggleKeysPad() {
        if (panelOn) {
            ScreenPointerMode.showKeysPad(false)
            return
        }
        live.setKeyboard(false)
        live.setLocalInput(false)
        if (!ScreenPointerMode.mouse) ScreenPointerMode.toggle(live)
        ScreenPointerMode.showKeysPad(true)
    }
    val keysPadSwitch = if (panelFits) ScreenKeysPadSwitch(panelOn) { toggleKeysPad() } else null

    /** Keys and keyboard go together, back to the corner button. */
    fun hideKeys() {
        live.setKeyboard(false)
        live.setLocalInput(false)
        setKeys(false)
    }

    val topBar: @Composable (Modifier) -> Unit = { barModifier ->
        // MARK: Top bar
        // A band of its own across the top, just under the status bar; the
        // picture (the lid, the keys) has everything below its bottom edge,
        // whatever the insets. Floating over the picture, the bar sat right
        // over the Mac's menu bar and Chrome's tabs (iOS photo, a Duo half
        // folded, 2026-11-29 21:45). Tabletop with the keys out, the bar is
        // the lid's top band, as on iOS: close and the status at the left,
        // the toggles at the right, the band never under 44 (photo, a Duo
        // half folded, 2026-11-30 15:25).
        val lidBar = tabletop != null && showsKeys
        Row(
            Modifier.fillMaxWidth().testTag("screen.topBar")
                .then(barModifier)
                .then(if (lidBar) Modifier.heightIn(min = 44.dp) else Modifier)
                .padding(horizontal = Theme.Spacing.gutter, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            ChromeCircle("xmark", "Close") { close() }

            // The status takes the room the buttons leave, centred in it,
            // and gives way first: measured before the buttons after it, a
            // long status (an error, the link detail) took the whole row
            // upright and squeezed the buttons on its right out of sight.
            Box(Modifier.weight(1f), contentAlignment = if (lidBar) Alignment.CenterStart else Alignment.Center) {
                // Whole or not at all, as on iOS: upright, the bar's buttons
                // leave it a few letters, and a glass bead holding only the
                // dot read as a button squashed to a point (Discord:
                // SayaGoodBye, Android 7.07). The session sheet keeps the
                // link; zoomed in, the bead keeps its 1×.
                val pill: @Composable (Boolean) -> Unit = { words ->
                    Row(
                        Modifier.testTag("screen.status").widthIn(max = 520.dp).height(30.dp).floatingChrome(CircleShape, tint = OverBlackGlass).padding(horizontal = 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Box(Modifier.size(6.dp).clip(CircleShape).background(if (live.bound) Theme.accent else Theme.Text.tertiary))
                        if (words) ScreenStatusText(live, linkDetail, { linkDetail = !linkDetail }, primaryOnNotice = false)
                        if (zoom.scale > 1) {
                            Box(
                                Modifier.clickable(remember { MutableInteractionSource() }, null) {
                                    Haptics.selection()
                                    if (live.scaleMode == ScreenScaleMode.Fit) zoom = PageZoom() else live.resetZoom()
                                },
                            ) { T("1×", IosFont.footnote.medium, Theme.Text.primary) }
                        }
                    }
                }
                FirstThatFits({ pill(true) }, { if (zoom.scale > 1) pill(false) })
            }

            if (live.windowsSupported) {
                ScreenTargetPill(
                    live,
                    modifier = Modifier.floatingChrome(CircleShape, tint = OverBlackGlass),
                    height = 30.dp,
                    onChrome = true,
                    compact = !landscape,
                ) { picking = true }
            } else if (live.displays.size > 1) {
                ScreenDisplayMenu(live, side = 30.dp, modifier = Modifier.floatingChrome(CircleShape, tint = OverBlackGlass))
            }
            if (live.bound && live.workspaces.size > 1) {
                ScreenWorkspaceMenu(live, side = 30.dp, floating = true, modifier = Modifier.floatingChrome(CircleShape, tint = OverBlackGlass))
            }

            if (live.hasPicture && !lidBar) {
                // Long press: the trackpad under the picture, back after its ×.
                val modeAnchor = me.yetone.alma.design.rememberContextMenuAnchor()
                var modeMenu by remember { mutableStateOf(false) }
                ChromeCircle(
                    pointerModeSymbol(ScreenPointerMode.mouse),
                    pointerModeLabel(ScreenPointerMode.mouse),
                    tint = if (ScreenPointerMode.mouse) Theme.accent else Theme.Text.primary,
                    modifier = Modifier.contextMenuAnchor(modeAnchor),
                    onLongClick = {
                        Haptics.impact(Haptics.Impact.Medium)
                        modeMenu = true
                    },
                ) {
                    Haptics.selection()
                    ScreenPointerMode.toggle(live)
                }
                me.yetone.alma.design.IosContextMenu(
                    modeMenu, { modeMenu = false },
                    listOf(me.yetone.alma.design.MenuItem("Trackpad", symbol = "rectangle.and.hand.point.up.left", checked = ScreenPointerMode.pad) {
                        ScreenPointerMode.showPad(!ScreenPointerMode.pad)
                    }),
                    modeAnchor, previewShape = CircleShape, menuCentered = true,
                ) {
                    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        Sym(pointerModeSymbol(ScreenPointerMode.mouse), IosFont.footnote.semibold,
                            if (ScreenPointerMode.mouse) Theme.accent else Theme.Text.primary)
                    }
                }

                // Display scaling mode: tap cycles Fit → Fill → 1:1; long press picks directly.
                val scaleAnchor = me.yetone.alma.design.rememberContextMenuAnchor()
                var scaleMenu by remember { mutableStateOf(false) }
                val scaleMode = live.scaleMode
                val scaleTint = if (scaleMode != ScreenScaleMode.Fit) Theme.accent else Theme.Text.primary
                Box(
                    Modifier.size(30.dp).floatingChrome(CircleShape, tint = OverBlackGlass)
                        .contextMenuAnchor(scaleAnchor)
                        .combinedClickable(
                            remember { MutableInteractionSource() },
                            null,
                            onLongClick = {
                                Haptics.impact(Haptics.Impact.Medium)
                                scaleMenu = true
                            },
                            onClick = {
                                Haptics.selection()
                                live.cycleScaleMode()
                            },
                        )
                        .semanticsLabel("Display Mode, ${me.yetone.alma.support.L10n.tr(scaleMode.title)}")
                        .testTag("screen.scaleMode"),
                    contentAlignment = Alignment.Center,
                ) {
                    if (scaleMode.symbol != null) {
                        Sym(scaleMode.symbol, IosFont.footnote.semibold, scaleTint)
                    } else {
                        T("1:1", IosFont.caption2.semibold, scaleTint, maxLines = 1)
                    }
                }
                me.yetone.alma.design.IosContextMenu(
                    scaleMenu, { scaleMenu = false },
                    ScreenScaleMode.entries.map { m ->
                        me.yetone.alma.design.MenuItem(m.title, checked = m == scaleMode) {
                            Haptics.selection()
                            live.setScaleMode(m)
                        }
                    },
                    scaleAnchor, previewShape = CircleShape, menuCentered = true,
                ) {
                    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        if (scaleMode.symbol != null) {
                            Sym(scaleMode.symbol, IosFont.footnote.semibold, scaleTint)
                        } else {
                            T("1:1", IosFont.caption2.semibold, scaleTint, maxLines = 1)
                        }
                    }
                }
            }

            if (!regular) {
                ChromeCircle(
                    if (landscape) "rectangle.portrait.rotate" else "rectangle.landscape.rotate",
                    if (landscape) "Turn upright" else "Turn sideways",
                ) { turn() }
            }

            if (!lidBar) ScreenMicButton(live, prominent = true, modifier = Modifier.floatingChrome(CircleShape, tint = OverBlackGlass))

            val keysAnchor = me.yetone.alma.design.rememberContextMenuAnchor()
            var keysMenu by remember { mutableStateOf(false) }
            val keysSymbol = if (showsKeys) "keyboard.chevron.compact.down" else "keyboard"
            val keysInk = if (live.bound) Theme.Text.primary else Theme.Text.tertiary
            Box(
                Modifier.size(30.dp).floatingChrome(CircleShape, tint = OverBlackGlass)
                    .contextMenuAnchor(keysAnchor)
                    .combinedClickable(
                        remember { MutableInteractionSource() },
                        null,
                        enabled = live.bound,
                        onLongClick = {
                            Haptics.impact(Haptics.Impact.Medium)
                            keysMenu = true
                        },
                        onClick = {
                            Haptics.selection()
                            if (showsKeys) {
                                live.setKeyboard(false)
                                live.setLocalInput(false)
                            }
                            setKeys(!showsKeys)
                            if (flat) live.fullBarShown = false
                        },
                    )
                    .semanticsLabel(if (showsKeys) "Hide keys" else "Show keys"),
                contentAlignment = Alignment.Center,
            ) {
                Sym(keysSymbol, IosFont.footnote.semibold, keysInk)
            }
            me.yetone.alma.design.IosContextMenu(
                keysMenu, { keysMenu = false },
                listOf(
                    me.yetone.alma.design.MenuItem(
                        if (live.localInputShown) "Hide Local Input" else "Local Input",
                        symbol = "text.cursor",
                        checked = live.localInputShown,
                    ) {
                        Haptics.selection()
                        setKeys(true)
                        live.toggleLocalInput()
                        if (flat) live.fullBarShown = false
                    },
                ),
                keysAnchor, previewShape = CircleShape, menuCentered = true,
            ) {
                Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                    Sym(keysSymbol, IosFont.footnote.semibold, keysInk)
                }
            }

            // Everything about the session in one sheet, as Yosei's 会话
            // (and iOS's ScreenSessionSheet).
            ChromeCircle("ellipsis", "Session", modifier = Modifier.testTag("screen.more")) {
                Haptics.selection()
                sessionShown = true
            }
        }
    }

    Box(Modifier.fillMaxSize().background(Color.Black)) {
    Column(Modifier.fillMaxSize()) {
        // Held half-open, the bar has a band of its own across the top, just
        // under the status bar; the lid has everything below its bottom edge.
        // Floating over the picture, the bar sat right over the Mac's menu
        // bar and Chrome's tabs (iOS photo, a Duo half folded, 2026-11-29
        // 21:45). Flat, it floats over the picture, put away (below).
        if (!flat) {
            topBar(
                Modifier.onSizeChanged { barBottom = with(density) { it.height.toDp().value } }
                    .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal)),
            )
        }

        // MARK: Picture
        // Flat, the whole screen but the camera's cutout: under a cutout at
        // the top (over the Mac's menu bar the camera hid a menu opened
        // there and its buttons; Discord: Been, iOS photo 2026-12-08), clear
        // of one at the side sideways. Only the cutout, not the status bar's
        // inset: that left a black band across the top. Held half-open,
        // from the top bar's bottom edge: the picture area
        // (ScreenPictureArea) has what the bar leaves.
        androidx.compose.foundation.layout.BoxWithConstraints(
            Modifier.weight(1f).fillMaxWidth()
                .then(if (flat) Modifier.windowInsetsPadding(WindowInsets.displayCutout.only(WindowInsetsSides.Horizontal + WindowInsetsSides.Top)) else Modifier)
                .testTag("screen.pictureArea")
                .onGloballyPositioned { roomTop = it.positionInWindow().y / density.density },
        ) {
            // Upright in mouse mode: the picture on top and a trackpad
            // between it and the keys (Discord: 羡鱼). Zoomed, the picture
            // takes the room back; the stage itself stays a trackpad too.
            // Whoever draws the pointer, as on iOS: a computer whose picture
            // keeps its own cursor (Linux on Wayland, an older one) never
            // says `pointer` {phone: true}, and the pad never came.
            val ds = live.displaySize
            val aspect = if (ds.width > 0 && ds.height > 0) ds.width / ds.height
            else live.frame?.let { it.width.toFloat() / maxOf(it.height, 1) } ?: (16f / 9f)
            lidGeometry.room = androidx.compose.ui.geometry.Size(maxWidth.value, maxHeight.value)
            lidGeometry.aspect = aspect
            // Fitting the phone the picture is laid out to the room as it
            // was before the keyboard came up (same width, the tallest), and
            // a zoom stays in the split: the whole room would make the Mac's
            // display again at its shape.
            // The keys bar rides on the keyboard (imePadding below): the room
            // as it is with the keyboard down. Showing or hiding the bar
            // moves the picture, the keyboard doesn't. (The tallest room yet
            // kept the bar-less one, and left the pad 140 less the bar: a
            // sliver.)
            // (Fitting the phone, flat, the keys float over the picture:
            // the room never changes for them.)
            val imeLift = if (live.bound && showsKeys && tabletop == null && !barFloats)
                // Less the navigation bar the band already stood on.
                with(density) { (WindowInsets.ime.getBottom(density) - WindowInsets.navigationBars.getBottom(density)).coerceAtLeast(0).toDp().value } else 0f
            val steadyHeight = maxHeight.value + imeLift
            // The keys-and-trackpad panel: keys sized to the screen, and laid
            // out down to where the keys row rests (the bar floats over the
            // page's bottom): the more keys, local input or the phone's
            // keyboard coming up never reshape it, nor the Mac's display.
            val panelKeys = ScreenLaptopMetrics.panel(maxWidth.value,
                ScreenLaptopMetrics.panelKeyHeight(with(density) { windowHeight.toDp().value }))
            val panelFloor = maxHeight.value - with(density) { WindowInsets.navigationBars.getBottom(density).toDp().value } -
                4f - ScreenQuick.HEIGHT.value
            val stacked = if (panelOn && showsKeys && live.hasPicture)
                ScreenPictureArea.stacked(maxWidth.value, 0f, panelFloor, panelKeys.keysHeight, if (fits) null else aspect)
            else null
            val split = stacked ?: if (ScreenPointerMode.mouse && ScreenPointerMode.pad && live.hasPicture &&
                !landscape && tabletop == null && (fits || (zoom.scale <= 1f && live.scaleMode == ScreenScaleMode.Fit))
            ) {
                if (fits) ScreenPictureArea.fitted(maxWidth.value, maxHeight.value, steadyHeight, 0f)
                else ScreenPictureArea.shaped(maxWidth.value, maxHeight.value, aspect)
            } else null
            var lastSplit by remember { mutableStateOf(split) }
            if (split?.padHeight != null && split.keysTop == null) lastSplit = split
            var lastPanel by remember { mutableStateOf(stacked) }
            if (stacked != null) lastPanel = stacked
            LaunchedEffect(split) {
                android.util.Log.i("Alma", "screen picture area: " + (split?.let {
                    "picture 0,${it.pictureTop.toInt()} ${maxWidth.value.toInt()}×${it.pictureHeight.toInt()}" +
                        (it.keysTop?.let { k -> " keys 0,${k.toInt()} ${maxWidth.value.toInt()}×${panelKeys.keysHeight.toInt()}" } ?: "") + " pad " +
                        (it.padHeight?.let { h -> "${ScreenPictureArea.GAP.toInt()},${it.belowTop.toInt()} ${(maxWidth.value - 2 * ScreenPictureArea.GAP).toInt()}×${h.toInt()}" } ?: "none")
                } ?: "page 0,0 ${maxWidth.value.toInt()}×${maxHeight.value.toInt()}") + " in ${maxWidth.value.toInt()}×${maxHeight.value.toInt()} lift ${imeLift.toInt()}" + if (fits) " fitted" else "")
            }
            val roomWidth = maxWidth.value
            // Same node either way, only its height changes: the picture is
            // never rebuilt as the pad comes and goes.
            // Fitting the phone, the Mac's display is made at what shows: clear
            // of the sides' insets too (the top bar is above this room and
            // the keys bar below it), so no bar covers the Mac's menu bar
            // or Dock (iOS photo, a Duo half folded, 2026-11-30).
            Box(Modifier.fillMaxWidth().then(
                if (split != null) Modifier.padding(top = split.pictureTop.dp).height(split.pictureHeight.dp)
                else if (fits || firstRoom) Modifier.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal)).fillMaxSize()
                else Modifier.fillMaxSize(),
            )) {
                // The page's room, the keyboard down: the shape the Mac is
                // asked for (a split's picture is its own room).
                ScreenContent(
                    live, zoom, restHeight = if (split == null) steadyHeight else null, firstRoom = firstRoom,
                    coverTop = if (barFloats && flat && live.bound && showsKeys) rowTop else null,
                ) { zoom = it }
                // The window orb: on the whole desktop of a computer that
                // takes its asks, the picture flat and unlocked.
                androidx.compose.animation.AnimatedVisibility(
                    live.windowOrbSupported && live.window == null && live.hasPicture && !live.locked && tabletop == null,
                    enter = fadeIn(androidx.compose.animation.core.tween(250, easing = Motion.enter)),
                    exit = fadeOut(androidx.compose.animation.core.tween(200, easing = Motion.enter)),
                ) { ScreenWindowOrbLayer(live) }
            }
            // The panel: the computer's keys under the picture and a
            // trackpad of its own under them. The phone's keyboard up (the
            // bar's button) puts the keys away and the pad moves into their
            // place, down to the keys bar over the keyboard: typing on the
            // phone keeps a trackpad. The picture stays where it was.
            val typing = live.anyKeyboardShown
            val typingPad = if (typing) stacked?.let { s -> rowTop?.let { s.typingPad(it - roomTop) } } else null
            androidx.compose.animation.AnimatedVisibility(
                stacked != null && !typing,
                enter = fadeIn(Motion.snappy()),
                exit = fadeOut(Motion.snappy()),
            ) {
                val s = stacked ?: lastPanel
                val keysTop = s?.keysTop
                if (s != null && keysTop != null) {
                    val side = (roomWidth - panelKeys.keyboardWidth) / 2
                    Box(Modifier.padding(start = side.dp, top = keysTop.dp).testTag("screen.panelKeys")) {
                        ScreenLaptopKeyboard(live, panelKeys)
                    }
                }
            }
            val padRect = stacked?.let { s ->
                if (!typing) s.padHeight?.let { s.belowTop to it }
                else typingPad?.let { h -> s.keysTop?.let { it to h } }
            }
            var lastPadRect by remember { mutableStateOf(padRect) }
            if (padRect != null) lastPadRect = padRect
            androidx.compose.animation.AnimatedVisibility(
                padRect != null,
                enter = fadeIn(Motion.snappy()),
                exit = fadeOut(Motion.snappy()),
            ) {
                val s = stacked ?: lastPanel
                val rect = padRect ?: lastPadRect
                if (s != null && rect != null) {
                    val (padTop, padHeight) = rect
                    val side = (roomWidth - panelKeys.keyboardWidth) / 2
                    val picture = androidx.compose.ui.geometry.Size(roomWidth, s.pictureHeight)
                    Box(Modifier.fillMaxSize()) {
                        val shape = androidx.compose.foundation.shape.RoundedCornerShape(14.dp)
                        Box(
                            Modifier.padding(start = side.dp, top = padTop.dp)
                                .size(panelKeys.keyboardWidth.dp, padHeight.dp)
                                .clip(shape)
                                .background(Theme.Deck.pad.value, shape)
                                .border(1.dp, Theme.Deck.padEdge.value, shape)
                                .testTag("screen.trackpad")
                                .semanticsLabel("Trackpad"),
                        ) {
                            // One finger moves the pointer, a tap clicks, two
                            // fingers tap a right-click and slide to scroll,
                            // hold then slide drags; a pinch zooms nothing.
                            ScreenTrackpad(
                                live = live,
                                size = picture,
                                viewport = picture,
                                zoom = PageZoom(),
                                onZoom = {},
                                modifier = Modifier.fillMaxSize(),
                            )
                            if (live.displaySize.width > 0f) {
                                ScreenScrollStrip(live, live.displaySize.width / roomWidth, Modifier.align(Alignment.CenterEnd))
                            }
                        }
                    }
                }
            }
            androidx.compose.animation.AnimatedVisibility(split?.padHeight != null && split.keysTop == null, enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
                val s = split?.takeIf { it.padHeight != null && it.keysTop == null } ?: lastSplit
                val padHeight = s?.padHeight
                if (s != null && padHeight != null) {
                    val shape = androidx.compose.foundation.shape.RoundedCornerShape(12.dp)
                    val picture = androidx.compose.ui.geometry.Size(roomWidth, s.pictureHeight)
                    Box(
                        Modifier.padding(start = ScreenPictureArea.GAP.dp, top = s.belowTop.dp)
                            .size((roomWidth - 2 * ScreenPictureArea.GAP).dp, padHeight.dp)
                            .clip(shape)
                            .background(Theme.Surface.composer.copy(alpha = 0.55f), shape)
                            .border(1.dp, Theme.Surface.separator.copy(alpha = 0.6f), shape),
                    ) {
                        ScreenTrackpad(
                            live = live,
                            size = picture,
                            viewport = picture,
                            zoom = PageZoom(),
                            // A pinch on the pad zooms nothing: the pad is for the pointer.
                            onZoom = {},
                            modifier = Modifier.fillMaxSize(),
                        )
                        // Its right edge scrolls, as a laptop trackpad's
                        // edge or the computer's scrollbar (Discord: 羡鱼).
                        if (live.displaySize.width > 0f) {
                            ScreenScrollStrip(live, live.displaySize.width / roomWidth, Modifier.align(Alignment.CenterEnd))
                        }
                        // Shuts the pad: the picture takes its room.
                        Box(
                            Modifier.align(Alignment.TopStart).size(36.dp)
                                .clickable(remember { MutableInteractionSource() }, null) {
                                    Haptics.selection()
                                    ScreenPointerMode.showPad(false)
                                }
                                .semanticsLabel("Hide trackpad")
                                .testTag("screen.trackpadClose"),
                            contentAlignment = Alignment.Center,
                        ) { Sym("xmark", IosFont.caption2.semibold, Theme.Text.tertiary) }
                    }
                }
            }
            if (live.bound && !showsKeys) {
                // Keys hidden (landscape): the words float over the picture.
                androidx.compose.animation.AnimatedVisibility(
                    visible = dictating,
                    modifier = Modifier.align(Alignment.BottomCenter),
                    enter = fadeIn(Motion.snappy()) + slideInVertically(Motion.snappyOffset) { it },
                    exit = fadeOut(Motion.snappy()) + slideOutVertically(Motion.snappyOffset) { it },
                ) {
                    DictationPill(
                        live.dictation,
                        onSend = { live.type(it) },
                        prominent = true,
                        modifier = Modifier.padding(horizontal = Theme.Spacing.gutter).padding(bottom = 8.dp)
                            .floatingChrome(CircleShape),
                    )
                }
            }
        }

        if (tabletop != null && showsKeys) {
            // Below the fold: the keys at its top edge, the rest of the
            // lower half the keyboard's own surface, as a laptop's deck. The
            // lid above is the picture area's, from the top bar's bottom edge.
            val lid = with(density) { ScreenPictureArea.lid(barBottom, tabletop.bounds.top.toDp().value, tabletop.bounds.bottom.toDp().value) }
            val page = with(density) { windowHeight.toDp().value }
            val lidBottom = lid.pictureTop + lid.pictureHeight
            LaunchedEffect(lid, page) {
                android.util.Log.i("Alma", "screen picture area: lid 0,${lid.pictureTop.toInt()} ×${lid.pictureHeight.toInt()} keys from ${lid.belowTop.toInt()} in ${page.toInt()}")
            }
            Column(
                Modifier.fillMaxWidth().height((page - lidBottom).coerceAtLeast(0f).dp).background(Theme.Surface.background)
                    .padding(top = (lid.belowTop - lidBottom).dp),
            ) {
                if (live.bound) {
                    ScreenLaptopDeck(
                        live, lidGeometry, zoom, onZoom = { zoom = it },
                        bottomInset = with(density) { WindowInsets.navigationBars.getBottom(density).toDp().value },
                        onControl = { picking = true },
                        onLeave = { Haptics.selection(); tabletopKeys = false },
                        onClose = { close() },
                    )
                }
            }
        } else if (live.bound && showsKeys && !barFloats) {
            Box(Modifier.imePadding().padding(start = 8.dp, end = 8.dp, top = 6.dp, bottom = 4.dp)
                .windowInsetsPadding(WindowInsets.navigationBars.only(WindowInsetsSides.Bottom))) {
                ScreenKeyboardBar(live, onHide = { hideKeys() }, keysPad = keysPadSwitch)
            }
        }
    }
    if (flat && live.bound && showsKeys && barFloats) {
        // Fitting the phone, or under the keys-and-trackpad panel, the keys
        // (and the keyboard under them) float over the picture, which keeps
        // its size.
        Box(
            Modifier.align(Alignment.BottomCenter).imePadding()
                .windowInsetsPadding(WindowInsets.navigationBars.only(WindowInsetsSides.Bottom))
                .padding(start = 8.dp, end = 8.dp, bottom = 4.dp)
                .onGloballyPositioned { rowTop = it.positionInWindow().y / density.density },
        ) { ScreenKeyboardBar(live, onHide = { hideKeys() }, keysPad = keysPadSwitch) }
    }
    if (flat && live.fullBarShown && live.hasPicture) {
        // A tap beside the bar puts it away, as any menu's would.
        Box(Modifier.fillMaxSize().clickable(remember { MutableInteractionSource() }, null) { live.fullBarShown = false })
    }
    if (flat) {
        Column(
            Modifier.align(Alignment.TopCenter).fillMaxWidth()
                .windowInsetsPadding(WindowInsets.displayCutout.only(WindowInsetsSides.Top)),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            // The handle stays over the bar while it is down: the same tap
            // puts it back. With no picture yet the bar is simply there.
            if (live.hasPicture) {
                ControlsHandle(
                    live.fullBarShown,
                    onShow = { if (!live.fullBarShown) { Haptics.selection(); live.fullBarShown = true } },
                    onHide = { live.fullBarShown = false },
                )
            }
            AnimatedVisibility(
                chromeUp,
                enter = slideInVertically(androidx.compose.animation.core.tween(260, easing = Motion.enter)) { -it } +
                    fadeIn(androidx.compose.animation.core.tween(260, easing = Motion.enter)),
                exit = slideOutVertically(androidx.compose.animation.core.tween(200, easing = Motion.enter)) { -it } +
                    fadeOut(androidx.compose.animation.core.tween(200, easing = Motion.enter)),
            ) {
                topBar(
                    Modifier.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal))
                        .then(if (live.hasPicture) Modifier else Modifier.padding(top = 6.dp))
                        .swipeUp { live.fullBarShown = false },
                )
            }
        }
    }
    // The bottom-left corner, flat with the keys put away: a Close always in
    // sight (the bar's waits behind the handle; an open Duo showed the
    // picture with no way out to be seen, photo 2026-12-10 19:59), and the
    // keyboard button under it: the keys and the phone's keyboard come up
    // together.
    val cornerEnter = fadeIn(androidx.compose.animation.core.tween(200, easing = Motion.enter)) +
        androidx.compose.animation.scaleIn(androidx.compose.animation.core.tween(200, easing = Motion.enter), initialScale = 0.92f,
            transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0f, 1f))
    val cornerExit = fadeOut(androidx.compose.animation.core.tween(150, easing = Motion.enter))
    Column(
        Modifier.align(Alignment.BottomStart)
            .windowInsetsPadding(WindowInsets.displayCutout.only(WindowInsetsSides.Start))
            .padding(start = 14.dp, bottom = 8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        AnimatedVisibility(
            flat && live.hasPicture && !showsKeys && !live.fullBarShown && !live.anyKeyboardShown && game != ScreenGameMode.Keys,
            enter = cornerEnter,
            exit = cornerExit,
        ) {
            Box(
                Modifier.size(36.dp).floatingChrome(CircleShape, tint = OverBlackGlass)
                    .clickable(remember { MutableInteractionSource() }, null) { close() }
                    .semanticsLabel("Close")
                    .testTag("screen.floatingClose"),
                contentAlignment = Alignment.Center,
            ) { Sym("xmark", IosFont.footnote.semibold, Theme.Text.primary) }
        }
        AnimatedVisibility(
            flat && live.bound && live.hasPicture && !showsKeys && !live.fullBarShown && !dictating &&
                !live.locked && !live.unlockAtComputer && game != ScreenGameMode.Keys,
            enter = cornerEnter,
            exit = cornerExit,
        ) {
            Box(
                Modifier.size(36.dp).floatingChrome(CircleShape, tint = OverBlackGlass)
                    .clickable(remember { MutableInteractionSource() }, null) {
                        Haptics.selection()
                        setKeys(true)
                        // The panel's keys are the keyboard: the phone's
                        // stays down, the bar's button brings it.
                        if (!panelOn) live.setKeyboard(true)
                    }
                    .semanticsLabel("Keyboard")
                    .testTag("screen.keyboardButton"),
                contentAlignment = Alignment.Center,
            ) { Sym("keyboard", IosFont.footnote.semibold, Theme.Text.primary) }
        }
    }
    // Games: held keys over the picture, or a controller's note while none
    // is connected. Out of the way of typing.
    val gameShown = live.bound && live.hasPicture && !live.anyKeyboardShown && !showsKeys
    AnimatedVisibility(
        gameShown && game == ScreenGameMode.Keys,
        modifier = Modifier.align(Alignment.BottomCenter)
            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal + WindowInsetsSides.Bottom)),
        enter = fadeIn(androidx.compose.animation.core.tween(200, easing = Motion.enter)),
        exit = fadeOut(androidx.compose.animation.core.tween(150, easing = Motion.enter)),
    ) { ScreenGamePad(live) }
    AnimatedVisibility(
        gameShown && game == ScreenGameMode.Controller && !ScreenGameController.connected,
        modifier = Modifier.align(Alignment.BottomCenter)
            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom)).padding(bottom = 28.dp),
        enter = fadeIn(androidx.compose.animation.core.tween(200, easing = Motion.enter)),
        exit = fadeOut(androidx.compose.animation.core.tween(150, easing = Motion.enter)),
    ) { ScreenGameControllerChip() }
    val controllerOn = game == ScreenGameMode.Controller && live.bound
    DisposableEffect(controllerOn) {
        if (controllerOn) ScreenGameController.start(live)
        onDispose { ScreenGameController.stop() }
    }
    }
    if (sessionShown) ScreenSessionSheet(live, onDismiss = { sessionShown = false }, onControl = { picking = true }, onDisconnect = { close() })
    if (picking) ScreenTargetSheet(live) { picking = false }
    if (live.windowWallOn) ScreenTargetSheet(live, wall = true) { live.closeWindowWall() }
}

/** The first of [primary] and [fallback] that fits the width whole, as
 *  SwiftUI's ViewThatFits: measured loose, so a Text never ellipsizes. */
@Composable
private fun FirstThatFits(primary: @Composable () -> Unit, fallback: @Composable () -> Unit) {
    androidx.compose.ui.layout.SubcomposeLayout { constraints ->
        val loose = constraints.copy(minWidth = 0, maxWidth = androidx.compose.ui.unit.Constraints.Infinity)
        var ps = subcompose("primary", primary).map { it.measure(loose) }
        if ((ps.maxOfOrNull { it.width } ?: 0) > constraints.maxWidth) {
            ps = subcompose("fallback", fallback).map { it.measure(loose) }
                .filter { it.width <= constraints.maxWidth }
        }
        val w = ps.maxOfOrNull { it.width } ?: 0
        val h = ps.maxOfOrNull { it.height } ?: 0
        layout(w.coerceAtLeast(constraints.minWidth), h.coerceIn(constraints.minHeight, constraints.maxHeight)) {
            ps.forEach { it.place(0, 0) }
        }
    }
}

/** Glass over the page's black backdrop: neutral (19,19,19) on iOS 26,
 *  not the bluish (30,33,38) it reads over the chat. */
private val OverBlackGlass = androidx.compose.ui.graphics.Color(0xFF131313)

/** A 30pt glass circle holding one glyph (close, rotate, keys). */
@Composable
private fun ChromeCircle(
    symbol: String, label: String, enabled: Boolean = true, tint: androidx.compose.ui.graphics.Color = Theme.Text.primary,
    modifier: Modifier = Modifier, onLongClick: (() -> Unit)? = null, onClick: () -> Unit,
) {
    Box(
        modifier.size(30.dp).floatingChrome(CircleShape, tint = OverBlackGlass)
            .combinedClickable(remember { MutableInteractionSource() }, null, enabled = enabled, onLongClick = onLongClick, onClick = onClick)
            .semanticsLabel(label),
        contentAlignment = Alignment.Center,
    ) {
        Box(Modifier.alpha(if (enabled) 1f else 0.4f)) {
            Sym(symbol, IosFont.footnote.semibold, tint)
        }
    }
}

/** `.statusBarHidden(_:)` and `.persistentSystemOverlays(.hidden)` for the
 *  cover's own window: hidden bars come back for a moment on a swipe from
 *  their edge. */
@Composable
private fun SystemBarsHidden(status: Boolean, navigation: Boolean) {
    val view = LocalView.current
    DisposableEffect(status, navigation, view) {
        val window = (view.parent as? DialogWindowProvider)?.window
            ?: (generateSequence(view as View?) { it.parent as? View }.mapNotNull { (it.parent as? DialogWindowProvider)?.window }.firstOrNull())
            // Not in a dialog of its own (a dev surface): the activity's.
            ?: generateSequence(view.context) { (it as? android.content.ContextWrapper)?.baseContext }
                .filterIsInstance<android.app.Activity>().firstOrNull()?.window
        val controller = window?.let { WindowCompat.getInsetsController(it, view) }
        controller?.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        if (status) controller?.hide(WindowInsetsCompat.Type.statusBars())
        else controller?.show(WindowInsetsCompat.Type.statusBars())
        if (navigation) controller?.hide(WindowInsetsCompat.Type.navigationBars())
        else controller?.show(WindowInsetsCompat.Type.navigationBars())
        onDispose { controller?.show(WindowInsetsCompat.Type.systemBars()) }
    }
}

/** Where the bar waits, put away: a small grabber at the top's middle, over
 *  the picture. A tap toggles the bar; a pull down shows it, up hides it. */
@Composable
private fun ControlsHandle(shown: Boolean, onShow: () -> Unit, onHide: () -> Unit) {
    Box(
        Modifier.size(120.dp, 26.dp)
            .pointerInput(Unit) {
                var total = 0f
                val slop = 6.dp.toPx()
                detectVerticalDragGestures(
                    onDragStart = { total = 0f },
                    onDragEnd = { if (total > slop) onShow() else if (total < -slop) onHide() },
                ) { _, dy -> total += dy }
            }
            .clickable(remember { MutableInteractionSource() }, null) { if (shown) onHide() else onShow() }
            .semanticsLabel(if (shown) "Hide Controls" else "Show Controls")
            .testTag("screen.controlsHandle"),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            Modifier.size(38.dp, 5.dp)
                .shadow(1.dp, CircleShape)
                .clip(CircleShape)
                .background(Color.White.copy(alpha = 0.55f))
                .border(0.5.dp, Color.Black.copy(alpha = 0.18f), CircleShape),
        )
    }
}

/** A swipe up on the bar puts it away. */
private fun Modifier.swipeUp(onSwipe: () -> Unit): Modifier = pointerInput(Unit) {
    var total = 0f
    val slop = 10.dp.toPx()
    detectVerticalDragGestures(
        onDragStart = { total = 0f },
        onDragEnd = { if (total < -slop) onSwipe() },
    ) { _, dy -> total += dy }
}
