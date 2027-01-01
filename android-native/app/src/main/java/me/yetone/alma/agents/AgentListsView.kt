// The two indexes behind the agents home: every workspace on the Mac, and
// every agent across them, sorted by what it needs from you.
// Port of Agents/AgentListsView.swift.

package me.yetone.alma.agents

import me.yetone.alma.design.lift
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectDragGestures
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.material3.pulltorefresh.rememberPullToRefreshState
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.compose.ui.zIndex
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.R
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.*
import me.yetone.alma.support.L10n
import androidx.compose.material.icons.filled.Eco
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.Haptics
import kotlin.math.roundToInt

/** Every workspace, with how many tabs and agents it holds and the most
 *  pressing state among them. A tap opens the workspace's tabs. */
@Composable
fun SpacesView() {
    val app = LocalApp.current ?: return
    val nav = LocalNav.current
    var spaceSort by remember { mutableStateOf(AgentSort.of(Defaults.string("agents.sortSpaces"))) }
    var editing by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()

    // Every paired computer's workspaces, each computer's together.
    val fleet = app.agentFleet()
    val snapshot = fleet?.snapshot ?: HerdrSnapshot.empty
    val sorted = snapshot.workspaces(spaceSort)
    val spaces = fleet?.byComputer(sorted) ?: sorted
    // herdr's order is each computer's own: reordering is for one.
    val single = if (fleet?.many == true) null else fleet?.single

    AgentListPage(
        title = "Spaces",
        onRefresh = { fleet?.kick() },
        trailing = {
            if (editing) {
                NavTextButton("Done") { editing = false }
            } else if (spaces.size > 1 && single != null) {
                // A plain toolbar Button(systemImage:) takes the app tint (AccentColor);
                // dark glass lifts #61AFEF to (118,199,255), light reads it exactly.
                NavCircleButton("line.3.horizontal", "Reorder", tint = if (LocalDark.current) Color(0xFF76C7FF) else Theme.accent) {
                    spaceSort = AgentSort.Herdr
                    Defaults.set("agents.sortSpaces", AgentSort.Herdr.raw)
                    editing = true
                }
            }
        },
        overlay = {
            if (snapshot.workspaces.isEmpty()) {
                ContentUnavailable("No workspaces", "square.stack", "Open a folder on your computer to start an agent in it.")
            }
        },
    ) {
        if (spaces.isNotEmpty()) {
            item("spaces") {
                // A headerless insetGrouped section starts 35pt under the bar.
                IosSection(modifier = Modifier.padding(top = 27.dp)) {
                    if (editing && spaceSort == AgentSort.Herdr) {
                        // Drag to reorder, in herdr's own order only.
                        AgentReorderRows(spaces, { it.id }, onMove = { from, offset ->
                            val agents = single?.model ?: return@AgentReorderRows
                            Haptics.impact(Haptics.Impact.Light)
                            scope.launch { runCatching { agents.move(spaces[from], offset) } }
                        }) { ws -> SpaceRow(snapshot, ws, fleet) }
                    } else {
                        spaces.forEachIndexed { i, ws ->
                            key(ws.id) {
                                IosRow(
                                    onClick = { nav?.push(AgentRoute.workspace(ws.id)) },
                                    separator = i < spaces.lastIndex,
                                    separatorInset = 68.dp,
                                ) {
                                    SpaceRow(snapshot, ws, fleet)
                                    Spacer(Modifier.width(8.dp))
                                    Disclosure()
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun RowScope.SpaceRow(snapshot: HerdrSnapshot, workspace: HerdrWorkspace, fleet: AgentFleet?) {
    val panes = snapshot.panes.filter { it.workspaceID == workspace.id }
    val agents = panes.filter { it.agent != null }
    // The state that most needs a look: an agent waiting beats one at work.
    val top = agents.map { fleet?.shownStatus(it) ?: it.agentStatus }.minByOrNull { it.rank }
    Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        ListLinkTile("folder")
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            T(workspace.label, IosFont.body, Theme.Text.primary, maxLines = 1)
            T(
                spaceSummary(snapshot.tabs(workspace).size, agents.size, workspace.shortFolder ?: panes.firstOrNull()?.shortCwd, fleet?.machine(workspace, snapshot) ?: workspace.machine),
                IosFont.footnote, Sys.secondaryLabel, maxLines = 1,
            )
        }
        StatusTransition(top?.takeIf { it != AgentStatus.Unknown && it != AgentStatus.Idle })
    }
}

private fun spaceSummary(tabs: Int, agents: Int, folder: String?, computer: String? = null): String {
    val parts = listOfNotNull(computer).toMutableList()
    parts.add(if (tabs == 1) "1 tab" else "$tabs tabs")
    if (agents > 0) parts.add(if (agents == 1) "1 agent" else "$agents agents")
    if (folder != null) parts.add(folder)
    return parts.joinToString(" · ")
}

/** Every agent on the Mac, grouped by what it needs: waiting on you first,
 *  then at work, finished, and idle. */
@Composable
fun AllAgentsView() {
    val app = LocalApp.current ?: return
    val nav = LocalNav.current
    val groups = listOf(
        AgentStatus.Blocked to "Needs Input",
        AgentStatus.Working to "Working",
        AgentStatus.Done to "Done",
        AgentStatus.Idle to "Idle",
        AgentStatus.Unknown to "Other",
    )
    val fleet = app.agentFleet()
    val snapshot = fleet?.snapshot ?: HerdrSnapshot.empty
    val agents = snapshot.panes.filter { it.agent != null }

    AgentListPage(
        title = "Agents",
        onRefresh = { fleet?.kick() },
        overlay = {
            if (agents.isEmpty()) {
                ContentUnavailable("No agents", "sparkle", "Agents running in herdr on your computer show up here.")
            }
        },
    ) {
        for ((status, title) in groups) {
            val members = agents.filter { it.agentStatus == status }
            if (members.isNotEmpty()) {
                // A few hundred agents: only the rows near the screen are made
                // (postmortem 707). The status is part of a row's key, or the
                // list would follow the row at its top into another section.
                iosSection(members, { "${status.raw}-${it.id}" }, header = title, id = status.raw) { i, pane ->
                    IosRow(Modifier.beforeTap { app.ready(AgentRoute.pane(pane.id)) }, onClick = { nav?.push(AgentRoute.pane(pane.id)) }, separator = i < members.lastIndex) {
                        AgentRow(snapshot, pane, fleet)
                        Spacer(Modifier.width(8.dp))
                        Disclosure()
                    }
                }
            }
        }
    }
}

@Composable
private fun RowScope.AgentRow(snapshot: HerdrSnapshot, pane: HerdrPane, fleet: AgentFleet?) {
    Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                T(snapshot.name(pane), IosFont.body, Theme.Text.primary, maxLines = 1, modifier = Modifier.weight(1f, fill = false))
                if (pane.sleeping) SleepLeaf()
                pane.effectivePermissionMode?.let { PermissionMark(it) }
            }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                AgentGlyph(pane.agent, Sys.secondaryLabel)
                T(
                    listOfNotNull(snapshot.workspace(pane.workspaceID)?.let { fleet?.machine(it, snapshot) ?: it.machine } ?: fleet?.computer(pane.id), snapshot.workspace(pane.workspaceID)?.label, pane.shortCwd).joinToString(" · "),
                    IosFont.footnote, Sys.secondaryLabel, maxLines = 1,
                )
            }
        }
        StatusTransition(fleet?.shownStatus(pane) ?: pane.agentStatus)
    }
}

/** The small green leaf after an asleep chat's title: the Mac quit its idle
 *  agent and kept the tab, and the first message wakes it (iOS SleepLeaf,
 *  the desktop sidebar's leaf). */
private val sleepLeafColor = Dyn(Color(0xFF5F9A6C), Color(0xFF87AE8D))

@Composable
internal fun SleepLeaf() {
    androidx.compose.material3.Icon(
        androidx.compose.material.icons.Icons.Filled.Eco, L10n.tr("Asleep"),
        Modifier.size(with(androidx.compose.ui.platform.LocalDensity.current) { IosFont.caption2.fontSize.toDp() }),
        tint = sleepLeafColor.value,
    )
}

/** Quiet per-pane permission badge beside a chat's title: desaturated warm
 *  amber shield-slash for full access (`bypass`), muted slate-blue half shield
 *  for Claude auto mode (`auto`), muted checkmark-shield for confirm-each-time
 *  (`ask`). */
private val bypassPermColor = Dyn(Color(0xFFA66A20), Color(0xFFC88A3B))
private val autoPermColor = Dyn(Color(0xFF3872AC), Color(0xFF74AEE0))

internal fun permissionSymbol(mode: String): String = when (mode) {
    "bypass" -> "shield.slash"
    "auto" -> "shield.lefthalf.filled"
    else -> "checkmark.shield"
}

@Composable
internal fun PermissionMark(mode: String, size: androidx.compose.ui.unit.Dp? = null) {
    val tint = when (mode) {
        "bypass" -> bypassPermColor.value
        "auto" -> autoPermColor.value
        else -> Theme.Text.tertiary
    }
    val label = when (mode) {
        "bypass" -> "Full access"
        "auto" -> "Auto mode"
        else -> "Ask every time"
    }
    if (size != null) return Sym(permissionSymbol(mode), size, tint)
    Sym(
        permissionSymbol(mode),
        IosFont.caption2,
        tint,
        contentDescription = L10n.tr(label),
    )
}

internal fun permissionSubmenuItem(pane: HerdrPane, busy: Boolean, onSelect: (String) -> Unit): MenuItem {
    val cur = pane.effectivePermissionMode ?: "ask"
    val items = buildList {
        if (cur == "auto") {
            add(MenuItem("Auto mode", "shield.lefthalf.filled", checked = true, enabled = false, subtitle = "Claude decides when to ask") {})
        }
        add(MenuItem("Ask every time", "checkmark.shield", checked = cur == "ask", enabled = !busy, subtitle = "Confirm each tool call") {
            onSelect("ask")
        })
        add(MenuItem("Full access", "shield.slash", checked = cur == "bypass", enabled = !busy, subtitle = "Skip all permission prompts") {
            onSelect("bypass")
        })
    }
    return MenuItem(
        title = "Permission mode",
        symbol = permissionSymbol(cur),
        children = items,
    )
}

internal fun permissionSectionItems(pane: HerdrPane, busy: Boolean, onSelect: (String) -> Unit): List<MenuItem> {
    val cur = pane.effectivePermissionMode ?: "ask"
    return buildList {
        add(MenuItem.Header("Permission mode"))
        if (cur == "auto") {
            add(MenuItem("Auto mode", checked = true, enabled = false) {})
        }
        add(MenuItem("Ask every time", checked = cur == "ask", enabled = !busy) { onSelect("ask") })
        add(MenuItem("Full access", checked = cur == "bypass", enabled = !busy) { onSelect("bypass") })
    }
}

/** `StatusAccessory(...).id(status).transition(.blurReplace)`. */
@Composable
internal fun StatusTransition(status: AgentStatus?, note: RowNote? = null, inRow: Boolean = false) {
    AnimatedContent(
        status to note,
        transitionSpec = { (fadeIn(Motion.snappy()) + scaleIn(Motion.snappy(), initialScale = 0.9f)) togetherWith fadeOut(Motion.snappy()) },
        label = "status",
    ) { (s, n) -> if (s != null) StatusAccessory(s, n, inRow) }
}

/** A small monochrome mark for the agent in a pane, set before a row's
 *  subtitle in the subtitle's own colour: a terminal for a plain shell,
 *  nothing for agents without a mark. */
@Composable
fun AgentGlyph(agent: String?, tint: androidx.compose.ui.graphics.Color = Theme.Text.secondary, size: androidx.compose.ui.unit.Dp = 11.dp) {
    val kind = AgentKind.of(agent)
    when {
        kind != null -> Image(
            painterResource(kind.drawable), kind.title,
            Modifier.size(size), contentScale = ContentScale.Fit, colorFilter = ColorFilter.tint(tint),
        )
        agent == null -> Box(Modifier.size(size), contentAlignment = Alignment.Center) {
            Sym("terminal", size - 1.dp, tint, contentDescription = "Terminal")
        }
        else -> {}
    }
}

/** `Label(agent.title, image: agent.menuImage)`: the agent's mark in its
 *  own colours, for menus and pickers, where a template would take the
 *  row's tint. */
@Composable
fun AgentMenuMark(agent: AgentKind, size: androidx.compose.ui.unit.Dp = 22.dp) {
    // Grok's and CodeBuddy's marks are one ink: black on a dark menu would
    // vanish, so they take the row's text colour.
    val ink = if (agent == AgentKind.Grok || agent == AgentKind.CodeBuddy) ColorFilter.tint(androidx.compose.material3.LocalContentColor.current) else null
    Image(painterResource(agent.menuDrawable), null, Modifier.size(size), contentScale = ContentScale.Fit, colorFilter = ink)
}

// MARK: - Shared list scaffolding

/** An inset-grouped `List` page: the inline bar over it, pull to refresh
 *  (`.refreshable`), and an overlay centred in the space below the bar. */
@Composable
internal fun AgentListPage(
    title: String,
    onRefresh: () -> Unit,
    titleContent: (@Composable () -> Unit)? = null,
    trailing: @Composable RowScope.() -> Unit = {},
    overlay: @Composable BoxScope.() -> Unit = {},
    /** False for a plain `.grouped` list whose rows sit on the page (the
     *  agents home on a phone, deb79d54). */
    sectionFill: Boolean = true,
    /** Floats along the bottom over the list (the agents home's search). */
    bottomBar: (@Composable BoxScope.() -> Unit)? = null,
    /** The list's scroll, for a page that scrolls it itself. */
    state: androidx.compose.foundation.lazy.LazyListState = rememberLazyListState(),
    /** The pull, for a page that shows something once it is pulled far. */
    pull: androidx.compose.material3.pulltorefresh.PullToRefreshState = rememberPullToRefreshState(),
    /** False where the page stands in for the one below it (herdr over a
     *  phone's chats): its switch goes back, not a chevron. */
    back: Boolean = true,
    /** True when embedded inside `ThreadsView`'s kept-alive phone dual-pane
     *  host: the host provides the shared `NavBar` and `SideSwitch` above. */
    embedded: Boolean = false,
    /** For a list whose rows change places by themselves. */
    hand: ListHand? = null,
    /** Told whether the bar had room for the title. */
    onTitleShown: ((Boolean) -> Unit)? = null,
    content: LazyListScope.() -> Unit,
) {
    val nav = LocalNav.current
    val scope = rememberCoroutineScope()
    var refreshing by remember { mutableStateOf(false) }
    val top = if (embedded) 0.dp else navBarHeight()
    Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        PullToRefreshBox(
            isRefreshing = refreshing,
            onRefresh = {
                refreshing = true
                onRefresh()
                scope.launch {
                    delay(700)
                    refreshing = false
                }
            },
            state = pull,
            modifier = Modifier.fillMaxSize(),
        ) {
            // A stock insetGrouped list: the system's grouped cell fill,
            // white / #1C1C1E (measured (28,28,30) on the dark page).
            CompositionLocalProvider(LocalSectionFill provides if (!sectionFill) null else if (LocalDark.current) Color(0xFF1C1C1E) else Color.White) {
            LazyColumn(
                (if (hand == null) Modifier.fillMaxSize() else Modifier.fillMaxSize().watchHand(hand)).glassSource(),
                state = state,
                contentPadding = PaddingValues(
                    top = if (embedded) 0.dp else top + 8.dp,
                    // With the keyboard up the search field rides on it, and
                    // so must the list's end: rows under the keyboard could
                    // not be scrolled up into sight (X: @Orz_C).
                    bottom = 24.dp + (if (bottomBar != null) WindowInsets.ime.union(iosBottomInsets).asPaddingValues().calculateBottomPadding() + 60.dp else iosBottomInset),
                ),
                content = content,
            )
            }
        }
        Box(Modifier.fillMaxSize().padding(top = top), contentAlignment = Alignment.Center, content = overlay)
        bottomBar?.invoke(this)
        if (!embedded) {
            NavBar(
                title = titleContent ?: { NavTitle(title) },
                leading = {
                    if (back && nav != null && nav.canPop) NavCircleButton("chevron.left", "Back") { nav.pop() }
                    SidebarBackButton()
                    SidebarHideButton()
                },
                trailing = trailing,
                // iOS 26's soft scroll edge: rows washing out and blurring under
                // the bar, not running into its title and buttons.
                scrollEdge = Theme.Surface.background,
                onTitleShown = onTitleShown,
            )
        }
    }
}

/** `List` rows in edit mode with `.onMove`: each dragged by its trailing
 *  grip while the others make room. `onMove` gets the row's index and the
 *  offset SwiftUI's onMove would give, counted before the row is taken out. */
@Composable
internal fun <T> AgentReorderRows(
    items: List<T>,
    key: (T) -> String,
    onMove: (from: Int, offset: Int) -> Unit,
    row: @Composable RowScope.(T) -> Unit,
) {
    var dragging by remember { mutableStateOf<String?>(null) }
    var dragY by remember { mutableFloatStateOf(0f) }
    var rowH by remember { mutableIntStateOf(1) }
    val from = items.indexOfFirst { key(it) == dragging }
    val target = if (from < 0) -1 else (from + (dragY / rowH).roundToInt()).coerceIn(0, items.lastIndex)

    Column {
        items.forEachIndexed { i, item ->
            val id = key(item)
            key(id) {
                val isDragged = id == dragging
                val shift = when {
                    from < 0 || isDragged -> 0f
                    from < target && i in (from + 1)..target -> -rowH.toFloat()
                    from > target && i in target until from -> rowH.toFloat()
                    else -> 0f
                }
                val animShift by animateFloatAsState(shift, Motion.snappy(), label = "shift")
                val lift by animateFloatAsState(if (isDragged) 1.03f else 1f, Motion.snappy(), label = "lift")
                Box(
                    Modifier.zIndex(if (isDragged) 1f else 0f)
                        .onSizeChanged { rowH = maxOf(1, it.height) }
                        .graphicsLayer {
                            translationY = if (isDragged) dragY else animShift
                            scaleX = lift; scaleY = lift
                        }
                        .then(if (isDragged) Modifier.lift(12.dp) else Modifier)
                        .background(Theme.Surface.cell),
                ) {
                    Row(
                        Modifier.fillMaxWidth().heightIn(min = 52.dp).padding(start = 20.dp, top = 11.dp, bottom = 11.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        row(item)
                        Box(
                            Modifier.size(52.dp, 36.dp)
                                .semantics { contentDescription = "Reorder" }
                                .pointerInput(id, items) {
                                    detectDragGestures(
                                        onDragStart = { Haptics.impact(Haptics.Impact.Light); dragging = id; dragY = 0f },
                                        onDragEnd = {
                                            val f = items.indexOfFirst { key(it) == dragging }
                                            val t = if (f < 0) -1 else (f + (dragY / rowH).roundToInt()).coerceIn(0, items.lastIndex)
                                            if (f >= 0 && t != f) onMove(f, if (t > f) t + 1 else t)
                                            dragging = null; dragY = 0f
                                        },
                                        onDragCancel = { dragging = null; dragY = 0f },
                                    ) { change, amount -> change.consume(); dragY += amount.y }
                                },
                            contentAlignment = Alignment.Center,
                        ) { Sym("line.3.horizontal", 17.dp, Sys.tertiaryLabel) }
                    }
                    if (i < items.lastIndex && !isDragged) Hairline(Modifier.align(Alignment.BottomStart).padding(start = 20.dp))
                }
            }
        }
    }
}
