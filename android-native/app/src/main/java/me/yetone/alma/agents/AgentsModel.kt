// The coding agents on the paired Mac, through Alma's own backend: herdr
// state over /ws/herdr, actions over /api/herdr/rpc. One per connection, so
// switching Macs swaps it with everything else that belongs to a Mac.
// Port of Agents/AgentsModel.swift.

package me.yetone.alma.agents

import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.referentialEqualityPolicy
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.asImageBitmap
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.chat.PromptInfo
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.DeliveryUnknown
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.networking.Idempotency
import me.yetone.alma.networking.isLinkDrop
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import kotlin.coroutines.coroutineContext

class AgentError(message: String, val code: String? = null) : Exception(message) {
    /** What went wrong. The server's words for a conversation another app has
     *  open are English (X: @elespitter). */
    override val message: String =
        if (code == "open_elsewhere") L10n.tr("This conversation is open in another app, such as ChatGPT on that computer, so Codex can't write to it here. Close it there, then send again.") else message

    /** The message was refused because the agent waits on the person
     *  (`agent_blocked`; herdr-core's own "t13 is blocked (permission)").
     *  Those words are herdr-core's, never the user's to read (X: @_Orion0o). */
    val agentBlocked: Boolean
        get() = code == "agent_blocked" || code == "blocked" || hcBlocked.matches(message)

    private companion object {
        val hcBlocked = Regex("""\S+ is blocked \([\w-]+\)""")
    }
}

/** Outcome of [AgentsModel.newAgentTabAndPrompt] once `tab.create` returned a pane. */
data class CreatedTab(val paneID: String, val promptError: String? = null)

/** Herdr Core on the computer while herdr isn't running there. */
data class HerdrSetup(val phase: Phase, /** What went wrong with the last install or start. */ val error: String? = null) {
    enum class Phase(val raw: String) { Missing("missing"), Stopped("stopped"), Installing("installing"), Starting("starting"), Unsupported("unsupported") }

    val busy: Boolean get() = phase == Phase.Installing || phase == Phase.Starting

    companion object {
        fun from(j: JsonValue?): HerdrSetup? {
            val raw = j?.get("phase")?.string ?: return null
            val phase = Phase.entries.firstOrNull { it.raw == raw } ?: return null
            return HerdrSetup(phase, j["error"]?.string)
        }
    }
}

class AgentsModel(val backend: Backend, private val scope: CoroutineScope, val cache: AgentCache? = null, /** The computer it drives. */ val pairingId: String? = null) {
    /** null until the Mac answers; false when its Alma has no herdr support. */
    var available by mutableStateOf<Boolean?>(null); private set
    /** Why the agent a new tab asked for didn't start (pane → the
     *  computer's words, e.g. it isn't installed on the machine the tab is
     *  on), for its page to say instead of showing a bare shell. */
    val startFailures = androidx.compose.runtime.mutableStateMapOf<String, String>()
    /** Whether herdr is running on the Mac. */
    var herdrOnline by mutableStateOf(true); private set
    /** Why herdr is down, as the Mac says it ("not installed", …). */
    var herdrOfflineReason by mutableStateOf<String?>(null); private set
    /** Herdr Core on the computer while herdr is offline: whether it can be
     *  installed or started from here. null from an older Alma. */
    var herdrSetup by mutableStateOf<HerdrSetup?>(null); private set
    /** Where moving the old herdr's chats into Herdr Core stands; null from
     *  an Alma that can't move them (AgentMigration.kt). */
    var migration by mutableStateOf<HerdrMigration?>(null); private set
    /** Chats that moved into Herdr Core: old pane id → new one. */
    var moves by mutableStateOf<Map<String, String>>(emptyMap()); private set
    /** Spaces whose agents don't notify; null when the Mac's Alma can't mute. */
    var muted by mutableStateOf<Set<String>?>(null); private set
    /** Tabs muted on their own; null when the Mac's Alma mutes only spaces. */
    var mutedTabs by mutableStateOf<Set<String>?>(null); private set
    /** The chats pinned to the top, in the order they were pinned. Kept on
     *  the Mac, so every phone and computer on it shows the same; null when
     *  its Alma can't keep them. */
    var pinned by mutableStateOf<List<String>?>(null); private set
    /** The workspaces pinned to the front of the workspace list, in the order
     *  they were pinned; null when an older Alma doesn't keep workspace pins. */
    var pinnedWorkspaces by mutableStateOf<List<String>?>(null); private set
    /** User- or agent-defined tab groups kept by the host (/api/herdr/groups);
     *  null when the host is an older Alma without groups. */
    var groups by mutableStateOf<Map<String, me.yetone.alma.chat.ThreadGroup>?>(null); private set
    /** Smart Classification state kept by the host (/api/herdr/smart-categories). */
    var smartCategories by mutableStateOf(me.yetone.alma.threads.SmartCategoriesState.Empty); private set
    var smartCategoriesLoaded by mutableStateOf(false); private set
    private var smartSeq = 0
    /** Chats put off until later kept by the host (/api/herdr/later);
     *  null when the host is an older Alma without synced Later. */
    var later by mutableStateOf<Map<String, java.time.Instant>?>(null); private set
    /** The chats marked Done and when, kept by the host (/api/herdr/done),
     *  which brings each back once something happens in it; null when the
     *  host is an older Alma without Done. Only a person marks a chat: an
     *  agent that finished is `AgentStatus.Done`, another thing. */
    var doneTabs by mutableStateOf<Map<String, java.time.Instant>?>(null); private set
    /** The agents a new tab can start on the computer (its
     *  /api/herdr/agents); null when it can't tell, or is an older Alma,
     *  and the menus list every kind. */
    var installed by mutableStateOf<Set<String>?>(null); private set
    /** The further logins its Claude Code and Codex can start on, from the
     *  same answer; empty on an older Alma. */
    var accounts by mutableStateOf<List<HerdrAccount>>(emptyList()); private set

    /** The agents for a New Tab or New Workspace menu: the installed ones,
     *  every kind when that isn't known (Discord: flyingcrp). */
    val startable: List<AgentKind>
        get() {
            val have = installed ?: return AgentKind.entries
            return AgentKind.entries.filter { it.raw in have }.ifEmpty { AgentKind.entries }
        }
    /** The agent pane on screen now, so its notifications don't banner. */
    var visiblePane: String? = null

    /** Finished agents the user has opened since they finished. They leave
     *  Needs You (the list still has them), as the Mac counts them; a
     *  question stays until it is answered. Kept on disk, so a restart
     *  doesn't bring them back. */
    var readDone by mutableStateOf<Set<String>>(emptySet()); private set

    /** What the user swiped away as handled (`HerdrPane.attentionKey`): it
     *  leaves Needs You until the pane waits for something new. */
    var handled by mutableStateOf<Set<String>>(emptySet()); private set

    /** Needs You: every question and the agents that quit, less what was
     *  handled. A finished agent is news, not a request: it stays in
     *  Settled with its dot (T3's quiet Completed), so scheduled checks
     *  finishing every few minutes don't bury Working. */
    val needsYou: List<HerdrPane>
        get() = waitingOnYou(snapshot, handled, putAwayDone(snapshot))

    /** Finished chats not opened since, newest first: news, not requests,
     *  so they stay out of Needs You, but the queue walks them after it. */
    val doneUnread: List<HerdrPane>
        get() = doneUnread(snapshot, readDone, putAwayDone(snapshot))

    /** The tabs of the chats marked Done, with those listed under them. */
    internal fun putAwayDone(snapshot: HerdrSnapshot): Set<String> {
        val done = doneTabs
        if (done.isNullOrEmpty()) return emptySet()
        return AgentAttention.away(done, AgentSwarmTeam.under(snapshot, swarms))
    }

    /** What to go through next, one chat each: what waits on you, then
     *  finished chats not yet read. A question leaves once answered, a
     *  finished chat once opened. */
    val queue: List<HerdrPane>
        get() = queue(needsYou, doneUnread)

    /** The chats whose own words hold every word of `query`, by pane, each
     *  with the words around the match. Empty when the Mac is too old to
     *  search them, or doesn't answer. */
    suspend fun searchChats(query: String): Map<String, String> {
        val q = query.trim()
        if (q.length < 2) return emptyMap()
        val enc = java.net.URLEncoder.encode(q, "UTF-8").replace("+", "%20")
        val r = try { backend.get("/api/herdr/search?q=$enc") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (r?.isOK != true) return emptyMap()
        return searchHits(r.json)
    }

    /** A finished tab the user has opened since: its dot goes, though
     *  herdr says done until the pane is looked at on the computer itself. */
    fun isReadDone(tab: HerdrTab): Boolean = isReadDone(among = snapshot.panes(tab))

    /** As [isReadDone], over the tab's panes as the list shows them (PM-382). */
    fun isReadDone(among: List<HerdrPane>): Boolean {
        val done = among.filter { it.agent != null && it.agentStatus == AgentStatus.Done }
        return done.isNotEmpty() && done.all { it.id in readDone }
    }

    /** A pane's state as its row shows it: finished and opened since reads
     *  as idle, so its dot goes, as a tab's does. */
    fun shownStatus(pane: HerdrPane): AgentStatus =
        if (pane.agentStatus == AgentStatus.Done && pane.id in readDone) AgentStatus.Idle else pane.agentStatus

    /** The user is looking at this pane: if its agent is done, that is
     *  read; if it quit, that is seen. */
    fun markRead(paneID: String) {
        val pane = snapshot.pane(paneID) ?: return
        val key = pane.attentionKey
        if (pane.exited && key != null && key !in handled) {
            handled = handled + key
            cache?.saveHandled(handled)
        }
        if (pane.agentStatus != AgentStatus.Done || pane.agent == null || paneID in readDone) return
        readDone = readDone + paneID
        cache?.save(readDone)
    }

    /** Takes a pane out of Needs You until it waits for something new.
     *  Returns what undoes it. */
    fun markHandled(pane: HerdrPane): String? {
        val key = pane.attentionKey ?: return null
        if (key in handled) return null
        handled = handled + key
        cache?.saveHandled(handled)
        return key
    }

    fun unmarkHandled(key: String) {
        if (key !in handled) return
        handled = handled - key
        cache?.saveHandled(handled)
    }

    /** A pane back at work, or gone, has news again next time it finishes,
     *  asks or quits. */
    private fun forgetUnfinishedReads() {
        val still = readDone.filter { snapshot.pane(it)?.agentStatus == AgentStatus.Done }.toSet()
        if (still != readDone) {
            readDone = still
            cache?.save(still)
        }
        val kept = stillHandled(handled, snapshot)
        if (kept != handled) {
            handled = kept
            cache?.saveHandled(kept)
        }
    }

    /** The snapshot came from the Mac, not the disk cache. State, so a card
     *  reading [chatGone] turns over when herdr's own snapshot comes, even
     *  one equal to the blank held. */
    var live by mutableStateOf(false); private set
    /** When the Mac's herdr last sent its snapshot (whole or a delta), ms. */
    var snapshotAt: Long? = null
        private set

    /** herdr is up, its snapshot is its own, and it doesn't list this chat:
     *  the chat was closed. A herdr with no panes at all counts too — `alma
     *  herdr close` shuts the workspace it opened along with its last chat,
     *  and when that was the only one the chat card stayed "New chat" and
     *  opened "Pane closed" (Discord: Lifesign). */
    fun chatGone(paneID: String): Boolean = chatGone(connected, live, herdrOnline, snapshot.pane(paneID) != null)

    /** A chat an alert delivered at [delivered] is about is gone, by a
     *  snapshot sent after it. An older one can be a dead link's: a chat
     *  started while the phone slept isn't in it yet. */
    fun chatClosed(paneID: String, delivered: Long): Boolean = chatClosed(chatGone(paneID), snapshotAt, delivered)

    /** Panes that needed the user at the last snapshot. */
    private var waiting: Set<String>? = null

    /** An agent answered on the Mac, or back at work, no longer needs the
     *  user: its notification comes off the shade. Only panes the snapshot
     *  shows count; herdr going away says nothing about them. */
    private fun clearSettledNotifications() {
        val now = snapshot.needsYou.map { it.id }.toSet()
        if (now == waiting) return
        waiting = now
        AgentNotifications.remove(this, snapshot.panes.map { it.id }.toSet() - now)
    }
    var snapshot by mutableStateOf(HerdrSnapshot.empty); private set
    /** The socket is open and has said hello — or was, less than
     *  [DROP_GRACE_MS] ago and is redialling. The Mac's own relay link drops
     *  now and then, the relay closes the phone's sockets with it, and the
     *  whole round trip back takes a few seconds; the page used to say
     *  "Reconnecting…" and lock its composer for each one. */
    var connected by mutableStateOf(false); private set

    /** Design mockups and tests: [snap] as if the computer had sent it; not
     *  [live], the computer isn't answering and this is last time's. */
    internal fun devLanded(m: Map<String, HerdrLanded>) { landed = m }

    internal fun devIcons(m: Map<String, androidx.compose.ui.graphics.ImageBitmap>) { workspaceIcons = m }

    internal fun devMigration(j: JsonValue) { migration = HerdrMigration.from(j) }

    internal fun devShow(snap: HerdrSnapshot, live: Boolean = true) {
        snapshot = snap
        available = true
        connected = live
        this.live = live
    }
    private var dropTimer: Job? = null
    /** The backoff wait between dials; [redialNow] cuts it short. */
    @Volatile private var backoff: Job? = null

    /** The tunnel is back or moved: dial now instead of after the backoff. */
    fun redialNow() { backoff?.cancel() }

    private fun linkUp() {
        dropTimer?.cancel()
        dropTimer = null
        connected = true
    }

    private fun linkDown() {
        if (!connected || dropTimer != null) return
        dropTimer = scope.launch {
            delay(DROP_GRACE_MS)
            dropTimer = null
            connected = false
        }
    }

    val anyBlocked: Boolean get() = snapshot.anyBlocked

    /** Each pane's chat, kept while these agents are: a page built again
     *  picks up the same one instead of laying the saved page out anew. */
    private val chats = HashMap<String, AgentChatModel>()

    fun chatModel(paneID: String): AgentChatModel =
        chats.getOrPut(paneID) { AgentChatModel(paneID, cache) }.also { it.takeKept() }

    // Restart

    /** Restarts asked for from this phone, by pane: in progress, failed, or
     *  done (then the chat marks where the new process starts). */
    var restarts by mutableStateOf<Map<String, AgentRestart>>(emptyMap()); private set

    private fun updateRestart(id: String, f: (AgentRestart) -> AgentRestart) {
        val r = restarts[id] ?: return
        restarts = restarts + (id to f(r))
    }

    /** Quits the pane's agent and opens its session again, then sends
     *  `thenPrompt`. The computer does it all in one request, so a phone
     *  that drops off halfway can't leave the agent quit. */
    fun restartAgent(pane: HerdrPane, thenPrompt: String? = null) {
        if (!pane.canRestart || restarts[pane.id]?.running == true) return
        val id = pane.id
        val name = pane.agentName
        restarts = restarts + (id to AgentRestart(agentName = name, thenPrompt = thenPrompt))
        scope.launch {
            val body = mutableListOf<Pair<String, Any?>>("pane_id" to id)
            if (thenPrompt != null) body += "then_prompt" to thenPrompt
            try {
                val r = backend.post("/api/herdr/restart-agent", JsonValue.of(*body.toTypedArray()))
                val e = r.json?.get("error")
                when {
                    r.status == 404 -> failRestart(id, "Update Alma on your computer to restart $name from here.")
                    e != null -> failRestart(id, AgentRestart.message(e["code"]?.string, e["message"]?.string, name))
                    !r.isOK -> failRestart(id, "The computer answered with HTTP ${r.status}.")
                    else -> finishRestart(id)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Throwable) {
                // The computer carries on without the phone: follow it in the
                // snapshot, as long as a restart can take.
                updateRestart(id) { it.copy(lost = true) }
                followRestarts()
                delay(90_000)
                if (restarts[id]?.running == true) {
                    failRestart(id, "Lost touch with the computer while $name restarted. Check the screen.")
                }
            }
        }
    }

    /** Switches a pane's permission level ("ask" or "bypass"). Sleeping panes
     *  update in place; live panes restart via POST /api/herdr/permission-mode
     *  and reuse [restarts] for live status. */
    fun setPermissionMode(pane: HerdrPane, mode: String) {
        if (!pane.canSetPermission || (mode != "ask" && mode != "bypass")) return
        pane.permissionAgentKind?.let { AgentLaunchPrefs.savePermissionMode(it, mode) }
        if (pane.effectivePermissionMode == mode) return
        val id = pane.id
        val name = pane.agentName
        if (pane.sleeping) {
            val prev = snapshot.pane(id)?.permissionMode
            snapshot = snapshot.copy(panes = snapshot.panes.map { if (it.id == id) it.copy(permissionMode = mode) else it })
            scope.launch {
                try {
                    val r = backend.post("/api/herdr/permission-mode", JsonValue.of("pane_id" to id, "mode" to mode))
                    if (r.isOK && r.json?.get("error") == null) {
                        me.yetone.alma.support.Haptics.notify(me.yetone.alma.support.Haptics.Notify.Success)
                        kick()
                    } else {
                        snapshot = snapshot.copy(panes = snapshot.panes.map { if (it.id == id) it.copy(permissionMode = prev) else it })
                        me.yetone.alma.support.Haptics.notify(me.yetone.alma.support.Haptics.Notify.Error)
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Throwable) {
                    snapshot = snapshot.copy(panes = snapshot.panes.map { if (it.id == id) it.copy(permissionMode = prev) else it })
                    me.yetone.alma.support.Haptics.notify(me.yetone.alma.support.Haptics.Notify.Error)
                }
            }
            return
        }
        if (restarts[id]?.running == true) return
        restarts = restarts + (id to AgentRestart(agentName = name, thenPrompt = null))
        scope.launch {
            try {
                val fields = mutableListOf<Pair<String, Any?>>("pane_id" to id, "mode" to mode)
                if (!pane.sessionID.isNullOrEmpty()) fields += "session_id" to pane.sessionID
                val r = backend.post("/api/herdr/permission-mode", JsonValue.of(*fields.toTypedArray()))
                val e = r.json?.get("error")
                when {
                    r.status == 404 -> failRestart(id, "Update Alma on your computer to change permissions from here.")
                    e != null -> failRestart(id, AgentRestart.message(e["code"]?.string, e["message"]?.string, name))
                    !r.isOK -> failRestart(id, "The computer answered with HTTP ${r.status}.")
                    else -> {
                        snapshot = snapshot.copy(panes = snapshot.panes.map { if (it.id == id) it.copy(permissionMode = mode) else it })
                        finishRestart(id)
                        kick()
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Throwable) {
                updateRestart(id) { it.copy(lost = true) }
                followRestarts()
                delay(90_000)
                if (restarts[id]?.running == true) {
                    failRestart(id, "Lost touch with the computer while changing permissions for $name. Check the screen.")
                }
            }
        }
    }

    fun dismissRestart(paneID: String) {
        if (restarts[paneID]?.running != false) return
        restarts = restarts - paneID
    }

    suspend fun scheduleResume(pane: HerdrPane, sendAt: java.time.Instant, text: String? = null, reason: String = "usage_limit") {
        val body = mutableListOf<Pair<String, Any?>>(
            "pane_id" to pane.id,
            "send_at" to sendAt.toEpochMilli().toDouble(),
            "reason" to reason,
        )
        if (!text.isNullOrEmpty()) body += "text" to text
        val r = backend.post("/api/herdr/schedule-resume", JsonValue.of(*body.toTypedArray()))
        val err = r.json?.get("error")
        if (err != null) throw AgentError(err["message"]?.string ?: "herdr error", err["code"]?.string)
        if (!r.isOK) throw AgentError("The computer answered with HTTP ${r.status}.")
    }

    suspend fun cancelScheduledResume(pane: HerdrPane) {
        val r = backend.post("/api/herdr/cancel-resume", JsonValue.of("pane_id" to pane.id))
        val err = r.json?.get("error")
        if (err != null) throw AgentError(err["message"]?.string ?: "herdr error", err["code"]?.string)
        if (!r.isOK) throw AgentError("The computer answered with HTTP ${r.status}.")
    }

    /** Set the chat's scheduled send (HerdrScheduledSend), replacing any:
     *  an [at] in the past sends it as soon as the agent is idle (Send Now).
     *  Shown at once, put back if the computer says no. */
    suspend fun setScheduledSend(pane: HerdrPane, text: String, at: java.time.Instant) {
        val before = snapshot.panes.firstOrNull { it.id == pane.id }?.scheduledSend
        patchScheduledSend(pane.id, me.yetone.alma.chat.ScheduledSend(text, at))
        try {
            val r = backend.put(HerdrScheduledSend.PATH, HerdrScheduledSend.body(pane.id, text, at))
            checkScheduledSend(r)
            HerdrScheduledSend.from(r.json?.get("result"))?.let { patchScheduledSend(pane.id, it) }
        } catch (e: Throwable) {
            if (e !is CancellationException) patchScheduledSend(pane.id, before)
            throw e
        }
    }

    suspend fun cancelScheduledSend(pane: HerdrPane) {
        val before = snapshot.panes.firstOrNull { it.id == pane.id }?.scheduledSend
        patchScheduledSend(pane.id, null)
        try {
            checkScheduledSend(backend.delete(HerdrScheduledSend.path(pane.id)))
        } catch (e: Throwable) {
            if (e !is CancellationException) patchScheduledSend(pane.id, before)
            throw e
        }
    }

    private fun patchScheduledSend(paneID: String, send: me.yetone.alma.chat.ScheduledSend?) {
        if (snapshot.panes.none { it.id == paneID && it.scheduledSend != send }) return
        snapshot = snapshot.copy(panes = snapshot.panes.map { if (it.id == paneID) it.copy(scheduledSend = send) else it })
    }

    /** An Alma from before scheduled sends answers 404. */
    private fun checkScheduledSend(r: me.yetone.alma.networking.HttpResponse) {
        if (r.status == 404) throw AgentError("This computer's Alma can't schedule sends yet. Update it first.", "unsupported")
        val err = r.json?.get("error")
        if (err != null) throw AgentError(err["message"]?.string ?: "herdr error", err["code"]?.string)
        if (!r.isOK) throw AgentError("The computer answered with HTTP ${r.status}.")
    }

    suspend fun resumeNow(pane: HerdrPane, text: String? = null, sendPrompt: Boolean = true) {
        val body = mutableListOf<Pair<String, Any?>>(
            "pane_id" to pane.id,
            "send" to sendPrompt,
        )
        if (!text.isNullOrEmpty()) body += "text" to text
        val r = backend.post("/api/herdr/resume-now", JsonValue.of(*body.toTypedArray()))
        val err = r.json?.get("error")
        if (err != null) throw AgentError(err["message"]?.string ?: "herdr error", err["code"]?.string)
        if (!r.isOK) throw AgentError("The computer answered with HTTP ${r.status}.")
    }

    /** Where the "Restarted" line goes: after the last chat item seen when
     *  the restart began. */
    fun anchorRestart(paneID: String, itemID: String?) {
        if (restarts[paneID]?.anchored != false) return
        updateRestart(paneID) { it.copy(afterItemID = itemID, anchored = true) }
    }

    /** The steps read off the pane: back at the shell, then an agent again. */
    private fun followRestarts() {
        for ((id, r) in restarts) {
            if (!r.running) continue
            val pane = snapshot.pane(id) ?: continue
            if (pane.agent == null && r.phase == AgentRestart.Phase.Quitting) {
                updateRestart(id) { it.copy(phase = AgentRestart.Phase.Reopening) }
            } else if (pane.agent != null && r.phase == AgentRestart.Phase.Reopening && r.lost) {
                finishRestart(id)
            }
        }
    }

    private fun finishRestart(id: String) {
        if (restarts[id]?.running != true) return
        updateRestart(id) { it.copy(phase = AgentRestart.Phase.Ready, finished = java.time.Instant.now()) }
        me.yetone.alma.support.Haptics.notify(me.yetone.alma.support.Haptics.Notify.Success)
        scope.launch {
            delay(1_500)
            if (restarts[id]?.phase == AgentRestart.Phase.Ready) updateRestart(id) { it.copy(phase = AgentRestart.Phase.Done) }
        }
    }

    private fun failRestart(id: String, message: String) {
        if (restarts[id] == null) return
        updateRestart(id) { it.copy(phase = AgentRestart.Phase.Failed(message)) }
        me.yetone.alma.support.Haptics.notify(me.yetone.alma.support.Haptics.Notify.Error)
    }

    init {
        // A cold start shows what was there last time while the link comes up.
        AgentCache.current = cache
        cache?.snapshot()?.let { snapshot = HerdrSnapshot.from(it) }
        readDone = cache?.readDone() ?: emptySet()
        handled = cache?.handled() ?: emptySet()
    }

    private var loop: Job? = null
    private var socket: BackendSocket? = null

    fun start() {
        if (loop != null) return
        loop = scope.launch { run() }
        prLoop = scope.launch { pollPRs() }
        landedLoop = scope.launch { pollLanded() }
        iconLoop = scope.launch { pollIcons() }
        swarmLoop = scope.launch { pollSwarms() }
        goalLoop = scope.launch { pollGoalLoops() }
    }

    fun stop() {
        loop?.cancel()
        loop = null
        dropTimer?.cancel()
        dropTimer = null
        prLoop?.cancel()
        prLoop = null
        landedLoop?.cancel()
        landedLoop = null
        iconLoop?.cancel()
        iconLoop = null
        swarmLoop?.cancel()
        swarmLoop = null
        goalLoop?.cancel()
        goalLoop = null
        val s = socket
        socket = null
        CoroutineScope(Dispatchers.IO).launch { runCatching { s?.close() } }
    }

    /** After a resume: an Alma that lacked herdr may have been updated, and
     *  a socket on a dead link redials. */
    fun kick() {
        if (recheckIfUnavailable()) return
        refreshPRs()
        refreshGoalLoops()
        val s = socket
        CoroutineScope(Dispatchers.IO).launch { runCatching { s?.close() } }
    }

    /** Ask an Alma that lacked herdr again, and leave a working socket
     *  alone. Over the relay this is all a resume needs: the socket rides
     *  the tunnel, which the resume proves or tears down (ending the socket,
     *  so it redials by itself). Closing it on every foreground only made
     *  the page lose the Mac for a beat. */
    fun recheckIfUnavailable(): Boolean {
        if (available != false) return false
        available = null
        stop()
        start()
        return true
    }

    private suspend fun run() {
        // An older Alma answers unknown routes with its web app, not JSON.
        while (available == null && coroutineContext.isActive) {
            val r = try { backend.get("/api/herdr/info") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            // Only a definite no hides herdr: a 404, or a page that isn't
            // the info JSON. A 5xx or a relay hiccup is asked again, or the
            // Agents button would vanish until the next resume.
            if (r != null && (r.isOK || r.status == 404)) {
                available = r.isOK && r.json?.get("online")?.bool != null
            } else {
                delay(3_000)
            }
        }
        if (available != true) return
        loadMutes()
        loadPins()
        loadGroups()
        loadSmartCategories()
        loadLater()
        loadDone()
        scope.launch { loadAgents() }
        var wait = 1.0
        // A socket that just closed redials once straight away before the
        // page says it lost the Mac: a tunnel moving between the relay and
        // the LAN closes every socket on purpose and is back within a second.
        var redialNow = false
        while (coroutineContext.isActive) {
            var heard = false
            // delta=1: after one whole snapshot the Mac sends what changed
            // (HerdrSnapshotDelta); a Mac too old for it sends whole ones.
            val s = try { backend.socket("/ws/herdr?delta=1") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            if (s != null) {
                socket = s
                rawSnapshot = null
                try {
                    for (m in s.messages) {
                        val text = (m as? SocketMessage.Text)?.text ?: continue
                        val prevRaw = rawSnapshot
                        val prevSeq = snapshotSeq
                        val decoded = withContext(Dispatchers.Default) {
                            decodeSocketMessage(text, prevRaw, prevSeq)
                        } ?: continue
                        wait = 1.0
                        heard = true
                        linkUp()
                        if (!applyDecoded(decoded)) {
                            // Out of step: a new socket starts with a whole snapshot.
                            s.close()
                            break
                        }
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Throwable) {
                }
                rawSnapshot = null
                if (socket === s) socket = null
            }
            if (!coroutineContext.isActive) return
            if (heard) {
                linkDown()
                redialNow = true
                delay(200)
                continue
            }
            if (redialNow) {
                redialNow = false
                delay(300)
                continue
            }
            linkDown()
            val pause = scope.launch { delay((wait * 1000).toLong()) }
            backoff = pause
            pause.join()
            backoff = null
            wait = minOf(wait * 2, 8.0)
        }
    }

    /** Who hears a worktree's steps, by the progress id its tab.create sent. */
    private val worktreeSteps = java.util.concurrent.ConcurrentHashMap<String, (WorktreeStep) -> Unit>()

    /** The last whole snapshot this socket holds, and its seq, for deltas. */
    private var rawSnapshot: JsonValue? = null
    private var snapshotSeq = 0.0

    /** False when a delta doesn't fit what is held. */
    internal fun apply(j: JsonValue): Boolean {
        when (j["type"]?.string) {
            "snapshot" -> {
                val raw = j["snapshot"] ?: JsonValue.Null
                rawSnapshot = raw
                snapshotSeq = j["seq"]?.double ?: 0.0
                take(raw)
            }
            "snapshot_delta" -> {
                val seq = j["seq"]?.double
                val prev = rawSnapshot
                val raw = if (seq != null && seq == snapshotSeq + 1 && prev != null) HerdrSnapshotDelta.apply(j, prev) else null
                if (raw == null) {
                    rawSnapshot = null
                    return false
                }
                rawSnapshot = raw
                snapshotSeq = seq!!
                take(raw)
            }
            "herdr" -> {
                val wasOnline = herdrOnline
                herdrOnline = j["online"]?.bool ?: true
                herdrOfflineReason = if (herdrOnline) null else j["reason"]?.string
                herdrSetup = if (herdrOnline) null else HerdrSetup.from(j["setup"])
                if (!herdrOnline) {
                    snapshot = HerdrSnapshot.empty
                    live = true
                } else if (backOnlineBlank(wasOnline, snapshot)) {
                    // Back from offline: the blank held is offline's, not
                    // this herdr's (its snapshot comes next). Live on it read
                    // every chat as closed for that moment.
                    live = false
                }
            }
            // Another phone or computer pinned or unpinned a chat or workspace.
            "pins" -> takePins(j)
            "accounts" -> refreshAgents()
            // Another phone, computer or agent updated chat groups.
            "groups" -> j["groups"]?.obj?.let { takeGroups(it) }
            // Smart Classification state updated on host.
            "smart_categories" -> j["state"]?.let { takeSmartCategories(it) }
            // Another phone or computer updated Later tabs.
            "later" -> takeLater(j)
            "done" -> takeDone(j)
            // Moving the old herdr's chats into Herdr Core: on connect and as it goes.
            "migrate" -> HerdrMigration.from(j).let { if (it != migration) migration = it }
            "moved" -> HerdrMoved.from(j)?.let { takeMoved(it) }
            // How many chats are archived, on connect and whenever the list changes.
            "archived" -> j["count"]?.int?.let { takeArchivedCount(it) }
            // A step of a worktree being made, for the page that asked.
            "worktree_progress" -> j["id"]?.string?.let { worktreeSteps[it] }
                ?.invoke(WorktreeStep(j["step"]?.string ?: "", j["detail"]?.string ?: ""))
            // Status changes reach the phone as push notifications.
            else -> {}
        }
        return true
    }

    private sealed class DecodedMessage {
        class Snapshot(val raw: JsonValue, val seq: Double, val snap: HerdrSnapshot) : DecodedMessage()
        object DeltaMismatch : DecodedMessage()
        class Other(val json: JsonValue) : DecodedMessage()
    }

    /** Parses JSON, applies `snapshot_delta`, and constructs `HerdrSnapshot`
     *  off the main thread so incoming `/ws/herdr` traffic never drops UI frames. */
    private fun decodeSocketMessage(text: String, prevRaw: JsonValue?, prevSeq: Double): DecodedMessage? {
        val j = JsonValue.parse(text) ?: return null
        return when (j["type"]?.string) {
            "snapshot" -> {
                val raw = j["snapshot"] ?: JsonValue.Null
                val seq = j["seq"]?.double ?: 0.0
                DecodedMessage.Snapshot(raw, seq, HerdrSnapshot.from(raw))
            }
            "snapshot_delta" -> {
                val seq = j["seq"]?.double
                val raw = if (seq != null && seq == prevSeq + 1 && prevRaw != null) HerdrSnapshotDelta.apply(j, prevRaw) else null
                if (raw == null) DecodedMessage.DeltaMismatch
                else DecodedMessage.Snapshot(raw, seq!!, HerdrSnapshot.from(raw))
            }
            else -> DecodedMessage.Other(j)
        }
    }

    private fun applyDecoded(decoded: DecodedMessage): Boolean = when (decoded) {
        is DecodedMessage.Snapshot -> {
            rawSnapshot = decoded.raw
            snapshotSeq = decoded.seq
            take(decoded.raw, prebuilt = decoded.snap)
            true
        }
        DecodedMessage.DeltaMismatch -> {
            rawSnapshot = null
            false
        }
        is DecodedMessage.Other -> apply(decoded.json)
    }

    private fun take(raw: JsonValue, prebuilt: HerdrSnapshot? = null) {
        val snap = prebuilt ?: HerdrSnapshot.from(raw)
        if (snap != snapshot || !live) {
            if (snap.panes.map { it.id }.toSet() != snapshot.panes.map { it.id }.toSet() || !live) {
                cache?.prune(snap.panes.map { it.id }.toSet())
            }
            snapshot = snap
            cache?.save(raw)
        }
        live = true
        snapshotAt = System.currentTimeMillis()
        forgetUnfinishedReads()
        clearSettledNotifications()
        AgentNotifications.sync(this)
        followRestarts()
    }

    // Herdr Core

    /** Installs Herdr Core on the computer, which then starts it. */
    fun installCore() = setupCall("/api/herdr/setup/install", HerdrSetup.Phase.Installing)

    /** Starts Herdr Core on the computer. */
    fun startCore() = setupCall("/api/herdr/setup/start", HerdrSetup.Phase.Starting)

    /** The computer says how it goes over /ws/herdr: an install outlasts a
     *  request, so a request that times out changes nothing here. */
    private fun setupCall(path: String, phase: HerdrSetup.Phase) {
        val before = herdrSetup ?: return
        if (before.busy) return
        herdrSetup = HerdrSetup(phase)
        scope.launch {
            try {
                val r = backend.post(path, JsonValue.of())
                if (r.status == 404 && herdrSetup?.phase == phase) {
                    herdrSetup = HerdrSetup(before.phase, "Update Alma on your computer to do this from here.")
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: java.io.InterruptedIOException) {
                // Still under way on the computer (SocketTimeoutException is one).
            } catch (_: me.yetone.alma.relay.RelayError.Timeout) {
                // Still under way on the computer.
            } catch (e: Throwable) {
                if (herdrSetup?.phase == phase) herdrSetup = HerdrSetup(before.phase, me.yetone.alma.support.ErrorText.of(e, e.toString()))
            }
        }
    }

    // Actions

    /** Calls a herdr socket method on the Mac. */
    suspend fun rpc(method: String, params: Map<String, Any?> = emptyMap()): JsonValue = call(method, params, keyed = false).first

    /** `keyed`: the call changes something (a prompt, a key press), so it
     *  carries an idempotency key; a link that drops after it went out gets
     *  it sent again on the next one, and the Mac runs it once. The second
     *  value says that happened. */
    private suspend fun call(method: String, params: Map<String, Any?>, keyed: Boolean): Pair<JsonValue, Boolean> {
        val body = JsonValue.of("method" to method, "params" to JsonValue.Obj(params.mapValues { JsonValue.wrap(it.value) }))
        val r = if (keyed) backend.post("/api/herdr/rpc", body, Idempotency.newKey()) else backend.post("/api/herdr/rpc", body)
        // A history is a few MB, asked for by a finger still on the page.
        val json = if (r.body.size > 1 shl 16) withContext(Dispatchers.Default) { r.json } else r.json
        val e = json?.get("error")
        if (e != null) throw AgentError(e["message"]?.string ?: "herdr error", e["code"]?.string)
        if (!r.isOK) throw AgentError("The computer answered with HTTP ${r.status}.")
        return (json?.get("result") ?: JsonValue.Null) to r.interrupted
    }

    /** A prompt the Mac took. `interrupted`: the link dropped under it and
     *  the answer came from asking again (the Mac ran it once). */
    data class PromptReceipt(val interrupted: Boolean = false)

    suspend fun prompt(pane: HerdrPane, text: String) = prompt(pane.id, text)

    /** Throws [DeliveryUnknown] when the Mac may have the prompt: the
     *  caller must not hand it back to be sent again. */
    suspend fun prompt(paneID: String, text: String): PromptReceipt {
        val deadline = System.currentTimeMillis() + composerSettleMs
        while (true) {
            try {
                return PromptReceipt(call("agent.prompt", mapOf("target" to paneID, "text" to text), keyed = true).second)
            } catch (e: AgentError) {
                val warming = starting(e)
                // herdr holds an agent whose output has not settled as still
                // starting (Codex redraws its spinner from the first moment):
                // asked again a moment later. One that never settles (Codex
                // on Windows) is pasted into, as a new tab's first prompt
                // is; the field gave up at once, and a new Codex chat took
                // nothing from it until a message was typed in its terminal
                // (yetone/alma-releases#952).
                if (warming && System.currentTimeMillis() < deadline) {
                    delay(promptRetryMs)
                    continue
                }
                if (!warming && !notReady(e)) throw e
                return pastePrompt(paneID, text)
            }
        }
    }

    /** The text pasted into the agent's box, and Enter pressed. */
    private suspend fun pastePrompt(paneID: String, text: String): PromptReceipt {
        // herdr never calls a pi it started with agent.start ready (its
        // hook owns the state, so the screen isn't checked), and turns
        // every prompt away. Paste it in and press Enter instead.
        val pasted = call("pane.send_text", mapOf("pane_id" to paneID, "text" to "\u001b[200~$text\u001b[201~"), keyed = true).second
        // The text is in the agent's box now: sent again from the
        // phone's field it would go in twice.
        try {
            delay(150)
            val entered = call("pane.send_keys", mapOf("pane_id" to paneID, "keys" to listOf("enter")), keyed = true).second
            return PromptReceipt(pasted || entered)
        } catch (e: CancellationException) {
            throw e
        } catch (e: DeliveryUnknown) {
            throw e
        } catch (e: Throwable) {
            throw DeliveryUnknown(e.message ?: "")
        }
    }

    suspend fun sendKeys(pane: HerdrPane, keys: List<String>) {
        call("pane.send_keys", mapOf("pane_id" to pane.id, "keys" to keys), keyed = true)
    }

    /** Stops the agent's turn (Esc). The first Esc may go to something else
     *  on the screen (an open menu, vim's insert mode), so an agent whose
     *  screen still shows it at work gets it again. Throws when the first
     *  never reached the computer. Returns what [takeBack] does. */
    suspend fun stop(pane: HerdrPane, sent: List<String>, look: List<Long> = listOf(2_000L, 2_500L)): String? {
        sendKeys(pane, listOf("esc"))
        if (pane.agent == "claude") takeBack(pane, sent)?.let { return it }
        for (wait in look) {
            delay(wait)
            val now = quietly { screen(pane, ansi = false) } ?: return null
            if (AgentStatusLine.parse(now)?.live != true) return null
            quietly { sendKeys(pane, listOf("esc")) }
        }
        return null
    }

    private suspend fun <T> quietly(f: suspend () -> T): T? =
        try { f() } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }

    /** Claude Code, stopped before it answers, puts the prompt back in its
     *  input box: that text is taken out of the box and returned, for the
     *  phone's own field. Left there, the next message would be typed onto
     *  its end and sent with it.
     *  `sent`: the user's latest messages, oldest first, to give the
     *  prompt back as written rather than as the terminal wrapped it. */
    private suspend fun takeBack(pane: HerdrPane, sent: List<String>): String? {
        for (wait in listOf(300L, 500L, 700L, 1000L, 1500L)) {
            delay(wait)
            val before = quietly { screen(pane, ansi = true) } ?: continue
            val rows = ClaudeInput.typedRows(before) ?: continue
            // ⌃U clears a row, and one more each joins it to the row above.
            quietly { sendKeys(pane, List(rows.size * 2 + 1) { "ctrl+u" }) }
            delay(200)
            val after = quietly { screen(pane, ansi = true) } ?: return null
            if (ClaudeInput.typedRows(after) != null) return null
            return ClaudeInput.restored(rows, sent)
        }
        return null
    }

    /** The models [agent] can be started on here, the flags that do it, and
     *  what it starts on by itself in [cwd]'s config (GET /api/herdr/models);
     *  null when the computer doesn't answer. */
    suspend fun launchCatalog(agent: AgentKind, cwd: String? = null, fast: Boolean = false): AgentLaunchCatalog? {
        val path = "/api/herdr/models?agent=" + queryEncode(agent.raw) +
            (cwd?.takeIf { it.isNotBlank() }?.let { "&cwd=" + queryEncode(it) } ?: "") +
            (if (fast) "&fast=1" else "")
        val r = try { backend.get(path) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (r == null || !r.isOK) return null
        return AgentLaunchCatalog.decode(r.json)
    }

    /** The pane's agent's own slash commands, from its folders on the computer. */
    suspend fun commands(pane: HerdrPane): List<AgentCommand> =
        commands(pane.agent ?: "", pane.id, pane.cwd)

    /** Slash commands for a lazy new chat (no pane yet) or an existing pane. */
    suspend fun commands(agent: String, paneId: String = "", cwd: String? = null): List<AgentCommand> {
        val path = "/api/herdr/commands?agent=" + queryEncode(agent) + "&pane=" + queryEncode(paneId) +
            (cwd?.takeIf { it.isNotBlank() }?.let { "&cwd=" + queryEncode(it) } ?: "")
        val r = try { backend.get(path) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (r == null || !r.isOK) return emptyList()
        return r.json?.get("commands")?.array.orEmpty().mapNotNull { AgentCommand.from(it) }
    }

    /** The prompts saved on this computer, for the "/" list; null when it
     *  doesn't answer. */
    suspend fun prompts(): List<PromptInfo>? =
        try { AlmaApi(backend).prompts() } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }

    /** What the pane's agent takes after "@" or "$" (Claude Code's
     *  subagents, codex's skills), from its folders on the computer; none
     *  from one too old to say. */
    suspend fun mentions(pane: HerdrPane): List<AgentCommand> =
        mentions(pane.agent ?: "", pane.id, pane.cwd)

    /** Mentions for a lazy new chat (no pane yet) or an existing pane. */
    suspend fun mentions(agent: String, paneId: String = "", cwd: String? = null): List<AgentCommand> {
        val path = "/api/herdr/commands?kind=mentions&agent=" + queryEncode(agent) + "&pane=" + queryEncode(paneId) +
            (cwd?.takeIf { it.isNotBlank() }?.let { "&cwd=" + queryEncode(it) } ?: "")
        val r = try { backend.get(path) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (r == null || !r.isOK) return emptyList()
        return r.json?.get("commands")?.array.orEmpty().mapNotNull { AgentCommand.from(it) }
    }

    suspend fun sendText(pane: HerdrPane, text: String) {
        call("pane.send_text", mapOf("pane_id" to pane.id, "text" to text), keyed = true)
    }

    /** Text the pane shows now. `ansi` keeps colors. */
    suspend fun screen(pane: HerdrPane, ansi: Boolean): String {
        val res = rpc("pane.read", mapOf("pane_id" to pane.id, "source" to "visible", "format" to if (ansi) "ansi" else "text"))
        return res["read"]?.get("text")?.string ?: ""
    }

    private suspend fun plainScreen(pane: HerdrPane): String? = try {
        screen(pane, ansi = false)
    } catch (e: CancellationException) {
        throw e
    } catch (_: Throwable) {
        null
    }

    /** Codex's screen ahead of a `/model` that switches at once, for
     *  [codexRefusal]; null for any other message. */
    suspend fun screenBeforeSwitch(pane: HerdrPane, message: String): String? =
        if (pane.agent == "codex" && CodexModelSwitch.isSwitch(message)) plainScreen(pane) else null

    /** Why Codex didn't switch, in its words; null when it did, or nothing says. */
    suspend fun codexRefusal(pane: HerdrPane, before: String?): String? =
        before?.let { CodexModelSwitch.refusal(it) { plainScreen(pane) } }

    private suspend fun createTab(workspace: HerdrWorkspace, cwd: String?, worktree: Boolean?, onStep: ((WorktreeStep) -> Unit)?): String? {
        val wantWorktree = worktree ?: (snapshot.workspace(workspace.id)?.worktreeOn ?: workspace.worktreeOn)
        val progressID = if (wantWorktree && onStep != null) worktreeProgressId() else null
        if (progressID != null && onStep != null) worktreeSteps[progressID] = onStep
        return try {
            val res = rpc("tab.create", tabCreateParams(workspace, cwd, wantWorktree, progressID))
            first("pane_id", res)
        } finally {
            if (progressID != null) worktreeSteps.remove(progressID)
        }
    }

    private suspend fun waitForPane(paneID: String) {
        // A tab on another machine reaches the snapshot seconds later.
        for (i in 0 until 120) {
            if (snapshot.pane(paneID) != null) break
            delay(100)
        }
    }

    /** Opens a tab in the workspace, starts the agent in it (none: the
     *  tab stays a plain terminal) and returns its pane once the snapshot
     *  shows it, so a page can open on it. [worktree]: null asks for one
     *  when the workspace's choice is on; false opens the tab without one
     *  (the pending page's "Open without worktree"). */
    suspend fun newAgentTab(
        workspace: HerdrWorkspace,
        cwd: String?,
        agent: AgentKind? = AgentKind.Claude,
        worktree: Boolean? = null,
        onStep: ((WorktreeStep) -> Unit)? = null,
    ): String? {
        val paneID = createTab(workspace, cwd, worktree, onStep) ?: return null
        if (agent != null) start(agent, paneID)
        waitForPane(paneID)
        return paneID
    }

    /** Opens a tab in the workspace (optionally in a fresh worktree), waits
     *  for [agent] to launch, and delivers the first [prompt]. If `tab.create`
     *  already succeeded and launching or sending fails, returns [CreatedTab]
     *  with `promptError` populated (and records `startFailures[paneID]`) so
     *  callers open that tab instead of making a second worktree. */
    suspend fun newAgentTabAndPrompt(
        workspace: HerdrWorkspace,
        cwd: String?,
        agent: AgentKind?,
        worktree: Boolean,
        prompt: String,
        /** Flags the agent starts with (the model and thinking level picked
         *  on the new chat's page, AgentLaunch.kt). */
        args: List<String> = emptyList(),
        permissionMode: String? = null,
        /** The login it starts on (HerdrAccount.id); null: the default. */
        account: String? = null,
        onStep: ((WorktreeStep) -> Unit)? = null,
    ): CreatedTab? {
        // The computer runs it all when it can: a phone that goes to its
        // Home Screen while the agent starts no longer leaves half a chat.
        launchOnComputer(workspace, cwd, agent, worktree, prompt, args, permissionMode, account, onStep)?.let { launched ->
            val paneID = launched.paneID ?: return null
            val promptError = launched.promptError
            if (promptError != null) {
                startFailures[paneID] = promptError
                if (!launched.typed && prompt.isNotEmpty()) AgentComposerDrafts.saveText(pairingId, paneID, prompt)
            } else if (prompt.isNotEmpty() && !prompt.trimStart().startsWith("/")) {
                val chat = chatModel(paneID)
                chat.sent(chat.send(prompt), scope)
            }
            waitForPane(paneID)
            return CreatedTab(paneID, promptError)
        }
        if (!worktree) onStep?.invoke(WorktreeStep("open", ""))
        val paneID = createTab(workspace, cwd, worktree, onStep) ?: return null
        var target = paneID
        var promptError: String? = null
        var deliveryUnknown = false
        if (agent != null) {
            onStep?.invoke(WorktreeStep("agent", agent.shortName))
            try {
                val startArgs = AgentLaunchCatalog.applyPermissionMode(permissionMode, args, agent)
                startAndWait(agent, paneID, fallbackOnTimeout = false, args = startArgs, permissionMode = permissionMode)?.let { target = it }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                promptError = e.message ?: e.toString()
            }
        }
        if (promptError == null && prompt.isNotEmpty()) {
            onStep?.invoke(WorktreeStep("send", ""))
            try {
                promptStarted(paneID, target, prompt)
                if (!prompt.trimStart().startsWith("/")) {
                    val chat = chatModel(paneID)
                    chat.sent(chat.send(prompt), scope)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: DeliveryUnknown) {
                deliveryUnknown = true
                promptError = e.message ?: e.toString()
            } catch (e: Throwable) {
                promptError = e.message ?: e.toString()
            }
        }
        if (promptError != null) {
            startFailures[paneID] = promptError
            if (!deliveryUnknown && prompt.isNotEmpty()) {
                AgentComposerDrafts.saveText(pairingId, paneID, prompt)
            }
        }
        waitForPane(paneID)
        return CreatedTab(paneID, promptError)
    }

    private class Launched(val paneID: String?, val promptError: String?, val typed: Boolean)

    /** POST /api/herdr/launch: the computer makes the tab, starts the agent
     *  and sends the first message on its own, under an id of ours; asked
     *  again under it, it answers how that is going, so a phone that went to
     *  its Home Screen, or lost its link, picks up where it left off and
     *  never makes a second tab. null: an older Alma without it (the phone
     *  runs the steps itself). A null `paneID`: no tab was made. */
    private suspend fun launchOnComputer(
        workspace: HerdrWorkspace,
        cwd: String?,
        agent: AgentKind?,
        worktree: Boolean,
        prompt: String,
        args: List<String>,
        permissionMode: String? = null,
        account: String? = null,
        onStep: ((WorktreeStep) -> Unit)?,
    ): Launched? {
        val id = "launch-" + java.util.UUID.randomUUID().toString()
        val fields = mutableListOf<Pair<String, Any?>>("id" to id, "workspace_id" to workspace.id, "worktree" to worktree, "prompt" to prompt)
        if (cwd != null) fields += "cwd" to cwd
        if (agent != null) {
            fields += "agent" to agent.raw
            fields += "agent_name" to agent.shortName
        }
        if (args.isNotEmpty()) fields += "args" to args
        if (!permissionMode.isNullOrEmpty()) fields += "permission_mode" to permissionMode
        if (account != null) fields += "account" to account
        val body = JsonValue.of(*fields.toTypedArray())
        if (onStep != null) worktreeSteps[id] = onStep
        try {
            var answered = false
            // nanoTime stands still while the phone sleeps: the computer goes on meanwhile.
            var lostSince: Long? = null
            fun lost(): Boolean {
                val since = lostSince ?: System.nanoTime().also { lostSince = it }
                return (System.nanoTime() - since) / 1_000_000 > launchRelinkMs
            }
            while (true) {
                currentCoroutineContext().ensureActive()
                val r = try {
                    backend.post("/api/herdr/launch", body)
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    // The link dropped: the computer carries on, and is asked again.
                    if (lost()) throw e
                    delay(launchRetryMs)
                    continue
                }
                if (r.status == 404 && !answered) return null
                if (r.interrupted || r.status >= 500 || r.status == 408 || r.status == 429) {
                    if (lost()) throw AgentError("The computer answered with HTTP ${r.status}.")
                    delay(launchRetryMs)
                    continue
                }
                lostSince = null
                val j = r.json
                if (!r.isOK || j == null) {
                    (j?.get("error")?.get("message")?.string ?: j?.get("error")?.string)?.let { throw AgentError(it) }
                    throw AgentError("The computer answered with HTTP ${r.status}.")
                }
                answered = true
                when (j["state"]?.string) {
                    "running" -> continue
                    "failed" -> throw AgentError(j["error"]?.get("message")?.string ?: "The computer answered with HTTP ${r.status}.", j["error"]?.get("code")?.string)
                    "done" -> return Launched(j["pane_id"]?.string, j["prompt_error"]?.string, j["typed"]?.bool ?: false)
                    else -> throw AgentError("The computer answered with HTTP ${r.status}.")
                }
            }
        } finally {
            worktreeSteps.remove(id)
        }
    }

    /** Opens a workspace in `cwd` and, when asked, starts an agent in its
     *  first pane. Returns that pane once the snapshot shows it. */
    suspend fun newWorkspace(label: String?, cwd: String?, agent: AgentKind?, extraDirs: List<String> = emptyList()): String? {
        val params = mutableMapOf<String, Any?>("focus" to false)
        if (!label.isNullOrEmpty()) params["label"] = label
        if (!cwd.isNullOrEmpty()) params["cwd"] = cwd
        // The computer's Alma keeps them (electron/herdr/index.ts).
        if (extraDirs.isNotEmpty()) params["extra_dirs"] = extraDirs
        val res = rpc("workspace.create", params)
        val paneID = first("pane_id", res) ?: return null
        if (agent != null) start(agent, paneID)
        // A tab on another machine reaches the snapshot seconds later.
        for (i in 0 until 120) {
            if (snapshot.pane(paneID) != null) break
            delay(100)
        }
        return paneID
    }

    /** Starts the agent in a fresh pane with herdr's `agent.start`. herdr
     *  refuses it while the new shell is still reading its rc ("not an
     *  available shell"), which in a big repo takes seconds, so it's asked
     *  again until the prompt is up; the page opens meanwhile. A herdr or
     *  Mac without it, or a shell that never settles, gets the command typed. */
    private suspend fun startAndWait(agent: AgentKind, paneID: String, fallbackOnTimeout: Boolean, args: List<String> = emptyList(), permissionMode: String? = null, account: String? = null): String? {
        val name = agent.raw + "-" + java.util.UUID.randomUUID().toString().take(8).lowercase()
        var lastError: AgentError? = null
        val params = mutableMapOf<String, Any?>("name" to name, "kind" to agent.raw, "pane_id" to paneID)
        if (args.isNotEmpty()) params["args"] = args
        if (permissionMode == "ask" || permissionMode == "bypass") params["permission_mode"] = permissionMode
        if (account != null) params["account"] = account
        for (attempt in 0 until 60) {
            try {
                rpc("agent.start", params)
                return name
            } catch (e: CancellationException) {
                throw e
            } catch (e: AgentError) {
                lastError = e
                if (shellNotReady(e) && attempt < 59) { delay(startRetryMs); continue }
                // A question the shell's startup still waits on would take the typed command.
                if (lacksMethod(e) || (shellNotReady(e) && "the shell asks" !in e.message)) break
                throw e
            }
        }
        // The bare command would start on the default login.
        if (lastError != null && (account != null || (!fallbackOnTimeout && !lacksMethod(lastError)))) throw lastError
        rpc("pane.send_text", mapOf("pane_id" to paneID, "text" to (listOf(agent.raw) + args).joinToString(" ") { shellWord(it) }))
        rpc("pane.send_keys", mapOf("pane_id" to paneID, "keys" to listOf("enter")))
        if (!fallbackOnTimeout && lastError != null) {
            // Without agent.start we cannot confirm the agent is ready yet; open
            // the tab with the draft intact instead of pasting into sh.
            throw lastError
        }
        return null
    }

    private fun start(agent: AgentKind, paneID: String) {
        scope.launch {
            try {
                val savedPerm = AgentLaunchPrefs.loadPermissionMode(agent)
                val startArgs = AgentLaunchCatalog.applyPermissionMode(savedPerm, emptyList(), agent)
                startAndWait(agent, paneID, fallbackOnTimeout = true, args = startArgs, permissionMode = savedPerm)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                startFailures[paneID] = e.message ?: e.toString()
            }
        }
    }

    private suspend fun promptStarted(paneID: String, target: String, text: String) {
        val deadline = System.currentTimeMillis() + promptSettleMs
        while (true) {
            try {
                call("agent.prompt", mapOf("target" to target, "text" to text), keyed = true)
                return
            } catch (e: CancellationException) {
                throw e
            } catch (e: AgentError) {
                val warming = e.code == "agent_not_ready" || ((e.code == "unavailable" || e.code == null) && "still starting" in e.message)
                if (warming && System.currentTimeMillis() < deadline) {
                    delay(promptRetryMs)
                    continue
                }
                if (warming || notReady(e)) {
                    call("pane.send_text", mapOf("pane_id" to paneID, "text" to "\u001b[200~$text\u001b[201~"), keyed = true)
                    try {
                        delay(150)
                        call("pane.send_keys", mapOf("pane_id" to paneID, "keys" to listOf("enter")), keyed = true)
                        return
                    } catch (e2: CancellationException) {
                        throw e2
                    } catch (e2: DeliveryUnknown) {
                        throw e2
                    } catch (e2: Throwable) {
                        throw DeliveryUnknown(e2.message ?: "")
                    }
                }
                throw e
            }
        }
    }

    private suspend fun loadMutes() {
        val seq = ++mutesSeq
        val r = try { backend.get("/api/herdr/mutes") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (seq == mutesSeq && r?.isOK == true) takeMutes(r.json)
    }

    // Pull requests

    /** The pull request each pane's folder is on, by pane id. Empty from an
     *  older Alma, or a computer without `gh`. */
    var prs by mutableStateOf<Map<String, HerdrPR>>(emptyMap()); private set
    private var prLoop: Job? = null
    // Monotonic linearizability sequence counters so slower stale GETs cannot
    // overwrite newer answers or resurrect optimistic pin/archive mutations.
    private var mutesSeq = 0
    private var prsSeq = 0
    private var goalsSeq = 0
    private var swarmsSeq = 0
    private var agentsSeq = 0
    private var pinsSeq = 0
    private var groupsSeq = 0
    private var laterSeq = 0
    private var doneSeq = 0
    private var archiveSeq = 0
    /** Bumped to ask again before the minute is up. */
    private var prAsk = 0
    /** False once the computer's Alma turned GET /api/herdr/prs away. */
    private var prsSupported = true

    /** The PR on a tab's row: its agent's pane's, else any of its panes'. */
    fun pr(tab: HerdrTab): Pair<HerdrPR, HerdrPane>? = pr(among = snapshot.panes(tab))

    /** As [pr], over the tab's panes as the list shows them. */
    fun pr(among: List<HerdrPane>): Pair<HerdrPR, HerdrPane>? {
        val panes = among
        val ordered = panes.filter { it.agent != null } + panes.filter { it.agent == null }
        for (p in ordered) prs[p.id]?.let { return it to p }
        return null
    }

    /** Ask again now: after a resume, a pull to refresh, a merge. */
    fun refreshPRs() {
        prAsk += 1
        landedAsk += 1
    }

    /** Whether each pane's folder has landed in origin's default branch, by
     *  pane id. Empty from an older Alma, or outside a repository with a remote. */
    var landed by mutableStateOf<Map<String, HerdrLanded>>(emptyMap()); private set
    private var landedLoop: Job? = null
    private var landedSeq = 0
    private var landedAsk = 0
    private var landedSupported = true

    /** Whether a tab's work is in origin's default branch: its agent's pane's
     *  folder, else any of its panes'. */
    fun landed(tab: HerdrTab): HerdrLanded? = landed(among = snapshot.panes(tab))

    /** As [landed], over the tab's panes as the list shows them. */
    fun landed(among: List<HerdrPane>): HerdrLanded? {
        val panes = among
        val ordered = panes.filter { it.agent != null } + panes.filter { it.agent == null }
        for (p in ordered) landed[p.id]?.let { return it }
        return null
    }

    /** Every 20 seconds while connected (git only, no network, cached a while
     *  by the computer), sooner when asked or when a pane opens in a folder
     *  not yet asked about. */
    private suspend fun pollLanded() {
        var folders: Set<String> = emptySet()
        var asked = landedAsk
        while (coroutineContext.isActive && landedSupported) {
            if (available == true && connected && herdrOnline) {
                folders = snapshot.panes.mapNotNull { it.cwd }.toSet()
                asked = landedAsk
                loadLanded()
            }
            for (i in 0 until 10) {
                delay(2_000)
                if (landedAsk != asked) break
                if (connected && !folders.containsAll(snapshot.panes.mapNotNull { it.cwd })) break
            }
        }
    }

    private suspend fun loadLanded() {
        val seq = ++landedSeq
        val r = try { backend.get("/api/herdr/landed") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null } ?: return
        if (seq != landedSeq) return
        val map = r.json?.get("landed")?.obj
        if (!r.isOK || map == null) {
            // An older Alma answers with its web app, or 404.
            if (r.status == 404 || (r.isOK && r.json?.get("landed") == null)) landedSupported = false
            return
        }
        val next = map.mapNotNull { (k, v) -> HerdrLanded.from(v)?.let { k to it } }.toMap()
        if (next != landed) landed = next
    }

    /** Once a minute while connected, sooner when asked or when a pane opens
     *  in a folder not yet asked about. */
    private suspend fun pollPRs() {
        var folders: Set<String> = emptySet()
        var asked = prAsk
        while (coroutineContext.isActive && prsSupported) {
            if (available == true && connected && herdrOnline) {
                folders = snapshot.panes.mapNotNull { it.cwd }.toSet()
                asked = prAsk
                loadPRs()
            }
            for (i in 0 until 30) {
                delay(2_000)
                if (prAsk != asked) break
                if (connected && !folders.containsAll(snapshot.panes.mapNotNull { it.cwd })) break
            }
        }
    }

    private suspend fun loadPRs() {
        val seq = ++prsSeq
        val r = try { backend.get("/api/herdr/prs") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null } ?: return
        if (seq != prsSeq) return
        val map = r.json?.get("prs")?.obj
        if (!r.isOK || map == null) {
            // An older Alma answers with its web app, or 404.
            if (r.status == 404 || (r.isOK && r.json?.get("prs") == null)) prsSupported = false
            return
        }
        val next = map.mapNotNull { (k, v) -> HerdrPR.from(v)?.let { k to it } }.toMap()
        if (next != prs) prs = next
    }

    // Workspace logos

    /** Each workspace's own logo, found by the computer's Alma in the
     *  folder its panes are in (an app icon, a logo, a favicon), by
     *  workspace id: the cards show it in place of the letter. Empty from
     *  an older Alma. */
    var workspaceIcons by mutableStateOf<Map<String, androidx.compose.ui.graphics.ImageBitmap>>(emptyMap()); private set
    private var iconLoop: Job? = null
    /** The data: URL each logo was decoded from, so an unchanged answer decodes nothing. */
    private var iconURLs: Map<String, String> = emptyMap()

    /** Every five minutes while connected (a logo rarely changes), at once
     *  when a workspace or pane opens in a folder not asked about yet, and
     *  soon again after a failure. */
    internal suspend fun pollIcons() {
        var folders: Set<String> = emptySet()
        var fails = 0
        fun iconFolders(): Set<String> =
            (snapshot.workspaces.mapNotNull { it.folder } + snapshot.panes.mapNotNull { it.cwd }).toSet()
        while (coroutineContext.isActive) {
            if (available == true && connected && herdrOnline) {
                folders = iconFolders()
                // No list yet (herdr just back): the answer would name no
                // logo and take the ones shown away.
                if (folders.isNotEmpty()) {
                    when (loadIcons()) {
                        is IconAsk.Answered -> fails = 0
                        IconAsk.Failed -> fails += 1
                        IconAsk.NoRoute -> return
                    }
                }
            }
            for (i in 0 until IconAsk.steps(fails)) {
                delay(2_000)
                if (connected && !folders.containsAll(iconFolders())) break
            }
        }
    }

    private suspend fun loadIcons(): IconAsk {
        val r = try { backend.get("/api/herdr/workspace-icons") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        val ask = IconAsk.of(r)
        val urls = (ask as? IconAsk.Answered)?.urls ?: return ask
        if (urls == iconURLs) return ask
        val old = workspaceIcons
        val next = withContext(Dispatchers.Default) {
            urls.mapNotNull { (ws, url) ->
                val img = if (url == iconURLs[ws]) old[ws] else dataImage(url)
                img?.let { ws to it }
            }.toMap()
        }
        iconURLs = urls
        workspaceIcons = next
        return ask
    }

    // Goals and loops

    /** Each chat's goal and loop as its agent keeps them, by pane id
     *  (GET /api/herdr/ongoing). Empty from an older Alma. */
    var goalLoops by mutableStateOf<Map<String, HerdrGoalLoop>>(emptyMap()); private set
    /** The computer's clock less the phone's, from its last answer: the
     *  times it sends are on its clock. */
    var goalLoopSkew by mutableStateOf(0L); private set
    private var goalLoop: Job? = null
    /** Bumped to ask again before the 30 seconds are up. */
    private var goalAsk = 0
    /** False once the computer's Alma turned GET /api/herdr/ongoing away. */
    private var goalsSupported = true

    /** The goal and loop on a tab's row: its agent's pane's. */
    fun goalLoop(tab: HerdrTab): HerdrGoalLoop? = goalLoop(among = snapshot.panes(tab))

    /** As [goalLoop], over the tab's panes as the list shows them. */
    fun goalLoop(among: List<HerdrPane>): HerdrGoalLoop? {
        val panes = among
        val ordered = panes.filter { it.agent != null } + panes.filter { it.agent == null }
        for (p in ordered) goalLoops[p.id]?.let { return it }
        return null
    }

    /** Ask again now. */
    fun refreshGoalLoops() { goalAsk += 1 }

    /** Dev: an answer of GET /api/herdr/ongoing, for a run with no computer. */
    internal fun devGoalLoops(json: JsonValue) { goalLoops = HerdrGoalLoop.map(json) ?: emptyMap() }

    /** Every 30 seconds while connected and the app is in front, sooner when asked. */
    private suspend fun pollGoalLoops() {
        var asked = goalAsk
        while (coroutineContext.isActive && goalsSupported) {
            val front = runCatching {
                androidx.lifecycle.ProcessLifecycleOwner.get().lifecycle.currentState.isAtLeast(androidx.lifecycle.Lifecycle.State.STARTED)
            }.getOrDefault(true)
            if (front && available == true && connected && herdrOnline) {
                asked = goalAsk
                loadGoalLoops()
            }
            for (i in 0 until 15) {
                delay(2_000)
                if (goalAsk != asked) break
            }
        }
    }

    /** The whole computer's, or one pane's (`pane`), merged into the rest. */
    suspend fun loadGoalLoops(pane: String? = null) {
        if (!goalsSupported) return
        val seq = ++goalsSeq
        val path = if (pane == null) "/api/herdr/ongoing" else "/api/herdr/ongoing?pane=" + java.net.URLEncoder.encode(pane, "UTF-8")
        val r = try { backend.get(path) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null } ?: return
        if (seq != goalsSeq) return
        val json = r.json
        val map = HerdrGoalLoop.map(json)
        if (!r.isOK || map == null) {
            // An older Alma answers with its web app, or 404: hide it all, don't ask again.
            if (r.status == 404 || (r.isOK && json?.get("ongoing") == null)) {
                goalsSupported = false
                if (goalLoops.isNotEmpty()) goalLoops = emptyMap()
            }
            return
        }
        json?.get("now")?.long?.let { goalLoopSkew = it - System.currentTimeMillis() }
        val next = if (pane == null) map else {
            val m = goalLoops.toMutableMap()
            map[pane]?.let { m[pane] = it } ?: m.remove(pane)
            m
        }
        if (next != goalLoops) goalLoops = next
    }

    /** Sends a goal or loop line to the pane's agent as a prompt, then asks
     *  for the chat's state right after, and again once the agent has had
     *  a few seconds to write it down. */
    suspend fun sendGoalLoop(pane: HerdrPane, text: String) {
        prompt(pane, text)
        scope.launch {
            delay(1_000)
            loadGoalLoops(pane.id)
            delay(5_000)
            loadGoalLoops(pane.id)
        }
    }

    // Swarms

    /** The computer's swarms, as the list needs them: each coordinator's
     *  pane and its workers'. A worker runs in a tab of its own, which the
     *  list shows under its coordinator's row, not again beside it
     *  (X: Miaouqb5l). */
    var swarms by mutableStateOf<List<AgentSwarmTeam>>(emptyList()); private set
    /** The Alma chats whose agents are herdr chats on this computer. */
    var almaLeads by mutableStateOf<List<AgentAlmaLead>>(emptyList()); private set
    internal fun devAlmaLeads(leads: JsonValue) { almaLeads = AgentAlmaLead.all(leads) }
    private var swarmLoop: Job? = null
    /** False once the computer's Alma turned GET /api/herdr/swarms away. */
    private var swarmsSupported = true

    /** Each swarm worker's tab, to its coordinator's tab. */
    val swarmUnder: Map<String, String> get() = AgentSwarmTeam.under(snapshot, swarms)

    /** Every 30 seconds while connected, and soon after a tab opens or
     *  closes: a swarm adding workers opens their tabs. */
    private suspend fun pollSwarms() {
        var tabs: Set<String> = emptySet()
        while (coroutineContext.isActive && swarmsSupported) {
            if (available == true && connected && herdrOnline) {
                tabs = snapshot.tabs.map { it.id }.toSet()
                loadSwarms()
            }
            for (i in 0 until 15) {
                delay(2_000)
                if (connected && herdrOnline && snapshot.tabs.map { it.id }.toSet() != tabs) {
                    delay(2_000) // once the swarm saved its new members
                    break
                }
            }
        }
    }

    private suspend fun loadSwarms() {
        val seq = ++swarmsSeq
        val r = try { backend.get("/api/herdr/swarms") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null } ?: return
        if (seq != swarmsSeq) return
        val list = r.json?.get("swarms")?.array
        if (!r.isOK || list == null) {
            // An older Alma answers with its web app, or 404.
            if (r.status == 404 || (r.isOK && r.json?.get("swarms") == null)) swarmsSupported = false
            return
        }
        var next = list.mapNotNull { AgentSwarmTeam.from(it) }
        // A legion commander's members, under its row too.
        val l = try { backend.get("/api/lead/all") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (l != null && l.isOK) next = next + AgentSwarmTeam.leadTeams(l.json?.get("leads"))
        if (seq != swarmsSeq) return
        if (l != null && l.isOK) AgentAlmaLead.all(l.json?.get("leads")).let { if (it != almaLeads) almaLeads = it }
        if (next != swarms) swarms = next
    }

    /** Merges the PR a pane's folder is on, the way its repository allows. */
    suspend fun mergePR(pr: HerdrPR, pane: HerdrPane) {
        val r = backend.post("/api/herdr/pr/merge", JsonValue.of("pane" to pane.id, "number" to pr.number.toDouble()))
        val e = r.json?.get("error")?.let { it.string ?: it["message"]?.string }
        if (e != null) throw AgentError(e)
        if (!r.isOK || r.json?.get("ok")?.bool != true) throw AgentError("The computer answered with HTTP ${r.status}.")
        refreshPRs()
    }

    /** Asks the pane's agent to read the failed checks and fix them. */
    suspend fun fixCI(pr: HerdrPR, pane: HerdrPane) = prompt(pane, fixCIPrompt(pr))

    /** False when the answer wasn't a list of mutes. */
    private fun takeMutes(json: JsonValue?): Boolean {
        val list = json?.get("workspaces")?.array ?: return false
        muted = list.mapNotNull { it.string }.toSet()
        mutedTabs = json["tabs"]?.array?.mapNotNull { it.string }?.toSet()
        return true
    }

    suspend fun setMuted(workspace: HerdrWorkspace, on: Boolean) {
        // A folded workspace's others go with it (HerdrSnapshot.fold).
        for (id in workspace.ids) {
            if (id != workspace.id && (muted?.contains(id) == true) == on) continue
            val r = backend.put("/api/herdr/mutes", JsonValue.of("workspace" to id, "muted" to on))
            if (!r.isOK || !takeMutes(r.json)) throw AgentError("The computer answered with HTTP ${r.status}.")
        }
        // Its agents' notifications already in the shade go too.
        if (on) AgentNotifications.remove(this, snapshot.panes.filter { it.workspaceID == workspace.id }.map { it.id }.toSet())
    }

    /** Sets the folders [workspace] spans besides its own (PUT
     *  /api/herdr/workspace-dirs); the computer's Alma hands them to every
     *  agent started in it. Returns the list it kept; the snapshot that
     *  follows carries it too. */
    suspend fun setWorkspaceDirs(workspace: HerdrWorkspace, dirs: List<String>): List<String> {
        val r = backend.put("/api/herdr/workspace-dirs", JsonValue.of("workspace" to workspace.id, "dirs" to dirs))
        if (!r.isOK) {
            r.json?.get("error")?.get("message")?.string?.takeIf { it.isNotEmpty() }?.let { throw AgentError(it) }
            if (r.status == 404) throw AgentError("Update Alma on that computer to give a workspace more folders.")
            throw AgentError("The computer answered with HTTP ${r.status}.")
        }
        val out = r.json?.get("dirs")?.array.orEmpty().mapNotNull { it.string }
        val id = workspace.id
        snapshot = snapshot.copy(workspaces = snapshot.workspaces.map { if (it.id == id || id in it.also) it.copy(extraDirs = out) else it })
        return out
    }

    /** Turns [workspace]'s worktree on or off, or sets the branch its
     *  worktrees start from (PUT /api/herdr/worktree-settings); the
     *  computer's Alma remembers both. The switch moves at once and goes
     *  back if the computer refuses. */
    suspend fun setWorktree(workspace: HerdrWorkspace, on: Boolean? = null, base: String? = null): WorktreeSetting {
        val id = workspace.id
        fun put(w: WorktreeSetting) {
            snapshot = snapshot.copy(workspaces = snapshot.workspaces.map { if (it.id == id || id in it.also) it.copy(worktree = w) else it })
        }
        val was = snapshot.workspaces.firstOrNull { it.id == id || id in it.also }?.worktree
        if (was != null) put(WorktreeSetting(on ?: was.on, base?.trim() ?: was.base))
        val body = mutableListOf<Pair<String, Any?>>("workspace" to id)
        if (on != null) body += "on" to on
        if (base != null) body += "base" to base.trim()
        val r = try {
            backend.put("/api/herdr/worktree-settings", JsonValue.of(*body.toTypedArray()))
        } catch (e: Exception) {
            if (was != null) put(was)
            throw e
        }
        if (!r.isOK) {
            if (was != null) put(was)
            r.json?.get("error")?.get("message")?.string?.takeIf { it.isNotEmpty() }?.let { throw AgentError(it) }
            if (r.status == 404) throw AgentError("Update Alma on that computer to give chats a worktree.")
            throw AgentError("The computer answered with HTTP ${r.status}.")
        }
        val got = WorktreeSetting.from(r.json)
        put(got)
        return got
    }

    suspend fun setMuted(tab: HerdrTab, on: Boolean) {
        val r = backend.put("/api/herdr/mutes", JsonValue.of("tab" to tab.id, "muted" to on))
        if (!r.isOK || !takeMutes(r.json) || mutedTabs == null) throw AgentError("The computer answered with HTTP ${r.status}.")
        if (on) AgentNotifications.remove(this, snapshot.panes(tab).map { it.id }.toSet())
    }

    private suspend fun loadAgents() {
        val seq = ++agentsSeq
        val r = try { backend.get("/api/herdr/agents") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (seq != agentsSeq || r == null || !r.isOK) return
        installed = r.json?.get("installed")?.array?.mapNotNull { it.string }?.toSet()?.takeIf { it.isNotEmpty() }
        accounts = r.json?.get("accounts")?.array?.mapNotNull(HerdrAccount::from).orEmpty()
    }

    /** Reads the installed agents again for a menu just opened, so one
     *  installed since shows without reconnecting. */
    fun refreshAgents() {
        if (available != true) return
        scope.launch { loadAgents() }
    }

    private suspend fun loadPins() {
        val seq = ++pinsSeq
        val r = try { backend.get("/api/herdr/pins") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (seq != pinsSeq) return
        // An older Mac answers 404, or its web app: no pins there.
        r?.takeIf { it.isOK }?.json?.let { takePins(it) }
    }

    private fun takePins(json: JsonValue?): Boolean {
        val tabs = json?.get("tabs")?.array ?: return false
        pinned = tabs.mapNotNull { it.string }.distinct()
        json["workspaces"]?.array?.let { ws ->
            pinnedWorkspaces = ws.mapNotNull { it.string }.distinct()
        }
        return true
    }

    fun isPinned(tab: HerdrTab): Boolean = pinned?.contains(tab.id) == true

    fun isWorkspacePinned(ws: HerdrWorkspace): Boolean {
        val list = pinnedWorkspaces ?: return false
        return ws.ids.any { it in list }
    }

    /** Pins the chat (last in Pinned) or unpins it. It shows at once; the
     *  Mac's answer, or its list read again after a failure, settles it. */
    fun setPinned(tab: HerdrTab, on: Boolean) {
        val prevTabs = pinned ?: return
        val prevWs = pinnedWorkspaces
        pinsSeq += 1
        pinned = when {
            on && tab.id in prevTabs -> prevTabs
            on -> prevTabs + tab.id
            else -> prevTabs - tab.id
        }
        putPins(JsonValue.of("tab" to tab.id, "pinned" to on), rollbackTabs = prevTabs, rollbackWs = prevWs)
    }

    /** Pins the workspace (last among pinned workspaces) or unpins it,
     *  including any folded legacy IDs in `ws.also`. */
    fun setWorkspacePinned(ws: HerdrWorkspace, on: Boolean) {
        val prevWs = pinnedWorkspaces ?: return
        val prevTabs = pinned
        val ids = ws.ids.toSet()
        if (on && prevWs.any { it in ids }) return
        val next = prevWs.filterNot { it in ids } + if (on) listOf(ws.id) else emptyList()
        pinsSeq += 1
        pinnedWorkspaces = next
        val body = if (!on && ws.also.isNotEmpty()) {
            JsonValue.of("workspaces" to next)
        } else {
            JsonValue.of("workspace" to ws.id, "pinned" to on)
        }
        putPins(body, rollbackTabs = prevTabs, rollbackWs = prevWs)
    }

    /** The pane a chat moved to, or null; a chat moved twice ends where it ended. */
    fun movedTo(pane: String): String? {
        val seen = HashSet<String>()
        var to = moves[pane]
        while (to != null && seen.add(to)) to = moves[to] ?: break
        return to
    }

    /** Notes a chat that moved into Herdr Core and moves its pin and mutes
     *  after it: the new tab takes the old one's place among the pins. */
    private fun takeMoved(m: HerdrMoved) {
        moves = moves + (m.fromPane to m.toPane)
        val nowWs = pinnedWorkspaces
        if (m.toWorkspace.isNotEmpty() && nowWs != null && m.fromWorkspace in nowWs) {
            val wsPins = nowWs.map { if (it == m.fromWorkspace) m.toWorkspace else it }.distinct()
            pinnedWorkspaces = wsPins
            putPins(JsonValue.of("workspaces" to wsPins))
        }
        if (m.toTab.isEmpty()) return
        val now = pinned
        val movedGroup = if (m.fromTab != m.toTab) groups?.get(m.fromTab) else null
        val movedLater = if (m.fromTab != m.toTab) later?.get(m.fromTab) else null
        val muteTab = mutedTabs?.contains(m.fromTab) == true && mutedTabs?.contains(m.toTab) != true
        val muteSpace = m.toWorkspace.isNotEmpty() && muted?.contains(m.fromWorkspace) == true && muted?.contains(m.toWorkspace) != true
        if (now != null && m.fromTab in now) {
            val pins = now.map { if (it == m.fromTab) m.toTab else it }.distinct()
            pinned = pins
            putPins(JsonValue.of("tabs" to pins))
        }
        if (movedGroup != null) {
            setTabGroup(m.toTab, movedGroup)
            setTabGroup(m.fromTab, null)
        }
        if (movedLater != null) {
            setLater(m.toTab, movedLater)
            setLater(m.fromTab, null)
        }
        if (!muteTab && !muteSpace) return
        scope.launch {
            try {
                if (muteTab) backend.put("/api/herdr/mutes", JsonValue.of("tab" to m.toTab, "muted" to true)).takeIf { it.isOK }?.let { takeMutes(it.json) }
                if (muteSpace) backend.put("/api/herdr/mutes", JsonValue.of("workspace" to m.toWorkspace, "muted" to true)).takeIf { it.isOK }?.let { takeMutes(it.json) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Throwable) {
            }
        }
    }

    /** Has the computer's Alma move every chat into Herdr Core, installing or
     *  starting Herdr Core first, or back into the herdr TUI. /ws/herdr says
     *  how it goes. */
    fun moveAll(way: HerdrMigration.Way) {
        val begun = (migration ?: HerdrMigration()).begun(way)
        migration = begun
        scope.launch {
            val message = try {
                val r = if (way == HerdrMigration.Way.Core) backend.post("/api/herdr/migrate", JsonValue.of())
                else backend.post("/api/herdr/move-to-tui", JsonValue.of("all" to true))
                if (r.isOK) {
                    r.json?.takeIf { it["type"]?.string == "migrate" }?.let { migration = HerdrMigration.from(it) }
                    return@launch
                }
                r.json?.get("error")?.get("message")?.string ?: "The computer answered with HTTP ${r.status}."
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                me.yetone.alma.support.ErrorText.of(e, e.toString())
            }
            migration = begun.failed(way, message)
        }
    }

    // A pin whose tab the snapshot lacks is only left out of Pinned, never
    // dropped: Herdr Core shows no tab until its terminals are back, so
    // pruning by snapshot unpinned every chat each time it restarted.

    private fun putPins(body: JsonValue, rollbackTabs: List<String>? = null, rollbackWs: List<String>? = null) {
        val seq = pinsSeq
        scope.launch {
            val r = try { backend.put("/api/herdr/pins", body) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            val json = r?.takeIf { it.isOK }?.json
            if (json?.get("tabs")?.array != null) {
                if (seq == pinsSeq) takePins(json)
            } else {
                // Immediate exact rollback so offline failures don't leave unpersisted pins.
                if (seq == pinsSeq) {
                    if (rollbackTabs != null) pinned = rollbackTabs
                    if (rollbackWs != null) pinnedWorkspaces = rollbackWs
                }
                loadPins()
            }
        }
    }

    private suspend fun loadGroups() {
        val seq = ++groupsSeq
        val r = try { backend.get("/api/herdr/groups") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (seq != groupsSeq) return
        r?.takeIf { it.isOK }?.json?.get("groups")?.obj?.let { takeGroups(it) }
    }

    private fun takeGroups(raw: Map<String, JsonValue>) {
        val next = LinkedHashMap<String, me.yetone.alma.chat.ThreadGroup>(raw.size)
        for ((tabId, value) in raw) {
            val tid = tabId.trim()
            val o = value.obj ?: continue
            val gid = o["id"]?.string?.trim().orEmpty()
            val gname = o["name"]?.string?.trim().orEmpty()
            if (tid.isNotEmpty() && gid.isNotEmpty() && gname.isNotEmpty()) {
                next[tid] = me.yetone.alma.chat.ThreadGroup(gid, gname)
            }
        }
        groups = next
    }

    fun setTabGroup(tabId: String, group: me.yetone.alma.chat.ThreadGroup?) {
        val prev = groups ?: return
        groupsSeq += 1
        groups = if (group != null) prev + (tabId to group) else prev - tabId
        val body = if (group != null) {
            JsonValue.of("tab" to tabId, "group" to JsonValue.of("id" to group.id, "name" to group.name))
        } else {
            JsonValue.of("tab" to tabId, "group" to null)
        }
        putGroups(body, rollback = prev)
    }

    fun renameGroup(groupId: String, name: String) {
        val prev = groups ?: return
        groupsSeq += 1
        groups = prev.mapValues { (_, g) -> if (g.id == groupId) g.copy(name = name) else g }
        putGroups(JsonValue.of("rename" to JsonValue.of("id" to groupId, "name" to name)), rollback = prev)
    }

    fun dissolveGroup(groupId: String) {
        val prev = groups ?: return
        groupsSeq += 1
        groups = prev.filterValues { it.id != groupId }
        putGroups(JsonValue.of("dissolve" to groupId), rollback = prev)
    }

    private fun putGroups(body: JsonValue, rollback: Map<String, me.yetone.alma.chat.ThreadGroup>? = null) {
        val seq = groupsSeq
        scope.launch {
            val r = try { backend.put("/api/herdr/groups", body) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            val obj = r?.takeIf { it.isOK }?.json?.get("groups")?.obj
            if (obj != null) {
                if (seq == groupsSeq) takeGroups(obj)
            } else {
                if (rollback != null && seq == groupsSeq) groups = rollback
                loadGroups()
            }
        }
    }

    private fun takeSmartCategories(json: JsonValue?) {
        if (json == null || json is JsonValue.Null) return
        smartCategories = me.yetone.alma.threads.SmartCategoriesState.from(json)
        smartCategoriesLoaded = true
    }

    suspend fun loadSmartCategories() {
        val seq = ++smartSeq
        val r = try { backend.get("/api/herdr/smart-categories") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (seq != smartSeq) return
        r?.takeIf { it.isOK }?.json?.let { takeSmartCategories(it) }
    }

    suspend fun classifySmartCategories(
        mode: String = "recluster",
        language: String = me.yetone.alma.threads.smartClassifyLanguageTag(),
    ) {
        smartSeq += 1
        smartCategories = smartCategories.copy(running = true, error = "", errorCode = "")
        val fields = mutableListOf<Pair<String, Any?>>("mode" to mode)
        if (language.isNotEmpty()) fields += "language" to language
        try {
            val r = backend.post("/api/herdr/smart-categories/classify", JsonValue.of(*fields.toTypedArray()))
            if (r.isOK && r.json != null) {
                takeSmartCategories(r.json)
            } else {
                val msg = r.json?.get("error")?.let { it.string ?: it["message"]?.string }
                    ?: "The computer answered with HTTP ${r.status}."
                smartCategories = smartCategories.copy(running = false, error = msg, errorCode = "failed")
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            smartCategories = smartCategories.copy(
                running = false,
                error = me.yetone.alma.support.ErrorText.of(e, e.message ?: "Smart classification failed."),
                errorCode = "failed",
            )
        }
    }

    suspend fun assignSmartCategory(tabId: String, categoryId: String) {
        val seq = ++smartSeq
        val r = try {
            backend.put("/api/herdr/smart-categories", JsonValue.of("assign" to JsonValue.of("id" to tabId, "categoryId" to categoryId)))
        } catch (e: CancellationException) {
            throw e
        } catch (_: Throwable) {
            null
        }
        if (seq == smartSeq && r?.isOK == true) r.json?.let { takeSmartCategories(it) }
    }

    suspend fun renameSmartCategory(id: String, name: String) {
        val trimmed = name.trim()
        if (trimmed.isEmpty()) return
        val seq = ++smartSeq
        val r = try {
            backend.put("/api/herdr/smart-categories", JsonValue.of("rename" to JsonValue.of("id" to id, "name" to trimmed)))
        } catch (e: CancellationException) {
            throw e
        } catch (_: Throwable) {
            null
        }
        if (seq == smartSeq && r?.isOK == true) r.json?.let { takeSmartCategories(it) }
    }

    suspend fun removeSmartCategory(id: String) {
        val seq = ++smartSeq
        val r = try {
            backend.put("/api/herdr/smart-categories", JsonValue.of("remove" to JsonValue.of("id" to id)))
        } catch (e: CancellationException) {
            throw e
        } catch (_: Throwable) {
            null
        }
        if (seq == smartSeq && r?.isOK == true) r.json?.let { takeSmartCategories(it) }
    }

    private suspend fun loadLater() {
        val seq = ++laterSeq
        val r = try { backend.get("/api/herdr/later") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (seq != laterSeq) return
        r?.takeIf { it.isOK }?.json?.let { takeLater(it) }
    }

    private fun takeLater(json: JsonValue?): Boolean {
        later = tabDates(json) ?: return false
        return true
    }

    /** The host's map of tabs to unix ms. */
    private fun tabDates(json: JsonValue?): Map<String, java.time.Instant>? {
        val raw = json?.get("tabs")?.obj ?: return null
        val next = LinkedHashMap<String, java.time.Instant>(raw.size)
        for ((tabId, value) in raw) {
            val tid = tabId.trim()
            val ms = value.double?.takeIf { it.isFinite() && it > 0.0 } ?: continue
            if (tid.isNotEmpty()) next[tid] = java.time.Instant.ofEpochMilli(kotlin.math.round(ms).toLong())
        }
        return next
    }

    fun setLater(tabId: String, until: java.time.Instant?) {
        val prev = later ?: return
        laterSeq += 1
        later = if (until != null) prev + (tabId to until) else prev - tabId
        // Put off, it is Done no longer: the host does the same.
        val marked = until != null && doneTabs?.containsKey(tabId) == true
        if (marked) {
            doneSeq += 1
            doneTabs = doneTabs.orEmpty() - tabId
        }
        val body = if (until != null) {
            JsonValue.of("tab" to tabId, "until" to until.toEpochMilli())
        } else {
            JsonValue.of("tab" to tabId, "until" to null)
        }
        putLater(body, rollback = prev, marked = marked)
    }

    fun setAllLater(tabs: Map<String, java.time.Instant>) {
        val prev = later ?: return
        laterSeq += 1
        later = tabs
        val map = LinkedHashMap<String, Long>(tabs.size)
        for ((k, v) in tabs) if (k.isNotBlank()) map[k] = v.toEpochMilli()
        putLater(JsonValue.of("tabs" to map), rollback = prev)
    }

    private fun putLater(body: JsonValue, rollback: Map<String, java.time.Instant>? = null, marked: Boolean = false) {
        val seq = laterSeq
        scope.launch {
            val r = try { backend.put("/api/herdr/later", body) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            val json = r?.takeIf { it.isOK }?.json
            if (json?.get("tabs")?.obj != null) {
                if (seq == laterSeq) takeLater(json)
            } else {
                if (rollback != null && seq == laterSeq) later = rollback
                loadLater()
                if (marked) loadDone()
            }
        }
    }

    private suspend fun loadDone() {
        val seq = ++doneSeq
        val r = try { backend.get("/api/herdr/done") } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (seq != doneSeq) return
        r?.takeIf { it.isOK }?.json?.let { takeDone(it) }
    }

    private fun takeDone(json: JsonValue?): Boolean {
        doneTabs = tabDates(json) ?: return false
        return true
    }

    /** Dev only: the stand-in computer keeps these marks. */
    internal fun devDone(tabs: Map<String, java.time.Instant>) { doneTabs = tabs }

    /** Marks a chat Done on the computer, or puts it back in the list. `at`
     *  gives back a mark it had before (an undo). A chat marked Done is put
     *  off no longer. The computer won't take one that works or asks. */
    suspend fun setDone(tabId: String, done: Boolean, at: java.time.Instant? = null) {
        val prev = doneTabs
        val put = later?.get(tabId)
        val seq = ++doneSeq
        doneTabs = if (done) prev.orEmpty() + (tabId to (at ?: java.time.Instant.now())) else prev.orEmpty() - tabId
        if (done && put != null) {
            laterSeq += 1
            later = later.orEmpty() - tabId
        }
        try {
            val r = backend.put("/api/herdr/done", JsonValue.of("tab" to tabId, "done" to (if (done && at != null) at.toEpochMilli() else done)))
            val json = r.json
            if (!r.isOK || json?.get("tabs")?.obj == null) {
                if (json?.get("error")?.get("code")?.string == "busy") throw AgentError(L10n.tr("This chat isn't finished yet"))
                throw AgentError(L10n.tr("The computer answered with HTTP ${r.status}."))
            }
            if (seq == doneSeq) takeDone(json)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (seq == doneSeq) doneTabs = prev
            if (done && put != null) later = later.orEmpty() + (tabId to put)
            loadDone()
            if (done && put != null) loadLater()
            throw e
        }
    }

    // Archived chats

    /** How many chats the computer keeps archived; null from an Alma that
     *  doesn't archive them. */
    var archivedCount by mutableStateOf<Int?>(null); private set
    /** The archived chats and when they are archived, once the archived
     *  page has asked. */
    var archive by mutableStateOf<HerdrArchive?>(null); private set
    /** The archived page is on screen: a change on the computer reloads it. */
    var archiveShown = false

    internal fun devArchived(n: Int) { archivedCount = n }

    private fun takeArchivedCount(n: Int) {
        archivedCount = n
        if (archiveShown) scope.launch { runCatching { loadArchive() } }
    }

    /** When the computer puts idle chats to sleep (HerdrSleepSetting.kt);
     *  null until Settings reads it, or from an Alma that doesn't sleep them. */
    var sleepSetting by mutableStateOf<HerdrSleepSetting?>(null); private set

    /** Reads the computer's sleep settings. */
    suspend fun loadSleepSetting() {
        val r = runCatching { backend.get("/api/herdr/archive") }.getOrNull() ?: return
        if (r.isOK) sleepSetting = HerdrSleepSetting.from(r.json)
    }

    /** Sets them by a choice; the row shows it at once, then what the
     *  computer kept, or what it had when it refused. */
    suspend fun setSleep(choice: Int) {
        val prev = sleepSetting ?: return
        if (choice == HerdrSleepSetting.TASKS_ONLY) return
        sleepSetting = prev.applying(choice)
        val r = runCatching { backend.put("/api/herdr/archive/settings", HerdrSleepSetting.change(choice)) }.getOrNull()
        sleepSetting = r?.takeIf { it.isOK }?.let { HerdrSleepSetting.from(it.json) } ?: prev
    }

    /** Reads the list and the settings again. */
    suspend fun loadArchive() {
        val seq = ++archiveSeq
        val r = backend.get("/api/herdr/archive")
        val next = HerdrArchive.from(r.json)
        if (!r.isOK || next == null) {
            if (r.status == 404 || (r.isOK && next == null)) throw AgentError("Update Alma on your computer to archive chats.")
            throw AgentError(archiveError(r.json) ?: "The computer answered with HTTP ${r.status}.")
        }
        if (seq != archiveSeq) return
        archive = next
        archivedCount = next.chats.size
    }

    /** The chats of `ids` whose messages hold every word of `query`
     *  (server-go/internal/herdr/archive_search.go). */
    suspend fun searchArchive(query: String, ids: List<String>): ArchiveHits = try {
        ArchiveHits.from(backend.post("/api/herdr/archive/search", JsonValue.of("q" to query, "ids" to ids)))
    } catch (e: CancellationException) {
        throw e
    } catch (_: Throwable) {
        ArchiveHits(unread = ArchiveHits.Unread.Failed)
    }

    /** Closes the chat's tab on the computer, kept to open again later. */
    suspend fun archiveChat(pane: HerdrPane) {
        val r = backend.post("/api/herdr/archive", JsonValue.of("pane" to pane.id))
        if (r.status == 404 && r.json?.get("error") == null) throw AgentError("Update Alma on your computer to archive chats.")
        archiveError(r.json)?.let { throw AgentError(it) }
        if (!r.isOK) throw AgentError("The computer answered with HTTP ${r.status}.")
    }

    /** Opens an archived chat again, in a new tab of its workspace. Returns
     *  its pane once the snapshot shows it (or after a few seconds). */
    suspend fun reopen(chat: ArchivedChat): String? {
        val r = backend.post("/api/herdr/archive/reopen", JsonValue.of("id" to chat.id))
        archiveError(r.json)?.let { throw AgentError(it) }
        if (!r.isOK) throw AgentError("The computer answered with HTTP ${r.status}.")
        archiveSeq += 1
        archive = archive?.let { a -> a.copy(chats = a.chats.filter { it.id != chat.id }) }
        archivedCount = archive?.chats?.size
        val paneID = r.json?.get("pane_id")?.string ?: return null
        for (i in 0 until 40) {
            if (snapshot.pane(paneID) != null) break
            delay(100)
        }
        return paneID
    }

    /** Takes a chat off the list; its session stays on the computer.
     *  Removes optimistically and restores the prior snapshot immediately on error. */
    suspend fun forget(chat: ArchivedChat) {
        val prevArchive = archive
        val prevCount = archivedCount
        archiveSeq += 1
        archive = archive?.let { a -> a.copy(chats = a.chats.filter { it.id != chat.id }) }
        archivedCount = archive?.chats?.size
        val r = try { backend.delete("/api/herdr/archive/" + queryEncode(chat.id)) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        if (r?.isOK != true) {
            archive = prevArchive
            archivedCount = prevCount
            runCatching { loadArchive() }
            throw AgentError(archiveError(r?.json) ?: if (r == null) "Lost touch with the computer." else "The computer answered with HTTP ${r.status}.")
        }
    }

    /** Forgets every chat of [chats] at once (Discord: 许浩然: a long archive
     *  was one row at a time). One DELETE each, as [forget]'s, so a computer
     *  on an older Alma takes it too. They leave the list at once; a failure
     *  reads the list back, so the ones still archived show again. */
    suspend fun forgetAll(chats: List<ArchivedChat>) {
        if (chats.isEmpty()) return
        val ids = chats.map { it.id }.toSet()
        archiveSeq += 1
        archive = archive?.let { a -> a.copy(chats = a.chats.filter { it.id !in ids }) }
        archivedCount = archive?.chats?.size
        var failed: String? = null
        for (chat in chats) {
            val r = try { backend.delete("/api/herdr/archive/" + queryEncode(chat.id)) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            if (r?.isOK != true) failed = archiveError(r?.json) ?: if (r == null) "Lost touch with the computer." else "The computer answered with HTTP ${r.status}."
        }
        if (failed != null) {
            runCatching { loadArchive() }
            throw AgentError(failed)
        }
    }

    fun isMuted(workspace: HerdrWorkspace): Boolean = workspace.ids.any { muted?.contains(it) == true }
    fun isMuted(tab: HerdrTab): Boolean = mutedTabs?.contains(tab.id) == true

    suspend fun rename(tab: HerdrTab, label: String) {
        rpc("tab.rename", mapOf("tab_id" to tab.id, "label" to label))
    }

    /** Renames a workspace, every herdr id it stands for. */
    suspend fun rename(workspace: HerdrWorkspace, label: String) {
        for (id in workspace.ids) rpc("workspace.rename", mapOf("workspace_id" to id, "label" to label))
    }

    /** Closes a workspace: its tabs close and their agents quit. */
    suspend fun close(workspace: HerdrWorkspace) {
        for (id in workspace.ids) rpc("workspace.close", mapOf("workspace_id" to id))
    }

    /** herdr drops a workspace whose last tab closes, so the next chat
     *  there meant making the workspace again (Discord: INNOKSADK). A plain
     *  terminal opens in its folder first and the workspace stays, as
     *  archiving its last chat already does. Closing that terminal, or any
     *  tab with no agent in it, opens no other: it had come back as a new
     *  Tab 1 each time it was closed (Discord: xiaoyumuxi). The workspace
     *  then stays with no tabs, until it is closed itself (keep_workspace;
     *  Discord: Ian). */
    suspend fun close(tab: HerdrTab) {
        keepWorkspaceParams(snapshot, tab)?.takeIf { tabRunsAgent(snapshot, tab.id) }?.let { keep ->
            try { rpc("tab.create", keep) } catch (e: CancellationException) { throw e } catch (_: Throwable) {}
        }
        rpc("tab.close", mapOf("tab_id" to tab.id, "keep_workspace" to true))
    }

    /** Moves a tab to `offset` among its workspace's tabs. The offset
     *  counts as a list's onMove counts it, before the tab is taken out,
     *  which is how herdr's tab.move counts too. The new order shows at
     *  once; a failed move is undone by the next snapshot. */
    suspend fun move(tab: HerdrTab, offset: Int) {
        snapshot = snapshot.copy(tabs = moving(tab.id, offset, snapshot.tabs, { it.id }) { it.workspaceID == tab.workspaceID })
        rpc("tab.move", mapOf("tab_id" to tab.id, "insert_index" to offset.toDouble()))
    }

    /** The same for a workspace among all of them. */
    suspend fun move(workspace: HerdrWorkspace, offset: Int) {
        snapshot = snapshot.copy(workspaces = moving(workspace.id, offset, snapshot.workspaces, { it.id }) { true })
        rpc("workspace.move", mapOf("workspace_id" to workspace.id, "insert_index" to offset.toDouble()))
    }

    /** Puts an image, or any file under `name`, on the computer the chat runs
     *  on; returns its path there. [machine] is the chat's workspace's: an
     *  agent on another computer can't open a file on this one, so every
     *  caller says which (postmortem/798). */
    suspend fun upload(data: ByteArray, mimeType: String, name: String?, machine: String?): String {
        val path = HerdrMedia.uploadPath(if (name != null) listOf("name" to name) else emptyList(), machine)
        val r = backend.request("POST", path, mapOf("content-type" to mimeType), data)
        val p = r.json?.get("path")?.string
        if (!r.isOK || p == null) {
            // An older Alma on the Mac takes images only.
            if (r.status == 415 && name != null) throw AgentError("Update Alma on your computer to send files.")
            throw AgentError(r.json?.get("error")?.string ?: "Upload failed (HTTP ${r.status}).")
        }
        return p
    }

    /** A file too big for one request through the relay (32 MiB a message)
     *  goes up in parts, appended in order on the computer. */
    suspend fun upload(file: java.io.File, mimeType: String, name: String, machine: String?): String {
        val part = 8 * 1024 * 1024
        val size = file.length()
        if (size <= part) return upload(withContext(Dispatchers.IO) { file.readBytes() }, mimeType, name, machine)
        val id = java.util.UUID.randomUUID().toString().uppercase()
        var offset = 0L
        java.io.RandomAccessFile(file, "r").use { raf ->
            while (offset < size) {
                val end = minOf(offset + part, size)
                val done = end == size
                val chunk = ByteArray((end - offset).toInt())
                withContext(Dispatchers.IO) {
                    raf.seek(offset)
                    raf.readFully(chunk)
                }
                val part1 = listOf("name" to name, "upload" to id, "offset" to offset.toString())
                val path = HerdrMedia.uploadPath(if (done) part1 + ("done" to "1") else part1, machine)
                val r = backend.request("POST", path, mapOf("content-type" to mimeType), chunk)
                if (!r.isOK) {
                    if (r.status == 415) throw AgentError("Update Alma on your computer to send files.")
                    throw AgentError(r.json?.get("error")?.string ?: "Upload failed (HTTP ${r.status}).")
                }
                if (done) return r.json?.get("path")?.string ?: throw AgentError("Upload failed.")
                // An older Alma saves each part as a file of its own.
                if (r.json?.get("received") == null) throw AgentError("Update Alma on your computer to send videos.")
                offset = end
            }
        }
        throw AgentError("Upload failed.")
    }

    companion object {
        internal var startRetryMs = 500L
        /** How long a lost link is waited out while the computer makes a new chat. */
        internal var launchRelinkMs = 300_000L
        internal var launchRetryMs = 1_000L
        internal var promptSettleMs = 30_000L
        internal var promptRetryMs = 500L
        /** How long a message from the field waits for an agent still starting. */
        internal var composerSettleMs = 8_000L

        /** `tab.create`'s params: a workspace whose worktree is on asks the
         *  computer's Alma for one (electron/herdr/worktree.ts), which makes
         *  it and opens the tab in it. */
        /** [progress]: the id the computer tells the worktree's steps to
         *  (worktree_progress); a computer before 0.4.2120 just makes it. */
        fun tabCreateParams(workspace: HerdrWorkspace, cwd: String?, worktree: Boolean, progress: String? = null): Map<String, Any?> {
            val params = mutableMapOf<String, Any?>("workspace_id" to workspace.id, "focus" to false)
            if (cwd != null) params["cwd"] = cwd
            if (worktree) params["worktree"] = if (progress != null) mapOf("progress" to progress) else true
            return params
        }

        /** A worktree's progress id: "wt-" and 16 hex digits. */
        fun worktreeProgressId(): String =
            "wt-" + java.util.UUID.randomUUID().toString().replace("-", "").take(16)

        /** How long a dropped socket may redial before the page says so. */
        const val DROP_GRACE_MS = 5_000L

        /** See [AgentsModel.chatGone]. */
        internal fun chatGone(connected: Boolean, live: Boolean, herdrOnline: Boolean, listed: Boolean): Boolean =
            connected && live && herdrOnline && !listed

        /** See [AgentsModel.chatClosed]. */
        internal fun chatClosed(gone: Boolean, snapshotAt: Long?, delivered: Long): Boolean =
            gone && (snapshotAt ?: Long.MIN_VALUE) >= delivered

        /** herdr is back from offline and what is held is offline's blank. */
        internal fun backOnlineBlank(wasOnline: Boolean, held: HerdrSnapshot): Boolean =
            !wasOnline && held.panes.isEmpty() && held.workspaces.isEmpty()
        fun fixCIPrompt(pr: HerdrPR): String =
            "The CI checks are failing on PR #${pr.number}. Find the failed run with `gh pr checks ${pr.number}` and read its log with `gh run view <run-id> --log-failed`, fix what broke, then commit and push to this branch."

        /** Finished agents not opened since, newest first. */
        internal fun doneUnread(snapshot: HerdrSnapshot, readDone: Set<String>, away: Set<String> = emptySet()): List<HerdrPane> =
            snapshot.panes
                .filter { it.agent != null && it.agentStatus == AgentStatus.Done && it.id !in readDone && it.tabID !in away }
                .sortedByDescending { it.lastActive ?: java.time.Instant.MIN }

        /** Needs You, then the finished chats not yet read: one pane a tab. */
        internal fun queue(needsYou: List<HerdrPane>, doneUnread: List<HerdrPane>): List<HerdrPane> {
            val seen = HashSet<String>()
            return (needsYou + doneUnread).filter { seen.add(it.tabID) }
        }

        /** `{hits: [{pane, snippet}]}` by pane, the first snippet each. */
        internal fun searchHits(json: JsonValue?): Map<String, String> {
            val hits = json?.get("hits")?.array ?: return emptyMap()
            val out = LinkedHashMap<String, String>()
            for (hit in hits) {
                val pane = hit["pane"]?.string ?: continue
                val snippet = hit["snippet"]?.string ?: continue
                if (pane !in out) out[pane] = snippet
            }
            return out
        }

        /** Needs You out of a snapshot: every question and the agents that
         *  quit, less a finished agent, what was handled and `away`, the
         *  chats marked Done: the host takes one out as soon as it asks. */
        internal fun waitingOnYou(snapshot: HerdrSnapshot, handled: Set<String>, away: Set<String> = emptySet()): List<HerdrPane> =
            snapshot.needsYou.filter { pane ->
                if (pane.agent != null && pane.agentStatus == AgentStatus.Done || pane.tabID in away) false
                else pane.attentionKey?.let { it !in handled } ?: true
            }

        /** What stays handled: a pane back at work, or gone, has news again
         *  next time it asks or quits. */
        internal fun stillHandled(handled: Set<String>, snapshot: HerdrSnapshot): Set<String> =
            handled intersect snapshot.panes.mapNotNull { it.attentionKey }.toSet()

        /** herdr's answer to a prompt for an agent it started but never saw
         *  become ready. */
        fun notReady(e: AgentError): Boolean =
            e.message.contains("is not an active named agent") || e.message.contains("unknown variant")

        /** herdr holds the agent as still starting: its output has not settled. */
        fun starting(e: AgentError): Boolean =
            e.code == "agent_not_ready" || ((e.code == "unavailable" || e.code == null) && "still starting" in e.message)

        /** herdr's answer to `agent.start` in a pane whose shell isn't at its
         *  prompt yet. */
        fun shellNotReady(e: AgentError): Boolean = e.message.contains("not an available shell")

        /** herdr's answer to a method it doesn't know, or an older Mac's to
         *  one it doesn't let the phone call. */
        fun lacksMethod(e: AgentError): Boolean =
            e.message.contains("unknown variant") || e.message.contains("not available from the phone")

        /** `items` with the one named `moved` put at `offset` among those that
         *  are `inGroup`, the rest left where they are. */
        fun <T> moving(moved: String, offset: Int, items: List<T>, id: (T) -> String, inGroup: (T) -> Boolean): List<T> {
            val group = items.filter(inGroup).toMutableList()
            val from = group.indexOfFirst { id(it) == moved }
            if (from < 0) return items
            val item = group.removeAt(from)
            group.add(minOf(maxOf(if (offset > from) offset - 1 else offset, 0), group.size), item)
            val next = group.iterator()
            return items.map { if (inGroup(it)) next.next() else it }
        }

        /** The first string found under `key` anywhere in a value. */
        private fun first(key: String, value: JsonValue): String? = when (value) {
            is JsonValue.Obj -> value.value[key]?.string ?: value.value.values.firstNotNullOfOrNull { first(key, it) }
            is JsonValue.Arr -> value.value.firstNotNullOfOrNull { first(key, it) }
            else -> null
        }
    }
}

/** One agent pane's conversation: a page of history, older pages on demand,
 *  and live items from /ws/herdr/chat. */
/** How long the computer may say a chat with messages has no conversation
 *  before they go. Its herdr read can miss the pane for a moment, and the
 *  agent's session can be unknown for a moment while herdr looks again; the
 *  chat emptied out each time. An agent that quit for real still clears it,
 *  a little later. */
internal const val CHAT_MISS_GRACE_MS = 10_000L

/** Whether a chat with messages keeps them through the error its latest
 *  read got, such errors having begun at [since]. A reading error and a pane
 *  the computer can't find say nothing about the session, so they never
 *  empty it; the rest do once they outlast CHAT_MISS_GRACE_MS. */
internal fun chatKeepsThrough(code: String, since: Long, now: Long, graceMs: Long = CHAT_MISS_GRACE_MS): Boolean =
    code == "read_failed" || code == "pane_not_found" || now - since < graceMs

class AgentChatModel(val paneID: String, private val cache: AgentCache? = null) {
    /** A send's words on their way from the composer to their bubble. */
    val flight = me.yetone.alma.design.SendFlight()
    /** The same bubble going on: into the queue, and out of it. */
    val handover = BubbleHandover()

    sealed class Phase {
        data object Loading : Phase()
        data object Ready : Phase()
        /** The pane has no transcript the app can read (another agent, or none yet). */
        data class Unavailable(val code: String) : Phase()
        data class Failed(val message: String) : Phase()
    }

    /** What the computer tried when it couldn't tell which session a pane is
     *  in (a Codex pane's `error.detail`), so the empty chat can say why. */
    data class SessionMiss(val cwd: String, val searched: List<String>, val thread: String?, val rivals: List<String>) {
        companion object {
            fun from(j: JsonValue?): SessionMiss? {
                val cwd = j?.get("cwd")?.string ?: return null
                return SessionMiss(
                    cwd,
                    j["searched"]?.array?.mapNotNull { it.string } ?: emptyList(),
                    j["thread"]?.string,
                    j["rivals"]?.array?.mapNotNull { it.string } ?: emptyList(),
                )
            }
        }
    }

    /** What was read of the transcript. */
    private var all by mutableStateOf<List<HerdrChatItem>>(emptyList())
    /** The message being sent again in place of itself, if one is. */
    private var redo by mutableStateOf<AgentRedo?>(null)
    /** The chat's rows: [all], less what a message sent again took away. */
    val items: List<HerdrChatItem> by derivedStateOf(referentialEqualityPolicy()) {
        val all = all
        val away = redo?.away(index, all.size)
        if (away == null) all else all.filterIndexed { i, _ -> i !in away }
    }
    var phase by mutableStateOf<Phase>(Phase.Loading); private set
    var miss by mutableStateOf<SessionMiss?>(null); private set
    var loadingOlder by mutableStateOf(false); private set
    /** Bumped when new items arrive at the bottom, so the view can follow. */
    var appendCount by mutableIntStateOf(0); private set
    /** Sent while the agent works, not taken in yet. */
    var queued by mutableStateOf<List<HerdrQueuedMessage>>(emptyList()); private set
    /** The session's latest todo list (from `/api/herdr/chat` and `/ws/herdr/chat` `todos`). */
    var todos by mutableStateOf<List<AgentPlan.Step>>(emptyList()); private set
    var hasServerTodos by mutableStateOf(false); private set
    /** Sent from the phone and shown at once, before the transcript or the
     *  queue has it: a slow tunnel must not make a sent message look lost. */
    var sending by mutableStateOf<List<HerdrChatItem>>(emptyList()); private set
    /** Those of [sending] that went out while others waited in the agent's
     *  queue: each is the last of these from the press of Send on, not a
     *  message of the chat that moves there a second later. */
    var asChip by mutableStateOf<Set<String>>(emptySet()); private set
    /** What a message of the transcript or the queue was shown as when it
     *  went out from here, by its id there: one message is one row from the
     *  press of Send on (postmortem/629). */
    var sentAs by mutableStateOf<Map<String, String>>(emptyMap()); private set
    /** The queue as the computer last said it. [queued] is less those the
     *  transcript has already: it says the one before the other. */
    private var saidQueued: List<HerdrQueuedMessage> = emptyList()
    /** Queued messages the transcript took in, which the queue may still have. */
    private var takenIn: List<HerdrTakenIn> = emptyList()
    /** Those of [queued] the queue has let go of and the transcript doesn't
     *  have yet, by their ids there, till when they are kept. */
    private var letGo: Map<String, Long> = emptyMap()
    private var letSeq = 0
    /** When what [takenIn] or [letGo] says is over: the page looks again then
     *  ([settleQueued]). */
    internal var unsettled by mutableStateOf<Long?>(null); private set
    /** The last row the chat held when each shown message was sent (by its
     *  id): a fresh page has the message only after that row. */
    private val sentAfter = HashMap<String, String>()
    /** The model and effort the session runs on; empty for other agents. */
    var settings by mutableStateOf(HerdrAgentSettings()); private set
    /** Bumped when the history starts over, so an older page asked for
     *  before it is dropped. */
    var generation by mutableIntStateOf(0); private set
    /** How many items at the front came from "Load earlier". The view lays
     *  those out lazily; the boundary never moves as new items arrive. */
    var olderCount by mutableIntStateOf(0); private set
    /** The pane moved to another session: the next load starts over. */
    private var mustReplace = true
    /** When the computer began saying, of a chat with messages on screen,
     *  that it has none (CHAT_MISS_GRACE_MS); 0 while it hasn't. */
    private var missSince = 0L
    /** The session [items] were last read from: [session] moves on before
     *  the next one's rows arrive. */
    private var shownSession: String? = null
    internal var missGraceMs: Long = CHAT_MISS_GRACE_MS
    internal var retryBaseMs: Long = 1_000L
    internal var retryMaxMs: Long = 5_000L
    internal var fastRetryBaseMs: Long = 250L
    internal var settleWindowMs: Long = 2_000L

    private enum class LoadOutcome { LOADED, MISSED, LINK_DROP }

    private fun backoffMs(base: Long, max: Long, attempt: Int): Long {
        if (attempt <= 0 || base >= max) return minOf(base, max)
        val factor = 1L shl minOf(attempt, 10)
        return if (base > max / factor) max else minOf(base * factor, max)
    }
    /** The session the items are from, as the computer said. */
    var session by mutableStateOf<String?>(null); private set
    /** Every message sent in the session, oldest first, as the computer
     *  lists them for the rail (`/api/herdr/chat/turns`); the loaded page
     *  holds only the latest. Null: not known (a Mac too old to list them,
     *  or the session changed since). */
    val turns: List<HerdrChatTurn>? by derivedStateOf(referentialEqualityPolicy()) {
        val all = listed
        // The list still has the messages a retry took away.
        val at = redo?.let { r -> all?.indexOfFirst { it.id == r.id } } ?: -1
        if (all == null || at < 0) all else {
            val shown = items.mapTo(HashSet()) { it.id }
            all.filterIndexed { i, t -> i < at || t.id in shown }
        }
    }
    private var listed by mutableStateOf<List<HerdrChatTurn>?>(null)
    /** The recaps Alma wrote of the session (AgentRecap.kt), oldest first;
     *  shown only while [session] is theirs. Never part of [items]: the
     *  transcript's paging and the rail don't see them. */
    var recaps by mutableStateOf<HerdrRecaps?>(null); private set

    /** Asks the computer for the chat's recaps: [make], to write one if one
     *  is due (it decides: idle long enough, something new since the last,
     *  no recap of Claude Code's own), or only to read those there are. At
     *  most once a minute a pane, one ask at a time. A computer too old to
     *  write them (404) is not asked again this run; anything else that
     *  isn't an answer leaves what is shown. */
    suspend fun loadRecaps(backend: Backend, make: Boolean = true) {
        if (!recapsSupported) return
        if (!recapThrottle.take(paneID)) return
        try {
            val r = try {
                if (make) backend.post("/api/herdr/recap", JsonValue.of("pane_id" to paneID))
                else backend.get("/api/herdr/recap?pane=${queryEncode(paneID)}")
            } catch (e: CancellationException) {
                throw e
            } catch (_: Throwable) {
                return
            }
            if (r.status == 404) {
                recapsSupported = false
                return
            }
            if (!r.isOK) return
            val got = HerdrRecaps.from(r.json) ?: return
            // Another session's, read while the pane moved on.
            if (!HerdrRecaps.sameSession(session, got.session)) return
            recaps = got
        } finally {
            recapThrottle.done(paneID)
        }
    }

    private var start by mutableStateOf(0L)
    private var end = 0L
    private var index = HashMap<String, Int>()

    val hasOlder: Boolean get() = start > 0

    /** The page last seen of this pane, if any: what the chat starts from
     *  until the computer answers. On its way from the disk until taken. */
    private var kept by mutableStateOf(cache?.page(paneID))

    /** Still reading what was kept: a moment too short for a spinner. */
    val opening: Boolean get() = kept != null

    /** Shows the kept page if it has been read. Main thread. */
    @OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
    fun takeKept() {
        val k = kept ?: return
        if (!k.isCompleted) return
        kept = null
        val page = k.getCompleted() ?: return
        if (all.isNotEmpty() || phase !is Phase.Loading) return
        replace(page.items)
        start = page.start
    }

    /** [takeKept], once it has been read. */
    suspend fun restore() {
        kept?.await()
        takeKept()
    }

    /** The model outlives its page, and a page built again starts its own
     *  loop while the old one's still runs: one loop reads at a time, and
     *  the next takes over when it ends. */
    private var running = false

    /** Runs on the main thread (the caller's composition scope). */
    suspend fun run(backend: Backend) {
        while (running) {
            if (!coroutineContext.isActive) return
            delay(150)
        }
        running = true
        missSince = 0L
        CoroutineScope(coroutineContext).launch { restore() }
        try {
            var failStreak = 0
            var fastStreak = 0
            while (coroutineContext.isActive) {
                val outcome = loadLatest(backend)
                // A new chat has no transcript until its first message: keep
                // asking, so what is sent next shows without leaving the chat.
                // An ask the link dropped is asked again soon, not after the
                // wait for a nudge: back from a lost link the chat sat on "No
                // conversation yet" for most of a minute with the agent at work.
                if (phase is Phase.Unavailable) {
                    failStreak = 0
                    fastStreak = 0
                    if (outcome != LoadOutcome.LINK_DROP) waitForNudge() else delay(retryBaseMs * 2)
                    continue
                }
                // A first load that failed (the tunnel still coming up) left
                // the page from the cache on screen: ending here froze the
                // chat on that old page while the agent went on.
                if (phase != Phase.Ready) {
                    fastStreak = 0
                    delay(retryBaseMs * 2)
                    continue
                }
                if (outcome != LoadOutcome.LOADED && mustReplace) {
                    val wait = backoffMs(retryBaseMs, retryMaxMs, failStreak)
                    failStreak += 1
                    fastStreak = 0
                    delay(wait)
                    continue
                }
                if (outcome == LoadOutcome.LOADED) {
                    failStreak = 0
                }
                val followStartNs = System.nanoTime()
                val changed = follow(backend)
                if ((System.nanoTime() - followStartNs) / 1_000_000L >= settleWindowMs) {
                    fastStreak = 0
                    failStreak = 0
                }
                if (changed) {
                    mustReplace = true
                }
                if (changed || mustReplace) {
                    if (outcome != LoadOutcome.LOADED) {
                        val wait = backoffMs(retryBaseMs, retryMaxMs, failStreak)
                        failStreak += 1
                        fastStreak = 0
                        delay(wait)
                        continue
                    }
                    if (fastStreak > 0) {
                        delay(backoffMs(fastRetryBaseMs, retryMaxMs, fastStreak - 1))
                    }
                    fastStreak += 1
                    continue
                }
                fastStreak = 0
                if (outcome != LoadOutcome.LOADED) {
                    val wait = backoffMs(retryBaseMs, retryMaxMs, failStreak)
                    failStreak += 1
                    delay(wait)
                } else {
                    delay(retryBaseMs)
                }
            }
        } finally {
            running = false
        }
    }

    private var nudges = 0
    @Volatile private var working = false

    /** Something about the pane changed (its session, its status, a message
     *  sent) that may mean a transcript now exists. */
    fun nudge() { nudges += 1 }

    /** Tracks whether the pane's agent is actively working so an unavailable
     *  chat retries promptly while its session/transcript is created. */
    fun setWorking(value: Boolean) {
        if (working == value) return
        working = value
        if (value) nudges += 1
    }

    /** The stream [follow] reads, while it does. */
    private var stream: BackendSocket? = null

    /** The chat was rewound (AgentRewind.kt): the agent goes on in a session
     *  cut before a message, so what's shown is read again from it, in
     *  place of the rows past the cut. Ends the stream on the old session. */
    fun startOver() {
        mustReplace = true
        nudge()
        val s = stream ?: return
        CoroutineScope(Dispatchers.IO).launch { runCatching { s.close() } }
    }

    /** Immediately restarts the live stream when the snapshot reports a
     *  different non-empty session for this pane than the model holds. */
    fun syncSession(id: String?) {
        val current = session
        if (id.isNullOrEmpty() || current == null || current == id) return
        startOver()
    }

    /** Waits for a nudge, or a while in case none comes, before asking the
     *  computer again; the snapshot already says when anything happens. */
    private suspend fun waitForNudge() {
        val seen = nudges
        val code = (phase as? Phase.Unavailable)?.code
        val steps = if (working && (code == "no_agent_session" || code == "transcript_not_found")) 4 else 30
        for (i in 0 until steps) {
            if (nudges != seen || !coroutineContext.isActive) break
            delay(500)
        }
        // The transcript file lands a moment after the status turns.
        if (nudges != seen) delay(400)
    }

    private fun chatPath(before: Long? = null, since: Long? = null, limit: Int = 60): String {
        var p = "/api/herdr/chat?pane=${queryEncode(paneID)}&limit=$limit"
        if (before != null) p += "&before=$before"
        if (since != null) p += "&since=$since"
        return p
    }

    /** Returns LOADED when a page was applied, LINK_DROP when the link dropped
     *  before the computer answered, and MISSED otherwise. */
    private suspend fun loadLatest(backend: Backend, allowSince: Boolean = true): LoadOutcome {
        try {
            // Holding the chat up to `end`, ask for everything after it: a
            // Mac that knows `since` answers with all that came meanwhile, so
            // nothing is skipped however long the link was down.
            val resume = allowSince && !mustReplace && all.isNotEmpty() && end > 0
            val r = backend.get(chatPath(since = if (resume) end else null))
            // A whole page is read off the main thread: opening a chat, its
            // page slid in while a few hundred KB of JSON were parsed there.
            val (json, page) = r.read {
                val page = HerdrChatPage.from(it?.get("page"))
                if (!resume && r.body.size >= HttpResponse.READ_HERE_MAX) page?.readAhead()
                it to page
            }
            // The answer goes over the kept page, never under it.
            restore()
            val code = json?.get("error")?.get("code")?.string
            if (code != null) {
                // A chat with messages on screen keeps them through a miss
                // that may be a moment's (chatKeepsThrough): emptied at
                // once, the whole conversation vanished for a herdr read
                // that timed out on the computer.
                if (all.isNotEmpty()) {
                    if (code == "read_failed" || code == "pane_not_found") return LoadOutcome.MISSED
                    val now = System.currentTimeMillis()
                    if (missSince == 0L) missSince = now
                    if (chatKeepsThrough(code, missSince, now, missGraceMs)) return LoadOutcome.MISSED
                }
                // No conversation now (the agent quit, or a new one hasn't
                // written yet): what comes next is another session's, not
                // more of this one.
                if (code != "read_failed") {
                    mustReplace = true
                    session = null
                    hasServerTodos = false
                    todos = emptyList()
                    listed = null
                    // The next session's first message shows on its own,
                    // not under the last session's talk.
                    if (all.isNotEmpty()) {
                        replace(emptyList())
                        olderCount = 0
                        start = 0L
                        end = 0L
                        generation += 1
                    }
                }
                miss = SessionMiss.from(json?.get("error")?.get("detail"))
                phase = Phase.Unavailable(code)
                return LoadOutcome.MISSED
            }
            if (page == null) {
                if (all.isEmpty()) phase = Phase.Failed("The computer answered with HTTP ${r.status}.")
                return LoadOutcome.MISSED
            }
            val incomingSession = json?.get("session_id")?.string?.takeIf { it.isNotEmpty() }
            val sessionChanged = incomingSession != null && session != null && session != incomingSession
            val shrank = end > 0L && page.end < end
            // A `since=` request asks for a delta after `end`, never a full
            // page: if the session changed meanwhile, the file shrank/was replaced,
            // `startOver()` ran in flight, too many rows arrived, or an empty gap
            // came back, re-fetch the latest full page once without `since`.
            if (resume && (mustReplace || sessionChanged || shrank || page.items.size > LIVE_MAX || (end > 0L && page.start > end && page.items.isEmpty()))) {
                if (sessionChanged) {
                    session = incomingSession
                    listed = null
                }
                mustReplace = true
                return loadLatest(backend, allowSince = false)
            }
            // Another session than the one shown, though no stream said so
            // (the link dropped while the pane moved on): merged, the new
            // session's page sat below the old one's whole talk.
            incomingSession?.let { id ->
                if (session != null && session != id) {
                    mustReplace = true
                    listed = null
                }
                session = id
            }
            // More arrived while the link was down than one page holds: the
            // page starts past what was followed, and merging it left the
            // messages between out with nothing to show they were missing.
            // Start over from the page, the older ones a scroll up.
            val gap = all.isNotEmpty() && end > 0 && page.start > end
            val replaced = mustReplace || all.isEmpty() || gap || shrank
            // The session on screen read back with nothing in it: its file is
            // being written over (an agent compacting its context). Taken at
            // once, the whole conversation went, and the page was blank until
            // the next read. Asked again shortly; what stays empty is empty.
            if (replaced && page.items.isEmpty() && all.isNotEmpty() && session != null && session == shownSession) {
                val now = System.currentTimeMillis()
                if (missSince == 0L) missSince = now
                if (chatKeepsThrough("empty_page", missSince, now, missGraceMs)) {
                    mustReplace = true
                    return LoadOutcome.MISSED
                }
            }
            if (replaced) {
                replace(page.items)
                if (gap) appendCount += 1
                olderCount = 0
                start = page.start
                // Another session is another file: following it from the old
                // file's offset replayed its history at the bottom of the chat.
                end = page.end
                generation += 1
                mustReplace = false
            } else {
                // A link that dropped and came back: what is on screen stays,
                // and what arrived meanwhile joins it.
                val before = all.size
                val list = all.toMutableList()
                for (item in page.items) upsert(list, item)
                all = list
                if (all.size != before) appendCount += 1
                end = maxOf(end, page.end)
            }
            shownSession = session
            applyQueued(HerdrQueuedMessage.list(json?.get("queued")), fresh = replaced)
            val parsedTodos = AgentPlan.parse(json?.get("todos"))
            hasServerTodos = parsedTodos != null
            if (parsedTodos != null) {
                todos = parsedTodos
            } else {
                val extracted = AgentPlan.extract(page.items)
                if (extracted != null) {
                    todos = extracted
                } else if (replaced) {
                    todos = emptyList()
                }
            }
            settings = HerdrAgentSettings.from(json?.get("settings"))
            phase = Phase.Ready
            missSince = 0L
            // A `since=` response is only a delta (often empty when idle);
            // saving it would overwrite the cached full page with an empty one.
            if (!resume || gap) {
                json?.get("page")?.let { cache?.save(it, paneID) }
            }
            return LoadOutcome.LOADED
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            // The link dropped: the connection banner says so and `run`
            // loads again on the next link; the chat keeps loading.
            if (e.isLinkDrop) {
                missSince = 0L
                return LoadOutcome.LINK_DROP
            }
            if (all.isEmpty()) phase = Phase.Failed(me.yetone.alma.support.ErrorText.of(e, "Couldn't load the chat."))
            return LoadOutcome.MISSED
        }
    }

    /** A live event, with the messages it brings. */
    private fun readEvent(text: String): Pair<JsonValue?, List<HerdrChatItem>> {
        val j = JsonValue.parse(text)
        return j to (if (j?.get("type")?.string == "items") j["items"]?.array.orEmpty().mapNotNull { HerdrChatItem.from(it) } else emptyList())
    }

    private companion object {
        /** How long a sent message is shown before the transcript or the queue has it. */
        const val SENT_HOLD_MS = 20_000L
        /** Max rows accepted from a `since=` resume delta before fetching the latest full page. */
        const val LIVE_MAX = 200
        /** Across the chat's openings: leaving and coming back within the
         *  minute doesn't ask again. */
        val recapThrottle = RecapThrottle()
        /** False once the computer said it has no recaps route (an older Alma). */
        @Volatile var recapsSupported = true
        const val CHAT_SILENCE_LIMIT_MS = 30_000L
        const val CHAT_UNTICKED_SILENCE_LIMIT_MS = 90_000L
    }

    /** Follows the transcript until the socket closes. Returns true when the
     *  pane moved to another session and the history must be reloaded. */
    private suspend fun follow(backend: Backend): Boolean {
        val s = try {
            backend.socket("/ws/herdr/chat?pane=${queryEncode(paneID)}&from=$end")
        } catch (e: CancellationException) {
            throw e
        } catch (_: Throwable) {
            return false
        }
        // A Mac that ticks says something every 10s. Over the relay a stream
        // whose far side is gone stays open and silent (the tunnel's
        // heartbeat only reaches the relay), and the chat stopped showing new
        // messages: past this much silence it is dropped, and the reload
        // fills in what came meanwhile.
        var ticks = false
        stream = s
        try {
            while (true) {
                // A stream that never ticked: a Mac too old to tick, or one
                // whose far side was gone from the start (the Mac restarted
                // under it). Given longer, then reopened all the same.
                val limit = if (ticks) CHAT_SILENCE_LIMIT_MS else CHAT_UNTICKED_SILENCE_LIMIT_MS
                val next = withTimeoutOrNull(limit) { s.messages.receiveCatching() } ?: return false
                val m = next.getOrNull() ?: return false
                if (!coroutineContext.isActive) return false
                val text = (m as? SocketMessage.Text)?.text ?: continue
                val (j, fresh) = if (text.length < HttpResponse.READ_HERE_MAX) readEvent(text) else withContext(Dispatchers.Default) { readEvent(text) }
                if (j == null) continue
                when (j["type"]?.string) {
                    "tick" -> {
                        missSince = 0L
                        ticks = true
                        // File shrank/replaced under us, or the Mac has read further than this stream delivered.
                        val e = j["end"]?.double?.toLong()
                        if (e != null) {
                            if (end > 0L && e < end) return true
                            if (e > end) return false
                        }
                    }
                    "items" -> {
                        missSince = 0L
                        val list = all.toMutableList()
                        for (item in fresh) upsert(list, item)
                        all = list
                        j["end"]?.double?.let { end = it.toLong() }
                        if (fresh.isNotEmpty()) {
                            appendCount += 1
                            AgentPlan.extract(fresh)?.let { todos = it }
                        }
                    }
                    "todos" -> {
                        missSince = 0L
                        hasServerTodos = true
                        todos = AgentPlan.parse(j["todos"]) ?: emptyList()
                    }
                    "queued" -> {
                        missSince = 0L
                        applyQueued(HerdrQueuedMessage.list(j["queued"]))
                    }
                    "settings" -> {
                        missSince = 0L
                        settings = HerdrAgentSettings.from(j["settings"])
                    }
                    "step_summary" -> {
                        missSince = 0L
                        me.yetone.alma.chat.ToolGroupSummaryStore.applyJson(j["segment_key"]?.string, j["summaries"])
                    }
                    "session_changed" -> return true
                }
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Throwable) {
        } finally {
            if (stream === s) stream = null
            withContext(NonCancellable + Dispatchers.IO) { runCatching { s.close() } }
        }
        return false
    }

    suspend fun resolveStepSummaries(backend: Backend, groups: List<AgentChatGroup>, working: Boolean, pollScope: CoroutineScope? = null) {
        me.yetone.alma.chat.ToolGroupSummaryStore.resolveHerdr(
            backend = backend,
            paneId = paneID,
            sessionId = session,
            groups = groups,
            working = working,
            pollScope = pollScope,
        )
    }

    /** Asks the computer for every message of the session ([turns]). A
     *  Mac that doesn't list them (an error, or no such route) leaves the
     *  rail to the loaded messages; a dropped link keeps what was known. */
    suspend fun loadTurns(backend: Backend) {
        val asked = session
        val list = try {
            backend.get("/api/herdr/chat/turns?pane=${queryEncode(paneID)}")
                .read { j -> j?.get("turns")?.array?.mapNotNull { HerdrChatTurn.from(it) } }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Throwable) {
            return
        }
        // Another session's list, read while the pane moved on.
        if (session != asked) return
        listed = list
    }

    /** The page before the first item held. False when it didn't come: one is
     *  on its way already, the link or the computer failed, or the pane moved
     *  to another session meanwhile. */
    suspend fun loadOlder(backend: Backend, limit: Int = 60): Boolean {
        if (!hasOlder || loadingOlder) return false
        loadingOlder = true
        val asked = generation
        try {
            val r = try { backend.get(chatPath(before = start, limit = limit)) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            val page = r?.read { HerdrChatPage.from(it?.get("page")) } ?: return false
            // The pane moved to another session meanwhile: this page is the old one's.
            if (asked != generation) return false
            // Each id once: a row twice in a lazy list's keys crashes it, and
            // a page can overlap what is already here.
            val seen = HashSet(index.keys)
            val fresh = page.items.filter { seen.add(it.id) }
            // Nothing new on it is still a page, if there is less left before it.
            val further = page.start < start
            start = page.start
            if (fresh.isEmpty()) return further
            replace(fresh + all)
            olderCount += fresh.size
            if (!hasServerTodos && todos.isEmpty()) {
                AgentPlan.extract(fresh)?.let { todos = it }
            }
            return true
        } finally {
            loadingOlder = false
        }
    }

    /**
     * Loads earlier pages (up to 400 items each, matching `/api/herdr/chat`)
     * until [id] is loaded or history runs out, committing all fetched pages
     * once so the list does not rebuild on every page.
     */
    suspend fun loadUntil(id: String, backend: Backend, maxPages: Int = 100): Boolean {
        if (index.containsKey(id)) return true
        while (loadingOlder && coroutineContext.isActive && !index.containsKey(id)) {
            delay(50)
        }
        if (index.containsKey(id)) return true
        if (!hasOlder || !coroutineContext.isActive) return false
        loadingOlder = true
        val asked = generation
        var cursor = start
        val seen = HashSet(index.keys)
        val chunks = ArrayList<List<HerdrChatItem>>()
        try {
            var pages = 0
            while (pages < maxPages && cursor > 0 && coroutineContext.isActive) {
                pages += 1
                val r = try { backend.get(chatPath(before = cursor, limit = 400)) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
                val page = r?.read { HerdrChatPage.from(it?.get("page")) } ?: break
                if (asked != generation) break
                val fresh = page.items.filter { seen.add(it.id) }
                if (fresh.isNotEmpty()) chunks.add(fresh)
                val next = page.start
                if (fresh.any { it.id == id }) {
                    cursor = next
                    break
                }
                if (next >= cursor) {
                    cursor = next
                    break
                }
                cursor = next
            }
            if (asked == generation) {
                if (cursor < start) start = cursor
                if (chunks.isNotEmpty()) {
                    val currentSeen = HashSet(index.keys)
                    val prepended = ArrayList<HerdrChatItem>()
                    for (c in chunks.asReversed()) {
                        for (item in c) if (currentSeen.add(item.id)) prepended.add(item)
                    }
                    if (prepended.isNotEmpty()) {
                        replace(prepended + all)
                        olderCount += prepended.size
                    }
                }
            }
        } finally {
            loadingOlder = false
        }
        return index.containsKey(id)
    }

    /** What waits over the composer: the agent's queue, and after it what was
     *  just sent to join it. */
    val waiting: List<HerdrQueuedMessage>
        get() = if (asChip.isEmpty()) queued else queued + sending.filter { it.id in asChip }.map { HerdrQueuedMessage(it.id, it.text ?: "") }

    /** What is shown as sent among the messages. */
    val chatSending: List<HerdrChatItem>
        get() {
            val away = redo?.takeIf { it.waits }?.before.orEmpty()
            return if (asChip.isEmpty() && away.isEmpty()) sending else sending.filter { it.id !in asChip && it.id !in away }
        }

    /** The one bubble a waiting message is, whatever the agent calls it. */
    fun chipKey(id: String): String = sentAs[id] ?: id

    /** What waits, as the stack over the composer shows it. */
    val chips: List<QueuedChip> get() = waiting.map { QueuedChip(chipKey(it.id), it.text) }

    /** The computer says [list] is what waits. [fresh]: the conversation was
     *  read anew with it, so it has what the queue let go of. */
    internal fun applyQueued(list: List<HerdrQueuedMessage>, now: Long = nowMs(), fresh: Boolean = false) {
        saidQueued = list
        // The queue is empty a moment before its words are here: what waits
        // stays until then, or they would be nowhere.
        if (takingBack && !fresh) return
        val (told, taken) = herdrUntaken(list, takenIn, now)
        takenIn = taken
        val was = queued
        val keys = was.map { chipKey(it.id) }
        val pairs = herdrPaired(was, told, sending.map { herdrSendKey(it.text) })
        val next = told.toMutableList()
        val names = HashMap(sentAs)
        for (q in was) names.remove(q.id)
        // Said by its id, one message can have the id another had before it.
        told.forEachIndexed { j, q -> pairs[j]?.let { i -> if (keys[i] != q.id) names[q.id] = keys[i] else names.remove(q.id) } }
        val used = names.values.toHashSet()
        pairs.values.mapTo(used) { keys[it] }
        val left = if (fresh) emptyList() else (was.indices - pairs.values.toSet()).filter { letGo.getOrDefault(was[it].id, now + LET_MS) > now }
        val still = HashMap<String, Long>()
        for (i in left) {
            val old = was[i]
            val until = letGo[old.id]
            val id = if (until != null) old.id else "left-${letSeq++}"
            next.add(minOf(i, next.size), if (until != null) old else old.copy(id = id))
            still[id] = until ?: (now + LET_MS)
            names[id] = keys[i]
            used += keys[i]
        }
        val new = told.filterIndexed { j, _ -> j !in pairs }
        for (q in new) {
            names.remove(q.id)
            if (q.id in used) names[q.id] = "${q.id}#${letSeq++}"
        }
        letGo = still
        queued = next
        val here = next.mapTo(HashSet()) { it.id }
        sentAs = names.filterKeys { it in here || index.containsKey(it) }
        for (q in new) {
            val chips = asChip
            val id = arrived(q.id, AgentQueued.display(q.text)) ?: continue
            if (id in chips) continue
            handover.move(BubbleHandover.Spot(BubbleHandover.Place.Chat, id), BubbleHandover.Spot(BubbleHandover.Place.Queue, id), q.text, flight)
        }
        settleAt()
    }

    private fun settleAt() {
        unsettled = (takenIn.map { it.until } + letGo.values).minOrNull()
    }

    /** Looks at the queue again once what was kept from showing, or kept
     *  showing, no longer is. The page runs this anew with each [unsettled]. */
    internal suspend fun settleQueued() {
        val at = unsettled ?: return
        delay((at - nowMs()).coerceAtLeast(0) + 1)
        applyQueued(saidQueued)
    }

    /** The transcript has one of the queued messages: it is out of the queue
     *  now, whatever the computer still says of it for a moment, and its
     *  bubble comes from where it waited. False: it wasn't one of these. */
    private fun tookIn(item: HerdrChatItem): Boolean {
        if (queued.isEmpty()) return false
        val words = herdrSendKey(item.text)
        var i = queued.indexOfFirst { herdrSendKey(it.text) == words }
        val exact = i >= 0
        // Reworded, it is the one the queue has just let go of.
        if (!exact && letGo.isNotEmpty() && sending.none { herdrSendKey(it.text) == words }) i = queued.indexOfFirst { it.id in letGo }
        if (i < 0) return false
        val q = queued[i]
        val key = chipKey(q.id)
        // Several that waited are taken in as one message.
        val gone = if (exact) setOf(q.id) else setOf(q.id) + queued.filter { it.id in letGo && herdrSendKey(it.text) in words }.map { it.id }
        queued = queued.filter { it.id !in gone }
        sentAs = sentAs - gone + (item.id to key)
        if (q.id !in letGo) isOut(words, HerdrTakenIn.HOLD_MS)
        letGo = letGo - gone
        settleAt()
        leftQueue(key, item)
        return true
    }

    /** One of these words is out of the queue, whatever the computer still
     *  says of it for a moment. */
    private fun isOut(words: String, hold: Long) {
        val now = nowMs()
        val had = saidQueued.count { herdrSendKey(it.text) == words } - takenIn.count { it.words == words && it.until > now }
        // Said to be out already: the next with these words is a new one.
        if (had > 0) takenIn = takenIn + HerdrTakenIn(words, had, now + hold)
    }

    /** The agent is asked for its queue back (AgentQueueEdit.kt). */
    private var takingBack = false

    /** What waits stays on the page until [tookBack]. */
    fun takeBack() { takingBack = true }

    /** The agent answered. [gave]: the words are about to be the field's, and
     *  what waited goes there. */
    fun tookBack(gave: Boolean) {
        takingBack = false
        if (gave) {
            val back = queued.filter { it.id !in letGo }
            // Several come back as one: there is no one place each goes to.
            back.singleOrNull()?.let { handover.leave(BubbleHandover.Spot(BubbleHandover.Place.Queue, chipKey(it.id)), it.text, back = true, flight) }
            for (q in back) isOut(herdrSendKey(q.text), 3_000)
            queued = queued - back.toSet()
        }
        applyQueued(saidQueued)
    }

    private fun leftQueue(key: String, item: HerdrChatItem) {
        handover.move(BubbleHandover.Spot(BubbleHandover.Place.Queue, key), BubbleHandover.Spot(BubbleHandover.Place.Chat, key), item.text ?: "", flight)
    }

    private fun pruneSentAs() {
        if (sentAs.isEmpty()) return
        val here = queued.map { it.id }.toSet()
        val kept = sentAs.filterKeys { index.containsKey(it) || it in here }
        if (kept.size != sentAs.size) sentAs = kept
    }

    /** Takes [ids] off what is shown as sent. */
    private fun drop(ids: Set<String>) {
        sending = sending.filter { it.id !in ids }
        if (asChip.isNotEmpty()) asChip = asChip - ids
    }

    private fun nowMs(): Long = System.nanoTime() / 1_000_000

    /** What a `/model` or `/effort` just sent will make it, until the
     *  transcript says so itself. */
    fun assume(model: String? = null, effort: String? = null, modelProvider: String? = null) {
        settings = settings.copy(
            model = model ?: settings.model,
            effort = effort ?: settings.effort,
            modelProvider = if (model != null) modelProvider?.ifEmpty { null } else settings.modelProvider,
        )
    }

    /** The computer switches this chat's model itself (AgentLaunchCatalog.switch),
     *  so `/model <id>` needs no terminal. */
    var switchesModel by mutableStateOf(false)
        internal set

    /** The agent never took it: what was assumed for it goes back to how it
     *  was, unless something newer has been read since. */
    fun takeBack(assumed: HerdrAgentSettings, before: HerdrAgentSettings) {
        val now = settings
        val sameModel = now.model == assumed.model && now.modelProvider == assumed.modelProvider
        settings = now.copy(
            model = if (sameModel) before.model else now.model,
            modelProvider = if (sameModel) before.modelProvider else now.modelProvider,
            effort = if (now.effort == assumed.effort) before.effort else now.effort,
        )
    }

    /** Shows `text` as sent. Returns its id for `sent` or `unsend`. */
    fun send(text: String): String {
        val item = sendingItem(text)
        all.lastOrNull()?.id?.let { sentAfter[item.id] = it }
        if (!working) asked = item.time
        // A picture, a quote or a command isn't one of the queue's lines.
        val joins = (queued.isNotEmpty() || asChip.isNotEmpty()) && !text.startsWith("/") && BubbleHandover.words(text) != null
        sending = sending + item
        if (joins) asChip = asChip + item.id
        appendCount += 1
        return item.id
    }

    private fun sendingItem(
        text: String,
        id: String = "sending-" + java.util.UUID.randomUUID().toString(),
        time: java.time.Instant = java.time.Instant.now(),
    ) = HerdrChatItem(id = id, kind = HerdrChatItem.Kind.User, text = text, images = emptyList(), tool = null, queued = false, time = time)

    /** Takes the message [id] and what follows it off the chat, and shows
     *  [text] as sent in its place (AgentRedo.kt). Returns what it is shown
     *  as, for [wentBack], or [unsend] when the computer refused. */
    fun redo(id: String, text: String): String {
        val item = sendingItem(text)
        redo = AgentRedo(id, item.id, sending.mapTo(HashSet()) { it.id }, asked)
        index[id]?.let { at -> if (at > 0) sentAfter[item.id] = all[at - 1].id }
        asked = item.time
        if (text.isNotEmpty()) sending = sending + item
        appendCount += 1
        return item.id
    }

    /** The computer took the conversation back, and [text] is what goes to
     *  the agent now. */
    fun wentBack(pending: String, text: String, scope: CoroutineScope) {
        val r = redo?.takeIf { it.pending == pending } ?: return
        // What was sent before it went with the rest.
        drop(r.before)
        if (text.isNotEmpty()) {
            sending = if (sending.any { it.id == pending }) sending.map { if (it.id == pending) it.copy(text = text) else it } // as the computer has it
            else listOf(sendingItem(text, pending, asked ?: java.time.Instant.now())) + sending
        }
        // The cut transcript is read already: nothing is left to take away.
        val last = all.lastOrNull()?.id
        if (last == null || !index.containsKey(r.id)) {
            redo = null
            return
        }
        redo = r.copy(last = last)
        scope.launch {
            delay(redoForMs)
            if (redo?.pending == pending) redo = null
        }
    }

    /** How long what the computer took back stays away while the transcript
     *  still has it; tests shorten it. */
    internal var redoForMs: Long = 30_000L

    /** What the message being sent again is shown as. */
    val redoing: String? get() = redo?.pending

    /** The message shown as [id] can't have come yet. */
    private fun redoWaits(id: String): Boolean = redo?.let { it.waits && it.pending == id } ?: false

    /** The computer took it. It stays until the transcript or the queue
     *  shows it, or a while in case neither ever does (no transcript).
     *  While the chat is still waiting for its transcript it stays: a new
     *  chat's first message, sent just before the phone lost its link, went
     *  after 20s while the chat had not read the transcript yet, and the
     *  chat said "No conversation yet" under a working agent — the message
     *  looked lost. */
    fun sent(id: String, scope: CoroutineScope) {
        val hold = SENT_HOLD_MS
        scope.launch {
            val since = System.currentTimeMillis()
            do {
                delay(hold)
            } while (waitingForTranscript && System.currentTimeMillis() - since < hold * 90)
            drop(setOf(id))
        }
    }

    /** The chat has not read the transcript a message just sent will be in:
     *  its first load is still to come or failed, or the agent has not
     *  written its session yet. */
    val waitingForTranscript: Boolean
        get() = when (val p = phase) {
            Phase.Ready -> false
            Phase.Loading, is Phase.Failed -> true
            is Phase.Unavailable -> p.code == "transcript_not_found" || p.code == "no_agent_session"
        }

    /** The computer didn't take it. [back]: its words alone go back to the
     *  field, which is given them in the same turn. */
    fun unsend(id: String, back: Boolean = false) {
        // Nothing has changed there yet: the old message is in the chat
        // again, where this one stood.
        redo?.takeIf { it.waits && it.pending == id }?.let {
            asked = it.asked
            redo = null
            drop(setOf(id))
            return
        }
        sending.firstOrNull { it.id == id }?.let {
            val place = if (id in asChip) BubbleHandover.Place.Queue else BubbleHandover.Place.Chat
            handover.leave(BubbleHandover.Spot(place, id), it.text ?: "", back, flight)
        }
        drop(setOf(id))
    }

    /** When a message last went to the agent at rest. */
    private var asked: java.time.Instant? = null

    /** When the turn now at work was asked for. The agent is at work a
     *  moment before the transcript has the message that set it to work, and
     *  the last one there started the turn before: its age stood in the bar
     *  for that moment (5:10, then 0:01). */
    val turnAsked: java.time.Instant?
        get() = listOfNotNull(items.lastOrNull { it.kind == HerdrChatItem.Kind.User && !it.queued }?.time, asked).maxOrNull()

    /** The real message is here, as [id]: the one shown for it goes, and
     *  [sentAs] says it is the same. The transcript may have reworded it (a
     *  paste, a path), so failing a match the oldest one goes, unless it is
     *  one the agent had queued: that one is taken in, and what was sent
     *  since is still on its way. Returns what it was shown as. */
    private fun arrived(id: String, text: String?): String? {
        if (sending.isEmpty()) return null
        val key = herdrSendKey(text)
        var at = sending.indexOfFirst { herdrSendKey(it.text) == key && !redoWaits(it.id) }
        if (at < 0 && text != null && queued.none { it.id != id && herdrSendKey(it.text) == key }) at = sending.indexOfFirst { !redoWaits(it.id) }
        val was = sending.getOrNull(at)?.id ?: return null
        drop(setOf(was))
        sentAs = sentAs + (id to was)
        return was
    }

    /** A slash command's row is here. Only the bubble of that command goes:
     *  one typed on the computer says nothing of a message on its way. */
    private fun ran(item: HerdrChatItem) {
        sending.firstOrNull { herdrStandsFor(item, it.text) && !redoWaits(it.id) }?.let { drop(setOf(it.id)) }
    }

    private fun replace(rows: List<HerdrChatItem>) {
        val seen = HashSet<String>()
        val list = rows.filter { seen.add(it.id) }
        val m = HashMap<String, Int>()
        list.forEachIndexed { i, it -> m[it.id] = i }
        index = m
        all = list
        pruneSentAs()
        var taken: Set<String> = sentAs.keys
        redo?.takeIf { !it.waits }?.let { r ->
            // The transcript no longer has the old turn: there is nothing
            // left to take away. Until then its messages are the old ones.
            val away = r.away(m, list.size)
            if (away == null) redo = null else taken = taken + away.map { list[it].id }
        }
        if (sending.isNotEmpty()) {
            val had = herdrMatchedSends(sending.filter { !redoWaits(it.id) }, list, sentAfter, taken)
            if (had.isNotEmpty()) {
                // A command is a notice there, drawn another way.
                sentAs = sentAs + had.entries.filter { list[it.value].kind == HerdrChatItem.Kind.User }.associate { list[it.value].id to it.key }
                drop(had.keys)
            }
            sentAfter.keys.retainAll(sending.map { it.id }.toSet())
        }
    }

    private fun upsert(list: MutableList<HerdrChatItem>, item: HerdrChatItem) {
        val i = index[item.id]
        if (i != null) {
            list[i] = item
        } else {
            index[item.id] = list.size
            list.add(item)
            if (item.kind == HerdrChatItem.Kind.User) {
                // The queue's first: of the same words said twice, the one
                // that waited is the one taken in.
                val chips = asChip
                if (!tookIn(item)) arrived(item.id, item.text)?.let { if (it in chips) leftQueue(it, item) }
            } else if (item.command == "input") ran(item)
        }
    }
}

/** What a prompt's result means for the composer and the chat. Only a send
 *  that surely never reached the Mac goes back into the field: one that may
 *  have reached it, sent again by hand, would run twice. Port of
 *  HerdrSendOutcome (AgentsModel.swift). */
sealed class HerdrSendOutcome {
    data object Sent : HerdrSendOutcome()
    /** The link dropped under it and asking again found the Mac had it. */
    data object SentAfterDrop : HerdrSendOutcome()
    /** The link dropped after it went out and no new one came in time. */
    data object MaybeSent : HerdrSendOutcome()
    data class NotSent(val reason: String) : HerdrSendOutcome()

    val delivered: Boolean get() = this !is NotSent

    /** The quiet line under the field, for a send that went through a drop. */
    val notice: String? get() = when (this) {
        SentAfterDrop -> "The connection dropped; the message was delivered."
        MaybeSent -> "The connection dropped; the message may have reached the computer."
        else -> null
    }

    companion object {
        fun of(receipt: AgentsModel.PromptReceipt): HerdrSendOutcome = if (receipt.interrupted) SentAfterDrop else Sent
        fun of(error: Throwable): HerdrSendOutcome =
            if (error is DeliveryUnknown) MaybeSent
            else NotSent("Not sent; it's back in the field: ${me.yetone.alma.support.ErrorText.of(error, error.toString())}")

        /** As above for a command picked from a menu: nothing of it was in
         *  the field, so the reason is the computer's words alone. */
        fun ofPick(error: Throwable): HerdrSendOutcome =
            if (error is DeliveryUnknown) MaybeSent else NotSent(me.yetone.alma.support.ErrorText.of(error, error.toString()))
    }
}

private val sendKeySpaces = Regex("\\s+")
private val sendKeyUpload = Regex(
    """"[^"\n]*[\\/]herdr[\\/]uploads[\\/][^"\n]*\.(?:png|jpe?g|gif|webp|heic)"|[^\s"]*[\\/]herdr[\\/]uploads[\\/][^\s"]*\.(?:png|jpe?g|gif|webp|heic)""",
    RegexOption.IGNORE_CASE,
)
private val sendKeyPicture = Regex("""\[Image #\d+\]""")

/** A message as compared, however the agent wrote it down: Claude Code puts a
 *  paste (Alma sends anything of several lines as one) in `<pasted_content
 *  id="…">` tags, and a message of only pictures has `[Image #1]` where each
 *  path stood. Compared with those in, a page never had a new chat's pasted
 *  first message, and its sent bubble stayed under the real one for 20s —
 *  the message twice. (Up here, not in the class: a kept page's sent messages
 *  are compared in its `init`, where a property declared below is null.) */
internal fun herdrSendKey(text: String?): String {
    var s = AgentQueued.display(text ?: "")
    if ("uploads" in s) s = s.replace(sendKeyUpload, " [Image] ")
    if ("[Image #" in s) s = s.replace(sendKeyPicture, " [Image] ")
    return s.split(sendKeySpaces).filter { it.isNotEmpty() }.joinToString(" ")
}

/** The shown messages a fresh page doesn't have yet. A shown message is had
 *  by a user message of the same words after what the chat held when it was
 *  sent (anywhere in the page when it held nothing, or the page starts past
 *  it), each user message standing for one. Only the page's last 20 rows
 *  were read before: a new tab's first message, sent from the new-chat page,
 *  was at the top of the page the chat opened on minutes later, so its sent
 *  bubble stayed at the bottom under the agent's work — the message twice. */
internal fun herdrUnmatchedSends(sending: List<HerdrChatItem>, list: List<HerdrChatItem>, after: Map<String, String>): List<HerdrChatItem> {
    val had = herdrMatchedSends(sending, list, after)
    return if (had.isEmpty()) sending else sending.filter { it.id !in had }
}

/** Which of [list] each shown message is, by its id. [taken]: rows that
 *  stand for a message sent before. */
internal fun herdrMatchedSends(sending: List<HerdrChatItem>, list: List<HerdrChatItem>, after: Map<String, String>, taken: Set<String> = emptySet()): Map<String, Int> {
    val used = HashSet<Int>()
    val out = LinkedHashMap<String, Int>()
    for (s in sending) {
        val anchor = after[s.id]?.let { a -> list.indexOfFirst { it.id == a } } ?: -1
        val hit = (anchor + 1 until list.size).firstOrNull { i -> i !in used && list[i].id !in taken && herdrStandsFor(list[i], s.text) } ?: continue
        used.add(hit)
        out[s.id] = hit
    }
    return out
}

/** A queued message the transcript took in. By its words: agy counts its
 *  queue's ids from the front, so they are others once one has left. */
internal data class HerdrTakenIn(
    val words: String,
    /** How many with these words the queue had, this one among them. */
    val had: Int,
    /** When it counts as said again if it is still there. */
    val until: Long,
) {
    companion object { const val HOLD_MS = 1_000L }
}

/** How long a message the queue let go of stays where it waited: the agent
 *  writes that down first, and the message itself a moment later (Claude
 *  Code: 15 ms as a rule, a second at the worst). */
internal const val LET_MS = 600L

/** Which of [was] each of [list] is, by their places there. By its words
 *  before its id: agy's ids count from the front, so one message has the id
 *  another had a moment ago. [sent]: the words on their way there. */
internal fun herdrPaired(was: List<HerdrQueuedMessage>, list: List<HerdrQueuedMessage>, sent: List<String> = emptyList()): Map<Int, Int> {
    if (was.isEmpty() || list.isEmpty()) return emptyMap()
    val had = was.map { herdrSendKey(it.text) }
    val words = list.map { herdrSendKey(it.text) }
    val free = was.indices.toMutableSet()
    val out = HashMap<Int, Int>()
    fun pass(same: (Int, Int) -> Boolean) {
        for (j in list.indices) {
            if (j in out) continue
            val i = free.firstOrNull { same(it, j) } ?: continue
            free.remove(i)
            out[j] = i
        }
    }
    pass { i, j -> was[i].id == list[j].id && had[i] == words[j] }
    pass { i, j -> had[i] == words[j] }
    // Said another way: agy cuts a line short.
    pass { i, j -> was[i].id == list[j].id && words[j] !in sent }
    return out
}

/** [list] less those the transcript has already, and which of these the
 *  queue may go on having. */
internal fun herdrUntaken(list: List<HerdrQueuedMessage>, taken: List<HerdrTakenIn>, now: Long): Pair<List<HerdrQueuedMessage>, List<HerdrTakenIn>> {
    if (taken.isEmpty()) return list to emptyList()
    val words = list.map { herdrSendKey(it.text) }
    val still = taken.filter { t -> t.until > now && words.count { it == t.words } >= t.had }
    val out = HashSet<Int>()
    for (t in still) words.indices.firstOrNull { words[it] == t.words && it !in out }?.let { out.add(it) }
    return list.filterIndexed { i, _ -> i !in out } to still
}

/** Whether [item] is the transcript's own row of what the phone sent: a user
 *  message of the same words, or the slash command it was. A command is a
 *  notice there, so nothing took its sent bubble away and it showed twice
 *  until the hold ended; and a plugin's skill typed by its own name alone is
 *  recorded with its plugin's before it: "/hello" is "/demo:hello"
 *  (X: @JingDi21). As iOS's AgentChatModel.stands. */
internal fun herdrStandsFor(item: HerdrChatItem, sent: String?): Boolean {
    if (item.kind != HerdrChatItem.Kind.User && item.command != "input") return false
    val has = herdrSendKey(item.text)
    val said = herdrSendKey(sent)
    if (item.kind == HerdrChatItem.Kind.User) return has == said
    if (item.kind != HerdrChatItem.Kind.Notice || !said.startsWith("/")) return false
    if (has == said) return true
    val word = has.substringBefore(' ')
    if (!word.startsWith("/") || ':' !in word) return false
    return "/" + has.substringAfter(':') == said
}

/** A data: URL's picture (the workspace logos), null when it isn't one. */
internal fun dataImage(url: String): androidx.compose.ui.graphics.ImageBitmap? {
    if (!url.startsWith("data:")) return null
    val comma = url.indexOf(',').takeIf { it > 0 } ?: return null
    val bytes = try { android.util.Base64.decode(url.substring(comma + 1), android.util.Base64.DEFAULT) } catch (_: IllegalArgumentException) { return null }
    val bmp = android.graphics.BitmapFactory.decodeByteArray(bytes, 0, bytes.size) ?: return null
    return bmp.asImageBitmap()
}

/** Whether an agent runs in a pane of tab [id]. */
internal fun tabRunsAgent(snap: HerdrSnapshot, id: String): Boolean =
    snap.panes.any { it.tabID == id && !it.agent.isNullOrEmpty() }

/** The tab.create that keeps [tab]'s workspace once it closes; null when
 *  the workspace has another tab. */
internal fun keepWorkspaceParams(snap: HerdrSnapshot, tab: HerdrTab): Map<String, Any?>? {
    val wid = tab.workspaceID
    if (wid.isEmpty()) return null
    if (snap.tabs.any { it.workspaceID == wid && it.id != tab.id }) return null
    if (snap.panes.any { it.workspaceID == wid && it.tabID != tab.id }) return null
    val params = mutableMapOf<String, Any?>("workspace_id" to wid, "focus" to false)
    val cwd = snap.workspace(wid)?.folder?.takeIf { it.isNotEmpty() }
        ?: snap.panes.firstOrNull { it.tabID == tab.id && !it.cwd.isNullOrEmpty() }?.cwd
    cwd?.let { params["cwd"] = it }
    return params
}
