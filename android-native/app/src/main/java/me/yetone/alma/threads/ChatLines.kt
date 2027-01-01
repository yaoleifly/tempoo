// The chat list, one line after another: what stands in it and in which
// order, worked out from the list's shape and what is folded here. The page
// draws each line (ChatRows.kt). Mirrors iOS ThreadsView.workOutLines.

package me.yetone.alma.threads

import androidx.compose.runtime.Immutable
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.ThreadGroup
import java.time.LocalDate
import java.time.ZoneId

/** What something folded, or a face, holds for you. */
internal enum class FaceMark { Waiting, Unread, Working }

@Immutable
internal sealed interface ChatLine {
    val key: String

    /** What a chat's row ends with when nothing about it needs you. */
    enum class Tail { None, Time, Project }

    data class Chat(
        val thread: ChatThread,
        /** The group it stands in: a pinned chat is in the list twice. */
        val place: String,
        val tail: Tail,
        val project: String? = null,
        val waiting: Boolean = false,
        val unread: Boolean = false,
        val depth: Int = 0,
        /** How many chats it has under it (a Lead's, a conversation's routine
         *  runs), open or folded. */
        val kids: Int = 0,
        val isLead: Boolean = false,
    ) : ChatLine {
        override val key = "$place|${thread.id}"
    }

    /** A thread group made on the computer, over its chats. */
    data class Threads(val group: ThreadGroup, val count: Int, val collapsed: Boolean, val place: String) : ChatLine {
        override val key = "$place|${threadGroupKey(group.id)}"
    }

    /** A line between groups of chats. */
    sealed interface Label : ChatLine { val first: Boolean }

    data class Day(val date: LocalDate, val today: LocalDate, override val first: Boolean) : Label {
        override val key = "#d$date"
    }

    data class Pinned(override val first: Boolean) : Label {
        override val key = "#pinned"
    }

    /** A project, a GTD section, or a Smart category. */
    data class Group(
        val id: String,
        val title: String,
        /** A project on the computer, not the chats without one. */
        val project: Boolean = false,
        /** A GTD label's colour. */
        val tint: String? = null,
        /** ProjectChatFilter's. */
        val filter: Int = 0,
        val count: Int,
        val collapsed: Boolean,
        val news: FaceMark? = null,
        val allFolded: Boolean = false,
        override val first: Boolean,
        /** Leading SF Symbol for a Smart category header. */
        val symbol: String? = null,
        /** Server SmartCategory.id; null for non-smart groups or Uncategorized. */
        val smartCategoryId: String? = null,
    ) : Label {
        override val key = "#g$id"
    }

    /** Status banner at the top of the Smart Classification layout. */
    data class SmartBanner(val kind: Kind) : ChatLine {
        sealed interface Kind {
            data object Classifying : Kind
            data object NoToolModel : Kind
            data class Failed(val message: String) : Kind
        }
        override val key = "#smartBanner"
    }

    data class More(val id: String, val hidden: Int, val revealed: Boolean) : ChatLine {
        override val key = "#more$id"
    }

    /** A project whose filter lets no chat through. */
    data class FilterEmpty(val id: String) : ChatLine {
        override val key = "#none$id"
    }

    data class Skeleton(val i: Int) : ChatLine {
        override val key = "#s$i"
    }

    data class Empty(val why: Why) : ChatLine {
        enum class Why { Search, Filter, None }
        override val key = "#empty"
    }

    /** The foot: quiet ways to what the list leaves out. */
    data class Foot(val what: What, val count: Int? = null, val first: Boolean) : ChatLine {
        enum class What { NewProject, Sessions, Archived, Trash }
        override val key = "#foot$what"
    }
}

internal object ChatLines {
    const val SKELETONS = 8

    /** What is folded, filtered and open here. */
    data class Look(
        val collapsed: Set<String> = emptySet(),
        val revealed: Set<String> = emptySet(),
        val filters: Map<String, Int> = emptyMap(),
        /** Stays in the list whatever a fold or a filter says. */
        val openId: String? = null,
        val online: Boolean = true,
        val today: LocalDate = LocalDate.now(),
        val zone: ZoneId = ZoneId.systemDefault(),
    )

    /** Whether the list stands by project: else Projects reads as Recents. */
    fun byProject(shape: ListShape) =
        shape.pick.layout == ThreadsLayout.Projects && (shape.groups.any { it.isProject } || shape.pick.scope.isNotEmpty())

    fun of(shape: ListShape, look: Look, leadFolded: (ThreadGrouping.NestedThread) -> Boolean): List<ChatLine> =
        Work(shape, look, leadFolded).lines()

    private class Work(val shape: ListShape, val look: Look, val leadFolded: (ThreadGrouping.NestedThread) -> Boolean) {
        val out = ArrayList<ChatLine>(shape.filtered.size + 16)
        val searching = shape.pick.query.isNotBlank()
        /** Asking for you: these never go under a fold. */
        val waiting = shape.live.waitingIds

        fun lines(): List<ChatLine> {
            when {
                !shape.loaded && !shape.hasChats -> repeat(SKELETONS) { out += ChatLine.Skeleton(it) }
                // A list a filter emptied is not one with no chats yet.
                shape.filtered.isEmpty() -> out += ChatLine.Empty(
                    if (searching) ChatLine.Empty.Why.Search else if (shape.hasChats) ChatLine.Empty.Why.Filter else ChatLine.Empty.Why.None,
                )
                shape.pick.layout == ThreadsLayout.Gtd -> gtd()
                shape.pick.layout == ThreadsLayout.Smart -> smart()
                byProject(shape) -> projects()
                else -> days()
            }
            foot()
            return out
        }

        private fun gtd() {
            val allFolded = shape.gtd.all { "gtd:" + it.id in look.collapsed }
            for (sec in shape.gtd) {
                val key = "gtd:" + sec.id
                val folded = key in look.collapsed && !searching
                out += ChatLine.Group(
                    key, sec.title, tint = (sec.kind as? ThreadGrouping.GtdKind.Label)?.color, count = sec.threads.size,
                    collapsed = folded, news = if (folded) news(sec.threads) else null, allFolded = allFolded, first = out.isEmpty(),
                )
                // The first twenty, then the rest at a tap, as the desktop's
                // sections do. A search lists every match.
                if (!folded) chats(shape.nestedGtd[sec.id].orEmpty(), key, ThreadGrouping.GTD_LIMIT)
            }
        }

        private fun smart() {
            val st = shape.live.smart
            when {
                st.running -> out += ChatLine.SmartBanner(ChatLine.SmartBanner.Kind.Classifying)
                st.errorCode == "no_tool_model" -> out += ChatLine.SmartBanner(ChatLine.SmartBanner.Kind.NoToolModel)
                st.error.isNotEmpty() -> out += ChatLine.SmartBanner(ChatLine.SmartBanner.Kind.Failed(st.error))
            }
            val allFolded = shape.smart.isNotEmpty() && shape.smart.all { "smart:" + it.id in look.collapsed }
            for (sec in shape.smart) {
                val key = "smart:" + sec.id
                val folded = key in look.collapsed && !searching
                out += ChatLine.Group(
                    key, sec.title, count = sec.threads.size,
                    collapsed = folded, news = if (folded) news(sec.threads) else null,
                    allFolded = allFolded, first = out.isEmpty(),
                    symbol = sec.symbol, smartCategoryId = sec.categoryId,
                )
                if (!folded) chats(shape.nestedSmart[sec.id].orEmpty(), key, ThreadGrouping.GTD_LIMIT)
            }
        }

        private fun projects() {
            if (shape.pinned.isNotEmpty()) {
                out += ChatLine.Pinned(first = true)
                shape.pinned.mapTo(out) { chat(it, "pinned", ChatLine.Tail.Time) }
            }
            val allFolded = shape.groups.all { it.id in look.collapsed }
            for (g in shape.groups) {
                val folded = g.id in look.collapsed && !searching
                val filter = if (g.isProject) look.filters[g.id] ?: 0 else 0
                // The open chat stays, so reading it does not pull it away.
                val threads = if (filter == 0) g.threads else g.threads.filter {
                    it.id == look.openId || ProjectChatFilter.matches(filter, it, it.id in waiting, it.id in shape.unreadIds)
                }
                out += ChatLine.Group(
                    g.id, g.title, project = g.isProject, filter = filter, count = threads.size,
                    collapsed = folded, news = if (folded) news(threads) else null, allFolded = allFolded, first = out.isEmpty(),
                )
                if (folded) continue
                // The recent five, then the rest at a tap, as on the desktop.
                chats(if (filter == 0) shape.nestedGroups[g.id].orEmpty() else ThreadGrouping.nested(threads), g.id, ThreadGrouping.RECENT_LIMIT)
                if (threads.isEmpty() && filter != 0) out += ChatLine.FilterEmpty(g.id)
            }
        }

        private fun days() {
            val nested = gatherThreadGroups(leads(shape.nested))
            for (day in ChatDays.days(rows(nested, nested), ChatDays.groupDates(nested), look.zone)) {
                out += ChatLine.Day(day.date, look.today, first = out.isEmpty())
                day.rows.mapTo(out) { line(it, "r", if (searching) ChatLine.Tail.Project else ChatLine.Tail.None) }
            }
        }

        private fun foot() {
            if (!shape.loaded) return
            val at = out.size
            fun add(what: ChatLine.Foot.What, count: Int? = null) { out += ChatLine.Foot(what, count, first = out.size == at) }
            // A folder on the computer as a new project.
            if (shape.pick.layout == ThreadsLayout.Projects && !searching && look.online) add(ChatLine.Foot.What.NewProject)
            if (shape.backgroundCount > 0) add(ChatLine.Foot.What.Sessions, shape.backgroundCount)
            if (searching) return
            if (shape.archivedCount > 0) add(ChatLine.Foot.What.Archived, shape.archivedCount)
            add(ChatLine.Foot.What.Trash)
        }

        /** A group's chats: Leads folded, thread groups gathered, cut to the
         *  recent few unless it is let out. */
        private fun chats(items: List<ThreadGrouping.NestedThread>, key: String, limit: Int) {
            val nested = gatherThreadGroups(leads(items))
            val let = key in look.revealed
            val (shown, hidden) = ThreadGrouping.folded(nested.map { it.thread }, searching || let, look.openId, limit, waiting)
            val cut = if (shown.size == nested.size) nested else {
                val ids = shown.mapTo(HashSet()) { it.id }
                nested.filter { it.thread.id in ids }
            }
            rows(nested, cut).mapTo(out) { line(it, key, if (searching) ChatLine.Tail.Project else ChatLine.Tail.Time) }
            if (hidden != null && !searching) out += ChatLine.More(key, hidden, let)
        }

        /** The chats under each folded Lead left out. A search shows every match. */
        private fun leads(items: List<ThreadGrouping.NestedThread>) =
            if (searching) items.map { if (it.kids > 0) it.copy(kids = 0) else it }
            else ThreadGrouping.foldLeads(items, leadFolded, look.openId, waiting)

        private fun rows(all: List<ThreadGrouping.NestedThread>, cut: List<ThreadGrouping.NestedThread>) =
            threadGroupRows(cut, threadGroupCounts(all), { !searching && threadGroupKey(it) in look.collapsed }, look.openId, waiting)

        private fun line(r: GroupedRow, place: String, tail: ChatLine.Tail) = when (r) {
            is GroupedRow.Header -> ChatLine.Threads(r.group, r.count, r.collapsed, place)
            is GroupedRow.Thread -> chat(r.item.thread, place, tail, r.item.depth + r.indent, r.item.kids, r.item.isLead)
        }

        private fun chat(t: ChatThread, place: String, tail: ChatLine.Tail, depth: Int = 0, kids: Int = 0, isLead: Boolean = false) = ChatLine.Chat(
            t, place, tail,
            project = if (tail == ChatLine.Tail.Project) ThreadGrouping.project(t, shape.live.workspaces)?.displayName else null,
            waiting = t.id in waiting, unread = t.id in shape.unreadIds, depth = depth, kids = kids, isLead = isLead,
        )

        /** What a folded group holds for you. */
        private fun news(threads: List<ChatThread>): FaceMark? = when {
            waiting.isNotEmpty() && threads.any { it.id in waiting } -> FaceMark.Waiting
            shape.unreadIds.isNotEmpty() && threads.any { it.id in shape.unreadIds } -> FaceMark.Unread
            else -> null
        }
    }
}
