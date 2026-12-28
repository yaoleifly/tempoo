// Archived: chats archived on the computer (`metadata.gtdStatus`
// "archived"). The desktop keeps them off Chats and Projects; so does the
// list here, and they are all on this page, newest first, to open or bring
// back with the row's Unarchive (Discord: Shrimp). GTD lists them under its
// Archived section too.
// Port of Threads/ArchivedThreadsView.swift.

package me.yetone.alma.threads

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.*

object ArchivedThreads {
    /** The page the list's "Archived" row opens. */
    const val ROUTE = "alma-route:archived"
}

@Composable
internal fun ArchivedThreadsView(app: AppModel, listActions: RowActions) {
    val nav = LocalNav.current
    var query by remember { mutableStateOf("") }
    // A pick opens over this page, so Back returns here (beside the list too).
    val actions = remember(listActions, nav) {
        RowActions(listActions.app, { t -> nav?.push(t.id) }, listActions.rename, listActions.copyReference)
    }
    val threads = app.threads
    val gone = app.undoDelete.gone
    val workspaces = app.workspaces
    val sessions = remember(threads, gone, workspaces, query) {
        val q = query.trim()
        // `app.threads` is kept newest first.
        threads.filter { it.isArchived && it.id !in gone }.filter { t ->
            q.isEmpty() || t.displayTitle.contains(q, ignoreCase = true) ||
                (app.workspace(t)?.displayName?.contains(q, ignoreCase = true) ?: false)
        }
    }
    val top = WindowInsets.statusBars.asPaddingValues().calculateTopPadding() + 54.dp

    Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        LazyColumn(
            Modifier.fillMaxSize().glassSource(),
            state = rememberLazyListState(),
            contentPadding = PaddingValues(top = top + 8.dp, bottom = 24.dp + 60.dp + iosBottomInset),
        ) {
            if (sessions.isEmpty()) {
                item {
                    ContentUnavailable(
                        if (query.isEmpty()) "No archived chats" else "No results",
                        if (query.isEmpty()) "archivebox" else "magnifyingglass",
                        if (query.isEmpty()) null else "Try another search.",
                        Modifier.padding(top = 120.dp),
                    )
                }
            } else {
                val firstId = sessions.first().id
                items(sessions, key = { it.id }) { t ->
                    ThreadListRow(t, app.workspace(t)?.displayName, first = t.id == firstId, actions)
                }
            }
        }
        UndoDeleteToast(app, Modifier.align(Alignment.BottomCenter)
            .windowInsetsPadding(WindowInsets.ime.union(iosBottomInsets)).padding(bottom = 60.dp))
        SearchField(
            query, { query = it }, hidesKeyboard = true,
            modifier = Modifier.align(Alignment.BottomCenter)
                .windowInsetsPadding(WindowInsets.ime.union(iosBottomInsets))
                .padding(horizontal = 16.dp).padding(top = 8.dp, bottom = 8.dp),
        )
        NavBar(
            title = { NavTitle("Archived") },
            leading = {
                if (nav?.canPop != false) NavCircleButton("chevron.left", "Back") { nav?.pop() }
                SidebarBackButton()
            },
            scrollEdge = Theme.Surface.background,
        )
    }
}
