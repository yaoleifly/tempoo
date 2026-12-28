// Edit on the queued messages (iOS's AgentQueueEdit.swift, the desktop's
// hdc_queue_edit.go): sent while the agent works they wait in the agent, and a
// slip in one went along with it. The computer has the agent give them back,
// all at once, and they go into the field to be changed and sent again.

package me.yetone.alma.agents

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.Idempotency
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n

object HerdrQueue {
    /** What an agent gave back out of its queue: the words, and the files sent
     *  with them by their paths on its computer. */
    data class Back(val text: String, val files: List<String>)

    open class Failure(message: String) : Exception(message)

    /** The agent has the message already: nothing went wrong. */
    class Taken(message: String) : Failure(message)

    /** They come back together, so one that can't keeps them all. */
    fun canEdit(queued: List<HerdrQueuedMessage>): Boolean = queued.isNotEmpty() && queued.all { it.editable }

    /** The answer to POST /api/herdr/queue/take. */
    fun back(status: Int, json: JsonValue?): Back {
        json?.get("error")?.takeIf { it.obj != null }?.let { e ->
            when (e["code"]?.string) {
                "queue_empty" -> throw Taken(L10n.tr("The agent already has this message, so it can't be changed any more."))
                "agent_blocked" -> throw Failure(L10n.tr("The agent is waiting for your answer. Answer it first."))
                else -> e["message"]?.string?.takeIf { it.isNotEmpty() }?.let { throw Failure(it) }
            }
        }
        val text = json?.get("text")?.string
        if (status !in 200..299 || text == null) throw Failure("The computer answered with HTTP $status.")
        return Back(text, json["attachments"]?.array.orEmpty().mapNotNull { it.string })
    }
}

/** Has the pane's agent give back what waits. Keyed: the words are out of the
 *  agent by the time the answer comes, so a link that drops under it asks for
 *  the same answer again rather than losing them. */
suspend fun Backend.takeQueue(paneID: String, patienceMs: Long = 45_000, backoffMs: Long = 1_000): HerdrQueue.Back {
    val key = Idempotency.newKey()
    val deadline = System.currentTimeMillis() + patienceMs
    while (true) {
        try {
            val r = post("/api/herdr/queue/take", JsonValue.of("pane_id" to paneID), key)
            return HerdrQueue.back(r.status, r.json)
        } catch (e: CancellationException) {
            throw e
        } catch (e: HerdrQueue.Failure) {
            throw e
        } catch (e: Throwable) {
            if (!HerdrRewind.retryable(e) || System.currentTimeMillis() + backoffMs > deadline) throw e
            delay(backoffMs)
        }
    }
}
