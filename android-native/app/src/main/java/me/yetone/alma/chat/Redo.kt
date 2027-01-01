package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue

/**
 * A retry or an edit under way in a chat. From the press on, the reply being
 * replaced (and all that followed it) is off the screen and "Thinking…"
 * stands in for it: it used to stay until the new one was written, seconds
 * later (postmortem/803). [ThreadModel.messages] still holds it, so a press
 * that fails brings it back. Same rules as the desktop's y2_retry.go and
 * iOS's Redo.swift.
 *
 * [id] is the message being replaced; with [after], an edit, it stays and
 * what follows it goes. [hides] is what the press took off the screen, null
 * until the list holds [id]: whatever comes later is shown, wherever it
 * lands. Hiding by position would hide the new reply too when its row comes
 * without its slot.
 */
data class Redo(val id: String, val after: Boolean = false, val hides: Set<String>? = null) {
    fun holding(messages: List<ChatMessage>): Redo {
        if (hides != null) return this
        val i = messages.indexOfFirst { it.id == id }
        if (i < 0) return this
        return copy(hides = messages.drop(if (after) i + 1 else i).mapTo(HashSet()) { it.id })
    }

    fun shown(messages: List<ChatMessage>): List<ChatMessage> =
        if (hides.isNullOrEmpty()) messages else messages.filter { it.id !in hides }

    companion object {
        /** The message a turn in [thread] replaces, by the server's
         *  `generating_snapshot`: a retry pressed on another device, or
         *  before this page was open. */
        fun replaced(thread: String, snapshot: JsonValue): String? =
            snapshot["replacing"]?.get(thread)?.string?.takeIf { it.isNotEmpty() }
    }
}
