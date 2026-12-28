// Whether tool calls and thinking start open or folded: Settings → Tool calls
// and Fold thinking, the computer's own two settings (desktop Settings →
// Chat). They were on the computer only, on two pages, and neither was found
// (X: @elespitter). Read by an agent's chat (agents/StepsFold.kt) and Alma's
// own (ActivitySegment, TurnFold).
package me.yetone.alma.chat

import androidx.compose.runtime.Composable
import me.yetone.alma.app.LocalApp
import me.yetone.alma.networking.AppSettings
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n

/** How a run of tool calls starts (ui.toolCardDefaultExpand); a tap wins over it. */
enum class ToolExpand(val wire: String) {
    /** In view while the run is on, then folded to its line. */
    Auto("auto"),
    /** Every call in view. Not its details, as on desktop: a run is one item
     *  of the chat's list, and ten calls with 200 lines of output each held
     *  the page for 107 ms as they scrolled into view (12 without). */
    Always("always"),
    /** Its line, live too. */
    Never("never");

    val label: String
        get() = when (this) {
            Auto -> "Automatic"
            // The table's "Expanded" is what a screen reader calls an open row.
            Always -> when (L10n.lang) { "zh" -> L10n.zh("展开"); "ko" -> "펼침"; else -> "Expanded" }
            Never -> "Folded"
        }

    companion object {
        fun from(raw: String?): ToolExpand = entries.firstOrNull { it.wire == raw } ?: Auto
    }
}

/** What starts open in a chat, until the reader taps it. */
data class FoldDefaults(
    val tools: ToolExpand = ToolExpand.Auto,
    /** A live thought's words stay away until it is tapped (chat.autoCollapseReasoning). */
    val foldThinking: Boolean = false,
    /** Screenshots: everything open. */
    val expandAll: Boolean = false,
) {
    /**
     * Whether one of Alma's activity segments starts open. [live]: its turn
     * still streams. A segment that only thought has no tool call for the
     * first setting to be about.
     */
    fun opens(thinkingOnly: Boolean, live: Boolean): Boolean = when {
        thinkingOnly || tools == ToolExpand.Auto -> if (live) !foldThinking else expandAll
        else -> tools == ToolExpand.Always
    }

    companion object {
        fun of(s: AppSettings?): FoldDefaults =
            if (s == null) FoldDefaults() else FoldDefaults(s.toolCardDefaultExpand, s.autoCollapseReasoning)
    }
}

/** As the computer on screen has them. */
@Composable
fun foldDefaults(): FoldDefaults = FoldDefaults.of(LocalApp.current?.settings).copy(expandAll = DevFlags.expandAll)

/**
 * One change to the two settings: what the chats show at once, what PUT
 * /api/settings sends (that one key: the computer merges it in), and what
 * puts it back if the computer didn't take it.
 */
data class FoldChange(val tools: ToolExpand? = null, val foldThinking: Boolean? = null) {
    fun body(): JsonValue =
        if (tools != null) JsonValue.of("ui" to JsonValue.of("toolCardDefaultExpand" to tools.wire))
        else JsonValue.of("chat" to JsonValue.of("autoCollapseReasoning" to (foldThinking == true)))

    fun put(s: AppSettings): AppSettings =
        if (tools != null) s.copy(toolCardDefaultExpand = tools) else s.copy(autoCollapseReasoning = foldThinking == true)

    /** [s] with this change's key as [saved], what the computer last had. */
    fun undo(s: AppSettings, saved: AppSettings): AppSettings =
        if (tools != null) s.copy(toolCardDefaultExpand = saved.toolCardDefaultExpand) else s.copy(autoCollapseReasoning = saved.autoCollapseReasoning)

    /** The same key set again: only the newest one's outcome shows. */
    fun sameKey(o: FoldChange): Boolean = (tools != null) == (o.tools != null)
}
