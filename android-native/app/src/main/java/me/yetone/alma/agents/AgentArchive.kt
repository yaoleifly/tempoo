// Archived chats: herdr tabs the user archived, kept so the same agent
// session opens again later. The computer never archives a chat by itself
// (postmortem/356): an idle one goes to sleep and keeps its tab.
// GET/PUT/POST/DELETE /api/herdr/archive…; the count rides /ws/herdr.

package me.yetone.alma.agents

import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.JsonValue

data class ArchivedChat(
    val id: String,
    /** ms since the epoch. */
    val archivedAt: Long,
    /** "manual", or "auto" from the old idle sweep (reopened asleep since). */
    val reason: String,
    val workspaceID: String,
    /** The workspace's label when it was archived. */
    val workspace: String,
    val folder: String?,
    /** The tab's own label, when it had one. */
    val tab: String,
    /** What the chat was about: its latest turn, else the terminal title. */
    val title: String,
    val agent: String,
    val session: String,
    val cwd: String?,
    val args: List<String>,
    val lastActiveAt: Long?,
) {
    /** The title, else the tab's name (not herdr's bare number), else the agent. */
    val displayName: String
        get() {
            title.trim().takeIf { it.isNotEmpty() }?.let { return it }
            val t = tab.trim()
            if (t.isNotEmpty() && !GENERIC_TAB.matches(t)) return t
            return AgentKind.entries.firstOrNull { it.raw == agent }?.title ?: agent
        }

    /** Whether it was in `ws`: by id, or by label when herdr no longer has
     *  that id. */
    fun isIn(ws: HerdrWorkspace, snapshot: HerdrSnapshot): Boolean {
        if (workspaceID.isNotEmpty() && workspaceID in ws.ids) return true
        return workspace.isNotEmpty() && workspace == ws.label &&
            (workspaceID.isEmpty() || snapshot.workspace(workspaceID) == null)
    }

    companion object {
        private val GENERIC_TAB = Regex("(?i)^(\\d+|tab \\d+)$")

        fun from(j: JsonValue?): ArchivedChat? {
            val o = j?.obj ?: return null
            val id = o["id"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return ArchivedChat(
                id = id,
                archivedAt = o["archived_at"]?.long ?: 0L,
                reason = o["reason"]?.string ?: "auto",
                workspaceID = o["workspace_id"]?.string ?: "",
                workspace = o["workspace"]?.string ?: "",
                folder = o["folder"]?.string,
                tab = o["tab"]?.string ?: "",
                title = o["title"]?.string ?: "",
                agent = o["agent"]?.string ?: "",
                session = o["session"]?.string ?: "",
                cwd = o["cwd"]?.string,
                args = o["args"]?.array?.mapNotNull { it.string }.orEmpty(),
                lastActiveAt = o["last_active_at"]?.long,
            )
        }
    }
}

/** What GET /api/herdr/archive answers: the chats, newest first. */
data class HerdrArchive(val chats: List<ArchivedChat>) {
    companion object {
        /** null when the answer isn't the archive (an older Alma's web app). */
        fun from(j: JsonValue?): HerdrArchive? {
            val chats = j?.get("chats")?.array ?: return null
            return HerdrArchive(chats.mapNotNull { ArchivedChat.from(it) }.sortedByDescending { it.archivedAt })
        }

        /** The agents whose sessions open again, so their chats can be archived. */
        val AGENTS = setOf("claude", "codex", "pi", "omp", "agy")

        /** The pane a tab is archived by: its agent's, when that agent's
         *  session can be opened again. */
        fun archivablePane(snapshot: HerdrSnapshot, tab: HerdrTab): HerdrPane? =
            snapshot.panes(tab).firstOrNull { it.agent in AGENTS }
    }
}

/** What POST /api/herdr/archive/search found (X: @nomad223001). */
data class ArchiveHits(
    /** Chat id → the words around the match, from its newest such message. */
    val said: Map<String, String> = emptyMap(),
    val unread: Unread? = null,
) {
    /** Why a chat may be missing from the hits. */
    enum class Unread(val note: String) {
        Cut("Not everything was read, so some chats may be missing."),
        Outdated("Only names were searched. Update Alma on that computer to search what was said."),
        Failed("Only names were searched: the computer didn't answer."),
    }

    /** The hits that a changed query still matches, kept until its own come. */
    fun still(query: String): ArchiveHits {
        val terms = AgentSearch.terms(query)
        return ArchiveHits(said.filter { AgentSearch.matches(terms, listOf(it.value)) })
    }

    companion object {
        fun from(r: HttpResponse): ArchiveHits {
            val hits = r.json?.get("hits")?.array
            // An Alma from before the search has no such route.
            if (!r.isOK || hits == null) return ArchiveHits(unread = if (r.status == 404) Unread.Outdated else Unread.Failed)
            val said = LinkedHashMap<String, String>()
            for (hit in hits) said[hit["id"]?.string ?: continue] = hit["snippet"]?.string ?: continue
            return ArchiveHits(said, if (r.json?.get("cut")?.bool == true) Unread.Cut else null)
        }
    }
}

/** An `{error:{code,message}}` answer's words, or null when there is none. */
internal fun archiveError(j: JsonValue?): String? {
    val e = j?.get("error") ?: return null
    return e.string ?: e["message"]?.string ?: e["code"]?.string ?: "herdr error"
}

/** Archived chats under one heading: a workspace's. */
data class ArchiveGroup(val key: String, val label: String, val chats: List<ArchivedChat>)

/** How many archived chats bring the page's search field, as on the desktop. */
const val ARCHIVE_SEARCH_FROM = 4

/** The groups with only the chats a search found: by name, by workspace
 *  where the list shows those, or by what was said in them. */
fun foundInArchive(groups: List<ArchiveGroup>, query: String, said: Map<String, String>, workspaces: Boolean): List<ArchiveGroup> {
    val terms = AgentSearch.terms(query)
    if (terms.isEmpty()) return groups
    return groups.mapNotNull { g ->
        val chats = g.chats.filter { it.id in said || AgentSearch.matches(terms, listOf(it.displayName, g.label.takeIf { workspaces })) }
        if (chats.isEmpty()) null else g.copy(chats = chats)
    }
}

/**
 * The list as it shows: only `space`'s chats when it is set, else every chat
 * under its workspace, in the computer's workspace order (workspaces herdr
 * no longer has last), newest first within each.
 */
fun archiveGroups(chats: List<ArchivedChat>, space: HerdrWorkspace?, snapshot: HerdrSnapshot): List<ArchiveGroup> {
    if (space != null) {
        val mine = chats.filter { it.isIn(space, snapshot) }
        return if (mine.isEmpty()) emptyList() else listOf(ArchiveGroup("id:" + space.id, space.title, mine))
    }
    val labels = LinkedHashMap<String, String>()
    snapshot.workspaces.forEach { labels["id:" + it.id] = it.title }
    val by = HashMap<String, MutableList<ArchivedChat>>()
    for (chat in chats) {
        var key = "id:" + (snapshot.workspace(chat.workspaceID)?.id ?: chat.workspaceID)
        if (chat.workspaceID.isEmpty() || key !in labels) key = "label:" + chat.workspace
        if (key !in labels) labels[key] = chat.workspace.ifEmpty { me.yetone.alma.support.L10n.tr("Other") }
        by.getOrPut(key) { mutableListOf() } += chat
    }
    // The computer's workspaces in its order, then the ones it no longer has by name.
    val known = snapshot.workspaces.size
    val keys = labels.keys.toList()
    val ordered = keys.take(known) + keys.drop(known).sortedBy { labels[it]!!.lowercase() }
    return ordered.mapNotNull { key -> by[key]?.let { ArchiveGroup(key, labels[key]!!, it) } }
}
