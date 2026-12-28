package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue

/**
 * Where moving chats between the herdr TUI and Herdr Core stands on a
 * computer (server-go/internal/herdr/migration.go; ios-native
 * AgentMigration.swift). The computer's Alma does the moving and says how it goes on /ws/herdr:
 * {"type":"migrate"} for where it stands, {"type":"moved"} for each chat
 * that moved, with its old ids and new ones.
 */
data class HerdrMigration(
    /** How many chats the herdr TUI holds. */
    val legacy: Int = 0,
    /** "running", or Herdr Core's setup phase. */
    val core: String = "",
    /** A move ran or runs since the computer's Alma started. */
    val started: Boolean = false,
    val running: Boolean = false,
    val total: Int = 0,
    val done: Int = 0,
    val moved: Int = 0,
    val current: String = "",
    val skipped: List<Skipped> = emptyList(),
    val error: String = "",
    val finished: Boolean = false,
    /** The user asked: the computer moves each chat once it settles. */
    val auto: Boolean = false,
    /** Chats that won't move by themselves. */
    val stuck: List<Skipped> = emptyList(),
    /** How many Herdr Core chats can go back into the herdr TUI; 0 while the
     *  TUI is closed, and from an Alma that can't move them all. */
    val onCore: Int = 0,
    /** The user keeps chats in the herdr TUI, so nothing offers to move them. */
    val stay: Boolean = false,
    /** The last move back; null when none ran since the computer's Alma started. */
    val back: Back? = null,
) {
    /** A move of everything back into the herdr TUI. */
    data class Back(
        val running: Boolean = false,
        val total: Int = 0,
        val done: Int = 0,
        val moved: Int = 0,
        val current: String = "",
        val skipped: List<Skipped> = emptyList(),
        val error: String = "",
        val finished: Boolean = false,
    )

    /** Where a move takes every chat. */
    enum class Way { Core, Tui }

    /** The note's button: what it says, where it moves chats, and whether it
     *  asks first. */
    data class Go(val label: String, val way: Way, val asks: Boolean)

    /** A chat that stayed where it was, and why: "busy", "running",
     *  "unsupported", "account" or "failed". */
    data class Skipped(val paneID: String, val title: String, val reason: String) {
        companion object {
            fun from(j: JsonValue): Skipped? {
                val pane = j["pane_id"]?.string ?: return null
                return Skipped(pane, j["title"]?.string ?: "", j["reason"]?.string ?: "failed")
            }
        }
    }

    /** Herdr Core can run on the computer. */
    val coreUsable: Boolean get() = core.isNotEmpty() && core != "unsupported"

    /** There is something to move and Herdr Core can run there. */
    val canStart: Boolean get() = !busy && legacy > 0 && coreUsable

    /** Chats are on their way, either way. */
    val busy: Boolean get() = running || back?.running == true

    /** There are chats that can go back into the herdr TUI. */
    val canReturn: Boolean get() = !busy && onCore > 0

    /** How many chats will still move by themselves. */
    val waiting: Int get() = if (auto) maxOf(legacy - stuck.size, 0) else 0

    /** Every chat made it. */
    val allMoved: Boolean get() = started && finished && error.isEmpty() && legacy == 0

    /** The chats still left over: those that won't move by themselves once
     *  asked, else those the last move left. */
    val left: List<Skipped> get() = back?.skipped ?: if (auto) stuck else skipped

    fun shown(closed: Boolean): Boolean {
        if (closed || !coreUsable) return false
        return busy || (legacy > 0 && !stay) || (started && finished) || back?.finished == true
    }

    val title: String get() = when {
        back?.running == true -> "Moving to the herdr TUI… ${back.done}/${back.total}"
        back != null && back.error.isNotEmpty() -> "Couldn't move to the herdr TUI"
        back != null -> "Moved ${back.moved} to the herdr TUI"
        running -> "Moving to Herdr Core… $done/$total"
        started && finished && error.isNotEmpty() -> "Couldn't move to Herdr Core"
        allMoved -> "Every chat is on Herdr Core"
        waiting > 0 -> "$waiting chats will move to Herdr Core"
        auto -> "${left.size} chats can't move to Herdr Core"
        started && finished -> "Moved $moved to Herdr Core"
        legacy == 1 -> "1 chat is in the herdr TUI"
        else -> "$legacy chats are in the herdr TUI"
    }

    val detail: String? get() = when {
        back?.running == true -> back.current.ifEmpty { null }
        back != null && back.error.isNotEmpty() -> back.error
        back != null -> if (back.skipped.isEmpty()) null else "${back.skipped.size} stayed on Herdr Core:"
        running -> current.ifEmpty { null }
        started && finished && error.isNotEmpty() -> error
        allMoved -> null
        waiting > 0 -> "Each moves once it has been idle for a few minutes."
        auto -> null
        started && finished && skipped.isNotEmpty() -> "${skipped.size} stayed; they can move once they're idle:"
        !started -> "Herdr Core fits each terminal to the window, and each chat reopens with its conversation. Moved chats leave the herdr TUI: in a terminal, run hc to attach to them."
        else -> null
    }

    /** The chats that stayed, listed under the title. */
    val showsLeft: Boolean get() =
        if (back != null) back.finished && left.isNotEmpty()
        else !running && !allMoved && (finished || auto) && left.isNotEmpty()

    /** Start, move what is left, or move everything back. A tap used to move
     *  every chat at once, and the user found their herdr TUI empty (X:
     *  @darkodeve). */
    val button: Go? get() = when {
        back != null -> if (canReturn) Go("Move the rest", Way.Tui, false) else null
        !auto && canStart && started -> Go("Move the rest", Way.Core, false)
        !auto && canStart -> Go("Move to Herdr Core…", Way.Core, true)
        canReturn && (started || auto) -> Go("Move back…", Way.Tui, true)
        else -> null
    }

    /** What the question before a move of everything says: its title, and why. */
    fun question(way: Way): Pair<String, String> = when (way) {
        Way.Core -> (if (legacy == 1) "Move 1 chat to Herdr Core?" else "Move $legacy chats to Herdr Core?") to
            "They leave the herdr TUI, and each reopens on Herdr Core with its conversation. In a terminal, run hc to attach to them. You can move them back at any time."
        Way.Tui -> (if (onCore == 1) "Move 1 chat to the herdr TUI?" else "Move $onCore chats to the herdr TUI?") to
            "Each reopens there with its conversation. Those at work stay on Herdr Core, and split panes come back as separate tabs."
    }

    /** The same, as a move just asked for. */
    fun begun(way: Way = Way.Core): HerdrMigration = when (way) {
        Way.Core -> copy(started = true, running = true, done = 0, moved = 0, total = legacy, current = "", skipped = emptyList(), error = "", finished = false, back = null)
        Way.Tui -> copy(started = false, running = false, back = Back(running = true, total = onCore))
    }

    /** The same, as a move that couldn't start. */
    fun failed(way: Way, message: String): HerdrMigration = when (way) {
        Way.Core -> copy(running = false, error = message, finished = true)
        Way.Tui -> copy(back = Back(error = message, finished = true))
    }

    companion object {
        fun from(j: JsonValue): HerdrMigration {
            val st = j["state"]?.takeIf { it is JsonValue.Obj }
            val base = HerdrMigration(
                legacy = j["legacy"]?.int ?: 0,
                core = j["core"]?.string ?: "",
                auto = j["auto"]?.bool ?: false,
                stuck = j["stuck"]?.array?.mapNotNull { Skipped.from(it) } ?: emptyList(),
                onCore = j["on_core"]?.int ?: 0,
                stay = j["stay"]?.bool ?: false,
                back = j["back"]?.takeIf { it is JsonValue.Obj }?.let { b ->
                    Back(
                        running = b["running"]?.bool ?: false,
                        total = b["total"]?.int ?: 0,
                        done = b["done"]?.int ?: 0,
                        moved = b["moved"]?.int ?: 0,
                        current = b["current"]?.string ?: "",
                        skipped = b["skipped"]?.array?.mapNotNull { Skipped.from(it) } ?: emptyList(),
                        error = b["error"]?.string ?: "",
                        finished = b["finished_at"]?.double != null,
                    )
                },
            )
            if (st == null) return base
            return base.copy(
                started = true,
                running = st["running"]?.bool ?: false,
                total = st["total"]?.int ?: 0,
                done = st["done"]?.int ?: 0,
                moved = st["moved"]?.int ?: 0,
                current = st["current"]?.string ?: "",
                error = st["error"]?.string ?: "",
                finished = st["finished_at"]?.double != null,
                skipped = st["skipped"]?.array?.mapNotNull { Skipped.from(it) } ?: emptyList(),
            )
        }

        fun why(reason: String): String = when (reason) {
            "busy" -> "at work"
            "running" -> "running a program"
            "unsupported" -> "can't reopen its session"
            "account" -> "on another account"
            else -> "didn't move"
        }
    }
}

/** A chat that moved into Herdr Core: its old ids and its new ones. */
data class HerdrMoved(
    val fromPane: String, val fromTab: String, val fromWorkspace: String,
    val toPane: String, val toTab: String, val toWorkspace: String,
) {
    companion object {
        fun from(j: JsonValue): HerdrMoved? {
            val o = j["moved"] ?: return null
            val from = o["from_pane"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            val to = o["to_pane"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return HerdrMoved(
                from, o["from_tab"]?.string ?: "", o["from_workspace"]?.string ?: "",
                to, o["to_tab"]?.string ?: "", o["to_workspace"]?.string ?: "",
            )
        }
    }
}
