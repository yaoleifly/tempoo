package me.yetone.alma.agents

import me.yetone.alma.support.L10n

/** A lead's finished children fold into one row under it ("N finished"),
 *  so a lead that started many agents (a swarm's workers, a lead's threads,
 *  `hc run --bg` helpers) does not fill the list with them once they are
 *  done (X: C2hhh1992761). Nothing is closed or archived: the tab stays,
 *  the lead can still send it more (postmortem/356), and a child that works
 *  again unfolds by itself. The desktop's hdsKidDone / hdsKidsShown. */
object AgentKidFold {
    /** Fewer finished children than this stay rows of their own: one fold
     *  row in place of one row would save nothing. */
    const val MIN = 2

    /** Whether a child is an agent another started that has finished: not
     *  at work, not asking, and not the chat open. One a person opened
     *  beside another (no lead listing it, no parent pane) never is. */
    fun done(kid: HerdrTab, snapshot: HerdrSnapshot, under: Map<String, String>, openTab: String?): Boolean {
        val panes = snapshot.panes(kid)
        if (under[kid.id] == null && panes.none { it.parentPaneID != null }) return false
        if (kid.id == openTab) return false
        return panes.none { it.agentStatus == AgentStatus.Blocked || (it.agent != null && it.agentStatus == AgentStatus.Working) }
    }

    /** Whether a same-tab child agent pane is finished and eligible to fold. */
    fun donePane(pane: HerdrPane, under: Map<String, String>, openRoute: String?): Boolean {
        val worker = under[pane.tabID] != null
        if (!worker && pane.parentPaneID == null) return false
        if (openRoute != null && openRoute == AgentRoute.pane(pane.id)) return false
        return pane.agentStatus != AgentStatus.Blocked && pane.agentStatus != AgentStatus.Working
    }

    /** The children drawn as rows, and how many finished ones fold under
     *  the lead (0 when none do). open: the fold is open. */
    fun <T> shown(kids: List<T>, done: (T) -> Boolean, open: Boolean): Pair<List<T>, Int> {
        val finished = kids.map(done)
        val folded = finished.count { it }
        if (folded < MIN) return kids to 0
        if (open) return kids to folded
        return kids.filterIndexed { i, _ -> !finished[i] } to folded
    }

    data class Result<T>(val shown: List<T>, val folded: Int, val hidden: Int)

    /** Whether a child tab stays visible even while its parent is manually
     *  collapsed: the currently open tab, or a tab with an agent waiting on user input. */
    fun pinnedWhenParentFolded(kid: HerdrTab, snapshot: HerdrSnapshot, openTab: String?): Boolean {
        if (kid.id == openTab) return true
        return snapshot.panes(kid).any { it.agentStatus == AgentStatus.Blocked }
    }

    /** Whether a same-tab child pane stays visible even while its parent is manually
     *  collapsed: the currently open pane, or an agent waiting on user input. */
    fun pinnedPaneWhenParentFolded(pane: HerdrPane, openRoute: String?): Boolean {
        if (openRoute != null && openRoute == AgentRoute.pane(pane.id)) return true
        return pane.agentStatus == AgentStatus.Blocked
    }

    /** Extends [shown] with manual parent collapse: when [parentFolded] is true,
     *  every child except [pinned] ones is hidden (including working children and
     *  the finished-kids fold row), and `hidden` reports how many are tucked under the parent. */
    fun <T> shownWithParentFold(
        kids: List<T>,
        done: (T) -> Boolean,
        pinned: (T) -> Boolean,
        open: Boolean,
        parentFolded: Boolean,
    ): Result<T> {
        if (!parentFolded) {
            val (vis, folded) = shown(kids, done, open)
            return Result(vis, folded, 0)
        }
        val kept = kids.filter(pinned)
        return Result(kept, 0, kids.size - kept.size)
    }

    fun decodeFoldedParents(raw: String?): Set<String> =
        raw.orEmpty().split("\n").asSequence().filter { it.isNotEmpty() }.toSet()

    fun encodeFoldedParents(ids: Set<String>): String? =
        ids.asSequence().filter { it.isNotEmpty() }.sorted().joinToString("\n").ifEmpty { null }

    /** The tab a route opens: a pane's or a tab's page. */

    fun openTab(route: String?, snapshot: HerdrSnapshot): String? = when {
        route == null -> null
        route.startsWith(AgentRoute.PANE_PREFIX) -> snapshot.pane(route.removePrefix(AgentRoute.PANE_PREFIX))?.tabID
        route.startsWith(AgentRoute.TAB_PREFIX) -> route.removePrefix(AgentRoute.TAB_PREFIX)
        else -> null
    }

    /** The fold row's words. Spelled out here rather than a "%lld finished"
     *  table entry, whose pattern would also take "Reply finished". */
    fun label(n: Int, lang: String = L10n.lang): String = when (lang) { "zh" -> L10n.zh("$n 个已完成"); "ko" -> "완료 ${n}개"; else -> "$n finished" }
}
