// What the phone last saw of a computer's chats, kept on disk so a cold
// start (or a computer out of reach) shows the list and the open
// conversation at once instead of a spinner while the link comes up and
// the latest page crosses the relay. Only a stand-in: the first answer from
// the computer replaces it, through the same ledger reconcile a live page
// uses, so nothing cached can outlive what the computer says.
// Port of Chat/ThreadCache.swift.

package me.yetone.alma.chat

import me.yetone.alma.support.Iso
import me.yetone.alma.markdown.MarkdownAhead
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Platform
import me.yetone.alma.support.saying
import java.io.File
import java.util.concurrent.Executors

class ThreadCache(val dir: File) {
    /** [threads] to show, none of them generating; [listing]: the same as
     *  the computer sent it, when the copy knows its ETag. */
    data class Listing(val threads: List<ChatThread>, val workspaces: List<Workspace>, val listing: ThreadListing?)

    fun list(): Listing? {
        val j = read(LIST_FILE) ?: return null
        val threads = j["threads"]?.array.orEmpty().mapNotNull { ChatThread.from(it) }
        if (threads.isEmpty()) return null
        val workspaces = j["workspaces"]?.array.orEmpty().mapNotNull { Workspace.from(it) }
        val tag = j["etag"]?.string ?: return Listing(threads, workspaces, null)
        val generating = j["generating"]?.array.orEmpty().mapNotNullTo(HashSet()) { it.string }
        var listing = ThreadListing(tag, if (generating.isEmpty()) threads else threads.map { if (it.id in generating) it.copy(isGenerating = true) else it })
        // The changes since, in order. One cut short by a crash, or left
        // from another list, ends it: what came before still stands.
        val path = File(dir, LIST_FILE).path
        val changes = runCatching { File(dir, CHANGES_FILE).takeIf { it.exists() }?.readText() }.getOrNull().orEmpty()
        var read = 0
        while (read < changes.length) {
            val end = changes.indexOf('\n', read)
            if (end < 0) break
            val c = JsonValue.parse(changes.substring(read, end)) ?: break
            listing = c["change"]?.let { listing.with(it, c["etag"]?.string) } ?: break
            read = end + 1
        }
        val etag = listing.etag
        if (read == changes.length && etag != null) {
            val last = LastList(path, etag, workspaces, changes.length)
            io.execute { if (lastList?.path != path) lastList = last }
        }
        return Listing(listing.threads.map { if (it.isGenerating) it.copy(isGenerating = false) else it }, workspaces, listing)
    }

    /** Keeps [listing] as the computer sent it: with its ETag, the next cold
     *  start asks for what changed since instead of all of it. */
    fun save(listing: ThreadListing, workspaces: List<Workspace>) {
        val workspacesSnap = workspaces.toList()
        val key = File(dir, LIST_FILE).path
        io.execute {
            // Every return to the app comes here, most with the list that is
            // already on disk or a chat or two away from it: writing it all
            // again was most of what the app did then.
            val last = lastList?.takeIf { it.path == key && it.workspaces == workspacesSnap && File(key).exists() }
            if (last != null && last.etag == listing.etag) return@execute
            lastList = null
            val size = last?.let { addChange(it, listing) } ?: if (writeList(listing, workspacesSnap)) 0 else return@execute
            listing.etag?.let { lastList = LastList(key, it, workspacesSnap, size) }
        }
    }

    /** The changes' size with [listing]'s added; null when it isn't one
     *  change away from [last], or it is time for the whole list again. */
    private fun addChange(last: LastList, listing: ThreadListing): Int? {
        val change = listing.change ?: return null
        if (listing.etag == null || change["base"]?.string != last.etag) return null
        val line = JsonValue.of("etag" to listing.etag, "change" to change).text + "\n"
        val size = last.changes + line.length
        if (size > CHANGES_LIMIT) return null
        return runCatching { java.io.FileOutputStream(File(dir, CHANGES_FILE), true).use { it.write(line.toByteArray()) }; size }.getOrNull()
    }

    private fun writeList(listing: ThreadListing, workspaces: List<Workspace>): Boolean {
        // First, so none is ever read on top of a list it isn't from.
        File(dir, CHANGES_FILE).delete()
        // The list's rows go without their active paths: a long chat's is
        // thousands of ids, and the list is read on the main thread at
        // launch. The open conversation's own copy keeps its path.
        return writeNow(LIST_FILE, JsonValue.of(
            "threads" to JsonValue.Arr(listing.threads.map { (it.cacheJSON(keepPath = false) as JsonValue.Obj).saying(ChatThread.FLAGS) }),
            "workspaces" to JsonValue.Arr(workspaces.map { it.cacheJSON }),
            "etag" to listing.etag,
            "generating" to listing.threads.filter { it.isGenerating }.map { it.id },
        )) != null
    }

    private class LastList(val path: String, val etag: String, val workspaces: List<Workspace>, val changes: Int)

    data class Conversation(val thread: ChatThread, val messages: List<ChatMessage>)

    /** Reads the copy from disk (or memory): call it off the main thread,
     *  or use [cached]. */
    fun conversation(threadId: String): Conversation? {
        val file = File(dir, threadFile(threadId))
        Memory.get(file)?.let { return it }
        val bytes = runCatching { if (file.exists()) file.readBytes() else null }.getOrNull() ?: return null
        val c = runCatching { JsonValue.parse(bytes)?.let { decode(it) } }.getOrNull() ?: return null
        Memory.put(file, c, bytes.size.toLong())
        return c
    }

    /** The copy if it is already in memory: never touches the disk, so a
     *  page opening on the main thread can ask. Reading and decoding a
     *  conversation's file took 3–45 ms (a few hundred KB to a few MB of
     *  tool output), all inside the frame of the tap that opened it
     *  (postmortem/378). */
    fun cached(threadId: String): Conversation? = Memory.get(File(dir, threadFile(threadId)))

    /** [cached], else the copy read on the cache's own thread, in order
     *  with its writes: a read racing a save cannot put the older copy
     *  back in memory after the newer one. */
    suspend fun load(threadId: String): Conversation? {
        cached(threadId)?.let { return it }
        val d = kotlinx.coroutines.CompletableDeferred<Conversation?>()
        io.execute {
            val c = runCatching { conversation(threadId) }.getOrNull()
            // Its last replies are parsed here too, not in the frame that shows them.
            if (c != null) runCatching { MarkdownAhead.conversation(c.messages) }
            d.complete(c)
        }
        return d.await()
    }

    /** A finger rests on this conversation's row: the copy is read and its
     *  last replies parsed before the tap lands (MarkdownAhead). */
    fun ready(threadId: String) {
        io.execute { runCatching { conversation(threadId)?.let { MarkdownAhead.conversation(it.messages) } } }
    }

    /** Reads these conversations into memory in the background, so
     *  opening one finds it in [cached]. Queued behind pending writes, so
     *  what it reads is what was last saved. */
    fun prewarm(threadIds: List<String>) {
        for (id in threadIds) {
            if (Memory.get(File(dir, threadFile(id))) != null) continue
            io.execute { conversation(id) }
        }
    }

    /** The tail of the conversation; optimistic bubbles stay out (the
     *  outbox owns those, and restores them itself). */
    fun save(thread: ChatThread, messages: List<ChatMessage>) {
        val kept = messages.filter { !it.isOptimistic }.takeLast(MESSAGE_LIMIT)
        val file = File(dir, threadFile(thread.id))
        // What memory held is older than this; the write puts the new copy
        // back once it is encoded (as it would read back from disk).
        Memory.remove(file)
        write(threadFile(thread.id), onWritten = { j, size -> decode(j)?.let { Memory.put(file, it, size) } }) {
            JsonValue.of(
                "thread" to thread.cacheJSON(keepPath = true),
                "messages" to JsonValue.Arr(kept.map { it.cacheJSON }),
            )
        }
        prune()
    }

    fun remove(threadId: String) {
        val f = File(dir, threadFile(threadId))
        Memory.remove(f)
        io.execute { Memory.remove(f); f.delete() }
    }

    /** The computer's bots and rooms as it sent them ({bots, rooms}): which
     *  of the list's chats are theirs (BotsModel.restore). */
    fun bots(): JsonValue? = read(BOTS_FILE)

    /** null forgets them: a computer that has none. */
    fun saveBots(bots: JsonValue?) {
        if (bots != null) write(BOTS_FILE) { bots } else io.execute { File(dir, BOTS_FILE).delete() }
    }

    /** A forgotten computer's folder goes with it. */
    fun clear() {
        Memory.removeUnder(dir)
        io.execute { Memory.removeUnder(dir); lastList = null; dir.deleteRecursively() }
    }

    /** Waits for the writes queued so far (tests). */
    internal fun flush() { io.submit {}.get() }

    private fun prune() {
        io.execute {
            val files = dir.listFiles()?.filter { it.name.startsWith("thread-") && it.name.endsWith(".json") } ?: return@execute
            if (files.size <= THREAD_LIMIT) return@execute
            for (f in files.sortedByDescending { it.lastModified() }.drop(THREAD_LIMIT)) { Memory.remove(f); f.delete() }
        }
    }

    private fun read(name: String): JsonValue? = runCatching {
        val f = File(dir, name)
        if (f.exists()) JsonValue.parse(f.readBytes()) else null
    }.getOrNull()

    private fun write(name: String, onWritten: ((JsonValue, Long) -> Unit)? = null, build: () -> JsonValue) {
        io.execute {
            runCatching {
                val j = build()
                writeNow(name, j)?.let { onWritten?.invoke(j, it) }
            }
        }
    }

    /** Its size in bytes; null when it could not be written. */
    private fun writeNow(name: String, j: JsonValue): Long? = runCatching {
        val data = j.encoded()
        dir.mkdirs()
        // Atomic: a half-written file must never be read back.
        val tmp = File(dir, "$name.tmp")
        tmp.writeBytes(data)
        if (tmp.renameTo(File(dir, name))) data.size.toLong() else null
    }.getOrNull()

    private fun decode(j: JsonValue): Conversation? {
        val t = ChatThread.from(j["thread"]) ?: return null
        return Conversation(t, j["messages"]?.array.orEmpty().mapNotNull { ChatMessage.from(it) })
    }

    /** Decoded conversations, least recently used out first, bounded by
     *  the size of their files: a few chats' worth, never a big one that
     *  would cost more memory than its read costs time. */
    private object Memory {
        private const val BUDGET = 3L shl 20
        private const val LARGEST = 1L shl 20
        private val map = LinkedHashMap<String, Pair<Conversation, Long>>(16, 0.75f, true)
        private var total = 0L

        @Synchronized fun get(f: File): Conversation? = map[f.path]?.first

        @Synchronized fun put(f: File, c: Conversation, size: Long) {
            remove(f)
            if (size > LARGEST) return
            map[f.path] = c to size
            total += size
            val it = map.entries.iterator()
            while (total > BUDGET && it.hasNext()) {
                total -= it.next().value.second
                it.remove()
            }
        }

        @Synchronized fun remove(f: File) {
            map.remove(f.path)?.let { total -= it.second }
        }

        @Synchronized fun removeUnder(dir: File) {
            val prefix = dir.path + File.separator
            val it = map.entries.iterator()
            while (it.hasNext()) {
                val e = it.next()
                if (e.key.startsWith(prefix)) { total -= e.value.second; it.remove() }
            }
        }
    }

    companion object {
        /** The newest messages kept per conversation: what the first
         *  screen shows, as many as the first page asks for. */
        const val MESSAGE_LIMIT = ThreadModel.TAIL_PAGE
        /** Conversations kept; the least recently written go first. */
        const val THREAD_LIMIT = 40
        private const val LIST_FILE = "list.json"
        private const val BOTS_FILE = "bots.json"
        /** What changed since [LIST_FILE] was written, a line each: the
         *  server's own difference, about 1 KB a chat, instead of the
         *  whole list again. Past the limit the list is written anew. */
        private const val CHANGES_FILE = "list-changes.jsonl"
        private const val CHANGES_LIMIT = 48 shl 10

        /** What is on disk, the changes included. Only touched on [io]. */
        private var lastList: LastList? = null

        private val io = Executors.newSingleThreadExecutor { r -> Thread(r, "thread-cache").apply { isDaemon = true } }

        private fun safe(s: String): String = s.map { if (it.isLetterOrDigit() || it == '-') it else '_' }.joinToString("")

        fun threadFile(id: String): String = "thread-" + safe(id) + ".json"

        /** One folder per paired computer. */
        fun forPairing(pairing: String?): ThreadCache? {
            if (pairing == null) return null
            val base = runCatching { Platform.context.cacheDir }.getOrNull() ?: return null
            return ThreadCache(File(File(base, "threads"), safe(pairing)))
        }
    }
}

// The wire shape back out of the models, for the cache. Each model keeps
// the JSON it was read from; the fields the phone edits in place (streamed
// text, a rename, reactions) are written over it.

internal fun ChatThread.cacheJSON(keepPath: Boolean): JsonValue {
    val o = LinkedHashMap(raw.obj ?: emptyMap())
    o["id"] = JsonValue.Str(id)
    o["title"] = JsonValue.Str(title)
    o["model"] = model?.let { JsonValue.Str(it) } ?: JsonValue.Null
    o["reasoningEffort"] = reasoningEffort?.let { JsonValue.Str(it) } ?: JsonValue.Null
    o["fastMode"] = fastMode?.let { JsonValue.Bool(it) } ?: JsonValue.Null
    o["isFavorited"] = JsonValue.Bool(isFavorited)
    o["workspaceId"] = workspaceId?.let { JsonValue.Str(it) } ?: JsonValue.Null
    o["skillIds"] = JsonValue.Arr(skillIds.map { JsonValue.Str(it) })
    // A turn that was running when the copy was taken is long over by the
    // time it is read back; the computer says if one still is.
    o["isGenerating"] = JsonValue.Bool(false)
    val meta = LinkedHashMap(raw["metadata"]?.obj ?: emptyMap())
    if (keepPath) meta["activePath"] = JsonValue.Arr(activePath.map { JsonValue.Str(it) }) else meta.remove("activePath")
    o["metadata"] = JsonValue.Obj(meta)
    return JsonValue.Obj(o)
}

internal val Workspace.cacheJSON: JsonValue
    get() = JsonValue.of(
        "id" to id, "name" to name, "path" to path,
        "isTemporary" to isTemporary, "isSession" to isSession, "isWorktree" to isWorktree,
        "parentWorkspaceId" to parentWorkspaceId, "threadCount" to threadCount,
        "additionalPaths" to additionalPaths,
    )

internal val Part.cacheJSON: JsonValue
    get() {
        val o = LinkedHashMap(raw.obj ?: emptyMap())
        when (kind) {
            PartKind.Text, PartKind.Reasoning -> o["text"] = JsonValue.Str(text)
            PartKind.Tool -> {
                if (!input.isNull) o["input"] = input
                if (!output.isNull) o["output"] = output
                errorText?.let { o["errorText"] = JsonValue.Str(it) }
                streamingOutput?.let { o["streamingOutput"] = JsonValue.of("stdout" to it.stdout, "stderr" to it.stderr) }
            }
            else -> {}
        }
        // Whatever was still streaming stopped with the app.
        state?.let { o["state"] = JsonValue.Str(if (it == "streaming") "done" else it) }
        reasoningDuration?.let { o["reasoningDurationMs"] = JsonValue.Num(it * 1000) }
        return JsonValue.Obj(o)
    }

internal val ChatMessage.cacheJSON: JsonValue
    get() {
        val meta = LinkedHashMap(metadata.raw.obj ?: emptyMap())
        metadata.slotId?.let { meta["slotId"] = JsonValue.Str(it) }
        meta["reactions"] = JsonValue.Arr(metadata.reactions.map { it.json })
        return JsonValue.of(
            "id" to id,
            "threadId" to threadId,
            "createdAt" to Iso.format(createdAt),
            "message" to JsonValue.of("role" to role.raw, "parts" to JsonValue.Arr(parts.map { it.cacheJSON })),
            "metadata" to JsonValue.Obj(meta),
        )
    }
