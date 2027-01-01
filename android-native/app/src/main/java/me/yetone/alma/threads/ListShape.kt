// What the chat list shows, worked out from every chat: which are in it,
// how they group and nest, which are unread. One piece of work for each
// change of the list, and with agents at work the list changes several
// times a second, so it is done off the main thread, and the page is given
// a new one at most a few times a second (postmortem/414).

package me.yetone.alma.threads

import android.os.SystemClock
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.snapshots.Snapshot
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.app.AppModel
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.ThreadLabel
import me.yetone.alma.chat.Workspace
import me.yetone.alma.design.ListHand
import me.yetone.alma.networking.ProjectThreadSort
import java.time.Instant
import java.util.WeakHashMap
import kotlin.coroutines.CoroutineContext

@Immutable
internal class ListShape private constructor(
    val live: Live,
    val pick: Pick,
    /** Chats with a reply not read yet, but a Lead's (unless asked for) and
     *  those at work again. */
    val unreadIds: Set<String>,
    val filtered: List<ChatThread>,
    val groups: List<ThreadGrouping.Group>,
    val gtd: List<ThreadGrouping.GtdSection>,
    val smart: List<SmartSection>,
    val pinned: List<ChatThread>,
    /** The lists above with a Lead's chats under it, before any fold. */
    val nested: List<ThreadGrouping.NestedThread>,
    val nestedGroups: Map<String, List<ThreadGrouping.NestedThread>>,
    val nestedGtd: Map<String, List<ThreadGrouping.NestedThread>>,
    val nestedSmart: Map<String, List<ThreadGrouping.NestedThread>>,
    val backgroundCount: Int,
    val archivedCount: Int,
    /** When each chat of [Pick.hubIds] last had a message. */
    val spoke: Map<String, Instant>,
    /** The chats most likely opened next: pinned, then the newest. */
    val warmIds: List<String>,
) {
    val loaded: Boolean get() = live.loaded
    val hasChats: Boolean get() = live.threads.isNotEmpty()

    @Immutable
    data class SmartSection(
        val id: String,
        val categoryId: String?,
        val title: String,
        val symbol: String,
        val threads: List<ChatThread>,
    )

    /** What the computer sends. */
    data class Live(
        val threads: List<ChatThread>,
        val loaded: Boolean,
        val workspaces: List<Workspace>,
        val labels: List<ThreadLabel>,
        /** Chats with an approval or a question open. */
        val waitingIds: Set<String>,
        val unseen: Map<String, Instant>,
        val subagentWorkingIds: Set<String>,
        val workingLeadIds: Set<String>,
        val activeLeadIds: Set<String>,
        val leadChildIds: Set<String>,
        val smart: SmartCategoriesState = SmartCategoriesState.Empty,
    )

    /** What is chosen on this phone: shown in the frame it changes. */
    data class Pick(
        /** The computer whose chats these are. */
        val pairingId: String?,
        /** [AppModel.listEdits]: a chat deleted, renamed, filed… here. */
        val edits: Int,
        val query: String,
        val layout: ThreadsLayout,
        /** Alma's conversation, when it has its own row on top. */
        val hiddenId: String?,
        /** Stars still on their way to the computer. */
        val favorites: Map<String, Boolean>,
        val showLeadUnread: Boolean,
        /** The projects shown; empty: all. */
        val scope: Set<String>,
        val projectOrder: List<String>,
        val threadOrder: Map<String, List<String>>,
        val threadSort: ProjectThreadSort,
        val projectsSort: ChatSort?,
        val gtdSort: ChatSort,
        /** The bots' and rooms' chats, when they stand on top (BotsSidebar.kt). */
        val hubIds: Set<String> = emptySet(),
        /** Just deleted here, Undo still on offer ([UndoDelete]). */
        val gone: Set<String> = emptySet(),
    )

    companion object {
        fun live(app: AppModel): Live = Live(
            threads = app.threads,
            loaded = app.threadsLoaded,
            workspaces = app.workspaces,
            labels = app.threadLabels,
            waitingIds = buildSet {
                for (a in app.pendingApprovals) a.threadId?.let { if (it.isNotEmpty()) add(it) }
                for (q in app.pendingQuestions) q.threadId?.let { if (it.isNotEmpty()) add(it) }
            },
            unseen = app.newReplies.unseen,
            subagentWorkingIds = app.subagentWorkingIds,
            workingLeadIds = app.workingLeadIds,
            activeLeadIds = app.activeLeadIds,
            leadChildIds = app.leadChildIds,
            smart = app.smartCategories,
        )

        /** Reads nothing but its arguments: any thread may run it. */
        fun of(live: Live, pick: Pick): ListShape {
            val threads = if (pick.gone.isEmpty()) live.threads else live.threads.filter { it.id !in pick.gone }
            val q = pick.query.trim()
            val searching = q.isNotEmpty()
            val gtdLayout = pick.layout == ThreadsLayout.Gtd
            fun favorited(t: ChatThread) = pick.favorites[t.id] ?: t.isFavorited

            val unread = if (live.unseen.isEmpty()) emptySet() else threads.mapNotNullTo(HashSet()) { t ->
                val quiet = !pick.showLeadUnread && (t.id in live.leadChildIds || t.leadParentId != null)
                val working = t.isGenerating || t.id in live.subagentWorkingIds || t.id in live.workingLeadIds
                t.id.takeIf { it in live.unseen && !quiet && !working }
            }
            val byWorkspace = live.workspaces.associateBy { it.id }

            // Beside the list the personal conversation has its own row on top.
            // A chat that waits for you or has a new reply keeps its place: the
            // end of its row says so.
            // An archived chat is off Chats and Projects, as on the desktop: GTD
            // lists it under Archived, the Archived row at the foot opens the
            // rest, and a search still finds it (Discord: Shrimp).
            val keepsArchived = gtdLayout || searching
            val filtered = threads.filter { t ->
                t.id != pick.hiddenId && t.id !in pick.hubIds && (keepsArchived || !t.isArchived) &&
                    // Chats Alma started in the background sit one row away (the
                    // "Background sessions" row), unless the reader kept one; a
                    // search finds them.
                    if (searching) {
                        t.displayTitle.contains(q, ignoreCase = true) ||
                            (ThreadGrouping.project(t, live.workspaces)?.displayName?.contains(q, ignoreCase = true) ?: false)
                    } else !BackgroundSessions.tucked(t, favorited(t))
            }
            // Starred chats lead their own project (568790d2), counting a star
            // still on its way.
            val groups = if (pick.layout != ThreadsLayout.Projects) emptyList() else
                ThreadGrouping.groups(filtered, live.workspaces, pick.projectOrder, pick.threadOrder, pick.threadSort, pick.projectsSort, ::favorited)
                    .filter { pick.scope.isEmpty() || it.id in pick.scope }
            // The desktop's GTD sidebar: Favorites, then statuses, then labels.
            val gtd = if (!gtdLayout) emptyList() else
                ThreadGrouping.gtdSections(filtered, live.labels, live.activeLeadIds, live.subagentWorkingIds, pick.gtdSort, ::favorited)
            // Smart Classification: AI-grouped categories plus Uncategorized.
            val smart = if (pick.layout != ThreadsLayout.Smart) emptyList() else buildList {
                val (buckets, uncat) = live.smart.group(filtered) { it.id }
                for ((cat, list) in buckets) {
                    add(SmartSection(id = cat.id, categoryId = cat.id, title = cat.name, symbol = cat.symbol, threads = list))
                }
                if (uncat.isNotEmpty()) {
                    add(SmartSection(id = "uncategorized", categoryId = null, title = "Uncategorized", symbol = "tray", threads = uncat))
                }
            }

            return ListShape(
                live, pick,
                unreadIds = unread,
                filtered = filtered,
                groups = groups,
                gtd = gtd,
                smart = smart,
                pinned = if (searching) emptyList() else ThreadGrouping.pinned(threads),
                nested = ThreadGrouping.nested(filtered),
                nestedGroups = groups.associate { it.id to ThreadGrouping.nested(it.threads) },
                nestedGtd = gtd.associate { it.id to ThreadGrouping.nested(it.threads) },
                nestedSmart = smart.associate { it.id to ThreadGrouping.nested(it.threads) },
                // What the rows at the foot of the list open.
                backgroundCount = if (searching) 0 else threads.count { BackgroundSessions.tucked(it, favorited(it)) },
                archivedCount = if (searching || gtdLayout) 0 else threads.count { it.isArchived },
                spoke = if (pick.hubIds.isEmpty()) emptyMap() else buildMap { for (t in threads) if (t.id in pick.hubIds) put(t.id, t.updatedAt) },
                warmIds = (threads.filter { it.sidebarPinSlot != null }.take(4) + threads.take(8)).map { it.id }.distinct(),
            )
        }
    }
}

/**
 * When the page is given what changed. The first change after a quiet
 * moment is shown at once; those that follow gather, for [ON_SCREEN_MS]
 * while the list is on screen, for [COVERED_MS] while a page covers it. A
 * page's slide over the list, or off it, gets its frames to itself, and
 * while a [hand] is on the list no row changes place.
 */
internal class ListPace(private val now: () -> Long = SystemClock::uptimeMillis) {
    var covered by mutableStateOf(false); private set
    val hand = ListHand(now)
    private var turnedAt = Long.MIN_VALUE / 2

    fun cover(on: Boolean) {
        if (covered == on) return
        covered = on
        turnedAt = now()
    }

    /**
     * Follows [live], working out each change on [on] and handing it to
     * [show]. [shown] is what the page has now; [urgent] says a change can't
     * wait: a list where there was none, another computer's.
     */
    suspend fun <L, S> follow(
        live: () -> L,
        shown: () -> L,
        urgent: (L, L) -> Boolean,
        on: CoroutineContext,
        work: (L) -> S,
        show: (S) -> Unit,
    ) {
        fun cantWait() = urgent(shown(), live())
        snapshotFlow(live).collect { first ->
            if (first == shown()) return@collect
            while (true) {
                calm(::cantWait)
                // Read again: more may have come meanwhile.
                val latest = live()
                if (latest == shown()) break
                val next = withContext(on) { work(latest) }
                // A finger may have come down while it was worked out.
                if (!covered && hand.on && !cantWait()) continue
                show(next)
                break
            }
            val wasCovered = covered
            withTimeoutOrNull(if (wasCovered) COVERED_MS else ON_SCREEN_MS) {
                snapshotFlow { cantWait() || (wasCovered && !covered) }.first { it }
            }
        }
    }

    /** Waits for a slide under way to end, and for the hand to be off. */
    private suspend fun calm(cantWait: () -> Boolean) {
        while (!cantWait()) {
            val slide = turnedAt + SLIDE_MS - now()
            val turned = covered
            if (slide > 0) {
                withTimeoutOrNull(slide) { snapshotFlow { cantWait() || covered != turned }.first { it } }
            } else if (!covered && hand.held) {
                hand.settled { cantWait() || covered != turned }
            } else {
                return
            }
        }
    }

    companion object {
        const val ON_SCREEN_MS = 250L
        const val COVERED_MS = 2_000L
        /** A page's slide (NavStack: a 0.35 s spring) and a little more. */
        const val SLIDE_MS = 450L
    }
}

/**
 * The list the page shows, and the one a finger is about to ask for. Working
 * one out walks every chat, which with thousands of them is a good part of a
 * frame, so as little as possible of it is done while a frame waits:
 *
 *  - another layout ([ThreadsLayout]) is worked out while the finger is
 *    still on its title ([ready]);
 *  - a search is worked out beside the keyboard: the letters show at once,
 *    the rows they find a moment later;
 *  - a page opened again starts from the list it was left with.
 *
 * Any other choice is worked out in place, so the page never shows a frame
 * of the old one: a chat swiped away would snap back.
 */
internal class ListShapes {
    /** What the page shows, or showed last. */
    var last: ListShape? = null; private set
    @Volatile private var ahead: ListShape? = null

    fun show(shape: ListShape) { last = shape }

    /** A page begins with these: what a search had found is not its list. */
    fun open(): ListShapes {
        if (last?.pick?.query?.isNotBlank() == true) last = null
        ahead = null
        return this
    }

    /** The list of [layout], with all else as it is now. */
    fun ready(layout: ThreadsLayout) {
        val from = last ?: return
        val pick = from.pick.copy(layout = layout)
        if (layout == from.pick.layout || ahead?.let { it.live === from.live && it.pick == pick } == true) return
        ahead = ListShape.of(from.live, pick)
    }

    /** What to begin with for [pick]: its list, or the last one while words
     *  typed since are looked for. [live] tells what the computer has sent. */
    fun start(pick: ListShape.Pick, live: () -> ListShape.Live): ListShape {
        val was = last
        val made = ahead
        ahead = null
        return when {
            was == null -> ListShape.of(live(), pick)
            was.pick == pick -> was
            // Same computer, other words: [ListPace.follow] brings them.
            was.pick.query != pick.query && was.pick.pairingId == pick.pairingId -> was
            made != null && made.live === was.live && made.pick == pick -> made
            else -> ListShape.of(live(), pick)
        }
    }

    companion object {
        private val kept = WeakHashMap<AppModel, ListShapes>()

        /** Kept with the app, so the page finds them when it opens again. */
        fun of(app: AppModel): ListShapes = synchronized(kept) { kept.getOrPut(app) { ListShapes() } }
    }
}

@Composable
internal fun rememberListShape(app: AppModel, pick: ListShape.Pick, pace: ListPace): ListShape {
    val shapes = remember(app) { ListShapes.of(app).open() }
    // Opened again after something came in: shown as it was left for the
    // frame it opens in, and brought up to date before it has slid in.
    val behind = remember(app) { Snapshot.withoutReadObservation { shapes.last?.takeIf { it.live != ListShape.live(app) } } }
    val shape = remember(app, pick) {
        mutableStateOf(Snapshot.withoutReadObservation { shapes.start(pick) { ListShape.live(app) } })
    }
    val now = shape.value
    SideEffect { shapes.show(now) }
    LaunchedEffect(pace) { pace.hand.watch() }
    LaunchedEffect(shape, pace) {
        pace.follow(
            live = { ListShape.live(app) },
            // None of this choice yet: what is shown is for other words.
            shown = { shape.value.takeIf { it.pick == pick }?.live },
            urgent = { old, new -> old == null || new == null || shape.value === behind || old.loaded != new.loaded || old.threads.isEmpty() != new.threads.isEmpty() || old.smart != new.smart },
            on = Dispatchers.Default,
            work = { ListShape.of(it!!, pick) },
            show = { shape.value = it },
        )
    }
    return now
}
