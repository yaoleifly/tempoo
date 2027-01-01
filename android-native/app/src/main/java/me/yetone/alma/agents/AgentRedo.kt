package me.yetone.alma.agents

import java.time.Instant

/**
 * A message sent to the agent again (Retry) or changed (Edit) takes the
 * place of itself and of all that came after it. The computer has to take
 * the conversation back first, which can be two minutes when the agent has
 * to be stopped and opened again; the old reply stayed on screen all that
 * time, and then everything changed at once (postmortem/803). So the chat
 * takes it away at the press and shows the message as sent. What was read
 * of the transcript isn't touched: when the computer refuses, all of it is
 * on screen again. Same rules as the desktop's herdr/chat_redo.go and iOS's
 * AgentRedo.swift.
 *
 * [id] is the message; it and what follows are away. [pending] is what it
 * shows as meanwhile, among the sent ones; [before], those on their way
 * before it, go with the rest. [asked] is when the turn it ends was asked
 * for, for when it doesn't. [last] is the last row there was when the
 * computer had taken the conversation back: what comes after it is new, and
 * shows. Null until then.
 */
internal data class AgentRedo(
    val id: String,
    val pending: String,
    val before: Set<String>,
    val asked: Instant?,
    val last: String? = null,
) {
    /** The computer hasn't gone back yet: the same words in the transcript
     *  are the old message's, and a refusal puts everything back. */
    val waits: Boolean get() = last == null

    /** The rows that are away. Null: none are. */
    fun away(index: Map<String, Int>, count: Int): IntRange? {
        if (last == null) {
            val from = index[id] ?: return null
            return if (from < count) from until count else null
        }
        val to = index[last] ?: return null
        // Only the end of the old transcript was read: all of it follows
        // the message.
        val from = index[id] ?: 0
        return if (to < count && from <= to) from..to else null
    }
}
