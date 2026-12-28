// The computer's own Alma update, seen and finished from the phone: a row in
// Settings, a dot on the Settings button, and a short note once per version
// when it is ready. Port of Settings/DesktopUpdate.swift.

package me.yetone.alma.settings

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.app.AppModel
import me.yetone.alma.networking.DesktopUpdate
import me.yetone.alma.design.*
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import java.time.Instant

/** A restart the phone asked for, from [from]. */
data class DesktopRestart(val from: String?, val at: Instant) {
    /**
     * Whether the computer's answer [u] shows the restart is over: it runs
     * another version, or holds no downloaded update any more (a new process
     * on the same version, where the update didn't take).
     */
    fun isOver(u: DesktopUpdate) = u.current != from || !u.ready
}

/** The Settings rows under the computer's connection. */
@Composable
fun DesktopUpdateRows(app: AppModel) {
    val u = app.desktopUpdate ?: return
    var confirming by remember { mutableStateOf(false) }
    var asking by remember { mutableStateOf(false) }
    var checkError by remember { mutableStateOf<String?>(null) }
    u.current?.let { current ->
        IosRow {
            T("Alma on the Computer", IosFont.body, Theme.Text.primary, maxLines = 1)
            Spacer(Modifier.width(SettingsGrid.valueGapX).weight(1f))
            T(current, IosFont.body, Sys.secondaryLabel, maxLines = 1)
        }
    }
    when {
        app.desktopRestarting != null -> IosRow {
            Spinner(SpinnerSize.small)
            Spacer(Modifier.width(SettingsGrid.inlineGapX))
            T("Restarting to Update…", IosFont.body, Sys.secondaryLabel, maxLines = 1)
        }
        u.ready -> IosRow(onClick = if (asking) null else ({ Haptics.selection(); confirming = true })) {
            T("Restart to Update", IosFont.body, if (asking) Sys.tertiaryLabel else Theme.accent, maxLines = 1)
            Spacer(Modifier.width(SettingsGrid.valueGapX).weight(1f))
            u.version?.let { T(it, IosFont.body, Sys.secondaryLabel, maxLines = 1) }
        }
        u.available -> IosRow(onClick = { Haptics.selection(); app.downloadDesktopUpdate() }) {
            T("Download Update", IosFont.body, Theme.accent, maxLines = 1)
            Spacer(Modifier.width(SettingsGrid.valueGapX).weight(1f))
            u.version?.let { T(it, IosFont.body, Sys.secondaryLabel, maxLines = 1) }
        }
        u.downloading -> IosRow {
            Column(verticalArrangement = Arrangement.spacedBy(SettingsGrid.stackGapY)) {
                Row {
                    T("Downloading Update", IosFont.body, Theme.Text.primary, maxLines = 1)
                    Spacer(Modifier.width(SettingsGrid.valueGapX).weight(1f))
                    u.percent?.let { T("${it.toInt()}%", IosFont.body, Sys.secondaryLabel, maxLines = 1) }
                }
                Box(Modifier.fillMaxWidth().height(SettingsGrid.progressH).clip(RoundedCornerShape(SettingsGrid.progressRadius)).background(Sys.gray5)) {
                    Box(Modifier.fillMaxWidth(((u.percent ?: 0.0) / 100).toFloat().coerceIn(0f, 1f)).fillMaxHeight().background(Theme.accent))
                }
            }
        }
        u.canCheck -> IosRow(onClick = if (u.checking) null else ({ Haptics.selection(); app.scope.launch { checkError = app.checkDesktopUpdate() } })) {
            T("Check for Updates", IosFont.body, if (u.checking) Sys.tertiaryLabel else Theme.accent, maxLines = 1)
            Spacer(Modifier.width(SettingsGrid.valueGapX).weight(1f))
            if (u.checking) Spinner(SpinnerSize.small)
            else if (u.upToDate) T("Up to Date", IosFont.body, Sys.secondaryLabel, maxLines = 1)
        }
    }
    checkError?.let { m ->
        IosAlert(
            title = "Couldn't Check for Updates",
            message = m,
            buttons = listOf(AlertButton("OK", AlertButton.Role.Cancel)),
            onDismiss = { checkError = null },
        )
    }
    if (confirming) {
        DesktopRestartConfirmation(app, u.version, onAsking = { asking = it }, onDismiss = { confirming = false })
    }
}

/** Update All, under the list of paired computers: every one of them updated at once, then what came of it. */
@Composable
fun UpdateAllDevicesRow(app: AppModel) {
    var confirming by remember { mutableStateOf(false) }
    var summary by remember { mutableStateOf<String?>(null) }
    val p = app.updatingAll
    IosRow(onClick = if (p != null) null else ({ Haptics.selection(); confirming = true })) {
        IosLabel("Update All Devices", "arrow.down.circle", IosFont.body, if (p != null) Sys.tertiaryLabel else Theme.Text.primary, listRow = true)
        Spacer(Modifier.width(SettingsGrid.valueGapX).weight(1f))
        if (p != null) {
            Spinner(SpinnerSize.small)
            Spacer(Modifier.width(SettingsGrid.inlineGapX))
            T("${p.done}/${p.total}", IosFont.body, Sys.secondaryLabel, maxLines = 1)
        }
    }
    if (confirming) {
        IosConfirmationDialog(
            title = "Update Alma on all your devices?",
            message = "Each one downloads its update and restarts on it. A reply being written there stops.",
            buttons = listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton("Update All") {
                    app.scope.launch {
                        val outcomes = app.updateAllDevices()
                        if (outcomes.isEmpty()) return@launch
                        Haptics.notify(Haptics.Notify.Success)
                        summary = updateAllSummary(outcomes)
                    }
                },
            ),
            onDismiss = { confirming = false },
        )
    }
    summary?.let { m ->
        IosAlert(
            title = "Update All Devices",
            message = m,
            buttons = listOf(AlertButton("OK", AlertButton.Role.Cancel)),
            onDismiss = { summary = null },
        )
    }
}

internal fun updateAllSummary(outcomes: List<AppModel.DeviceUpdateOutcome>): String {
    fun n(o: AppModel.DeviceUpdateOutcome) = outcomes.count { it == o }
    val lines = ArrayList<String>()
    fun add(o: AppModel.DeviceUpdateOutcome, key: String) { if (n(o) > 0) lines += me.yetone.alma.support.L10n.format(key, n(o)) }
    add(AppModel.DeviceUpdateOutcome.Restarting, "%d restarting to update")
    add(AppModel.DeviceUpdateOutcome.UpToDate, "%d already up to date")
    add(AppModel.DeviceUpdateOutcome.AskedOnComputer, "%d asking on the computer first")
    add(AppModel.DeviceUpdateOutcome.Unsupported, "%d can't be updated from the phone")
    add(AppModel.DeviceUpdateOutcome.Unreachable, "%d couldn't be reached")
    add(AppModel.DeviceUpdateOutcome.Failed, "%d couldn't update")
    return lines.joinToString("\n")
}

/**
 * The phone's Restart Now / Cancel before it restarts the computer's Alma,
 * then what came of it.
 */
@Composable
fun DesktopRestartConfirmation(app: AppModel, version: String?, onAsking: (Boolean) -> Unit = {}, onDismiss: () -> Unit) {
    var result by remember { mutableStateOf<AppModel.DesktopInstall?>(null) }
    var open by remember { mutableStateOf(true) }
    var pending by remember { mutableStateOf(false) }
    // The card dismisses itself before a button's action runs: closed with
    // nothing under way (Cancel, a tap outside) is the end of it.
    LaunchedEffect(open) { if (!open && !pending && result == null) onDismiss() }
    if (open) {
        IosConfirmationDialog(
            title = "Restart Alma on the computer to update?",
            message = "Alma closes and reopens on the new version, which takes a few seconds. A reply being written stops.",
            buttons = listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton("Restart Now") {
                    pending = true
                    onAsking(true)
                    // The app's scope: the answer outlives this card.
                    app.scope.launch {
                        val r = app.installDesktopUpdate()
                        pending = false
                        onAsking(false)
                        if (r == AppModel.DesktopInstall.Restarting) {
                            Haptics.notify(Haptics.Notify.Success)
                            onDismiss()
                        } else {
                            result = r
                        }
                    }
                },
            ),
            onDismiss = { open = false },
        )
    }
    result?.let { r ->
        IosAlert(
            title = if (r == AppModel.DesktopInstall.AskedOnComputer) "Confirm on the computer" else "Couldn't restart",
            message = when (r) {
                AppModel.DesktopInstall.AskedOnComputer -> "This version of Alma on the computer asks there before it restarts. Updates after this one can be finished from the phone."
                is AppModel.DesktopInstall.Failed -> r.message
                else -> null
            },
            buttons = listOf(AlertButton("OK", AlertButton.Role.Cancel)),
            onDismiss = { result = null; onDismiss() },
        )
    }
}

/**
 * Drops in under the status bar once per version when an update is ready on
 * the computer, wherever the phone is (herdr included), and leaves on its
 * own. Restart from it, or later from Settings.
 */
@Composable
fun DesktopUpdateNote(app: AppModel, enter: androidx.compose.animation.EnterTransition, exit: androidx.compose.animation.ExitTransition) {
    var shown by remember { mutableStateOf<String?>(null) }
    var confirming by remember { mutableStateOf(false) }
    val u = app.desktopUpdate
    val pairing = app.pairing
    val announce = if (pairing != null && u != null && u.ready && app.desktopRestarting == null && u.version != null) "${pairing.id}|${u.version}" else null
    val again = DevFlags.env("ALMA_DEV_UPDATE_NOTE") != null
    LaunchedEffect(announce) {
        val key = announce ?: run { shown = null; return@LaunchedEffect }
        val seen = Defaults.string(SEEN_KEY)?.split('\n')?.filter { it.isNotEmpty() } ?: emptyList()
        if (!again && key in seen) return@LaunchedEffect
        Defaults.set(SEEN_KEY, (seen + key).takeLast(20).joinToString("\n"))
        delay(1000)
        shown = key
        Haptics.selection()
        delay(if (again) 600_000 else 8000)
        if (shown == key && !confirming) shown = null
    }
    AnimatedVisibility(shown != null && u != null, enter = enter, exit = exit) {
        val v = u?.version ?: return@AnimatedVisibility
        Row(
            Modifier
                .padding(top = 6.dp)
                .floatingChrome(CircleShape)
                .padding(start = 16.dp, end = 8.dp, top = 6.dp, bottom = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Sym("arrow.down.circle", IosFont.subheadline, Theme.accent)
            Column(verticalArrangement = Arrangement.spacedBy(1.dp)) {
                T("Alma $v is ready", IosFont.subheadline.semibold, Theme.Text.primary, maxLines = 1)
                T(desktopUpdateWhere(pairing?.name), IosFont.caption, Sys.secondaryLabel, maxLines = 1)
            }
            Box(
                Modifier
                    .clip(CircleShape)
                    .clickable(remember { MutableInteractionSource() }, null) { Haptics.selection(); confirming = true }
                    .padding(horizontal = 10.dp, vertical = 8.dp),
            ) {
                T("Restart", IosFont.subheadline.semibold, Theme.accent, maxLines = 1)
            }
        }
    }
    if (confirming) {
        DesktopRestartConfirmation(app, u?.version, onDismiss = { confirming = false; shown = null })
    }
}

private const val SEEN_KEY = "desktopUpdateNoteSeen"

/**
 * The note's second line: which computer, when the phone knows its name
 * (several can be paired; a relay pairing's host is the relay's, so it never
 * stands in). iOS's key is "On %@", too short for L10n's pattern table, so
 * the Chinese and the Korean are built here.
 */
internal fun desktopUpdateWhere(name: String?, lang: String = me.yetone.alma.support.L10n.lang): String = when {
    name.isNullOrBlank() -> "On your computer"
    lang == "zh" -> "在 $name 上"
    lang == "ko" -> "${name}에서"
    else -> "On $name"
}
