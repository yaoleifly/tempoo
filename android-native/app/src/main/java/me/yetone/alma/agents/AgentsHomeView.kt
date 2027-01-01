// The coding agents running in herdr on the Mac: who needs you, then the
// agents at work, then everything settled (or every tab by workspace). Reached from the threads list; its pages ride on the
// same navigation path, so a notification can open one directly.
// Port of Agents/AgentsHomeView.swift.

package me.yetone.alma.agents

import me.yetone.alma.artifacts.ScreenLiveModel
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.expandVertically
import androidx.compose.animation.shrinkVertically
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.togetherWith
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.graphics.drawscope.drawIntoCanvas
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInParent
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import me.yetone.alma.app.LocalApp
import me.yetone.alma.settings.Feature
import me.yetone.alma.settings.QuotaSheet
import me.yetone.alma.settings.shows
import me.yetone.alma.design.*
import me.yetone.alma.design.Ambient
import me.yetone.alma.design.ambientFrames
import me.yetone.alma.design.ambientSwing
import me.yetone.alma.design.rememberAmbient
import me.yetone.alma.design.rememberSheetState
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n

/** How many rows Needs You shows before "N more". */
private const val TRAY_ROWS = 3

/** Stands in at the top for Needs You once it scrolled away: how many wait
 *  on you, how many finished unread. A tap scrolls back up to them. */
@Composable
internal fun QueuePill(blocked: Int, done: Int, tap: () -> Unit) {
    val style = IosFont.subheadline.semibold.copy(fontFeatureSettings = "tnum")
    Row(
        Modifier.floatingChrome(CircleShape)
            .pressable(onClick = tap)
            .semantics { contentDescription = L10n.tr("$blocked waiting on you, $done finished") }
            .padding(horizontal = 14.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (blocked > 0) Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
            AgentStatusDot(AgentStatus.Blocked)
            T("$blocked", style, Theme.Text.primary, maxLines = 1)
        }
        if (done > 0) Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
            AgentStatusDot(AgentStatus.Done)
            T("$done", style, Theme.Text.primary, maxLines = 1)
        }
        Sym("arrow.up", IosFont.caption.semibold, Theme.Text.secondary)
    }
}

/** The per-computer list of chats put off until later. */
internal const val LATER_KEY = "agents.later"

/** The per-computer set of parent tab ids whose child sessions are manually collapsed. */
internal const val FOLDED_PARENTS_KEY = "agents.foldedParents"

internal data class ParentFoldControl(
    val folded: Boolean,
    val hiddenCount: Int,
    val toggle: () -> Unit,
)

/** `tabID\t<unix seconds>` lines, as iOS keeps them. */
internal fun laterParse(raw: String): Map<String, java.time.Instant> {
    val out = HashMap<String, java.time.Instant>()
    for (line in raw.split("\n")) {
        val parts = line.split("\t")
        val secs = parts.getOrNull(1)?.toLongOrNull() ?: continue
        if (parts[0].isNotEmpty()) out[parts[0]] = java.time.Instant.ofEpochSecond(secs)
    }
    return out
}

internal fun laterFormat(map: Map<String, java.time.Instant>): String =
    map.entries.sortedBy { it.key }.joinToString("\n") { "${it.key}\t${it.value.epochSecond}" }

/** Non-state holder so an off-screen kept-alive [AgentsHomeView] stops
 *  observing live herdr snapshot ticks while hidden (0% background CPU) and
 *  still keeps its laid-out list ready at 0ms when switched back. */
private class AgentsFrozenState {
    var snapshot: HerdrSnapshot = HerdrSnapshot.empty
    var urgent: List<HerdrPane> = emptyList()
    var seeded: Boolean = false
}

/** The list under an open page (PM-382): while a page covers it, it reads
 *  each computer's snapshot as it last showed it, so a herdr tick (about one
 *  a second while agents work) no longer works the whole list out again
 *  under the chat. Everything else stays live: PR, read, pin, goal and mute
 *  marks read the computers' own maps, and only the snapshot is held, so
 *  the held list looks just as it did. Held the same way while a [hand] is
 *  on the list: no agent changes places under the thumb (postmortem/621). */
private class ListHold {
    /** Plain, so holding or letting go never recomposes the list by itself. */
    var covered = false
    /** Moving rows by hand: each step must show. */
    var reordering = false
    /** The list was asked for while the hand held it. */
    var missed = false
    val hand = ListHand()
    var snapshots: Map<String, HerdrSnapshot>? = null
    val held: Boolean get() = covered || (
        !reordering && snapshots?.values?.any { it.tabs.isNotEmpty() } == true && Snapshot.withoutReadObservation { hand.held }
    )
    /** Bumped to let go: the list reads live again. */
    var released by mutableIntStateOf(0)
}

/** Reads whether the list's layer is covered in a scope of its own, so the
 *  list doesn't recompose when a push ends or a pop starts. Back on top, it
 *  lets go after the slide, not on its first frame. */
@Composable
private fun ListHoldProbe(hold: ListHold) {
    val active = LocalLayerActive.current
    LaunchedEffect(active) {
        if (!active) {
            hold.covered = hold.snapshots != null
            return@LaunchedEffect
        }
        if (!hold.covered) return@LaunchedEffect
        kotlinx.coroutines.delay(450)
        hold.covered = false
        hold.released += 1
    }
    LaunchedEffect(hold) { hold.hand.watch() }
    LaunchedEffect(hold) {
        while (true) {
            snapshotFlow { hold.hand.on }.first { it }
            hold.hand.settled()
            if (hold.missed) {
                hold.missed = false
                hold.released += 1
            }
        }
    }
}

/** How many times the list's body ran, for tests. */
internal object AgentsHomeStats { @JvmField var bodies = 0 }

/** The agents home, or (with `workspaceID`) the page a space opens. */
@Composable
fun AgentsHomeView(
    workspaceID: String? = null,
    /** Embedded beside Alma's chats in the phone's kept-alive dual-pane host
     *  (shares the host's NavBar and SideSwitch so switching never tears down). */
    embeddedInPhoneHost: Boolean = false,
    /** False while kept alive off-screen on the Alma side: pauses live snapshot
     *  observation and background timers until switched back. */
    isActive: Boolean = true,
    /** Whether this embedded view renders its bottom toolbar (prevents overlap
     *  during interactive drag between Alma and herdr). */
    showBottomBar: Boolean = true,
) {
    val app = LocalApp.current ?: return
    AgentsHomeStats.bodies += 1
    val frozen = remember { AgentsFrozenState() }
    var seedTick by remember { mutableIntStateOf(0) }
    val nav = LocalNav.current
    val scope = rememberCoroutineScope()
    var renaming by remember { mutableStateOf<HerdrTab?>(null) }
    var newLabel by remember { mutableStateOf("") }
    var closing by remember { mutableStateOf<HerdrTab?>(null) }
    var renamingSpace by remember { mutableStateOf<HerdrWorkspace?>(null) }
    var closingSpace by remember { mutableStateOf<HerdrWorkspace?>(null) }
    /** The workspace a new Claude tab is starting in. */
    var starting by remember { mutableStateOf<String?>(null) }
    var startError by remember { mutableStateOf<String?>(null) }
    // A worktree that failed after its page was left.
    LaunchedEffect(PendingTabs.lost) { PendingTabs.lost?.let { startError = it; PendingTabs.lost = null } }
    /** The one workspace shown, or empty for all of them. */
    var selected by remember { mutableStateOf(me.yetone.alma.support.PairingScoped.get(me.yetone.alma.support.PairingScoped.AGENT_WORKSPACE, app.pairing?.id) ?: "") }
    var chatSort by remember { mutableStateOf(AgentSort.of(Defaults.string("agents.sortChats"))) }
    var spaceSort by remember { mutableStateOf(AgentSort.of(Defaults.string("agents.sortSpaces"))) }
    /** Every tab under its workspace instead of Working and Settled. */
    var byWorkspace by remember { mutableStateOf(Defaults.bool("agents.groupByWorkspace")) }
    /** Every tab under an AI-assigned Smart Category. */
    var bySmart by remember { mutableStateOf(Defaults.bool("agents.groupBySmart")) }
    var smartFolded by remember { mutableStateOf(Defaults.stringList("agents.smartFolded")?.toSet() ?: emptySet()) }
    var renamingSmartCat by remember { mutableStateOf<me.yetone.alma.threads.SmartCategory?>(null) }
    var smartCatName by remember { mutableStateOf("") }
    var smartAutoTriggered by remember { mutableStateOf(false) }
    var workspaceStyle by remember { mutableStateOf(WorkspaceStyle.from(Defaults.string("agents.workspaceStyle"))) }
    // The Tree workspace style (Discord: 许浩然): the chats under the folders
    // they are in, folders and chats side by side; it has no filter bar.
    val treeOn = workspaceStyle == WorkspaceStyle.Tree && workspaceID == null
    /** The chats that are done with and read stay out of the list. */
    var unreadOnly by remember { mutableStateOf(Defaults.bool("agents.unreadOnly")) }
    fun showUnreadOnly(on: Boolean) {
        unreadOnly = on
        Defaults.set("agents.unreadOnly", on)
    }
    /** The one paired computer whose agents are listed, or empty for all. */
    val computerFilter = app.agentsComputer
    var needsYouFolded by remember { mutableStateOf(Defaults.bool("agents.needsYouFolded")) }
    var workingFolded by remember { mutableStateOf(Defaults.bool("agents.workingFolded")) }
    var settledFolded by remember { mutableStateOf(Defaults.bool("agents.settledFolded")) }
    var pinnedFolded by remember { mutableStateOf(Defaults.bool("agents.pinnedFolded")) }
    // The pairings whose note about moving into Herdr Core was closed, one per line.
    var migrateClosed by remember { mutableStateOf(Defaults.string("agents.migrateClosed").orEmpty()) }
    var yesterdayFolded by remember { mutableStateOf(Defaults.bool("agents.yesterdayFolded")) }
    var weekFolded by remember { mutableStateOf(Defaults.bool("agents.weekFolded")) }
    /** The oldest chats fold away until wanted. */
    var earlierFolded by remember { mutableStateOf(!Defaults.contains("agents.earlierFolded") || Defaults.bool("agents.earlierFolded")) }
    fun folded(section: AgentTimeSection): Boolean = when (section) {
        AgentTimeSection.Today -> settledFolded
        AgentTimeSection.Yesterday -> yesterdayFolded
        AgentTimeSection.Week -> weekFolded
        AgentTimeSection.Earlier -> earlierFolded
    }
    fun setFolded(section: AgentTimeSection, on: Boolean) {
        when (section) {
            AgentTimeSection.Today -> settledFolded = on
            AgentTimeSection.Yesterday -> yesterdayFolded = on
            AgentTimeSection.Week -> weekFolded = on
            AgentTimeSection.Earlier -> earlierFolded = on
        }
        Defaults.set("agents.${section.foldKey}Folded", on)
    }
    /** Needs You shows its first few; the rest wait behind "N more". */
    var needsYouAll by remember { mutableStateOf(false) }
    /** A row to bring into view (the scrubber's pick, the pill's tap). */
    var scrollTarget by remember { mutableStateOf<String?>(null) }
    val listState = androidx.compose.foundation.lazy.rememberLazyListState()
    /** The list's item keys in order, as last laid out: where a key is. */
    val itemOrder = remember { ArrayList<Any>() }
    /** What the chats' own words matched: pane → the words around it. */
    var contentHits by remember { mutableStateOf<Map<String, String>>(emptyMap()) }
    /** True while remote content search is debouncing or in flight so empty local
     *  hits show Searching… instead of vacuously claiming "No matching chats". */
    var contentSearching by remember { mutableStateOf(false) }
    val folds = rememberSectionFolds()
    fun setGrouping(workspace: Boolean, smart: Boolean) {
        byWorkspace = workspace
        bySmart = smart
        Defaults.set("agents.groupByWorkspace", workspace)
        Defaults.set("agents.groupBySmart", smart)
    }
    fun groupByWorkspace(on: Boolean) = setGrouping(workspace = on, smart = false)
    fun toggleSmartFold(id: String) {
        val next = if (id in smartFolded) smartFolded - id else smartFolded + id
        smartFolded = next
        Defaults.setStringList("agents.smartFolded", next.sorted())
    }
    var creatingWorkspace by remember { mutableStateOf(false) }
    /** The workspace whose Folders sheet is open. */
    var foldersOf by remember { mutableStateOf<HerdrWorkspace?>(null) }
    var worktreeOf by remember { mutableStateOf<HerdrWorkspace?>(null) }
    var worktreeError by remember { mutableStateOf<String?>(null) }
    var editing by remember { mutableStateOf(false) }
    var moreMenu by remember { mutableStateOf(false) }
    val simulators = rememberSimulatorLaunch()
    // More → Games: the games, any time, not only while an agent works.
    var gamesShown by remember { mutableStateOf(false) }
    // More → Quota Left: what the computer's subscriptions still have.
    var quotaShown by remember { mutableStateOf(false) }
    /** The computer's desktop, driven from the phone. */
    var desktop by remember { mutableStateOf<ScreenLiveModel?>(null) }
    /** Over a phone's chat list: the switch back to the chats (SideSwitch.kt). */
    val sidePick = me.yetone.alma.threads.LocalSidePick.current
    /** "chats" or "spaces" while that sort picker is open. */
    var newTabMenu by remember { mutableStateOf(false) }
    /** The agent whose workspace list is open, when no workspace is shown. */
    var spaceMenu by remember { mutableStateOf(false) }
    /** The chats put off until later, per computer: `tabID\t<unix seconds>` a line. */
    var laterRaw by remember(app.pairing?.id) { mutableStateOf(me.yetone.alma.support.PairingScoped.get(LATER_KEY, app.pairing?.id) ?: "") }
    var laterFolded by remember { mutableStateOf(Defaults.bool("agents.laterFolded")) }
    var doneFolded by remember { mutableStateOf(Defaults.bool("agents.doneFolded", true)) }
    var snoozedFolded by remember { mutableStateOf(Defaults.bool("agents.snoozedFolded")) }
    /** The chat whose Later times are being picked. */
    var snoozing by remember { mutableStateOf<HerdrTab?>(null) }
    /** What a swipe just did, with a way back, for a few seconds. */
    var toast by remember { mutableStateOf<UndoNote?>(null) }
    /** Now, a minute at most behind: a chat put off comes back on time. */
    var clock by remember { mutableStateOf(java.time.Instant.now()) }
    var merging by remember { mutableStateOf<PRTarget?>(null) }
    // The move of every chat of a computer that waits for a yes.
    var movingAll by remember { mutableStateOf<MoveAllAsk?>(null) }
    /** Hand off… from a row's menu: the chat's computer and its lead pane
     *  as that computer knows it (docs/lead.md). */
    var handOff by remember { mutableStateOf<Pair<AgentFleet.Member, String>?>(null) }
    var archiveError by remember { mutableStateOf<String?>(null) }
    val uri = androidx.compose.ui.platform.LocalUriHandler.current
    val localLaterUntil = remember(laterRaw) { laterParse(laterRaw) }
    fun setLocalLaterUntil(map: Map<String, java.time.Instant>) {
        laterRaw = laterFormat(map)
        me.yetone.alma.support.PairingScoped.set(LATER_KEY, app.pairing?.id, laterRaw.ifEmpty { null })
    }
    var laterMoved by remember(app.pairing?.id) { mutableStateOf(false) }

    fun select(id: String) {
        selected = id
        me.yetone.alma.support.PairingScoped.set(me.yetone.alma.support.PairingScoped.AGENT_WORKSPACE, app.pairing?.id, id)
    }

    // Touch seedTick so a one-shot off-screen pre-warm populates the frozen rows.
    @Suppress("UNUSED_EXPRESSION")
    seedTick
    // Every listed computer's agents as one (X: @Orz_C); a space's page
    // lists its computer's whatever the filter. When kept alive off-screen
    // (`!isActive`), stop reading live fleet state so ticks don't recompose us.
    val hold = remember { ListHold() }
    ListHoldProbe(hold)
    @Suppress("UNUSED_EXPRESSION")
    hold.released
    hold.reordering = editing
    DisposableEffect(listState) {
        hold.hand.list = listState
        onDispose { hold.hand.list = null }
    }
    val agents = if (!isActive) null else {
        val held = hold.held
        if (held && !hold.covered) hold.missed = true
        app.agentFleet(if (workspaceID == null) computerFilter else null, if (held) hold.snapshots else null)
            ?.also { if (!held) hold.snapshots = it.snapshots() }
    }
    /** A workspace's menu, as the Mac's right click on it: Pin, Rename…,
     *  Folders…, Worktree…, Mute, then Close Workspace…. */
    val workspaceMenu = { ws: HerdrWorkspace ->
        val live = agents?.isLive(ws.id) == true
        buildList {
            pinWorkspaceItem(agents, ws)?.let { add(it) }
            if (live) add(MenuItem("Rename…", "pencil") { newLabel = ws.label; renamingSpace = ws })
            foldersItem(agents, ws) { foldersOf = it }?.let { add(it) }
            worktreeItem(agents, ws) { worktreeOf = it }?.let { add(it) }
            muteItem(agents, ws, scope)?.let { add(it) }
            if (live) {
                add(MenuItem.Divider)
                add(MenuItem("Close Workspace…", "xmark", destructive = true) { closingSpace = ws })
            }
        }
    }
    val snapshot = if (isActive) {
        (agents?.snapshot ?: HerdrSnapshot.empty).also {
            frozen.snapshot = it
            frozen.seeded = true
        }
    } else {
        frozen.snapshot
    }
    val laterUntil = run {
        val synced = agents?.later
        when {
            agents == null || synced == null -> localLaterUntil
            localLaterUntil.isEmpty() -> synced
            else -> buildMap(synced.size + localLaterUntil.size) {
                for ((k, v) in localLaterUntil) if (!agents.keepsLater(k)) put(k, v)
                putAll(synced)
            }
        }
    }
    /** The chats put off until later, and until when; the ones whose time
     *  has come are back in the list. */
    val later = laterUntil.filter { it.value > clock }
    /** The chats marked Done, and when. The computer takes one out as soon
     *  as it works or asks again, or a message is sent to it. */
    val doneTabs = agents?.doneTabs.orEmpty()
    // One-time migration of legacy local Later entries up to a host that syncs them.
    val hostLater = agents?.here?.model?.later
    LaunchedEffect(isActive, hostLater) {
        if (!isActive || hostLater == null || laterRaw.isEmpty() || laterMoved) return@LaunchedEffect
        val here = agents?.here?.model ?: return@LaunchedEffect
        if (hostLater.isNotEmpty()) {
            setLocalLaterUntil(emptyMap())
            return@LaunchedEffect
        }
        val now = java.time.Instant.now()
        val old = localLaterUntil.filter { it.value > now }
        if (old.isEmpty()) {
            setLocalLaterUntil(emptyMap())
            return@LaunchedEffect
        }
        laterMoved = true
        here.setAllLater(old)
        setLocalLaterUntil(emptyMap())
    }
    // Whether the computer shown has boards, for the Boards row and the
    // menu's: the computer listed, or among several the one on screen.
    // Asked until it answers, and again whenever it may have changed its
    // mind: back in the foreground, its link back (X: @JonahFu).
    val boardsComputer = agents?.primary?.scope
    val boardsLinkUp = agents?.primary?.model?.connected == true
    LaunchedEffect(isActive, workspaceID, app.connectionGeneration, boardsComputer, app.foregroundTick, boardsLinkUp) {
        if (!isActive || workspaceID != null) return@LaunchedEffect
        app.boards.show(boardsComputer, boardsComputer ?: app.pairing?.id)
        app.boards.probe { app.api(boardsComputer) }
    }
    // Offered while the computer shown has them, as it last said: a fetch
    // that failed hides nothing.
    val boardsShown = workspaceID == null && app.settings.shows(Feature.Boards) && app.boards.supported == true && app.boards.computer == boardsComputer
    // How many squads this computer has, for the Legion row (Discord: jym).
    var legionSquads by remember { mutableStateOf<Int?>(null) }
    LaunchedEffect(isActive, workspaceID, app.connectionGeneration, app.legionTick, boardsComputer) {
        if (!isActive) return@LaunchedEffect
        val b = if (workspaceID == null && boardsComputer == null) app.backend(null) else null
        if (b == null) { legionSquads = null; return@LaunchedEffect }
        runCatching { me.yetone.alma.networking.LegionApi(b).squads() }.getOrNull()?.let { legionSquads = it.size }
    }
    val legionShown = workspaceID == null && app.settings.shows(Feature.Legion) && (legionSquads ?: 0) > 0

    /** The chosen workspace while it still exists. */
    fun current(s: HerdrSnapshot): HerdrWorkspace? = if (treeOn) null else s.workspace(workspaceID ?: selected)
    // One workspace's archived count needs the list itself, read again
    // whenever the computer's total changes.
    val archivedTotal = agents?.archivedCount ?: 0
    val spaceShown = if (treeOn) null else workspaceID ?: selected.ifEmpty { null }
    LaunchedEffect(isActive, bySmart, agents?.connected, agents?.herdrOnline) {
        if (!bySmart) {
            smartAutoTriggered = false
            return@LaunchedEffect
        }
        val fleet = agents ?: return@LaunchedEffect
        if (!isActive || !fleet.connected || !fleet.herdrOnline) return@LaunchedEffect
        fleet.loadSmartCategories()
        val st = fleet.smartCategories
        if (!smartAutoTriggered && !st.running && st.errorCode != "no_tool_model") {
            val activeIds = fleet.snapshot.tabs.map { it.id }
            if (st.hasUnassigned(activeIds)) {
                smartAutoTriggered = true
                fleet.classifySmartCategories("incremental")
            }
        }
    }
    LaunchedEffect(isActive, spaceShown, archivedTotal) {
        if (!isActive) return@LaunchedEffect
        val ws = spaceShown?.let { snapshot.workspace(it) } ?: return@LaunchedEffect
        if (archivedTotal <= 0) return@LaunchedEffect
        runCatching { agents?.loadArchive(ws) }
    }
    val pinnedWorkspaces = agents?.pinnedWorkspaces.orEmpty()
    fun shown(s: HerdrSnapshot): List<HerdrWorkspace> = current(s)?.let { listOf(it) } ?: s.workspaces(spaceSort, pinnedWorkspaces)

    // Questions first, then agents that quit: a finished agent waits in
    // Settled with its dot. A pinned chat stays in Pinned, whatever its
    // agent is doing, and is under Needs You as well while it waits on you.
    // One put off until later waits in Later.
    val needsYou = if (isActive) agents?.needsYou ?: AgentsModel.waitingOnYou(snapshot, emptySet()) else emptyList()
    val urgent = if (isActive) {
        val mine = needsYou.filter { pane -> current(snapshot)?.let { it.id == pane.workspaceID } ?: true }
        mine.filter { later[it.tabID] == null }.also { frozen.urgent = it }
    } else {
        frozen.urgent
    }

    // Seed frozen rows once when pre-warmed off-screen so the very first
    // Alma -> herdr slide already has real rows laid out at 0ms.
    LaunchedEffect(Unit) {
        if (isActive || frozen.seeded) return@LaunchedEffect
        val a = app.agentFleet(if (workspaceID == null) computerFilter else null) ?: return@LaunchedEffect
        val s = a.snapshot
        val mine = a.needsYou.filter { pane -> current(s)?.let { it.id == pane.workspaceID } ?: true }
        frozen.snapshot = s
        frozen.urgent = mine.filter { later[it.tabID] == null }
        frozen.seeded = true
        seedTick++
    }

    // Local fallback only (older Mac without /api/herdr/later):
    // prune expired entries; never drop synced tabs on Core restart.
    LaunchedEffect(isActive, snapshot, agents?.later == null) {
        if (!isActive || agents == null || agents.later != null || laterRaw.isEmpty()) return@LaunchedEffect
        val now = java.time.Instant.now()
        val kept = localLaterUntil.filter { it.value > now && (snapshot.tab(it.key) != null || !agents.isLive(it.key)) }
        if (kept != localLaterUntil) setLocalLaterUntil(kept)
    }
    LaunchedEffect(isActive) {
        if (!isActive) return@LaunchedEffect
        while (true) {
            kotlinx.coroutines.delay(30_000)
            clock = java.time.Instant.now()
        }
    }
    // Wake the list promptly at the soonest Later expiry.
    val nextLaterExpiry = later.values.minOrNull()
    LaunchedEffect(isActive, nextLaterExpiry) {
        if (!isActive || nextLaterExpiry == null) return@LaunchedEffect
        val delayMs = java.time.Duration.between(java.time.Instant.now(), nextLaterExpiry).toMillis()
        if (delayMs > 0) kotlinx.coroutines.delay(delayMs + 50L)
        clock = java.time.Instant.now()
    }
    LaunchedEffect(toast?.id) {
        if (toast == null) return@LaunchedEffect
        kotlinx.coroutines.delay(4000)
        toast = null
    }

    /** Puts a chat off until `date`, or back in the list for null. */
    fun setLater(tab: HerdrTab, date: java.time.Instant?) {
        Haptics.selection()
        val now = java.time.Instant.now()
        val before = laterUntil[tab.id]?.takeIf { it > now }
        clock = now
        val model = agents
        if (model != null && model.keepsLater(tab.id)) {
            // Later takes it out of Done: Undo gives the mark back.
            val marked = doneTabs[tab.id]
            model.setLater(tab, date)
            if (date != null) {
                val text = L10n.tr("Moved to Later · ${LaterChoice.`when`(date)}")
                toast = UndoNote(text) {
                    if (marked == null) model.setLater(tab, before)
                    else scope.launch { runCatching { model.setDone(tab, true, marked) } }
                }
            }
            return
        }
        fun putLocal(d: java.time.Instant?) {
            val m = laterParse(laterRaw).toMutableMap()
            if (d == null) m.remove(tab.id) else m[tab.id] = d
            setLocalLaterUntil(m)
        }
        putLocal(date)
        if (date != null) {
            val text = L10n.tr("Moved to Later · ${LaterChoice.`when`(date)}")
            toast = UndoNote(text) { putLocal(before) }
        }
    }

    /** Marks a chat Done, or puts it back in the list. */
    fun setDone(tab: HerdrTab, done: Boolean) {
        val model = agents ?: return
        Haptics.selection()
        val now = java.time.Instant.now()
        // It was put off: Undo puts it back there.
        val until = laterUntil[tab.id]?.takeIf { it > now }
        val note = if (!done) null else UndoNote(L10n.tr("Marked as Done")) {
            if (until != null && until > java.time.Instant.now()) model.setLater(tab, until)
            else scope.launch { runCatching { model.setDone(tab, false) } }
        }
        if (note != null) toast = note
        scope.launch {
            try {
                model.setDone(tab, done)
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                // The note said it was done: it says why it isn't instead.
                if (toast == null || toast?.id == note?.id) toast = UndoNote(me.yetone.alma.support.ErrorText.of(e, e.toString()), null)
            }
        }
    }

    /** Takes what a chat waits for out of Needs You, until it waits again. */
    fun handle(pane: HerdrPane) {
        val model = agents ?: return
        Haptics.selection()
        val key = model.markHandled(pane) ?: return
        toast = UndoNote(L10n.tr("Marked as handled")) { model.unmarkHandled(key) }
    }

    /** Closes the chat's tab on the computer, kept under Archived to open again. */
    fun archive(pane: HerdrPane) {
        val model = agents ?: return
        Haptics.selection()
        scope.launch {
            try {
                model.archiveChat(pane)
                // Its tab is gone for good: its pin goes with it, unless other
                // panes keep the tab open (desktop's hdsUnpinArchived).
                val tab = snapshot.tab(pane.tabID)
                if (tab != null && snapshot.panes(tab).size <= 1) {
                    if (model.isPinned(tab)) model.setPinned(tab, false)
                    if (later[tab.id] != null) setLater(tab, null)
                }
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                archiveError = me.yetone.alma.support.ErrorText.of(e, e.toString())
            }
        }
    }

    /** Panes with an active server-side scheduled_resume, keyed by tab id. */
    val snoozedByTab: Map<String, HerdrPane> = remember(snapshot, clock) {
        val out = LinkedHashMap<String, HerdrPane>()
        for (p in snapshot.panes) {
            val sr = p.scheduledResume ?: continue
            if (!sr.sendAt.isAfter(clock)) continue
            val prev = out[p.tabID]?.scheduledResume
            if (prev == null || sr.sendAt.isBefore(prev.sendAt)) out[p.tabID] = p
        }
        out
    }

    /** What the row says beside the chat, finer than herdr's status. */
    fun note(tab: HerdrTab): RowNote? {
        snoozedByTab[tab.id]?.scheduledResume?.let { sr ->
            return RowNote.Snoozed(sr.sendAt, !sr.isManualWakeOnly)
        }
        later[tab.id]?.let { return RowNote.Later(it) }
        val panes = snapshot.panes(tab)
        panes.firstOrNull { it.agent != null && it.agentStatus == AgentStatus.Blocked }?.let { blocked ->
            return when (blocked.blockedKind) {
                "ask" -> RowNote.Answer
                "approve" -> RowNote.Approval
                "usage_limit" -> RowNote.UsageLimit
                "disconnected" -> RowNote.Exited
                else -> null
            }
        }
        val handled = agents?.handled.orEmpty()
        if (panes.any { it.exited && (it.attentionKey ?: "") !in handled } && panes.none { it.agent != null }) return RowNote.Exited
        return null
    }

    /** The page open beside a wide screen's list (none on a phone, where
     *  it covers the list). It stays in the section it was opened from
     *  until another is opened: it never moves under you. */
    val openRoute = (nav as? SidebarPath)?.shown
    /** Each swarm worker's or child terminal's tab to its coordinator's/parent's,
     *  for those listed under their lead's row: only when neither was put off
     *  until later and the lead's workspace is visible in the current filter. */
    val shownSpaces = shown(snapshot).map { it.id }.toSet()
    val swarmUnder = agents?.swarmUnder.orEmpty()
    val wholeNest = swarmUnder.filter { (w, c) -> later[w] == null && later[c] == null && snapshot.tab(c) != null }
    val nest: Map<String, String> = wholeNest.filter { (_, c) -> snapshot.tab(c)?.workspaceID in shownSpaces }
    /** The tabs out of the list's own sections: put off until later, or
     *  marked Done, those under a Done one with it. */
    val put: Set<String> = AgentAttention.away(doneTabs, wholeNest) + later.keys
    var query by remember { mutableStateOf("") }
    /** What Unread Only leaves out: a search looks through every chat. The one
     *  open beside the list stays. */
    val readTabs: Set<String> = if (!unreadOnly || editing || AgentSearch.terms(query).isNotEmpty()) emptySet() else AgentAttention.read(
        snapshot.tabs.map { it.id },
        unread = agents?.doneUnread.orEmpty().map { it.tabID } + urgent.map { it.tabID } + listOfNotNull(AgentKidFold.openTab(openRoute, snapshot)),
        under = wholeNest,
    )
    val away: Set<String> = put + readTabs
    /** The leads whose finished children are unfolded (AgentKidFold);
     *  in memory only. */
    val kidsOpen = remember { mutableStateMapOf<String, Boolean>() }
    /** Parent tabs whose child sessions were manually collapsed, per computer. */
    var foldedParentsRaw by remember(app.pairing?.id) {
        mutableStateOf(me.yetone.alma.support.PairingScoped.get(FOLDED_PARENTS_KEY, app.pairing?.id) ?: "")
    }
    val foldedParents = remember(foldedParentsRaw) { AgentKidFold.decodeFoldedParents(foldedParentsRaw) }
    fun toggleParentFold(tabId: String) {
        val next = if (tabId in foldedParents) foldedParents - tabId else foldedParents + tabId
        val encoded = AgentKidFold.encodeFoldedParents(next)
        foldedParentsRaw = encoded.orEmpty()
        me.yetone.alma.support.PairingScoped.set(FOLDED_PARENTS_KEY, app.pairing?.id, encoded)
    }
    /** The Tree style's folders that are folded; open by default. */
    var foldedFoldersRaw by remember(app.pairing?.id) {
        mutableStateOf(me.yetone.alma.support.PairingScoped.get(FOLDED_FOLDERS_KEY, app.pairing?.id) ?: "")
    }
    val foldedFolders = remember(foldedFoldersRaw) { AgentKidFold.decodeFoldedParents(foldedFoldersRaw) }
    fun foldFolders(next: Set<String>) {
        val encoded = AgentKidFold.encodeFoldedParents(next)
        foldedFoldersRaw = encoded.orEmpty()
        me.yetone.alma.support.PairingScoped.set(FOLDED_FOLDERS_KEY, app.pairing?.id, encoded)
    }
    /** The Alma leads folded or opened by hand; the others go by the
     *  computer's setting. */
    var leadFoldsRaw by remember(app.pairing?.id) {
        mutableStateOf(me.yetone.alma.support.PairingScoped.get(LEAD_FOLDS_KEY, app.pairing?.id))
    }
    val leadFolds = remember(leadFoldsRaw) { AgentAlmaLead.decodeFolds(leadFoldsRaw) }
    fun foldLead(id: String, folded: Boolean) {
        val encoded = AgentAlmaLead.encodeFolds(leadFolds + (id to folded))
        leadFoldsRaw = encoded
        me.yetone.alma.support.PairingScoped.set(LEAD_FOLDS_KEY, app.pairing?.id, encoded)
    }
    val foldLeadDefault = app.foldLeadThreads
    /** The chats that work for an Alma chat, gathered under a row of its own. */
    val leadRows = LeadRows(
        snapshot, AgentAlmaLead.over(snapshot, agents?.almaLeads.orEmpty(), nest),
        AgentKidFold.openTab(openRoute, snapshot)?.let { AgentAttention.home(it, nest) },
    ) { leadFolds[it] ?: foldLeadDefault }
    /** Opens the lead's row a chat is folded under, so that its own is in sight. */
    fun openLead(tabID: String) {
        val lead = leadRows.over[tabID] ?: return
        if (leadRows.folded(lead.id)) foldLead(lead.id, false)
    }
    /** The chats' folders, in the workspaces' order and each one's chats in
     *  theirs; what has a section of its own (Pinned, Later, Done, Snoozed) isn't here. */
    val folderTree: FolderTree? = if (!treeOn || editing) null else {
        val elsewhere = agents?.pinned.orEmpty().toSet() + away + snoozedByTab.keys
        val rows = mutableListOf<FolderTree.Row>()
        val spaces = mutableListOf<FolderTree.Space>()
        for (ws in agents?.byComputer(shown(snapshot)) ?: shown(snapshot)) {
            // Another computer's folders are its own, even at the same path.
            val computer = if (agents?.many == true) agents.member(ws.id)?.title else null
            val machine = listOf(computer, ws.machine).filter { !it.isNullOrEmpty() }.joinToString(" · ")
            val tabs = snapshot.tabs(ws, chatSort)
            var dir = ws.folder.orEmpty()
            for (tab in tabs) {
                if (nest[tab.id] != null) continue
                val at = snapshot.leadPane(tab)?.cwd.orEmpty()
                if (dir.isEmpty()) dir = at
                if (tab.id !in elsewhere) rows += FolderTree.Row(tab.id, at.ifEmpty { dir }, machine)
            }
            spaces += FolderTree.Space(ws.id, dir, machine, empty = tabs.isEmpty())
        }
        val byName = spaceSort == AgentSort.Name
        remember(rows, spaces, byName) { FolderTree.of(rows, spaces, byName) }
    }
    /** Opens the folders over a chat, so that its row is in sight. */
    fun openTree(tabID: String) {
        val over = folderTree?.around(tabID)?.toSet() ?: return
        if (over.any { it in foldedFolders }) foldFolders(foldedFolders - over)
    }
    // A chat opened from elsewhere shows where it is; not again on the way back to the list.
    var treeRoute by remember { mutableStateOf(openRoute) }
    LaunchedEffect(openRoute) {
        if (openRoute == treeRoute) return@LaunchedEffect
        treeRoute = openRoute
        AgentKidFold.openTab(openRoute, snapshot)?.let { openTree(AgentAttention.home(it, nest)) }
    }
    var pin by remember { mutableStateOf<Pair<String, Boolean>?>(null) }
    val activeLeadPanes = app.workingHerdrLeadPaneIds
    LaunchedEffect(openRoute) { pin = openRoute?.let { AgentAttention.pinned(it, snapshot, urgent, nest, activeLeadPanes) } }

    // `.sensoryFeedback(.warning)` when an agent newly needs you.
    var lastNeeds by remember { mutableStateOf(needsYou.map { it.id }.toSet()) }
    LaunchedEffect(isActive, needsYou.map { it.id }) {
        if (!isActive) return@LaunchedEffect
        val now = needsYou.map { it.id }.toSet()
        if (!lastNeeds.containsAll(now)) Haptics.notify(Haptics.Notify.Warning)
        lastNeeds = now
    }

    /** The spaces a new tab can go in: one section under [title], or with
     *  several computers listed, a section per computer under its name (an
     *  offline one's left out: nothing can start there). */
    fun spacesByComputer(title: String, row: (HerdrWorkspace) -> MenuItem): List<MenuItem> {
        val fleet = agents
        if (fleet == null || !fleet.many) return listOf(MenuItem.Header(title)) + snapshot.workspaces.map(row)
        val out = mutableListOf<MenuItem>()
        for (m in fleet.members) {
            val spaces = snapshot.workspaces.filter { HerdrScope.scopeOf(it.id) == m.scope }
            if (spaces.isEmpty() || !m.model.connected || !m.model.herdrOnline) continue
            if (out.isNotEmpty()) out += MenuItem.Divider
            out += MenuItem.Header(m.title)
            out += spaces.map(row)
        }
        return out
    }

    /** Starts the agent (none: a plain terminal) in a new tab, in the
     *  workspace's configured folder (falling back to its first tab's pane
     *  cwd if absent), then opens it as soon as the Mac reports the pane. */
    fun start(agent: AgentKind?, ws: HerdrWorkspace) {
        val model = agents ?: return
        if (starting != null) return
        val cwd = snapshot.workspaceFolder(ws)
        Haptics.impact(Haptics.Impact.Light)
        // Chat-capable agents open a ready chat page immediately and defer
        // making the tab (and its worktree, when the workspace makes one per
        // chat) until the first message is sent, so the model and thinking
        // level it starts on can be picked first; bare terminals in a
        // worktree workspace create it immediately (AgentPendingTab.kt).
        val worktreeOn = snapshot.workspace(ws.id)?.worktreeOn ?: ws.worktreeOn
        val lazy = agent?.hasChat == true
        if (worktreeOn || lazy) {
            val base = (snapshot.workspace(ws.id) ?: ws).worktree.base
            val launch = if (lazy && agent != null) {
                AgentLaunchChoice(
                    agent = agent,
                    fetchFull = { model.launchCatalog(ws, agent, cwd, fast = false) },
                    listAccounts = { model.accounts(snapshot.workspace(ws.id) ?: ws, agent) },
                ) { model.launchCatalog(ws, agent, cwd, fast = true) }
            } else {
                null
            }
            launch?.load(app.scope)
            val t = PendingTabs.begin(
                title = agents?.workspaceTitle(ws, snapshot) ?: ws.title,
                base = base,
                nav = nav,
                agentName = agent?.shortName,
                lazy = lazy,
                worktree = worktreeOn,
                agent = agent,
                launch = launch,
                onFollowUpDraft = { paneID, followUp, blank -> model.saveDraft(followUp, paneID, blank) },
                uploadData = { data, mime, name -> model.upload(data, mime, name, ws) },
                uploadFile = { file, mime, name -> model.upload(file, mime, name, ws) },
                loadCommands = agent?.let { kind -> { model.commands(ws, kind, cwd) } },
                loadMentions = agent?.takeIf { AgentCommand.mentionSigil(it.raw) != null }?.let { kind -> { model.mentions(ws, kind, cwd) } },
                loadPrompts = { model.prompts(ws) },
            ) { worktree, prompt, onStep ->
                if (prompt != null) {
                    val perm = launch?.permissionMode ?: launch?.catalog?.defaultPermissionMode
                    model.newAgentTabAndPrompt(ws, cwd, agent, worktree, prompt, launch?.args.orEmpty(), perm, launch?.account?.id, onStep)
                } else {
                    model.newAgentTab(ws, cwd, agent, worktree, onStep)?.let { CreatedTab(it) }
                }
            }
            nav?.push(t.route)
            if (!lazy) t.run(app.scope)
            return
        }
        starting = ws.id
        scope.launch {
            try {
                val pane = model.newAgentTab(ws, cwd, agent)
                if (pane != null) nav?.push(AgentRoute.pane(pane))
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                startError = me.yetone.alma.support.ErrorText.of(e, e.toString())
            } finally {
                starting = null
            }
        }
    }

    fun route(tab: HerdrTab): String {
        val panes = snapshot.panes(tab)
        val only = panes.singleOrNull()
        if (only != null) return AgentRoute.pane(only.id)
        val lead = snapshot.leadPane(tab)
        if (lead != null && panes.all { it.id == lead.id || it.agent != null }) {
            return AgentRoute.pane(lead.id)
        }
        return AgentRoute.tab(tab.id)
    }

    // Search: one flat list of the chats that match, in the list's own
    // order, in the space shown; clearing it brings the sections back.
    val searching = query.isNotBlank() && !editing
    /** Every chat the list shows, in its order, with the route its row opens. */
    fun listed(): List<Pair<HerdrTab, String>> {
        val pins = agents?.pinned.orEmpty()
        val spaces = shown(snapshot).map { it.id }.toSet()
        val out = mutableListOf<Pair<HerdrTab, String>>()
        pins.mapNotNull { snapshot.tab(it) }.filter { it.workspaceID in spaces && it.id !in away }.forEach { out += it to route(it) }
        val needs = AgentAttention.needsYou(snapshot, urgent, nest)
        // A chat that waits on you opens the pane that asked, wherever it is listed.
        val asked = needs.associate { (tab, pane) -> tab.id to AgentRoute.pane(pane.id) }
        needs.forEach { (tab, pane) -> out += tab to AgentRoute.pane(pane.id) }
        if (byWorkspace || bySmart || treeOn) {
            for (ws in shown(snapshot)) snapshot.tabs(ws, chatSort).filter { it.id !in away }.forEach { out += it to route(it) }
        } else {
            val (working, settled) = AgentAttention.split(snapshot, shown(snapshot), chatSort, urgent, pin, pins.toSet() + away, nest, activeLeadPanes)
            (working + settled).forEach { out += it to route(it) }
        }
        later.entries.sortedBy { it.value }.mapNotNull { snapshot.tab(it.key) }.forEach { out += it to route(it) }
        AgentAttention.newestFirst(doneTabs).mapNotNull { snapshot.tab(it) }.forEach { out += it to route(it) }
        // Anything the sections above leave out is still found, last.
        for (ws in shown(snapshot)) snapshot.tabs(ws, chatSort).forEach { out += it to route(it) }
        return out.filter { it.first.workspaceID in spaces }.map { (tab, r) -> tab to (asked[tab.id] ?: r) }
    }
    // The chats' own words, asked of the computer once typing pauses.
    LaunchedEffect(query, agents) {
        val q = query.trim()
        if (q.length < 2 || agents == null) {
            contentHits = emptyMap()
            contentSearching = false
            return@LaunchedEffect
        }
        contentSearching = true
        try {
            kotlinx.coroutines.delay(300)
            contentHits = agents.searchChats(q)
        } finally {
            contentSearching = false
        }
    }
    /** A search's rows: the chat, the route it opens, the words that matched. */
    val results: List<Triple<HerdrTab, String, String?>> = if (!searching) emptyList() else {
        val terms = AgentSearch.terms(query)
        val seen = HashSet<String>()
        val order = listed().filter { (tab, _) -> seen.add(tab.id) }
        // What the chats said, by tab: the pane that said it opens.
        val said = HashMap<String, Pair<String, String>>()
        for ((pane, snippet) in contentHits) {
            val p = snapshot.pane(pane) ?: continue
            if (p.tabID !in said) said[p.tabID] = pane to snippet
        }
        val words = remember { AgentSearch.Words() }
        val out = order.filter { (tab, _) -> words.matches(terms, tab.id, AgentSearch.fields(snapshot, tab, agents?.pr(tab)?.first)) }
            .map { (tab, r) -> Triple(tab, r, said[tab.id]?.second) }
            .toMutableList()
        // Then the chats found only by their words, in the list's order.
        val ids = out.map { it.first.id }.toHashSet()
        for ((tab, r) in order) {
            val hit = said[tab.id] ?: continue
            if (!ids.add(tab.id)) continue
            out += Triple(tab, if (r != route(tab)) r else AgentRoute.pane(hit.first), hit.second)
        }
        // A swarm's worker found is its coordinator's chat, where the worker
        // is listed; the row opens the worker itself.
        val once = HashSet<String>()
        out.mapNotNull { (tab, r, snippet) ->
            val lead = nest[tab.id]?.let { snapshot.tab(it) }
            if (!once.add((lead ?: tab).id)) null else Triple(lead ?: tab, r, snippet)
        }
    }

    // Queue pill and scrubber.
    /** Finished chats not yet read in the spaces shown, the queue's second half. */
    val doneUnreadShown = run {
        val spaces = shown(snapshot).map { it.id }.toSet()
        agents?.doneUnread.orEmpty().filter { it.workspaceID in spaces && later[it.tabID] == null }
    }
    /** Needs You has scrolled out of sight: the pill at the top stands in. */
    val trayGone by remember {
        derivedStateOf {
            val info = listState.layoutInfo
            val anchor = if ("needs-you" in itemOrder) "needs-you" else "header"
            val at = itemOrder.indexOf(anchor)
            if (at < 0) return@derivedStateOf false
            val seen = info.visibleItemsInfo.firstOrNull { it.key == anchor }
            // With nothing over the list, once the first section went by.
            if (anchor == "header" && (seen == null || seen.size == 0)) return@derivedStateOf listState.firstVisibleItemIndex > at + 2
            if (seen != null) seen.offset + seen.size <= 0 else listState.firstVisibleItemIndex > at
        }
    }
    val pillShown = trayGone && !searching && !editing && agents != null && (urgent.isNotEmpty() || doneUnreadShown.isNotEmpty())
    /** The scrubber's grid over the settled chats, when there are enough
     *  to need it and the computer says when they moved. */
    val scrubGrid: AgentScrubGrid? = run {
        if (!snapshot.knowsTimes || searching || byWorkspace || bySmart || treeOn || editing) return@run null
        val (_, settledAll) = AgentAttention.split(snapshot, snapshot.workspaces, chatSort, urgent, pin, agents?.pinned.orEmpty().toSet() + away, nest, activeLeadPanes)
        // One space's page: its own chats, with no project columns.
        val tabs = if (workspaceID != null) settledAll.filter { it.workspaceID == (snapshot.workspace(workspaceID)?.id ?: workspaceID) } else settledAll
        if (tabs.size < 12) return@run null
        val items = tabs.map { AgentScrubGrid.Item(it.id, it.workspaceID, snapshot.lastActive(it)) }
        val grid = AgentScrubGrid.of(
            items, if (workspaceID == null) snapshot.workspaces else emptyList(),
            maxColumns = if (nav is SidebarPath) 4 else 6, now = clock, locale = uiLocale(),
        )
        if (grid.rows.size > 1 || grid.columns.size > 1) grid else null
    }
    /** Where the scrubber let go: that project shown (or every one), the
     *  section holding the chat unfolded, and the chat brought to the top. */
    fun land(tabID: String, column: AgentScrubGrid.Column) {
        Haptics.impact(Haptics.Impact.Light)
        if (workspaceID == null && selected != column.id) select(column.id)
        val section = AgentTimeSection.of(snapshot.tab(tabID)?.let { snapshot.lastActive(it) }, clock)
        setFolded(section, false)
        openLead(tabID)
        scrollTarget = "row-$tabID"
    }
    /** Where the pill takes you: Needs You when something waits there,
     *  else the newest finished chat not yet read, its section unfolded.
     *  Not just the top: finished chats sit further down. */
    fun pillTarget(): String {
        if (urgent.isNotEmpty()) {
            if (needsYouFolded) {
                needsYouFolded = false
                Defaults.set("agents.needsYouFolded", false)
            }
            return "needs-you"
        }
        val tab = doneUnreadShown.firstOrNull()?.let { snapshot.tab(AgentAttention.home(it.tabID, nest)) } ?: return "top"
        if (tab.id in agents?.pinned.orEmpty()) {
            if (pinnedFolded) { pinnedFolded = false; Defaults.set("agents.pinnedFolded", false) }
            return "pinned"
        }
        openLead(tab.id)
        if (folderTree != null) {
            openTree(tab.id)
            return "tree-row-${tab.id}"
        }
        if (byWorkspace) return "ws-" + tab.workspaceID
        if (bySmart && !treeOn) {
            val cid = agents?.smartCategories?.assignments?.get(tab.id)?.categoryId
            val fk = if (cid != null && agents.smartCategories.categories.any { it.id == cid }) "smart-$cid" else "smart-uncat"
            if (fk in smartFolded) toggleSmartFold(fk)
            return "smart-row-${tab.id}"
        }
        if (AgentAttention.isWorking(tab, snapshot, nest, activeLeadPanes)) {
            if (workingFolded) { workingFolded = false; Defaults.set("agents.workingFolded", false) }
            return "working"
        }
        val section = if (snapshot.knowsTimes) AgentTimeSection.of(snapshot.lastActive(tab), clock) else AgentTimeSection.Today
        setFolded(section, false)
        return "row-${tab.id}"
    }
    LaunchedEffect(scrollTarget) {
        val id = scrollTarget ?: return@LaunchedEffect
        // After the update that unfolded or filtered the list has laid the row out.
        kotlinx.coroutines.delay(80)
        val i = if (id == "top") 0 else itemOrder.indexOf(id).let { if (it < 0) 0 else it }
        if (i >= 0) listState.animateScrollToItem(i)
        scrollTarget = null
    }
    // ALMA_DEV_HERDR_NEWWS / ALMA_DEV_HERDR_FOLDERS: New Workspace or a space's Folders sheet open.
    LaunchedEffect(Unit) {
        val newWs = me.yetone.alma.support.DevFlags.env("ALMA_DEV_HERDR_NEWWS")
        val folders = me.yetone.alma.support.DevFlags.env("ALMA_DEV_HERDR_FOLDERS")
        if (newWs == null && folders == null) return@LaunchedEffect
        kotlinx.coroutines.delay(1500)
        if (newWs != null) creatingWorkspace = true
        if (folders != null) foldersOf = app.agentFleet(null)?.snapshot?.workspaces?.firstOrNull { it.id == folders || it.label == folders }
    }
    // ALMA_DEV_HERDR_SCROLL=<tab>: the list scrolled to that chat (the pill shows).
    LaunchedEffect(Unit) {
        val tab = me.yetone.alma.support.DevFlags.env("ALMA_DEV_HERDR_SCROLL") ?: return@LaunchedEffect
        kotlinx.coroutines.delay(1500)
        earlierFolded = false
        scrollTarget = "row-$tab"
    }
    val hour24 = android.text.format.DateFormat.is24HourFormat(androidx.compose.ui.platform.LocalContext.current)

    val computers = app.agentComputers
    // The space shown, else the computers listed, as the chat list's title
    // names its computer (X: @Orz_C).
    val titleText = current(snapshot)?.let { agents?.workspaceTitle(it, snapshot) ?: it.title }
        ?: (if (workspaceID == null && computers.size > 1) agents?.single?.title?.takeIf { computerFilter.isNotEmpty() } ?: "All Computers" else null)
        ?: "Agents"
    /** The list on screen is last time's while the computer isn't
     *  answering, and the title says so. */
    val linkNote: String? = when {
        agents == null || snapshot.workspaces.isEmpty() -> null
        !agents.herdrOnline -> "herdr isn't running"
        agents.connected -> null
        else -> "Reconnecting…"
    }
    val menuShown = workspaceID == null && (snapshot.workspaces.size > 1 && !treeOn || computers.size > 1)

    /** The title picks the workspace, and nothing stands over the list. */
    val inTitle = workspaceStyle == WorkspaceStyle.Title && workspaceID == null && snapshot.workspaces.size > 1
    val face: me.yetone.alma.app.TitleFace? = if (!inTitle) null else current(snapshot).let { ws ->
        val ids = ws?.ids.orEmpty().toSet()
        me.yetone.alma.app.TitleFace(
            name = ws?.label, icon = ws?.ids?.firstNotNullOfOrNull { agents?.workspaceIcons?.get(it) },
            waits = ws != null && snapshot.panes.any { it.agentStatus == AgentStatus.Blocked && it.agent != null && it.workspaceID !in ids },
        )
    }

    /** A new workspace, and the page that lists them all: in the title's
     *  menu, or in More while the title opens none. */
    fun manageItems(): List<MenuItem> = buildList {
        add(MenuItem("New Workspace…", "folder.badge.plus", enabled = agents?.connected == true && agents.herdrOnline) { creatingWorkspace = true })
        if (workspaceID == null && snapshot.workspaces.isNotEmpty()) add(MenuItem("Manage Workspaces…", "square.stack") { nav?.push(AgentRoute.SPACES) })
    }

    /** The workspaces in the title's menu: all, then each by its mark and
     *  name with what waits on you. The tree shows every one, each in its
     *  folder. */
    fun spaceItems(): List<MenuItem> = buildList {
        if (!treeOn && snapshot.workspaces.size > 1) {
            val chosen = current(snapshot)?.id
            val waiting = snapshot.panes.filter { it.agent != null && it.agentStatus == AgentStatus.Blocked }.groupingBy { it.workspaceID }.eachCount()
            add(MenuItem("All", "square.stack", checked = chosen == null) { select("") })
            for (ws in snapshot.workspaces(spaceSort, pinnedWorkspaces)) {
                val n = ws.ids.sumOf { waiting[it] ?: 0 }
                val wait = if (n > 1) L10n.tr("$n need input") else if (n == 1) L10n.tr("Needs input") else null
                val icon = ws.ids.firstNotNullOfOrNull { agents?.workspaceIcons?.get(it) }
                add(
                    MenuItem(
                        ws.label, checked = chosen == ws.id,
                        subtitle = listOfNotNull(agents?.machine(ws, snapshot) ?: ws.machine, wait).joinToString(" · ").ifEmpty { null },
                        icon = { WorkspaceTile(icon, ws.label) },
                    ) { select(ws.id) },
                )
            }
            add(MenuItem.Divider)
        }
        addAll(manageItems())
    }

    /** Over a phone's chats herdr's list is laid out as theirs (Discord:
     *  Alex): the computer's name on top, search shown by a pull, Settings
     *  and More at the foot on the left, a new tab on the right. */
    val asSide = embeddedInPhoneHost || (sidePick != null && workspaceID == null)
    // Starts a move of every chat of a computer. The note shows how it goes,
    // though it was closed before.
    fun moveAll(ask: MoveAllAsk) {
        Haptics.selection()
        migrateClosed = migrateClosed.split("\n").filter { it.isNotEmpty() && it != ask.member.id }.joinToString("\n")
        Defaults.set("agents.migrateClosed", migrateClosed)
        ask.member.model.moveAll(ask.way)
    }

    // The More menu's moves of every chat: into Herdr Core while the note
    // doesn't offer it (closed, or the user keeps chats in the TUI), and back
    // into the herdr TUI (X: @darkodeve). With several computers that can,
    // the row opens to them.
    fun moveAllItems(): List<MenuItem> = buildList {
        val members = agents?.members.orEmpty()
        val closed = migrateClosed.split("\n").toSet()
        fun row(way: HerdrMigration.Way, title: String, symbol: String, can: List<AgentFleet.Member>) {
            fun ask(m: AgentFleet.Member) { movingAll = MoveAllAsk(m, way, named = members.size > 1) }
            when (can.size) {
                0 -> {}
                1 -> add(MenuItem(title, symbol) { ask(can[0]) })
                else -> add(MenuItem(title, symbol, children = can.map { m -> MenuItem(m.title, "desktopcomputer") { ask(m) } }))
            }
        }
        row(HerdrMigration.Way.Core, "Move All to Herdr Core…", "square.stack.3d.up", members.filter { m ->
            m.model.migration?.let { it.canStart && (it.stay || m.id in closed) } == true
        })
        row(HerdrMigration.Way.Tui, "Move All to herdr TUI…", "terminal", members.filter { it.model.migration?.canReturn == true })
    }

    /** What More does with the computer itself. */
    fun computerItems(): List<MenuItem> = buildList {
        // The computer's whole screen, beside its simulators: a
        // desktop app the agent works on (WeChat DevTools, say)
        // is seen here, as on iOS (Discord: fengweilin).
        if (app.hasScreen(agents?.primary?.scope)) add(MenuItem("Control Computer", "display.menu") {
            Haptics.selection()
            desktop = ScreenLiveModel(app, agents?.primary?.scope)
        })
        if (app.settings.shows(Feature.Simulator)) add(MenuItem("Simulators", "iphone") { simulators.pickerShown = true })
        if (app.settings.shows(Feature.Quota)) add(MenuItem("Quota left", "gauge.with.dots.needle.33percent") { quotaShown = true })
        if (workspaceID == null) {
            val moves = moveAllItems()
            if (moves.isNotEmpty() && isNotEmpty()) add(MenuItem.Divider)
            addAll(moves)
        }
    }

    fun sortItem(title: String, chosen: AgentSort, pick: (AgentSort) -> Unit) = MenuItem(
        title, "arrow.up.arrow.down",
        children = AgentSort.entries.map { sort -> MenuItem(sort.title, sort.icon, checked = chosen == sort) { pick(sort) } },
    )

    /** How the list is laid out: its groups, the workspaces' style, the
     *  orders. */
    fun arrangeItems(): List<MenuItem> = buildList {
        // The tree is a grouping of its own.
        if (!treeOn) {
            add(MenuItem("Group by Status", "circle.dotted.circle", checked = !byWorkspace && !bySmart) { setGrouping(workspace = false, smart = false) })
            add(MenuItem("Group by Workspace", "square.stack", checked = byWorkspace && !bySmart) { setGrouping(workspace = true, smart = false) })
            add(MenuItem("Smart Categories", "sparkles", checked = bySmart) { setGrouping(workspace = false, smart = true) })
            if (bySmart) {
                val running = agents?.smartCategories?.running == true
                add(
                    MenuItem(
                        "Reclassify", "arrow.clockwise",
                        enabled = agents?.connected == true && agents.herdrOnline && !running,
                    ) {
                        Haptics.selection()
                        scope.launch { agents?.classifySmartCategories("recluster") }
                    },
                )
            }
            add(MenuItem.Divider)
        }
        if (workspaceID == null) {
            add(
                MenuItem(
                    "Workspace Style", "rectangle",
                    children = WorkspaceStyle.entries.map { style ->
                        MenuItem(style.title, style.icon, checked = workspaceStyle == style) {
                            workspaceStyle = style
                            Defaults.set("agents.workspaceStyle", style.raw)
                        }
                    },
                ),
            )
        }
        add(sortItem("Sort Chats", chatSort) { chatSort = it; Defaults.set("agents.sortChats", it.raw) })
        if (workspaceID == null) add(sortItem("Sort Spaces", spaceSort) { spaceSort = it; Defaults.set("agents.sortSpaces", it.raw) })
        // Chats move within their workspace.
        add(
            MenuItem("Reorder Chats", "line.3.horizontal", enabled = snapshot.tabs.size >= 2) {
                chatSort = AgentSort.Herdr
                Defaults.set("agents.sortChats", AgentSort.Herdr.raw)
                groupByWorkspace(true)
                showUnreadOnly(false)
                editing = true
            },
        )
    }

    // A fold's narrow column has no room for the title, nor for its menu.
    var titleShown by remember { mutableStateOf(true) }

    /** The indexes and the rarer actions, out of the way of the
     *  conversations. */
    fun moreItems(): List<MenuItem> = buildList {
        add(MenuItem("Unread Only", "envelope.badge", checked = unreadOnly) { showUnreadOnly(!unreadOnly) })
        add(MenuItem("Group and Sort", "line.3.horizontal.decrease", children = arrangeItems()))
        if (inTitle && !asSide && !titleShown) add(MenuItem("Workspace", "square.stack", children = spaceItems()))
        current(snapshot)?.let { ws ->
            val icon = ws.ids.firstNotNullOfOrNull { agents?.workspaceIcons?.get(it) }
            add(MenuItem(ws.label, icon = { WorkspaceTile(icon, ws.label) }, children = workspaceMenu(ws)))
        }
        val places = buildList {
            if (workspaceID == null && snapshot.workspaces.isNotEmpty()) {
                add(MenuItem("All Agents · ${snapshot.panes.count { it.agent != null }}", "sparkle") { nav?.push(AgentRoute.ALL_AGENTS) })
            }
            // Only a computer whose server has boards (an
            // older desktop answers GET /api/boards with 404).
            if (boardsShown) add(MenuItem("Boards", "checklist") { nav?.push(AgentRoute.BOARDS) })
            if (legionShown) add(MenuItem(me.yetone.alma.legion.LegionL.title, "person.2") { nav?.push(AgentRoute.LEGION) })
            // The list's own Archived row is at its very
            // bottom, past every chat: here it is a tap away.
            if (!editing) archivedEntry(agents, snapshot, current(snapshot))?.let { (route, n) ->
                add(MenuItem("Archived · $n", "archivebox") { nav?.push(route) })
            }
        }
        if (places.isNotEmpty()) { add(MenuItem.Divider); addAll(places) }
        // The title's menu has these where there is one.
        if (if (asSide) !inTitle else !menuShown) { add(MenuItem.Divider); addAll(manageItems()) }
        add(MenuItem.Divider)
        val computer = computerItems()
        if (computer.isNotEmpty()) add(MenuItem("This Computer", "desktopcomputer", children = computer))
        // Every game in one place: the working bar's hint offers them
        // only while an agent works.
        add(
            MenuItem(
                "Games", "gamecontroller",
                children = AgentGame.entries.map { g ->
                    MenuItem(g.title, g.symbol) { AgentGame.set(g); gamesShown = true }
                },
            ),
        )
    }
    /** `Section("New Tab in …")`; with no space chosen, each agent is a
     *  nested `Menu` of the spaces. */
    fun newTabItems(ws: HerdrWorkspace?): List<MenuItem> = if (ws != null) {
        listOf(MenuItem.Header("New Tab in ${ws.label}" + ((agents?.machine(ws, snapshot) ?: ws.machine)?.let { " · $it" } ?: ""))) +
            (agents?.startable(ws.id) ?: AgentKind.entries).map { agent -> MenuItem(agent.title, icon = { AgentMenuMark(agent) }) { start(agent, ws) } } +
            listOf(MenuItem.Divider, MenuItem("Terminal", "terminal") { start(null, ws) }) +
            // Whether the tab opens in a worktree of its own; the workspace remembers it.
            listOfNotNull(worktreeToggleItem(agents, snapshot.workspace(ws.id) ?: ws, scope) { worktreeError = it }).let { if (it.isEmpty()) it else listOf(MenuItem.Divider) + it }
    } else {
        listOf(MenuItem.Header("New Tab")) + (agents?.startable ?: AgentKind.entries).map { agent ->
            MenuItem(
                agent.title,
                icon = { AgentMenuMark(agent) },
                children = spacesByComputer("Start ${agent.title} in") { w -> MenuItem(if (agents?.many == true) w.title else (agents?.workspaceTitle(w, snapshot) ?: w.title), "folder") { start(agent, w) } },
            )
        } + listOf(
            MenuItem.Divider,
            MenuItem(
                "Terminal", "terminal",
                children = spacesByComputer("Open Terminal in") { w -> MenuItem(if (agents?.many == true) w.title else (agents?.workspaceTitle(w, snapshot) ?: w.title), "folder") { start(null, w) } },
            ),
        )
    }
    val sidePull = androidx.compose.material3.pulltorefresh.rememberPullToRefreshState()
    var sideSearchShown by remember { mutableStateOf(false) }
    var sideSearchFocused by remember { mutableStateOf(false) }
    if (asSide) {
        LaunchedEffect(Unit) {
            androidx.compose.runtime.snapshotFlow { sidePull.distanceFraction }.collect {
                if (it > 0.42f && !sideSearchShown) { Haptics.selection(); sideSearchShown = true }
            }
        }
        LaunchedEffect(Unit) {
            androidx.compose.runtime.snapshotFlow { listState.firstVisibleItemIndex > 2 }.collect { away ->
                if (away && !sideSearchFocused && query.isEmpty()) sideSearchShown = false
            }
        }
    }

    AgentListPage(
        title = titleText,
        onRefresh = { agents?.kick() },
        // A phone's `.grouped` list: the chats sit on the page, no card.
        sectionFill = false,
        state = listState,
        pull = sidePull,
        back = !asSide,
        embedded = embeddedInPhoneHost,
        hand = hold.hand,
        onTitleShown = { titleShown = it },
        // The title switches the space, so one far along the bar is a tap away.
        titleContent = if (asSide) ({
            me.yetone.alma.threads.ComputerTitle(
                app, "herdr", device = true, agents = true,
                // The workspace's name once one is chosen, else the computer's.
                chosen = if (face?.name != null) titleText else null, face = face,
                more = if (inTitle) spaceItems() else emptyList(),
            )
        }) else ({
            Box {
                Row(
                    Modifier.then(if (menuShown) Modifier.pressable { spaceMenu = true } else Modifier),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    // A quiet second line: the link to the computer while it isn't up.
                    Column(horizontalAlignment = Alignment.CenterHorizontally) {
                        me.yetone.alma.app.RouteTitle(app, titleText, chevron = menuShown, mark = me.yetone.alma.R.drawable.herdr_mark, face = face)
                        var lastNote by remember { mutableStateOf("") }
                        linkNote?.let { lastNote = it }
                        AnimatedVisibility(linkNote != null, enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
                            T(lastNote, IosFont.caption2, Theme.Text.secondary, maxLines = 1)
                        }
                    }
                }
                IosMenu(
                    spaceMenu, { spaceMenu = false },
                    buildList {
                        // Several computers: which ones are listed, all by default.
                        if (computers.size > 1) {
                            val shownComputer = app.agentsComputerShown
                            fun pick(id: String) {
                                app.agentsComputer = id
                                select("")
                            }
                            add(MenuItem("All Computers", "square.stack", checked = shownComputer == "") { pick("") })
                            for ((id, title) in computers) add(MenuItem(title, "desktopcomputer", checked = shownComputer == id) { pick(id) })
                            add(MenuItem.Divider)
                        }
                        addAll(spaceItems())
                    },
                    // Over the title, as iOS opens a title menu.
                    offset = DpOffset(0.dp, 1.dp),
                    alignment = Alignment.TopCenter,
                )
            }
        }),
        trailing = {
            if (editing) {
                NavTextButton("Done") { editing = false }
            } else if (asSide) {
                // At the foot, as the chats' (bottomBar).
            } else {
                // Two toolbar items share one glass capsule, glyphs in the
                // accent (iOS draws bare-menu toolbar items tinted).
                NavButtonGroup {
                // The indexes and the rarer action live here, out of the
                // way of the conversations.
                Box {
                    NavGroupIcon("ellipsis", contentDescription = "More", tint = Theme.accent, width = 44.dp) { moreMenu = true }
                    IosMenu(
                        moreMenu, { moreMenu = false },
                        moreItems(),
                        // iOS grows a toolbar menu out of its button,
                        // covering the capsule rather than hanging below it.
                        offset = DpOffset(63.dp, (-1).dp),
                        alignment = Alignment.TopEnd,
                    )
                }
                Spacer(Modifier.width(9.dp))
                // New tab: a menu of the agents to start, in the shown
                // workspace or one picked from them. A spinner while the Mac
                // opens it.
                if (starting != null) {
                    Box(Modifier.size(width = 44.dp, height = 44.dp), contentAlignment = Alignment.Center) { Spinner() }
                } else {
                    val ws = current(snapshot) ?: snapshot.workspaces.singleOrNull()
                    Box {
                        NavGroupIcon("plus", enabled = ws != null || snapshot.workspaces.isNotEmpty(), contentDescription = "New Tab", tint = Theme.accent, width = 44.dp) { newTabMenu = true; agents?.refreshAgents() }
                        IosMenu(
                            newTabMenu, { newTabMenu = false },
                            newTabItems(ws),
                            offset = DpOffset(0.dp, (-1).dp),
                            alignment = Alignment.TopEnd,
                        )
                    }
                }
                }
            }
        },
        overlay = {
            if (agents?.connected != true && snapshot.workspaces.isEmpty()) {
                AgentsConnectingOverlay { agents?.kick() }
            } else if (snapshot.workspaces.isEmpty() && agents?.herdrOnline == true) {
                ContentUnavailable("No workspaces", "square.stack.3d.up.slash", "Open a folder on your computer to start an agent in it.") {
                    ProminentButton(radius = 50.dp, height = 44.dp, onClick = { creatingWorkspace = true }) {
                        T("New Workspace", IosFont.body.semibold, Theme.Palette.primaryForeground, Modifier.padding(horizontal = 20.dp))
                    }
                }
            } else if (readTabs.isNotEmpty() && starting == null && shown(snapshot).none { ws -> snapshot.tabs(ws).any { it.id !in readTabs } }) {
                Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    T("All caught up", IosFont.subheadline, Theme.Text.secondary)
                    NavTextButton("Show All") { showUnreadOnly(false) }
                }
            } else if (searching && results.isEmpty()) {
                if (contentSearching) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Spinner()
                        T(L10n.tr("Searching…"), IosFont.subheadline, Theme.Text.secondary)
                    }
                } else {
                    ContentUnavailable("No matching chats", "magnifyingglass", "Try another search.")
                }
            }
            scrubGrid?.let { grid ->
                AgentScrubber(grid) { tab, _, column -> land(tab, column) }
            }
            // Stands in at the top for Needs You once it scrolled away.
            var lastPill by remember { mutableStateOf(0 to 0) }
            if (pillShown) lastPill = urgent.size to doneUnreadShown.size
            AnimatedVisibility(
                pillShown,
                Modifier.align(Alignment.TopCenter).padding(top = 6.dp),
                enter = fadeIn(tween(200, easing = Motion.enter)) +
                    scaleIn(tween(200, easing = Motion.enter), initialScale = 0.95f, transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0.5f, 0f)),
                exit = fadeOut(tween(150, easing = Motion.enter)) +
                    scaleOut(tween(150, easing = Motion.enter), targetScale = 0.95f, transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0.5f, 0f)),
            ) {
                QueuePill(lastPill.first, lastPill.second) {
                    Haptics.selection()
                    scrollTarget = pillTarget()
                }
            }
        },
        bottomBar = if ((embeddedInPhoneHost && !showBottomBar) || (editing && !embeddedInPhoneHost) || (snapshot.workspaces.isEmpty() && !asSide)) null else ({
            Column(
                Modifier.align(Alignment.BottomCenter)
                    .windowInsetsPadding(WindowInsets.ime.union(iosBottomInsets)),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                // What a swipe just did, with a way back, over the foot of the list.
                var shownToast by remember { mutableStateOf<UndoNote?>(null) }
                toast?.let { shownToast = it }
                AnimatedVisibility(toast != null, enter = floatUpEnter(), exit = floatUpExit()) {
                    shownToast?.let { t ->
                        key(t.id) {
                            UndoToast(t.text, Modifier.padding(horizontal = 16.dp).padding(top = 8.dp), undo = t.undo?.let { undo ->
                                {
                                    Haptics.selection()
                                    undo()
                                    toast = null
                                }
                            })
                        }
                    }
                }
                if (editing && embeddedInPhoneHost) {
                    Row(
                        Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(top = 8.dp, bottom = 8.dp),
                        horizontalArrangement = Arrangement.End,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        CompositionLocalProvider(LocalToolbarGlass provides true) {
                            NavTextButton("Done") { editing = false }
                        }
                    }
                } else if (asSide) {
                    // The chats' foot (SidebarFootTools): Settings and More on
                    // the left, a new tab on the right.
                    val updateDot = if (app.settingsNeedsAttention) Theme.accent else null
                    Row(
                        Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(top = 8.dp, bottom = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        CompositionLocalProvider(LocalToolbarGlass provides true) {
                            NavButtonGroup(spacing = 8.dp) {
                                NavGroupIcon("gearshape", contentDescription = "Settings", badge = updateDot, width = 48.dp) { app.settingsOpen = true }
                                Box {
                                    NavGroupIcon("ellipsis", contentDescription = "More", width = 48.dp) { Haptics.selection(); moreMenu = true }
                                    IosMenu(moreMenu, { moreMenu = false }, moreItems(), offset = DpOffset(0.dp, (-8).dp), alignment = Alignment.BottomStart)
                                }
                            }
                            Spacer(Modifier.weight(1f))
                            val ws = current(snapshot) ?: snapshot.workspaces.singleOrNull()
                            Box {
                                if (starting != null) {
                                    Box(Modifier.size(44.dp), contentAlignment = Alignment.Center) { Spinner() }
                                } else {
                                    NavCircleButton("square.and.pencil", "New Tab", enabled = ws != null || snapshot.workspaces.isNotEmpty()) {
                                        newTabMenu = true; agents?.refreshAgents()
                                    }
                                }
                                IosMenu(newTabMenu, { newTabMenu = false }, newTabItems(ws), offset = DpOffset(0.dp, (-8).dp), alignment = Alignment.BottomEnd)
                            }
                        }
                    }
                } else SearchField(
                    query, { query = it }, hidesKeyboard = true,
                    modifier = Modifier.padding(horizontal = 16.dp).padding(top = 8.dp, bottom = 8.dp),
                )
            }
        }),
    ) {
        // Every item goes through here, so a key's place in the list is known.
        itemOrder.clear()
        fun item(key: String, content: @Composable androidx.compose.foundation.lazy.LazyItemScope.() -> Unit) {
            itemOrder += key
            this.item(key) { content() }
        }
        // Over a phone's chats: the switch back to them, or to the screen,
        // as over the chat list (Discord: Alex). First and at the chats' 16,
        // so it stays put flipping between the two.
        if (!embeddedInPhoneHost && sidePick != null && workspaceID == null) item("side") {
            me.yetone.alma.threads.SideSwitch(me.yetone.alma.threads.SidebarSide.Herdr, Modifier.padding(horizontal = 16.dp).padding(top = 2.dp, bottom = 4.dp), desktop = app.hasScreen(agents?.primary?.scope)) { side ->
                if (side == me.yetone.alma.threads.SidebarSide.Screen) {
                    if (app.status.isOnline) desktop = ScreenLiveModel(app, agents?.primary?.scope)
                } else sidePick(side)
            }
        }
        val setup = agents?.herdrSetup
        val one = agents?.single?.model
        if (agents?.herdrOnline == false && setup != null && one != null && setup.phase != HerdrSetup.Phase.Unsupported) {
            item("offline") { CoreSetupRow(one, setup) }
        } else if (agents?.herdrOnline == false) {
            item("offline") {
                Column(Modifier.fillMaxWidth().padding(horizontal = HomeMargin, vertical = 11.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    IosLabel("herdr isn't running on this computer", "exclamationmark.triangle.fill", IosFont.body, Theme.Status.waiting)
                    agents.herdrOfflineReason?.let { T(it, IosFont.footnote, Theme.Text.secondary) }
                }
            }
        }
        if (asSide) item("sideSearch") {
            AnimatedVisibility(sideSearchShown || query.isNotEmpty(), enter = fadeIn() + expandVertically(), exit = fadeOut() + shrinkVertically()) {
                SearchField(query, { query = it }, height = 40.dp,
                    onFocus = { f ->
                        if (sideSearchFocused && !f && query.isEmpty()) sideSearchShown = false
                        sideSearchFocused = f
                    },
                    modifier = Modifier.padding(horizontal = HomeMargin).padding(bottom = 6.dp))
            }
        }
        // Under the spaces: the boards and the legion, while the computer has
        // some of each. On the cards' last line, else in a row of their own.
        val boardCount = app.boards.knownCount ?: 0
        val links = if (editing) emptyList() else listOfNotNull(
            if (boardsShown && boardCount > 0) ListLink("Boards", "checklist", boardCount) { nav?.push(AgentRoute.BOARDS) } else null,
            legionSquads?.takeIf { legionShown }?.let { ListLink(me.yetone.alma.legion.LegionL.title, "person.2", it) { nav?.push(AgentRoute.LEGION) } },
        )
        val linksOnCards = workspaceStyle == WorkspaceStyle.Cards && workspaceID == null && snapshot.workspaces.size > 1
        // The title's style leaves nothing over the chats: More has them.
        val linkRow = links.isNotEmpty() && !linksOnCards && !searching && !inTitle

        // The workspace bar sits in a header, never a row, so the glass is
        // not clipped to a cell.
        item("header") {
            if (workspaceID == null && snapshot.workspaces.size > 1 && !treeOn && !inTitle) {
                Column(Modifier.fillMaxWidth().padding(top = HomeHeaderTop, bottom = if (linkRow) 3.dp else if (linksOnCards && links.isNotEmpty() && !searching) HomeHeaderBottom - 7.dp else HomeHeaderBottom), verticalArrangement = Arrangement.spacedBy(14.dp)) {
                    val muted = agents?.muted ?: emptySet()
                    val menu = workspaceMenu
                    val machineOf: (HerdrWorkspace) -> String? = { agents?.machine(it, snapshot) ?: it.machine }
                    when (workspaceStyle) {
                        WorkspaceStyle.Chips -> WorkspaceBar(snapshot, selected, spaceSort, muted, pinnedWorkspaces, menu, machineOf) { select(it) }
                        WorkspaceStyle.Cards -> WorkspaceCards(spaceFaces(snapshot, spaceSort, muted, pinnedWorkspaces, agents?.workspaceIcons ?: emptyMap(), machineOf), selected, menu, if (searching) emptyList() else links) { select(it) }
                        WorkspaceStyle.Title, WorkspaceStyle.Tree -> {}
                        WorkspaceStyle.Deck -> WorkspaceDeck(spaceFaces(snapshot, spaceSort, muted, pinnedWorkspaces, machineOf = machineOf), selected, menu) { select(it) }
                    }
                }
            }
        }

        /** Whose chat it is, while the list holds every workspace's; what
         *  runs it once the page, the heading or the folder has said whose. */
        val spaceIcons = agents?.workspaceIcons.orEmpty()
        fun rowMark(tab: HerdrTab, placed: Boolean): RowMark {
            if (placed || current(snapshot) != null || snapshot.workspaces.size < 2) return RowMark.Agent
            val ws = snapshot.workspace(tab.workspaceID) ?: return RowMark.Agent
            return RowMark.Workspace(ws.ids.firstNotNullOfOrNull { spaceIcons[it] }, ws.label)
        }

        @Composable
        fun tabRow(
            tab: HerdrTab,
            route: String = route(tab),
            snippet: String? = null,
            time: Boolean = false,
            parentFold: ParentFoldControl? = null,
            placed: Boolean = false,
            /** Under a heading that names its workspace. */
            named: Boolean = false,
        ) {
            val waiting = if (later[tab.id] == null) agents?.needsYou?.firstOrNull { it.tabID == tab.id } else null
            // The pull request's pane as its own computer knows it, and that computer.
            val prModel = agents?.pr(tab)?.let { (_, pane) -> agents.prModel(pane) }
            val pr = agents?.pr(tab)?.let { (pr, pane) -> PRTarget(pr, pane.local, prModel) }
            val goal = agents?.goalLoop(tab)
            val canDone = agents?.keepsDone(tab.id) == true && AgentAttention.canSettle(tab.id, snapshot, swarmUnder, activeLeadPanes)
            val leadWorking = activeLeadPanes.isNotEmpty() && snapshot.panes(tab).any {
                it.agent != null && !it.sleeping && it.agentStatus != AgentStatus.Blocked && it.id in activeLeadPanes
            }
            TabListRow(
                tab, snapshot,
                parentFold = parentFold,
                placed = placed,
                mark = rowMark(tab, placed || named),
                computer = agents?.computer(tab.id),
                offline = agents?.many == true && agents.isOffline(tab.id),
                muted = agents?.isMuted(tab) == true,
                read = doneTabs[tab.id] != null || agents?.isReadDone(tab) == true,
                note = note(tab),
                pr = pr?.pr,
                ready = { app.ready(route) },
                landed = agents?.landed(tab),
                workingOverride = leadWorking,
                goalLoop = goal?.first,
                goalLoopSkew = goal?.second ?: 0L,
                open = { nav?.push(route) },
                rename = { newLabel = tab.label; renaming = tab },
                close = { closing = tab },
                mute = muteItem(agents, tab, scope),
                pin = pinItem(agents, tab),
                laterItems = if (snoozedByTab[tab.id] != null) {
                    emptyList()
                } else {
                    listOfNotNull(
                        when {
                            doneTabs[tab.id] != null -> MenuItem("Back to List", "arrow.uturn.backward") { setDone(tab, false) }
                            later[tab.id] != null -> MenuItem("Back to List", "arrow.uturn.backward") { setLater(tab, null) }
                            else -> null
                        },
                        if (canDone && doneTabs[tab.id] == null) MenuItem("Done", "checkmark") { setDone(tab, true) } else null,
                        MenuItem("Later", "clock") { snoozing = tab },
                    )
                },
                permissionItem = snapshot.leadPane(tab)?.takeIf { it.canSetPermission }?.let { lead ->
                    permissionSubmenuItem(lead, agents?.isRestarting(lead.id) == true) { mode ->
                        Haptics.impact(Haptics.Impact.Light)
                        agents?.setPermissionMode(lead, mode)
                    }
                },
                smartCategoryItem = agents?.let { fleet ->
                    val cats = fleet.smartCategories(tab.id)
                    if (cats.isEmpty()) null else {
                        val assigned = fleet.smartCategoryId(tab.id)
                        val onlineTab = !fleet.isOffline(tab.id)
                        MenuItem(
                            "Smart Category", "sparkles", enabled = onlineTab,
                            children = cats.map { cat ->
                                MenuItem(cat.name, cat.symbol, checked = assigned == cat.id, enabled = onlineTab) {
                                    Haptics.selection()
                                    scope.launch { fleet.assignSmartCategory(tab, cat.id) }
                                }
                            } + listOf(
                                MenuItem.Divider,
                                MenuItem("Move to Uncategorized", "tray", checked = assigned.isNullOrEmpty(), enabled = onlineTab) {
                                    Haptics.selection()
                                    scope.launch { fleet.assignSmartCategory(tab, "") }
                                },
                            ),
                        )
                    }
                },
                // On a computer whose Alma archives, for an agent whose session opens again.
                archive = if (agents?.canArchive(tab.id) != true) null else HerdrArchive.archivablePane(snapshot, tab)?.let { p -> { archive(p) } },
                // As desktop's sidebar menu: for the tab's agent, not a plain terminal.
                handOff = if (agents == null || agents.isOffline(tab.id)) null else {
                    val lead = snapshot.leadPane(tab)?.takeIf { it.agent != null }
                    val member = agents.member(tab.id)
                    if (lead == null || member == null) null else { { handOff = member to HerdrScope.local(lead.id) } }
                },
                // What you do with a chat that wants you: deal with it, or not yet.
                leading = snoozedByTab[tab.id]?.let { sp ->
                    val sr = sp.scheduledResume
                    val manual = sr?.isManualWakeOnly == true
                    listOf(
                        SwipeAction(if (manual) "Wake Now" else "Resume Now", "arrow.clockwise", Theme.Swipe.done, stays = true) {
                            scope.launch { runCatching { agents?.resumeNow(sp, sendPrompt = !manual) } }
                        },
                        SwipeAction("Cancel Snooze", "xmark", Theme.Swipe.neutral, stays = true) {
                            scope.launch { runCatching { agents?.cancelScheduledResume(sp) } }
                        },
                    )
                } ?: if (doneTabs[tab.id] != null) {
                    listOf(SwipeAction("Back to List", "arrow.uturn.backward", Theme.Swipe.neutral, stays = true) { setDone(tab, false) })
                } else if (later[tab.id] != null) {
                    listOf(SwipeAction("Back to List", "arrow.uturn.backward", Theme.Swipe.neutral, stays = true) { setLater(tab, null) })
                } else {
                    listOfNotNull(
                        if (canDone) SwipeAction("Done", "checkmark", Theme.Swipe.done, stays = true) { setDone(tab, true) }
                        else waiting?.let { w -> SwipeAction("Handled", "checkmark", Theme.Swipe.done, stays = true) { handle(w) } },
                        SwipeAction("Later", "clock", Theme.Swipe.neutral, stays = true) { snoozing = tab },
                    )
                },
                prItems = if (pr != null && prModel != null) prMenuItems(pr, prModel, scope, uri) { merging = it } else emptyList(),
                time = if (time) snapshot.lastActive(tab)?.let { AgentTimeSection.rowTime(it, clock, locale = uiLocale(), hour24 = hour24) } else null,
                snippet = snippet,
                query = query,
            )
        }

        /** A chat's row and, indented under it, its same-tab further agents and
         *  nested child/worker tabs: their tabs are listed there only, never
         *  again beside it. The finished ones fold into one row after them
         *  (AgentKidFold). `placed`: under its folder (the Tree style). */
        @Composable
        fun unitRows(tab: HerdrTab, route: String = route(tab), time: Boolean = false, dimmed: Boolean = false, placed: Boolean = false, named: Boolean = false) {
            val sameTabPanes = if (editing) emptyList() else AgentAttention.furtherPanes(tab, snapshot)
            val workerTabs = if (editing) emptyList() else AgentAttention.workers(tab, snapshot, nest)
            val all: List<Any> = sameTabPanes + workerTabs
            val open = kidsOpen[tab.id] == true
            val openTab = AgentKidFold.openTab(openRoute, snapshot)
            val parentFolded = all.isNotEmpty() && tab.id in foldedParents
            val (kids, folded, hidden) = AgentKidFold.shownWithParentFold(
                all,
                done = { item ->
                    when (item) {
                        is HerdrPane -> AgentKidFold.donePane(item, nest, openRoute)
                        is HerdrTab -> AgentKidFold.done(item, snapshot, nest, openTab)
                        else -> false
                    }
                },
                pinned = { item ->
                    when (item) {
                        is HerdrPane -> AgentKidFold.pinnedPaneWhenParentFolded(item, openRoute)
                        is HerdrTab -> AgentKidFold.pinnedWhenParentFolded(item, snapshot, openTab)
                        else -> false
                    }
                },
                open = open,
                parentFolded = parentFolded,
            )
            val hasKids = kids.isNotEmpty() || folded > 0
            val parentFold = if (all.isNotEmpty()) {
                ParentFoldControl(folded = parentFolded, hiddenCount = hidden) { toggleParentFold(tab.id) }
            } else {
                null
            }
            val margin = HomeMargin
            val treeInk = Theme.Text.primary.copy(alpha = 0.16f)
            val parentMod = if (hasKids) Modifier.kidTreeLine(KidTreeRole.Parent, margin, treeInk) else Modifier
            Box(parentMod) {
                Box(Modifier.graphicsLayer { alpha = if (dimmed && route != openRoute) 0.55f else 1f }) {
                    tabRow(
                        tab,
                        placed = placed,
                        named = named,
                        route = route,
                        time = time,
                        parentFold = parentFold,
                    )
                }
            }
            kids.forEachIndexed { j, item ->
                val role = KidTreeRole.child(index = j, count = kids.size, hasFoldRow = folded > 0)
                when (item) {
                    is HerdrPane -> key("pane:" + item.id) {
                        val paneRoute = AgentRoute.pane(item.id)
                        val paneTitle = item.label?.takeIf { it.isNotBlank() }
                            ?: item.topicTitle
                            ?: item.turnTitle?.trim()?.takeIf { it.isNotEmpty() }
                            ?: item.displayName
                        val st = agents?.shownStatus(item) ?: item.agentStatus
                        Box(Modifier.fillMaxWidth().kidTreeLine(role, margin, treeInk)) {
                            Box(
                                Modifier
                                    .padding(start = WorkerIndent)
                                    .graphicsLayer { alpha = if (dimmed && paneRoute != openRoute) 0.55f else 1f },
                            ) {
                                IosRow(
                                    Modifier.beforeTap { app.ready(paneRoute) },
                                    onClick = { nav?.push(paneRoute) },
                                    separator = false, contentPadding = HomeRowPadding,
                                ) {
                                    AgentRowLine(
                                        paneTitle, strong = st == AgentStatus.Blocked || st == AgentStatus.Done,
                                        mark = { AgentRowMark(item.agent) },
                                        slot = { StatusAccessory(st, inRow = true) },
                                    )
                                }
                            }
                        }
                    }
                    is HerdrTab -> key(item.id) {
                        val childRoute = route(item)
                        Box(Modifier.fillMaxWidth().kidTreeLine(role, margin, treeInk)) {
                            Box(
                                Modifier
                                    .padding(start = WorkerIndent)
                                    .graphicsLayer { alpha = if (dimmed && childRoute != openRoute) 0.55f else 1f },
                            ) {
                                tabRow(item, route = childRoute, time = time, named = named)
                            }
                        }
                    }
                }
            }
            if (folded > 0) {
                key("kid-fold:" + tab.id) {
                    Box(Modifier.fillMaxWidth().kidTreeLine(KidTreeRole.Last, margin, treeInk)) {
                        Box(
                            Modifier
                                .padding(start = WorkerIndent)
                                .graphicsLayer { alpha = if (dimmed) 0.55f else 1f },
                        ) {
                            KidFoldRow(folded, open) { if (open) kidsOpen.remove(tab.id) else kidsOpen[tab.id] = true }
                        }
                    }
                }
            }
        }

        /** The Alma chat the rows after it work for. */
        @Composable
        fun leadRow(line: TreeLine.Lead, dimmed: Boolean = false) {
            val lead = line.lead
            Box(Modifier.graphicsLayer { alpha = if (dimmed) 0.55f else 1f }) {
                AgentFolderRow(
                    lead.title, "person.2", line.count, line.open, if (line.working) AgentStatus.Working else null, HomeMargin,
                    // Another computer's chat isn't this app's to open here.
                    if (lead.here) listOf(MenuItem("Open Chat", symbol = "bubble.left") { app.open(lead.id) }) else emptyList(),
                ) { foldLead(lead.id, line.open) }
            }
        }

        /** The rows of a section, a chat's or a lead's an item of its own. */
        fun ledItems(
            tabs: List<HerdrTab>, place: String, key: String, dimmed: Boolean = false,
            modifier: @Composable androidx.compose.foundation.lazy.LazyItemScope.() -> Modifier,
            row: @Composable (HerdrTab) -> Unit,
        ) {
            for (line in leadRows.lines(tabs, place)) {
                when (line) {
                    is TreeLine.Lead -> item(line.key) { Column(modifier()) { leadRow(line, dimmed) } }
                    is TreeLine.Chat -> item("${key}row-${line.tab.id}") {
                        Column(modifier().inFolders(line.depth, HomeMargin, Sys.separator)) { row(line.tab) }
                    }
                    is TreeLine.Folder -> {}
                }
            }
        }

        if (searching) {
            // A row of its own for each: one letter can match hundreds of
            // chats, and in one item every one of them was made at once.
            items(results.size, key = { "found-" + results[it].first.id }, contentType = { "found" }) { i ->
                val (tab, r, snippet) = results[i]
                tabRow(tab, route = r, snippet = snippet)
            }
            return@AgentListPage
        }

        if (linkRow) item("links") {
            Row(
                Modifier.animateItem().padding(horizontal = HomeMargin).padding(bottom = 10.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) { ListLinkTiles(links) }
        }

        // Each computer's note about moving its chats between the herdr TUI
        // and Herdr Core, as at the top of the desktop's agents list.
        val closed = migrateClosed.split("\n").filter { it.isNotEmpty() }.toSet()
        val migrating = if (editing) emptyList() else agents?.members.orEmpty().filter { it.model.migration?.shown(it.id in closed) == true }
        for (m in migrating) {
            val migration = m.model.migration ?: continue
            item("migrate-" + m.id) {
                MigrateNote(
                    migration, if (agents?.many == true) m.title else null, m.model.snapshot, Modifier.animateItem(),
                    start = { go ->
                        val ask = MoveAllAsk(m, go.way, named = agents?.many == true)
                        if (go.asks) movingAll = ask else moveAll(ask)
                    },
                    close = {
                        migrateClosed = (closed + m.id).sorted().joinToString("\n")
                        Defaults.set("agents.migrateClosed", migrateClosed)
                    },
                    open = { pane -> nav?.push(AgentRoute.pane(HerdrScope.scoped(pane, m.scope))) },
                )
            }
        }

        // The chats pinned to the top, in the order they were pinned, from
        // the spaces shown. They leave their workspace and Working/Settled;
        // one waiting on you is under Needs You as well. Reordering shows
        // every chat in its workspace instead, so none is listed twice.
        val pins = if (editing) emptyList() else agents?.pinned.orEmpty()
        val spaces = shown(snapshot).map { it.id }.toSet()
        val snoozedTabIDs = if (editing) emptySet() else snoozedByTab.keys
        val snoozedTabs = if (editing) emptyList() else snoozedByTab.values
            .sortedBy { it.scheduledResume?.sendAt }
            .mapNotNull { snapshot.tab(it.tabID) }
            .filter { it.workspaceID in spaces && it.id !in readTabs }
        val pinnedTabs = pins.mapNotNull { snapshot.tab(it) }.filter { it.workspaceID in spaces && it.id !in away && it.id !in snoozedTabIDs && nest[it.id] == null }
        if (pinnedTabs.isNotEmpty()) {
            item("pinned") {
                Column(foldingSection()) {
                    FoldHeader("Pinned", pinnedTabs.size, folds.looksFolded("pinned", pinnedFolded)) {
                        folds.toggle("pinned", pinnedFolded) { pinnedFolded = it; Defaults.set("agents.pinnedFolded", it) }
                    }
                }
            }
            if (!pinnedFolded) {
                pinnedTabs.forEachIndexed { i, tab ->
                    item("pinned-row-${tab.id}") {
                        Column(foldingSection().foldingRows(folds, "pinned")) { unitRows(tab) }
                    }
                }
            }
            item("pinned-end") { Spacer(foldingSection().height(HomeSectionGap)) }
        }

        // The agents waiting on you, questions first, as rows like the
        // rest: a row opens the pane that asked. By workspace too, as on
        // the desktop: what waits on you comes first, whichever workspace or
        // pin it is under.
        val needsRows = if (editing) emptyList() else AgentAttention.needsYou(snapshot, urgent, nest)
        if (needsRows.isNotEmpty()) {
            item("needs-you") {
                Column(foldingSection()) {
                    FoldHeader("Needs You", needsRows.size, folds.looksFolded("needs-you", needsYouFolded)) {
                        folds.toggle("needs-you", needsYouFolded) { needsYouFolded = it; Defaults.set("agents.needsYouFolded", it) }
                    }
                    if (!needsYouFolded) Column(Modifier.foldingRows(folds, "needs-you").animateContentSize(tween(250, easing = Motion.enter))) {
                        val shownRows = if (needsYouAll) needsRows else needsRows.take(TRAY_ROWS)
                        val more = needsRows.size > TRAY_ROWS
                        shownRows.forEachIndexed { i, (tab, pane) ->
                            key(tab.id) { tabRow(tab, route = AgentRoute.pane(pane.id)) }
                        }
                        if (more) {
                            IosRow(
                                onClick = { Haptics.selection(); needsYouAll = !needsYouAll },
                                separator = false, contentPadding = PaddingValues(horizontal = HomeMargin, vertical = 11.dp),
                            ) {
                                T(if (needsYouAll) "Show Fewer" else "${needsRows.size - TRAY_ROWS} more", IosFont.subheadline, Theme.Text.secondary, Modifier.weight(1f), maxLines = 1)
                            }
                        }
                    }
                    Spacer(Modifier.height(HomeSectionGap))
                }
            }
        }
        if (byWorkspace || treeOn) {
            if (snoozedTabs.isNotEmpty()) {
                item("snoozed") {
                    Column(foldingSection()) {
                        FoldHeader("Snoozed", snoozedTabs.size, snoozedFolded) {
                            snoozedFolded = !snoozedFolded
                            Defaults.set("agents.snoozedFolded", snoozedFolded)
                        }
                    }
                }
                if (!snoozedFolded) {
                    snoozedTabs.forEachIndexed { i, tab ->
                        item("snoozed-row-${tab.id}") {
                            Box(foldingSection().graphicsLayer { alpha = 0.65f }) { tabRow(tab) }
                        }
                    }
                }
                item("snoozed-end") { Spacer(foldingSection().height(HomeSectionGap)) }
            }
            if (folderTree != null) {
                for (line in treeLines(folderTree, foldedFolders, snapshot, leadRows)) when (line) {
                    is TreeLine.Folder -> item("tree-folder-" + line.folder.key) {
                        val ws = line.folder.space.takeIf { it.isNotEmpty() }?.let { snapshot.workspace(it) }
                        Box(foldingSection().inFolders(line.depth, HomeMargin, Sys.separator)) {
                            val symbol = if (line.folder.machine.isNotEmpty()) "desktopcomputer" else if (line.open) "folder" else "folder.fill"
                            AgentFolderRow(line.folder.name, symbol, line.folder.count, line.open, line.status, HomeMargin, ws?.let { workspaceMenu(it) }.orEmpty()) {
                                foldFolders(if (line.open) foldedFolders + line.folder.key else foldedFolders - line.folder.key)
                            }
                        }
                    }
                    is TreeLine.Lead -> item(line.key) {
                        Box(foldingSection().inFolders(line.depth, HomeMargin, Sys.separator)) { leadRow(line) }
                    }
                    is TreeLine.Chat -> item("tree-row-" + line.tab.id) {
                        Column(foldingSection().inFolders(line.depth, HomeMargin, Sys.separator)) {
                            unitRows(line.tab, placed = true)
                        }
                    }
                }
                if (starting != null) item("tree-starting") { StartingRow() }
                item("tree-end") { Spacer(foldingSection().height(HomeSectionGap)) }
            }
            // By computer, then by workspace: each computer's name heads its
            // first workspace.
            val byComputer = if (folderTree != null) emptyList() else agents?.byComputer(shown(snapshot)) ?: shown(snapshot)
                // Unread Only: a workspace with nothing left goes unnamed.
                .filter { ws -> readTabs.isEmpty() || starting == ws.id || snapshot.tabs(ws).any { it.id !in readTabs } }
            val heads = agents?.computerHeads(byComputer).orEmpty()
            for (ws in byComputer) {
                heads[ws.id]?.let { computer ->
                    item("computer-" + ws.id) { ComputerHeader(computer, offline = agents?.isOffline(ws.id) == true) }
                }
                val tabs = snapshot.tabs(ws, chatSort).filter { it.id !in pins && (editing || (it.id !in away && it.id !in snoozedTabIDs && nest[it.id] == null)) }
                val lone = current(snapshot) != null
                val wsHeader = if (lone) "Chats" else if (agents?.many == true) ws.title else (agents?.workspaceTitle(ws, snapshot) ?: ws.title)
                val wsPinned = !lone && agents?.isWorkspacePinned(ws) == true
                val wsMenu = if (lone) emptyList() else workspaceMenu(ws)
                if (editing && chatSort == AgentSort.Herdr) {
                    item("ws-" + ws.id) {
                        HomeSection(header = wsHeader, pinned = wsPinned, menuItems = wsMenu, modifier = foldingSection()) {
                            // Drag to reorder, in herdr's own order only.
                            AgentReorderRows(tabs, { it.id }, onMove = { from, offset ->
                                val model = agents ?: return@AgentReorderRows
                                Haptics.impact(Haptics.Impact.Light)
                                scope.launch { runCatching { model.move(tabs[from], offset) } }
                            }) { tab -> TabRow(snapshot, tab, agents?.isMuted(tab) == true) }
                        }
                    }
                } else {
                    item("ws-" + ws.id) {
                        HomeSectionHeader(header = wsHeader, pinned = wsPinned, menuItems = wsMenu, modifier = foldingSection())
                    }
                    ledItems(tabs, "ws-${ws.id}", "ws-${ws.id}-", modifier = { foldingSection() }) { tab -> unitRows(tab, named = true) }
                    if (starting == ws.id) {
                        item("ws-${ws.id}-starting") { StartingRow() }
                    }
                    item("ws-${ws.id}-end") { Spacer(foldingSection().height(HomeSectionGap)) }
                }
            }
        } else if (bySmart && !editing && !treeOn) {
            if (snoozedTabs.isNotEmpty()) {
                item("snoozed") {
                    Column(foldingSection()) {
                        FoldHeader("Snoozed", snoozedTabs.size, snoozedFolded) {
                            snoozedFolded = !snoozedFolded
                            Defaults.set("agents.snoozedFolded", snoozedFolded)
                        }
                    }
                }
                if (!snoozedFolded) {
                    snoozedTabs.forEachIndexed { i, tab ->
                        item("snoozed-row-${tab.id}") {
                            Box(foldingSection().graphicsLayer { alpha = 0.65f }) { tabRow(tab) }
                        }
                    }
                }
                item("snoozed-end") { Spacer(foldingSection().height(HomeSectionGap)) }
            }
            val smartState = agents?.smartCategories ?: me.yetone.alma.threads.SmartCategoriesState.Empty
            if (smartState.running || smartState.errorCode == "no_tool_model" || smartState.error.isNotEmpty()) {
                item("smart-banner") {
                    HerdrSmartBanner(
                        state = smartState,
                        openSettings = { app.settingsOpen = true },
                        retry = { scope.launch { agents?.classifySmartCategories("incremental") } },
                    )
                }
            }
            val smartTabs = shown(snapshot).flatMap { ws ->
                snapshot.tabs(ws, chatSort).filter { it.id !in pins && it.id !in away && it.id !in snoozedTabIDs && nest[it.id] == null }
            }
            val (buckets, uncat) = smartState.group(smartTabs) { it.id }
            val canSmartAct = agents?.connected == true && agents.herdrOnline
            for ((cat, tabs) in buckets) {
                val fk = "smart-${cat.id}"
                val isFolded = fk in smartFolded
                val catMenu = buildList {
                    if (canSmartAct) {
                        add(MenuItem("Rename Category…", "pencil") {
                            val raw = agents?.member(cat.id)?.model?.smartCategories?.categories
                                ?.firstOrNull { it.id == HerdrScope.local(cat.id) }?.name ?: cat.name
                            smartCatName = raw
                            renamingSmartCat = cat
                        })
                        add(MenuItem("Reclassify", "arrow.clockwise", enabled = !smartState.running) {
                            Haptics.selection()
                            scope.launch { agents?.classifySmartCategories("recluster") }
                        })
                        add(MenuItem("Delete Category", "trash", destructive = true) {
                            Haptics.impact(Haptics.Impact.Medium)
                            scope.launch { agents?.removeSmartCategory(cat.id) }
                        })
                    }
                }
                item(fk) {
                    Column(foldingSection()) {
                        SmartFoldHeader(cat.name, cat.symbol, tabs.size, isFolded, catMenu) { toggleSmartFold(fk) }
                    }
                }
                if (!isFolded) {
                    ledItems(tabs, fk, "smart-", modifier = { foldingSection() }) { tab ->
                        unitRows(tab, time = snapshot.knowsTimes)
                    }
                }
                item("$fk-end") { Spacer(foldingSection().height(HomeSectionGap)) }
            }
            if (uncat.isNotEmpty()) {
                val fk = "smart-uncat"
                val isFolded = fk in smartFolded
                val uncatMenu = if (!canSmartAct) emptyList() else listOf(
                    MenuItem("Reclassify", "arrow.clockwise", enabled = !smartState.running) {
                        Haptics.selection()
                        scope.launch { agents?.classifySmartCategories("recluster") }
                    },
                )
                item(fk) {
                    Column(foldingSection()) {
                        SmartFoldHeader("Uncategorized", "tray", uncat.size, isFolded, uncatMenu) { toggleSmartFold(fk) }
                    }
                }
                if (!isFolded) {
                    ledItems(uncat, fk, "smart-", modifier = { foldingSection() }) { tab ->
                        unitRows(tab, time = snapshot.knowsTimes)
                    }
                }
                item("$fk-end") { Spacer(foldingSection().height(HomeSectionGap)) }
            }
            if (starting != null) {
                item("smart-starting") { StartingRow() }
            }
        } else {
            // Working, dimmed: nothing to do there yet; then Snoozed; then Settled.
            val (working, settled) = AgentAttention.split(snapshot, shown(snapshot), chatSort, urgent, pin, pins.toSet() + away + snoozedTabIDs, nest, activeLeadPanes)
            if (working.isNotEmpty() || starting != null) {
                item("working") {
                    Column(foldingSection()) {
                        FoldHeader("Working", working.size, folds.looksFolded("working", workingFolded)) {
                            folds.toggle("working", workingFolded) { workingFolded = it; Defaults.set("agents.workingFolded", it) }
                        }
                    }
                }
                if (!workingFolded) {
                    ledItems(working, "working", "working-", dimmed = true, modifier = { foldingSection().foldingRows(folds, "working") }) { tab ->
                        unitRows(tab, route = route(tab), dimmed = true)
                    }
                }
                if (starting != null) {
                    item("working-starting") { StartingRow() }
                }
                item("working-end") { Spacer(foldingSection().height(HomeSectionGap)) }
            }
            if (snoozedTabs.isNotEmpty()) {
                item("snoozed") {
                    Column(foldingSection()) {
                        FoldHeader("Snoozed", snoozedTabs.size, snoozedFolded) {
                            snoozedFolded = !snoozedFolded
                            Defaults.set("agents.snoozedFolded", snoozedFolded)
                        }
                    }
                }
                if (!snoozedFolded) {
                    snoozedTabs.forEachIndexed { i, tab ->
                        item("snoozed-row-${tab.id}") {
                            Box(foldingSection().graphicsLayer { alpha = 0.65f }) { tabRow(tab) }
                        }
                    }
                }
                item("snoozed-end") { Spacer(foldingSection().height(HomeSectionGap)) }
            }
            // By when each chat last moved, newest first, when the computer
            // says; else one Settled section, as before. A row an item of its
            // own, so the scrubber can bring it to the top.
            val knowsTimes = snapshot.knowsTimes
            val timed: Map<AgentTimeSection, List<HerdrTab>> = if (!knowsTimes) mapOf(AgentTimeSection.Today to settled) else {
                val dated = settled.map { it to snapshot.lastActive(it) }
                val ordered = if (chatSort == AgentSort.Name) dated else dated.sortedByDescending { it.second ?: java.time.Instant.MIN }
                ordered.groupBy({ AgentTimeSection.of(it.second, clock) }, { it.first })
            }
            for (section in AgentTimeSection.entries) {
                val tabs = timed[section].orEmpty()
                if (tabs.isEmpty()) continue
                val fk = section.foldKey
                val isFolded = folded(section)
                item("sec-$fk") {
                    Column(foldingSection()) {
                        FoldHeader(if (knowsTimes) section.title else "Settled", tabs.size, folds.looksFolded(fk, isFolded)) {
                            folds.toggle(fk, isFolded) { setFolded(section, it) }
                        }
                    }
                }
                if (!isFolded) {
                    ledItems(tabs, fk, "", modifier = { foldingSection().foldingRows(folds, fk) }) { tab -> unitRows(tab, time = knowsTimes) }
                }
                item("sec-$fk-end") { Spacer(foldingSection().height(HomeSectionGap)) }
            }
        }

        // The chats put off, out of the way at the bottom, dimmed, each with
        // when it comes back.
        val laterTabs = if (editing) emptyList() else later.entries.sortedBy { it.value }.mapNotNull { snapshot.tab(it.key) }.filter { it.workspaceID in spaces && it.id !in readTabs }
        if (laterTabs.isNotEmpty()) {
            item("later") {
                Column(Modifier.animateItem()) {
                    FoldHeader("Later", laterTabs.size, laterFolded) {
                        laterFolded = !laterFolded
                        Defaults.set("agents.laterFolded", laterFolded)
                    }
                }
            }
            if (!laterFolded) {
                laterTabs.forEachIndexed { i, tab ->
                    item("later-row-${tab.id}") {
                        Box(Modifier.animateItem().graphicsLayer { alpha = 0.55f }) { tabRow(tab) }
                    }
                }
            }
            item("later-end") { Spacer(Modifier.height(HomeSectionGap)) }
        }

        // The chats the user is done with, last of all, the newest marked
        // first, folded until opened. Those listed under one come along.
        val doneRows = if (editing) emptyList() else AgentAttention.newestFirst(doneTabs).mapNotNull { snapshot.tab(it) }
            .filter { it.workspaceID in spaces && nest[it.id] == null && later[it.id] == null && it.id !in snoozedTabIDs && it.id !in readTabs }
        if (doneRows.isNotEmpty()) {
            item("done") {
                Column(Modifier.animateItem()) {
                    FoldHeader(if (L10n.chinese) "已完成" else "Done", doneRows.size, doneFolded) {
                        doneFolded = !doneFolded
                        Defaults.set("agents.doneFolded", doneFolded)
                    }
                }
            }
            if (!doneFolded) {
                doneRows.forEachIndexed { i, tab ->
                    item("done-row-${tab.id}") {
                        Column(Modifier.animateItem()) { unitRows(tab, time = true, dimmed = true) }
                    }
                }
            }
            item("done-end") { Spacer(Modifier.height(HomeSectionGap)) }
        }

        // No boards yet: a row like Archived's at the very bottom, out of the way.
        if (boardsShown && !editing && boardCount == 0) item("boards-end") { BoardsLinkRow(Modifier.animateItem()) }

        // The chats archived to free the computer, at the very bottom: with
        // one workspace showing, only that workspace's.
        val space = current(snapshot)
        val archived = agents?.archivedCount(space) ?: 0
        if (!editing && archived > 0) {
            item("archived") {
                Column(Modifier.animateItem()) {
                    IosRow(
                        onClick = { nav?.push(space?.let { AgentRoute.archived(it.id) } ?: agents?.archiveRoute ?: AgentRoute.ARCHIVED) },
                        separator = false, contentPadding = HomeRowPadding,
                    ) {
                        ListLinkRow("Archived", "archivebox", archived)
                    }
                    Spacer(Modifier.height(HomeSectionGap))
                }
            }
        }
    }

    // On the space on screen's computer, else the computer on screen, else
    // the first one answering; with several listed, the sheet picks among them.
    val target = agents?.let { a ->
        val up = a.members.filter { it.model.connected && it.model.herdrOnline }
        current(snapshot)?.let { a.member(it.id) }
            ?: a.primary?.takeIf { p -> up.any { it.id == p.id } }
            ?: up.firstOrNull() ?: a.primary ?: a.members.firstOrNull()
    }
    if (creatingWorkspace && agents != null && target != null) {
        val up = agents.members.filter { it.model.connected && it.model.herdrOnline }
        val computers = if (up.any { it.id == target.id }) up else listOf(target) + up
        NewWorkspaceSheet(computers, target.id, { folders(it) }, onDismiss = { creatingWorkspace = false }) { on, ws, pane ->
            select(ws?.let { HerdrScope.scoped(it, on.scope) } ?: selected)
            if (pane != null) nav?.push(AgentRoute.pane(HerdrScope.scoped(pane, on.scope)))
        }
    }
    // The close alert for a headless run: ALMA_DEV_CLOSE=1 (as the iOS screenshot build).
    LaunchedEffect(Unit) {
        if (me.yetone.alma.support.DevFlags.env("ALMA_DEV_CLOSE") != null) {
            kotlinx.coroutines.delay(6000)
            closing = agents?.snapshot?.tabs?.firstOrNull()
        }
    }
    TabDialogs(agents, renaming, { renaming = it }, newLabel, { newLabel = it }, closing, { closing = it }, startError, { startError = it })
    SpaceDialogs(agents, renamingSpace, { renamingSpace = it }, newLabel, { newLabel = it }, closingSpace) { closingSpace = it }
    renamingSmartCat?.let { cat ->
        val rawCurrent = agents?.member(cat.id)?.model?.smartCategories?.categories
            ?.firstOrNull { it.id == HerdrScope.local(cat.id) }?.name ?: cat.name
        RenameTabSheet(
            "Rename Category", rawCurrent, "Category name", emptyList(), smartCatName, { smartCatName = it },
            onDismiss = { renamingSmartCat = null },
        ) { name ->
            scope.launch { runCatching { agents?.renameSmartCategory(cat.id, name) } }
        }
    }
    foldersOf?.let { ws ->
        me.yetone.alma.threads.MoreFoldersSheet(ws.title, ws.extraDirs, onDismiss = { foldersOf = null }) { dirs ->
            agents?.setWorkspaceDirs(ws, dirs) ?: throw AgentError("That computer isn't answering.")
        }
    }
    worktreeOf?.let { ws ->
        val live = snapshot.workspace(ws.id) ?: ws
        WorktreeSheet(ws.title, live.worktree, onDismiss = { worktreeOf = null }) { on, base ->
            agents?.setWorktree(ws, on, base) ?: throw AgentError("That computer isn't answering.")
        }
    }
    worktreeError?.let { e ->
        IosAlert("Couldn't change the worktree setting", e, listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { worktreeError = null })
    }
    PRMergeDialog(agents?.primary?.model, merging) { merging = it }
    handOff?.let { (member, pane) ->
        me.yetone.alma.lead.HandOffSheet(member.model.backend, "herdr:$pane", onDismiss = { handOff = null }) { target ->
            handOff = null
            me.yetone.alma.lead.leadOpen(app, target.open, member.scope)
        }
    }
    archiveError?.let { e ->
        IosAlert("Couldn't archive the chat", e, listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { archiveError = null })
    }
    movingAll?.let { ask ->
        IosAlert(
            ask.title, ask.why,
            listOf(AlertButton("Cancel", AlertButton.Role.Cancel), AlertButton("Move") { moveAll(ask) }),
            onDismiss = { movingAll = null },
        )
    }
    snoozing?.let { tab ->
        // `confirmationDialog("Later")`, its title hidden: just the times.
        IosConfirmationDialog(
            "", null,
            LaterChoice.all(java.time.Instant.now()).map { choice -> AlertButton(choice.title) { setLater(tab, choice.date) } } +
                AlertButton("Cancel", AlertButton.Role.Cancel),
            onDismiss = { snoozing = null },
        )
    }
    SimulatorLauncher(simulators, devHook = workspaceID == null)
    if (gamesShown) BubbleWrapSheet { gamesShown = false }
    if (quotaShown) QuotaSheet(app, agents?.primary?.scope) { quotaShown = false }
    desktop?.let { d -> me.yetone.alma.artifacts.ComputerSheet(d, null) { desktop = null } }
}

/** A tab's row: swipe to close or pin it, or (leading) to handle it or put
 *  it off; long press for the rest. No destructive role on the swipe: the
 *  alert answers it. */
@Composable
internal fun TabListRow(
    tab: HerdrTab,
    snapshot: HerdrSnapshot,
    /** Under its folder in the Tree style: the row needn't say where it is. */
    placed: Boolean = false,
    mark: RowMark = RowMark.Agent,
    muted: Boolean,
    read: Boolean,
    note: RowNote?,
    pr: HerdrPR?,
    /** A finger rests on the row, about to open it. */
    ready: () -> Unit = {},
    open: () -> Unit,
    rename: () -> Unit,
    close: () -> Unit,
    mute: MenuItem?,
    pin: MenuItem?,
    laterItems: List<MenuItem> = emptyList(),
    permissionItem: MenuItem? = null,
    smartCategoryItem: MenuItem? = null,
    /** Archives the chat; null where it can't be. */
    archive: (() -> Unit)? = null,
    /** Hands the chat off to another agent; null where it can't. */
    handOff: (() -> Unit)? = null,
    leading: List<SwipeAction>,
    prItems: List<MenuItem>,
    /** When the chat last moved, on the title's line. */
    time: String? = null,
    /** The chat's own words a search matched, in place of the subtitle. */
    snippet: String? = null,
    query: String = "",
    /** The computer it's on, when the list holds several. */
    computer: String? = null,
    /** That computer isn't answering: what the row shows is last time's. */
    offline: Boolean = false,
    /** The chat's goal and loop (AgentGoal.kt), and its computer's clock less the phone's. */
    goalLoop: HerdrGoalLoop? = null,
    goalLoopSkew: Long = 0L,
    /** Whether its work is in origin's default branch. */
    landed: HerdrLanded? = null,
    /** Manual parent-child collapse control when this tab has nested sub-sessions. */
    parentFold: ParentFoldControl? = null,
    /** Promote non-blocked row to Working when a Herdr Lead has working children. */
    workingOverride: Boolean = false,
) {
    var menu by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()
    Box(Modifier.contextMenuAnchor(anchor)) {
        SwipeRow(
            leading = leading,
            trailing = listOfNotNull(
                SwipeAction("Close", "xmark", Theme.Swipe.destructive, close),
                archive?.let { SwipeAction("Archive", "archivebox", Theme.Swipe.quiet, it) },
                pin?.let { SwipeAction(it.title, it.symbol ?: "pin", Theme.Swipe.pin, it.action) },
            ),
        ) {
            // The page's own colour, so a swipe slides the row over its buttons.
            Box(Modifier.background(Theme.Surface.background)) {
                IosRow(
                    Modifier.beforeTap(ready),
                    onClick = open, onLongClick = { Haptics.impact(Haptics.Impact.Light); menu = true },
                    separator = false, contentPadding = HomeRowPadding,
                ) {
                    TabRow(snapshot, tab, muted, read, note, pr, time, snippet, query, computer, offline, goalLoop, goalLoopSkew, workingOverride, placed, mark, parentFold)
                }
            }
        }
        IosContextMenu(
            menu, { menu = false },
            listOfNotNull(
                // What the row's branch or merge mark means, in words.
                landed?.let { MenuItem.Header(landedSummary(it)) },
                parentFold?.let { pf ->
                    MenuItem(
                        L10n.tr(if (pf.folded) "Show sub-sessions" else "Hide sub-sessions"),
                        if (pf.folded) "chevron.down" else "chevron.up",
                        action = pf.toggle,
                    )
                },
                pin,
            ) + laterItems + listOfNotNull(
                MenuItem("Rename", "pencil", action = rename),
                mute,
                permissionItem,
                smartCategoryItem,
            ) + (if (prItems.isEmpty()) emptyList() else listOf(MenuItem.Divider) + prItems + MenuItem.Divider) +
                listOfNotNull(
                    handOff?.let { MenuItem(me.yetone.alma.lead.LeadL.handOff, "arrow.uturn.forward", action = it) },
                    archive?.let { MenuItem("Archive", "archivebox", action = it) },
                    MenuItem("Close Tab", "xmark", destructive = true, action = close),
                ),
            anchor, previewBackground = Theme.Surface.background,
        ) {
            Row(Modifier.fillMaxSize().padding(horizontal = HomeMargin), verticalAlignment = Alignment.CenterVertically) {
                TabRow(snapshot, tab, muted, read, note, pr, time, snippet, query, computer, offline, goalLoop, goalLoopSkew, workingOverride, placed, mark, parentFold)
            }
        }
    }
}

/** The rename, close and start-failure dialogs of the agents list. */
@Composable
private fun TabDialogs(
    agents: AgentFleet?,
    renaming: HerdrTab?,
    setRenaming: (HerdrTab?) -> Unit,
    newLabel: String,
    setNewLabel: (String) -> Unit,
    closing: HerdrTab?,
    setClosing: (HerdrTab?) -> Unit,
    startError: String?,
    setStartError: (String?) -> Unit,
) {
    val scope = rememberCoroutineScope()
    // A tab closed on the Mac meanwhile has nothing left to ask about.
    val ids = agents?.snapshot?.tabs?.map { it.id }
    LaunchedEffect(ids) {
        if (ids == null) return@LaunchedEffect
        if (closing != null && closing.id !in ids) setClosing(null)
        if (renaming != null && renaming.id !in ids) setRenaming(null)
    }
    if (startError != null) {
        IosAlert(
            "Couldn't start the agent", startError,
            listOf(AlertButton("OK", AlertButton.Role.Cancel)),
            onDismiss = { setStartError(null) },
        )
    }
    if (renaming != null) {
        RenameTabSheet(
            renaming, (agents?.snapshot ?: HerdrSnapshot.empty).sessionTitles(renaming), newLabel, setNewLabel,
            onDismiss = { setRenaming(null) },
        ) { name -> scope.launch { runCatching { agents?.rename(renaming, name) } } }
    }
    // An alert, not a confirmation sheet, so a running agent redrawing the
    // row cannot take it away.
    if (closing != null) {
        IosAlert(
            "Close “${closing.displayName}”?",
            "Everything running in this tab on your computer stops.",
            listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton("Close Tab", AlertButton.Role.Destructive) { scope.launch { runCatching { agents?.close(closing) } } },
            ),
            onDismiss = { setClosing(null) },
        )
    }
}

/** Rename and Close of a workspace, from its menu. */
@Composable
private fun SpaceDialogs(
    agents: AgentFleet?,
    renaming: HerdrWorkspace?,
    setRenaming: (HerdrWorkspace?) -> Unit,
    newLabel: String,
    setNewLabel: (String) -> Unit,
    closing: HerdrWorkspace?,
    setClosing: (HerdrWorkspace?) -> Unit,
) {
    val scope = rememberCoroutineScope()
    // A workspace closed on the Mac meanwhile has nothing left to ask about.
    val ids = agents?.snapshot?.workspaces?.map { it.id }
    LaunchedEffect(ids) {
        if (ids == null) return@LaunchedEffect
        if (closing != null && closing.id !in ids) setClosing(null)
        if (renaming != null && renaming.id !in ids) setRenaming(null)
    }
    if (renaming != null) {
        RenameTabSheet(
            "Rename Workspace", renaming.label, renaming.title, emptyList(), newLabel, setNewLabel,
            onDismiss = { setRenaming(null) },
        ) { name ->
            scope.launch {
                try { agents?.rename(renaming, name) } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (_: Throwable) { Haptics.notify(Haptics.Notify.Error) }
            }
        }
    }
    if (closing != null) {
        IosAlert(
            "Close “${closing.title}”?",
            "Every tab in this workspace closes, and their agents quit.",
            listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton("Close Workspace", AlertButton.Role.Destructive) {
                    Haptics.notify(Haptics.Notify.Warning)
                    scope.launch {
                        try { agents?.close(closing) } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (_: Throwable) { Haptics.notify(Haptics.Notify.Error) }
                    }
                },
            ),
            onDismiss = { setClosing(null) },
        )
    }
}

@Composable
internal fun RowScope.TabRow(
    snapshot: HerdrSnapshot,
    tab: HerdrTab,
    muted: Boolean = false,
    /** Finished and opened since: no dot, whatever herdr still says. */
    read: Boolean = false,
    note: RowNote? = null,
    pr: HerdrPR? = null,
    time: String? = null,
    snippet: String? = null,
    query: String = "",
    computer: String? = null,
    offline: Boolean = false,
    goalLoop: HerdrGoalLoop? = null,
    goalLoopSkew: Long = 0L,
    /** Promote non-blocked row to Working when a Herdr Lead has working children. */
    workingOverride: Boolean = false,
    /** Under its folder in the Tree style: the row needn't say where it is. */
    placed: Boolean = false,
    mark: RowMark = RowMark.Agent,
    parentFold: ParentFoldControl? = null,
) {
    val panes = snapshot.panes(tab)
    val lead = snapshot.leadPane(tab)
    val title = snapshot.title(tab)
    val status = when {
        workingOverride && tab.agentStatus != AgentStatus.Blocked -> AgentStatus.Working
        read && tab.agentStatus == AgentStatus.Done -> AgentStatus.Idle
        else -> tab.agentStatus
    }
    // Greyed: its state is the last the computer sent.
    val grey by androidx.compose.animation.core.animateFloatAsState(if (offline) 1f else 0f, Motion.snappy(), label = "offline")
    val hasDraft = panes.any { AgentComposerDrafts.hasDraft(it.id, activePairingId = null) }
    val goal = goalLoop?.rowGoal
    val slot = RowSlot.of(status, note, hasPR = pr != null, hasLoop = goalLoop?.loop != null, hasTime = time != null)
    // A quiet tag: whose agent it is. Its folder already says so, but not
    // that it's away.
    val tag = if (placed) (if (offline) L10n.tr("offline") else null) else computer?.let { if (offline) "$it · " + L10n.tr("offline") else it }
    AgentRowLine(
        // A title from the chat is the chat's words, not the app's.
        if (tab.isNamed) title else if (title == tab.displayName) L10n.tr(title) else title,
        strong = note?.waits == true || status == AgentStatus.Blocked || status == AgentStatus.Done,
        modifier = Modifier.graphicsLayer { alpha = 1f - 0.3f * grey }.then(if (offline) Modifier.offlineGrey() else Modifier),
        mark = {
            when (mark) {
                RowMark.Agent -> AgentRowMark(lead?.agent)
                is RowMark.Workspace -> WorkspaceTile(mark.icon, mark.name)
            }
        },
        marks = {
            if (muted) Sym("bell.slash", IosFont.caption2, Theme.Text.tertiary, contentDescription = "Muted")
            AnimatedVisibility(lead?.sleeping == true, enter = fadeIn(Motion.snappy()) + scaleIn(Motion.snappy(), initialScale = 0.9f), exit = fadeOut(Motion.snappy())) {
                SleepLeaf()
            }
            Fading(goal) { GoalRowGlyph(it) }
            if (hasDraft) Sym("pencil", IosFont.caption2, Theme.Text.tertiary, contentDescription = L10n.tr("Unsent draft"))
        },
        slot = {
            if (tag != null) T(tag, IosFont.footnote, Theme.Text.tertiary, Modifier.widthIn(max = 96.dp), maxLines = 1)
            Fading(pr.takeIf { slot.pr }) { PRBadge(it, quiet = true) }
            // Before what the row says at its end: the galaxies, dots and
            // times of every row stand on one line down the list.
            if (parentFold != null) ParentFoldButton(parentFold)
            Fading(goalLoop?.loop.takeIf { slot.loop }) { LoopRowTime(it, goalLoopSkew) }
            if (slot.time && time != null) T(time, IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1)
            if (note != null || lead?.agent != null && status.shows) StatusTransition(status, note, inRow = true)
        },
        under = snippet?.let { words ->
            {
                androidx.compose.material3.Text(
                    markedSnippet(words, query, Theme.Text.primary),
                    style = IosFont.footnote, color = Sys.secondaryLabel, maxLines = 2, overflow = TextOverflow.Ellipsis,
                )
            }
        },
    )
}

/** Fades in what comes and out what goes, drawing the last of it meanwhile. */
@Composable
private fun <V : Any> RowScope.Fading(value: V?, content: @Composable (V) -> Unit) {
    AnimatedVisibility(value != null, enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
        var last by remember { mutableStateOf(value) }
        if (value != null) last = value
        last?.let { content(it) }
    }
}

/**
 * Where the More menu's Archived goes: the workspace showing, when it has
 * archived chats, or all of them.
 */
private fun archivedEntry(agents: AgentFleet?, snapshot: HerdrSnapshot, space: HerdrWorkspace?): Pair<String, Int>? {
    val total = agents?.archivedCount ?: 0
    if (agents == null || total <= 0) return null
    if (space != null) {
        val n = agents.archivedCount(space) ?: 0
        if (n > 0) return AgentRoute.archived(space.id) to n
    }
    return agents.archiveRoute to total
}

/** The snippet with each word of the query in the text colour, bold. */
internal fun markedSnippet(text: String, query: String, color: Color): androidx.compose.ui.text.AnnotatedString =
    androidx.compose.ui.text.buildAnnotatedString {
        append(text)
        for (r in AgentSearch.ranges(text, query)) {
            addStyle(androidx.compose.ui.text.SpanStyle(color = color, fontWeight = androidx.compose.ui.text.font.FontWeight.SemiBold), r.first, r.last + 1)
        }
    }

/** What the chat is about, unless the row's title already says it; then
 *  where it is. */
internal fun tabSubtitle(tab: HerdrTab, pane: HerdrPane?, count: Int, rowTitle: String? = null, placed: Boolean = false): String {
    val parts = mutableListOf<String>()
    val turn = pane?.turnTitle
    val title = pane?.title
    if (!turn.isNullOrEmpty() && turn != tab.label && turn != rowTitle) parts.add(turn)
    else if (pane != null && !title.isNullOrEmpty() && title != tab.label && title != rowTitle && !pane.titleIsAgentName && pane.topicTitle != rowTitle) parts.add(title)
    if (!placed) pane?.shortCwd?.let { parts.add(it) }
    if (count > 1) parts.add("$count panes")
    // Its agent's mark isn't left alone on the line.
    if (parts.isEmpty() && pane != null) (if (pane.agent != null) pane.agentName else pane.shortCwd)?.let { parts.add(it) }
    return parts.joinToString(" · ")
}

/** One tap to show a single workspace. A dot marks one with an agent
 *  waiting on you. */
@Composable
private fun WorkspaceBar(
    snapshot: HerdrSnapshot,
    selected: String,
    spaceSort: AgentSort,
    muted: Set<String>,
    pinned: List<String> = emptyList(),
    menu: (HerdrWorkspace) -> List<MenuItem>,
    machineOf: (HerdrWorkspace) -> String? = { it.machine },
    select: (String) -> Unit,
) {
    val scroll = rememberScrollState()
    val density = LocalDensity.current
    val positions = remember { mutableStateMapOf<String, Pair<Int, Int>>() }
    var barWidth by remember { mutableIntStateOf(0) }
    val pinnedSet = remember(pinned) { pinned.toSet() }

    fun center(id: String): Int? {
        val (x, w) = positions[id] ?: return null
        return (x + w / 2 - barWidth / 2).coerceIn(0, scroll.maxValue)
    }
    // A space chosen from the title comes into view on the bar.
    var appeared by remember { mutableStateOf(false) }
    LaunchedEffect(selected, positions[selected], barWidth) {
        val target = center(selected) ?: return@LaunchedEffect
        if (appeared) scroll.animateScrollTo(target, Motion.snappy()) else scroll.scrollTo(target)
        appeared = true
    }

    Row(
        Modifier.fillMaxWidth()
            .onGloballyPositioned { barWidth = it.size.width }
            .horizontalScroll(scroll)
            .padding(horizontal = HomeMargin, vertical = 2.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        @Composable
        fun chip(title: String, id: String, waiting: Boolean, items: List<MenuItem> = emptyList(), isMuted: Boolean = id in muted, isPinned: Boolean = false, machine: String? = null) {
            val on = selected == id
            var shown by remember { mutableStateOf(false) }
            val anchor = rememberContextMenuAnchor()
            @Composable
            fun face(m: Modifier) = Row(
                // Glass, the selected one tinted with the text colour.
                m.floatingChrome(CircleShape, tint = if (on) Theme.Text.primary else null).padding(horizontal = 14.dp, vertical = 7.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                if (waiting) AgentStatusDot(AgentStatus.Blocked)
                if (isPinned) Sym("pin.fill", IosFont.caption2, if (on) Theme.Surface.background.copy(alpha = 0.8f) else Theme.Text.secondary)
                T(
                    title,
                    if (on) IosFont.subheadline.semibold else IosFont.subheadline,
                    if (on) Theme.Surface.background else Theme.Text.primary,
                    maxLines = 1,
                )
                if (!machine.isNullOrEmpty()) {
                    T(
                        machine,
                        IosFont.caption,
                        if (on) Theme.Surface.background.copy(alpha = 0.7f) else Theme.Text.secondary,
                        maxLines = 1,
                    )
                }
                if (isMuted) Sym("bell.slash", IosFont.caption2, if (on) Theme.Surface.background else Theme.Text.secondary)
            }
            val margin = HomeMargin
            face(
                Modifier
                    .onGloballyPositioned {
                        positions[id] = it.positionInParent().x.toInt() + with(density) { margin.roundToPx() } to it.size.width
                    }
                    .contextMenuAnchor(anchor)
                    .pressable(onLongClick = if (items.isEmpty()) null else ({ Haptics.impact(Haptics.Impact.Light); shown = true })) {
                        Haptics.selection()
                        select(id)
                    },
            )
            // iOS lifts the capsule itself and centres its menu under it.
            if (items.isNotEmpty()) IosContextMenu(
                shown, { shown = false }, items, anchor,
                previewBackground = Color.Transparent, previewShape = CircleShape, menuCentered = true,
            ) { face(Modifier.fillMaxSize()) }
        }
        chip("All", "", false)
        for (ws in snapshot.workspaces(spaceSort, pinned)) {
            key(ws.id) {
                chip(ws.label, ws.id, snapshot.panes.any { it.workspaceID == ws.id && it.agentStatus == AgentStatus.Blocked }, menu(ws), ws.ids.any { it in muted }, ws.ids.any { it in pinnedSet }, machineOf(ws))
            }
        }
    }
}

/** How the Agents list picks a workspace ("agents.workspaceStyle"). */
enum class WorkspaceStyle(val raw: String, val title: String, val icon: String) {
    /** Nothing above the list: the title's menu picks the workspace. */
    Title("title", "Title Menu", "chevron.down"),
    Chips("chips", "Chips", "tag"),
    Cards("cards", "Cards", "square.stack"),
    Deck("deck", "Deck", "rectangle"),
    Tree("tree", "Tree", "list.bullet.indent");

    companion object {
        fun from(raw: String?) = entries.firstOrNull { it.raw == raw } ?: Title
    }
}

/** What a workspace card shows: All first, then each space in the bar's order. */
private class SpaceFace(
    val id: String,
    val title: String,
    val ws: HerdrWorkspace?,
    val tabs: Int,
    val working: Int,
    val waiting: Boolean,
    val muted: Boolean,
    val pinned: Boolean = false,
    /** The project's own logo, shown in place of the letter. */
    val icon: androidx.compose.ui.graphics.ImageBitmap? = null,
    val machine: String? = null,
)

private fun spaceFaces(
    snapshot: HerdrSnapshot, sort: AgentSort, muted: Set<String>,
    pinned: List<String> = emptyList(),
    icons: Map<String, androidx.compose.ui.graphics.ImageBitmap> = emptyMap(),
    machineOf: (HerdrWorkspace) -> String? = { it.machine },
): List<SpaceFace> {
    fun working(ids: Collection<String>?) = snapshot.panes.count { (ids == null || it.workspaceID in ids) && it.agent != null && it.agentStatus == AgentStatus.Working }
    fun waiting(ids: Collection<String>?) = snapshot.panes.any { (ids == null || it.workspaceID in ids) && it.agentStatus == AgentStatus.Blocked }
    val pinnedSet = pinned.toSet()
    val all = SpaceFace("", "All", null, snapshot.tabs.size, working(null), waiting(null), false)
    return listOf(all) + snapshot.workspaces(sort, pinned).map { ws ->
        val ids = ws.ids.toSet()
        SpaceFace(
            ws.id, ws.label, ws, snapshot.tabs.count { it.workspaceID in ids }, working(ids), waiting(ids), ws.ids.any { it in muted },
            pinned = ws.ids.any { it in pinnedSet },
            icon = ws.ids.firstNotNullOfOrNull { icons[it] },
            machine = machineOf(ws),
        )
    }
}

/** A workspace card at rest and the chosen one lifted off it: --pill and
 *  --card in light; dark raises by lightening, so --card and --pill-hover. */
private val SpaceRest = dyn(0xf1f1f4, 0x232327)
private val SpaceLifted = dyn(0xffffff, 0x36363d)
/** The step between them (--pill-hover; --pill in dark): the deck's middle card. */
private val SpaceBetween = dyn(0xe9e9ee, 0x2d2d33)
private val SpaceEase = androidx.compose.animation.core.CubicBezierEasing(.23f, 1f, .32f, 1f)
/** Moving on screen (the grid opening and closing): strong ease-in-out. */
private val SpaceMove = androidx.compose.animation.core.CubicBezierEasing(.77f, 0f, .175f, 1f)

private fun tabsText(n: Int) = if (n == 1) "1 tab" else "$n tabs"

/** The letter a workspace without a logo wears: its name's first, whole
 *  when it is more than one char (an emoji). */
internal fun spaceLetter(label: String): String =
    if (label.isEmpty()) "" else label.substring(0, label.offsetByCodePoints(0, 1)).uppercase()

/** A workspace's mark beside a line of small type (an agent chat's title):
 *  what its card shows, the project's own logo, else its letter on a quiet
 *  tile. No taller than the line, so the title's glass keeps its height
 *  (iOS: `WorkspaceMark`). */
@Composable
internal fun WorkspaceMark(icon: androidx.compose.ui.graphics.ImageBitmap?, letter: String) {
    // Grows with the type beside it.
    val size = with(androidx.compose.ui.platform.LocalDensity.current) { 12.sp.toDp() }
    when {
        icon != null -> androidx.compose.foundation.Image(
            icon, contentDescription = null,
            modifier = Modifier.size(size).clip(RoundedCornerShape(size * .23f)),
            contentScale = androidx.compose.ui.layout.ContentScale.Fit,
            filterQuality = androidx.compose.ui.graphics.FilterQuality.High,
        )
        letter.isNotEmpty() -> Box(
            Modifier.size(size).clip(RoundedCornerShape(size * .25f)).background(Theme.Text.primary.copy(alpha = .1f)),
            contentAlignment = Alignment.Center,
        ) {
            androidx.compose.material3.Text(
                letter, style = IosFont.caption2.copy(fontSize = 8.sp, lineHeight = 8.sp, fontWeight = FontWeight.SemiBold),
                color = Theme.Text.secondary,
            )
        }
        else -> Sym("folder.fill", 9.dp, Theme.Text.secondary)
    }
}

/** The serif first letter, in a hairline square; All has the stack mark. */
@Composable
private fun SpaceMonogram(face: SpaceFace, on: Boolean) {
    // The project's own logo goes without the tile.
    face.icon?.let { icon ->
        androidx.compose.foundation.Image(
            icon, contentDescription = null,
            modifier = Modifier.size(24.dp).clip(RoundedCornerShape(5.5.dp)),
            contentScale = androidx.compose.ui.layout.ContentScale.Fit,
            filterQuality = androidx.compose.ui.graphics.FilterQuality.High,
        )
        return
    }
    // The letter's tile swaps with the card: --card on the pill, --pill on
    // the chosen card; a plain semibold letter, as the sidebar's.
    val shape = RoundedCornerShape(6.dp)
    val tile by androidx.compose.animation.animateColorAsState(if (on) SpaceRest.value else SpaceLifted.value, tween(200), label = "mark")
    Box(
        Modifier.size(24.dp).clip(shape).background(tile),
        contentAlignment = Alignment.Center,
    ) {
        val tint = if (on) Theme.Text.primary else Theme.P.ctlFg.value
        if (face.ws == null) Sym("square.stack", 11.dp, tint)
        else androidx.compose.material3.Text(
            spaceLetter(face.title),
            style = IosFont.footnote.copy(fontSize = 12.sp, lineHeight = 12.sp, fontWeight = FontWeight.SemiBold),
            color = tint,
        )
    }
}

/** Long-pressed, a card offers the chip's menu, lifted with the card. */
@Composable
private fun SpaceMenuHost(
    items: List<MenuItem>,
    shape: androidx.compose.ui.graphics.Shape,
    onTap: () -> Unit,
    face: @Composable (Modifier) -> Unit,
) {
    var shown by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()
    face(
        Modifier.contextMenuAnchor(anchor)
            .pressable(scale = .97f, onLongClick = if (items.isEmpty()) null else ({ Haptics.impact(Haptics.Impact.Light); shown = true })) { onTap() },
    )
    if (items.isNotEmpty()) IosContextMenu(
        shown, { shown = false }, items, anchor,
        previewBackground = Color.Transparent, previewShape = shape, menuCentered = true,
    ) { face(Modifier.fillMaxSize()) }
}

/** Which workspace cards show, in what order. Folded, six: the first six,
 *  the chosen one taking the sixth place when it isn't among them. Open,
 *  all: [head] (the cards showing when the grid opened) first, where they
 *  were, then the rest in the bar's order, so opening never moves a card
 *  already showing. iOS: `WorkspaceCardOrder`. */
internal fun <T> spaceCardOrder(faces: List<T>, id: (T) -> String, head: List<String>, selected: String, expanded: Boolean, limit: Int = 6): List<T> {
    if (faces.size <= limit) return faces
    val first = head.mapNotNull { h -> faces.firstOrNull { id(it) == h } }
    val ids = first.mapTo(HashSet(), id)
    val order = first + faces.filter { id(it) !in ids }
    if (expanded) return order
    val top = order.take(limit)
    if (top.any { id(it) == selected }) return top
    return order.take(limit - 1) + order.filter { id(it) == selected }.ifEmpty { listOf(order[limit - 1]) }
}

/** The workspaces as a two-column grid of cards, as the sidebar shows the
 *  open page: --pill until chosen, then --card on a hairline. Six show until "more" is tapped; the
 *  chosen one is always among them. */
@Composable
private fun WorkspaceCards(
    faces: List<SpaceFace>,
    selected: String,
    menu: (HerdrWorkspace) -> List<MenuItem>,
    links: List<ListLink>,
    select: (String) -> Unit,
) {
    var expanded by remember { mutableStateOf(false) }
    // The cards showing when "more" was tapped keep their places and the
    // rest come in after them: a chosen card lifted into the sixth place
    // went back to its own when the grid opened, and every card after it
    // shuffled along (iOS: WorkspaceCards.head).
    var head by remember { mutableStateOf(emptyList<String>()) }
    val pinnedKey = faces.filter { it.pinned }.map { it.id }
    LaunchedEffect(pinnedKey) { head = emptyList() }
    val limit = 6
    val folded = spaceCardOrder(faces, { it.id }, head, selected, expanded = false, limit)
    val shown = spaceCardOrder(faces, { it.id }, head, selected, expanded, limit)
    // The cards past the sixth, open or closing: they slide in and out
    // under the first six, and what is under the grid moves along.
    val rest = spaceCardOrder(faces, { it.id }, head, selected, expanded = true, limit).drop(limit)
    val fg = Theme.Text.primary
    val shape = RoundedCornerShape(10.dp)
    @Composable
    fun rows(cards: List<SpaceFace>, modifier: Modifier = Modifier) = Column(modifier, verticalArrangement = Arrangement.spacedBy(8.dp)) {
        for (pair in cards.chunked(2)) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                for (f in pair) key(f.id) {
                    val on = f.id == selected
                    // --pill until chosen, then the open page's look: --card on a hairline.
                    val bg by androidx.compose.animation.animateColorAsState(if (on) SpaceLifted.value else SpaceRest.value, tween(200), label = "tile")
                    val edge by androidx.compose.animation.animateColorAsState(if (on) Theme.Palette.border else Color.Transparent, tween(200), label = "edge")
                    SpaceMenuHost(f.ws?.let(menu).orEmpty(), shape, { Haptics.selection(); select(f.id) }) { m ->
                        Box(
                            Modifier.weight(1f).then(m).clip(shape).background(bg).border(1.dp, edge, shape)
                                .semantics { stateDescription = if (on) L10n.tr("Selected") else "" },
                        ) {
                            Row(
                                Modifier.fillMaxWidth().padding(start = 10.dp, end = 12.dp, top = 10.dp, bottom = 10.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                            ) {
                                SpaceMonogram(f, on)
                                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
                                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                                        T(f.title, IosFont.footnote.medium, fg.copy(alpha = if (on) .95f else .78f), Modifier.weight(1f, fill = false), maxLines = 1)
                                        if (f.pinned) Sym("pin.fill", 9.dp, fg.copy(alpha = .35f))
                                        if (f.muted) Sym("bell.slash", 10.dp, fg.copy(alpha = .3f))
                                    }
                                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                                        T(if (!f.machine.isNullOrEmpty()) "${f.machine} · ${tabsText(f.tabs)}" else tabsText(f.tabs), IosFont.caption2, fg.copy(alpha = .4f), Modifier.weight(1f, fill = false), maxLines = 1)
                                        if (f.working > 0) {
                                            Spinner(9.dp, fg.copy(alpha = .5f))
                                            T("${f.working}", IosFont.caption2, fg.copy(alpha = .4f), maxLines = 1)
                                        }
                                    }
                                }
                            }
                            if (f.waiting) Box(
                                Modifier.align(Alignment.TopEnd).padding(9.dp).size(5.dp).clip(CircleShape).background(AgentStatus.Blocked.color),
                            )
                        }
                    }
                }
                if (pair.size == 1) Spacer(Modifier.weight(1f))
            }
        }
    }
    Column(Modifier.fillMaxWidth().padding(horizontal = HomeMargin)) {
        rows(if (expanded) shown.take(limit) else shown)
        androidx.compose.animation.AnimatedVisibility(
            expanded && rest.isNotEmpty(),
            enter = androidx.compose.animation.expandVertically(tween(280, easing = SpaceMove), expandFrom = Alignment.Top) +
                androidx.compose.animation.fadeIn(tween(220, delayMillis = 40, easing = SpaceEase)),
            exit = androidx.compose.animation.shrinkVertically(tween(240, easing = SpaceMove), shrinkTowards = Alignment.Top) +
                androidx.compose.animation.fadeOut(tween(140, easing = SpaceEase)),
        ) {
            rows(rest, Modifier.padding(top = 8.dp))
        }
        // The line under the cards: the links at its start and "N more" at
        // its end, or "N more" alone in the middle.
        if (faces.size > limit || links.isNotEmpty()) {
            Row(
                Modifier.fillMaxWidth().padding(top = if (links.isEmpty()) 8.dp else 1.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = if (links.isEmpty()) Arrangement.Center else Arrangement.spacedBy(8.dp),
            ) {
                ListLinkTiles(links)
                if (links.isNotEmpty()) Spacer(Modifier.weight(1f))
                if (faces.size > limit) T(
                    if (expanded) "Show less" else "${faces.size - limit} more",
                    IosFont.caption, fg.copy(alpha = .45f),
                    Modifier.clip(CircleShape)
                        .pressable {
                            if (!expanded) head = folded.map { it.id }
                            expanded = !expanded
                        }.padding(horizontal = 12.dp, vertical = if (links.isEmpty()) 4.dp else 12.dp),
                    maxLines = 1,
                )
            }
        }
    }
}

/** The workspaces as a deck: the chosen one face up and lifted like the
 *  chosen card, two borderless edges under it sinking back a step at a time,
 *  and a row of pips. Swipe or tap to turn a card. */
@Composable
private fun WorkspaceDeck(
    faces: List<SpaceFace>,
    selected: String,
    menu: (HerdrWorkspace) -> List<MenuItem>,
    select: (String) -> Unit,
) {
    if (faces.isEmpty()) return
    val i = faces.indexOfFirst { it.id == selected }.coerceAtLeast(0)
    val fg = Theme.Text.primary
    val shape = RoundedCornerShape(10.dp)
    val density = LocalDensity.current
    fun step(d: Int) {
        Haptics.selection()
        select(faces[(i + d + faces.size) % faces.size].id)
    }
    Column(Modifier.fillMaxWidth().padding(horizontal = HomeMargin), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Box(Modifier.fillMaxWidth().height(90.dp)) {
            if (faces.size > 2) Box(Modifier.padding(start = 16.dp, end = 16.dp, top = 10.dp).fillMaxWidth().height(80.dp).clip(shape).background(SpaceRest.value))
            if (faces.size > 1) Box(Modifier.padding(start = 8.dp, end = 8.dp, top = 5.dp).fillMaxWidth().height(80.dp).clip(shape).background(SpaceBetween.value))
            val face = faces[i]
            var drag by remember { mutableFloatStateOf(0f) }
            val threshold = with(density) { 40.dp.toPx() }
            SpaceMenuHost(face.ws?.let(menu).orEmpty(), shape, { step(1) }) { m ->
                Box(
                    Modifier.fillMaxWidth().height(80.dp).then(m)
                        .pointerInput(i, faces.size) {
                            detectHorizontalDragGestures(
                                onDragStart = { drag = 0f },
                                onDragEnd = { if (kotlin.math.abs(drag) > threshold) step(if (drag < 0) 1 else -1); drag = 0f },
                                onDragCancel = { drag = 0f },
                            ) { change, d -> change.consume(); drag += d }
                        }
                        .clip(shape).background(SpaceLifted.value).border(1.dp, Theme.Palette.border, shape),
                ) {
                    androidx.compose.animation.AnimatedContent(
                        face,
                        transitionSpec = {
                            (fadeIn(tween(220, easing = SpaceEase)) + slideInVertically(tween(220, easing = SpaceEase)) { with(density) { 4.dp.roundToPx() } }) togetherWith
                                fadeOut(tween(120))
                        },
                        contentKey = { it.id },
                        label = "deck",
                    ) { f ->
                        val idx = faces.indexOfFirst { it.id == f.id }.coerceAtLeast(0)
                        Column(
                            Modifier.fillMaxSize().padding(start = 14.dp, end = 14.dp, top = 11.dp, bottom = 11.dp),
                            verticalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                    T(
                                        if (f.ws == null) "All Workspaces" else f.title,
                                        IosFont.headline,
                                        fg, Modifier.weight(1f, fill = false), maxLines = 1,
                                    )
                                    if (f.pinned) Sym("pin.fill", 10.dp, fg.copy(alpha = .38f))
                                }
                                androidx.compose.material3.Text(
                                    "%02d / %02d".format(idx, faces.size - 1),
                                    style = IosFont.caption2.copy(fontFeatureSettings = "tnum"),
                                    color = Theme.P.ctlFg.value,
                                )
                            }
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                                val meta = fg.copy(alpha = .45f)
                                if (!f.machine.isNullOrEmpty()) T(f.machine, IosFont.caption, meta, Modifier.weight(1f, fill = false), maxLines = 1)
                                T(tabsText(f.tabs), IosFont.caption, meta, maxLines = 1)
                                if (f.working > 0) Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                                    Spinner(10.dp, fg.copy(alpha = .5f))
                                    T("${f.working} working", IosFont.caption, meta, maxLines = 1)
                                }
                                if (f.waiting) Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                                    Box(Modifier.size(5.dp).clip(CircleShape).background(AgentStatus.Blocked.color))
                                    T("needs you", IosFont.caption, meta, maxLines = 1)
                                }
                                if (f.muted) Sym("bell.slash", 10.dp, fg.copy(alpha = .3f))
                            }
                        }
                    }
                }
            }
        }
        Row(Modifier.align(Alignment.CenterHorizontally), verticalAlignment = Alignment.CenterVertically) {
            faces.forEachIndexed { j, f ->
                val on = j == i
                val w by androidx.compose.animation.core.animateDpAsState(if (on) 12.dp else 4.dp, tween(200, easing = androidx.compose.animation.core.CubicBezierEasing(.77f, 0f, .175f, 1f)), label = "pip")
                val c = when {
                    on -> fg.copy(alpha = .6f)
                    f.waiting -> AgentStatus.Blocked.color
                    else -> fg.copy(alpha = .16f)
                }
                Box(
                    Modifier.pressable(scale = 1f, dim = 1f) { if (!on) { Haptics.selection(); select(f.id) } }
                        .padding(horizontal = 3.dp, vertical = 6.dp),
                ) {
                    Box(Modifier.width(w).height(4.dp).clip(CircleShape).background(c))
                }
            }
        }
    }
}

/** A row that opens another list, on the chats' own grid: its symbol in the
 *  mark column, a title and how many (null: none shown). */
@Composable
fun RowScope.ListLinkRow(title: String, symbol: String, count: Int?) {
    AgentRowLine(
        L10n.tr(title), strong = false,
        mark = { Sym(symbol, 15.dp, Theme.Text.secondary) },
        slot = { if (count != null) T("$count", IosFont.footnote.copy(fontFeatureSettings = "tnum"), Sys.secondaryLabel) },
    )
}

/** Another page the agents list opens: the boards, the legion. */
private class ListLink(val title: String, val symbol: String, val count: Int, val open: () -> Unit)

/** The links side by side, each a small card on one line. A row each, with a
 *  tile and a full line to itself, took more of the page than two workspaces
 *  do (iOS: ListLinkStrip). */
@Composable
private fun ListLinkTiles(links: List<ListLink>) {
    for (l in links) {
        // A finger's height, whatever the tile's.
        Box(Modifier.pressable { Haptics.selection(); l.open() }.padding(vertical = 7.dp)) {
            Row(
                Modifier.height(32.dp).clip(RoundedCornerShape(10.dp)).background(SpaceRest.value).padding(horizontal = 11.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Sym(l.symbol, 12.dp, Theme.Text.secondary)
                T(l.title, IosFont.footnote.medium, Theme.Text.primary.copy(alpha = .78f), maxLines = 1)
                T("${l.count}", IosFont.caption.copy(fontFeatureSettings = "tnum"), Theme.Text.primary.copy(alpha = .4f), maxLines = 1)
            }
        }
    }
}

/** The agents list's Boards row while there are none yet: drawn as Archived's. */
@Composable
private fun BoardsLinkRow(modifier: Modifier = Modifier) {
    val nav = LocalNav.current
    Column(modifier) {
        IosRow(
            onClick = { nav?.push(AgentRoute.BOARDS) },
            separator = false, contentPadding = HomeRowPadding,
        ) {
            ListLinkRow("Boards", "checklist", null)
        }
        Spacer(Modifier.height(HomeSectionGap))
    }
}

/** The quiet tile at the head of a list row. */
@Composable
fun ListLinkTile(symbol: String) {
    Box(
        Modifier.size(36.dp).clip(RoundedCornerShape(9.dp)).background(Theme.Surface.composer),
        contentAlignment = Alignment.Center,
    ) {
        Sym(symbol, 15.dp, Theme.Text.secondary)
    }
}

/** The trailing edge of a row: a quiet word for an agent waiting on you, a
 *  spinner while it works, a dot when it finished. */
@Composable
fun StatusAccessory(
    status: AgentStatus,
    note: RowNote? = null,
    /** On the one line of a chat's row the words are small, and carry the colour themselves. */
    inRow: Boolean = false,
) {
    /** [exited]: it quit, in place of a question's amber. */
    @Composable
    fun word(text: String, exited: Boolean = false) {
        if (inRow) return T(text, IosFont.footnote, if (exited) Theme.Status.failed else AgentStatus.Blocked.color, maxLines = 1)
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
            if (exited) Box(Modifier.size(7.dp).background(Theme.Status.failed, CircleShape)) else AgentStatusDot(AgentStatus.Blocked)
            T(text, IosFont.subheadline, Theme.Text.secondary, maxLines = 1)
        }
    }
    if (note != null) {
        when (note) {
            is RowNote.Snoozed -> Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                Sym("clock", IosFont.caption.semibold, Theme.Text.secondary)
                T(HerdrSnoozeFormat.subtitle(note.until, note.autoResume), IosFont.caption, Theme.Text.secondary, maxLines = 1)
            }
            RowNote.UsageLimit -> word("Usage limit")
            is RowNote.Later -> Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                Sym("clock", IosFont.caption.semibold, Theme.Text.secondary)
                T(LaterChoice.`when`(note.until), IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1)
            }
            RowNote.Exited -> word("Exited", exited = true)
            RowNote.Approval -> word("Wants approval")
            RowNote.Answer -> word("Asked you")
        }
        return
    }
    androidx.compose.animation.AnimatedContent(
        targetState = status,
        transitionSpec = {
            val enter = when (targetState) {
                AgentStatus.Working -> scaleIn(Motion.snappy(), initialScale = 0.4f) + fadeIn(Motion.snappy())
                AgentStatus.Done -> scaleIn(Motion.bouncy(), initialScale = 0f)
                else -> fadeIn(Motion.snappy())
            }
            val exit = when (initialState) {
                AgentStatus.Working -> scaleOut(Motion.snappy(), targetScale = 0.4f) + fadeOut(Motion.snappy())
                else -> fadeOut(Motion.snappy())
            }
            (enter togetherWith exit).using(androidx.compose.animation.SizeTransform(clip = false))
        },
        contentAlignment = Alignment.CenterEnd,
        label = "status",
    ) { s ->
        when (s) {
            AgentStatus.Blocked -> word("Needs input")
            AgentStatus.Working -> AgentWorkingIndicator()
            AgentStatus.Done -> AgentStatusDot(s)
            AgentStatus.Idle, AgentStatus.Unknown -> {}
        }
    }
}

/**
 * An agent at work, as on the desktop (desktop-native hds_working.go) and
 * iOS: a 3×3 matrix of fine dots with a soft band of light drifting through
 * it on the diagonal, top-left to bottom-right, over and over. It only fades
 * (no turning, no travel), so it stays quiet in a list where many agents
 * work at once, and every instance reads the same frame clock, so a column of
 * working rows breathes in step.
 */
@Composable
fun AgentWorkingIndicator(size: androidx.compose.ui.unit.Dp = 14.dp, time: Double? = null) {
    // Visual effects off (or Remove animations): one still frame, the band
    // on the middle diagonal.
    val plain = me.yetone.alma.design.plainEffects
    val shown = me.yetone.alma.design.rememberOnScreen()
    val clock by produceState(0.0, time, plain) {
        if (time != null || plain) return@produceState
        // Frame times share one monotonic origin, so every indicator is at
        // the same phase; on the ambient beat they are drawn on the same
        // frames too. Each on a 25 fps clock of its own, eight rows that
        // began apart kept the window drawing at close to the screen's rate.
        ambientFrames(shown, Ambient.Fade) { value = it / 1e9 }
    }
    val ink = Theme.Text.secondary
    androidx.compose.foundation.Canvas(Modifier.size(size).semantics { contentDescription = "Working" }) {
        val t = time ?: (if (plain) 2.0 / 7 * WORKING_PERIOD else clock)
        val ph = (t % WORKING_PERIOD) / WORKING_PERIOD
        // Dots of a sixth of the box on a pitch of three eighths.
        val w = this.size.width
        val dot = w / 6
        val pitch = w * 3 / 8
        val x0 = (w - 2 * pitch - dot) / 2
        val y0 = (this.size.height - 2 * pitch - dot) / 2
        workingLevels(ph).forEachIndexed { i, v ->
            val d = dot * (1 + .2f * v)
            drawCircle(
                ink.copy(alpha = ink.alpha * (.2f + .8f * v)),
                radius = d / 2,
                center = androidx.compose.ui.geometry.Offset(x0 + (i % 3) * pitch + dot / 2, y0 + (i / 3) * pitch + dot / 2),
            )
        }
    }
}

/** One pass of the light through the matrix, in seconds. */
private const val WORKING_PERIOD = 1.6

/**
 * Each dot's light (0–1) at phase [ph] (0–1): a Gaussian band whose centre
 * goes round a loop of seven diagonals, five of them the matrix's and the
 * rest a rest beyond its corner, so the light leaves at the bottom right as
 * it comes back in at the top left with no jump.
 */
internal fun workingLevels(ph: Double): FloatArray {
    val span = 7.0
    val sigma = 0.95
    val x = ph * span
    return FloatArray(9) { i ->
        val k = (i / 3 + i % 3).toDouble() // its diagonal, 0–4
        val d = (k - x + span * 1.5).mod(span) - span / 2
        kotlin.math.exp(-d * d / (2 * sigma * sigma)).toFloat()
    }
}

/** Dev stills (ALMA_DEV_INK): the indicator at fixed moments, 96dp each. */
@Composable
fun InkStills() {
    androidx.compose.foundation.layout.Column(
        Modifier.fillMaxSize().background(Theme.Surface.background).padding(top = 80.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        for (row in listOf(listOf(0.0, 0.2, 0.4), listOf(0.6, 0.9, 1.2))) {
            androidx.compose.foundation.layout.Row { for (t in row) AgentWorkingIndicator(96.dp, t) }
        }
    }
}

/** The panes of a tab with more than one. */
@Composable
fun AgentTabView(tabID: String) {
    val app = LocalApp.current ?: return
    val nav = LocalNav.current
    val computer = LocalHerdrComputer.current
    val agents = app.agents(computer)
    val snapshot = agents?.snapshot ?: HerdrSnapshot.empty
    val tab = snapshot.tab(tabID)
    val panes = tab?.let { snapshot.panes(it) } ?: emptyList()
    AgentListPage(
        title = tab?.displayName ?: "Tab",
        onRefresh = { agents?.kick() },
        overlay = {
            if (tab == null && agents?.connected == true) ContentUnavailable("Tab closed", "rectangle.slash")
        },
    ) {
        if (panes.isNotEmpty()) {
            item("panes") {
                IosSection {
                    panes.forEachIndexed { i, pane ->
                        key(pane.id) {
                            val route = AgentRoute.pane(HerdrScope.scoped(pane.id, computer))
                            IosRow(Modifier.beforeTap { app.ready(route) }, onClick = { nav?.push(route) }, separator = i < panes.lastIndex) {
                                Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                                    Column(Modifier.weight(1f)) {
                                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                            T(pane.displayName, IosFont.body, Theme.Text.primary, maxLines = 1, modifier = Modifier.weight(1f, fill = false))
                                            if (pane.sleeping) SleepLeaf()
                                            pane.effectivePermissionMode?.let { PermissionMark(it) }
                                        }
                                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                            AgentGlyph(pane.agent, Theme.Text.secondary, 10.dp)
                                            me.yetone.alma.design.PathLine(pane.shortCwd ?: "", IosFont.caption, Theme.Text.secondary)
                                        }
                                    }
                                    if (pane.agent != null) StatusAccessory(agents?.shownStatus(pane) ?: pane.agentStatus)
                                }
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

/** Where a new tab will appear, while the Mac opens it. */
@Composable
private fun StartingRow() {
    val at = rememberAmbient(Ambient.Fade)
    Row(
        Modifier.fillMaxWidth().heightIn(min = 52.dp).padding(horizontal = HomeMargin, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Column(Modifier.weight(1f).graphicsLayer { alpha = 1f - 0.5f * FastOutSlowInEasing.transform(ambientSwing(at.longValue, 900)) }, verticalArrangement = Arrangement.spacedBy(2.dp)) {
            T("Starting…", IosFont.body.medium, Theme.Text.primary)
            T("Opening a tab on your computer", IosFont.caption, Theme.Text.secondary)
        }
        Spinner(SpinnerSize.small)
    }
}

/** Workspace folders currently open (falling back to pane cwd when a
 *  workspace reports no configured folder), most used first: where a new
 *  workspace most likely belongs. */
internal fun folders(snapshot: HerdrSnapshot): List<String> {
    val counts = HashMap<String, Int>()
    for (pane in snapshot.panes) {
        val dir = snapshot.workspace(pane.workspaceID)?.folder?.takeIf { it.isNotEmpty() } ?: pane.cwd
        if (!dir.isNullOrEmpty()) counts[dir] = (counts[dir] ?: 0) + 1
    }
    for (ws in snapshot.workspaces) {
        val f = ws.folder
        if (!f.isNullOrEmpty() && f !in counts) counts[f] = 1
    }
    return counts.entries.sortedWith(compareByDescending<Map.Entry<String, Int>> { it.value }.thenBy { it.key }).map { it.key }
}

internal val homePrefix = Regex("^/Users/[^/]+")

/** A new herdr workspace: a folder on the Mac (picked by walking its
 *  folders, or from the recent ones), a name, and whether Claude starts in
 *  it right away. */
@Composable
internal fun NewWorkspaceSheet(
    /** The computers it can open on; with more than one, the first row picks. */
    computers: List<AgentFleet.Member>,
    initial: String,
    /** The folders a computer's panes are in, most used first. */
    foldersOf: (HerdrSnapshot) -> List<String>,
    onDismiss: () -> Unit,
    /** The computer, the new workspace (to show it) and its pane (to open it). */
    done: (AgentFleet.Member, String?, String?) -> Unit,
) {
    val scope = rememberCoroutineScope()
    var computerID by remember { mutableStateOf(initial) }
    val computer = computers.firstOrNull { it.id == computerID } ?: computers.first()
    val agents = computer.model
    val folders = foldersOf(agents.snapshot)
    var name by remember { mutableStateOf("") }
    var folder by remember { mutableStateOf("") }
    var agent by remember { mutableStateOf<AgentKind?>(agents.startable.let { if (AgentKind.Claude in it) AgentKind.Claude else it.first() }) }
    // More folders the workspace spans: a quiet button until one is wanted
    // (desktop hdsNewWsDirs). ALMA_DEV_HERDR_NEWWS=dirs opens them for a headless run.
    var dirs by remember { mutableStateOf<List<String>>(emptyList()) }
    var dirTyped by remember { mutableStateOf("") }
    var dirsOpen by remember { mutableStateOf(me.yetone.alma.support.DevFlags.env("ALMA_DEV_HERDR_NEWWS") == "dirs") }
    // A folder or an agent picked on one computer means nothing on another.
    LaunchedEffect(computerID) {
        agents.refreshAgents()
        agent?.let { if (it !in agents.startable) agent = agents.startable.firstOrNull() }
    }
    // The chosen computer's own API, for walking its folders.
    val computerApi = remember(computerID) { if (computer.scope == null) null else me.yetone.alma.networking.AlmaApi(computer.model.backend) }
    var creating by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val app = LocalApp.current
    // Walking the computer's folders: ALMA_DEV_HERDR_NEWWS=browse opens it for a headless run.
    var browsing by remember { mutableStateOf(me.yetone.alma.support.DevFlags.env("ALMA_DEV_HERDR_NEWWS") == "browse") }

    /** The folder's last component, the name herdr would show anyway. */
    val defaultName = folder.trim().let { if (it.isEmpty()) "" else lastPathComponent(it) }

    fun create() {
        val label = name.trim()
        val cwd = folder.trim()
        creating = true
        error = null
        val on = computer
        val agents = on.model
        scope.launch {
            try {
                val before = agents.snapshot.workspaces.map { it.id }.toSet()
                val pane = agents.newWorkspace(label.ifEmpty { null }, cwd.ifEmpty { null }, agent, me.yetone.alma.threads.foldersWithTyped(dirs, dirTyped))
                val ws = pane?.let { agents.snapshot.pane(it)?.workspaceID } ?: agents.snapshot.workspaces.firstOrNull { it.id !in before }?.id
                Haptics.notify(Haptics.Notify.Success)
                onDismiss()
                done(on, ws, if (agent != null) pane else null)
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                error = me.yetone.alma.support.ErrorText.of(e, e.toString())
            } finally {
                creating = false
            }
        }
    }

    // `.presentationDetents([.medium, .large])`, `.interactiveDismissDisabled(creating)`
    IosSheet({ if (!creating) onDismiss() }, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true, background = Theme.Surface.grouped) {
        NavBar(
            title = { NavTitle("New Workspace") },
            leading = { NavTextButton("Cancel", enabled = !creating) { onDismiss() } },
            trailing = {
                if (creating) Box(Modifier.size(44.dp), contentAlignment = Alignment.Center) { Spinner() }
                else NavTextButton("Create", weight = androidx.compose.ui.text.font.FontWeight.SemiBold) { create() }
            },
        )
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(top = 8.dp).iosBottomSafeArea().imePadding()) {
            if (computers.size > 1) {
                IosSection {
                    var picker by remember { mutableStateOf(false) }
                    Box {
                        IosRow(onClick = { picker = true }, separator = false) {
                            T("Computer", IosFont.body, Theme.Text.primary, Modifier.weight(1f))
                            T(computer.title, IosFont.body, Sys.secondaryLabel, maxLines = 1)
                            Spacer(Modifier.width(6.dp))
                            Sym("chevron.up.chevron.down", IosFont.footnote, Sys.secondaryLabel)
                        }
                        IosMenu(
                            picker, { picker = false },
                            computers.map { m ->
                                MenuItem(m.title, checked = m.id == computerID) {
                                    if (m.id != computerID) {
                                        computerID = m.id
                                        folder = ""
                                        dirs = emptyList()
                                        dirTyped = ""
                                        error = null
                                    }
                                }
                            },
                            offset = DpOffset((-12).dp, 48.dp),
                            alignment = Alignment.TopEnd,
                        )
                    }
                }
            }
            IosSection {
                IosRow(onClick = { Haptics.selection(); browsing = true }) {
                    T("Folder", IosFont.body, Theme.Text.primary)
                    Spacer(Modifier.width(8.dp))
                    T(
                        if (folder.isEmpty()) "Home" else folder.replace(homePrefix, "~"),
                        IosFont.body.copy(fontFamily = androidx.compose.ui.text.font.FontFamily.Monospace), Sys.secondaryLabel,
                        Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.StartEllipsis,
                        align = androidx.compose.ui.text.style.TextAlign.End,
                    )
                    Spacer(Modifier.width(8.dp))
                    DisclosureChevron()
                }
                IosRow(separator = false) {
                    FormField(name, { name = it }, defaultName.ifEmpty { "Name" }, imeAction = ImeAction.Done)
                }
            }
            if (!dirsOpen && dirs.isEmpty()) {
                // Tucked under the folder's card, in the section gap.
                Row(
                    Modifier.offset(y = (-8).dp).padding(start = 32.dp, end = 32.dp, bottom = 10.dp)
                        .pressable { Haptics.selection(); dirsOpen = true },
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Sym("plus", IosFont.footnote, Sys.secondaryLabel)
                    T("More folders", IosFont.subheadline, Sys.secondaryLabel, maxLines = 1)
                }
            } else {
                IosSection(header = "More folders") {
                    me.yetone.alma.threads.FolderListEditor(dirs, { dirs = it }, dirTyped, { dirTyped = it }, enabled = !creating)
                }
            }
            if (folders.isNotEmpty()) {
                IosSection(header = "Recent Folders") {
                    val shown = folders.take(8)
                    shown.forEachIndexed { i, f ->
                        IosRow(
                            onClick = {
                                Haptics.selection()
                                folder = f
                            },
                            separator = i < shown.lastIndex,
                        ) {
                            Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                Sym("folder", IosFont.body, Theme.accent)
                                T(f.replace(homePrefix, "~"), IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.StartEllipsis)
                            }
                            AnimatedVisibility(
                                folder == f,
                                enter = scaleIn(Motion.snappy()) + fadeIn(Motion.snappy()),
                                exit = scaleOut(Motion.snappy()) + fadeOut(Motion.snappy()),
                            ) { Sym("checkmark", IosFont.body, Theme.accent) }
                        }
                    }
                }
            }
            IosSection {
                var picker by remember { mutableStateOf(false) }
                Box {
                    IosRow(onClick = { picker = true }, separator = false) {
                        T("Start", IosFont.body, Theme.Text.primary, Modifier.weight(1f))
                        T(agent?.title ?: "Nothing", IosFont.body, Sys.secondaryLabel)
                        Spacer(Modifier.width(6.dp))
                        Sym("chevron.up.chevron.down", IosFont.footnote, Sys.secondaryLabel)
                    }
                    IosMenu(
                        picker, { picker = false },
                        listOf(MenuItem("Nothing", checked = agent == null) { agent = null }) +
                            agents.startable.map { k -> MenuItem(k.title, checked = agent == k, icon = { AgentMenuMark(k) }) { agent = k } },
                        offset = DpOffset((-12).dp, 48.dp),
                        alignment = Alignment.TopEnd,
                    )
                }
            }
            error?.let { e ->
                IosSection {
                    IosRow(separator = false) { T(e, IosFont.body, Theme.Text.destructive) }
                }
            }
        }
    }
    if (browsing && app != null) {
        me.yetone.alma.threads.ComputerFolderSheet(app, folder.ifEmpty { null }, onDismiss = { browsing = false }, api = computerApi) { folder = it }
    }
}

/** A `Form` text field: the row's whole width, a grey prompt. */
@Composable
internal fun RowScope.FormField(
    value: String,
    onChange: (String) -> Unit,
    prompt: String,
    modifier: Modifier = Modifier,
    imeAction: ImeAction = ImeAction.Default,
    monospaced: Boolean = false,
) {
    val style = (if (monospaced) IosFont.body.monospaced else IosFont.body).copy(color = Theme.Text.primary)
    BasicTextField(
        value, onChange, modifier.weight(1f),
        textStyle = style,
        singleLine = true,
        cursorBrush = SolidColor(Theme.accent),
        keyboardOptions = KeyboardOptions(
            capitalization = if (monospaced) KeyboardCapitalization.None else KeyboardCapitalization.Sentences,
            autoCorrectEnabled = !monospaced,
            imeAction = imeAction,
        ),
        keyboardActions = KeyboardActions.Default,
        decorationBox = { inner ->
            Box {
                if (value.isEmpty()) T(prompt, style, Sys.tertiaryLabel, maxLines = 1)
                inner()
            }
        },
    )
}

// MARK: - The phone's `.grouped` list

/** Where a `.grouped` List's headers and rows start on a phone: the list's
 *  own margin. The space bar's chips and the Needs You cards start here too
 *  (5f61966f), in line with "Chats" and the rows. */
/** How far a swarm's worker sits in from its coordinator's row, as on iOS. */
private val WorkerIndent = AgentRowMetrics.lead

/** A row's role in a parent-child agent tree, matching desktop `hdsKidLink`
 *  and iOS `KidTreeRole`. */
internal enum class KidTreeRole {
    Parent,
    Middle,
    Last,
    ;

    companion object {
        fun child(index: Int, count: Int, hasFoldRow: Boolean): KidTreeRole =
            if (index == count - 1 && !hasFoldRow) Last else Middle
    }
}

/** Hairline connector drawn over a parent/child unit row (`│`, `├`, `└`),
 *  dropping from beneath the lead's agent mark to each child row. */
private fun Modifier.kidTreeLine(
    role: KidTreeRole,
    leadX: androidx.compose.ui.unit.Dp,
    ink: Color,
): Modifier = drawWithContent {
    drawContent()
    if (size.width <= 0f || size.height <= 0f) return@drawWithContent
    val rtl = layoutDirection == androidx.compose.ui.unit.LayoutDirection.Rtl
    val rawX = (leadX + AgentRowMetrics.mark / 2).toPx()
    val rawArmEnd = (leadX + WorkerIndent - 5.dp).toPx()
    val x = if (rtl) size.width - rawX else rawX
    val armEnd = if (rtl) size.width - rawArmEnd else rawArmEnd
    val dir = if (rtl) -1f else 1f
    val r = minOf(6.dp.toPx(), kotlin.math.abs(armEnd - x))
    val midY = size.height / 2f
    val path = androidx.compose.ui.graphics.Path().apply {
        when (role) {
            KidTreeRole.Parent -> {
                val topY = (midY + AgentRowMetrics.mark.toPx() / 2 + 2.dp.toPx()).coerceAtMost(size.height)
                moveTo(x, topY)
                lineTo(x, size.height)
            }
            KidTreeRole.Middle -> {
                moveTo(x, 0f)
                lineTo(x, size.height)
                moveTo(x, (midY - r).coerceAtLeast(0f))
                quadraticTo(x, midY, x + dir * r, midY)
                lineTo(armEnd, midY)
            }
            KidTreeRole.Last -> {
                moveTo(x, 0f)
                lineTo(x, (midY - r).coerceAtLeast(0f))
                quadraticTo(x, midY, x + dir * r, midY)
                lineTo(armEnd, midY)
            }
        }
    }
    drawPath(
        path = path,
        color = ink,
        style = androidx.compose.ui.graphics.drawscope.Stroke(
            width = 1.dp.toPx(),
            cap = androidx.compose.ui.graphics.StrokeCap.Butt,
            join = androidx.compose.ui.graphics.StrokeJoin.Round,
        ),
    )
}

// UIKit's layout margin: 16pt on a 402pt phone (measured on the iPhone 17
// Pro: "Needs You" and the chips at 16.5), 20 from 414 up (Plus/Max).
/** Between a section's last row and the next one's heading, which has its own room above. */
private val HomeSectionGap = 6.dp

/** A one-line row's insets: 44dp tall at the default text size. */
private val HomeRowPadding: PaddingValues
    @Composable get() = PaddingValues(horizontal = HomeMargin, vertical = 11.dp)

private val HomeMargin: androidx.compose.ui.unit.Dp
    @Composable get() = if (androidx.compose.ui.platform.LocalConfiguration.current.screenWidthDp >= 414) 20.dp else 16.dp
/** Above and below the header of chips and cards: chips centre 60pt
 *  under the title, 52pt from the cards' bottom to the next header
 *  (measured on the latest iOS). */
// Measured against iOS 26 shots: "Needs You" sits 7pt under the list's top
// inset and its cards end 25pt above the first section's header.
private val HomeHeaderTop = 7.dp
private val HomeHeaderBottom = 25.dp

/** Standalone header row matching [HomeSection], for virtualized LazyColumn sections. */
@Composable
private fun HomeSectionHeader(
    header: String,
    modifier: Modifier = Modifier,
    pinned: Boolean = false,
    menuItems: List<MenuItem> = emptyList(),
) {
    Column(modifier.fillMaxWidth()) {
        var menuShown by remember { mutableStateOf(false) }
        val anchor = rememberContextMenuAnchor()
        @Composable
        fun headRow(m: Modifier) = Row(
            m.padding(start = HomeMargin, end = HomeMargin, top = 14.dp, bottom = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            if (pinned) Sym("pin.fill", 10.dp, Theme.Text.secondary)
            T(header, IosFont.footnote.medium, Theme.Text.secondary, maxLines = 1)
        }
        if (menuItems.isEmpty()) {
            headRow(Modifier)
        } else {
            headRow(
                Modifier.contextMenuAnchor(anchor).pressable(
                    scale = 1f,
                    onLongClick = { Haptics.impact(Haptics.Impact.Light); menuShown = true },
                ) {},
            )
            IosContextMenu(menuShown, { menuShown = false }, menuItems, anchor) { headRow(Modifier) }
        }
    }
}

/** A `.grouped` Section with `.listSectionSeparator(.hidden)`: a footnote
 *  header and rows straight on the page, no card (deb79d54). */
@Composable
private fun HomeSection(
    header: String?,
    modifier: Modifier = Modifier,
    pinned: Boolean = false,
    menuItems: List<MenuItem> = emptyList(),
    content: @Composable ColumnScope.() -> Unit,
) {
    Column(modifier.fillMaxWidth()) {
        if (header != null) {
            var menuShown by remember { mutableStateOf(false) }
            val anchor = rememberContextMenuAnchor()
            @Composable
            fun headRow(m: Modifier) = Row(
                m.padding(start = HomeMargin, end = HomeMargin, top = 14.dp, bottom = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                if (pinned) Sym("pin.fill", 10.dp, Theme.Text.secondary)
                T(header, IosFont.footnote.medium, Theme.Text.secondary, maxLines = 1)
            }
            if (menuItems.isEmpty()) {
                headRow(Modifier)
            } else {
                headRow(
                    Modifier.contextMenuAnchor(anchor).pressable(
                        scale = 1f,
                        onLongClick = { Haptics.impact(Haptics.Impact.Light); menuShown = true },
                    ) {},
                )
                IosContextMenu(menuShown, { menuShown = false }, menuItems, anchor) { headRow(Modifier) }
            }
        }
        content()
        Spacer(Modifier.height(HomeSectionGap))
    }
}

/** The row a lead's finished children fold into (AgentKidFold): "N
 *  finished" and a chevron that turns as it opens. Quiet, under the rows. */
@Composable
private fun KidFoldRow(n: Int, open: Boolean, toggle: () -> Unit) {
    val turn by androidx.compose.animation.core.animateFloatAsState(
        if (open) 0f else -90f, tween(200, easing = Motion.enter), label = "kid-fold",
    )
    Box(Modifier.background(Theme.Surface.background)) {
        IosRow(
            onClick = { Haptics.selection(); toggle() },
            modifier = Modifier.semantics { stateDescription = if (open) "Expanded" else "Collapsed" },
            separator = false, contentPadding = HomeRowPadding,
        ) {
            Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(AgentRowMetrics.gap)) {
                Box(Modifier.width(AgentRowMetrics.mark), contentAlignment = Alignment.Center) {
                    Sym("chevron.down", IosFont.caption2.semibold, Theme.Text.secondary, Modifier.graphicsLayer { rotationZ = turn })
                }
                T(AgentKidFold.label(n), IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1)
            }
        }
    }
}

/** Compact fold button on a parent tab row that has nested child sessions:
 *  quiet chevron while expanded, pill with hidden count while folded. */
@Composable
private fun ParentFoldButton(control: ParentFoldControl) {
    val showCount = control.folded && control.hiddenCount > 0
    val turn by androidx.compose.animation.core.animateFloatAsState(
        if (control.folded) -90f else 0f, tween(200, easing = Motion.enter), label = "parent-fold",
    )
    val label = L10n.tr(if (control.folded) "Show sub-sessions" else "Hide sub-sessions")
    val tint = if (showCount) Theme.Text.primary.copy(alpha = 0.75f) else Theme.Text.secondary
    Row(
        modifier = Modifier
            .defaultMinSize(minWidth = 28.dp, minHeight = 28.dp)
            .clip(CircleShape)
            .background(if (showCount) Theme.Text.primary.copy(alpha = 0.08f) else Color.Transparent)
            .semantics {
                contentDescription = label
                stateDescription = if (control.folded) "Collapsed" else "Expanded"
            }
            .pressable { Haptics.selection(); control.toggle() }
            .padding(horizontal = if (showCount) 7.dp else 6.dp, vertical = 5.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(3.dp, Alignment.CenterHorizontally),
    ) {
        Sym("chevron.down", IosFont.caption2.semibold, tint, Modifier.graphicsLayer { rotationZ = turn })
        if (showCount) {
            T(
                control.hiddenCount.toString(),
                IosFont.caption2.medium.copy(fontFeatureSettings = "tnum"),
                tint,
                maxLines = 1,
            )
        }
    }
}

/** Stops or restarts notifications from a space's agents; nothing on a

 *  computer whose Alma can't (2bdb622a). */
private fun muteItem(agents: AgentFleet?, ws: HerdrWorkspace, scope: kotlinx.coroutines.CoroutineScope): MenuItem? {
    val on = agents?.spaceMuted(ws) ?: return null
    return MenuItem(if (on) "Unmute ${ws.label}" else "Mute ${ws.label}", if (on) "bell" else "bell.slash") {
        Haptics.selection()
        scope.launch {
            try { agents.setMuted(ws, !on) } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (_: Throwable) { Haptics.notify(Haptics.Notify.Error) }
        }
    }
}

/** Folders…: the folders a space spans besides its own, which its agents
 *  are handed (--add-dir); on a computer answering. */
private fun foldersItem(agents: AgentFleet?, ws: HerdrWorkspace, open: (HerdrWorkspace) -> Unit): MenuItem? {
    val m = agents?.member(ws.id)?.model ?: return null
    if (!m.connected || !m.herdrOnline) return null
    return MenuItem("Folders…", "folder") { open(ws) }
}

/** Pin or Unpin, on a computer whose Alma keeps the pins. */
private fun pinItem(agents: AgentFleet?, tab: HerdrTab): MenuItem? {
    if (agents == null || !agents.keepsPins(tab.id)) return null
    val on = agents.isPinned(tab)
    return MenuItem(if (on) "Unpin" else "Pin", if (on) "pin.slash" else "pin") {
        Haptics.selection()
        agents.setPinned(tab, !on)
    }
}

private fun pinWorkspaceItem(agents: AgentFleet?, ws: HerdrWorkspace): MenuItem? {
    if (agents == null || !agents.keepsWorkspacePins(ws.id)) return null
    val on = agents.isWorkspacePinned(ws)
    return MenuItem(if (on) "Unpin" else "Pin", if (on) "pin.slash" else "pin") {
        Haptics.selection()
        agents.setWorkspacePinned(ws, !on)
    }
}

/** The same for one tab, on a computer whose Alma mutes tabs (4777e36a). */
private fun muteItem(agents: AgentFleet?, tab: HerdrTab, scope: kotlinx.coroutines.CoroutineScope): MenuItem? {
    val on = agents?.tabMuted(tab) ?: return null
    return MenuItem(if (on) "Unmute Tab" else "Mute Tab", if (on) "bell" else "bell.slash") {
        Haptics.selection()
        scope.launch {
            try { agents.setMuted(tab, !on) } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (_: Throwable) { Haptics.notify(Haptics.Notify.Error) }
        }
    }
}

/** Rename a tab: type a name, or take one of the session titles in a tap
 *  (2827e4d2). `.presentationDetents([.medium])`. */
@Composable
private fun RenameTabSheet(
    tab: HerdrTab,
    titles: List<String>,
    label: String,
    setLabel: (String) -> Unit,
    onDismiss: () -> Unit,
    rename: (String) -> Unit,
) = RenameTabSheet("Rename Tab", tab.label, tab.displayName, titles, label, setLabel, onDismiss, rename)

/** The same for a workspace (no session titles), or anything with a
 *  `current` name and a `placeholder` shown while the field is empty. */
@Composable
private fun RenameTabSheet(
    heading: String,
    current: String,
    placeholder: String,
    titles: List<String>,
    label: String,
    setLabel: (String) -> Unit,
    onDismiss: () -> Unit,
    rename: (String) -> Unit,
) {
    val focus = remember { FocusRequester() }
    LaunchedEffect(Unit) { runCatching { focus.requestFocus() } }
    val trimmed = label.trim()
    fun save(name: String) {
        Haptics.selection()
        rename(name)
        onDismiss()
    }
    fun submit() {
        if (trimmed.isEmpty() || trimmed == current) return
        save(trimmed)
    }
    IosSheet(onDismiss, background = Theme.Surface.grouped, medium = true) {
        NavBar(
            title = { NavTitle(heading) },
            leading = { NavTextButton("Cancel") { onDismiss() } },
            trailing = {
                NavTextButton("Rename", enabled = trimmed.isNotEmpty() && trimmed != current, weight = androidx.compose.ui.text.font.FontWeight.SemiBold) { submit() }
            },
        )
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(top = 8.dp).iosBottomSafeArea().imePadding()) {
            IosSection {
                IosRow(separator = false) {
                    val style = IosFont.body.copy(color = Theme.Text.primary)
                    BasicTextField(
                        label, setLabel, Modifier.weight(1f).focusRequester(focus),
                        textStyle = style,
                        singleLine = true,
                        cursorBrush = SolidColor(Theme.accent),
                        keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences, imeAction = ImeAction.Done),
                        keyboardActions = KeyboardActions(onDone = { submit() }),
                        decorationBox = { inner ->
                            Box {
                                if (label.isEmpty()) T(placeholder, style, Sys.tertiaryLabel, maxLines = 1)
                                inner()
                            }
                        },
                    )
                }
            }
            if (titles.isNotEmpty()) {
                IosSection(header = "Session Title") {
                    val shown = titles.take(3)
                    shown.forEachIndexed { i, title ->
                        IosRow(onClick = { save(title) }, separator = i < shown.lastIndex, separatorInset = 52.dp) {
                            Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                                Sym("text.cursor", IosFont.body, Theme.accent)
                                T(title, IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2, overflow = TextOverflow.Ellipsis)
                            }
                        }
                    }
                }
            }
        }
    }
}

/** Status banner at the top of Herdr Smart Classification grouping. */
@Composable
private fun HerdrSmartBanner(
    state: me.yetone.alma.threads.SmartCategoriesState,
    openSettings: () -> Unit,
    retry: () -> Unit,
) {
    Row(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = HomeMargin, vertical = 8.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(Sys.fill)
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        when {
            state.running -> {
                Spinner(SpinnerSize.small, Theme.Text.secondary)
                T("Classifying…", IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f), maxLines = 1)
            }
            state.errorCode == "no_tool_model" -> {
                Sym("sparkles", 13.dp, Theme.Text.secondary)
                T(
                    "Configure a Tool Model in Settings to enable smart classification.",
                    IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f),
                )
                Box(
                    Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .background(Theme.Surface.background)
                        .pressable { Haptics.selection(); openSettings() }
                        .padding(horizontal = 10.dp, vertical = 6.dp),
                ) {
                    T("Open Settings", IosFont.footnote.medium, Theme.accent, maxLines = 1)
                }
            }
            else -> {
                Sym("exclamationmark.triangle", 13.dp, Theme.Status.waiting)
                T(
                    state.error.ifBlank { "Smart classification failed." },
                    IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f), maxLines = 2,
                )
                Box(
                    Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .background(Theme.Surface.background)
                        .pressable { Haptics.selection(); retry() }
                        .padding(horizontal = 10.dp, vertical = 6.dp),
                ) {
                    T("Retry", IosFont.footnote.medium, Theme.accent, maxLines = 1)
                }
            }
        }
    }
}

/** A smart-category section header that folds its rows away and supports long-press actions. */
@Composable
private fun SmartFoldHeader(
    title: String,
    symbol: String,
    count: Int,
    folded: Boolean,
    menuItems: List<MenuItem> = emptyList(),
    toggle: () -> Unit,
) {
    val turn by androidx.compose.animation.core.animateFloatAsState(if (folded) -90f else 0f, Motion.snappy(), label = "smart-fold")
    var menuShown by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()
    @Composable
    fun row(m: Modifier) = Row(
        m.fillMaxWidth().padding(start = HomeMargin, end = HomeMargin, top = 14.dp, bottom = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Sym(symbol, 11.dp, Theme.Text.secondary)
        T(title, IosFont.footnote.medium, Theme.Text.secondary, Modifier.weight(1f, fill = false), maxLines = 1)
        FoldedCount(count, folded, turn)
    }
    if (menuItems.isEmpty()) {
        row(
            Modifier.pressable(scale = 1f) { Haptics.selection(); toggle() }
                .semantics { stateDescription = if (folded) "Collapsed" else "Expanded" },
        )
    } else {
        Box(Modifier.contextMenuAnchor(anchor)) {
            row(
                Modifier.pressable(
                    scale = 1f,
                    onLongClick = { Haptics.impact(Haptics.Impact.Light); menuShown = true },
                ) { Haptics.selection(); toggle() }
                    .semantics { stateDescription = if (folded) "Collapsed" else "Expanded" },
            )
            IosContextMenu(menuShown, { menuShown = false }, menuItems, anchor) { row(Modifier) }
        }
    }
}

/** After a folded section's name: how many it holds, and the chevron that
 *  says it opens. An open one's rows say that themselves. */
@Composable
private fun RowScope.FoldedCount(count: Int, folded: Boolean, turn: Float) {
    AnimatedVisibility(
        folded,
        enter = fadeIn(Motion.snappy()) + scaleIn(Motion.snappy(), initialScale = 0.9f),
        exit = fadeOut(Motion.snappy()),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            T("$count", IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary)
            Sym("chevron.down", IosFont.caption2.semibold, Theme.Text.secondary, Modifier.graphicsLayer { rotationZ = turn })
        }
    }
}

/** A section header that folds its rows away, with how many it holds
 *  while folded. */
@Composable
internal fun FoldHeader(title: String, count: Int, folded: Boolean, toggle: () -> Unit) {
    val turn by androidx.compose.animation.core.animateFloatAsState(if (folded) -90f else 0f, Motion.snappy(), label = "fold")
    Row(
        Modifier.fillMaxWidth()
            .pressable(scale = 1f) { Haptics.selection(); toggle() }
            .semantics { stateDescription = if (folded) "Collapsed" else "Expanded" }
            .padding(start = HomeMargin, end = HomeMargin, top = 14.dp, bottom = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        T(title, IosFont.footnote.medium, Theme.Text.secondary, maxLines = 1)
        FoldedCount(count, folded, turn)
    }
}

/** The attention layout's sorting: the tabs not under Needs You, split
 *  into the agents at work and the rest, each in the workspaces' order. The
 *  tab open stays in the section it was opened from.
 *
 *  A swarm's workers run in tabs of their own; `under` maps each one's tab
 *  to its coordinator's, whose row they are listed under. The row goes
 *  where the most urgent of them would. */
object AgentAttention {
    /** The tab whose row a tab is listed under. */
    fun home(tab: String, under: Map<String, String>): String = under[tab] ?: tab

    /** The tab's agent panes other than its lead pane, in herdr's order. */
    fun furtherPanes(tab: HerdrTab, snapshot: HerdrSnapshot): List<HerdrPane> {
        val leadID = snapshot.leadPane(tab)?.id
        return snapshot.panes(tab).filter { it.agent != null && it.id != leadID }
    }

    /** The swarm workers and nested child tabs listed under a tab's row, in herdr's order. */
    fun workers(tab: HerdrTab, snapshot: HerdrSnapshot, under: Map<String, String>): List<HerdrTab> =
        if (tab.id !in under.values) emptyList() else snapshot.tabs.filter { under[it.id] == tab.id }

    /** The tabs put away as Done: the chats marked, with those listed under
     *  one, which go along. A chat under another goes where that one is,
     *  whatever its own mark. */
    fun away(done: Map<String, java.time.Instant>, under: Map<String, String>): Set<String> {
        if (done.isEmpty()) return emptySet()
        val leads = done.keys.filter { under[it] == null }.toSet()
        return leads + under.filterValues { it in leads }.keys
    }

    /** The chats Unread Only leaves out: those neither unread nor over
     *  something unread. A chat under another goes with its lead. */
    fun read(tabs: List<String>, unread: List<String>, under: Map<String, String>): Set<String> {
        val keep = unread.mapTo(HashSet()) { home(it, under) }
        return tabs.filterTo(HashSet()) { home(it, under) !in keep }
    }

    /** The chats marked Done, the last one marked first. */
    fun newestFirst(done: Map<String, java.time.Instant>): List<String> =
        done.entries.sortedWith(compareByDescending<Map.Entry<String, java.time.Instant>> { it.value }.thenBy { it.key }).map { it.key }

    /** Whether a chat can be marked Done: it has a row of its own, and no
     *  agent in it or listed under it works or asks. One out of quota has
     *  stopped. */
    fun canSettle(tab: String, snapshot: HerdrSnapshot, under: Map<String, String>, activeLeadPanes: Set<String> = emptySet()): Boolean {
        if (under[tab] != null) return false
        return snapshot.panes.none {
            home(it.tabID, under) == tab &&
                (atWork(it, activeLeadPanes) || (it.agent != null && it.agentStatus == AgentStatus.Blocked && it.usageLimit == null))
        }
    }

    fun split(
        snapshot: HerdrSnapshot,
        workspaces: List<HerdrWorkspace>,
        sort: AgentSort,
        urgent: List<HerdrPane>,
        /** The tab open, and whether it was opened from Working. */
        pin: Pair<String, Boolean>?,
        /** The chats pinned to the top, which are in Pinned instead. */
        pinned: Set<String> = emptySet(),
        under: Map<String, String> = emptyMap(),
        activeLeadPanes: Set<String> = emptySet(),
    ): Pair<List<HerdrTab>, List<HerdrTab>> {
        val listed = urgent.map { home(it.tabID, under) }.toSet() + pinned + under.keys
        val busyHomes = busyHomes(snapshot, under, activeLeadPanes)
        val working = mutableListOf<HerdrTab>()
        val settled = mutableListOf<HerdrTab>()
        for (ws in workspaces) {
            for (tab in snapshot.tabs(ws, sort)) {
                if (tab.id in listed) continue
                val busy = pin?.takeIf { it.first == tab.id }?.second ?: (tab.id in busyHomes)
                if (busy) working.add(tab) else settled.add(tab)
            }
        }
        return working to settled
    }

    /** One row per tab waiting on you, in the order its panes asked; the
     *  row opens the pane that asked first. */
    fun needsYou(snapshot: HerdrSnapshot, urgent: List<HerdrPane>, under: Map<String, String> = emptyMap()): List<Pair<HerdrTab, HerdrPane>> {
        val seen = HashSet<String>()
        return urgent.mapNotNull { pane ->
            val id = home(pane.tabID, under)
            if (!seen.add(id)) return@mapNotNull null
            snapshot.tab(id)?.let { it to pane }
        }
    }

    /** An agent at work, read from the panes as the desktop does: a plain
     *  shell's busy prompt is not one, and the tab's own status is the
     *  Mac's roll-up, which an older herdr leaves out. */
    fun isWorking(
        tab: HerdrTab,
        snapshot: HerdrSnapshot,
        under: Map<String, String> = emptyMap(),
        activeLeadPanes: Set<String> = emptySet(),
    ): Boolean = snapshot.panes.any { atWork(it, activeLeadPanes) && home(it.tabID, under) == tab.id }

    private fun atWork(pane: HerdrPane, activeLeadPanes: Set<String>): Boolean =
        pane.agent != null && !pane.sleeping &&
            (pane.agentStatus == AgentStatus.Working || (pane.agentStatus != AgentStatus.Blocked && pane.id in activeLeadPanes))

    /** The tabs isWorking says yes to, from one pass over the panes: asking
     *  it for every tab of a list walks all the panes each time, and with 485
     *  terminals that took a tenth of the frame (postmortem 685). */
    private fun busyHomes(snapshot: HerdrSnapshot, under: Map<String, String>, activeLeadPanes: Set<String>): Set<String> {
        val homes = HashSet<String>()
        for (pane in snapshot.panes) if (atWork(pane, activeLeadPanes)) homes.add(home(pane.tabID, under))
        return homes
    }

    /** The section the tab a route opens is in now; none for one waiting on you. */
    fun pinned(
        route: String,
        snapshot: HerdrSnapshot,
        urgent: List<HerdrPane>,
        under: Map<String, String> = emptyMap(),
        activeLeadPanes: Set<String> = emptySet(),
    ): Pair<String, Boolean>? {
        val id = when {
            route.startsWith(AgentRoute.PANE_PREFIX) -> snapshot.pane(route.removePrefix(AgentRoute.PANE_PREFIX))?.tabID
            route.startsWith(AgentRoute.TAB_PREFIX) -> route.removePrefix(AgentRoute.TAB_PREFIX)
            else -> null
        }?.let { home(it, under) } ?: return null
        val tab = snapshot.tab(id) ?: return null
        if (urgent.any { home(it.tabID, under) == id }) return null
        return id to isWorking(tab, snapshot, under, activeLeadPanes)
    }
}

/** One computer's note about moving its old herdr chats into Herdr Core:
 *  where it stands, the chats that stayed, and the button that starts it. */
@Composable
private fun MigrateNote(
    m: HerdrMigration,
    computer: String?,
    snapshot: HerdrSnapshot,
    modifier: Modifier = Modifier,
    start: (HerdrMigration.Go) -> Unit,
    close: () -> Unit,
    open: (String) -> Unit,
) {
    val shape = RoundedCornerShape(10.dp)
    Column(
        modifier.fillMaxWidth().padding(horizontal = HomeMargin).padding(top = 4.dp, bottom = 14.dp)
            .clip(shape).background(Theme.Surface.card).border(0.5.dp, Theme.Surface.separator, shape)
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            if (m.busy) Spinner(size = 14.dp)
            Column(Modifier.weight(1f)) {
                computer?.let { T(it, IosFont.footnote, Theme.Text.secondary, maxLines = 1) }
                T(m.title, IosFont.subheadline.medium, Theme.Text.primary)
            }
            if (!m.busy) {
                Box(Modifier.size(28.dp).clip(CircleShape).pressable { close() }, contentAlignment = Alignment.Center) {
                    Sym("xmark", 11.dp, Theme.Text.secondary, contentDescription = me.yetone.alma.support.L10n.tr("Close"))
                }
            }
        }
        m.detail?.let { T(it, IosFont.footnote, Theme.Text.secondary, maxLines = 3) }
        if (m.showsLeft) {
            m.left.take(4).forEach { sk ->
                val pane = snapshot.pane(sk.paneID)
                val ws = pane?.let { snapshot.workspace(it.workspaceID) }?.label?.takeIf { it.isNotEmpty() }
                val text = listOfNotNull(ws, sk.title, me.yetone.alma.support.L10n.tr(HerdrMigration.why(sk.reason))).joinToString(" · ")
                T(
                    text, IosFont.footnote, Theme.Text.secondary, maxLines = 1,
                    modifier = if (pane != null) Modifier.fillMaxWidth().pressable { open(sk.paneID) } else Modifier.fillMaxWidth(),
                )
            }
            if (m.left.size > 4) T("+${m.left.size - 4}", IosFont.footnote, Theme.Text.secondary)
        }
        m.button?.let { go -> BorderedButton(go.label, Modifier.padding(top = 6.dp)) { start(go) } }
    }
}

/** herdr isn't running on the computer: install Herdr Core there, or start
 *  it, from here. The computer reports how it goes. */
@Composable
private fun CoreSetupRow(agents: AgentsModel, setup: HerdrSetup) {
    Column(
        Modifier.fillMaxWidth().padding(horizontal = HomeMargin, vertical = 12.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (setup.busy) {
            Spinner()
            T(if (setup.phase == HerdrSetup.Phase.Installing) "Installing Herdr Core…" else "Starting herdr…", IosFont.subheadline.medium, Theme.Text.primary)
        } else {
            val missing = setup.phase == HerdrSetup.Phase.Missing
            T(if (missing) "Herdr Core isn't installed" else "herdr isn't running", IosFont.subheadline.semibold, Theme.Text.primary)
            setup.error?.let {
                androidx.compose.foundation.text.selection.SelectionContainer {
                    T(it, IosFont.footnote, Theme.Text.secondary, align = androidx.compose.ui.text.style.TextAlign.Center)
                }
            }
            BorderedButton(if (missing) "Install Herdr Core" else "Start herdr") {
                if (missing) agents.installCore() else agents.startCore()
            }
        }
    }
}


/** A computer's name over its workspaces, when the list is by workspace
 *  and holds several computers. */
@Composable
private fun ComputerHeader(title: String, offline: Boolean = false) {
    Row(
        Modifier.fillMaxWidth().padding(start = HomeMargin, end = HomeMargin, top = 6.dp, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Sym("desktopcomputer", IosFont.subheadline.semibold, Theme.Text.primary)
        T(title, IosFont.subheadline.semibold, Theme.Text.primary, maxLines = 1)
        if (offline) T("Offline", IosFont.subheadline, Theme.Text.secondary, maxLines = 1)
    }
}

/** Drains the colour from an offline computer's row, as iOS's `.grayscale(1)`.
 *  Lazy: a Paint made in the file's initializer breaks every JVM unit test of
 *  this file's functions (android.graphics isn't there). */
private val offlinePaint by lazy {
    androidx.compose.ui.graphics.Paint().apply {
        colorFilter = androidx.compose.ui.graphics.ColorFilter.colorMatrix(androidx.compose.ui.graphics.ColorMatrix().apply { setToSaturation(0f) })
    }
}

private fun Modifier.offlineGrey(): Modifier = drawWithContent {
    drawIntoCanvas { c ->
        c.saveLayer(androidx.compose.ui.geometry.Rect(androidx.compose.ui.geometry.Offset.Zero, size), offlinePaint)
        drawContent()
        c.restore()
    }
}

/** Quiet connecting overlay that escalates past 10s with elapsed seconds and a
 *  Retry capsule instead of spinning indefinitely on a stalled link. */
@Composable
private fun AgentsConnectingOverlay(onRetry: () -> Unit) {
    var resetToken by remember { mutableIntStateOf(0) }
    var elapsed by remember { mutableIntStateOf(0) }
    LaunchedEffect(resetToken) {
        elapsed = 0
        val startMs = android.os.SystemClock.elapsedRealtime()
        while (true) {
            kotlinx.coroutines.delay(1_000)
            elapsed = ((android.os.SystemClock.elapsedRealtime() - startMs) / 1_000L).toInt().coerceAtLeast(0)
        }
    }
    Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Spinner()
        if (elapsed >= 10) {
            T(
                L10n.tr("Connecting · ${elapsed}s"),
                IosFont.caption.copy(fontFeatureSettings = "tnum"),
                Theme.Text.secondary,
            )
            Box(
                Modifier
                    .clip(androidx.compose.foundation.shape.CircleShape)
                    .background(Theme.Text.primary.copy(alpha = 0.06f))
                    .border(0.5.dp, Theme.Text.primary.copy(alpha = 0.14f), androidx.compose.foundation.shape.CircleShape)
                    .pressable {
                        Haptics.selection()
                        resetToken += 1
                        onRetry()
                    }
                    .padding(horizontal = 12.dp, vertical = 5.dp),
            ) {
                T(L10n.tr("Retry"), IosFont.caption.semibold, Theme.Text.primary)
            }
        }
    }
}

/** A move of every chat of a computer, waiting for a yes. It keeps its
 *  words: while the dialog leaves, the counts already change. */
private class MoveAllAsk(val member: AgentFleet.Member, val way: HerdrMigration.Way, named: Boolean) {
    val title: String
    val why: String

    init {
        val (question, reason) = (member.model.migration ?: HerdrMigration()).question(way)
        val asks = me.yetone.alma.support.L10n.tr(question)
        // The list holds several computers: say which.
        title = if (named) "${member.title}\n$asks" else asks
        why = reason
    }
}
