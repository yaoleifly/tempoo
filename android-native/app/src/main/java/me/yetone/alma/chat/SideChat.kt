// Side chats: a quick conversation beside a chat, or beside a coding agent's
// session, that has its context and never interrupts it. The computer keeps
// the record (`metadata.side`, server-go/internal/sidechat), so a side chat
// started on the desktop is here too, and the other way round.
//
//   - Beside a chat: a branch of it. The copied messages are not shown;
//   - Beside an agent's session: a thread of its own, left out of the chat
//     list (`metadata.sideChat`). Each question carries the session as it
//     stands at that moment; the agent is not asked, told or interrupted;
//   - It reads and answers. It runs commands only with its switch on, and
//     about a session whose files are on another computer it has no tools.
//
// Port of iOS Chat/SideChat.swift.

package me.yetone.alma.chat

import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.networking.Backend
import me.yetone.alma.support.Iso
import me.yetone.alma.support.JsonValue
import java.time.Instant
import kotlin.coroutines.cancellation.CancellationException

/** `metadata.side`: what a side chat is beside, how many of its first
 *  messages are copies, and whether it may run commands. */
data class SideRecord(val parent: String, val base: Int = 0, val run: Boolean = false) {
    val json: JsonValue get() = JsonValue.of("parent" to parent, "base" to base, "run" to run)

    companion object {
        fun from(j: JsonValue?): SideRecord? {
            val parent = j?.get("parent")?.string?.ifEmpty { null } ?: return null
            return SideRecord(parent, maxOf(0, j["base"]?.int ?: 0), j["run"]?.bool ?: false)
        }
    }
}

/**
 * `metadata.sideChat`: the agent session a side chat is about. [agent]: its
 * name (Claude, Codex); [away]: it runs on another computer than the one
 * the side chat is on, whose files are not there.
 */
data class SideAgent(
    val host: String,
    val pane: String,
    val session: String,
    val agent: String = "",
    val cwd: String = "",
    val title: String = "",
    val away: Boolean = false,
) {
    val parent: String get() = "$PREFIX$host:$session"

    val json: JsonValue
        get() = JsonValue.Obj(
            buildMap {
                put("host", JsonValue.Str(host))
                put("pane", JsonValue.Str(pane))
                put("session", JsonValue.Str(session))
                if (agent.isNotEmpty()) put("agent", JsonValue.Str(agent))
                if (cwd.isNotEmpty()) put("cwd", JsonValue.Str(cwd))
                if (title.isNotEmpty()) put("title", JsonValue.Str(title))
                if (away) put("away", JsonValue.Bool(true))
            },
        )

    companion object {
        /** The computer's own name for itself (herdr.LocalHostID). */
        const val LOCAL_HOST = "local"
        const val PREFIX = "agent:"

        fun from(j: JsonValue?): SideAgent? {
            val host = j?.get("host")?.string?.ifEmpty { null } ?: return null
            val session = j["session"]?.string?.ifEmpty { null } ?: return null
            return SideAgent(
                host, j["pane"]?.string ?: "", session, j["agent"]?.string ?: "",
                j["cwd"]?.string ?: "", j["title"]?.string ?: "", j["away"]?.bool ?: false,
            )
        }
    }
}

/** A side chat as its page and its turns know it. */
data class SideChat(val record: SideRecord, val agent: SideAgent? = null) {
    /** Its session's files are on another computer. */
    val away: Boolean get() = agent?.away == true

    /** Whether its turns may run commands: never about a session away. */
    val canRun: Boolean get() = record.run && !away

    /** How many of the messages held are copies: the first `base` of the
     *  chat, less those still on the computer. */
    fun copies(earlier: Int, held: Int): Int = minOf(held, maxOf(0, record.base - earlier))

    /** What its turns may do. [context]: the session, for one about an agent. */
    fun turn(context: String? = null): SideTurn = SideTurn(
        when {
            away -> SideTurn.Limits.NoTools
            record.run -> SideTurn.Limits.Open
            else -> SideTurn.Limits.ReadOnly
        },
        context,
    )

    companion object {
        const val NAME_MAX = 60

        /** The most characters of a side chat brought back to an agent. */
        const val BACK_MAX = 20000

        /** The thread's own, null for any other thread. */
        fun of(metadata: JsonValue?): SideChat? {
            val agent = SideAgent.from(metadata?.get("sideChat"))
            val record = SideRecord.from(metadata?.get("side")) ?: agent?.let { SideRecord(it.parent) } ?: return null
            return SideChat(record, agent)
        }

        /** The first [max] characters, never half of one, with "…" when cut. */
        fun cut(text: String, max: Int): String =
            if (text.codePointCount(0, text.length) <= max) text else text.substring(0, text.offsetByCodePoints(0, max)) + "…"

        private val space = Regex("\\s+")

        /** The first line with words in it, as the side chat's title:
         *  without the marks of a heading, a quote or a list. */
        fun name(question: String): String {
            val line = question.lineSequence()
                .map { l -> l.dropWhile { it in "#>*- \t" }.trim().replace(space, " ") }
                .firstOrNull { it.isNotEmpty() } ?: ""
            return cut(line, NAME_MAX)
        }

        /** `/side` or `/btw` at the head of a message ([names]): the
         *  question behind it, "" for none; null for any other message. */
        fun command(text: String, names: List<String> = listOf("/side", "/btw")): String? {
            val t = text.trim()
            for (name in names) {
                if (!t.startsWith(name)) continue
                val rest = t.substring(name.length)
                if (rest.isEmpty() || rest[0].isWhitespace()) return rest.trim()
            }
            return null
        }

        /** A side chat's words as an agent is given them. */
        fun backed(text: String): String = "From a side chat about this session:\n\n" + cut(text, BACK_MAX)

        /** What the side chat said, as the main chat's model will read it. */
        fun transcript(added: List<ChatMessage>): Said {
            val said = ArrayList<String>()
            var question = ""
            var last: String? = null
            for (m in added) {
                if (m.role != MessageRole.User && m.role != MessageRole.Assistant) continue
                if (m.isOptimistic || m.metadata.isCompactionSummary) continue
                val t = m.plainText.trim()
                if (t.isEmpty()) continue
                val asked = m.role == MessageRole.User
                if (asked && question.isEmpty()) question = t
                said += (if (asked) "User: " else "Assistant: ") + t
                last = m.id
            }
            return Said(said.joinToString("\n\n"), question, last)
        }

        /** What a question carries when its session could not be read: how
         *  it last stood, or that it cannot be seen. */
        fun unread(a: SideAgent, last: String?): String {
            if (!last.isNullOrEmpty()) {
                return "(The session could not be read just now. This is how it stood when it was last read.)\n\n$last"
            }
            val s = StringBuilder("# Side chat about a coding agent's session\nThe user is asking about a session of ")
            s.append(a.agent.ifEmpty { "a coding agent" })
            if (a.title.isNotEmpty()) s.append(", \"").append(a.title).append('"')
            if (a.cwd.isNotEmpty()) s.append(", in the folder ").append(a.cwd)
            s.append(". You are not that agent. The session's record could not be read just now: ")
            s.append("answer from what was said in this chat, and when the question needs the session itself, say plainly that you cannot see it right now.")
            return s.toString()
        }
    }

    /** [question]: the first one asked; [lastId]: the last message's. */
    data class Said(val text: String, val question: String, val lastId: String?)
}

/** What a turn is limited to, and told for itself alone. Any other chat's
 *  turn has neither. */
data class SideTurn(val limits: Limits = Limits.Open, val context: String? = null) {
    enum class Limits { Open, ReadOnly, NoTools }

    fun apply(data: MutableMap<String, JsonValue>) {
        when (limits) {
            Limits.Open -> {}
            Limits.ReadOnly -> {
                data["readOnly"] = JsonValue.Bool(true)
                data["tools"] = JsonValue.wrap(listOf("Read", "Grep", "Glob"))
                data["enabledMCPServerIds"] = JsonValue.Arr(emptyList())
            }
            Limits.NoTools -> {
                data["noTools"] = JsonValue.Bool(true)
                data["tools"] = JsonValue.Arr(emptyList())
                data["enabledMCPServerIds"] = JsonValue.Arr(emptyList())
            }
        }
        if (!context.isNullOrEmpty()) data["ephemeralContext"] = JsonValue.Str(context)
    }
}

/** A side chat in its parent's list (GET /api/side-chats). */
data class SideChatRow(val id: String, val title: String, val side: SideChat, val isGenerating: Boolean, val updatedAt: Instant) {
    companion object {
        fun from(j: JsonValue): SideChatRow? {
            val id = j["id"]?.string?.ifEmpty { null } ?: return null
            val record = SideRecord.from(j) ?: return null
            return SideChatRow(
                id, j["title"]?.string ?: "", SideChat(record, SideAgent.from(j["sideChat"])),
                j["isGenerating"]?.bool ?: false, Iso.parse(j["updatedAt"]?.string) ?: Instant.EPOCH,
            )
        }
    }
}

/** The side chats beside [parent], the latest first; null from a computer
 *  whose Alma keeps no such list. */
suspend fun AlmaApi.sideChats(parent: String): List<SideChatRow>? {
    val r = backend.get("/api/side-chats" + AlmaApi.query("parent" to parent))
    if (r.status == 404) return null
    return check(r).json?.array?.mapNotNull(SideChatRow::from) ?: emptyList()
}

/** Whether this computer's Alma runs side chats. */
suspend fun AlmaApi.keepsSideChats(): Boolean = sideChats("agent:local:") != null

/** A side chat beside thread [id]: a branch of it up to [messageId]. */
suspend fun AlmaApi.branchSideChat(id: String, messageId: String, title: String, run: Boolean): ChatThread {
    val r = check(
        backend.post(
            "/api/threads/$id/branch",
            JsonValue.of("targetMessageId" to messageId, "title" to title, "side" to JsonValue.of("run" to run)),
        ),
    )
    return ChatThread.from(r.json) ?: throw ApiError(r.status, "Bad thread payload")
}

/** A side chat about an agent's session, in that session's project when its
 *  folder is one on this computer. */
suspend fun AlmaApi.createSideChat(a: SideAgent, title: String, model: String?, run: Boolean, workspaceId: String?): ChatThread {
    val body = linkedMapOf("title" to JsonValue.Str(title), "sideChat" to a.json, "side" to JsonValue.of("run" to run))
    model?.let { body["model"] = JsonValue.Str(it) }
    if (workspaceId != null) body["workspaceId"] = JsonValue.Str(workspaceId) else body["noProject"] = JsonValue.Bool(true)
    val r = check(backend.post("/api/threads", JsonValue.Obj(body)))
    return ChatThread.from(r.json) ?: throw ApiError(r.status, "Bad thread payload")
}

suspend fun AlmaApi.saveSide(id: String, record: SideRecord) {
    updateThread(id, JsonValue.of("skipUpdatedAt" to true, "metadata" to JsonValue.of("side" to record.json)))
}

/** Keeps text as a snippet; the reference that names it. */
suspend fun AlmaApi.createSnippet(threadId: String, messageId: String?, text: String, title: String): String {
    val r = check(
        backend.post(
            "/api/refs/snippets",
            JsonValue.of("threadId" to threadId, "messageId" to messageId, "text" to text, "title" to title),
        ),
    )
    return r.json?.get("uri")?.string?.ifEmpty { null } ?: throw ApiError(r.status, "Bad snippet payload")
}

/** Reads an agent's session for a side chat's question. */
object SideContext {
    /** How long a question waits for it. */
    const val WAIT_MS = 8000L

    /** The session in [pane] as a side chat's model reads it; null when the
     *  computer cannot say: a read that failed or took too long, or an Alma
     *  older than the route. [files]: name the record on disk, for a model
     *  that can open it. */
    suspend fun read(backend: Backend, pane: String, files: Boolean): String? = withTimeoutOrNull(WAIT_MS) {
        try {
            val r = backend.get("/api/herdr/chat/context" + AlmaApi.query("pane" to pane, "files" to if (files) "1" else null))
            if (!r.isOK || r.json?.get("error")?.string != null) null else r.json?.get("text")?.string?.trim()?.ifEmpty { null }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Throwable) {
            null
        }
    }
}
