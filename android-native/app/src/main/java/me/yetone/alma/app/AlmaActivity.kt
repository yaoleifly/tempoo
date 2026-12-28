package me.yetone.alma.app

import android.app.ActivityManager
import android.app.ApplicationExitInfo
import android.content.Intent
import android.graphics.Color as AColor
import android.os.Build
import android.os.Bundle
import kotlinx.coroutines.launch
import android.provider.Settings
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.toArgb
import me.yetone.alma.design.Inter
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.design.Theme
import me.yetone.alma.design.ambientKeyboardOf
import me.yetone.alma.design.ambientTouched
import me.yetone.alma.pairing.PairingLink
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Log
import me.yetone.alma.support.OrientationLock
import me.yetone.alma.support.sharedStateOf

/** The theme setting (`appearance`): "system", "light" or "dark". */
object Appearance {
    var raw by sharedStateOf(Defaults.string("appearance") ?: "system")
        private set

    fun set(v: String) { raw = v; Defaults.set("appearance", v) }

    /** Screenshot runs: this launch only, never saved, so a later run
     *  without the flag doesn't inherit it (iOS's simulator follows its
     *  own system appearance the same way). */
    fun pin(v: String) { raw = v }
}

class AlmaActivity : ComponentActivity() {
    private val app get() = AlmaApplication.app

    override fun onConfigurationChanged(newConfig: android.content.res.Configuration) {
        super.onConfigurationChanged(newConfig)
        OrientationLock.configurationChanged(this)
        me.yetone.alma.support.HighRefresh.apply(this)
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus) ambientTouched() else me.yetone.alma.support.HighRefresh.focusLost(this)
    }

    // Any use of the phone has the small marks at full pace again.
    override fun dispatchTouchEvent(ev: android.view.MotionEvent): Boolean {
        ambientTouched()
        return super.dispatchTouchEvent(ev)
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        DevFlags.load(intent)
        me.yetone.alma.support.LaunchGuard.begin()
        PushCenter.attach(this)
        ReplyKeepAlive.watch(app, this)
        AgentsOngoing.watch(app, this)
        OrientationLock.attach(this)
        me.yetone.alma.support.HighRefresh.attach(this)
        ambientKeyboardOf(window.decorView)
        val firstCreate = !processCreated
        processCreated = true
        val fromHistory = ((intent?.flags ?: 0) and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY) != 0
        if (me.yetone.alma.threads.NavRestore.shouldHandleLaunchIntent(savedInstanceState != null, fromHistory)) {
            handle(intent)
        } else if (!fromHistory) {
            // PushCenter removes its extra once consumed, so only a fresh
            // notification tap arriving on a recreated activity opens here.
            PushCenter.handleTap(app, intent)
        }
        if (savedInstanceState == null && firstCreate &&
            !me.yetone.alma.support.LaunchGuard.safeMode && !DevFlags.isDevLaunch &&
            me.yetone.alma.threads.NavRestore.shouldRestoreExit(lastProcessExitKind(), fromHistory)
        ) {
            app.armNavRestore()
        }
        (DevFlags.env("ALMA_DEV_THREAD") ?: DevFlags.env("ALMA_DEV_OPEN_THREAD") ?: DevFlags.env("ALMA_DEV_NOTIFY_THREAD"))?.let { id ->
            // Headless runs: open a chat 2s in, like a notification tap (iOS parity).
            app.scope.launch { kotlinx.coroutines.delay(2000); app.requestedThreadId = id }
        }
        // `ALMA_DEV_APPEARANCE=light|dark` pins the theme for screenshot runs.
        // A dev launch without it follows the system, not whatever an
        // earlier run pinned.
        if (DevFlags.isDevLaunch) Appearance.pin(DevFlags.env("ALMA_DEV_APPEARANCE") ?: "system")
        val reduce = runCatching {
            Settings.Global.getFloat(contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f) == 0f
        }.getOrDefault(false)
        setContent {
            val system = isSystemInDarkTheme()
            val dark = when (Appearance.raw) { "light" -> false; "dark" -> true; else -> system }
            DisposableEffect(dark) {
                val bar = if (dark) SystemBarStyle.dark(AColor.TRANSPARENT)
                else SystemBarStyle.light(AColor.TRANSPARENT, AColor.TRANSPARENT)
                enableEdgeToEdge(bar, bar)
                me.yetone.alma.design.PageBars.page(window, dark)
                window.decorView.setBackgroundColor(Theme.P.background.resolve(dark).toArgb())
                onDispose {}
            }
            // A computer's screen in view: the phone doesn't dim and lock
            // under it while a build or a log runs with no hand on it.
            val awake = me.yetone.alma.artifacts.ScreenAwake.held
            DisposableEffect(awake) {
                if (awake) window.addFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
                else window.clearFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
                onDispose {}
            }
            val scheme = remember(dark) {
                val base = if (dark) darkColorScheme() else lightColorScheme()
                // Magpie's tokens in every Material role, so no stock M3 tint
                // (lavender containers, tonal elevation) shows through.
                val pop = Theme.P.popover.resolve(dark)
                val pill = Theme.P.muted.resolve(dark)
                base.copy(
                    primary = Theme.P.primary.resolve(dark),
                    onPrimary = Theme.P.primaryForeground.resolve(dark),
                    primaryContainer = pill,
                    onPrimaryContainer = Theme.P.foreground.resolve(dark),
                    secondary = Theme.P.primary.resolve(dark),
                    onSecondary = Theme.P.primaryForeground.resolve(dark),
                    secondaryContainer = pill,
                    onSecondaryContainer = Theme.P.foreground.resolve(dark),
                    tertiary = Theme.P.primary.resolve(dark),
                    background = Theme.P.background.resolve(dark),
                    surface = Theme.P.background.resolve(dark),
                    onBackground = Theme.P.foreground.resolve(dark),
                    onSurface = Theme.P.foreground.resolve(dark),
                    surfaceVariant = pill,
                    onSurfaceVariant = Theme.P.mutedForeground.resolve(dark),
                    surfaceTint = Theme.P.background.resolve(dark),
                    surfaceBright = pop,
                    surfaceDim = Theme.P.grouped.resolve(dark),
                    surfaceContainerLowest = pop,
                    surfaceContainerLow = pop,
                    surfaceContainer = pop,
                    surfaceContainerHigh = pop,
                    surfaceContainerHighest = pill,
                    inverseSurface = Theme.P.foreground.resolve(dark),
                    inverseOnSurface = Theme.P.background.resolve(dark),
                    outline = Theme.P.border.resolve(dark),
                    outlineVariant = Theme.P.line2.resolve(dark),
                    error = Theme.P.destructive.resolve(dark),
                    scrim = androidx.compose.ui.graphics.Color.Black,
                )
            }
            val typography = remember {
                androidx.compose.material3.Typography().let { t ->
                    t.copy(
                        bodyLarge = t.bodyLarge.copy(fontFamily = Inter),
                        bodyMedium = t.bodyMedium.copy(fontFamily = Inter),
                        labelLarge = t.labelLarge.copy(fontFamily = Inter),
                    )
                }
            }
            val fold = me.yetone.alma.support.rememberFold(this)
            val uris = remember { appLinks(this, app) }
            CompositionLocalProvider(
                LocalDark provides dark, LocalReduceMotion provides reduce, me.yetone.alma.support.LocalFold provides fold,
                androidx.compose.ui.platform.LocalUriHandler provides uris,
            ) { me.yetone.alma.design.AtTextSize {
                me.yetone.alma.markdown.MarkdownAhead.KeepLook()
                MaterialTheme(colorScheme = scheme, typography = typography) {
                    // A tap dims what was tapped, as on iOS, instead of
                    // MaterialTheme's ripple flashing over the hit area.
                    CompositionLocalProvider(androidx.compose.foundation.LocalIndication provides me.yetone.alma.design.IosIndication) {
                        // ALMA_DEV_INK: stills of the working indicator, for comparing with iOS.
                        if (DevFlags.env("ALMA_DEV_INK") != null) me.yetone.alma.agents.InkStills()
                        else ProvideGlass { RootView(app) }
                    }
                }
            } }
        }
    }

    /** Ctrl (or Meta) with N, K, F or 1–9 (KeyCommands.kt), when nothing on
     *  screen took the key first: a terminal or a computer's screen keeps
     *  its own Ctrl keys. */
    override fun dispatchKeyEvent(event: android.view.KeyEvent): Boolean {
        ambientTouched()
        // A game controller plays the computer's keys (the full screen's
        // Games: Controller) before anything else can take its buttons.
        if (me.yetone.alma.artifacts.ScreenGameController.onKey(event)) return true
        if (super.dispatchKeyEvent(event)) return true
        if (event.action != android.view.KeyEvent.ACTION_DOWN || event.repeatCount != 0 || app.pairing == null) return false
        val command = KeyCommands.command(event.keyCode, event.isCtrlPressed, event.isMetaPressed, event.isShiftPressed, event.isAltPressed) ?: return false
        app.keyRequest = KeyRequest(command)
        return true
    }

    /** A controller's stick and hat, for the full screen's Games. */
    override fun dispatchGenericMotionEvent(event: android.view.MotionEvent): Boolean {
        ambientTouched()
        return me.yetone.alma.artifacts.ScreenGameController.onMotion(event) || super.dispatchGenericMotionEvent(event)
    }

    /** Meta+/ lists them, as holding ⌘ does on an iPad. */
    override fun onProvideKeyboardShortcuts(data: MutableList<android.view.KeyboardShortcutGroup>, menu: android.view.Menu?, deviceId: Int) {
        super.onProvideKeyboardShortcuts(data, menu, deviceId)
        if (app.pairing == null) return
        data.addAll(KeyCommands.shortcutGroups(app.recentChats, paired = true))
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handle(intent)
    }

    private fun handle(intent: Intent?) {
        if (PushCenter.handleTap(app, intent)) return
        me.yetone.alma.chat.ShareIntent.parse(intent)?.let { app.pendingShare = it; return }
        AlmaShortcuts.parse(intent)?.let { action ->
            Log.app.info("shortcut $action")
            app.pendingIntent = PendingShortcut(action)
            return
        }
        val data = intent?.dataString ?: return
        PairingLink.parse(data)?.let { app.pendingPairingLink = it; return }
        AlmaWidgetRoute.parse(data)?.let { action ->
            Log.app.info("widget $action")
            app.pendingIntent = PendingShortcut(action)
            return
        }
        me.yetone.alma.support.ComposeLink.parse(data)?.let { app.composeLink = it; return }
        // An `alma://thread/<id>` link from outside the app; one tapped in
        // a message opens through the LocalUriHandler, over its page.
        me.yetone.alma.support.threadLinkId(data)?.let { app.requestedThreadId = it }
    }

    private fun lastProcessExitKind(): me.yetone.alma.threads.ProcessExitKind {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return me.yetone.alma.threads.ProcessExitKind.Unknown
        val reason = runCatching {
            getSystemService(ActivityManager::class.java)
                ?.getHistoricalProcessExitReasons(packageName, 0, 1)
                ?.firstOrNull()
                ?.reason
        }.getOrNull() ?: return me.yetone.alma.threads.ProcessExitKind.Unknown
        return when (reason) {
            ApplicationExitInfo.REASON_LOW_MEMORY,
            ApplicationExitInfo.REASON_EXCESSIVE_RESOURCE_USAGE,
            ApplicationExitInfo.REASON_SIGNALED,
            ApplicationExitInfo.REASON_DEPENDENCY_DIED,
            ApplicationExitInfo.REASON_OTHER,
            ApplicationExitInfo.REASON_FREEZER,
            -> me.yetone.alma.threads.ProcessExitKind.BackgroundKill
            ApplicationExitInfo.REASON_CRASH,
            ApplicationExitInfo.REASON_CRASH_NATIVE,
            ApplicationExitInfo.REASON_ANR,
            ApplicationExitInfo.REASON_INITIALIZATION_FAILURE,
            -> me.yetone.alma.threads.ProcessExitKind.Crash
            ApplicationExitInfo.REASON_USER_REQUESTED,
            ApplicationExitInfo.REASON_USER_STOPPED,
            ApplicationExitInfo.REASON_EXIT_SELF,
            ApplicationExitInfo.REASON_PERMISSION_CHANGE,
            ApplicationExitInfo.REASON_PACKAGE_STATE_CHANGE,
            ApplicationExitInfo.REASON_PACKAGE_UPDATED,
            -> me.yetone.alma.threads.ProcessExitKind.UserOrClean
            else -> me.yetone.alma.threads.ProcessExitKind.Unknown
        }
    }

    companion object {
        private var processCreated = false
    }
}
