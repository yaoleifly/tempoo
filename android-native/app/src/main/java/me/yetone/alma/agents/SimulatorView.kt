// The computer's iOS Simulators and Android emulators on the phone. The list says which ones the Mac
// has; picking one fills the whole phone with its screen — no bars, no
// status bar, system edge gestures deferred — because the point is to use
// the app inside it. The only Alma thing left is a small dot that can be
// dragged to either edge; tapping it brings up the panel with Home, the
// keyboard, a screenshot and the rarer switches.

package me.yetone.alma.agents

import android.annotation.SuppressLint
import android.content.Context
import android.content.Intent
import android.graphics.Bitmap
import android.net.Uri
import android.text.InputType
import android.view.KeyEvent
import android.view.View
import android.view.inputmethod.BaseInputConnection
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputConnection
import android.view.inputmethod.InputMethodManager
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.detectDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.isImeVisible
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.systemGestureExclusion
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.input.pointer.PointerId
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import java.io.File
import kotlin.math.roundToInt
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.artifacts.RTCVideoSurface
import me.yetone.alma.design.BorderedButton
import me.yetone.alma.design.ContentUnavailable
import me.yetone.alma.design.FullScreenCover
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosRow
import me.yetone.alma.design.IosSection
import me.yetone.alma.design.IosSheet
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Motion
import me.yetone.alma.design.NavBar
import me.yetone.alma.design.NavCircleButton
import me.yetone.alma.design.NavTitle
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.SwipeAction
import me.yetone.alma.design.SwipeRow
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.iosBottomSafeArea
import me.yetone.alma.design.pressable
import me.yetone.alma.design.semibold
import me.yetone.alma.relay.DirectRoad
import me.yetone.alma.relay.TunnelRoute
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.OrientationLock

// MARK: - Picker

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SimulatorPickerSheet(onDismiss: () -> Unit, onPick: (SimulatorDevice) -> Unit) {
    val app = LocalApp.current ?: return
    val scope = rememberCoroutineScope()
    var devices by remember { mutableStateOf<List<SimulatorDevice>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var refreshing by remember { mutableStateOf(false) }

    suspend fun load() {
        val backend = app.api?.backend ?: return
        try {
            devices = SimulatorAPI.list(backend)
            error = null
        } catch (e: Throwable) {
            if (e is kotlinx.coroutines.CancellationException) throw e
            error = me.yetone.alma.support.ErrorText.of(e, e.toString())
            if (devices == null) devices = emptyList()
        }
    }
    LaunchedEffect(Unit) { load() }

    IosSheet(onDismiss = onDismiss, background = Theme.Surface.grouped) {
        NavBar(
            title = { NavTitle("Simulators") },
            leading = { NavCircleButton("xmark", contentDescription = "Close") { onDismiss() } },
        )
        val list = devices
        Box(Modifier.fillMaxSize()) {
            when {
                list != null && list.isNotEmpty() -> PullToRefreshBox(
                    isRefreshing = refreshing,
                    onRefresh = {
                        refreshing = true
                        scope.launch { load(); refreshing = false }
                    },
                    modifier = Modifier.fillMaxSize(),
                ) {
                    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(top = 8.dp).iosBottomSafeArea()) {
                        for ((family, items) in groups(list)) {
                            IosSection(header = family) {
                                items.forEachIndexed { i, d ->
                                    PickerRow(d, separator = i < items.size - 1, onPick = onPick) {
                                        scope.launch {
                                            val backend = app.api?.backend ?: return@launch
                                            try { SimulatorAPI.shutdown(backend, d.udid) } catch (_: Throwable) {}
                                            load()
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
                list != null -> Box(Modifier.fillMaxSize().padding(bottom = 80.dp), contentAlignment = Alignment.Center) {
                    ContentUnavailable(
                        "No Simulators",
                        symbol = "iphone.slash",
                        description = error ?: "Install an iOS runtime in Xcode, or create an emulator in Android Studio on the computer. Other Android emulators don't show here yet.",
                    )
                }
                else -> Box(Modifier.fillMaxSize().padding(bottom = 80.dp), contentAlignment = Alignment.Center) { Spinner() }
            }
        }
    }
}

private fun groups(devices: List<SimulatorDevice>): List<Pair<String, List<SimulatorDevice>>> {
    val order = listOf("iPhone", "iPad", "Android")
    val grouped = devices.groupBy { if (it.family in order) it.family else "Other" }
    return (order + "Other").mapNotNull { k -> grouped[k]?.let { k to it } }
}

@Composable
private fun PickerRow(d: SimulatorDevice, separator: Boolean, onPick: (SimulatorDevice) -> Unit, onShutdown: () -> Unit) {
    val row = @Composable {
        IosRow(
            Modifier.background(Theme.Surface.cell),
            onClick = { Haptics.selection(); onPick(d) },
            separator = separator,
            contentPadding = androidx.compose.foundation.layout.PaddingValues(horizontal = 16.dp, vertical = 11.dp),
        ) {
            Box(Modifier.width(28.dp), contentAlignment = Alignment.Center) { Sym(d.symbol, IosFont.title3, Theme.Text.secondary) }
            Spacer(Modifier.width(12.dp))
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                T(d.name, IosFont.body, Theme.Text.primary, maxLines = 1)
                if (d.runtime.isNotEmpty()) T(d.runtime, IosFont.caption, Theme.Text.secondary, maxLines = 1)
            }
            if (d.booted) {
                Spacer(Modifier.width(12.dp))
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                    Box(Modifier.size(7.dp).clip(CircleShape).background(Theme.Status.done))
                    T("Running", IosFont.caption, Theme.Text.secondary, maxLines = 1)
                }
            }
        }
    }
    if (d.booted) {
        SwipeRow(trailing = listOf(SwipeAction("Shut Down", "power", Sys.red) { onShutdown() }), fullSwipe = false, always = true) { row() }
    } else {
        row()
    }
}

// MARK: - Launcher

/** The picker's and the picked simulator's presentation state, held by the
 *  screen that offers "Simulators" (the agents' home, an agent's chat). */
@Stable
class SimulatorLaunch {
    var pickerShown by mutableStateOf(false)
    var device by mutableStateOf<SimulatorDevice?>(null)
}

@Composable
fun rememberSimulatorLaunch(): SimulatorLaunch = remember { SimulatorLaunch() }

/**
 * The picker as a sheet and the picked simulator over everything: from the
 * agents' home and from an agent's chat alike. `devHook` takes
 * `ALMA_DEV_SIMULATOR` (a udid, or "list") for screenshot runs.
 */
@Composable
fun SimulatorLauncher(launch: SimulatorLaunch, devHook: Boolean = false) {
    val app = LocalApp.current ?: return
    val scope = rememberCoroutineScope()
    if (devHook) {
        LaunchedEffect(Unit) {
            val flag = DevFlags.simulator
            if (flag.isEmpty()) return@LaunchedEffect
            delay(2000)
            if (flag == "list") launch.pickerShown = true
            else launch.device = SimulatorDevice(udid = flag, name = "iPhone 17 Pro", state = "Booted", family = "iPhone")
        }
    }
    if (launch.pickerShown) {
        SimulatorPickerSheet(onDismiss = { launch.pickerShown = false }) { picked ->
            launch.pickerShown = false
            // A cover can't come up while the sheet is still going down.
            scope.launch {
                delay(450)
                launch.device = picked
            }
        }
    }
    val device = launch.device
    FullScreenCover(visible = device != null, onDismiss = { launch.device = null }, darkTop = true) {
        if (device != null) {
            androidx.compose.runtime.key(device.udid) {
                SimulatorFullView(app, device, onClose = { launch.device = null }, onSwitch = {
                    launch.device = null
                    scope.launch {
                        delay(450)
                        launch.pickerShown = true
                    }
                })
            }
        }
    }
}

// MARK: - Full screen

@Composable
fun SimulatorFullView(app: AppModel, device: SimulatorDevice, onClose: () -> Unit, onSwitch: () -> Unit) {
    // `.preferredColorScheme(.dark)`
    CompositionLocalProvider(LocalDark provides true) {
        SimulatorFullBody(app, device, onClose, onSwitch)
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SimulatorFullBody(app: AppModel, device: SimulatorDevice, onClose: () -> Unit, onSwitch: () -> Unit) {
    val live = remember(device.udid) { SimulatorLiveModel(app, device) }
    var panelShown by remember { mutableStateOf(DevFlags.simulatorPanel) }
    var typing by remember { mutableStateOf(false) }
    var dark by remember { mutableStateOf(false) }

    DisposableEffect(live) {
        OrientationLock.allow(OrientationLock.Mask.Portrait)
        live.start()
        onDispose {
            live.stop()
            OrientationLock.allow(OrientationLock.base)
        }
    }
    ImmersiveWindow()

    BoxWithConstraints(Modifier.fillMaxSize().background(Color.Black)) {
        val w = maxWidth
        val h = maxHeight
        Picture(live, Modifier.fillMaxSize())
        if (!live.hasPicture) {
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { Placeholder(live, onClose) }
        }
        if (typing) {
            SimulatorKeyInput(live, onResign = { typing = false })
        }
        if (panelShown) {
            Box(
                Modifier.fillMaxSize().clickable(remember { MutableInteractionSource() }, null) { panelShown = false },
            )
        }
        AnimatedVisibility(
            panelShown,
            Modifier.align(Alignment.BottomCenter),
            enter = slideInVertically(Motion.snappyOffset) { it } + fadeIn(),
            exit = slideOutVertically(Motion.snappyOffset) { it } + fadeOut(),
        ) {
            Box(Modifier.padding(start = 12.dp, end = 12.dp, bottom = 12.dp).iosBottomSafeArea()) {
                Panel(
                    app, live, typing, dark,
                    onClose = onClose,
                    onSwitch = onSwitch,
                    onTyping = { on ->
                        typing = on
                        if (on) panelShown = false
                    },
                    onDark = { d -> dark = d; live.appearance(d) },
                )
            }
        }
        Dot(w, h, panelShown) {
            Haptics.impact(Haptics.Impact.Light)
            panelShown = !panelShown
        }
    }
}

/** Status bar and navigation bar gone, swiped back in only for a moment:
 *  `.statusBarHidden(true)` and `.persistentSystemOverlays(.hidden)`. */
@Composable
private fun ImmersiveWindow() {
    val view = LocalView.current
    DisposableEffect(view) {
        val window = (view.parent as? DialogWindowProvider)?.window
            ?: generateSequence(view as View?) { it.parent as? View }.mapNotNull { (it.parent as? DialogWindowProvider)?.window }.firstOrNull()
            // A sheet in the page's own window: that one's bars.
            ?: (view.context as? android.app.Activity)?.window
        val controller = window?.let { WindowCompat.getInsetsController(it, view) }
        controller?.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        controller?.hide(WindowInsetsCompat.Type.systemBars())
        onDispose { controller?.show(WindowInsetsCompat.Type.systemBars()) }
    }
}

// MARK: Picture

@Composable
private fun Picture(live: SimulatorLiveModel, modifier: Modifier) {
    val frame = live.frame
    val s = live.screenSize
    val aspect = when {
        s.width > 0 && s.height > 0 -> s.width / s.height
        frame != null && frame.height > 0 -> frame.width.toFloat() / frame.height
        else -> 9f / 19.5f
    }
    BoxWithConstraints(modifier, contentAlignment = Alignment.Center) {
        // Aspect-fit inside the whole screen.
        val boxAspect = maxWidth.value / maxHeight.value.coerceAtLeast(1f)
        val (pw, ph) = if (aspect > boxAspect) maxWidth to (maxWidth / aspect) else (maxHeight * aspect) to maxHeight
        Box(Modifier.size(pw, ph)) {
            if (frame != null) {
                Image(
                    frame, null,
                    Modifier.fillMaxSize().alpha(if (live.rtcActive) 0f else 1f),
                    contentScale = ContentScale.FillBounds,
                    filterQuality = FilterQuality.Medium,
                )
            }
            val track = live.videoTrack
            if (track != null) {
                RTCVideoSurface(track, onFirstFrame = { live.videoReady = true }, modifier = Modifier.fillMaxSize().alpha(if (live.rtcActive) 1f else 0f))
            }
            SimulatorTouchSurface(Modifier.fillMaxSize()) { phase, p, p2 -> live.touch(phase, p, p2) }
        }
    }
}

@Composable
private fun Placeholder(live: SimulatorLiveModel, onClose: () -> Unit) {
    val ink = Color.White.copy(alpha = 0.75f)
    Column(
        Modifier.padding(32.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        if (live.state == "gone" || live.state == "error") {
            Sym("iphone.slash", IosFont.largeTitle, ink)
            T(
                if (live.state == "gone") "The simulator shut down" else (live.lastError ?: "Something went wrong"),
                IosFont.callout, ink, align = TextAlign.Center,
            )
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                BorderedButton("Close", tint = Color.White) { onClose() }
                BorderedButton("Try Again") { live.reconnect() }
            }
        } else {
            // `ProgressView().controlSize(.large)`
            Spinner(37.dp, ink)
            T(
                when (live.state) {
                    "booting" -> "Starting ${live.device.name}…"
                    "waiting" -> "Waiting for the screen…"
                    else -> "Connecting…"
                },
                IosFont.callout, ink, align = TextAlign.Center,
            )
            // No picture yet: the way out is right here, not behind the dot.
            BorderedButton("Cancel", Modifier.padding(top = 4.dp), tint = Color.White) { onClose() }
        }
    }
}

// MARK: Dot

@Composable
private fun Dot(width: Dp, height: Dp, panelShown: Boolean, onTap: () -> Unit) {
    val d = 40.dp
    val inset = 6.dp
    val density = LocalDensity.current
    /** The dot's resting place: a side and a height (fraction of the screen). */
    var right by remember { mutableStateOf(true) }
    var fy by remember { mutableFloatStateOf(0.32f) }
    var drag by remember { mutableStateOf(Offset.Zero) }
    var dragging by remember { mutableStateOf(false) }
    val wPx = with(density) { width.toPx() }
    val hPx = with(density) { height.toPx() }
    val dPx = with(density) { d.toPx() }
    val insetPx = with(density) { inset.toPx() }
    val restX = if (right) wPx - dPx - insetPx else insetPx
    val restY = (hPx * fy).coerceIn(dPx, (hPx - dPx).coerceAtLeast(dPx)) - dPx / 2
    val x by animateFloatAsState(restX, if (dragging) androidx.compose.animation.core.snap() else Motion.snappy(), label = "dotX")
    val y by animateFloatAsState(restY, if (dragging) androidx.compose.animation.core.snap() else Motion.snappy(), label = "dotY")
    val tap by rememberUpdatedState(onTap)
    Box(
        Modifier
            .offset { IntOffset((x + drag.x).roundToInt(), (y + drag.y).roundToInt()) }
            .size(d)
            .alpha(if (panelShown || dragging) 1f else 0.7f)
            .floatingChrome(CircleShape)
            .clip(CircleShape)
            .background(Color.Black.copy(alpha = 0.35f))
            .pointerInput(Unit) { detectTapGestures { tap() } }
            .pointerInput(wPx, hPx) {
                detectDragGestures(
                    onDragStart = { dragging = true },
                    onDragEnd = {
                        val cx = restX + drag.x + dPx / 2
                        val cy = restY + drag.y + dPx / 2
                        right = cx > wPx / 2
                        fy = (cy / hPx.coerceAtLeast(1f)).coerceIn(0.08f, 0.92f)
                        drag = Offset.Zero
                        dragging = false
                    },
                    onDragCancel = { drag = Offset.Zero; dragging = false },
                ) { change, amount ->
                    change.consume()
                    drag += amount
                }
            },
        contentAlignment = Alignment.Center,
    ) {
        Sym(if (panelShown) "xmark" else "circle.grid.2x2.fill", 15.dp, Color.White, contentDescription = "Simulator controls")
    }
}

// MARK: Panel

@Composable
private fun Panel(
    app: AppModel,
    live: SimulatorLiveModel,
    typing: Boolean,
    dark: Boolean,
    onClose: () -> Unit,
    onSwitch: () -> Unit,
    onTyping: (Boolean) -> Unit,
    onDark: (Boolean) -> Unit,
) {
    val context = LocalContext.current
    val android = live.device.android
    val routeWord = when (app.route) {
        TunnelRoute.Direct -> when (app.road) {
            DirectRoad.Tailscale -> "Tailscale"
            DirectRoad.Vpn -> "Direct over VPN"
            DirectRoad.Internet -> "Direct over the internet"
            else -> "Local network"
        }
        TunnelRoute.Relay -> "Relay"
        null -> "Offline"
    }
    val status = buildList {
        add(app.pairing?.title ?: "Mac")
        add(routeWord)
        // An idle simulator draws nothing, so "0 fps" would only alarm.
        if (live.hasPicture && live.fps > 0) add("${live.fps} fps")
    }.joinToString(" · ")

    Column(
        Modifier.fillMaxWidth()
            .floatingChrome(RoundedCornerShape(26.dp))
            // Taps inside the panel stay in it (the backdrop closes it).
            .clickable(remember { MutableInteractionSource() }, null) {}
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Sym(live.device.symbol, 17.dp, Theme.Text.secondary)
            Spacer(Modifier.width(10.dp))
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
                T(live.device.name, IosFont.subheadline.semibold, Theme.Text.primary, maxLines = 1)
                T(status, IosFont.caption.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1)
            }
            Spacer(Modifier.width(10.dp))
            // `.bordered` + `.buttonBorderShape(.circle)`
            Box(
                Modifier.size(34.dp).clip(CircleShape).background(Sys.fill).pressable { onClose() },
                contentAlignment = Alignment.Center,
            ) { Sym("xmark", 15.dp, Theme.accent, contentDescription = "Exit") }
        }
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            if (android) BigButton("Back", "chevron.backward") { live.button("back") }
            BigButton("Home", "circle") { live.button("home") }
            BigButton("Keyboard", if (typing) "keyboard.chevron.compact.down" else "keyboard") { onTyping(!typing) }
            val frame = live.frame
            BigButton("Screenshot", "camera", enabled = frame != null) {
                frame?.let { shareScreenshot(context, it.asAndroidBitmap(), live.device.name) }
            }
        }
        Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Chip("Switch", "arrow.left.arrow.right") { onSwitch() }
            Chip(if (android) "Recents" else "App Switcher", "square.stack") { live.button("switcher") }
            Chip(if (android) "Power" else "Lock", if (android) "power" else "lock") { live.button("lock") }
            Chip("Volume Up", "speaker.plus") { live.button("volumeUp") }
            Chip("Volume Down", "speaker.minus") { live.button("volumeDown") }
            Chip("Rotate", "rotate.left") { live.rotate() }
            if (!android) Chip("Shake", "iphone.radiowaves.left.and.right") { live.shake() }
            Chip(if (dark) "Light" else "Dark", if (dark) "sun.max" else "moon") { onDark(!dark) }
            if (!android) Chip("Siri", "mic") { live.button("siri") }
        }
    }
}

@Composable
private fun RowScope.BigButton(title: String, symbol: String, enabled: Boolean = true, action: () -> Unit) {
    Column(
        Modifier.weight(1f).heightIn(min = 62.dp)
            .clip(RoundedCornerShape(16.dp))
            .background(Color.White.copy(alpha = 0.08f))
            .alpha(if (enabled) 1f else 0.4f)
            .pressable(enabled) {
                Haptics.impact(Haptics.Impact.Light)
                action()
            },
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterVertically),
    ) {
        Sym(symbol, IosFont.title3, Theme.Text.primary)
        T(title, IosFont.caption, Theme.Text.primary, maxLines = 1)
    }
}

@Composable
private fun Chip(title: String, symbol: String, action: () -> Unit) {
    Row(
        Modifier.clip(CircleShape).background(Color.White.copy(alpha = 0.08f))
            .pressable {
                Haptics.selection()
                action()
            }
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Sym(symbol, IosFont.footnote, Theme.Text.primary)
        T(title, IosFont.footnote, Theme.Text.primary, maxLines = 1)
    }
}

/** ShareLink with the frame: a PNG through the share sheet. */
private fun shareScreenshot(context: Context, image: Bitmap, name: String) {
    val uri: Uri? = try {
        val dir = File(context.cacheDir, "share").apply { mkdirs() }
        val file = File(dir, "${name.replace('/', '-')}.png")
        file.outputStream().use { image.compress(Bitmap.CompressFormat.PNG, 100, it) }
        androidx.core.content.FileProvider.getUriForFile(context, context.packageName + ".files", file)
    } catch (_: Exception) {
        null
    }
    if (uri == null) return
    val send = Intent(Intent.ACTION_SEND).setType("image/png")
        .putExtra(Intent.EXTRA_STREAM, uri)
        .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    runCatching { context.startActivity(Intent.createChooser(send, name).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
}

// MARK: - Touch

/**
 * The simulator's screen under the finger: the first finger down is the
 * simulator's finger, sent as fractions of this view's bounds. Up to two
 * fingers. The simulator takes one or two fingers that come and go
 * together, so once a second finger lands the touch is a pair until either
 * lifts, and the rest of the gesture is dropped.
 */
@Composable
private fun SimulatorTouchSurface(modifier: Modifier, onTouch: (String, Offset, Offset?) -> Unit) {
    val touch by rememberUpdatedState(onTouch)
    Box(
        modifier
            // `.defersSystemGestures(on: .all)`: the edges belong to the simulator.
            .systemGestureExclusion()
            .pointerInput(Unit) {
                awaitEachGesture {
                    val w = size.width.toFloat().coerceAtLeast(1f)
                    val h = size.height.toFloat().coerceAtLeast(1f)
                    fun frac(p: Offset) = Offset(p.x / w, p.y / h)
                    val first = awaitFirstDown(requireUnconsumed = false)
                    first.consume()
                    val fingers = mutableListOf<PointerId>(first.id)
                    val at = mutableMapOf(first.id to first.position)
                    var finished = false
                    fun report(phase: String) {
                        val a = at[fingers[0]] ?: return
                        val b = fingers.getOrNull(1)?.let { at[it] }
                        touch(phase, frac(a), b?.let { frac(it) })
                    }
                    report("down")
                    while (true) {
                        val event = awaitPointerEvent()
                        if (!finished) {
                            var joined = false
                            var moved = false
                            var lifted = false
                            for (c in event.changes) {
                                if (c.id in fingers) {
                                    at[c.id] = c.position
                                    if (!c.pressed) lifted = true
                                    else if (c.position != c.previousPosition) moved = true
                                } else if (c.pressed && !c.previousPressed && fingers.size < 2) {
                                    fingers += c.id
                                    at[c.id] = c.position
                                    joined = true
                                }
                            }
                            when {
                                lifted -> { report("up"); finished = true }
                                // The second finger joins the first where it is: still a "down".
                                joined -> report("move")
                                moved -> report("move")
                            }
                        }
                        event.changes.forEach { it.consume() }
                        // Every finger is up: the next touch starts afresh.
                        if (event.changes.none { it.pressed }) break
                    }
                }
            },
    )
}

// MARK: - Keyboard

/**
 * The phone's keyboard, typing into the simulator: text goes as a paste
 * (so the simulator's own input method can't rewrite it), Return and
 * Delete as keys. A 1×1 view that takes the keyboard while it is up.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SimulatorKeyInput(live: SimulatorLiveModel, onResign: () -> Unit) {
    val resign by rememberUpdatedState(onResign)
    val imeVisible = WindowInsets.isImeVisible
    var imeWasShown by remember { mutableStateOf(false) }
    LaunchedEffect(imeVisible) {
        if (imeVisible) imeWasShown = true
        // The keyboard went down (its own dismiss key, Back): typing is over.
        else if (imeWasShown) resign()
    }
    AndroidView(
        factory = { ctx -> SimulatorKeyView(ctx).apply { this.live = live } },
        modifier = Modifier.size(1.dp).alpha(0.01f),
        update = { v ->
            v.live = live
            v.post {
                v.requestFocus()
                (v.context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager)?.showSoftInput(v, 0)
            }
        },
        onRelease = { v ->
            (v.context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager)?.hideSoftInputFromWindow(v.windowToken, 0)
        },
    )
}

@SuppressLint("ViewConstructor")
private class SimulatorKeyView(context: Context) : View(context) {
    var live: SimulatorLiveModel? = null

    init {
        isFocusable = true
        isFocusableInTouchMode = true
    }

    override fun onCheckIsTextEditor(): Boolean = true

    override fun onCreateInputConnection(outAttrs: EditorInfo): InputConnection {
        // No autocorrect, no capitals, no suggestions: what is typed is what
        // the simulator gets. Enter stays a key, not an action.
        outAttrs.inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
        outAttrs.imeOptions = EditorInfo.IME_FLAG_NO_FULLSCREEN or EditorInfo.IME_FLAG_NO_EXTRACT_UI or
            EditorInfo.IME_FLAG_NO_ENTER_ACTION or EditorInfo.IME_ACTION_NONE
        return object : BaseInputConnection(this, true) {
            override fun finishComposingText(): Boolean {
                super.finishComposingText()
                flush()
                return true
            }

            override fun commitText(text: CharSequence?, newCursorPosition: Int): Boolean {
                super.commitText(text, newCursorPosition)
                flush()
                return true
            }

            override fun deleteSurroundingText(beforeLength: Int, afterLength: Int): Boolean {
                // The field is always empty once text is sent: a delete is a
                // Delete key in the simulator.
                repeat(beforeLength) { live?.key(42) }
                return super.deleteSurroundingText(beforeLength, afterLength)
            }

            override fun sendKeyEvent(event: KeyEvent): Boolean {
                if (event.action == KeyEvent.ACTION_DOWN && handleKey(event.keyCode)) return true
                if (event.action == KeyEvent.ACTION_UP && (event.keyCode == KeyEvent.KEYCODE_ENTER || event.keyCode == KeyEvent.KEYCODE_DEL)) return true
                return super.sendKeyEvent(event)
            }

            private fun flush() {
                val e = editable ?: return
                val s = e.toString()
                e.clear()
                send(s)
            }
        }
    }

    override fun onKeyDown(keyCode: Int, event: KeyEvent): Boolean =
        handleKey(keyCode) || super.onKeyDown(keyCode, event)

    private fun handleKey(keyCode: Int): Boolean = when (keyCode) {
        KeyEvent.KEYCODE_ENTER, KeyEvent.KEYCODE_NUMPAD_ENTER -> { live?.key(40); true }
        KeyEvent.KEYCODE_DEL -> { live?.key(42); true }
        else -> false
    }

    /** Text with newlines in it: the lines as pastes, each newline as Return. */
    private fun send(s: String) {
        if (s.isEmpty()) return
        val parts = s.split('\n')
        parts.forEachIndexed { i, part ->
            if (part.isNotEmpty()) live?.type(part)
            if (i < parts.size - 1) live?.key(40)
        }
    }
}
