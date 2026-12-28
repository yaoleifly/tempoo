package me.yetone.alma.agents

import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import me.yetone.alma.support.sharedIntStateOf
import me.yetone.alma.support.sharedStateMapOf

/** Words written for an agent that it never got, on their way back to the
 *  field they were written in: a send that failed, a message sent again that
 *  didn't go, a prompt the agent gave back when stopped.
 *
 *  They used to be written straight into the composer that sent them, and
 *  only when it was empty: with the next message already begun, or the chat
 *  left before the answer came, the message was in neither the chat nor the
 *  field. They go into the pane's draft first, whoever is looking, and a
 *  composer that is open takes them in front of what it holds. As on iOS. */
internal object AgentUnsent {
    class Message(
        /** As it was typed, without its files and quotes. */
        val text: String,
        val attachments: List<ComposerAttachment> = emptyList(),
        val quotes: List<AgentQuote> = emptyList(),
        /** Why it didn't go; null for a prompt taken back by a stop. */
        val reason: String? = null,
        /** The agent waits on a question: the reason goes once it's answered. */
        val blocked: Boolean = false,
        /** Brings the keyboard up, where the reader asked for the words. */
        val focuses: Boolean = false,
    ) {
        /** As it is sent; a draft has no quote cards to hold. */
        val words: String get() = if (quotes.isEmpty()) text else HerdrQuote.compose(quotes.map { it.text }, text)
    }

    private val waiting = sharedStateMapOf<String, List<Message>>()

    /** Counts what came back, for the rows that show a chat has a draft. */
    var given by sharedIntStateOf(0)
        private set

    private fun key(pairingId: String?, pane: String) = "${pairingId.orEmpty()}/$pane"

    fun giveBack(pairingId: String?, pane: String, message: Message) {
        val draft = AgentComposerDrafts.load(pairingId, pane)
        AgentComposerDrafts.save(pairingId, pane, inFront(message.words, draft.first), message.attachments + draft.second)
        val k = key(pairingId, pane)
        waiting[k] = waiting[k].orEmpty() + message
        given += 1
    }

    /** What no composer has taken yet. */
    fun waiting(pairingId: String?, pane: String): List<Message>? = waiting[key(pairingId, pane)]

    fun take(pairingId: String?, pane: String): List<Message> = waiting.remove(key(pairingId, pane)).orEmpty()

    /** In front of anything typed since: it was written first. */
    fun inFront(words: String, typed: String): String {
        val since = typed.trim()
        return when {
            words.isEmpty() -> since
            since.isEmpty() -> words
            else -> words + "\n" + since
        }
    }
}
