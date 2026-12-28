// Recently Deleted: a deleted chat waits on the computer for 30 days, then
// goes for good. Each row says how long it has left; a tap asks Restore or
// Delete Now (which asks again). Reached from the last row of the chat list.
// Port of Threads/RecentlyDeletedView.swift.

package me.yetone.alma.threads

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import me.yetone.alma.agents.AgentListPage
import me.yetone.alma.app.AppModel
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.design.*
import me.yetone.alma.networking.ApiError
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.Iso
import me.yetone.alma.support.JsonValue
import java.time.Duration
import java.time.Instant

/** A chat in Recently Deleted (GET /api/trash/threads). */
data class TrashedThread(
    val id: String,
    val title: String,
    val deletedAt: Instant?,
    val expiresAt: Instant?,
    val messageCount: Int,
) {
    val displayTitle: String get() = ChatThread.displayTitle(title)

    /** Whole days until it goes for good, rounded up: never under one
     *  while it is still here. */
    fun daysLeft(now: Instant = Instant.now()): Int {
        val end = expiresAt ?: deletedAt?.plus(RETENTION) ?: return RETENTION.toDays().toInt()
        val ms = Duration.between(now, end).toMillis()
        val day = Duration.ofDays(1).toMillis()
        return ((ms + day - 1) / day).toInt().coerceAtLeast(1)
    }

    companion object {
        val RETENTION: Duration = Duration.ofDays(30)

        fun from(json: JsonValue?): TrashedThread? {
            val id = json?.get("id")?.string?.ifEmpty { null } ?: return null
            return TrashedThread(
                id = id,
                title = json["title"]?.string ?: "",
                deletedAt = Iso.parse(json["deletedAt"]?.string),
                expiresAt = Iso.parse(json["expiresAt"]?.string),
                messageCount = json["messageCount"]?.int ?: 0,
            )
        }

        /** The answer's `threads`, newest deleted first whatever order it came in. */
        fun list(json: JsonValue?): List<TrashedThread> =
            json?.get("threads")?.array.orEmpty().mapNotNull { from(it) }
                .sortedByDescending { it.deletedAt ?: Instant.EPOCH }

        /** "12 days left". */
        fun daysLeftLabel(days: Int): String = if (days == 1) "1 day left" else "$days days left"
    }
}

object RecentlyDeleted {
    /** The page the list's "Recently Deleted" row opens. */
    const val ROUTE = "alma-route:trash"
}

@Composable
internal fun RecentlyDeletedView(app: AppModel) {
    val scope = rememberCoroutineScope()
    var loadError by remember { mutableStateOf<String?>(null) }
    /** The chat a restore or delete is on its way for. */
    var busy by remember { mutableStateOf<String?>(null) }
    /** Tapped: what to do with it. */
    var picked by remember { mutableStateOf<TrashedThread?>(null) }
    /** Delete Now, waiting on the alert. */
    var purging by remember { mutableStateOf<TrashedThread?>(null) }
    /** An alert's title and message. */
    var failure by remember { mutableStateOf<Pair<String, String>?>(null) }

    suspend fun reload() {
        try {
            app.loadTrash()
            loadError = null
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            // A blip with the list on show: keep what is there.
            if (app.trash == null) loadError = ErrorText.of(e, e.toString())
        }
    }
    // Again whenever a chat is deleted, here or on the computer.
    LaunchedEffect(app.api, app.deletedTick) { reload() }

    fun restore(t: TrashedThread) {
        if (busy != null) return
        busy = t.id
        scope.launch {
            try {
                app.restoreThread(t.id)
                Haptics.notify(Haptics.Notify.Success)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                // Already gone from Recently Deleted (restored elsewhere, or
                // its 30 days just ran out): the list catches up.
                if ((e as? ApiError)?.status == 404) reload()
                failure = "Couldn't Restore the Chat" to ErrorText.of(e, e.toString())
            } finally {
                busy = null
            }
        }
    }

    fun purge(t: TrashedThread) {
        if (busy != null) return
        busy = t.id
        scope.launch {
            try {
                app.purgeThread(t.id)
                Haptics.impact(Haptics.Impact.Medium)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                failure = "Couldn't Delete the Chat" to ErrorText.of(e, e.toString())
            } finally {
                busy = null
            }
        }
    }

    val trash = app.trash
    AgentListPage(
        title = "Recently Deleted",
        onRefresh = { scope.launch { reload() } },
        overlay = {
            when {
                trash == null -> {
                    val e = loadError
                    if (e == null) Spinner() else ContentUnavailable("Couldn't Load Recently Deleted", "exclamationmark.triangle", e)
                }
                trash.isEmpty() -> ContentUnavailable(
                    "No Recently Deleted Chats", "trash",
                    if (app.trashUnsupported) "Update Alma on the computer to keep deleted chats for 30 days." else null,
                )
            }
        },
    ) {
        if (trash.isNullOrEmpty()) return@AgentListPage
        trash.forEachIndexed { i, t ->
            item("trash-" + t.id) {
                val first = i == 0
                val last = i == trash.lastIndex
                val shape = RoundedCornerShape(
                    topStart = if (first) 26.dp else 0.dp, topEnd = if (first) 26.dp else 0.dp,
                    bottomStart = if (last) 26.dp else 0.dp, bottomEnd = if (last) 26.dp else 0.dp,
                )
                Column(Modifier.animateItem().fillMaxWidth().padding(horizontal = 16.dp).padding(top = if (first) 18.dp else 0.dp, bottom = if (last) 18.dp else 0.dp)) {
                    Box(Modifier.fillMaxWidth().clip(shape)) {
                        TrashedRow(
                            t, separator = !last, busy = busy == t.id, enabled = busy == null,
                            pick = { Haptics.selection(); picked = t },
                            restore = { restore(t) }, deleteNow = { purging = t },
                        )
                    }
                }
            }
        }
    }

    // A deleted chat can't be opened: restore it or let it go.
    picked?.let { t ->
        IosConfirmationDialog(
            t.displayTitle, null,
            listOf(
                AlertButton("Restore") { restore(t) },
                AlertButton("Delete Now", AlertButton.Role.Destructive) { purging = t },
                AlertButton("Cancel", AlertButton.Role.Cancel),
            ),
            onDismiss = { picked = null },
        )
    }
    purging?.let { t ->
        IosAlert(
            "Delete Now?", "This chat will be deleted for good. This can't be undone.",
            listOf(
                AlertButton("Delete", AlertButton.Role.Destructive) { purge(t) },
                AlertButton("Cancel", AlertButton.Role.Cancel),
            ),
            onDismiss = { purging = null },
        )
    }
    failure?.let { (title, message) ->
        IosAlert(title, message, listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { failure = null })
    }
}

/** A deleted chat: its title and the days it has left. Swipe right to
 *  restore, left to delete now; a long press holds both. */
@Composable
private fun TrashedRow(
    t: TrashedThread, separator: Boolean, busy: Boolean, enabled: Boolean,
    pick: () -> Unit, restore: () -> Unit, deleteNow: () -> Unit,
) {
    var menu by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()
    val fill = LocalSectionFill.current ?: Theme.Surface.cell
    Box(Modifier.contextMenuAnchor(anchor)) {
        SwipeRow(
            leading = listOf(SwipeAction("Restore", "arrow.uturn.backward", Theme.Swipe.neutral, restore)),
            trailing = listOf(SwipeAction("Delete Now", "trash", Theme.Swipe.destructive, deleteNow)),
            fullSwipe = false,
        ) {
            Box(Modifier.background(fill)) {
                IosRow(
                    onClick = { if (enabled) pick() },
                    onLongClick = { if (enabled) { Haptics.impact(Haptics.Impact.Light); menu = true } },
                    separator = separator,
                    contentPadding = PaddingValues(horizontal = Theme.Spacing.gutter, vertical = 9.dp),
                ) { TrashedLines(t, busy) }
            }
        }
        IosContextMenu(
            menu, { menu = false },
            listOf(
                MenuItem("Restore", "arrow.uturn.backward", action = restore),
                MenuItem("Delete Now", "trash", destructive = true, action = deleteNow),
            ),
            anchor, previewBackground = fill,
        ) {
            Row(Modifier.fillMaxSize().padding(horizontal = Theme.Spacing.gutter), verticalAlignment = Alignment.CenterVertically) { TrashedLines(t, busy) }
        }
    }
}

@Composable
private fun RowScope.TrashedLines(t: TrashedThread, busy: Boolean) {
    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
        T(t.displayTitle, IosFont.body, Theme.Text.primary, maxLines = 1)
        T(TrashedThread.daysLeftLabel(t.daysLeft()), IosFont.footnote, Sys.secondaryLabel, maxLines = 1)
    }
    if (busy) {
        Spacer(Modifier.width(8.dp))
        Spinner()
    }
}
