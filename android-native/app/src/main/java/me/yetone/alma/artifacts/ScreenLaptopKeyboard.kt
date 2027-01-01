// The laptop layout's keyboard: a whole computer keyboard on the bottom
// half of a half-folded phone. Keys go over the moment they are touched
// (as a real key does), light up at once with no animation, and the held
// ones repeat. ⇧ ⌃ ⌥ ⌘ are the keyboard bar's sticky modifiers (one tap for
// the next key, a second to lock); fn works the same way and turns the
// number row into F1–F12, ⌫ into ⌦ and the arrows into Home/End/Page keys.
// iOS: ScreenLaptopKeyboard.swift.

package me.yetone.alma.artifacts

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Job
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Theme
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n
import kotlin.math.floor
import kotlin.math.max
import kotlin.math.min

// MARK: - Keys

data class ScreenLaptopKey(
    val id: String,
    val label: String,
    val action: Action,
    val width: Float = 1f,
    /** What the cap reads with ⇧ held. */
    val shifted: String? = null,
    val symbol: String? = null,
    /** With fn held: what the key sends, and what it reads. */
    val fnKey: String? = null,
    val fnLabel: String? = null,
    val fnSymbol: String? = null,
    val repeats: Boolean = false,
    /** A word (esc, tab), set smaller than a character. */
    val word: Boolean = false,
    /** The function row's: a shorter key, a symbol on it. */
    val top: Boolean = false,
) {
    sealed interface Action {
        /** A key in the helper's spelling ("q", "Enter", "up"). */
        data class Send(val key: String) : Action
        /** A whole combo or a system key ("cmd+space", "soundup"), sent as
         *  it is: the held modifiers neither join it nor let go. */
        data class Raw(val combo: String) : Action
        data class Mod(val modifier: ScreenModifier) : Action
        data object Fn : Action
    }

    /** What a press sends, or null for a modifier. */
    fun name(fn: Boolean): String? = when (action) {
        is Action.Send -> if (fn) fnKey ?: action.key else action.key
        is Action.Raw -> action.combo
        else -> null
    }

    fun caption(fn: Boolean, shift: Boolean): String {
        if (fn && fnLabel != null) return fnLabel
        if (shift && shifted != null) return shifted
        return label
    }

    /** The cap's symbol, if it shows one rather than words. */
    fun glyph(fn: Boolean): String? {
        if (!fn || fnKey == null) return symbol
        return fnSymbol ?: if (fnLabel == null) symbol else null
    }
}

object ScreenLaptopKeys {
    /** Keys per row, in key widths: every row is this wide. */
    const val ROW_UNITS = 14.5f

    private fun char(c: String, shifted: String? = null, fn: Int? = null) = ScreenLaptopKey(
        id = c, label = c.uppercase(), action = ScreenLaptopKey.Action.Send(c), shifted = shifted,
        fnKey = fn?.let { "f$it" }, fnLabel = fn?.let { "F$it" },
    )

    private fun letters(s: String) = s.map { char(it.toString()) }

    private fun mod(m: ScreenModifier, id: String, width: Float = 1f) =
        ScreenLaptopKey(id, if (m.isWord) m.glyph.lowercase() else m.glyph, ScreenLaptopKey.Action.Mod(m), width, word = m.isWord)

    val numbers: List<ScreenLaptopKey> = buildList {
        val shifts = "!@#$%^&*()"
        add(char("`", "~"))
        "1234567890".forEachIndexed { i, d -> add(char(d.toString(), shifts[i].toString(), fn = i + 1)) }
        add(char("-", "_", fn = 11))
        add(char("=", "+", fn = 12))
        add(ScreenLaptopKey("backspace", "delete", ScreenLaptopKey.Action.Send("Backspace"), 1.5f,
            symbol = "delete.left", fnKey = "forwarddelete", fnSymbol = "delete.right", repeats = true))
    }

    val top: List<ScreenLaptopKey> =
        listOf(ScreenLaptopKey("tab", "tab", ScreenLaptopKey.Action.Send("Tab"), 1.5f, word = true)) +
            letters("qwertyuiop") + listOf(char("[", "{"), char("]", "}"), char("\\", "|"))

    private val homeKeys = letters("asdfghjkl") + listOf(char(";", ":"), char("'", "\"")) +
        ScreenLaptopKey("return", "return", ScreenLaptopKey.Action.Send("Enter"), 1.75f, symbol = "return")

    /** esc where caps lock is, when there is no function row to hold it. */
    val home: List<ScreenLaptopKey> =
        listOf(ScreenLaptopKey("esc", "esc", ScreenLaptopKey.Action.Send("Escape"), 1.75f, word = true)) + homeKeys

    /** Under a function row (esc there): caps lock, as on a laptop. */
    val homeCaps: List<ScreenLaptopKey> =
        listOf(ScreenLaptopKey("caps", "caps", ScreenLaptopKey.Action.Send("capslock"), 1.75f, word = true)) + homeKeys

    private fun system(id: String, symbol: String, send: String, label: String, repeats: Boolean = false) =
        ScreenLaptopKey(id, label, ScreenLaptopKey.Action.Raw(send), 1.3f, symbol = symbol, repeats = repeats, top = true)

    private val escTop = ScreenLaptopKey("esc", "esc", ScreenLaptopKey.Action.Send("Escape"), 1.5f, word = true, top = true)

    /** The Mac's top row, as its own keyboard has it: esc, Mission
     *  Control, the apps grid, Spotlight, the screenshot tool, media and
     *  sound (the helper sends what has no key code as the system's own key
     *  events). The labels are English; they are spoken through L10n. */
    val functionMac: List<ScreenLaptopKey> = listOf(
        escTop,
        system("mission", "rectangle.3.group", "missioncontrol", "Mission Control"),
        system("apps", "square.grid.3x3", "launchpad", "Apps"),
        system("spotlight", "magnifyingglass", "cmd+space", "Spotlight"),
        system("screenshot", "camera.viewfinder", "cmd+shift+5", "Screenshot"),
        system("previous", "backward.fill", "previous", "Previous Track"),
        system("play", "playpause.fill", "play", "Play/Pause"),
        system("next", "forward.fill", "next", "Next Track"),
        system("mute", "speaker.slash.fill", "mute", "Mute"),
        system("volumeDown", "speaker.wave.1.fill", "sounddown", "Volume Down", repeats = true),
        system("volumeUp", "speaker.wave.3.fill", "soundup", "Volume Up", repeats = true),
    )

    /** Another computer's: esc and F1–F12. */
    val functionPlain: List<ScreenLaptopKey> = listOf(escTop) + (1..12).map {
        ScreenLaptopKey("f$it", "F$it", ScreenLaptopKey.Action.Send("f$it"), 13f / 12, word = true, top = true)
    }

    val bottom: List<ScreenLaptopKey> =
        listOf(mod(ScreenModifier.Shift, "shift", 2.25f)) + letters("zxcvbnm") +
            listOf(char(",", "<"), char(".", ">"), char("/", "?"), mod(ScreenModifier.Shift, "shift.r", 2.25f))

    /** The last row up to the arrows, which take the last three widths. */
    val space: List<ScreenLaptopKey> = listOf(
        ScreenLaptopKey("fn", "fn", ScreenLaptopKey.Action.Fn, word = true),
        mod(ScreenModifier.Ctrl, "ctrl"), mod(ScreenModifier.Opt, "opt"), mod(ScreenModifier.Cmd, "cmd", 1.25f),
        ScreenLaptopKey("space", "", ScreenLaptopKey.Action.Send("space"), 5f, repeats = true),
        mod(ScreenModifier.Cmd, "cmd.r", 1.25f), mod(ScreenModifier.Opt, "opt.r"),
    )

    /** The same row on Linux, as a PC has it: Super between Ctrl and Alt. */
    val spaceLinux: List<ScreenLaptopKey> = listOf(
        ScreenLaptopKey("fn", "fn", ScreenLaptopKey.Action.Fn, word = true),
        mod(ScreenModifier.Ctrl, "ctrl"), mod(ScreenModifier.Super, "super", 1.25f), mod(ScreenModifier.Opt, "opt"),
        ScreenLaptopKey("space", "", ScreenLaptopKey.Action.Send("space"), 5f, repeats = true),
        mod(ScreenModifier.Opt, "opt.r"), mod(ScreenModifier.Super, "super.r", 1.25f),
    )

    private fun arrow(key: String, symbol: String, fn: String, fnLabel: String) =
        ScreenLaptopKey(key, key, ScreenLaptopKey.Action.Send(key), symbol = symbol, fnKey = fn, fnLabel = fnLabel, repeats = true)

    val left = arrow("left", "arrowtriangle.left.fill", "home", "home")
    val up = arrow("up", "arrowtriangle.up.fill", "pageup", "pg up")
    val down = arrow("down", "arrowtriangle.down.fill", "pagedown", "pg dn")
    val right = arrow("right", "arrowtriangle.right.fill", "end", "end")
    const val ARROWS_WIDTH = 3f

    val rows: List<List<ScreenLaptopKey>> = listOf(numbers, top, home, bottom, space)

    /** The rows the deck shows: under a function row when it has one. */
    fun rows(function: Boolean, mac: Boolean, linux: Boolean = false): List<List<ScreenLaptopKey>> {
        val last = if (linux) spaceLinux else space
        return if (function) listOf(if (mac) functionMac else functionPlain, numbers, top, homeCaps, bottom, last)
        else rows.dropLast(1) + listOf(last)
    }

    /** The row's width in key widths (the arrows counted on the last). */
    fun units(row: List<ScreenLaptopKey>): Float = row.sumOf { it.width.toDouble() }.toFloat() + if (row === space || row === spaceLinux) ARROWS_WIDTH else 0f
}

// MARK: - Metrics

/** How the deck shares the bottom half (dp): the control strip at its top,
 *  the keys (or the trackpad standing in for them) and the dock at its
 *  bottom. */
data class ScreenLaptopMetrics(
    val keyHeight: Float,
    /** The function row's keys, shorter than the rest. */
    val functionHeight: Float,
    val spacing: Float,
    /** One key width plus its spacing. */
    val unit: Float,
    val keyboardWidth: Float,
    val top: Float,
    /** The control strip's height; 0 on a half too short for it. */
    val strip: Float,
    val dock: Float,
    val gap: Float,
    /** The keys' room, which the trackpad takes in their place. */
    val areaWidth: Float,
    val areaHeight: Float,
    /** The function row is there. */
    val function: Boolean,
) {
    /** The keys' height, every row and the spacing between. */
    val keysHeight: Float get() = keyHeight * 5 + spacing * 4 + if (function) functionHeight + spacing else 0f

    fun width(units: Float): Float = units * unit - spacing

    companion object {
        const val FUNCTION_SCALE = 0.72f

        /** Swift's `.rounded()`: half away from zero (these are positive). */
        private fun round(v: Float) = floor(v + 0.5f)

        fun of(width: Float, height: Float): ScreenLaptopMetrics {
            val narrow = width < 500
            val spacing = if (narrow) 5f else 6f
            val side = if (narrow) 4f else 10f
            val keyboardWidth = max(0f, min(width - 2 * side, ScreenLaptopKeys.ROW_UNITS * 72))
            val unit = (keyboardWidth + spacing) / ScreenLaptopKeys.ROW_UNITS
            val top = 6f
            val gap = 8f
            val roomy = height >= 300
            val strip = if (roomy) round(height * 0.075f).coerceIn(28f, 34f) else 0f
            // A short half keeps only the keys: the picture is the trackpad there.
            val dock = if (roomy) round(height * 0.115f).coerceIn(40f, 52f) else 0f
            val bottom = if (roomy) 6f else 0f
            val keysRoom = max(0f, height - top - (if (strip > 0) strip + gap else 0f) - (if (dock > 0) gap + dock else 0f) - bottom)
            val withRow = (keysRoom - 5 * spacing) / (5 + FUNCTION_SCALE)
            val function = roomy && withRow >= 28
            val keyHeight = if (function) min(withRow, 54f) else ((keysRoom - 4 * spacing) / 5).coerceIn(16f, 54f)
            val functionHeight = if (function) floor(keyHeight * FUNCTION_SCALE) else 0f
            return ScreenLaptopMetrics(keyHeight, functionHeight, spacing, unit, keyboardWidth, top, strip, dock, gap,
                keyboardWidth, keysRoom, function)
        }

        /** The phone's keys-and-trackpad panel: the keys alone, `width`
         *  across (the deck's sides), each `keyHeight` tall; no function
         *  row, strip or dock (the keys bar under the pad has esc and the
         *  rest). As iOS's `ScreenLaptopMetrics.panel`. */
        fun panel(width: Float, keyHeight: Float): ScreenLaptopMetrics {
            val m = of(width, 0f)
            val keys = keyHeight * 5 + m.spacing * 4
            return m.copy(keyHeight = keyHeight, functionHeight = 0f, top = 0f, strip = 0f, dock = 0f,
                areaHeight = keys, function = false)
        }

        /** The panel's key height on a screen this tall (dp): a phone's
         *  keyboard's, 30–38. */
        fun panelKeyHeight(screen: Float): Float = round(screen * 0.042f).coerceIn(30f, 38f)

        /** A character fills the cap; a word (esc, F10, home) is set
         *  smaller, and small enough to fit a narrow key whole. */
        fun captionSize(caption: String, word: Boolean, width: Float, height: Float): Float {
            if (!word && caption.length <= 1) return min(height * 0.44f, 20f)
            return minOf(height * 0.3f, 14f, (width - 4) / (caption.length * 0.56f))
        }
    }
}

// MARK: - Backlight

/** One row of the deck lighting up (strong ease-out from a touch smaller,
 *  `order` rows behind the first) or going dark (all together, quicker).
 *  With Reduce Motion it only fades. */
internal fun Modifier.deckBacklight(lit: Boolean, order: Int): Modifier = composed {
    val reduce = LocalReduceMotion.current
    val spec = when {
        reduce -> tween<Float>(200, easing = Motion.enter)
        lit -> tween(240, delayMillis = order * 22, easing = Motion.enter)
        else -> tween(130, easing = Motion.enter)
    }
    val a by animateFloatAsState(if (lit) 1f else 0f, spec, label = "deck-light")
    val s by animateFloatAsState(if (lit || reduce) 1f else 0.96f, spec, label = "deck-scale")
    graphicsLayer { alpha = a; scaleX = s; scaleY = s }
}

// MARK: - Keyboard

@Composable
internal fun ScreenLaptopKeyboard(
    live: ScreenLiveModel,
    metrics: ScreenLaptopMetrics,
    /** Lit up, row by row from the hinge. */
    lit: Boolean = true,
    /** The first row's place in that order (the deck's strip is before it). */
    orderBase: Int = 0,
) {
    val m = metrics
    /** fn, held the way the bar holds ⌘ ⌃ ⌥ ⇧. */
    var fn by remember { mutableStateOf<ScreenModifiers.Hold?>(null) }
    /** The combo each repeating key sent when it went down: a held key
     *  repeats exactly that, though its one-shot modifiers let go. */
    val pending = remember { HashMap<String, String>() }
    val rows = ScreenLaptopKeys.rows(m.function, live.mediaKeysOffered, linux = live.resolvedShortcutPlatform == ScreenShortcutPlatform.Linux)

    fun press(k: ScreenLaptopKey) {
        Haptics.impact(Haptics.Impact.Light)
        when (val a = k.action) {
            is ScreenLaptopKey.Action.Mod -> live.modifiers = live.modifiers.tap(a.modifier)
            ScreenLaptopKey.Action.Fn -> fn = when (fn) {
                null -> ScreenModifiers.Hold.Once
                ScreenModifiers.Hold.Once -> ScreenModifiers.Hold.Locked
                ScreenModifiers.Hold.Locked -> null
            }
            is ScreenLaptopKey.Action.Send -> {
                val name = k.name(fn != null) ?: return
                pending[k.id] = if (live.modifiers.isActive) RemoteKeyMap.join(name, live.modifiers.held) else name
                live.key(name)
                if (fn == ScreenModifiers.Hold.Once) fn = null
            }
            is ScreenLaptopKey.Action.Raw -> {
                pending[k.id] = a.combo
                live.rawKey(a.combo)
            }
        }
    }

    fun repeatCombo(k: ScreenLaptopKey) {
        pending[k.id]?.let { live.rawKey(it) }
    }

    @Composable
    fun cap(k: ScreenLaptopKey, height: Float) {
        val fnOn = fn != null
        val shift = ScreenModifier.Shift in live.modifiers.held
        val hold = when (val a = k.action) {
            is ScreenLaptopKey.Action.Mod -> live.modifiers.hold(a.modifier)
            ScreenLaptopKey.Action.Fn -> fn
            else -> null
        }
        val caption = k.caption(fnOn, shift)
        val width = m.width(k.width)
        ScreenLaptopKeyCap(
            width = width, height = height, hold = hold,
            repeats = k.repeats && k.name(fnOn) != null,
            label = spokenName(k, caption, fnOn),
            onPress = { press(k) }, onRepeat = { repeatCombo(k) },
        ) { color ->
            val glyph = k.glyph(fnOn)
            if (glyph != null) {
                Sym(glyph, (if (k.top) min(height * 0.42f, 14f) else min(height * 0.36f, 16f)).dp, color)
            } else {
                val size = ScreenLaptopMetrics.captionSize(caption, k.word, width, height)
                val sp = with(LocalDensity.current) { size.dp.toSp() }
                BasicText(
                    caption,
                    style = TextStyle(color = color, fontSize = sp, fontWeight = if (k.word) FontWeight.Medium else FontWeight.Normal),
                    maxLines = 1, softWrap = false,
                )
            }
        }
    }

    Column(Modifier.width(m.keyboardWidth.dp), verticalArrangement = Arrangement.spacedBy(m.spacing.dp)) {
        rows.forEachIndexed { i, row ->
            Row(Modifier.deckBacklight(lit, orderBase + i), horizontalArrangement = Arrangement.spacedBy(m.spacing.dp)) {
                for (k in row) cap(k, if (k.top) m.functionHeight else m.keyHeight)
                if (i == rows.size - 1) {
                    // ◀ ▲▼ ▶: up and down share one key's height, as on a laptop.
                    val half = (m.keyHeight - 2) / 2
                    cap(ScreenLaptopKeys.left, m.keyHeight)
                    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        cap(ScreenLaptopKeys.up, half)
                        cap(ScreenLaptopKeys.down, half)
                    }
                    cap(ScreenLaptopKeys.right, m.keyHeight)
                }
            }
        }
    }
}

/** What TalkBack says for a key. */
private fun spokenName(k: ScreenLaptopKey, caption: String, fn: Boolean): String = when (val a = k.action) {
    is ScreenLaptopKey.Action.Mod -> L10n.tr(a.modifier.title)
    ScreenLaptopKey.Action.Fn -> "fn"
    is ScreenLaptopKey.Action.Raw -> L10n.tr(k.label)
    is ScreenLaptopKey.Action.Send -> when (k.id) {
        "space" -> L10n.tr("Space")
        "backspace" -> L10n.tr(if (fn) "Forward Delete" else "Delete")
        "return" -> L10n.tr("Return")
        "left", "right", "up", "down" -> k.name(fn) ?: k.id
        else -> caption
    }
}

/** One key: goes over as the finger lands, lit at once while it is down,
 *  and repeats if held. Modifiers show their hold the way the bar's do. */
@Composable
private fun ScreenLaptopKeyCap(
    width: Float,
    height: Float,
    hold: ScreenModifiers.Hold?,
    repeats: Boolean,
    label: String,
    onPress: () -> Unit,
    onRepeat: () -> Unit,
    content: @Composable (Color) -> Unit,
) {
    var down by remember { mutableStateOf(false) }
    val pressNow = rememberUpdatedState(onPress)
    val repeatNow = rememberUpdatedState(onRepeat)
    val repeatsNow = rememberUpdatedState(repeats)
    val shape = RoundedCornerShape(min(7f, height * 0.2f).dp)
    val accent = Theme.accent
    // Key feedback is instant: a press or a held modifier never animates.
    val fill = when {
        down -> Theme.Deck.keyDown.value
        hold == ScreenModifiers.Hold.Locked -> accent
        hold == ScreenModifiers.Hold.Once -> accent.copy(alpha = 0.16f)
        else -> Theme.Deck.key.value
    }
    val ink = when (hold) {
        ScreenModifiers.Hold.Locked -> Theme.Deck.onLocked.value
        ScreenModifiers.Hold.Once -> accent
        null -> Theme.Deck.legend.value
    }
    val edge = Theme.Deck.keyEdge.value
    val w = max(0f, width).dp
    val h = max(0f, height).dp
    Box(
        Modifier.size(w, h)
            .semantics {
                contentDescription = label
                role = Role.Button
                stateDescription = when (hold) {
                    ScreenModifiers.Hold.Locked -> L10n.tr("Locked")
                    ScreenModifiers.Hold.Once -> L10n.tr("Held for the next key")
                    null -> ""
                }
                onClick { pressNow.value(); true }
            }
            .pointerInput(Unit) {
                coroutineScope {
                    awaitEachGesture {
                        awaitFirstDown(requireUnconsumed = false).consume()
                        down = true
                        pressNow.value()
                        // As a computer's keyboard does: a pause, then a steady stream.
                        val repeater: Job? = if (repeatsNow.value) launch {
                            delay(450)
                            while (isActive) {
                                repeatNow.value()
                                delay(50)
                            }
                        } else null
                        try {
                            do {
                                val e = awaitPointerEvent()
                                e.changes.forEach { it.consume() }
                            } while (e.changes.any { it.pressed })
                        } finally {
                            repeater?.cancel()
                            down = false
                        }
                    }
                }
            },
        contentAlignment = Alignment.Center,
    ) {
        // A key stands a hair off the deck: its lower edge, no blur.
        Box(Modifier.size(w, h).offset(y = 1.dp).background(edge, shape))
        Box(
            Modifier.size(w, h).background(fill, shape)
                .then(if (hold == ScreenModifiers.Hold.Once) Modifier.border(1.dp, accent.copy(alpha = 0.6f), shape) else Modifier),
        )
        content(ink)
    }
}
