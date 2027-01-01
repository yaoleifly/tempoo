// Every paired computer's agents in one list (X: @Orz_C): the phone stays
// connected to each, and the agents page lists them together. The computer
// on screen keeps herdr's own ids; another computer's are scoped
// "@<pairing>/<id>", so the same tab id on two computers stays two rows,
// and a route says whose agent it opens. As AgentFleet.swift on iOS.

package me.yetone.alma.agents

import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope

object HerdrScope {
    /** An id as the merged list knows it: as is for the computer on screen. */
    fun scoped(id: String, scope: String?): String = if (scope == null) id else "@$scope/$id"

    /** Whose an id is (null: the computer on screen) and the computer's own id. */
    fun split(id: String): Pair<String?, String> {
        if (!id.startsWith("@")) return null to id
        val slash = id.indexOf('/')
        if (slash < 0) return null to id
        return id.substring(1, slash) to id.substring(slash + 1)
    }

    fun scopeOf(id: String): String? = split(id).first
    fun local(id: String): String = split(id).second
}

fun HerdrWorkspace.scoped(scope: String?): HerdrWorkspace =
    if (scope == null) this else copy(id = HerdrScope.scoped(id, scope), also = also.map { HerdrScope.scoped(it, scope) })

val HerdrWorkspace.local: HerdrWorkspace
    get() = copy(id = HerdrScope.local(id), also = also.map(HerdrScope::local))

fun HerdrTab.scoped(scope: String?): HerdrTab =
    if (scope == null) this else copy(id = HerdrScope.scoped(id, scope), workspaceID = HerdrScope.scoped(workspaceID, scope))

val HerdrTab.local: HerdrTab
    get() = copy(id = HerdrScope.local(id), workspaceID = HerdrScope.local(workspaceID))

fun HerdrPane.scoped(scope: String?): HerdrPane =
    if (scope == null) this
    else copy(id = HerdrScope.scoped(id, scope), workspaceID = HerdrScope.scoped(workspaceID, scope), tabID = HerdrScope.scoped(tabID, scope))

val HerdrPane.local: HerdrPane
    get() = copy(id = HerdrScope.local(id), workspaceID = HerdrScope.local(workspaceID), tabID = HerdrScope.local(tabID))

fun HerdrSnapshot.scoped(scope: String?): HerdrSnapshot =
    if (scope == null) this
    else copy(workspaces = workspaces.map { it.scoped(scope) }, tabs = tabs.map { it.scoped(scope) }, panes = panes.map { it.scoped(scope) })

/** Several computers' snapshots as one, each in its own scope, in order. */
fun mergedSnapshot(parts: List<Pair<String?, HerdrSnapshot>>): HerdrSnapshot {
    if (parts.size == 1) return parts[0].second.scoped(parts[0].first)
    val scoped = parts.map { (scope, s) -> s.scoped(scope) }
    return HerdrSnapshot(
        version = parts.firstOrNull()?.second?.version,
        workspaces = scoped.flatMap { it.workspaces },
        tabs = scoped.flatMap { it.tabs },
        panes = scoped.flatMap { it.panes },
    )
}

/** Without these panes, and without the tabs and workspaces that held nothing else. */
fun HerdrSnapshot.without(gone: Set<String>): HerdrSnapshot {
    if (gone.isEmpty() || panes.none { it.id in gone }) return this
    val touched = panes.filter { it.id in gone }.map { it.tabID }.toSet()
    val kept = panes.filter { it.id !in gone }
    val emptied = touched - kept.map { it.tabID }.toSet()
    if (emptied.isEmpty()) return copy(panes = kept)
    val lost = tabs.filter { it.id in emptied }.groupingBy { it.workspaceID }.eachCount()
    val keptTabs = tabs.filter { it.id !in emptied }
    val held = keptTabs.map { it.workspaceID }.toSet()
    val keptSpaces = workspaces.mapNotNull { w ->
        val n = lost[w.id] ?: return@mapNotNull w
        if (w.id !in held) null else w.copy(tabCount = maxOf(0, w.tabCount - n))
    }
    return copy(workspaces = keptSpaces, tabs = keptTabs, panes = kept)
}

/**
 * The agents of the computers the list shows, read as one: each read is the
 * computers' own, merged; each action goes to the computer the tab or pane is
 * on, with its own ids. Its names follow AgentsModel's, so the list reads
 * either.
 */
class AgentFleet(
    val members: List<Member>,
    /** Each computer's snapshot as the list last showed it, by member id: a
     *  list held under an open page reads these, never the live ones, so a
     *  herdr tick doesn't work it out again (PM-382). A member without one
     *  reads its live snapshot. */
    private val held: Map<String, HerdrSnapshot>? = null,
) {
    class Member(
        /** The pairing's id. */
        val id: String,
        val title: String,
        val model: AgentsModel,
        /** null for the computer on screen, whose ids stay as they are. */
        val scope: String?,
    )

    /** A computer's snapshot as this fleet reads it: held, else live. */
    fun snapshotOf(m: Member): HerdrSnapshot = held?.get(m.id) ?: m.model.snapshot

    /** Each computer's snapshot as read now, to hold. */
    fun snapshots(): Map<String, HerdrSnapshot> = members.associate { it.id to snapshotOf(it) }

    /**
     * Panes another listed computer serves as its own, by the ids the list
     * knows (X: @Orz_C). Computers whose Herdr Cores are connected to each
     * other (`hc machine add`) each list every terminal of the mesh, so a
     * phone paired with several showed one agent once per computer, under
     * different titles. A terminal is the same one where its core's id and
     * its address there agree (electron/herdr/core-ids.ts), never by its
     * title; the copy its own computer serves stays, and another computer's
     * copy shows while its own one isn't answering. As AgentFleet.swift.
     */
    val mirrored: Set<String> = run {
        if (members.size < 2) return@run emptySet()
        val own = HashMap<String, String>()
        for (m in members) {
            if (!(m.model.connected && m.model.live && m.model.herdrOnline)) continue
            for (p in snapshotOf(m).panes) {
                val k = p.meshKey ?: continue
                if (k.second) own[k.first] = m.id
            }
        }
        if (own.isEmpty()) return@run emptySet()
        buildSet {
            for (m in members) for (p in snapshotOf(m).panes) {
                val k = p.meshKey ?: continue
                if (k.second) continue
                val owner = own[k.first] ?: continue
                if (owner != m.id) add(HerdrScope.scoped(p.id, m.scope))
            }
        }
    }

    /** Every listed computer's workspaces, tabs and panes, in the members' order.
     *  Single local computer fast path avoids list allocation and mirror checks. */
    val snapshot: HerdrSnapshot =
        if (members.size == 1 && members[0].scope == null) snapshotOf(members[0])
        else mergedSnapshot(members.map { it.scope to snapshotOf(it) }).without(mirrored)

    /** More than one computer listed: each row says whose it is. */
    val many: Boolean get() = members.size > 1
    /** The one computer listed. */
    val single: Member? get() = members.singleOrNull()
    /** The computer on screen, when listed. */
    val here: Member? get() = members.firstOrNull { it.scope == null }
    /** The computer on screen, when listed; else the one listed. */
    val primary: Member? get() = here ?: single

    fun member(id: String): Member? {
        val scope = HerdrScope.scopeOf(id)
        return members.firstOrNull { it.scope == scope }
    }

    /** The computer's name for a row, when the list holds several. */
    fun computer(id: String): String? = if (many) member(id)?.title else null

    /** The machine tag shown on a project: its own remote `hc` machine, its
     *  paired computer when multiple computers are listed, or its paired
     *  computer when any workspace in `snapshot` runs on a remote `hc` machine. */
    fun machine(ws: HerdrWorkspace, snapshot: HerdrSnapshot): String? {
        ws.machine?.takeIf { it.isNotEmpty() }?.let { return it }
        if (many || snapshot.hasRemoteMachine) return member(ws.id)?.title
        return null
    }

    /** A workspace's single-line display name including its machine when
     *  multiple machines exist. */
    fun workspaceTitle(ws: HerdrWorkspace, snapshot: HerdrSnapshot): String {
        val m = machine(ws, snapshot)
        return if (m != null) "${ws.label} · $m" else ws.label
    }

    /** The computer isn't answering: its rows are last time's. */
    fun isOffline(id: String): Boolean {
        val m = member(id) ?: return false
        return !m.model.connected || !m.model.herdrOnline
    }

    val connected: Boolean get() = members.any { it.model.connected }
    val live: Boolean get() = members.any { it.model.live }
    val herdrOnline: Boolean get() = members.isEmpty() || members.any { it.model.herdrOnline }
    val herdrOfflineReason: String? get() = single?.model?.herdrOfflineReason
    val herdrSetup: HerdrSetup? get() = single?.model?.herdrSetup

    val needsYou: List<HerdrPane>
        // Stable: each computer's own order within an urgency.
        get() = members.flatMap { m -> snapshotOf(m).let { s -> AgentsModel.waitingOnYou(s, m.model.handled, m.model.putAwayDone(s)) }.map { it.scoped(m.scope) } }.filter { it.id !in mirrored }.sortedBy { it.urgency }

    val doneUnread: List<HerdrPane>
        get() = members.flatMap { m -> snapshotOf(m).let { s -> AgentsModel.doneUnread(s, m.model.readDone, m.model.putAwayDone(s)) }.map { it.scoped(m.scope) } }
            .filter { it.id !in mirrored }
            .sortedByDescending { it.lastActive ?: java.time.Instant.MIN }

    val handled: Set<String>
        get() = members.flatMap { m -> m.model.handled.map { HerdrScope.scoped(it, m.scope) } }.toSet()

    /** null when no computer listed keeps pins (older Alma everywhere). */
    val pinned: List<String>?
        get() {
            val keeping = members.filter { it.model.pinned != null }
            if (keeping.isEmpty()) return null
            return keeping.flatMap { m -> m.model.pinned.orEmpty().map { HerdrScope.scoped(it, m.scope) } }
        }

    /** null when no computer listed keeps synced Later (older Alma everywhere). */
    val later: Map<String, java.time.Instant>?
        get() {
            val keeping = members.filter { it.model.later != null }
            if (keeping.isEmpty()) return null
            return buildMap {
                for (m in keeping) {
                    for ((tabId, until) in m.model.later.orEmpty()) {
                        put(HerdrScope.scoped(tabId, m.scope), until)
                    }
                }
            }
        }

    fun keepsLater(tabID: String): Boolean = member(tabID)?.model?.later != null

    /** The chats marked Done, and when; null when no computer listed keeps
     *  them (older Alma everywhere). */
    val doneTabs: Map<String, java.time.Instant>?
        get() {
            val keeping = members.filter { it.model.doneTabs != null }
            if (keeping.isEmpty()) return null
            return buildMap {
                for (m in keeping) for ((tabId, at) in m.model.doneTabs.orEmpty()) put(HerdrScope.scoped(tabId, m.scope), at)
            }
        }

    /** Whether the computer of this tab keeps the chats marked Done. */
    fun keepsDone(tabID: String): Boolean = member(tabID)?.model?.doneTabs != null

    val swarmUnder: Map<String, String>
        get() = buildMap {
            for (m in members) for ((k, v) in AgentSwarmTeam.under(snapshotOf(m), m.model.swarms)) put(HerdrScope.scoped(k, m.scope), HerdrScope.scoped(v, m.scope))
        }

    /** Every computer's Alma leads, by the ids the list knows. */
    val almaLeads: List<AgentAlmaLead>
        get() = members.flatMap { m ->
            m.model.almaLeads.map { l ->
                if (m.scope == null) l
                else l.copy(id = HerdrScope.scoped(l.id, m.scope), panes = l.panes.map { HerdrScope.scoped(it, m.scope) }, here = false)
            }
        }

    val startable: List<AgentKind>
        get() {
            val all = members.flatMap { it.model.startable }.toSet()
            return AgentKind.entries.filter { it in all }.ifEmpty { AgentKind.entries }
        }

    fun startable(workspaceID: String): List<AgentKind> = member(workspaceID)?.model?.startable ?: startable

    /** Every computer's workspace logos, by the ids the list knows. */
    val workspaceIcons: Map<String, androidx.compose.ui.graphics.ImageBitmap>
        get() = members.flatMap { m -> m.model.workspaceIcons.map { (id, img) -> HerdrScope.scoped(id, m.scope) to img } }.toMap()

    /** Every muted space, as the list knows them; null where no computer mutes. */
    val muted: Set<String>?
        get() {
            val muting = members.filter { it.model.muted != null }
            if (muting.isEmpty()) return null
            return muting.flatMap { m -> m.model.muted.orEmpty().map { HerdrScope.scoped(it, m.scope) } }.toSet()
        }

    // Per row

    fun shownStatus(pane: HerdrPane): AgentStatus = member(pane.id)?.model?.shownStatus(pane.local) ?: pane.agentStatus

    fun isReadDone(tab: HerdrTab): Boolean {
        val m = member(tab.id) ?: return false
        return m.model.isReadDone(among = panesOf(m, tab))
    }

    /** A tab's panes on its own computer, in that computer's ids. */
    private fun panesOf(m: Member, tab: HerdrTab): List<HerdrPane> = snapshotOf(m).panes(tab.local)

    fun isMuted(tab: HerdrTab): Boolean = member(tab.id)?.model?.isMuted(tab.local) == true

    /** Mute state of a tab; null where its Alma mutes only spaces. */
    fun tabMuted(tab: HerdrTab): Boolean? = member(tab.id)?.model?.mutedTabs?.let { HerdrScope.local(tab.id) in it }

    /** Mute state of a space; null where its Alma can't mute. */
    fun spaceMuted(ws: HerdrWorkspace): Boolean? {
        val muted = member(ws.id)?.model?.muted ?: return null
        return ws.local.ids.any { it in muted }
    }

    /** Whether the computer of this tab keeps its pins. */
    fun keepsPins(tabID: String): Boolean = member(tabID)?.model?.pinned != null

    /** Whether the computer of this workspace keeps workspace pins. */
    fun keepsWorkspacePins(wsID: String): Boolean = member(wsID)?.model?.pinnedWorkspaces != null

    fun isPinned(tab: HerdrTab): Boolean = member(tab.id)?.model?.isPinned(tab.local) == true

    fun isWorkspacePinned(ws: HerdrWorkspace): Boolean = member(ws.id)?.model?.isWorkspacePinned(ws.local) == true

    /** Scoped pinned workspace IDs across every computer that keeps them; null if none do. */
    val pinnedWorkspaces: List<String>?
        get() {
            val keeping = members.filter { it.model.pinnedWorkspaces != null }
            if (keeping.isEmpty()) return null
            return keeping.flatMap { m -> m.model.pinnedWorkspaces.orEmpty().map { HerdrScope.scoped(it, m.scope) } }
        }

    /** The pull request a tab's folder is on, its pane as the list knows it. */
    fun pr(tab: HerdrTab): Pair<HerdrPR, HerdrPane>? {
        val m = member(tab.id) ?: return null
        val (pr, pane) = m.model.pr(among = panesOf(m, tab)) ?: return null
        return pr to pane.scoped(m.scope)
    }

    /** Whether a tab's work is in origin's default branch, from the computer it is on. */
    fun landed(tab: HerdrTab): HerdrLanded? {
        val m = member(tab.id) ?: return null
        return m.model.landed(among = panesOf(m, tab))
    }

    /** The computer a PR's pane is on, to merge it or fix its CI there. */
    fun prModel(pane: HerdrPane): AgentsModel? = member(pane.id)?.model

    /** A tab's goal and loop, and its computer's clock less the phone's. */
    fun goalLoop(tab: HerdrTab): Pair<HerdrGoalLoop, Long>? {
        val m = member(tab.id) ?: return null
        val d = m.model.goalLoop(among = panesOf(m, tab)) ?: return null
        return d to m.model.goalLoopSkew
    }

    suspend fun scheduleResume(pane: HerdrPane, sendAt: java.time.Instant, text: String? = null, reason: String = "usage_limit") {
        val m = member(pane.id) ?: return
        m.model.scheduleResume(pane.local, sendAt, text, reason)
    }

    suspend fun cancelScheduledResume(pane: HerdrPane) {
        val m = member(pane.id) ?: return
        m.model.cancelScheduledResume(pane.local)
    }

    suspend fun resumeNow(pane: HerdrPane, text: String? = null, sendPrompt: Boolean = true) {
        val m = member(pane.id) ?: return
        m.model.resumeNow(pane.local, text, sendPrompt)
    }

    // Archived chats

    /** How many chats every computer listed keeps archived; null when none archives. */
    val archivedCount: Int?
        get() {
            val counts = members.mapNotNull { it.model.archivedCount }
            return if (counts.isEmpty()) null else counts.sum()
        }

    /** Archived chats of a space (null: of every computer listed). */
    fun archivedCount(ws: HerdrWorkspace?): Int? {
        if (ws == null) return archivedCount
        val m = member(ws.id) ?: return null
        if (m.model.archivedCount == null) return null
        val local = ws.local
        return m.model.archive?.chats?.count { it.isIn(local, snapshotOf(m)) } ?: 0
    }

    /** Reads a space's computer's archived list, for its count. */
    suspend fun loadArchive(ws: HerdrWorkspace) {
        val m = member(ws.id) ?: return
        val total = m.model.archivedCount ?: return
        if (total <= 0 || m.model.archive?.chats?.size == total) return
        m.model.loadArchive()
    }

    /** Where every archived chat is listed: the one computer that has some,
     *  as its own page; else the computer on screen's. */
    val archiveRoute: String
        get() {
            val having = members.filter { (it.model.archivedCount ?: 0) > 0 }
            val scope = having.singleOrNull()?.scope ?: return AgentRoute.ARCHIVED
            return AgentRoute.ARCHIVED_PREFIX + HerdrScope.scoped("", scope)
        }

    /** The first space of each computer, with the computer's name, when the
     *  list holds several: where its heading goes. */
    fun computerHeads(spaces: List<HerdrWorkspace>): Map<String, String> {
        if (!many) return emptyMap()
        val seen = HashSet<String>()
        val out = HashMap<String, String>()
        for (ws in spaces) {
            if (seen.add(HerdrScope.scopeOf(ws.id) ?: "")) member(ws.id)?.let { out[ws.id] = it.title }
        }
        return out
    }

    /** Spaces grouped by computer, in the members' order, each computer's in
     *  the order given. */
    fun byComputer(spaces: List<HerdrWorkspace>): List<HerdrWorkspace> {
        if (!many) return spaces
        val rank = members.mapIndexed { i, m -> (m.scope ?: "") to i }.toMap()
        return spaces.withIndex().sortedWith(compareBy({ rank[HerdrScope.scopeOf(it.value.id) ?: ""] ?: 0 }, { it.index })).map { it.value }
    }

    // Actions, each on the computer it belongs to

    fun markHandled(pane: HerdrPane): String? {
        val m = member(pane.id) ?: return null
        return m.model.markHandled(pane.local)?.let { HerdrScope.scoped(it, m.scope) }
    }

    fun unmarkHandled(key: String) { member(key)?.model?.unmarkHandled(HerdrScope.local(key)) }

    fun setPinned(tab: HerdrTab, on: Boolean) { member(tab.id)?.model?.setPinned(tab.local, on) }

    fun setWorkspacePinned(ws: HerdrWorkspace, on: Boolean) { member(ws.id)?.model?.setWorkspacePinned(ws.local, on) }

    fun setLater(tab: HerdrTab, until: java.time.Instant?) {
        member(tab.id)?.model?.setLater(HerdrScope.local(tab.id), until)
    }

    suspend fun setDone(tab: HerdrTab, done: Boolean, at: java.time.Instant? = null) {
        member(tab.id)?.model?.setDone(HerdrScope.local(tab.id), done, at)
    }

    /** Whether the computer of this id is answering with its own snapshot:
     *  what the phone keeps about its tabs can be tidied. */
    fun isLive(id: String): Boolean {
        val m = member(id) ?: return false
        return m.model.live && m.model.herdrOnline
    }

    suspend fun setMuted(tab: HerdrTab, on: Boolean) { member(tab.id)?.model?.setMuted(tab.local, on) }
    suspend fun setMuted(ws: HerdrWorkspace, on: Boolean) { member(ws.id)?.model?.setMuted(ws.local, on) }
    suspend fun setWorkspaceDirs(ws: HerdrWorkspace, dirs: List<String>): List<String> =
        member(ws.id)?.model?.setWorkspaceDirs(ws.local, dirs) ?: throw AgentError("That computer isn't answering.")
    suspend fun setWorktree(ws: HerdrWorkspace, on: Boolean? = null, base: String? = null): WorktreeSetting =
        member(ws.id)?.model?.setWorktree(ws.local, on, base) ?: throw AgentError("That computer isn't answering.")
    suspend fun rename(tab: HerdrTab, label: String) { member(tab.id)?.model?.rename(tab.local, label) }
    suspend fun close(tab: HerdrTab) { member(tab.id)?.model?.close(tab.local) }
    suspend fun rename(ws: HerdrWorkspace, label: String) =
        member(ws.id)?.model?.rename(ws.local, label) ?: throw AgentError("That computer isn't connected.")
    suspend fun close(ws: HerdrWorkspace) =
        member(ws.id)?.model?.close(ws.local) ?: throw AgentError("That computer isn't connected.")
    suspend fun move(tab: HerdrTab, offset: Int) { member(tab.id)?.model?.move(tab.local, offset) }

    fun canArchive(id: String): Boolean = member(id)?.model?.archivedCount != null

    suspend fun archiveChat(pane: HerdrPane) { member(pane.id)?.model?.archiveChat(pane.local) }

    fun setPermissionMode(pane: HerdrPane, mode: String) {
        member(pane.id)?.model?.setPermissionMode(pane.local, mode)
    }

    fun isRestarting(paneID: String): Boolean =
        member(paneID)?.model?.restarts?.get(HerdrScope.local(paneID))?.running == true

    /** Starts an agent in a new tab of the workspace, on its computer; the
     *  new pane's id as the list knows it. */
    suspend fun newAgentTab(
        ws: HerdrWorkspace,
        cwd: String?,
        agent: AgentKind?,
        worktree: Boolean? = null,
        onStep: ((WorktreeStep) -> Unit)? = null,
    ): String? {
        val m = member(ws.id) ?: return null
        return m.model.newAgentTab(ws.local, cwd, agent, worktree, onStep)?.let { HerdrScope.scoped(it, m.scope) }
    }

    /** Starts an agent in a new tab of the workspace (optionally in a worktree),
     *  waits for it to launch, and delivers its first prompt. */
    suspend fun newAgentTabAndPrompt(
        ws: HerdrWorkspace,
        cwd: String?,
        agent: AgentKind?,
        worktree: Boolean,
        prompt: String,
        args: List<String> = emptyList(),
        permissionMode: String? = null,
        account: String? = null,
        onStep: ((WorktreeStep) -> Unit)? = null,
    ): CreatedTab? {
        val m = member(ws.id) ?: return null
        val out = m.model.newAgentTabAndPrompt(ws.local, cwd, agent, worktree, prompt, args, permissionMode, account, onStep) ?: return null
        return CreatedTab(HerdrScope.scoped(out.paneID, m.scope), out.promptError)
    }

    /** The further logins a new chat of [agent] in the workspace can start
     *  on: only in Herdr Core's workspaces on the computer itself. */
    fun accounts(ws: HerdrWorkspace, agent: AgentKind): List<HerdrAccount> {
        if (!ws.machine.isNullOrEmpty() || !HerdrScope.local(ws.id).startsWith("hc:")) return emptyList()
        return member(ws.id)?.model?.accounts?.filter { it.agent == agent.raw }.orEmpty()
    }

    /** What [agent] can be started on, on the workspace's computer. */
    suspend fun launchCatalog(ws: HerdrWorkspace, agent: AgentKind, cwd: String? = null, fast: Boolean = false): AgentLaunchCatalog? =
        member(ws.id)?.model?.launchCatalog(agent, cwd, fast)

    /** Slash commands for a lazy new chat tab before its pane exists. */
    suspend fun commands(ws: HerdrWorkspace, agent: AgentKind, cwd: String? = null): List<AgentCommand> =
        member(ws.id)?.model?.commands(agent.raw, cwd = cwd).orEmpty()

    /** The saved prompts of the workspace's computer. */
    suspend fun prompts(ws: HerdrWorkspace): List<me.yetone.alma.chat.PromptInfo>? =
        member(ws.id)?.model?.prompts()

    /** "@" subagents / "$" skills for a lazy new chat tab before its pane exists. */
    suspend fun mentions(ws: HerdrWorkspace, agent: AgentKind, cwd: String? = null): List<AgentCommand> =
        member(ws.id)?.model?.mentions(agent.raw, cwd = cwd).orEmpty()

    /** Saves follow-up text typed while a lazy worktree chat was being created,
     *  and its [blank] still selected. A draft the chat has by now is newer: it stays. */
    fun saveDraft(text: String, scopedPaneId: String, blank: me.yetone.alma.chat.FieldSelection?) {
        val (scope, local) = HerdrScope.split(scopedPaneId)
        val pid = scope ?: member(scopedPaneId)?.model?.pairingId
        if (AgentComposerDrafts.hasDraft(scopedPaneId, pid)) return
        AgentComposerDrafts.saveText(pid, local, text)
        if (blank != null) AgentComposerDrafts.giveBlank(pid, local, blank)
    }

    /** Uploads raw attachment bytes to the computer the workspace's chats run on. */
    suspend fun upload(data: ByteArray, mimeType: String, name: String?, ws: HerdrWorkspace): String {
        val m = member(ws.id) ?: throw AgentError("That computer isn't answering.")
        return m.model.upload(data, mimeType, name, ws.machine)
    }

    /** The same for a large local file (e.g. transcoded video). */
    suspend fun upload(file: java.io.File, mimeType: String, name: String, ws: HerdrWorkspace): String {
        val m = member(ws.id) ?: throw AgentError("That computer isn't answering.")
        return m.model.upload(file, mimeType, name, ws.machine)
    }

    fun kick() { for (m in members) m.model.kick() }
    fun refreshAgents() { for (m in members) m.model.refreshAgents() }

    // Smart Classification (merged across listed computers)

    val smartCategories: me.yetone.alma.threads.SmartCategoriesState
        get() {
            if (members.isEmpty()) return me.yetone.alma.threads.SmartCategoriesState.Empty
            if (members.size == 1 && members[0].scope == null) return members[0].model.smartCategories
            val cats = ArrayList<me.yetone.alma.threads.SmartCategory>()
            val asgs = LinkedHashMap<String, me.yetone.alma.threads.SmartAssignment>()
            var running = false
            var err = ""
            var errCode = ""
            var updatedAt = 0.0
            var model = ""
            for (m in members) {
                val st = m.model.smartCategories
                if (st.running) running = true
                if (err.isEmpty() && st.error.isNotEmpty()) {
                    err = st.error
                    errCode = st.errorCode
                }
                if (st.updatedAt > updatedAt) updatedAt = st.updatedAt
                if (model.isEmpty() && st.model.isNotEmpty()) model = st.model
                for (c in st.orderedCategories) {
                    val scopedId = HerdrScope.scoped(c.id, m.scope)
                    val title = if (many) "${c.name} · ${m.title}" else c.name
                    cats += c.copy(id = scopedId, name = title, order = cats.size)
                }
                for ((tid, a) in st.assignments) {
                    asgs[HerdrScope.scoped(tid, m.scope)] = a.copy(categoryId = HerdrScope.scoped(a.categoryId, m.scope))
                }
            }
            return me.yetone.alma.threads.SmartCategoriesState(
                categories = cats,
                assignments = asgs,
                updatedAt = updatedAt,
                model = model,
                running = running,
                error = err,
                errorCode = errCode,
            )
        }

    fun smartCategories(forTabId: String): List<me.yetone.alma.threads.SmartCategory> =
        member(forTabId)?.model?.smartCategories?.orderedCategories.orEmpty()

    fun smartCategoryId(forTabId: String): String? {
        val m = member(forTabId) ?: return null
        val local = HerdrScope.local(forTabId)
        val cid = m.model.smartCategories.assignments[local]?.categoryId ?: return null
        return if (m.model.smartCategories.categories.any { it.id == cid }) cid else null
    }

    suspend fun loadSmartCategories() = coroutineScope {
        for (m in members) async { m.model.loadSmartCategories() }
    }

    suspend fun classifySmartCategories(mode: String = "recluster") = coroutineScope {
        val lang = me.yetone.alma.threads.smartClassifyLanguageTag()
        for (m in members) {
            if (m.model.connected && m.model.herdrOnline) {
                async { m.model.classifySmartCategories(mode, lang) }
            }
        }
    }

    suspend fun assignSmartCategory(tab: HerdrTab, categoryId: String) {
        val m = member(tab.id) ?: return
        m.model.assignSmartCategory(HerdrScope.local(tab.id), categoryId)
    }

    suspend fun renameSmartCategory(scopedCategoryId: String, name: String) {
        val m = member(scopedCategoryId) ?: return
        m.model.renameSmartCategory(HerdrScope.local(scopedCategoryId), name)
    }

    suspend fun removeSmartCategory(scopedCategoryId: String) {
        val m = member(scopedCategoryId) ?: return
        m.model.removeSmartCategory(HerdrScope.local(scopedCategoryId))
    }

    /** The chats' own words, asked of every computer listed at once. */
    suspend fun searchChats(query: String): Map<String, String> = coroutineScope {
        val asks = members.map { m -> m.scope to async { m.model.searchChats(query) } }
        val out = LinkedHashMap<String, String>()
        for ((scope, ask) in asks) for ((k, v) in ask.await()) out.putIfAbsent(HerdrScope.scoped(k, scope), v)
        out
    }
}
