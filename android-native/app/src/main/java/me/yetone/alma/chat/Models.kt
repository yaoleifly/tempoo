// Wire models for threads and messages, the port of Chat/Models.swift.
// Parts are decoded tolerantly from AI SDK v5 UIMessage JSON; unknown part
// types survive as `Other`. Values are immutable; edits go through copy().

package me.yetone.alma.chat

import androidx.compose.runtime.Immutable
import me.yetone.alma.support.Iso
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.saying
import java.time.Instant

@Immutable
data class ThreadGroup(val id: String, val name: String)

@Immutable
data class ChatThread(
    val id: String,
    val title: String,
    val model: String?,
    val reasoningEffort: String?,
    /** The chat's own Fast (priority tier) choice; null: the model's default. */
    val fastMode: Boolean? = null,
    val isGenerating: Boolean,
    val isFavorited: Boolean,
    val workspaceId: String?,
    val sidebarPinSlot: Int?,
    val artifactWorkspaceId: String?,
    val enableArtifacts: Boolean,
    val skillIds: List<String>,
    val activePath: List<String>,
    val createdAt: Instant,
    val updatedAt: Instant,
    /** The row as the server sent it, without the fields that say nothing
     *  ([saying]): every reader takes a missing one the same way. */
    val raw: JsonValue,
) {
    val displayTitle: String get() = displayTitle(title)

    /** A chat Alma started for a background task (a dispatched run, a herdr
     *  follow-up): `metadata.personalRun` on the server. The list keeps
     *  these off the main page, one row away. Read once from [raw]: the
     *  list asks for every chat on each render. */
    val isBackgroundRun: Boolean = raw["metadata"]?.get("personalRun")?.isNull == false

    /** No conversation of the person's, so in no list, search or count: the
     *  hidden thread a bot room's member thinks in (`metadata.botLane`,
     *  "Room lane · …"), a team channel, a side chat about an agent's
     *  session (`metadata.sideChat`), which that session's page lists, or a
     *  routine's run you never wrote in.
     *  `AppModel.threads` never holds one (postmortem/450). */
    val isHidden: Boolean = raw["metadata"]?.get("botLane")?.isNull == false || raw["metadata"]?.get("teamChannel")?.truthy == true ||
        raw["metadata"]?.get("sideChat")?.obj != null ||
        (raw["metadata"]?.get("isCron")?.truthy == true && raw["metadata"]?.get("cronFollowUp")?.truthy != true)

    /** The bot this is (or was) the 1:1 chat of (`metadata.botDm`). */
    val botDmId: String? = raw["metadata"]?.get("botDm")?.get("botId")?.string

    /** The desktop GTD sidebar's status (`metadata.gtdStatus`): inbox, todo,
     *  in_progress, done or archived. Inbox when unset. */
    val gtdStatus: String = raw["metadata"]?.get("gtdStatus")?.string?.ifEmpty { null } ?: "inbox"
    /** Archived on the computer: off Chats and Projects, under Archived. */
    val isArchived: Boolean get() = gtdStatus == "archived"
    /** Thread labels it carries (`metadata.labelIds`). */
    val labelIds: List<String> = raw["metadata"]?.get("labelIds")?.array?.mapNotNull { it.string } ?: emptyList()
    /** Pinned among the favorites (the GTD sidebar's top), and its order there. */
    val isFavoritePinned: Boolean = raw["isFavoritePinned"]?.bool ?: false
    val favoritePinnedOrder: Double = raw["favoritePinnedOrder"]?.double ?: 0.0
    /** Renamed by the person, not named by Alma (`metadata.titleByUser`). */
    val titleByUser: Boolean = raw["metadata"]?.get("titleByUser")?.bool ?: false
    /** Last read on any device (`metadata.readAt`): a reply that ended
     *  before it is not new here either. */
    val readAt: java.time.Instant? = raw["metadata"]?.get("readAt")?.double?.let { java.time.Instant.ofEpochMilli(it.toLong()) }
    /** Sidebar thread group (`metadata.threadGroup = {id, name}`). */
    val threadGroup: ThreadGroup? = raw["metadata"]?.get("threadGroup")?.obj?.let { g ->
        val gid = g["id"]?.string?.trim().orEmpty()
        val gname = g["name"]?.string?.trim().orEmpty()
        if (gid.isNotEmpty() && gname.isNotEmpty()) ThreadGroup(gid, gname) else null
    }
    /** Persisted parent Lead thread (`metadata.leadParentId`), used to nest
     *  Lead child threads under their main conversation and cascade done/archived. */
    val leadParentId: String? = raw["metadata"]?.get("leadParentId")?.string?.trim()?.takeIf { it.isNotEmpty() && it != id }

    /** The conversation a routine's run belongs to (`metadata.cronFor`). */
    val cronFor: String? = raw["metadata"]?.takeIf { it["isCron"]?.truthy == true }?.get("cronFor")?.string?.takeIf { it.isNotEmpty() && it != id }

    /** The chat this one sits under in the list: its Lead, or the conversation
     *  of a routine's run you wrote in (`metadata.cronFollowUp`, X: @bxgz233). */
    val nestParentId: String? = leadParentId ?: cronFor?.takeIf { raw["metadata"]?.get("cronFollowUp")?.truthy == true }

    fun apply(json: JsonValue): ChatThread = from(json) ?: this

    /** With `metadata[key]` set, as the computer will send it. */
    fun withMetadata(key: String, value: JsonValue): ChatThread {
        val top = raw.obj ?: emptyMap()
        return copy(raw = JsonValue.Obj(top + ("metadata" to JsonValue.Obj((top["metadata"]?.obj ?: emptyMap()) + (key to value)))))
    }

    companion object {
        /** The server only auto-names threads whose title is exactly this sentinel. */
        const val UNTITLED = "New Chat"

        /** The row's switches that are off when they are missing. Not
         *  `fastMode`: its false is the person's choice, its null is none. */
        val FLAGS = setOf("isGenerating", "isFavorited", "isFavoritePinned", "isIncognito", "enableArtifacts")

        fun displayTitle(title: String): String {
            val t = title.trim()
            return if (t.isEmpty() || t == UNTITLED) "New chat" else t
        }

        fun from(json: JsonValue?): ChatThread? {
            val id = json?.get("id")?.string ?: return null
            val created = Iso.parse(json["createdAt"]?.string) ?: Instant.now()
            return ChatThread(
                id = id,
                title = json["title"]?.string ?: "",
                model = json["model"]?.string,
                reasoningEffort = json["reasoningEffort"]?.string,
                fastMode = json["fastMode"]?.bool,
                isGenerating = json["isGenerating"]?.bool ?: false,
                isFavorited = json["isFavorited"]?.bool ?: false,
                workspaceId = json["workspaceId"]?.string,
                sidebarPinSlot = json["sidebarPinSlot"]?.int,
                artifactWorkspaceId = json["artifactWorkspaceId"]?.string,
                enableArtifacts = json["enableArtifacts"]?.bool ?: false,
                skillIds = json["skillIds"]?.array?.mapNotNull { it.string } ?: emptyList(),
                activePath = json["metadata"]?.get("activePath")?.array?.mapNotNull { it.string } ?: emptyList(),
                createdAt = created,
                updatedAt = Iso.parse(json["updatedAt"]?.string) ?: created,
                raw = (json as JsonValue.Obj).saying(FLAGS),
            )
        }
    }
}

/**
 * The chat list as the server sent it, in its order, with the ETag it had:
 * what the next fetch asks with, and what a difference applies to
 * (server-go/internal/threadshttp/listdelta.go). The list on screen is
 * edited as events come in and can't stand in for it. [change]: the
 * difference it was made with from the list before it, when that was small,
 * for the disk copy to add ([ThreadCache.save]).
 */
class ThreadListing(val etag: String?, val threads: List<ChatThread>, val change: JsonValue? = null) {
    /**
     * This list with the server's difference applied: its rows at `gone`
     * dropped, each of `rows` put at its index. Null when [delta] is not a
     * difference from this list. Rows nobody touched stay the same objects.
     */
    fun with(delta: JsonValue, etag: String?): ThreadListing? {
        val count = delta["count"]?.int ?: return null
        if (delta["base"]?.string != this.etag || count < 0) return null
        val gone = delta["gone"]?.array.orEmpty()
        val rows = delta["rows"]?.array.orEmpty()
        val out = ArrayList<ChatThread>(count)
        var g = 0
        var r = 0
        fun put(): Boolean {
            while (r < rows.size && rows[r][0]?.int == out.size) out.add(ChatThread.from(rows[r++][1]) ?: return false)
            return true
        }
        for (i in threads.indices) {
            if (!put()) return null
            if (g < gone.size && gone[g].int == i) g++ else out.add(threads[i])
        }
        if (!put() || g != gone.size || r != rows.size || out.size != count) return null
        return ThreadListing(etag, out, delta.takeIf { rows.size <= SMALL_CHANGE })
    }

    companion object {
        /** Rows of the largest difference worth keeping as [change]. */
        private const val SMALL_CHANGE = 32

        /** With no ETag when a row is not a chat: a difference counts rows. */
        fun from(json: JsonValue?, etag: String?): ThreadListing {
            val rows = json?.array
            val threads = rows.orEmpty().mapNotNull { ChatThread.from(it) }
            return ThreadListing(etag.takeIf { threads.size == rows?.size }, threads)
        }
    }
}

/** A thread label from GET /api/thread-labels (the GTD sidebar's Labels). */
@Immutable
data class ThreadLabel(val id: String, val name: String, val color: String, val sortOrder: Int) {
    companion object {
        fun from(json: JsonValue?): ThreadLabel? {
            val id = json?.get("id")?.string ?: return null
            return ThreadLabel(id, json["name"]?.string ?: "", json["color"]?.string ?: "", json["sortOrder"]?.int ?: 0)
        }
    }
}

/** A workspace row from GET /api/workspaces. */
@Immutable
data class Workspace(
    val id: String,
    val name: String,
    val path: String,
    val isTemporary: Boolean,
    val isSession: Boolean,
    val isWorktree: Boolean,
    val parentWorkspaceId: String?,
    val threadCount: Int,
    /** The more folders the project spans besides [path], as the server
     *  keeps them: a JSON-encoded array (electron/projectFolders.ts). */
    val additionalPaths: String? = null,
) {
    /** The project's more folders, besides its own (desktop Folders()). */
    val folders: List<String> get() = parseFolders(additionalPaths)

    /** Mirrors src/lib/workspaceDisplay.ts. */
    val displayName: String
        get() {
            if (isSession || name.contains('/') || name.contains('\\')) {
                val base = (path.ifEmpty { name }).split('/', '\\').lastOrNull { it.isNotEmpty() } ?: name
                return base.ifEmpty { name }
            }
            return name
        }

    companion object {
        fun from(json: JsonValue?): Workspace? {
            val id = json?.get("id")?.string ?: return null
            return Workspace(
                id = id,
                name = json["name"]?.string ?: "",
                path = json["path"]?.string ?: "",
                isTemporary = json["isTemporary"]?.bool ?: false,
                isSession = json["isSession"]?.bool ?: false,
                isWorktree = json["isWorktree"]?.bool ?: false,
                parentWorkspaceId = json["parentWorkspaceId"]?.string,
                threadCount = json["threadCount"]?.int ?: 0,
                additionalPaths = json["additionalPaths"]?.string,
            )
        }

        /** A JSON array of folders as a list: strings only, no blanks or repeats. */
        fun parseFolders(raw: String?): List<String> {
            if (raw.isNullOrBlank()) return emptyList()
            val arr = JsonValue.parse(raw)?.array ?: return emptyList()
            return arr.mapNotNull { it.string?.takeIf { s -> s.isNotEmpty() } }.distinct()
        }
    }
}

enum class MessageRole(val raw: String) {
    User("user"), Assistant("assistant"), System("system");

    companion object {
        fun of(s: String?) = entries.firstOrNull { it.raw == s } ?: Assistant
    }
}

@Immutable
data class StreamingOutput(val stdout: String = "", val stderr: String = "")

@Immutable
sealed class PartKind {
    data object Text : PartKind()
    data object Reasoning : PartKind()
    data object File : PartKind()
    data object StepStart : PartKind()
    data object Tool : PartKind()
    data class Other(val type: String) : PartKind()
}

/** One UIMessage part. */
@Immutable
data class Part(
    val index: Int = 0,
    val kind: PartKind,
    val text: String = "",
    val state: String? = null,
    val mediaType: String? = null,
    val url: String? = null,
    val filename: String? = null,
    val toolName: String? = null,
    val toolCallId: String? = null,
    val input: JsonValue = JsonValue.Null,
    val output: JsonValue = JsonValue.Null,
    val errorText: String? = null,
    val streamingOutput: StreamingOutput? = null,
    /** Server-stamped thinking time for a reasoning part, in seconds. */
    val reasoningDuration: Double? = null,
    val raw: JsonValue = JsonValue.Null,
    /** Set by the row that renders the part; parts don't carry their thread. */
    val threadIdHint: String? = null,
) {
    val id: String get() = toolCallId ?: "$index"
    val isTool: Boolean get() = kind == PartKind.Tool
    val isCompletion: Boolean get() = isTool && toolName == "AttemptCompletion"
    val completionResult: String?
        get() {
            if (!isCompletion) return null
            val r = input["result"]?.string ?: output["result"]?.string
            return if (r.isNullOrEmpty()) null else r
        }
    val isDone: Boolean get() = state == "done" || state == null

    fun withThread(id: String) = copy(threadIdHint = id)

    companion object {
        /**
         * An ACP agent's title for a shell call is the whole script, up to
         * 100 KB of it, and a name is read at every step of a scroll (#814).
         * One line is all that ever shows; `input` and `raw` keep the script.
         */
        const val NAME_MAX = 1000

        fun cutName(s: String): String {
            if (s.length <= NAME_MAX) return s
            val n = if (s[NAME_MAX - 1].isHighSurrogate()) NAME_MAX - 1 else NAME_MAX
            return s.substring(0, n) + "…"
        }

        fun from(json: JsonValue, index: Int = 0): Part {
            val type = json["type"]?.string ?: ""
            var toolName: String? = null
            val kind = when {
                type == "text" -> PartKind.Text
                type == "reasoning" -> PartKind.Reasoning
                type == "file" -> PartKind.File
                type == "step-start" -> PartKind.StepStart
                type == "dynamic-tool" -> { toolName = cutName(json["toolName"]?.string ?: "tool"); PartKind.Tool }
                type.startsWith("tool-") -> { toolName = cutName(type.removePrefix("tool-")); PartKind.Tool }
                else -> PartKind.Other(type)
            }
            val so = json["streamingOutput"]
            return Part(
                index = index,
                kind = kind,
                text = json["text"]?.string ?: "",
                state = json["state"]?.string,
                mediaType = json["mediaType"]?.string,
                url = json["url"]?.string,
                filename = json["filename"]?.string,
                toolName = toolName,
                toolCallId = json["toolCallId"]?.string,
                input = json["input"] ?: json["rawInput"] ?: JsonValue.Null,
                // The model-only "[alma compacted …]" markers never reach the screen.
                output = ToolOutputMarkers.strip(json["output"] ?: JsonValue.Null),
                errorText = json["errorText"]?.string,
                streamingOutput = so?.let { StreamingOutput(it["stdout"]?.string ?: "", it["stderr"]?.string ?: "") },
                reasoningDuration = json["reasoningDurationMs"]?.double?.let { it / 1000 },
                raw = json,
            )
        }
    }
}

@Immutable
data class MessageMetadata(val raw: JsonValue = JsonValue.Obj(emptyMap())) {
    val slotId: String? get() = raw["slotId"]?.string
    val depth: Int? get() = raw["depth"]?.int
    val versionIndex: Int? get() = raw["versionIndex"]?.int
    val versionCount: Int? get() = raw["versionCount"]?.int
    val optimisticId: String? get() = raw["optimisticId"]?.string
    val turnEndReason: String? get() = raw["turnEndReason"]?.string
    val reasoningDuration: Double? get() = raw["reasoningDuration"]?.double
    val isCompactionIndicator: Boolean get() = raw["isCompactionIndicator"]?.bool ?: false
    val isCompactionSummary: Boolean get() = raw["isCompactionSummary"]?.bool ?: false
    val compactedMessageCount: Int? get() = raw["compactedMessageCount"]?.int
    val originalTokens: Int? get() = raw["originalTokens"]?.int
    val compactedTokens: Int? get() = raw["compactedTokens"]?.int
    val compactionSummary: String? get() = raw["compactionSummary"]?.string
    val replyTo: ReplyTo? get() = ReplyTo.from(raw["replyTo"])
    /** The skills picked with `/` in the desktop composer
     *  (`metadata.slashSelectedSkills`): their `<name>` tokens in the text
     *  show as skill chips, as desktop's segmentUserText does. */
    val slashSelectedSkills: Set<String>
        get() = raw["slashSelectedSkills"]?.array?.mapNotNull { it["name"]?.string?.ifEmpty { null } }?.toSet() ?: emptySet()
    /** Emoji the user put on this message, in the order first added. */
    val reactions: List<MessageReaction> get() = MessageReaction.list(raw["reactions"])

    fun merge(json: JsonValue) = MessageMetadata(raw.merging(json))

    companion object {
        fun of(json: JsonValue?) = MessageMetadata(json ?: JsonValue.Obj(emptyMap()))
    }
}

/**
 * The message a user message answers (Telegram-style reply), as the Mac
 * stores it in `metadata.replyTo` (shared/lib/messageReply.ts). The excerpt is
 * a snapshot: the original may since have been compacted away.
 */
@Immutable
data class ReplyTo(val messageId: String, val threadId: String, val role: MessageRole, val excerpt: String) {
    val json: JsonValue
        get() = JsonValue.of("messageId" to messageId, "threadId" to threadId, "role" to if (role == MessageRole.User) "user" else "assistant", "excerpt" to excerpt)

    companion object {
        /** Characters of the original kept (the Mac trims to the same length). */
        const val EXCERPT_MAX = 280

        fun from(j: JsonValue?): ReplyTo? {
            val id = j?.get("messageId")?.string?.takeIf { it.isNotEmpty() } ?: return null
            return ReplyTo(id, j["threadId"]?.string ?: "", if (j["role"]?.string == "user") MessageRole.User else MessageRole.Assistant, j["excerpt"]?.string ?: "")
        }

        private val whitespaceRe = Regex("\\s+")

        /** Replying to `message`, whose visible text is `text`; null for a
         *  bubble the Mac has not stored yet (its id is about to change). */
        fun replyingTo(message: ChatMessage, text: String): ReplyTo? {
            if (message.isOptimistic || message.role == MessageRole.System) return null
            return ReplyTo(message.id, message.threadId, message.role, excerpt(text))
        }

        /** [text] on one line, cut to what a reply keeps. */
        fun excerpt(text: String): String {
            val oneLine = text.split(whitespaceRe).filter { it.isNotEmpty() }.joinToString(" ")
            return if (oneLine.length > EXCERPT_MAX) oneLine.take(EXCERPT_MAX - 1) + "…" else oneLine
        }
    }
}

/**
 * One emoji the user put on a message: `metadata.reactions` on the Mac
 * (shared/lib/messageReactions.ts holds the rules both sides follow).
 */
@Immutable
data class MessageReaction(val emoji: String, val reactedAt: String) {
    val json: JsonValue get() = JsonValue.of("emoji" to emoji, "reactedAt" to reactedAt)

    companion object {
        /** The quick row in the long-press menu, same as the desktop's. */
        val quick = listOf("👍", "❤️", "😂", "🎉", "🔥", "👀")
        /** Distinct emoji the Mac accepts on one message. */
        const val MAX_PER_MESSAGE = 12

        fun list(raw: JsonValue?): List<MessageReaction> {
            val seen = HashSet<String>()
            return raw?.array.orEmpty().mapNotNull { j ->
                val e = j["emoji"]?.string?.takeIf { it.isNotEmpty() } ?: return@mapNotNull null
                MessageReaction(e, j["reactedAt"]?.string ?: "")
            }.filter { seen.add(it.emoji) }
        }
    }
}

@Immutable
data class FileAttachment(val mediaType: String, val dataURL: String, val filename: String)

@Immutable
data class ChatMessage(
    val id: String,
    val threadId: String,
    val role: MessageRole,
    val parts: List<Part>,
    val metadata: MessageMetadata,
    val createdAt: Instant,
) {
    val isOptimistic: Boolean get() = id.startsWith("optimistic-")

    /** Concatenated visible text (for copy / share / previews). Built once per
     *  message value: the chat reads it for every sent message on each
     *  streamed flush (the turn rail's marks). */
    val plainText: String by lazy(LazyThreadSafetyMode.PUBLICATION) {
        val texts = parts.mapNotNull { if (it.kind == PartKind.Text) it.text else it.completionResult }
        // The Christmas marker is the stocking, never words.
        (if (role == MessageRole.Assistant) texts.map { Christmas.words(it) } else texts).joinToString("\n\n")
    }

    val slotId: String get() = metadata.slotId ?: id

    /** A notice the Mac posted that says only "(no output)" in some wording
     *  (older Macs posted "（无输出）" when a background run had nothing to
     *  say): shown as nothing. Mirrors `isNoOutputNotice` in
     *  shared/lib/noOutputReply.ts. Worked out once per message. */
    val isNoOutputNotice: Boolean by lazy(LazyThreadSafetyMode.PUBLICATION) {
        role == MessageRole.Assistant && metadata.raw["personal"] != null &&
            parts.isNotEmpty() && parts.all { it.kind == PartKind.Text } &&
            isNoOutputSentinel(parts.joinToString("\n") { it.text })
    }

    /** A reply that says nothing but the no-output sentinel, finished: a
     *  posted notice, or a turn the model answered with only "（无输出）" (it
     *  does, after a system note such as a background task finishing). A
     *  tool call, a file, an image or handed-over files make it a real reply.
     *  Mirrors `isSilentReply` in shared/lib/noOutputReply.ts. */
    val isSilentReply: Boolean by lazy(LazyThreadSafetyMode.PUBLICATION) { isSilentReply(streaming = false) }

    /** [streaming]: still being written. Then it is held back while its words
     *  may still become the sentinel, so it never shows and then vanishes. */
    fun isSilentReply(streaming: Boolean): Boolean {
        if (role != MessageRole.Assistant || parts.isEmpty()) return false
        if (isNoOutputNotice) return true
        if (!parts.all { it.kind == PartKind.Text || it.kind == PartKind.StepStart || it.kind == PartKind.Reasoning }) return false
        if (metadata.raw["endResources"]?.array.orEmpty().isNotEmpty()) return false
        // Asked at every step of a reply being written: one whose first words
        // are already something else is told by them, not by all of it.
        if (streaming) {
            val first = parts.firstOrNull { it.kind == PartKind.Text && it.text.isNotBlank() } ?: return false
            if (!mayBeginNoOutputSentinel(first.text)) return false
        }
        val text = parts.filter { it.kind == PartKind.Text }.joinToString("\n") { it.text }.trim()
        if (text.isEmpty()) return false
        return if (streaming) couldBecomeNoOutputSentinel(text) else isWholeNoOutputSentinel(text)
    }

    /** A reply the Mac marked as restating the one before it
     *  (metadata.personalDuplicateOf). Mirrors `isHiddenDuplicateReply` in
     *  shared/lib/duplicateReply.ts. */
    val isHiddenRepeat: Boolean
        get() = role == MessageRole.Assistant && !metadata.raw["personalDuplicateOf"]?.string.isNullOrEmpty()

    /** The files and pages a reply hands over (`metadata.endResources`:
     *  `alma send file` from a chat, a turn's deliverables), shown as cards
     *  under it, as on the desktop (ChatMessageEndResources.tsx). */
    val endResources: List<EndResource> by lazy(LazyThreadSafetyMode.PUBLICATION) {
        if (role != MessageRole.Assistant) return@lazy emptyList()
        val seen = HashSet<String>()
        metadata.raw["endResources"]?.array.orEmpty().mapNotNull(EndResource::from).filter { seen.add(it.target) }
    }

    /** Draws nothing in the personal conversation, so takes no time stamp
     *  and doesn't move the clock the next stamp is read from: the Mac's
     *  reminders to her, and a reply with no words, steps or files in it. */
    val isBlankInPersonalChat: Boolean
        get() = when (role) {
            MessageRole.System -> true
            MessageRole.User -> metadata.raw["personalNudge"]?.bool == true
            MessageRole.Assistant ->
                parts.all { it.kind == PartKind.StepStart || (it.kind == PartKind.Text && it.text.isBlank()) } &&
                    endResources.isEmpty() && metadata.voice == null && metadata.raw["personal"] == null && metadata.reactions.isEmpty()
        }

    fun reindexParts() = copy(parts = parts.mapIndexed { i, p -> p.copy(index = i) })

    companion object {
        private const val NO_OUTPUT_WORDS = "(?:no output|nothing to report|无输出|無輸出|没有输出|沒有輸出|无内容|出力なし)"
        private val noOutputBare = Regex("""^[\s"'`*_“”「」『』]*""" + NO_OUTPUT_WORDS + """[\s"'`*_“”「」『』。.]*$""", RegexOption.IGNORE_CASE)
        // Ending in the bracketed sentinel is the model's verdict of silence, even after narration.
        private val noOutputTail = Regex("""[(（]\s*""" + NO_OUTPUT_WORDS + """\s*[)）][\s"'`*_“”「」『』。.]*$""", RegexOption.IGNORE_CASE)
        // Nothing but the bracket, with a stray token the model let slip inside it ("(no output京)").
        private val noOutputStray = Regex("""^[\s"'`*_“”「」『』]*[(（]\s*""" + NO_OUTPUT_WORDS + """[^()（）\n]{0,16}[)）][\s"'`*_“”「」『』。.]*$""", RegexOption.IGNORE_CASE)

        fun isNoOutputSentinel(raw: String): Boolean {
            val t = raw.trim()
            if (t.isEmpty()) return false
            return isWholeNoOutputSentinel(t) || noOutputTail.containsMatchIn(t)
        }

        /** The sentinel and nothing else, no narration before it. */
        fun isWholeNoOutputSentinel(raw: String): Boolean {
            val t = raw.trim()
            if (t.isEmpty()) return false
            return noOutputBare.containsMatchIn(t) || noOutputStray.containsMatchIn(t)
        }

        private val noOutputWordList = listOf("no output", "nothing to report", "无输出", "無輸出", "没有输出", "沒有輸出", "无内容", "出力なし")
        private val noOutputLead = Regex("""^[\s"'`*_“”「」『』]*""")
        private val noOutputTrail = Regex("""^[\s"'`*_“”「」『』。.]*$""")
        private val noOutputStrayRest = Regex("""^[^()（）\n]{0,16}(?:[)）][\s"'`*_“”「」『』。.]*)?$""")

        private const val NO_OUTPUT_LEAD = "\"'`*_“”「」『』"

        /** A quick no: [raw]'s first word is no beginning of the sentinel's.
         *  A yes is only a maybe ([couldBecomeNoOutputSentinel] says). */
        internal fun mayBeginNoOutputSentinel(raw: String): Boolean {
            var i = 0
            while (i < raw.length && (raw[i].isWhitespace() || raw[i] in NO_OUTPUT_LEAD)) i++
            if (i < raw.length && (raw[i] == '(' || raw[i] == '（')) {
                i++
                while (i < raw.length && raw[i].isWhitespace()) i++
            }
            return noOutputWordList.any { raw.regionMatches(i, it, 0, minOf(it.length, raw.length - i), ignoreCase = true) }
        }

        /** Words streamed so far that may still end up as the whole sentinel ("（", "(no out"). */
        fun couldBecomeNoOutputSentinel(raw: String): Boolean {
            if (raw.isBlank()) return false
            var t = raw.replaceFirst(noOutputLead, "")
            val bracketed = t.startsWith("(") || t.startsWith("（")
            if (bracketed) t = t.substring(1).trimStart()
            val lower = t.lowercase()
            if (lower.isEmpty()) return true
            for (w in noOutputWordList) {
                if (w.startsWith(lower)) return true
                if (!lower.startsWith(w)) continue
                val rest = lower.substring(w.length)
                if ((if (bracketed) noOutputStrayRest else noOutputTrail).matches(rest)) return true
            }
            return false
        }

        fun from(json: JsonValue?): ChatMessage? {
            val id = json?.get("id")?.string ?: return null
            val m = json["message"] ?: JsonValue.Obj(emptyMap())
            return ChatMessage(
                id = id,
                threadId = json["threadId"]?.string ?: "",
                role = MessageRole.of(m["role"]?.string ?: "assistant"),
                parts = (m["parts"]?.array ?: emptyList()).mapIndexed { i, p -> Part.from(p, i) },
                metadata = MessageMetadata.of(json["metadata"]),
                createdAt = Iso.parse(json["createdAt"]?.string) ?: Iso.parse(json["timestamp"]?.string) ?: Instant.now(),
            )
        }

        fun optimistic(optimisticId: String, threadId: String, text: String, files: List<FileAttachment>, replyTo: ReplyTo? = null, voice: VoiceNote? = null): ChatMessage {
            val ps = mutableListOf<Part>()
            for (f in files) {
                ps.add(Part.from(JsonValue.of("type" to "file", "mediaType" to f.mediaType, "url" to f.dataURL, "filename" to f.filename), ps.size))
            }
            ps.add(Part.from(JsonValue.of("type" to "text", "text" to text), ps.size))
            val fields = linkedMapOf<String, JsonValue>()
            replyTo?.let { fields["replyTo"] = it.json }
            voice?.let { fields["voice"] = it.json }
            val meta = MessageMetadata(JsonValue.Obj(fields))
            return ChatMessage(optimisticId, threadId, MessageRole.User, ps, meta, Instant.now())
        }
    }
}

@Immutable
data class ModelInfo(
    val providerId: String,
    val providerName: String,
    val modelId: String,
    val name: String,
    val reasoning: Boolean,
    val vision: Boolean,
    val reasoningLevels: List<String>,
    /** It has a Fast mode: a priority service tier, or an ACP agent's own
     *  Fast switch (the desktop composer's cmpSupportsFast). */
    val fast: Boolean = false,
    /** Codex offers Ultrafast above Fast (Discord: jimmy). */
    val ultrafast: Boolean = false,
    /** Fast is on when the chat never chose (defaultServiceTier priority). */
    val fastByDefault: Boolean = false,
    /** An ACP agent: it answers chats, but can't be a background model. */
    val agent: Boolean = false,
) {
    val id: String get() = "$providerId:$modelId"

    companion object {
        fun from(json: JsonValue?): ModelInfo? {
            val p = json?.get("providerId")?.string ?: return null
            val m = json["id"]?.string ?: return null
            val caps = json["capabilities"]
            return ModelInfo(
                providerId = p,
                providerName = json["providerName"]?.string ?: p,
                modelId = m,
                name = modelDisplayName(json["name"]?.string, m),
                reasoning = caps?.get("reasoning")?.bool ?: false,
                vision = caps?.get("vision")?.bool ?: false,
                reasoningLevels = caps?.get("reasoningLevels")?.array?.mapNotNull { it.string } ?: emptyList(),
                fast = caps?.get("serviceTiers")?.array?.any { it.string == "priority" } == true ||
                    (json["providerType"]?.string == "acp" && caps?.get("acpFastMode")?.bool == true),
                ultrafast = json["providerType"]?.string == "acp" && caps?.get("acpFastMode")?.bool == true && caps?.get("acpUltrafast")?.bool == true,
                fastByDefault = caps?.get("defaultServiceTier")?.string == "priority",
                agent = json["providerType"]?.string == "acp",
            )
        }
    }
}

/** The name a picker shows for a model: [name] as the server lists it, or
 *  the model [id] in place of a blank one or of a name that is only the
 *  " · <source>" half — a Magpie routing group with no name of its own
 *  reached Alma as " · routing group", three groups as three identical rows
 *  (X: @Orz_C). A group shows its own id ("fast" of group/fast) before
 *  "· routing group". Mirrors electron/model-display-name.ts. */
fun modelDisplayName(name: String?, id: String): String {
    val n = name?.trim().orEmpty()
    if (n.isEmpty()) return shortModelName(id)
    if (!n.startsWith("·")) return shortModelName(n)
    val source = n.substring(1).trim()
    if (source.isEmpty()) return shortModelName(id)
    val slash = id.lastIndexOf('/')
    val base = if (source.equals("routing group", ignoreCase = true) && slash >= 0 && slash < id.length - 1) id.substring(slash + 1) else shortModelName(id)
    return "$base · $source"
}

/** A name without its resource path: Fireworks lists its models as
 *  "accounts/fireworks/models/<name>" and its routers as
 *  "accounts/fireworks/routers/<name>", so a narrow row was cut before the
 *  part that tells two models apart (Discord: jjb). A router says that it is
 *  one, as a model may have the same name; another account's model keeps the
 *  account. Any other name is returned as it is. */
fun shortModelName(name: String): String {
    if (!name.startsWith("accounts/")) return name
    val parts = name.split("/", limit = 4)
    if (parts.size != 4 || parts[1].isEmpty() || parts[3].isEmpty()) return name
    if (parts[2] != "models" && parts[2] != "routers") return name
    val model = if (parts[1] == "fireworks") parts[3] else "${parts[1]}/${parts[3]}"
    return if (parts[2] == "routers") "$model · router" else model
}

fun MessageMetadata.withSlot(slot: String?): MessageMetadata =
    if (slot == null) this else MessageMetadata(raw.merging(JsonValue.of("slotId" to slot)))
