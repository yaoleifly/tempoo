// The full-screen page's keys: one row of glass over the picture, right on
// the keyboard, as Yosei's (recordings and photo, 2026-12-07 05:11–05:17)
// and as on iOS (ScreenQuickRow.swift): esc; the computer's apps, the one in
// front over the rest, which open into a row of every app to switch to; a
// few keys for the app in front (a browser's back and forward, a terminal's
// ⌃C and arrows); ⌃ ⌥ ⇧, paste, the mic and more keys; then tab, ⌘, the
// keyboard, and a small picture of the screen that flips which end of it
// shows above the keyboard. Pieces close together run into one glass.

package me.yetone.alma.artifacts

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.CompositingStrategy
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics

// MARK: - What the row offers

/** What the app in front on the computer is, for the keys the row offers. */
enum class ScreenQuickContext {
    Browser, Terminal, Other;

    companion object {
        fun of(bundleId: String?, app: String): ScreenQuickContext {
            val id = (bundleId ?: "").lowercase()
            val name = app.lowercase()
            if (browsers.any { id.startsWith(it) } || name in browserNames) return Browser
            if (terminals.any { id.startsWith(it) } || name in terminalNames) return Terminal
            return Other
        }

        private val browsers = listOf(
            "com.apple.safari", "com.google.chrome", "company.thebrowser", "org.mozilla.firefox",
            "com.microsoft.edgemac", "com.brave.browser", "org.chromium.chromium", "app.zen-browser",
            "com.vivaldi.vivaldi", "com.operasoftware.opera",
        )
        private val browserNames = setOf(
            "safari", "google chrome", "arc", "firefox", "microsoft edge", "brave browser", "chromium", "zen", "dia",
        )
        private val terminals = listOf(
            "com.apple.terminal", "com.googlecode.iterm2", "com.mitchellh.ghostty", "net.kovidgoyal.kitty",
            "com.github.wez.wezterm", "dev.warp.warp", "org.alacritty", "co.zeit.hyper", "org.tabby",
        )
        private val terminalNames = setOf(
            "terminal", "iterm2", "ghostty", "kitty", "wezterm", "warp", "alacritty", "hyper", "tabby",
        )
    }
}

/** One key of the row: a combo sent as the computer's key, drawn as a
 *  symbol or a few letters. */
data class ScreenQuickKey(
    val key: String,
    val symbol: String? = null,
    val text: String? = null,
    val label: String,
    /** Sent, it shows what opens at the screen's top (Spotlight), so the
     *  picture over the keyboard turns to the top (Discord: jym). */
    val showsTop: Boolean = false,
)

object ScreenQuickKeys {
    /** The keys for the app in front, in groups that each make one glass
     *  piece. A Windows computer takes a Mac's ⌘ shortcuts as its own (⌘C
     *  as Ctrl+C), but has no ⌘[ for back: its browsers get the everyday
     *  keys. */
    fun groups(context: ScreenQuickContext, windows: Boolean): List<List<ScreenQuickKey>> =
        groups(context, if (windows) ScreenShortcutPlatform.Windows else ScreenShortcutPlatform.Mac)

    fun groups(context: ScreenQuickContext, platform: ScreenShortcutPlatform): List<List<ScreenQuickKey>> =
        when (platform) {
            ScreenShortcutPlatform.Linux -> when (context) {
                ScreenQuickContext.Browser -> listOf(
                    listOf(
                        ScreenQuickKey("alt+left", symbol = "chevron.left", label = "Back"),
                        ScreenQuickKey("alt+right", symbol = "chevron.right", label = "Forward"),
                    ),
                    listOf(
                        ScreenQuickKey("ctrl+r", symbol = "arrow.clockwise", label = "Reload"),
                        ScreenQuickKey("ctrl+t", symbol = "plus.square.on.square", label = "New Tab"),
                        ScreenQuickKey("ctrl+l", symbol = "magnifyingglass", label = "Address Bar"),
                    ),
                    listOf(
                        ScreenQuickKey("super+space", symbol = "magnifyingglass", label = "Launcher"),
                        ScreenQuickKey("super+w", symbol = "xmark.circle", label = "Close Window"),
                        ScreenQuickKey("super+f", symbol = "arrow.up.left.and.arrow.down.right", label = "Fullscreen"),
                    ),
                )
                ScreenQuickContext.Terminal -> listOf(
                    listOf(
                        ScreenQuickKey("ctrl+c", text = "⌃C", label = "Interrupt"),
                        ScreenQuickKey("ctrl+shift+c", text = "⌃⇧C", label = "Terminal Copy"),
                        ScreenQuickKey("ctrl+shift+v", text = "⌃⇧V", label = "Terminal Paste"),
                    ),
                    listOf(
                        ScreenQuickKey("left", symbol = "arrow.left", label = "Left"),
                        ScreenQuickKey("up", symbol = "arrow.up", label = "Up"),
                        ScreenQuickKey("down", symbol = "arrow.down", label = "Down"),
                        ScreenQuickKey("right", symbol = "arrow.right", label = "Right"),
                    ),
                    listOf(
                        ScreenQuickKey("super+return", symbol = "terminal", label = "Terminal"),
                        ScreenQuickKey("super+w", symbol = "xmark.circle", label = "Close Window"),
                    ),
                )
                ScreenQuickContext.Other -> listOf(
                    listOf(
                        ScreenQuickKey("super+space", symbol = "magnifyingglass", label = "Launcher"),
                        ScreenQuickKey("super+return", symbol = "terminal", label = "Terminal"),
                        ScreenQuickKey("super+w", symbol = "xmark.circle", label = "Close Window"),
                        ScreenQuickKey("super+f", symbol = "arrow.up.left.and.arrow.down.right", label = "Fullscreen"),
                        ScreenQuickKey("super+t", symbol = "square.stack", label = "Toggle Float"),
                    ),
                    listOf(
                        ScreenQuickKey("super+tab", symbol = "square.grid.2x2", label = "Next Workspace"),
                        ScreenQuickKey("ctrl+alt+left", symbol = "chevron.left", label = "Previous Workspace"),
                        ScreenQuickKey("ctrl+alt+right", symbol = "chevron.right", label = "Next Workspace"),
                    ),
                    listOf(
                        ScreenQuickKey("ctrl+c", text = "⌃C", label = "Interrupt"),
                        ScreenQuickKey("ctrl+shift+c", text = "⌃⇧C", label = "Terminal Copy"),
                        ScreenQuickKey("ctrl+shift+v", text = "⌃⇧V", label = "Terminal Paste"),
                    ),
                    listOf(
                        ScreenQuickKey("ctrl+z", symbol = "arrow.uturn.backward", label = "Undo"),
                        ScreenQuickKey("ctrl+shift+z", symbol = "arrow.uturn.forward", label = "Redo"),
                    ),
                )
            }
            ScreenShortcutPlatform.Windows, ScreenShortcutPlatform.Mac -> {
                val effective = if (platform == ScreenShortcutPlatform.Windows) ScreenQuickContext.Other else context
                when (effective) {
                    ScreenQuickContext.Browser -> listOf(
                        listOf(
                            ScreenQuickKey("cmd+[", symbol = "chevron.left", label = "Back"),
                            ScreenQuickKey("cmd+]", symbol = "chevron.right", label = "Forward"),
                        ),
                        listOf(
                            ScreenQuickKey("cmd+r", symbol = "arrow.clockwise", label = "Reload"),
                            ScreenQuickKey("cmd+t", symbol = "plus.square.on.square", label = "New Tab"),
                            ScreenQuickKey("cmd+l", symbol = "magnifyingglass", label = "Address Bar"),
                        ),
                    )
                    ScreenQuickContext.Terminal -> listOf(
                        listOf(ScreenQuickKey("ctrl+c", text = "⌃C", label = "Interrupt")),
                        listOf(
                            ScreenQuickKey("left", symbol = "arrow.left", label = "Left"),
                            ScreenQuickKey("up", symbol = "arrow.up", label = "Up"),
                            ScreenQuickKey("down", symbol = "arrow.down", label = "Down"),
                            ScreenQuickKey("right", symbol = "arrow.right", label = "Right"),
                        ),
                    )
                    ScreenQuickContext.Other -> listOf(
                        listOf(
                            ScreenQuickKey("cmd+space", symbol = "magnifyingglass", label = "Spotlight", showsTop = platform == ScreenShortcutPlatform.Mac),
                            // A Mac opens it as the app it is (RemoteControl.
                            // systemApps), as the laptop deck's key: a synthetic
                            // ⌃↑ often reached nothing (Discord: jym).
                            ScreenQuickKey(if (platform == ScreenShortcutPlatform.Mac) "missioncontrol" else "ctrl+up", symbol = "rectangle.3.group", label = "Mission Control"),
                        ),
                        listOf(
                            ScreenQuickKey("cmd+z", symbol = "arrow.uturn.backward", label = "Undo"),
                            ScreenQuickKey("cmd+shift+z", symbol = "arrow.uturn.forward", label = "Redo"),
                        ),
                    )
                }
            }
        }
}

/** The row's measures, and which end of the picture shows above the keyboard. */
object ScreenQuick {
    val HEIGHT: Dp = 40.dp
    /** A key's width: narrow, so a phone's row holds what Yosei's does. */
    val KEY: Dp = 34.dp
    /** Between groups: apart, each its own glass. */
    val GAP: Dp = 8.dp

    /** Which end of the picture shows above the keyboard as it comes up:
     *  the top only when the click that brought it (`clickY`, 0–1 down the
     *  screen) is in what the top leaves in sight (`seen` of the
     *  `picture`'s height); with no click, the bottom, where a chat's or a
     *  terminal's field is. */
    fun showsBottom(clickY: Float?, picture: Float, seen: Float): Boolean {
        if (clickY == null || picture <= 0f) return true
        return clickY * picture > seen - 24f
    }
}

// MARK: - The row

/** The keys-and-trackpad panel's switch in the row: whether it is on, and
 *  how to turn it (the page's: it lays the panel out). */
class ScreenKeysPadSwitch(val on: Boolean, val toggle: () -> Unit)

/**
 * The row itself: [ScreenKeyboardBar] floating (the full-screen page). The
 * bar keeps the keyboard's field and its claim on the keyboard; this is
 * only what shows. [field] is the bar's typing field, worn unseen by the
 * keyboard button.
 */
@Composable
internal fun ScreenQuickRow(
    live: ScreenLiveModel,
    keyboardUp: Boolean,
    composing: String,
    moreShown: Boolean,
    onMore: (Boolean) -> Unit,
    field: @Composable () -> Unit,
    onHide: (() -> Unit)?,
    /** The keys-and-trackpad panel's switch, beside the keyboard's. */
    keysPad: ScreenKeysPadSwitch? = null,
) {
    /** The apps opened into a row of their own, to switch to one. */
    var appsOpen by remember { mutableStateOf(false) }
    val dictating = live.dictation.isActive

    // The apps follow the computer while the row is up, as the window
    // orb's do: a light list (icons once) every two seconds.
    LaunchedEffect(live) {
        while (true) {
            live.requestOrbWindows()
            delay(2_000)
        }
    }

    Column(
        Modifier.fillMaxWidth().testTag("screen.keysBar"),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        AnimatedVisibility(
            moreShown,
            enter = fadeIn(tween(200, easing = Motion.enter)) +
                scaleIn(tween(200, easing = Motion.enter), initialScale = 0.96f,
                    transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0.5f, 1f)),
            exit = fadeOut(tween(150, easing = Motion.enter)),
        ) {
            Box(Modifier.fillMaxWidth().quickGlass(RoundedCornerShape(22.dp), solid = true)) { ScreenMoreKeys(live) }
        }
        AnimatedVisibility(
            live.localInputShown && !dictating,
            enter = fadeIn(tween(200, easing = Motion.enter)) + slideInVertically(tween(200, easing = Motion.enter)) { it / 2 },
            exit = fadeOut(tween(150, easing = Motion.enter)) + slideOutVertically(tween(150, easing = Motion.enter)) { it / 2 },
        ) {
            ScreenLocalInputBar(live) { live.setLocalInput(false) }
        }
        if (keyboardUp && composing.isNotEmpty()) {
            Box(
                Modifier.height(32.dp).quickGlass(CircleShape).padding(horizontal = 14.dp).testTag("screen.composing"),
                contentAlignment = Alignment.Center,
            ) { T(composing, IosFont.subheadline.medium, Theme.Text.primary, maxLines = 1) }
        }

        Box(contentAlignment = Alignment.Center) {
            val rowAlpha by animateFloatAsState(if (dictating) 0f else 1f, Motion.snappy(), label = "quickRow")
            Row(
                Modifier.fillMaxWidth().height(ScreenQuick.HEIGHT).alpha(rowAlpha)
                    .then(if (dictating) Modifier.blockTouches() else Modifier),
                horizontalArrangement = Arrangement.spacedBy(ScreenQuick.GAP),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Row(Modifier.quickGlass(CircleShape)) {
                    QuickKey(live, ScreenQuickKey("Escape", text = "esc", label = "Escape"))
                }

                Box(Modifier.weight(1f).edgeFade()) {
                    Row(
                        Modifier.horizontalScroll(rememberScrollState()).padding(horizontal = 1.dp),
                        horizontalArrangement = Arrangement.spacedBy(ScreenQuick.GAP),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        QuickApps(live, appsOpen) { appsOpen = it }
                        if (!appsOpen) {
                            for (g in quickGroups(live)) {
                                Row(Modifier.quickGlass(CircleShape)) { for (k in g) QuickKey(live, k) }
                            }
                            Row(Modifier.quickGlass(CircleShape)) {
                                QuickModifier(live, ScreenModifier.Ctrl)
                                QuickModifier(live, ScreenModifier.Opt)
                                QuickModifier(live, ScreenModifier.Shift)
                            }
                            Row(Modifier.quickGlass(CircleShape), verticalAlignment = Alignment.CenterVertically) {
                                QuickButton("doc.on.clipboard", "Paste this device's clipboard on the computer", enabled = live.bound) {
                                    Haptics.impact(Haptics.Impact.Light)
                                    live.pastePhoneClipboard()
                                }
                                ScreenMicButton(live, prominent = true, modifier = Modifier.width(ScreenQuick.KEY))
                                QuickButton(
                                    if (moreShown) "chevron.down" else "ellipsis",
                                    if (moreShown) "Fewer Keys" else "More Keys",
                                ) {
                                    Haptics.selection()
                                    onMore(!moreShown)
                                }
                            }
                        }
                    }
                }

                Row(Modifier.quickGlass(CircleShape)) {
                    QuickKey(live, ScreenQuickKey("Tab", symbol = "arrow.right.to.line", label = "Tab"))
                    QuickModifier(live, ScreenModifier.main(live.resolvedShortcutPlatform))
                    QuickButton(
                        "text.cursor",
                        if (live.localInputShown) "Hide Local Input" else "Local Input",
                        enabled = live.bound,
                        tint = if (live.localInputShown) Theme.accent else Theme.Text.primary,
                        tag = "screen.localInputToggle",
                    ) {
                        Haptics.selection()
                        live.toggleLocalInput()
                    }
                    // The keys-and-trackpad panel: a computer's keys and a
                    // trackpad under the picture, on or off.
                    if (keysPad != null) {
                        QuickButton(
                            "laptopcomputer",
                            if (keysPad.on) "Hide Keys and Trackpad" else "Keys and Trackpad",
                            enabled = live.bound,
                            tint = if (keysPad.on) Theme.accent else Theme.Text.primary,
                            tag = "screen.keysPadToggle",
                        ) {
                            Haptics.selection()
                            keysPad.toggle()
                        }
                    }
                    // Up: the keyboard goes down (the row stays, as Yosei's
                    // goes with its keyboard only by this). Down: it comes up.
                    Box(contentAlignment = Alignment.Center) {
                        field()
                        QuickButton(
                            if (keyboardUp) "keyboard.chevron.compact.down" else "keyboard",
                            if (keyboardUp) "Hide Keyboard" else "Show Keyboard",
                            tag = "screen.keyboardToggle",
                        ) {
                            Haptics.selection()
                            live.toggleKeyboard()
                        }
                    }
                }

                AnimatedVisibility(
                    live.keyboardCovers && (keyboardUp || live.localInputShown || onHide == null),
                    enter = fadeIn(tween(200, easing = Motion.enter)) + scaleIn(tween(200, easing = Motion.enter), initialScale = 0.9f),
                    exit = fadeOut(tween(150, easing = Motion.enter)),
                ) { ScreenEndSwitch(live) }
                if (!live.keyboardCovers && onHide != null && !keyboardUp && !live.localInputShown) {
                    Box(
                        Modifier.size(ScreenQuick.HEIGHT).quickGlass(CircleShape)
                            .pressable {
                                Haptics.selection()
                                onHide()
                            }
                            .semanticsLabel("Hide keys")
                            .testTag("screen.keysHide"),
                        contentAlignment = Alignment.Center,
                    ) { Sym("chevron.down", IosFont.footnote.semibold, Theme.Text.primary) }
                }
            }
            androidx.compose.animation.AnimatedVisibility(
                visible = dictating,
                enter = fadeIn(Motion.snappy()) + scaleIn(Motion.snappy(), initialScale = 0.96f),
                exit = fadeOut(Motion.snappy()) + scaleOut(Motion.snappy(), targetScale = 0.96f),
            ) {
                DictationPill(live.dictation, onSend = { live.type(it) }, prominent = true,
                    modifier = Modifier.quickGlass(CircleShape, solid = true))
            }
        }
    }
}

private fun quickGroups(live: ScreenLiveModel): List<List<ScreenQuickKey>> {
    val front = ScreenWindowOrb.front(live.windowChoices)
    val context = front?.let { ScreenQuickContext.of(it.bundleId, it.app) } ?: ScreenQuickContext.Other
    return ScreenQuickKeys.groups(context, platform = live.resolvedShortcutPlatform)
}

// MARK: - Pieces

/** A key sent as the computer's: its glyph on the piece's glass. */
@Composable
private fun QuickKey(live: ScreenLiveModel, k: ScreenQuickKey) {
    Box(
        Modifier.screenKey(live, k.key, scale = 0.94f, then = if (k.showsTop) ({ live.keyboardShowsBottom = false }) else null)
            .height(ScreenQuick.HEIGHT)
            .defaultMinSize(minWidth = ScreenQuick.KEY)
            .padding(horizontal = if ((k.text?.length ?: 0) > 2) 6.dp else 0.dp)
            .semantics { contentDescription = k.label },
        contentAlignment = Alignment.Center,
    ) {
        if (k.symbol != null) Sym(k.symbol, IosFont.footnote.semibold, Theme.Text.primary)
        else T(k.text.orEmpty(), IosFont.subheadline.medium, Theme.Text.primary, maxLines = 1)
    }
}

/** A button of the row's own (paste, local input, more keys, the keyboard). */
@Composable
private fun QuickButton(
    symbol: String,
    label: String,
    enabled: Boolean = true,
    tint: Color = Theme.Text.primary,
    tag: String? = null,
    onClick: () -> Unit,
) {
    Box(
        Modifier.alpha(if (enabled) 1f else 0.4f)
            .pressable(enabled = enabled, scale = 0.94f, onClick = onClick)
            .height(ScreenQuick.HEIGHT).width(ScreenQuick.KEY)
            .semanticsLabel(label)
            .then(if (tag != null) Modifier.testTag(tag) else Modifier),
        contentAlignment = Alignment.Center,
    ) { Sym(symbol, IosFont.footnote.semibold, tint) }
}

/** ⌘ (Super on Linux) ⌃ ⌥ ⇧ in the row: lit while held for the next key, filled while locked. */
@Composable
private fun QuickModifier(live: ScreenLiveModel, modifier: ScreenModifier) {
    val hold = live.modifiers.hold(modifier)
    val fill = when (hold) {
        ScreenModifiers.Hold.Locked -> Color.White
        ScreenModifiers.Hold.Once -> Color.White.copy(alpha = 0.24f)
        null -> Color.Transparent
    }
    val state = when (hold) {
        ScreenModifiers.Hold.Locked -> "locked"
        ScreenModifiers.Hold.Once -> "held for the next key"
        null -> "off"
    }
    Box(
        Modifier.pressable(scale = 0.94f) {
            Haptics.selection()
            live.modifiers = live.modifiers.tap(modifier)
        }
            .height(ScreenQuick.HEIGHT).widthIn(min = ScreenQuick.KEY)
            .semantics { contentDescription = "${modifier.title}, $state" },
        contentAlignment = Alignment.Center,
    ) {
        Box(
            Modifier.height(28.dp).widthIn(min = 28.dp).clip(CircleShape).background(fill)
                .then(if (modifier.isWord) Modifier.padding(horizontal = 7.dp) else Modifier),
            contentAlignment = Alignment.Center,
        ) {
            T(
                modifier.glyph, (if (modifier.isWord) IosFont.caption else IosFont.subheadline).semibold,
                if (hold == ScreenModifiers.Hold.Locked) Color.Black else Theme.Text.primary, maxLines = 1,
            )
        }
    }
}

/** The apps on the computer, the one in front first: stacked, they open
 *  into a row of every app to switch to. */
@Composable
private fun QuickApps(live: ScreenLiveModel, open: Boolean, onOpen: (Boolean) -> Unit) {
    val list = ScreenDeckZoom.apps(live.windowChoices, 24)
    if (list.isEmpty()) return
    Row(
        Modifier.quickGlass(CircleShape).padding(horizontal = if (open) 4.dp else 0.dp).testTag("screen.apps"),
        horizontalArrangement = Arrangement.spacedBy(if (open) 4.dp else 0.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (open) {
            for (c in list) {
                Box(
                    Modifier.pressable(scale = 0.94f) {
                        Haptics.selection()
                        live.openDockApp(c)
                        onOpen(false)
                    }
                        .height(ScreenQuick.HEIGHT).width(36.dp)
                        .semanticsLabel(c.app),
                    contentAlignment = Alignment.Center,
                ) { QuickAppIcon(c, 28.dp) }
            }
            QuickButton("xmark", "Close") {
                Haptics.selection()
                onOpen(false)
            }
        } else {
            Box(
                Modifier.pressable(scale = 0.94f) {
                    Haptics.selection()
                    onOpen(true)
                    live.requestOrbWindows()
                }
                    .height(ScreenQuick.HEIGHT).width(60.dp)
                    .semanticsLabel(list.firstOrNull()?.let { "Apps, ${it.app} in front" } ?: "Apps"),
                contentAlignment = Alignment.CenterStart,
            ) {
                // The app in front over the next two, fanned to the right.
                Box(Modifier.padding(start = 5.dp).width(50.dp), contentAlignment = Alignment.CenterStart) {
                    for ((i, c) in list.take(3).withIndex().reversed()) {
                        Box(Modifier.offset(x = (i * 12).dp)) { QuickAppIcon(c, (26 - i * 3).dp) }
                    }
                }
            }
        }
    }
}

/** An app's icon, or its initial on a tile while the computer hasn't sent one. */
@Composable
private fun QuickAppIcon(c: ScreenWindowChoice, side: Dp) {
    val shape = RoundedCornerShape(side * 0.22f)
    val icon = c.icon
    if (icon != null) {
        Image(icon, null, Modifier.size(side).clip(shape), contentScale = ContentScale.Fit)
    } else {
        Box(Modifier.size(side).clip(shape).background(Color(0xFF3A3A3A)), contentAlignment = Alignment.Center) {
            T(c.app.take(1), IosFont.footnote.semibold, Theme.Text.primary, maxLines = 1)
        }
    }
}

/**
 * The small screen at the row's end, with the keyboard over the picture: a
 * frame marks the part of the computer's screen in sight above the
 * keyboard, and a tap shows the other end, as Yosei's.
 */
@Composable
internal fun ScreenEndSwitch(live: ScreenLiveModel) {
    val ds = live.displaySize
    val aspect = if (ds.width > 0 && ds.height > 0) ds.width / ds.height else 16f / 10f
    val h = 30f
    val w = (h * aspect).coerceIn(22f, 52f)
    val seen = live.keyboardSeen.coerceIn(0.2f, 1f)
    val bottom = live.keyboardShowsBottom
    val frameTop by animateFloatAsState(
        if (bottom) h * (1 - seen) else 0f,
        tween(220, easing = Motion.move), label = "endFrame",
    )
    Box(
        Modifier.height(ScreenQuick.HEIGHT).width(ScreenQuick.HEIGHT + 4.dp)
            .quickGlass(RoundedCornerShape(14.dp))
            .pressable {
                Haptics.selection()
                live.keyboardShowsBottom = !live.keyboardShowsBottom
            }
            .semanticsLabel(if (bottom) "Show Top of Screen" else "Show Bottom of Screen")
            .testTag("screen.keyboardEnd"),
        contentAlignment = Alignment.Center,
    ) {
        Box(Modifier.size(w.dp, h.dp)) {
            val shape = RoundedCornerShape(4.dp)
            Box(Modifier.size(w.dp, h.dp).clip(shape).background(Color.White.copy(alpha = 0.14f))) {
                live.frame?.let { Image(it, null, Modifier.size(w.dp, h.dp).alpha(0.8f), contentScale = ContentScale.Crop) }
            }
            Box(
                Modifier.offset(y = frameTop.dp).size(w.dp, (h * seen).dp)
                    .border(1.5.dp, Color.White, RoundedCornerShape(3.dp)),
            )
        }
    }
}

/** One piece of the row's glass: dark and see-through, so the picture
 *  under it reads, with a hairline rim. Monochrome, no gradient. */
internal fun Modifier.quickGlass(shape: Shape, solid: Boolean = false): Modifier =
    this.clip(shape)
        .background(if (solid) Color(0xF2161616) else Color(0xB8141414))
        .border(1.dp, Color.White.copy(alpha = 0.09f), shape)

/** The scrolling keys fade into the pieces beside them, not cut off square. */
private fun Modifier.edgeFade(): Modifier = this
    .graphicsLayer { compositingStrategy = CompositingStrategy.Offscreen }
    .drawWithContent {
        drawContent()
        val f = (8.dp.toPx() / size.width).coerceIn(0f, 0.5f)
        drawRect(
            Brush.horizontalGradient(0f to Color.Transparent, f to Color.Black, 1f - f to Color.Black, 1f to Color.Transparent),
            blendMode = BlendMode.DstIn,
        )
    }
