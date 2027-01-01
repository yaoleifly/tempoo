// The chat list's rows, one kind for each line ChatLines works out. A chat is
// its title and, at the end, what it wants from you; a chat with nothing to
// say shows only its title. Mirrors iOS ChatLines.swift.

package me.yetone.alma.threads

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import me.yetone.alma.app.ThreadWaitingKind
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.ComposerDrafts
import me.yetone.alma.design.*
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n
import kotlinx.coroutines.launch
import java.text.NumberFormat
import java.time.LocalDate
import java.time.ZoneId
import java.util.Locale

/** The day and the way times are told, the same for every row. */
@Immutable
internal data class ListClock(val today: LocalDate, val zone: ZoneId, val locale: Locale, val hour24: Boolean)

/** What a line does, apart from a chat's own row ([RowActions]). */
@Stable
internal class LineActions(
    /** A project, a section or a thread group: folded, or opened again. */
    val collapse: (String, Boolean) -> Unit,
    val reveal: (String) -> Unit,
    val showAll: (String) -> Unit,
    val groupMenu: (ChatLine.Group) -> List<MenuItem>,
    val foot: (ChatLine.Foot.What) -> Unit,
    val openSettings: () -> Unit = {},
    val retrySmart: () -> Unit = {},
)

private val rowTitle @Composable get() = IosFont.callout.copy(fontSize = 16.5.sp).pitch(21.sp)
private val rowEnd @Composable get() = IosFont.footnote.copy(fontSize = 12.5.sp).pitch(16.sp)
private val quiet @Composable get() = IosFont.subheadline.copy(fontSize = 14.sp).pitch(18.sp)
private fun TextStyle.tnum() = copy(fontFeatureSettings = "tnum")
private fun count(n: Int) = NumberFormat.getIntegerInstance().format(n)

@Composable
internal fun ChatLineView(line: ChatLine, clock: ListClock, a: RowActions, l: LineActions) {
    when (line) {
        is ChatLine.Chat -> ChatLineRow(line, clock, a)
        is ChatLine.Threads -> ThreadsLine(line, l)
        is ChatLine.Label -> LabelLine(line, clock, l)
        is ChatLine.SmartBanner -> SmartBannerLine(line, l)
        is ChatLine.More -> QuietLine(
            if (line.revealed) "Show recent only" else "${line.hidden} more", Modifier.pressableRow { l.reveal(line.id) })
        is ChatLine.FilterEmpty -> FilterEmptyLine { l.showAll(line.id) }
        is ChatLine.Skeleton -> SkeletonLine(line.i)
        is ChatLine.Empty -> EmptyLine(line.why)
        is ChatLine.Foot -> FootLine(line) { l.foot(line.what) }
    }
}

// MARK: A chat

@Composable
private fun ChatLineRow(line: ChatLine.Chat, clock: ListClock, a: RowActions) {
    val t = line.thread
    val start = ChatHome.margin + (line.depth.coerceAtMost(3) * 16).dp
    val waiting = if (line.waiting) a.app.waitingKind(t.id) else null
    ChatRowFrame(t, line.unread, a, LocalChatHomeLook.current?.page ?: Theme.Surface.background, preview = {
        Box(Modifier.fillMaxSize().padding(start = start, end = ChatHome.margin), contentAlignment = Alignment.CenterStart) {
            ChatLineText(line, waiting, clock, a)
        }
    }) { menu ->
        val picked = a.picking?.contains(t.id)
        val open = LocalSidebarSelection.current == t.id
        Row(
            Modifier.fillMaxWidth()
                .then(if (open) Modifier.padding(horizontal = 10.dp).clip(RoundedCornerShape(12.dp)).background(Sys.fill) else Modifier)
                .then(if (picked == null) Modifier.beforeTap { a.app.ready(t.id) } else Modifier)
                .pressableRow(onLongClick = menu) { if (picked != null) a.pick?.invoke(t.id) else a.open(t) }
                .padding(start = if (open) start - 10.dp else start, end = if (open) ChatHome.margin - 10.dp else ChatHome.margin),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            // In select mode a row is a check, not a way in.
            if (picked != null) {
                Sym(if (picked) "checkmark.circle.fill" else "circle", IosFont.title3, if (picked) Theme.accent else Theme.Text.tertiary)
                Spacer(Modifier.width(12.dp))
            }
            Box(Modifier.weight(1f)) {
                ChatLineText(line, waiting, clock, a) {
                    val fold = a.leadFold
                    if (line.kids > 0 && fold != null && picked == null) {
                        LeadFoldToggle(line.kids, fold.folded(t.id, line.isLead)) { fold.flip(t.id, line.isLead) }
                    }
                }
            }
        }
    }
}

/** [fold]: a Lead's, before what the row says at its end, which stands on
 *  one line down the list. */
@Composable
private fun ChatLineText(line: ChatLine.Chat, waiting: ThreadWaitingKind?, clock: ListClock, a: RowActions, fold: @Composable () -> Unit = {}) {
    val t = line.thread
    val app = a.app
    Row(
        Modifier.fillMaxWidth().heightIn(min = 41.dp).padding(vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
            // Outlined while the change is on its way.
            val pending = app.pendingFavorites[t.id]
            if (pending == true || pending == null && t.isFavorited) {
                Sym(if (pending == null) "star.fill" else "star", 10.5.dp, Theme.Text.tertiary, contentDescription = "Favorite")
            }
            T(t.displayTitle, if (waiting != null || line.unread) rowTitle.semibold else rowTitle, Theme.Text.primary, maxLines = 1)
        }
        fold()
        when {
            waiting != null -> T(if (waiting == ThreadWaitingKind.Approval) "Your approval" else "Your answer", rowEnd.medium, Theme.Status.waiting, maxLines = 1)
            app.isThreadWorking(t) -> {
                val label = L10n.tr("Working…")
                WorkingGrid(Modifier.semantics { contentDescription = label })
            }
            line.unread -> MarkDot(FaceMark.Unread)
            ComposerDrafts.hasDraft(app.pairing?.id, t.id) -> T("Draft", rowEnd, Theme.Text.tertiary, maxLines = 1)
            line.tail == ChatLine.Tail.Time ->
                T(ChatDays.short(t.updatedAt, clock.today, clock.zone, clock.locale, clock.hour24), rowEnd.tnum(), Theme.Text.tertiary, maxLines = 1)
            line.tail == ChatLine.Tail.Project && line.project != null ->
                T(line.project, rowEnd, Theme.Text.tertiary, Modifier.widthIn(max = 130.dp), maxLines = 1)
        }
    }
}

@Composable
private fun MarkDot(mark: FaceMark) {
    val label = L10n.tr(mark.spoken)
    Box(Modifier.size(8.dp).background(mark.color, CircleShape).semantics { contentDescription = label })
}

/**
 * What every chat's row does, whatever it looks like: a swipe marks it read,
 * stars it or deletes it, and held it opens its menu over [preview], the row
 * drawn again.
 */
@Composable
internal fun ChatRowFrame(
    t: ChatThread,
    unread: Boolean,
    a: RowActions,
    background: androidx.compose.ui.graphics.Color,
    preview: @Composable () -> Unit,
    row: @Composable (openMenu: () -> Unit) -> Unit,
) {
    var menu by remember { mutableStateOf(false) }
    val app = a.app
    val anchor = rememberContextMenuAnchor()
    Box(Modifier.contextMenuAnchor(anchor)) {
        val starred = app.isFavorited(t)
        SwipeRow(
            leading = listOfNotNull(
                if (unread) SwipeAction("Mark as Read", "checkmark.message", Theme.Swipe.neutral, stays = true) { Haptics.selection(); app.markReadHere(t.id) } else null,
                SwipeAction(if (starred) "Unfavorite" else "Favorite", if (starred) "star.slash" else "star", Theme.Swipe.pin, stays = true) {
                    Haptics.selection(); app.scope.launch { app.toggleFavorite(t) }
                },
            ),
            trailing = listOfNotNull(
                // Swiped all the way, an archived chat comes back, as on iOS.
                if (!a.gtdLayout && t.isArchived) SwipeAction("Unarchive", "tray", Theme.Swipe.pin) {
                    Haptics.selection(); app.scope.launch { app.unarchiveThread(t.id) }
                } else null,
                SwipeAction("Delete", "trash", Theme.Swipe.destructive) {
                    Haptics.impact(Haptics.Impact.Medium); app.undoDelete.delete(setOf(t.id))
                },
            ),
        ) { row { Haptics.impact(Haptics.Impact.Medium); menu = true } }
        val online = app.status.isOnline
        // Read only for a menu on its way: every row would draw again at each
        // chat's update (postmortem/414).
        val opening = menu || anchor.nearing
        val busy = opening && app.archiveBlocked(t)
        val pickedIds = a.picking?.takeIf { t.id in it }
        IosContextMenu(menu, { menu = false }, if (pickedIds != null && a.picked != null) {
            if (opening) a.picked.menu(app.threads.filter { it.id in pickedIds }) else emptyList()
        } else listOfNotNull(
            MenuItem("Rename", "pencil", enabled = online) { a.rename(t) },
            if (unread) MenuItem("Mark as Read", "checkmark.message") { app.markReadHere(t.id) } else null,
            MenuItem("Copy Reference", "at") { a.copyReference(t) },
            if (a.gtdLayout) MenuItem("Set Status", "checklist", enabled = online, children = ThreadGrouping.GTD_STATUSES.map { st ->
                MenuItem(st.title, st.symbol, checked = t.gtdStatus == st.id, enabled = online && !(st.id == "archived" && busy)) {
                    Haptics.selection()
                    app.scope.launch { app.setThreadStatus(t.id, st.id) }
                }
            }) else null,
            if (a.smartLayout && app.smartCategories.categories.isNotEmpty()) {
                val assigned = app.smartCategories.assignments[t.id]?.categoryId
                MenuItem(
                    "Smart Category", "sparkles", enabled = online,
                    children = app.smartCategories.orderedCategories.map { cat ->
                        MenuItem(cat.name, cat.symbol, checked = assigned == cat.id, enabled = online) {
                            Haptics.selection()
                            app.scope.launch { app.assignSmartCategory(t.id, cat.id) }
                        }
                    } + listOf(
                        MenuItem.Divider,
                        MenuItem("Move to Uncategorized", "tray", checked = assigned.isNullOrEmpty(), enabled = online) {
                            Haptics.selection()
                            app.scope.launch { app.assignSmartCategory(t.id, "") }
                        },
                    ),
                )
            } else null,
            if (!a.gtdLayout && t.isArchived) MenuItem("Unarchive", "tray", enabled = online) { app.scope.launch { app.unarchiveThread(t.id) } } else null,
            if (!a.gtdLayout && !t.isArchived && !busy) MenuItem("Archive", "archivebox", enabled = online) { app.scope.launch { app.archiveThread(t.id) } } else null,
            MenuItem(if (starred) "Unfavorite" else "Favorite", if (starred) "star.slash" else "star") { app.scope.launch { app.toggleFavorite(t) } },
            if (a.picking == null && a.pick != null) MenuItem("Select", "checkmark.circle") { a.pick.invoke(t.id) } else null,
            MenuItem("Delete", "trash", destructive = true) { app.undoDelete.delete(setOf(t.id)) },
        ), anchor, previewBackground = background, preview = preview)
    }
}

// MARK: Between the chats

/** A group's name over its chats: a day, Pinned, a project, a GTD section. */
@Composable
private fun LabelLine(line: ChatLine.Label, clock: ListClock, l: LineActions) {
    when (line) {
        is ChatLine.Day -> PlainLabel(ChatDays.title(line.date, clock.today, clock.locale), line.first)
        is ChatLine.Pinned -> PlainLabel("Pinned", line.first)
        is ChatLine.Group -> {
            var menu by remember { mutableStateOf(false) }
            val anchor = rememberContextMenuAnchor()
            val state = L10n.tr(if (line.collapsed) "Collapsed" else "Expanded")
            Box(Modifier.contextMenuAnchor(anchor)) {
                GroupLabel(line, Modifier
                    .pressableRow(onLongClick = { Haptics.impact(Haptics.Impact.Medium); menu = true }) { l.collapse(line.id, !line.collapsed) }
                    .semantics { heading(); stateDescription = state })
                IosContextMenu(menu, { menu = false }, if (menu) l.groupMenu(line) else emptyList(), anchor,
                    previewBackground = LocalChatHomeLook.current?.page ?: Theme.Surface.background) { GroupLabel(line, Modifier) }
            }
        }
    }
}

private val labelStyle @Composable get() = rowEnd.medium

private fun Modifier.label(first: Boolean): Modifier =
    fillMaxWidth().padding(start = ChatHome.margin, end = ChatHome.margin, top = if (first) 12.dp else 16.dp, bottom = 3.dp).heightIn(min = 18.dp)

@Composable
private fun PlainLabel(title: String, first: Boolean) {
    Box(Modifier.label(first).semantics { heading() }, contentAlignment = Alignment.CenterStart) {
        T(title, labelStyle, Theme.Text.tertiary, maxLines = 1)
    }
}

@Composable
private fun GroupLabel(line: ChatLine.Group, modifier: Modifier) {
    Row(modifier.label(line.first), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        val ink = Theme.Text.tertiary
        line.tint?.let(::labelColor)?.let { Box(Modifier.size(6.dp).background(it, CircleShape)) }
        line.symbol?.let { Sym(it, 11.dp, ink) }
        T(line.title, labelStyle, ink, Modifier.weight(1f, fill = false), maxLines = 1)
        if (line.filter != 0) Sym("line.3.horizontal.decrease", 10.dp, ink, contentDescription = "Filter Chats")
        if (line.collapsed) {
            T(count(line.count), rowEnd.tnum(), ink, maxLines = 1)
            Sym("chevron.right", 9.dp, ink)
        }
        if (line.news != null) {
            Spacer(Modifier.weight(1f))
            MarkDot(line.news)
        }
    }
}

/** Status banner at the top of the Smart Classification layout. */
@Composable
private fun SmartBannerLine(line: ChatLine.SmartBanner, l: LineActions) {
    Row(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = ChatHome.margin, vertical = 8.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(Sys.fill)
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        when (val k = line.kind) {
            ChatLine.SmartBanner.Kind.Classifying -> {
                Spinner(SpinnerSize.small, Theme.Text.secondary)
                T("Classifying…", IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f), maxLines = 1)
            }
            ChatLine.SmartBanner.Kind.NoToolModel -> {
                Sym("sparkles", 13.dp, Theme.Text.secondary)
                T(
                    "Configure a Tool Model in Settings to enable smart classification.",
                    IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f),
                )
                Box(
                    Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .background(Theme.Surface.background)
                        .pressable { Haptics.selection(); l.openSettings() }
                        .padding(horizontal = 10.dp, vertical = 6.dp),
                ) {
                    T("Open Settings", IosFont.footnote.medium, Theme.accent, maxLines = 1)
                }
            }
            is ChatLine.SmartBanner.Kind.Failed -> {
                Sym("exclamationmark.triangle", 13.dp, Theme.Status.waiting)
                T(
                    k.message.ifBlank { "Smart classification failed." },
                    IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f), maxLines = 2,
                )
                Box(
                    Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .background(Theme.Surface.background)
                        .pressable { Haptics.selection(); l.retrySmart() }
                        .padding(horizontal = 10.dp, vertical = 6.dp),
                ) {
                    T("Retry", IosFont.footnote.medium, Theme.accent, maxLines = 1)
                }
            }
        }
    }
}

/** A row that says one quiet thing: how many more there are, the way to the
 *  archived chats. */
@Composable
private fun QuietLine(title: String, modifier: Modifier, number: Int? = null, start: Dp = ChatHome.margin, end: @Composable RowScope.() -> Unit = {}) {
    Row(
        modifier.fillMaxWidth().heightIn(min = 38.dp).padding(start = start, end = ChatHome.margin),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp),
    ) {
        T(title, quiet, Theme.Text.secondary, Modifier.weight(1f, fill = false), maxLines = 1)
        if (number != null) T(count(number), quiet.tnum(), Theme.Text.tertiary, maxLines = 1)
        end()
    }
}

/** A thread group made on the computer, over its chats. */
@Composable
private fun ThreadsLine(line: ChatLine.Threads, l: LineActions) {
    val state = L10n.tr(if (line.collapsed) "Collapsed" else "Expanded")
    QuietLine(
        line.group.name,
        Modifier.pressableRow { l.collapse(threadGroupKey(line.group.id), !line.collapsed) }.semantics { heading(); stateDescription = state },
        number = line.count,
    ) { Sym(if (line.collapsed) "chevron.right" else "chevron.down", 9.5.dp, Theme.Text.tertiary) }
}

/** A filter that lets no chat of a project through: said, with a way out. */
@Composable
private fun FilterEmptyLine(showAll: () -> Unit) {
    QuietLine("No matching chats", Modifier) {
        Spacer(Modifier.weight(1f))
        Box(Modifier.pressableRow(onClick = showAll).heightIn(min = 38.dp), contentAlignment = Alignment.Center) {
            T("Show All Chats", quiet, Theme.Text.primary, maxLines = 1)
        }
    }
}

@Composable
private fun FootLine(line: ChatLine.Foot, open: () -> Unit) {
    val route = line.what.route
    val picked = route != null && LocalSidebarSelection.current == route
    val spoken = line.count?.let { L10n.tr(if (it == 1) "1 chat" else "$it chats") }
    QuietLine(
        line.what.title,
        (if (line.first) Modifier.padding(top = 18.dp) else Modifier).then(if (picked) Modifier.padding(horizontal = 10.dp).clip(RoundedCornerShape(12.dp)).background(Sys.fill) else Modifier)
            .pressableRow(onClick = open)
            .semantics { if (spoken != null) stateDescription = spoken },
        number = line.count,
        start = if (picked) ChatHome.margin - 10.dp else ChatHome.margin,
    )
}

internal val ChatLine.Foot.What.title: String
    get() = when (this) {
        ChatLine.Foot.What.NewProject -> "New Project…"
        ChatLine.Foot.What.Sessions -> "Background sessions"
        ChatLine.Foot.What.Archived -> "Archived"
        ChatLine.Foot.What.Trash -> "Recently Deleted"
    }

/** The page it opens; none for a new project. */
internal val ChatLine.Foot.What.route: String?
    get() = when (this) {
        ChatLine.Foot.What.NewProject -> null
        ChatLine.Foot.What.Sessions -> BackgroundSessions.ROUTE
        ChatLine.Foot.What.Archived -> ArchivedThreads.ROUTE
        ChatLine.Foot.What.Trash -> RecentlyDeleted.ROUTE
    }

@Composable
private fun EmptyLine(why: ChatLine.Empty.Why) {
    Column(Modifier.fillMaxWidth().padding(horizontal = ChatHome.margin, vertical = 14.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        T(when (why) {
            ChatLine.Empty.Why.Search -> "No results"
            ChatLine.Empty.Why.Filter -> "No chats here"
            ChatLine.Empty.Why.None -> "No chats yet"
        }, IosFont.callout, Theme.Text.secondary)
        if (why == ChatLine.Empty.Why.Filter) T("Clear or switch the filter to see other chats.", IosFont.footnote, Theme.Text.tertiary)
    }
}

private val skeletonWidths = listOf(210.dp, 150.dp, 240.dp, 180.dp)

/** The list before the computer has answered. */
@Composable
private fun SkeletonLine(i: Int) {
    Box(Modifier.fillMaxWidth().height(41.dp).padding(horizontal = ChatHome.margin), contentAlignment = Alignment.CenterStart) {
        Box(Modifier.width(skeletonWidths[i % skeletonWidths.size]).height(11.dp)
            .background(LocalChatHomeLook.current?.disc ?: Theme.Personal.mascotDisc, RoundedCornerShape(5.dp)))
    }
}
