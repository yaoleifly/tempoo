// The /ws/threads socket: every thread event for every thread, plus the
// client frames. Reconnects itself (at once after a dropped link, then
// backing off); consumers resync on `sync_connected`.
// Port of Networking/ThreadSocket.swift.

package me.yetone.alma.networking

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.chat.FileAttachment
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.Broadcaster
import me.yetone.alma.support.Iso
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Log
import java.time.Instant
import java.util.TimeZone

class ThreadEvent private constructor(val type: String, val data: JsonValue, val timestamp: Instant) {
    val threadId: String? get() = data["threadId"]?.string ?: data["id"]?.string

    companion object {
        fun from(json: JsonValue): ThreadEvent? {
            val type = json["type"]?.string ?: return null
            return ThreadEvent(type, json["data"] ?: JsonValue.Obj(emptyMap()), Iso.parse(json["timestamp"]?.string) ?: Instant.now())
        }

        fun local(type: String, data: JsonValue = JsonValue.Obj(emptyMap())) = ThreadEvent(type, data, Instant.now())
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class ThreadSocket(private val backend: Backend) {
    private val actor = Dispatchers.Default.limitedParallelism(1)
    private val scope = CoroutineScope(SupervisorJob() + actor)
    private var socket: BackendSocket? = null
    private var loop: Job? = null
    @Volatile private var backoff: Job? = null
    private var stopped = false
    private val bus = Broadcaster<ThreadEvent>()
    @Volatile var isConnected = false
        private set
    /** Counts the sockets dialed: a frame is known by the one it went out
     *  on ([generate] returns it), and [carries] says whether that one is
     *  still up. */
    @Volatile private var session = 0L
    private val waiters = mutableListOf<CompletableDeferred<Boolean>>()

    fun events(): Flow<ThreadEvent> = bus.stream()

    suspend fun start() = withContext(actor) {
        if (loop != null) return@withContext
        stopped = false
        loop = scope.launch { run() }
    }

    suspend fun stop() = withContext(actor) {
        stopped = true
        backoff?.cancel()
        backoff = null
        loop?.cancel()
        loop = null
        socket?.close()
        socket = null
        setConnected(false)
        resumeWaiters(false)
    }

    /** The tunnel is back or the user tapped retry: dial now instead of waiting out the backoff. */
    fun redialNow() { backoff?.cancel() }

    /** Tear down the current socket so the loop dials again immediately. */
    suspend fun kick() = withContext(actor) { backoff?.cancel(); socket?.close(); Unit }

    private fun setConnected(v: Boolean) {
        if (isConnected == v) return
        isConnected = v
        bus.publish(ThreadEvent.local(if (v) "sync_connected" else "sync_disconnected"))
        if (v) resumeWaiters(true)
    }

    private fun resumeWaiters(ok: Boolean) {
        val w = waiters.toList()
        waiters.clear()
        w.forEach { it.complete(ok) }
    }

    private suspend fun waitConnected(timeoutMs: Long): Boolean {
        if (socket != null) return true
        val d = CompletableDeferred<Boolean>()
        waiters.add(d)
        return withTimeoutOrNull(timeoutMs) { d.await() } ?: run { waiters.remove(d); false }
    }

    /** A session that lasted this long ended because the link dropped (a
     *  tunnel teardown, a resume, a kick), not because the Mac refuses it:
     *  the next dial goes at once. One that keeps ending sooner backs off. */
    private val healthySessionMs = 5_000L

    private suspend fun run() {
        var wait = 1.0
        while (!stopped && scope.isActive) {
            try {
                Log.socket.info("threads socket dialing")
                val s = backend.socket("/ws/threads")
                socket = s
                session += 1
                setConnected(true)
                Log.socket.info("threads socket connected")
                val opened = android.os.SystemClock.elapsedRealtime()
                for (m in s.messages) {
                    val text = (m as? SocketMessage.Text)?.text ?: continue
                    val e = JsonValue.parse(text)?.let { ThreadEvent.from(it) } ?: continue
                    bus.publish(e)
                }
                Log.socket.info("threads socket ended")
                socket = null
                setConnected(false)
                // A dropped link used to cost a flat second before the
                // redial even began, on top of the dial itself.
                if (android.os.SystemClock.elapsedRealtime() - opened >= healthySessionMs) wait = 0.0
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                Log.socket.error("threads socket dial failed: ${e.message}")
                socket = null
                setConnected(false)
            }
            if (stopped) return
            Log.socket.info("threads socket redial in ${wait}s")
            if (wait > 0) {
                val j = scope.launch { delay((wait * 1000).toLong()) }
                backoff = j
                try { j.join() } finally { j.cancel(); backoff = null }
            }
            wait = if (wait == 0.0) 1.0 else minOf(wait * 2, 8.0)
        }
    }

    /** Whether the socket a frame went out on ([generate]'s session) is
     *  still the one up: a frame written on a link that never dropped
     *  reached the Mac, however long its echo takes. */
    suspend fun carries(session: Long): Boolean = withContext(actor) { socket != null && this@ThreadSocket.session == session }

    private suspend fun send(type: String, data: JsonValue): Long = withContext(actor) {
        if (socket == null) {
            Log.socket.info("send $type: no socket, waiting for reconnect")
            val t0 = System.currentTimeMillis()
            val ok = waitConnected(30_000)
            Log.socket.info("send $type: reconnect wait ${if (ok) "succeeded" else "timed out"} after ${(System.currentTimeMillis() - t0) / 1000}s")
        }
        val s = socket ?: run {
            Log.socket.error("send $type with no socket")
            throw RelayError.NotConnected()
        }
        val on = session
        s.send(JsonValue.of("type" to type, "data" to data).text)
        on
    }

    data class GenerateRequest(
        val threadId: String,
        val model: String? = null,
        val text: String? = null,
        val files: List<FileAttachment> = emptyList(),
        val optimisticId: String? = null,
        val retryOfMessageId: String? = null,
        val replaceMessageId: String? = null,
        val reasoningEffort: String? = null,
        /** Fold the message into the running turn (mid-turn steering). */
        val steer: Boolean = false,
        /** The message this one answers (`userMessageMetadata.replyTo`). */
        val replyTo: me.yetone.alma.chat.ReplyTo? = null,
        /** The voice message's uploaded audio (`userMessageMetadata.voice`). */
        val voice: me.yetone.alma.chat.VoiceNote? = null,
        /** Reply again to the user message the thread ends on (desktop's
         *  "retry from the conversation end"): nothing is replaced, and a turn
         *  still running there is superseded instead of doubled. */
        val regenerate: Boolean = false,
        /** Fast (priority tier) for this turn; null leaves the chat's own. */
        val fastMode: Boolean? = null,
        /** What a side chat's turn is limited to, and told. */
        val side: me.yetone.alma.chat.SideTurn = me.yetone.alma.chat.SideTurn(),
    )

    /** Returns the session the frame went out on (see [carries]). */
    suspend fun generate(r: GenerateRequest): Long {
        val data = linkedMapOf<String, JsonValue>(
            "threadId" to JsonValue.Str(r.threadId),
            "tools" to JsonValue.wrap(listOf("__auto__")),
            "enabledMCPServerIds" to JsonValue.Arr(emptyList()),
        )
        r.model?.let { data["model"] = JsonValue.Str(it) }
        data["userMessage"] = if (r.text != null) {
            val parts = r.files.map { JsonValue.of("type" to "file", "mediaType" to it.mediaType, "url" to it.dataURL, "filename" to it.filename) } +
                JsonValue.of("type" to "text", "text" to r.text)
            JsonValue.of("role" to "user", "parts" to parts)
        } else JsonValue.Null
        data["retryOfMessageId"] = r.retryOfMessageId?.let { JsonValue.Str(it) } ?: JsonValue.Null
        data["replaceMessageId"] = r.replaceMessageId?.let { JsonValue.Str(it) } ?: JsonValue.Null
        if (r.regenerate) data["regenerate"] = JsonValue.Bool(true)
        r.reasoningEffort?.let { data["reasoningEffort"] = JsonValue.Str(it) }
        r.fastMode?.let { data["fastMode"] = JsonValue.Bool(it) }
        val meta = linkedMapOf<String, JsonValue>("sentAtTimeZone" to JsonValue.Str(TimeZone.getDefault().id))
        if (r.optimisticId != null && r.replaceMessageId == null) meta["optimisticId"] = JsonValue.Str(r.optimisticId)
        r.replyTo?.let { meta["replyTo"] = it.json }
        r.voice?.let { meta["voice"] = it.json }
        data["userMessageMetadata"] = JsonValue.Obj(meta)
        data["fromQuickChat"] = JsonValue.Bool(false)
        r.side.apply(data)
        return send(if (r.steer) "steer_generation" else "generate_response", JsonValue.Obj(data))
    }

    suspend fun stopGeneration(threadId: String) { send("stop_generation", JsonValue.of("threadId" to threadId)) }
}
