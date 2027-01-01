// The root: pairing gate or the threads list, with the connection notes
// floating on top. Port of App/RootView.swift + the Appearance handling of
// AlmaApp.swift.

package me.yetone.alma.app

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.LocalContentColor
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.layout.onGloballyPositioned
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.withTimeoutOrNull
import androidx.compose.runtime.snapshotFlow
import me.yetone.alma.design.*
import me.yetone.alma.pairing.PairingView
import me.yetone.alma.settings.RelaySignIn
import me.yetone.alma.support.AppUpdate
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.sharedStateMapOf
import me.yetone.alma.support.sharedStateOf
import me.yetone.alma.threads.ThreadsView
import java.time.Instant

@Composable
fun RootView(app: AppModel) {
    CompositionLocalProvider(
        LocalContentColor provides Theme.Text.primary,
        LocalApp provides app,
    ) {
        KeyboardAsLeft()
        Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
            val pairing = app.pairing
            val dev = remember { devSurface() }
            if (dev != null) {
                DevSurface(dev, app)
            } else if (pairing == null) {
                PairingView(app)
            } else {
                // A new identity per Mac: the stack and any sheet on it belong to the Mac being left.
                // Clear of the side insets a phone turned sideways has (its
                // camera cutout, a 3-button bar on the side), so no row runs under them.
                Box(Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal))) {
                    key(pairing.id) { ThreadsView(app) }
                }
            }
            // Above ThreadsView's per-computer key, so a computer picked in
            // Settings switches under it and Settings stays where it was.
            if (pairing != null && app.settingsOpen) me.yetone.alma.settings.SettingsView(app) { app.settingsOpen = false }
            // A video full screen, or a file read in the app (chat/FileViewer.kt).
            me.yetone.alma.chat.FileViewerHost()
            Box(Modifier.fillMaxWidth().statusBarsPadding(), contentAlignment = Alignment.TopCenter) {
                ReconnectingNote(app)
                LocalRouteNote(app)
                HerdrClosedNote(app)
                UpdateNote()
                Column(horizontalAlignment = Alignment.CenterHorizontally) {
                    me.yetone.alma.settings.RelaySignInNote(app, noteEnter, noteExit)
                    me.yetone.alma.settings.DesktopUpdateNote(app, noteEnter, noteExit)
                }
            }
            // Fullscreen landscape Markdown table viewer: mounted above ThreadsView
            // so rotating to landscape never disposes it via LazyColumn recycling.
            me.yetone.alma.markdown.MarkdownTableFullscreenHost()
        }
        // The device menus say which other computers are online (Discord:
        // jjb): asked every 30 s while Alma is up and more than one is paired.
        val several = app.pairings.size > 1
        LaunchedEffect(several, app.foregroundTick) {
            while (several) {
                if (!me.yetone.alma.relay.AppPresence.inBackground) app.probePresence()
                kotlinx.coroutines.delay(30_000)
            }
        }
        // A shortcut with no Mac to talk to: say so rather than open on
        // the pairing page with nothing happening.
        var unpairedIntent by remember { mutableStateOf(false) }
        LaunchedEffect(app.pendingIntent, app.pairing) {
            if (app.pendingIntent != null && app.pairing == null) {
                app.pendingIntent = null
                unpairedIntent = true
            }
        }
        // Safe mode after two launches that didn't settle (LaunchGuard).
        if (me.yetone.alma.support.LaunchGuard.alertPending) {
            val guard = me.yetone.alma.support.LaunchGuard
            val crash = me.yetone.alma.support.CrashLog.last
            val context = androidx.compose.ui.platform.LocalContext.current
            IosAlert(
                title = "Alma opened in safe mode",
                message = "Alma didn't finish opening the last two times, so it opened on the chat list without restoring the last page. Updating Alma usually fixes this.",
                buttons = listOfNotNull(
                    crash?.let { text ->
                        AlertButton("Share Crash Report") {
                            guard.alertPending = false
                            val send = android.content.Intent(android.content.Intent.ACTION_SEND).setType("text/plain")
                                .putExtra(android.content.Intent.EXTRA_SUBJECT, "Alma crash report")
                                .putExtra(android.content.Intent.EXTRA_TEXT, text)
                            runCatching { context.startActivity(android.content.Intent.createChooser(send, null)) }
                        }
                    },
                    AlertButton("Open Normally") { guard.openNormally() },
                    AlertButton("Keep Safe Mode", AlertButton.Role.Cancel) { guard.alertPending = false },
                ),
                onDismiss = { guard.alertPending = false },
            )
        }
        if (unpairedIntent) {
            IosAlert(
                title = ShortcutWords.connectFirst,
                message = ShortcutWords.connectFirstDetail,
                buttons = listOf(AlertButton("OK", AlertButton.Role.Cancel) { unpairedIntent = false }),
                onDismiss = { unpairedIntent = false },
            )
        }
        app.pendingPairingLink?.let { l ->
            IosAlert(
                title = "Connect Alma to this computer?",
                message = "${l.host}\n${if (l.e2e) "End-to-end encrypted." else "Not end-to-end encrypted."}",
                buttons = listOf(
                    AlertButton("Cancel", AlertButton.Role.Cancel) { app.pendingPairingLink = null },
                    AlertButton("Connect") {
                        runCatching { app.pair(l) }
                        app.pendingPairingLink = null
                    },
                ),
                onDismiss = { app.pendingPairingLink = null },
            )
        }
    }
}

/**
 * Headers a page draws itself in place of a navigation bar (Personal
 * home's search, Alma and the Chat | Routines switch), in window
 * coordinates, while on screen. See [topChromeHeader]. A note over the
 * window goes under the lowest of them, centred on it, rather than at the
 * usual bar height (which put it over Alma's face).
 */
object TopChrome {
    data class Placement(val gap: androidx.compose.ui.unit.Dp, val shift: androidx.compose.ui.unit.Dp)

    private val headers = sharedStateMapOf<Any, androidx.compose.ui.geometry.Rect>()

    fun set(key: Any, rect: androidx.compose.ui.geometry.Rect?) {
        if (rect == null) headers.remove(key) else if (headers[key] != rect) headers[key] = rect
    }

    /** Under the lowest registered header on screen, centred on it (never
     *  far from the middle: the note is wide and must stay on screen); null
     *  with none, for the usual place. */
    @Composable
    fun placement(): Placement? {
        val density = androidx.compose.ui.platform.LocalDensity.current
        val window = androidx.compose.ui.platform.LocalWindowInfo.current.containerSize
        val statusTop = WindowInsets.statusBars.getTop(density)
        val w = window.width.toFloat()
        val h = window.height.toFloat()
        // Inside the window: a page slid aside by one pushed over it is not shown.
        val header = headers.values
            .filter { it.width > 0 && it.height > 0 && it.left >= -1 && it.right <= w + 1 && it.top < h / 3 }
            .maxByOrNull { it.bottom } ?: return null
        val limit = w / 8
        val shift = (header.center.x - w / 2).coerceIn(-limit, limit)
        return with(density) { Placement(((header.bottom - statusTop).coerceAtLeast(0f)).toDp() + 4.dp, shift.toDp()) }
    }
}

/** Marks a header a page draws in place of a navigation bar, while [shown]. */
fun Modifier.topChromeHeader(shown: Boolean): Modifier = composed {
    val key = remember { Any() }
    DisposableEffect(shown) {
        if (!shown) TopChrome.set(key, null)
        onDispose { TopChrome.set(key, null) }
    }
    if (!shown) this else this.then(
        Modifier.onGloballyPositioned { c -> TopChrome.set(key, c.boundsInWindow()) },
    )
}

private val noteEnter = slideInVertically(iosSpring(0.45, 0.8)) { -it } +
    fadeIn(tween(200, easing = me.yetone.alma.design.Motion.enter)) + scaleIn(iosSpring(0.45, 0.8), 0.9f, TransformOrigin(0.5f, 0f))
// Leaves quicker than it came, without the bounce.
private val noteExit = slideOutVertically(iosSpring(0.3, 1.0)) { -it } +
    fadeOut(tween(150, easing = me.yetone.alma.design.Motion.enter)) + scaleOut(iosSpring(0.3, 1.0), 0.9f, TransformOrigin(0.5f, 0f))

/**
 * A small note while the link to the Mac is down. Every page keeps what it
 * last showed underneath; this only says it may be out of date and that the
 * phone is already working on it. A tap retries now.
 */
@Composable
private fun ReconnectingNote(app: AppModel) {
    var shown by remember { mutableStateOf(false) }
    var awakeDownMs by remember { mutableStateOf(0L) }
    var elapsedSec by remember { mutableStateOf(0) }
    val agents = app.agents
    val fgTick = app.foregroundTick
    val down = app.pairing != null && (
        app.status is ConnectionStatus.Offline || app.status == ConnectionStatus.Connecting ||
            (agents != null && agents.available == true && !agents.connected)
        )
    LaunchedEffect(fgTick) {
        awakeDownMs = 0L
        elapsedSec = 0
        shown = false
    }
    LaunchedEffect(down, fgTick) {
        if (down) {
            // A restart the phone asked for is announced at once.
            val graceMs = if (app.desktopRestarting != null) 0L else 3000L
            while (awakeDownMs < graceMs) {
                val step = minOf(500L, graceMs - awakeDownMs)
                val t0 = android.os.SystemClock.elapsedRealtime()
                delay(step)
                if (!me.yetone.alma.relay.AppPresence.inBackground) {
                    val took = android.os.SystemClock.elapsedRealtime() - t0
                    awakeDownMs += if (took > step + 2000L) step else took
                }
            }
            shown = true
            while (true) {
                elapsedSec = maxOf(0, (awakeDownMs / 1000L).toInt())
                val step = 1000L
                val t0 = android.os.SystemClock.elapsedRealtime()
                delay(step)
                if (!me.yetone.alma.relay.AppPresence.inBackground) {
                    val took = android.os.SystemClock.elapsedRealtime() - t0
                    awakeDownMs += if (took > step + 2000L) step else took
                }
            }
        } else {
            delay(1500)
            awakeDownMs = 0L
            elapsedSec = 0
            shown = false
        }
    }
    // A drop that lasts may be the computer's sign-in, not the network.
    LaunchedEffect(shown) {
        while (shown) {
            if (!me.yetone.alma.relay.AppPresence.inBackground) app.checkRelaySignIn()
            delay(15_000)
        }
    }
    // The computer's sign-in to the relay is what keeps the phone out.
    // Retrying goes on behind it, but only the computer can end this: it
    // says so, and never counts seconds.
    val signIn = when {
        RelaySignIn.devAway -> RelaySignIn.dev
        app.relaySignInBlocks && app.desktopRestarting == null -> app.relaySignIn
        else -> null
    }
    // Once read, the card is one line like the other notes: it may stand for
    // hours, over a page's search field.
    var folded by remember { mutableStateOf(false) }
    var unfolds by remember { mutableIntStateOf(0) }
    LaunchedEffect((shown || RelaySignIn.devAway) && signIn != null, unfolds) {
        folded = false
        if (signIn == null) return@LaunchedEffect
        delay(8000)
        folded = true
    }
    AnimatedVisibility(shown || RelaySignIn.devAway, enter = noteEnter, exit = noteExit) {
        val place = TopChrome.placement()
        if (signIn != null && !folded) {
            me.yetone.alma.settings.RelaySignInCard(
                signIn.title, signIn.downCaption,
                Modifier.padding(horizontal = 12.dp).padding(top = place?.gap ?: 58.dp),
            ) { app.retryConnection() }
            return@AnimatedVisibility
        }
        val connecting = app.status == ConnectionStatus.Connecting
        Row(
            Modifier
                .padding(top = place?.gap ?: 58.dp)
                .offset(x = place?.shift ?: 0.dp)
                .floatingChrome(CircleShape)
                .clickable(remember { MutableInteractionSource() }, null) {
                    if (signIn != null) unfolds++
                    app.retryConnection()
                }
                .padding(start = if (signIn == null) 12.dp else 14.dp, end = 14.dp, top = 8.dp, bottom = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (signIn != null) {
                T(signIn.title, IosFont.footnote.semibold, Theme.Text.primary, maxLines = 1)
                return@Row
            }
            Spinner(SpinnerSize.mini)
            val secondary = Sys.secondaryLabel
            // A restart this phone asked for: expected, not lost.
            if (app.desktopRestarting != null) T("Computer restarting to update", IosFont.footnote.semibold, Theme.Text.primary, maxLines = 1)
            else if (elapsedSec >= 10) androidx.compose.material3.Text(
                buildAnnotatedString {
                    withStyle(SpanStyle(fontWeight = androidx.compose.ui.text.font.FontWeight.SemiBold)) {
                        append(me.yetone.alma.support.L10n.tr("Reconnecting · ${elapsedSec}s"))
                    }
                    withStyle(SpanStyle(color = secondary)) { append(me.yetone.alma.support.L10n.tr(" · Tap to retry")) }
                },
                style = IosFont.footnote, color = Theme.Text.primary, maxLines = 1,
            )
            else androidx.compose.material3.Text(
                buildAnnotatedString {
                    withStyle(SpanStyle(fontWeight = androidx.compose.ui.text.font.FontWeight.SemiBold)) {
                        append(me.yetone.alma.support.L10n.tr(if (connecting) "Connecting…" else "Connection lost"))
                    }
                    if (!connecting) withStyle(SpanStyle(color = secondary)) { append(me.yetone.alma.support.L10n.tr(" · Reconnecting")) }
                },
                style = IosFont.footnote, color = Theme.Text.primary, maxLines = 1,
            )
        }
    }
}

/**
 * A short note when the link to the Mac leaves the relay for the local
 * network: same Mac, a shorter road. It drops in under the status bar and
 * leaves on its own.
 */
/** Preference for the "On your local Wi-Fi" toast (Discord: Steven; iOS: LocalRouteNotice). */
object LocalRouteNotice {
    const val KEY = "alma.localRouteNotice"
    var on by sharedStateOf(if (me.yetone.alma.support.Defaults.contains(KEY)) me.yetone.alma.support.Defaults.bool(KEY) else true)
        private set

    fun set(value: Boolean) {
        on = value
        me.yetone.alma.support.Defaults.set(KEY, value)
    }
}

@Composable
private fun LocalRouteNote(app: AppModel) {
    var shown by remember { mutableStateOf<Instant?>(null) }
    val moved = app.movedToLocal
    val enabled = LocalRouteNotice.on
    // The note for a screenshot run: ALMA_DEV_ROUTE_NOTE=1 (held for a minute).
    val devNote = me.yetone.alma.support.DevFlags.env("ALMA_DEV_ROUTE_NOTE") != null
    LaunchedEffect(Unit) { if (devNote) { delay(2000); app.movedToLocal = Instant.now() } }
    LaunchedEffect(enabled) { if (!enabled && !devNote) shown = null }
    LaunchedEffect(moved) {
        val at = moved ?: return@LaunchedEffect
        if (!LocalRouteNotice.on && !devNote) return@LaunchedEffect
        shown = at
        Haptics.selection()
        delay(if (devNote) 60_000 else 4000)
        if (shown == at) shown = null
    }
    AnimatedVisibility(shown != null, enter = noteEnter, exit = noteExit) {
        Row(
            Modifier
                .padding(top = 6.dp)
                .floatingChrome(CircleShape)
                .clickable(remember { MutableInteractionSource() }, null) { shown = null }
                .padding(start = 16.dp, end = 14.dp, top = 10.dp, bottom = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Sym("wifi", IosFont.subheadline, Theme.Text.primary)
            Column(verticalArrangement = Arrangement.spacedBy(1.dp)) {
                T("On your local Wi-Fi", IosFont.subheadline.semibold, Theme.Text.primary)
                T("Straight to your computer. Faster and smoother.", IosFont.caption, Sys.secondaryLabel)
            }
            Box(Modifier.width(1.dp).height(22.dp).background(Theme.Text.primary.copy(alpha = 0.14f)))
            T(
                "Don't show again",
                IosFont.caption.medium,
                Sys.secondaryLabel,
                Modifier.clickable(remember { MutableInteractionSource() }, null) {
                    LocalRouteNotice.set(false)
                    shown = null
                },
                maxLines = 1,
            )
        }
    }
}

/**
 * A tapped herdr alert whose chat has closed since (AppModel.openAgentAlert):
 * said where the reader is, instead of opening a page that only says so.
 */
@Composable
private fun HerdrClosedNote(app: AppModel) {
    var shown by remember { mutableStateOf<Instant?>(null) }
    val closed = app.herdrChatClosedAt
    LaunchedEffect(closed) {
        val at = closed ?: return@LaunchedEffect
        shown = at
        Haptics.selection()
        delay(2400)
        if (shown == at) shown = null
    }
    AnimatedVisibility(shown != null, enter = noteEnter, exit = noteExit) {
        Row(
            Modifier
                .padding(top = 6.dp)
                .floatingChrome(CircleShape)
                .clickable(remember { MutableInteractionSource() }, null) { shown = null }
                .semantics { liveRegion = LiveRegionMode.Polite }
                .padding(horizontal = 16.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Sym("rectangle.slash", IosFont.subheadline, Theme.Text.primary)
            T("herdr chat closed", IosFont.subheadline.semibold, Theme.Text.primary, maxLines = 1)
        }
    }
}

/**
 * A newer Alma for Android is out: said once per version at launch,
 * gone on its own. A tap restarts into it (downloading it first if needed).
 */
@Composable
private fun UpdateNote() {
    var shown by remember { mutableStateOf<AppUpdate.Release?>(null) }
    LaunchedEffect(Unit) { AppUpdate.check() }
    val available = AppUpdate.available
    LaunchedEffect(available) {
        val r = available ?: return@LaunchedEffect
        // On Wi-Fi it downloads first, so the notice can offer the restart.
        withTimeoutOrNull(120_000) { snapshotFlow { AppUpdate.ready || AppUpdate.progress == null }.first { it } }
        delay(1500)
        if (!AppUpdate.takeNotice(r)) return@LaunchedEffect
        shown = r
        delay(6000)
        if (shown == r) shown = null
    }
    AnimatedVisibility(shown != null, enter = noteEnter, exit = noteExit) {
        val r = shown ?: available ?: return@AnimatedVisibility
        Row(
            Modifier
                .padding(top = 6.dp)
                .floatingChrome(CircleShape)
                .clickable(remember { MutableInteractionSource() }, null) { shown = null; AppUpdate.update(r) }
                .padding(start = 16.dp, end = 20.dp, top = 10.dp, bottom = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Sym("arrow.down.circle.fill", IosFont.subheadline, Theme.accent)
            T(
                if (AppUpdate.ready) "Alma ${r.version} is ready · Restart" else "Alma ${r.version} is available",
                IosFont.subheadline.semibold, Theme.Text.primary, maxLines = 1,
            )
        }
    }
}
