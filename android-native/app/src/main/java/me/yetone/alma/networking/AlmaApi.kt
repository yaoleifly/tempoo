// Typed REST surface over a Backend. Port of Networking/AlmaAPI.swift.

package me.yetone.alma.networking

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import me.yetone.alma.chat.ChatMessage
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.CompactResult
import me.yetone.alma.chat.ContextUsage
import me.yetone.alma.chat.ModelInfo
import me.yetone.alma.chat.PluginCommandInfo
import me.yetone.alma.chat.PromptInfo
import me.yetone.alma.chat.ReferenceCandidate
import me.yetone.alma.chat.ReferenceKindInfo
import me.yetone.alma.chat.SkillInfo
import me.yetone.alma.chat.SubagentTaskStatus
import me.yetone.alma.chat.ThreadListing
import me.yetone.alma.chat.ToolExpand
import me.yetone.alma.chat.TurnRailMark
import me.yetone.alma.chat.Workspace
import me.yetone.alma.support.DiskCache
import me.yetone.alma.support.JsonValue
import java.net.URI
import java.net.URL
import java.util.TimeZone

enum class ProjectThreadSort(val wire: String) {
    Recent("recent"),
    Manual("manual");

    companion object {
        fun from(raw: String?): ProjectThreadSort = if (raw == "manual") Manual else Recent
    }
}

data class AppSettings(
    val defaultModel: String?,
    val theme: String,
    val language: String,
    val darkTheme: String?,
    val lightTheme: String?,
    val projectOrder: List<String>,
    val favoriteModels: List<String>,
    /** Settings → Fold thinking: live thinking stays folded until opened. */
    val autoCollapseReasoning: Boolean = false,
    /** Settings → Tool calls: how a run of them starts (chat/ToolExpand.kt). */
    val toolCardDefaultExpand: ToolExpand = ToolExpand.Auto,
    /** The Mac sidebar's workspaces: named groups of its projects. */
    val spaces: List<SidebarSpace> = emptyList(),
    /** Each project's chats in the order they were dragged to on the computer
     *  (settings.ui.projectThreadOrder, {projectId: [threadId, …]}). */
    val projectThreadOrder: Map<String, List<String>> = emptyMap(),
    /** How chats inside each project sort: recent activity (default) or manual drag order
     *  (settings.ui.projectThreadSort, "recent" | "manual"). */
    val projectThreadSort: ProjectThreadSort = ProjectThreadSort.Recent,
    /** Include completed Lead child sessions in Unread lists and badges (default false). */
    val showLeadChildrenInUnread: Boolean = false,
    /** A Lead's chats start folded under it in the list (ui.foldLeadThreads, the desktop's switch). */
    val foldLeadThreads: Boolean = false,
    /** Settings → Notifications "Mute Lead child threads" (ui.muteLeadChildNotifications, on unless set false). */
    val muteLeadChildNotifications: Boolean = true,
    /** "Still notify when a child needs me" (ui.notifyLeadChildNeedsYou, on unless set false). */
    val notifyLeadChildNeedsYou: Boolean = true,
    /** Settings → Chat → Companion persona (chat.companionEnabled, on unless
     *  set false). Off, the main conversation has no face to pat at its top
     *  (Discord: flydreamu2). */
    val companion: Boolean = true,
    /** Settings → General → Use on the computer (general.almaEnabled and
     *  general.herdrEnabled, each on unless set false; desktop hds_off.go).
     *  Alma can't be off while herdr is off too. */
    val almaEnabled: Boolean = true,
    val herdrEnabled: Boolean = true,
    /** Settings → General → Features to show: the ids unchecked there
     *  (general.hiddenFeatures; settings/Features.kt). */
    val hiddenFeatures: List<String> = emptyList(),
    /** Settings → General → Models → Tool Model (toolModel.model) and Live
     *  translation's own (liveTranslation.model), null when none is set
     *  (settings/BackgroundModel.kt). */
    val toolModel: String? = null,
    val translationModel: String? = null,
) {
    companion object {
        fun from(json: JsonValue?) = AppSettings(
            defaultModel = json?.get("chat")?.get("defaultModel")?.string,
            theme = json?.get("general")?.get("theme")?.string ?: "system",
            language = json?.get("general")?.get("language")?.string ?: "en",
            darkTheme = json?.get("themeConfig")?.get("darkTheme")?.string,
            lightTheme = json?.get("themeConfig")?.get("lightTheme")?.string,
            projectOrder = json?.get("ui")?.get("projectSidebarOrder")?.array?.mapNotNull { it.string } ?: emptyList(),
            favoriteModels = json?.get("favoriteModels")?.array?.mapNotNull { it.string } ?: emptyList(),
            autoCollapseReasoning = json?.get("chat")?.get("autoCollapseReasoning")?.bool ?: false,
            toolCardDefaultExpand = ToolExpand.from(json?.get("ui")?.get("toolCardDefaultExpand")?.string),
            spaces = SidebarSpace.decode(json?.get("ui")?.get("sidebarSpaces")),
            projectThreadOrder = json?.get("ui")?.get("projectThreadOrder")?.obj.orEmpty()
                .mapValues { (_, v) -> v.array?.mapNotNull { it.string }.orEmpty() }
                .filterValues { it.isNotEmpty() },
            projectThreadSort = ProjectThreadSort.from(json?.get("ui")?.get("projectThreadSort")?.string),
            showLeadChildrenInUnread = json?.get("ui")?.get("showLeadChildrenInUnread")?.bool ?: false,
            foldLeadThreads = json?.get("ui")?.get("foldLeadThreads")?.bool ?: false,
            muteLeadChildNotifications = json?.get("ui")?.get("muteLeadChildNotifications")?.bool ?: true,
            notifyLeadChildNeedsYou = json?.get("ui")?.get("notifyLeadChildNeedsYou")?.bool ?: true,
            companion = json?.get("chat")?.get("companionEnabled")?.bool ?: true,
            herdrEnabled = json?.get("general")?.get("herdrEnabled")?.bool ?: true,
            almaEnabled = (json?.get("general")?.get("almaEnabled")?.bool ?: true) ||
                json?.get("general")?.get("herdrEnabled")?.bool == false,
            hiddenFeatures = json?.get("general")?.get("hiddenFeatures")?.array?.mapNotNull { it.string } ?: emptyList(),
            toolModel = json?.get("toolModel")?.get("model")?.string?.ifEmpty { null },
            translationModel = json?.get("liveTranslation")?.get("model")?.string?.ifEmpty { null },
        )
    }
}

/**
 * One of the Mac sidebar's workspaces (desktop ux72_spaces.go): a name over
 * a set of projects, kept in settings.ui.sidebarSpaces as [{id, name,
 * projects}]. Port of iOS SidebarSpace.
 */
data class SidebarSpace(val id: String, val name: String, val projects: List<String>) {
    companion object {
        fun decode(json: JsonValue?): List<SidebarSpace> = json?.array.orEmpty().mapNotNull { v ->
            val id = v.get("id")?.string?.takeIf { it.isNotEmpty() } ?: return@mapNotNull null
            SidebarSpace(id, v.get("name")?.string ?: "", v.get("projects")?.array?.mapNotNull { it.string?.takeIf { s -> s.isNotEmpty() } } ?: emptyList())
        }
    }
}

class ApiError(val status: Int, message: String) : Exception(message)

/** The computer's own Alma update (GET /api/update/status). Port of Settings/DesktopUpdate.swift. */
data class DesktopUpdate(
    /** The version the computer runs. */
    val current: String?,
    /** idle, checking, update-available, downloading, update-downloaded, unsupported, error. */
    val status: String,
    /** The version found or downloaded. */
    val version: String?,
    val percent: Double?,
    /**
     * The computer's updater can look for and fetch updates (the desktop
     * app's, a standalone alma-server's). A server without one (an older one,
     * or one not started by its package's launcher) leaves it out.
     */
    val supported: Boolean = false,
) {
    val ready get() = status == "update-downloaded"
    val available get() = status == "update-available"
    val downloading get() = status == "downloading"
    val checking get() = status == "checking"
    val upToDate get() = status == "update-not-available"
    /** Check for Updates goes in the row: nothing found or under way yet. */
    val canCheck get() = supported && !ready && !available && !downloading
    /** Worth a dot on the Settings button. */
    val needsAttention get() = ready || available

    companion object {
        fun from(json: JsonValue?): DesktopUpdate {
            val s = json?.get("autoUpdateStatus")
            return DesktopUpdate(
                current = json?.get("version")?.string,
                status = s?.get("status")?.string ?: "idle",
                version = s?.get("version")?.string,
                percent = s?.get("percent")?.double,
                supported = json?.get("autoUpdateSupported")?.bool == true,
            )
        }
    }
}

data class SubagentRow(val toolCallId: String, val taskId: String?, val message: ChatMessage)

/**
 * [scope] is the paired computer this talks to, so the disk cache keeps each
 * one's files apart. Null (tests, dev surfaces): nothing is kept on disk.
 */
class AlmaApi(val backend: Backend, val scope: String? = null, disk: DiskCache? = null) {
    val disk: DiskCache? = disk ?: if (scope == null) null else DiskCache.shared

    fun check(r: HttpResponse): HttpResponse {
        if (!r.isOK) throw ApiError(r.status, r.json?.get("error")?.string ?: "HTTP ${r.status}")
        return r
    }

    /**
     * GET [path]'s body, from the disk cache when [version] says the bytes
     * under it can't have changed (null: always from the computer). Read
     * once, an attachment no longer comes down the relay again.
     */
    suspend fun cachedBody(path: String, version: String?): ByteArray {
        val d = disk
        if (version == null || scope == null || d == null) return check(backend.get(path)).body
        val key = DiskCache.key(scope, path, version)
        withContext(Dispatchers.IO) { d.data(key) }?.let { return it }
        val body = check(backend.get(path)).body
        withContext(Dispatchers.IO) { d.store(body, key) }
        return body
    }

    /**
     * Forgets the kept bytes of an image [url] that would not decode. A 200
     * that wasn't the picture (a computer answering before it had the image
     * route, a page in its place) was kept on disk under a name that never
     * changes, so the image stayed a grey box for good, even after the
     * computer was updated (Discord: tangcuyu).
     */
    fun forgetImage(url: String) {
        val d = disk ?: return
        val s = scope ?: return
        val path = backendImagePath(url)?.takeIf { isImmutable(it) } ?: return
        d.remove(DiskCache.key(s, path, ""))
        d.remove(DiskCache.key(s, path, SMALL_COPY))
    }

    /**
     * The picture as a chat needs it to draw it [tall] pixels high. A
     * computer's screenshot is a megabyte and more, of which a phone shows a
     * third, and over the relay all of it was waited for (#707). Opening,
     * saving and sharing ask for the picture itself, [imageData]; once that is
     * here the chat uses it too. An older computer sends the picture whichever
     * is asked for, and it is kept as what it is. Port of iOS `chatImageData`.
     */
    suspend fun chatImageData(url: String, tall: Int): ByteArray {
        val path = (if (tall > 0 && !url.startsWith("data:")) backendImagePath(url) else null)
            ?.takeIf { hasSmallCopy(it) } ?: return imageData(url)
        val ask = path + (if ('?' in path) "&" else "?") + "preview=$tall"
        val d = disk
        if (scope == null || d == null || !isImmutable(path)) return check(backend.get(ask)).body
        val whole = DiskCache.key(scope, path, "")
        val small = DiskCache.key(scope, path, SMALL_COPY)
        withContext(Dispatchers.IO) { d.data(whole) ?: d.data(small) }?.let { return it }
        val answer = check(backend.get(ask))
        val isSmall = answer.headers.keys.any { it.equals("x-alma-preview", ignoreCase = true) }
        withContext(Dispatchers.IO) { d.store(answer.body, if (isSmall) small else whole) }
        return answer.body
    }

    suspend fun health(): Boolean {
        val r = backend.get("/api/health")
        return r.isOK && r.json?.get("status")?.string == "ok"
    }

    suspend fun macIdentity(): me.yetone.alma.pairing.MacIdentity? = me.yetone.alma.pairing.MacIdentity.of(check(backend.get("/api/health")).json)

    /** How the computer's sign-in to the relay stands (GET
     *  /api/mobile-relay/sign-in); 404 from an Alma before 0.4.3192. */
    suspend fun relaySignIn(): me.yetone.alma.settings.RelaySignIn? =
        me.yetone.alma.settings.RelaySignIn.of(check(backend.get("/api/mobile-relay/sign-in")).json)

    /** The computer's own Alma update: what it runs, and what its updater has. */
    suspend fun desktopUpdate(): DesktopUpdate = DesktopUpdate.from(check(backend.get("/api/update/status")).json)

    /**
     * Has the computer's updater look for a new version now: update-available
     * (its download may start on its own), update-not-available,
     * update-downloaded, or error with why.
     */
    suspend fun checkDesktopUpdate(): Pair<String, String?> {
        val json = check(backend.post("/api/update/check", JsonValue.Obj(emptyMap()))).json
        return (json?.get("status")?.string ?: "error") to json?.get("message")?.string
    }

    /** Starts the computer's download; answers when it is done, so callers fire it and follow the status. */
    suspend fun downloadDesktopUpdate() { check(backend.post("/api/update/download", JsonValue.Obj(emptyMap()))) }

    /**
     * Restarts the computer's Alma into the downloaded update: "installing"
     * when it goes ahead, "not-ready" with nothing downloaded; anything else
     * (an older Alma) means it asked at the computer instead.
     */
    suspend fun installDesktopUpdate(): String =
        backend.post("/api/update/install", JsonValue.Obj(emptyMap())).json?.get("status")?.string ?: "error"

    suspend fun settings(): AppSettings = settingsRead.get("/api/settings") { AppSettings.from(it) }
    private val settingsRead = Revalidated<AppSettings>()

    suspend fun setProjectThreadSort(mode: ProjectThreadSort): AppSettings =
        AppSettings.from(check(backend.put("/api/settings", JsonValue.of("ui" to JsonValue.of("projectThreadSort" to mode.wire)))).json)

    /** Writes one settings.ui boolean (muteLeadChildNotifications, notifyLeadChildNeedsYou). */
    suspend fun setUISwitch(key: String, on: Boolean): AppSettings =
        AppSettings.from(check(backend.put("/api/settings", JsonValue.of("ui" to JsonValue.of(key to on)))).json)

    suspend fun setHiddenFeatures(ids: List<String>): AppSettings =
        AppSettings.from(check(backend.put("/api/settings", JsonValue.of("general" to JsonValue.of("hiddenFeatures" to ids)))).json)

    suspend fun setBackgroundModel(kind: me.yetone.alma.settings.BackgroundModel, id: String?): AppSettings =
        AppSettings.from(check(backend.put("/api/settings", kind.body(id))).json)

    suspend fun setFold(change: me.yetone.alma.chat.FoldChange): AppSettings =
        AppSettings.from(check(backend.put("/api/settings", change.body())).json)

    suspend fun setShowLeadChildrenInUnread(on: Boolean): AppSettings =
        AppSettings.from(check(backend.put("/api/settings", JsonValue.of("ui" to JsonValue.of("showLeadChildrenInUnread" to on)))).json)

    suspend fun models(): List<ModelInfo> = modelsRead.get("/api/models") { j -> j?.get("data")?.array.orEmpty().mapNotNull { ModelInfo.from(it) } }
    private val modelsRead = Revalidated<List<ModelInfo>>()

    /**
     * An answer asked for on every return to the app and every reconnect,
     * kept with its ETag: one that hasn't changed comes back as an empty
     * 304, not over the network and through the parser again.
     */
    private inner class Revalidated<T : Any> {
        @Volatile private var held: Pair<String, T>? = null

        suspend fun get(path: String, decode: (JsonValue?) -> T): T {
            val held = held
            val r = backend.request("GET", path, held?.let { mapOf("If-None-Match" to it.first) } ?: emptyMap())
            if (r.status == 304 && held != null) return held.second
            val v = check(r).read(decode)
            this.held = etag(r)?.let { it to v }
            return v
        }
    }

    private fun etag(r: HttpResponse): String? = r.headers.entries.firstOrNull { it.key.equals("etag", true) }?.value

    /** The whole list is megabytes on a long history, and it is read again
     *  on every reconnect and return to the app: through the relay on a
     *  phone network that was seconds of "Reconnecting". The last list is
     *  kept with its ETag, and a list that hasn't changed comes back as an
     *  empty 304. It is asked for as the desktop sidebar asks
     *  (`fields=list`): without every chat's active path, the list on a
     *  long history went from 270 KB to 70 KB through the relay, read again
     *  in full whenever any chat changed, and the chat being opened waited
     *  behind it on a poor network (Discord: tangcuyu). A chat takes its
     *  path from its own fetch; the list kept on disk never had it.
     *  `delta=1`: when some chats changed, the server may send only those
     *  ([ThreadListing.with]; postmortem/419), 2 KB instead of 100. */
    suspend fun threads(): List<ChatThread> {
        val held = listing
        val r = backend.request("GET", THREAD_LIST_PATH, held?.etag?.let { mapOf("If-None-Match" to it) } ?: emptyMap())
        if (r.status == 304 && held != null) return held.threads
        val etag = etag(r)
        val next = check(r).read { j -> if (j?.array != null) ThreadListing.from(j, etag) else j?.let { held?.with(it, etag) } }
            // Not a difference from the list held here: the whole one.
            ?: check(backend.request("GET", THREAD_LIST_PATH)).let { w -> w.read { ThreadListing.from(it, etag(w)) } }
        listing = next
        return next.threads
    }

    /** The last list the computer sent, for the disk copy; and the disk
     *  copy, for the first fetch of a cold start. */
    @Volatile var listing: ThreadListing? = null

    /** The GTD sidebar's thread labels, in their order. */
    suspend fun threadLabels(): List<me.yetone.alma.chat.ThreadLabel> =
        check(backend.get("/api/thread-labels")).json?.array.orEmpty().mapNotNull { me.yetone.alma.chat.ThreadLabel.from(it) }

    suspend fun workspaces(): List<Workspace> =
        check(backend.get("/api/workspaces?includeWorktrees=true")).json?.array.orEmpty().mapNotNull { Workspace.from(it) }

    /** One folder on the computer and its subfolders (GET /api/fs/browse).
     *  Null path starts at the computer's home folder. */
    suspend fun browseFolders(path: String?, showHidden: Boolean = false): FolderListing {
        val r = backend.get("/api/fs/browse" + query("path" to path, "showHidden" to (if (showHidden) "true" else null)))
        // A Mac on an older Alma has no such route.
        if (r.status == 404 && r.json?.get("code")?.string == null) throw ApiError(404, "Update Alma on your computer to create projects from here.")
        return FolderListing.from(check(r).json) ?: throw ApiError(r.status, "Bad folder listing")
    }

    /** A new empty folder [name] inside [parent] on the computer (POST
     *  /api/fs/mkdir); its path comes back. */
    suspend fun createFolder(parent: String, name: String): String {
        val r = backend.post("/api/fs/mkdir", JsonValue.of("parent" to parent, "name" to name))
        // A Mac on an older Alma has no such route.
        if (r.status == 404 && r.json?.get("code")?.string == null) throw ApiError(404, "Update Alma on your computer to make folders from here.")
        return check(r).json?.get("path")?.string ?: throw ApiError(r.status, "Bad folder payload")
    }

    /** Make a folder on the computer a project. A folder that already is
     *  one comes back as that project (the server answers 409 with it). */
    suspend fun createProject(path: String, name: String): Workspace {
        val r = backend.post("/api/workspaces", JsonValue.of("path" to path, "name" to name))
        if (r.status == 409) r.json?.get("workspace")?.let { Workspace.from(it) }?.let { return it }
        return Workspace.from(check(r).json) ?: throw ApiError(r.status, "Bad project payload")
    }

    /** Sets the more folders project [id] spans besides its own (PUT
     *  /api/workspaces/:id/additional-paths); the project comes back, with
     *  repeats and its own folder dropped. An empty list clears them. */
    suspend fun setProjectFolders(id: String, paths: List<String>): Workspace {
        val r = backend.put("/api/workspaces/${java.net.URLEncoder.encode(id, "UTF-8").replace("+", "%20")}/additional-paths", JsonValue.of("paths" to paths))
        // A computer on an older Alma has no such route.
        // An older server has no such route: its catch-all 404 says "Route not found".
        if (r.status == 404 && (r.json?.get("error")?.string ?: "Route not found") == "Route not found") throw ApiError(404, "Update Alma on your computer to give a project more folders.")
        return Workspace.from(check(r).json) ?: throw ApiError(r.status, "Bad project payload")
    }

    suspend fun thread(id: String): Pair<ChatThread, List<ChatMessage>> {
        val r = check(backend.get("/api/threads/$id"))
        return r.read { json ->
            val t = ChatThread.from(json) ?: throw ApiError(r.status, "Bad thread payload")
            t to json?.get("messages")?.array.orEmpty().mapNotNull { ChatMessage.from(it) }
        }
    }

    /** A window onto the thread's active path: its last [tail] messages,
     *  or the [limit] before [before]. A 10,000-message chat used to come
     *  over whole, through the relay, before it showed. `offset` is the
     *  path index of the first message (null from a Mac too old to window:
     *  then the messages are the whole path). */
    data class ThreadPage(val thread: ChatThread, val messages: List<ChatMessage>, val offset: Int?, val total: Int?, val bytes: Int = 0)

    suspend fun threadPage(id: String, tail: Int = 0, before: String? = null, limit: Int = 200): ThreadPage {
        val q = if (before != null) query("before" to before, "limit" to limit.toString()) else query("tail" to (if (tail > 0) tail.toString() else null))
        paced(id)
        val r = check(backend.get("/api/threads/$id$q"))
        return r.read { json ->
            val t = ChatThread.from(json) ?: throw ApiError(r.status, "Bad thread payload")
            val messages = json?.get("messages")?.array.orEmpty().mapNotNull { ChatMessage.from(it) }
            // Off the main thread only for a page long enough to be read there.
            if (before == null && r.body.size >= HttpResponse.READ_HERE_MAX) runCatching { me.yetone.alma.markdown.MarkdownAhead.conversation(messages) }
            ThreadPage(t, messages, json?.get("messagesOffset")?.int, json?.get("messagesTotal")?.int, r.body.size)
        }
    }

    /** Every message the reader sent on the thread's active path, oldest
     *  first (GET /api/threads/:id/turns): the thread is held a page at a
     *  time, and its message rail still marks them all. null from a
     *  computer too old to list them. */
    suspend fun threadTurns(id: String): List<TurnRailMark>? {
        val r = backend.get("/api/threads/$id/turns")
        if (r.status == 404) return null
        val json = check(r).json
        return json?.get("turns")?.array.orEmpty().mapNotNull { t ->
            val tid = t["id"]?.string?.takeIf { it.isNotEmpty() } ?: return@mapNotNull null
            TurnRailMark.of(tid, t["text"]?.string ?: "")
        }
    }

    /** How full the model's context window is for thread [id] (GET
     *  /api/threads/:id/context-usage), as the composer's ring shows it.
     *  null from a computer too old to say. */
    suspend fun contextUsage(id: String, model: String): ContextUsage? {
        val r = backend.get("/api/threads/$id/context-usage?model=${java.net.URLEncoder.encode(model, "UTF-8")}")
        if (r.status == 404) return null
        return check(r).json?.let(ContextUsage::of)
    }

    /** Waits its turn to fetch thread [id] (see [FetchPacer]). A cancelled caller stops waiting. */
    private suspend fun paced(id: String) {
        var warned = false
        while (true) {
            val (wait, held) = synchronized(pacer) { pacer.claim(id, System.currentTimeMillis()) to pacer.throttling(id) }
            if (wait <= 0) return
            if (held && !warned) {
                warned = true
                runCatching { me.yetone.alma.support.Log.relay.error("thread $id fetched too often; next in ${"%.1f".format(wait / 1000.0)}s") }
            }
            kotlinx.coroutines.delay(wait)
        }
    }
    private val pacer = FetchPacer()

    /**
     * Whether the thread is there, without its messages. True: there;
     * false: the computer said 404; null: no answer. One ask per thread at
     * a time, and an answer holds a while (see [ThreadProbes]).
     */
    suspend fun probeThread(id: String): Boolean? = probes.exists(id) {
        try {
            threadPage(id, tail = 1) // one message: only whether it is there
            true
        } catch (e: ApiError) {
            if (e.status == 404) false else null
        } catch (e: Throwable) {
            e.rethrowIfCancelled()
            null
        }
    }
    private val probes = ThreadProbes()

    suspend fun threadExists(id: String): Boolean = probeThread(id) == true

    /** `noProject`: the chat starts outside every project, even when the
     *  computer has a default project a chat with no `workspaceId` would join. */
    suspend fun createThread(title: String, model: String?, reasoningEffort: String? = null, workspaceId: String? = null, noProject: Boolean = false): ChatThread {
        val body = mutableMapOf<String, JsonValue>("title" to JsonValue.Str(title))
        model?.let { body["model"] = JsonValue.Str(it) }
        reasoningEffort?.let { body["reasoningEffort"] = JsonValue.Str(it) }
        workspaceId?.let { body["workspaceId"] = JsonValue.Str(it) }
        if (noProject && workspaceId == null) body["noProject"] = JsonValue.Bool(true)
        val r = check(backend.post("/api/threads", JsonValue.Obj(body)))
        return ChatThread.from(r.json) ?: throw ApiError(r.status, "Bad thread payload")
    }

    /** A new chat holding this one's messages up to and including [messageId], in its project, with its model. */
    suspend fun branchThread(id: String, messageId: String): ChatThread {
        val r = check(backend.post("/api/threads/$id/branch", JsonValue.Obj(mapOf("targetMessageId" to JsonValue.Str(messageId)))))
        return ChatThread.from(r.json) ?: throw ApiError(r.status, "Bad thread payload")
    }

    /** Moves the chat to Recently Deleted (a computer too old to keep one deletes it for good). */
    suspend fun deleteThread(id: String) {
        check(backend.delete("/api/threads/$id"))
    }

    /** Recently Deleted, newest deleted first. A 404 is a computer too old to keep one. */
    suspend fun trashedThreads(): List<me.yetone.alma.threads.TrashedThread> =
        me.yetone.alma.threads.TrashedThread.list(check(backend.get("/api/trash/threads")).json)

    /** Back on the list: the chat as GET /api/threads lists it. 409 when one with its id is there already. */
    suspend fun restoreThread(id: String): ChatThread? =
        ChatThread.from(check(backend.post("/api/trash/threads/${encode(id)}/restore", JsonValue.Obj(emptyMap()))).json?.get("thread"))

    /** Out of Recently Deleted for good. */
    suspend fun purgeThread(id: String) {
        check(backend.delete("/api/trash/threads/${encode(id)}"))
    }

    /** Remove one message (the Mac broadcasts `message_deleted`). */
    suspend fun deleteMessage(id: String) {
        check(backend.delete("/api/messages/$id"))
    }

    data class DedupeRepliesResult(val removed: Int, val kept: Int)

    /** Collapse duplicate assistant replies on a thread's active path. */
    suspend fun dedupeReplies(threadId: String, messageId: String? = null): DedupeRepliesResult {
        val body = if (!messageId.isNullOrEmpty()) JsonValue.of("messageId" to messageId) else JsonValue.Obj(emptyMap())
        val json = check(backend.post("/api/threads/${encode(threadId)}/dedupe-replies", body)).json
        val data = json?.get("data") ?: json
        return DedupeRepliesResult(removed = data?.get("removed")?.int ?: 0, kept = data?.get("kept")?.int ?: 0)
    }

    suspend fun updateThread(id: String, fields: JsonValue) {
        check(backend.put("/api/threads/$id", fields))
    }

    /** The chat's scheduled send (electron/scheduledSend.ts): [atMs] in the
     *  past sends it now. */
    suspend fun setScheduledSend(id: String, text: String, atMs: Long) {
        check(backend.put("/api/threads/$id/scheduled-send", JsonValue.of("text" to text, "at" to atMs.toDouble())))
    }

    suspend fun cancelScheduledSend(id: String) {
        check(backend.delete("/api/threads/$id/scheduled-send"))
    }

    suspend fun skills(workspacePath: String?): List<SkillInfo> =
        check(backend.get("/api/skills" + query("workspacePath" to workspacePath))).json?.get("skills")?.array.orEmpty().mapNotNull { SkillInfo.from(it) }

    suspend fun prompts(): List<PromptInfo> = check(backend.get("/api/prompts")).json?.array.orEmpty().mapNotNull { PromptInfo.from(it) }

    /** The commands the computer's plugins registered, as the desktop's `/` lists them. */
    suspend fun pluginCommands(): List<PluginCommandInfo> =
        check(backend.get("/api/plugins/commands")).json?.array.orEmpty().mapNotNull { PluginCommandInfo.from(it) }

    /** Runs one on the computer and answers when it has ended. */
    suspend fun runPluginCommand(id: String) {
        check(backend.post("/api/plugins/execute-command", JsonValue.of("commandId" to id)))
    }

    suspend fun referenceKinds(): List<ReferenceKindInfo> =
        check(backend.get("/api/refs/kinds")).json?.get("kinds")?.array.orEmpty().mapNotNull { ReferenceKindInfo.from(it) }.sortedBy { it.order }

    suspend fun searchReferences(query: String, kinds: List<String>, threadId: String?, workspaceId: String?, limitPerKind: Int): List<ReferenceCandidate> {
        val path = "/api/refs/search" + query(
            "q" to query,
            "kinds" to (if (kinds.isEmpty()) null else kinds.joinToString(",")),
            "threadId" to threadId,
            "workspaceId" to workspaceId,
            "limitPerKind" to limitPerKind.toString(),
            "limit" to (limitPerKind * maxOf(kinds.size, 8)).toString(),
            "timeZone" to TimeZone.getDefault().id,
            // The picker's own words (date names, crystal stages) in the app's language.
            "lang" to java.util.Locale.getDefault().toLanguageTag(),
        )
        return check(backend.get(path)).json?.get("results")?.array.orEmpty().mapNotNull { ReferenceCandidate.from(it) }
    }

    /** The words of a hold to talk, cleaned up by the Mac's tool model
     *  (misheard words, punctuation, filler); 404 on a Mac without it. */
    suspend fun polishDictation(text: String): String =
        check(backend.post("/api/dictation/polish", JsonValue.of("text" to text))).json?.get("text")?.string.orEmpty()

    data class PromptOptimizeResult(val prompt: String, val model: String? = null)

    /** Rewrites a composer draft prompt via POST /api/prompt/optimize. */
    suspend fun optimizePrompt(
        prompt: String,
        model: String? = null,
        threadId: String? = null,
        mode: String = "chat",
    ): PromptOptimizeResult {
        val fields = LinkedHashMap<String, JsonValue>()
        fields["prompt"] = JsonValue.Str(prompt)
        fields["mode"] = JsonValue.Str(mode)
        if (!model.isNullOrEmpty()) fields["model"] = JsonValue.Str(model)
        if (!threadId.isNullOrEmpty()) fields["threadId"] = JsonValue.Str(threadId)
        val json = check(backend.post("/api/prompt/optimize", JsonValue.Obj(fields))).json
        return PromptOptimizeResult(
            prompt = json?.get("prompt")?.string.orEmpty(),
            model = json?.get("model")?.string,
        )
    }

    suspend fun compactThread(id: String, model: String?): CompactResult {
        val body = if (model != null) JsonValue.of("model" to model) else JsonValue.Obj(emptyMap())
        return CompactResult.from(check(backend.post("/api/threads/$id/compact", body)).json)
    }

    suspend fun switchVersion(messageId: String, direction: String): List<String> =
        check(backend.post("/api/messages/$messageId/switch-version", JsonValue.of("direction" to direction))).json
            ?.get("activePath")?.array.orEmpty().mapNotNull { it.string }

    /** Add or remove one emoji reaction. The Mac stores it in the message's
     *  metadata and sends every client the row as message_updated; the row
     *  it returns is the same one. */
    suspend fun setReaction(messageId: String, emoji: String, add: Boolean): ChatMessage? =
        ChatMessage.from(check(backend.post("/api/messages/$messageId/reactions", JsonValue.of("emoji" to emoji, "op" to if (add) "add" else "remove"))).json)

    suspend fun managedSkills(): List<ManagedSkill> =
        check(backend.get("/api/skills")).json?.get("skills")?.array.orEmpty().mapNotNull { ManagedSkill.from(it) }

    suspend fun setSkill(id: String, enabled: Boolean) {
        check(backend.put("/api/skills/" + java.net.URLEncoder.encode(id, "UTF-8").replace("+", "%20"), JsonValue.of("enabled" to enabled)))
    }

    suspend fun skillExtractionPrefs(): SkillExtractionPrefs = SkillExtractionPrefs.from(check(backend.get("/api/settings")).json)

    suspend fun setSkillExtraction(key: String, on: Boolean) {
        check(backend.put("/api/settings", JsonValue.of("skillExtraction" to JsonValue.of(key to on))))
    }

    /** Create (accept) or dismiss the skill suggested under message id. */
    suspend fun answerSkillSuggestion(messageId: String, accept: Boolean) {
        check(backend.post("/api/skill-suggestions/$messageId", JsonValue.of("accept" to accept)))
    }

    suspend fun browserExtensionStatus(): me.yetone.alma.chat.BrowserExtensionStatus =
        me.yetone.alma.chat.BrowserExtensionStatus.from(check(backend.get("/api/chrome-relay/status")).json)

    /** A button of the browser extension's guide, pressed on the computer:
     *  "look" for its browsers, "extensions" to open the page with the
     *  folder over it, "browser" to start one, "close" to put the folder away. */
    suspend fun pressBrowserGuide(action: String, browser: String? = null): me.yetone.alma.chat.BrowserGuideAnswer {
        val body = if (browser == null) JsonValue.of("action" to action) else JsonValue.of("action" to action, "browser" to browser)
        return me.yetone.alma.chat.BrowserGuideAnswer.from(check(backend.post("/api/chrome-relay/guide", body)).json)
    }

    private fun subagentTaskIdFromMessageId(messageId: String): String? {
        val base = messageId.substringAfterLast("--")
        if (!base.startsWith("subagent-")) return null
        val tail = base.removePrefix("subagent-")
        val lastDash = tail.lastIndexOf('-')
        if (lastDash <= 0) return null
        val ts = tail.substring(lastDash + 1)
        if (ts.isEmpty() || !ts.all { it.isDigit() }) return null
        return tail.substring(0, lastDash).takeIf { it.isNotEmpty() }
    }

    suspend fun subagentMessages(threadId: String): List<SubagentRow> =
        check(backend.get("/api/threads/$threadId/subagent-messages")).read { j ->
            j?.array.orEmpty().mapNotNull { row ->
                val call = row["parentToolCallId"]?.string ?: return@mapNotNull null
                val m = ChatMessage.from(row) ?: return@mapNotNull null
                val taskId = row["metadata"]?.get("subagentTaskId")?.string ?: subagentTaskIdFromMessageId(m.id)
                SubagentRow(call, taskId, m)
            }
        }

    suspend fun liveSubagents(threadId: String): List<SubagentRow> =
        check(backend.get("/api/threads/$threadId/subagents/live")).json?.array.orEmpty().mapNotNull { snap ->
            val call = snap["context"]?.get("parentToolCallId")?.string ?: return@mapNotNull null
            val msg = snap["message"] ?: return@mapNotNull null
            val id = msg["id"]?.string ?: return@mapNotNull null
            val m = ChatMessage.from(JsonValue.of("id" to id, "threadId" to threadId, "message" to msg)) ?: return@mapNotNull null
            SubagentRow(call, snap["context"]?.get("taskId")?.string, m)
        }

    suspend fun agentTask(id: String): SubagentTaskStatus? {
        val r = backend.get("/api/agents/tasks/$id")
        if (r.status == 404) return null
        return SubagentTaskStatus.from(check(r).json?.get("task"))
    }

    data class ResumedAgentTask(val id: String?, val status: SubagentTaskStatus?)

    suspend fun resumeAgentTask(id: String): ResumedAgentTask {
        val r = check(backend.post("/api/agents/tasks/$id/resume", JsonValue.Obj(emptyMap())))
        val taskJson = r.json?.get("task")
        return ResumedAgentTask(taskJson?.get("id")?.string, SubagentTaskStatus.from(taskJson))
    }

    data class UploadedImage(val url: String, val filePath: String?)
    data class UploadedVoice(val url: String, val mediaType: String, val size: Long)

    suspend fun uploadImage(data: ByteArray, mediaType: String): UploadedImage {
        val r = check(backend.request("POST", "/api/attachments/image", mapOf("content-type" to mediaType), data))
        val j = r.json
        val url = j?.get("url")?.string ?: throw ApiError(r.status, "Bad upload reply")
        return UploadedImage(url, j["filePath"]?.string)
    }

    /**
     * Store a voice message's audio in the Mac's gallery cache
     * (`POST /api/voice-notes`, raw body). A 404 is an older Alma without
     * voice messages: the caller sends the words alone.
     */
    suspend fun uploadVoiceNote(data: ByteArray, mediaType: String = "audio/mp4", filename: String = "voice.m4a"): UploadedVoice {
        val r = check(backend.request("POST", "/api/voice-notes", mapOf("content-type" to mediaType, "x-alma-filename" to filename), data))
        val j = r.json
        val url = j?.get("url")?.string?.takeIf { it.isNotEmpty() } ?: throw ApiError(r.status, "Bad upload reply")
        return UploadedVoice(url, j["mediaType"]?.string ?: mediaType, j["size"]?.long ?: data.size.toLong())
    }

    /** Fetch bytes for an image URL the server handed us; host-local URLs go through the backend. */
    suspend fun imageData(url: String): ByteArray {
        if (url.startsWith("data:")) {
            val comma = url.indexOf(',')
            if (comma < 0) throw ApiError(0, "Bad data URL")
            return try {
                java.util.Base64.getDecoder().decode(url.substring(comma + 1))
            } catch (_: Throwable) {
                throw ApiError(0, "Bad data URL")
            }
        }
        backendImagePath(url)?.let { return cachedBody(it, if (isImmutable(it)) "" else null) }
        return withContext(Dispatchers.IO) { URL(url).readBytes() }
    }

    // Handoff questions

    suspend fun pendingQuestions(): List<PendingQuestion> {
        val r = check(backend.get("/api/handoff/user-questions"))
        return r.json?.array.orEmpty().mapNotNull { PendingQuestion.from(it) }
    }

    suspend fun respond(requestId: String, action: String, answers: List<QuestionAnswer>?): Boolean {
        val response = mutableMapOf<String, JsonValue>("action" to JsonValue.Str(action))
        answers?.let { response["answers"] = JsonValue.Arr(it.map { a -> a.json }) }
        return backend.post("/api/handoff/user-questions", JsonValue.of("requestId" to requestId, "response" to JsonValue.Obj(response))).isOK
    }

    // Handoff tool approvals

    suspend fun pendingApprovals(): List<PendingApproval> {
        val r = check(backend.get("/api/handoff/tool-approvals"))
        return r.json?.array.orEmpty().mapNotNull { PendingApproval.from(it) }
    }

    /** `action`: allow_once, allow_always or deny. False when the request is gone. */
    suspend fun respondApproval(requestId: String, action: String): Boolean =
        backend.post("/api/handoff/tool-approvals", JsonValue.of("requestId" to requestId, "response" to JsonValue.of("action" to action))).isOK

    /** Settings › General › "Auto-approve all tool requests" on the computer:
     *  every later tool runs without a card, in chats started anywhere. */
    suspend fun setAutoApproveToolRequests(on: Boolean): Boolean =
        backend.put("/api/settings", JsonValue.Obj(mapOf("security" to JsonValue.Obj(mapOf("autoApproveToolRequests" to JsonValue.Bool(on)))))).isOK

    // Smart Classification (/api/smart-categories)

    suspend fun smartCategories(): me.yetone.alma.threads.SmartCategoriesState =
        me.yetone.alma.threads.SmartCategoriesState.from(check(backend.get("/api/smart-categories")).json)

    suspend fun classifySmartCategories(
        mode: String = "incremental",
        language: String = "",
    ): me.yetone.alma.threads.SmartCategoriesState {
        val fields = mutableListOf<Pair<String, Any?>>("mode" to mode)
        if (language.isNotEmpty()) fields += "language" to language
        return me.yetone.alma.threads.SmartCategoriesState.from(
            check(backend.post("/api/smart-categories/classify", JsonValue.of(*fields.toTypedArray()))).json,
        )
    }

    suspend fun assignSmartCategory(threadId: String, categoryId: String): me.yetone.alma.threads.SmartCategoriesState =
        me.yetone.alma.threads.SmartCategoriesState.from(
            check(backend.put("/api/smart-categories", JsonValue.of("assign" to JsonValue.of("id" to threadId, "categoryId" to categoryId)))).json,
        )

    suspend fun renameSmartCategory(id: String, name: String): me.yetone.alma.threads.SmartCategoriesState =
        me.yetone.alma.threads.SmartCategoriesState.from(
            check(backend.put("/api/smart-categories", JsonValue.of("rename" to JsonValue.of("id" to id, "name" to name)))).json,
        )

    suspend fun removeSmartCategory(id: String): me.yetone.alma.threads.SmartCategoriesState =
        me.yetone.alma.threads.SmartCategoriesState.from(
            check(backend.put("/api/smart-categories", JsonValue.of("remove" to JsonValue.of("id" to id)))).json,
        )

    companion object {
        const val THREAD_LIST_PATH = "/api/threads?fields=list&delta=1"
        private const val UNRESERVED = "-._~"

        /** `?a=1&b=2` from pairs, skipping nulls; strict percent-encoding. */
        fun query(vararg pairs: Pair<String, String?>): String {
            val parts = pairs.mapNotNull { (k, v) -> v?.let { "$k=${encode(it)}" } }
            return if (parts.isEmpty()) "" else "?" + parts.joinToString("&")
        }

        fun encode(s: String): String {
            val sb = StringBuilder()
            for (b in s.toByteArray(Charsets.UTF_8)) {
                val c = (b.toInt() and 0xff)
                val ch = c.toChar()
                if (c < 128 && (ch.isLetterOrDigit() || ch in UNRESERVED)) sb.append(ch)
                else sb.append('%').append("%02X".format(c))
            }
            return sb.toString()
        }

        /**
         * Gallery-cache files never change under their name: it is the
         * content's hash (`upload-`, `inline-`, `attachment-<sha256>`) or a
         * message id and index written once (electron/server.ts). Any other
         * path, such as a file on the computer an agent may write again, is
         * fetched every time.
         */
        fun isImmutable(path: String): Boolean =
            (path.startsWith("/api/gallery/cache/") || path.startsWith("/api/herdr/image/") || path.startsWith("/api/bots/pictures/")) &&
                !path.contains('?')

        /** The disk cache's version of a picture's small copy, beside "" for the picture itself. */
        const val SMALL_COPY = "small"

        /** Whether the computer makes a small copy of the picture at [path]. */
        fun hasSmallCopy(path: String): Boolean =
            path.startsWith("/api/gallery/cache/") || path.startsWith("/api/files-abs-binary?") ||
                path.startsWith("/api/herdr/image/") || path.startsWith("/api/herdr/sent?") || path.startsWith("/api/herdr/file?")

        /** `http://localhost:23001/api/gallery/cache/x.png` → `/api/gallery/cache/x.png` */
        /**
         * The backend path an image src is fetched from, or null for a remote
         * URL the phone loads itself. Backend routes (`/api/…`, or a localhost
         * URL to one) pass through. A file on the computer (an absolute path,
         * a Windows drive path or a `file://` URL, which agents write for
         * images they saved: `![](/Users/me/outputs/chart.png)`) goes through
         * `/api/files-abs-binary`, the route the desktop's own file previews
         * and connected clients read host files with. Asked for one as a
         * backend path, the computer answered 404.
         */
        fun backendImagePath(src: String): String? {
            macFilePath(src)?.let { return "/api/files-abs-binary?path=${encode(it)}" }
            localPath(src)?.let { return it }
            if (src.startsWith("/") && !src.startsWith("//")) return src
            return null
        }

        private val DRIVE = Regex("^[A-Za-z]:[\\\\/]")

        /**
         * The computer's file an image src names: `file:///Users/a/x.png`,
         * `/Users/a/x.png` or `C:\a\x.png`, percent-decoded (Markdown hands
         * the src over as a URL, so spaces and CJK names arrive encoded). Null
         * for backend routes (`/api/…`) and remote URLs.
         */
        fun macFilePath(src: String): String? {
            if (src.lowercase().startsWith("file:")) {
                var host = ""
                var path = try {
                    val u = URI(src)
                    host = u.host ?: ""
                    u.path ?: ""
                } catch (_: Throwable) {
                    percentDecoded(src.drop(if (src.lowercase().startsWith("file://")) 7 else 5))
                }
                if (path.isEmpty()) return null
                // file:///C:/x → C:/x
                if (path.startsWith("/") && DRIVE.containsMatchIn(path.drop(1))) path = path.drop(1)
                if (host.isNotEmpty() && host != "localhost") return "//$host$path"
                return path
            }
            if (src.startsWith("//")) return null // protocol-relative remote URL
            if (src.startsWith("/api/") || src.startsWith("/ws/")) return null
            if (src.startsWith("/")) return percentDecoded(src)
            // `C:\a\x.png` reaches here as `C:%5Ca%5Cx.png`.
            val d = percentDecoded(src)
            return if (DRIVE.containsMatchIn(d)) d else null
        }

        /** `%XX` sequences decoded as UTF-8 (`+` stays a plus); the input unchanged if one is malformed. */
        fun percentDecoded(s: String): String {
            if ('%' !in s) return s
            val out = java.io.ByteArrayOutputStream()
            var i = 0
            while (i < s.length) {
                val c = s[i]
                if (c == '%') {
                    if (i + 3 > s.length) return s
                    val v = s.substring(i + 1, i + 3).toIntOrNull(16) ?: return s
                    out.write(v)
                    i += 3
                } else {
                    // A whole run up to the next escape, so surrogate pairs stay together.
                    val end = s.indexOf('%', i).let { if (it < 0) s.length else it }
                    out.write(s.substring(i, end).toByteArray(Charsets.UTF_8))
                    i = end
                }
            }
            return out.toString(Charsets.UTF_8.name())
        }

        fun localPath(url: String): String? {
            val u = try { URI(url) } catch (_: Throwable) { return null }
            val host = u.host ?: return null
            if (host !in listOf("localhost", "127.0.0.1", "[::1]", "::1")) return null
            var path = u.rawPath ?: ""
            u.rawQuery?.let { path += "?$it" }
            return path
        }
    }
}

/** A folder on the computer and the folders inside it (GET /api/fs/browse).
 *  `drives`: a Windows computer's drive list ("This PC", above C:\), not a folder to pick. */
data class FolderListing(val path: String, val parent: String?, val home: String, val entries: List<Entry>, val truncated: Boolean, val drives: Boolean = false) {
    data class Entry(val name: String, val path: String)

    companion object {
        fun from(json: JsonValue?): FolderListing? {
            val path = json?.get("path")?.string ?: return null
            return FolderListing(
                path = path,
                parent = json.get("parent")?.string,
                home = json.get("home")?.string ?: path,
                entries = json.get("entries")?.array.orEmpty().mapNotNull { e ->
                    val name = e.get("name")?.string ?: return@mapNotNull null
                    val p = e.get("path")?.string ?: return@mapNotNull null
                    Entry(name, p)
                },
                truncated = json.get("truncated")?.bool ?: false,
                drives = json.get("drives")?.bool ?: false,
            )
        }
    }
}

/** One of the computer's skills (GET /api/skills), for Settings → Skills. */
data class ManagedSkill(val id: String, val name: String, val description: String, val enabled: Boolean) {
    companion object {
        fun from(j: JsonValue): ManagedSkill? {
            val id = j["id"]?.string?.ifEmpty { null } ?: return null
            return ManagedSkill(id, j["name"]?.string ?: id, j["description"]?.string.orEmpty(), j["enabled"]?.bool ?: true)
        }
    }
}

/** settings.skillExtraction: on by default; saving without asking only when set. */
data class SkillExtractionPrefs(val enabled: Boolean = true, val autoSave: Boolean = false) {
    companion object {
        fun from(settings: JsonValue?): SkillExtractionPrefs {
            val s = settings?.get("skillExtraction")
            return SkillExtractionPrefs(s?.get("enabled")?.bool ?: true, s?.get("autoSave")?.bool == true)
        }
    }
}
