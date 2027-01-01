package me.yetone.alma.agents

import java.time.Instant
import java.util.UUID
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.JsonValue

/**
 * ALMA_DEV_HERDR_ECHO=queue (with ALMA_DEV_HERDR_RAIL=1, pane p3): a message
 * sent goes as on a real computer. The pane turns working, the transcript gets
 * the message and an answer; one sent meanwhile waits in the queue, and is
 * taken in after the turn, the transcript a moment before the queue lets it
 * go; Edit takes back what waits. ALMA_DEV_HERDR_ECHO_NEW=1: nothing was said before.
 * ALMA_DEV_HERDR_ECHO_BUSY=<s>: how long the first turn goes on.
 * ALMA_DEV_HERDR_ECHO_FAIL=<s>[:<word>]: a message (with the word in it) is
 * refused after that long.
 * (iOS: echoQueue in App/DevHerdrSurface.swift.)
 */
internal object DevHerdrEcho {
    const val PANE = "p3"
    val on: Boolean get() = DevFlags.env("ALMA_DEV_HERDR_ECHO") == "queue"
    val fresh: Boolean get() = DevFlags.env("ALMA_DEV_HERDR_ECHO_NEW") == "1"

    /** How long until `text` is refused, in ms; null for one that goes. */
    fun fails(text: String): Long? {
        val (after, word) = (DevFlags.env("ALMA_DEV_HERDR_ECHO_FAIL") ?: return null).let { it.substringBefore(":") to it.substringAfter(":", "") }
        return after.toDoubleOrNull()?.takeIf { word in text }?.let { (it * 1000).toLong() }
    }

    /** The pane's status changed: the list is to be told. */
    var onStatus: () -> Unit = {}
    var status: String? = null; private set

    // All of it on the main thread.
    private val scope = CoroutineScope(Dispatchers.Main)
    private val said = ArrayList<JsonValue>()
    private val waits = ArrayList<HerdrQueuedMessage>()
    private var socket: Socket? = null

    val end: Int get() = 4000 + said.size * 10
    fun page(before: List<JsonValue>): JsonValue = JsonValue.of("start" to 0, "end" to end, "items" to (if (fresh) emptyList() else before) + said)

    suspend fun open(): BackendSocket = withContext(Dispatchers.Main) { Socket().also { socket = it } }

    fun sent(text: String) {
        scope.launch {
            if (status == "working") {
                delay(700)
                // Done meanwhile: then it is one sent at rest.
                if (status != "working") return@launch sent(text)
                waits += HerdrQueuedMessage(UUID.randomUUID().toString(), text, editable = true)
                return@launch queue()
            }
            delay(1000)
            turn("working")
            delay(800)
            say("user", text)
            delay(2000)
            say("assistant", "On it. Reading the list's layout first.")
            // At work long enough for more to be typed and to wait.
            delay(((DevFlags.env("ALMA_DEV_HERDR_ECHO_BUSY")?.toDoubleOrNull() ?: 2.0) * 1000).toLong())
            while (true) {
                delay(2500)
                val next = waits.firstOrNull() ?: break
                say("user", next.text)
                delay(60)
                waits.removeAll { it.id == next.id }
                queue()
                delay(1500)
                say("assistant", "Done. The row keeps its place now.")
            }
            turn("done")
        }
    }

    /** POST /api/herdr/queue/take: the queue is empty a moment before the
     *  words are here, as on a real computer. */
    suspend fun take(): JsonValue = withContext(Dispatchers.Main) {
        delay(400)
        val all = waits.toList()
        if (all.isEmpty()) return@withContext JsonValue.of("error" to JsonValue.of("code" to "queue_empty", "message" to "the agent has taken the message in already"))
        waits.clear()
        queue()
        delay(800)
        val files = ArrayList<String>()
        val words = all.map { m ->
            val parts = m.text.split(" ")
            val at = parts.takeWhile { "/uploads/" in it }
            files += at
            parts.drop(at.size).joinToString(" ")
        }.filter { it.isNotEmpty() }
        JsonValue.of("ok" to true, "text" to words.joinToString("\n"), "attachments" to files)
    }

    private fun turn(to: String) {
        status = to
        onStatus()
    }

    private fun say(kind: String, text: String) {
        val item = JsonValue.of("id" to "echo-${said.size}", "kind" to kind, "time" to Instant.now().toString(), "text" to text)
        said += item
        socket?.push(JsonValue.of("type" to "items", "end" to end, "items" to listOf(item)))
    }

    private fun queue() {
        socket?.push(JsonValue.of("type" to "queued", "queued" to waits.map { JsonValue.of("id" to it.id, "text" to it.text, "editable" to it.editable) }))
    }

    private class Socket : BackendSocket {
        private val all = Channel<SocketMessage>(Channel.UNLIMITED)
        override val messages: ReceiveChannel<SocketMessage> get() = all
        fun push(json: JsonValue) { all.trySend(SocketMessage.Text(json.encoded().decodeToString())) }
        override suspend fun send(text: String) {}
        override suspend fun close() { all.close() }
    }
}
