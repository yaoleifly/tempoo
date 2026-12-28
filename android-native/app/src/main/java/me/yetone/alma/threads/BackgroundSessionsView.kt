// The chats Alma started on her own: dispatched background runs and herdr
// follow-ups (`metadata.personalRun`). They used to fill the main list with
// near-identical "herdr · <space>" rows; the list now keeps them one row
// away ("Background sessions") and they are all here, newest first.
// Favorite one and it goes back on the main list.
// Port of Threads/BackgroundSessionsView.swift.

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
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.design.*

object BackgroundSessions {
    /** The page the list's "Background sessions" row opens. */
    const val ROUTE = "alma-route:sessions"

    /** Off the main list: a background run nobody favorited or pinned. */
    fun tucked(t: ChatThread, favorited: Boolean): Boolean =
        t.isBackgroundRun && !favorited && (t.sidebarPinSlot ?: 0) !in 1..3
}

@Composable
internal fun BackgroundSessionsView(app: AppModel, listActions: RowActions) {
    val nav = LocalNav.current
    var query by remember { mutableStateOf("") }
    // A pick opens over this page, so Back returns here (beside the list too).
    val actions = remember(listActions, nav) {
        RowActions(listActions.app, { t -> nav?.push(t.id) }, listActions.rename, listActions.copyReference)
    }
    val threads = app.threads
    val gone = app.undoDelete.gone
    val favorites = app.pendingFavorites
    val workspaces = app.workspaces
    val sessions = remember(threads, gone, favorites, workspaces, query) {
        val q = query.trim()
        // `app.threads` is kept newest first.
        threads.filter { BackgroundSessions.tucked(it, app.isFavorited(it)) && it.id !in gone }.filter { t ->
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
                        if (query.isEmpty()) "No background sessions" else "No results",
                        if (query.isEmpty()) "clock.arrow.circlepath" else "magnifyingglass",
                        if (query.isEmpty()) "Chats Alma starts for background tasks show up here." else "Try another search.",
                        Modifier.padding(top = 120.dp),
                    )
                }
            } else {
                val firstId = sessions.first().id
                items(sessions, key = { it.id }) { t ->
                    ThreadListRow(t, app.workspace(t)?.displayName, first = t.id == firstId, actions)
                }
                item(key = "footer") {
                    T(
                        "Chats Alma started for background tasks and herdr follow-ups. Favorite one to keep it on the main list.",
                        IosFont.footnote, Theme.Text.secondary,
                        modifier = Modifier.padding(horizontal = Theme.Spacing.gutter).padding(top = 10.dp),
                    )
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
            title = { NavTitle("Background Sessions") },
            leading = {
                if (nav?.canPop != false) NavCircleButton("chevron.left", "Back") { nav?.pop() }
                SidebarBackButton()
            },
            scrollEdge = Theme.Surface.background,
        )
    }
}
