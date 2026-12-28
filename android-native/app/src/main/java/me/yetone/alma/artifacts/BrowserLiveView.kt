// The Browser tab of the workspace sheet: the Mac's sidebar browser, live.
// An address bar on top, the streamed page in the middle (tap and drag
// land on the real page), and a small keyboard bar at the bottom for
// typing into whatever field the last tap focused.

package me.yetone.alma.artifacts

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.requiredSize
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.layout
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.unit.IntSize
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import me.yetone.alma.design.Ambient
import me.yetone.alma.design.BorderedButton
import me.yetone.alma.design.ContentUnavailable
import me.yetone.alma.design.Hairline
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.ambientLoop
import me.yetone.alma.design.medium
import me.yetone.alma.design.rememberAmbient
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import kotlin.math.roundToInt
import me.yetone.alma.design.iosBottomSafeArea

@Composable
fun BrowserLiveView(ws: WorkspaceModel) = BrowserLiveView(ws.browser, "/ws/iab/${ws.threadId}", chrome = false)

/** The page over any socket of this wire; `chrome`: a tab of the computer's
 *  own Chrome (the Remote Browser), for the empty states. */
@Composable
fun BrowserLiveView(live: BrowserLiveModel, path: String, chrome: Boolean) {

    var address by remember { mutableStateOf("") }
    var editingAddress by remember { mutableStateOf(false) }
    var typed by remember { mutableStateOf("") }
    val addressFocus = remember { FocusRequester() }
    val focusManager = LocalFocusManager.current
    /** Set by "+": focus the address bar when the new tab becomes active. */
    var focusOnNextTab by remember { mutableStateOf(false) }
    /** The local magnification of the streamed page (see `page`). */
    var zoom by remember { mutableStateOf(PageZoom()) }

    DisposableEffect(live) {
        live.retainPath(path)
        onDispose { live.release() }
    }
    LaunchedEffect(live.url) { if (!editingAddress) address = live.url }
    // A tab switch replaces whatever was being typed: the field is the
    // new tab's address, even mid-edit.
    var seenTab by remember { mutableStateOf(live.activeTabId) }
    LaunchedEffect(live.activeTabId) {
        if (seenTab == live.activeTabId) return@LaunchedEffect
        seenTab = live.activeTabId
        address = live.url
        // The "+" tab is on screen: put the caret in the address bar once
        // the page area has settled.
        if (!focusOnNextTab) return@LaunchedEffect
        focusOnNextTab = false
        delay(250)
        try { addressFocus.requestFocus() } catch (_: Throwable) {}
    }

    Column(Modifier.fillMaxSize()) {
        // MARK: Address bar
        Row(
            Modifier.fillMaxWidth().background(Theme.Surface.background)
                .padding(horizontal = Theme.Spacing.gutter, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            NavGlyph("chevron.left", enabled = live.bound) { Haptics.selection(); live.back() }
            NavGlyph("chevron.right", enabled = live.bound) { Haptics.selection(); live.forward() }

            Box(Modifier.weight(1f).height(36.dp)) {
                Row(
                    Modifier.fillMaxSize().clip(CircleShape).background(Theme.Surface.composer).padding(horizontal = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Sym(if (live.url.startsWith("https://")) "lock.fill" else "globe", IosFont.caption, Theme.Text.tertiary)
                    CapsuleTextField(
                        value = address,
                        onValueChange = { address = it },
                        placeholder = "Search or enter address",
                        modifier = Modifier.weight(1f).focusRequester(addressFocus).onFocusChanged { f ->
                            if (f.isFocused != editingAddress) {
                                editingAddress = f.isFocused
                                address = live.url
                            }
                        },
                        keyboardType = KeyboardType.Uri,
                        imeAction = ImeAction.Go,
                        onSubmit = {
                            editingAddress = false
                            Haptics.impact(Haptics.Impact.Light)
                            live.navigate(address)
                        },
                    )
                    if (editingAddress && address.isNotEmpty()) {
                        Box(Modifier.clickable(remember { MutableInteractionSource() }, null) { address = "" }) {
                            Sym("xmark.circle.fill", IosFont.subheadline, Theme.Text.tertiary)
                        }
                    }
                }
                // The host, centred, while the field isn't being edited.
                if (!editingAddress) {
                    Box(
                        Modifier.fillMaxSize().clip(CircleShape).background(Theme.Surface.composer)
                            .clickable(remember { MutableInteractionSource() }, null) {
                                try { addressFocus.requestFocus() } catch (_: Throwable) {}
                            }
                            .padding(horizontal = 28.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        T(
                            if (live.url.isEmpty()) "Search or enter address" else live.host,
                            IosFont.subheadline,
                            if (live.url.isEmpty()) Theme.Text.tertiary else Theme.Text.primary,
                            maxLines = 1,
                        )
                    }
                }
            }

            NavGlyph(if (live.loading) "xmark" else "arrow.clockwise", enabled = live.bound) {
                Haptics.selection()
                if (live.loading) live.key("Escape") else live.reload()
            }
        }
        Hairline(color = Theme.Surface.separator)
        if (live.tabs.isNotEmpty()) {
            WorkspaceTabStrip(
                tabs = live.tabs.map { StripTab(it.id, it.label, if (it.url.isEmpty()) "plus.square" else "globe", it.agent, it.loading) },
                activeId = live.activeTabId,
                onSelect = { live.viewTab(it) },
                onClose = { live.closeTab(it) },
                onAdd = {
                    live.newTab()
                    focusOnNextTab = true
                },
            )
            Hairline(color = Theme.Surface.separator)
        }
        // The computer's Chrome lays the page out at this room's size, so it
        // fills the phone. Not while the keyboard is up: the room it leaves
        // is the page's for a moment, not a new page size.
        val density = LocalDensity.current
        val imeUp = WindowInsets.ime.getBottom(density) > 0
        var room by remember { mutableStateOf(IntSize.Zero) }
        // The same with no keyboard up: a page keeps its size while one covers it.
        var settledRoom by remember { mutableStateOf(IntSize.Zero) }
        LaunchedEffect(room, imeUp, chrome) {
            if (imeUp || room.width <= 0) return@LaunchedEffect
            delay(300)
            settledRoom = room
            if (chrome) with(density) { live.setViewSize(room.width.toDp().value.roundToInt(), room.height.toDp().value.roundToInt()) }
        }
        Box(Modifier.weight(1f).fillMaxWidth().background(Theme.Surface.grouped).onSizeChanged { room = it }, contentAlignment = Alignment.TopCenter) {
            BrowserContent(path, chrome, live, if (settledRoom.width == room.width) settledRoom else room, zoom) { zoom = it }
            if (live.loading) LoadingHairline(Modifier.fillMaxWidth().height(2.dp))
            if (editingAddress) {
                RecentPages(address, live.url) { u ->
                    Haptics.impact(Haptics.Impact.Light)
                    editingAddress = false
                    address = u
                    focusManager.clearFocus()
                    live.navigate(u)
                }
            }
        }
        if (live.bound) {
            // MARK: Typing bar
            Column(Modifier.fillMaxWidth().background(Theme.Surface.background)) {
                Hairline(color = Theme.Surface.separator)
                Row(
                    Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    fun sendTyped() {
                        val text = typed
                        typed = ""
                        if (text.isEmpty()) return
                        Haptics.impact(Haptics.Impact.Light)
                        live.type(text)
                    }
                    NavGlyph("delete.left") {
                        Haptics.selection()
                        live.key("Backspace")
                    }
                    CapsuleTextField(
                        value = typed,
                        onValueChange = { typed = it },
                        placeholder = "Type into the page",
                        modifier = Modifier.weight(1f).height(36.dp).clip(CircleShape).background(Theme.Surface.composer).padding(horizontal = 12.dp),
                        imeAction = ImeAction.Send,
                        onSubmit = { sendTyped() },
                    )
                    NavGlyph(if (typed.isEmpty()) "return" else "arrow.up.circle.fill") {
                        Haptics.selection()
                        if (typed.isEmpty()) live.key("Enter") else sendTyped()
                    }
                }
            }
        }
    }
}

/** While the address is edited: the recent pages matching it (BrowserHistory). */
@Composable
private fun RecentPages(query: String, current: String, onOpen: (String) -> Unit) {
    val history = BrowserHistory.shared
    val rows = history.matches(query, current)
    if (rows.isEmpty()) return
    Column(Modifier.fillMaxSize().background(Theme.Surface.background).verticalScroll(rememberScrollState())) {
        for (v in rows) {
            Row(
                Modifier.fillMaxWidth().clickable { onOpen(v.url) }
                    .semantics { contentDescription = "browser.recent.row" }
                    .padding(start = Theme.Spacing.gutter, top = 10.dp, bottom = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Sym("clock", IosFont.caption, Theme.Text.tertiary)
                Column(Modifier.weight(1f)) {
                    T(v.title.ifEmpty { BrowserHistory.bare(v.url) }, IosFont.subheadline, Theme.Text.primary, maxLines = 1)
                    if (v.title.isNotEmpty()) T(BrowserHistory.bare(v.url), IosFont.caption, Theme.Text.tertiary, maxLines = 1)
                }
                Box(
                    Modifier.size(44.dp).clickable { history.forget(v.url) }.semantics { contentDescription = "Remove" },
                    contentAlignment = Alignment.Center,
                ) { Sym("xmark", IosFont.caption, Theme.Text.tertiary) }
            }
            Hairline(Modifier.padding(start = Theme.Spacing.gutter), color = Theme.Surface.separator)
        }
    }
}

@Composable
private fun BrowserContent(path: String, chrome: Boolean, live: BrowserLiveModel, room: IntSize, zoom: PageZoom, onZoom: (PageZoom) -> Unit) {
    val err = live.lastError
    when {
        !live.connected && err != null && live.frame == null -> Box(Modifier.fillMaxSize().iosBottomSafeArea(), contentAlignment = Alignment.Center) {
            ContentUnavailable("Couldn't reach the computer", "wifi.exclamationmark", err) {
                BorderedButton("Try Again") { live.connectPath(path) }
            }
        }
        !live.bound && live.activeTabIsBlank -> Box(Modifier.fillMaxSize().iosBottomSafeArea(), contentAlignment = Alignment.Center) {
            ContentUnavailable("New Tab", "plus.square", "Enter an address above to open it in this tab on your computer.")
        }
        // The tab exists on the Mac but its page is still mounting.
        !live.bound && live.activeTab != null -> Box(Modifier.fillMaxSize().iosBottomSafeArea(), contentAlignment = Alignment.Center) { Spinner() }
        !live.bound && chrome -> Box(Modifier.fillMaxSize().iosBottomSafeArea(), contentAlignment = Alignment.Center) {
            ContentUnavailable("Tab closed", "safari", err ?: "This tab is no longer open on the computer.")
        }
        !live.bound -> Box(Modifier.fillMaxSize().iosBottomSafeArea(), contentAlignment = Alignment.Center) {
            ContentUnavailable(
                "Browser is closed", "safari",
                "Enter an address above to open it in Alma's browser on your computer, or wait for Alma to browse.",
            )
        }
        live.hasFrame || live.videoTrack != null -> BrowserPage(live, room, zoom, onZoom)
        else -> Box(Modifier.fillMaxSize().iosBottomSafeArea(), contentAlignment = Alignment.Center) { Spinner() }
    }
}

/** The last JPEG, moved up by what the computer has not shown of the
 *  finger's scroll yet; where it is moved past its edge, the page's own
 *  top or bottom colour shows. */
private fun DrawScope.drawFrame(live: BrowserLiveModel) {
    val img = live.frame ?: return
    val fs = live.frameSize
    val k = if (fs.width > 0) size.width / fs.width else 1f
    val dy = (live.pageScroll.offset * k).roundToInt()
    live.frameEdges?.let { (top, bottom) ->
        if (dy > 0) drawRect(Color(bottom)) else if (dy < 0) drawRect(Color(top))
    }
    drawImage(
        img,
        dstOffset = IntOffset(0, -dy),
        dstSize = IntSize(size.width.roundToInt(), size.height.roundToInt()),
        filterQuality = FilterQuality.Low,
    )
}

/** The page: the WebRTC video once it has drawn a frame, the last JPEG
 *  until then (and again whenever the peer connection goes away). A pinch
 *  magnifies it in place, the way Safari does, so small type is readable
 *  without asking the Mac to change anything: the box keeps the page's
 *  aspect ratio, the layers inside grow with the zoom and slide under it,
 *  and the box clips them.
 *
 *  The box fits `room`: a page shaped unlike it (the desktop's sidebar
 *  browser, phone-shaped, on a tablet) is never taller than the room, which
 *  cut its bottom off. A keyboard covers the page's lower part instead of
 *  shrinking it. */
@Composable
private fun BrowserPage(live: BrowserLiveModel, room: IntSize, zoom: PageZoom, onZoom: (PageZoom) -> Unit) {
    val aspect = if (live.frameSize.width > 0 && live.frameSize.height > 0) live.frameSize.width / live.frameSize.height else 4f / 3f
    if (room.width <= 0 || room.height <= 0) return // not measured yet
    val box = if (room.width.toFloat() / room.height > aspect) IntSize((room.height * aspect).roundToInt(), room.height)
    else IntSize(room.width, (room.width / aspect).roundToInt())
    BoxWithConstraints(
        Modifier.clipToBounds().layout { page, constraints ->
            val p = page.measure(Constraints.fixed(box.width, box.height))
            layout(p.width, minOf(p.height, constraints.maxHeight)) { p.place(0, 0) }
        }.background(Theme.Surface.background),
    ) {
        val w = maxWidth
        val h = maxHeight
        LaunchedEffect(Unit) {
            // seedZoom
            if (DevFlags.browserZoom > 1 && zoom.scale == 1f) {
                val s = DevFlags.browserZoom.toFloat()
                onZoom(PageZoom(s, Offset(w.value * (1 - s) / 2, h.value * (1 - s) / 2)))
            }
        }
        Box(
            Modifier.zoomedLayer(zoom),
        ) {
            // The layers a zoom scales: the JPEG and the video, both filling
            // the frame they are given (the frame already has the page's aspect).
            // Drawn, not composed: a new frame and the page moving under the
            // finger (`pageScroll.offset`) only redraw this layer.
            if (!live.rtcActive) {
                Box(Modifier.fillMaxSize().drawBehind { drawFrame(live) })
            }
            live.videoTrack?.let { track ->
                androidx.compose.runtime.key(live.videoEpoch) {
                    RTCVideoSurface(track, { live.videoDrew() }, Modifier.fillMaxSize().alpha(if (live.rtcActive) 1f else 0f))
                }
            }
        }
        PageTouchSurface(
            size = Size(w.value, h.value),
            pageSize = live.frameSize,
            zoom = zoom,
            onZoom = onZoom,
            momentum = true,
            onEvent = { event ->
                when (event) {
                    is PageTouchSurface.Event.Tap -> {
                        Haptics.impact(Haptics.Impact.Light)
                        live.tap(event.at)
                    }
                    is PageTouchSurface.Event.Scroll -> live.scroll(event.at, event.by)
                    is PageTouchSurface.Event.LongPress,
                    is PageTouchSurface.Event.SelectStart,
                    is PageTouchSurface.Event.SelectMove,
                    is PageTouchSurface.Event.SelectEnd,
                    is PageTouchSurface.Event.MouseMove,
                    is PageTouchSurface.Event.MouseDown,
                    is PageTouchSurface.Event.MouseUp,
                    is PageTouchSurface.Event.MouseRight -> {}
                }
            },
            modifier = Modifier.fillMaxSize(),
        )
    }
}

/** The layers of a zoomed picture: the box's size times the zoom, its
 *  top-left corner at the zoom's offset (dp), inside a box of the
 *  original size that clips them. */
internal fun Modifier.zoomedLayer(zoom: PageZoom): Modifier = this.layout { measurable, constraints ->
    val pw = (constraints.maxWidth * zoom.scale).roundToInt()
    val ph = (constraints.maxHeight * zoom.scale).roundToInt()
    val p = measurable.measure(Constraints.fixed(pw, ph))
    layout(constraints.maxWidth, constraints.maxHeight) {
        p.place((zoom.offset.x * density).roundToInt(), (zoom.offset.y * density).roundToInt())
    }
}

/** A thin sweeping line while the page loads. */
@Composable
private fun LoadingHairline(modifier: Modifier) {
    val at = rememberAmbient(Ambient.Move)
    Box(modifier.clipToBounds()) {
        Box(
            Modifier.fillMaxWidth(0.35f).fillMaxHeight()
                .graphicsLayer { translationX = size.width / 0.35f * (-0.4f + 1.45f * ambientLoop(at.longValue, 1100)) }
                .clip(CircleShape).background(Theme.accent),
        )
    }
}

// MARK: - Shared pieces

/** `NavGlyphStyle` / `ScreenGlyphStyle`: a bare 36×36 glyph that dims while pressed. */
@Composable
internal fun NavGlyph(symbol: String, enabled: Boolean = true, contentDescription: String? = null, onClick: () -> Unit) {
    val source = remember { MutableInteractionSource() }
    val pressed by source.collectIsPressedAsState()
    Box(
        Modifier.size(36.dp).alpha(if (pressed) 0.5f else 1f)
            .clickable(source, null, enabled, onClick = onClick)
            .then(if (contentDescription != null) Modifier.semanticsLabel(contentDescription) else Modifier),
        contentAlignment = Alignment.Center,
    ) { Sym(symbol, IosFont.body.medium, if (enabled) Theme.Text.primary else Theme.Text.tertiary) }
}

internal fun Modifier.semanticsLabel(label: String): Modifier = this.semantics { contentDescription = label }

/** A one-line plain text field (no autocapitalization, no autocorrect)
 *  with a tertiary placeholder: SwiftUI's bare `TextField`. */
@Composable
internal fun CapsuleTextField(
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    modifier: Modifier = Modifier,
    style: TextStyle = IosFont.subheadline,
    keyboardType: KeyboardType = KeyboardType.Text,
    imeAction: ImeAction = ImeAction.Done,
    onSubmit: () -> Unit = {},
) {
    val color = Theme.Text.primary
    val placeholderColor = Sys.tertiaryLabel
    BasicTextField(
        value = value,
        onValueChange = onValueChange,
        modifier = modifier,
        singleLine = true,
        textStyle = style.copy(color = color),
        cursorBrush = SolidColor(Theme.accent),
        keyboardOptions = KeyboardOptions(
            capitalization = KeyboardCapitalization.None,
            autoCorrectEnabled = false,
            keyboardType = keyboardType,
            imeAction = imeAction,
        ),
        keyboardActions = KeyboardActions(onAny = { onSubmit() }),
        decorationBox = { inner ->
            Box(Modifier.fillMaxHeight(), contentAlignment = Alignment.CenterStart) {
                if (value.isEmpty()) T(placeholder, style, placeholderColor, maxLines = 1)
                inner()
            }
        },
    )
}
