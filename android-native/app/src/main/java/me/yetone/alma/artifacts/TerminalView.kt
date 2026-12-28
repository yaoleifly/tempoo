// The Terminal tab: the Mac's PTYs for this thread, mirrored on the phone.
// Each session is a socket to `/ws/terminal/<id>`; the Mac's output is fed
// to a terminal emulator (Termux's, drawn by our own grid renderer) and
// keystrokes go back as input. Sizing is tmux's: the phone reports the grid
// that fits its screen (`resize`), the server runs the PTY at the smallest
// grid any attached client asked for and tells everyone (`terminal_resize`),
// so lines wrap to the phone while it is looking and the Mac's own size
// comes back when it leaves. The emulator's grid is always the server's
// answer, never a guess from the phone's bounds.
//
// Two ways to type. Per key (the default): the emulator takes the keyboard
// and every key goes to the Mac as it is pressed, which is what vim, Tab
// completion and Ctrl-C need. Line input: a native field above the keyboard
// is edited on the phone with no round trips, and Return sends the line and
// "\r" as one `input` message, for slow links (Discord: ylorn).

package me.yetone.alma.artifacts

import me.yetone.alma.agents.ControlKey
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.WindowInsets
import android.annotation.SuppressLint
import android.content.Context
import android.content.Intent
import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.Rect
import android.graphics.Typeface
import android.net.Uri
import android.text.InputType
import android.view.ActionMode
import android.view.GestureDetector
import android.view.ScaleGestureDetector
import android.view.KeyEvent
import android.view.Menu
import android.view.MenuItem
import android.view.MotionEvent
import android.view.View
import android.view.inputmethod.BaseInputConnection
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputConnection
import android.view.inputmethod.InputMethodManager
import android.widget.OverScroller
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.DevFlags
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import com.termux.terminal.KeyHandler
import com.termux.terminal.TerminalEmulator
import com.termux.terminal.TerminalOutput
import com.termux.terminal.TerminalSession
import com.termux.terminal.TerminalSessionClient
import com.termux.terminal.TextStyle
import com.termux.terminal.WcWidth
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import me.yetone.alma.design.ContentUnavailable
import me.yetone.alma.design.Hairline
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Motion
import me.yetone.alma.design.ProminentButton
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.semibold
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import kotlin.math.abs
import kotlin.math.ceil
import kotlin.math.floor
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt
import me.yetone.alma.design.iosBottomSafeArea
import me.yetone.alma.support.sharedStateOf

/** What the Terminal tab shows and drives: a thread's workspace, or a
 *  herdr chat's dock (AgentDockModel), each with its own list of shells. */
interface TerminalSource {
    val workspaceMissing: Boolean
    val workspaceId: String?
    val terminalsLoaded: Boolean
    val terminals: List<TerminalSessionInfo>
    var activeTerminalId: String?
    val activeTerminal: TerminalSessionInfo?
    val api: AlmaApi?
    suspend fun loadTerminals()
    suspend fun createTerminal()
    suspend fun closeTerminal(id: String)
}

@Composable
fun TerminalTabView(ws: TerminalSource) {
    val scope = rememberCoroutineScope()
    LaunchedEffect(ws.workspaceId) { ws.loadTerminals() }
    Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        when {
            ws.workspaceMissing || ws.workspaceId == null -> Box(Modifier.fillMaxSize().iosBottomSafeArea(), contentAlignment = Alignment.Center) {
                ContentUnavailable(
                    "No project", "folder.badge.questionmark",
                    "This chat isn't in a project, so there is nowhere to open a terminal.",
                )
            }
            !ws.terminalsLoaded -> Box(Modifier.fillMaxSize().iosBottomSafeArea(), contentAlignment = Alignment.Center) { Spinner() }
            ws.terminals.isEmpty() -> Box(Modifier.fillMaxSize().iosBottomSafeArea(), contentAlignment = Alignment.Center) {
                ContentUnavailable("No terminals", "terminal", "Open one here and it opens on your computer too, in this project.") {
                    // Measured on iOS 26: a 113x28pt capsule with a 15pt regular
                    // label, in the accent's own foreground.
                    ProminentButton(radius = 14.dp, height = 28.dp, padding = 11.5.dp, onClick = {
                        Haptics.selection()
                        scope.launch { ws.createTerminal() }
                    }) {
                        T("New Terminal", IosFont.subheadline, Theme.Palette.primaryForeground)
                    }
                }
            }
            else -> Column(Modifier.fillMaxSize()) {
                Row(Modifier.fillMaxWidth().background(Theme.Surface.background), verticalAlignment = Alignment.CenterVertically) {
                    Box(Modifier.weight(1f)) {
                        WorkspaceTabStrip(
                            tabs = ws.terminals.map { StripTab(it.id, it.name, "terminal") },
                            activeId = ws.activeTerminal?.id ?: "",
                            onSelect = { ws.activeTerminalId = it },
                            onClose = { id -> scope.launch { ws.closeTerminal(id) } },
                            onAdd = { scope.launch { ws.createTerminal() } },
                        )
                    }
                    TerminalInputModeButton(Modifier.padding(end = Theme.Spacing.gutter))
                }
                Hairline()
                val session = ws.activeTerminal
                val api = ws.api
                if (session != null && api != null) {
                    key(session.id) {
                        Box(Modifier.weight(1f).fillMaxWidth()) { TerminalSessionView(session, api) }
                    }
                }
            }
        }
    }
}

// MARK: - One session

/** Where the line-input preference lives (a phone-wide choice, like the
 *  terminal's font and colours). */
object TerminalInput {
    const val lineModeKey = "terminal.lineInput"
    // Screenshot runs: ALMA_DEV_TERMINAL_LINE=1 starts in line input.
    private var stored by sharedStateOf(Defaults.bool(lineModeKey) || DevFlags.env("ALMA_DEV_TERMINAL_LINE") == "1")
    val lineMode: Boolean get() = stored

    fun setLineMode(on: Boolean) {
        stored = on
        Defaults.set(lineModeKey, on)
    }
}

/** The chip at the end of the session strip that switches between per-key
 *  typing and line input. */
@Composable
fun TerminalInputModeButton(modifier: Modifier = Modifier) {
    val lineMode = TerminalInput.lineMode
    Box(
        modifier.size(30.dp).clip(CircleShape).background(Theme.Surface.composer)
            .pressable {
                Haptics.selection()
                TerminalInput.setLineMode(!lineMode)
            }
            .semantics { contentDescription = "Line input"; stateDescription = if (lineMode) "On" else "Off" },
        contentAlignment = Alignment.Center,
    ) {
        Sym(if (lineMode) "text.cursor" else "keyboard", IosFont.footnote.semibold, if (lineMode) Theme.accent else Theme.Text.secondary)
    }
}

@Composable
fun TerminalSessionView(session: TerminalSessionInfo, api: AlmaApi) {
    val state = remember { TerminalSessionState() }
    val lineMode = TerminalInput.lineMode
    var seenMode by remember { mutableStateOf(lineMode) }
    LaunchedEffect(lineMode) {
        // A switch made by hand: put the keyboard where the typing now goes.
        if (lineMode == seenMode) return@LaunchedEffect
        seenMode = lineMode
        if (lineMode) state.wantsLineFocus = true else state.focusTerminal?.invoke()
    }
    LaunchedEffect(Unit) { state.devType() }
    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.BottomCenter) {
        // Per key, the host shrinks above the keyboard by itself
        // (imePadding): the grid stops above it, so the rows being typed into
        // are the rows on screen. With line input the bar rides the keyboard,
        // and the host simply ends above the bar.
        // Like the SwiftUI view, the grid stops at the bottom safe area (the
        // home indicator strip stays the page colour), not under it.
        val bottom = WindowInsets.ime.union(WindowInsets.navigationBars)
        Column(Modifier.fillMaxSize().windowInsetsPadding(bottom)) {
            TerminalHost(session, api, state, lineMode, Modifier.weight(1f).fillMaxWidth())
            if (lineMode) TerminalLineBar(state)
        }
        var shown by remember { mutableStateOf("") }
        state.note?.let { shown = it }
        AnimatedVisibility(
            visible = state.note != null,
            enter = fadeIn(androidx.compose.animation.core.tween(200, easing = me.yetone.alma.design.Motion.enter)),
            exit = fadeOut(androidx.compose.animation.core.tween(150, easing = me.yetone.alma.design.Motion.enter)),
            modifier = Modifier.windowInsetsPadding(bottom),
        ) {
            T(
                shown, IosFont.footnote, Theme.Text.secondary,
                modifier = Modifier.padding(bottom = 12.dp).clip(CircleShape).background(Theme.Surface.composer)
                    .padding(horizontal = 12.dp, vertical = 6.dp),
            )
        }
    }
}

class TerminalSessionState {
    /** "Session ended" / "Reconnecting…" shown over the grid. */
    var note: String? by mutableStateOf(null)
    /** Line input: what is typed on the phone and not sent yet. */
    var line: String by mutableStateOf("")
    /** Put the caret in the line field (the switch was turned on, or the
     *  grid was tapped while line input is on); the field clears it. */
    var wantsLineFocus: Boolean by mutableStateOf(false)
    /** ⌃ armed on the bar: the next character typed (or bar key) goes
     *  over as a Ctrl chord. */
    var ctrlArmed: Boolean by mutableStateOf(false)
    /** The session's input path (the same ordered queue the keys use);
     *  false when there is no socket to take it. */
    var send: ((String) -> Boolean)? = null
    /** Whether the Mac's program asked for application cursor keys. */
    var applicationCursor: (() -> Boolean)? = null
    var focusTerminal: (() -> Unit)? = null
    var devKey: ((String) -> Unit)? = null

    /** The whole line and its Return, as one message. An empty line is
     *  just the Return. */
    fun submitLine() {
        if (send?.invoke(line + "\r") == true) line = ""
    }

    fun press(key: TerminalKey) {
        if (ctrlArmed) {
            ctrlArmed = false
            when (key) {
                // Ctrl-arrow: xterm's modifier 5 (word left/right in a shell).
                TerminalKey.Left, TerminalKey.Up, TerminalKey.Down, TerminalKey.Right -> {
                    send?.invoke("\u001b[1;5" + key.sequence(false).last())
                    return
                }
                // Ctrl-` is the same chord the keyboard's ` makes while armed.
                TerminalKey.Backtick -> {
                    control("`")
                    return
                }
                else -> {}
            }
        }
        when (key) {
            // Tab completes what has been typed so far: it goes with the line.
            TerminalKey.Tab -> if (send?.invoke(line + "\t") == true) line = ""
            // A literal ` (a common tmux prefix), after what has been typed.
            TerminalKey.Backtick -> if (send?.invoke(line + "`") == true) line = ""
            // Ctrl-C drops the line, as the shell would.
            TerminalKey.Interrupt -> if (send?.invoke("\u0003") == true) line = ""
            else -> send?.invoke(key.sequence(applicationCursor?.invoke() ?: false))
        }
    }

    /** A character typed while ⌃ is armed: its control byte goes straight
     *  out (Ctrl-B is 0x02, the tmux prefix), the field never gets it.
     *  One with no control form is sent as typed. */
    fun control(ch: String) {
        ctrlArmed = false
        val b = ControlKey.byte(ch)
        send?.invoke(if (b != null) b.toChar().toString() else ch)
    }

    /** ALMA_DEV_TERMINAL_TYPE: type this once the socket is up, through
     *  the field (line input) or the emulator's own key path (per key). */
    suspend fun devType() {
        val text = DevFlags.env("ALMA_DEV_TERMINAL_TYPE")?.takeIf { it.isNotEmpty() } ?: return
        delay(2500)
        if (TerminalInput.lineMode) {
            line = text
            delay(3000)
            submitLine()
        } else {
            for (ch in text) {
                devKey?.invoke(ch.toString())
                delay(60)
            }
            devKey?.invoke("\n")
        }
    }
}

/** The keys line input still sends straight away. */
enum class TerminalKey(val label: String, val symbol: String?, val accessibilityName: String) {
    Escape("esc", null, "Escape"),
    Backtick("`", null, "Backtick"),
    Tab("tab", null, "Tab"),
    Interrupt("⌃C", null, "Control C"),
    Left("←", "arrow.left", "Left arrow"),
    Up("↑", "arrow.up", "Up arrow"),
    Down("↓", "arrow.down", "Down arrow"),
    Right("→", "arrow.right", "Right arrow");

    fun sequence(applicationCursor: Boolean): String = when (this) {
        Escape -> "\u001b"
        Backtick -> "`"
        Tab -> "\t"
        Interrupt -> "\u0003"
        Left -> if (applicationCursor) "\u001bOD" else "\u001b[D"
        Up -> if (applicationCursor) "\u001bOA" else "\u001b[A"
        Down -> if (applicationCursor) "\u001bOB" else "\u001b[B"
        Right -> if (applicationCursor) "\u001bOC" else "\u001b[C"
    }
}

/** Line input's bar: the keys that cannot wait for a line, then the field
 *  and its send button. The Screen tab's keyboard bar, for a shell. */
@Composable
private fun TerminalLineBar(state: TerminalSessionState) {
    val focus = remember { FocusRequester() }
    LaunchedEffect(state.wantsLineFocus) {
        if (!state.wantsLineFocus) return@LaunchedEffect
        runCatching { focus.requestFocus() }
        state.wantsLineFocus = false
    }
    Column(Modifier.fillMaxWidth().background(Theme.Surface.background)) {
        Hairline(color = Theme.Surface.separator)
        Row(
            Modifier.fillMaxWidth().horizontalScroll(rememberScrollState())
                .padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 8.dp, bottom = 2.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            val armed = state.ctrlArmed
            Box(
                Modifier.height(30.dp).widthIn(min = 50.dp)
                    .clip(RoundedCornerShape(8.dp)).background(if (armed) Theme.accent else Theme.Surface.composer)
                    .pressable {
                        Haptics.selection()
                        state.ctrlArmed = !state.ctrlArmed
                        if (state.ctrlArmed) state.wantsLineFocus = true
                    }
                    .padding(horizontal = 8.dp)
                    .semantics {
                        contentDescription = "Control"
                        stateDescription = if (armed) "On" else "Off"
                    },
                contentAlignment = Alignment.Center,
            ) {
                T("⌃", IosFont.footnote.semibold, if (armed) Theme.Palette.primaryForeground else Theme.Text.primary)
            }
            TerminalKey.entries.forEach { k ->
                Box(
                    Modifier.height(30.dp).widthIn(min = 50.dp)
                        .clip(RoundedCornerShape(8.dp)).background(Theme.Surface.composer)
                        .pressable {
                            Haptics.selection()
                            state.press(k)
                        }
                        .padding(horizontal = 8.dp)
                        .semantics { contentDescription = k.accessibilityName },
                    contentAlignment = Alignment.Center,
                ) {
                    val sym = k.symbol
                    if (sym != null) Sym(sym, IosFont.footnote.medium, Theme.Text.primary)
                    else T(k.label, IosFont.footnote.medium, Theme.Text.primary)
                }
            }
        }
        Row(
            Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            val textColor = Theme.Text.primary
            val style = IosFont.subheadline.copy(fontFamily = FontFamily.Monospace, color = textColor)
            BasicTextField(
                state.line,
                { now ->
                    // One keystroke while ⌃ is armed is the chord's (not a paste).
                    val ch = if (state.ctrlArmed) ControlKey.typedCharacter(state.line, now) else null
                    if (ch != null) state.control(ch) else state.line = now
                },
                Modifier.weight(1f).height(36.dp).clip(CircleShape).background(Theme.Surface.composer)
                    .focusRequester(focus)
                    .onPreviewKeyEvent { e ->
                        // A hardware keyboard's Ctrl-C, Tab, Esc and Up/Down
                        // reach the shell; Left/Right stay in the field to
                        // edit the line. Backspace in an empty field deletes
                        // on the Mac's line.
                        if (e.type != KeyEventType.KeyDown) return@onPreviewKeyEvent false
                        when {
                            e.isCtrlPressed && e.key == Key.C -> { state.press(TerminalKey.Interrupt); true }
                            e.key == Key.Tab -> { state.press(TerminalKey.Tab); true }
                            e.key == Key.Escape -> { state.press(TerminalKey.Escape); true }
                            e.key == Key.DirectionUp -> { state.press(TerminalKey.Up); true }
                            e.key == Key.DirectionDown -> { state.press(TerminalKey.Down); true }
                            e.key == Key.Backspace && state.line.isEmpty() -> { state.send?.invoke("\u007f"); true }
                            e.key == Key.Enter || e.key == Key.NumPadEnter -> { state.submitLine(); true }
                            else -> false
                        }
                    }
                    .semantics { contentDescription = "terminal.lineField" },
                textStyle = style,
                cursorBrush = SolidColor(Theme.accent),
                singleLine = true,
                // Nothing "smart" rewrites a command, and Send keeps the keyboard up.
                keyboardOptions = KeyboardOptions(
                    capitalization = KeyboardCapitalization.None,
                    autoCorrectEnabled = false,
                    imeAction = ImeAction.Send,
                ),
                keyboardActions = KeyboardActions(onSend = { state.submitLine() }),
                decorationBox = { inner ->
                    Box(Modifier.padding(horizontal = 12.dp), contentAlignment = Alignment.CenterStart) {
                        if (state.line.isEmpty()) T("Type a command", style, Sys.tertiaryLabel, maxLines = 1)
                        inner()
                    }
                },
            )
            Box(
                Modifier.size(36.dp)
                    .pressable {
                        Haptics.impact(Haptics.Impact.Light)
                        state.submitLine()
                    }
                    .semantics { contentDescription = "Send line" },
                contentAlignment = Alignment.Center,
            ) {
                val empty = state.line.isEmpty()
                Sym(if (empty) "return" else "arrow.up.circle.fill", IosFont.body.medium, if (empty) Theme.Text.primary else Theme.accent)
            }
        }
    }
}

/** Hosts the emulator. The grid is the server's (the session's at first,
 *  then every `terminal_resize`); the host reports the grid its bounds fit
 *  and pans only while the server's is still wider. */
@Composable
private fun TerminalHost(session: TerminalSessionInfo, api: AlmaApi, state: TerminalSessionState, lineMode: Boolean, modifier: Modifier) {
    val dark = LocalDark.current
    val schemeTick = TerminalScheme.changed
    val fontTick = TerminalFont.changed
    val scheme = remember(dark, schemeTick) { TerminalScheme.resolved(dark) }
    val face = remember(fontTick) { TerminalFont.current }
    val textSize = me.yetone.alma.agents.AgentScreenPrefs.fontSize.toFloat()
    val scope = rememberCoroutineScope()
    val coordinator = remember(session.id) { TerminalCoordinator(scope) }
    DisposableEffect(coordinator) { onDispose { coordinator.disconnect() } }
    AndroidView(
        factory = { ctx ->
            TerminalHostView(ctx, session.cols, session.rows).also { v ->
                v.applyTextSize(textSize)
                v.applyFace(face)
                v.applyScheme(scheme)
                v.lineMode = lineMode
                coordinator.attach(v)
                coordinator.connect(session.id, api, state)
                state.send = { text -> coordinator.sendInput(text) }
                state.applicationCursor = { v.emulator.isCursorKeysApplicationMode }
                state.focusTerminal = {
                    v.lineMode = false
                    v.showKeyboard()
                }
                // A tap on the grid while line input is on asks for the field.
                v.onWantsKeys = { state.wantsLineFocus = true }
                state.devKey = { v.devInsert(it) }
            }
        },
        update = { v ->
            // The session snapshot's grid is only the first frame; the
            // socket has the live one.
            v.applyTextSize(textSize)
            v.applyFace(face)
            v.applyScheme(scheme)
            v.lineMode = lineMode
        },
        modifier = modifier,
    )
}

private class TerminalCoordinator(private val scope: CoroutineScope) {
    private var host: TerminalHostView? = null
    private var socket: BackendSocket? = null
    private var loop: Job? = null
    private var ended = false
    /** The grid the phone fits, last reported (and re-sent on reconnect). */
    private var fit: Pair<Int, Int>? = null
    private var fitDebounce: Job? = null
    /** Keystrokes go out in the order they were typed: one queue, drained
     *  by one sender, never a send per key (those interleave). Keys typed
     *  while a send is in flight leave together in the next one, still in
     *  order: one message per key, each waiting for the last, paced typing
     *  at a key per round trip, and on a slow link five seconds of typing
     *  came out a character at a time long after (Discord: ylorn). */
    private class Outgoing(val socket: BackendSocket, val text: String, val input: String?)
    private val outbox = Channel<Outgoing>(Channel.UNLIMITED)
    private var sender: Job? = null

    fun attach(v: TerminalHostView) {
        host = v
        v.onFit = { cols, rows -> fitChanged(cols, rows) }
        v.onInput = { sendInput(it) }
        v.onBell = { Haptics.impact(Haptics.Impact.Light) }
        v.onOpenLink = { link ->
            try {
                v.context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(link)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            } catch (_: Throwable) {}
        }
    }

    /** The bounds settled on a new grid (rotation, keyboard, font): report
     *  it once the layout passes stop, in the input order. */
    private fun fitChanged(cols: Int, rows: Int) {
        val f = fit
        if (f != null && f.first == cols && f.second == rows) return
        fit = cols to rows
        fitDebounce?.cancel()
        fitDebounce = scope.launch {
            delay(150)
            val now = fit ?: return@launch
            sendResize(now.first, now.second)
        }
    }

    private fun sendResize(cols: Int, rows: Int) {
        val s = socket ?: return
        if (ended) return
        outbox.trySend(Outgoing(s, JsonValue.of("type" to "resize", "cols" to cols, "rows" to rows).text, null))
    }

    fun sendInput(text: String): Boolean {
        val s = socket ?: return false
        if (ended) return false
        outbox.trySend(Outgoing(s, "", text))
        return true
    }

    fun connect(sessionId: String, api: AlmaApi, state: TerminalSessionState) {
        sender = scope.launch {
            suspend fun put(s: BackendSocket, text: String) {
                try { s.send(text) } catch (e: CancellationException) { throw e } catch (_: Throwable) {}
            }
            var held: Outgoing? = null
            while (isActive) {
                val first = held ?: outbox.receiveCatching().getOrNull() ?: break
                held = null
                if (first.input == null) { put(first.socket, first.text); continue }
                // Everything typed since the last send went out, as one message.
                val batch = StringBuilder(first.input)
                while (true) {
                    val next = outbox.tryReceive().getOrNull() ?: break
                    if (next.input != null && next.socket === first.socket) batch.append(next.input)
                    else { held = next; break }
                }
                put(first.socket, JsonValue.of("type" to "input", "data" to batch.toString()).text)
            }
        }
        loop = scope.launch {
            var attempt = 0
            while (isActive) {
                if (ended) return@launch
                try {
                    val s = api.backend.socket("/ws/terminal/$sessionId")
                    socket = s
                    attempt = 0
                    fit?.let { sendResize(it.first, it.second) }
                    for (m in s.messages) {
                        val text = (m as? SocketMessage.Text)?.text ?: continue
                        val json = JsonValue.parse(text) ?: continue
                        handle(json, state)
                        if (ended) return@launch
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Throwable) {
                    // fall through to the retry below
                }
                socket = null
                if (!isActive || ended) return@launch
                attempt += 1
                // The relay drops the phone's sockets each time the Mac's
                // own link to it blips, and they are back in seconds: the
                // first quick redials go unannounced.
                if (attempt > 2) state.note = "Reconnecting…"
                delay(if (attempt == 1) 300L else min(8, attempt) * 1000L)
            }
        }
    }

    fun disconnect() {
        loop?.cancel()
        loop = null
        sender?.cancel()
        sender = null
        socket?.let { s -> CoroutineScope(Dispatchers.IO).launch { try { s.close() } catch (_: Throwable) {} } }
        socket = null
    }

    private fun handle(json: JsonValue, state: TerminalSessionState) {
        when (json["type"]?.string) {
            "terminal_output" -> {
                val data = json["data"]?.string
                if (!data.isNullOrEmpty()) host?.mirrorFeed(data)
                if (state.note != null) state.note = null
            }
            "terminal_resize" -> {
                val cols = json["cols"]?.int
                val rows = json["rows"]?.int
                if (cols != null && rows != null && cols >= 2 && rows >= 1) host?.setGrid(cols, rows)
            }
            "terminal_exit" -> {
                ended = true
                val code = json["exitCode"]?.int
                state.note = code?.let { "Session ended (exit $it)" } ?: "Session ended"
            }
            "terminal_killed" -> {
                ended = true
                state.note = "Session ended"
            }
            "error" -> {
                ended = true
                state.note = json["error"]?.string ?: "Terminal unavailable"
            }
        }
    }
}

// MARK: - The emulator view

/** Each character's width in a paint, asked of the font once: a screen of
 *  text is thousands of characters, and every step of a scroll draws them
 *  all. [clear] when the paint takes another font or size. */
internal class CharWidths(private val paint: Paint) {
    private val pages = arrayOfNulls<FloatArray>(0x110000 shr 8)

    fun clear() = pages.fill(null)

    /** The width of [cp], which is the [count] chars of [text] at [index]. */
    fun of(cp: Int, text: CharArray, index: Int, count: Int): Float {
        val page = pages[cp shr 8] ?: FloatArray(256) { Float.NaN }.also { pages[cp shr 8] = it }
        val known = page[cp and 0xff]
        if (!known.isNaN()) return known
        return paint.measureText(text, index, count).also { page[cp and 0xff] = it }
    }
}

/**
 * The emulator laid out at the server's grid, drawn cell by cell, and the
 * grid the bounds fit reported up. A server grid wider (or taller) than the
 * fit pans; above the live screen the scrollback scrolls. Keystrokes from
 * the software or a hardware keyboard go up as the bytes a terminal sends.
 */
@SuppressLint("ViewConstructor")
internal class TerminalHostView(context: Context, cols: Int, rows: Int) : View(context) {
    /** The grid the phone fits changed; the coordinator reports it. */
    var onFit: ((Int, Int) -> Unit)? = null
    var onInput: ((String) -> Unit)? = null
    var onBell: (() -> Unit)? = null
    var onOpenLink: ((String) -> Unit)? = null
    /** Line input is on: the keyboard belongs to the line field, and a tap
     *  that would have given it to the emulator asks for the field instead. */
    var lineMode = false
        set(value) {
            val was = field
            field = value
            if (value && !was && isFocused) {
                clearFocus()
                (context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager)?.hideSoftInputFromWindow(windowToken, 0)
            }
        }
    var onWantsKeys: (() -> Unit)? = null

    private var cols = cols
    private var rows = rows
    private val density = resources.displayMetrics.density
    private val inset = 8 * density
    /** The terminals' text size in points (TerminalTextSize), shared with an
     *  agent's screen; the grid adapts to the screen at it. A pinch sets it. */
    private var textSizePt = me.yetone.alma.agents.TerminalTextSize.STANDARD.toFloat()
    private val fontSize get() = textSizePt * density
    /** The size the pinch started from, while one is going on. */
    private var pinchBase: Float? = null
    private var pinchScale = 1f
    /** A pinch happened in this touch: the rest of it is the pinch's. */
    private var pinchedThisTouch = false
    private var lastFit: Pair<Int, Int>? = null

    private var face: TerminalFont? = null
    private var regular: Typeface = Typeface.MONOSPACE
    private var bold: Typeface = Typeface.create(Typeface.MONOSPACE, Typeface.BOLD)
    private val textPaint = Paint(Paint.ANTI_ALIAS_FLAG or Paint.SUBPIXEL_TEXT_FLAG).apply { textSize = fontSize; typeface = regular }
    private val fillPaint = Paint()
    private val widths = CharWidths(textPaint)
    private var cellW = 1f
    private var cellH = 1f
    private var ascent = 0f

    private var scheme: TerminalScheme = TerminalScheme.alma(false)

    /** Only what the phone itself asked for (mouse reports, a paste) goes up
     *  through the emulator's output. */
    private var forwardWrites = false

    private val output = object : TerminalOutput() {
        override fun write(data: ByteArray?, offset: Int, count: Int) {
            // Replies the emulator generates on its own (device attributes,
            // cursor reports, colour queries) are the Mac's terminal's to
            // give. Mirrored here they would be typed into the shell as a
            // second answer. Only keystrokes go up.
            if (!forwardWrites || data == null) return
            onInput?.invoke(String(data, offset, count, Charsets.UTF_8))
        }
        override fun titleChanged(oldTitle: String?, newTitle: String?) {}
        override fun onCopyTextToClipboard(text: String?) { if (text != null) Pasteboard.string = text }
        override fun onPasteTextFromClipboard() {}
        override fun onBell() { onBell?.invoke() }
        override fun onColorsChanged() { invalidate() }
    }

    private val client = object : TerminalSessionClient {
        override fun onTextChanged(changedSession: TerminalSession) {}
        override fun onTitleChanged(changedSession: TerminalSession) {}
        override fun onSessionFinished(finishedSession: TerminalSession) {}
        override fun onCopyTextToClipboard(session: TerminalSession, text: String?) {}
        override fun onPasteTextFromClipboard(session: TerminalSession?) {}
        override fun onBell(session: TerminalSession) {}
        override fun onColorsChanged(session: TerminalSession) {}
        override fun onTerminalCursorStateChange(state: Boolean) {}
        override fun setTerminalShellPid(session: TerminalSession, pid: Int) {}
        override fun getTerminalCursorStyle(): Int? = TerminalEmulator.TERMINAL_CURSOR_STYLE_BLOCK
        override fun logError(tag: String?, message: String?) {}
        override fun logWarn(tag: String?, message: String?) {}
        override fun logInfo(tag: String?, message: String?) {}
        override fun logDebug(tag: String?, message: String?) {}
        override fun logVerbose(tag: String?, message: String?) {}
        override fun logStackTraceWithMessage(tag: String?, message: String?, e: Exception?) {}
        override fun logStackTrace(tag: String?, e: Exception?) {}
    }

    /** Images (Sixel, iTerm2) are cut into cells of this many pixels: a
     *  picture as wide as N cells of text takes N columns. */
    private val cellPxW get() = max(1, cellW.roundToInt())
    private val cellPxH get() = max(1, cellH.roundToInt())

    val emulator = TerminalEmulator(output, cols, rows, cellPxW, cellPxH, 2000, client)
    private val bitmapSrc = Rect()
    private val bitmapDst = android.graphics.RectF()
    private val bitmapPaint = Paint(Paint.FILTER_BITMAP_FLAG)

    // Scrolling: x pans a grid wider than the view; y below zero is the
    // scrollback, above zero pans a grid taller than the view.
    private var scrollXPx = 0f
    private var scrollYPx = 0f
    private val scroller = OverScroller(context)
    private var wheelCarry = 0f
    /** A vertical swipe turns the program's wheel, not the scrollback. */
    private val swipeIsWheel get() = emulator.isMouseTrackingActive || emulator.isAlternateBufferActive

    // Selection, in (column, external row).
    private var selecting = false
    private var selA: Pair<Int, Int>? = null
    private var selB: Pair<Int, Int>? = null
    private var actionMode: ActionMode? = null

    init {
        isFocusable = true
        isFocusableInTouchMode = true
        measureCell()
    }

    // MARK: Grid and font

    fun setGrid(cols: Int, rows: Int) {
        if (cols == this.cols && rows == this.rows) return
        this.cols = cols
        this.rows = rows
        // Not a reset: the modes the Mac's program set (cursor keys, alt
        // screen) stay; the PTY already got the real resize from the server.
        emulator.resize(cols, rows, cellPxW, cellPxH)
        clampScroll()
        invalidate()
    }

    fun applyFace(f: TerminalFont) {
        if (f == face) return
        face = f
        regular = f.typeface(context)
        bold = f.boldTypeface(context)
        textPaint.typeface = regular
        measureCell()
        refit()
        invalidate()
    }

    /** Settings, or a pinch on an agent's screen, set another size. */
    fun applyTextSize(pt: Float) {
        if (pinchBase != null) return
        setTextSize(pt, report = true)
    }

    /** The grid that fits at the new size is asked of the Mac once the
     *  fingers lift, not at every step of a pinch. */
    private fun setTextSize(pt: Float, report: Boolean) {
        if (pt == textSizePt) return
        textSizePt = pt
        textPaint.textSize = fontSize
        measureCell()
        if (report) refit() else clampScroll()
        invalidate()
    }

    private val pinch = ScaleGestureDetector(context, object : ScaleGestureDetector.SimpleOnScaleGestureListener() {
        override fun onScaleBegin(detector: ScaleGestureDetector): Boolean {
            pinchBase = textSizePt
            pinchScale = 1f
            return true
        }
        override fun onScale(detector: ScaleGestureDetector): Boolean {
            val base = pinchBase ?: return false
            pinchScale *= detector.scaleFactor
            setTextSize(me.yetone.alma.agents.TerminalTextSize.pinched(base.toDouble(), pinchScale.toDouble()).toFloat(), report = false)
            return true
        }
        override fun onScaleEnd(detector: ScaleGestureDetector) {
            pinchBase = null
            me.yetone.alma.agents.AgentScreenPrefs.updateFontSize(textSizePt.toDouble())
            Haptics.selection()
            refit()
        }
    })

    /** Paints the scheme: page colours, caret, selection and the 16-colour
     *  palette the Mac's terminal shows for the same theme. */
    fun applyScheme(s: TerminalScheme) {
        if (s.id == scheme.id) return
        scheme = s
        invalidate()
    }

    /** The cell for this font size: the advance of "W" and the line
     *  height, each rounded to the pixel grid. */
    private fun measureCell() {
        textPaint.typeface = regular
        widths.clear()
        val fm = textPaint.fontMetrics
        cellW = max(1f, textPaint.measureText("W").roundToInt().toFloat())
        cellH = max(1f, ceil(fm.descent - fm.ascent + fm.leading))
        ascent = ceil(-fm.ascent)
        // Same grid: resize only takes the cell's pixels for later images.
        emulator.resize(cols, rows, cellPxW, cellPxH)
    }

    override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
        super.onSizeChanged(w, h, oldw, oldh)
        refit()
    }

    private fun refit() {
        val availW = width - inset * 2
        val availH = height - inset * 2
        if (availW <= 0 || availH <= 0) return
        // What this screen fits, for the server to run the PTY at (or
        // smaller, if someone else attached fits less).
        val fit = max(2, (availW / cellW).toInt()) to max(1, (availH / cellH).toInt())
        if (pinchBase == null && lastFit != fit) {
            lastFit = fit
            onFit?.invoke(fit.first, fit.second)
        }
        clampScroll()
    }

    /** Feed Mac output, keep a reader scrolled into the scrollback where
     *  they were, and re-pin the offset when `clear` (ESC[3J) trimmed the
     *  scrollback under it. */
    fun mirrorFeed(text: String) {
        val bytes = text.toByteArray(Charsets.UTF_8)
        emulator.append(bytes, bytes.size)
        val scrolled = emulator.scrollCounter
        emulator.clearScrollCounter()
        if (scrolled != 0) {
            if (scrollYPx < 0) scrollYPx -= scrolled * cellH
            if (selA != null) {
                selA = selA?.let { it.first to it.second - scrolled }
                selB = selB?.let { it.first to it.second - scrolled }
            }
        }
        clampScroll()
        invalidate()
    }

    private val gridW get() = cellW * cols
    private val gridH get() = cellH * rows
    private val maxScrollX get() = max(0f, gridW + inset * 2 - width)
    private val maxScrollY get() = max(0f, gridH + inset * 2 - height)
    private val minScrollY get() = -emulator.screen.activeTranscriptRows * cellH

    private fun clampScroll() {
        scrollXPx = scrollXPx.coerceIn(0f, maxScrollX)
        scrollYPx = scrollYPx.coerceIn(minScrollY, maxScrollY)
    }

    /** The row at the top of the grid, whole or in part. */
    private val topRow: Int
        get() = if (scrollYPx >= 0) 0 else floor(scrollYPx / cellH).toInt().coerceAtLeast(-emulator.screen.activeTranscriptRows)

    /** How far above the grid's top edge that row starts, in whole pixels:
     *  the scrollback follows the finger, it does not jump row by row. */
    private val rowShift: Float
        get() = (if (scrollYPx >= 0) -scrollYPx else topRow * cellH - scrollYPx).roundToInt().toFloat()

    // MARK: Drawing

    private fun color(index: Int): Int = when {
        index and 0xff000000.toInt() == 0xff000000.toInt() -> index
        index in 0..15 -> 0xff000000.toInt() or scheme.ansi[index]
        index == TextStyle.COLOR_INDEX_FOREGROUND || index == TextStyle.COLOR_INDEX_CURSOR -> 0xff000000.toInt() or scheme.foreground
        index == TextStyle.COLOR_INDEX_BACKGROUND -> 0xff000000.toInt() or scheme.background
        index in 0 until TextStyle.NUM_INDEXED_COLORS -> emulator.mColors.mCurrentColors[index]
        else -> 0xff000000.toInt() or scheme.foreground
    }

    override fun onDraw(canvas: Canvas) {
        val bg = 0xff000000.toInt() or scheme.background
        // Compose hosts views in an unclipped container: drawColor alone
        // painted the grid colour over the whole window, header included.
        canvas.clipRect(0, 0, width, height)
        canvas.drawColor(bg)
        canvas.save()
        val top = topRow
        val shift = rowShift
        canvas.translate(inset - scrollXPx, inset + if (top < 0) 0f else shift)
        canvas.clipRect(0f, 0f, gridW + 0.5f, gridH + 0.5f)
        val into = if (top < 0) shift else 0f
        val focused = isFocused
        val cursorVisible = emulator.shouldCursorBeVisible()
        val cursorRow = emulator.cursorRow
        val cursorCol = emulator.cursorCol
        val cursorStyle = emulator.cursorStyle
        val (s1, s2) = normalizedSelection() ?: (null to null)
        // Between two rows the top one shows in part, and one more below.
        for (r in 0 until if (into < 0f) rows + 1 else rows) {
            val ext = top + r
            val y = r * cellH + into
            val cx = if (cursorVisible && ext == cursorRow) cursorCol else -1
            var selX1 = -1
            var selX2 = -1
            if (s1 != null && s2 != null && ext in s1.second..s2.second) {
                selX1 = if (ext == s1.second) s1.first else 0
                selX2 = if (ext == s2.second) s2.first else cols - 1
            }
            drawRow(canvas, ext, y, cx, focused && cursorStyle == TerminalEmulator.TERMINAL_CURSOR_STYLE_BLOCK, selX1, selX2)
            if (cx >= 0) drawCaret(canvas, cx, y, focused, cursorStyle)
        }
        canvas.restore()
    }

    private fun drawRow(canvas: Canvas, ext: Int, y: Float, cursorX: Int, blockCursor: Boolean, selX1: Int, selX2: Int) {
        val screen = emulator.screen
        val row = screen.allocateFullLineIfNecessary(screen.externalToInternalRow(ext))
        val line = row.mText
        val used = row.spaceUsed
        val hasBitmaps = row.mHasTerminalBitmap
        var runStyle = 0L
        var runCursor = false
        var runSelected = false
        var runStartCol = -1
        var runStartIndex = 0
        var runMismatch = false
        var runMeasured = 0f
        var index = 0
        var column = 0
        while (column < cols) {
            if (index >= used) {
                // Past the text: a blank cell in the row's style.
                val style = row.getStyle(column)
                val insideCursor = cursorX == column && blockCursor
                val insideSelection = column in selX1..selX2 && selX1 >= 0
                if (runStartCol < 0 || style != runStyle || insideCursor != runCursor || insideSelection != runSelected || runMismatch) {
                    if (runStartCol >= 0) drawRun(canvas, line, runStartIndex, index - runStartIndex, runStartCol, column - runStartCol, runMeasured, y, runStyle, runCursor, runSelected)
                    runStyle = style; runCursor = insideCursor; runSelected = insideSelection
                    runStartCol = column; runStartIndex = index; runMismatch = false; runMeasured = 0f
                }
                column += 1
                continue
            }
            val ch = line[index]
            val high = Character.isHighSurrogate(ch) && index + 1 < used
            val charCount = if (high) 2 else 1
            val style = row.getStyle(column)
            if (hasBitmaps && TextStyle.isTerminalBitmap(style)) {
                // A cell of an image (Sixel, iTerm2): its slice of the
                // picture, not the placeholder character under it.
                if (runStartCol >= 0) drawRun(canvas, line, runStartIndex, index - runStartIndex, runStartCol, column - runStartCol, runMeasured, y, runStyle, runCursor, runSelected)
                runStartCol = -1
                drawBitmapCell(canvas, style, column, y, selX1 >= 0 && column in selX1..selX2)
                column += 1
                index += charCount
                continue
            }
            val cp = if (high) Character.toCodePoint(ch, line[index + 1]) else ch.code
            val w = max(1, WcWidth.width(cp))
            val insideCursor = blockCursor && (cursorX == column || (w == 2 && cursorX == column + 1))
            val insideSelection = selX1 >= 0 && column in selX1..selX2
            if (cp == KITTY_PLACEHOLDER) {
                // A cell of a picture sent the Kitty way (agy's avatars). The
                // emulator doesn't draw those, and no font has the
                // character: an empty cell, not a box with a "?".
                if (runStartCol >= 0) drawRun(canvas, line, runStartIndex, index - runStartIndex, runStartCol, column - runStartCol, runMeasured, y, runStyle, runCursor, runSelected)
                runStartCol = -1
                drawRun(canvas, line, index, 0, column, w, 0f, y, style, insideCursor, insideSelection)
                column += w
                index += charCount
                while (index < used && WcWidth.width(line, index) <= 0) {
                    index += if (Character.isHighSurrogate(line[index])) 2 else 1
                }
                continue
            }
            val measured = widths.of(cp, line, index, charCount)
            val mismatch = abs(measured / cellW - w) > 0.01f
            if (runStartCol < 0 || style != runStyle || insideCursor != runCursor || insideSelection != runSelected || mismatch || runMismatch) {
                if (runStartCol >= 0) drawRun(canvas, line, runStartIndex, index - runStartIndex, runStartCol, column - runStartCol, runMeasured, y, runStyle, runCursor, runSelected)
                runStyle = style; runCursor = insideCursor; runSelected = insideSelection
                runStartCol = column; runStartIndex = index; runMismatch = mismatch; runMeasured = 0f
            }
            runMeasured += measured
            column += w
            index += charCount
            // Combining marks ride on the cell before them.
            while (index < used && WcWidth.width(line, index) <= 0) {
                index += if (Character.isHighSurrogate(line[index])) 2 else 1
            }
        }
        if (runStartCol >= 0) {
            drawRun(canvas, line, runStartIndex, min(index, used) - runStartIndex, runStartCol, cols - runStartCol, runMeasured, y, runStyle, runCursor, runSelected)
        }
    }

    private fun drawBitmapCell(canvas: Canvas, style: Long, col: Int, y: Float, selected: Boolean) {
        val image = emulator.screen.getTerminalBitmap(style) ?: return
        val bitmap = image.bitmap ?: return
        val x = TextStyle.getTerminalBitmapX(style)
        val iy = TextStyle.getTerminalBitmapY(style)
        bitmapSrc.set(x * image.cellWidth, iy * image.cellHeight, (x + 1) * image.cellWidth, (iy + 1) * image.cellHeight)
        val left = col * cellW
        bitmapDst.set(left, y, left + cellW, y + cellH)
        canvas.drawBitmap(bitmap, bitmapSrc, bitmapDst, bitmapPaint)
        if (selected) {
            fillPaint.color = (0x80000000.toInt()) or (scheme.selectionColors().first and 0xffffff)
            canvas.drawRect(bitmapDst, fillPaint)
        }
    }

    private fun drawRun(
        canvas: Canvas, text: CharArray, start: Int, count: Int, col: Int, colCount: Int, measured: Float,
        y: Float, style: Long, cursor: Boolean, selected: Boolean,
    ) {
        var fgIndex = TextStyle.decodeForeColor(style)
        val bgIndex = TextStyle.decodeBackColor(style)
        val effect = TextStyle.decodeEffect(style)
        val isBold = effect and TextStyle.CHARACTER_ATTRIBUTE_BOLD != 0
        val italic = effect and TextStyle.CHARACTER_ATTRIBUTE_ITALIC != 0
        val underline = effect and TextStyle.CHARACTER_ATTRIBUTE_UNDERLINE != 0
        val strike = effect and TextStyle.CHARACTER_ATTRIBUTE_STRIKETHROUGH != 0
        val inverse = effect and TextStyle.CHARACTER_ATTRIBUTE_INVERSE != 0
        val invisible = effect and TextStyle.CHARACTER_ATTRIBUTE_INVISIBLE != 0
        val dim = effect and TextStyle.CHARACTER_ATTRIBUTE_DIM != 0
        if (isBold && fgIndex in 0..7) fgIndex += 8
        var fg = color(fgIndex)
        var bg = color(bgIndex)
        if (inverse != emulator.isReverseVideo) { val t = fg; fg = bg; bg = t }
        if (selected) {
            val (selBg, selFg) = scheme.selectionColors()
            bg = 0xff000000.toInt() or selBg
            fg = 0xff000000.toInt() or selFg
        }
        if (cursor) {
            // The caret: the foreground colour, the cell's text in the page colour.
            bg = 0xff000000.toInt() or scheme.foreground
            fg = 0xff000000.toInt() or scheme.background
        }
        if (invisible) fg = bg
        if (dim) {
            val a = 2f / 3f
            val r = ((fg shr 16 and 0xff) * a + (bg shr 16 and 0xff) * (1 - a)).toInt()
            val g = ((fg shr 8 and 0xff) * a + (bg shr 8 and 0xff) * (1 - a)).toInt()
            val b = ((fg and 0xff) * a + (bg and 0xff) * (1 - a)).toInt()
            fg = 0xff000000.toInt() or (r shl 16) or (g shl 8) or b
        }
        val left = col * cellW
        val right = left + colCount * cellW
        if (bg != (0xff000000.toInt() or scheme.background)) {
            fillPaint.color = bg
            canvas.drawRect(left, y, right, y + cellH, fillPaint)
        }
        if (count <= 0) return
        textPaint.color = fg
        textPaint.typeface = if (isBold) bold else regular
        textPaint.textSkewX = if (italic) -0.25f else 0f
        textPaint.isUnderlineText = underline
        textPaint.isStrikeThruText = strike
        val wanted = colCount * cellW
        val squeeze = measured > 0 && abs(measured - wanted) > 0.5f && measured > wanted
        if (squeeze) {
            canvas.save()
            canvas.scale(wanted / measured, 1f, left, y)
        }
        canvas.drawText(text, start, count, left, y + ascent, textPaint)
        if (squeeze) canvas.restore()
        textPaint.typeface = regular
        textPaint.textSkewX = 0f
        textPaint.isUnderlineText = false
        textPaint.isStrikeThruText = false
    }

    /** The caret shapes the block run does not cover: a hollow box while the
     *  view is not taking keys, a bar or an underline when the Mac asks. */
    private fun drawCaret(canvas: Canvas, col: Int, y: Float, focused: Boolean, style: Int) {
        val left = col * cellW
        fillPaint.color = 0xff000000.toInt() or scheme.foreground
        when (style) {
            TerminalEmulator.TERMINAL_CURSOR_STYLE_BAR -> canvas.drawRect(left, y, left + 2 * density, y + cellH, fillPaint)
            TerminalEmulator.TERMINAL_CURSOR_STYLE_UNDERLINE -> canvas.drawRect(left, y + cellH - 2 * density, left + cellW, y + cellH, fillPaint)
            else -> if (!focused) {
                fillPaint.style = Paint.Style.STROKE
                fillPaint.strokeWidth = density
                canvas.drawRect(left + density / 2, y + density / 2, left + cellW - density / 2, y + cellH - density / 2, fillPaint)
                fillPaint.style = Paint.Style.FILL
            }
        }
    }

    override fun onFocusChanged(gainFocus: Boolean, direction: Int, previouslyFocusedRect: Rect?) {
        super.onFocusChanged(gainFocus, direction, previouslyFocusedRect)
        invalidate()
    }

    // MARK: Touch

    /** (column, external row) under a point of the view. */
    private fun cellAt(x: Float, y: Float): Pair<Int, Int> {
        val gx = x - inset + scrollXPx
        val top = topRow
        val shift = rowShift
        val gy = y - inset - shift
        val col = (gx / cellW).toInt().coerceIn(0, cols - 1)
        val row = (gy / cellH).toInt().coerceIn(0, if (top < 0 && shift < 0f) rows else rows - 1)
        return col to top + row
    }

    private val gestures = GestureDetector(context, object : GestureDetector.SimpleOnGestureListener() {
        override fun onDown(e: MotionEvent): Boolean {
            scroller.forceFinished(true)
            wheelCarry = 0f
            return true
        }

        override fun onSingleTapUp(e: MotionEvent): Boolean {
            if (actionMode != null) { actionMode?.finish(); return true }
            val (col, row) = cellAt(e.x, e.y)
            linkAt(col, row)?.let { onOpenLink?.invoke(it); return true }
            if (emulator.isMouseTrackingActive) {
                withForwardedWrites {
                    emulator.sendMouseEvent(TerminalEmulator.MOUSE_LEFT_BUTTON, col + 1, (row - topRow + 1).coerceAtMost(rows), true)
                    emulator.sendMouseEvent(TerminalEmulator.MOUSE_LEFT_BUTTON, col + 1, (row - topRow + 1).coerceAtMost(rows), false)
                }
            }
            showKeyboard()
            return true
        }

        override fun onScroll(e1: MotionEvent?, e2: MotionEvent, distanceX: Float, distanceY: Float): Boolean {
            if (selecting) return true
            if (swipeIsWheel && distanceY != 0f && abs(distanceY) >= abs(distanceX)) {
                sendWheelDelta(distanceY, e2.x, e2.y)
                return true
            }
            scrollXPx += distanceX
            scrollYPx += distanceY
            clampScroll()
            invalidate()
            return true
        }

        override fun onFling(e1: MotionEvent?, e2: MotionEvent, velocityX: Float, velocityY: Float): Boolean {
            if (selecting || swipeIsWheel) return true
            scroller.fling(
                scrollXPx.toInt(), scrollYPx.toInt(), -velocityX.toInt(), -velocityY.toInt(),
                0, maxScrollX.toInt(), minScrollY.toInt(), maxScrollY.toInt(),
            )
            postInvalidateOnAnimation()
            return true
        }

        override fun onLongPress(e: MotionEvent) {
            val (col, row) = cellAt(e.x, e.y)
            val (a, b) = wordBounds(col, row)
            selA = a to row
            selB = b to row
            selecting = true
            performHapticFeedback(android.view.HapticFeedbackConstants.LONG_PRESS)
            invalidate()
        }
    })

    override fun computeScroll() {
        if (scroller.computeScrollOffset()) {
            scrollXPx = scroller.currX.toFloat()
            scrollYPx = scroller.currY.toFloat()
            clampScroll()
            postInvalidateOnAnimation()
        }
    }

    @SuppressLint("ClickableViewAccessibility")
    override fun onTouchEvent(event: MotionEvent): Boolean {
        if (event.actionMasked == MotionEvent.ACTION_DOWN) parent?.requestDisallowInterceptTouchEvent(true)
        if (selecting) {
            when (event.actionMasked) {
                MotionEvent.ACTION_MOVE -> {
                    selB = cellAt(event.x, event.y)
                    invalidate()
                    return true
                }
                MotionEvent.ACTION_UP -> {
                    selecting = false
                    showSelectionMenu()
                    return true
                }
                MotionEvent.ACTION_CANCEL -> {
                    selecting = false
                    clearSelection()
                    return true
                }
            }
        }
        // Two fingers size the text (X: @Orz_C): the scroll and taps let
        // go of the touch, and it stays the pinch's until the fingers lift.
        pinch.onTouchEvent(event)
        if (pinch.isInProgress || pinchedThisTouch) {
            if (!pinchedThisTouch) {
                pinchedThisTouch = true
                val cancel = MotionEvent.obtain(event).apply { action = MotionEvent.ACTION_CANCEL }
                gestures.onTouchEvent(cancel)
                cancel.recycle()
                scroller.forceFinished(true)
            }
            if (event.actionMasked == MotionEvent.ACTION_UP || event.actionMasked == MotionEvent.ACTION_CANCEL) pinchedThisTouch = false
            return true
        }
        return gestures.onTouchEvent(event) || super.onTouchEvent(event)
    }

    override fun onGenericMotionEvent(event: MotionEvent): Boolean {
        if (event.actionMasked == MotionEvent.ACTION_SCROLL) {
            val vscroll = event.getAxisValue(MotionEvent.AXIS_VSCROLL)
            val hscroll = event.getAxisValue(MotionEvent.AXIS_HSCROLL)
            if (vscroll != 0f || hscroll != 0f) {
                // Android AXIS_VSCROLL > 0 means scroll up (away from user),
                // which corresponds to negative distanceY / negative scrollYPx delta.
                val (dx, dy) = TerminalWheelScroll.deltaPx(hscroll, vscroll, cellW, cellH)
                if (swipeIsWheel && dy != 0f && abs(dy) >= abs(dx)) {
                    sendWheelDelta(dy, event.x, event.y)
                } else {
                    scroller.forceFinished(true)
                    scrollXPx += dx
                    scrollYPx += dy
                    clampScroll()
                    invalidate()
                }
                return true
            }
        }
        return super.onGenericMotionEvent(event)
    }

    private fun sendWheelDelta(distanceY: Float, x: Float, y: Float) {
        // A program that reads the mouse (vim, tmux, less) scrolls
        // itself; one on the alternate screen without the mouse (a
        // full-screen TUI) has no scrollback, and takes the wheel as
        // arrow keys, as a desktop terminal's alternate scroll sends.
        wheelCarry += distanceY
        val (col, row) = cellAt(x, y)
        while (abs(wheelCarry) >= cellH) {
            val up = wheelCarry < 0
            wheelCarry += if (up) cellH else -cellH
            if (emulator.isMouseTrackingActive) {
                withForwardedWrites {
                    emulator.sendMouseEvent(
                        if (up) TerminalEmulator.MOUSE_WHEELUP_BUTTON else TerminalEmulator.MOUSE_WHEELDOWN_BUTTON,
                        col + 1, (row - topRow + 1).coerceAtMost(rows), true,
                    )
                }
            } else {
                val app = emulator.isCursorKeysApplicationMode
                onInput?.invoke(if (up) (if (app) "\u001bOA" else "\u001b[A") else (if (app) "\u001bOB" else "\u001b[B"))
            }
        }
    }

    private inline fun withForwardedWrites(block: () -> Unit) {
        forwardWrites = true
        try { block() } finally { forwardWrites = false }
    }

    private fun charAt(col: Int, ext: Int): Char {
        val screen = emulator.screen
        val row = screen.allocateFullLineIfNecessary(screen.externalToInternalRow(ext))
        val i = row.findStartOfColumn(col)
        return if (i < row.spaceUsed) row.mText[i] else ' '
    }

    /** The run of non-blank cells around a column. */
    private fun wordBounds(col: Int, ext: Int): Pair<Int, Int> {
        if (charAt(col, ext).isWhitespace()) return col to col
        var a = col
        var b = col
        while (a > 0 && !charAt(a - 1, ext).isWhitespace()) a--
        while (b < cols - 1 && !charAt(b + 1, ext).isWhitespace()) b++
        return a to b
    }

    private val linkUrlRe = Regex("""(https?|file)://[^\s<>"'`]+""")

    private fun linkAt(col: Int, ext: Int): String? {
        val text = emulator.screen.getSelectedText(0, ext, cols - 1, ext) ?: return null
        for (m in linkUrlRe.findAll(text)) {
            if (col in m.range) return m.value.trimEnd('.', ',', ')', ']', ';', ':')
        }
        return null
    }

    // MARK: Selection

    private fun normalizedSelection(): Pair<Pair<Int, Int>, Pair<Int, Int>>? {
        val a = selA ?: return null
        val b = selB ?: return null
        return if (a.second < b.second || (a.second == b.second && a.first <= b.first)) a to b else b to a
    }

    private fun clearSelection() {
        selA = null
        selB = null
        invalidate()
    }

    private fun selectedText(): String? {
        val (a, b) = normalizedSelection() ?: return null
        return emulator.screen.getSelectedText(a.first, a.second, b.first, b.second)
    }

    private fun showSelectionMenu() {
        actionMode?.finish()
        actionMode = startActionMode(object : ActionMode.Callback2() {
            override fun onCreateActionMode(mode: ActionMode, menu: Menu): Boolean {
                menu.add(Menu.NONE, 1, 0, android.R.string.copy)
                menu.add(Menu.NONE, 2, 1, android.R.string.paste)
                return true
            }
            override fun onPrepareActionMode(mode: ActionMode, menu: Menu): Boolean = false
            override fun onActionItemClicked(mode: ActionMode, item: MenuItem): Boolean {
                when (item.itemId) {
                    1 -> selectedText()?.let { Pasteboard.string = it }
                    2 -> paste()
                }
                mode.finish()
                return true
            }
            override fun onDestroyActionMode(mode: ActionMode) {
                actionMode = null
                clearSelection()
            }
            override fun onGetContentRect(mode: ActionMode, view: View, outRect: Rect) {
                val (a, b) = normalizedSelection() ?: return
                val top = (a.second - topRow) * cellH + inset + rowShift
                val bottom = (b.second - topRow + 1) * cellH + inset + rowShift
                val left = if (a.second == b.second) a.first * cellW + inset - scrollXPx else inset - scrollXPx
                val right = if (a.second == b.second) (b.first + 1) * cellW + inset - scrollXPx else gridW + inset - scrollXPx
                outRect.set(left.toInt(), top.toInt(), right.toInt(), bottom.toInt())
            }
        }, ActionMode.TYPE_FLOATING)
    }

    private fun paste() {
        val text = Pasteboard.string ?: return
        if (text.isEmpty()) return
        withForwardedWrites { emulator.paste(text) }
    }

    // MARK: Keys

    fun showKeyboard() {
        if (lineMode) {
            onWantsKeys?.invoke()
            return
        }
        if (!isFocused) requestFocus()
        val imm = context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
        imm?.showSoftInput(this, 0)
    }

    /** DEBUG: type through the emulator's own key path. */
    fun devInsert(text: String) = sendText(text)

    private fun sendText(text: String) {
        if (text.isEmpty()) return
        onInput?.invoke(text.replace("\r\n", "\r").replace('\n', '\r'))
    }

    override fun onCheckIsTextEditor(): Boolean = true

    override fun onCreateInputConnection(outAttrs: EditorInfo): InputConnection {
        // No autocorrect, no capitals, no smart punctuation: what is typed
        // is what the shell gets.
        outAttrs.inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD or
            InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
        outAttrs.imeOptions = EditorInfo.IME_FLAG_NO_FULLSCREEN or EditorInfo.IME_FLAG_NO_EXTRACT_UI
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
                // backspace on the Mac.
                repeat(beforeLength) { sendKeyEvent(KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_DEL)) }
                return super.deleteSurroundingText(beforeLength, afterLength)
            }

            private fun flush() {
                val e = editable ?: return
                val s = e.toString()
                e.clear()
                sendText(s)
            }
        }
    }

    override fun onKeyDown(keyCode: Int, event: KeyEvent): Boolean {
        if (keyCode == KeyEvent.KEYCODE_BACK) return super.onKeyDown(keyCode, event)
        var keyMod = 0
        if (event.isCtrlPressed) keyMod = keyMod or KeyHandler.KEYMOD_CTRL
        if (event.isAltPressed) keyMod = keyMod or KeyHandler.KEYMOD_ALT
        if (event.isShiftPressed) keyMod = keyMod or KeyHandler.KEYMOD_SHIFT
        if (event.isNumLockOn) keyMod = keyMod or KeyHandler.KEYMOD_NUM_LOCK
        val code = KeyHandler.getCode(keyCode, keyMod, emulator.isCursorKeysApplicationMode, emulator.isKeypadApplicationMode)
        if (code != null) {
            onInput?.invoke(code)
            return true
        }
        val meta = event.metaState and (KeyEvent.META_CTRL_MASK or KeyEvent.META_ALT_MASK).inv()
        val uc = event.getUnicodeChar(meta)
        if (uc == 0 || uc and KeyCharacterMapCombining != 0) return super.onKeyDown(keyCode, event)
        var cp = uc
        if (event.isCtrlPressed) {
            cp = when (cp) {
                in 'a'.code..'z'.code -> cp - 'a'.code + 1
                in 'A'.code..'Z'.code -> cp - 'A'.code + 1
                ' '.code, '2'.code, '@'.code -> 0
                '['.code, '3'.code -> 27
                '\\'.code, '4'.code -> 28
                ']'.code, '5'.code -> 29
                '^'.code, '6'.code -> 30
                '_'.code, '7'.code, '/'.code -> 31
                '8'.code -> 127
                else -> cp
            }
        }
        val s = String(Character.toChars(cp))
        onInput?.invoke(if (event.isAltPressed) "\u001b$s" else s)
        return true
    }

    private companion object {
        /** Kitty's Unicode placeholder: the cell shows a piece of a picture. */
        const val KITTY_PLACEHOLDER = 0x10EEEE

        const val KeyCharacterMapCombining = android.view.KeyCharacterMap.COMBINING_ACCENT
    }
}

/** Converts Android [MotionEvent.AXIS_HSCROLL]/[MotionEvent.AXIS_VSCROLL]
 *  wheel deltas into pixel scroll deltas matching [GestureDetector.OnGestureListener.onScroll]
 *  (positive AXIS_VSCROLL scrolls up -> negative dy). */
internal object TerminalWheelScroll {
    const val LINES_PER_NOTCH = 3f

    fun deltaPx(hScroll: Float, vScroll: Float, cellW: Float, cellH: Float): Pair<Float, Float> =
        (hScroll * cellW * LINES_PER_NOTCH) to (-vScroll * cellH * LINES_PER_NOTCH)
}

