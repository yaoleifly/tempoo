package me.yetone.alma.artifacts

import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.ui.geometry.Size
import kotlin.math.abs
import kotlin.math.roundToInt
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.L10n
import me.yetone.alma.support.sharedStateOf

/** "Fit to phone screen" (Settings): the Mac shows the phone a display it
 *  makes at the phone's shape, an extra one beside its own, so the picture
 *  fills the phone instead of sitting in black bars. On by default; the Mac
 *  takes the display away when it goes off or the phone leaves
 *  (electron/screen-phone-display.ts). iOS: ScreenLiveModel.fitPhoneKey. */
object ScreenFitPhone {
    const val KEY = "screen.fitPhone"
    const val ERROR_KEY = "screen.fitPhoneError"

    const val SIZE_KEY = "screen.fitPhoneSize"

    /** On by default, as Nimvo makes its display the moment the phone
     *  connects (iOS: ScreenLiveModel.fitPhoneDefault). */
    var on by sharedStateOf(if (Defaults.contains(KEY)) Defaults.bool(KEY) else true)
        private set
    /** How much room the display gives (iOS: ScreenFitSize). */
    var size by sharedStateOf(Defaults.string(SIZE_KEY)?.let { k -> ScreenFitSize.entries.firstOrNull { it.key == k } } ?: ScreenFitSize.Balanced)
        private set

    fun chooseSize(value: ScreenFitSize) {
        size = value
        Defaults.set(SIZE_KEY, value.key)
    }
    /** Why the Mac couldn't, the last time it was asked (Settings shows it). */
    var error by sharedStateOf(Defaults.string(ERROR_KEY))
        private set

    fun set(value: Boolean) {
        on = value
        Defaults.set(KEY, value)
    }

    fun noteError(why: String?) {
        if (why == error) return
        error = why
        Defaults.set(ERROR_KEY, why)
    }

    /** The Mac's reason, in the phone's words where it is one we know. */
    fun reason(error: String): String = L10n.tr(ScreenPhoneFit.reasonText(error))


    const val CANVAS_KEY = "screen.fitPhoneCanvas"

    /** The stage's room last noted in a window of [window] dp ("WxH@WxH"):
     *  the `?fit=` a new socket asks with before the stage says (iOS:
     *  ScreenLiveModel.rememberedCanvas). */
    fun rememberedCanvas(window: androidx.compose.ui.unit.IntSize): Size? = parseFitCanvas(Defaults.string(CANVAS_KEY), window)

    fun rememberCanvas(canvas: Size, window: androidx.compose.ui.unit.IntSize) {
        val old = Defaults.string(CANVAS_KEY)
        val v = withFitCanvas(old, canvas, window)
        if (old != v) Defaults.set(CANVAS_KEY, v)
    }

    /** Windows whose room is kept: a fold closed and opened, turned, split
     *  screen. One kept only the last, so each fold met a first socket with
     *  nothing to ask with (iOS: ScreenLiveModel.rememberedWindows). */
    const val REMEMBERED_WINDOWS = 6

    val unsupported: String get() = L10n.tr("This computer can't make a display at the phone's shape. It needs a Mac with the latest Alma.")
}

/** The room the phone's display gives, as Nimvo's sizes: always the phone's
 *  shape; a bigger one shows the Mac's text smaller and fits more windows.
 *  iOS: ScreenFitSize. */
/** A remembered stage room ("WxH@WxH": room, then the window it was in;
 *  newest first, ";" between), if one was in a window of [window]. */
internal fun parseFitCanvas(v: String?, window: androidx.compose.ui.unit.IntSize): Size? =
    v?.split(";")?.asSequence()?.mapNotNull { fitCanvasEntry(it) }?.firstOrNull { it.second == window }?.first

/** [v] with [canvas] noted for [window], first, in place of that window's. */
internal fun withFitCanvas(v: String?, canvas: Size, window: androidx.compose.ui.unit.IntSize): String {
    val entry = "${canvas.width.roundToInt()}x${canvas.height.roundToInt()}@${window.width}x${window.height}"
    val others = v?.split(";")?.filter { e -> fitCanvasEntry(e)?.let { it.second != window } ?: false }.orEmpty()
    return (listOf(entry) + others.take(ScreenFitPhone.REMEMBERED_WINDOWS - 1)).joinToString(";")
}

private fun fitCanvasEntry(e: String): Pair<Size, androidx.compose.ui.unit.IntSize>? {
    val parts = e.split("@").map { p -> p.split("x").mapNotNull { it.toFloatOrNull() } }
    if (parts.size != 2 || parts[0].size != 2 || parts[1].size != 2) return null
    if (parts[0][0] < 100f || parts[0][1] < 100f) return null
    return Size(parts[0][0], parts[0][1]) to androidx.compose.ui.unit.IntSize(parts[1][0].roundToInt(), parts[1][1].roundToInt())
}

enum class ScreenFitSize(val key: String, val factor: Float, val title: String) {
    Larger("larger", 1f, "Larger text"),
    Balanced("balanced", 1.3f, "Balanced"),
    More("more", 1.6f, "More space");

    /** The display's points for a picture of [canvas] points; the Mac's
     *  display is at most 4096 pixels on a side at 2× (sl_vdisplay.go). */
    fun points(canvas: Size): Size {
        if (canvas.width <= 0f || canvas.height <= 0f) return canvas
        val f = minOf(factor, MAX_POINTS / maxOf(canvas.width, canvas.height))
        return Size((canvas.width * f).roundToInt().toFloat(), (canvas.height * f).roundToInt().toFloat())
    }

    companion object {
        const val MAX_POINTS = 2000f
    }
}

/** What "Fit to phone screen" has told the Mac on this socket, and what to
 *  tell it next. Told once per change, never on every status: the Mac
 *  answers each ask with a status, and a status that asked again would loop
 *  (and a phone that lost the display to another would take it straight back). */
class ScreenPhoneFit {
    /** One thing to send: the stage's shape in points, or null for off. */
    data class Ask(val size: Size?)

    /** The stage's room in dp: the shape to ask for. */
    var canvas: Size? = null

    /** Each stage's room, in the order the stages came up. The last one up
     *  says the shape: the full page over the Screen tab, whose stage stays
     *  composed under it and would otherwise keep (or, the page gone, never
     *  take back) the shape. A stage going away hands the shape back to the
     *  one under it. iOS: ScreenPhoneFit.rooms. */
    data class Room(val id: Any, val size: Size)
    val rooms = mutableListOf<Room>()
    /** For [hold]: when the Mac was last told a shape (ms), when the shape
     *  last changed, and whether the hand is still on the move. */
    var lastSendMs: Long? = null
    private var lastChangeMs: Long? = null
    private var busy = false

    /** [id]'s stage has this room (rounded; nothing under 100×100): the new
     *  canvas when that changes it. */
    fun note(room: Size, id: Any): Size? {
        val s = Size(room.width.roundToInt().toFloat(), room.height.roundToInt().toFloat())
        if (s.width < 100 || s.height < 100) return null
        val i = rooms.indexOfFirst { it.id == id }
        if (i >= 0) rooms[i] = Room(id, s) else rooms.add(Room(id, s))
        return settle()
    }

    /** [id]'s stage went (or stopped telling): the one under it says. */
    fun drop(id: Any): Size? {
        rooms.removeAll { it.id == id }
        return settle()
    }

    private fun settle(): Size? {
        val top = rooms.lastOrNull()?.size ?: return null
        if (top == canvas) return null
        canvas = top
        return top
    }

    /** How long a new shape holds before the Mac is told (ms). Each new
     *  shape is a new display there (macOS fixes a display's shape when it
     *  comes), so a phone folded and opened over and over waits for the
     *  hand to rest instead of rebuilding the display at every turn. A
     *  moment normally (one fold passes several rooms in a breath); a shape
     *  that comes within a few seconds of the Mac making a display, or while
     *  the shape is still on the move after that, has to hold a while.
     *  Whatever it ends at is told. iOS: ScreenPhoneFit.hold. */
    fun hold(nowMs: Long): Long {
        val sentLately = lastSendMs?.let { nowMs - it < BUSY_WINDOW_MS } ?: false
        val moving = busy && (lastChangeMs?.let { nowMs - it < BUSY_WINDOW_MS } ?: false)
        busy = sentLately || moving
        lastChangeMs = nowMs
        return if (busy) BUSY_HOLD_MS else CALM_HOLD_MS
    }
    /** What this socket was last told (null: nothing yet). */
    var sent: Ask? = null
    /** The software keyboard is up. It takes and gives back the room's
     *  bottom, nothing else: a shape only shorter or taller than the one
     *  told waits for it to go down, and is told then only if it is still
     *  another. A keyboard reaching the room's height remade the Mac's
     *  display on every keyboard; one that came up by itself went down when
     *  the new display took the focus, and the two shapes took turns every
     *  few seconds (iOS, an open Duo, 2026-12-02). */
    var keyboardUp = false

    /** What to send now, if anything, noting it sent. */
    fun ask(on: Boolean, offered: Boolean, size: ScreenFitSize = ScreenFitSize.Larger, nowMs: Long = System.currentTimeMillis()): Ask? {
        if (!offered) return null
        if (on && canvas == null) return null // the stage isn't up yet: it says
        val want = Ask(if (on) canvas?.let { size.points(it) } else null)
        if (sent == null && want.size == null) return null // off already: the Mac starts off
        val was = sent?.size
        if (keyboardUp && was != null && want.size != null && abs(was.width - want.size.width) < 1f) return null
        if (sent == want) return null
        sent = want
        if (want.size != null) lastSendMs = nowMs
        return want
    }

    companion object {
        const val CALM_HOLD_MS = 600L
        const val BUSY_HOLD_MS = 3000L
        const val BUSY_WINDOW_MS = 4000L

        /** [reason] before it is translated. */
        fun reasonText(error: String): String = when {
            error.startsWith("Another phone") -> "Another phone is using it. Turn this off and on again to take it back."
            error.startsWith("unsupported") -> "This computer can't make a display at the phone's shape. It needs a Mac with the latest Alma."
            error.startsWith("headless") -> "The Mac has no screen of its own to put the display beside."
            // Alma 0.4.1252–0.4.1256 on the Mac refused beside another app's
            // virtual display; later ones put the display beside it.
            error.contains("another app's virtual display") -> "The Mac's Alma is too old to put the display beside another app's virtual display (a remote-desktop app's). Update Alma on the Mac."
            error.contains("its main one") -> "Something on the Mac kept making the phone's display its main one (a remote-desktop app, perhaps). Alma put it back 3 times, then stopped, so the Mac's own display is shown."
            else -> "The Mac couldn't make the display: $error"
        }

        /** The room to ask for, given the last one: the keyboard coming up
         *  (same width, shorter) doesn't reshape the Mac's display; a turn
         *  or a taller room does. Rounded to whole dp. */
        fun steady(prev: Size?, room: Size): Size {
            val r = Size(room.width.roundToInt().toFloat(), room.height.roundToInt().toFloat())
            return if (prev == null || prev.width != r.width || r.height > prev.height) r else prev
        }

        /** A move between displays that changes the picture's shape. */
        fun reshapes(old: Size, new: Size): Boolean {
            if (old.width <= 0 || old.height <= 0 || new.width <= 0 || new.height <= 0) return false
            return abs(old.width / old.height - new.width / new.height) > 0.01f
        }

        /** The shape the picture is laid out at: the display's, unless the
         *  picture drawn (w×h pixels) is plainly another shape (the Mac
         *  still naming a display that went): then the picture's own, so
         *  the box is the picture as drawn and a touch is the fraction of
         *  what is seen. (A Duo half folded, 2026-11-30: a 1200×1268 status
         *  over a 16:9 picture.) */
        fun pictureAspect(display: Size, w: Int, h: Int): Float {
            val known = display.width > 0 && display.height > 0
            if (w > 0 && h > 0 && (!known || !drawn(w, h, display))) return w.toFloat() / h
            return if (known) display.width / display.height else 16f / 9f
        }

        /** `p` (display points) as the 0…1 fraction of the display the Mac
         *  takes, to four places (a fifth of a pixel on a 2048-wide display). */
        fun fraction(p: androidx.compose.ui.geometry.Offset, display: Size): Pair<Double, Double>? {
            if (display.width <= 0 || display.height <= 0) return null
            val fx = (p.x / display.width).toDouble().coerceIn(0.0, 1.0)
            val fy = (p.y / display.height).toDouble().coerceIn(0.0, 1.0)
            return Math.rint(fx * 10_000) / 10_000 to Math.rint(fy * 10_000) / 10_000
        }

        /** A frame of w×h pixels is of the display's shape (to 3%: the capture rounds to even pixels). */
        fun drawn(w: Int, h: Int, display: Size): Boolean {
            if (w <= 0 || h <= 0 || display.width <= 0 || display.height <= 0) return false
            val want = display.width / display.height
            return abs(w.toFloat() / h - want) / want < 0.03f
        }
    }
}
