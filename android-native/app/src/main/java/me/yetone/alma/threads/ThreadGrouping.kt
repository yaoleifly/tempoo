// How threads fall into projects. Mirrors the desktop ProjectSidebar.

package me.yetone.alma.threads

import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.ThreadLabel
import me.yetone.alma.chat.Workspace
import me.yetone.alma.networking.ProjectThreadSort

object ThreadGrouping {
    const val UNCATEGORIZED = "__uncategorized__"

    data class Group(val id: String, val workspace: Workspace?, val threads: List<ChatThread>) {
        val title: String get() = workspace?.displayName ?: "No project"
        val isProject: Boolean get() = workspace != null
    }

    fun rootId(id: String, map: Map<String, Workspace>): String {
        var current = id
        val seen = HashSet<String>()
        while (true) {
            val parent = map[current]?.parentWorkspaceId ?: break
            if (!seen.add(current)) break
            current = parent
        }
        return current
    }

    // The last list's id map: every row asks for its project on each
    // render, and building the map per row made a long list slow.
    @Volatile private var mapCache: Pair<List<Workspace>, Map<String, Workspace>>? = null

    private fun byId(workspaces: List<Workspace>): Map<String, Workspace> {
        mapCache?.let { (of, map) -> if (of === workspaces) return map }
        return workspaces.associateBy { it.id }.also { mapCache = workspaces to it }
    }

    fun project(thread: ChatThread, workspaces: List<Workspace>): Workspace? {
        val wid = thread.workspaceId ?: return null
        val map = byId(workspaces)
        if (map[wid] == null) return null
        return map[rootId(wid, map)]
    }

    fun <T> ordered(items: List<T>, order: List<String>, id: (T) -> String, name: (T) -> String): List<T> {
        val rank = HashMap<String, Int>()
        order.forEachIndexed { i, s -> rank.putIfAbsent(s, i) }
        return items.sortedWith { a, b ->
            val x = rank[id(a)]
            val y = rank[id(b)]
            when {
                x != null && y != null -> x.compareTo(y)
                x != null -> -1
                y != null -> 1
                else -> String.CASE_INSENSITIVE_ORDER.compare(name(a), name(b))
            }
        }
    }

    /**
     * A project's threads: favorited ones first, then the rest, each part
     * newest first. A star pins a thread within its own project, as the
     * desktop sidebar does (src/lib/projectThreadOrder.ts).
     */
    fun projectOrdered(threads: List<ChatThread>, isFavorited: (ChatThread) -> Boolean = { it.isFavorited }): List<ChatThread> =
        threads.sortedWith(compareByDescending<ChatThread> { isFavorited(it) }.thenByDescending { it.updatedAt })

    /**
     * A project's chats in the order they were dragged to on the computer
     * (desktop z9_threadorder.go; Discord: zyd147_79408): chats the order
     * doesn't know (newer ones) lead, the starred ones first, then the last
     * created; the rest follow in the dragged order. A project never dragged
     * has no order, so all of its chats go by when they were created: never
     * by last use, or a reply would still move them (Discord: 毛丁).
     */
    fun dragOrdered(
        threads: List<ChatThread>, order: List<String>?,
        isFavorited: (ChatThread) -> Boolean = { it.isFavorited },
    ): List<ChatThread> {
        if (threads.size < 2) return threads
        val rank = HashMap<String, Int>()
        order?.forEachIndexed { i, id -> rank.putIfAbsent(id, i) }
        val (known, unknown) = threads.partition { rank.containsKey(it.id) }
        val fresh = unknown.sortedWith(compareByDescending<ChatThread> { isFavorited(it) }.thenByDescending { it.createdAt })
        return fresh + known.sortedBy { rank.getValue(it.id) }
    }

    /**
     * Non-empty groups, projects in `order` (then A→Z by name), "No project"
     * last. Threads inside a project are favorites first, then newest first;
     * "No project" is newest first.
     */
    fun groups(
        threads: List<ChatThread>, workspaces: List<Workspace>, order: List<String> = emptyList(),
        threadOrder: Map<String, List<String>> = emptyMap(),
        threadSort: ProjectThreadSort = ProjectThreadSort.Recent,
        /** The phone's sort (iOS's `sort:`): Recent drops starred-first
         *  everywhere; Pinned puts starred chats first in "No project" too. */
        sort: ChatSort? = null,
        isFavorited: (ChatThread) -> Boolean = { it.isFavorited },
    ): List<Group> {
        val pinnedFirst = sort != ChatSort.Recent
        val map = workspaces.associateBy { it.id }
        val buckets = LinkedHashMap<String, MutableList<ChatThread>>()
        for (t in threads) {
            val wid = t.workspaceId
            val key = if (wid != null && map[wid] != null) rootId(wid, map) else UNCATEGORIZED
            buckets.getOrPut(key) { mutableListOf() }.add(t)
        }
        var out = buckets.filterKeys { it != UNCATEGORIZED }.map { (k, ts) ->
            val ordered = if (pinnedFirst) projectOrdered(ts, isFavorited) else ts.sortedByDescending { it.updatedAt }
            val finalThreads = if (threadSort == ProjectThreadSort.Manual) dragOrdered(ordered, threadOrder[k]) { pinnedFirst && isFavorited(it) } else ordered
            Group(k, map[k], finalThreads)
        }
        out = ordered(out, order, { it.id }, { it.workspace?.name ?: "" })
        val rest = buckets[UNCATEGORIZED]
        if (!rest.isNullOrEmpty()) {
            val ordered = if (sort == ChatSort.Pinned) projectOrdered(rest, isFavorited) else rest.sortedByDescending { it.updatedAt }
            out = out + Group(UNCATEGORIZED, null, ordered)
        }
        return out
    }

    /** A group shows this many chats until "Show all" is tapped, as the
     *  desktop sidebar does (PROJECT_RECENT_THREAD_LIMIT in ProjectSidebar). */
    const val RECENT_LIMIT = 5

    /** How long a card shown in full stays so while a chat covers the
     *  list: back within it, the card is still open where you left it
     *  (Discord: Been); away longer, it folds back to the recent five. */
    const val REVEAL_HOLD_MS = 60_000L

    fun keepsRevealed(coveredAt: Long?, now: Long = System.currentTimeMillis()): Boolean =
        coveredAt == null || now - coveredAt <= REVEAL_HOLD_MS

    /** The chats a group card lists, and how many "Show all" would add.
     *  Folded, the first [RECENT_LIMIT] show, plus the open chat when it sits
     *  further down, so the page beside the list keeps its row. `hidden` is
     *  null when the group is too short to fold at all. Those in [keep]
     *  (they wait for you) stay out of the fold too. */
    fun folded(
        threads: List<ChatThread>,
        revealed: Boolean,
        openId: String?,
        limit: Int = RECENT_LIMIT,
        keep: Set<String> = emptySet(),
    ): Pair<List<ChatThread>, Int?> {
        if (threads.size <= limit) return threads to null
        if (revealed) return threads to threads.size - limit
        val shown = threads.take(limit).toMutableList()
        if (openId != null || keep.isNotEmpty()) {
            threads.subList(limit, threads.size).filterTo(shown) { it.id == openId || it.id in keep }
        }
        return shown to (threads.size - shown.size).takeIf { it > 0 }
    }

    /** One row in a Lead-nested list (depth 0 = top-level, 1..MAX_NEST_DEPTH = child);
     *  [kids] = how many chats nest right under it in the same list, [isLead] =
     *  one of them is a Lead's, which "fold a Lead's chats" folds: a routine's
     *  run you wrote in starts in sight. */
    data class NestedThread(val thread: ChatThread, val depth: Int, val kids: Int = 0, val isLead: Boolean = false)

    const val MAX_NEST_DEPTH = 4

    /** Places each thread whose [ChatThread.nestParentId] is present in [threads]
     *  right under that chat, indented by depth (cycle-safe). When no thread
     *  nests under another in [threads], the original order is preserved. */
    fun nested(threads: List<ChatThread>): List<NestedThread> {
        if (threads.size <= 1) return threads.map { NestedThread(it, 0) }
        val shown = threads.mapTo(HashSet(threads.size)) { it.id }
        val kidsOf = HashMap<String, MutableList<ChatThread>>()
        val top = ArrayList<ChatThread>(threads.size)
        for (t in threads) {
            val pid = t.nestParentId
            if (pid != null && pid != t.id && pid in shown) {
                kidsOf.getOrPut(pid) { mutableListOf() }.add(t)
            } else {
                top.add(t)
            }
        }
        if (kidsOf.isEmpty()) return threads.map { NestedThread(it, 0) }
        val out = ArrayList<NestedThread>(threads.size)
        val seen = HashSet<String>(threads.size)
        fun emit(t: ChatThread, depth: Int) {
            if (!seen.add(t.id)) return
            val kids = kidsOf[t.id].orEmpty()
            out.add(NestedThread(t, depth, kids.size, kids.any { it.leadParentId == t.id }))
            kids.forEach { emit(it, minOf(depth + 1, MAX_NEST_DEPTH)) }
        }
        top.forEach { emit(it, 0) }
        threads.forEach { if (it.id !in seen) emit(it, 0) }
        return out
    }

    /** [items] with the chats under each folded Lead left out, as the desktop
     *  sidebar's fold (lead_nest.go): the open chat and the Leads above it
     *  stay, so the page beside the list keeps its row; so do those in
     *  [kept], which wait for you. */
    fun foldLeads(items: List<NestedThread>, isFolded: (NestedThread) -> Boolean, openId: String?, kept: Set<String> = emptySet()): List<NestedThread> {
        if (items.none { it.kids > 0 }) return items
        val keep = HashSet<String>()
        if (openId != null) {
            val byId = items.associateBy { it.thread.id }
            var id: String? = openId
            while (id != null && byId.containsKey(id) && keep.add(id)) id = byId[id]?.thread?.nestParentId
        }
        keep += kept
        val out = ArrayList<NestedThread>(items.size)
        var foldedAt = -1
        for (it in items) {
            if (foldedAt >= 0 && it.depth <= foldedAt) foldedAt = -1
            if (foldedAt >= 0 && it.thread.id !in keep) continue
            out.add(it)
            if (foldedAt < 0 && it.kids > 0 && isFolded(it)) foldedAt = it.depth
        }
        return out
    }

    /** The desktop GTD sidebar's statuses, in its order (sidebar_gtd.go). */
    data class GtdStatus(val id: String, val title: String, val symbol: String)
    val GTD_STATUSES = listOf(
        GtdStatus("inbox", "Inbox", "tray"),
        GtdStatus("todo", "To Do", "list.bullet"),
        GtdStatus("in_progress", "In Progress", "clock"),
        GtdStatus("done", "Done", "checkmark.circle"),
        GtdStatus("archived", "Archived", "archivebox"),
    )
    /** A GTD section lists this many before "Show all", as the desktop's. */
    const val GTD_LIMIT = 20

    sealed interface GtdKind {
        data object Favorites : GtdKind
        data object Status : GtdKind
        data class Label(val color: String) : GtdKind
    }
    data class GtdSection(val id: String, val kind: GtdKind, val title: String, val symbol: String, val threads: List<ChatThread>)

    /** Effective GTD status in GTD view: persisted non-inbox statuses are always
     *  respected; an inbox thread that is actively generating, running a
     *  background subagent, actively leading, or a Lead child of an in_progress
     *  Lead surfaces under `in_progress`. */
    fun effectiveGtdStatus(
        thread: ChatThread,
        byId: Map<String, ChatThread>,
        activeLeadIds: Set<String> = emptySet(),
        memo: MutableMap<String, String> = HashMap(),
        subagentWorkingIds: Set<String> = emptySet(),
    ): String {
        memo[thread.id]?.let { return it }
        if (thread.gtdStatus != "inbox") {
            memo[thread.id] = thread.gtdStatus
            return thread.gtdStatus
        }
        if (thread.isGenerating || thread.id in subagentWorkingIds || thread.id in activeLeadIds) {
            memo[thread.id] = "in_progress"
            return "in_progress"
        }
        memo[thread.id] = "inbox" // cycle guard
        val pid = thread.leadParentId
        if (pid != null) {
            val parent = byId[pid]
            if (parent != null && effectiveGtdStatus(parent, byId, activeLeadIds, memo, subagentWorkingIds) == "in_progress") {
                memo[thread.id] = "in_progress"
                return "in_progress"
            }
        }
        return "inbox"
    }

    /** The GTD layout, as the desktop's GTD sidebar builds it (sbGtdBuild):
     *  Favorites (pinned ones by their order, then the rest newest first),
     *  each status that holds a chat (unset is Inbox), then every label in
     *  its order, empty or not. Chats in a section are newest first. */
    fun gtdSections(
        threads: List<ChatThread>,
        labels: List<ThreadLabel>,
        activeLeadIds: Set<String> = emptySet(),
        subagentWorkingIds: Set<String> = emptySet(),
        /** Pinned: starred chats first in each status and label, then
         *  newest; Recent: newest first. */
        sort: ChatSort = ChatSort.Recent,
        isFavorited: (ChatThread) -> Boolean = { it.isFavorited },
    ): List<GtdSection> {
        val newest = threads.sortedByDescending { it.updatedAt }
        // A stable sort: newest first within the starred and the rest.
        fun arranged(list: List<ChatThread>) = if (sort == ChatSort.Pinned) list.sortedByDescending { isFavorited(it) } else list
        val byId = newest.associateBy { it.id }
        val memo = HashMap<String, String>(newest.size)
        val out = mutableListOf<GtdSection>()
        val favs = newest.filter(isFavorited)
        if (favs.isNotEmpty()) {
            val pinnedFavs = favs.filter { it.isFavoritePinned }.sortedByDescending { it.favoritePinnedOrder }
            out += GtdSection("favorites", GtdKind.Favorites, "Favorites", "star.fill", pinnedFavs + favs.filter { !it.isFavoritePinned })
        }
        for (s in GTD_STATUSES) {
            val list = newest.filter { effectiveGtdStatus(it, byId, activeLeadIds, memo, subagentWorkingIds) == s.id }
            if (list.isNotEmpty()) out += GtdSection("status-${s.id}", GtdKind.Status, s.title, s.symbol, arranged(list))
        }
        for (l in labels.sortedBy { it.sortOrder }) {
            out += GtdSection("label-${l.id}", GtdKind.Label(l.color), l.name.ifEmpty { "Label" }, "tag.fill", arranged(newest.filter { l.id in it.labelIds }))
        }
        return out
    }

    fun pinned(threads: List<ChatThread>): List<ChatThread> =
        threads.filter { (it.sidebarPinSlot ?: 0) in 1..3 }.sortedBy { it.sidebarPinSlot ?: 0 }
}

/**
 * A project's chats filtered from its menu, as the desktop's project menu
 * does (sb_filter.go) and iOS (ProjectChatFilter): the chats never renamed
 * by hand, those waiting on the person (a permission or a question), those
 * with a reply not yet read. Ticked together they narrow. Kept per phone,
 * by project id, in the desktop's bits (Discord: Been).
 */
object ProjectChatFilter {
    const val UNRENAMED = 1
    const val WAITING = 2
    const val UNREAD = 4
    const val KEY = "alma.projectChatFilters"

    fun decode(raw: String?): Map<String, Int> {
        val obj = raw?.let { me.yetone.alma.support.JsonValue.parse(it) }?.obj ?: return emptyMap()
        return buildMap { for ((k, v) in obj) { val f = v.int ?: 0; if (f != 0) put(k, f) } }
    }

    fun encode(m: Map<String, Int>): String? {
        val plain = m.filterValues { it != 0 }
        if (plain.isEmpty()) return null
        return me.yetone.alma.support.JsonValue.wrap(plain).text
    }

    /** Whether a chat passes every filter in [f]. */
    fun matches(f: Int, t: ChatThread, waiting: Boolean, unread: Boolean): Boolean {
        if (f and UNRENAMED != 0 && t.titleByUser) return false
        if (f and WAITING != 0 && !waiting) return false
        if (f and UNREAD != 0 && !unread) return false
        return true
    }
}
