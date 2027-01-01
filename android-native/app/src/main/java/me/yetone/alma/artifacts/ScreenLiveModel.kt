// The Mac's whole desktop on the phone, live, with the phone's touches
// going back as real mouse and keyboard input. Talks to `/ws/screen` on
// the Mac: a `status` with the display's size, JPEG `frame`s until a WebRTC
// upgrade carries the picture as video (ScreenRTC is the same BrowserRTC
// peer the Browser tab uses), and `pointer`/`scroll`/`text`/`key` going
// up. Positions on the wire are fractions (0…1) of the display, so a
// phone never needs to know the Mac's point size or scale.
//
// The picture is the whole display or, on a Mac that offers it, one app's
// window (`?window=` on the socket): then the fractions are of that window,
// and the status's size is the window's.
//
// The model is shared by the Screen tab and the floating thumbnail over
// the chat, which may both be up at once: it stays connected while
// anyone holds it (`retain`/`release`) and goes away after the last.

package me.yetone.alma.artifacts

import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.graphics.Paint
import android.os.SystemClock
import android.util.Base64
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import java.time.Instant
import java.util.Locale
import kotlin.math.pow
import kotlin.math.roundToInt
import kotlin.math.roundToLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.app.AppModel
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Keychain
import me.yetone.alma.support.Log
import me.yetone.alma.support.Platform
import me.yetone.alma.support.sharedIntStateOf
import org.webrtc.VideoTrack

/** The system clipboard (UIPasteboard.general). */
internal object Pasteboard {
    private val cm: ClipboardManager? get() = Platform.context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager

    /** Whether there is text to paste, from the clip's description only
     *  (no read of the contents). */
    val hasStrings: Boolean
        get() = try {
            val d = cm?.primaryClipDescription
            d != null && (d.hasMimeType(ClipDescription.MIMETYPE_TEXT_PLAIN) || d.hasMimeType(ClipDescription.MIMETYPE_TEXT_HTML))
        } catch (_: Throwable) { false }

    var string: String?
        get() = try { cm?.primaryClip?.takeIf { it.itemCount > 0 }?.getItemAt(0)?.coerceToText(Platform.context)?.toString() } catch (_: Throwable) { null }
        set(value) {
            try { cm?.setPrimaryClip(ClipData.newPlainText("Alma", value ?: "")) } catch (_: Throwable) {}
        }

    fun addListener(l: ClipboardManager.OnPrimaryClipChangedListener) { cm?.addPrimaryClipChangedListener(l) }
    fun removeListener(l: ClipboardManager.OnPrimaryClipChangedListener) { cm?.removePrimaryClipChangedListener(l) }
}

/** One of the shown monitor's workspaces (Hyprland, Sway), as the bar on
 *  that desk has them: `id` is what switching to it takes. */
data class ScreenWorkspace(
    val id: String,
    val name: String,
    val active: Boolean,
    /** Its windows' apps, most recently used first. */
    val apps: List<String>,
) {
    companion object {
        fun from(json: JsonValue): ScreenWorkspace? {
            val id = json["id"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return ScreenWorkspace(
                id = id,
                name = json["name"]?.string?.takeIf { it.isNotEmpty() } ?: id,
                active = json["active"]?.bool ?: false,
                apps = json["apps"]?.array?.mapNotNull { it.string?.takeIf { s -> s.isNotEmpty() } }.orEmpty(),
            )
        }
    }
}

/** One of the computer's monitors, as the Mac/PC offers it for the picker. */
data class ScreenDisplayChoice(
    val id: Int,
    val name: String,
    val width: Int,
    val height: Int,
    /** The one the computer shows when the phone hasn't picked (the main
     *  display; on Hyprland/Sway the focused monitor). */
    val primary: Boolean,
) {
    companion object {
        fun from(json: JsonValue): ScreenDisplayChoice? {
            val id = json["id"]?.double ?: return null
            val name = json["name"]?.string?.trim().orEmpty()
            return ScreenDisplayChoice(
                id = id.toInt(),
                name = name.ifEmpty { "Display" },
                width = (json["width"]?.double ?: 0.0).toInt(),
                height = (json["height"]?.double ?: 0.0).toInt(),
                primary = json["primary"]?.bool ?: false,
            )
        }
    }
}

/** The window the picture shows, as the status names it. */
data class ScreenWindowTarget(
    val id: Long,
    val app: String,
    val title: String,
    val bundleId: String?,
) {
    /** What to call it: the title, or the app's name for a window without one. */
    val label: String get() = title.ifEmpty { app }

    companion object {
        fun from(json: JsonValue): ScreenWindowTarget? {
            val id = json["id"]?.long ?: return null
            val app = json["app"]?.string?.trim().orEmpty()
            return ScreenWindowTarget(id, app.ifEmpty { "Window" }, json["title"]?.string?.trim().orEmpty(), json["bundleId"]?.string)
        }
    }
}

/** One of the computer's windows for the picker, front to back, with its
 *  app's icon and a snapshot (both decoded off the main thread). */
data class ScreenWindowChoice(
    val id: Long,
    val pid: Int,
    val app: String,
    val bundleId: String?,
    val title: String,
    val width: Int,
    val height: Int,
    val displayId: Int?,
    val focused: Boolean,
    val icon: ImageBitmap?,
    val thumb: ImageBitmap?,
) {
    val label: String get() = title.ifEmpty { app }
    val target: ScreenWindowTarget get() = ScreenWindowTarget(id, app, title, bundleId)

    companion object {
        /** Parses and decodes: call off the main thread. */
        fun decode(json: JsonValue): ScreenWindowChoice? {
            val id = json["id"]?.long ?: return null
            val app = json["app"]?.string?.trim().orEmpty()
            return ScreenWindowChoice(
                id = id,
                pid = json["pid"]?.int ?: 0,
                app = app.ifEmpty { "Window" },
                bundleId = json["bundleId"]?.string,
                title = json["title"]?.string?.trim().orEmpty(),
                width = json["width"]?.int ?: 0,
                height = json["height"]?.int ?: 0,
                displayId = json["displayId"]?.int,
                focused = json["focused"]?.bool ?: false,
                icon = image(json["icon"]?.string),
                thumb = image(json["thumb"]?.string),
            )
        }

        private fun image(b64: String?): ImageBitmap? {
            if (b64.isNullOrEmpty()) return null
            return try {
                val data = Base64.decode(b64, Base64.DEFAULT)
                BitmapFactory.decodeByteArray(data, 0, data.size)?.also { it.prepareToDraw() }?.asImageBitmap()
            } catch (_: Throwable) { null }
        }
    }
}

/** How long a timed-out first capture waits before the socket reopens for its retry. */
private const val TIMEOUT_RETRY_DELAY_MS = 800L
/** How long an unlock may go unanswered before the card says so. */
private const val UNLOCK_TIMEOUT_MS = 30_000L

private const val SOUND_MUTED_KEY = "screen.soundMuted"
/** A first socket with "Fit to phone screen" on waits this long at most
 *  for a room to ask with: the page works it out in its first layout, a
 *  moment after it asked for the socket. */
private const val FIRST_ROOM_WAIT_MS = 300L
private const val MAC_MENU_BAR_KEY = "screen.macMenuBar"
private const val MAC_DOCK_KEY = "screen.macDock"

/** [computer]: another paired computer's screen, beside the one on screen
 *  (its pairing's id); null for the computer on screen. */
class ScreenLiveModel(private val app: AppModel, private val computer: String? = null) {
    private val backend: me.yetone.alma.networking.Backend? get() = if (computer != null) app.backend(computer) else app.api?.backend

    /** The last JPEG frame of the display (dropped once video draws). */
    var frame: ImageBitmap? by mutableStateOf(null)
        private set
    /** The display's size in Mac points: the coordinate space of input. */
    var displaySize: Size by mutableStateOf(Size.Zero)
        private set
    var displayId: Int? by mutableStateOf(null)
        private set
    /** The Mac can make a display at the phone's shape (its status says so). */
    var phoneDisplayOffered by mutableStateOf(false)
        private set
    /** The picture is that display. */
    var phoneDisplayShown by mutableStateOf(false)
        private set
    /** The shape the picture is still laid out at while it moves onto, or
     *  off, the phone's display: the old shape until a frame of the new one
     *  is drawn, so the stage never shows the old picture stretched, or a
     *  black box, and then eases into the new shape (`shapeMorphs`). */
    var shapeHold: Size? by mutableStateOf(null)
        private set
    /** Counts the holds that ended: the stage eases into the new shape then. */
    var shapeMorphs by mutableStateOf(0)
        private set
    private var shapeHoldEnd: Job? = null
    private val phoneFit = ScreenPhoneFit()
    private var phoneReport: Job? = null
    /** The Mac's display still not of the shape told it a while after
     *  (checkPhoneShape), and the shape already asked again for. */
    private var phoneShapeCheck: Job? = null
    private var phoneShapeRetried: Size? = null
    private var phoneDisplayMacError: String? = null
    /** The computer's monitors when it has several to choose from (empty
     *  when it has one, or is an Alma that doesn't offer a choice). */
    var displays: List<ScreenDisplayChoice> by mutableStateOf(emptyList())
        private set
    /** The monitor the phone asked for; null follows the computer's own pick. */
    private var chosenDisplayId: Int? = null
    /** The shown monitor's workspaces (a Linux desktop on Hyprland or Sway);
     *  empty where there are none to switch. */
    var workspaces: List<ScreenWorkspace> by mutableStateOf(emptyList())
        private set
    /** Host OS reported by status ("darwin", "windows", "linux"); null on older servers. */
    var hostPlatform: String? by mutableStateOf(null)
        private set
    /** Host Linux desktop/compositor hint ("omarchy", "hyprland", "sway", "niri", "gnome", "kde"). */
    var hostDesktop: String? by mutableStateOf(null)
        private set

    /** Display scaling mode (Fit / Fill / 1:1), persisted locally. */
    private val _scaleMode = mutableStateOf(ScreenScaleMode.fromKey(runCatching { Defaults.string(ScreenScaleMode.PREF_KEY) }.getOrNull()))
    val scaleMode: ScreenScaleMode get() = _scaleMode.value

    /** Bumped whenever the view should re-center at 1× for the active scale mode. */
    var zoomResetNonce by mutableStateOf(0)
        private set

    fun setScaleMode(mode: ScreenScaleMode) {
        if (_scaleMode.value == mode) return
        _scaleMode.value = mode
        runCatching { Defaults.set(ScreenScaleMode.PREF_KEY, mode.key) }
    }

    fun cycleScaleMode() = setScaleMode(scaleMode.next())

    fun resetZoom() { zoomResetNonce++ }

    /** User-selected shortcut preset (Auto / macOS / Windows / Linux · Omarchy), persisted locally. */
    private val _shortcutPreset = mutableStateOf(ScreenShortcutPreset.fromKey(runCatching { Defaults.string(ScreenShortcutPreset.PREF_KEY) }.getOrNull()))
    val shortcutPreset: ScreenShortcutPreset get() = _shortcutPreset.value

    fun setShortcutPreset(preset: ScreenShortcutPreset) {
        if (_shortcutPreset.value == preset) return
        val before = ScreenModifier.main(resolvedShortcutPlatform)
        _shortcutPreset.value = preset
        // ⌘ and Super trade places: one held on the old keys has no key left
        // to let it go.
        if (ScreenModifier.main(resolvedShortcutPlatform) != before) modifiers = ScreenModifiers()
        runCatching { Defaults.set(ScreenShortcutPreset.PREF_KEY, preset.key) }
    }

    val resolvedShortcutPlatform: ScreenShortcutPlatform
        get() = shortcutPreset.resolve(
            hostPlatform = hostPlatform,
            hostDesktop = hostDesktop,
            windowCloseKind = windowCloseKind,
            hasWorkspaces = workspaces.isNotEmpty(),
            typeToUnlock = typeToUnlock,
        )

    val detectedShortcutPlatform: ScreenShortcutPlatform
        get() = ScreenShortcutPreset.Auto.resolve(
            hostPlatform = hostPlatform,
            hostDesktop = hostDesktop,
            windowCloseKind = windowCloseKind,
            hasWorkspaces = workspaces.isNotEmpty(),
            typeToUnlock = typeToUnlock,
        )
    /** The window the phone asked for; null is the whole display. Kept
     *  across reconnects and the lock screen (which hides the window), and
     *  dropped when the Mac says it closed. */
    private var chosenWindowId: Long? = null
    /** The Mac can show a single window rather than the whole display (an
     *  older desktop can't: no picker then). */
    var windowsSupported by mutableStateOf(DevFlags.screenWindows.isNotEmpty())
        private set
    /** The computer takes the window orb's asks: an icons-only list and
     *  "back to the previous window" (Alma 0.4.1468 on). */
    var windowOrbSupported by mutableStateOf(DevFlags.screenWindows.isNotEmpty())
        private set
    /** The window wall (the orb's upper half) is open. */
    var windowWallOn by mutableStateOf(false)
        private set
    /** The computer closes a window from the phone's x, and whose x it is:
     *  "mac" (top left, a Mac's close button) or "windows" (top right);
     *  null on a desktop that can't (before Alma 0.4.1470). */
    var windowCloseKind: String? by mutableStateOf(if (DevFlags.screenWindows.isNotEmpty()) "mac" else null)
        private set
    /** The computer brings a dock app's window forward, onto the phone's
     *  own display when that is the picture (Alma 0.4.1494 on). */
    var windowFocusSupported by mutableStateOf(DevFlags.screenWindows.isNotEmpty())
        private set
    /** Why the app last chosen in the dock didn't come where the phone
     *  looks; shown over the dock for a moment. */
    var dockNotice: String? by mutableStateOf(null)
        private set
    private var dockCheck: Job? = null
    /** Window lists that came back for the orb, counted. */
    private var orbListsSeen = 0
    /** The window the picture shows, or the one chosen while the lock
     *  screen hides it; null for the whole display. */
    var window: ScreenWindowTarget? by mutableStateOf(null)
        private set
    /** The computer sends a Mac's media and system keys (brightness,
     *  volume, Mission Control): the laptop deck's top row and steppers. */
    var mediaKeysOffered by mutableStateOf(false)
        private set
    /** The computer's windows, as last listed for the picker. */
    var windowChoices: List<ScreenWindowChoice> by mutableStateOf(emptyList())
        private set
    /** A list was asked for and hasn't come yet. */
    var windowsLoading by mutableStateOf(false)
        private set
    /** At least one list arrived (an empty one means no windows, not "not yet"). */
    var windowsLoaded by mutableStateOf(false)
        private set
    var windowsError: String? by mutableStateOf(null)
        private set
    private var windowsRequest: Job? = null
    /** App icons by app, so the status pill keeps the icon of a window
     *  that has since left the list. */
    private val appIcons = HashMap<String, ImageBitmap>()
    /** True for a moment after the chosen window closed and the picture
     *  went back to the whole display. */
    var windowClosedNotice by mutableStateOf(false)
        private set
    private var windowClosedTask: Job? = null
    /** "jpeg", "video" (Chromium screen capture) or "video-jpeg" (video
     *  painted from the helper's screenshots). */
    var mode: String by mutableStateOf("jpeg")
        private set
    /** The Mac has a display and the helper app to drive it. */
    var bound by mutableStateOf(false)
        private set
    /** The socket is open. */
    var connected by mutableStateOf(false)
        private set
    var lastError: String? by mutableStateOf(null)
        private set
    /** The Mac sits behind its lock screen: the picture is the lock screen
     *  and its login password can unlock it from here. */
    var locked by mutableStateOf(false)
        private set
    var unlockState: ScreenUnlockState by mutableStateOf(ScreenUnlockState.Idle)
        private set
    /** Windows behind its lock screen (or a security prompt): nothing from
     *  here can see it or type into it, so the person is told to unlock it at
     *  the computer, and the picture comes back by itself once they have —
     *  the computer says so in every status while it lasts
     *  (X: @LinChristi58144). */
    var unlockAtComputer by mutableStateOf(false)
        private set
    /** A Linux lock screen: not shown, but the password typed blind unlocks it (Discord: tangcuyu). */
    var typeToUnlock by mutableStateOf(false)
        private set
    val unlockHint: String get() = if (typeToUnlock) SCREEN_TYPE_TO_UNLOCK else SCREEN_UNLOCK_AT_COMPUTER
    private var rememberPending: String? = null
    private var autoAttempt = false
    /** Gives up on an unlock the computer never answered (its reply went out
     *  on a socket that dropped, or an older desktop), so the card is never
     *  left spinning. Longer than the desktop's own 20s limit on the helper. */
    private var unlockWatchdog: Job? = null
    /** The remembered password was tried for this lock already: a wrong one
     *  is not typed again and again. */
    private var autoUnlockTried = false
    /** A capture timeout before any picture already got its one automatic retry. */
    private var timeoutRetried = false
    private var timeoutRetryTask: Job? = null
    /** Voice input, shared by the Screen tab and the full-screen page. */
    val dictation = Dictation()
    /** True for a moment after the Mac's clipboard landed on the phone. */
    var clipboardNotice by mutableStateOf(false)
        private set
    private var clipboardNoticeTask: Job? = null

    var videoTrack: VideoTrack? by mutableStateOf(null)
        private set
    /** The Mac's sound, when the Mac sends it (older Macs don't). */
    var audioTrack: org.webrtc.AudioTrack? by mutableStateOf(null)
        private set
    /** Silence the Mac's sound on the phone. Kept across launches. */
    var soundMuted: Boolean by mutableStateOf(Defaults.bool(SOUND_MUTED_KEY))
        private set

    fun toggleSound() {
        soundMuted = !soundMuted
        Defaults.set(SOUND_MUTED_KEY, soundMuted)
        runCatching { audioTrack?.setEnabled(!soundMuted) }
    }
    var rtcState: String by mutableStateOf("idle")
        private set
    /** The Mac's menu bar and Dock, shown or auto-hidden (the Session
     *  sheet's switches); null from a computer that can't say. */
    var macChrome: ScreenMacChrome? by mutableStateOf(null)
        private set
    private var macChromeAsked = false
    /** The privacy screen on the computer's own monitors, as its status
     *  says: "off", "on", "dismissed" (lifted at the computer) or
     *  "unsupported"; null from a computer without it (ScreenPrivacy). */
    var privacyScreen: String? by mutableStateOf(null)
        private set
    private val privacy = ScreenPrivacy()
    /** The video preset (Airhand's presets): a ceiling on pixels, frames
     *  and bits. Kept across launches; switched live. */
    var quality: ScreenQuality by mutableStateOf(ScreenQuality.of(Defaults.string(ScreenQuality.KEY)))
        private set

    val qualityJson: JsonValue get() = quality.json

    fun chooseQuality(q: ScreenQuality) {
        if (q == quality) return
        quality = q
        Defaults.set(ScreenQuality.KEY, q.raw)
        if (q != ScreenQuality.Saver) Defaults.set(ScreenQuality.LAST_FULL_KEY, q.raw)
        sendQuality("quality" to qualityJson)
    }

    /** The device pixels the picture is shown in, zoom included: the Mac
     *  sends no more than that (and refines the still picture after). */
    private var viewPixels: Pair<Int, Int>? = null
    private var viewReport: Job? = null

    // MARK: - Fit to phone screen

    /** A stage's room, in dp (its steady size: the keyboard coming up
     *  doesn't reshape the Mac's display). The first is told at once, a
     *  change once it has held still (a turn, a fold, a resize). */
    fun notePhoneCanvas(room: Size, stage: Any) {
        val first = phoneFit.canvas == null; val back = phoneFit.rooms.isEmpty()
        // A stage telling again after none did holds too, even at the shape
        // it had: that shape's hold went with the room.
        if (phoneFit.note(room, stage) == null && !(back && phoneFit.rooms.isNotEmpty())) return
        phoneFit.canvas?.takeIf { !phoneFit.keyboardUp }?.let { ScreenFitPhone.rememberCanvas(it, windowDp()) }
        reportPhoneCanvas(first)
    }

    /** The software keyboard up or down (ScreenPhoneFit.keyboardUp). */
    fun noteSoftKeyboard(up: Boolean) {
        if (up == phoneFit.keyboardUp) return
        phoneFit.keyboardUp = up
        Log.view.info("screen: software keyboard ${if (up) "up: the Mac's display keeps its shape" else "down"}")
        // A shape that waited for it, if it is still another.
        if (!up) syncPhoneDisplay()
    }

    /** A stage went, or stopped telling its room (one under the full page). */
    fun dropPhoneCanvas(stage: Any) {
        val next = phoneFit.drop(stage)
        // None left telling: a shape still waiting is one already left.
        if (phoneFit.rooms.isEmpty()) { phoneReport?.cancel(); phoneReport = null; return }
        if (next != null) reportPhoneCanvas(false)
    }

    private fun reportPhoneCanvas(first: Boolean) {
        phoneReport?.cancel()
        phoneReport = null
        if (first) { syncPhoneDisplay(); return }
        val hold = phoneFit.hold(System.currentTimeMillis())
        phoneReport = app.scope.launch {
            delay(hold)
            phoneReport = null
            syncPhoneDisplay()
        }
    }

    /** The Mac's display is not of the shape told it, and still isn't a
     *  while later (a display remade takes 3–5 s): the ask went missing or
     *  the reshape failed there and the old display stayed, so the picture
     *  sat in black bars on an opened-out foldable (photo of a Duo,
     *  2026-12-10 19:59). Asked once more, once per shape: a Mac that can't,
     *  or a phone whose display another phone took, isn't asked over and
     *  over (iOS: checkPhoneShape). */
    private fun checkPhoneShape() {
        if (mismatchedPhoneShape() == null) { phoneShapeCheck?.cancel(); phoneShapeCheck = null; return }
        if (phoneShapeCheck != null) return
        phoneShapeCheck = app.scope.launch {
            delay(6000)
            phoneShapeCheck = null
            if (phoneReport != null) return@launch
            val told = mismatchedPhoneShape() ?: return@launch
            phoneShapeRetried = told
            Log.view.info("screen: the Mac's display is still ${displaySize.width.toInt()}×${displaySize.height.toInt()}, not the ${told.width.toInt()}×${told.height.toInt()} told: asked again")
            phoneFit.sent = null
            syncPhoneDisplay()
        }
    }

    /** The shape told the Mac, while its display is of another and that
     *  shape hasn't been asked again for. */
    private fun mismatchedPhoneShape(): Size? {
        if (!ScreenFitPhone.on || !connected || !bound || !phoneDisplayOffered || window != null) return null
        val told = phoneFit.sent?.size ?: return null
        if (told == phoneShapeRetried || displaySize.width <= 0f || displaySize.height <= 0f) return null
        val err = phoneDisplayMacError
        if (err != null && listOf("Another phone", "unsupported", "headless").any { err.startsWith(it) }) return null
        if (ScreenPhoneFit.drawn(displaySize.width.toInt(), displaySize.height.toInt(), told)) return null
        return told
    }

    /** Tells the Mac what the setting wants, if it changed since it was last told. */
    private fun syncPhoneDisplay() {
        // A shape waiting out its hold is told when the hold ends: told now,
        // by the Mac's answer to the shape before (a status) or the setting's
        // flow, the hold would hold nothing (iOS: syncPhoneDisplay).
        // Nor while no stage tells its room (the fold between the page and
        // the lid): the shape left is one the hand already left.
        if (phoneReport != null || (ScreenFitPhone.on && phoneFit.rooms.isEmpty()) || !connected || !bound) return
        val ask = phoneFit.ask(ScreenFitPhone.on, phoneDisplayOffered, ScreenFitPhone.size) ?: return
        val size = ask.size
        Log.view.info("screen: fit to phone ${size?.let { "${it.width.toInt()}×${it.height.toInt()}" } ?: "off"}")
        sendOnSocket(
            if (size == null) JsonValue.of("type" to "phone_display")
            else JsonValue.of("type" to "phone_display", "size" to JsonValue.of("w" to size.width.toInt(), "h" to size.height.toInt())),
        )
    }

    /** The picture's shape is about to change (onto or off the phone's
     *  display): keep the old one until a frame of the new one is drawn,
     *  for a second and a half at most. */
    private fun holdShape(old: Size) {
        if (frame == null && videoTrack == null) return
        if (!ScreenPhoneFit.reshapes(old, displaySize)) return
        if (shapeHold == null) shapeHold = old
        shapeHoldEnd?.cancel()
        shapeHoldEnd = app.scope.launch {
            delay(1500)
            releaseShape()
        }
    }

    /** A frame of w×h pixels was drawn: one at the new shape ends the hold. */
    /** The size of the picture last drawn (pixels): the video's frames,
     *  or the still's. Its shape is what the stage lays out and aims
     *  touches at (ScreenPhoneFit.pictureAspect). */
    var drawnPixels by mutableStateOf(IntSize.Zero)
        private set

    fun noteDrawn(w: Int, h: Int) {
        if (w != drawnPixels.width || h != drawnPixels.height) {
            drawnPixels = IntSize(w, h)
            if (shapeHold == null && !ScreenPhoneFit.drawn(w, h, displaySize)) {
                Log.view.info("screen video: frames ${w}x$h are not the ${displaySize.width.toInt()}x${displaySize.height.toInt()} display's shape; laid out and aimed at as drawn")
            }
        }
        if (shapeHold == null || !ScreenPhoneFit.drawn(w, h, displaySize)) return
        releaseShape()
    }

    private fun releaseShape() {
        shapeHoldEnd?.cancel()
        shapeHoldEnd = null
        if (shapeHold == null) return
        shapeMorphs += 1
        shapeHold = null
    }

    /** The stage shows the picture at `w`×`h` device pixels (its 1× fit
     *  times the zoom); told to the Mac once it has held still a moment. */
    fun noteView(w: Float, h: Float) {
        if (w < 1 || h < 1) return
        val v = Math.round(w) to Math.round(h)
        if (v == viewPixels) return
        viewPixels = v
        viewReport?.cancel()
        viewReport = app.scope.launch {
            delay(300)
            // The preset goes with it: a picture the JPEG carries (no
            // video) is held to it too, and no rtc_start told it (X: @heyiwei5).
            viewJson?.let { sendQuality("view" to it, "quality" to qualityJson) }
        }
    }

    private val viewJson: JsonValue? get() = viewPixels?.let { JsonValue.of("w" to it.first, "h" to it.second) }

    /** In the background the picture is not seen: the Mac drops to a few
     *  frames a second instead of streaming at full rate. Returning to the
     *  foreground wakes any stalled reconnect, requests a fresh keyframe,
     *  and probes input liveness so dead channels recover automatically. */
    fun noteBackground(background: Boolean) {
        if (background) {
            sendQuality("background" to true)
            return
        }
        if (holders <= 0) return
        if (socket == null || !connected) {
            tunnelMoved()
            return
        }
        sendQuality("background" to false, "refresh" to true)
        if (bound) {
            probeInput(viaRTC = rtcState == "connected" && !inputWatch.rtcInputBypassed)
        }
    }

    /** Surface recreated after backgrounding or rotation: request a fresh
     *  IDR keyframe so a still desktop does not stay black. */
    fun requestVideoRefresh() {
        if (connected && rtc != null) sendQuality("refresh" to true)
    }

    private fun sendQuality(vararg fields: Pair<String, Any?>) {
        if (socket == null) return
        sendOnSocket(JsonValue.of("type" to "rtc_quality", *fields))
    }
    /** The Mac encoder's own numbers, every couple of seconds while video streams. */
    var link: ScreenLinkStats? by mutableStateOf(null)
        private set
    var videoReady by mutableStateOf(false)
    val rtcActive: Boolean get() = rtcState == "connected" && videoTrack != null && videoReady
    /** Something to draw: a JPEG or the live track. */
    val hasPicture: Boolean get() = frame != null || rtcActive

    private var rtc: BrowserRTC? = null
    private var rtcAttempts = 0
    private var rtcRetry: Job? = null
    private var videoWatchdog: Job? = null
    private var rtcConnectWatchdog: Job? = null
    private var rtcDisconnectWatchdog: Job? = null
    private var boundWatchdog: Job? = null
    private var rtcHealthyAt: Long? = null
    private var socket: BackendSocket? = null
    private var socketLoop: Job? = null
    private var routeWatch: Job? = null
    private var reconnectBackoff: Job? = null
    private var redialedAt = 0L
    private var lastForceReconnectAt = 0L
    private val inputWatch = ScreenInputWatch()
    private var rtcInputFailures = 0
    private var holders = 0
    private var pendingDisconnect: Job? = null
    /** The window list was asked for while the socket was down: ask again
     *  once it is back. */
    private var windowsPending = false
    private var decoding = false
    private var pendingFrame: ByteArray? = null
    private var pendingFrameB64: String? = null
    private var pendingSeq: Int? = null
    private var scrollRemainder = Offset.Zero
    /** The picture stands still while the computer is still sending
     *  (ScreenFreezeWatch): shown on the picture, and rebuilt if it lasts. */
    var frozen: ScreenFreezeWatch.State? by mutableStateOf(null)
        private set
    private val freeze = ScreenFreezeWatch()
    private var freezeLoop: Job? = null
    /** The video frames the stage put on screen (its surfaces count them). */
    val videoCounter = ScreenVideoCounter()
    private var videoCounted = 0
    private var rebuiltAt: Long? = null
    /** The freeze the last rebuild was for (its start), and how many it has
     *  had: the first rebuilds the video, the next the whole link. */
    private var rebuiltFor: Pair<Long, Int>? = null
    /** Bumped by a rebuild: the stage makes its video surface anew, as
     *  leaving the Screen page and opening it again did. */
    var surfaceEpoch by mutableStateOf(0)
        private set
    /** Bumped by each new video track. */
    var videoTrackSerial by mutableStateOf(0)
        private set
    /** The video now and the surface it is to be drawn on: the stage shows
     *  the video over the still only once a frame of this one was drawn. */
    val videoKey: String get() = "$videoTrackSerial.$surfaceEpoch"
    /** Lines for the computer's log said while no socket was up. */
    private val computerLog = ArrayDeque<String>()
    private var reportedAt = 0L
    private var reportedPictures = 0
    private var lastFrameAt: Instant? = null
    /** The still pictures' bytes over the last few seconds: the link's
     *  speed when no video reports one (a relay, Discord: Axel Burks). */
    private val stillBytes = ArrayDeque<Pair<Long, Int>>()
    var stillKbps by mutableStateOf(0)
        private set

    /** The status line's word on the picture: the display's size, and once
     *  video streams the rate it arrives at; `detail` spells out codec,
     *  frame rate, quantizer and whether the link went through a relay. */
    fun pictureStatus(detail: Boolean): String {
        val size = displaySize
        val dims = if (size.width > 0) "${size.width.toInt()} × ${size.height.toInt()}" else "Display"
        if (!rtcActive) {
            val at = stillBytes.lastOrNull()?.first ?: return dims
            if (stillKbps <= 0 || SystemClock.elapsedRealtime() - at > 5000) return dims
            return "$dims · ${ScreenLinkStats.rate(stillKbps)}"
        }
        val link = link ?: return "$dims · Live"
        return if (detail) link.detail else "$dims · ${link.brief}"
    }

    // MARK: - Lifetime

    /** A view that shows the screen came up; the first one opens the socket. */
    fun retain() {
        holders += 1
        pendingDisconnect?.cancel()
        pendingDisconnect = null
        if (holders == 1) {
            connect()
            ScreenAwake.hold(true)
        }
    }

    /** …and went away; the last one closes it — a moment later, so a view
     *  that steps aside for a sheet (the window picker) and comes straight
     *  back keeps the picture and the socket instead of reconnecting. */
    fun release() {
        val had = holders
        holders = maxOf(0, holders - 1)
        if (holders != 0) return
        if (had == 1) ScreenAwake.hold(false)
        pendingDisconnect?.cancel()
        pendingDisconnect = app.scope.launch {
            delay(1500)
            if (!isActive || holders != 0) return@launch
            pendingDisconnect = null
            disconnect(leaving = true)
        }
    }

    fun reconnect(leaving: Boolean = false) {
        disconnect(leaving = leaving)
        if (holders > 0) connect()
    }

    /** Show another of the computer's monitors: leaves any virtual phone
     *  display immediately and reopens on the chosen physical display (Discord: 思维怪怪). */
    fun choose(display: Int) {
        val wasFit = ScreenFitPhone.on || phoneDisplayShown
        if (!wasFit && display == displayId && window == null) return
        chooseDesktop(display)
    }

    /** The whole of a display (null: the one the computer picks), leaving
     *  any window or virtual phone display. */
    fun chooseDesktop(display: Int?) {
        val wasFit = ScreenFitPhone.on || phoneDisplayShown
        if (wasFit) ScreenFitPhone.set(false)
        val target = display ?: displayId
        if (!wasFit && window == null && chosenWindowId == null && target == displayId) return
        chosenWindowId = null
        window = null
        cursorAt = null
        if (display != null) {
            chosenDisplayId = display
            displayId = display
        } else if (wasFit) {
            chosenDisplayId = null
        }
        displaySize = Size.Zero
        reconnect(leaving = wasFit)
    }

    /** Switch to the Mac's virtual display shaped to this device (Discord: 思维怪怪). */
    fun chooseFitPhone() {
        val wasWindow = window != null || chosenWindowId != null
        val wasOff = !ScreenFitPhone.on
        ScreenFitPhone.set(true)
        chosenDisplayId = null
        if (wasWindow) {
            chosenWindowId = null
            window = null
            cursorAt = null
            displaySize = Size.Zero
            reconnect()
            return
        }
        if (wasOff || !phoneDisplayShown) {
            phoneFit.sent = null
            syncPhoneDisplay()
        }
    }

    /** A link the computer is opening in its browser for this sheet; null
     *  once it has answered. */
    var openingLink: String? by mutableStateOf(null)
        private set

    /** The tab of the computer's Chrome the link opened in, when its Chrome
     *  Relay is connected: the sheet then shows that tab alone, driven like a
     *  browser of this device's own (the Remote Browser), not the screen. */
    var chromeTab: Int? by mutableStateOf(null)
        private set

    /** The page of `chromeTab`, over `/ws/chrome?tab=`. */
    val remoteBrowser: BrowserLiveModel by lazy { BrowserLiveModel(app) }

    sealed interface OpenLinkResult {
        data object Opened : OpenLinkResult
        /** The computer's Alma predates it. */
        data object Unsupported : OpenLinkResult
        data class Failed(val message: String) : OpenLinkResult
    }

    /** Opens link in the computer's own browser, where its sign-ins and its
     *  localhost are; once the computer names the window it landed in, the
     *  picture is that window alone (the whole screen when it can't tell). */
    suspend fun openOnComputer(link: String): OpenLinkResult {
        val backend = backend ?: return OpenLinkResult.Failed("Not connected to the computer.")
        openingLink = link
        try {
            val r = try {
                backend.post("/api/herdr/open-url", JsonValue.of("url" to link, "chrome" to true))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                return OpenLinkResult.Failed(e.message ?: e.toString())
            }
            val json = r.json
            if (r.status == 404 || json?.obj == null) return OpenLinkResult.Unsupported
            if (!r.isOK) return OpenLinkResult.Failed(json["error"]?.get("message")?.string ?: "HTTP ${r.status}")
            if (openingLink != link) return OpenLinkResult.Opened // the sheet moved on
            val tab = json["chrome"]?.get("tabId")?.int
            if (tab != null && tab > 0) {
                chromeTab = tab
                return OpenLinkResult.Opened
            }
            val w = json["window"]?.let { ScreenWindowTarget.from(it) }
            if (w != null && w.id > 0 && w.id != window?.id) {
                chosenWindowId = w.id
                window = w
                cursorAt = null
                displaySize = Size.Zero
                reconnect()
            }
            return OpenLinkResult.Opened
        } finally {
            if (openingLink == link) openingLink = null
        }
    }

    /** Only this window: the socket reopens on it, and touches land in it. */
    fun choose(window: ScreenWindowChoice) {
        if (window.id == this.window?.id) return
        chosenWindowId = window.id
        this.window = window.target
        cursorAt = null
        window.icon?.let { appIcons[iconKey(window.bundleId, window.app)] = it }
        // Its display, so a window that closes falls back to the screen it was on.
        window.displayId?.let { chosenDisplayId = it; displayId = it }
        displaySize = Size.Zero
        reconnect()
    }

    /** The app icon for the window the picture shows, if a list carried it. */
    val windowIcon: ImageBitmap?
        get() = window?.let { w -> windowChoices.firstOrNull { it.id == w.id }?.icon ?: appIcons[iconKey(w.bundleId, w.app)] }

    private fun iconKey(bundleId: String?, app: String) = bundleId ?: app

    /** Ask the computer for its windows (the picker opening, or a refresh). */
    fun requestWindows() {
        windowsError = null
        windowsLoading = true
        windowsRequest?.cancel()
        if (DevFlags.screenWindows.isNotEmpty()) {
            windowsRequest = app.scope.launch { fakeWindows() }
            return
        }
        if (socket != null && connected) {
            windowsPending = false
            sendOnSocket(JsonValue.of("type" to "windows"))
        } else {
            // Reconnecting: ask as soon as the socket is back rather than
            // leaving the picker with "Not connected".
            windowsPending = true
        }
        // A desktop that never answers isn't left spinning.
        windowsRequest = app.scope.launch {
            delay(10_000)
            if (!isActive || !windowsLoading) return@launch
            windowsLoading = false
            val unsent = windowsPending
            windowsPending = false
            windowsError = if (unsent) lastError ?: "Not connected to the computer." else "The computer didn't answer."
        }
    }

    private fun receiveWindows(json: JsonValue) {
        if (json["light"]?.bool == true) {
            // The orb's list: the order and the front window, with the
            // snapshots and icons already here kept; the picker's own ask
            // goes on waiting.
            if (json["error"]?.string != null) return
            if (json["unchanged"]?.bool == true) {
                orbListsSeen++
                return
            }
            app.scope.launch {
                val list = withContext(Dispatchers.Default) {
                    json["windows"]?.array.orEmpty().mapNotNull(ScreenWindowChoice::decode)
                }
                val old = windowChoices.associateBy { it.id }
                val merged = list.map { c ->
                    c.copy(icon = c.icon ?: old[c.id]?.icon ?: appIcons[iconKey(c.bundleId, c.app)], thumb = old[c.id]?.thumb)
                }
                for (w in merged) w.icon?.let { appIcons[iconKey(w.bundleId, w.app)] = it }
                if (merged != windowChoices) windowChoices = merged
                orbListsSeen++
            }
            return
        }
        windowsRequest?.cancel()
        windowsRequest = app.scope.launch {
            val list = withContext(Dispatchers.Default) {
                json["windows"]?.array.orEmpty().mapNotNull(ScreenWindowChoice::decode)
            }
            if (!isActive) return@launch
            applyWindows(list, json["error"]?.string)
        }
    }

    private fun applyWindows(list: List<ScreenWindowChoice>, error: String?) {
        for (w in list) w.icon?.let { appIcons[iconKey(w.bundleId, w.app)] = it }
        windowChoices = list
        windowsError = error
        windowsLoading = false
        windowsLoaded = true
    }

    /** The tunnel came back or switched between relay and LAN: wake any
     *  reconnect backoff immediately instead of waiting up to 8s. */
    private fun tunnelMoved() {
        redialedAt = SystemClock.elapsedRealtime()
        reconnectBackoff?.cancel()
        if (holders > 0 && socketLoop == null) connect()
    }

    private fun watchBound() {
        boundWatchdog?.cancel()
        boundWatchdog = app.scope.launch {
            delay(6_000)
            if (!isActive || !connected || bound || holders <= 0) return@launch
            forceReconnect("no initial status after 6s")
        }
    }

    private fun connect() {
        if (socketLoop != null) return
        val backend = backend ?: return
        lastError = null
        unlockAtComputer = false
        typeToUnlock = false
        macChrome = null
        macChromeAsked = false
        privacyScreen = null
        privacy.reconnected()
        routeWatch?.cancel()
        routeWatch = app.scope.launch {
            androidx.compose.runtime.snapshotFlow { app.route }.drop(1).collect { tunnelMoved() }
        }
        socketLoop = app.scope.launch {
            // "Fit to phone screen" switched in Settings while the screen is open.
            launch { androidx.compose.runtime.snapshotFlow { ScreenFitPhone.on to ScreenFitPhone.size }.collect { syncPhoneDisplay() } }
            var attempt = 0
            while (isActive) {
                var connectedAt = 0L
                // A first socket asks with the room it will be fitted to:
                // the page works it out in its first layout.
                if (attempt == 0 && ScreenFitPhone.on && chosenWindowId == null) {
                    val start = android.os.SystemClock.elapsedRealtime()
                    while (fitQuery() == null && android.os.SystemClock.elapsedRealtime() - start < FIRST_ROOM_WAIT_MS && isActive) delay(20)
                    Log.view.info("screen socket: first ask ${fitQuery() ?: "with no fit"} after ${android.os.SystemClock.elapsedRealtime() - start} ms")
                }
                try {
                    val s = backend.socket(socketPath())
                    socket = s
                    connected = true
                    connectedAt = android.os.SystemClock.elapsedRealtime()
                    buttonHeld = false
                    inputWatch.resetForSocket()
                    rtcInputFailures = 0
                    phoneFit.sent = null
                    privacy.reconnected()
                    lastError = null
                    attempt = 0
                    freeze.reset(connectedAt)
                    watchFreezes()
                    watchBound()
                    flushComputerLog()
                    for (m in s.messages) {
                        when (m) {
                            is SocketMessage.Text -> {
                                val json = JsonValue.parse(m.text) ?: continue
                                handle(json)
                            }
                            is SocketMessage.Data -> {
                                // [0x01][seq u32 BE][width u16 BE][height u16 BE][jpeg]
                                val d = m.data
                                if (d.size <= 9 || d[0] != 0x01.toByte()) continue
                                val seq = ((d[1].toInt() and 0xFF) shl 24) or
                                    ((d[2].toInt() and 0xFF) shl 16) or
                                    ((d[3].toInt() and 0xFF) shl 8) or
                                    (d[4].toInt() and 0xFF)
                                enqueue(d.copyOfRange(9, d.size), seq)
                            }
                        }
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    lastError = me.yetone.alma.support.ErrorText.of(e, e.toString())
                }
                if (!isActive) return@launch
                boundWatchdog?.cancel()
                boundWatchdog = null
                connected = false
                bound = false
                buttonHeld = false
                inputWatch.resetForSocket()
                phoneDrawsPointer = DevFlags.screenMouse
                // An unlock in flight was answered on the socket that just
                // dropped, if at all: the next socket's status says whether
                // the computer is still locked, and the card starts over.
                abandonUnlock()
                stopRTC("closed")
                rtcAttempts = 0
                if (SystemClock.elapsedRealtime() - redialedAt < 3_000L) {
                    redialedAt = 0L
                    attempt = 0
                    continue
                }
                if (connectedAt > 0L && android.os.SystemClock.elapsedRealtime() - connectedAt >= 5_000L) {
                    attempt = 0
                    continue
                }
                attempt += 1
                val wait = minOf(8.0, 1.0 * 1.6.pow((attempt - 1).toDouble()))
                val sleeper = launch { delay((wait * 1000).toLong()) }
                reconnectBackoff = sleeper
                sleeper.join()
                reconnectBackoff = null
            }
        }
    }

    /** `/ws/screen`, with the display and window the phone picked. */
    private fun socketPath(): String {
        // ack=1: each JPEG drawn is acked, so the computer sends only the
        // newest frames (screen-frame-flow.ts), and says it is alive (pulse).
        // bin=1: raw JPEG frames prefixed with 9-byte binary header (no base64).
        val query = listOfNotNull(
            "ack=1",
            "bin=1",
            chosenDisplayId?.let { "display=$it" },
            chosenWindowId?.let { "window=$it" },
            fitQuery(),
        )
        return "/ws/screen?" + query.joinToString("&")
    }

    /** "Fit to phone screen" asked with the socket itself (`?fit=WxH`): the
     *  Mac makes the phone's display before its first status and picture
     *  (screen-live.ts FIT_FIRST_WAIT_MS), so the screen opens fitted
     *  instead of showing the Mac's own display in black bars for the 3–5 s
     *  the display takes, then jumping. The stage's room, else the one a
     *  stage last had in a window of this size. The ask after the status
     *  still goes (a Mac that doesn't know `fit` makes it then). iOS: fitQuery. */
    /** The room the full page's stage will tell, worked out by the page
     *  while it waits for the first picture (the stage comes with it), and
     *  the window it was in: the `?fit=` of a first socket with no room yet
     *  noted in a window of this size. Without it the Mac sent its own
     *  display first and made the phone's only once the stage had seen
     *  that: about 2 s of its landscape screen (iOS: firstRoom). */
    private var firstRoom: Pair<Size, IntSize>? = null

    /** The full page, before its first picture: the room its stage will
     *  tell (null: one it can't know before, the pad's or the panel's). */
    fun noteFirstRoom(room: Size?) {
        firstRoom = room?.let { Size(it.width.roundToInt().toFloat(), it.height.roundToInt().toFloat()) }
            ?.takeIf { it.width >= 100f && it.height >= 100f }?.let { it to windowDp() }
    }

    internal fun fitQuery(): String? {
        if (!ScreenFitPhone.on || chosenWindowId != null) return null
        // A stage's room first; then the page's own, worked out before its
        // stage came, in this window: exact, where a remembered one may be
        // from a layout switched since.
        val window = windowDp()
        val canvas = phoneFit.canvas ?: firstRoom?.takeIf { it.second == window }?.first
            ?: ScreenFitPhone.rememberedCanvas(window) ?: return null
        val p = ScreenFitPhone.size.points(canvas)
        return "fit=${p.width.toInt()}x${p.height.toInt()}"
    }

    private fun windowDp(): IntSize = Platform.context.resources.configuration.let { IntSize(it.screenWidthDp, it.screenHeightDp) }

    /** [leaving]: the page closed for good, so the computer locks itself again at once if the phone unlocked it, rather than waiting 30s for a socket that may come back (Discord: lucas). */
    private fun disconnect(leaving: Boolean = false) {
        routeWatch?.cancel()
        routeWatch = null
        reconnectBackoff?.cancel()
        reconnectBackoff = null
        boundWatchdog?.cancel()
        boundWatchdog = null
        socketLoop?.cancel()
        socketLoop = null
        freezeLoop?.cancel()
        freezeLoop = null
        frozen = null
        buttonHeld = false
        inputWatch.resetForSocket()
        rtcInputFailures = 0
        stopRTC("closed")
        rtcAttempts = 0
        val bye = if (leaving && bound) JsonValue.of("type" to "leave").text else null
        socket?.let { s ->
            app.scope.launch {
                try {
                    if (bye != null) s.send(bye)
                    s.close()
                } catch (_: Throwable) {}
            }
        }
        socket = null
        connected = false
        bound = false
        phoneDrawsPointer = DevFlags.screenMouse
        frame = null
        locked = false
        windowsRequest?.cancel()
        windowsLoading = false
        abandonUnlock()
        autoUnlockTried = false
        dictation.cancel()
        keyboardShown = false
        localInputShown = false
        focusSecure = false
        keyboardCovers = false
    }

    /** A drawn stand-in desktop for headless runs with no Mac picture. */
    private fun seedFakeFrame() {
        val bmp = Bitmap.createBitmap(960, 540, Bitmap.Config.ARGB_8888)
        val c = Canvas(bmp)
        c.drawColor(android.graphics.Color.rgb(41, 46, 61))
        val p = Paint().apply { color = android.graphics.Color.argb(230, 255, 255, 255) }
        c.drawRect(0f, 0f, 960f, 24f, p)
        p.color = android.graphics.Color.argb(31, 255, 255, 255)
        c.drawRect(120f, 80f, 680f, 460f, p)
        c.drawRect(700f, 140f, 920f, 440f, p)
        frame = bmp.asImageBitmap()
        if (displaySize == Size.Zero) displaySize = Size(1920f, 1080f)
    }

    /** Feed a message as if the Mac had sent it (screenshot runs). */
    fun debugReceive(json: JsonValue) = handle(json)
    /** Tests: a frame of the display, as one from the Mac. */
    fun debugFrame(bmp: ImageBitmap) { frame = bmp }

    /**
     * A capture that timed out (or was cut short by the computer rebuilding
     * its helper connection) before any picture arrived is retried once on
     * its own, by reopening the socket; only a second one is shown. The
     * helper going away is told apart, and neither is shown in the helper's
     * own words.
     */
    private fun handleError(message: String?, code: String?) {
        val kind = ScreenCaptureError.kind(code, message)
        if (kind == ScreenErrorKind.Timeout && !hasPicture && !timeoutRetried) {
            timeoutRetried = true
            timeoutRetryTask?.cancel()
            timeoutRetryTask = app.scope.launch {
                delay(TIMEOUT_RETRY_DELAY_MS)
                if (!hasPicture && holders > 0) reconnect()
            }
            return
        }
        lastError = ScreenCaptureError.text(kind, message)
    }

    private fun handle(json: JsonValue) {
        when (json["type"]?.string) {
            "status" -> {
                val target = displayId to window?.id
                bound = json["bound"]?.bool ?: false
                if (!bound) scrollInfo = null
                val before = displaySize
                val wasShown = phoneDisplayShown
                phoneDisplayOffered = json["phoneDisplay"]?.bool != null
                mediaKeysOffered = json["mediaKeys"]?.bool ?: false
                phoneDisplayShown = json["phoneDisplay"]?.bool ?: false
                val w = json["width"]?.double
                val h = json["height"]?.double
                if (w != null && h != null && w > 0 && h > 0) displaySize = Size(w.toFloat(), h.toFloat())
                if (wasShown != phoneDisplayShown) holdShape(before)
                if (bound) {
                    ScreenFitPhone.noteError(
                        if (!phoneDisplayOffered) (if (ScreenFitPhone.on) ScreenFitPhone.unsupported else null)
                        else json["phoneDisplayError"]?.string?.let(ScreenFitPhone::reason),
                    )
                }
                phoneDisplayMacError = json["phoneDisplayError"]?.string
                checkPhoneShape()
                json["displayId"]?.double?.let { displayId = it.toInt() }
                json["displays"]?.array?.let { list -> displays = list.mapNotNull(ScreenDisplayChoice::from) }
                json["mode"]?.string?.let { mode = it }
                json["platform"]?.string?.takeIf { it.isNotEmpty() }?.let { hostPlatform = it }
                val desk = json["desktop"]?.string?.takeIf { it.isNotEmpty() }
                if (desk != null) hostDesktop = desk
                else if (json["platform"] != null) hostDesktop = null
                unlockAtComputer = bound && (json["unlockAtComputer"]?.bool ?: false)
                typeToUnlock = unlockAtComputer && (json["typeToUnlock"]?.bool ?: false)
                // A Linux lock screen the computer types the password into
                // (`typeUnlock`, newer desktops): the same password card as a
                // Mac's, remembered and tried by itself (Discord: tangcuyu).
                applyLocked((json["locked"]?.bool ?: false) || (typeToUnlock && json["typeUnlock"]?.bool == true) || DevFlags.screenLocked)
                applyWindowStatus(json)
                json["macChrome"]?.let(ScreenMacChrome::from)?.let { macChrome = it }
                if (bound) syncMacChrome()
                val (privacyState, raisePrivacy) = privacy.status(json["privacyScreen"]?.string, ScreenPrivacyScreen.on)
                privacyScreen = privacyState
                if (raisePrivacy) sendOnSocket(JsonValue.of("type" to "privacy_screen", "on" to true))
                // A clean status clears a complaint from before, such as the
                // ask to approve sharing, so it isn't shown as a failure later.
                lastError = json["error"]?.string ?: (if (bound) null else lastError)
                if (bound) { boundWatchdog?.cancel(); boundWatchdog = null }
                if (!bound) frame = null
                if (bound) requestRTC()
                if (bound) sendMouseMode()
                if (bound) syncPhoneDisplay()
                if (bound && frame == null && DevFlags.screenFakeFrame) seedFakeFrame()
                // Another display or window (the computer's pick, or a closed
                // window): the pointer starts over in its middle.
                if (target != (displayId to window?.id)) cursorAt = null
            }
            "frame" -> {
                val b64 = json["data"]?.string ?: return
                if (!bound) { bound = true; requestRTC() }
                // Pictures flow again: an earlier capture complaint is over,
                // and a later timeout earns its own automatic retry.
                timeoutRetried = false
                if (lastError != null) lastError = null
                unlockAtComputer = false
                typeToUnlock = false
                enqueueBase64(b64, json["seq"]?.double?.toInt())
            }
            "viewport" -> {
                // The frames' pixel size, smaller than the display when the
                // picture is sent at the phone's size: the status's size is
                // the one input is aimed in, this only stands in before it
                // (Discord: Been, the pointer pulled away as they alternated).
                val w = json["width"]?.double
                val h = json["height"]?.double
                if (displaySize == Size.Zero && w != null && h != null && w > 0 && h > 0) displaySize = Size(w.toFloat(), h.toFloat())
            }
            "rtc_offer" -> {
                val sdp = json["sdp"]?.string ?: return
                val rtc = rtc ?: return
                rtc.accept(sdp, json["iceServers"], DevFlags.rtcRelayOnly, wantsMotion = json["motion"]?.bool == true)
            }
            "rtc_ice" -> json["candidate"]?.let { rtc?.add(it) }
            "rtc" -> {
                val state = json["state"]?.string ?: ""
                if (state == "failed" || state == "closed" || state == "unavailable") stopRTC(state)
                if (json["retry"]?.bool == true) {
                    // The computer dropped a video that stopped (its watchdog):
                    // the stills carry the picture while a new one starts.
                    Log.view.info("[ScreenLive] the computer dropped a stopped video; starting a new one")
                    rtcAttempts = 0
                    scheduleRTCRetry()
                }
            }
            "pulse" -> {
                json["inputSeq"]?.double?.toInt()?.let { ack ->
                    inputWatch.noteServerSupported()
                    handleInputAck(ack)
                }
                freeze.pulse(
                    json["mode"]?.string ?: "jpeg",
                    json["seq"]?.double?.toInt() ?: 0,
                    json["frames"]?.double?.toInt(),
                    android.os.SystemClock.elapsedRealtime(),
                )
            }
            "input_ack" -> json["seq"]?.double?.toInt()?.let { handleInputAck(it) }
            "rtc_stats" -> {
                if (rtc == null) return
                link = ScreenLinkStats.from(json)
            }
            "unlock_result" -> finishUnlock(json)
            "focus" -> noteFocus(json)
            "pointer" -> phoneDrawsPointer = json["phone"]?.bool ?: false
            "cursor" -> {
                if (json["id"]?.string != cursorShape?.id) ScreenCursorShape.from(json)?.let { cursorShape = it }
            }
            "windows" -> receiveWindows(json)
            "workspaces" -> {
                val list = json["workspaces"]?.array?.mapNotNull(ScreenWorkspace::from).orEmpty()
                if (list != workspaces) workspaces = list
            }
            "scroll_info" -> ScreenScrollInfo.from(json).let { if (it != scrollInfo) scrollInfo = it }
            "error" -> handleError(json["message"]?.string, json["code"]?.string)
            "clipboard" -> {
                // Copied on the Mac while we watch: it is the phone's now too.
                val text = json["text"]?.string
                if (text.isNullOrEmpty()) return
                Pasteboard.string = text
                clipboardNotice = true
                clipboardNoticeTask?.cancel()
                clipboardNoticeTask = app.scope.launch {
                    delay(2400)
                    if (!isActive) return@launch
                    clipboardNotice = false
                }
            }
        }
    }

    /** What a status says about the window: shown, closed, or (behind the
     *  lock screen, or before the picture binds) not said at all. */
    private fun applyWindowStatus(json: JsonValue) {
        windowsSupported = (json["windows"]?.bool ?: false) || DevFlags.screenWindows.isNotEmpty()
        windowOrbSupported = (json["windowOrb"]?.bool ?: false) || DevFlags.screenWindows.isNotEmpty()
        windowCloseKind = json["windowClose"]?.string ?: if (DevFlags.screenWindows.isNotEmpty()) "mac" else null
        windowFocusSupported = (json["windowFocus"]?.bool ?: false) || DevFlags.screenWindows.isNotEmpty()
        if (windowsPending && windowsSupported && socket != null && connected) {
            windowsPending = false
            sendOnSocket(JsonValue.of("type" to "windows"))
        }
        if (json["windowClosed"]?.bool == true) {
            val had = chosenWindowId != null || window != null
            chosenWindowId = null
            window = null
            if (had) showWindowClosed()
            return
        }
        val shown = json["window"]?.let(ScreenWindowTarget::from)
        if (shown != null) {
            window = shown
            if (chosenWindowId == null) chosenWindowId = shown.id
            return
        }
        // The lock screen hides the window, and it comes back once unlocked:
        // hold on to it until then.
        if (locked || !bound) return
        if (!windowsSupported) chosenWindowId = null
        // A Mac that never got (or no longer honours) the ask is showing
        // the whole display.
        if (chosenWindowId == null) window = null
    }

    private fun showWindowClosed() {
        windowClosedNotice = true
        windowClosedTask?.cancel()
        windowClosedTask = app.scope.launch {
            delay(2400)
            if (!isActive) return@launch
            windowClosedNotice = false
        }
    }

    /** A made-up window list for screenshot runs (ALMA_DEV_SCREEN_WINDOWS):
     *  "loading" stays on the placeholders, "empty" lists nothing. */
    private suspend fun fakeWindows() {
        val mode = DevFlags.screenWindows
        if (mode == "loading") return
        delay(900)
        val list = if (mode == "empty") emptyList() else withContext(Dispatchers.Default) { ScreenFakeWindows.make() }
        applyWindows(list, null)
    }

    // MARK: - WebRTC upgrade

    private fun requestRTC() {
        if (DevFlags.rtcDisabled || rtc != null || rtcRetry != null || !connected || socket == null) return
        if (rtcAttempts >= 3) return
        rtcAttempts += 1
        videoReady = false
        rtcState = "connecting"
        var peerRef: BrowserRTC? = null
        val peer = BrowserRTC(onAudio = { track ->
            runCatching { track.setEnabled(!soundMuted) }
            audioTrack = track
        }) { event ->
            when (event) {
                is BrowserRTC.Event.Answer -> sendOnSocket(JsonValue.of("type" to "rtc_answer", "sdp" to event.sdp))
                is BrowserRTC.Event.Ice -> sendOnSocket(JsonValue.of("type" to "rtc_ice", "candidate" to event.json))
                is BrowserRTC.Event.State -> {
                    Log.view.debug("[ScreenLive] rtc ${event.name}")
                    rtcState = event.name
                    when (event.name) {
                        "connected" -> {
                            rtcConnectWatchdog?.cancel()
                            rtcConnectWatchdog = null
                            rtcDisconnectWatchdog?.cancel()
                            rtcDisconnectWatchdog = null
                            watchForVideo()
                        }
                        "disconnected" -> {
                            rtcHealthyAt = null
                            peerRef?.let { watchDisconnected(it) }
                        }
                        "failed", "closed" -> {
                            stopRTC(event.name)
                            scheduleRTCRetry()
                        }
                    }
                }
                is BrowserRTC.Event.Track -> {
                    videoTrackSerial += 1
                    videoTrack = event.track
                    videoCounted = videoCounter.count
                }
                is BrowserRTC.Event.InputChannelOpen -> {
                    if (event.open && bound && inputWatch.supported && !inputWatch.rtcInputBypassed) {
                        probeInput(viaRTC = true)
                    }
                }
            }
        }
        peerRef = peer
        rtc = peer
        watchConnecting(peer)
        // `audio`: the Mac sends its sound along (a desktop that predates it
        // ignores the field and sends the picture alone).
        // `view`/`quality`: no more pixels, frames or bits than the phone
        // shows and its preset allows (an older desktop ignores them).
        sendOnSocket(JsonValue.of("type" to "rtc_start", "relayOnly" to DevFlags.rtcRelayOnly, "audio" to true, "quality" to qualityJson, "view" to viewJson))
    }

    /** The Mac stops sending stills once the link connects, so a video the
     *  phone cannot draw (a decoder that refuses the stream, packets that
     *  never arrive) would leave the picture empty for good. With no first
     *  frame soon after connecting, fall back to stills for this session. */
    private fun watchForVideo() {
        videoWatchdog?.cancel()
        videoWatchdog = app.scope.launch {
            delay(5000)
            if (!isActive || rtcState != "connected" || videoReady) return@launch
            Log.view.info("[ScreenLive] no video frame 5s after connecting; retrying video (attempt $rtcAttempts)")
            stopRTC("failed")
            scheduleRTCRetry()
        }
    }

    /** A link that never gets past connecting is dropped and tried again
     *  rather than left hanging (iOS: watchConnecting). */
    private fun watchConnecting(peer: BrowserRTC) {
        rtcConnectWatchdog?.cancel()
        rtcConnectWatchdog = app.scope.launch {
            delay(12_000)
            if (!isActive || rtc !== peer || rtcState == "connected") return@launch
            Log.view.info("[ScreenLive] still $rtcState 12s after asking; trying again")
            stopRTC("failed")
            scheduleRTCRetry()
        }
    }

    /** ICE entered `disconnected` and did not bounce back quickly: drop the
     *  wedged peer and start a fresh one rather than freezing on a stale still. */
    private fun watchDisconnected(peer: BrowserRTC) {
        rtcDisconnectWatchdog?.cancel()
        rtcDisconnectWatchdog = app.scope.launch {
            delay(4_000)
            if (!isActive || rtc !== peer || rtcState != "disconnected") return@launch
            Log.view.info("[ScreenLive] still disconnected 4s later; rebuilding video")
            stopRTC("failed")
            rtcAttempts = 0
            scheduleRTCRetry()
        }
    }

    private fun scheduleRTCRetry() {
        if (rtcRetry != null || rtcAttempts >= 3) return
        rtcRetry = app.scope.launch {
            delay(maxOf(1000L, (6.0 * rtcAttempts * 1000).toLong()))
            if (!isActive) return@launch
            rtcRetry = null
            if (bound) requestRTC()
        }
    }

    private fun stopRTC(state: String) {
        rtcRetry?.cancel()
        rtcRetry = null
        videoWatchdog?.cancel()
        videoWatchdog = null
        rtcConnectWatchdog?.cancel()
        rtcConnectWatchdog = null
        rtcDisconnectWatchdog?.cancel()
        rtcDisconnectWatchdog = null
        rtcHealthyAt = null
        val had = rtc != null
        rtc?.close()
        rtc = null
        videoTrack = null
        audioTrack = null
        videoReady = false
        link = null
        buttonHeld = false
        inputWatch.resetForRTC()
        rtcState = if (had) state else "idle"
        if (had) sendOnSocket(JsonValue.of("type" to "rtc_stop"))
    }

    // MARK: - Freezes

    /** Looks at the picture twice a second while the socket is up. */
    private fun watchFreezes() {
        freezeLoop?.cancel()
        freezeLoop = app.scope.launch {
            while (isActive) {
                delay(500)
                checkFreeze(android.os.SystemClock.elapsedRealtime())
            }
        }
    }

    private fun checkFreeze(now: Long) {
        val n = videoCounter.count
        if (n != videoCounted) {
            videoCounted = n
            freeze.drew(null, now)
        } else if (rtcActive && videoCounter.surfacesUp == 0) {
            // No stage on screen: nothing frozen for anyone to see.
            freeze.drew(null, now)
        }
        val was = frozen
        val state = if (connected && bound && !unlockAtComputer && !DevFlags.screenFakeFrame) freeze.check(now) else null
        if (state != was) {
            frozen = state
            if (state != null) {
                tellComputer("picture frozen (${state.cause.text}, ${if (rtcActive) "video" else "stills"})")
            } else if (was != null) {
                tellComputer("picture moving again after ${String.format(Locale.US, "%.1f", (now - was.since) / 1000.0)}s (${was.cause.text})")
                rebuiltFor = null
            }
        }
        if (rtcActive) {
            val h = rtcHealthyAt
            if (h == null) {
                rtcHealthyAt = now
            } else if (rtcAttempts > 0 && now - h >= 5_000L) {
                rtcAttempts = 0
            }
        } else {
            rtcHealthyAt = null
        }
        if (connected && bound && !DevFlags.screenFakeFrame) {
            when (inputWatch.check(now)) {
                ScreenInputWatch.Action.BypassAndRebuildRTC -> {
                    rtcInputFailures += 1
                    tellComputer("input: data channel unacked (#$rtcInputFailures); falling back to socket")
                    if (rtcInputFailures == 1 && rtc != null) {
                        stopRTC("failed")
                        rtcAttempts = 0
                        scheduleRTCRetry()
                    }
                }
                ScreenInputWatch.Action.ReconnectSocket -> {
                    forceReconnect("input unacked on socket")
                    return
                }
                null -> {}
            }
        }
        val since = rebuiltAt
        if (state != null && freeze.frozenFor(now) >= ScreenFreezeWatch.REBUILD_AFTER && (since == null || now - since >= 10_000)) {
            rebuiltAt = now
            rebuild(state, now)
        }
        if (now - reportedAt >= 5_000) reportViewer(now)
    }

    /** Tears down a wedged socket and dials a fresh one while keeping the last
     *  picture on screen so recovery is seamless. */
    private fun forceReconnect(reason: String) {
        val now = SystemClock.elapsedRealtime()
        if (now - lastForceReconnectAt < 2_000L) return
        lastForceReconnectAt = now
        tellComputer("$reason; reconnecting")
        boundWatchdog?.cancel()
        boundWatchdog = null
        reconnectBackoff?.cancel()
        reconnectBackoff = null
        socketLoop?.cancel()
        socketLoop = null
        freezeLoop?.cancel()
        freezeLoop = null
        socket?.let { s -> app.scope.launch { try { s.close() } catch (_: Throwable) {} } }
        socket = null
        connected = false
        bound = false
        buttonHeld = false
        inputWatch.resetForSocket()
        stopRTC("closed")
        rtcAttempts = 0
        if (holders > 0) connect()
    }

    /** A freeze that lasted: rebuild what carries the picture, and the
     *  surface that shows it. A freeze the first rebuild did not end gets
     *  the whole link anew, which is what leaving the page and coming back
     *  did by hand. */
    private fun rebuild(state: ScreenFreezeWatch.State, now: Long) {
        val secs = String.format(Locale.US, "%.1f", (now - state.since) / 1000.0)
        val prev = rebuiltFor
        val count = if (prev != null && prev.first == state.since) prev.second + 1 else 1
        rebuiltFor = state.since to count
        surfaceEpoch += 1
        if (state.cause == ScreenFreezeWatch.Cause.VideoLost && rtc != null && count == 1) {
            tellComputer("picture frozen ${secs}s with the video sending; starting a new video")
            stopRTC("failed")
            rtcAttempts = 0
            scheduleRTCRetry()
            return
        }
        // The socket itself is stuck (no pulse, or stills sent and never
        // here), or a new video did not help: a new link. The last picture
        // stays up meanwhile.
        forceReconnect("picture frozen ${secs}s (${state.cause.text}${if (count > 1) ", rebuild $count" else ""})")
    }

    /** A line for the phone's log and the computer's (`viewer_log`, which
     *  the computer writes to its own log), so a freeze in the wild leaves
     *  its trace where it can be read. Said with no socket up, it waits for
     *  the next one. */
    private fun tellComputer(line: String) {
        Log.view.info("[ScreenLive] $line")
        computerLog.addLast(line)
        while (computerLog.size > 12) computerLog.removeFirst()
        flushComputerLog()
    }

    private fun flushComputerLog() {
        if (!connected || socket == null || computerLog.isEmpty()) return
        for (line in computerLog) sendOnSocket(JsonValue.of("type" to "viewer_log", "line" to line.take(240)))
        computerLog.clear()
    }

    /** What the phone drew, for the computer's log and diagnostics. */
    private fun reportViewer(now: Long) {
        val span = now - reportedAt
        val drawn = freeze.pictures - reportedPictures
        reportedAt = now
        reportedPictures = freeze.pictures
        if (!connected || socket == null || span >= 60_000) return
        val f = frozen
        sendOnSocket(JsonValue.of(
            "type" to "viewer_stats",
            "mode" to (if (rtcActive) "video" else "jpeg"),
            "fps" to Math.round(drawn * 10_000.0 / span) / 10.0,
            "frames" to freeze.pictures,
            "freezes" to freeze.freezes,
            "worstFreezeMs" to maxOf(freeze.worstFreeze, freeze.frozenFor(now)),
            "frozenMs" to f?.let { now - it.since },
        ))
    }

    // MARK: - Frames

    /** Counts a still picture's bytes into `stillKbps`, the rate over the
     *  last four seconds, published when it moves by a tenth. */
    private fun noteStill(bytes: Int) {
        val now = SystemClock.elapsedRealtime()
        stillBytes.addLast(now to bytes)
        while (stillBytes.isNotEmpty() && now - stillBytes.first().first > 4000) stillBytes.removeFirst()
        val span = maxOf(1000L, now - stillBytes.first().first) / 1000.0
        val kbps = (stillBytes.sumOf { it.second } * 8 / 1000.0 / span).toInt()
        if (stillKbps == 0 || kotlin.math.abs(kbps - stillKbps) * 10 > stillKbps || stillBytes.size == 1) stillKbps = kbps
    }

    private fun enqueue(data: ByteArray, seq: Int? = null) {
        noteStill(data.size)
        pendingFrame = data
        pendingFrameB64 = null
        pendingSeq = seq
        if (decoding) return
        decoding = true
        app.scope.launch { drainFrames() }
    }

    private fun enqueueBase64(b64: String, seq: Int? = null) {
        noteStill(b64.length * 3 / 4)
        pendingFrame = null
        pendingFrameB64 = b64
        pendingSeq = seq
        if (decoding) return
        decoding = true
        app.scope.launch { drainFrames() }
    }

    private suspend fun drainFrames() {
        while (true) {
            val raw = pendingFrame
            val b64 = pendingFrameB64
            if (raw == null && b64 == null) break
            pendingFrame = null
            pendingFrameB64 = null
            val seq = pendingSeq
            val image = withContext(Dispatchers.Default) {
                try {
                    val data = raw ?: Base64.decode(b64!!, Base64.DEFAULT)
                    BitmapFactory.decodeByteArray(data, 0, data.size)?.also { it.prepareToDraw() }
                } catch (_: Throwable) { null }
            }
            if (image != null) {
                frame = image.asImageBitmap()
                lastFrameAt = Instant.now()
                noteDrawn(image.width, image.height)
                if (displaySize == Size.Zero) displaySize = Size(image.width.toFloat(), image.height.toFloat())
                if (seq != null) {
                    // Drawn: the computer may send the next one.
                    // `frame`, not `seq`: an older computer reads any seq as the
                    // numbering of the input and would drop moves behind it.
                    sendOnSocket(JsonValue.of("type" to "frame_ack", "frame" to seq))
                    // Only the stills carry the picture while no video shows.
                    if (!rtcActive) freeze.drew(seq, android.os.SystemClock.elapsedRealtime())
                }
            }
        }
        decoding = false
    }

    // MARK: - Lock screen

    /** This computer's login password, if the user chose to remember it: kept
     *  in the Keystore-sealed store on this phone and sent to the Mac only
     *  over the paired, end-to-end encrypted link. */
    private val passwordKey: String? get() = (computer ?: app.pairing?.id)?.let { "screen-unlock.$it" }

    val hasRememberedPassword: Boolean get() = passwordKey?.let { Keychain.get(it) } != null

    private val autoUnlockFailuresKey: String? get() = passwordKey?.let { "screen-unlock-fails.$it" }

    private fun resetAutoUnlockFailures() {
        autoUnlockFailuresKey?.let { Defaults.remove(it) }
    }

    fun forgetPassword() {
        passwordKey?.let { Keychain.remove(it) }
        resetAutoUnlockFailures()
    }

    fun unlock(password: String, remember: Boolean) {
        if (!locked || password.isEmpty() || unlockState == ScreenUnlockState.Unlocking) return
        rememberPending = if (remember) password else null
        autoAttempt = false
        if (!remember) forgetPassword()
        sendUnlock(password)
    }

    /** Lock the computer from the phone. */
    fun lockComputer() {
        if (!bound) return
        autoUnlockTried = true
        sendOnSocket(JsonValue.of("type" to "lock"))
    }

    private fun applyLocked(now: Boolean) {
        if (now == locked) return
        locked = now
        // The Mac renegotiates video around the lock screen: allow it.
        rtcAttempts = 0
        unlockState = ScreenUnlockState.Idle
        if (now) tryRememberedPassword() else autoUnlockTried = false
    }

    /** Unlock with the remembered password once per lock, as remote-desktop
     *  apps do, so the phone lands on the desktop rather than the lock screen. */
    private fun tryRememberedPassword() {
        if (!locked || autoUnlockTried) return
        val password = passwordKey?.let { Keychain.get(it) } ?: return
        autoUnlockTried = true
        rememberPending = null
        autoAttempt = true
        sendUnlock(password)
    }

    private fun sendUnlock(password: String) {
        unlockWatchdog?.cancel()
        if (socket == null || !connected) {
            unlockState = ScreenUnlockState.Failed("Not connected to the computer.")
            return
        }
        unlockState = ScreenUnlockState.Unlocking
        sendOnSocket(JsonValue.of("type" to "unlock", "password" to password))
        unlockWatchdog = app.scope.launch {
            delay(UNLOCK_TIMEOUT_MS)
            if (!isActive || unlockState != ScreenUnlockState.Unlocking) return@launch
            rememberPending = null
            unlockState = ScreenUnlockState.Failed("The computer didn't answer.")
        }
    }

    private fun abandonUnlock() {
        unlockWatchdog?.cancel()
        unlockWatchdog = null
        rememberPending = null
        unlockState = ScreenUnlockState.Idle
    }

    private fun finishUnlock(json: JsonValue) {
        unlockWatchdog?.cancel()
        unlockWatchdog = null
        val pending = rememberPending
        rememberPending = null
        unlockState = when (json["outcome"]?.string ?: "error") {
            "unlocked", "not_locked" -> {
                if (pending != null) passwordKey?.let { Keychain.set(pending, it) }
                resetAutoUnlockFailures()
                ScreenUnlockState.Idle
            }
            "still_locked" -> {
                // Only drop a remembered password after repeated consecutive
                // auto-unlock misses across separate locks, never on one hiccup.
                if (autoAttempt) {
                    autoUnlockFailuresKey?.let { failKey ->
                        val prior = Defaults.string(failKey)?.toIntOrNull() ?: 0
                        val (next, shouldForget) = recordAutoUnlockFailure(prior)
                        if (shouldForget) forgetPassword() else Defaults.set(failKey, next.toString())
                    }
                }
                ScreenUnlockState.Failed("That password didn't unlock the computer.")
            }
            else -> ScreenUnlockState.Failed(json["error"]?.string ?: "Couldn't unlock the computer.")
        }
    }

    // MARK: - Input (display points → fractions)

    /** Every input as it goes out, for a test to read. */
    var debugSent: ((JsonValue) -> Unit)? = null

    private fun handleInputAck(seq: Int) {
        val pending = inputWatch.pending
        val wasRTC = pending != null && pending.viaRTC && seq >= pending.seq
        inputWatch.noteAck(seq)
        if (wasRTC) rtcInputFailures = 0
    }

    private fun probeInput(viaRTC: Boolean) {
        val (m, seq) = numberedWithSeq(JsonValue.of("type" to "input_ping"))
        val now = SystemClock.elapsedRealtime()
        val rtc = rtc
        if (viaRTC && rtc != null && rtcState == "connected" && !inputWatch.rtcInputBypassed && rtc.send(m)) {
            inputWatch.noteSent(seq, viaRTC = true, now = now)
            return
        }
        inputWatch.noteSent(seq, viaRTC = false, now = now)
        sendOnSocket(m)
    }

    private fun shouldTrackAck(msg: JsonValue): Boolean = when (msg["type"]?.string) {
        "scroll", "scroll_to", "text", "key", "input_ping" -> true
        "pointer" -> msg["action"]?.string != "move"
        else -> false
    }

    private fun send(msg: JsonValue) {
        val track = shouldTrackAck(msg)
        val (m, seq) = numberedWithSeq(msg)
        debugSent?.invoke(m)
        val rtc = rtc
        val now = SystemClock.elapsedRealtime()
        if (rtc != null && rtcState == "connected" && !inputWatch.rtcInputBypassed && rtc.send(m)) {
            if (track) inputWatch.noteSent(seq, viaRTC = true, now = now)
            return
        }
        if (track) inputWatch.noteSent(seq, viaRTC = false, now = now)
        sendOnSocket(m)
    }

    /** A pointer move: on the motion channel when there is one (a late move is
     *  dropped, never waited for), else like any other input. */
    private fun sendMoveMsg(msg: JsonValue) {
        val (m, _) = numberedWithSeq(msg)
        debugSent?.invoke(m)
        val rtc = rtc
        if (rtc != null && rtcState == "connected" && !inputWatch.rtcInputBypassed && ((!buttonHeld && rtc.sendMotion(m)) || rtc.send(m))) return
        sendOnSocket(m)
    }

    /** Every input carries a rising seq, so the Mac drops a move that
     *  arrives after a newer input on the other channel. */
    private var inputSeq = 0
    /** While a button is held the moves are a drag: they go in order after
     *  the press, on the reliable channel, so none goes missing. */
    private var buttonHeld = false
    private fun numberedWithSeq(msg: JsonValue): Pair<JsonValue, Int> {
        val o = msg.obj ?: return msg to inputSeq
        val a = o["action"]?.string
        if (o["type"]?.string == "pointer" && a != null && a != "move") buttonHeld = a == "down"
        inputSeq += 1
        return JsonValue.Obj(o + ("seq" to JsonValue.Num(inputSeq.toDouble()))) to inputSeq
    }

    private fun sendOnSocket(msg: JsonValue) {
        val s = socket ?: return
        val text = msg.text
        app.scope.launch {
            try {
                s.send(text)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                if (socket === s && holders > 0) {
                    forceReconnect("socket send failed: ${e.message ?: e}")
                }
            }
        }
    }

    private fun fraction(p: Offset): Pair<Double, Double>? = ScreenPhoneFit.fraction(p, displaySize)

    /** A tap lands as a left click (two quick ones make a double click on
     *  the Mac, which counts them itself). */
    fun click(at: Offset) {
        val (x, y) = fraction(at) ?: return
        lastClickY = y.toFloat()
        caretMoves++
        send(JsonValue.of("type" to "pointer", "action" to "click", "x" to x, "y" to y))
    }

    fun rightClick(at: Offset) {
        val (x, y) = fraction(at) ?: return
        caretMoves++
        send(JsonValue.of("type" to "pointer", "action" to "right", "x" to x, "y" to y))
    }

    /** A finger dragging the picture by `by` (display points) moves the
     *  content the same way: the Mac scrolls naturally. */
    fun scroll(at: Offset, by: Offset) {
        val (x, y) = fraction(at) ?: return
        // `by` arrives as the page's scroll delta (finger drag reversed);
        // the Mac wants the finger's own movement.
        scrollRemainder -= by
        val dx = truncate(scrollRemainder.x)
        val dy = truncate(scrollRemainder.y)
        if (dx == 0f && dy == 0f) return
        scrollRemainder -= Offset(dx, dy)
        send(JsonValue.of("type" to "scroll", "x" to x, "y" to y, "dx" to dx.toDouble(), "dy" to dy.toDouble()))
    }

    /** The scrollbar under the pointer on the computer (mouse mode), for
     *  the edge strip to mirror; null while none is known, and the strip is
     *  a trackpad's edge. */
    var scrollInfo: ScreenScrollInfo? by mutableStateOf(null)
        private set
    private var scrollTarget: Double? = null
    private var scrollToJob: Job? = null
    private var scrollToSentAt = 0L

    fun forgetScrollInfo() { scrollInfo = null }

    /** The mirrored scrollbar: the scroll area under the pointer to `value`
     *  (0 top … 1 bottom). At most one a frame; the latest target wins. */
    fun scrollTo(value: Double) {
        if (displaySize.width <= 0f || displaySize.height <= 0f) return
        scrollTarget = value.coerceIn(0.0, 1.0)
        if (scrollToJob != null) return
        val wait = scrollToSentAt + 16L - SystemClock.uptimeMillis()
        if (wait <= 0) { flushScrollTo(); return }
        scrollToJob = app.scope.launch {
            delay(wait)
            scrollToJob = null
            flushScrollTo()
        }
    }

    private fun flushScrollTo() {
        val target = scrollTarget ?: return
        scrollTarget = null
        val (x, y) = fraction(cursor) ?: return
        scrollToSentAt = SystemClock.uptimeMillis()
        send(JsonValue.of("type" to "scroll_to", "x" to x, "y" to y, "value" to Math.round(target * 100_000) / 100_000.0))
    }

    private var glide: Job? = null

    /** A two-finger scroll let go mid-flick keeps going and slows (a
     *  trackpad's momentum): `velocity` is the page's scroll per second,
     *  losing 7% a sixtieth of a second. */
    fun glideScroll(velocity: Offset) {
        stopGlide()
        if (velocity.getDistance() < 300f) return
        glide = app.scope.launch {
            var v = velocity
            var last = System.nanoTime()
            while (isActive) {
                // Each display frame (a 16ms sleep stepped it at 60Hz on a
                // 120Hz panel); app.scope is on Main, where Choreographer is.
                kotlinx.coroutines.android.awaitFrame()
                val now = System.nanoTime()
                val dt = ((now - last) / 1e9f).coerceIn(1f / 240, 0.1f)
                last = now
                v *= 0.93f.pow(dt * 60)
                if (v.getDistance() < 30f) break
                scroll(cursor, v * dt)
            }
        }
    }

    fun stopGlide() {
        glide?.cancel()
        glide = null
    }

    // MARK: - Mouse mode

    /** Where mouse mode's pointer is (display points); null is the middle. */
    private var cursorAt: Offset? by mutableStateOf(null)

    /** What the Mac's cursor looks like now (an I-beam over text, a hand
     *  over a link…), drawn as the pointer; null until the Mac says. */
    var cursorShape: ScreenCursorShape? by mutableStateOf(null)
        private set

    /** The Mac says its picture has no cursor of its own (`pointer`
     *  {phone: true}): only then is the pointer drawn here, so there is
     *  never a second one. A Mac that never says keeps its own. */
    var phoneDrawsPointer by mutableStateOf(DevFlags.screenMouse)
        private set
    private var moveJob: Job? = null
    private var moveSentAt = 0L

    /** The pointer, kept inside the target as it changes size. */
    val cursor: Offset
        get() {
            val s = displaySize
            val c = cursorAt ?: Offset(s.width / 2, s.height / 2)
            return Offset(c.x.coerceIn(0f, maxOf(0f, s.width)), c.y.coerceIn(0f, maxOf(0f, s.height)))
        }

    fun centerCursor() { cursorAt = null }

    /** Move the pointer by `by` (display points). The Mac hears about it at
     *  most every 16 ms: a finger reports far more often than a link that
     *  may be a relay can usefully carry. */
    fun moveCursor(by: Offset) {
        if (displaySize.width <= 0 || displaySize.height <= 0) return
        val c = cursor + by
        cursorAt = Offset(c.x.coerceIn(0f, displaySize.width), c.y.coerceIn(0f, displaySize.height))
        if (moveJob != null) return
        val wait = 16L - (android.os.SystemClock.uptimeMillis() - moveSentAt)
        if (wait <= 0) { sendMove(); return }
        moveJob = app.scope.launch {
            delay(wait)
            moveJob = null
            sendMove()
        }
    }

    private fun sendMove() {
        moveSentAt = android.os.SystemClock.uptimeMillis()
        val (x, y) = fraction(cursor) ?: return
        sendMoveMsg(JsonValue.of("type" to "pointer", "action" to "move", "x" to x, "y" to y))
    }

    /** A button at the pointer ("click", "right", "down", "up"). A move
     *  still waiting goes first, so a drag ends where the finger left it. */
    fun pointer(action: String) {
        if (moveJob != null) {
            moveJob?.cancel()
            moveJob = null
            sendMove()
        }
        val (x, y) = fraction(cursor) ?: return
        if (action == "click" || action == "down") lastClickY = y.toFloat()
        if (action != "up") caretMoves++
        send(JsonValue.of("type" to "pointer", "action" to action, "x" to x, "y" to y))
    }

    /** Touch: tap, then drag. The left button goes down at `at` as a fresh
     *  single click (not the second of a double), so the drag selects by
     *  character; [selectMove] follows the finger, [selectEnd] lets go. */
    fun selectStart(at: Offset) {
        moveJob?.cancel()
        moveJob = null
        cursorAt = at
        val (x, y) = fraction(at) ?: return
        lastClickY = y.toFloat()
        caretMoves++
        send(JsonValue.of("type" to "pointer", "action" to "down", "x" to x, "y" to y, "fresh" to true))
    }

    fun selectMove(at: Offset) = moveCursor(at - cursor)

    /** A mouse's left button down at `at`; the Mac counts double clicks. */
    fun mouseDown(at: Offset) {
        moveJob?.cancel()
        moveJob = null
        cursorAt = at
        val (x, y) = fraction(at) ?: return
        lastClickY = y.toFloat()
        caretMoves++
        send(JsonValue.of("type" to "pointer", "action" to "down", "x" to x, "y" to y))
    }

    fun selectEnd(at: Offset) {
        cursorAt = at
        moveJob?.cancel()
        moveJob = null
        val (x, y) = fraction(cursor) ?: return
        send(JsonValue.of("type" to "pointer", "action" to "up", "x" to x, "y" to y))
    }

    /** ⌘ ⌃ ⌥ ⇧ held from the keyboard bar for the next key. */
    var modifiers by mutableStateOf(ScreenModifiers())

    /** Bumped when the typing field lets go, so the hardware-key catcher
     *  takes the keyboard back. */
    var keysReclaim by mutableStateOf(0)

    /** Bumped by each click on the computer, which may put its caret
     *  somewhere new: the typing field drops what it holds then. */
    var caretMoves by mutableStateOf(0)

    // The phone's keyboard never comes up or goes away on its own when the
    // computer's focus moves — it is always opened and closed by hand.

    /** The full-screen page's bar is down over the picture (its handle
     *  tapped). Kept here, not in the page: a page rebuilt (turning, a
     *  fold) keeps the bar where it was. */
    var fullBarShown by mutableStateOf(me.yetone.alma.support.DevFlags.screenChrome)

    /** The phone's keyboard is up, typing on the computer directly. */
    var keyboardShown by mutableStateOf(false)
        private set
    /** Bottom local text input bar is open for composing/editing before sending. */
    var localInputShown by mutableStateOf(false)
        private set
    /** Unsent draft held in the bottom local text input bar. */
    var localInputDraft by mutableStateOf("")
    /** True while either direct typing or the local input bar is open. */
    val anyKeyboardShown: Boolean get() = keyboardShown || localInputShown
    /** The Mac's keyboard focus is in a password field. */
    var focusSecure by mutableStateOf(false)
        private set

    // The full page's picture with the keyboard over it, as Yosei's: it
    // keeps its size, and shows the end the click went in (the bottom with
    // none), with a small switch on the keys row to flip to the other.

    /** The bottom of the picture shows above the keyboard, not the top. */
    var keyboardShowsBottom by mutableStateOf(true)
    /** The keyboard hides part of the picture (the switch shows then). */
    var keyboardCovers by mutableStateOf(false)
    /** How much of the picture's height is in sight above it (0–1). */
    var keyboardSeen by mutableStateOf(1f)
    /** How far down the screen (0–1) the last click went: where the field
     *  it brought the keyboard for is. */
    var lastClickY: Float? = null
        private set
    /** The keyboard bars on screen, newest last: only the frontmost one (the
     *  full-screen page over the Screen tab) holds the keyboard. */
    val keyboardOwners = mutableStateListOf<Any>()

    fun claimKeyboard(owner: Any) {
        keyboardOwners.remove(owner)
        keyboardOwners.add(owner)
    }

    fun releaseKeyboard(owner: Any) { keyboardOwners.remove(owner) }

    fun setKeyboard(shown: Boolean) {
        if (shown && localInputShown) localInputShown = false
        keyboardShown = shown
    }

    /** The keyboard button: open or close it by hand. */
    fun toggleKeyboard() = setKeyboard(!keyboardShown)

    fun setLocalInput(shown: Boolean) {
        if (shown && keyboardShown) keyboardShown = false
        localInputShown = shown
    }

    /** Toggle the bottom local text input bar (mutually exclusive with direct typing). */
    fun toggleLocalInput() = setLocalInput(!localInputShown)

    private fun noteFocus(json: JsonValue) {
        val editable = json["editable"]?.bool ?: false
        focusSecure = editable && (json["secure"]?.bool ?: false)
    }

    /** The phone draws the pointer in mouse mode: the Mac hides its own, so
     *  there is one pointer, the one under the finger. */
    fun sendMouseMode() {
        if (!connected) return
        sendOnSocket(JsonValue.of("type" to "mouse_mode", "on" to ScreenPointerMode.mouse))
    }

    fun type(text: String) {
        if (text.isEmpty()) return
        // With modifiers held, typed characters are key presses (⌘ then
        // "c" is ⌘C); a character no key makes still goes over as text.
        if (modifiers.isActive) {
            val held = modifiers.held
            val pending = StringBuilder()
            for (ch in text) {
                val combo = RemoteKeyMap.comboForCharacter(ch, held)
                if (combo == null) { pending.append(ch); continue }
                if (pending.isNotEmpty()) { sendText(pending.toString()); pending.clear() }
                rawKey(combo)
            }
            if (pending.isNotEmpty()) sendText(pending.toString())
            modifiers = modifiers.consume()
            return
        }
        sendText(text)
    }

    private fun sendText(text: String) {
        send(JsonValue.of("type" to "text", "text" to text))
    }

    /** Sends composed text from the bottom local input bar cleanly, bypassing
     *  any held bar modifiers and translating line breaks into Enter presses. */
    fun sendLocalText(text: String, pressEnter: Boolean) {
        val actions = ScreenLocalInput.actions(text, pressEnter)
        if (actions.isEmpty()) return
        for (action in actions) {
            when (action) {
                is ScreenLocalInput.Action.Text -> sendText(action.value)
                ScreenLocalInput.Action.Enter -> rawKey("Enter")
            }
        }
    }

    /** Show another of the monitor's workspaces (Hyprland, Sway). */
    /** The window orb's list: icons only, quick to make; asked again while
     *  the orb is up, so its two apps follow the computer. Icons come only
     *  while an app is missing one. Pass `fresh = true` after an optimistic
     *  reorder so the server never answers `unchanged: true`. */
    fun requestOrbWindows(fresh: Boolean = false) {
        if (!windowOrbSupported || window != null) return
        if (DevFlags.screenWindows.isNotEmpty()) {
            if (windowChoices.isEmpty() && !windowsLoading) requestWindows()
            return
        }
        if (socket == null || !connected) return
        val icons = windowChoices.isEmpty() || windowChoices.any { it.icon == null && appIcons[iconKey(it.bundleId, it.app)] == null }
        val fields = mutableListOf<Pair<String, Any?>>("type" to "windows", "light" to true, "icons" to icons)
        if (fresh) fields.add("fresh" to true)
        sendOnSocket(JsonValue.of(*fields.toTypedArray()))
    }

    /** The orb's lower half: the app the focus was in before comes back. */
    fun focusPrevious() {
        val prev = ScreenWindowOrb.previous(windowChoices) ?: return
        android.util.Log.i("Alma", "screen: back to the previous window (${prev.app})")
        if (DevFlags.screenWindows.isEmpty()) sendOnSocket(JsonValue.of("type" to "focus_previous"))
        // Shown at once; the computer's list after it says how it really is.
        windowChoices = ScreenWindowOrb.forward(windowChoices, prev.id)
    }

    /** One of the wall's windows comes forward, the whole desktop still shown. */
    fun bringForward(windowId: Long) {
        windowChoices = ScreenWindowOrb.forward(windowChoices, windowId)
        if (DevFlags.screenWindows.isNotEmpty()) return
        focus(windowId)
        app.scope.launch {
            delay(450)
            requestOrbWindows(fresh = true)
        }
    }

    /** A window's x: the computer closes it as its own close button would
     *  (Discord: Been). It leaves the list at once; the computer's list a
     *  moment later says how it really went (a document asking to save
     *  keeps its window, and it comes back). */
    fun closeWindow(windowId: Long) {
        if (windowCloseKind == null) return
        android.util.Log.i("Alma", "screen: close window $windowId")
        windowChoices = windowChoices.filter { it.id != windowId }
        if (DevFlags.screenWindows.isNotEmpty()) return
        sendOnSocket(JsonValue.of("type" to "close_window", "id" to windowId))
        app.scope.launch {
            delay(700)
            requestWindows()
        }
    }

    fun openWindowWall() { windowWallOn = true }
    fun closeWindowWall() { windowWallOn = false }

    /** An app chosen in the laptop's dock. Then the computer's list says
     *  whether its window really came to the front where the phone looks:
     *  a Mac on an Alma from before the dock ignores the ask, and one before
     *  0.4.1491 raised the window on its own display, out of the phone's
     *  picture ("我滑动并点击了…它并没有切换到对应的应用啊", 2026-12-03). */
    fun openDockApp(c: ScreenWindowChoice) {
        android.util.Log.i("Alma", "screen: dock opens ${c.app}")
        dockCheck?.cancel()
        dockNotice = null
        if (window != null || chosenWindowId != null) {
            choose(c)
            return
        }
        windowChoices = ScreenWindowOrb.forward(windowChoices, c.id)
        if (DevFlags.screenWindows.isNotEmpty()) {
            if (DevFlags.env("ALMA_DEV_DOCK_FAIL") != null) noteDock(ScreenDockCheck.miss(c.app, supported = false))
            return
        }
        focus(c.id)
        // A Mac that can't list its windows for the orb is on an Alma from
        // before 0.4.1468: at best it raises the window on its own display.
        if (!windowOrbSupported) {
            if (!windowFocusSupported) noteDock(ScreenDockCheck.miss(c.app, supported = false))
            return
        }
        val id = c.id
        dockCheck = app.scope.launch {
            for (wait in listOf(600L, 900L, 1500L)) {
                delay(wait)
                val seen = orbListsSeen
                requestOrbWindows(fresh = true)
                repeat(20) { if (orbListsSeen == seen) delay(50) }
                if (orbListsSeen == seen) continue
                val w = windowChoices.firstOrNull { it.id == id } ?: return@launch
                if (ScreenDockCheck.landed(w, if (phoneDisplayShown) displayId else null)) return@launch
            }
            if (orbListsSeen > 0) noteDock(ScreenDockCheck.miss(c.app, windowFocusSupported))
        }
    }

    private fun noteDock(text: String) {
        android.util.Log.i("Alma", "screen: dock: $text")
        dockNotice = text
        Haptics.notify(Haptics.Notify.Warning)
        dockCheck = app.scope.launch {
            delay(3200)
            dockNotice = null
        }
    }

    /** Bring one of the computer's windows (and its app) to the front:
     *  the laptop deck's dock. */
    fun focus(windowId: Long) {
        sendOnSocket(JsonValue.of("type" to "focus_window", "id" to windowId))
    }

    fun showWorkspace(id: String) {
        sendOnSocket(JsonValue.of("type" to "workspace", "id" to id))
    }

    /** A key or combo in the helper's spelling: "Enter", "Escape", "cmd+c",
     *  "up". The bar's held modifiers join it, then let go. */
    /** A key's down or up alone: a game holds it for as long as a finger does. */
    fun keyPhase(name: String, down: Boolean) {
        send(JsonValue.of("type" to "key", "key" to name, "phase" to if (down) "down" else "up"))
    }

    /** The Mac's menu bar and Dock from the Session sheet; the phone's choice
     *  is kept and asked for again on the next connection. */
    fun setMacChrome(menuBar: Boolean? = null, dock: Boolean? = null) {
        val fields = mutableListOf<Pair<String, Any?>>("type" to "mac_chrome")
        if (menuBar != null) { Defaults.set(MAC_MENU_BAR_KEY, menuBar); fields.add("menuBar" to menuBar) }
        if (dock != null) { Defaults.set(MAC_DOCK_KEY, dock); fields.add("dock" to dock) }
        macChrome?.let { c -> macChrome = c.copy(menuBar = menuBar ?: c.menuBar, dock = dock ?: c.dock) }
        sendOnSocket(JsonValue.of(*fields.toTypedArray()))
    }

    /** The privacy screen from the Session sheet: kept, and told now. Turned
     *  on after it was lifted at the computer, it simply goes up again. */
    fun setPrivacyScreen(on: Boolean) {
        ScreenPrivacyScreen.set(on)
        privacyScreen = privacy.flipped(privacyScreen, on)
        sendOnSocket(JsonValue.of("type" to "privacy_screen", "on" to on))
    }

    private fun syncMacChrome() {
        val c = macChrome ?: return
        if (macChromeAsked) return
        macChromeAsked = true
        val wantMenu = if (Defaults.contains(MAC_MENU_BAR_KEY)) Defaults.bool(MAC_MENU_BAR_KEY).takeIf { it != c.menuBar } else null
        val wantDock = if (Defaults.contains(MAC_DOCK_KEY)) Defaults.bool(MAC_DOCK_KEY).takeIf { it != c.dock } else null
        if (wantMenu == null && wantDock == null) return
        val fields = mutableListOf<Pair<String, Any?>>("type" to "mac_chrome")
        wantMenu?.let { fields.add("menuBar" to it) }
        wantDock?.let { fields.add("dock" to it) }
        sendOnSocket(JsonValue.of(*fields.toTypedArray()))
    }

    /** The computer's name, as its pairing has it. */
    val computerName: String get() = backend?.displayName ?: ""
    /** The link to the computer is end-to-end encrypted. */
    val linkEncrypted: Boolean get() = backend?.isEncrypted ?: false

    fun key(name: String) {
        if (modifiers.isActive) {
            rawKey(RemoteKeyMap.join(name, modifiers.held))
            modifiers = modifiers.consume()
            return
        }
        rawKey(name)
    }

    /** A combo exactly as given: no bar modifiers (a hardware key's repeat). */
    fun rawKey(name: String) {
        send(JsonValue.of("type" to "key", "key" to name))
    }

    /** Put the phone's clipboard on the Mac's and paste it there. Only on
     *  an explicit tap. */
    fun pastePhoneClipboard(): Boolean {
        val text = Pasteboard.string
        if (text.isNullOrEmpty()) return false
        send(JsonValue.of("type" to "clipboard", "text" to text, "paste" to true))
        return true
    }
}

/** What the Mac's encoder reported for the video link (see `rtc_stats` in
 *  screen-live.ts). The numbers explain a soft picture: a low rate with
 *  `limit == "bandwidth"` is the network, a high quantizer is the encoder
 *  starved of bits, `relay` in the path means TURN carried it. */
data class ScreenLinkStats(
    var width: Int = 0,
    var height: Int = 0,
    var fps: Int = 0,
    var kbps: Int = 0,
    var targetKbps: Int = 0,
    var qp: Int = 0,
    var rttMs: Int = 0,
    var codec: String = "",
    var profile: String = "",
    var encoder: String = "",
    var path: String = "",
    var limit: String = "",
) {
    val route: ScreenLinkRoute?
        get() = when {
            path.isEmpty() || path.contains("?") -> null
            path.contains("relay") -> ScreenLinkRoute.Relay
            path.contains("srflx") || path.contains("prflx") -> ScreenLinkRoute.Internet
            else -> ScreenLinkRoute.Local
        }

    /** "4.2 Mbit/s" (what is actually arriving right now). */
    val brief: String get() = rate(kbps)

    private val codecName: String
        get() {
            val name = codec.ifEmpty { "video" }
            if (name.lowercase() != "h264" || profile.length != 6) return name
            return when (profile.take(2)) {
                "64" -> "H.264 High"
                "4d" -> "H.264 Main"
                else -> "H.264 Baseline"
            }
        }

    private val pathName: String
        get() {
            if (path.contains("relay")) return "relay"
            if (path.contains("srflx") || path.contains("prflx")) return "direct"
            return if (path.isEmpty() || path.contains("?")) "" else "local"
        }

    /** "H.264 High · 1920×1080 · 24 fps · 4.2 Mbit/s · QP 24 · direct" */
    val detail: String
        get() {
            val parts = mutableListOf(codecName)
            if (width > 0) parts.add("$width×$height")
            parts.add("$fps fps")
            parts.add(brief)
            if (qp > 0) parts.add("QP $qp")
            if (pathName.isNotEmpty()) parts.add(pathName)
            if (rttMs > 0) parts.add("$rttMs ms")
            if (limit == "bandwidth" || limit == "cpu") parts.add("$limit-limited")
            return parts.joinToString(" · ")
        }

    companion object {
        /** "4.2 Mbit/s", "640 kbit/s". */
        fun rate(kbps: Int): String =
            if (kbps >= 1000) String.format(Locale.US, "%.1f Mbit/s", kbps / 1000.0) else "$kbps kbit/s"

        fun from(json: JsonValue) = ScreenLinkStats(
            width = json["width"]?.int ?: 0,
            height = json["height"]?.int ?: 0,
            fps = json["fps"]?.int ?: 0,
            kbps = json["kbps"]?.int ?: 0,
            targetKbps = json["targetKbps"]?.int ?: 0,
            qp = json["qp"]?.int ?: 0,
            rttMs = json["rttMs"]?.int ?: 0,
            codec = json["codec"]?.string ?: "",
            profile = json["profile"]?.string ?: "",
            encoder = json["encoder"]?.string ?: "",
            path = json["path"]?.string ?: "",
            limit = json["limit"]?.string ?: "",
        )
    }
}

/** The Mac's menu bar and Dock: true is kept on screen, false auto-hidden. */
data class ScreenMacChrome(val menuBar: Boolean, val dock: Boolean) {
    companion object {
        fun from(json: JsonValue): ScreenMacChrome? {
            val m = json["menuBar"]?.bool ?: return null
            val d = json["dock"]?.bool ?: return null
            return ScreenMacChrome(m, d)
        }
    }
}

/** The road the picture takes, as the Session sheet names it. */
enum class ScreenLinkRoute(val title: String, val symbol: String) {
    Local("Local Network", "wifi"),
    Internet("Internet", "globe"),
    Relay("Relay", "arrow.triangle.swap"),
}

sealed interface ScreenUnlockState {
    data object Idle : ScreenUnlockState
    data object Unlocking : ScreenUnlockState
    data class Failed(val message: String) : ScreenUnlockState
}

/** Consecutive auto-unlock `still_locked` outcomes before dropping the saved password. */
internal const val AUTO_UNLOCK_FORGET_THRESHOLD = 3

internal fun recordAutoUnlockFailure(prior: Int): Pair<Int, Boolean> {
    val next = maxOf(0, prior) + 1
    return if (next >= AUTO_UNLOCK_FORGET_THRESHOLD) 0 to true else next to false
}

/** Keeps the phone from dimming and locking while a computer's screen is in
 *  view (MainActivity holds FLAG_KEEP_SCREEN_ON while `held`). Counted, so
 *  two screens open at once don't undo each other. */
object ScreenAwake {
    private var count by sharedIntStateOf(0)
    val held: Boolean get() = count > 0

    fun hold(on: Boolean) {
        count = maxOf(0, count + if (on) 1 else -1)
    }
}

/** Whether an app chosen in the laptop's dock came where the phone looks. */
object ScreenDockCheck {
    /** The window is in front, and on the display the phone shows. */
    fun landed(w: ScreenWindowChoice, phoneDisplay: Int?): Boolean {
        if (!w.focused) return false
        val on = w.displayId ?: return true
        return phoneDisplay == null || on == phoneDisplay
    }

    fun miss(app: String, supported: Boolean): String =
        if (supported) "Couldn't bring $app here" else "Update Alma on the computer to open apps from here"
}
