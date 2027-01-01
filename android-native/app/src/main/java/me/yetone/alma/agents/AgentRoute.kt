// Page ids for the herdr agent screens, which share the threads NavStack.
// A pane's id matches the `herdr:<pane>` thread id its notifications carry.
package me.yetone.alma.agents

import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.key
import androidx.compose.runtime.staticCompositionLocalOf
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp

/** The paired computer an agent page belongs to; null for the one on
 *  screen. Its ids are that computer's own (AgentFleet.kt). */
val LocalHerdrComputer = staticCompositionLocalOf<String?> { null }

/** The other computer an agent page's pane runs on, as the herdr-core of
 *  [LocalHerdrComputer] names it; null when it runs right there. */
val LocalHerdrMachine = compositionLocalOf<String?> { null }

object AgentRoute {
    const val HOME = "herdr"
    const val PANE_PREFIX = "herdr:"
    const val TAB_PREFIX = "herdr-tab:"
    const val WS_PREFIX = "herdr-ws:"
    const val SPACES = "herdr-spaces"
    const val ALL_AGENTS = "herdr-agents"
    const val BOARDS = "herdr-boards"
    /** The legion's operations and squads (Discord: jym). */
    const val LEGION = "herdr-legion"
    const val ARCHIVED = "herdr-archived"
    /** One workspace's archived chats. */
    const val ARCHIVED_PREFIX = "herdr-archived:"
    const val BOARD_PREFIX = "herdr-board:"
    /** A new tab's page while its computer makes the worktree
     *  (AgentPendingTab.kt); the tab's own page takes its place. */
    const val NEW_PREFIX = "herdr-new:"

    fun pane(id: String): String = PANE_PREFIX + id
    fun tab(id: String): String = TAB_PREFIX + id
    fun workspace(id: String): String = WS_PREFIX + id
    fun board(id: String): String = BOARD_PREFIX + id
    fun archived(workspace: String?): String = workspace?.let { ARCHIVED_PREFIX + it } ?: ARCHIVED
    fun isArchived(id: String): Boolean = id == ARCHIVED || id.startsWith(ARCHIVED_PREFIX)

    fun isAgentPage(id: String): Boolean =
        id == HOME || id == SPACES || id == ALL_AGENTS || id == BOARDS || id == LEGION || isArchived(id) || id.startsWith(BOARD_PREFIX) ||
            id.startsWith(PANE_PREFIX) || id.startsWith(TAB_PREFIX) || id.startsWith(WS_PREFIX) || id.startsWith(NEW_PREFIX)

    /** The computer a page's agent is on: null for the one on screen, else
     *  the pairing scoping the id. */
    fun computer(route: String): String? {
        for (prefix in listOf(PANE_PREFIX, TAB_PREFIX, WS_PREFIX, ARCHIVED_PREFIX)) {
            if (route.startsWith(prefix)) return HerdrScope.scopeOf(route.removePrefix(prefix))
        }
        return null
    }

    @Composable
    fun Page(app: AppModel, id: String) {
        /** The id a page's route names, as its own computer knows it. */
        fun local(prefix: String) = HerdrScope.local(id.removePrefix(prefix))
        CompositionLocalProvider(LocalApp provides app, LocalHerdrComputer provides computer(id)) {
            key(id) {
                when {
                    id == HOME -> AgentsHomeView()
                    id == SPACES -> SpacesView()
                    id == ALL_AGENTS -> AllAgentsView()
                    id == BOARDS -> BoardsView()
                    id == LEGION -> LegionHomeView()
                    id == ARCHIVED -> ArchivedChatsView()
                    // Another computer's archive as a whole: "@<pairing>/".
                    id.startsWith(ARCHIVED_PREFIX) -> ArchivedChatsView(workspaceID = local(ARCHIVED_PREFIX).ifEmpty { null })
                    id.startsWith(BOARD_PREFIX) -> BoardView(boardId = id.removePrefix(BOARD_PREFIX))
                    // The list's own page: it keeps the id as the merged list knows it.
                    id.startsWith(WS_PREFIX) -> AgentsHomeView(workspaceID = id.removePrefix(WS_PREFIX))
                    id.startsWith(NEW_PREFIX) -> AgentPendingTabView(id)
                    id.startsWith(PANE_PREFIX) -> {
                        AgentPaneSeen(local(PANE_PREFIX))
                        AgentPaneView(paneID = local(PANE_PREFIX))
                    }
                    else -> AgentTabView(tabID = local(TAB_PREFIX))
                }
            }
        }
    }
}
