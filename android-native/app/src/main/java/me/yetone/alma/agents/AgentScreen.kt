// What an agent pane shows on the Mac: its terminal screen with colors,
// and the numbered choices of a prompt waiting for an answer.
// Port of Agents/AgentScreen.swift.

package me.yetone.alma.agents

import android.os.SystemClock
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.LocalTextSelectionColors
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.text.selection.TextSelectionColors
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.positionChanged
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.layout.layout
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.artifacts.TerminalFont
import me.yetone.alma.artifacts.TerminalScheme
import me.yetone.alma.design.*
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import kotlin.coroutines.coroutineContext
import kotlin.math.abs
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt
import me.yetone.alma.support.sharedStateOf

/** The appearance colors ANSI black and white follow. [scheme], when given,
 *  paints the 16 ANSI colours too. */
class AnsiColors(val primary: Color, val secondary: Color, val background: Color, val scheme: TerminalScheme? = null)

@Composable
fun ansiColors() = AnsiColors(Theme.Text.primary, Theme.Text.secondary, Theme.Surface.background)

/** The colour scheme chosen in Settings → Terminal, for an agent's screen as
 *  for the Terminal tab. The screen read the app's own colours, so choosing a
 *  scheme changed nothing on it (Discord: fan; postmortem 495). */
@Composable
fun screenColors(): AnsiColors {
    val dark = me.yetone.alma.design.LocalDark.current
    val tick = TerminalScheme.changed
    return remember(dark, tick) {
        val s = TerminalScheme.resolved(dark)
        AnsiColors(s.foregroundColor, s.foregroundColor.copy(alpha = 0.6f), s.backgroundColor, s)
    }
}

/** Turns terminal output with SGR escapes into styled text. Other escape
 *  sequences (cursor moves, OSC titles) are dropped. */
object ANSIText {
    /** How text looks, its colours as the terminal names them: which ones they
     *  are is looked up when it is drawn, so a style can be carried from row to
     *  row whatever scheme is chosen. */
    data class Style(
        val fg: Int = NONE,
        val bg: Int = NONE,
        val bold: Boolean = false,
        val dim: Boolean = false,
        val italic: Boolean = false,
        val underline: Boolean = false,
        val inverse: Boolean = false,
        /** The terminal's cursor is on this cell (see `TerminalCursor`). */
        val cursor: Boolean = false,
    ) {
        companion object {
            val plain = Style()
        }
    }

    /** No colour given. Others are a palette index (0–255, and `OTHER` for
     *  one that isn't) or `RGB` with red, green and blue in the low bytes. */
    private const val NONE = -1
    private const val OTHER = 256
    private const val RGB = 0x1000000

    private fun ink(n: Int) = if (n in 0..255) n else OTHER

    private fun color(ink: Int, colors: AnsiColors): Color? = when {
        ink == NONE -> null
        ink >= RGB -> Color((ink shr 16 and 0xFF) / 255f, (ink shr 8 and 0xFF) / 255f, (ink and 0xFF) / 255f)
        else -> indexed(ink, colors)
    }

    /** Past the `ESC [` sequence whose first parameter is at `from`: the place
     *  of its last character, or the text's end. */
    private fun csiEnd(input: String, from: Int): Int {
        var j = from
        while (j < input.length && input[j].code !in 0x40..0x7E) j += 1
        return j
    }

    /** The end of a sequence closed by BEL or ST, whose text starts at `from`. */
    private fun stringEnd(input: String, from: Int): Int {
        var j = from
        while (j < input.length && input[j] != '\u0007' && !(input[j] == '\u001b' && j + 1 < input.length && input[j + 1] == '\\')) j += 1
        return j
    }

    private fun pastString(input: String, end: Int) = if (end < input.length && input[end] == '\u0007') end + 1 else end + 2

    private fun opensString(c: Char) = c == ']' || c == 'P' || c == '_' || c == '^' || c == 'X'

    /** The style in force after `row`, which began in `style`. */
    fun carry(row: String, style: Style): Style {
        var i = row.indexOf('\u001b')
        var s = style
        while (i >= 0 && i + 1 < row.length) {
            val next = row[i + 1]
            val after = when {
                next == '[' -> {
                    val j = csiEnd(row, i + 2)
                    if (j < row.length && row[j] == 'm') s = apply(row.substring(i + 2, j), s)
                    j + 1
                }
                opensString(next) -> pastString(row, stringEnd(row, i + 2))
                else -> i + 2
            }
            i = if (after < row.length) row.indexOf('\u001b', after) else -1
        }
        return s
    }

    /** `kern`, when given, returns the extra advance (in em) a character
     *  needs so it takes exactly its terminal cells (see `TerminalCells`).
     *  `from` is the style the text begins in. `behind`, when given, is told
     *  each background and the characters it is behind, for a caller that
     *  draws them itself; otherwise they are part of the text's style. */
    fun parse(
        input: String,
        colors: AnsiColors,
        from: Style = Style.plain,
        behind: ((start: Int, end: Int, color: Color) -> Unit)? = null,
        kern: ((String) -> Float)? = null,
    ): AnnotatedString = buildAnnotatedString {
        var style = from
        val run = StringBuilder()
        var i = 0
        /** Past the cursor's mark: the next character is the cursor's cell. */
        var cursorNext = false

        fun flush() {
            if (run.isEmpty()) return
            var fg = color(style.fg, colors)
            var bg = color(style.bg, colors)
            if (style.inverse) {
                val f = bg ?: colors.background
                val b = fg ?: colors.primary
                fg = f; bg = b
            }
            if (style.cursor) {
                // A block in the text's colour, the character in the
                // screen's, as a terminal draws it.
                fg = colors.background; bg = colors.primary
            }
            val color = when {
                fg != null -> if (style.dim) fg.copy(alpha = fg.alpha * 0.6f) else fg
                style.dim -> colors.secondary
                else -> Color.Unspecified
            }
            val start = length
            if (kern != null) cellAligned(this, run.toString(), kern) else append(run.toString())
            if (behind != null && bg != null) behind(start, length, bg)
            val background = if (behind == null && bg != null) bg else Color.Unspecified
            if (color != Color.Unspecified || background != Color.Unspecified || style.bold || style.italic || style.underline) {
                addStyle(
                    SpanStyle(
                        color = color,
                        background = background,
                        fontWeight = if (style.bold) FontWeight.Bold else null,
                        fontStyle = if (style.italic) FontStyle.Italic else null,
                        textDecoration = if (style.underline) TextDecoration.Underline else null,
                    ),
                    start,
                    length,
                )
            }
            run.setLength(0)
        }

        // Escapes are ASCII, so UTF-16 units are safe here.
        while (i < input.length) {
            val c = input[i]
            if (c == '\u001b' && i + 1 < input.length) {
                val next = input[i + 1]
                if (next == '[') {
                    val j = csiEnd(input, i + 2)
                    if (j < input.length && input[j] == 'm') {
                        val after = apply(input.substring(i + 2, j), style)
                        if (after != style) flush()
                        style = after
                    }
                    i = j + 1
                    continue
                }
                if (opensString(next)) {
                    // OSC: skip to BEL or ST.
                    val j = stringEnd(input, i + 2)
                    if (next == ']' && input.regionMatches(i + 2, TerminalCursor.MARK_BODY, 0, TerminalCursor.MARK_BODY.length) && j - i - 2 == TerminalCursor.MARK_BODY.length) cursorNext = true
                    i = pastString(input, j)
                    continue
                }
                i += 2
                continue
            }
            if (c == '\r') { i += 1; continue }
            if (c == '\n') cursorNext = false
            if (cursorNext) {
                // The cursor's cell: a run of its own (a wide or combined
                // character takes all its code points).
                cursorNext = false
                flush()
                style = style.copy(cursor = true)
                var end = input.offsetByCodePoints(i, 1)
                while (end < input.length && input[end] != '\u001b' && input[end] != '\n') {
                    val more = input.offsetByCodePoints(end, 1)
                    if (graphemes(input.substring(i, more)).size != 1) break
                    end = more
                }
                run.append(input, i, end)
                i = end
                flush()
                style = style.copy(cursor = false)
                continue
            }
            run.append(c)
            i += 1
        }
        flush()
    }

    /** The text without any escape sequences. */
    fun strip(input: String): String {
        if (input.indexOf('\u001b') < 0 && input.indexOf('\r') < 0) return input
        val out = StringBuilder(input.length)
        var i = 0
        while (i < input.length) {
            val c = input[i]
            if (c == '\u001b' && i + 1 < input.length) {
                val next = input[i + 1]
                i = when {
                    next == '[' -> csiEnd(input, i + 2) + 1
                    opensString(next) -> pastString(input, stringEnd(input, i + 2))
                    else -> i + 2
                }
                continue
            }
            if (c != '\r') out.append(c)
            i += 1
        }
        return out.toString()
    }

    /** A run split so each character that is wider or narrower in the font
     *  than its cells carries the kerning that makes up the difference. */
    private fun cellAligned(b: AnnotatedString.Builder, run: String, kern: (String) -> Float) {
        if (run.all { it.code < 128 }) {
            b.append(run)
            return
        }
        for (ch in graphemes(run)) {
            val k = if (ch[0].code < 128 && ch.length == 1) 0f else kern(ch)
            if (abs(k) < 0.001f) {
                b.append(ch)
                continue
            }
            val start = b.length
            b.append(ch)
            b.addStyle(SpanStyle(letterSpacing = k.em), start, b.length)
        }
    }

    private fun apply(params: String, s0: Style): Style {
        if (params.isEmpty() || params == "0") return Style.plain
        var s = s0
        val codes = if (params.isEmpty()) {
            listOf(0)
        } else if (':' !in params) {
            params.split(";").map { it.toIntOrNull() ?: 0 }
        } else {
            buildList {
                for (part in params.split(";")) {
                    if (':' in part) {
                        val sub = part.split(":").map { it.toIntOrNull() ?: 0 }
                        val c0 = sub[0]
                        when {
                            (c0 == 38 || c0 == 48) && sub.size >= 2 -> {
                                if (sub[1] == 5 && sub.size >= 3) {
                                    add(c0); add(5); add(sub[2])
                                } else if (sub[1] == 2 && sub.size >= 6) {
                                    add(c0); add(2); add(sub[3]); add(sub[4]); add(sub[5])
                                } else if (sub[1] == 2 && sub.size == 5) {
                                    add(c0); add(2); add(sub[2]); add(sub[3]); add(sub[4])
                                }
                            }
                            c0 == 4 && sub.size >= 2 -> add(if (sub[1] == 0) 24 else 4)
                            else -> add(c0)
                        }
                    } else {
                        add(part.toIntOrNull() ?: 0)
                    }
                }
            }
        }
        var k = 0
        while (k < codes.size) {
            val c = codes[k]
            when (c) {
                0 -> s = Style.plain
                1 -> s = s.copy(bold = true)
                2 -> s = s.copy(dim = true)
                3 -> s = s.copy(italic = true)
                4 -> s = s.copy(underline = true)
                7 -> s = s.copy(inverse = true)
                22 -> s = s.copy(bold = false, dim = false)
                23 -> s = s.copy(italic = false)
                24 -> s = s.copy(underline = false)
                27 -> s = s.copy(inverse = false)
                in 30..37 -> s = s.copy(fg = c - 30)
                in 90..97 -> s = s.copy(fg = c - 90 + 8)
                39 -> s = s.copy(fg = NONE)
                in 40..47 -> s = s.copy(bg = c - 40)
                in 100..107 -> s = s.copy(bg = c - 100 + 8)
                49 -> s = s.copy(bg = NONE)
                38, 48 -> {
                    var color = NONE
                    if (k + 2 < codes.size && codes[k + 1] == 5) {
                        color = ink(codes[k + 2])
                        k += 2
                    } else if (k + 4 < codes.size && codes[k + 1] == 2) {
                        color = RGB or (codes[k + 2].coerceIn(0, 255) shl 16) or (codes[k + 3].coerceIn(0, 255) shl 8) or codes[k + 4].coerceIn(0, 255)
                        k += 4
                    }
                    s = if (c == 38) s.copy(fg = color) else s.copy(bg = color)
                }
            }
            k += 1
        }
        return s
    }

    private val palette = listOf(
        floatArrayOf(0.0f, 0.0f, 0.0f), floatArrayOf(0.80f, 0.24f, 0.24f), floatArrayOf(0.30f, 0.69f, 0.31f), floatArrayOf(0.80f, 0.65f, 0.20f),
        floatArrayOf(0.25f, 0.47f, 0.85f), floatArrayOf(0.69f, 0.35f, 0.78f), floatArrayOf(0.24f, 0.66f, 0.73f), floatArrayOf(0.80f, 0.80f, 0.80f),
    )
    private val brightPalette = listOf(
        floatArrayOf(0.45f, 0.45f, 0.45f), floatArrayOf(0.95f, 0.40f, 0.40f), floatArrayOf(0.45f, 0.85f, 0.45f), floatArrayOf(0.95f, 0.85f, 0.40f),
        floatArrayOf(0.45f, 0.65f, 0.98f), floatArrayOf(0.85f, 0.50f, 0.92f), floatArrayOf(0.40f, 0.85f, 0.90f), floatArrayOf(1.0f, 1.0f, 1.0f),
    )

    private fun basic(n: Int, bright: Boolean, colors: AnsiColors): Color {
        colors.scheme?.let { return it.uiColor(it.ansi[n + if (bright) 8 else 0]) }
        // Black and white follow the appearance, so text stays readable in both.
        if (n == 7 && !bright) return colors.primary
        if (n == 0 && !bright) return colors.secondary
        val p = (if (bright) brightPalette else palette)[n]
        return Color(p[0], p[1], p[2])
    }

    private fun indexed(n: Int, colors: AnsiColors): Color = when (n) {
        in 0 until 8 -> basic(n, false, colors)
        in 8 until 16 -> basic(n - 8, true, colors)
        in 16 until 232 -> {
            val v = n - 16
            val steps = listOf(0f, 95f, 135f, 175f, 215f, 255f).map { it / 255f }
            Color(steps[v / 36], steps[(v / 6) % 6], steps[v % 6])
        }
        in 232 until 256 -> {
            val w = (8 + (n - 232) * 10) / 255f
            Color(w, w, w)
        }
        else -> colors.primary
    }
}

fun trimmingTrailingBlankLines(s: String): String {
    var end = s.length
    while (true) {
        val start = if (end == 0) 0 else s.lastIndexOf('\n', end - 1) + 1
        if (!ANSIText.strip(s.substring(start, end)).all { it == ' ' || it == '\t' }) return if (end == s.length) s else s.substring(0, end)
        if (start == 0) return ""
        end = start - 1
    }
}

private val ruleRun = Regex("[─━═]{4,}")

/** Shortens runs of rule characters (───) so no line is wider than
 *  `columns`. A separator drawn across the Mac's pane would otherwise
 *  wrap onto a second line on the phone. */
fun fittingRules(s: String, columns: Int): String = s.split("\n").joinToString("\n") { line ->
    var excess = graphemes(ANSIText.strip(line)).size - columns
    if (excess <= 0) return@joinToString line
    var out = line
    for (run in ruleRun.findAll(line).toList().asReversed()) {
        if (excess <= 0) break
        val n = run.value.length
        val cut = min(excess, n - 1)
        out = out.replaceRange(run.range, run.value[0].toString().repeat(n - cut))
        excess -= cut
    }
    out
}

/** The chosen terminal font. Reads the tick too, so a screen already open
 *  behind Settings takes the new one. */
private fun screenFamily(): androidx.compose.ui.text.font.FontFamily {
    @Suppress("UNUSED_VARIABLE") val tick = TerminalFont.changed
    return TerminalFont.current.fontFamily
}

/** The terminal face chosen in Settings at `size`, so prompt icons and
 *  powerline glyphs from the Mac draw instead of boxing out. */
fun terminalFace(size: Float): TextStyle = TextStyle(fontFamily = screenFamily(), fontSize = size.sp, letterSpacing = 0.sp)

/** Terminal output laid out at the phone's width: long lines wrap instead
 *  of scrolling sideways, and it reflows on rotation and pinch-to-zoom. The
 *  pane on the Mac keeps its own width, so a TUI's own layout can't change. */
@Composable
fun TerminalText(raw: String, fontSize: Float = 12f, modifier: Modifier = Modifier) {
    var width by remember { mutableStateOf(0) }
    val measurer = rememberTextMeasurer()
    val family = screenFamily()
    val density = LocalDensity.current
    val columns = run {
        val cellPx = TerminalCells.cellEm(measurer, family) * with(density) { fontSize.sp.toPx() }
        max(1, (width / max(cellPx, 1f)).toInt())
    }
    val colors = ansiColors()
    SelectionContainer(modifier.fillMaxWidth().onSizeChanged { width = it.width }) {
        Text(
            ANSIText.parse(if (width > 0) fittingRules(raw, columns) else raw, colors),
            style = terminalFace(fontSize),
            color = Theme.Text.primary,
            modifier = Modifier.fillMaxWidth(),
        )
    }
}

/** The choices a blocked agent offers on screen, such as Claude Code's
 *  permission prompt:
 *
 *      Do you want to proceed?
 *      ❯ 1. Yes
 *        2. Yes, and don't ask again for this command
 *        3. No, and tell Claude what to do differently (esc)
 */
data class PendingPrompt(
    val question: String?,
    val options: List<Option>,
    /** A multiple-choice question's closing row (`Submit`, or `Next` before
     *  another question): its label, and its row, after the options it follows. */
    val submit: Pair<String, Int>? = null,
    /** The row the cursor is on. Rows run the options, with `submit` among them. */
    val cursor: Int? = null,
    /** What the question is about, from the panel above it. */
    val context: Context? = null,
    /** The short tag over the question (an AskUserQuestion's `header`). */
    val header: String? = null,
    /** The keys line under the choices ("Esc to cancel · Tab to amend"). */
    val hints: String? = null,
    /** A list drawn without numbers ([parseBare]): its numbers are only
     *  its order, not shown. */
    val bare: Boolean = false,
    /** Esc dismisses it, as the keys under it say: the banner's ×. */
    val cancel: Boolean = false,
    /** Built from the transcript's question alone ([fromCall]), the screen
     *  not read or not making sense: no cursor, and its rows go by Claude
     *  Code's numbers. */
    val fromCall: Boolean = false,
    /** Space ticks a box and Enter answers the question from any row, as
     *  the keys under it say ("space Toggle · enter Submit", agy's multiple
     *  choice). Enter on a box there skipped the question with nothing
     *  ticked (Discord: BigXiaXia). desktop-native's PendingPrompt.SpaceToggles. */
    val spaceToggles: Boolean = false,
    /** One question of a few (Claude Code's AskUserQuestion): the row over
     *  it, "←  ☒ DB  ☐ Tests  ✔ Submit  →", each step and whether it is
     *  answered. Left and right go from one to the next. */
    val tabs: List<Tab> = emptyList(),
    /** Which of [tabs] is up: the question's header, or Submit on the
     *  screen that reviews the answers. */
    val tab: Int? = null,
) {
    data class Tab(val label: String, val done: Boolean)

    /** The key that ticks the box under the cursor. */
    val toggleKey: String get() = if (spaceToggles) "space" else "enter"
    /** No Submit row: Enter answers the multiple choice as it is. */
    val submitsByEnter: Boolean get() = submit == null && spaceToggles

    /** What the question is about, from the panel above it: the tool, what
     *  it does and the command, so "Do you want to proceed?" isn't asked blind. */
    data class Context(
        /** "Bash command · from the fork agent". */
        val title: String,
        /** "Clone plugins repo and fetch PR heads". */
        val detail: List<String> = emptyList(),
        val command: String? = null,
        /** "Dangerous rm operation not ruled out …". */
        val notes: List<String> = emptyList(),
        /** The panel runs past the top of the screen, so its title and the
         *  start of its command aren't on it (a command taller than the pane). */
        val clipped: Boolean = false,
        /** What the screen shows above the question, as it shows it, when it
         *  reads as none of the above. The user still sees what they answer. */
        val raw: String? = null,
        /** The command is the transcript's ([aligned]), not the screen's. */
        val fromCall: Boolean = false,
    )

    /** The same question with the same options, each ticked as before;
     *  only the cursor may differ. */
    fun isSameQuestion(other: PendingPrompt): Boolean =
        question == other.question && submit == other.submit &&
            options.map { Triple(it.number, it.label, it.checked) } == other.options.map { Triple(it.number, it.label, it.checked) }

    /** Whether it asks about the same thing as [other]: background agents
     *  ask in turn the same question with the same choices ("Do you want to
     *  proceed?" Yes / No), often each starting the same (`cd` into one
     *  worktree), one maybe the start of another. Commands are compared
     *  without spaces, whole; one found inside the other only where the two
     *  were read differently: the screen's end of one taller than it, or the
     *  screen's against the transcript's ([aligned]). Without a command on
     *  both, the panel's words as shown. iOS's isSameSubject. */
    fun isSameSubject(other: PendingPrompt): Boolean {
        val ca = context
        val cb = other.context
        val a = ca?.command?.let { flat(it) }
        val b = cb?.command?.let { flat(it) }
        if (ca != null && cb != null && !a.isNullOrEmpty() && !b.isNullOrEmpty()) {
            fun endOnly(c: Context) = c.clipped && !c.fromCall
            if (endOnly(ca) || endOnly(cb) || ca.fromCall != cb.fromCall) {
                fun trimEllipsis(s: String) = s.removeSuffix("…").removeSuffix("...")
                val ta = trimEllipsis(a)
                val tb = trimEllipsis(b)
                return ta.isNotEmpty() && tb.isNotEmpty() && (ta.contains(tb) || tb.contains(ta))
            }
            return a == b
        }
        val ra = ca?.raw
        val rb = cb?.raw
        if (ra != null && rb != null) return flat(ra) == flat(rb)
        return true
    }

    /** The same question about the same thing: one answer per ask. */
    fun isSameAsk(other: PendingPrompt): Boolean = isSameQuestion(other) && isSameSubject(other)

    data class Option(
        val number: String,
        val label: String,
        val selected: Boolean,
        /** Ticked or not in a multiple-choice question (`[✔]` / `[ ]`); null for a plain choice. */
        val checked: Boolean? = null,
        /** What the choice means, from the agent's transcript (an
         *  AskUserQuestion option's `description`). */
        val detail: String? = null,
        /** What answers it in place of its number: groups of keys, a pause
         *  between them (agy's approval panel, [agyApprovalOptions]). */
        val keys: List<List<String>>? = null,
    ) {
        val id: String get() = number

        /** agy's own row for the user's words. Claude Code's "Type something"
         *  takes them as soon as the cursor is on it; here Enter opens a
         *  field first, and until then letters are dropped and a digit picks
         *  a row. */
        val isWriteIn: Boolean get() = label == "Write-in..." || label == "Write-in…" || writeInIsOpen
        val writeInIsOpen: Boolean get() = label.startsWith(WRITE_IN_OPEN)

        /** A row for the user's words that still shows its hint. */
        val hasNoWordsYet: Boolean get() = label.startsWith("Type something") || isWriteIn
    }

    /** The keys an option takes in place of its number or a move to its row. */
    fun keys(number: String): List<List<String>>? = options.firstOrNull { it.number == number }?.keys

    /** The prompt in the agent's own words. The screen is drawn for a
     *  terminal, and a panel beside the choices (a question's preview, a
     *  diff) runs into the rows read off it, so labels and the panel above
     *  come out garbled. The tool call waiting for the answer, in the
     *  transcript, holds the question, its choices and what they mean word
     *  for word. The screen still says which question is up, where the
     *  cursor is and what is ticked. */
    fun aligned(calls: List<HerdrToolCall>): PendingPrompt {
        for (call in calls.asReversed()) {
            if (call.name !in me.yetone.alma.chat.questionToolNames) continue
            val questions = call.input["questions"]?.array ?: continue
            // Of a few questions, the one whose choices are on screen.
            var best: Pair<Int, JsonValue>? = null
            for (q in questions) {
                val labels = (q["options"]?.array ?: emptyList()).map { it["label"]?.string ?: it.string ?: "" }
                if (labels.isEmpty() || labels.size > options.size) continue
                val score = labels.zip(options).count { (a, b) -> sameStart(a, b.label) }
                if (score >= maxOf(1, (labels.size + 1) / 2) && score > (best?.first ?: 0)) best = score to q
            }
            val question = best?.second ?: continue
            val choices = question["options"]?.array ?: emptyList()
            val out = options.mapIndexed { i, option ->
                val choice = choices.getOrNull(i)
                if (choice != null) {
                    option.copy(
                        label = choice["label"]?.string ?: choice.string ?: option.label,
                        detail = choice["description"]?.string?.takeIf { it.isNotEmpty() },
                    )
                } else {
                    // Claude Code's own rows after them ("Type something", "Chat
                    // about this"): the column the panel beside them starts at goes.
                    option.copy(label = ownColumn(option.label))
                }
            }
            val header = question["header"]?.string
            return copy(
                options = out,
                question = question["question"]?.string ?: this.question,
                header = header,
                tab = tabs.indexOfFirst { it.label == header }.takeIf { header != null && it >= 0 } ?: tab,
                // What the screen showed above it was the panel, not a command.
                context = null,
            )
        }
        // A command waiting for permission: the call has it whole.
        // Compared without spaces, since the screen wraps it; a command taller
        // than the screen shows only its end, so it is found inside the call's.
        val ctx = context
        val seen = ctx?.command?.removeSuffix("…")?.removeSuffix("...")?.let(::bare)?.let(::codePoints)
        if (ctx != null && !seen.isNullOrEmpty()) {
            for (call in calls.asReversed()) {
                if (call.name != "Bash") continue
                val command = call.string("command") ?: continue
                val whole = codePoints(bare(command))
                if (ctx.clipped) {
                    val n = minOf(32, seen.size)
                    if (n < 8 || !whole.joinToString("").contains(seen.take(n).joinToString(""))) continue
                } else {
                    val n = minOf(24, seen.size, whole.size)
                    if (n < 4 || seen.take(n) != whole.take(n)) continue
                }
                val description = call.string("description")?.takeIf { it.isNotEmpty() }
                return copy(
                    context = ctx.copy(
                        command = command,
                        fromCall = true,
                        title = ctx.title.ifEmpty { "Bash command" },
                        detail = description?.let { listOf(it) } ?: ctx.detail,
                    ),
                )
            }
        }
        return this
    }

    fun row(ofOption: Int): Int {
        val s = submit
        return if (s != null && ofOption >= s.second) ofOption + 1 else ofOption
    }

    /** Rows from the cursor down to `row`, negative when above. */
    fun steps(row: Int): Int? = cursor?.let { row - it }

    /** Whether the option takes the user's own words: Claude Code's "Type
     *  something" row, which in a multiple-choice question shows what was
     *  typed in place of its label, so there it is the last box; and agy's
     *  "Write-in...". */
    fun isFreeText(i: Int): Boolean {
        val option = options[i]
        if (option.hasNoWordsYet) return true
        return submit != null && option.checked != null && i == options.indexOfLast { it.checked != null }
    }

    private class Submit(val label: String, val after: Int, val selected: Boolean)

    /** Whether `screen` shows this question with its first choice as a
     *  numbered row. The answer's line in the transcript repeats the question
     *  once it is answered, and a number sent then would go into the
     *  message field. */
    fun shownOn(screen: String): Boolean {
        val first = options.firstOrNull() ?: return false
        val seen = flat(screen)
        return seen.contains(flat(question ?: return false).take(24)) && seen.contains(flat("1. " + first.label).take(16))
    }

    /** Option `i` of this question, built from the transcript, among `now`'s
     *  rows once the screen reads: the same words, Claude Code's rows trimmed. */
    fun indexIn(now: PendingPrompt, i: Int): Int {
        if (!fromCall || now.fromCall) return i
        val label = options[i].label
        return now.options.indexOfFirst { it.label == label }.takeIf { it >= 0 }
            ?: now.options.indexOfFirst { it.label.startsWith(label.trimEnd('.')) }.takeIf { it >= 0 }
            ?: i
    }

    companion object {
        /** What agy's write-in field says while it is empty: the row is
         *  "Write-in..." until Enter, or its number, opens the field. */
        const val WRITE_IN_OPEN = "Write-in reply"

        /** The question the agent waits on, from its transcript alone, for
         *  when the screen can't be read (a phone's link dropping, a read
         *  stuck behind it) or reads as no question: the banner said only
         *  "Waiting for you" while the transcript already held the question
         *  and its choices. Of a few questions, the one `screen` shows, else
         *  the first. Claude Code's own rows follow the choices, numbered as
         *  it numbers them, so a choice goes by its number. */
        fun fromCall(calls: List<HerdrToolCall>, screen: String = ""): PendingPrompt? {
            val call = calls.lastOrNull { it.name in me.yetone.alma.chat.questionToolNames } ?: return null
            val questions = call.input["questions"]?.array?.takeIf { it.isNotEmpty() } ?: return null
            // The one lowest on screen: the question up is drawn under what
            // came before, and the others' words may be there too (the message
            // that asked for them). A short one ("用哪个数据库？", seven
            // characters) counts as well: passed over, the next question,
            // quoted higher up, took its place, and the card showed the second
            // of two while the screen asked the first (Discord: tuantuantrader).
            val seen = flat(screen)
            var lowest: Pair<Int, JsonValue>? = null
            for (q in questions) {
                val words = flat(q["question"]?.string ?: "")
                if (words.length < 2) continue
                val at = seen.lastIndexOf(words.take(24))
                if (at >= 0 && at > (lowest?.first ?: -1)) lowest = at to q
            }
            val q = lowest?.second ?: questions[0]
            val question = q["question"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            val multi = q["multiSelect"]?.bool ?: false
            val options = (q["options"]?.array ?: emptyList()).mapIndexed { i, choice ->
                Option(
                    number = (i + 1).toString(),
                    label = choice["label"]?.string ?: choice.string ?: "",
                    selected = false,
                    checked = if (multi) false else null,
                    detail = choice["description"]?.string?.takeIf { it.isNotEmpty() },
                )
            }.toMutableList()
            if (options.isEmpty()) return null
            if (call.name == "AskUserQuestion" && !multi) {
                for (label in listOf("Type something.", "Chat about this")) {
                    options += Option(number = (options.size + 1).toString(), label = label, selected = false)
                }
            }
            return PendingPrompt(question = question, options = options, header = q["header"]?.string, fromCall = true)
        }

        private val frameChars = setOf('│', '┃', '║', ' ', '\t')
        // A choice's text may start on the row under its number (agy wraps a
        // long one there): the number alone is a row of it too.
        private val pattern = Regex("""^([❯›>]\s*)?(\d{1,2})[.)](?:\s+(.+))?$""")
        private val closing = Regex("""^([❯›>]\s*)?(Submit|Next)(\s{3,}.*)?$""")
        private val box = Regex("""^\[([ xX✓✔☒])\]\s+""")
        private val bars = setOf("│", "┃", "║")

        private val whitespaceRe = Regex("\\s+")

        private fun squeezed(s: String): String = s.split(whitespaceRe).filter { it.isNotEmpty() }.joinToString(" ")

        /** `s` without its whitespace. */
        private fun bare(s: String): String = s.filterNot { it.isWhitespace() }
        /** Without spaces and frame bars: a question wrapped in Claude
         *  Code's box carries a bar on every line. */
        private fun flat(s: String): String = s.filterNot { it.isWhitespace() || it in "│┃║" }

        private val firstChoice = Regex("""^[\s│┃║]*(?:[❯›>]\s*)?1[.)]\s""")

        /** What a screen shows above its choices, without spaces and
         *  frames; from Codex's question on, which its transcript is above. */
        private fun aboveChoices(p: PendingPrompt, screen: String): String {
            val lines = screen.split("\n")
            val first = p.options.firstOrNull()?.label ?: return ""
            var at = lines.indexOfLast { firstChoice.containsMatchIn(it) }
            if (at < 0) at = lines.indexOfLast { trimFrame(it).trimStart('❯', '›', '>', ' ').startsWith(first) }
            if (at < 0) return ""
            val above = flat(lines.subList(0, at).joinToString("")).filterNot { it in "─━═╌╭╮╰╯" }
            return above.substring(maxOf(0, above.lastIndexOf("Wouldyouliketo")))
        }

        /** Whether two screens ask the same about the same command or
         *  change. Claude Code asks "Do you want to proceed?" of every
         *  command, with the same choices, so an answer from a notification
         *  also holds what stood above them against what stands there now.
         *  One screen may show less of it than the other. */
        fun sameAsk(seen: PendingPrompt, seenScreen: String, now: PendingPrompt, nowScreen: String): Boolean {
            if (!now.isSameQuestion(seen)) return false
            if (!seen.context?.command.isNullOrBlank() && !now.context?.command.isNullOrBlank()) return now.isSameSubject(seen)
            val a = aboveChoices(seen, seenScreen)
            val b = aboveChoices(now, nowScreen)
            val (short, long) = if (a.length <= b.length) a to b else b to a
            return short.isNotEmpty() && long.endsWith(short.takeLast(300))
        }

        private fun codePoints(s: String): List<String> = s.codePoints().toArray().map { String(Character.toChars(it)) }

        /** Whether a label read off the screen starts as the transcript's does. */
        private fun sameStart(word: String, seen: String): Boolean {
            val a = squeezed(word)
            val b = squeezed(seen)
            val n = minOf(12, a.length, b.length)
            return n > 0 && a.take(n) == b.take(n)
        }

        /** A row's text before a wide gap, past which the panel beside it starts. */
        private fun ownColumn(label: String): String {
            val gap = label.indexOf("   ")
            return if (gap < 0) label else label.substring(0, gap).trim()
        }

        /** The last numbered list (1, 2, …) on screen, and the line above it. */
        fun parse(screen: String): PendingPrompt? {
            // The choices are among the last 40 rows; what they are about may
            // reach the top of the screen (a long command), so the whole
            // screen is kept.
            var whole = blankHcNotes(screen.split("\n"))
            agyApproval(whole)?.let { return it }
            ompApproval(whole)?.let { return it }
            ompSwitchSheet(whole)?.let { return it }
            val off = maxOf(0, whole.size - 40)
            var raw = whole.subList(off, whole.size)
            // A panel beside the prompt (Claude Code's diff view) shares its rows:
            // keep only what is left of the divider.
            // Newer versions draw it by its background alone, with no edge.
            val divider = dividerColumn(raw) ?: panelColumn(raw)
            if (divider != null) {
                whole = whole.map { prefix(it, divider) }
                raw = whole.subList(off, whole.size)
            }
            val lines = raw.map { it.trim { c -> c in frameChars } }
            var best: Triple<Int, List<Option>, Submit?>? = null
            var bestEnd = -1
            var current = ArrayList<Option>()
            var submit: Submit? = null
            var start = 0
            var wrapAt = -1 // the row a choice ends on, while the next may go on with it
            for ((i, line) in lines.withIndex()) {
                if (i == wrapAt + 1 && current.isNotEmpty() && wraps(raw[i], line)) {
                    val last = current.removeAt(current.size - 1)
                    current.add(last.copy(label = join(last.label, line)))
                    wrapAt = i
                    if (current.size >= 2) {
                        best = Triple(start, current.toList(), submit)
                        bestEnd = i
                    }
                    continue
                }
                val cm = closing.matchEntire(line)
                if (cm != null && current.isNotEmpty() && current.any { it.checked != null }) {
                    submit = Submit(cm.groupValues[2], current.size, cm.groups[1] != null)
                    if (current.size >= 2) {
                        best = Triple(start, current.toList(), submit)
                        bestEnd = i
                    }
                    continue
                }
                val m = pattern.matchEntire(line) ?: continue
                val n = m.groupValues[2]
                if (n == "1") {
                    current = ArrayList()
                    submit = null
                    start = i
                } else if (n != (current.size + 1).toString()) {
                    current = ArrayList()
                    submit = null
                    continue
                }
                var label = m.groupValues[3]
                var checked: Boolean? = null
                val b = box.find(label)
                if (b != null) {
                    checked = b.groupValues[1] != " "
                    label = label.substring(b.range.last + 1)
                }
                current.add(Option(n, label, m.groups[1] != null, checked))
                wrapAt = i
                if (current.size >= 2) {
                    best = Triple(start, current.toList(), submit)
                    bestEnd = i
                }
            }
            val bst = best ?: return parseBare(raw) ?: grokHotkeyPrompt(whole)
            // A list without numbers under the numbered one is the question;
            // the numbered one is the reply above it (pi's /model under a summary).
            parseBareAt(raw)?.let { (bare, first) -> if (first > bestEnd) return bare }
            val question = lines.subList(0, bst.first).asReversed().firstOrNull { line ->
                line.isNotEmpty() && !line.all { it in "─━═╭╮╰╯" }
            }
            if (!isMenu(raw, lines, bst.first, bestEnd, bst.second, bst.third != null, question)) return parseBare(raw) ?: grokHotkeyPrompt(whole)
            var prompt = PendingPrompt(question, bst.second)
            val q = lines.subList(0, bst.first).indexOfLast { it == question }
            if (q >= 0) prompt = prompt.copy(context = context(whole, off + q))
            val t = lines.subList(0, bst.first).indexOfLast { tabRow(it) != null }
            if (t >= 0) {
                val tabs = tabRow(lines[t])!!
                // Up until the question's header says which ([aligned]): the
                // first not yet answered, Submit once they all are.
                prompt = prompt.copy(tabs = tabs, tab = tabs.indexOfFirst { !it.done }.takeIf { it >= 0 })
                // The row is the steps, not what the question is about.
                prompt.context?.let { c ->
                    val raw = c.raw ?: return@let
                    val rest = raw.split("\n").filter { tabRow(trimFrame(it)) == null }.joinToString("\n").trim()
                    val kept = c.copy(raw = rest.ifEmpty { null })
                    prompt = prompt.copy(
                        context = if (kept.raw == null && kept.title.isEmpty() && kept.detail.isEmpty() && kept.command == null) null else kept,
                    )
                }
                // The last step reviews the answers: its title is the question,
                // the answers what it is about.
                val r = (t + 1 until bst.first).firstOrNull { lines[it] == "Review your answers" }
                if (r != null) {
                    val answers = lines.subList(r + 1, bst.first).filter { it.isNotEmpty() }
                    prompt = prompt.copy(
                        question = "Review your answers",
                        context = if (answers.isEmpty()) null else Context(title = "", raw = answers.joinToString("\n")),
                        tab = tabs.size - 1,
                    )
                }
            }
            // The keys line under the choices; Esc dismisses it when they say so.
            val h = hintRow(raw)
            if (h >= 0) {
                val keys = trimFrame(raw[h])
                prompt = prompt.copy(cancel = esc.containsMatchIn(paren.replace(keys, "")))
                if (h > bst.first) {
                    // The keys line right under the choices, not the status
                    // row at the bottom (agy's "esc to cancel … Gemini 4 Neon · high").
                    val k = keysRow(raw, bestEnd, h)
                    val shown = if (k >= 0) trimFrame(raw[k]) else keys
                    prompt = prompt.copy(hints = shown, spaceToggles = spaceToggle.containsMatchIn(shown))
                }
            }
            val s = bst.third
            if (s != null) prompt = prompt.copy(submit = s.label to s.after)
            if (s?.selected == true) {
                prompt = prompt.copy(cursor = s.after)
            } else {
                val i = bst.second.indexOfFirst { it.selected }
                if (i >= 0) prompt = prompt.copy(cursor = prompt.row(i))
            }
            return prompt
        }

        /** Claude Code's row of steps over one of a few questions:
         *  "←  ☐ DB  ☒ Tests  ✔ Submit  →". */
        fun tabRow(line: String): List<Tab>? {
            if (!line.startsWith("←") || !line.endsWith("→")) return null
            val tabs = line.substring(1, line.length - 1).split(Regex("""\s{2,}""")).mapNotNull { part ->
                val t = part.trim()
                val mark = t.firstOrNull() ?: return@mapNotNull null
                if (mark !in "☐☒✔✓") return@mapNotNull null
                val label = t.drop(1).trim()
                if (label.isEmpty()) null else Tab(label, mark == '☒')
            }
            return if (tabs.size >= 2) tabs else null
        }

        private val grokHotkeyOpt = Regex("""^\s*(?:([❯›>])\s*)?([A-Za-z][^│┃║\r\n]{1,60}?)\s{4,}([a-z])\s*$""")
        private val grokConfirm = Regex("""\b(yes|no|allow|deny|proceed|quit|reject|cancel|approve|trust|accept|skip|always|once)\b""", RegexOption.IGNORE_CASE)

        /** Grok Build's right-aligned hotkey confirmation/permission prompt:
         *  `Yes, proceed    y` / `No, quit    n`. Mirrors desktop-native's `grokHotkeyPrompt`. */
        private fun grokHotkeyPrompt(whole: List<String>): PendingPrompt? {
            val off = maxOf(0, whole.size - 40)
            val raw = whole.subList(off, whole.size)
            val lines = raw.map { it.trim { c -> c in frameChars } }
            data class Row(val idx: Int, val label: String, val key: String, val selected: Boolean)
            var best = emptyList<Row>()
            val cur = ArrayList<Row>()
            val seen = HashSet<String>()
            fun flush() {
                if (cur.size >= 2 && cur.any { it.key == "y" } && cur.any { it.key == "n" }) {
                    best = cur.toList()
                }
                cur.clear()
                seen.clear()
            }
            var blanks = 0
            for ((i, line) in lines.withIndex()) {
                if (line.isEmpty()) {
                    if (cur.isNotEmpty()) {
                        blanks += 1
                        if (blanks > 1) flush()
                    }
                    continue
                }
                val m = grokHotkeyOpt.matchEntire(line)
                if (m != null) {
                    val key = m.groupValues[3]
                    if (seen.add(key)) {
                        blanks = 0
                        cur.add(Row(i, m.groupValues[2].trim(), key, m.groups[1] != null))
                        continue
                    }
                }
                if (cur.isNotEmpty()) flush()
                blanks = 0
            }
            flush()
            if (best.size < 2) return null
            val start = best.first().idx
            val end = best.last().idx
            if (inputBoxBelow(lines, end)) return null
            val above = ArrayList<String>()
            var k = start - 1
            while (k >= 0 && start - k <= 12) {
                val t = lines[k]
                if (t.isEmpty() || isRule(t) || t.all { it in "─━═╭╮╰╯" }) {
                    if (above.isNotEmpty()) break
                } else {
                    above.add(t)
                }
                k -= 1
            }
            if (above.isEmpty()) return null
            above.reverse()
            val qIdx = above.indexOfFirst { '?' in it }
            val confirmCount = best.count { grokConfirm.containsMatchIn(it.label) }
            if (qIdx < 0 && confirmCount < 2) return null
            val qi = if (qIdx >= 0) qIdx else 0
            val question = above[qi]
            val detail = above.filterIndexed { idx, _ -> idx != qi }
            val options = best.mapIndexed { idx, o ->
                Option((idx + 1).toString(), o.label, o.selected, keys = listOf(listOf(o.key)))
            }
            return PendingPrompt(
                question = question,
                options = options,
                context = if (detail.isNotEmpty()) Context(title = "", detail = detail) else null,
            )
        }

        private val questionHeader = Regex("""^Question \d+/\d+\b""")
        private val promptRow = Regex("""^[>❯›](\s.*)?$""")
        private val agyFooter = Regex("""^(\? for shortcuts|Press up to edit queued messages)\b""")

        /** Whether the numbered list on rows `start..end` is a menu waiting on
         *  a key, not a list the agent wrote. A list above the agent's own
         *  input box is the transcript's, whatever else it shows: a dialog
         *  takes the input box's place, and agy's answer that ended in
         *  "1. … 2. …" over its idle input box showed as a question to pick
         *  from (X: @Orz_C). Else it needs what only a menu has: a cursor on
         *  a row, boxes to tick or a Submit row, the keys it takes under it,
         *  a question header ("Question 1/1: …"), or nothing under it at all
         *  (it holds the bottom of the screen, where the input box was).
         *  Port of desktop-native's herdr.isMenu. */
        private fun isMenu(raw: List<String>, lines: List<String>, start: Int, end: Int, options: List<Option>, submit: Boolean, question: String?): Boolean {
            if (inputBoxBelow(lines, end)) return false
            if (submit || options.any { it.selected || it.checked != null }) return true
            val h = hintRow(raw)
            if (h > start && !underInputBox(raw, h)) return true
            if (question != null && questionHeader.containsMatchIn(question)) return true
            return lines.subList(end + 1, lines.size).all { it.isEmpty() || isRule(it) }
        }

        /** A box's top or bottom edge: a rule, or a rounded one. */
        private fun isBoxEdge(t: String): Boolean {
            if (isRule(t)) return true
            if (codePointLen(t) < 3) return false
            return t.first() in "╭╰" && t.last() in "╮╯" && allIn(t.substring(1, t.length - 1), "─━")
        }

        /** The agent's input box shows below row `end`: a prompt row (`>`,
         *  `❯`, `›`, empty or holding a placeholder or a draft) between two
         *  edges, the bottom one within ten rows. A message sent earlier sits
         *  under a rule too ("────\n> 帮我…"), but its text runs on with no
         *  rule closing it before the next turn's, so only a prompt row with
         *  no numbered option on it counts. Port of desktop-native's
         *  herdr.InputBoxBelow. */
        internal fun inputBoxBelow(lines: List<String>, end: Int): Boolean {
            val t = lines.map { trimFrame(it) }
            for (i in end + 1 until t.size) {
                if (!isBoxEdge(t[i])) continue
                var j = i + 1
                while (j < t.size && t[j].isEmpty()) j++
                if (j >= t.size || !promptRow.matches(t[j]) || pattern.matches(t[j])) continue
                var k = j + 1
                while (k < t.size && k - i <= 10) {
                    if (isBoxEdge(t[k])) return true
                    k++
                }
            }
            return false
        }

        /** The screen ends in the agent's input box, its footer under it
         *  ("esc to cancel" while agy works, "? for shortcuts" when it is
         *  idle): no dialog is up then, since one takes the input box's
         *  place. herdr calls idle agy blocked when its last answer ends in a
         *  numbered list (X: @Orz_C). Port of desktop-native's
         *  herdr.InputBoxShows. */
        fun inputBoxShows(screen: String): Boolean {
            val lines = blankHcNotes(screen.split("\n"))
            // agy's and omp's approval panels stand over their input boxes.
            if (agyApprovalRow(lines) >= 0 || ompApprovalRow(lines) >= 0) return false
            var h = hintRow(lines)
            if (h < 0) {
                val last = lines.indexOfLast { trimFrame(it).isNotEmpty() }
                if (last >= 0 && agyFooter.containsMatchIn(trimFrame(lines[last]))) h = last
            }
            return h >= 0 && underInputBox(lines, h)
        }

        private val bareCursor = Regex("""^(\s*)([❯›→▶]|>)\s+(\S.*)$""")
        /** The mark on the choice in use, between the cursor and its name. */
        private val bareMark = Regex("""^[✓✔]\s+""")
        /** A search box's row: its prompt alone, or what was typed after it. */
        private val bareSearch = Regex("""^[>❯›](\s.*)?$""")
        private val sentenceEnd = Regex("""[.?!:;。？！：；…)）]$""")
        private val esc = Regex("""(?i)\besc(ape)?\b""")

        /** A box's left edge dropped, the indent inside it kept. */
        private fun stripFrameLeft(s: String): String {
            val t = s.trimStart(' ')
            for (e in listOf("│", "┃", "║")) if (t.startsWith(e)) return t.removePrefix(e)
            return s
        }

        private fun codePointLen(s: String) = s.codePointCount(0, s.length)

        /** A choice drawn without numbers (desktop's parseBarePrompt): Claude
         *  Code's own dialogs ("Accessing workspace" for a new folder) and
         *  pi's select lists mark the row under the cursor (`❯ No, exit`) and
         *  say under the list which keys answer (`Enter to confirm · Esc to
         *  cancel`). */
        fun parseBare(raw: List<String>): PendingPrompt? = parseBareAt(raw)?.first

        private val agyKeys = Regex("^Keyboard:\\s")
        private val agyDialogTitle = Regex("^Antigravity CLI\\s{2,}\\S")

        /** The rows of a list without numbers are agy's choices each with a
         *  line under it that says what it does, dim and level with them (its
         *  "Quota limit reached" dialog). Under agy's keys row: an even count,
         *  the cursor on a first one, and every second row a sentence (four
         *  words or more) longer than the choice above it. As desktop-native's
         *  agyDetailPairs (internal/herdr/prompt_bare.go). */
        fun agyDetailPairs(labels: List<String>, cur: Int, hint: String): Boolean {
            val n = labels.size
            if (!agyKeys.containsMatchIn(hint) || n < 4 || n % 2 != 0 || cur < 0 || cur % 2 != 0) return false
            fun words(s: String) = s.split(whitespaceRe).count { it.isNotEmpty() }
            for (k in 0 until n step 2) {
                val a = words(labels[k]); val b = words(labels[k + 1])
                if (b < 4 || b <= a) return false
            }
            return true
        }

        /** [parseBare] and the row its list starts on.
         *
         *  pi's /model list marks the model in use with a ✓ between the
         *  cursor and the name, and wraps a row too long for the pane at the
         *  left edge:
         *
         *      → ✓ qoder/qmodel_38max (Qwen3.8-Max · Qoder) [magpie]
         *          auto/gemini-4-neon (Gemini 4 Neon · routing group) [magpie] ·
         *      default
         *        ✓ claude-fable-5 [anthropic]
         *
         *  The names line up past the mark, so a marked row counts as level
         *  with the rest, and a row at the edge right under one is the rest
         *  of it. Port of desktop-native's parseBareAt
         *  (internal/herdr/prompt_bare.go) and iOS's. */
        fun parseBareAt(raw: List<String>): Pair<PendingPrompt, Int>? {
            val h = hintRow(raw)
            // Keys under the agent's own input box are no dialog's: agy's
            // "esc to cancel" all through a turn, the message sent last
            // ("> 测试…") over the box like a cursor on a list (X: @Orz_C).
            if (h < 0 || underInputBox(raw, h) || inputBoxBelow(raw, h)) return null
            // The row the cursor is on, the nearest one above the hints.
            var cur = -1
            var col = 0
            var i = h - 1
            while (i >= 0 && h - i <= 24) {
                val line = stripFrameLeft(raw[i])
                val m = bareCursor.matchEntire(line)
                if (m != null) {
                    cur = i
                    var text = m.groupValues[3]
                    bareMark.find(text)?.let { text = text.substring(it.range.last + 1) }
                    col = codePointLen(line) - codePointLen(text)
                    break
                }
                i -= 1
            }
            if (cur < 0) return null
            fun lead(line: String) = line.takeWhile { it == ' ' || it == '\t' }.length
            fun blank(i: Int) = trimFrame(raw[i]).isEmpty()
            /** The choice on row i, and whether it is marked in use. */
            fun row(i: Int): Pair<String, Boolean>? {
                val line = stripFrameLeft(raw[i]).trimEnd { it == ' ' || it in "│┃║" }
                val text: String
                if (i == cur) {
                    text = bareCursor.matchEntire(line)?.groupValues?.get(3) ?: return null
                } else {
                    val n = lead(line)
                    text = line.trim()
                    if (text.isEmpty()) return null
                    val k = bareMark.find(text)
                    if (k != null && n + codePointLen(k.value) == col) return text.substring(k.range.last + 1).trim() to true
                    if (n != col) return null
                }
                val k = bareMark.find(text)
                if (k != null) return text.substring(k.range.last + 1).trim() to true
                return text.trim() to false
            }
            /** Row i is the rest of the row above it, wrapped to the pane's edge.
             *  Never absorb a box border or divider row (`├────┤`). */
            fun wrapped(i: Int): Boolean {
                if (col < 2 || i == 0 || blank(i) || blank(i - 1)) return false
                val t = trimFrame(raw[i])
                if (t.isEmpty() || allIn(t, "─━═╭╮╰╯├┤┌┐└┘┬┴┼╌┄┈╍▔▁")) return false
                if (ompApprovalTopTitle(t, ascii = false) != null) return false
                return lead(stripFrameLeft(raw[i])) == 0 && row(i) == null
            }
            // The rows level with the cursor's, blank lines between them allowed.
            var first = cur
            var last = cur
            i = cur - 1
            while (i >= 0) {
                if (!blank(i)) {
                    if (wrapped(i)) {
                        var j = i - 1
                        while (j > 0 && wrapped(j)) j -= 1
                        if (row(j) == null) break
                        i = j
                    } else if (row(i) == null) {
                        break
                    }
                    first = i
                }
                i -= 1
            }
            i = cur + 1
            while (i < h) {
                if (!blank(i)) {
                    if (row(i) == null && !wrapped(i)) break
                    last = i
                }
                i += 1
            }
            // A wrapped message above the agent's own input box is chat history,
            // never a menu whose hints sit below the input box.
            if (inputBoxBelow(raw, last)) return null
            class BareRow(val i: Int, var label: String, val marked: Boolean)
            val rows = ArrayList<BareRow>()
            for (r in first..last) {
                val got = row(r)
                if (got != null) rows.add(BareRow(r, got.first, got.second))
                else if (wrapped(r) && rows.isNotEmpty()) rows.last().label += " " + trimFrame(raw[r])
            }
            // agy's choices each with what it does under it: the second row
            // of a pair is the first's detail, never a choice of its own.
            val details = HashMap<Int, String>()
            val at = rows.indexOfFirst { it.i == cur }
            if (agyDetailPairs(rows.map { it.label }, at, trimFrame(raw[h]))) {
                val kept = rows.filterIndexed { k, _ -> k % 2 == 0 }
                for (k in 0 until rows.size step 2) details[rows[k].i] = rows[k + 1].label
                rows.clear()
                rows.addAll(kept)
            }
            val options = ArrayList<Option>()
            var cursor: Int? = null
            for (r in rows) {
                if (r.label.isEmpty()) continue
                if (r.i == cur) cursor = options.size
                options.add(Option((options.size + 1).toString(), if (r.marked) r.label + " ✓" else r.label, r.i == cur, detail = details[r.i]))
            }
            if (options.size < 2) return null
            // The question: the dialog's first sentence under its rule, else
            // the line just above the list; the lines between say what it is about.
            // A titled box top border (`╭─ Title ───╮`) ends the dialog and supplies its title.
            val above = ArrayList<String>()
            i = first - 1
            while (i >= 0 && first - i <= 14) {
                val t = trimFrame(raw[i])
                if (t.isNotEmpty() && allIn(t, "─━═╭╮╰╯├┤┌┐└┘▔▁")) break
                val title = ompApprovalTopTitle(t, ascii = false)
                if (title != null) {
                    if (title.isNotEmpty()) above.add(0, title)
                    break
                }
                above.add(0, t)
                i -= 1
            }
            while (above.firstOrNull() == "") above.removeAt(0)
            // agy's title row over a dialog of its own ("Antigravity CLI
            // quota limit reached") names the program; the question is under it.
            if (above.size > 1 && agyDialogTitle.containsMatchIn(above[0])) above.removeAt(0)
            while (above.firstOrNull() == "") above.removeAt(0)
            while (above.lastOrNull() == "") above.removeAt(above.size - 1)
            // A search box over the list (pi's /model: "> " and what was
            // typed) is no part of the question.
            if (above.isNotEmpty() && bareSearch.matches(above.last())) {
                above.removeAt(above.size - 1)
                while (above.lastOrNull() == "") above.removeAt(above.size - 1)
            }
            // A question too long for the pane goes on on the next row: rows
            // join up to one that ends a sentence.
            var question = above.firstOrNull()
            var k = if (above.isEmpty()) 0 else 1
            while (k < above.size && above[k].isNotEmpty() && question != null && !sentenceEnd.containsMatchIn(question)) {
                question = question + " " + above[k]
                k += 1
            }
            val detail = ArrayList<String>()
            var para = ""
            for (l in above.drop(k)) {
                if (l.isEmpty()) {
                    if (para.isNotEmpty()) detail.add(para)
                    para = ""
                } else {
                    para = if (para.isEmpty()) l else "$para $l"
                }
            }
            if (para.isNotEmpty()) detail.add(para)
            val prompt = PendingPrompt(
                question = question,
                options = options,
                cursor = cursor,
                context = detail.firstOrNull()?.let { Context(it, detail.drop(1)) },
                bare = true,
                cancel = esc.containsMatchIn(trimFrame(raw[h])),
            )
            return prompt to first
        }

        /** The screen ends in a choice waiting for a key, by the hints under
         *  it, and not in the agent's input box: agy says "esc to cancel"
         *  under its input box all through a turn. Port of desktop-native's
         *  herdr.ScreenDialog. */
        fun screenDialog(screen: String): Boolean {
            val lines = blankHcNotes(screen.split("\n"))
            if (agyApprovalRow(lines) >= 0 || ompApprovalRow(lines) >= 0 || ompSwitchSheet(lines) != null) return true
            val h = hintRow(lines)
            // Keys above the input box are the transcript's: a dialog takes its place.
            return h >= 0 && !underInputBox(lines, h) && !inputBoxBelow(lines, h)
        }

        /** The screen ends in a choice the banner can answer, one the agent
         *  doesn't report itself blocked on (pi's /model, Claude Code's own
         *  dialogs). */
        fun screenAsks(plain: String): Boolean = screenDialog(plain) && parse(plain) != null

        private fun isRule(t: String) = codePointLen(t) >= 3 && allIn(t, "─━═")

        /** Whether a row (`raw`, and `line` frame-trimmed) goes on with the
         *  choice above it. agy draws its choices two columns in and wraps a
         *  long one back to the first column, or puts it all under the number
         *  when it doesn't fit beside it (Chinese, X: @blankrezzz). A row level
         *  with the choices, an indented description (Claude Code's), a framed
         *  row, the keys under them or a rule is not the choice's. */
        private fun wraps(raw: String, line: String): Boolean {
            if (line.isEmpty() || raw.isEmpty() || raw[0] in frameChars || raw.trimEnd().lastOrNull()?.let { it in "│┃║" } == true) return false
            if (pattern.matches(line) || closing.matches(line) || allIn(line, "─━═╭╮╰╯")) return false
            return !hint.containsMatchIn(paren.replace(line, ""))
        }

        /** A choice's label with the row it wraps onto: a space between
         *  words, none between Chinese or Japanese characters. */
        private fun join(label: String, more: String): String {
            if (label.isEmpty()) return more
            val l = codePoints(label).last()
            val m = codePoints(more).firstOrNull() ?: return label
            return if (TerminalCells.width(l) == 2 && TerminalCells.width(m) == 2) label + more else "$label $more"
        }

        /** agy (Antigravity) asks for a subagent's call in a panel of its
         *  own, a "┃" bar over its input box, the box still up under it:
         *
         *      ┃ self needs approval for Bash
         *      ┃ ──────────────────────────────
         *      ┃ ● Bash(touch s5.txt)
         *      ┃ ctrl+k approve · alt+j manage
         *      ──────────────────────────────────
         *      >
         *
         *  No numbers, no cursor: ctrl+k approves, and a No goes through the
         *  subagent's page (alt+j), whose own question is "1. Yes, approve /
         *  2. No, deny". The input box under it read as no question up, so
         *  the chat showed the turn finished, and the next message met
         *  herdr-core's "is blocked (permission)" (X: @_Orion0o). Port of
         *  desktop-native's herdr.agyApproval.
         *
         *  The answers, each the keys it takes, a pause between the groups:
         *  the subagent's page has to open before its question takes a number. */
        val agyApprovalOptions: List<Option> = listOf(
            Option("1", "Yes, approve", selected = false, keys = listOf(listOf("ctrl+k"))),
            Option("2", "No, deny", selected = false, keys = listOf(listOf("alt+j"), listOf("2"), listOf("esc"))),
        )
        private val agyApprovalKeys = Regex("""^ctrl\+k approve\b.*\balt\+j manage\b""")
        private val agyApprovalCall = Regex("""^[●•]\s*([\w.:-]+)\((.*)\)$""", RegexOption.DOT_MATCHES_ALL)

        private fun agyBar(line: String) = line.trimStart(' ').startsWith("┃")

        /** The keys row of agy's approval panel when one stands right over
         *  the input box, -1 otherwise. */
        fun agyApprovalRow(lines: List<String>): Int {
            var i = lines.size - 1
            while (i >= 0 && i >= lines.size - 40) {
                if (agyBar(lines[i]) && agyApprovalKeys.containsMatchIn(trimFrame(lines[i]))) {
                    for (j in i + 1 until lines.size) {
                        val t = trimFrame(lines[j])
                        if (t.isEmpty()) continue
                        return if (isRule(t)) i else -1
                    }
                    return -1
                }
                i--
            }
            return -1
        }

        /** The question in agy's approval panel, null without one. */
        fun agyApproval(lines: List<String>): PendingPrompt? {
            val k = agyApprovalRow(lines)
            if (k < 0) return null
            var top = k
            while (top > 0 && agyBar(lines[top - 1])) top--
            var question: String? = null
            val body = mutableListOf<String>()
            for (i in top until k) {
                val t = trimFrame(lines[i])
                if (isRule(t)) continue
                if (question != null) body.add(t) else if (t.isNotEmpty()) question = t
            }
            while (body.firstOrNull() == "") body.removeAt(0)
            while (body.lastOrNull() == "") body.removeAt(body.size - 1)
            val context = if (body.isEmpty()) null else {
                val m = agyApprovalCall.find(body.joinToString("\n"))
                if (m != null) Context(m.groupValues[1], command = m.groupValues[2]) else Context("", detail = body.toList())
            }
            return PendingPrompt(question ?: "Approve this action?", agyApprovalOptions, context = context)
        }

        private val ompApprovalTopUni = Regex("""^[╭┌]─\s*(.*?)\s*─+[╮┐]$""")
        private val ompApprovalTopAscii = Regex("""^\+-\s*(.*?)\s*-+\+$""")
        private val ompApprovalHints = Regex("""(?i)(?:\bchoose\b.*\bselect\b|\bdeny and send\b|\bapprove\b.*\bdeny\b|\bapprove\s*·)""")
        private val ompApprovalSelect = Regex("""(?i)\b(?:choose|select|deny and send)\b""")
        private val ompApprovalDrafting = Regex("""(?i)\bdeny and send\b""")
        private val ompApprovalCursor = Regex("""^([❯›→▶➤>]|\uf054)\s+(\S.*)$""")
        private val ompApprovalRemember = Regex("""^(?:(☐|\[ \]|\uf096)|(☑|▣|\[[xX]\]|\uf14a))\s+(Rem\S*.*)$""")
        private val ompApprovalApprove = Regex("""^(?:Always\s+)?Approve(?:\b|…|\.\.\.|$)""")
        private val ompApprovalDeny = Regex("""^Deny(?:\b|…|\.\.\.|$)""")

        private enum class OmpChoiceKind { Approve, Remember, Deny }
        private data class OmpChoiceRow(val kind: OmpChoiceKind, val label: String, val selected: Boolean, val checked: Boolean? = null)

        private fun isOmpApprovalBottom(t: String): Pair<Boolean, Boolean> {
            if (codePointLen(t) < 6) return false to false
            if (t.startsWith("╰") && t.endsWith("╯")) return false to allIn(t.substring(1, t.length - 1), "─")
            if (t.startsWith("└") && t.endsWith("┘")) return false to allIn(t.substring(1, t.length - 1), "─")
            if (t.startsWith("+") && t.endsWith("+")) return true to allIn(t.substring(1, t.length - 1), "-")
            return false to false
        }

        private fun isOmpApprovalRule(t: String, ascii: Boolean): Boolean {
            if (codePointLen(t) < 6) return false
            if (ascii) return t.startsWith("+") && t.endsWith("+") && allIn(t.substring(1, t.length - 1), "-")
            return t.startsWith("├") && t.endsWith("┤") && allIn(t.substring(1, t.length - 1), "─")
        }

        private fun ompApprovalInner(line: String, ascii: Boolean): String? {
            val t = line.trim()
            val v = if (ascii) '|' else '│'
            if (t.length < 2 || t.first() != v || t.last() != v) return null
            var s = t.substring(1, t.length - 1)
            if (s.startsWith(' ')) s = s.substring(1)
            if (s.endsWith(' ')) s = s.substring(0, s.length - 1)
            return s
        }

        internal fun ompApprovalTopTitle(line: String, ascii: Boolean): String? {
            val t = line.trim()
            if (codePointLen(t) < 6) return null
            if (ascii) {
                val m = ompApprovalTopAscii.matchEntire(t) ?: return null
                return m.groupValues[1].trim()
            }
            if (!((t.startsWith("╭") && t.endsWith("╮")) || (t.startsWith("┌") && t.endsWith("┐")))) return null
            val m = ompApprovalTopUni.matchEntire(t) ?: return null
            return m.groupValues[1].trim()
        }

        private fun parseOmpApprovalChoice(inner: String): OmpChoiceRow? {
            val s = inner.trimEnd { it == ' ' || it == '\t' }
            val selected: Boolean
            val rest: String
            val cm = ompApprovalCursor.matchEntire(s)
            if (cm != null) {
                selected = true
                rest = cm.groupValues[2].trim()
            } else if (s.startsWith("  ") && s.length > 2 && s[2] != ' ' && s[2] != '\t') {
                selected = false
                rest = s.substring(2).trim()
            } else {
                return null
            }
            if (ompApprovalDeny.containsMatchIn(rest)) return OmpChoiceRow(OmpChoiceKind.Deny, rest, selected)
            if (ompApprovalApprove.containsMatchIn(rest)) return OmpChoiceRow(OmpChoiceKind.Approve, rest, selected)
            val rm = ompApprovalRemember.matchEntire(rest)
            if (rm != null) return OmpChoiceRow(OmpChoiceKind.Remember, rm.groupValues[3].trim(), selected, rm.groups[2] != null)
            return null
        }

        private fun extractOmpApprovalChoices(rawInner: List<String>): List<OmpChoiceRow>? {
            var k = rawInner.size - 1
            if (k < 1) return null
            val deny = parseOmpApprovalChoice(rawInner[k]) ?: return null
            if (deny.kind != OmpChoiceKind.Deny) return null
            val rev = mutableListOf(deny)
            k--
            val c = parseOmpApprovalChoice(rawInner[k]) ?: return null
            if (c.kind != OmpChoiceKind.Approve) return null
            var once = c
            if (c.label != "Approve" && c.label != "Approve Once") {
                rev.add(c)
                k--
                if (k < 0) return null
                val prev = parseOmpApprovalChoice(rawInner[k]) ?: return null
                if (prev.kind != OmpChoiceKind.Approve || (prev.label != "Approve" && prev.label != "Approve Once")) return null
                once = prev
            }
            rev.add(once)
            k--
            if (once.label == "Approve Once") {
                while (k >= 0) {
                    val g = parseOmpApprovalChoice(rawInner[k]) ?: break
                    if (g.kind == OmpChoiceKind.Remember) {
                        rev.add(g)
                        break
                    }
                    if (g.kind == OmpChoiceKind.Approve) {
                        rev.add(g)
                        k--
                        continue
                    }
                    break
                }
            }
            val choices = rev.asReversed()
            return if (choices.size >= 2) choices else null
        }

        private fun ompApprovalContext(details: List<String>): Context {
            var cmd: String? = null
            var cmdCount = 0
            val detail = mutableListOf<String>()
            val notes = mutableListOf<String>()
            var canExtract = true
            for (d in details) {
                when {
                    d.startsWith("Command: ") && d.removePrefix("Command: ").trim().isNotEmpty() -> {
                        cmd = d.removePrefix("Command: ").trim()
                        cmdCount++
                    }
                    d.startsWith("Reason: ") && d.removePrefix("Reason: ").trim().isNotEmpty() -> {
                        notes.add(d.removePrefix("Reason: ").trim())
                    }
                    d.startsWith("Origin: ") -> detail.add(d)
                    else -> {
                        canExtract = false
                        break
                    }
                }
            }
            if (canExtract && cmdCount == 1 && cmd != null) {
                return Context("", detail = detail.toList(), command = cmd, notes = notes.toList())
            }
            return Context("", raw = details.joinToString("\n"))
        }

        /** omp (oh-my-pi) draws tool-approval prompts in a framed box docked
         *  above its composer. Port of desktop-native's `ompApproval`. */
        fun ompApprovalRow(lines: List<String>): Int = parseOmpApproval(lines)?.second ?: -1

        fun ompApproval(lines: List<String>): PendingPrompt? = parseOmpApproval(lines)?.first

        private fun parseOmpApproval(lines: List<String>): Pair<PendingPrompt, Int>? {
            var nonBlank = 0
            for (bottom in lines.size - 1 downTo 0) {
                if (nonBlank >= 16) break
                val t = lines[bottom].trim()
                if (t.isEmpty()) continue
                nonBlank++
                val (ascii, ok) = isOmpApprovalBottom(t)
                if (!ok || bottom < 5) continue
                val hintIdx = bottom - 1
                val hintInner = ompApprovalInner(lines[hintIdx], ascii) ?: continue
                val hints = hintInner.trim()
                if (!ompApprovalHints.containsMatchIn(hints)) continue
                val ruleIdx = bottom - 2
                if (!isOmpApprovalRule(lines[ruleIdx].trim(), ascii)) continue
                var top = -1
                var title = ""
                var i = ruleIdx - 1
                while (i >= 0 && ruleIdx - i <= 32) {
                    val tt = ompApprovalTopTitle(lines[i], ascii)
                    if (tt != null) {
                        top = i
                        title = tt
                        break
                    }
                    if (ompApprovalInner(lines[i], ascii) == null) break
                    i--
                }
                if (top < 0 || ruleIdx - top - 1 < 2) continue
                val rawInner = ArrayList<String>(ruleIdx - top - 1)
                var valid = true
                for (r in top + 1 until ruleIdx) {
                    val inner = ompApprovalInner(lines[r], ascii)
                    if (inner == null) { valid = false; break }
                    rawInner.add(inner)
                }
                if (!valid) continue
                val choices = extractOmpApprovalChoices(rawInner) ?: continue
                var cursor = -1
                var cursorCount = 0
                for ((idx, c) in choices.withIndex()) {
                    if (c.selected) {
                        cursor = idx
                        cursorCount++
                    }
                }
                if (cursorCount != 1) continue

                val choiceStart = rawInner.size - choices.size
                var detailRaw: List<String> = rawInner.subList(0, choiceStart)
                if (detailRaw.size == 8 &&
                    detailRaw.all { it.endsWith("█") || it.endsWith("│") } &&
                    detailRaw.any { it.endsWith("█") }
                ) {
                    detailRaw = detailRaw.map { it.dropLast(1) }
                }
                val details = detailRaw.map { it.trimEnd { c -> c == ' ' || c == '\t' } }.toMutableList()
                while (details.firstOrNull()?.isBlank() == true) details.removeAt(0)
                while (details.lastOrNull()?.isBlank() == true) details.removeAt(details.size - 1)

                val strict = !ompApprovalSelect.containsMatchIn(hints)
                val draftingDeny = !strict && ompApprovalDrafting.containsMatchIn(hints) && choices[cursor].kind == OmpChoiceKind.Deny
                val options: List<Option>
                val finalCursor: Int?
                if (strict || draftingDeny) {
                    val onceLabel = choices.firstOrNull { it.label == "Approve" || it.label == "Approve Once" }?.label ?: "Approve"
                    val denyLabel = choices.last().label
                    val denyKey = if (draftingDeny) "enter" else "esc"
                    options = listOf(
                        Option("1", onceLabel, selected = false, keys = listOf(listOf("ctrl+q"))),
                        Option("2", denyLabel, selected = false, keys = listOf(listOf(denyKey))),
                    )
                    finalCursor = null
                } else {
                    options = choices.mapIndexed { idx, c -> Option((idx + 1).toString(), c.label, c.selected, c.checked) }
                    finalCursor = cursor
                }
                val prompt = PendingPrompt(
                    question = title.ifEmpty { "Approve this action?" },
                    options = options,
                    context = if (details.isEmpty()) null else ompApprovalContext(details),
                    cursor = finalCursor,
                    bare = true,
                    cancel = true,
                    hints = hints,
                )
                return prompt to hintIdx
            }
            return null
        }

        /** omp's /switch (and alt+p) opens a framed sheet at the bottom of
         *  the pane, its own list in place of the input box:
         *
         *      ╭─ Switch Model ───────────────────────────────────╮
         *      │  Session-only switch — role models stay unchanged │
         *      │  🔍 >                                            │
         *      │                                                  │
         *      │ ❯ anthropic/claude-haiku-5-5  🧠 37  100k ◫  $0.1/0.5█ │
         *      │   ────────────────────────────────────────────  │ │
         *      │   anthropic/claude-opus-5-5 ●  🧠 59  1m ◫  $4/20│ │
         *      │                                                  │
         *      │   Claude Haiku 5.5 · 100k ctx · 128k out · …     │
         *      │ ↑/↓ models · ⏎ use for this session · ⇥ provider │
         *      ╰──────────────────────────────────────────────────╯
         *
         *  Its keys aren't the ones a dialog's hints are read by, its stats
         *  read as a field's value and the rule as a row, so the chat showed
         *  no list for it (X: @Orz_C). The rule is no row to omp's cursor
         *  either: ↑/↓ skip it. Port of desktop-native's herdr.ompSwitchSheet. */
        fun ompSwitchSheet(lines: List<String>): PendingPrompt? {
            var bottom = lines.size - 1
            while (bottom >= 0 && lines[bottom].isBlank()) bottom--
            if (bottom < 4) return null
            val edge = lines[bottom].trim()
            if (!edge.startsWith("╰─") || !edge.endsWith("╯")) return null
            // The keys row over the bottom edge: "↑/↓ models · ⏎ use …".
            if (!trimFrame(lines[bottom - 1]).startsWith("↑/↓ ")) return null
            val top = (bottom - 1 downTo maxOf(0, bottom - 40)).firstOrNull { lines[it].trim().startsWith("╭") } ?: return null
            val title = ompSheetTitle.matchEntire(lines[top])?.groupValues?.get(1) ?: return null
            val search = (top + 1 until minOf(bottom - 1, top + 4)).firstOrNull {
                ompSheetSearch.containsMatchIn(trimFrame(lines[it]))
            } ?: return null
            // One blank row between the search and the list.
            var first = search + 1
            if (first < bottom - 1 && ompSheetRow(lines[first]).isEmpty()) first++
            val options = mutableListOf<Option>()
            var cursor: Int? = null
            for (i in first until bottom - 1) {
                var t = ompSheetRow(lines[i])
                if (t.isEmpty()) break
                if (isRule(t)) continue
                val c = ompSheetCursor.matchEntire(t)
                if (c != null) t = c.groupValues[1]
                val label = ompSheetName(t)
                if (label.isEmpty()) continue
                if (c != null) cursor = options.size
                options.add(Option((options.size + 1).toString(), label, selected = c != null))
            }
            // "No models match" is no list: a list has a row under the cursor.
            if (cursor == null) return null
            return PendingPrompt(title, options, cursor = cursor, bare = true, cancel = true)
        }

        private val ompSheetTitle = Regex("""^\s*╭─\s*(\S.*?)\s*─+╮\s*$""")
        private val ompSheetSearch = Regex("""^(\S{1,4}\s+)?>(\s|$)""")
        private val ompSheetCursor = Regex("""^[❯›→▶>]\s+(\S.*)$""")
        private val ompSheetGap = Regex("""\s{2,}""")

        /** A row of the sheet without its frame and the scroll bar at its right edge. */
        private fun ompSheetRow(line: String) = trimFrame(line).trimEnd { it == '█' || it == '│' || it == ' ' || it == '\t' }

        /** A list row's model, without the stats right of it; the model in
         *  use (its ●) gets the ✓ pi's list has. */
        private fun ompSheetName(row: String): String {
            val gap = ompSheetGap.find(row)
            val dots = row.indexOf("… ")
            var t = when {
                gap != null -> row.substring(0, gap.range.first)
                dots >= 0 -> row.substring(0, dots + 1)
                else -> row
            }.trim()
            if (t.endsWith(" ●")) t = t.removeSuffix(" ●").trim() + " ✓"
            return t
        }

        private val hcOpen = Regex("""<hc(\s[^>]*)?>""")

        /** A HERDR Core note typed into a lead agent (`<hc>t7 build exited.
         *  Last lines: …</hc>`, `<hc from="t6k">…</hc>`) quotes another
         *  agent's screen: its numbered choices and "Esc to cancel" are not
         *  a dialog here, so its rows are blanked before reading (X: @Orz_C).
         *  A note cut off by the input box ends at the box's rule. Port of
         *  desktop-native's herdr.blankHcNotes. */
        internal fun blankHcNotes(lines: List<String>): List<String> {
            var out: MutableList<String>? = null
            var inside = false
            for ((i, l) in lines.withIndex()) {
                var blank = false
                if (inside) {
                    if (isRule(trimFrame(l))) {
                        inside = false
                    } else {
                        blank = true
                        inside = !l.contains("</hc>")
                    }
                } else {
                    val m = hcOpen.find(l)
                    if (m != null) {
                        blank = true
                        inside = !l.substring(m.range.last + 1).contains("</hc>")
                    }
                }
                if (blank) {
                    if (out == null) out = lines.toMutableList()
                    out[i] = ""
                }
            }
            return out ?: lines
        }

        /** The hint row `h` is the footer of the agent's input box: a prompt
         *  (> or ❯) between two rules right above it, or on the box's bottom
         *  edge itself ("──── esc to cancel"). */
        private fun underInputBox(lines: List<String>, h: Int): Boolean {
            var bottom = -1
            if (trimFrame(lines[h]).startsWith("───")) {
                bottom = h
            } else {
                var seen = 0
                var i = h - 1
                while (i >= 0 && seen < 3) {
                    val t = trimFrame(lines[i])
                    if (t.isNotEmpty()) {
                        seen += 1
                        if (isRule(t)) {
                            bottom = i
                            break
                        }
                    }
                    i -= 1
                }
            }
            // agy draws its background tasks, subagents, and swarm status in a
            // panel of their own between the input box and the footer ("● [22:47:17]
            // sleep 40 running", "● Agent(...)", "● Swarm(...)", "↓ 1 more"):
            // the box is the next one up.
            var panels = 0
            while (bottom >= 0 && panels < 3) {
                panels += 1
                var top = -1
                var i = bottom - 1
                while (i >= 0 && bottom - i <= 16) {
                    if (isRule(trimFrame(lines[i]))) {
                        top = i
                        break
                    }
                    i -= 1
                }
                if (top < 0) return false
                var tasks = false
                for (j in top + 1 until bottom) {
                    val t = trimFrame(lines[j])
                    if (t.isEmpty()) continue
                    if (agyTask.containsMatchIn(t)) {
                        tasks = true
                        continue
                    }
                    if (tasks) return false
                    return t.startsWith(">") || t.startsWith("❯") || t.startsWith("›")
                }
                if (!tasks) return false
                bottom = top
            }
            return false
        }

        /** A row of agy's panel under its input box: background tasks, subagents, swarm status, or overflow ("↓ 1 more"). */
        private val agyTask = Regex("""^(?:[●○◉◌•](?:\s|\[\d{1,2}:\d{2}(:\d{2})?\]\s)|[↑↓]\s+\d+\s+more\b)""")

        /** What the question at row `q` is about, from the rows above it, read
         *  by their shape rather than their count: up to the rule that opens
         *  the panel (─ or ╭), or to the top of the screen when the panel is
         *  taller than it ([Context.clipped]). In it, blocks part at blank and
         *  dashed (╌) rows, and a block's rows are either quoted (│) or not:
         *
         *      ──────────────────────────────
         *       Bash command · from the fork agent       title, then detail rows
         *       Clone plugins repo and fetch PR heads
         *      ╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌
         *       │ cd ~/x && git clone -q https://github.com/a/plugins
         *       │ plugins-rr && git log --oneline -1     the command: the first quoted block
         *      ╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌
         *       │ Dangerous rm operation not ruled out   notes: whatever follows it
         *
         *       Do you want to proceed?
         *
         *  or the older box, with the command indented under the title. When
         *  none of this fits, [Context.raw] keeps the rows as the screen shows
         *  them. Port of desktop-native/internal/herdr/prompt_context.go. */
        fun context(raw: List<String>, q: Int): Context? {
            val rule = "─━═╭╮"
            var i = q - 1
            while (i >= 0) {
                val t = raw[i].trim()
                if (t.isNotEmpty() && allIn(t, rule)) break
                i -= 1
            }
            val clipped = i < 0
            val region = raw.subList(i + 1, q)
            var boxed = !clipped && raw[i].trim().startsWith("╭")
            if (clipped) {
                // A box whose top is off the screen: its rows end in │ too.
                boxed = region.isNotEmpty()
                var seen = false
                for (l in region) {
                    val t = l.trim()
                    if (t.isEmpty()) continue
                    seen = true
                    if (!t.startsWith("│") || !t.endsWith("│") || t.codePointCount(0, t.length) < 2) {
                        boxed = false
                        break
                    }
                }
                boxed = boxed && seen
            }
            // Where the panel's rows wrap: a column short of its rules' width
            // (or, with none, the screen's).
            var width = 0
            for (l in raw.subList(maxOf(i, 0), q)) {
                val t = l.trim()
                if (t.isNotEmpty() && allIn(t, "─━═╭╮╌┄┈╍")) width = maxOf(width, cellsOf(l.trimEnd(' ')))
            }
            if (width == 0) width = raw.maxOfOrNull { cellsOf(it.trimEnd(' ')) } ?: 0
            width -= 1

            /** A row's words, frame and quote bar gone, and where they end on
             *  screen, in cells. */
            class Row(val text: String, val cells: Int)
            class Block(val quoted: Boolean, val indented: Boolean, val rows: MutableList<Row>)
            val blocks = ArrayList<Block>()
            var open = false
            for (r in region) {
                var line = r.trimEnd(' ')
                var edge = width
                var indented = line.startsWith("   ")
                if (boxed) {
                    val lead = line.length - line.trimStart(' ').length
                    line = line.substring(lead).removePrefix("│")
                    if (line.endsWith("│")) {
                        line = line.removeSuffix("│")
                        edge = width - 2
                    }
                    indented = line.startsWith("   ")
                    line = " ".repeat(lead + 1) + line.trimEnd(' ')
                }
                val t = line.trim()
                if (t.isEmpty() || allIn(t, "╌┄┈╍")) {
                    open = false
                    continue
                }
                val quoted = t.startsWith("│")
                // The bar and the one space after it; the rest is the text's
                // own indent (a heredoc's, a script's).
                val text = if (quoted) t.removePrefix("│").removePrefix(" ") else t
                val row = Row(text, cellsOf(line) + (width - edge))
                val last = blocks.lastOrNull()
                if (open && last != null && last.quoted == quoted) {
                    last.rows.add(row)
                } else {
                    blocks.add(Block(quoted, indented, mutableListOf(row)))
                    open = true
                }
            }
            // Rows the terminal wrapped go back together, and the line breaks
            // the text has stay: a row ends where the text did when the next
            // row's first word would have fit after it. A word too long for a
            // row is cut at the edge (a path, a run of CJK): it goes back
            // together without a space.
            fun unwrap(rows: List<Row>): MutableList<String> {
                val out = ArrayList<String>()
                for ((k, r) in rows.withIndex()) {
                    if (k > 0) {
                        val prev = rows[k - 1]
                        if (prev.cells + 1 + firstWordCells(r.text) > width) {
                            val full = prev.cells + cellsOf(graphemes(r.text).firstOrNull() ?: "") > width
                            val sep = if (full && lastWordCells(prev.text) + firstWordCells(r.text) > width - 4) "" else " "
                            out[out.size - 1] = out.last() + sep + r.text
                            continue
                        }
                    }
                    out.add(r.text)
                }
                return out
            }
            fun lines(b: Block) = unwrap(b.rows).joinToString("\n")
            fun prose(b: Block) = b.rows.joinToString(" ") { it.text.trim() }
            fun rawText(): Context? {
                val text = screenText(region)
                if (text.isEmpty()) return null
                return Context("", clipped = clipped, raw = text)
            }
            if (blocks.isEmpty()) return null
            var title = ""
            val detail = ArrayList<String>()
            val notes = ArrayList<String>()
            var rest: List<Block> = blocks
            if (!clipped || !blocks[0].quoted && !(boxed && blocks[0].indented)) {
                if (blocks[0].quoted) return rawText()
                val head = unwrap(blocks[0].rows)
                if (clipped) {
                    // The top of the screen is part of something taller: no title.
                    detail += head
                } else {
                    title = head[0]
                    detail += head.drop(1)
                }
                rest = blocks.drop(1)
            }
            val c = rest.indexOfFirst { it.quoted }
            val command: String
            if (c >= 0) {
                command = lines(rest[c])
                for (b in rest.subList(0, c)) detail.add(prose(b))
                for (b in rest.subList(c + 1, rest.size)) notes.add(prose(b))
            } else if (boxed && rest.firstOrNull()?.indented == true) {
                // The box: the command, then what it does.
                val first = rest.first()
                if (clipped) {
                    // The box's top is gone, and with it where the command began.
                    command = lines(first)
                } else {
                    command = first.rows[0].text
                    for (r in first.rows.drop(1)) detail.add(r.text)
                }
                for (b in rest.drop(1)) notes.add(prose(b))
            } else {
                return rawText()
            }
            return Context(title, detail, command, notes, clipped = clipped)
        }

        private fun allIn(s: String, set: String) = s.all { it in set }

        private fun cellsOf(s: String) = graphemes(s).sumOf { TerminalCells.width(it) }

        /** How wide `s`'s first word is, up to a space: the unit the
         *  terminal's word wrap moves to the next row (a run of CJK is one too). */
        private fun firstWordCells(s: String): Int {
            var n = 0
            for (g in graphemes(s)) {
                if (g.isBlank()) break
                n += TerminalCells.width(g)
            }
            return n
        }

        /** How wide `s`'s last word is. */
        private fun lastWordCells(s: String): Int {
            var n = 0
            for (g in graphemes(s).asReversed()) {
                if (g.isBlank()) break
                n += TerminalCells.width(g)
            }
            return n
        }

        /** Rows as the screen shows them, less the indent they share and the
         *  blank rows around them. */
        private fun screenText(rows: List<String>): String {
            var lo = 0
            var hi = rows.size
            while (lo < hi && rows[lo].isBlank()) lo += 1
            while (hi > lo && rows[hi - 1].isBlank()) hi -= 1
            if (lo == hi) return ""
            val body = rows.subList(lo, hi)
            val indent = body.filter { it.isNotBlank() }.minOf { it.length - it.trimStart(' ').length }
            return body.joinToString("\n") { r ->
                val l = r.trimEnd(' ')
                if (l.length >= indent) l.substring(indent) else ""
            }
        }

        private fun trimFrame(s: String) = s.trim { it == '│' || it == '┃' || it == '║' || it.isWhitespace() }

        /** The key hints under a dialog, in Claude Code's words and pi's. */
        private val hint = Regex("""(?i)(\b(enter|return)\b|⏎|↵)\s*(to\s+)?(select|confirm|continue|submit|choose|toggle)\b|\besc(ape)?\b\s*(to\s+)?(cancel|go back|back|close|dismiss|exit|skip)\b""")
        /** A hint in brackets belongs to a status line, not to a dialog's
         *  keys: "⠋ Thinking... (Enter/Esc to cancel)". */
        private val paren = Regex("""\([^()]*\)""")

        private val spaceToggle = Regex("""(?i)\bspace\s+(to\s+)?toggle\b""")

        /** The first keys line between the choices (ending on row `start`) and row `end`, or -1. */
        private fun keysRow(lines: List<String>, start: Int, end: Int): Int {
            var i = start + 1
            while (i < end && i < lines.size) {
                val t = trimFrame(lines[i])
                if (t.isNotEmpty() && hint.containsMatchIn(paren.replace(t, ""))) return i
                i += 1
            }
            return -1
        }

        /** The row of the key hints under the last rows on screen, or -1. */
        private fun hintRow(lines: List<String>): Int {
            var seen = 0
            var i = lines.size - 1
            while (i >= 0 && seen < 6) {
                val t = trimFrame(lines[i])
                if (t.isNotEmpty()) {
                    seen += 1
                    if (hint.containsMatchIn(paren.replace(t, ""))) return i
                }
                i -= 1
            }
            return -1
        }

        /** The display column of a vertical divider that most rows cross with
         *  content on both its left and right (such as a side panel's edge),
         *  never a box's right border or internal scroll bar. */
        fun dividerColumn(lines: List<String>): Int? {
            val hits = HashMap<Int, Int>()
            val texted = HashMap<Int, Int>()
            val righted = HashMap<Int, Int>()
            var rows = 0
            val pending = ArrayList<Int>(4)
            for (line in lines) {
                if (!line.any { !it.isWhitespace() }) continue
                rows += 1
                var col = 0
                var text = false
                pending.clear()
                for (ch in graphemes(line)) {
                    if (ch in bars) {
                        if (col > 0) {
                            hits[col] = (hits[col] ?: 0) + 1
                            pending.add(col)
                        }
                        if (text) texted[col] = (texted[col] ?: 0) + 1
                    } else if (!ch.isBlank()) {
                        text = true
                        for (pc in pending) righted[pc] = (righted[pc] ?: 0) + 1
                        pending.clear()
                    }
                    col += TerminalCells.width(ch)
                }
            }
            val top = hits.entries
                .filter { (texted[it.key] ?: 0) >= 2 && (righted[it.key] ?: 0) >= 2 }
                .maxWithOrNull(compareBy<Map.Entry<Int, Int>> { it.value }.thenByDescending { it.key })
                ?: return null
            if (rows < 4 || top.value * 2 < rows) return null
            return top.key
        }

        /** Where a panel beside the main column starts when it is drawn by
         *  its background alone, with no edge for [dividerColumn]: Claude
         *  Code's /diff panel. Its rows start their text at one column, past
         *  a gap, down most of the screen; prose and the main column's own
         *  rows don't line up there. */
        fun panelColumn(lines: List<String>): Int? {
            val hits = HashMap<Int, Int>()
            var rows = 0
            for (line in lines) {
                if (!line.any { !it.isWhitespace() }) continue
                rows += 1
                var col = 0
                var gap = 0
                for (ch in graphemes(line)) {
                    if (ch.isBlank()) {
                        gap += 1
                    } else {
                        // A word after one space in a line of prose doesn't
                        // count; two spaces, or a row blank up to it, do.
                        if (col >= PANEL_MIN_COLUMN && (gap >= 2 || gap == col)) hits[col] = (hits[col] ?: 0) + 1
                        gap = 0
                    }
                    col += TerminalCells.width(ch)
                }
            }
            val top = hits.entries.maxWithOrNull(compareBy<Map.Entry<Int, Int>> { it.value }.thenByDescending { it.key }) ?: return null
            val second = hits.entries.filter { kotlin.math.abs(it.key - top.key) > 1 }.maxOfOrNull { it.value } ?: 0
            if (top.value < 6 || top.value * 4 < rows || top.value < second * 2) return null
            return top.key
        }

        /** A panel beside the main column starts past this. */
        private const val PANEL_MIN_COLUMN = 40

        /** The part of `line` drawn left of display column `columns`. */
        fun prefix(line: String, columns: Int): String {
            var col = 0
            val out = StringBuilder()
            for (ch in graphemes(line)) {
                col += TerminalCells.width(ch)
                if (col > columns) break
                out.append(ch)
            }
            return out.toString()
        }
    }
}

/** How many cells a character takes in a terminal, and the kerning that
 *  makes the phone's font agree. The terminal face is monospaced, but CJK
 *  text and emoji fall back to fonts whose glyphs are not two cells wide,
 *  which would push the rest of the line (box edges, columns) out of place. */
object TerminalCells {
    /** `width` of signs and symbols (0x2000–0x2BFF), looked up once: 0 is
     *  not known yet. */
    private val signs = ByteArray(0xC00)

    /** `width` of a character that is one unit long. */
    fun width(c: Char): Int = when (val code = c.code) {
        in 0x0000..0x10FF, in 0x2500..0x25FC, in 0xE000..0xF8FF -> 1
        in 0x4E00..0x9FFF, in 0xAC00..0xD7A3 -> 2
        in 0x2000..0x2BFF -> signs[code - 0x2000].toInt().takeIf { it > 0 }
            ?: wide(c.toString()).also { signs[code - 0x2000] = it.toByte() }
        else -> wide(c.toString())
    }

    /** 2 for East Asian wide characters and emoji, otherwise 1. */
    fun width(ch: String): Int = if (ch.length == 1) width(ch[0]) else wide(ch)

    private fun wide(ch: String): Int {
        if (ch.isEmpty() || ch.all { it.code < 128 }) return 1
        val first = ch.codePointAt(0)
        if (ch.contains('️') || isEmojiPresentation(first)) return 2
        return when (first) {
            in 0x1100..0x115F, in 0x2E80..0x303E, in 0x3041..0x33FF, in 0x3400..0x4DBF, in 0x4E00..0x9FFF, in 0xA000..0xA4CF,
            in 0xAC00..0xD7A3, in 0xF900..0xFAFF, in 0xFE30..0xFE4F, in 0xFF00..0xFF60, in 0xFFE0..0xFFE6, in 0x20000..0x3FFFD -> 2
            else -> 1
        }
    }

    private fun isEmojiPresentation(cp: Int): Boolean =
        if (android.os.Build.VERSION.SDK_INT >= 28) android.icu.lang.UCharacter.hasBinaryProperty(cp, android.icu.lang.UProperty.EMOJI_PRESENTATION)
        else cp in 0x1F300..0x1FAFF

    fun widthOfLine(line: String): Int = if (isPlain(line)) line.sumOf { width(it) } else graphemes(line).sumOf { width(it) }

    /** Advances at 1 em, per font, measured once. They scale linearly. */
    private val advances = HashMap<FontFamily, HashMap<String, Float>>()

    private fun advanceEm(ch: String, measurer: TextMeasurer, family: FontFamily): Float {
        advances[family]?.get(ch)?.let { return it }
        val r = measurer.measure(ch, TextStyle(fontFamily = family, fontSize = 100.sp, letterSpacing = 0.sp), softWrap = false)
        val sizePx = r.layoutInput.density.run { 100.sp.toPx() }
        val w = r.size.width.toFloat() / sizePx
        advances.getOrPut(family) { HashMap() }[ch] = w
        return w
    }

    /** The width of one cell, in em. */
    fun cellEm(measurer: TextMeasurer, family: FontFamily): Float = advanceEm("0", measurer, family)

    /** Styled terminal text in which every character spans exactly its cells. */
    fun aligned(
        raw: String, measurer: TextMeasurer, family: FontFamily, colors: AnsiColors,
        from: ANSIText.Style = ANSIText.Style.plain, behind: ((start: Int, end: Int, color: Color) -> Unit)? = null,
    ): AnnotatedString {
        val cell = cellEm(measurer, family)
        return ANSIText.parse(raw, colors, from, behind) { ch -> width(ch) * cell - advanceEm(ch, measurer, family) }
    }
}

/** How the screen fits the pane's columns onto the phone. */
enum class TerminalWidthMode(val raw: String) {
    /** Wrapped again at the phone's width, at a size you pinch: paragraphs
     *  the pane wrapped are joined and wrapped to the phone's columns. */
    Reflow("reflow"),
    /** The pane's real width at a size you pinch; scrolls both ways. */
    Original("original"),
    /** The font shrinks until every column fits the phone's width. */
    Fit("fit");

    val id: String get() = raw

    val title: String
        get() = when (this) {
            Reflow -> "Wrap to Phone"
            Original -> "Original Width"
            Fit -> "Shrink to Fit"
        }

    val symbol: String
        get() = when (this) {
            Reflow -> "text.justify.left"
            Original -> "arrow.left.and.right"
            Fit -> "arrow.right.and.line.vertical.and.arrow.left"
        }

    companion object {
        fun of(raw: String?) = entries.firstOrNull { it.raw == raw } ?: Reflow
    }
}

/** `@AppStorage("agents.screen.layout")` and `("agents.screen.fontSize")`,
 *  shared by the screen and the page's toolbar. */
object AgentScreenPrefs {
    var widthMode by sharedStateOf(TerminalWidthMode.of(Defaults.string("agents.screen.layout")))
        private set
    /** An older build's pinch could store 4 pt: it reads as the smallest. */
    var fontSize by sharedStateOf(TerminalTextSize.clamped(Defaults.double(TerminalTextSize.DEFAULTS_KEY) ?: TerminalTextSize.STANDARD))
        private set

    fun updateWidthMode(m: TerminalWidthMode) { widthMode = m; Defaults.set("agents.screen.layout", m.raw) }
    fun updateFontSize(s: Double) {
        val size = TerminalTextSize.clamped(s)
        fontSize = size
        Defaults.set(TerminalTextSize.DEFAULTS_KEY, size)
    }

    /** Smaller / Larger Text: a fitted screen goes to the phone's wrap, as on iOS. */
    fun step(direction: Int) {
        if (widthMode == TerminalWidthMode.Fit) updateWidthMode(TerminalWidthMode.Reflow)
        updateFontSize(TerminalTextSize.stepped(fontSize, direction))
    }
}

/** A pane's screen as the Mac pushes it over /ws/herdr/screen, or, from an
 *  Alma that has no such socket, read every second or so. */
class AgentScreenFeed {
    var text by mutableStateOf(""); private set
    /** Where the terminal's cursor is, when the program shows it and the
     *  pane's herdr says. */
    var cursor by mutableStateOf<TerminalCursor?>(null); private set
    /** The pane's size in cells, once known. */
    var cols by mutableStateOf<Int?>(null); private set
    var rows by mutableStateOf<Int?>(null); private set
    /** The widest line, in cells, and how many lines there are. */
    var widest by mutableIntStateOf(0); private set
    var lineCount by mutableIntStateOf(0); private set

    /** The pane's recent lines, read when the reader scrolls up past the
     *  screen, shown in its place until they scroll back to the bottom. */
    var history by mutableStateOf<String?>(null); private set
    private var historyLines = 0
    /** The pane's rows when the history was read: its last rows were the
     *  live screen then. */
    private var historyRows = 0
    /** The read came back with all the lines asked for: there may be more. */
    private var historyFull = false
    private var loadingHistory = false
    /** Goes up when the history is let go of: a read still on its way then is
     *  for a page that isn't there any more. */
    private var historyEpoch = 0

    /** The page would show more lines above, were they read. */
    val readsMore: Boolean get() = history != null && historyFull && !loadingHistory

    /** What the text is laid out for: the pane's columns, and the phone's
     *  when it is wrapped to them. */
    data class Layout(val paneColumns: Int, val phoneColumns: Int?)

    private class Made(val text: String, val layout: Layout, val page: TerminalPage)
    private var made: Made? = null
    /** The layout last asked for. */
    private var layout: Layout? = null
    /** Goes up when a page laid out off the main thread is there. */
    private var laidOut by mutableIntStateOf(0)
    /** The live screen's rows, so that one that changed is all a frame costs. */
    private val kept = TerminalReflow.Reflower()

    /** What is shown, in rows. A screen is laid out where it is shown; a long
     *  history off the main thread, by whoever read it or by [layOut], and the
     *  page before it stays up until then. */
    fun page(layout: Layout): TerminalPage {
        laidOut
        val text = shown
        this.layout = layout
        val had = made
        if (had != null && had.layout == layout && had.text == text) return had.page
        if (had != null && long(text)) return had.page
        val new = if (history == null) TerminalPage.of(text, layout.paneColumns, layout.phoneColumns, kept)
            else TerminalPage.of(text, layout.paneColumns, layout.phoneColumns)
        val page = new.numbered(had?.page ?: TerminalPage())
        made = Made(text, layout, page)
        return page
    }

    private fun long(text: String) = history != null && text.length > 60_000

    /** Lays a long history out again when the width or the size changed, once
     *  the fingers have settled on one. */
    suspend fun layOut(layout: Layout) {
        val text = history ?: return
        val had = made
        if (!long(text) || had == null || had.layout == layout && had.text === text) return
        delay(40)
        val page = withContext(Dispatchers.Default) { TerminalPage.of(text, layout.paneColumns, layout.phoneColumns) }
        if (history !== text || this.layout != layout) return
        made = Made(text, layout, page.numbered(had.page))
        laidOut += 1
    }

    /** Reads the lines above the screen; at the top of what it read, reads
     *  again asking for more (500, 2000, 8000, 20000), as desktop does. */
    suspend fun loadHistory(agents: AgentsModel, paneID: String) {
        if (loadingHistory) return
        val lines = if (history == null) HISTORY_LINES else {
            if (!historyFull) return
            historyNext(historyLines).takeIf { it > 0 } ?: return
        }
        loadingHistory = true
        val epoch = historyEpoch
        try {
            val screen = text
            val had = history
            val hadRows = historyRows
            // All of the work on the text is off the main thread: a read is up
            // to a few MB, and it lands under a finger.
            suspend fun read(format: String): Pair<String, Int>? {
                val raw = try {
                    agents.rpc("pane.read", mapOf("pane_id" to paneID, "source" to "recent", "format" to format, "lines" to lines))
                        .get("read")?.get("text")?.string
                } catch (e: CancellationException) { throw e } catch (_: Throwable) { null } ?: return null
                return withContext(Dispatchers.Default) { trimmingTrailingBlankLines(raw).let { t -> t to t.count { it == '\n' } + 1 } }
            }
            val shown = screen.count { it == '\n' } + 1
            // In color first; an app's own history (pi's) comes only as text.
            var got = read("ansi") ?: return
            if (got.second <= shown) got = read("text") ?: return
            val n = got.second
            if (n <= shown) return
            // The reader stays as far from the bottom as they were: what the
            // agent wrote since the last read goes, or it carried them past
            // a stretch of the conversation they never saw (X: @Orz_C).
            val t = if (had == null) got.first else withContext(Dispatchers.Default) { anchoredRead(had, got.first, hadRows) ?: got.first }
            if (had != null && t.length <= had.length) {
                if (epoch == historyEpoch) historyFull = false
                return
            }
            // Laid out before it is shown, for the width the page has by then.
            var at = layout
            var page: TerminalPage? = null
            while (at != null) {
                val l = at
                page = withContext(Dispatchers.Default) { TerminalPage.of(t, l.paneColumns, l.phoneColumns) }
                at = layout
                if (at == l) break
            }
            if (epoch != historyEpoch) return
            val l = at
            if (page != null && l != null) made = Made(t, l, page.numbered(made?.page ?: TerminalPage()))
            if (had == null) historyRows = rows ?: 0
            history = t
            historyLines = lines
            historyFull = n >= lines
        } finally {
            loadingHistory = false
        }
    }

    /** The program scrolls itself: a full-screen agent (Claude Code) keeps
     *  no lines above the screen for the phone to read back, and moves its
     *  own transcript on the mouse wheel. A swipe goes to it as wheel turns
     *  then, as a trackpad's would on the Mac. */
    val wheel: Boolean get() = wheelGoesToApp(agentName, linesAbove, alt, sgrMouse)
    /** The lines a notch of the wheel moves the agent's transcript: a line
     *  and a half in Claude Code; three in Antigravity's full screen, which a
     *  turn per line and a half sent twice as far as the finger, in jumps
     *  (X: @Orz_C). */
    val wheelLines: Float get() = if (agentName == "agy") 3f else 1.5f
    /** What pane.get last said: the agent, and the lines herdr keeps above
     *  the screen (null: not said, as herdr-core never does). */
    private var agentName by mutableStateOf<String?>(null)
    private var linesAbove by mutableStateOf<Double?>(null)
    /** What the screen's reads say: the program has the alternate screen,
     *  and asked for the mouse in SGR reports (herdr-core says both). */
    var alt by mutableStateOf(false)
        private set
    private var sgrMouse by mutableStateOf(false)
    private val wheelOut = kotlinx.coroutines.channels.Channel<String>(kotlinx.coroutines.channels.Channel.UNLIMITED)

    /** Whether the pane's program scrolls itself, asked again every few
     *  seconds while the screen is open: an agent may start, quit or leave
     *  its full screen behind. */
    suspend fun watchWheel(agents: AgentsModel, paneID: String) {
        while (coroutineContext.isActive) {
            val res = try { agents.rpc("pane.get", mapOf("pane_id" to paneID)) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            val p = res?.get("pane")
            if (p != null) {
                val agent = p["agent"]?.string ?: agents.snapshot.pane(paneID)?.agent
                val above = p["scroll"]?.get("max_offset_from_bottom")?.double
                if (agent != agentName) agentName = agent
                if (above != linesAbove) linesAbove = above
            }
            delay(4000)
        }
    }

    /** Turns of the wheel, landing in the transcript's part of the screen,
     *  its upper third; up shows what came before. */
    fun sendWheel(up: Boolean, turns: Int) {
        if (turns <= 0) return
        wheelOut.trySend(wheelReport(up, turns, (cols ?: 80) / 2, (rows ?: 24) / 3))
    }

    /** Sends the turns in the order swiped, a call at a time. */
    suspend fun pumpWheel(agents: AgentsModel, paneID: String) {
        for (text in wheelOut) {
            try { agents.rpc("pane.send_text", mapOf("pane_id" to paneID, "text" to text)) } catch (e: CancellationException) { throw e } catch (_: Throwable) {}
        }
    }

    /** The size asked of the Mac, null when nothing is. While the keyboard
     *  is up the pane is as tall as the rows above it, so an agent draws its
     *  lists (omp's /model) where the phone can see them (Orz_C on X). A
     *  full-screen program (OpenCode, Grok Build) is laid out for the phone
     *  as well, at its columns and rows, since wrapping a drawn screen again
     *  can only tear it (X: @abbottcn). The pane gets its own size back when
     *  neither holds, or the phone leaves. */
    private var asked: Pair<Int, Int>? = null
    /** The pane's size before the phone asked: it is never asked to grow. */
    private var ownCols: Int? = null
    private var ownRows: Int? = null
    /** The screen socket while it is open, to ask on. */
    private var live: BackendSocket? = null
    /** When the pane was last asked for a size or given its own back. */
    @Volatile private var resizedAt = 0L

    private fun sizeMessage(size: Pair<Int, Int>): String =
        JsonValue.of("type" to "size", "cols" to size.first, "rows" to size.second, "typing" to true).text

    private suspend fun say(s: BackendSocket, text: String) {
        try { s.send(text) } catch (e: CancellationException) { throw e } catch (_: Throwable) {}
    }

    /** Asks the Mac for the size `wanted` gives: `keyboardRows` of the
     *  screen are above the keyboard (null with it away), and `phone` is the
     *  grid the screen has room for when a full-screen program should be laid
     *  out for it (null otherwise). Or gives the pane its own size back. */
    suspend fun askSize(keyboardRows: Int?, phone: Pair<Int, Int>?) {
        val want = if (keyboardRows == null && phone == null) null else {
            val c = ownCols ?: cols ?: return
            val r = ownRows ?: rows ?: return
            wanted(c to r, keyboardRows, phone)
        }
        if (want == asked) return
        val had = asked
        asked = want
        val s = live
        if (want == null) {
            ownCols = null
            ownRows = null
            if (had != null && s != null) {
                resizedAt = System.nanoTime()
                say(s, JsonValue.of("type" to "release").text)
            }
        } else {
            if (had == null) { ownCols = cols; ownRows = rows }
            if (s != null) {
                resizedAt = System.nanoTime()
                say(s, sizeMessage(want))
            }
        }
    }

    /** Back at the bottom: the live screen again. */
    fun dropHistory() {
        historyEpoch += 1
        history = null
        historyLines = 0
        historyRows = 0
        historyFull = false
    }

    /** The live screen as it was when the reader scrolled up off its end,
     *  shown in its place until they are back at the end or send a key, as
     *  a terminal's scrollback stays put under a reader paging back. The
     *  live screen slides up a line for every line an agent prints, and the
     *  page was taken to its end on every frame — Antigravity's output moved
     *  the page they were reading (X: @Orz_C). */
    var paused by mutableStateOf<String?>(null); private set
    /** The page shows the live screen and keeps its end in view. */
    val following: Boolean get() = paused == null && history == null

    /** The reader scrolled up off the end: the screen holds still under them. */
    fun leave() {
        if (paused == null && history == null) paused = marked()
    }

    /** Back at the end, or a key sent: the live screen, followed again. */
    fun resume() {
        dropHistory()
        paused = null
    }

    companion object {
        /** What the pane is asked to be: never wider or taller than it was
         *  (`own`); null when that is its own size. */
        fun wanted(own: Pair<Int, Int>, keyboardRows: Int?, phone: Pair<Int, Int>?): Pair<Int, Int>? {
            var c = own.first
            var r = own.second
            if (phone != null) {
                c = minOf(c, max(12, phone.first))
                r = minOf(r, max(2, phone.second))
            }
            if (keyboardRows != null) r = minOf(r, max(2, keyboardRows))
            return if (c == own.first && r == own.second) null else c to r
        }

        /** A bigger read of the lines above ([new]), cut where the one shown
         *  ([old]) ended. The reader is kept as far from the bottom as they
         *  were, so whatever the agent wrote between the reads, left at the
         *  bottom, carried them down past a stretch of the conversation they
         *  never saw — a long reply streaming while they read back threw
         *  them whole pages on (X: @Orz_C). The old read's last [liveRows]
         *  were the live screen, redrawn since, so the lines just above them
         *  find its place. Null when they aren't there (the agent cleared
         *  and drew it all again, as agy does on a resize). */
        fun anchoredRead(old: String, new: String, liveRows: Int): String? {
            val o = ANSIText.strip(old).split("\n")
            val raw = new.split("\n")
            val n = ANSIText.strip(new).split("\n")
            if (n.size != raw.size) return null
            val live = liveRows.coerceIn(0, o.size)
            val end = o.size - live
            val size = min(ANCHOR_LINES, end)
            val block = o.subList(end - size, end)
            // Too few lines, or too plain to be found in one place.
            if (block.count { it.isNotBlank() } < 3) return null
            var j = n.size - size
            while (j >= 0) {
                if (n[j] == block[0] && n.subList(j, j + size) == block) {
                    val cut = min(raw.size, j + size + live)
                    return if (cut == raw.size) new else raw.subList(0, cut).joinToString("\n")
                }
                j -= 1
            }
            return null
        }
        private const val ANCHOR_LINES = 12

        /** A frame pushed right after a resize that is far emptier than the
         *  screen shown, for a pane of [rows]: the agent caught between
         *  clearing its screen and drawing it again. */
        fun tornRedraw(shown: String, next: String, rows: Int?): Boolean {
            fun written(t: String) = ANSIText.strip(t).split("\n").count { it.isNotBlank() }
            val had = written(shown)
            if (had < 4) return false
            val want = if (rows != null && rows > 0) min(had, rows) else had
            return written(next) * 3 < want
        }
        /** How long after a resize a frame may be held, and for how long. */
        const val REDRAW_WINDOW_NS = 2_000_000_000L
        const val REDRAW_HOLD_NS = 400_000_000L

        /** Agents that draw full-screen and take the wheel. A program that
         *  doesn't ask for the mouse would get the turns as typed text, so
         *  it takes being sure. */
        val WHEEL_AGENTS = setOf("claude")

        fun scrollsItself(agent: String?, linesAbove: Double?): Boolean =
            agent != null && agent in WHEEL_AGENTS && linesAbove == 0.0

        /** Whether a swipe goes to the program as the wheel, as on desktop
         *  (hdtScrollback, wheelTracked): herdr-core reports no lines above
         *  the screen, but says when the alternate screen is up, which has
         *  none; there a program that asked for the mouse takes the wheel
         *  too. Reading history over herdr-core's full-screen Claude Code
         *  found nothing, so the screen did not move (Discord: tangcuyu). */
        fun wheelGoesToApp(agent: String?, linesAbove: Double?, alt: Boolean, sgrMouse: Boolean): Boolean {
            val above = linesAbove ?: if (alt) 0.0 else null
            return above == 0.0 && (sgrMouse || scrollsItself(agent, above))
        }

        /** Turns of the wheel at a cell of the pane, as xterm SGR reports. */
        fun wheelReport(up: Boolean, turns: Int, col: Int, row: Int): String =
            "\u001B[<${if (up) 64 else 65};${max(1, col)};${max(1, row)}M".repeat(max(0, turns))

        const val HISTORY_LINES = 500
        const val HISTORY_MAX = 20000
        /** The lines the next read asks for after one of n, 0 at the most. */
        fun historyNext(n: Int): Int = when {
            n <= 0 -> HISTORY_LINES
            n >= HISTORY_MAX -> 0
            else -> min(n * 4, HISTORY_MAX)
        }
    }

    private enum class FollowEnd { Gone, Dropped, Unsupported }

    suspend fun run(agents: AgentsModel, paneID: String) {
        // Something on screen right away, whichever way the rest arrives.
        poll(agents, paneID, true)
        var pushRetry = System.nanoTime()
        var polls = 0
        while (coroutineContext.isActive) {
            if (System.nanoTime() >= pushRetry) {
                when (follow(agents.backend, paneID)) {
                    FollowEnd.Gone -> return
                    FollowEnd.Dropped -> {
                        delay(500)
                        continue
                    }
                    // An older Alma, or no link right now. Poll, and try
                    // the socket again in a while.
                    FollowEnd.Unsupported -> pushRetry = System.nanoTime() + 30_000_000_000L
                }
            }
            polls += 1
            poll(agents, paneID, polls % 10 == 0)
            delay(if (agents.snapshot.pane(paneID)?.agentStatus == AgentStatus.Working) 700 else 1400)
        }
    }

    private suspend fun poll(agents: AgentsModel, paneID: String, size: Boolean) {
        if (size) {
            val res = try { agents.rpc("pane.layout", mapOf("pane_id" to paneID)) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            val rect = res?.get("layout")?.get("panes")?.array?.firstOrNull { it["pane_id"]?.string == paneID }?.get("rect")
            if (rect != null) apply(rect["width"]?.double, rect["height"]?.double)
        }
        val res = try {
            agents.rpc("pane.read", mapOf("pane_id" to paneID, "source" to "visible", "format" to "ansi", "cursor" to true))
        } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        res?.get("read")?.get("text")?.string?.let { apply(it, TerminalCursor.from(res["read"]?.get("cursor"))) }
        res?.get("read")?.let { applyModes(it) }
    }

    /** The alternate screen and the mouse, from a read of the screen. */
    private fun applyModes(read: JsonValue?) {
        val a = read?.get("alt")?.bool == true
        val m = read?.get("mouse")?.let { it["tracking"]?.string != null && it["sgr"]?.bool == true } == true
        if (a != alt) alt = a
        if (m != sgrMouse) sgrMouse = m
    }

    /** Follows the pushed screen until the socket closes. */
    private suspend fun follow(backend: Backend, paneID: String): FollowEnd {
        val s = try {
            backend.socket("/ws/herdr/screen?patch=1&pane=${queryEncode(paneID)}")
        } catch (e: CancellationException) { throw e } catch (_: Throwable) { return FollowEnd.Unsupported }
        // The Mac sends the screen as soon as the socket opens. An Alma that
        // doesn't know the path may leave it open and silent.
        var heard = false
        val outer = kotlinx.coroutines.CoroutineScope(coroutineContext)
        val watchdog = outer.launch {
            delay(6_000)
            if (!heard) withContext(Dispatchers.IO) { runCatching { s.close() } }
        }
        live = s
        // A socket that dropped gave the size back: ask again.
        asked?.let {
            resizedAt = System.nanoTime()
            say(s, sizeMessage(it))
        }
        // A frame held back while the agent draws itself again after a
        // resize, and since when frames have been.
        var held: Job? = null
        var heldSince = 0L
        fun show(read: JsonValue?, raw: String, cursor: TerminalCursor?) {
            held?.cancel()
            held = null
            val now = System.nanoTime()
            // The keyboard went up or down and the pane was resized: an
            // agent that clears its screen and draws it all again (agy) is
            // caught by a push or two half-drawn, or blank, and the whole
            // screen flashed (X: @Orz_C). Such a frame waits a moment for
            // the drawn one; one still there after it is shown.
            if (now - resizedAt < REDRAW_WINDOW_NS && tornRedraw(text, raw, rows) &&
                (heldSince == 0L || now - heldSince < REDRAW_HOLD_NS)
            ) {
                if (heldSince == 0L) heldSince = now
                val wait = (REDRAW_HOLD_NS - (now - heldSince)) / 1_000_000
                held = outer.launch {
                    delay(max(0L, wait))
                    heldSince = 0L
                    apply(raw, cursor)
                    applyModes(read)
                }
                return
            }
            heldSince = 0L
            apply(raw, cursor)
            applyModes(read)
        }
        try {
            var seq = 0.0
            var whole = ""
            for (m in s.messages) {
                if (!coroutineContext.isActive) break
                val t = (m as? SocketMessage.Text)?.text ?: continue
                val j = JsonValue.parse(t) ?: continue
                when (j["type"]?.string) {
                    "screen" -> {
                        heard = true
                        val n = j["seq"]?.double ?: (seq + 1)
                        if (n <= seq) continue
                        // The rows that changed, on top of the screen before
                        // it; one that doesn't fit starts over.
                        val patch = j["patch"]?.array
                        whole = if (patch == null) j["read"]?.get("text")?.string ?: ""
                        else (if (j["base"]?.double == seq) screenPatched(whole, patch) else null)
                            ?: return FollowEnd.Dropped
                        seq = n
                        apply(j["cols"]?.double, j["rows"]?.double)
                        show(j["read"], whole, TerminalCursor.from(j["cursor"] ?: j["read"]?.get("cursor")))
                    }
                    "closed" -> return FollowEnd.Gone
                }
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Throwable) {
        } finally {
            held?.cancel()
            if (live === s) live = null
            watchdog.cancel()
            withContext(NonCancellable + Dispatchers.IO) { runCatching { s.close() } }
        }
        return if (heard) FollowEnd.Dropped else FollowEnd.Unsupported
    }

    private fun apply(cols: Double?, rows: Double?) {
        if (cols != null && cols.toInt() != this.cols) this.cols = cols.toInt()
        if (rows != null && rows.toInt() != this.rows) this.rows = rows.toInt()
    }

    internal fun apply(raw: String, cursor: TerminalCursor?) {
        // Trimming only the end keeps the rows the cursor counts from.
        val trimmed = trimmingTrailingBlankLines(raw)
        if (trimmed == text && cursor == this.cursor) return
        if (cursor != this.cursor) this.cursor = cursor
        if (trimmed != text) text = trimmed
        // The cursor may sit on a blank row past the last written one.
        lineCount = maxOf(trimmed.count { it == '\n' } + 1, cursor?.let { it.row + 1 } ?: 0)
        widest = maxOf(kept.widest(trimmed), cursor?.let { it.col + 1 } ?: 0)
    }

    /** What to draw: the pane's history while it is open, the screen held
     *  for a reader scrolled up, else the live screen with its cursor
     *  (history has scrolled the cursor out of place). */
    val shown: String get() = history ?: paused ?: marked()

    /** The live screen with its cursor, marked once for each it is shown with. */
    private fun marked(): String {
        val screen = text
        val at = cursor ?: return screen
        lastMarked?.let { if (it.first === screen && it.second == at) return it.third }
        return at.marking(screen).also { lastMarked = Triple(screen, at, it) }
    }
    private var lastMarked: Triple<String, TerminalCursor, String>? = null
}

/** `.transition(.floatUp)`: rises from below with a fade and a slight scale. */
@Composable
fun floatUpEnter(): EnterTransition {
    if (LocalReduceMotion.current) return fadeIn(Motion.snappy())
    val px = with(LocalDensity.current) { 24.dp.roundToPx() }
    return slideInVertically(Motion.snappyOffset) { px } + fadeIn(Motion.snappy()) +
        scaleIn(Motion.snappy(), initialScale = 0.96f, transformOrigin = TransformOrigin(0.5f, 1f))
}

@Composable
fun floatUpExit(): ExitTransition {
    if (LocalReduceMotion.current) return fadeOut(Motion.snappy())
    val px = with(LocalDensity.current) { 12.dp.roundToPx() }
    return slideOutVertically(Motion.snappyOffset) { px } + fadeOut(Motion.snappy())
}

/** The screen's width menu, for the page's toolbar. */
@Composable
fun AgentScreenWidthMenu(feed: AgentScreenFeed) {
    var open by remember { mutableStateOf(false) }
    val mode = AgentScreenPrefs.widthMode
    Box {
        NavCircleButton(mode.symbol, "Screen width") { open = true }
        // The text size first, a step at a time (X: @Orz_C — nothing set it).
        val size = AgentScreenPrefs.fontSize
        val items = mutableListOf(
            MenuItem.Header("Text Size · ${size.roundToInt()} pt"),
            MenuItem("Smaller Text", "minus", enabled = size > TerminalTextSize.MIN) {
                Haptics.selection()
                AgentScreenPrefs.step(-1)
            },
            MenuItem("Larger Text", "plus", enabled = size < TerminalTextSize.MAX) {
                Haptics.selection()
                AgentScreenPrefs.step(1)
            },
            MenuItem.Divider,
        )
        items += TerminalWidthMode.entries.map { m ->
            MenuItem(m.title, m.symbol, checked = m == mode) {
                Haptics.selection()
                AgentScreenPrefs.updateWidthMode(m)
            }
        }
        val cols = feed.cols
        val rows = feed.rows
        if (cols != null && rows != null) {
            items.add(MenuItem.Divider)
            items.add(MenuItem.Header("Pane is $cols × $rows"))
        }
        IosMenu(open, { open = false }, items, alignment = Alignment.TopEnd) // over the button, as iOS 26
    }
}

private val inset = 10.dp

/** What a pane shows, live while on screen. For shells and agents without a
 *  transcript. `focusInput` puts the cursor in the command field on arrival:
 *  set when the user switched here from the chat to type, not when the pane
 *  opens on its screen and the keyboard would only hide it. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun AgentScreenView(
    agents: AgentsModel,
    pane: HerdrPane,
    focusInput: Boolean = false,
    feed: AgentScreenFeed = remember { AgentScreenFeed() },
    modifier: Modifier = Modifier,
) {
    val widthMode = AgentScreenPrefs.widthMode
    val fontSize = AgentScreenPrefs.fontSize
    var pinchBase by remember { mutableStateOf<Double?>(null) }
    var viewport by remember { mutableStateOf(IntSize.Zero) }
    /** What the keyboard typed since the last key: the hidden field's text.
     *  It goes into the pane as it is typed, so the agent's own input box
     *  shows it, with the agent's completions, as on the Mac. */
    var line by remember { mutableStateOf("") }
    /** The part of `line` already typed into the pane. */
    var mirrored by remember { mutableStateOf("") }
    /** Keys go one call after another, in the order typed (a Mutex is FIFO). */
    val typing = remember { Mutex() }
    /** A catch-up of `line` is waiting its turn; more typing joins it. */
    var pumpQueued by remember { mutableStateOf(false) }
    /** Bumped by every key: a catch-up queued before it is the key's now. */
    var epoch by remember { mutableIntStateOf(0) }
    /** What the input method is composing; it goes in once picked. */
    var preedit by remember { mutableStateOf("") }
    /** The composing row's height, with its gap. */
    var preeditPx by remember { mutableIntStateOf(0) }
    /** The hidden field's value: a zero-width space, then `line`. Backspace
     *  on nothing deletes the space, which is how it is heard at all. */
    var keyField by remember { mutableStateOf(TextFieldValue(KEY_SENTINEL, TextRange(1))) }
    var keyboardUp by remember { mutableStateOf(false) }
    /** ⌃ armed on the key strip: the next character typed (or strip key)
     *  goes over as a Ctrl chord. */
    var ctrlArmed by remember { mutableStateOf(false) }
    /** ⌃ stays held for every key until tapped off (a double tap on it). */
    var ctrlLocked by remember { mutableStateOf(false) }
    val focus = remember { FocusRequester() }
    val focusManager = LocalFocusManager.current
    val keyboard = LocalSoftwareKeyboardController.current
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()
    val density = LocalDensity.current
    val measurer = rememberTextMeasurer()
    val family = screenFamily()
    val cellEm = TerminalCells.cellEm(measurer, family)
    val insetPx = with(density) { inset.toPx() }
    val spPx = with(density) { 1.sp.toPx() }

    /** Columns the grid spans: the pane's own, or its widest line before the size is known. */
    val columns = max(max(feed.cols ?: 0, feed.widest), 1)

    /** The size at which `columns` fill the phone's width, never under
     *  9 pt: past it the screen pans sideways (X: @Orz_C). */
    val fit = TerminalTextSize.fit(columns, (viewport.width - insetPx * 2).toDouble(), (cellEm * spPx).toDouble())
    val fitSize = if (viewport.width <= 0) fontSize else fit.size
    val currentFitSize by rememberUpdatedState(fitSize)
    val shownSize = if (widthMode == TerminalWidthMode.Fit) fitSize else fontSize
    /** The pane's width at a size you pinch, or a fit stopped at its floor. */
    val pansSideways = widthMode == TerminalWidthMode.Original || (widthMode == TerminalWidthMode.Fit && fit.clamped)

    /** The phone's width in cells at the chosen size. */
    val phoneColumns: Int = run {
        val cell = cellEm * fontSize.toFloat() * spPx
        if (viewport.width <= 0 || cell <= 0f) columns else max(12, ((viewport.width - insetPx * 2) / cell).toInt())
    }

    /** Runs `work` after everything typed before it has landed. */
    fun type(work: suspend () -> Unit) {
        scope.launch { typing.withLock { runCatching { work() } } }
    }

    /** Backspaces over what differs from `old`, then types the rest of `new`. */
    suspend fun retype(old: String, new: String) {
        val o = graphemes(old)
        val n = graphemes(new)
        val same = o.zip(n).takeWhile { it.first == it.second }.size
        val erase = o.size - same
        if (erase > 0) runCatching { agents.sendKeys(pane, List(erase) { "backspace" }) }
        val rest = n.drop(same).joinToString("")
        if (rest.isNotEmpty()) runCatching { agents.sendText(pane, rest) }
    }

    /** Brings the pane's input up to `line`. Typing faster than the link
     *  answers joins the one catch-up waiting, which sends the difference
     *  in one call when its turn comes. */
    fun mirror() {
        // Typing shows on the live screen, at its end, as in a terminal.
        feed.resume()
        if (pumpQueued) return
        pumpQueued = true
        val queuedAt = epoch
        type {
            // A key came in between: it took what was typed before it.
            if (queuedAt != epoch) return@type
            pumpQueued = false
            val from = mirrored
            val to = line
            if (from == to) return@type
            mirrored = to
            retype(from, to)
        }
    }

    /** Empties the hidden field: what was typed is the pane's now. */
    fun resetField() {
        line = ""
        keyField = TextFieldValue(KEY_SENTINEL, TextRange(1))
    }

    /** A key, from the strip or a hardware keyboard: what was typed before
     *  it goes first. The pane's input is its own from then on (the key may
     *  pick from the agent's list or move its cursor), so the next typing
     *  starts afresh. */
    fun press(keys: List<String>) {
        val from = mirrored
        val to = line
        epoch++
        pumpQueued = false
        mirrored = ""
        resetField()
        // What was sent is answered on the live screen, at its end.
        feed.resume()
        type {
            retype(from, to)
            agents.sendKeys(pane, keys)
        }
    }

    /** The phone's clipboard, typed into the pane as it is. */
    fun paste(text: String) {
        feed.resume()
        val from = mirrored
        val to = line
        epoch++
        pumpQueued = false
        mirrored = ""
        resetField()
        type {
            retype(from, to)
            agents.sendText(pane, text)
        }
    }

    fun showKeyboard() {
        runCatching { focus.requestFocus() }
        keyboard?.show()
    }

    // The keys ride on the keyboard and go with it; a hardware keyboard
    // (no keyboard on screen) has them, so the screen keeps the room.
    val stripShown = keyboardUp && WindowInsets.isImeVisible
    val currentStripShown by rememberUpdatedState(stripShown)
    val pressKeys by rememberUpdatedState<(List<String>) -> Unit>({ press(it) })

    // While typing, the pane is as tall as the rows above the keyboard, so
    // the agent draws its lists (omp's /model) in sight; a full-screen
    // program (the alternate screen: OpenCode, Grok Build) is drawn at the
    // phone's grid when wrapping to the phone, since its layout is drawn,
    // not written. The pane gets its own size back when neither holds
    // (AgentScreenFeed.askSize).
    val lineHeightPx = remember(shownSize, family) {
        measurer.measure("M", terminalFace(shownSize.toFloat())).size.height
    }
    // The composing row (pinyin, kana) over the strip is left out: it comes
    // and goes with every word, and each time the pane was sized again and
    // the agent drew its whole screen again, a flash (X: @Orz_C).
    val room = viewport.height + if (preedit.isNotEmpty()) preeditPx else 0
    val rowsAbove = if (stripShown && viewport.height > 0 && lineHeightPx > 0)
        max(2, ((room - insetPx * 2) / lineHeightPx).toInt()) else null
    val phoneGrid = if (widthMode == TerminalWidthMode.Reflow && feed.alt && viewport.height > 0 && lineHeightPx > 0)
        phoneColumns to max(2, ((room - insetPx * 2) / lineHeightPx).toInt()) else null
    LaunchedEffect(rowsAbove, feed.cols, phoneGrid) {
        // The keyboard slides in a frame at a time, a pinch or rotation
        // settles: ask once it has.
        if (rowsAbove != null || phoneGrid != null) delay(200)
        feed.askSize(rowsAbove, phoneGrid)
    }

    fun hideKeyboard() {
        keyboard?.hide()
        focusManager.clearFocus()
    }

    /** A symbol key on the strip: typed like any character, so Backspace
     *  takes it back the same way. */
    fun typeSymbol(text: String) {
        if (ctrlArmed || ctrlLocked) {
            if (!ctrlLocked) ctrlArmed = false
            ControlKey.herdrKey(text)?.let { press(listOf(it)); return }
        }
        line += text
        keyField = TextFieldValue(KEY_SENTINEL + line, TextRange(1 + line.length))
        mirror()
    }

    /** The hidden field changed: typing, an IME composing, or Backspace
     *  over the sentinel. */
    fun fieldChanged(now: TextFieldValue) {
        if (!now.text.startsWith(KEY_SENTINEL)) {
            // Backspace with nothing typed: the pane's.
            keyField = TextFieldValue(KEY_SENTINEL + now.text, TextRange(1 + now.text.length))
            press(listOf("backspace"))
            return
        }
        val typed = now.text.substring(1)
        val composing = now.composition?.takeIf { !it.collapsed }
        if (composing != null) {
            val text = now.text.substring(composing.min, composing.max).removePrefix(KEY_SENTINEL)
            // Gboard composes Latin words too, underlined until a space: those
            // letters are typed as they come. Only a composition that is not
            // yet its characters (pinyin, kana) waits to be picked.
            if (text.any { it.code > 0x7e || it.code < 0x20 }) {
                keyField = now
                preedit = text
                return
            }
        }
        preedit = ""
        val ch = if (ctrlArmed || ctrlLocked) ControlKey.typedCharacter(line, typed) else null
        if (ch != null) {
            // The character was the chord's: it never reaches the field.
            if (!ctrlLocked) ctrlArmed = false
            Haptics.impact(Haptics.Impact.Light)
            val key = ControlKey.herdrKey(ch)
            if (key != null) press(listOf(key))
            else {
                line += ch
                keyField = TextFieldValue(KEY_SENTINEL + line, TextRange(1 + line.length))
                mirror()
            }
            return
        }
        // The caret stays at the end, past what the pane already has (left
        // where it is mid-word, or the keyboard loses the word it composes).
        keyField = if (composing != null) now else now.copy(selection = TextRange(now.text.length))
        if (typed != line) {
            line = typed
            mirror()
        }
    }

    LaunchedEffect(pane.id) { feed.run(agents, pane.id) }
    LaunchedEffect(pane.id) { feed.watchWheel(agents, pane.id) }
    LaunchedEffect(pane.id) { feed.pumpWheel(agents, pane.id) }
    LaunchedEffect(Unit) {
        // After the switch's transition: focus asked for mid-transition is dropped.
        if (!focusInput) return@LaunchedEffect
        delay(350)
        showKeyboard()
    }

    Column(modifier.fillMaxSize().background(screenColors().background)) {
        Box(Modifier.weight(1f).fillMaxWidth()) {
            val vScroll = rememberScrollState()
            val hScroll = rememberScrollState()
            // `.defaultScrollAnchor(.bottomLeading)` and following new lines
            // while the reader is at the end; scrolled up, they stay where
            // they were (X: @Orz_C).
            var fromBottom by remember { mutableIntStateOf(0) }
            LaunchedEffect(feed.lineCount, vScroll.maxValue, feed.history, feed.following) {
                if (feed.following) vScroll.scrollTo(vScroll.maxValue)
                else if (feed.history != null) vScroll.scrollTo(max(0, vScroll.maxValue - fromBottom))
            }
            // Scrolled to the top: read the lines above, then more at the top
            // of those. Back at the bottom: the live screen again.
            LaunchedEffect(pane.id) {
                var wasAway = false
                var lastMax = vScroll.maxValue
                snapshotFlow { Triple(vScroll.value, vScroll.maxValue, vScroll.isScrollInProgress) }.collect { (v, m, moving) ->
                    val grew = m != lastMax
                    lastMax = m
                    if (feed.following) wasAway = false
                    // Lines read from above went in above the reader: they stay
                    // as far from the bottom as they were. The read lands while
                    // the finger that reached the top is still down or the fling
                    // still runs, where the effect above can't scroll and the
                    // reader's place was taken from the new height at the old
                    // offset — the first of the 500 lines, and the next little
                    // scroll up, at that top again, the first of 2000 (X: @Orz_C).
                    // A raw delta moves the offset under a held finger too.
                    if (feed.history != null && grew) {
                        val want = max(0, m - fromBottom)
                        if (want != v) vScroll.dispatchRawDelta((want - v).toFloat())
                        return@collect
                    }
                    if (feed.history != null && moving) fromBottom = m - v
                    // Back at the bottom once the finger and the fling have
                    // stopped there. Not on the way: with the keyboard up the
                    // live screen is about the window, a drag down and up again
                    // crossed the bottom, and the live screen (lines on from
                    // the history's end) swapped in under the finger, then the
                    // history again from a fresh read — the page jumped in
                    // chunks instead of following the finger (X: @Orz_C).
                    if (!moving) {
                        if (!feed.following && wasAway && m - v <= 4) {
                            wasAway = false
                            feed.resume()
                        }
                        return@collect
                    }
                    // The lines above those already read are asked for before
                    // the reader gets there, so they needn't stop at the top.
                    if (v <= 0 && m > 0 || m == 0 || feed.readsMore && v < viewport.height * 2) {
                        fromBottom = m - v
                        launch { feed.loadHistory(agents, pane.id) }
                    }
                    // Scrolled up off the end by the reader: the screen holds
                    // still under them until they are back (X: @Orz_C).
                    if (m - v > 4) {
                        wasAway = true
                        feed.leave()
                    }
                }
            }
            Box(
                Modifier.fillMaxSize()
                    .onSizeChanged { viewport = it }
                    // Reading back up keeps the keyboard; a tap brings it up or
                    // puts it away, as in a terminal app.
                    .pointerInput(Unit) {
                        detectTapGestures(
                            // A double tap is Tab, as in Termius (Orz_C on X).
                            onDoubleTap = {
                                Haptics.selection()
                                pressKeys(listOf("tab"))
                            },
                            onTap = { if (currentStripShown) hideKeyboard() else showKeyboard() },
                        )
                    }
                    // While typing: hold until the tick, then slide, and each
                    // step of the finger is an arrow key that way (Termius).
                    .pointerInput(stripShown) {
                        if (!stripShown) return@pointerInput
                        val step = 22.dp.toPx()
                        awaitEachGesture {
                            val down = awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
                            var at = down.position
                            val early = withTimeoutOrNull(viewConfiguration.longPressTimeoutMillis) {
                                while (true) {
                                    val e = awaitPointerEvent(PointerEventPass.Initial)
                                    if (e.changes.size > 1) return@withTimeoutOrNull true
                                    val c = e.changes.firstOrNull { it.id == down.id } ?: return@withTimeoutOrNull true
                                    if (!c.pressed) return@withTimeoutOrNull true
                                    at = c.position
                                    // Moved first: a scroll, not a hold.
                                    if ((c.position - down.position).getDistance() > viewConfiguration.touchSlop) return@withTimeoutOrNull true
                                }
                                @Suppress("UNREACHABLE_CODE") false
                            }
                            if (early != null) return@awaitEachGesture
                            Haptics.impact(Haptics.Impact.Medium)
                            var origin = at
                            while (true) {
                                val e = awaitPointerEvent(PointerEventPass.Initial)
                                val c = e.changes.firstOrNull { it.id == down.id }
                                e.changes.forEach { it.consume() }
                                if (c == null || !c.pressed) break
                                val keys = mutableListOf<String>()
                                while (c.position.x - origin.x >= step) { keys += "right"; origin = origin.copy(x = origin.x + step) }
                                while (origin.x - c.position.x >= step) { keys += "left"; origin = origin.copy(x = origin.x - step) }
                                while (c.position.y - origin.y >= step) { keys += "down"; origin = origin.copy(y = origin.y + step) }
                                while (origin.y - c.position.y >= step) { keys += "up"; origin = origin.copy(y = origin.y - step) }
                                if (keys.isNotEmpty()) {
                                    Haptics.selection()
                                    pressKeys(keys)
                                }
                            }
                        }
                    }
                    .pointerInput(Unit) {
                        awaitEachGesture {
                            awaitFirstDown(requireUnconsumed = false)
                            var pinching = false
                            var magnification = 1.0
                            do {
                                val event = awaitPointerEvent()
                                val pressed = event.changes.count { it.pressed }
                                if (pressed >= 2) {
                                    // Pinching a fitted screen goes back to the pane's
                                    // width, starting from the size it had (the fit as
                                    // it is now, not when this handler began).
                                    if (pinchBase == null) {
                                        val (mode, size) = TerminalTextSize.pinchStart(AgentScreenPrefs.widthMode, AgentScreenPrefs.fontSize, currentFitSize)
                                        if (mode != AgentScreenPrefs.widthMode) AgentScreenPrefs.updateWidthMode(mode)
                                        AgentScreenPrefs.updateFontSize(size)
                                        pinchBase = size
                                        magnification = 1.0
                                    }
                                    pinching = true
                                    val zoom = event.calculateZoom()
                                    if (zoom != 1f) {
                                        magnification *= zoom
                                        AgentScreenPrefs.updateFontSize(TerminalTextSize.pinched(pinchBase ?: AgentScreenPrefs.fontSize, magnification))
                                    }
                                    event.changes.forEach { if (it.positionChanged()) it.consume() }
                                }
                            } while (event.changes.any { it.pressed })
                            if (pinching) pinchBase = null
                        }
                    }
                    // A program that scrolls itself has nothing above its
                    // screen to read back: the swipe turns its wheel instead.
                    .pointerInput(feed.wheel, shownSize, feed.wheelLines) {
                        if (!feed.wheel) return@pointerInput
                        // A turn per notch's worth of lines, so the text
                        // keeps up with the finger and no faster.
                        val step = (shownSize.toFloat() * 1.25f).sp.toPx() * feed.wheelLines
                        var moved = 0f
                        var sent = 0f
                        detectVerticalDragGestures(onDragStart = { moved = 0f; sent = 0f }) { change, dy ->
                            change.consume()
                            // Two fingers size the text; they don't turn the wheel.
                            if (pinchBase != null) { sent = moved + dy; moved = sent; return@detectVerticalDragGestures }
                            moved += dy
                            val turns = ((moved - sent) / step).toInt()
                            if (turns != 0) {
                                sent += turns * step
                                // A finger going down pulls in what came before.
                                feed.sendWheel(up = turns > 0, turns = abs(turns))
                            }
                        }
                    }
                    // Indirect wheel/trackpad scrolls (tablet keyboard/mouse) turn the
                    // same wheel when the app owns its own scrolling (feed.wheel == true).
                    .pointerInput(feed.wheel) {
                        if (!feed.wheel) return@pointerInput
                        var carry = 0f
                        awaitPointerEventScope {
                            while (true) {
                                val event = awaitPointerEvent()
                                if (event.type != PointerEventType.Scroll) continue
                                var dy = 0f
                                event.changes.forEach { ch ->
                                    dy += ch.scrollDelta.y
                                    ch.consume()
                                }
                                val (turns, nextCarry) = AgentScreenWheel.step(carry, dy)
                                carry = nextCarry
                                if (turns != 0) {
                                    feed.sendWheel(up = turns < 0, turns = abs(turns))
                                }
                            }
                        }
                    }
                    .keepsBottomOnResize(vScroll)
                    .verticalScroll(vScroll, enabled = !feed.wheel || pansSideways)
                    .then(if (pansSideways) Modifier.horizontalScroll(hScroll) else Modifier),
            ) {
                Column(
                    Modifier.padding(inset)
                        .widthIn(min = with(density) { viewport.width.toDp() } - inset * 2),
                ) {
                    val layout = AgentScreenFeed.Layout(columns, phoneColumns.takeIf { widthMode == TerminalWidthMode.Reflow })
                    LaunchedEffect(layout) { feed.layOut(layout) }
                    TerminalGrid(feed.page(layout), shownSize.toFloat(), layout.phoneColumns ?: columns, vScroll, inset, selectable = !stripShown)
                }
            }
            // The size while pinching, gone when the fingers lift.
            androidx.compose.animation.AnimatedVisibility(
                pinchBase != null,
                modifier = Modifier.align(Alignment.TopCenter).padding(top = 10.dp),
                enter = scaleIn(Motion.snappy(), initialScale = 0.8f) + fadeIn(Motion.snappy()),
                exit = scaleOut(Motion.snappy(), targetScale = 0.8f) + fadeOut(Motion.snappy()),
            ) {
                T(
                    "${fontSize.roundToInt()} pt",
                    IosFont.footnote.semibold.copy(fontFeatureSettings = "tnum"),
                    Theme.Text.primary,
                    Modifier.floatingChrome(CircleShape).padding(horizontal = 14.dp, vertical = 7.dp),
                )
            }
            // With the keyboard away the screen runs to the bottom; only a
            // button to bring it back floats over the corner.
            androidx.compose.animation.AnimatedVisibility(
                !stripShown,
                modifier = Modifier.align(Alignment.BottomEnd).padding(end = Theme.Spacing.gutter, bottom = 8.dp),
                enter = scaleIn(Motion.snappy(), initialScale = 0.9f) + fadeIn(Motion.snappy()),
                exit = scaleOut(Motion.snappy(), targetScale = 0.9f) + fadeOut(Motion.snappy()),
            ) {
                Box(
                    Modifier.size(44.dp)
                        .floatingChrome(CircleShape)
                        .pressable {
                            Haptics.selection()
                            showKeyboard()
                        }
                        .semantics { contentDescription = "Show keyboard" },
                    contentAlignment = Alignment.Center,
                ) { Sym("keyboard", IosFont.body.medium, Theme.Text.primary) }
            }
        }
        // `.safeAreaInset(edge: .bottom)`: the key strip, riding the keyboard.
        Column(
            Modifier.fillMaxWidth().iosBottomSafeArea().imePadding()
                .then(if (stripShown || preedit.isNotEmpty()) Modifier.padding(top = 8.dp, bottom = 8.dp) else Modifier),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (preedit.isNotEmpty()) {
                T(
                    preedit,
                    IosFont.body.monospaced,
                    Theme.Text.primary,
                    Modifier.onSizeChanged { preeditPx = it.height + with(density) { 8.dp.roundToPx() } }
                        .padding(horizontal = Theme.Spacing.gutter)
                        .floatingChrome(CircleShape).padding(horizontal = 12.dp, vertical = 6.dp),
                    maxLines = 1,
                )
            }
            Box {
                // The keyboard's way into the pane, out of sight: what is
                // typed shows where the agent draws it, on its own screen.
                BasicTextField(
                    keyField,
                    ::fieldChanged,
                    Modifier.size(1.dp).alpha(0f)
                        .focusRequester(focus)
                        .onFocusChanged { keyboardUp = it.isFocused }
                        .onPreviewKeyEvent { e ->
                            if (e.type != KeyEventType.KeyDown) return@onPreviewKeyEvent false
                            val name = when {
                                e.key == Key.Escape -> "esc"
                                e.key == Key.Tab -> if (e.isShiftPressed) "shift+tab" else "tab"
                                e.key == Key.DirectionUp -> "up"
                                e.key == Key.DirectionDown -> "down"
                                e.key == Key.DirectionLeft -> "left"
                                e.key == Key.DirectionRight -> "right"
                                e.key == Key.Enter || e.key == Key.NumPadEnter -> if (preedit.isEmpty()) "enter" else null
                                e.isCtrlPressed -> e.nativeKeyEvent.getUnicodeChar(0).takeIf { it > 0 }
                                    ?.let { ControlKey.herdrKey(it.toChar().toString()) }
                                else -> null
                            } ?: return@onPreviewKeyEvent false
                            press(listOf(name))
                            true
                        },
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.None, autoCorrectEnabled = false, imeAction = ImeAction.Send),
                    keyboardActions = KeyboardActions(onSend = { press(listOf("enter")) }),
                )
                // Up is the keyboard on screen: Back puts it away and leaves
                // the field focused, and the strip goes with it.
                if (stripShown) {
                    AgentKeyStrip(
                        ctrlArmed = ctrlArmed,
                        onCtrlArmedChange = { ctrlArmed = it },
                        ctrlLocked = ctrlLocked,
                        onCtrlLockedChange = { ctrlLocked = it },
                        keyboardUp = true,
                        onKeyboard = ::hideKeyboard,
                        onArm = { showKeyboard() },
                        onPaste = { clipboard.getText()?.text?.takeIf { it.isNotEmpty() }?.let(::paste) },
                        onText = ::typeSymbol,
                    ) { keys -> press(keys) }
                }
            }
        }
    }
}

/** `.defaultScrollAnchor(.bottomLeading, for: .sizeChanges)`, to go before
 *  `verticalScroll(state)`: when the page or the text changes height, the
 *  reader stays as far from the bottom as they were, in the same layout
 *  pass. A scroll offset is kept from the top, so a page the keyboard
 *  resized was drawn at the old offset first and pulled down a frame later
 *  by an effect; with the keyboard away the pane's short screen (as tall as
 *  the rows above the keyboard) sat at offset 0, and its own height coming
 *  back drew the first row at the top before the scroll back down — every
 *  keyboard up or down jumped to the top and scrolled back (X: @Orz_C). */
internal fun Modifier.keepsBottomOnResize(state: ScrollState): Modifier = layout { measurable, constraints ->
    val (wasMax, was) = Snapshot.withoutReadObservation { state.maxValue to state.value }
    // Measuring the scroll sets its new maxValue (and pulls a value past it back).
    val placeable = measurable.measure(constraints)
    Snapshot.withoutReadObservation {
        val newMax = state.maxValue
        if (newMax != wasMax) {
            // Not laid out yet (maxValue starts at Int.MAX_VALUE): the bottom.
            val want = if (wasMax == Int.MAX_VALUE) newMax else max(0, newMax - (wasMax - was))
            val now = state.value
            if (want != now) state.dispatchRawDelta((want - now).toFloat())
        }
    }
    layout(placeable.width, placeable.height) { placeable.place(0, 0) }
}

/** Leads the hidden field, so Backspace with nothing typed still edits it. */
private const val KEY_SENTINEL = "\u200B"

/** Keys a terminal agent needs that a phone keyboard lacks. */
@Composable
fun AgentKeyStrip(
    /** ⌃ is held for the next key (a strip key here, or a character typed
     *  in the field, which the screen intercepts). */
    ctrlArmed: Boolean,
    onCtrlArmedChange: (Boolean) -> Unit,
    /** ⌃ held for every key until tapped off: a second tap right after the
     *  first locks it, as on a terminal app's bar. */
    ctrlLocked: Boolean = false,
    onCtrlLockedChange: (Boolean) -> Unit = {},
    /** ⌃ was just armed: the screen puts the caret where the next
     *  character will be typed. */
    /** The keyboard is up; the key at the front puts it away or brings it up. */
    keyboardUp: Boolean = false,
    onKeyboard: () -> Unit = {},
    onArm: () -> Unit = {},
    /** The phone's clipboard, from the paste key at the end. */
    onPaste: () -> Unit = {},
    /** A symbol key: typed as text. */
    onText: (String) -> Unit = {},
    send: (List<String>) -> Unit,
) {
    // Symbols a shell needs that the phone keyboard keeps a layer or a long
    // press away (` is a common tmux prefix).
    val symbols = listOf("~", "/", "|", "-", "_", "`")
    var lastCtrlTap by remember { mutableLongStateOf(0L) }
    val held = ctrlArmed || ctrlLocked
    val keys = listOf(
        "esc" to listOf("esc"), "⌃C" to listOf("ctrl+c"), "⇧⇥" to listOf("shift+tab"), "⇥" to listOf("tab"),
        "↑" to listOf("up"), "↓" to listOf("down"), "←" to listOf("left"), "→" to listOf("right"), "⏎" to listOf("enter"), "⌫" to listOf("backspace"),
    )
    Row(Modifier.fillMaxWidth().padding(vertical = 2.dp), verticalAlignment = Alignment.CenterVertically) {
    // Pinned, outside the keys that scroll: always where the thumb left it.
    Box(
        Modifier.padding(start = Theme.Spacing.gutter, end = 6.dp)
            .floatingChrome(CircleShape)
            .pressable {
                Haptics.selection()
                onKeyboard()
            }
            .padding(horizontal = 12.dp, vertical = 8.dp)
            .widthIn(min = 22.dp)
            .semantics { contentDescription = if (keyboardUp) "Hide keyboard" else "Show keyboard" },
        contentAlignment = Alignment.Center,
    ) { Sym(if (keyboardUp) "keyboard.chevron.compact.down" else "keyboard", IosFont.footnote.medium, Theme.Text.primary) }
    Row(
        Modifier.weight(1f).horizontalScroll(rememberScrollState())
            .padding(end = Theme.Spacing.gutter),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Box(
            Modifier.floatingChrome(CircleShape, tint = if (held) Theme.accent else null)
                .pressable {
                    Haptics.selection()
                    val now = SystemClock.uptimeMillis()
                    when {
                        ctrlLocked -> { onCtrlLockedChange(false); onCtrlArmedChange(false) }
                        // A quick second tap holds it; a slow one lets go.
                        ctrlArmed -> if (now - lastCtrlTap < 350) onCtrlLockedChange(true) else onCtrlArmedChange(false)
                        else -> { onCtrlArmedChange(true); onArm() }
                    }
                    lastCtrlTap = now
                }
                .padding(horizontal = 12.dp, vertical = 8.dp)
                .widthIn(min = 22.dp)
                .semantics {
                    contentDescription = "Control"
                    stateDescription = if (ctrlLocked) "Locked" else if (ctrlArmed) "On" else "Off"
                },
            contentAlignment = Alignment.Center,
        ) {
            T("⌃", IosFont.footnote.monospaced.semibold, if (held) Theme.Palette.primaryForeground else Theme.Text.primary)
            // Held: a bar under the glyph, as a caps-lock light.
            if (ctrlLocked) {
                Box(
                    Modifier.align(Alignment.BottomCenter).offset(y = 5.dp)
                        .size(width = 10.dp, height = 2.dp)
                        .background(Theme.Palette.primaryForeground, CircleShape),
                )
            }
        }
        keys.forEach { (label, k) ->
            Box(
                Modifier.floatingChrome(CircleShape)
                    .pressable {
                        Haptics.impact(Haptics.Impact.Light)
                        val sent = if (held) k.map(ControlKey::withCtrl) else k
                        if (!ctrlLocked) onCtrlArmedChange(false)
                        send(sent)
                    }
                    .padding(horizontal = 12.dp, vertical = 8.dp)
                    .widthIn(min = 22.dp)
                    .semantics { contentDescription = label },
                contentAlignment = Alignment.Center,
            ) { T(label, IosFont.footnote.monospaced.medium, Theme.Text.primary) }
        }
        symbols.forEach { symbol ->
            Box(
                Modifier.floatingChrome(CircleShape)
                    .pressable {
                        Haptics.impact(Haptics.Impact.Light)
                        onText(symbol)
                    }
                    .padding(horizontal = 12.dp, vertical = 8.dp)
                    .widthIn(min = 22.dp)
                    .semantics { contentDescription = if (symbol == "`") "Backtick" else symbol },
                contentAlignment = Alignment.Center,
            ) { T(symbol, IosFont.footnote.monospaced.medium, Theme.Text.primary) }
        }
        Box(
            Modifier.floatingChrome(CircleShape, tint = Theme.accent)
                .pressable {
                    Haptics.impact(Haptics.Impact.Light)
                    onPaste()
                }
                .padding(horizontal = 12.dp, vertical = 8.dp)
                .widthIn(min = 22.dp)
                .semantics { contentDescription = "Paste" },
            contentAlignment = Alignment.Center,
        ) { Sym("doc.on.clipboard", IosFont.footnote.medium, Theme.Palette.primaryForeground) }
    }
    }
    // Gone with the page: nothing left to show it is held.
    val currentChange by rememberUpdatedState(onCtrlArmedChange)
    val currentLock by rememberUpdatedState(onCtrlLockedChange)
    DisposableEffect(Unit) { onDispose { currentChange(false); currentLock(false) } }
}

/** Accumulates Compose [PointerEventType.Scroll] deltas (negative = scroll up)
 *  into discrete terminal wheel turns while keeping sub-notch remainder for
 *  smooth trackpad scrolling. */
internal object AgentScreenWheel {
    fun step(carry: Float, deltaY: Float): Pair<Int, Float> {
        if (!deltaY.isFinite() || deltaY == 0f) return 0 to carry
        val next = carry + deltaY
        val turns = next.toInt()
        return turns to (next - turns)
    }
}

