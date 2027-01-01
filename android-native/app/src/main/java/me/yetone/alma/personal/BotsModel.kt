// Live multi-bot, room, group-membership, and speaking-bot state kept in sync
// with the Mac over /ws/threads events (`bot_state_changed`, `room_state_changed`,
// `thread_generating`). Port of ios-native/Alma/Personal/BotsModel.swift.

package me.yetone.alma.personal

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.supervisorScope
import kotlinx.coroutines.launch
import me.yetone.alma.chat.ThreadCache
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import me.yetone.alma.support.Log
import me.yetone.alma.threads.BotsSidebar

class BotsModel(private val scope: CoroutineScope) {
    var bots by mutableStateOf<List<BotProfile>>(emptyList()); private set
    /** Whether the bots stand in an order a person gave them; null where the
     *  computer can't be given one. */
    var arranged by mutableStateOf<Boolean?>(null); private set
    /** The order on its way to the computer: a read begun before it is taken
     *  there must not put the bots back. */
    private var ordering: List<String>? = null
    var templates by mutableStateOf<List<BotTemplate>>(emptyList()); private set
    var proposals by mutableStateOf<List<BotProposal>>(emptyList()); private set
    var rooms by mutableStateOf<List<BotRoom>>(emptyList()); private set
    var groupTargets by mutableStateOf<List<GroupTarget>>(emptyList()); private set
    var groupMemberships by mutableStateOf<List<BotGroupMembership>>(emptyList()); private set
    var channelBindings by mutableStateOf<List<BotChannelBinding>>(emptyList()); private set
    var speakingByThread by mutableStateOf<Map<String, BotAuthorMeta>>(emptyMap()); private set
    /** Each room's members thinking now, as the newest room_state_changed
     *  said, and when: they light up at once, and a refresh that began
     *  before it cannot put back an older set. */
    var thinkingByRoom by mutableStateOf<Map<String, List<String>>>(emptyMap()); private set
    private val thinkingAt = HashMap<String, Long>()
    var supported by mutableStateOf(true); private set
    var loaded by mutableStateOf(false); private set
    var lastError by mutableStateOf<String?>(null); private set
    /** Why the bots or the rooms themselves could not be read, for their page
     *  to say: with nothing said, a read that fails looks like having none. */
    var listError by mutableStateOf<String?>(null); private set
    /** Tests have no Android log. */
    internal var note: (String) -> Unit = { Log.app.error(it) }

    private var reloadJob: Job? = null
    /** Asked for again while a read was under way: one more follows it. */
    private var reloadAgain = false
    /** [reloadJob] only waits to try a failed read again. */
    private var reloadWaiting = false
    private var reloadApi: AlmaApi? = null
    /** Grows as the phone turns to another computer: a read begun before it
     *  belongs to the last one. */
    private var generation = 0

    /** Where the bots and rooms are kept between launches. */
    var cache: ThreadCache? = null
    private var saved: JsonValue? = null
    /** The waits before a failed read is tried again; then the next event,
     *  or coming back to the app, asks. */
    internal var retryDelaysMs = listOf(1_000L, 3_000L, 10_000L, 30_000L)
    private val details = HashMap<String, BotDetailModel>()

    /** The bot's routines and memory, kept while the app runs so its pages
     *  open on what they last showed. */
    fun detail(botId: String): BotDetailModel = details.getOrPut(botId) { BotDetailModel(botId) }

    val pendingProposals: List<BotProposal>
        get() = proposals.filter { it.status == "pending" }

    fun room(threadId: String): BotRoom? = rooms.firstOrNull { it.threadId == threadId }

    /** The bot whose DM this thread is, if it is one. */
    fun dmBot(threadId: String): BotProfile? = bots.firstOrNull { it.dmThreadId == threadId }

    fun bot(id: String): BotProfile? = bots.firstOrNull { it.id == id || it.slug == id }

    /** The picture chosen for Alma herself, null while she has her own face. */
    val defaultPicture: String?
        get() = bots.firstOrNull { it.isDefault && it.enabled }
            ?.let { BotAvatarSpec.resolve(it.avatar, it.slug).picture.ifEmpty { null } }

    fun memberships(botId: String): List<BotGroupMembership> = groupMemberships.filter { it.botId == botId }

    fun speakingBot(threadId: String): BotAuthorMeta? = speakingByThread[threadId]

    /** Who in a room is thinking now, longest first: what the newest
     *  room_state_changed said, else the room as last read, else the one bot
     *  a Mac from before concurrent rooms says is speaking. */
    fun thinkingBots(threadId: String): List<BotAuthorMeta> {
        val room = room(threadId) ?: return emptyList()
        val ids = thinkingByRoom[threadId] ?: room.thinkingBotIds
            ?: listOfNotNull(speakingByThread[threadId]?.botId)
        return room.authors(ids)
    }

    /** A room's change, as the Mac sends it: who is thinking comes with it. */
    fun handleRoomChanged(data: JsonValue) {
        val id = data["threadId"]?.string?.takeIf { it.isNotEmpty() } ?: return
        val list = data["thinkingBotIds"]?.array ?: return
        val ids = list.mapNotNull { it.string?.takeIf { s -> s.isNotEmpty() } }
        if (thinkingByRoom[id] != ids) thinkingByRoom = thinkingByRoom + (id to ids)
        thinkingAt[id] = System.nanoTime()
    }

    fun handleThreadGenerating(threadId: String, isGenerating: Boolean, data: JsonValue) {
        if (!isGenerating) {
            if (threadId in speakingByThread) speakingByThread = speakingByThread - threadId
            // A room stops generating when none of its members thinks.
            if (room(threadId) != null) {
                if (thinkingByRoom[threadId] != emptyList<String>()) thinkingByRoom = thinkingByRoom + (threadId to emptyList())
                thinkingAt[threadId] = System.nanoTime()
            }
            return
        }
        val author = BotAuthorMeta.from(data["botAuthor"])
        if (author != null) {
            speakingByThread = speakingByThread + (threadId to author)
            return
        }
        val botId = data["botId"]?.string?.takeIf { it.isNotEmpty() } ?: return
        val existing = bot(botId)
        val name = data["botName"]?.string ?: existing?.name ?: botId
        val slug = data["botSlug"]?.string ?: existing?.slug ?: botId
        speakingByThread = speakingByThread + (
            threadId to BotAuthorMeta(
                botId = botId,
                slug = slug,
                name = name,
                avatar = existing?.avatar,
                color = existing?.color,
            )
        )
    }

    /**
     * Reads the bots and rooms again. Asked for while a read is under way,
     * one more follows it: a room at work sends an event every few hundred
     * milliseconds, and starting over at each left a slow link without the
     * lists for as long as the room talked. [restart] is for a link that is
     * new, where the read under way may never be answered.
     */
    fun scheduleRefresh(api: AlmaApi?, restart: Boolean = false) {
        api ?: return
        if (reloadJob?.isActive == true && !restart && !reloadWaiting && reloadApi === api) {
            reloadAgain = true
            return
        }
        reloadJob?.cancel()
        reloadApi = api
        reloadAgain = false
        reloadWaiting = false
        reloadJob = scope.launch {
            var failures = 0
            while (true) {
                reloadAgain = false
                if (refresh(api)) {
                    failures = 0
                    if (reloadAgain) continue
                } else if (failures < retryDelaysMs.size) {
                    reloadWaiting = true
                    delay(retryDelaysMs[failures++])
                    reloadWaiting = false
                    continue
                }
                return@launch
            }
        }
    }

    /**
     * Whether everything was read. The bots, the rooms and the chat apps'
     * groups are three requests, and one that fails leaves the other two
     * standing: together, a failed list of groups kept every bot and room
     * off the chat list, and their chats fell into the projects under it
     * (Discord: Elon#24).
     */
    suspend fun refresh(api: AlmaApi?): Boolean {
        api ?: return false
        val started = System.nanoTime()
        val generation = generation
        var failure: Throwable? = null
        var listFailure: Throwable? = null
        var missing = false
        supervisorScope {
            val roomsReq = async { api.rooms() }
            val groupsReq = async { api.groupTargets() }
            suspend fun <T> read(block: suspend () -> T): T? = try {
                block()
            } catch (e: Throwable) {
                // Our own end, not a request's.
                ensureActive()
                failure = failure ?: e
                null
            }
            var asked = false
            val overview = read { api.botsOverview().also { asked = true } }
            if (overview != null) {
                if (generation != this@BotsModel.generation) return@supervisorScope
                // Their page shows the bots at once; only the chat list waits
                // for the rooms too (`loaded`), or a room's chat would be
                // anybody's for that long.
                supported = true
                bots = ordering?.let { BotsSidebar.inOrder(overview.bots, it) } ?: overview.bots
                if (ordering == null) arranged = overview.arranged
                templates = overview.templates
                proposals = overview.proposals
                val fetchedRooms = read { roomsReq.await() }
                listFailure = failure
                if (generation != this@BotsModel.generation) return@supervisorScope
                if (fetchedRooms != null) {
                    rooms = fetchedRooms.rooms
                    // The rooms as read are newer than an event they began after.
                    val older = thinkingAt.filterValues { it < started }.keys.toSet()
                    if (older.isNotEmpty()) {
                        older.forEach { thinkingAt.remove(it) }
                        thinkingByRoom = thinkingByRoom - older
                    }
                    keep(overview.raw, fetchedRooms.raw, overview.arranged)
                }
                loaded = true
            } else if (asked) {
                // A computer whose Alma predates bots, unless it had some
                // before: then the part that answers for them isn't running,
                // and what the phone has is all there is of whose chats are whose.
                missing = true
                if (generation == this@BotsModel.generation && bots.isEmpty()) {
                    supported = false
                    loaded = true
                    if (saved != null) cache?.saveBots(null)
                    saved = null
                }
                failure = null
                roomsReq.cancel()
                groupsReq.cancel()
                return@supervisorScope
            } else {
                listFailure = failure
                // The rooms stand on their own too.
                val fetchedRooms = read { roomsReq.await() }
                if (fetchedRooms != null && generation == this@BotsModel.generation) rooms = fetchedRooms.rooms
            }
            val fetchedGroups = read { groupsReq.await() } ?: return@supervisorScope
            if (generation != this@BotsModel.generation) return@supervisorScope
            groupTargets = fetchedGroups.targets
            groupMemberships = fetchedGroups.memberships
            channelBindings = fetchedGroups.bindings
        }
        if (generation != this.generation) return false
        lastError = failure?.let { it.message ?: "Failed to load bots" }
        say(
            if (missing) L10n.tr("Alma on this computer doesn't answer for bots right now. Restart Alma there; if that doesn't help, install its latest version again.")
            else listFailure?.let { it.message ?: L10n.tr("Failed to load bots") },
        )
        return failure == null
    }

    /** Each reason once in the connection log: a read that fails is tried
     *  again and again. */
    private fun say(reason: String?) {
        if (listError == reason) return
        listError = reason
        if (reason != null) note("bots and rooms not read: $reason")
    }

    /**
     * Stands the bots as given, here at once and then on the computer, for
     * its other clients too; nothing given goes back to the computer's own
     * order. [failed] says why the computer wouldn't, with the bots back as
     * they were.
     */
    fun order(ids: List<String>, api: AlmaApi?, failed: (String) -> Unit) {
        api ?: return
        val before = bots to arranged
        val generation = generation
        if (ids.isNotEmpty()) bots = BotsSidebar.inOrder(bots, ids)
        arranged = ids.isNotEmpty()
        ordering = ids
        scope.launch {
            val error = try {
                api.orderBots(ids)
                null
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                e
            }
            // Another computer, or a newer order, has the say.
            if (generation != this@BotsModel.generation || ordering !== ids) return@launch
            ordering = null
            if (error != null) {
                bots = before.first
                arranged = before.second
                failed(ErrorText.of(error, "Couldn't save the order."))
            }
            scheduleRefresh(api)
        }
    }

    // The phone's copy

    /**
     * The bots and rooms as they were last time, until the computer
     * answers: the chat list has a copy of its own, and without this one the
     * bots' and rooms' chats were in it as anybody's, under their project,
     * for as long as the computer took, or was away.
     */
    fun restore(copy: JsonValue?) {
        val list = copy?.get("bots")?.array
        if (loaded || list == null) return
        saved = copy
        bots = list.mapNotNull { BotProfile.from(it) }
        arranged = copy["arranged"]?.bool
        rooms = copy["rooms"]?.array.orEmpty().mapNotNull { BotRoom.from(it) }
        supported = true
        loaded = true
    }

    private fun keep(bots: JsonValue, rooms: JsonValue, arranged: Boolean?) {
        val copy = JsonValue.of(*listOfNotNull(
            "bots" to bots,
            // Who was thinking then says nothing about later.
            "rooms" to JsonValue.Arr(rooms.array.orEmpty().map { r -> r.obj?.let { JsonValue.Obj(it - "runtime") } ?: r }),
            arranged?.let { "arranged" to it },
        ).toTypedArray())
        if (copy == saved) return
        saved = copy
        cache?.saveBots(copy)
    }

    /** Tests: rooms as a refresh would have read them. */
    internal fun devSeed(rooms: List<BotRoom>) {
        this.rooms = rooms
        loaded = true
    }

    fun clear() {
        generation++
        reloadJob?.cancel()
        reloadJob = null
        reloadApi = null
        reloadAgain = false
        reloadWaiting = false
        cache = null
        saved = null
        supported = true
        bots = emptyList()
        arranged = null
        ordering = null
        templates = emptyList()
        proposals = emptyList()
        rooms = emptyList()
        groupTargets = emptyList()
        groupMemberships = emptyList()
        channelBindings = emptyList()
        speakingByThread = emptyMap()
        thinkingByRoom = emptyMap()
        thinkingAt.clear()
        details.clear()
        loaded = false
        lastError = null
        listError = null
    }
}

/**
 * One bot's routines (cron jobs with its payload.botId) and memory
 * (MEMORY.md, daily notes, people), never mixed with another bot's.
 * The default bot `alma` reads the computer's own.
 */
class BotDetailModel(val botId: String) {
    var routines by mutableStateOf<List<Routine>>(emptyList()); private set
    var routinesLoaded by mutableStateOf(false); private set
    /** False when the computer's Alma has no per-bot routines (404). */
    var routinesSupported by mutableStateOf(true); private set
    var memory by mutableStateOf<BotMemory?>(null); private set
    var memoryLoaded by mutableStateOf(false); private set
    var memorySupported by mutableStateOf(true); private set
    var error by mutableStateOf<String?>(null)

    suspend fun loadRoutines(api: AlmaApi?) {
        api ?: return
        try {
            val list = api.botRoutines(botId)
            routinesSupported = list != null
            routines = sorted(list.orEmpty())
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (!routinesLoaded) error = ErrorText.of(e, "Couldn't load routines.")
        }
        routinesLoaded = true
    }

    suspend fun loadMemory(api: AlmaApi?) {
        api ?: return
        try {
            val m = api.botMemory(botId)
            memorySupported = m != null
            memory = m
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (!memoryLoaded) error = ErrorText.of(e, "Couldn't load memory.")
        }
        memoryLoaded = true
    }

    fun routine(id: String): Routine? = routines.firstOrNull { it.id == id }

    /** The switch moves at once; put back if the computer says no. */
    suspend fun setEnabled(r: Routine, on: Boolean, api: AlmaApi?) {
        api ?: return
        routines = routines.map { if (it.id == r.id) it.copy(enabled = on) else it }
        try {
            val fresh = api.setRoutine(r.id, on)
            if (fresh != null) routines = routines.map { if (it.id == r.id) fresh else it }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Throwable) {
            routines = routines.map { if (it.id == r.id) it.copy(enabled = !on) else it }
            Haptics.notify(Haptics.Notify.Error)
        }
    }

    /** Creates or updates; throws what the computer said. */
    suspend fun save(draft: BotRoutineDraft, existing: Routine?, api: AlmaApi) {
        val fresh = if (existing == null) api.createBotRoutine(botId, draft) else api.updateBotRoutine(existing.id, botId, draft)
        if (fresh != null) {
            routines = sorted(if (routines.any { it.id == fresh.id }) routines.map { if (it.id == fresh.id) fresh else it } else routines + fresh)
        }
        loadRoutines(api)
    }

    suspend fun delete(r: Routine, api: AlmaApi) {
        val before = routines
        routines = routines.filter { it.id != r.id }
        try {
            api.deleteRoutine(r.id)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            routines = before
            throw e
        }
    }

    suspend fun saveMemory(content: String, api: AlmaApi) {
        val m = api.saveBotMemory(botId, content)
        memory = m ?: memory?.copy(memory = content)
    }

    private fun sorted(list: List<Routine>) =
        list.sortedWith(compareBy<Routine> { !it.enabled }.thenBy { RoutineSchedule.sortKey(it) })
}
