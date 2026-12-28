// Keys for the computer, the way a remote-desktop app does them: a
// hardware keyboard on the phone or tablet is the computer's keyboard
// (every key, shortcut and held-down repeat goes over, and the computer's
// own input method composes), and the software keyboard gets ⌘ ⌃ ⌥ ⇧ that
// stay held for the next key, plus the keys it lacks (F1–F12, Home/End, ⌦)
// and the common shortcuts one tap away. Mirrors ScreenKeys.swift.

package me.yetone.alma.artifacts

import android.content.res.Configuration
import android.view.KeyCharacterMap
import android.view.KeyEvent as AKeyEvent
import androidx.compose.animation.animateColorAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.ui.platform.testTag
import me.yetone.alma.support.L10n
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.foundation.focusable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.key.KeyEvent
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Motion
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.pressable
import me.yetone.alma.design.LocalReduceMotion
import androidx.compose.animation.core.AnimationSpec
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.ui.composed
import androidx.compose.ui.graphics.graphicsLayer
import kotlinx.coroutines.delay
import me.yetone.alma.design.medium
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics

// MARK: - Modifiers

enum class ScreenModifier(val spelling: String, val glyph: String, val title: String) {
    /** The logo key, by its own name: a Linux desktop's shortcuts are bound
     *  to it, while "cmd" sent there arrives as Ctrl. */
    Super("super", "Super", "Super"),
    Cmd("cmd", "⌘", "Command"),
    Ctrl("ctrl", "⌃", "Control"),
    Opt("opt", "⌥", "Option"),
    Shift("shift", "⇧", "Shift");

    /** Drawn as a word, no symbol: a wider key, a smaller size. */
    val isWord: Boolean get() = this == Super

    companion object {
        /** The first of the modifiers: ⌘, or Super on Linux. */
        fun main(platform: ScreenShortcutPlatform): ScreenModifier =
            if (platform == ScreenShortcutPlatform.Linux) Super else Cmd

        /** The modifiers offered for a computer, in the order of the keys. */
        fun on(platform: ScreenShortcutPlatform): List<ScreenModifier> = listOf(main(platform), Ctrl, Opt, Shift)
    }
}

/** Modifiers held from the keyboard bar. One tap holds a modifier for the
 *  next key; a second tap locks it until tapped again. */
data class ScreenModifiers(val state: Map<ScreenModifier, Hold> = emptyMap()) {
    enum class Hold { Once, Locked }

    val isActive: Boolean get() = state.isNotEmpty()
    val held: Set<ScreenModifier> get() = state.keys

    fun hold(m: ScreenModifier): Hold? = state[m]

    fun tap(m: ScreenModifier): ScreenModifiers = ScreenModifiers(
        when (state[m]) {
            null -> state + (m to Hold.Once)
            Hold.Once -> state + (m to Hold.Locked)
            Hold.Locked -> state - m
        },
    )

    /** A key went over: one-shot modifiers let go, locked ones stay. */
    fun consume(): ScreenModifiers = ScreenModifiers(state.filterValues { it == Hold.Locked })
}

// MARK: - Key names

/** The helper's key spelling ("cmd+shift+left", "f5", "a") — what
 *  `RemoteControl.key` on the Mac and `xdotoolKey` on Linux parse. */
object RemoteKeyMap {
    private val order = ScreenModifier.entries

    fun join(name: String, adding: Set<ScreenModifier>): String {
        if (adding.isEmpty()) return name
        val parts = name.split("+")
        val key = parts.last()
        val all = adding + parts.dropLast(1).mapNotNull(::modifierNamed)
        return (order.filter { it in all }.map { it.spelling } + key).joinToString("+")
    }

    private fun modifierNamed(s: String): ScreenModifier? = when (s.lowercase()) {
        "super", "win", "logo" -> ScreenModifier.Super
        "cmd", "command", "meta" -> ScreenModifier.Cmd
        "ctrl", "control" -> ScreenModifier.Ctrl
        "opt", "option", "alt" -> ScreenModifier.Opt
        "shift" -> ScreenModifier.Shift
        else -> null
    }

    private val shifted = mapOf(
        '!' to '1', '@' to '2', '#' to '3', '$' to '4', '%' to '5', '^' to '6', '&' to '7', '*' to '8',
        '(' to '9', ')' to '0', '_' to '-', '+' to '=', '{' to '[', '}' to ']', '|' to '\\', ':' to ';',
        '"' to '\'', '~' to '`', '<' to ',', '>' to '.', '?' to '/',
    )
    private val plain = "abcdefghijklmnopqrstuvwxyz0123456789-=[]\\;',./`".toSet()

    /** A typed character as a key press with `adding` held, or null for a
     *  character no key makes (CJK, emoji): that one is typed as text. */
    fun comboForCharacter(ch: Char, adding: Set<ScreenModifier>): String? {
        val mods = adding.toMutableSet()
        val key = when {
            ch == ' ' -> "space"
            ch == '\n' || ch == '\r' -> "Enter"
            ch == '\t' -> "Tab"
            ch in plain -> ch.toString()
            ch in 'A'..'Z' -> { mods += ScreenModifier.Shift; ch.lowercaseChar().toString() }
            shifted[ch] != null -> { mods += ScreenModifier.Shift; shifted.getValue(ch).toString() }
            else -> return null
        }
        return join(key, mods)
    }

    /** A hardware key event as a combo, or null for one with no meaning on
     *  its own (a bare modifier, Caps Lock). */
    fun combo(e: AKeyEvent): String? {
        val name = name(e.keyCode) ?: return null
        val mods = mutableSetOf<ScreenModifier>()
        if (e.isMetaPressed) mods += ScreenModifier.Cmd
        if (e.isCtrlPressed) mods += ScreenModifier.Ctrl
        if (e.isAltPressed) mods += ScreenModifier.Opt
        if (e.isShiftPressed) mods += ScreenModifier.Shift
        if (e.isCapsLockOn && name.length == 1 && name[0].isLetter()) mods += ScreenModifier.Shift
        return substitute(join(name, mods))
    }

    /** Shortcuts the tablet keeps for itself (app switching, search, the
     *  input language), sent from a neighbour the Mac rarely needs — the
     *  same stand-ins as on the iPad. */
    private val substitutes = mapOf(
        "opt+Tab" to "cmd+Tab",
        "opt+shift+Tab" to "cmd+shift+Tab",
        "cmd+ctrl+space" to "cmd+space",
    )

    fun substitute(combo: String): String = substitutes[combo] ?: combo

    fun name(code: Int): String? = when (code) {
        in AKeyEvent.KEYCODE_A..AKeyEvent.KEYCODE_Z -> ('a' + (code - AKeyEvent.KEYCODE_A)).toString()
        in AKeyEvent.KEYCODE_0..AKeyEvent.KEYCODE_9 -> (code - AKeyEvent.KEYCODE_0).toString()
        in AKeyEvent.KEYCODE_NUMPAD_0..AKeyEvent.KEYCODE_NUMPAD_9 -> (code - AKeyEvent.KEYCODE_NUMPAD_0).toString()
        in AKeyEvent.KEYCODE_F1..AKeyEvent.KEYCODE_F12 -> "f${code - AKeyEvent.KEYCODE_F1 + 1}"
        AKeyEvent.KEYCODE_ENTER, AKeyEvent.KEYCODE_NUMPAD_ENTER -> "Enter"
        AKeyEvent.KEYCODE_ESCAPE -> "Escape"
        AKeyEvent.KEYCODE_DEL -> "Backspace"
        AKeyEvent.KEYCODE_FORWARD_DEL -> "forwarddelete"
        AKeyEvent.KEYCODE_TAB -> "Tab"
        AKeyEvent.KEYCODE_SPACE -> "space"
        AKeyEvent.KEYCODE_MINUS, AKeyEvent.KEYCODE_NUMPAD_SUBTRACT -> "-"
        AKeyEvent.KEYCODE_EQUALS, AKeyEvent.KEYCODE_NUMPAD_EQUALS -> "="
        AKeyEvent.KEYCODE_LEFT_BRACKET -> "["
        AKeyEvent.KEYCODE_RIGHT_BRACKET -> "]"
        AKeyEvent.KEYCODE_BACKSLASH -> "\\"
        AKeyEvent.KEYCODE_SEMICOLON -> ";"
        AKeyEvent.KEYCODE_APOSTROPHE -> "'"
        AKeyEvent.KEYCODE_GRAVE -> "`"
        AKeyEvent.KEYCODE_COMMA, AKeyEvent.KEYCODE_NUMPAD_COMMA -> ","
        AKeyEvent.KEYCODE_PERIOD, AKeyEvent.KEYCODE_NUMPAD_DOT -> "."
        AKeyEvent.KEYCODE_SLASH, AKeyEvent.KEYCODE_NUMPAD_DIVIDE -> "/"
        AKeyEvent.KEYCODE_NUMPAD_MULTIPLY -> "shift+8"
        AKeyEvent.KEYCODE_NUMPAD_ADD -> "shift+="
        AKeyEvent.KEYCODE_MOVE_HOME -> "home"
        AKeyEvent.KEYCODE_MOVE_END -> "end"
        AKeyEvent.KEYCODE_PAGE_UP -> "pageup"
        AKeyEvent.KEYCODE_PAGE_DOWN -> "pagedown"
        AKeyEvent.KEYCODE_DPAD_UP -> "up"
        AKeyEvent.KEYCODE_DPAD_DOWN -> "down"
        AKeyEvent.KEYCODE_DPAD_LEFT -> "left"
        AKeyEvent.KEYCODE_DPAD_RIGHT -> "right"
        else -> null
    }

    /** A key from a physical keyboard, not the software keyboard (whose
     *  Backspace and Enter also arrive as key events). */
    fun isHardware(e: AKeyEvent): Boolean =
        e.deviceId != KeyCharacterMap.VIRTUAL_KEYBOARD && e.device?.isVirtual != true
}

/** A physical key down goes to the computer (the system repeats a held
 *  one); its key up is swallowed with it. Returns whether `e` was taken. */
internal fun forwardHardwareKey(e: KeyEvent, live: ScreenLiveModel): Boolean {
    val native = e.nativeKeyEvent
    if (!RemoteKeyMap.isHardware(native)) return false
    val combo = RemoteKeyMap.combo(native) ?: return false
    if (e.type == KeyEventType.KeyDown) {
        val paste = combo == "cmd+v" || combo == "ctrl+v"
        when {
            // ⌘V / Ctrl+V: this device's clipboard, pasted there once; with
            // no text here the computer pastes its own.
            paste && native.repeatCount > 0 -> Unit
            paste && live.pastePhoneClipboard() -> Unit
            native.repeatCount > 0 -> live.rawKey(combo)
            else -> live.key(combo)
        }
    }
    return true
}

/** True while a physical keyboard is attached. */
@Composable
internal fun hardwareKeyboardAttached(): Boolean {
    val c = LocalConfiguration.current
    return c.keyboard != Configuration.KEYBOARD_NOKEYS && c.hardKeyboardHidden == Configuration.HARDKEYBOARDHIDDEN_NO
}

/** Takes the hardware keyboard while the computer's screen is up and the
 *  typing field is not focused: a key pressed anywhere goes to the
 *  computer, not to the phone. Only claims focus with a keyboard attached,
 *  so it never brings up the software keyboard. */
@Composable
internal fun Modifier.screenHardwareKeys(live: ScreenLiveModel): Modifier {
    val requester = remember { FocusRequester() }
    val attached = hardwareKeyboardAttached()
    LaunchedEffect(attached, live.keysReclaim) {
        if (attached) runCatching { requester.requestFocus() }
    }
    return this
        .focusRequester(requester)
        .onPreviewKeyEvent { forwardHardwareKey(it, live) }
        .focusable()
}

// MARK: - Bar pieces

/** ⌘ ⌃ ⌥ ⇧ on the bar. Tinted while held for the next key; filled while
 *  locked. */
@Composable
internal fun ScreenModifierKey(live: ScreenLiveModel, modifier: ScreenModifier) {
    val hold = live.modifiers.hold(modifier)
    val fill by animateColorAsState(
        when (hold) {
            ScreenModifiers.Hold.Locked -> Theme.accent
            ScreenModifiers.Hold.Once -> Theme.accent.copy(alpha = 0.16f)
            null -> Theme.Surface.composer
        },
        Motion.snappy(), label = "modFill",
    )
    val ink = when (hold) {
        ScreenModifiers.Hold.Locked -> Color.White
        ScreenModifiers.Hold.Once -> Theme.accent
        null -> Theme.Text.primary
    }
    val state = when (hold) {
        ScreenModifiers.Hold.Locked -> "locked"
        ScreenModifiers.Hold.Once -> "held for the next key"
        null -> "off"
    }
    Box(
        Modifier.pressable {
            Haptics.selection()
            live.modifiers = live.modifiers.tap(modifier)
        }
            .height(30.dp)
            .clip(RoundedCornerShape(8.dp))
            .background(fill)
            .then(
                if (hold == ScreenModifiers.Hold.Once) Modifier.border(1.dp, Theme.accent.copy(alpha = 0.6f), RoundedCornerShape(8.dp))
                else Modifier,
            )
            .padding(horizontal = 4.dp)
            .defaultMinSize(minWidth = 34.dp)
            .semantics { contentDescription = "${modifier.title}, $state" },
        contentAlignment = Alignment.Center,
    ) {
        T(modifier.glyph, IosFont.subheadline.semibold, ink, maxLines = 1)
    }
}

internal data class MoreKey(val label: String, val key: String, val help: String? = null)

private val navigationKeys = listOf(
    MoreKey("home", "home"), MoreKey("end", "end"),
    MoreKey("pg up", "pageup"), MoreKey("pg dn", "pagedown"),
    MoreKey("⌦", "forwarddelete", "Forward Delete"), MoreKey("space", "space"),
)

private val functionKeys = (1..12).map { MoreKey("F$it", "f$it") }

private val macShortcutKeys = listOf(
    MoreKey("⌘ space", "cmd+space", "Spotlight"),
    MoreKey("⌘ tab", "cmd+tab", "Switch App"),
    MoreKey("⌃ ↑", "ctrl+up", "Mission Control"),
    MoreKey("⌘ A", "cmd+a", "Select All"),
    MoreKey("⌘ C", "cmd+c", "Copy"),
    MoreKey("⌘ X", "cmd+x", "Cut"),
    MoreKey("⌘ V", "cmd+v", "Paste"),
    MoreKey("⌘ Z", "cmd+z", "Undo"),
    MoreKey("⇧⌘ Z", "cmd+shift+z", "Redo"),
    MoreKey("⌘ S", "cmd+s", "Save"),
    MoreKey("⌘ F", "cmd+f", "Find"),
    MoreKey("⌘ T", "cmd+t", "New Tab"),
    MoreKey("⌘ N", "cmd+n", "New Window"),
    MoreKey("⌘ W", "cmd+w", "Close"),
    MoreKey("⌘ Q", "cmd+q", "Quit"),
    MoreKey("⌘ ,", "cmd+,", "Settings"),
    MoreKey("⌃ C", "ctrl+c", "Interrupt"),
    MoreKey("⌃ D", "ctrl+d", "End of Input"),
    MoreKey("⌥ ←", "opt+left", "Word Left"),
    MoreKey("⌥ →", "opt+right", "Word Right"),
    MoreKey("⌘ ←", "cmd+left", "Line Start"),
    MoreKey("⌘ →", "cmd+right", "Line End"),
    MoreKey("⇧⌘ 4", "cmd+shift+4", "Screenshot"),
    MoreKey("⌃⌘ Q", "cmd+ctrl+q", "Lock Screen"),
)

private val windowsShortcutKeys = listOf(
    MoreKey("Win S", "cmd+space", "Search"),
    MoreKey("Alt ⇥", "alt+tab", "Switch App"),
    MoreKey("Win ⇥", "super+tab", "Task View"),
    MoreKey("Ctrl A", "ctrl+a", "Select All"),
    MoreKey("Ctrl C", "ctrl+c", "Copy"),
    MoreKey("Ctrl X", "ctrl+x", "Cut"),
    MoreKey("Ctrl V", "ctrl+v", "Paste"),
    MoreKey("Ctrl Z", "ctrl+z", "Undo"),
    MoreKey("Ctrl Y", "ctrl+y", "Redo"),
    MoreKey("Ctrl S", "ctrl+s", "Save"),
    MoreKey("Ctrl F", "ctrl+f", "Find"),
    MoreKey("Ctrl T", "ctrl+t", "New Tab"),
    MoreKey("Ctrl N", "ctrl+n", "New Window"),
    MoreKey("Ctrl W", "ctrl+w", "Close Tab"),
    MoreKey("Alt F4", "alt+f4", "Close Window"),
    MoreKey("Ctrl L", "ctrl+l", "Address Bar"),
    MoreKey("Ctrl R", "ctrl+r", "Reload"),
    MoreKey("⌃⇧ C", "ctrl+shift+c", "Terminal Copy"),
    MoreKey("⌃⇧ V", "ctrl+shift+v", "Terminal Paste"),
    MoreKey("Ctrl ←", "ctrl+left", "Word Left"),
    MoreKey("Ctrl →", "ctrl+right", "Word Right"),
    MoreKey("Win L", "super+l", "Lock Screen"),
)

private val linuxShortcutKeys = listOf(
    MoreKey("Super ␣", "super+space", "Launcher"),
    MoreKey("Super ↵", "super+return", "Terminal"),
    MoreKey("Super W", "super+w", "Close Window"),
    MoreKey("Super F", "super+f", "Fullscreen"),
    MoreKey("Super T", "super+t", "Toggle Float"),
    MoreKey("Super ⇥", "super+tab", "Next Workspace"),
    MoreKey("Super 1", "super+1", "Workspace 1"),
    MoreKey("Super 2", "super+2", "Workspace 2"),
    MoreKey("Super 3", "super+3", "Workspace 3"),
    MoreKey("Super 4", "super+4", "Workspace 4"),
    MoreKey("⌃⌥ ←", "ctrl+alt+left", "Previous Workspace"),
    MoreKey("⌃⌥ →", "ctrl+alt+right", "Next Workspace"),
    MoreKey("Alt ⇥", "alt+tab", "Switch Window"),
    MoreKey("Super Esc", "super+escape", "System Menu"),
    MoreKey("⌃ C", "ctrl+c", "Interrupt"),
    MoreKey("⌃⇧ C", "ctrl+shift+c", "Terminal Copy"),
    MoreKey("⌃⇧ V", "ctrl+shift+v", "Terminal Paste"),
    MoreKey("⌃ V", "ctrl+v", "Paste"),
    MoreKey("⌃ X", "ctrl+x", "Cut"),
    MoreKey("⌃ A", "ctrl+a", "Select All"),
    MoreKey("⌃ Z", "ctrl+z", "Undo"),
    MoreKey("⌃⇧ Z", "ctrl+shift+z", "Redo"),
    MoreKey("⌃ S", "ctrl+s", "Save"),
    MoreKey("⌃ F", "ctrl+f", "Find"),
    MoreKey("⌃ T", "ctrl+t", "New Tab"),
    MoreKey("⌃ W", "ctrl+w", "Close Tab"),
    MoreKey("⌃ L", "ctrl+l", "Address Bar"),
    MoreKey("⌃ R", "ctrl+r", "Reload"),
    MoreKey("Alt ←", "alt+left", "Back"),
    MoreKey("Alt →", "alt+right", "Forward"),
    MoreKey("⌃ D", "ctrl+d", "End of Input"),
    MoreKey("⌃⌥ L", "ctrl+alt+l", "Lock Screen"),
)

internal fun screenMoreShortcuts(platform: ScreenShortcutPlatform): List<MoreKey> = when (platform) {
    ScreenShortcutPlatform.Mac -> macShortcutKeys
    ScreenShortcutPlatform.Windows -> windowsShortcutKeys
    ScreenShortcutPlatform.Linux -> linuxShortcutKeys
}

/** What the ⋯ key opens above the bar: the keys a phone keyboard has no
 *  room for, and the computer's everyday shortcuts. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun ScreenMoreKeys(live: ScreenLiveModel) {
    Column(
        Modifier.fillMaxWidth().padding(top = 8.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = Theme.Spacing.gutter),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            for (preset in ScreenShortcutPreset.entries) {
                val selected = live.shortcutPreset == preset
                val label = if (preset == ScreenShortcutPreset.Auto) {
                    "${L10n.tr(preset.shortTitle)} · ${live.detectedShortcutPlatform.title}"
                } else preset.title
                Box(
                    Modifier.height(26.dp)
                        .clip(CircleShape)
                        .background(if (selected) Theme.accent else Theme.Surface.composer)
                        .pressable {
                            Haptics.selection()
                            live.setShortcutPreset(preset)
                        }
                        .padding(horizontal = 10.dp)
                        .testTag("screen.shortcuts.preset.${preset.key}"),
                    contentAlignment = Alignment.Center,
                ) {
                    T(
                        label,
                        if (selected) IosFont.caption.semibold else IosFont.caption.medium,
                        if (selected) Theme.Palette.primaryForeground else Theme.Text.secondary,
                        maxLines = 1,
                    )
                }
            }
        }
        Column(
            Modifier.fillMaxWidth().heightIn(max = 168.dp).verticalScroll(rememberScrollState())
                .padding(horizontal = Theme.Spacing.gutter).padding(bottom = 8.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            for (group in listOf(screenMoreShortcuts(live.resolvedShortcutPlatform), navigationKeys, functionKeys)) {
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    for (k in group) {
                        Box(
                            Modifier.screenKey(live, k.key)
                                .defaultMinSize(minWidth = 62.dp)
                                .height(32.dp)
                                .clip(RoundedCornerShape(8.dp))
                                .background(Theme.Surface.composer)
                                .padding(horizontal = 6.dp)
                                .semantics { contentDescription = L10n.tr(k.help ?: k.label) },
                            contentAlignment = Alignment.Center,
                        ) {
                            T(k.label, IosFont.footnote.medium, Theme.Text.primary, maxLines = 1)
                        }
                    }
                }
            }
        }
    }
}

/** The keys that repeat on a Mac's keyboard and are worth holding on the bar. */
internal fun screenKeyRepeats(key: String): Boolean = key in setOf(
    "up", "down", "left", "right", "Tab", "Backspace", "forwarddelete", "Enter", "space", "pageup", "pagedown",
)

/**
 * A bar key: a tap sends it once; held, a key that repeats on a Mac goes
 * over after a pause and then streams with the modifiers it went down
 * with, as the computer's own key would. A drag in the bar's scroll row
 * cancels the press, so the row still scrolls. Looks like `pressable`.
 */
internal fun Modifier.screenKey(
    live: ScreenLiveModel,
    key: String,
    scale: Float = 0.96f,
    dim: Float = 0.85f,
    /** After a tap sent it (the quick row's Spotlight shows the screen's top). */
    then: (() -> Unit)? = null,
): Modifier = composed {
    val source = remember { MutableInteractionSource() }
    val pressed by source.collectIsPressedAsState()
    val reduce = LocalReduceMotion.current
    val spec: AnimationSpec<Float> = if (reduce) tween(120) else Motion.snappy()
    val s by animateFloatAsState(if (pressed && !reduce) scale else 1f, spec, label = "key-scale")
    val a by animateFloatAsState(if (pressed) dim else 1f, spec, label = "key-dim")
    // The press turned into a repeat: its release sends nothing more.
    val fired = remember { booleanArrayOf(false) }
    if (screenKeyRepeats(key)) {
        LaunchedEffect(pressed) {
            if (!pressed) return@LaunchedEffect
            fired[0] = false
            delay(450)
            fired[0] = true
            val combo = if (live.modifiers.isActive) RemoteKeyMap.join(key, live.modifiers.held) else key
            live.key(key)
            Haptics.selection()
            while (true) {
                delay(50)
                live.rawKey(combo)
            }
        }
    }
    this
        .graphicsLayer { scaleX = s; scaleY = s; alpha = a }
        .clickable(source, null) {
            if (fired[0]) {
                fired[0] = false
                return@clickable
            }
            Haptics.selection()
            live.key(key)
            then?.invoke()
        }
}
