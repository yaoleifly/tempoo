package me.yetone.alma.agents

import me.yetone.alma.chat.ToolExpand

/**
 * What a run of steps shows under its line: nothing, its last few steps, or
 * all of it. One open-or-not said all three, so a live run folded by hand
 * still showed its last steps and the tap only turned the chevron
 * (X: @elespitter). Mirrors the desktop's hdcStepsShows.
 */
internal enum class StepsShown {
    Line, Tail, All;

    /** What a tap makes the reader's choice: whatever shows folds to the
     *  line, and the line opens to all of it. */
    val tapped: Boolean get() = this == Line

    companion object {
        /** [choice]: the reader's fold, null until one is made; until then
         *  Settings → Tool calls says ([mode]). [live]: the agent is on it. */
        fun of(choice: Boolean?, live: Boolean, mode: ToolExpand): StepsShown = when {
            choice != null -> if (choice) All else Line
            mode == ToolExpand.Always -> All
            mode == ToolExpand.Never -> Line
            live -> Tail
            else -> Line
        }
    }
}
