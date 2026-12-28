package me.yetone.alma.artifacts

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosSheet
import me.yetone.alma.design.IosToggle
import me.yetone.alma.design.NavBar
import me.yetone.alma.design.NavTextButton
import me.yetone.alma.design.NavTitle
import me.yetone.alma.design.SegmentedPicker
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.iosBottomSafeArea
import me.yetone.alma.design.medium
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n

// The full-screen page's "…": everything about the session in one sheet,
// as Yosei's 会话 (and iOS's ScreenSessionSheet.swift): the computer and
// the road to it with its latency, microphone / settings / disconnect, the
// display's size as three pictures, the Mac's menu bar and Dock, how a
// finger acts, the picture, where the sound plays, and the game keys.
// Settings unfolds what is seldom changed.

private val Out = CubicBezierEasing(0.23f, 1f, 0.32f, 1f)
private val SecondaryInk: Color @Composable get() = Theme.P.fg2.value
private val TertiaryInk: Color @Composable get() = Theme.Text.secondary

@Composable
fun ScreenSessionSheet(live: ScreenLiveModel, onDismiss: () -> Unit, onControl: () -> Unit, onDisconnect: () -> Unit) {
    val startDictation = rememberDictationStarter(live.dictation)
    var settings by remember { mutableStateOf(false) }
    IosSheet(onDismiss) {
        NavBar(
            title = { NavTitle("Session") },
            trailing = { NavTextButton("Done") { onDismiss() } },
        )
        Column(
            Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 18.dp).padding(bottom = 18.dp)
                .iosBottomSafeArea().testTag("screen.session"),
            verticalArrangement = Arrangement.spacedBy(22.dp),
        ) {
            Computer(live) { onDismiss(); onControl() }
            Row(Modifier.fillMaxWidth()) {
                Round("mic", "Microphone", enabled = live.bound && !live.dictation.isActive, tag = "screen.session.mic") {
                    onDismiss()
                    startDictation()
                }
                Round("gearshape", "Settings", tag = "screen.session.settings", on = settings) { settings = !settings }
                Round("xmark", "Disconnect", tint = true, tag = "screen.session.disconnect") {
                    onDismiss()
                    onDisconnect()
                }
            }
            AnimatedVisibility(settings, enter = fadeIn(tween(200, easing = Out)) + expandVertically(tween(240, easing = Out)),
                exit = fadeOut(tween(160, easing = Out)) + shrinkVertically(tween(200, easing = Out))) {
                SessionSettings(live)
            }
            if (live.bound && ScreenFitPhone.on && live.phoneDisplayOffered) DisplaySize(live)
            live.macChrome?.let { c ->
                Column {
                    ToggleRow("Menu Bar", c.menuBar, "screen.session.menuBar") { Haptics.selection(); live.setMacChrome(menuBar = it) }
                    ToggleRow("Dock", c.dock, "screen.session.dock") { Haptics.selection(); live.setMacChrome(dock = it) }
                }
            }
            if (live.bound) Section("Touch") {
                val mouse = ScreenPointerMode.mouse
                SegmentedPicker(listOf(false, true), mouse, { if (it) L10n.tr("Trackpad") else L10n.tr("Direct") }, { on ->
                    Haptics.selection()
                    if (on != ScreenPointerMode.mouse) ScreenPointerMode.toggle(live)
                }, Modifier.testTag("screen.session.touch"))
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    TouchPicture(mouse, Modifier.size(64.dp, 44.dp))
                    T(if (mouse) "Move the pointer like a trackpad; tap to click where it is." else "Your finger clicks where it lands.",
                        IosFont.footnote, SecondaryInk, Modifier.weight(1f))
                }
                T("Gestures & Shortcuts", IosFont.footnote.medium, Theme.accent,
                    Modifier.clickable(remember { MutableInteractionSource() }, null) {
                        Haptics.selection()
                        onDismiss()
                        ScreenPointerMode.showHint()
                    })
            }
            if (live.hasPicture) Section("Display Mode") {
                SegmentedPicker(
                    ScreenScaleMode.entries,
                    live.scaleMode,
                    { L10n.tr(it.title) },
                    { mode ->
                        Haptics.selection()
                        live.setScaleMode(mode)
                    },
                    Modifier.testTag("screen.session.scaleMode"),
                )
                T(live.scaleMode.hint, IosFont.footnote, SecondaryInk)
            }
            if (live.hasPicture) Section("Picture") {
                // HD and Native hold their size on a slow link (Discord: Axel
                // Burks); Automatic and Low Data follow the link. null: Automatic.
                val picked = live.quality.takeIf { it == ScreenQuality.Saver || it.holds }
                SegmentedPicker(listOf(null, ScreenQuality.Hd, ScreenQuality.Native, ScreenQuality.Saver), picked, {
                    when (it) {
                        null -> L10n.tr("Automatic")
                        ScreenQuality.Saver -> L10n.tr("Low Data")
                        else -> L10n.tr(it.title)
                    }
                }, { q ->
                    Haptics.selection()
                    live.chooseQuality(q ?: ScreenQuality.Smooth)
                }, Modifier.testTag("screen.session.picture"))
            }
            if (live.bound) Section(
                "Shortcuts",
                trailing = if (live.shortcutPreset == ScreenShortcutPreset.Auto) live.detectedShortcutPlatform.title else null,
            ) {
                SegmentedPicker(
                    ScreenShortcutPreset.entries,
                    live.shortcutPreset,
                    { L10n.tr(it.shortTitle) },
                    { preset ->
                        Haptics.selection()
                        live.setShortcutPreset(preset)
                    },
                    Modifier.testTag("screen.session.shortcuts"),
                )
            }
            if (live.audioTrack != null) Section("Audio") {
                SegmentedPicker(listOf(true, false), live.soundMuted, { if (it) L10n.tr("Mac") else L10n.tr("This Device") }, { muted ->
                    Haptics.selection()
                    if (muted != live.soundMuted) live.toggleSound()
                }, Modifier.testTag("screen.session.audio"))
            }
            if (live.bound) Section("Games") {
                val mode = ScreenGameMode.current
                SegmentedPicker(ScreenGameMode.entries, mode, { L10n.tr(it.title) }, {
                    Haptics.selection()
                    ScreenGameMode.choose(it)
                }, Modifier.testTag("screen.session.games"))
                if (mode != ScreenGameMode.Off) T(mode.hint, IosFont.footnote, SecondaryInk)
            }
        }
    }
}

@Composable
private fun Computer(live: ScreenLiveModel, onControl: () -> Unit) {
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        val enabled = live.bound && live.windowsSupported
        Row(
            Modifier.fillMaxWidth().clickable(remember { MutableInteractionSource() }, null, enabled) {
                Haptics.selection()
                onControl()
            }.testTag("screen.session.computer"),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Box(Modifier.size(40.dp).clip(RoundedCornerShape(10.dp)).background(Color.White.copy(alpha = 0.14f)), contentAlignment = Alignment.Center) {
                Sym("desktopcomputer", IosFont.title3, Theme.Text.primary)
            }
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                T(live.computerName.ifEmpty { "Computer" }, IosFont.headline, Theme.Text.primary, maxLines = 1)
                val link = live.link
                val route = link?.route
                if (link != null && route != null) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp), modifier = Modifier.testTag("screen.session.route")) {
                        Sym(route.symbol, IosFont.caption2, SecondaryInk)
                        T(route.title, IosFont.footnote, SecondaryInk)
                        if (link.rttMs > 0) T("${link.rttMs} ms", IosFont.footnote,
                            if (link.rttMs < 40) Sys.green else if (link.rttMs < 120) SecondaryInk else Sys.orange)
                    }
                } else {
                    T(if (live.connected) "Connected" else "Connecting…", IosFont.footnote, SecondaryInk)
                }
            }
            if (enabled) Sym("chevron.right", IosFont.footnote.semibold, TertiaryInk)
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            Box(Modifier.size(6.dp).clip(CircleShape).background(if (live.bound) Sys.green else TertiaryInk))
            T(if (live.bound) "Showing the computer's screen" else "Not connected", IosFont.footnote, SecondaryInk)
            if (live.linkEncrypted) {
                T("·", IosFont.footnote, SecondaryInk)
                Sym("lock.fill", IosFont.caption2, SecondaryInk)
                T("Encrypted", IosFont.footnote, SecondaryInk)
            }
        }
    }
}

@Composable
private fun androidx.compose.foundation.layout.RowScope.Round(
    symbol: String, title: String, enabled: Boolean = true, tint: Boolean = false, on: Boolean = false, tag: String, onClick: () -> Unit,
) {
    Column(
        Modifier.weight(1f).alpha(if (enabled) 1f else 0.4f)
            .clickable(remember { MutableInteractionSource() }, null, enabled) { Haptics.selection(); onClick() }
            .testTag(tag),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Box(
            Modifier.size(48.dp).clip(CircleShape)
                .background(if (tint) Sys.red.copy(alpha = 0.88f) else Color.White.copy(alpha = if (on) 0.24f else 0.15f)),
            contentAlignment = Alignment.Center,
        ) { Sym(symbol, IosFont.body.semibold, if (tint) Color.White else Theme.Text.primary) }
        T(title, IosFont.caption, SecondaryInk)
    }
}

/** The settings behind the gear: what is seldom changed. */
@Composable
private fun SessionSettings(live: ScreenLiveModel) {
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        ToggleRow("Fit to phone screen", ScreenFitPhone.on, "screen.session.fitPhone") { Haptics.selection(); ScreenFitPhone.set(it) }
        // Why the picture went back to the Mac's own display, where the
        // switch is (it was only in Settings, Discord: deepdream).
        val fitError = ScreenFitPhone.error
        if (ScreenFitPhone.on && fitError != null) T(fitError, IosFont.footnote, SecondaryInk, Modifier.padding(bottom = 4.dp))
        val privacy = live.privacyScreen
        if (ScreenPrivacy.offered(privacy)) {
            ToggleRow("Privacy screen", ScreenPrivacy.shownOn(ScreenPrivacyScreen.on, privacy), "screen.session.privacyScreen") {
                Haptics.selection(); live.setPrivacyScreen(it)
            }
            if (privacy == ScreenPrivacy.DISMISSED) T("Turned off at the computer", IosFont.footnote, SecondaryInk, Modifier.padding(bottom = 4.dp))
            if (ScreenPrivacy.failed(ScreenPrivacyScreen.on, privacy)) {
                T("This computer couldn’t turn on the privacy screen", IosFont.footnote, SecondaryInk, Modifier.padding(bottom = 4.dp))
            }
        }
        if (live.hasPicture) {
            T("Quality", IosFont.subheadline.semibold, Theme.Text.primary, Modifier.padding(top = 8.dp, bottom = 4.dp))
            ScreenQuality.entries.forEach { q ->
                Row(
                    Modifier.fillMaxWidth().clickable(remember { MutableInteractionSource() }, null) { Haptics.selection(); live.chooseQuality(q) }
                        .padding(vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    T(q.title, IosFont.subheadline, Theme.Text.primary)
                    Spacer(Modifier.width(8.dp))
                    T(q.detail, IosFont.footnote, SecondaryInk, Modifier.weight(1f))
                    if (q == live.quality) Sym("checkmark", IosFont.footnote.semibold, Theme.accent)
                }
            }
        }
        if (live.bound && !live.locked && !live.unlockAtComputer) {
            T("Lock computer", IosFont.subheadline, Theme.Text.primary,
                Modifier.fillMaxWidth().clickable(remember { MutableInteractionSource() }, null) {
                    Haptics.impact(Haptics.Impact.Medium)
                    live.lockComputer()
                }.padding(vertical = 10.dp))
        }
    }
}

@Composable
private fun DisplaySize(live: ScreenLiveModel) {
    val ds = live.displaySize
    Section("Display Size", trailing = if (ds.width > 0) "${ds.width.toInt()} × ${ds.height.toInt()}" else null) {
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            ScreenFitSize.entries.forEach { s ->
                val on = ScreenFitPhone.size == s
                Column(
                    Modifier.weight(1f).clickable(remember { MutableInteractionSource() }, null) { Haptics.selection(); ScreenFitPhone.chooseSize(s) }
                        .testTag("screen.session.size.${s.key}"),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    SizePicture(s, Modifier.fillMaxWidth().height(64.dp).clip(RoundedCornerShape(8.dp))
                        .border(if (on) 2.dp else 1.dp, if (on) Theme.accent else Color.White.copy(alpha = 0.22f), RoundedCornerShape(8.dp)))
                    T(sizeTitle(s), IosFont.caption, if (on) Theme.Text.primary else SecondaryInk)
                }
            }
        }
    }
}

private fun sizeTitle(s: ScreenFitSize) = when (s) {
    ScreenFitSize.Larger -> "Larger Text"
    ScreenFitSize.Balanced -> "Default"
    ScreenFitSize.More -> "More Space"
}

/** A desktop at the size's density: bigger lines for Larger Text, more and
 *  smaller ones for More Space. */
@Composable
private fun SizePicture(s: ScreenFitSize, modifier: Modifier) {
    val ink = SecondaryInk
    Canvas(modifier.background(Color.White.copy(alpha = 0.10f))) {
        val k = 1f / s.factor
        val bar = 6.dp.toPx() * k
        drawRect(ink.copy(alpha = 0.35f), size = Size(size.width, bar))
        val win = Size(size.width * 0.62f, size.height * 0.62f)
        val o = Offset(size.width * 0.12f, bar + size.height * 0.1f)
        drawRoundRect(ink.copy(alpha = 0.22f), o, win, CornerRadius(3.dp.toPx()))
        var y = o.y + 6.dp.toPx() * k
        val line = 3.dp.toPx() * k
        while (y + line < o.y + win.height - 4.dp.toPx()) {
            drawRoundRect(ink.copy(alpha = 0.5f), Offset(o.x + 5.dp.toPx(), y), Size(win.width * 0.7f, line), CornerRadius(line / 2))
            y += line * 2.2f
        }
    }
}

/** A finger on a screen (Direct) or on a pad moving a pointer (Trackpad). */
@Composable
private fun TouchPicture(trackpad: Boolean, modifier: Modifier) {
    val ink = SecondaryInk
    Canvas(modifier) {
        val r = CornerRadius(6.dp.toPx())
        drawRoundRect(ink.copy(alpha = 0.5f), style = Stroke(1.dp.toPx()), cornerRadius = r)
        if (trackpad) {
            val p = Offset(size.width * 0.62f, size.height * 0.35f)
            drawLine(ink, p, p + Offset(0f, 10.dp.toPx()), 1.5.dp.toPx())
            drawLine(ink, p, p + Offset(7.dp.toPx(), 7.dp.toPx()), 1.5.dp.toPx())
            drawCircle(ink.copy(alpha = 0.6f), 5.dp.toPx(), Offset(size.width * 0.3f, size.height * 0.68f))
        } else {
            drawCircle(ink, 6.dp.toPx(), Offset(size.width / 2, size.height / 2), style = Stroke(1.5.dp.toPx()))
            drawCircle(ink.copy(alpha = 0.6f), 2.dp.toPx(), Offset(size.width / 2, size.height / 2))
        }
    }
}

@Composable
private fun ToggleRow(title: String, on: Boolean, tag: String, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth().padding(vertical = 8.dp).testTag(tag), verticalAlignment = Alignment.CenterVertically) {
        T(title, IosFont.subheadline, Theme.Text.primary, Modifier.weight(1f))
        IosToggle(on, onChange)
    }
}

@Composable
private fun Section(title: String, trailing: String? = null, content: @Composable ColumnScope.() -> Unit) {
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            T(title, IosFont.subheadline.semibold, Theme.Text.primary, Modifier.weight(1f))
            if (trailing != null) T(trailing, IosFont.footnote, SecondaryInk)
        }
        content()
    }
}
