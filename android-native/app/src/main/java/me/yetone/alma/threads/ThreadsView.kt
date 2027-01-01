// Root screen: the thread list. Search, swipe actions, a new-chat button
// and a quiet connection line under the title. Port of Threads/ThreadsView.swift.

package me.yetone.alma.threads

import me.yetone.alma.design.lift
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.ui.graphics.graphicsLayer
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.expandVertically
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.material3.pulltorefresh.rememberPullToRefreshState
import androidx.compose.runtime.*
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.runtime.saveable.Saver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.personal.openBotDM
import me.yetone.alma.personal.personalOverview
import me.yetone.alma.support.DevFlags
import me.yetone.alma.agents.AgentRoute
import me.yetone.alma.app.AppModel
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.DisposableEffect
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.foundation.layout.offset
import me.yetone.alma.app.RouteBadge
import me.yetone.alma.artifacts.ScreenLiveModel
import me.yetone.alma.artifacts.ScreenLiveView
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.semantics
import me.yetone.alma.app.recentChats
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.ChatView
import me.yetone.alma.chat.ComposerReferences
import me.yetone.alma.design.*
import me.yetone.alma.settings.Feature
import me.yetone.alma.settings.shows
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.Haptics

/** `key` is what Defaults keeps ("threads.layout"), the same words as iOS. */
enum class ThreadsLayout(val label: String, val key: String) {
    Recents("Recents", "recents"), Projects("Projects", "projects"), Gtd("GTD", "gtd"), Smart("Smart", "smart");
    companion object { fun of(key: String?) = entries.firstOrNull { it.key == key } ?: Recents }
}

private val gutter = Theme.Spacing.gutter
/** Kept across launches: the split view's list as the reader left it. */
private const val SIDEBAR_PUT_AWAY = "threads.sidebarPutAway"

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ThreadsView(app: AppModel) {
    val pairingId = app.pairing?.id
    val safeMode = me.yetone.alma.support.LaunchGuard.safeMode
    val hasLiveThread: (String) -> Boolean = { id -> app.openThreadModel(id) != null }
    val fallback = remember(pairingId) {
        if (app.consumeNavRestore() && !safeMode && !DevFlags.isDevLaunch &&
            app.requestedThreadId == null && app.pendingIntent == null && app.composerIntent == null
        ) {
            app.stageSubagentRestore(NavRestore.loadSubagent(pairingId))
            NavRestore.load(pairingId)?.also {
                me.yetone.alma.settings.LaunchPage.launched = true
            }
        } else {
            null
        }
    }
    val path = rememberNavPath(
        initial = { NavRestore.sanitizeIds(fallback?.ids.orEmpty(), safeMode, hasLiveThread) },
        restore = { NavRestore.sanitizeIds(it, safeMode, hasLiveThread) },
    )
    // Two columns in a window of regular width (a tablet, an open foldable):
    // the list beside the open page, as on an iPad.
    val wide = me.yetone.alma.design.isRegularWidth()
    // Home is the personal conversation (search opens this list); off, or
    // in two columns, the list is home as before.
    val personalOn = Defaults.string("home.personal") != "false"
    // Safe mode (LaunchGuard) opens on the list: Alma's conversation may be
    // what crashed.
    // herdr is set up on the computer and not turned off in Use: the
    // phone's own (Settings → Use), else the computer's.
    // Alma, herdr or both, as last seen on this computer until this
    // launch's settings and herdr's answer are in: the app opens on the page
    // it will stay on, not Alma's with every tab and then a jump (Discord:
    // royce). Never seen: Alma's, as before herdr answers.
    val use = me.yetone.alma.settings.PhoneUse
    val shownKey = use.shownKey(pairingId)
    var shownKept by remember(shownKey) { mutableStateOf(Defaults.string(shownKey)) }
    val shownLive = if (use.choice == use.COMPUTER && !app.settingsKnown) null else use.shown(app.settings, app.agents?.available)
    LaunchedEffect(shownKey, shownLive) {
        if (shownLive != null && shownLive != shownKept) { shownKept = shownLive; Defaults.set(shownKey, shownLive) }
    }
    val shown = shownLive ?: shownKept ?: use.ALMA
    val herdrShown = shown != use.ALMA
    // Use herdr only (the phone's, or the computer's, desktop hds_off.go;
    // Discord: royce): the phone opens on herdr and has no Alma side. Only
    // while herdr is there to show, so the app never opens on nothing.
    val herdrOnly = shown == use.HERDR
    val personalHome = !wide && personalOn && !safeMode && !herdrOnly
    // Two columns (a tablet, a foldable open like a book): the list stays
    // home and the personal conversation is its first row, so it is never
    // out of reach.
    val personalEntryShown = wide && personalOn
    // The id is stored when the personal page first opens. Beside the list
    // nothing opens it at launch, so ask the computer which conversation is
    // Alma's (a read) rather than listing it as a plain chat until tapped.
    var fetchedPersonal by remember(app.pairing?.id) { mutableStateOf<String?>(null) }
    val personalId = if (personalOn) me.yetone.alma.personal.PersonalThread.devThread
        ?: me.yetone.alma.personal.PersonalThread.stored(app.pairing?.id) ?: fetchedPersonal else null
    LaunchedEffect(personalEntryShown, app.pairing?.id, app.api) {
        if (!personalEntryShown || personalId != null) return@LaunchedEffect
        val api = app.api ?: return@LaunchedEffect
        val id = runCatching { api.personalOverview()?.threadId }.getOrNull() ?: return@LaunchedEffect
        me.yetone.alma.personal.PersonalThread.store(id, app.pairing?.id)
        fetchedPersonal = id
    }
    var query by remember { mutableStateOf("") }
    var searchFocused by remember { mutableStateOf(false) }
    // The split view's list can be put away, for a foldable held upright or
    // a small tablet in portrait where a 300dp column is half the screen.
    // Kept across launches: it is how the reader likes this window.
    var listPutAway by remember { mutableStateOf(Defaults.bool(SIDEBAR_PUT_AWAY)) }
    fun putAwayList(away: Boolean) {
        Haptics.selection()
        listPutAway = away
        Defaults.set(SIDEBAR_PUT_AWAY, away)
    }
    var reordering by remember { mutableStateOf(false) }
    var orderingBots by remember { mutableStateOf(false) }
    var creatingProject by remember { mutableStateOf(false) }
    /** The project whose More Folders sheet is open. */
    var foldersOf by remember { mutableStateOf<String?>(null) }
    // The computer's screen, in a sheet (3777afab: Control Computer beside Settings).
    var desktop by remember { mutableStateOf<ScreenLiveModel?>(null) }
    // Kept-alive phone dual-pane host (Alma chats | herdr agents): switching
    // slides smoothly in graphicsLayer without pushing/popping or tearing down
    // either list.
    var phoneSide by rememberSaveable(
        stateSaver = Saver(
            save = { it.name },
            restore = { name ->
                if (!safeMode && name == SidebarSide.Herdr.name) SidebarSide.Herdr else SidebarSide.Alma
            },
        ),
    ) { mutableStateOf(if (safeMode) SidebarSide.Alma else (fallback?.side ?: if (herdrOnly) SidebarSide.Herdr else SidebarSide.Alma)) }
    var herdrWarmed by remember { mutableStateOf(phoneSide == SidebarSide.Herdr) }
    var draggingSide by remember { mutableStateOf(false) }
    val sideSlide = remember { Animatable(if (phoneSide == SidebarSide.Herdr) 1f else 0f) }
    LaunchedEffect(pairingId, path.ids, phoneSide) {
        if (DevFlags.isDevLaunch) return@LaunchedEffect
        val ids = NavRestore.persistableIds(path.ids) { id -> app.openThreadModel(id)?.threadId }
        NavRestore.save(pairingId, ids, phoneSide)
        val savedSub = NavRestore.loadSubagent(pairingId)
        val personalId = me.yetone.alma.personal.PersonalThread.stored(pairingId)
        if (savedSub != null && !NavRestore.subagentMatchesRoute(savedSub.route, ids, personalId)) {
            NavRestore.clearSubagent(pairingId)
        }
    }
    // Another computer picked while the chat list was open: its list, not
    // its home (this view is new for each computer). Discord: Been.
    LaunchedEffect(Unit) {
        if (app.landOnChatList) {
            app.landOnChatList = false
            if (personalHome && path.ids.isEmpty()) path.set(listOf(me.yetone.alma.personal.PersonalRoute.THREADS))
        }
    }
    LaunchedEffect(path.ids) { app.chatListOpen = path.ids.firstOrNull() == me.yetone.alma.personal.PersonalRoute.THREADS }
    // A phone's chat list is a page over Alma's conversation; unfolded to two
    // columns the list is the left column, so that page goes, or the right
    // side drew a second list beside it (Discord: ɴᴇᴋᴏ, Galaxy Z Fold 7).
    if (wide && path.ids.firstOrNull() == me.yetone.alma.personal.PersonalRoute.THREADS) {
        SideEffect { if (path.ids.firstOrNull() == me.yetone.alma.personal.PersonalRoute.THREADS) path.set(path.ids.drop(1)) }
    }
    LaunchedEffect(Unit) {
        when (DevFlags.env("ALMA_DEV_SCREEN")) {
            "settings", "features", "addmac", "appicon", "voiceinput", "termfont", "scheme", "connlog" -> app.settingsOpen = true
            "projectorder" -> reordering = true
            "botorder" -> orderingBots = true
            "newproject" -> creatingProject = true
            // ALMA_DEV_PROJECT_FOLDERS=<project id>: its More Folders sheet, for a headless run.
            "projectfolders" -> foldersOf = DevFlags.env("ALMA_DEV_PROJECT_FOLDERS") ?: "*"
            "agents" -> path.push(AgentRoute.HOME)
        }
        // ALMA_DEV_AGENTS: start on the herdr list (iOS's name for it).
        if (path.isEmpty && DevFlags.env("ALMA_DEV_AGENTS") != null) path.push(AgentRoute.HOME)
        DevFlags.env("ALMA_DEV_PANE")?.takeIf { it.isNotEmpty() }?.let { path.push(AgentRoute.HOME); path.push(AgentRoute.pane(it)) }
        // `direct` / `relay` pin the road glyph (RouteTitle.kt), not a page.
        DevFlags.env("ALMA_DEV_ROUTE")?.takeIf { it.isNotEmpty() && it != "direct" && it != "relay" }?.let { path.push(AgentRoute.HOME); path.push(it) }
    }
    var rename by remember { mutableStateOf(RenameDraft()) }
    var renamingSmartCat by remember { mutableStateOf<SmartCategory?>(null) }
    var smartCatName by remember { mutableStateOf("") }
    var picking by remember { mutableStateOf<Set<String>?>(null) }
    var layout by remember {
        // Dev: ALMA_DEV_LAYOUT=projects|recents|gtd|smart opens on that tab without touching the saved choice.
        val dev = DevFlags.env("ALMA_DEV_LAYOUT")
        mutableStateOf(ThreadsLayout.of(dev ?: Defaults.string("threads.layout")))
    }
    LaunchedEffect(layout, pairingId, app.status.isOnline) {
        if (layout == ThreadsLayout.Smart) {
            if (app.status.isOnline) app.loadSmartCategories(autoClassify = true)
        } else {
            app.resetSmartAutoTrigger()
        }
    }
    var collapsed by remember { mutableStateOf(Defaults.stringList("threads.collapsedProjects")?.toSet() ?: emptySet()) }
    // Each project's chat filters (ProjectChatFilter), kept per phone.
    var projectFilters by remember { mutableStateOf(ProjectChatFilter.decode(Defaults.string(ProjectChatFilter.KEY))) }
    // The projects the Projects layout keeps to, as the desktop sidebar's
    // footer filter (Discord: EC); empty shows them all.
    /** Where Projects was scrolled to (first item, its offset), and the
     *  layout the list was last placed for (Discord: Been). */
    val places = remember { ListPlaces() }
    var projectScope by remember { mutableStateOf(Defaults.string("threads.projectScope").orEmpty().split(',').filter { it.isNotEmpty() }.toSet()) }
    var scopeMenu by remember { mutableStateOf(false) }
    // The Mac sidebar's workspace the Projects layout keeps to ("" for
    // all): the strip under the layout switch (Discord: EC).
    var spaceId by remember { mutableStateOf(Defaults.string("threads.space").orEmpty()) }
    val spacesNow = app.settings.spaces
    val currentSpace = spacesNow.firstOrNull { it.id == spaceId }
    val pickSpace = { id: String ->
        Haptics.selection()
        spaceId = id; Defaults.set("threads.space", id)
        // A workspace replaces any one-off pick from the menu, as on the desktop.
        projectScope = emptySet(); Defaults.set("threads.projectScope", "")
    }
    // Cards unfolded past the recent five, for this look at the list only.
    var revealed by remember { mutableStateOf(emptySet<String>()) }
    var refreshing by remember { mutableStateOf(false) }
    var refreshRound by remember { mutableStateOf(0) }
    var newMenu by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val context = LocalContext.current

    /** The stack for a chat opened while the chat list is showing. On a
     *  phone whose home is Alma's conversation the list is a page over it:
     *  the chat goes over the list, so Back returns to Recents, Projects or
     *  GTD, not to home (Discord: deentu). As iOS's `overList`. */
    fun overList(id: String): List<String> {
        val list = me.yetone.alma.personal.PersonalRoute.THREADS
        return if (personalHome && path.ids.firstOrNull() == list) listOf(list, id) else listOf(id)
    }

    fun openRequestedThread() {
        val id = app.requestedThreadId ?: return
        app.requestedThreadId = null
        val push = app.requestedPush
        app.requestedPush = false
        app.settingsOpen = false
        // Already open (the reply's notification, tapped after waiting on
        // the chat with the phone locked): stay where it is, the way back
        // with it. Made the one page over home, Back skipped the list.
        val open = path.ids.indexOf(id)
        if (open >= 0) {
            val kept = path.ids.take(open + 1)
            if (path.ids != kept) path.set(kept)
            return
        }
        // Opened from a page (a card in Alma's conversation): over that
        // page, so Back returns to it.
        if (push) {
            if (path.ids.lastOrNull() != id) path.push(id)
            return
        }
        // The personal conversation is home itself, not a page over it.
        if (personalHome && id == personalId) {
            if (!path.isEmpty) path.set(emptyList())
            return
        }
        // Beside the list it is the pinned Alma row's page.
        if (personalEntryShown && id == personalId) {
            val home = listOf(me.yetone.alma.personal.PersonalRoute.HOME)
            if (path.ids != home) path.set(home)
            return
        }
        // herdr's list itself (All Computers, from the device menu): as
        // the switch over the list opens it.
        if (id == AgentRoute.HOME) {
            if (!wide) {
                herdrWarmed = true
                phoneSide = SidebarSide.Herdr
                val base = if (personalHome) listOf(me.yetone.alma.personal.PersonalRoute.THREADS) else emptyList()
                if (path.ids != base) path.set(base)
            } else {
                val target = agentsPath(path.ids, overList = personalHome)
                if (path.ids != target) path.set(target)
            }
            return
        }
        val overAgents = id.startsWith(AgentRoute.PANE_PREFIX) || id == AgentRoute.SPACES || id == AgentRoute.ALL_AGENTS ||
            id == AgentRoute.BOARDS || id == AgentRoute.LEGION || id.startsWith(AgentRoute.BOARD_PREFIX)
        val target = if (overAgents) listOf(AgentRoute.HOME, id) else overList(id)
        if (path.ids != target) path.set(target)
    }
    LaunchedEffect(app.requestedThreadId) { openRequestedThread() }
    // A reply's compose link (support/ComposeLink.kt): its chat opens over
    // the page it was tapped on, so Back returns there, with the words in
    // its composer after any draft of its own, to read and send. As iOS.
    LaunchedEffect(app.composeLink) {
        val c = app.composeLink ?: return@LaunchedEffect
        app.composeLink = null
        app.settingsOpen = false
        val last = path.ids.lastOrNull()
        val here = when {
            last != null && app.openThreadModel(last) != null -> last
            path.isEmpty && personalHome || last == me.yetone.alma.personal.PersonalRoute.HOME -> personalId
            else -> null
        }
        val id = when (val t = c.target) {
            me.yetone.alma.support.ComposeLink.Target.New -> app.newDraftThread()
            is me.yetone.alma.support.ComposeLink.Target.Thread -> t.id
            me.yetone.alma.support.ComposeLink.Target.Here -> here ?: app.newDraftThread()
        }
        if (c.text.isNotEmpty()) app.shareDraft = me.yetone.alma.chat.ShareDraft(id, c.text)
        // The chat on screen takes the words where it is.
        if (id == here) return@LaunchedEffect
        app.requestedPush = true
        app.requestedThreadId = id
    }
    // A launcher shortcut or Home Screen widget lands on its page, whatever
    // was open, the way a tapped notification does. New Chat focuses the
    // draft composer; Alma / Voice open Alma's conversation (and focus or listen).
    LaunchedEffect(app.pendingIntent) {
        val p = app.pendingIntent ?: return@LaunchedEffect
        app.pendingIntent = null
        if (p.expired) return@LaunchedEffect
        app.settingsOpen = false
        when (p.action) {
            me.yetone.alma.app.PendingShortcut.Action.NewChat -> {
                path.set(listOf(app.newDraftThread()))
                app.composerIntent = p
            }
            me.yetone.alma.app.PendingShortcut.Action.PersonalChat,
            me.yetone.alma.app.PendingShortcut.Action.VoiceChat -> {
                if (personalHome) {
                    if (!path.isEmpty) path.set(emptyList())
                } else {
                    val home = listOf(me.yetone.alma.personal.PersonalRoute.HOME)
                    if (path.ids != home) path.set(home)
                }
                app.composerIntent = p
            }
            me.yetone.alma.app.PendingShortcut.Action.Agents -> {
                if (!wide) {
                    herdrWarmed = true
                    phoneSide = SidebarSide.Herdr
                    val base = if (personalHome) listOf(me.yetone.alma.personal.PersonalRoute.THREADS) else emptyList()
                    if (path.ids != base) path.set(base)
                } else {
                    val target = agentsPath(path.ids, overList = personalHome)
                    if (path.ids != target) path.set(target)
                }
            }
        }
    }
    // Set to open on herdr, a cold launch goes straight to the agent that
    // was open last, over herdr's list (back leads there).
    LaunchedEffect(Unit) {
        if (me.yetone.alma.settings.LaunchPage.launched) return@LaunchedEffect
        me.yetone.alma.settings.LaunchPage.launched = true
        val page = Defaults.string(me.yetone.alma.settings.LaunchPage.KEY)
        if (page != me.yetone.alma.settings.LaunchPage.HERDR && page != me.yetone.alma.settings.LaunchPage.CHATS) return@LaunchedEffect
        // herdr is no launch page while the phone uses Alma only.
        if (page == me.yetone.alma.settings.LaunchPage.HERDR && shown == use.ALMA) return@LaunchedEffect
        if (me.yetone.alma.support.LaunchGuard.safeMode) return@LaunchedEffect
        if (app.requestedThreadId != null || app.pendingIntent != null || app.composerIntent != null || !path.isEmpty) return@LaunchedEffect
        // Set to Chats: the chat list over Alma's conversation (Discord: flydreamu2).
        if (page == me.yetone.alma.settings.LaunchPage.CHATS) {
            if (personalHome) path.set(listOf(me.yetone.alma.personal.PersonalRoute.THREADS))
            return@LaunchedEffect
        }
        val last = Defaults.string(me.yetone.alma.settings.LaunchPage.LAST_AGENT_KEY).orEmpty()
        if (!wide) {
            herdrWarmed = true
            phoneSide = SidebarSide.Herdr
            sideSlide.snapTo(1f)
            val base = if (personalHome) listOf(me.yetone.alma.personal.PersonalRoute.THREADS) else emptyList()
            path.set(base + (if (last.isEmpty()) emptyList() else listOf(last)))
        } else {
            path.set(listOf(AgentRoute.HOME) + (if (last.isEmpty()) emptyList() else listOf(last)))
        }
    }
    LaunchedEffect(path.ids, phoneSide) {
        val ids = path.ids
        val home = ids.indexOf(AgentRoute.HOME)
        val last = when {
            home >= 0 -> ids.drop(home).lastOrNull { it.startsWith(AgentRoute.PANE_PREFIX) || it.startsWith(AgentRoute.TAB_PREFIX) } ?: ""
            !wide && phoneSide == SidebarSide.Herdr -> ids.lastOrNull { it.startsWith(AgentRoute.PANE_PREFIX) || it.startsWith(AgentRoute.TAB_PREFIX) } ?: ""
            else -> return@LaunchedEffect
        }
        Defaults.set(me.yetone.alma.settings.LaunchPage.LAST_AGENT_KEY, last)
    }
    // Animate the kept-alive Alma <-> herdr dual-pane slide smoothly on tap or
    // drag release (runs strictly in graphicsLayer with zero recompositions).
    LaunchedEffect(phoneSide, draggingSide) {
        if (draggingSide) return@LaunchedEffect
        val target = if (phoneSide == SidebarSide.Herdr) 1f else 0f
        if (kotlin.math.abs(sideSlide.value - target) > 0.001f) {
            sideSlide.animateTo(target, iosSpring(0.32, 1.0))
        }
    }
    // Pre-warm the off-screen herdr list once after the chats list settles so
    // even the very first Alma -> herdr switch is instantaneous.
    LaunchedEffect(wide, herdrShown) {
        if (wide || !herdrShown || herdrWarmed) return@LaunchedEffect
        delay(350)
        herdrWarmed = true
    }
    // Use herdr only, set on the computer (or once its settings arrive):
    // herdr's list is home; Alma's conversation and list are not shown.
    // Alma only: back to her side.
    LaunchedEffect(shown, wide) {
        if (shown == use.ALMA && !wide && phoneSide == SidebarSide.Herdr) phoneSide = SidebarSide.Alma
        if (!herdrOnly) return@LaunchedEffect
        if (!wide) {
            herdrWarmed = true
            phoneSide = SidebarSide.Herdr
            if (path.ids.firstOrNull() == me.yetone.alma.personal.PersonalRoute.THREADS) path.cut { set(ids.drop(1)) }
        } else if (path.isEmpty) {
            path.set(listOf(AgentRoute.HOME))
        }
    }

    // The list went off screen (a chat pushed over it on a phone, the agents
    // list in its place): back within a minute the cards stay as they were;
    // later, every card folds back to the recent five.
    val listCovered = if (personalHome) path.ids.firstOrNull() != me.yetone.alma.personal.PersonalRoute.THREADS || path.ids.size > 1
        else path.ids.isNotEmpty() && (!wide || path.ids.first() == AgentRoute.HOME)
    var revealCoveredAt by remember { mutableStateOf<Long?>(null) }
    LaunchedEffect(listCovered) {
        if (listCovered) {
            if (revealCoveredAt == null) revealCoveredAt = System.currentTimeMillis()
        } else {
            if (!ThreadGrouping.keepsRevealed(revealCoveredAt) && revealed.isNotEmpty()) revealed = emptySet()
            revealCoveredAt = null
        }
    }
    fun toggleRevealed(id: String) {
        Haptics.selection()
        revealed = if (id in revealed) revealed - id else revealed + id
    }

    val projects = ThreadGrouping.ordered(app.projectWorkspaces, app.projectOrder, { it.id }, { it.displayName })
    val searching = query.isNotBlank()
    val workspacesNow = app.workspaces
    // Bots and Rooms on top of the list (BotsSidebar.kt): their chats are
    // there, so the list under them leaves those out. Read through a derived
    // state: a room at work changes its rooms often, and that alone must not
    // run the page again (postmortem/414).
    val hubIds by remember(app) {
        derivedStateOf {
            val b = app.bots
            if (BotsSidebar.shows(b.supported, b.loaded, b.bots)) BotsSidebar.cardThreadIds(b.bots, b.rooms) else null
        }
    }
    val botsListed = !searching && hubIds != null
    // Hidden (settings/Features.kt), the bots' chats still stay out of the
    // list under them, as on the desktop.
    val botsShown = botsListed && app.settings.shows(Feature.Bots)
    // A picked workspace's projects still on this computer (none left keeps
    // the list to nothing, as the desktop does), else the menu's.
    val scopeNow = if (searching) emptySet() else currentSpace?.let { sp ->
        val known = workspacesNow.mapTo(HashSet()) { it.id } + ThreadGrouping.UNCATEGORIZED
        sp.projects.filter { it in known }.toSet().ifEmpty { setOf("\u0000none") }
    } ?: projectScope
    // Everything that walks every chat. Never read `app.threads` in this
    // page: with agents at work it changes many times a second, and each
    // change ran the whole page again, under an open chat too
    // (postmortem/414).
    val pace = remember { ListPace() }
    val turn = remember { ListTurn() }
    val view = androidx.compose.ui.platform.LocalView.current
    turn.Steps()
    SideEffect { pace.cover(listCovered || (!wide && phoneSide == SidebarSide.Herdr && !draggingSide)) }
    val shape = rememberListShape(
        app,
        ListShape.Pick(
            pairingId = pairingId,
            edits = app.listEdits,
            query = query,
            layout = layout,
            hiddenId = if (personalEntryShown) personalId else null,
            favorites = app.pendingFavorites,
            showLeadUnread = app.showLeadChildrenInUnread,
            scope = scopeNow,
            projectOrder = app.projectOrder,
            threadOrder = app.settings.projectThreadOrder,
            threadSort = app.projectThreadSort,
            projectsSort = ChatSortPrefs.projects(app),
            gtdSort = ChatSortPrefs.gtd,
            hubIds = if (botsListed) hubIds.orEmpty() else emptySet(),
            gone = app.undoDelete.gone,
        ),
        pace,
    )
    // The newest chats' copies, decoded ahead in the background: opening
    // one then shows it at once without reading a file in the tap's frame
    // (postmortem/378).
    LaunchedEffect(pairingId, shape.warmIds) {
        kotlinx.coroutines.delay(800)
        me.yetone.alma.chat.ThreadCache.forPairing(pairingId)?.prewarm(shape.warmIds)
    }
    // A Lead's chats folded under it, as the desktop sidebar's: the
    // computer's switch is the default, a Lead's chevron flips that one
    // (Discord: jym). A search lists every match.
    val leadFold = remember(app) { LeadFold(app) }
    // The open chat is kept in its fold and filter only beside the list
    // (wide): on a phone the chat covers the list, and reading the path
    // here (or in the LazyColumn's content, which Compose runs inside a
    // derived state) rebuilt every row on each push and pop (postmortem/384).
    val openIdNow = if (wide) path.ids.firstOrNull() else null
    val clock = rememberListClock()
    val online = app.status.isOnline
    val lines = remember(shape, collapsed, revealed, projectFilters, leadFold.flips, app.foldLeadThreads, openIdNow, online, clock.today, clock.zone) {
        ChatLines.of(shape, ChatLines.Look(collapsed, revealed, projectFilters, openIdNow, online, clock.today, clock.zone)) { leadFold.folded(it.thread.id, it.isLead) }
    }

    fun setProjectFilter(id: String, f: Int) {
        Haptics.selection()
        val known = app.workspaces.mapTo(HashSet()) { it.id }
        projectFilters = (projectFilters + (id to f)).filter { it.value != 0 && it.key in known }
        Defaults.set(ProjectChatFilter.KEY, ProjectChatFilter.encode(projectFilters))
    }

    fun setCollapsed(id: String, on: Boolean) {
        Haptics.selection()
        collapsed = if (on) collapsed + id else collapsed - id
        // Reopened, the card starts again from the recent five.
        if (on) revealed = revealed - id
        Defaults.setStringList("threads.collapsedProjects", collapsed.sorted())
    }

    fun setAllCollapsed(ids: List<String>, on: Boolean) {
        Haptics.selection()
        collapsed = if (on) collapsed + ids else collapsed - ids.toSet()
        if (on) revealed = revealed - ids.toSet()
        Defaults.setStringList("threads.collapsedProjects", collapsed.sorted())
    }

    /** `noProject`: start it in the "No project" group. A plain null lets
     *  the computer's default project take it. */
    fun newChat(workspaceId: String?, noProject: Boolean = false, lead: Boolean = false) {
        Haptics.impact(Haptics.Impact.Light)
        // The draft replaces whatever was open, over the list when the list
        // is a page (as iOS's `overList`).
        path.set(overList(app.newDraftThread(workspaceId, noProject, lead)))
    }

    fun copyReference(t: ChatThread) {
        val label = ComposerReferences.sanitizeLabel(t.title.ifEmpty { "Untitled" })
        val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
        cm.setPrimaryClip(ClipData.newPlainText("reference", "@[$label](alma://thread/${t.id})"))
        Haptics.selection()
    }

    // The keyboard (KeyCommands.kt): Ctrl+N, Ctrl+K, Ctrl+F, Ctrl+1–9.
    var palette by remember { mutableStateOf(false) }
    var searchFocusPending by remember { mutableStateOf(false) }
    /** On a phone the search field waits above the list until the list is
     *  pulled down past its top (Discord: Alex). */
    var searchShown by remember { mutableStateOf(false) }

    /** Goes to a side of the switch over a phone's list (SideSwitch.kt):
     *  on a phone, smoothly slides between the kept-alive Alma and herdr lists
     *  without pushing/popping or tearing down either list; on standalone
     *  herdr routes, updates [path] as before. */
    fun pickSide(side: SidebarSide) {
        val list = me.yetone.alma.personal.PersonalRoute.THREADS
        when (side) {
            SidebarSide.Screen -> if (app.status.isOnline && app.hasScreen()) desktop = ScreenLiveModel(app)
            SidebarSide.Herdr -> {
                if (!wide && path.ids.lastOrNull() != AgentRoute.HOME) {
                    herdrWarmed = true
                    phoneSide = SidebarSide.Herdr
                    return
                }
                path.cut { set(agentsPath(ids, overList = personalHome)) }
            }
            SidebarSide.Alma -> {
                if (herdrOnly) return
                if (!wide && path.ids.lastOrNull() != AgentRoute.HOME) {
                    phoneSide = SidebarSide.Alma
                    return
                }
                phoneSide = SidebarSide.Alma
                path.cut {
                    if (ids.lastOrNull() == AgentRoute.HOME && ids.size >= 2 && ids[ids.size - 2] == list) pop()
                    else set(if (personalHome) listOf(list) else emptyList())
                }
            }
        }
    }
    fun keyCommand(command: me.yetone.alma.app.KeyRequest.Command) {
        val listPage = me.yetone.alma.personal.PersonalRoute.THREADS
        when (command) {
            me.yetone.alma.app.KeyRequest.Command.NewChat -> { palette = false; newChat(null) }
            me.yetone.alma.app.KeyRequest.Command.Palette -> palette = !palette
            me.yetone.alma.app.KeyRequest.Command.Search -> {
                palette = false
                // The list in view first: on a phone with the personal
                // conversation as home it is a page, beside a page it may
                // be put away; the agents list stands in its place.
                if (personalHome) {
                    if (path.ids.firstOrNull() != listPage) path.set(listOf(listPage))
                } else if (path.ids.firstOrNull() == AgentRoute.HOME) path.set(emptyList())
                if (wide && listPutAway) putAwayList(false)
                if (!wide) searchShown = true
                searchFocusPending = true
            }
            is me.yetone.alma.app.KeyRequest.Command.Open -> {
                palette = false
                app.recentChats.getOrNull(command.index)?.let { app.requestedThreadId = it.id }
            }
        }
    }
    LaunchedEffect(app.keyRequest) {
        val r = app.keyRequest ?: return@LaunchedEffect
        app.keyRequest = null
        keyCommand(r.command)
    }

    // Kept across recompositions: a new RowActions each time the list
    // recomposed (every thread event) recomposed every visible row with it.
    val gtdLayout = layout == ThreadsLayout.Gtd
    val smartLayout = layout == ThreadsLayout.Smart
    val pickActions = remember(app) { PickActions(app) { picking = null } }
    val actions = remember(app, wide, gtdLayout, smartLayout, picking) {
        RowActions(
            app = app,
            // Beside the list a pick opens that page alone, like iOS's sidebar selection.
            open = { if (wide) path.set(listOf(it.id)) else path.push(it.id) },
            rename = { rename = RenameDraft.begin(it.id, it.title) },
            copyReference = ::copyReference,
            gtdLayout = gtdLayout,
            smartLayout = smartLayout,
            picking = picking,
            picked = pickActions,
            leadFold = leadFold,
            pick = { id ->
                Haptics.selection()
                picking = picking?.let { if (id in it) it - id else it + id } ?: setOf(id)
            },
        )
    }
    // Bots and Rooms on top of the list.
    var botsSheet by remember { mutableStateOf<BotsSheet?>(null) }
    var botsError by remember { mutableStateOf<String?>(null) }
    val hubScope = rememberCoroutineScope()
    val hubActions = remember(app, wide, personalId) {
        fun request(id: String) { app.requestedThreadId = id }
        fun open(id: String) { if (wide) path.set(listOf(id)) else if (path.ids.lastOrNull() != id) path.push(id) }
        fun attempt(work: suspend () -> String) {
            hubScope.launch {
                try { request(work()) }
                catch (e: kotlinx.coroutines.CancellationException) { throw e }
                catch (e: Throwable) { botsError = e.message ?: "" }
            }
        }
        BotsHubActions(
            openBot = { bot ->
                Haptics.selection()
                val dm = bot.dmThreadId
                // Alma's is her own conversation, wherever it stands here.
                val alma = if (bot.isDefault) personalId ?: dm else null
                when {
                    alma != null -> request(alma)
                    dm != null -> open(dm)
                    // No 1:1 chat yet: the computer makes one.
                    else -> app.api?.let { api -> attempt { api.openBotDM(bot.id).also { app.bots.refresh(api) } } }
                }
            },
            openThread = { id -> Haptics.selection(); open(id) },
            newChat = { bot -> attempt { me.yetone.alma.personal.BotNewChat.start(app, bot) } },
            newBot = { botsSheet = BotsSheet(newBot = true) },
            newRoom = { bot -> botsSheet = BotsSheet(newRoom = true, withBot = bot?.id) },
            manage = { botsSheet = BotsSheet() },
            arrange = { orderingBots = true },
        )
    }
    androidx.activity.compose.BackHandler(enabled = picking != null) { picking = null }
    // Over her conversation the list isn't on screen: a back there flipped
    // the hidden list to Alma's side, so the next look at it lost herdr's
    // (Discord: 许浩然).
    val backToAlmaSide = !wide && path.isEmpty && phoneSide == SidebarSide.Herdr && !herdrOnly && !personalHome
    androidx.activity.compose.BackHandler(enabled = backToAlmaSide) {
        phoneSide = SidebarSide.Alma
    }
    // At the phone's root a back leaves the app only when pressed again soon
    // after: an edge swipe meant for a row's actions closed it (Discord: 许浩然).
    val rootContext = LocalContext.current
    var exitArmedAt by remember { mutableStateOf(0L) }
    androidx.activity.compose.BackHandler(enabled = !wide && path.isEmpty && picking == null && !backToAlmaSide) {
        val now = android.os.SystemClock.uptimeMillis()
        if (now - exitArmedAt < 2000L) {
            exitArmedAt = 0L
            generateSequence(rootContext) { (it as? android.content.ContextWrapper)?.baseContext }
                .filterIsInstance<android.app.Activity>().firstOrNull()?.moveTaskToBack(true)
        } else {
            exitArmedAt = now
            android.widget.Toast.makeText(rootContext, me.yetone.alma.support.L10n.tr("Press back again to exit"), android.widget.Toast.LENGTH_SHORT).show()
        }
    }

    /** Which projects show, and the order: at the end of the titles' line. */
    fun sorts(): List<MenuItem> {
        val sort = ChatSortPrefs.current(app, layout)
        return ChatSort.options(layout, paired = app.pairing != null).map { o ->
            MenuItem(o.label, o.symbol, checked = o == sort) { Haptics.selection(); ChatSortPrefs.set(app, layout, o) }
        }
    }

    @Composable
    fun ArrangeMenu() {
        val known = projects.map { it.id }.toSet() + ThreadGrouping.UNCATEGORIZED
        val toggle = { id: String ->
            Haptics.selection()
            // A one-off pick steps out of the workspace, as on the desktop.
            spaceId = ""; Defaults.set("threads.space", "")
            var n = (if (id in projectScope) projectScope - id else projectScope + id).intersect(known)
            if (n == known) n = emptySet()
            projectScope = n
            Defaults.set("threads.projectScope", n.sorted().joinToString(","))
        }
        val byProject = layout == ThreadsLayout.Projects
        val scoped = byProject && projectScope.isNotEmpty()
        Box {
            Box(Modifier.size(44.dp, 32.dp).pressable { Haptics.selection(); scopeMenu = true }
                .testTag("threadsProjectScope")
                .semantics { contentDescription = me.yetone.alma.support.L10n.tr(if (byProject) "Show Projects" else "Sort Chats") }, contentAlignment = Alignment.CenterEnd) {
                Sym(if (scoped) "line.3.horizontal.decrease.circle.fill" else "line.3.horizontal.decrease",
                    size = 16.dp, tint = if (scoped) Theme.Text.primary else Theme.Text.secondary)
            }
            val sorts = sorts()
            // Several projects ticked in one go: the menu stays open (Discord: jym).
            val which = if (!byProject || projects.size < 2) emptyList() else
                listOf(MenuItem("All Projects", checked = projectScope.isEmpty() && currentSpace == null) {
                    projectScope = emptySet(); Defaults.set("threads.projectScope", "")
                    spaceId = ""; Defaults.set("threads.space", "")
                }, MenuItem.Divider) +
                    projects.map { ws -> MenuItem(ws.displayName, checked = ws.id in projectScope, keepOpen = true) { toggle(ws.id) } } +
                    MenuItem("No project", checked = ThreadGrouping.UNCATEGORIZED in projectScope, keepOpen = true) { toggle(ThreadGrouping.UNCATEGORIZED) }
            IosMenu(scopeMenu, { scopeMenu = false }, which + (if (which.isEmpty() || sorts.isEmpty()) emptyList() else listOf(MenuItem.Divider)) + sorts,
                offset = DpOffset(0.dp, 34.dp), alignment = Alignment.TopEnd)
        }
    }

    /** A project's or a GTD section's own menu, held open. */
    fun groupMenu(g: ChatLine.Group): List<MenuItem> = buildList {
        val ids = lines.mapNotNull { (it as? ChatLine.Group)?.id }
        val expand = if (g.allFolded) "chevron.down" else "chevron.up"
        if (layout == ThreadsLayout.Gtd) {
            add(MenuItem(if (g.allFolded) "Expand All" else "Collapse All", expand) { setAllCollapsed(ids, !g.allFolded) })
            add(MenuItem("Sort Chats", "arrow.up.arrow.down", children = sorts()))
            return@buildList
        }
        if (layout == ThreadsLayout.Smart) {
            add(MenuItem(if (g.allFolded) "Expand All" else "Collapse All", expand) { setAllCollapsed(ids, !g.allFolded) })
            val cid = g.smartCategoryId
            val cat = cid?.let { id -> app.smartCategories.categories.firstOrNull { it.id == id } }
            if (cat != null && online) {
                add(MenuItem("Rename Category…", "pencil") { smartCatName = cat.name; renamingSmartCat = cat })
            }
            if (online) {
                add(MenuItem("Reclassify", "arrow.clockwise", enabled = !app.smartCategories.running) {
                    Haptics.selection()
                    scope.launch { app.classifySmartCategories("recluster") }
                })
            }
            if (cat != null && online) {
                add(MenuItem("Delete Category", "trash", destructive = true) {
                    Haptics.impact(Haptics.Impact.Medium)
                    scope.launch { app.removeSmartCategory(cat.id) }
                })
            }
            return@buildList
        }
        if (online) add(MenuItem("New Chat", "square.and.pencil") { if (g.project) newChat(g.id) else newChat(null, noProject = true) })
        // A tap folds one already; the menu folds them all, as the desktop's (Discord: Been).
        add(MenuItem(if (g.allFolded) "Expand All Projects" else "Collapse All Projects", expand) { setAllCollapsed(ids, !g.allFolded) })
        if (!g.project) {
            add(MenuItem("Sort Chats", "arrow.up.arrow.down", children = sorts()))
            return@buildList
        }
        fun bit(title: String, symbol: String, b: Int) =
            MenuItem(title, symbol, checked = g.filter and b != 0) { setProjectFilter(g.id, g.filter xor b) }
        add(MenuItem("Filter Chats", "line.3.horizontal.decrease.circle", children = buildList {
            add(bit("Not Renamed", "pencil.slash", ProjectChatFilter.UNRENAMED))
            add(bit("Waiting for Me", "clock", ProjectChatFilter.WAITING))
            add(bit("Unread Replies", "envelope.badge", ProjectChatFilter.UNREAD))
            if (g.filter != 0) add(MenuItem("Show All Chats", "line.3.horizontal.decrease.circle") { setProjectFilter(g.id, 0) })
        }))
        add(MenuItem("Sort Chats", "arrow.up.arrow.down", children = sorts()))
        if (online) add(MenuItem("More Folders…", "folder") { foldersOf = g.id })
        if (projects.size > 1) add(MenuItem("Reorder Projects…", "arrow.up.arrow.down") { reordering = true })
        if (online) add(MenuItem("New Project…", "folder.badge.plus") { creatingProject = true })
    }

    // Kept, as [actions]: made anew, it recomposed every row each time this
    // page ran again (going back from a chat, for one). The menu is asked for
    // while it is open, and then by the latest list.
    val menuNow = rememberUpdatedState<(ChatLine.Group) -> List<MenuItem>> { groupMenu(it) }
    val lineActions = remember(app, wide) {
        LineActions(
            collapse = ::setCollapsed,
            reveal = ::toggleRevealed,
            showAll = { setProjectFilter(it, 0) },
            groupMenu = { menuNow.value(it) },
            foot = { what ->
                val route = what.route
                when {
                    route == null -> creatingProject = true
                    wide -> path.set(listOf(route))
                    else -> path.push(route)
                }
            },
            openSettings = { app.settingsOpen = true },
            retrySmart = { scope.launch { app.classifySmartCategories("incremental") } },
        )
    }

    /** Alma, the bots and the rooms. */
    @Composable
    fun Faces() {
        val alma = if (personalEntryShown) remember(personalId) {
            AlmaFace(personalId, open = { path.set(listOf(me.yetone.alma.personal.PersonalRoute.HOME)) }, newChat = { id -> app.requestedThreadId = id })
        } else null
        val bots = app.bots.bots
        val rooms = app.bots.rooms
        val arranged = app.bots.arranged == true
        val faces = remember(botsShown, bots, rooms, shape.spoke, personalEntryShown, arranged) {
            if (botsShown) BotsSidebar.faces(BotsSidebar.shownBots(bots, hidingAlma = personalEntryShown), rooms, shape.spoke, arranged) else emptyList()
        }
        BotFaces(app, alma, faces, bots = botsShown, hubActions)
    }

    /** Recents, Projects and GTD, over the chats. */
    @Composable
    fun Titles(listState: androidx.compose.foundation.lazy.LazyListState, modifier: Modifier = Modifier) {
        Column(modifier) {
            LayoutTitles(layout, { new ->
                if (new != layout) {
                    Haptics.selection()
                    places.switch(layout, new, listState, above = if (wide) 0 else 1)
                    turn.begin(view.display?.refreshRate ?: 60f)
                    layout = new
                    Defaults.set("threads.layout", new.key)
                }
            }, { next -> scope.launch(Dispatchers.Default) { ListShapes.of(app).ready(next) } }, Modifier.padding(horizontal = ChatHome.margin, vertical = 4.dp)) {
                if (layout == ThreadsLayout.Smart && shape.hasChats) {
                    val running = app.smartCategories.running
                    val enabled = online && !running
                    Box(
                        Modifier.size(44.dp, 32.dp)
                            .pressable(enabled) {
                                Haptics.selection()
                                scope.launch { app.classifySmartCategories("recluster") }
                            }
                            .semantics { contentDescription = me.yetone.alma.support.L10n.tr("Reclassify") },
                        contentAlignment = Alignment.CenterEnd,
                    ) {
                        if (running) Spinner(SpinnerSize.small, Theme.Text.secondary)
                        else Sym("arrow.clockwise", size = 16.dp, tint = if (enabled) Theme.Text.secondary else Sys.tertiaryLabel)
                    }
                } else if (layout != ThreadsLayout.Recents && shape.hasChats) ArrangeMenu()
            }
            if (layout == ThreadsLayout.Projects && spacesNow.isNotEmpty() && !searching && shape.hasChats) {
                SpaceStrip(spacesNow, currentSpace?.id ?: "", ChatHome.margin, pickSpace)
            }
        }
    }

    // The list's first two lines read these where they are drawn: taken by
    // the list's content, whatever the titles use (the projects, the spaces)
    // would make every row again with them.
    val facesNow = rememberUpdatedState<@Composable () -> Unit> { Faces() }
    val titlesNow = rememberUpdatedState<@Composable (androidx.compose.foundation.lazy.LazyListState, Modifier) -> Unit> { list, m -> Titles(list, m) }

    val listColumn: @Composable () -> Unit = {
            // In a sidebar the panel behind is the background (iOS's sidebar glass).
            val sidebar = LocalInSidebar.current
            val onHerdrSide = !sidebar && phoneSide == SidebarSide.Herdr
            val look = when {
                sidebar -> ChatHome.Look(Theme.Surface.grouped, Theme.Personal.sidebarDisc, Theme.Personal.sidebarRing)
                else -> ChatHome.Look(Theme.Surface.background, Theme.Personal.mascotDisc, Theme.Personal.hairline)
            }
            CompositionLocalProvider(LocalChatHomeLook provides look) {
            Box(Modifier.fillMaxSize().then(if (sidebar) Modifier else Modifier.background(Theme.Surface.background))) {
                val pull = rememberPullToRefreshState()
                val listState = rememberLazyListState()
                Column(Modifier.fillMaxSize()) {
                    Spacer(Modifier.statusBarsPadding().height(54.dp))
                    // Chrome above the list: the layout switch and, while refreshing,
                    // the spinner. Search floats along the bottom (60a7e7e2).
                    // 8 under the bar, as herdr's list (AgentListPage), so the
                    // switch stays put flipping between the two (Discord: Alex).
                    Spacer(Modifier.height(if (sidebar) 5.5.dp else 8.dp))
                    if (sidebar) ComputerRow(app, Modifier.padding(horizontal = gutter))
                    if (!sidebar) {
                        // A phone, as the desktop sidebar (Discord: Alex): Alma | herdr |
                        // Remote Desktop; the layout went to the foot.
                        Row(Modifier.padding(horizontal = gutter).padding(top = 2.dp, bottom = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                            SideSwitch(
                                phoneSide,
                                Modifier.weight(1f),
                                herdr = herdrShown,
                                alma = !herdrOnly,
                                desktop = app.hasScreen(),
                                onDragProgress = { p ->
                                    if (p != null) {
                                        if (!herdrWarmed) herdrWarmed = true
                                        draggingSide = true
                                        scope.launch(start = CoroutineStart.UNDISPATCHED) { sideSlide.snapTo(p) }
                                    } else {
                                        draggingSide = false
                                    }
                                },
                            ) { pickSide(it) }
                        }
                        val requester = remember { androidx.compose.ui.focus.FocusRequester() }
                        var hadFocus by remember { mutableStateOf(false) }
                        LaunchedEffect(searchFocusPending, searchShown) {
                            if (!searchFocusPending || !searchShown) return@LaunchedEffect
                            androidx.compose.runtime.withFrameNanos { }
                            runCatching { requester.requestFocus() }
                            searchFocusPending = false
                        }
                        // Pulled down past the top the field shows; scrolled away from
                        // unused, it goes again.
                        LaunchedEffect(Unit) {
                            androidx.compose.runtime.snapshotFlow { pull.distanceFraction }.collect {
                                if (it > 0.42f && !searchShown) { Haptics.selection(); searchShown = true }
                            }
                        }
                        LaunchedEffect(Unit) {
                            androidx.compose.runtime.snapshotFlow { listState.firstVisibleItemIndex > 1 }.collect { away ->
                                if (away && !hadFocus && query.isEmpty()) searchShown = false
                            }
                        }
                        AnimatedVisibility(phoneSide == SidebarSide.Alma && (searchShown || searching), enter = fadeIn() + expandVertically(), exit = fadeOut() + shrinkVertically()) {
                            SearchField(query, { query = it }, height = 40.dp,
                                onFocus = { f ->
                                    searchFocused = f
                                    if (hadFocus && !f && query.isEmpty()) searchShown = false
                                    hadFocus = f
                                },
                                modifier = Modifier.padding(horizontal = gutter).padding(bottom = 6.dp), focusRequester = requester)
                        }
                    }
                    if (sidebar) {
                        // Above the list, not in it: Alma's figure is a WebView,
                        // which the list's glass source can't record.
                        if ((personalEntryShown || botsShown) && !searching) Faces()
                        Titles(listState)
                    }
                    AnimatedVisibility(refreshing && phoneSide == SidebarSide.Alma, enter = fadeIn(), exit = fadeOut()) {
                        Box(Modifier.fillMaxWidth().height(36.dp), contentAlignment = Alignment.Center) {
                            Spinner(SpinnerSize.small, Theme.Text.secondary)
                        }
                    }
                    Box(Modifier.weight(1f).fillMaxWidth().clipToBounds()) {
                    // The half not picked stays built beside this one: its marks rest.
                    val chatsShown = sidebar || phoneSide == SidebarSide.Alma || draggingSide
                    androidx.compose.runtime.CompositionLocalProvider(me.yetone.alma.design.LocalHalfShown provides chatsShown) {
                    PullToRefreshBox(
                        isRefreshing = false,
                        onRefresh = {
                            if (!refreshing) {
                                Haptics.impact(Haptics.Impact.Light)
                                refreshing = true
                                val round = ++refreshRound
                                scope.launch {
                                    val started = System.currentTimeMillis()
                                    app.refreshThreads()
                                    val remaining = 700 - (System.currentTimeMillis() - started)
                                    if (remaining > 0) delay(remaining)
                                    if (round == refreshRound) refreshing = false
                                }
                                // A fetch stuck on a stalled link must not leave the
                                // spinner up: the list still updates when it lands.
                                scope.launch { delay(15_000); if (round == refreshRound) refreshing = false }
                            }
                        },
                        state = pull,
                        indicator = {},
                        modifier = Modifier.fillMaxSize().then(
                            if (!sidebar) Modifier.graphicsLayer {
                                val p = sideSlide.value
                                translationX = -p * size.width
                                alpha = 1f - p * 0.12f
                            } else Modifier
                        ),
                    ) {
                        // Back from a chat by the dots at its back button: the
                        // list opens at the first chat they counted (Discord: Been).
                        LaunchedEffect(app.revealReplies) {
                            if (app.revealReplies) {
                                app.revealReplies = false
                                val at = lines.indexOfFirst { it is ChatLine.Chat && (it.waiting || it.unread) }
                                // Above it on a phone: the faces and the titles.
                                if (at >= 0) listState.animateScrollToItem(at + if (sidebar) 0 else 2, -listState.layoutInfo.viewportSize.height / 3)
                            }
                        }
                        // Scrolling the list lets go of the search field's keyboard.
                        val focusManager = androidx.compose.ui.platform.LocalFocusManager.current
                        // Watched, not read here: read by the page it built the
                        // whole list again in the frame a finger started it moving.
                        LaunchedEffect(listState) {
                            snapshotFlow { listState.isScrollInProgress }.collect {
                                if (!it) return@collect
                                places.scrolled()
                                if (searchFocused) focusManager.clearFocus()
                            }
                        }
                        DisposableEffect(listState) {
                            pace.hand.list = listState
                            onDispose { pace.hand.list = null }
                        }
                        LazyColumn(
                            Modifier.fillMaxSize().watchHand(pace.hand).glassSource().testTag("threadsList").arrivesFromStart(turn),
                            state = listState,
                            contentPadding = PaddingValues(bottom = 24.dp + 60.dp + iosBottomInset),
                        ) {
                            if (!sidebar) {
                                item(key = "#top", contentType = "top") {
                                    if (personalEntryShown || botsShown) facesNow.value() else Spacer(Modifier.height(1.dp))
                                }
                                stickyHeader(key = "#titles", contentType = "titles") {
                                    // Stuck at the top, the rows go out under it over a
                                    // few points rather than being cut through.
                                    val page = LocalChatHomeLook.current?.page ?: Theme.Surface.background
                                    titlesNow.value(listState, Modifier.drawBehind {
                                        drawRect(page)
                                        val h = ChatHome.fade.toPx()
                                        drawRect(androidx.compose.ui.graphics.Brush.verticalGradient(listOf(page, page.copy(alpha = 0f)), size.height, size.height + h),
                                            topLeft = Offset(0f, size.height), size = androidx.compose.ui.geometry.Size(size.width, h))
                                    })
                                }
                            }
                            items(lines, key = { it.key }, contentType = { it::class }) { line ->
                                // Only an order that changes moves rows: those of
                                // another layout are other rows.
                                Box(if (layout == ThreadsLayout.Recents) Modifier.animateItem(fadeInSpec = null, fadeOutSpec = null) else Modifier) {
                                    ChatLineView(line, clock, actions, lineActions)
                                }
                            }
                        }
                    }
                    }
                    val herdrActive = !sidebar && (phoneSide == SidebarSide.Herdr || draggingSide)
                    if (!sidebar && (herdrWarmed || herdrActive)) {
                        Box(
                            Modifier.fillMaxSize().graphicsLayer {
                                val p = sideSlide.value
                                translationX = (1f - p) * size.width
                                alpha = if (p <= 0.001f) 0f else 0.88f + 0.12f * p
                            },
                        ) {
                            androidx.compose.runtime.CompositionLocalProvider(
                                me.yetone.alma.app.LocalApp provides app,
                                me.yetone.alma.agents.LocalHerdrComputer provides null,
                                LocalSidePick provides { s -> pickSide(s) },
                                me.yetone.alma.design.LocalHalfShown provides herdrActive,
                            ) {
                                me.yetone.alma.agents.AgentsHomeView(
                                    embeddedInPhoneHost = true,
                                    isActive = herdrActive,
                                    showBottomBar = phoneSide == SidebarSide.Herdr,
                                )
                            }
                        }
                    }
                    }
                }
                // Tap: a new chat. Hold: a new chat in a project, or a new project.
                // The menu opens over the button, toward the room: down from the
                // bar, up from the search row.
                val newChatMenu = @Composable { up: Boolean ->
                    IosMenu(newMenu, { newMenu = false },
                        // A chat that splits a goal into threads (docs/lead.md).
                        listOf(MenuItem(me.yetone.alma.lead.LeadL.newLead, "arrow.triangle.branch") { newChat(null, lead = true) }, MenuItem.Divider) +
                        projects.map { ws -> MenuItem(ws.displayName, "folder") { newChat(ws.id) } } +
                            MenuItem("No project", "tray") { newChat(null, noProject = true) } +
                            MenuItem.Divider +
                            MenuItem("New Project…", "folder.badge.plus") { creatingProject = true },
                        alignment = if (up) Alignment.BottomEnd else Alignment.TopEnd)
                }
                // A phone's list: the search field along the bottom with the
                // new-chat circle beside it, as Mail does (iOS bottomBar), so
                // the bar up top keeps one circle a side of the title.
                // The computer has an Alma update: a dot on Settings, where it is.
                val updateDot = if (app.settingsNeedsAttention) Theme.accent else null
                val picked = picking
                if (picked != null) {
                    val ts = app.threads.filter { it.id in picked }
                    ThreadPickBar(
                        picked.size, pickActions.allFavorited(ts), pickActions.canArchive(ts),
                        Modifier.align(Alignment.BottomCenter).windowInsetsPadding(iosBottomInsets).padding(bottom = 8.dp),
                        favorite = { pickActions.favorite(ts) },
                        archive = { pickActions.archive(ts) },
                        delete = { pickActions.delete(ts) },
                        done = { Haptics.selection(); picking = null },
                    )
                } else if (sidebar) {
                    ListSearchBar(query, { query = it }, path.ids.lastOrNull(), { searchFocused = it }, Modifier.align(Alignment.BottomCenter),
                        focusPending = searchFocusPending, onFocusTaken = { searchFocusPending = false })
                } else if (phoneSide == SidebarSide.Alma) {
                    // The rows go out under the buttons, rather than run on
                    // behind them down to the edge of the phone.
                    val page = Theme.Surface.background
                    Box(Modifier.align(Alignment.BottomCenter).fillMaxWidth().height(iosBottomInset + 76.dp).drawBehind {
                        drawRect(androidx.compose.ui.graphics.Brush.verticalGradient(0f to page.copy(alpha = 0f), 0.5f to page.copy(alpha = 0.8f), 1f to page))
                    })
                    // A phone's foot, as the desktop sidebar's (Discord: Alex):
                    // Settings on the left, a new chat on the right.
                    Row(
                        Modifier.align(Alignment.BottomCenter).fillMaxWidth()
                            .windowInsetsPadding(iosBottomInsets)
                            .padding(horizontal = 16.dp).padding(top = 8.dp, bottom = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        androidx.compose.runtime.CompositionLocalProvider(LocalToolbarGlass provides true) {
                            SidebarFootTools(updateDot) { app.settingsOpen = true }
                            Spacer(Modifier.weight(1f))
                            Box {
                                NavCircleButton("square.and.pencil", "New Chat", enabled = app.status.isOnline,
                                    onLongClick = { Haptics.impact(Haptics.Impact.Medium); newMenu = true }) { newChat(null) }
                                newChatMenu(true)
                            }
                        }
                    }
                }
                // Over whichever foot the list has: the search field, the
                // phone's buttons or the picked chats' bar, all 60dp tall.
                if (sidebar || phoneSide == SidebarSide.Alma) UndoDeleteToast(app, Modifier.align(Alignment.BottomCenter)
                    .windowInsetsPadding(WindowInsets.ime.union(iosBottomInsets)).padding(bottom = 60.dp))
                // The navigation bar: settings, the title with its route glyph, agents and new chat.
                // A sidebar narrower than its two glass groups side by side (a
                // foldable's inner screen: the list is 40% of ~650dp) packs the
                // groups' glyphs tighter, or the two groups overlap.
                BoxWithConstraints(Modifier.fillMaxWidth()) {
                val tight = sidebar && maxWidth < 312.dp
                NavBar(
                    // A sidebar's bar has no room for the title beside its buttons.
                    // A phone names the computer whose chats these are (Discord: Alex).
                    title = if (sidebar) null else ({ ComputerTitle(app, if (onHerdrSide) "herdr" else if (personalHome) "Chats" else "Alma", device = true, agents = onHerdrSide, quiet = true) }),
                    titleLeads = true,
                    // Clear: nothing scrolls under it (search is pinned below), and a
                    // page fill cut the search field's shadow off in a hard line.
                    // A phone: one circle a side of the title, so it sits in the
                    // middle (iOS caf3f7141) — Settings left, the computer and the
                    // agents right. A sidebar keeps Settings and the screen in one
                    // glass group, as on iOS. The row already sets 8dp between.
                    leading = {
                        if (personalHome && path.canPop) {
                            NavCircleButton("chevron.left", "Back") { path.pop() }
                        }
                        // Beside a page the list offers to step aside (iOS's
                        // sidebarToggle); its bar is the only place it can.
                        SidebarHideButton()
                        if (sidebar) {
                            // iOS: a 110pt capsule, the gear's centre 24.5pt in and the screen's 26.3pt from the end.
                            NavButtonGroup(spacing = if (tight) 0.dp else 8.4.dp) {
                                NavGroupIcon("gearshape", contentDescription = "Settings", badge = updateDot, width = if (tight) 40.dp else 49.dp) { app.settingsOpen = true }
                                if (app.hasScreen()) ToolbarButton(width = if (tight) 40.dp else 52.6.dp, enabled = app.status.isOnline, contentDescription = "Control Computer", onClick = {
                                    Haptics.selection()
                                    desktop = ScreenLiveModel(app)
                                }) { tint ->
                                    RouteBadge(app) { Sym("display", toolbarSymbolSize("display"), tint) }
                                }
                            }
                        }
                    },
                    trailing = {
                        // The herdr ram (herdr.dev logo), cut to a circle (9a6ee64f).
                        val agentsMark = @Composable { tint: Color ->
                            Box {
                                androidx.compose.foundation.Image(
                                    androidx.compose.ui.res.painterResource(me.yetone.alma.R.drawable.herdr_mark), "Agents",
                                    Modifier.size(24.dp), colorFilter = androidx.compose.ui.graphics.ColorFilter.tint(tint),
                                )
                                HerdrBlockedDot(app, Modifier.align(Alignment.TopEnd).offset(3.dp, (-2).dp))
                            }
                        }
                        val openAgents = { path.set(agentsPath(path.ids, overList = personalHome)) }
                        // A phone: the screen and herdr are on the switch under the title.
                        if (sidebar) {
                            // iOS: 104pt with both buttons, glyphs 56pt apart (equal-size shots).
                            NavButtonGroup(spacing = if (tight) 0.dp else 8.dp) {
                                if (herdrShown) {
                                    ToolbarButton(width = if (tight) 40.dp else 48.dp, contentDescription = "Agents", onClick = openAgents) { tint -> agentsMark(tint) }
                                }
                                Box {
                                    NavGroupIcon("square.and.pencil", enabled = app.status.isOnline, contentDescription = "New Chat", width = if (tight) 40.dp else 48.dp,
                                        onLongClick = { Haptics.impact(Haptics.Impact.Medium); newMenu = true }) { newChat(null) }
                                    // iOS 26 opens a bar button's menu over the button, tops level.
                                    newChatMenu(false)
                                }
                            }
                        }
                    },
                )
                }
            }
            }
    }
    val page: @Composable (String) -> Unit = { id ->
        if (id == me.yetone.alma.personal.PersonalRoute.THREADS) listColumn()
        else if (id == me.yetone.alma.personal.PersonalRoute.HOME) {
            // Beside the list: no search circle (the list is a row away), and
            // the column button only while the list is put away.
            me.yetone.alma.personal.PersonalHomeView(app,
                onSearch = null,
                onMemory = { path.push(me.yetone.alma.personal.PersonalRoute.MEMORY) },
                columnButton = true)
        }
        else if (id == me.yetone.alma.personal.PersonalRoute.MEMORY) androidx.compose.runtime.CompositionLocalProvider(me.yetone.alma.app.LocalApp provides app) { me.yetone.alma.personal.MemoryView() }
        else if (id == BackgroundSessions.ROUTE) BackgroundSessionsView(app, actions)
        else if (id == RecentlyDeleted.ROUTE) RecentlyDeletedView(app)
        else if (id == ArchivedThreads.ROUTE) ArchivedThreadsView(app, actions)
        else if (AgentRoute.isAgentPage(id)) {
            // herdr's list over a phone's chats keeps the side switch (Discord: Alex).
            androidx.compose.runtime.CompositionLocalProvider(LocalSidePick provides (if (!wide && id == AgentRoute.HOME) ({ s: SidebarSide -> pickSide(s) }) else null)) {
                AgentRoute.Page(app, id)
            }
        }
        else ChatView(app, app.threadModel(id))
    }

    if (wide) SplitHome(app, path, listColumn, page, putAway = listPutAway, onPutAway = ::putAwayList) else NavStack(path, root = if (personalHome) ({
        // Leaving her chat lets go of its keyboard: left up, it covered the
        // list's foot, Settings with it (Discord: ian).
        val homeFocus = androidx.compose.ui.platform.LocalFocusManager.current
        val homeKeyboard = androidx.compose.ui.platform.LocalSoftwareKeyboardController.current
        val leaveHome = { route: String ->
            homeFocus.clearFocus(force = true)
            homeKeyboard?.hide()
            path.push(route)
        }
        // A swipe to the right brings the list in from its side, as its
        // button does (Discord: 许浩然); the left edge stays the system's back.
        Box(Modifier.fillMaxSize().swipeRightOpens { leaveHome(me.yetone.alma.personal.PersonalRoute.THREADS) }) {
            me.yetone.alma.personal.PersonalHomeView(app,
                onSearch = { leaveHome(me.yetone.alma.personal.PersonalRoute.THREADS) },
                onMemory = { leaveHome(me.yetone.alma.personal.PersonalRoute.MEMORY) })
        }
    }) else listColumn,
        // The chats button is at the top left of her chat: the list comes in
        // from that side and leaves back to it (Discord: 顺子).
        leading = { personalHome && it == me.yetone.alma.personal.PersonalRoute.THREADS },
        page = page)

    // Settings is shown by RootView, above this view's per-computer key:
    // another computer picked in it leaves Settings open (Discord: Been).
    if (reordering) ProjectOrderView(app) { reordering = false }
    if (orderingBots) BotsOrderView(app) { orderingBots = false }
    if (creatingProject) {
        // The new project opens as a new chat in it, and shows in the list.
        NewProjectSheet(app, onDismiss = { creatingProject = false }) { ws -> newChat(ws.id) }
    }
    foldersOf?.let { id -> if (id == "*") app.projectWorkspaces.firstOrNull() else app.workspaces.firstOrNull { it.id == id } }?.let { ws ->
        MoreFoldersSheet(ws.displayName, ws.folders, onDismiss = { foldersOf = null }) { app.setProjectFolders(ws.id, it) }
    }
    desktop?.let { d -> ComputerSheet(d) { desktop = null } }
    botsSheet?.let { s ->
        me.yetone.alma.personal.BotsDirectorySheet(app, newRoom = s.newRoom, withBot = s.withBot, newBot = s.newBot) { botsSheet = null }
    }
    botsError?.let { msg ->
        IosAlert("Couldn't open the chat", msg, listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { botsError = null })
    }
    // Text or files shared from another app: the chat picked opens, and its
    // composer takes them (ShareTarget.kt).
    app.pendingShare?.let { share ->
        if (share.expired) { SideEffect { app.pendingShare = null }; return@let }
        me.yetone.alma.chat.ShareTargetSheet(app, share, onDismiss = { app.pendingShare = null }) { id ->
            Haptics.impact(Haptics.Impact.Light)
            val target = id ?: app.newDraftThread()
            app.shareDraft = me.yetone.alma.chat.ShareDraft(target, share.text, share.uris)
            app.pendingShare = null
            app.settingsOpen = false
            if (id == null) path.set(listOf(target)) else app.requestedThreadId = target
        }
    }
    RenameThreadSheet(app, rename) { rename = it }
    RenameSmartCategorySheet(renamingSmartCat, smartCatName, { smartCatName = it }, { renamingSmartCat = null }) { cat, name ->
        scope.launch { app.renameSmartCategory(cat.id, name) }
    }
    PaletteLayer(app, palette, { palette = false }) { palette = false; newChat(null) }
}

/** Over everything: a light scrim (a tap closes) and the palette under the
 *  top bar, grown from its top edge. */
@Composable
private fun PaletteLayer(app: AppModel, shown: Boolean, close: () -> Unit, newChat: () -> Unit) {
    val reduce = LocalReduceMotion.current
    androidx.activity.compose.BackHandler(shown) { close() }
    Box(Modifier.fillMaxSize()) {
        AnimatedVisibility(shown, enter = fadeIn(tween(220, easing = Motion.enter)), exit = fadeOut(tween(150, easing = Motion.enter))) {
            Box(Modifier.fillMaxSize().background(Color.Black.copy(alpha = 0.14f))
                .clickable(remember { androidx.compose.foundation.interaction.MutableInteractionSource() }, null, onClick = close))
        }
        AnimatedVisibility(
            shown, Modifier.align(Alignment.TopCenter),
            enter = fadeIn(tween(220, easing = Motion.enter)) +
                (if (reduce) androidx.compose.animation.EnterTransition.None
                else androidx.compose.animation.scaleIn(tween(220, easing = Motion.enter), 0.96f, androidx.compose.ui.graphics.TransformOrigin(0.5f, 0f))),
            exit = fadeOut(tween(150, easing = Motion.enter)) +
                (if (reduce) androidx.compose.animation.ExitTransition.None
                else androidx.compose.animation.scaleOut(tween(150, easing = Motion.enter), 0.96f, androidx.compose.ui.graphics.TransformOrigin(0.5f, 0f))),
        ) {
            // Glass with no blur source: iOS's regular glass is thick at a
            // panel's size, so the rows never read over the list's text.
            CompositionLocalProvider(LocalHaze provides null) {
                ChatPalette(
                    chats = app.recentChats, project = { app.workspace(it)?.displayName },
                    onOpen = { id -> close(); app.requestedThreadId = id },
                    onNewChat = newChat, onClose = close,
                    modifier = Modifier.statusBarsPadding().padding(horizontal = 16.dp).padding(top = 72.dp),
                )
            }
        }
    }
}

/** Isolated leaf composable for the herdr blocked badge so [ThreadsView] does
 *  not recompose on every `/ws/herdr` snapshot tick. */
@Composable
private fun HerdrBlockedDot(app: AppModel, modifier: Modifier = Modifier) {
    if (app.anyAgentBlocked) {
        Box(modifier.size(7.dp).clip(CircleShape).background(Theme.Status.waiting))
    }
}

/** What a row's long-press menu and swipes do. */
@androidx.compose.runtime.Stable
internal class RowActions(
    val app: AppModel,
    val open: (ChatThread) -> Unit,
    val rename: (ChatThread) -> Unit,
    val copyReference: (ChatThread) -> Unit,
    /** Whether the list is in GTD layout (shows Set Status submenu). */
    val gtdLayout: Boolean = false,
    /** Whether the list is in Smart Classification layout (shows Smart Category submenu). */
    val smartLayout: Boolean = false,
    /** Select mode: the chats picked, null when it is off (ThreadPickBar). */
    val picking: Set<String>? = null,
    val picked: PickActions? = null,
    /** Starts select mode with a chat, or flips a chat in it. */
    val pick: ((String) -> Unit)? = null,
    /** Which Leads have their chats folded under them; null where rows do not nest. */
    val leadFold: LeadFold? = null,
)

@Stable
internal class PickActions(private val app: AppModel, private val leave: () -> Unit) {
    fun allFavorited(ts: List<ChatThread>) = ts.isNotEmpty() && ts.all { app.isFavorited(it) }
    fun canArchive(ts: List<ChatThread>) = app.status.isOnline && ts.any { app.canArchive(it) }
    fun favorite(ts: List<ChatThread>) {
        Haptics.selection(); leave()
        val all = allFavorited(ts)
        app.scope.launch { for (t in ts) if (app.isFavorited(t) == all) app.toggleFavorite(t) }
    }
    fun archive(ts: List<ChatThread>) {
        Haptics.selection(); leave()
        app.scope.launch { app.archiveThreads(ts.mapTo(HashSet()) { it.id }) }
    }
    fun delete(ts: List<ChatThread>) {
        Haptics.impact(Haptics.Impact.Medium); leave()
        app.undoDelete.delete(ts.mapTo(LinkedHashSet()) { it.id })
    }
    fun menu(ts: List<ChatThread>): List<MenuItem> {
        val all = allFavorited(ts)
        return listOf(
            MenuItem(if (all) "Unfavorite" else "Favorite", if (all) "star.slash" else "star") { favorite(ts) },
            MenuItem("Archive", "archivebox", enabled = canArchive(ts)) { archive(ts) },
            MenuItem("Delete", "trash", destructive = true) { delete(ts) },
        )
    }
}

/** A Lead's chats folded under it in the list: the computer's
 *  ui.foldLeadThreads by default, a tap on a Lead's chevron flips that
 *  one until the app quits (the desktop's lead_nest.go). */
@Stable
internal class LeadFold(private val app: AppModel) {
    var flips by mutableStateOf(mapOf<String, Boolean>()); private set
    fun folded(id: String, isLead: Boolean): Boolean = flips[id] ?: (isLead && app.foldLeadThreads)
    fun flip(id: String, isLead: Boolean) { flips = flips + (id to !folded(id, isLead)) }
}

/** A label's "#rrggbb" (as the desktop stores it), or null. */
internal fun labelColor(hex: String): Color? {
    val h = hex.trim().removePrefix("#")
    if (h.length != 6) return null
    val v = h.toLongOrNull(16) ?: return null
    return Color(0xFF000000 or v)
}

/** On a Lead's row: how many chats it holds, and a chevron that folds them
 *  under it or lets them out. Down while folded, up while open. */
@Composable
internal fun LeadFoldToggle(kids: Int, folded: Boolean, onClick: () -> Unit) {
    val angle by animateFloatAsState(if (folded) 0f else 180f, Motion.snappy(), label = "lead-fold")
    Row(
        Modifier.clip(RoundedCornerShape(50)).background(Sys.fill)
            .clickable(onClickLabel = if (folded) "Show its threads" else "Hide its threads") { Haptics.selection(); onClick() }
            .padding(horizontal = 8.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        T(java.text.NumberFormat.getIntegerInstance().format(kids), IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary)
        Spacer(Modifier.width(4.dp))
        Box(Modifier.rotate(angle), contentAlignment = Alignment.Center) { Sym("chevron.down", 10.dp, Theme.Text.secondary) }
    }
}

/** A chat on a page of its own (Archived, Background sessions). */
@Composable
internal fun ThreadListRow(t: ChatThread, project: String?, first: Boolean, a: RowActions) {
    val app = a.app
    val text = @Composable {
        ThreadRow(t, project, app.pendingFavorites[t.id], false, me.yetone.alma.chat.ComposerDrafts.hasDraft(app.pairing?.id, t.id), working = app.isThreadWorking(t), waiting = app.waitingKind(t.id))
    }
    ChatRowFrame(t, unread = false, a, Theme.Surface.background, preview = {
        // The row itself, drawn again on its own background.
        Row(Modifier.fillMaxSize().padding(horizontal = gutter), verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.weight(1f)) { text() }
            Spacer(Modifier.width(12.dp))
            DisclosureChevron()
        }
    }) { menu ->
        Box(Modifier.background(Theme.Surface.background)) {
            IosRow(
                Modifier.beforeTap { app.ready(t.id) },
                onClick = { a.open(t) },
                onLongClick = menu,
                separator = false,
                contentPadding = PaddingValues(horizontal = gutter, vertical = 9.dp),
            ) {
                Box(Modifier.weight(1f)) { text() }
                Spacer(Modifier.width(12.dp))
                DisclosureChevron()
            }
            if (!first) ListSeparator(Modifier.padding(horizontal = gutter).align(Alignment.TopStart))
        }
    }
}

/** The bots' pages over the list: the directory, New Bot over it, or New
 *  Room alone. */
private data class BotsSheet(val newRoom: Boolean = false, val withBot: String? = null, val newBot: Boolean = false)

/** The day, kept while the list is up: midnight and a change of the phone's
 *  zone or language are told by the system. */
@Composable
private fun rememberListClock(): ListClock {
    val context = LocalContext.current
    val lang = me.yetone.alma.support.L10n.lang
    fun now(): ListClock {
        val system = java.util.Locale.getDefault()
        // The UI's language can be another than the phone's.
        val locale = when {
            lang == system.language && (lang != "zh" || me.yetone.alma.support.L10n.isTraditional(system) == me.yetone.alma.support.L10n.traditional) -> system
            lang == "zh" -> me.yetone.alma.support.L10n.chineseLocale
            lang == "ko" -> java.util.Locale.KOREA
            else -> if (system.language == "zh" || system.language == "ko") java.util.Locale.ENGLISH else system
        }
        val zone = java.time.ZoneId.systemDefault()
        return ListClock(java.time.LocalDate.now(zone), zone, locale, android.text.format.DateFormat.is24HourFormat(context))
    }
    var clock by remember(me.yetone.alma.support.L10n.choice) { mutableStateOf(now()) }
    DisposableEffect(context, lang) {
        val receiver = object : android.content.BroadcastReceiver() {
            override fun onReceive(c: Context, i: android.content.Intent) { clock = now() }
        }
        val filter = android.content.IntentFilter().apply {
            // The minute tick reaches the app only while it is on screen;
            // an equal clock redraws nothing.
            addAction(android.content.Intent.ACTION_TIME_TICK)
            addAction(android.content.Intent.ACTION_TIME_CHANGED)
            addAction(android.content.Intent.ACTION_TIMEZONE_CHANGED)
        }
        androidx.core.content.ContextCompat.registerReceiver(context, receiver, filter, androidx.core.content.ContextCompat.RECEIVER_NOT_EXPORTED)
        onDispose { context.unregisterReceiver(receiver) }
    }
    androidx.lifecycle.compose.LifecycleResumeEffect(lang) { clock = now(); onPauseOrDispose { } }
    return clock
}

/** Where each layout was left, for the one list they share. The faces above
 *  the titles stay put on a switch; a list scrolled past them comes back to
 *  the chat it was left at (Discord: Been), never above its own titles. */
internal class ListPlaces {
    private val left = HashMap<ThreadsLayout, Pair<Int, Int>>()
    /** The last switch put the list where it is, and nobody has scrolled
     *  since: up to the faces least of all, however short the list is. */
    private var rested = false

    fun scrolled() { rested = false }

    /** [above]: how many items stand before the titles in the list. */
    fun switch(from: ThreadsLayout, to: ThreadsLayout, list: androidx.compose.foundation.lazy.LazyListState, above: Int) {
        val at = list.firstVisibleItemIndex to list.firstVisibleItemScrollOffset
        val next = next(from, to, at, above)
        // Asked for by its number: the list would follow the row it had on
        // top, and find it nowhere.
        list.requestScrollToItem(next.first, next.second)
    }

    /** The place to go to: an item and how far it is scrolled off. */
    fun next(from: ThreadsLayout, to: ThreadsLayout, at: Pair<Int, Int>, above: Int): Pair<Int, Int> {
        if (!rested) left[from] = at
        if (above > 0 && at.first < above && !rested) return at
        rested = true
        val top = above to 0
        return left[to]?.takeIf { it.first >= above } ?: top
    }
}

/** One line each at SF's own height (1.193em), the same for every script. */
private val RowTitle get() = IosFont.body.medium.pitch((17 * 1.193f).sp)
private val RowTitleUnread get() = IosFont.body.semibold.pitch((17 * 1.193f).sp)
private val RowSubtitle get() = IosFont.subheadline.pitch((15 * 1.193f).sp)

@Composable
fun ThreadRow(
    thread: ChatThread,
    project: String? = null,
    favoritePending: Boolean? = null,
    unread: Boolean = false,
    hasDraft: Boolean = false,
    working: Boolean = thread.isGenerating,
    waiting: me.yetone.alma.app.ThreadWaitingKind? = null,
) {
    // A reply waiting under New Replies: its title bolder, a dot at the end.
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.weight(1f)) { ThreadRowText(thread, project, favoritePending, unread, hasDraft, working, waiting) }
        if (waiting != null) {
            Spacer(Modifier.width(12.dp))
            val label = me.yetone.alma.support.L10n.tr(if (waiting == me.yetone.alma.app.ThreadWaitingKind.Approval) "Needs approval" else "Waiting for answer")
            Box(Modifier.size(9.dp).clip(CircleShape).background(Theme.Status.waiting).semantics { contentDescription = label })
        } else if (unread) {
            Spacer(Modifier.width(12.dp))
            val label = me.yetone.alma.support.L10n.tr("Unread")
            Box(Modifier.size(9.dp).clip(CircleShape).background(Theme.accent).semantics { contentDescription = label })
        }
    }
}

@Composable
private fun ThreadRowText(
    thread: ChatThread,
    project: String?,
    favoritePending: Boolean?,
    unread: Boolean,
    hasDraft: Boolean,
    working: Boolean,
    waiting: me.yetone.alma.app.ThreadWaitingKind?,
) {
    // iOS (equal-size shots): a 63.3pt row whatever the script, the subtitle's ink 24pt
    // under the title's. The lines are pitched, not trimmed: a trimmed line takes the
    // fallback font's height, so a Chinese title made its row 1.7pt taller than "New chat".
    Column(Modifier.fillMaxWidth().padding(top = 3.1.dp, bottom = 1.4.dp), verticalArrangement = Arrangement.spacedBy(2.5.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
            // A star on its way to the Mac is outlined until it lands (2c4d750b).
            when {
                favoritePending == true -> Sym("star", IosFont.caption2, Theme.Status.star)
                favoritePending == null && thread.isFavorited -> Sym("star.fill", IosFont.caption2, Theme.Status.star)
            }
            T(thread.displayTitle, if (unread || waiting != null) RowTitleUnread else RowTitle, Theme.Text.primary, maxLines = 1)
        }
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
            val secondary = Sys.secondaryLabel
            if (project != null) {
                T(project, RowSubtitle, secondary, maxLines = 1, modifier = Modifier.weight(1f, fill = false))
                T("·", RowSubtitle, secondary)
            }
            when {
                waiting != null -> {
                    Sym(if (waiting == me.yetone.alma.app.ThreadWaitingKind.Approval) "hand.raised.fill" else "exclamationmark.circle.fill", IosFont.caption2, Theme.Status.waiting)
                    T(if (waiting == me.yetone.alma.app.ThreadWaitingKind.Approval) "Needs approval" else "Waiting for answer", RowSubtitle, Theme.Status.waiting, maxLines = 1)
                }
                working -> {
                    GeneratingDot()
                    T("Working…", RowSubtitle, Theme.accent, maxLines = 1)
                }
                else -> {
                    T(relative(thread.updatedAt.toEpochMilli()), RowSubtitle, secondary, maxLines = 1)
                }
            }
            if (hasDraft) {
                T("·", RowSubtitle, secondary)
                Row(horizontalArrangement = Arrangement.spacedBy(3.dp), verticalAlignment = Alignment.CenterVertically) {
                    Sym("pencil", IosFont.caption2, Theme.Text.secondary)
                    T("Draft", RowSubtitle, Theme.Text.secondary, maxLines = 1)
                }
            }
        }
    }
}

/**
 * `Text(date, format: .relative(presentation: .named))`, as Foundation does
 * it: the largest non-zero calendar component between now and the date
 * (year, month, week, day, hour, minute, second), rounded to the nearest
 * whole unit, formatted by ICU with its
 * named forms ("yesterday", "last month", "now").
 */
fun relative(ms: Long): String {
    val zone = java.time.ZoneId.systemDefault()
    val now = java.time.ZonedDateTime.now(zone)
    val date = java.time.Instant.ofEpochMilli(ms).atZone(zone)
    val units = listOf(
        java.time.temporal.ChronoUnit.YEARS to android.icu.text.RelativeDateTimeFormatter.RelativeDateTimeUnit.YEAR,
        java.time.temporal.ChronoUnit.MONTHS to android.icu.text.RelativeDateTimeFormatter.RelativeDateTimeUnit.MONTH,
        java.time.temporal.ChronoUnit.WEEKS to android.icu.text.RelativeDateTimeFormatter.RelativeDateTimeUnit.WEEK,
        java.time.temporal.ChronoUnit.DAYS to android.icu.text.RelativeDateTimeFormatter.RelativeDateTimeUnit.DAY,
        java.time.temporal.ChronoUnit.HOURS to android.icu.text.RelativeDateTimeFormatter.RelativeDateTimeUnit.HOUR,
        java.time.temporal.ChronoUnit.MINUTES to android.icu.text.RelativeDateTimeFormatter.RelativeDateTimeUnit.MINUTE,
    )
    val fmt = relativeFormatter(java.util.Locale.getDefault())
    // The value of `date` in one unit. Day-or-larger units count calendar
    // days, as Foundation does: 4 days 11 hours back across 5 midnights
    // reads "5 days ago". The value is rounded to the nearest whole unit
    // (7 months 22 days reads "8 months ago").
    fun value(chrono: java.time.temporal.ChronoUnit): Long {
        val (a, b) = if (chrono.duration >= java.time.temporal.ChronoUnit.DAYS.duration)
            now.truncatedTo(java.time.temporal.ChronoUnit.DAYS) to date.truncatedTo(java.time.temporal.ChronoUnit.DAYS)
        else now to date
        var n = chrono.between(a, b)
        if (n == 0L) n = if (date.isBefore(now)) -1L else 1L
        val step = if (n > 0) 1L else -1L
        val at = a.plus(n, chrono)
        val next = a.plus(n + step, chrono)
        val rest = java.time.Duration.between(at, b).abs()
        if (rest.multipliedBy(2) >= java.time.Duration.between(at, next).abs()) n += step
        return n
    }
    for ((i, pair) in units.withIndex()) {
        val (chrono, unit) = pair
        // The unit is picked from the elapsed wall-clock time (22h50m reads
        // "23 hours ago")...
        if (chrono.between(now, date) == 0L) continue
        val n = value(chrono)
        // ...but a value that rounds into the next unit up moves there:
        // 24h32m back over the DST fall-back night (23h32m on the clock)
        // rounds to 25 hours, which crosses a day, so it reads "yesterday",
        // while 24h29m still reads "24 hours ago".
        if (i > 0) {
            val (bigger, biggerUnit) = units[i - 1]
            if (bigger.between(now, now.plus(n, chrono)) != 0L) return fmt.format(value(bigger).toDouble(), biggerUnit)
        }
        return fmt.format(n.toDouble(), unit)
    }
    return fmt.format(java.time.temporal.ChronoUnit.SECONDS.between(now, date).toDouble(), android.icu.text.RelativeDateTimeFormatter.RelativeDateTimeUnit.SECOND)
}

/** One formatter per locale: every visible row asks for one on each recomposition. */
@Volatile private var relativeFmt: Pair<java.util.Locale, android.icu.text.RelativeDateTimeFormatter>? = null

private fun relativeFormatter(locale: java.util.Locale): android.icu.text.RelativeDateTimeFormatter =
    relativeFmt?.takeIf { it.first == locale }?.second
        ?: android.icu.text.RelativeDateTimeFormatter.getInstance(locale).also { relativeFmt = locale to it }

@Composable
fun GeneratingDot() {
    // Breathes in the layer, not in composition: a row "Working…" for an
    // hour must not re-run the row every frame.
    BreathingDot(Theme.accent, 7.dp, breathing = true)
}

/** A NavGroupIcon whose glyph is drawn by the caller (a badge over it, or an image). */
@Composable
private fun ToolbarButton(
    enabled: Boolean = true,
    width: Dp = 52.dp,
    contentDescription: String? = null,
    onClick: () -> Unit,
    content: @Composable (Color) -> Unit,
) {
    Box(
        Modifier.size(width = width, height = 44.dp).pressable(enabled) { onClick() }
            .then(if (contentDescription != null) Modifier.semantics { this.contentDescription = contentDescription } else Modifier),
        contentAlignment = Alignment.Center,
    ) { content(if (enabled) Theme.Text.primary else Sys.tertiaryLabel) }
}

/** The computer's screen from the chats list: only ever full screen, its
 *  close back to the list (as `ComputerSheet` on iOS). */
@Composable
private fun ComputerSheet(live: ScreenLiveModel, done: () -> Unit) {
    me.yetone.alma.design.FullScreenCover(visible = true, onDismiss = done, darkTop = true, darkBottom = false) {
        ScreenLiveView(live = live, onClose = done)
    }
}

/**
 * The iPad's NavigationSplitView: the list (or, over the agents, their own
 * list) in a column of its own, the open page beside it with the pages
 * stacked over that one. `path` stays the phone's: `[page, …]`, or
 * `[agents, page, …]`.
 */
@Composable
private fun SplitHome(
    app: AppModel,
    path: NavPath,
    list: @Composable () -> Unit,
    page: @Composable (String) -> Unit,
    putAway: Boolean,
    onPutAway: (Boolean) -> Unit,
) {
    val inAgents = path.ids.firstOrNull() == AgentRoute.HOME
    val keep = if (inAgents) 2 else 1
    val open = path.ids.getOrNull(keep - 1)
    androidx.activity.compose.BackHandler(enabled = inAgents && path.ids.size == 1) { path.set(emptyList()) }
    // A foldable open like a book: the list fills the left panel and the
    // page the right, the crease between them rather than across a chat.
    val fold = me.yetone.alma.support.LocalFold.current?.takeIf { it.book }
    var originX by remember { mutableFloatStateOf(0f) }
    val density = LocalDensity.current
    BoxWithConstraints(
        Modifier.fillMaxSize().background(Theme.Surface.background)
            .then(if (fold != null) Modifier.onGloballyPositioned { originX = it.positionInWindow().x } else Modifier),
    ) {
        val crease = fold?.let { with(density) { (it.bounds.left - originX).toDp() to it.bounds.width.toDp() } }
            ?.takeIf { (left, _) -> left > 200.dp && left < maxWidth - 200.dp }
        val listWidth = crease?.let { it.first - 8.dp } ?: if (maxWidth < 820.dp) maxOf(260.dp, maxWidth * 0.4f) else 340.dp
        // Put away, the panel narrows to nothing (with its 8dp of outer
        // margins) and the page takes the window. The crease stays where it
        // is: a folded book keeps its two panels whether the list shows or not.
        // With no page beside it there is nothing to look at instead, so the
        // list stays (and its toggle does not show).
        val hidden = splitListHidden(putAway, open != null)
        val shown by animateDpAsState(if (hidden) 0.dp else listWidth, Motion.settle(), label = "sidebar-width")
        val edge by animateDpAsState(if (hidden) 0.dp else 8.dp, Motion.settle(), label = "sidebar-margin")
        Row(Modifier.fillMaxSize()) {
            // The panel keeps its laid-out width inside; only its box narrows,
            // so the list does not reflow while it slides away.
            Box(Modifier.width(shown).fillMaxHeight().clipToBounds()) {
                Panel(app, path, open, list, listWidth, onPutAway)
            }
            Spacer(Modifier.width(edge + (crease?.second ?: 0.dp)))
            Box(Modifier.weight(1f).fillMaxHeight()) {
                if (open != null) {
                    // A new chat's page gives its place to the chat: both are
                    // drawn meanwhile (NavPath.handOver).
                    val handing = path.handOver?.takeIf { path.ids.size == keep }
                    LaunchedEffect(handing) { handing?.run(path) }
                    HandOver.layers(listOf(open), handing).forEach { id ->
                        key(id) {
                            val detail = remember(path, keep) { SubPath(path, keep) }
                            val leaving = id != open
                            // The page's own bar draws the way back to a put-away list.
                            CompositionLocalProvider(
                                LocalSplitSidebar provides SplitSidebar(hidden) { onPutAway(!putAway) },
                                LocalLayerActive provides (LocalLayerActive.current && !leaving),
                            ) {
                                Box(Modifier.fillMaxSize().graphicsLayer { alpha = if (leaving || handing?.to != id) 1f else handing.shown.value }) {
                                    NavStack(detail, root = { page(id) }, page = page)
                                }
                            }
                        }
                    }
                } else if (inAgents) {
                    NothingOpen("No agent open", null, "Pick a chat on the left.")
                } else {
                    NothingOpen("No chat open", "bubble.left.and.text.bubble.right", "Pick a chat, or start a new one.")
                }
            }
        }
    }
}

/**
 * iPadOS 26's sidebar: the list (or the agents' own list) as a panel inset
 * from the window's edges, from just under the window's top (the pages
 * inside keep their own room for the status bar) to just above its foot.
 */
@Composable
private fun Panel(
    app: AppModel,
    path: NavPath,
    open: String?,
    list: @Composable () -> Unit,
    listWidth: Dp,
    onPutAway: (Boolean) -> Unit,
) {
    val inAgents = path.ids.firstOrNull() == AgentRoute.HOME
    Box(
        Modifier.width(listWidth).fillMaxHeight()
            .navigationBarsPadding()
            .padding(start = 8.dp, top = 8.dp, bottom = 8.dp)
            .lift(6.dp, RoundedCornerShape(26.dp), ambientColor = Color.Black.copy(alpha = 0.08f), spotColor = Color.Black.copy(alpha = 0.08f))
            .clip(RoundedCornerShape(26.dp))
            .background(Theme.Surface.grouped),
    ) {
        if (inAgents) {
            val sidebar = remember(path) { SidebarPath(path, listOf(AgentRoute.HOME)) { path.set(emptyList()) } }
            CompositionLocalProvider(
                LocalNav provides sidebar,
                // As the chats' list: with a page beside it, its bar puts it away.
                LocalSplitSidebar provides if (open != null) SplitSidebar(false, list = true) { onPutAway(true) } else null,
            ) { AgentRoute.Page(app, AgentRoute.HOME) }
        } else {
            val sidebar = remember(path) { SidebarPath(path, emptyList()) {} }
            CompositionLocalProvider(
                LocalNav provides sidebar, LocalSidebarSelection provides open,
                LocalInSidebar provides true,
                // Only with a page beside it is there anything to give the
                // room to; alone, the list's bar keeps its buttons.
                LocalSplitSidebar provides if (open != null) SplitSidebar(false, list = true) { onPutAway(true) } else null,
            ) { list() }
        }
    }
}

/** The row open beside the list, highlighted in it (null on a phone). */
internal val LocalSidebarSelection = staticCompositionLocalOf<String?> { null }
/** The list stands in an iPad-style sidebar panel. */
private val LocalInSidebar = staticCompositionLocalOf { false }

/** ContentUnavailableView: the empty page column. */
@Composable
private fun NothingOpen(title: String, symbol: String?, description: String) {
    Box(Modifier.fillMaxSize().background(Theme.Surface.background), contentAlignment = Alignment.Center) {
        if (symbol != null) {
            ContentUnavailable(title, symbol, description)
        } else {
            // The herdr mark stands where a symbol would.
            Column(horizontalAlignment = Alignment.CenterHorizontally) {
                androidx.compose.foundation.Image(
                    androidx.compose.ui.res.painterResource(me.yetone.alma.R.drawable.herdr_mark), null, Modifier.size(48.dp),
                    colorFilter = androidx.compose.ui.graphics.ColorFilter.tint(Sys.secondaryLabel),
                )
                Spacer(Modifier.height(12.dp))
                ContentUnavailable(title, null, description)
            }
        }
    }
}


/**
 * The search field floats along the bottom of the list, in reach of the
 * thumb and out of the way of the list's buttons up top. It lets go of the
 * keyboard when the list scrolls, on search, Esc, its button, or when a chat
 * is picked. Port of iOS ListSearch.
 */
@Composable
private fun ListSearchBar(
    query: String, onChange: (String) -> Unit, openPage: String?, onFocus: (Boolean) -> Unit, modifier: Modifier,
    /** Ctrl+F asked for the field; taken once it has focus. */
    focusPending: Boolean = false, onFocusTaken: () -> Unit = {},
    trailing: (@Composable () -> Unit)? = null,
) {
    var focused by remember { mutableStateOf(false) }
    val focus = androidx.compose.ui.platform.LocalFocusManager.current
    val requester = remember { androidx.compose.ui.focus.FocusRequester() }
    LaunchedEffect(focusPending) {
        if (!focusPending) return@LaunchedEffect
        // A page that was just swapped in lays out first.
        androidx.compose.runtime.withFrameNanos { }
        runCatching { requester.requestFocus() }
        onFocusTaken()
    }
    LaunchedEffect(openPage) { if (focused) focus.clearFocus() }
    Row(
        // The panel already stands clear of the system's bar: as far from its
        // foot as from its sides.
        modifier.fillMaxWidth()
            .windowInsetsPadding(androidx.compose.foundation.layout.WindowInsets.ime)
            .padding(horizontal = 16.dp).padding(top = 8.dp, bottom = 16.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        SearchField(query, onChange, hidesKeyboard = true, onFocus = { focused = it; onFocus(it) }, modifier = Modifier.weight(1f), focusRequester = requester)
        // While typing the field's own button (hide the keyboard) stands there.
        if (trailing != null && !focused) {
            Spacer(Modifier.width(8.dp))
            androidx.compose.runtime.CompositionLocalProvider(LocalToolbarGlass provides true) { trailing() }
        }
    }
}

/** The stack the herdr button opens. On a phone whose home is Alma's
 *  conversation the chat list is a page over it: herdr goes over the list,
 *  so Back returns there, not to home (Discord: tangcuyu). Elsewhere the
 *  list is the root and herdr takes the stack. */
internal fun agentsPath(ids: List<String>, overList: Boolean): List<String> {
    val list = me.yetone.alma.personal.PersonalRoute.THREADS
    return if (overList && ids.firstOrNull() == list) listOf(list, AgentRoute.HOME) else listOf(AgentRoute.HOME)
}


/**
 * The Mac's workspaces, All first, in a strip that scrolls sideways: a tap
 * keeps the Projects list to that workspace's projects. Port of iOS
 * ThreadsView.spaceStrip.
 */
@Composable
private fun SpaceStrip(spaces: List<me.yetone.alma.networking.SidebarSpace>, picked: String, gutter: Dp, pick: (String) -> Unit) {
    val scroll = androidx.compose.foundation.rememberScrollState()
    Row(
        Modifier.fillMaxWidth().padding(bottom = 6.dp).height(30.dp)
            .horizontalScroll(scroll).padding(horizontal = gutter)
            .semantics { contentDescription = "threadsSpaces" },
        horizontalArrangement = Arrangement.spacedBy(18.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        (listOf("" to me.yetone.alma.support.L10n.tr("All")) + spaces.map { it.id to it.name.ifEmpty { me.yetone.alma.support.L10n.tr("Workspace") } }).forEach { (id, title) ->
            val on = id == picked
            Column(
                Modifier.clickable(interactionSource = null, indication = null) { if (!on) pick(id) }.padding(vertical = 5.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Text(title, style = IosFont.subheadline, fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal,
                    color = if (on) Theme.Text.primary else Theme.Text.secondary, maxLines = 1)
                Box(Modifier.padding(top = 2.dp).height(2.dp).width(if (on) 16.dp else 0.dp).clip(CircleShape).background(Theme.Text.primary))
            }
        }
    }
}

/** A sideways swipe to the right, begun clear of the left back edge and
 *  not taken by anything under it (a code block scrolling sideways, a
 *  selection handle), calls [open] once. */
@Composable
private fun Modifier.swipeRightOpens(open: () -> Unit): Modifier {
    val density = LocalDensity.current
    val edge = with(density) { 32.dp.toPx() }
    val distance = with(density) { 64.dp.toPx() }
    val latest by androidx.compose.runtime.rememberUpdatedState(open)
    return this.then(Modifier.pointerInput(Unit) {
        val slop = viewConfiguration.touchSlop
        awaitEachGesture {
            val down = awaitFirstDown(requireUnconsumed = false)
            if (down.position.x < edge) return@awaitEachGesture
            var dx = 0f
            var dy = 0f
            while (true) {
                val c = awaitPointerEvent().changes.firstOrNull { it.id == down.id } ?: return@awaitEachGesture
                if (!c.pressed || c.isConsumed) return@awaitEachGesture
                val d = c.positionChange()
                dx += d.x; dy += d.y
                if (kotlin.math.abs(dy) > slop && kotlin.math.abs(dx) < 2 * kotlin.math.abs(dy)) return@awaitEachGesture
                if (dx < -slop) return@awaitEachGesture
                if (dx > distance && dx > 2 * kotlin.math.abs(dy)) {
                    c.consume()
                    Haptics.selection()
                    latest()
                    return@awaitEachGesture
                }
            }
        }
    })
}
