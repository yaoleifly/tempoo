// Settings → Tool calls and Fold thinking: how the chats' tool calls and
// thinking start (chat/ToolExpand.kt). The computer's own settings.
package me.yetone.alma.settings

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import me.yetone.alma.app.AppModel
import me.yetone.alma.chat.FoldChange
import me.yetone.alma.chat.ToolExpand
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.IosAlert
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosRow
import me.yetone.alma.design.IosSection
import me.yetone.alma.design.IosToggle
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.SettingsGrid
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.AppSettings
import me.yetone.alma.support.Haptics

@Composable
internal fun FoldSection(app: AppModel) {
    val s = app.settings
    IosSection {
        MenuRow(
            "Tool calls", s.toolCardDefaultExpand.label,
            ToolExpand.entries.map { v ->
                MenuItem(v.label, checked = v == s.toolCardDefaultExpand) {
                    Haptics.selection()
                    if (v != app.settings.toolCardDefaultExpand) app.setFold(FoldChange(tools = v))
                }
            },
        )
        IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
            T("Fold thinking", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
            IosToggle(s.autoCollapseReasoning, { Haptics.selection(); app.setFold(FoldChange(foldThinking = it)) })
        }
    }
    app.foldSettingsError?.let { why ->
        IosAlert("Couldn't save", why, listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { app.foldSettingsError = null })
    }
}

/**
 * Saves the changes one after the other. A change shows at once; one the
 * computer didn't take goes back to what it last had, and says why. Two in a
 * row: the first one's answer still has the second's old value, so only the
 * last answer is read.
 */
internal class FoldSettingsSaver(
    private val scope: CoroutineScope,
    private val read: () -> AppSettings,
    private val write: (AppSettings) -> Unit,
    private val save: suspend (FoldChange) -> AppSettings,
    /** The computer they are for is still the one on screen. */
    private val current: () -> Boolean,
    private val adopt: (AppSettings) -> Unit,
    private val failed: (Throwable) -> Unit,
    /** Nothing left to save after a failure: what does the computer have? */
    private val refresh: suspend () -> Unit,
) {
    private val waiting = ArrayDeque<FoldChange>()
    private var saved: AppSettings? = null
    private var running = false

    fun set(change: FoldChange) {
        val before = read()
        if (!running) saved = before
        write(change.put(before))
        waiting += change
        if (running) return
        running = true
        scope.launch {
            val ask = try { drain() } finally { running = false }
            if (ask) refresh()
        }
    }

    /** Whether one of them failed. */
    private suspend fun drain(): Boolean {
        var lost = false
        while (true) {
            val change = waiting.firstOrNull() ?: return lost
            val answer = runCatching { save(change) }
            waiting.removeFirst()
            if (!current()) { waiting.clear(); return false }
            answer.onSuccess { s ->
                saved = s
                if (waiting.isEmpty()) adopt(s)
            }
            answer.onFailure { e ->
                if (waiting.none { it.sameKey(change) }) saved?.let { write(change.undo(read(), it)) }
                lost = true
                failed(e)
            }
        }
    }
}
