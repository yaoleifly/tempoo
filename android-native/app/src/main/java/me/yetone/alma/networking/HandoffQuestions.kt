// AskUserQuestion on the phone. Port of Networking/HandoffQuestions.swift.

package me.yetone.alma.networking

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
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.Broadcaster
import me.yetone.alma.support.JsonValue

data class UserQuestion(
    val id: Int,
    val header: String,
    val question: String,
    val multiSelect: Boolean,
    val allowCustomAnswer: Boolean,
    val isSecret: Boolean,
    val options: List<Option>,
) {
    data class Option(val label: String, val description: String?) {
        val id: String get() = label
    }

    companion object {
        fun from(json: JsonValue, index: Int) = UserQuestion(
            id = index,
            header = json["header"]?.string ?: "",
            question = json["question"]?.string ?: "",
            multiSelect = json["multiSelect"]?.bool ?: false,
            allowCustomAnswer = json["allowCustomAnswer"]?.bool ?: true,
            isSecret = json["isSecret"]?.bool ?: false,
            options = json["options"]?.array.orEmpty().mapNotNull { o ->
                val label = o["label"]?.string
                if (label.isNullOrEmpty()) null else Option(label, o["description"]?.string)
            },
        )
    }
}

/** Something a chat waits on you for: an approval or a question. */
interface AsksInChat {
    val threadId: String?
}

data class PendingQuestion(
    val requestId: String,
    override val threadId: String?,
    val toolCallId: String?,
    val source: String,
    val questions: List<UserQuestion>,
) : AsksInChat {
    val id: String get() = requestId

    companion object {
        fun from(json: JsonValue?): PendingQuestion? {
            val rid = json?.get("requestId")?.string ?: return null
            return PendingQuestion(
                rid,
                json["threadId"]?.string,
                json["metadata"]?.get("toolCallId")?.string,
                json["source"]?.string ?: "",
                json["questions"]?.array.orEmpty().mapIndexed { i, q -> UserQuestion.from(q, i) },
            )
        }
    }
}

data class QuestionAnswer(val selected: List<String> = emptyList(), val custom: String = "") {
    val isAnswered: Boolean get() = selected.isNotEmpty() || custom.isNotBlank()

    val json: JsonValue
        get() {
            val o = linkedMapOf<String, JsonValue>("selected" to JsonValue.wrap(selected))
            val c = custom.trim()
            if (c.isNotEmpty()) o["custom"] = JsonValue.Str(c)
            return JsonValue.Obj(o)
        }
}

/** The list of what the computer waits on (questions, or approvals), pulled
 *  again. A link that was just reset can fail the GET, so it is tried a few
 *  times; a trigger landing while a round is in flight queues another; and
 *  what the socket said meanwhile is replayed over the fetched list, so an
 *  older answer can neither wipe a card just shown nor bring back one just
 *  answered. One try and no replay lost the question asked in that moment,
 *  until the next reconnect. iOS: AppModel.refreshPendingQuestions. */
internal class PendingRefresh<T>(private val idOf: (T) -> String) {
    private var running = false
    private var again = false
    /** What came during a round: shown, or (null) over. */
    private val heard = ArrayList<Pair<String, T?>>()

    fun shown(item: T) { if (running) heard.add(idOf(item) to item) }

    fun resolved(id: String) { if (running) heard.add(id to null) }

    /** [ask] gives null when it failed. */
    suspend fun run(ask: suspend () -> List<T>?, take: (List<T>) -> Unit) {
        if (running) { again = true; return }
        running = true
        try {
            do {
                again = false
                heard.clear()
                var got: List<T>? = null
                for (wait in WAITS_MS) {
                    if (wait > 0) delay(wait)
                    got = ask()
                    if (got != null) break
                }
                if (got != null) take(heard.fold(got) { list, (id, item) -> list.with(id, item) })
            } while (again)
        } finally {
            running = false
            heard.clear()
        }
    }

    private fun List<T>.with(id: String, item: T?): List<T> = when {
        item == null -> filter { idOf(it) != id }
        any { idOf(it) == id } -> map { if (idOf(it) == id) item else it }
        else -> this + item
    }

    private companion object {
        val WAITS_MS = longArrayOf(0, 500, 1500)
    }
}

/** A frame of /ws/handoff/user-questions or /ws/handoff/tool-approvals. */
sealed class HandoffEvent {
    data object Connected : HandoffEvent()
    data class Show(val request: JsonValue) : HandoffEvent()
    data class Resolved(val requestId: String) : HandoffEvent()
    /** A chat's permission mode changed (chat/ToolModes.kt). */
    data class Mode(val threadId: String, val mode: String) : HandoffEvent()
}

/** The pending questions (or tool approvals) on the computer; reconnects, and each (re)connect is followed by a fresh GET. */
@OptIn(ExperimentalCoroutinesApi::class)
class HandoffSocket(private val backend: Backend, private val path: String) {
    private val actor = Dispatchers.Default.limitedParallelism(1)
    private val scope = CoroutineScope(SupervisorJob() + actor)
    private var socket: BackendSocket? = null
    private var loop: Job? = null
    @Volatile private var backoff: Job? = null
    private var stopped = false
    private val bus = Broadcaster<HandoffEvent>()

    fun events(): Flow<HandoffEvent> = bus.stream()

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
    }

    fun redialNow() { backoff?.cancel() }

    suspend fun kick() = withContext(actor) { backoff?.cancel(); socket?.close(); Unit }

    private suspend fun run() {
        var wait = 1.0
        while (!stopped && scope.isActive) {
            try {
                val s = backend.socket(path)
                socket = s
                wait = 1.0
                bus.publish(HandoffEvent.Connected)
                for (m in s.messages) {
                    val json = (m as? SocketMessage.Text)?.text?.let { JsonValue.parse(it) } ?: continue
                    when (json["type"]?.string) {
                        "show" -> json["request"]?.let { bus.publish(HandoffEvent.Show(it)) }
                        "resolved" -> json["decision"]?.get("requestId")?.string?.let { bus.publish(HandoffEvent.Resolved(it)) }
                        "mode" -> bus.publish(HandoffEvent.Mode(json["threadId"]?.string ?: continue, json["mode"]?.string ?: continue))
                    }
                }
                socket = null
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (_: Throwable) {
                socket = null
            }
            if (stopped) return
            val j = scope.launch { delay((wait * 1000).toLong()) }
            backoff = j
            try { j.join() } finally { j.cancel(); backoff = null }
            wait = minOf(wait * 2, 8.0)
        }
    }
}
