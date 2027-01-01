// One pane: its chat when the agent keeps a transcript Alma can read, its
// screen otherwise. One button flips between the two.
// Port of Agents/AgentPaneView.swift.

package me.yetone.alma.agents

import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.foundation.layout.PaddingValues
import me.yetone.alma.chat.Christmas
import me.yetone.alma.chat.ChristmasGreetingStocking
import me.yetone.alma.chat.ChristmasSnow
import me.yetone.alma.chat.holdToTalkZone
import android.graphics.Bitmap
import android.graphics.ImageDecoder
import android.net.Uri
import android.provider.OpenableColumns
import android.webkit.MimeTypeMap
import androidx.activity.compose.BackHandler
import androidx.lifecycle.repeatOnLifecycle
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.*
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.waitForUpOrCancellation
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.DragInteraction
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalClipboardManager
import me.yetone.alma.design.Ambient
import me.yetone.alma.design.ambientLoop
import me.yetone.alma.design.impactFrame
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.foundation.gestures.animateScrollBy
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.ui.draw.scale
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.focusTarget
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isMetaPressed
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.layout.layout
import androidx.compose.ui.composed
import androidx.compose.ui.unit.constrainHeight
import androidx.compose.ui.unit.offset
import androidx.compose.ui.layout.onPlaced
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInParent
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.settings.Feature
import me.yetone.alma.settings.shows
import me.yetone.alma.artifacts.Dictation
import me.yetone.alma.artifacts.DictationPill
import me.yetone.alma.artifacts.DictateButton
import me.yetone.alma.artifacts.ScreenLiveModel
import me.yetone.alma.artifacts.rememberDictationStarter
import me.yetone.alma.artifacts.ScreenLiveView
import me.yetone.alma.chat.ImageLightboxView
import me.yetone.alma.chat.Lightbox
import me.yetone.alma.chat.shimmer
import me.yetone.alma.chat.LocalLightbox
import me.yetone.alma.design.*
import me.yetone.alma.design.rememberAmbient
import me.yetone.alma.design.rememberSheetState
import me.yetone.alma.design.SettledPart
import me.yetone.alma.design.settlesHeight
import me.yetone.alma.personal.personalGlass
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import androidx.compose.ui.layout.layoutId
import me.yetone.alma.chat.ComposerBarLayout
import me.yetone.alma.chat.ComposerHistory
import me.yetone.alma.chat.ComposerMarks
import me.yetone.alma.chat.ComposerMoreButton
import me.yetone.alma.chat.ComposerTools
import me.yetone.alma.chat.FieldSelection
import me.yetone.alma.chat.PickerRow
import me.yetone.alma.chat.PickerSectionHeader
import me.yetone.alma.chat.PromptInfo
import me.yetone.alma.chat.aboveTools
import me.yetone.alma.chat.historySwipe
import me.yetone.alma.chat.LocalSideChatDoor
import me.yetone.alma.chat.ReplyStrip
import me.yetone.alma.chat.ReplyTo
import me.yetone.alma.chat.SideAgent
import me.yetone.alma.chat.sideAsk
import me.yetone.alma.chat.SideChat
import me.yetone.alma.chat.SideChatDoor
import me.yetone.alma.chat.SideChatSheet
import me.yetone.alma.chat.of
import me.yetone.alma.chat.rememberSideChatDoor
import me.yetone.alma.chat.takesSideChat
import me.yetone.alma.markdown.LinkedText
import me.yetone.alma.markdown.LocalTextMarker
import me.yetone.alma.markdown.TextMarker
import me.yetone.alma.support.L10n
import java.io.ByteArrayOutputStream
import java.nio.ByteBuffer
import java.util.UUID
import kotlin.math.abs

/** The pane's workspace as the title shows it: its name after its mark
 *  (iOS: `AgentPaneView.Space`). */
internal data class PaneSpace(
    val title: String,
    /** The project's own logo, as this computer's Alma found it. */
    val icon: androidx.compose.ui.graphics.ImageBitmap?,
    val letter: String,
) {
    companion object {
        fun of(ws: HerdrWorkspace, icons: Map<String, androidx.compose.ui.graphics.ImageBitmap>) =
            PaneSpace(ws.title, ws.ids.firstNotNullOfOrNull { icons[it] }, spaceLetter(ws.label))
    }
}

/** A pane's part of herdr's state that its page shows. */
private data class PaneHere(
    val pane: HerdrPane, val name: String, val workspace: PaneSpace?,
    /** The other computer the pane runs on (HerdrWorkspace.machine): its files go there and its pictures are read there (postmortem/798). */
    val machine: String?,
)

@Composable
fun AgentPaneView(paneID: String) {
    val app = LocalApp.current ?: return
    val nav = LocalNav.current
    var mode by androidx.compose.runtime.saveable.rememberSaveable { mutableStateOf<AgentPaneMode?>(null) }
    /** Images in the chat open here, full screen, to zoom and pan. */
    val lightbox = remember { Lightbox() }
    /** The Mac's whole desktop, driven from the phone, as in Alma's own
     *  workspace sheet. Set while the sheet is up; it holds a socket only
     *  while shown. */
    /** The computer the pane is on: null for the one on screen. */
    val computer = LocalHerdrComputer.current
    val subagentRoute = me.yetone.alma.threads.NavRestore.paneRoute(computer, paneID)
    val restoredSubagent = remember(subagentRoute) { app.consumeSubagentRestore(subagentRoute) }
    var subagentsShown by androidx.compose.runtime.saveable.rememberSaveable {
        mutableStateOf(me.yetone.alma.support.DevFlags.env("ALMA_DEV_SUBAGENTS_OPEN") == "1")
    }
    var openSubagentId by androidx.compose.runtime.saveable.rememberSaveable { mutableStateOf(restoredSubagent?.id) }
    var subagentStateTouched by remember { mutableStateOf(false) }
    LaunchedEffect(openSubagentId, subagentRoute) {
        if (me.yetone.alma.support.DevFlags.isDevLaunch) return@LaunchedEffect
        val id = openSubagentId
        if (id == null && !subagentStateTouched) return@LaunchedEffect
        subagentStateTouched = true
        if (id != null) me.yetone.alma.threads.NavRestore.saveSubagent(app.pairing?.id, subagentRoute, list = false, id = id)
        else me.yetone.alma.threads.NavRestore.clearSubagentIfRoute(app.pairing?.id, subagentRoute)
    }
    val setOpenSubagentId = remember { { id: String? -> openSubagentId = id } }
    var desktop by remember { mutableStateOf<ScreenLiveModel?>(null) }
    /** The link the desktop sheet came up to show, opened in the computer's browser. */
    var desktopLink by remember { mutableStateOf<String?>(null) }
    var linkError by remember { mutableStateOf<String?>(null) }
    /** The computer's simulators: the picker, then the picked one full screen. */
    val simulators = rememberSimulatorLaunch()
    /** The pane's working folder, browsed read-only. */
    /** The dock: the folder's files, the chat's changes, git, shells and outputs. */
    var dock by remember { mutableStateOf<AgentDockModel?>(null) }
    var dockTab by remember { mutableStateOf(AgentDockTab.Files) }
    /** A passage picked in Files, on its way to the chat's composer. */
    var fileQuote by remember { mutableStateOf<AgentFileQuote?>(null) }
    /** What a side chat about this session brought back, on its way there too. */
    var sideBack by remember { mutableStateOf<AgentQuote?>(null) }
    var titleMenu by remember { mutableStateOf(false) }
    var moreMenu by remember { mutableStateOf(false) }
    // The screen's text to select from (Discord: tangcuyu): with the keyboard
    // up a hold is the arrow keys, so More reaches it either way.
    var screenText by remember { mutableStateOf<String?>(null) }
    /** The Hand off dialog (docs/lead.md) is up. */
    var handOff by remember { mutableStateOf(false) }
    var appsMenu by remember { mutableStateOf(false) }
    /** The pull request asked about before a merge. */
    var merging by remember { mutableStateOf<PRTarget?>(null) }
    val prScope = rememberCoroutineScope()
    val uri = androidx.compose.ui.platform.LocalUriHandler.current
    /** Bumped to open the chat's find bar. */
    var findRequest by remember { mutableIntStateOf(0) }
    /** The goal and loop sheet, and its editor (AgentGoal.kt). */
    var goalSheet by remember { mutableStateOf(false) }
    var goalEditor by remember { mutableStateOf<GoalEditorRequest?>(null) }
    // The desktop sheet for a headless run, as on iOS: ALMA_DEV_SCREEN=desktop.
    LaunchedEffect(Unit) {
        if (me.yetone.alma.support.DevFlags.env("ALMA_DEV_SCREEN") == "desktop" && desktop == null) desktop = ScreenLiveModel(app, computer)
        // An annotated image handed to the field: ALMA_DEV_DRAFT=1.
        if (me.yetone.alma.support.DevFlags.env("ALMA_DEV_DRAFT") == "1" && lightbox.draft == null) {
            val bmp = android.graphics.Bitmap.createBitmap(320, 200, android.graphics.Bitmap.Config.ARGB_8888)
            bmp.eraseColor(android.graphics.Color.rgb(48, 176, 199))
            val png = java.io.ByteArrayOutputStream().also { bmp.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, it) }.toByteArray()
            lightbox.draft = Lightbox.Draft(me.yetone.alma.chat.ImageAnnotation.Result(
                png, "image/png",
                listOf(
                    me.yetone.alma.chat.ImageAnnotation.Result.Mark(1, "#FF3B30", "Make this button bigger"),
                    me.yetone.alma.chat.ImageAnnotation.Result.Mark(2, "#007AFF", ""),
                ),
                "Keep the colors",
            ))
        }
    }
    /** The pane as last seen. While the link is down, or herdr on the Mac
     *  restarts, the page keeps showing it instead of going blank. */
    var lastPane by remember { mutableStateOf<HerdrPane?>(null) }
    /** Its name and workspace as last seen, with [lastPane]. */
    var lastHere by remember { mutableStateOf<PaneHere?>(null) }
    val feed = remember(paneID) { AgentScreenFeed() }

    val agents = app.agents(computer)
    // Leads (docs/lead.md): the chat polls it; the title menu switches Lead mode.
    val lead = remember(paneID) { me.yetone.alma.lead.LeadLinksModel("herdr:" + paneID) }
    // Lead mode as last switched in the menu, until the server agrees.
    var leadOverride by remember(paneID) { mutableStateOf<Boolean?>(null) }
    // Why Lead mode couldn't switch: shown here, as the chat (and its
    // alert) may not be on screen when the terminal is.
    var leadError by remember(paneID) { mutableStateOf<String?>(null) }
    // This page's pane, its name and its workspace, picked out of herdr's
    // state. herdr's state changes about once a second while agents work
    // (another pane's turn title, its last activity…); read whole here, each
    // change recomposed this page and its chat (postmortem/381). Derived,
    // the page hears only of changes to its own part.
    val here by remember(agents, paneID) {
        derivedStateOf {
            // The logos of the pane's own computer: two computers'
            // workspaces can have the same id.
            agents?.snapshot?.let { s -> s.pane(paneID)?.let { s.workspace(it.workspaceID).let { ws -> PaneHere(it, s.name(it), ws?.let { w -> PaneSpace.of(w, agents.workspaceIcons) }, ws?.machine) } } }
        }
    }
    val live = here?.pane
    LaunchedEffect(here) { here?.let { lastPane = it.pane; lastHere = it } }
    fun shown(pane: HerdrPane): PaneHere? = here?.takeIf { it.pane.id == pane.id } ?: lastHere?.takeIf { it.pane.id == pane.id }
    // A chat a card started: its title menu opens the board.
    LaunchedEffect(app.connectionGeneration, app.boards.revision, paneID) {
        // Boards live on the computer on screen.
        if (computer == null) app.api?.let { app.boards.lookUp(it, paneID) }
    }
    val cardBoard = if (computer == null) app.boards.panes[paneID] else null

    fun held(agents: AgentsModel): HerdrPane? = if (agents.connected && agents.live && agents.herdrOnline) null else lastPane

    val pane = if (agents != null) live ?: held(agents) else null
    // A quick question beside this session (SideChatPage.kt); what it brings
    // back is quoted in the chat's composer, as a passage of a file is.
    val offersSide = pane?.takesSideChat == true && app.settings.shows(Feature.SideChat)
    val sideDoor = rememberSideChatDoor { quote, question ->
        val p = pane ?: return@rememberSideChatDoor null
        app.sideAsk(p, computer, shown(p)?.name ?: p.displayName, quote, question) { text, lastId ->
            mode = AgentPaneMode.Chat
            sideBack = AgentQuote(Cite(lastId ?: "", SideAgent.PREFIX + p.id, Cite.kept(text), "", ""), text)
        }
    }
    // Asked ahead, so the side chat opens at once.
    if (computer != null) LaunchedEffect(computer, agents?.connected, offersSide) {
        if (agents?.connected == true && offersSide) app.askRunsSideChats(computer)
    }
    // The dock on a tab, for a headless run: ALMA_DEV_DOCK=git.
    LaunchedEffect(pane != null) {
        val tab = AgentDockTab.of(me.yetone.alma.support.DevFlags.env("ALMA_DEV_DOCK")) ?: return@LaunchedEffect
        if (pane == null || dock != null || agents == null) return@LaunchedEffect
        app.backend(computer)?.let {
            dockTab = tab
            dock = AgentDockModel(paneID, pane.cwd, it, agents.chatModel(paneID))
        }
    }
    val back: @Composable RowScope.() -> Unit = {
        if (nav != null && nav.canPop) NavCircleButton("chevron.left", "Back") { nav.pop() }
        SidebarBackButton()
    }

    // herdr forgets the session for a moment while a restart has the
    // agent quit; stay on the chat through it.
    val restarting = pane != null && agents?.restarts?.get(pane.id)?.running == true
    val current = mode ?: if (pane?.opensInChat != false || restarting) AgentPaneMode.Chat else AgentPaneMode.Screen
    // The terminal's own colour runs on under the title bar.
    val screen = screenColors()
    val onScreen = agents != null && pane != null && current == AgentPaneMode.Screen
    val ground by androidx.compose.animation.animateColorAsState(
        if (onScreen) screen.background else Theme.Surface.background, Motion.snappy(), label = "pane-ground",
    )
    // Its clock reads on that colour, not on the page's. Beside the list on a
    // wide screen the bar lies over both, and stays the page's.
    val window = androidx.activity.compose.LocalActivity.current?.window
    val screenBars = onScreen && me.yetone.alma.design.LocalLayerActive.current && LocalConfiguration.current.screenWidthDp < 600
    if (screenBars && window != null) androidx.compose.runtime.DisposableEffect(window, screen.scheme) {
        me.yetone.alma.design.PageBars.ground(window, screen.scheme?.isDark)
        onDispose { me.yetone.alma.design.PageBars.ground(window, null) }
    }

    Box(Modifier.fillMaxSize().background(ground)) {
        if (agents != null && pane != null) {
            CompositionLocalProvider(LocalLightbox provides lightbox, LocalHerdrMachine provides shown(pane)?.machine) {
                // `.transition(.blurReplace)`
                AnimatedContent(
                    current,
                    transitionSpec = {
                        (fadeIn(Motion.snappy()) + scaleIn(Motion.snappy(), initialScale = 0.98f)) togetherWith fadeOut(Motion.snappy())
                    },
                    label = "pane-mode",
                ) { m ->
                    key(pane.id) {
                        when (m) {
                            AgentPaneMode.Chat -> {
                                // A tapped link opens in the phone's browser; the
                                // message's long-press menu can open it on the
                                // computer instead, where its sign-ins and its
                                // localhost are, in a sheet to drive it from here.
                                val system = androidx.compose.ui.platform.LocalUriHandler.current
                                val onComputer: (String) -> Unit = remember(system) {
                                    { uri ->
                                        Haptics.selection()
                                        val live = ScreenLiveModel(app, computer)
                                        desktopLink = uri
                                        desktop = live
                                        app.scope.launch {
                                            when (val r = live.openOnComputer(uri)) {
                                                ScreenLiveModel.OpenLinkResult.Opened -> {}
                                                // The computer's Alma is older: open it here, as before.
                                                ScreenLiveModel.OpenLinkResult.Unsupported -> {
                                                    if (desktop === live) desktop = null
                                                    runCatching { system.openUri(uri) }
                                                }
                                                is ScreenLiveModel.OpenLinkResult.Failed -> {
                                                    if (desktop === live) desktop = null
                                                    linkError = r.message
                                                }
                                            }
                                        }
                                    }
                                }
                                // A loopback address (localhost:3000) means nothing on
                                // the phone: a tap opens it on the computer.
                                // A computer without a desktop has no browser to open it in.
                                val screen = app.hasScreen(computer)
                                val uris = remember(system, onComputer, screen) {
                                    object : androidx.compose.ui.platform.UriHandler {
                                        override fun openUri(uri: String) =
                                            if (screen && me.yetone.alma.markdown.CodeUrl.isLoopback(uri)) onComputer(uri) else system.openUri(uri)
                                    }
                                }
                                androidx.compose.runtime.CompositionLocalProvider(
                                    me.yetone.alma.markdown.LocalOpenOnComputer provides onComputer.takeIf { screen },
                                    androidx.compose.ui.platform.LocalUriHandler provides uris,
                                    LocalSideChatDoor provides sideDoor.takeIf { offersSide },
                                ) {
                                    AgentChatView(
                                        app, agents, pane, lead, lightbox, findRequest, fileQuote, onFileQuote = { fileQuote = it },
                                        sideBack = sideBack, onSideBack = { sideBack = it },
                                        subagentsShown = subagentsShown,
                                        onSubagentsShown = { subagentsShown = it },
                                        openSubagentId = openSubagentId,
                                        onOpenSubagent = setOpenSubagentId,
                                        onGoalLoop = { goalSheet = true },
                                        onGoalLoopEdit = {
                                            val g = agents.goalLoops[pane.id]
                                            // A chat with a goal or loop opens its sheet; one without, the editor.
                                            if (g != null) goalSheet = true else goalEditor = GoalEditorRequest(GoalEditorMode.Goal, "")
                                        },
                                    ) { mode = AgentPaneMode.Screen }
                                }
                            }
                            AgentPaneMode.Screen -> AgentScreenView(
                                agents, pane, focusInput = mode == AgentPaneMode.Screen, feed = feed,
                                modifier = Modifier.padding(top = navBarHeight()),
                            )
                        }
                    }
                }
            }
            NavBar(
                principal = true,
                title = {
                    // Amp's capsule: the name, and under it the agent's
                    // state, its workspace and its mark, as marked tokens.
                    Box {
                        val titleItems = buildList {
                            // A card's chat leads back to its board.
                            if (cardBoard != null) addAll(boardMenuItems(cardBoard) { openBoard(nav, it) })
                            if (pane.canRestart) {
                                if (isNotEmpty()) add(MenuItem.Divider)
                                addAll(restartMenuItems(agents, pane))
                            }
                            if (pane.canSetPermission) {
                                if (isNotEmpty()) add(MenuItem.Divider)
                                add(permissionSubmenuItem(pane, agents.restarts[pane.id]?.running == true) { mode ->
                                    Haptics.impact(Haptics.Impact.Medium)
                                    agents.setPermissionMode(pane, mode)
                                })
                            }
                        }
                        // With the tools folded into More only back and More
                        // stand either side (the screen's width menu too on
                        // the screen), so the centred capsule takes the room
                        // between them rather than stopping at 200dp.
                        val screenW = LocalConfiguration.current.screenWidthDp
                        val headToggles = pane.opensInChat || restarting
                        val headFolded = screenW - 44 - 8 - 8 - (3 + (if (headToggles) 1 else 0)) * 44 - 4 < 220
                        val titleMax = if (!headFolded) 200.dp
                            else (screenW - 2 * (8 + 44 + 8) - (if (current == AgentPaneMode.Screen) 2 * 44 else 0)).coerceAtLeast(200).dp
                        TitleCapsule(
                            shown(pane)?.name ?: pane.displayName, titleMax,
                            if (titleItems.isNotEmpty()) Modifier.pressable { titleMenu = true } else Modifier,
                            // Restarting is here too, for an agent that is
                            // idle but stuck (an MCP server gone, a stale config).
                            chevron = titleItems.isNotEmpty(),
                        ) {
                            if (!agents.connected) {
                                TitleToken("Reconnecting…") { Spinner(SpinnerSize.mini, Sys.secondaryLabel) }
                            } else {
                                if (pane.agent != null) TitleToken(pane.agentStatus.label, firm = true) { AgentStatusDot(pane.agentStatus) }
                                shown(pane)?.workspace?.let { ws -> TitleToken(ws.title) { WorkspaceMark(ws.icon, ws.letter) } }
                                AgentGlyph(pane.agent, size = 10.dp)
                                pane.effectivePermissionMode?.let { PermissionMark(it) }
                            }
                        }
                        IosMenu(
                            titleMenu, { titleMenu = false }, titleItems,
                            // Over the title, iOS's width, as a title menu opens there.
                            offset = DpOffset(0.dp, 1.dp), alignment = Alignment.TopCenter,
                        )
                    }
                },
                leading = back,
                scrollEdge = ground,
                trailing = {
                    if (current == AgentPaneMode.Screen) AgentScreenWidthMenu(feed)
                    // Amp's apps: everything that opens beside the chat,
                    // named for the computer they're on.
                    val appsItems = buildList {
                        add(MenuItem.Header(app.pairings.firstOrNull { it.id == (computer ?: app.pairing?.id) }?.title ?: L10n.tr("Computer")))
                        val cwd = pane.cwd
                        fun dockTo(tab: AgentDockTab) {
                            Haptics.selection()
                            if (cwd != null) app.backend(computer)?.let { dock = AgentDockModel(paneID, cwd, it, agents.chatModel(paneID)) }
                            dockTab = tab
                        }
                        if (cwd != null) {
                            add(MenuItem("Files", "folder") { dockTo(AgentDockTab.Files) })
                            if (app.settings.shows(Feature.Git)) {
                                add(MenuItem("Changes", "plus.forwardslash.minus") { dockTo(AgentDockTab.Changes) })
                                add(MenuItem("Git", "arrow.triangle.branch") { dockTo(AgentDockTab.Git) })
                            }
                            if (app.settings.shows(Feature.Terminal)) add(MenuItem("Terminal", "terminal") { dockTo(AgentDockTab.Terminal) })
                        }
                        if (app.hasScreen(computer)) add(MenuItem("Desktop", "display.menu") {
                            Haptics.selection()
                            desktopLink = null
                            desktop = ScreenLiveModel(app, computer)
                        })
                        if (app.settings.shows(Feature.Simulator)) add(MenuItem("Simulators", "iphone") {
                            Haptics.selection()
                            simulators.pickerShown = true
                        })
                        if (cwd != null && app.settings.shows(Feature.Outputs)) add(MenuItem("Outputs", "tray") { dockTo(AgentDockTab.Outputs) })
                    }
                    // On a phone Find and the apps wait in More, so the title
                    // keeps its room (Discord: 许浩然): four buttons cut a
                    // workspace's name to its first letter.
                    val toggles = pane.opensInChat || restarting
                    val folded = LocalConfiguration.current.screenWidthDp - 44 - 8 - 8 - (3 + (if (toggles) 1 else 0)) * 44 - 4 < 220
                    NavButtonGroup {
                        if (current == AgentPaneMode.Chat && !folded) {
                            NavGroupIcon("magnifyingglass", contentDescription = L10n.tr("Find in Chat")) {
                                Haptics.selection()
                                findRequest += 1
                            }
                        }
                        if (toggles && !folded) {
                            NavGroupIcon(
                                if (current == AgentPaneMode.Chat) "terminal" else "bubble.left.and.text.bubble.right",
                                contentDescription = if (current == AgentPaneMode.Chat) "Show screen" else "Show chat",
                            ) {
                                Haptics.selection()
                                mode = if (current == AgentPaneMode.Chat) AgentPaneMode.Screen else AgentPaneMode.Chat
                            }
                        }
                        if (!folded) Box {
                            NavGroupIcon("square.grid.2x2", contentDescription = L10n.tr("Apps")) {
                                Haptics.selection()
                                appsMenu = true
                            }
                            IosMenu(
                                appsMenu, { appsMenu = false }, appsItems,
                                alignment = Alignment.TopEnd,
                                width = 230.dp,
                                tint = Sys.label,
                            )
                        }
                        // The pane's path and PR wait in More.
                        Box {
                            NavGroupIcon("ellipsis", contentDescription = "More") { moreMenu = true }
                            IosMenu(
                                moreMenu, { moreMenu = false },
                                buildList {
                                    if (folded) {
                                        // The view switch waits here too (Discord: 许浩然).
                                        if (toggles) {
                                            add(MenuItem(
                                                if (current == AgentPaneMode.Chat) "Show Screen" else "Show Chat",
                                                if (current == AgentPaneMode.Chat) "terminal" else "bubble.left.and.text.bubble.right",
                                            ) {
                                                Haptics.selection()
                                                mode = if (current == AgentPaneMode.Chat) AgentPaneMode.Screen else AgentPaneMode.Chat
                                            })
                                        }
                                        if (current == AgentPaneMode.Chat) {
                                            add(MenuItem(L10n.tr("Find in Chat"), "magnifyingglass") {
                                                Haptics.selection()
                                                findRequest += 1
                                            })
                                        }
                                        addAll(appsItems)
                                        add(MenuItem.Divider)
                                    }
                                    // The whole title, which the bar may have cut short.
                                    add(MenuItem.Header(shown(pane)?.name ?: pane.displayName))
                                    if (current == AgentPaneMode.Screen) {
                                        add(MenuItem("Select Text", "character.cursor.ibeam") {
                                            Haptics.selection()
                                            screenText = ANSIText.strip(feed.history ?: feed.text).trimEnd()
                                        })
                                    }
                                    val cwd = pane.cwd
                                    if (cwd != null) {
                                        add(MenuItem("Copy Path", "doc.on.doc") {
                                            me.yetone.alma.artifacts.Pasteboard.string = cwd
                                            Haptics.selection()
                                        })
                                    }
                                    agents.prs[pane.id]?.let { pr ->
                                        add(MenuItem.Divider)
                                        addAll(prMenuItems(PRTarget(pr, pane), agents, prScope, uri) { merging = it })
                                    }
                                    if (offersSide) {
                                        add(MenuItem.Divider)
                                        add(MenuItem("Side Chat", "plus.bubble", enabled = agents.connected) { sideDoor.open() })
                                    }
                                    // To another agent or computer, with what was said so far.
                                    if (pane.opensInChat) {
                                        add(MenuItem.Divider)
                                        add(MenuItem(me.yetone.alma.lead.LeadL.handOff, "arrow.uturn.forward", enabled = agents.connected) { handOff = true })
                                        // The agent is told, and its tools that do the work are refused while it is on.
                                        val leadOn = leadOverride ?: (lead.links?.lead?.active == true)
                                        add(MenuItem(me.yetone.alma.lead.LeadL.leadMode, "arrow.triangle.branch", checked = leadOn, enabled = agents.connected) {
                                            val b = agents.backend
                                            val on = !leadOn
                                            leadOverride = on
                                            prScope.launch {
                                                val api = me.yetone.alma.networking.LeadApi(b)
                                                lead.call { if (on) api.start(lead.ref) else api.stop(lead.ref) }
                                                // Taken here, before the chat's own alert sees it.
                                                lead.error?.let { leadError = it; lead.error = null }
                                                leadOverride = null
                                            }
                                        })
                                    }
                                },
                                alignment = Alignment.TopEnd,
                                // Grown out of the button, over it, as iOS does;
                                // every glyph in the text colour (`.tint(Text.primary)`).
                                offset = DpOffset(0.dp, 0.dp),
                                tint = Sys.label,
                            )
                        }
                    }
                },
            )
            GoalLoopOverlay(agents, pane, goalSheet, { goalSheet = it }, goalEditor, { goalEditor = it })
            val item = lightbox.item
            FullScreenCover(item != null, onDismiss = { lightbox.item = null }, darkTop = true, inPage = true) {
                if (item != null) ImageLightboxView(
                    item, dismiss = { lightbox.item = null }, drafts = true,
                    // Annotate & Edit: the marked-up image and its notes go to the composer.
                    onEdit = {
                        lightbox.draft = Lightbox.Draft(it)
                        lightbox.item = null
                    },
                )
            }
            desktop?.let { d -> me.yetone.alma.artifacts.ComputerSheet(d, desktopLink) { desktop = null } }
            linkError?.let { message ->
                me.yetone.alma.design.IosAlert(
                    "Couldn't open the link on the computer", message,
                    listOf(me.yetone.alma.design.AlertButton("OK", me.yetone.alma.design.AlertButton.Role.Cancel)),
                    onDismiss = { linkError = null },
                )
            }
            leadError?.let { message ->
                me.yetone.alma.design.IosAlert(
                    me.yetone.alma.lead.LeadL.failed, message,
                    listOf(me.yetone.alma.design.AlertButton("OK", me.yetone.alma.design.AlertButton.Role.Cancel)),
                    onDismiss = { leadError = null },
                )
            }
            // The agent the tab was opened for didn't start (not installed
            // on that machine…): say so rather than leave a bare shell.
            agents?.startFailures?.get(paneID)?.let { message ->
                me.yetone.alma.design.IosAlert(
                    "Couldn't start the agent", message,
                    listOf(me.yetone.alma.design.AlertButton("OK", me.yetone.alma.design.AlertButton.Role.Cancel)),
                    onDismiss = { agents.startFailures.remove(paneID) },
                )
            }
            SimulatorLauncher(simulators)
            PRMergeDialog(agents, merging) { merging = it }
            screenText?.let { me.yetone.alma.chat.SelectTextSheet(it) { screenText = null } }
            sideDoor.ask?.let { SideChatSheet(it) { sideDoor.ask = null } }
            if (handOff) {
                me.yetone.alma.lead.HandOffSheet(agents.backend, "herdr:" + pane.id, onDismiss = { handOff = false }) { target ->
                    handOff = false
                    me.yetone.alma.lead.leadOpen(app, target.open, computer)
                }
            }
            dock?.let { d ->
                IosSheet({ dock = null }, page = true) {
                    // Only a pane with a chat has a composer to take it.
                    val pick: ((AgentFileQuote) -> Unit)? = if (pane.opensInChat) { q ->
                        dock = null
                        mode = AgentPaneMode.Chat
                        fileQuote = q
                    } else null
                    androidx.compose.runtime.CompositionLocalProvider(LocalHerdrFileQuote provides pick) {
                        AgentDockSheet(d, pane.cwd?.let { lastPathComponent(it) } ?: "Files", dockTab) { dock = null }
                    }
                }
            }
        } else {
            if (agents?.connected == false || agents == null) {
                Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { Spinner() }
            } else {
                Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                    ContentUnavailable("Pane closed", "rectangle.slash", "This pane is no longer open on your computer.")
                }
            }
            NavBar(title = null, leading = back)
        }
    }
}

enum class AgentPaneMode { Chat, Screen }

/** "Restart" and "Restart & Continue": quit the agent and open the same
 *  session again, the second sending “Continue” (in the app language) once it's back. */
/** The board a card's chat came from, with the card's column under it. */
internal fun boardMenuItems(card: PaneBoard, open: (String) -> Unit): List<MenuItem> = listOf(
    MenuItem(card.board.name, "checklist", subtitle = card.card.column.title) {
        Haptics.selection()
        open(card.board.id)
    },
)

/** Back to the board when the chat was opened from it; otherwise over the chat. */
private fun openBoard(nav: NavPath?, boardId: String) {
    nav ?: return
    val page = AgentRoute.board(boardId)
    val at = nav.ids.lastIndexOf(page)
    if (at >= 0) nav.set(nav.ids.take(at + 1)) else nav.push(page)
}

private fun restartMenuItems(agents: AgentsModel, pane: HerdrPane): List<MenuItem> {
    val busy = agents.restarts[pane.id]?.running == true
    return listOf(
        MenuItem("Restart ${pane.agentName}", "arrow.clockwise", enabled = !busy, subtitle = "Quit and open the same session") {
            Haptics.impact(Haptics.Impact.Medium)
            agents.restartAgent(pane)
        },
        MenuItem("Restart & Continue", "arrow.clockwise.circle", enabled = !busy, subtitle = "Then send “Continue”") {
            Haptics.impact(Haptics.Impact.Medium)
            agents.restartAgent(pane, thenPrompt = L10n.tr("Continue"))
        },
    )
}

/** The room the goal and loop chip takes under the bar. */
private val GoalChipRoom = 30.dp

/** The status bar plus the inline bar's 54dp: where a page's content starts. */
@Composable
internal fun navBarHeight() = WindowInsets.statusBars.asPaddingValues().calculateTopPadding() + 54.dp

/** An agent's state as a dot. One waiting on you breathes out a soft ring,
 *  so it reads from across the screen without shouting. */
@Composable
fun AgentStatusDot(status: AgentStatus, modifier: Modifier = Modifier) {
    // Visual effects off (or Remove animations): the colour alone.
    val reduceMotion = me.yetone.alma.design.plainEffects
    val color by animateColorAsState(status.color, Motion.snappy(), label = "dot")
    Box(modifier.size(7.dp), contentAlignment = Alignment.Center) {
        if (status == AgentStatus.Blocked && !reduceMotion) {
            val at = rememberAmbient(Ambient.Fade)
            Box(
                Modifier.size(7.dp)
                    .graphicsLayer {
                        val p = FastOutSlowInEasing.transform(ambientLoop(at.longValue, 1600))
                        scaleX = 1f + 1.6f * p; scaleY = 1f + 1.6f * p; alpha = 0.45f * (1f - p)
                    }
                    .clip(CircleShape).background(color),
            )
        }
        Box(Modifier.size(7.dp).clip(CircleShape).background(color))
    }
}

@Composable
private fun animateColorAsState(target: Color, spec: AnimationSpec<Color>, label: String) =
    androidx.compose.animation.animateColorAsState(target, spec, label = label)

val AgentStatus.color: Color
    @Composable get() = when (this) {
        AgentStatus.Blocked -> Theme.Status.waiting
        AgentStatus.Working -> Theme.Text.secondary
        // Green, as on desktop: the light theme's grey-teal accent sat too
        // close to the grey of an agent at work to tell the two apart.
        AgentStatus.Done -> Theme.Status.done
        AgentStatus.Idle, AgentStatus.Unknown -> Color.Transparent
    }

// MARK: - Chat

/** Only the reader changes `following`: a drag stops it, and coming to rest
 *  at the end, sending, or the arrow resumes it. */
private const val bottomSlackDp = 60

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun AgentChatView(
    app: AppModel, agents: AgentsModel, pane: HerdrPane,
    /** The page's lead links ("herdr:<pane>"), polled here while the chat is up. */
    lead: me.yetone.alma.lead.LeadLinksModel,
    lightbox: Lightbox, findRequest: Int = 0,
    /** A passage picked in the pane's Files (AgentFileQuote): a quote goes
     *  over the composer, a reference beside its files. */
    fileQuote: AgentFileQuote? = null,
    onFileQuote: (AgentFileQuote?) -> Unit = {},
    /** What a side chat brought back (SideChatPage.kt), for the composer to quote. */
    sideBack: AgentQuote? = null,
    onSideBack: (AgentQuote?) -> Unit = {},
    subagentsShown: Boolean = false,
    onSubagentsShown: (Boolean) -> Unit = {},
    openSubagentId: String? = null,
    onOpenSubagent: (String?) -> Unit = {},
    /** Opens the goal and loop sheet (AgentGoal.kt), from the chip. */
    onGoalLoop: () -> Unit = {},
    /** Opens the goal and loop editor, from the composer's "+". */
    onGoalLoopEdit: () -> Unit = {},
    showScreen: () -> Unit,
) {
    val model = remember(pane.id) { agents.chatModel(pane.id) }
    val greetings = remember(model) { Christmas.GreetingScan() }
    val greeted = remember(model) { { greetings.find(model.items, model.sending).said } }
    /** The transcript's way to its end; what lands on a row over it asks how
     *  far that one still goes. */
    val glide = remember(model) { AgentEndGlide() }
    // What the queue let go of and the transcript still doesn't have.
    LaunchedEffect(model, model.unsettled) { model.settleQueued() }
    val computer = LocalHerdrComputer.current
    // Leads (docs/lead.md): the threads this chat leads, who led it, where
    // it was handed off; asked of the computer the pane is on.
    me.yetone.alma.lead.LeadPoll(lead, agents.backend)
    val openLead: (me.yetone.alma.networking.LeadOpen) -> Unit = { o -> me.yetone.alma.lead.leadOpen(app, o, computer) }
    val latestPane by rememberUpdatedState(pane)
    /** The find bar (AgentFind.kt): open, what it looks for, the matches in
     *  the loaded chat and the current one. Open for a headless run:
     *  ALMA_DEV_HERDR_FIND=<query>. */
    val find = remember(pane.id) {
        AgentFindState().apply {
            me.yetone.alma.support.DevFlags.env("ALMA_DEV_HERDR_FIND")?.takeIf { it.isNotEmpty() }?.let {
                query = it
                open = true
            }
        }
    }
    // Bumped by the page's Find in Chat; the count it came in at isn't a request.
    var seenFind by remember { mutableIntStateOf(findRequest) }
    LaunchedEffect(findRequest) {
        if (findRequest != seenFind) {
            seenFind = findRequest
            find.open()
        }
    }
    /** Hardware keys reach the chat with nothing else focused. */
    val keyFocus = remember { FocusRequester() }
    // Not of a chat just started, whose composer goes on with the keyboard up.
    var typedOn by remember { mutableStateOf(ComposerFocus.isFor(pane.id)) }
    LaunchedEffect(find.open) {
        if (!find.open && !typedOn) runCatching { keyFocus.requestFocus() }
        typedOn = false
    }
    val folded by animateFloatAsState(if (find.open) 0f else 1f, Motion.snappy(), label = "find-fold")
    val pageScope = rememberCoroutineScope()
    var composerFocus by remember { mutableIntStateOf(0) }
    /** Bumped by the composer on each send. */
    var sentCount by remember { mutableIntStateOf(0) }
    /** The wave a send sets off from the composer's top (SendRipple). */
    val ripple = remember { SendRipple() }
    /** A widget's sendPrompt, sent as the composer sends: shown at once,
     *  taken back only when it surely never went. One lambda per chat, so
     *  the transcript under it isn't redrawn whenever this view is. */
    val sendPrompt: (String) -> Unit = remember(model) {
        { text ->
            val shown = model.send(text)
            sentCount += 1
            ripple.fire()
            pageScope.launch {
                val outcome = try {
                    HerdrSendOutcome.of(agents.prompt(latestPane, text))
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    HerdrSendOutcome.of(e)
                }
                if (outcome is HerdrSendOutcome.NotSent) {
                    model.unsend(shown, back = true)
                    Haptics.notify(Haptics.Notify.Error)
                    AgentUnsent.giveBack(agents.pairingId, latestPane.id, AgentUnsent.Message(text, reason = outcome.reason))
                } else {
                    model.sent(shown, pageScope)
                }
            }
        }
    }
    /** What Claude Code offers to send next, read off its prompt line. */
    var suggestion by remember { mutableStateOf<String?>(null) }
    /** The replies the finished turn suggests, by the turn they answer: key to replies. */
    var turnReplies by remember(pane.id) { mutableStateOf<Pair<String, List<String>>?>(null) }
    /** The prompt a Stop gave back, on its way to the message field. */
    var restoredPrompt by remember { mutableStateOf<RestoredPrompt?>(null) }
    /** Rewind (AgentRewind.kt): from a message's menu or /rewind. */
    val rewind = remember(pane.id) { AgentRewindState(pageScope) }
    val canRewind = HerdrRewind.rewindable(pane)
    val canBranch = HerdrRewind.branchable(pane)
    val openRewind: (String?) -> Unit = { message -> rewind.open(agents.backend, pane.id, message) }
    var branching by remember(pane.id) { mutableStateOf(false) }
    val nav = LocalNav.current
    fun branch(messageID: String, mode: String) {
        if (branching) return
        val p = latestPane
        branching = true
        sendScope.launch {
            try {
                val res = agents.backend.branch(p.id, messageID, mode)
                if (!res.text.isNullOrEmpty()) {
                    AgentComposerDrafts.saveText(agents.pairingId, res.paneID, res.text)
                }
                Haptics.impact(Haptics.Impact.Light)
                nav?.push(AgentRoute.pane(HerdrScope.scoped(res.paneID, computer)))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                restoredPrompt = RestoredPrompt("", error = HerdrResend.errorText(e))
            } finally {
                branching = false
            }
        }
    }
    val branchActions = remember(pane.id, canBranch, branching) {
        if (!canBranch) null else HerdrBranchActions(branching) { id, mode -> branch(id, mode) }
    }
    /** A sent message being rewritten in the composer (its menu's Edit). */
    var editing by remember(pane.id) { mutableStateOf<HerdrEdit?>(null) }
    /** Retry, or an edit sent (AgentResend.kt): the conversation back to
     *  before the message (never the code), then the message, as it was or
     *  as [edited], sent from there as the composer sends. One at a time
     *  per chat; false when one is already under way. On the app's scope,
     *  so leaving the chat doesn't stop it halfway. */
    fun resend(messageID: String, original: String, edited: String?): Boolean {
        val p = latestPane
        if (!HerdrResend.begin(p.id)) return false
        val stop = p.agentStatus == AgentStatus.Working || p.agentStatus == AgentStatus.Blocked
        // As the composer sends: shown at once, the old turn gone. It is
        // back when the conversation didn't go (AgentRedo.kt).
        val shown = model.redo(messageID, edited ?: AgentQueued.display(original))
        sentCount += 1
        ripple.fire()
        sendScope.launch {
            try {
                val done = try {
                    agents.rewindForResend(p, messageID, stop)
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    model.unsend(shown)
                    if (edited != null && HerdrResend.gone(e)) {
                        // Nothing left to put it in place of: the words go
                        // back to the field, to send as a new message.
                        Haptics.notify(Haptics.Notify.Error)
                        AgentUnsent.giveBack(agents.pairingId, p.id, AgentUnsent.Message(edited, reason = L10n.tr(HerdrResend.EDIT_GONE), focuses = true))
                        return@launch
                    }
                    // The message is still in the chat: an edit goes back
                    // to being one, its words in the field.
                    if (edited != null) editing = HerdrEdit(messageID, edited)
                    restoredPrompt = RestoredPrompt("", error = HerdrResend.errorText(e))
                    return@launch
                }
                val message = edited ?: AgentQueued.display(done.text.ifEmpty { original })
                model.wentBack(shown, message, sendScope)
                // The agent goes on in a session cut before the message:
                // the chat is read again from it.
                model.startOver()
                val outcome = try {
                    HerdrSendOutcome.of(agents.promptWhenReady(p.id, message))
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    HerdrSendOutcome.of(e)
                }
                if (outcome is HerdrSendOutcome.NotSent) {
                    // The chat went back to before it: the message waits in
                    // the field (before anything typed since), to send again.
                    model.unsend(shown, back = true)
                    Haptics.notify(Haptics.Notify.Error)
                    AgentUnsent.giveBack(agents.pairingId, p.id, AgentUnsent.Message(message, reason = outcome.reason, focuses = true))
                } else {
                    model.sent(shown, sendScope)
                    outcome.notice?.let { restoredPrompt = RestoredPrompt("", notice = it) }
                }
            } finally {
                HerdrResend.end(p.id)
            }
        }
        return true
    }
    /** Edit on the queue: what waits comes back out of the agent and into the
     *  field, ahead of what is there, its quotes and files with it. On the
     *  app's scope: the words are out of the agent, whoever is looking. */
    suspend fun editQueued() {
        val p = latestPane
        val chat = model
        sendScope.launch {
            // One just sent is still on its way there, and comes back as well.
            var waited = 0
            while (chat.asChip.isNotEmpty() && waited < 30) { delay(100); waited++ }
            chat.takeBack()
            try {
                val back = agents.backend.takeQueue(p.id)
                val text = AgentQueued.display(back.text)
                val split = HerdrQuote.splitAll(text)
                Haptics.impact(Haptics.Impact.Light)
                chat.tookBack(true)
                AgentUnsent.giveBack(agents.pairingId, p.id, AgentUnsent.Message(
                    split?.second ?: text,
                    back.files.map(ComposerAttachment::sent),
                    split?.let { HerdrQuote.agentQuotes(it.first, chat.items, p.id) }.orEmpty(),
                    focuses = true,
                ))
            } catch (e: CancellationException) {
                chat.tookBack(false)
                throw e
            } catch (e: Throwable) {
                chat.tookBack(false)
                val said = HerdrResend.errorText(e)
                if (e is HerdrQueue.Taken) Haptics.notify(Haptics.Notify.Warning)
                restoredPrompt = if (e is HerdrQueue.Taken) RestoredPrompt("", notice = said) else RestoredPrompt("", error = said)
            }
        }.join()
    }
    val resendActions = remember(pane.id, canRewind) {
        if (!canRewind) null else HerdrResendActions(
            edit = { editing = it },
            retry = { e ->
                // Retry while that same message is being edited drops the edit.
                if (resend(e.messageID, e.text, null) && editing?.messageID == e.messageID) editing = null
            },
        )
    }
    /** The passages the message being written quotes, in the order added.
     *  A quote waiting in the composer, for a headless run:
     *  ALMA_DEV_HERDR_QUOTE=1 (ALMA_DEV_HERDR_QUOTES=2: a second under it). */
    var quotes by remember(pane.id) {
        mutableStateOf(
            if (me.yetone.alma.support.DevFlags.env("ALMA_DEV_HERDR_QUOTE") == "1") {
                val passage = "Only a target past 15 needs a slice"
                val first = AgentQuote(Cite("c7", pane.id, passage, "…so nothing was missing there. ", " the framework didn't have."), passage)
                if (me.yetone.alma.support.DevFlags.env("ALMA_DEV_HERDR_QUOTES") == "2") {
                    val second = "the linker skips it"
                    listOf(first, AgentQuote(Cite("c7", pane.id, second, "…an iOS 15 slice, so ", "."), second))
                } else listOf(first)
            } else emptyList()
        )
    }
    // Quote from Files: over the composer, as a passage quoted from a
    // message; a reference is the composer's to take.
    LaunchedEffect(fileQuote?.token) {
        val q = fileQuote ?: return@LaunchedEffect
        if (q.kind != AgentFileQuote.Kind.Quote) return@LaunchedEffect
        quotes = HerdrQuote.add(q.agentQuote(pane.id), quotes)
        composerFocus += 1
        onFileQuote(null)
    }
    LaunchedEffect(sideBack) {
        val q = sideBack ?: return@LaunchedEffect
        quotes = HerdrQuote.add(q, quotes)
        composerFocus += 1
        onSideBack(null)
    }
    /** The global todo list's fold and dismiss state. Open for a headless run:
     *  ALMA_DEV_PLAN_OPEN=1. */
    val devPlanOpen = me.yetone.alma.support.DevFlags.env("ALMA_DEV_PLAN_OPEN") == "1"
    var planShown by remember(pane.id) { mutableStateOf(devPlanOpen) }
    var planAllDone by remember(pane.id) { mutableStateOf(false) }
    var planDismissedSig by remember(pane.id) { mutableStateOf("") }
    /** Stop was pressed and the agent hasn't stopped yet. */
    var stopping by remember { mutableStateOf(false) }
    // The games are out, since this turn's start; the working bar has been
    // at it long enough to offer them; they've been taken up this turn.
    var bubbles by remember { mutableStateOf<java.time.Instant?>(null) }
    var bubbleTip by remember { mutableStateOf(false) }
    var bubblesOpened by remember { mutableStateOf(false) }
    var workingBarX by remember { mutableStateOf(0.dp) }
    /** Picks the banner's option by its number, from a hardware keyboard. */
    val optionKey = remember { mutableStateOf<((String) -> Boolean)?>(null) }
    /** Stops the turn; a prompt Claude Code gives back goes into the
     *  message field, once, to edit and send again. */
    val stopRun = remember { mutableStateOf<Job?>(null) }
    fun stop() {
        Haptics.impact(Haptics.Impact.Light)
        stopping = true
        val sent = model.items.filter { it.kind == HerdrChatItem.Kind.User }.takeLast(6).mapNotNull { it.text } + model.waiting.map { it.text }
        stopRun.value?.cancel()
        stopRun.value = pageScope.launch {
            // Counted from the tap, not from the last answer of a slow link:
            // an agent that ignored it can be stopped again.
            launch { delay(8_000); stopping = false }
            try {
                agents.stop(pane, sent)?.let { AgentUnsent.giveBack(agents.pairingId, pane.id, AgentUnsent.Message(it, focuses = true)) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                stopping = false
                restoredPrompt = RestoredPrompt("", error = L10n.tr("Couldn't stop the agent") + ": " + HerdrResend.errorText(e))
            }
        }
    }
    var insetHeight by remember { mutableIntStateOf(0) }
    val endArrow = remember(pane.id) { AgentEndArrow() }
    // Finding, the composer folds away, its chips and all.
    SideEffect { endArrow.folded = find.open }
    val density = LocalDensity.current
    /** The question just answered from the banner, which goes at once: the
     *  agent moves on. It comes back if the agent still asks, with the next
     *  question in line or this one when the answer didn't land. */
    var answered by remember { mutableStateOf<PendingPrompt?>(null) }
    /** Why the last answer didn't reach the computer, for the banner coming back. */
    var notSent by remember { mutableStateOf<String?>(null) }
    val openSubagentById = remember(onOpenSubagent) { { id: String -> onOpenSubagent(id) } }
    /** The line the agent shows above its input box while it works. */
    var statusLine by remember { mutableStateOf<AgentStatusLine?>(null) }
    /** When the agent's own counter says this step started. */
    var elapsedFrom by remember { mutableStateOf<java.time.Instant?>(null) }
    val restart = agents.restarts[pane.id]
    // Subagents at work for a headless run: ALMA_DEV_SUBAGENTS=3.
    /** The calls the subagents at work wait on, read while the pane waits
     *  on a person: a command a subagent asks to run is in its own
     *  transcript, not the pane's, and the screen draws it cut short, with
     *  a panel beside it running into its rows. */
    var subagentCalls by remember { mutableStateOf<List<HerdrToolCall>>(emptyList()) }
    val devSubs = remember { me.yetone.alma.support.DevFlags.env("ALMA_DEV_SUBAGENTS")?.toIntOrNull()?.let { devSubagents(it) } }

    LaunchedEffect(app.connectionGeneration, model) {
        val backend = app.backend(computer) ?: return@LaunchedEffect
        model.run(backend)
    }
    // A recap of where an idle agent stands, any agent (AgentRecap.kt): asked
    // for as the chat comes into view (opened, or the app back in front with
    // it open) once its session is known, and not while the agent works. The
    // computer writes one only when it is due.
    val recapLifecycle = androidx.lifecycle.compose.LocalLifecycleOwner.current.lifecycle
    val agentWorking = pane.agentStatus == AgentStatus.Working
    LaunchedEffect(app.connectionGeneration, model, model.session, agentWorking) {
        if (model.session == null || agentWorking) return@LaunchedEffect
        recapLifecycle.repeatOnLifecycle(androidx.lifecycle.Lifecycle.State.STARTED) {
            val backend = app.backend(computer) ?: return@repeatOnLifecycle
            model.loadRecaps(backend)
        }
    }
    // Claude Code thinks up its suggestion a moment after a turn ends, so
    // the prompt line is read a few times then, and not while it works.
    LaunchedEffect(pane.agentStatus) {
        if (pane.agent != "claude") return@LaunchedEffect
        if (pane.agentStatus == AgentStatus.Working || pane.agentStatus == AgentStatus.Blocked) {
            suggestion = null
            return@LaunchedEffect
        }
        for (d in listOf(300L, 1500L, 3500L, 8000L)) {
            delay(d)
            val screen = try { agents.screen(pane, ansi = true) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            if (screen != null) {
                val next = ClaudeSuggestion.parse(screen)
                if (next != suggestion) suggestion = next
                if (next != null) return@LaunchedEffect
            }
        }
    }
    // What the finished turn suggests sending next (AgentReplies.kt): the
    // Mac's tool model writes it; without one, or from an older Mac, the
    // offers in the agent's last message. Asked once per turn.
    val lastTurn = AgentReplies.lastTurn(model.items)
    val lastTurnKey = lastTurn?.let { "${it.id}|${it.reply.length}" }
    val turnBusy = pane.agentStatus == AgentStatus.Working || pane.agentStatus == AgentStatus.Blocked
    LaunchedEffect(app.connectionGeneration, pane.id, lastTurnKey, turnBusy) {
        val turn = lastTurn ?: return@LaunchedEffect
        val key = lastTurnKey ?: return@LaunchedEffect
        if (turnBusy || turnReplies?.first == key) return@LaunchedEffect
        // A moment for the turn to settle: the reply may still be growing.
        delay(600)
        val r = try {
            agents.backend.post("/api/herdr/replies", JsonValue.of("pane_id" to pane.id, "reply" to turn.reply, "ask" to turn.ask, "agent" to (pane.agent ?: "")))
        } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
        turnReplies = key to ((if (r?.isOK == true) AgentReplies.answer(r.json) else null) ?: AgentReplies.offers(turn.reply))
    }
    /** The latest turn's tool calls with no result yet: a question waiting
     *  for its answer, a command for its permission. */
    val pendingCalls = model.items.takeLast(40).mapNotNull { item -> item.tool?.takeIf { !it.done } } + subagentCalls
    /** A question the agent asked (AskUserQuestion) still unanswered in the
     *  transcript: it waits on the person even when herdr calls it done. */
    // pi's ask_user_question too (GitHub: alma-releases#566).
    val asksPerson = pendingCalls.any { it.name in me.yetone.alma.chat.questionToolNames }
    val latestPending by rememberUpdatedState(pendingCalls)
    /** The screen ends in a question the agent doesn't report itself
     *  blocked on: pi's /model and its extensions' lists, Claude Code's own
     *  dialogs ("Teach auto mode about your environment?"). They leave the
     *  pane idle or working, so the banner never came up. As the desktop's
     *  hdcScreenAskEffect. */
    var screenAsks by remember(pane.id) { mutableStateOf(false) }
    /** agy, blocked, shows its input box: herdr's own screen rules call idle
     *  agy blocked when its answer ends in a numbered list, and nothing
     *  waits (X: @Orz_C). As the desktop's hdcPaneSt.boxShows. */
    var boxShows by remember(pane.id) { mutableStateOf(false) }
    /** herdr refused a message as the agent waits on the person: the
     *  banner shows while it stays blocked, whatever the screen and the chat
     *  say (X: @_Orion0o). As the desktop's hdcPaneSt.refused. */
    var refused by remember(pane.id) { mutableStateOf(false) }
    LaunchedEffect(pane.id, pane.agent, pane.agentStatus) {
        if (pane.agentStatus != AgentStatus.Blocked) refused = false
        if (pane.agent == "agy" && pane.agentStatus == AgentStatus.Blocked) {
            // Blocked while its input box is up: an Alma on the computer
            // from before the agy fix judged it (PendingPrompt.inputBoxShows).
            screenAsks = false
            while (true) {
                val screen = try { agents.screen(pane, ansi = false) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
                if (screen != null) {
                    boxShows = PendingPrompt.inputBoxShows(screen)
                    // A dialog of agy's own its transcript never mentions (the
                    // quota limit's "Add AI credits / Switch model / Not now"):
                    // the question is up, though the chat ends in the person's
                    // message and reads as at work.
                    screenAsks = !boxShows && PendingPrompt.screenAsks(screen)
                }
                delay(1500)
            }
        }
        boxShows = false
        // Blocked, the screen is watched too: the chat may not hold the call
        // it waits on (alma-releases#963), and its last word, the person's
        // message, read as at work.
        if (pane.agent.isNullOrEmpty()) {
            screenAsks = false
            return@LaunchedEffect
        }
        while (true) {
            val screen = try { agents.screen(pane, ansi = false) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            if (screen != null) screenAsks = PendingPrompt.screenAsks(screen)
            delay(1500)
        }
    }

    // A new status ends the wait on an answer, and has the chat read promptly.
    var seenStatus by remember { mutableStateOf(pane.agentStatus) }
    LaunchedEffect(pane.agentStatus) {
        model.setWorking(pane.agentStatus == AgentStatus.Working)
        if (pane.agentStatus != seenStatus) {
            seenStatus = pane.agentStatus
            answered = null
            stopping = false
            model.nudge()
        }
    }
    /** Brings the banner back while the agent still asks after an answer:
     *  another question in line (a second subagent's, say), or the same one
     *  still there a few seconds on. A change of status ends the wait. */
    LaunchedEffect(answered) {
        val seen = answered ?: return@LaunchedEffect
        for (i in 0 until 8) {
            delay(500)
            val text = try { agents.screen(pane, ansi = true) } catch (e: CancellationException) { throw e } catch (_: Throwable) { continue }
            val now = PendingPrompt.parse(ANSIText.strip(text))?.aligned(latestPending) ?: continue
            if (!(now.isSameQuestion(seen) && now.context == seen.context)) break
        }
        answered = null
    }
    /** What the terminal says the agent is doing, read while it works. Read
     *  for a moment after it stops too: herdr calls a pane done while
     *  PreCompact hooks run, a second or so before compaction streams. */
    LaunchedEffect(pane.id, pane.sessionID, pane.agentStatus, app.connectionGeneration) {
        val working = pane.agentStatus == AgentStatus.Working
        if (!working) {
            statusLine = null
            elapsedFrom = null
        }
        if (!(working || (pane.agent == "claude" && pane.agentStatus != AgentStatus.Blocked))) return@LaunchedEffect
        val watch = IdleStatusWatch(System.currentTimeMillis())
        while (true) {
            var next: AgentStatusLine? = null
            val screen = try { agents.screen(pane, ansi = false) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            if (screen != null) next = AgentStatusLine.parse(screen)
            if (!working && next?.live != true) next = null
            // Not working: a few looks, then only while a spinner keeps running.
            if (!working && !watch.goesOn(next, System.currentTimeMillis())) {
                if (statusLine != null) statusLine = null
                if (elapsedFrom != null) elapsedFrom = null
                return@LaunchedEffect
            }
            if (next != statusLine) statusLine = next
            next?.elapsed?.let { elapsed ->
                val from = java.time.Instant.now().minusMillis((elapsed * 1000).toLong())
                // Whole seconds on a 2s poll: move only when it really jumps.
                val prev = elapsedFrom
                if (prev == null || abs(java.time.Duration.between(prev, from).seconds) >= 3) elapsedFrom = from
            }
            delay(if (working) 2000 else if (next != null) 1000 else 600)
        }
    }
    LaunchedEffect(pane.sessionID) {
        model.syncSession(pane.sessionID)
        model.nudge()
    }
    LaunchedEffect(sentCount) { if (sentCount > 0) model.nudge() }
    // The new process writes to the same session; read it promptly.
    LaunchedEffect(restart?.phase) { if (restart != null) model.nudge() }
    LaunchedEffect(restart?.started) {
        if (restart != null) agents.anchorRestart(pane.id, model.items.lastOrNull()?.id)
    }
    val machine = LocalHerdrMachine.current
    DisposableEffect(model, machine) {
        lightbox.gallery = { model.items.flatMap { it.imageURLs(machine) } }
        onDispose { }
    }

    /** Subagents still at work in this turn, oldest first. */
    val subagents = devSubs ?: model.items.filter { it.isRunningSubagent }
    LaunchedEffect(subagents.isEmpty(), model.items.isNotEmpty()) { if (subagents.isEmpty() && model.items.isNotEmpty()) onSubagentsShown(false) }
    val watchedSubagents = subagents.takeLast(8).mapNotNull { it.tool?.id }
    LaunchedEffect(pane.agentStatus == AgentStatus.Blocked, watchedSubagents, app.connectionGeneration) {
        val backend = app.backend(computer)
        if (pane.agentStatus != AgentStatus.Blocked || watchedSubagents.isEmpty() || backend == null) {
            subagentCalls = emptyList()
            return@LaunchedEffect
        }
        while (true) {
            val got = ArrayList<HerdrToolCall>()
            for (id in watchedSubagents) {
                val path = "/api/herdr/subagent?pane=${queryEncode(pane.id)}&tool=${queryEncode(id)}&limit=60"
                val r = try { backend.get(path) } catch (e: CancellationException) { throw e } catch (_: Throwable) { continue }
                val page = r.read { HerdrChatPage.from(it?.get("page")) } ?: continue
                got += page.items.takeLast(40).mapNotNull { item -> item.tool?.takeIf { !it.done } }
            }
            if (got != subagentCalls) subagentCalls = got
            delay(2_000)
        }
    }
    /** The bar shows while herdr says working, or while the screen shows a
     *  running spinner it hasn't caught up with. */
    val showsWorking = pane.agentStatus == AgentStatus.Working || statusLine?.live == true
    LaunchedEffect(showsWorking) { if (!showsWorking) { bubblesOpened = false; bubbleTip = false } }
    /** The session's latest todo list (from server `todos`, falling back to loaded items on older servers). */
    val plan = if (model.hasServerTodos) {
        AgentPlan.fromTodos(model.todos)
    } else {
        AgentPlan.fromTodos(model.todos) ?: AgentPlan.latest(model.items)
    }
    LaunchedEffect(model.generation) {
        planAllDone = false
        planDismissedSig = ""
        if (!devPlanOpen) planShown = false
    }
    LaunchedEffect(plan?.signature) {
        val current = plan
        val sig = current?.signature
        if (current == null || sig == null) {
            planAllDone = false
            planDismissedSig = ""
            if (!devPlanOpen) planShown = false
            return@LaunchedEffect
        }
        if (planDismissedSig.isNotEmpty() && planDismissedSig != sig) {
            planDismissedSig = ""
        }
        if (!planAllDone && current.allDone) {
            planShown = false
        }
        planAllDone = current.allDone
    }
    /** The agent's own counter when its spinner shows one: a message that is
     *  still being compacted isn't in the transcript yet, and the last one
     *  there started an earlier turn. */
    val turnStart: java.time.Instant? =
        if (statusLine?.elapsed != null && elapsedFrom != null) elapsedFrom
        else model.turnAsked

    /** What the agent is doing right now: its last tool call while that
     *  call runs. The pane's terminal title is the session's name, which
     *  says nothing about the work. */
    val activity: String? = model.items.lastOrNull { it.kind == HerdrChatItem.Kind.Tool }?.tool
        ?.takeIf { !it.done }
        ?.let { listOfNotNull(it.name, it.summary).filter { s -> s.isNotEmpty() }.joinToString(" ") }

    val showsRestart = restart != null && restart.phase != AgentRestart.Phase.Done
    // The chat, from the agent's session file, has the last word: at work on
    // its next step with no call waiting, it asks nothing, whatever the
    // screen or an Alma reading it says (HerdrChatItem.busy, X: @Orz_C).
    // A message sent from here and not in the transcript yet is the newest
    // word too.
    val chatBusy = HerdrChatItem.busy(model.items + model.sending)
    val healthBlocked = pane.blockedKind == "usage_limit" || pane.blockedKind == "disconnected"
    val showsSnoozeRecovery = !showsRestart && (pane.usageLimit != null || pane.isSnoozed())
    val showsBanner = !showsRestart && !healthBlocked && !showsSnoozeRecovery && answered == null &&
        // Blocked with a dialog on its screen: the question is up, whatever
        // the chat says (alma-releases#963).
        (pane.agentStatus == AgentStatus.Blocked && (refused || screenAsks) || (pane.agentStatus == AgentStatus.Blocked && !boxShows || asksPerson || screenAsks) && !chatBusy)
    val showsTray = !showsRestart && !showsBanner && !showsSnoozeRecovery &&
        (showsWorking || subagents.isNotEmpty() || pane.agentStatus == AgentStatus.Blocked && chatBusy)
    val showsStop = showsTray && showsWorking
    Box(
        Modifier.fillMaxSize()
            // Ctrl/⌘F opens the bar (asked again, back to its field), ⌘G and
            // ⇧⌘G step, Esc closes it, as on iOS and the desktop.
            .onPreviewKeyEvent { e ->
                if (e.type != KeyEventType.KeyDown) return@onPreviewKeyEvent false
                val cmd = e.isCtrlPressed || e.isMetaPressed
                when {
                    cmd && e.key == Key.F -> { find.open(); true }
                    find.open && cmd && e.key == Key.G -> {
                        val up = e.isShiftPressed
                        if (find.searching && (find.hits.isNotEmpty() || (up && model.hasOlder))) find.step(if (up) -1 else 1)
                        true
                    }
                    find.open && e.key == Key.Escape -> { find.close(); true }
                    // Esc (or ⌘.) stops the agent while it works.
                    (e.key == Key.Escape || (cmd && e.key == Key.Period)) && showsStop && !stopping -> { stop(); true }
                    // ⌘ and an option's number answer the banner, as the
                    // number alone does in the terminal; ⌘ keeps the digit
                    // free for the message field.
                    cmd && e.key in optionDigits -> optionKey.value?.invoke(optionDigits.getValue(e.key)) ?: false
                    else -> false
                }
            }
            .focusRequester(keyFocus)
            .focusTarget(),
    ) {
        val phase = model.phase
        val barBottom = navBarHeight()
        val leadRoom by animateDpAsState(
            me.yetone.alma.lead.leadBannersRoom(lead.links),
            if (me.yetone.alma.design.LocalReduceMotion.current) androidx.compose.animation.core.snap() else tween(220, easing = Motion.enter),
            label = "lead-banners",
        )
        // The goal and loop chip under the title, while there's one: the
        // transcript and the lead banners start below it.
        val goalLoop = agents.goalLoops[pane.id]
        LaunchedEffect(pane.id, agents.connected) { if (agents.connected) agents.loadGoalLoops(pane.id) }
        val goalRoom by animateDpAsState(
            if (goalLoop != null) GoalChipRoom else 0.dp,
            if (me.yetone.alma.design.LocalReduceMotion.current) androidx.compose.animation.core.snap() else tween(160, easing = Motion.enter),
            label = "goal-chip",
        )
        val top = barBottom + goalRoom + leadRoom
        // Read where it is laid out, not here: the composer's height follows
        // the keyboard a frame at a time, and reading it here composed the
        // whole pane and its transcript again on every one of those frames.
        val insetDp = remember(density) { { with(density) { insetHeight.toDp() } } }
        when {
            phase is AgentChatModel.Phase.Loading && model.items.isEmpty() && model.sending.isEmpty() ->
                Box(Modifier.fillMaxSize().padding(top = top).bottomInset(insetDp), contentAlignment = Alignment.Center) { if (!model.opening) Spinner() }
            // A new chat's first message shows the moment it's sent, before
            // the agent has written a transcript.
            phase is AgentChatModel.Phase.Unavailable && model.items.isEmpty() && model.sending.isEmpty() ->
                Box(Modifier.fillMaxSize().padding(top = top).bottomInset(insetDp), contentAlignment = Alignment.Center) {
                    ContentUnavailable(
                        "No conversation yet",
                        "bubble.left.and.text.bubble.right",
                        when {
                            phase.code == "transcript_not_found" -> "The agent hasn't written anything in this session yet."
                            // An agent on another machine hc can't read files on.
                            phase.code == "remote_unavailable" ->
                                "Alma can't read ${pane.agentName}'s chat on the computer it runs on. Use the screen view instead."
                            // It has been talking, so "send it a message" would be wrong: Alma hasn't found its session yet.
                            // Say which pane, where the computer looked and why it didn't match.
                            phase.code == "no_agent_session" && pane.opensInChat &&
                                (pane.agentStatus in setOf(AgentStatus.Working, AgentStatus.Done, AgentStatus.Blocked) || model.miss?.thread != null) ->
                                sessionMissText(pane, model.miss)
                            phase.code == "no_agent_session" && pane.opensInChat -> "Send ${pane.agentName} a message to start."
                            // An Alma on the computer older than this agent's support.
                            phase.code == "unsupported_agent" && (pane.agent == "pi" || pane.agent == "codex") ->
                                "Update Alma on your computer to read ${if (pane.agent == "pi") "pi" else "Codex"}'s chats here. Use the screen view until then."
                            else -> "This pane's agent doesn't share a transcript. Use the screen view instead."
                        },
                    )
                }
            phase is AgentChatModel.Phase.Failed && model.items.isEmpty() && model.sending.isEmpty() ->
                Box(Modifier.fillMaxSize().padding(top = top).bottomInset(insetDp), contentAlignment = Alignment.Center) {
                    ContentUnavailable("Couldn't load the chat", "wifi.exclamationmark", phase.message)
                }
            // Read, and nothing in it: a page with no rows says so. With
            // turns known or the agent at work, its rows are on their way.
            phase is AgentChatModel.Phase.Ready && model.items.isEmpty() && model.sending.isEmpty() ->
                Box(Modifier.fillMaxSize().padding(top = top).bottomInset(insetDp), contentAlignment = Alignment.Center) {
                    if (showsWorking || !model.turns.isNullOrEmpty()) Spinner()
                    else ContentUnavailable("No conversation yet", "bubble.left.and.text.bubble.right", "Send ${pane.agentName} a message to start.")
                }
            else -> CompositionLocalProvider(LocalSendFlight provides model.flight, LocalBubbleHandover provides model.handover, LocalHerdrSendPrompt provides sendPrompt, LocalOpenHerdrSubagent provides openSubagentById, LocalHerdrRewind provides if (canRewind) ({ id: String -> openRewind(id) }) else null, LocalHerdrResend provides resendActions, LocalHerdrBranch provides branchActions) {
                AgentTranscript(
                    app, model, restart, sentCount, ripple, top, insetDp, working = showsWorking || pane.agentStatus == AgentStatus.Blocked,
                    onQuote = { q ->
                        quotes = HerdrQuote.add(q, quotes)
                        composerFocus += 1
                    },
                    find = find,
                    greetings = greetings,
                    onBlur = { runCatching { keyFocus.requestFocus() } },
                    endArrow = endArrow,
                    glide = glide,
                )
            }
        }

        me.yetone.alma.lead.LeadBanners(lead.links, openLead, Modifier.padding(top = barBottom + goalRoom + 4.dp))
        GoalLoopChipSlot(goalLoop, agents.goalLoopSkew, Modifier.align(Alignment.TopCenter).padding(top = barBottom - 2.dp), onClick = onGoalLoop)

        // Glass that floats over the transcript, as in Alma's own chats.
        val composerPart = remember { SettledPart() }
        Column(
            Modifier.align(Alignment.BottomCenter).fillMaxWidth()
                // Measured outside the safe-area padding: the transcript's
                // end must clear the home indicator too, not just the glass.
                .onSizeChanged { insetHeight = it.height }
                .iosBottomSafeArea().imePadding()
                // Kept to the bottom while it shrinks: top-aligned, a closing list
                // lifted the tray and composer off the bottom edge for a moment.
                .settlesHeight(LocalReduceMotion.current, of = composerPart),
        ) {
            AnimatedVisibility(find.open, enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
                AgentFindBar(find, model.hasOlder)
            }
            // Finding, the bar stands in the composer's place. The composer
            // stays (folded away), so its draft, its photos on their way up
            // and the banner's state are all there when the bar closes.
            // A phone's keyboard is up: what floats over the composer folds
            // away so the transcript keeps some room (X: @Orz_C). As iOS.
            val keyboardCrowds = WindowInsets.isImeVisible && androidx.compose.ui.platform.LocalConfiguration.current.screenWidthDp < 600
            Column(Modifier.foldedAway(find.open, folded)) {
            val chips = model.chips
            val waits = remember(model) { LastChips() }
            if (chips.isNotEmpty()) waits.keep(chips, AgentQueued.sendNowKeys(pane.agent, model.queued), HerdrQueue.canEdit(model.queued))
            // One in the queue again can go out of it again.
            SideEffect { chips.forEach { model.handover.forget(it.key) } }
            CompositionLocalProvider(LocalSendFlight provides model.flight, LocalBubbleHandover provides model.handover) {
                // Going, it gives up its room at once, the space under it
                // too: the band closes over it rather than after it.
                val going = chips.isEmpty()
                AnimatedVisibility(
                    !going,
                    Modifier.layout { m, c ->
                        val p = m.measure(c)
                        layout(p.width, if (going) 0 else p.height) { p.place(0, if (going) -p.height else 0) }
                    },
                    // A bubble that comes in from the chat lands where the
                    // stack is; floating up under it, it had that one dip.
                    // With motion reduced one stands in for the other at once.
                    enter = if (LocalReduceMotion.current) EnterTransition.None else if (chips.any { model.flight.hides(it.key) || model.handover.hides(BubbleHandover.Spot(BubbleHandover.Place.Queue, it.key)) }) fadeIn(Motion.snappy()) else floatUpEnter(),
                    exit = if (LocalReduceMotion.current) ExitTransition.None else floatUpExit(),
                ) {
                    Box(Modifier.padding(bottom = 8.dp)) {
                        AgentQueuedStack(
                            waits.chips,
                            waits.sendNow?.let { keys -> {
                                runCatching { agents.sendKeys(pane, keys) }.onFailure { Haptics.notify(Haptics.Notify.Error) }
                            } },
                            if (waits.edits && editing == null) { -> editQueued() } else null,
                        )
                    }
                }
            }
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            var lastTodoPlan by remember(pane.id) { mutableStateOf(plan) }
            if (plan != null) lastTodoPlan = plan
            AnimatedVisibility(
                !keyboardCrowds && plan != null && planDismissedSig != plan.signature,
                enter = floatUpEnter(),
                exit = floatUpExit(),
            ) {
                lastTodoPlan?.let { currentPlan ->
                    AgentTodoBar(
                        plan = currentPlan,
                        working = showsWorking,
                        expanded = planShown,
                        onToggle = { planShown = !planShown },
                        onDismiss = {
                            planDismissedSig = currentPlan.signature
                            planShown = false
                        },
                        modifier = Modifier.padding(horizontal = Theme.Spacing.gutter),
                    )
                }
            }
            // The last restart shown, so its bar can leave as it was.
            var lastRestart by remember { mutableStateOf(restart) }
            if (showsRestart) lastRestart = restart
            AnimatedVisibility(showsRestart, enter = floatUpEnter(), exit = floatUpExit()) {
                lastRestart?.let { r ->
                    RestartBar(
                        r, showScreen = showScreen, dismiss = { agents.dismissRestart(pane.id) },
                        retry = {
                            agents.dismissRestart(pane.id)
                            agents.restartAgent(pane, thenPrompt = r.thenPrompt)
                        },
                    )
                }
            }
            AnimatedVisibility(showsSnoozeRecovery, enter = floatUpEnter(), exit = floatUpExit()) {
                AgentSnoozeRecoveryBar(pane, agents, model)
            }
            // Measured after everything under it: a question with many choices
            // took the height first, and with the keyboard up the composer was
            // left one line, its placeholder over its buttons. The card has
            // what is left, and scrolls inside.
            AnimatedVisibility(showsBanner, Modifier.weight(1f, fill = false), enter = floatUpEnter(), exit = floatUpExit()) {
                AgentPromptBanner(
                    agents, pane, notSent,
                    pending = pendingCalls,
                    onAnswer = { p ->
                        notSent = null
                        answered = p
                    },
                    onNotSent = { reason ->
                        notSent = reason
                        answered = null
                    },
                    onChat = { composerFocus += 1 },
                    pageScope = pageScope,
                    optionKey = optionKey,
                    ceiling = top + 12.dp,
                )
            }
            AnimatedVisibility(showsTray, enter = floatUpEnter(), exit = floatUpExit()) {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    AnimatedVisibility(
                        subagentsShown && subagents.isNotEmpty(),
                        enter = scaleIn(Motion.settle(), initialScale = 0.2f, transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0f, 1f)) + fadeIn(Motion.snappy()),
                        exit = scaleOut(Motion.snappy(), targetScale = 0.2f, transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0f, 1f)) + fadeOut(Motion.snappy()),
                    ) {
                        Box(Modifier.padding(horizontal = Theme.Spacing.gutter)) {
                            SubagentList(subagents) { onOpenSubagent(it.id) }
                        }
                    }
                    // The games' hint stands over the bar, its tail at Alma.
                    AnimatedVisibility(
                        showsWorking && bubbleTip && !bubblesOpened && !stopping && !keyboardCrowds &&
                            GamesHint.shows(GamesHint.off, GamesHint.snoozedUntil),
                        enter = scaleIn(tween(240, easing = Motion.enter), initialScale = 0.92f, transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0f, 1f)) + fadeIn(tween(240, easing = Motion.enter)),
                        exit = scaleOut(tween(160, easing = Motion.enter), targetScale = 0.92f, transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0f, 1f)) + fadeOut(tween(160, easing = Motion.enter)),
                        modifier = Modifier.padding(start = (Theme.Spacing.gutter + workingBarX + WORKING_BAR_ALMA_X - TipShape.TAIL_X).coerceAtLeast(0.dp)),
                    ) {
                        BubbleWrapTip(close = { Haptics.selection(); GamesHint.snooze() }) {
                            bubblesOpened = true
                            Haptics.selection()
                            bubbles = turnStart ?: java.time.Instant.now()
                        }
                    }
                    // Background subagents outlive the turn that started them,
                    // so their pill stands alone once the bar goes.
                    Row(
                        Modifier.fillMaxWidth().height(44.dp).padding(horizontal = Theme.Spacing.gutter),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        AnimatedVisibility(
                            subagents.isNotEmpty(),
                            enter = scaleIn(Motion.snappy(), initialScale = 0.4f, transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0f, 0.5f)) + fadeIn(Motion.snappy()),
                            exit = scaleOut(Motion.snappy(), targetScale = 0.4f, transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0f, 0.5f)) + fadeOut(Motion.snappy()),
                        ) {
                            SubagentPill(subagents.size, subagentsShown) { onSubagentsShown(!subagentsShown) }
                        }
                        if (showsWorking) {
                            val density = androidx.compose.ui.platform.LocalDensity.current
                            Box(Modifier.weight(1f).onPlaced { workingBarX = with(density) { it.positionInParent().x.toDp() } }) {
                                WorkingBar(
                                    agents, pane, statusLine?.text ?: activity, turnStart, stopping = stopping, stop = { stop() },
                                    tipDue = { bubbleTip = it },
                                ) { start ->
                                    bubblesOpened = true
                                    bubbles = start
                                }
                            }
                        } else {
                            Spacer(Modifier.weight(1f))
                        }
                    }
                }
            }
            // The swarm this chat is in, if any: a strip that opens its panel.
            val swarm = remember(pane.id) { AgentSwarmModel(pane.id) }
            AgentSwarmBar(agents.backend, swarm, Modifier.padding(horizontal = Theme.Spacing.gutter), hidden = keyboardCrowds)
            // The Legion operation this chat commands or serves in, if any: the squad bar.
            val legion = remember(pane.id) { me.yetone.alma.legion.LegionModel("herdr:" + pane.id) }
            me.yetone.alma.legion.LegionBar(app, legion, agents.backend, onOpen = openLead, modifier = Modifier.padding(horizontal = Theme.Spacing.gutter), hidden = keyboardCrowds)
            // The threads this chat leads, if any: a strip that opens the lead's panel.
            me.yetone.alma.lead.LeadBar(lead, agents.backend, modeSwitch = true, onOpen = openLead, modifier = Modifier.padding(horizontal = Theme.Spacing.gutter), hidden = keyboardCrowds)
            // The agent's last message, when the turn ended on it: what the
            // reply chips offer to answer.
            val lastReply = model.items.let { items ->
                val a = items.indexOfLast { it.kind == HerdrChatItem.Kind.Assistant }
                val u = items.indexOfLast { it.kind == HerdrChatItem.Kind.User }
                if (a < 0 || u > a) null else items[a].text
            }
            // What is offered answers the turn before a message on its way:
            // the box is empty the moment that goes, and the offers came back
            // under it and pushed the page up for as long as the send took.
            val onItsWay = model.sending.isNotEmpty() || model.chips.isNotEmpty()
            // Its top centre is where a send's wave leaves from.
            Box(Modifier.fillMaxWidth().sendRippleSource(ripple)) {
                AgentComposer(
                    agents, pane, model, lightbox, composerPart,
                    offline = !agents.connected,
                    placeholder = if (lead.links?.lead?.active == true) me.yetone.alma.lead.LeadL.placeholder else "Message ${HerdrAccount.named(pane.agent?.let { capitalized(it) } ?: "agent", pane.accountName)}",
                    replies = if (turnBusy || onItsWay) emptyList() else AgentReplies.chips(suggestion, turnReplies?.takeIf { it.first == lastTurnKey }?.second.orEmpty()),
                    ships = app.settings.shows(Feature.Ship) && !onItsWay && pane.agent != null && pane.agentStatus != AgentStatus.Working && pane.agentStatus != AgentStatus.Blocked && lastReply != null,
                    focusRequest = composerFocus,
                    restoredPrompt = restoredPrompt,
                    quotes = quotes,
                    onQuotes = { quotes = it },
                    fileReference = fileQuote?.takeIf { it.kind != AgentFileQuote.Kind.Quote },
                    onFileReference = { onFileQuote(null) },
                    onRewind = if (canRewind) ({ openRewind(null) }) else null,
                    endArrow = endArrow,
                    greeted = greeted,
                    onGoalLoop = if (app.settings.shows(Feature.Goals) && GoalLoopCommands.agent(pane.agent) != null) onGoalLoopEdit else null,
                    onBlocked = { refused = true },
                    editing = editing,
                    onCancelEdit = { editing = null },
                    onResend = { e -> resend(e.messageID, e.text, e.text).also { if (it) editing = null } },
                ) { message ->
                    if (pane.commandOpensScreen(message, model.switchesModel)) showScreen()
                    suggestion = null
                    sentCount += 1
                    ripple.fire()
                }
            }
            }
            }
        }

        ChristmasSnow(greeted)

        // A send's words, on their way from the field to their bubble:
        // over the composer too, which they leave from.
        // Or to the queue, when others wait there already.
        val joins = model.flight.key?.let { it in model.asChip } == true
        SendFlightLayer(
            model.flight,
            if (joins) queuedFlightBubble() else SendFlightBubble(14.dp, 10.dp, Theme.Radius.bubble, Theme.Bubble.user),
            toCome = { if (joins) 0f else glide.toCome() },
        ) { words, lineHeight ->
            if (joins) androidx.compose.material3.Text(
                words, style = IosFont.subheadline.copy(lineHeight = lineHeight), color = Theme.Text.secondary,
                maxLines = 3, overflow = TextOverflow.Ellipsis,
            )
            else LinkedText(words, IosFont.message, Theme.Bubble.userText)
        }
        // A message on its way between the chat and the queue.
        BubbleHandoverLayer(model.handover, toCome = { glide.toCome() })
    }
    bubbles?.let { start ->
        BubbleWrapSheet(pane.agentName, pane.agentStatus, showsWorking, statusLine?.text ?: activity, start, needsYou = showsBanner) { bubbles = null }
    }
    val openSubagent = openSubagentId?.let { id ->
        (devSubs ?: emptyList()).firstNotNullOfOrNull { it.tool?.takeIf { t -> t.id == id } }
            ?: model.items.firstNotNullOfOrNull { it.tool?.takeIf { t -> t.id == id } }
    }
    openSubagent?.let { tool ->
        AgentSubagentSheet(pane.id, tool) { onOpenSubagent(null) }
    }
    AgentRewindSheet(rewind) { mode, done ->
        val notice = HerdrRewind.doneText(mode, done.files)
        if (mode == HerdrRewind.CODE) {
            restoredPrompt = RestoredPrompt("", notice = notice)
        } else {
            // The agent goes on in a session cut before the message: the
            // chat is read again from it, and the message is back to edit.
            model.startOver()
            restoredPrompt = RestoredPrompt(done.text, notice = notice)
        }
    }
}

@Composable
private fun AgentTranscript(
    app: AppModel, model: AgentChatModel, restart: AgentRestart?, sentCount: Int, ripple: SendRipple, top: androidx.compose.ui.unit.Dp, inset: () -> androidx.compose.ui.unit.Dp, working: Boolean,
    /** Quote a passage of an agent message (from Select Text). */
    onQuote: (AgentQuote) -> Unit = {},
    find: AgentFindState = remember { AgentFindState() },
    greetings: Christmas.GreetingScan = remember(model) { Christmas.GreetingScan() },
    /** A tap on the conversation let go of the keyboard. */
    onBlur: () -> Unit = {},
    endArrow: AgentEndArrow = remember { AgentEndArrow() },
    glide: AgentEndGlide = remember { AgentEndGlide() },
) {
    val list = rememberLazyListState()
    val arrival = LocalArrival.current
    val computer = LocalHerdrComputer.current
    val reduceMotion = LocalReduceMotion.current
    val scope = rememberCoroutineScope()
    val focusManager = LocalFocusManager.current
    val density = LocalDensity.current
    val slackPx = with(density) { bottomSlackDp.dp.toPx() }
    /** Whether new items keep the end in view. */
    var following by remember { mutableStateOf(true) }

    /** How far the end sits below the reading area. */
    fun endGap(): Float {
        val info = list.layoutInfo
        val last = info.visibleItemsInfo.lastOrNull() ?: return 0f
        if (last.index < info.totalItemsCount - 1) return Float.MAX_VALUE
        return (last.offset + last.size - (info.viewportEndOffset - info.afterContentPadding)).toFloat()
    }
    glide.gap = { endGap() }
    glide.waits = { model.handover.run { returning?.let { end(it) == null } == true } }
    val atBottom by remember { derivedStateOf { glide.on || endGap() <= slackPx } }

    val groups = remember(model.items) { AgentChatGroup.grouping(model.items) }
    // Sent from here and in neither the transcript nor the queue yet.
    val sending = model.chatSending
    val rows = remember(groups, sending, model.sentAs) { AgentRow.rows(groups, sending, model.sentAs) }
    val settledStepSig = remember(groups, working, model.paneID) {
        val trailingId = if (working) groups.lastOrNull()?.id else null
        var count = 0
        var toolCount = 0
        var lastId = ""
        for (g in groups) {
            if (!g.isSteps || g.id == trailingId) continue
            val tools = g.items.mapNotNull { it.tool }
            if (tools.isNotEmpty() && tools.all { it.done }) {
                count += 1
                toolCount += tools.size
                lastId = g.id
            }
        }
        "${model.paneID}|$count|$toolCount|$lastId"
    }
    LaunchedEffect(settledStepSig, computer) {
        val backend = app.backend(computer) ?: return@LaunchedEffect
        delay(60)
        model.resolveStepSummaries(backend, groups, working, pollScope = scope)
    }
    // Each recap under the group holding the item it follows, inside that
    // group's row: no row of its own, so the list's rows stay the groups.
    val recapRows = remember(groups, model.recaps, model.session) {
        val r = model.recaps
        if (r == null || !HerdrRecaps.sameSession(model.session, r.session)) emptyMap()
        else HerdrRecaps.byGroup(groups, r.recaps)
    }
    // The reply the Christmas stocking hangs under (Christmas.kt).
    val stockingRow = if (Christmas.isNear()) greetings.find(model.items, model.sending).reply else null
    // Messages sent while the agent was idle and not yet in the transcript:
    // each starts the next turn (AgentChatGroup.turn).
    var turnOpeners by remember { mutableStateOf(emptySet<String>()) }
    var sendingSeen by remember { mutableStateOf(emptySet<String>()) }
    val latestWorking by rememberUpdatedState(working)
    val sendingIDs = sending.map { it.id }.toSet()
    LaunchedEffect(sendingIDs) {
        val fresh = sendingIDs - sendingSeen
        // One sent again opens a turn too: the one at work is gone.
        turnOpeners = turnOpeners.intersect(sendingIDs) + (if (latestWorking) fresh.intersect(setOfNotNull(model.redoing)) else fresh)
        sendingSeen = sendingIDs
    }
    val turn = remember(model.items, sending, turnOpeners) { AgentChatGroup.turn(model.items, sending, turnOpeners) }
    val ends = remember(turn, working) { AgentTurnEnd.ends(turn, working) }
    val turnUsers = remember(turn) { AgentTurnEnd.turnUsers(turn) }
    val held = remember(turn, working) { AgentChatGroup.held(turn, working) }
    val liveThoughtID = remember(turn, working) { if (working && turn.lastOrNull()?.kind == HerdrChatItem.Kind.Thinking) turn.lastOrNull()?.id else null }
    val lastIndex = maxOf(0, rows.size - 1 + (if (model.hasOlder) 1 else 0))
    val listedRows by rememberUpdatedState(rows)
    // Jumps under way (the rail, a cite, Find), each to a row by its number:
    // no page of its own accord comes in above them.
    var jumps by remember { mutableIntStateOf(0) }
    suspend fun jumping(go: suspend () -> Unit) {
        jumps += 1
        try { go() } finally { jumps -= 1 }
    }

    /** Pins the end, then again without animation while rows that just
     *  appeared measured taller than first laid out. */
    fun scrollToEnd() {
        scope.launch {
            list.animateScrollToItem(maxOf(0, list.layoutInfo.totalItemsCount - 1), Int.MAX_VALUE / 2)
            delay(350)
            repeat(3) {
                if (!following || endGap() <= with(density) { 2.dp.toPx() }) return@launch
                list.scrollToItem(maxOf(0, list.layoutInfo.totalItemsCount - 1), Int.MAX_VALUE / 2)
                delay(120)
            }
        }
    }

    // A drag stops following; coming to rest resumes it only at the very end.
    // It leaves the keyboard alone, as in Alma's own chats: the transcript
    // scrolls under the composer while typing, and only a finger carried
    // down across the keyboard's edge (interactiveKeyboardDismiss) or a tap
    // on the conversation puts it away. Clearing focus on every drag shut
    // the keyboard the moment the reader scrolled to look something up.
    LaunchedEffect(list) {
        list.interactionSource.interactions.collect {
            if (it is DragInteraction.Start) {
                following = false
                find.fromEnd = false
            }
        }
    }
    LaunchedEffect(list) {
        snapshotFlow { Triple(list.isScrollInProgress, list.lastScrolledBackward, endGap()) }.collect { (scrolling, backward, gap) ->
            val threshold = with(density) { 2.dp.toPx() }
            if (scrolling && backward && gap > threshold && following) following = false
            if (!scrolling && !following) following = gap <= threshold
        }
    }
    // The first rows are laid out from the end, where the chat opens.
    // Laid out from the top and then scrolled, a chat's first screen was
    // composed and measured only to be replaced in the same frame
    // (postmortem/422).
    SideEffect {
        if (following && rows.isNotEmpty() && list.layoutInfo.totalItemsCount == 0) list.requestScrollToItem(lastIndex, Int.MAX_VALUE / 2)
    }
    // The end stays in view while following, as rows arrive and grow: the
    // page glides to a row that came ([AgentEndGlide]) and is pinned to one
    // that grew. (The keyboard's frames are pinned where the list is laid
    // out, below.)
    PinEndOnChange(list, rows, following) {
        val still = reduceMotion || arrival.share < 1f
        if (glide.settled(rows, list, still, scope, { following })) lastIndex else null
    }
    // Rows grow after they first lay out (markdown, images fetched from the
    // Mac): while following, any gap that opens at the end is closed, as
    // iOS's bottom-anchored scroll view does.
    LaunchedEffect(list) {
        snapshotFlow { if (glide.on) 0f else endGap() }.collect { gap ->
            if (following && !glide.on && !list.isScrollInProgress && gap > with(density) { 1.dp.toPx() } && list.layoutInfo.totalItemsCount > 0) {
                list.scrollToItem(list.layoutInfo.totalItemsCount - 1, Int.MAX_VALUE / 2)
            }
        }
    }
    // A message sent is a message the reader wants to see land, wherever
    // they were reading.
    LaunchedEffect(sentCount) {
        if (sentCount == 0) return@LaunchedEffect
        following = true
        if (reduceMotion) scrollToEnd() else glide.toEnd(list, scope) { following }
    }

    /** The list row of the group holding item [id], if listed. */
    fun rowOf(id: String): Int? {
        val i = groups.indexOfFirst { g -> g.items.any { it.id == id } }
        return if (i < 0) null else i + (if (model.hasOlder) 1 else 0)
    }
    /** Brings row [index] into the reading area with the point [y] of the
     *  way down it at the same point of the way down the area (SwiftUI's
     *  scrollTo anchor). Reduce Motion: there at once. */
    suspend fun reveal(index: Int, y: Float) {
        if (list.layoutInfo.visibleItemsInfo.none { it.index == index }) {
            if (reduceMotion) list.scrollToItem(index) else list.animateScrollToItem(index)
        }
        val info = list.layoutInfo
        val row = info.visibleItemsInfo.firstOrNull { it.index == index } ?: return
        val readBottom = (info.viewportEndOffset - info.afterContentPadding).toFloat()
        val delta = (row.offset + row.size * y) - readBottom * y
        if (reduceMotion) list.scrollBy(delta) else list.animateScrollBy(delta, Motion.settle())
    }

    // A cite card tapped: the jump to its source, and the source's passage
    // marked (or, not found there, the row lit) for a moment.
    var citeJump by remember { mutableStateOf<AgentCiteJump?>(null) }
    var markedRow by remember { mutableStateOf<String?>(null) }
    var citeMark by remember { mutableStateOf<Cite?>(null) }
    var markOn by remember { mutableStateOf(false) }
    var flashedRow by remember { mutableStateOf<String?>(null) }
    var impactToken by remember { mutableIntStateOf(0) }
    var unseenBelow by remember(model.paneID) { mutableIntStateOf(0) }
    var lastSeenItemId by remember(model.paneID) { mutableStateOf<String?>(null) }
    LaunchedEffect(model.items.size, model.items.lastOrNull()?.id) {
        val last = model.items.lastOrNull()
        val prevId = lastSeenItemId
        lastSeenItemId = last?.id
        if (prevId != null && last != null && last.id != prevId && !atBottom && last.kind != HerdrChatItem.Kind.User) {
            unseenBelow += 1
        }
    }
    LaunchedEffect(atBottom) {
        if (atBottom) unseenBelow = 0
    }
    val markLevel by animateFloatAsState(
        if (markOn) 1f else 0f,
        tween(if (markOn) 160 else 280, easing = CubicBezierEasing(0.23f, 1f, 0.32f, 1f)),
        label = "cite-mark",
    )
    // As in Alma's own chats: up to the source, then its passage marked; a
    // passage not found there lights the row. A newer jump takes over.
    LaunchedEffect(citeJump) {
        val jump = citeJump ?: return@LaunchedEffect
        val id = jump.cite.messageId
        following = false
        markedRow = null
        citeMark = null
        markOn = false
        flashedRow = null
        val index = rowOf(id) ?: return@LaunchedEffect
        jumping {
            reveal(index, 0.5f)
            // Rows the lazy list only estimated are measured on the way: once
            // more, where they really are.
            delay(350)
            rowOf(id)?.let { reveal(it, 0.5f) }
        }
        if (jump.cite.isMarkable(HerdrQuote.shown(model.items.firstOrNull { it.id == id }?.text ?: ""))) {
            // On a frame later (so it fades in), held to be read, faded out, gone.
            markedRow = id
            citeMark = jump.cite
            // Drawn once unlit first (two frames: the first may compose both).
            androidx.compose.runtime.withFrameNanos { }
            androidx.compose.runtime.withFrameNanos { }
            markOn = true
            delay(160L + 900L)
            markOn = false
            delay(300)
            citeMark = null
            markedRow = null
        } else {
            flashedRow = id
            impactToken += 1
            delay(1060)
            if (flashedRow == id) flashedRow = null
        }
    }
    val cites = remember(model.items, model.sending, model.paneID) { HerdrQuote.cites(model.items + model.sending, model.paneID) }
    val jumper = remember(model) { CiteJumper(isListed = { id -> model.items.any { it.id == id } }, jump = { citeJump = AgentCiteJump(it) }) }
    val markColor = Theme.accent.copy(alpha = if (LocalDark.current) 0.32f else 0.22f)

    // Find. Counts the matches again: the same query (the agent wrote
    // more, a page came in above) stays on the same match; a new one starts
    // at the latest match when the chat is read at its end, at the first
    // when scrolled up, as on the desktop.
    fun refind(queryChanged: Boolean) {
        if (!find.open) return
        val prev = find.current
        val findCites = if (model.sending.isEmpty()) cites else HerdrQuote.cites(model.items, model.paneID)
        val hits = AgentFind.hits(find.query, model.items, findCites, find.cache)
        find.hits = hits
        if (!queryChanged && prev != null) {
            val i = hits.indexOfFirst { it.item == prev.item && it.line == prev.line && it.occ == prev.occ }.takeIf { it >= 0 }
                ?: hits.indexOfLast { it.item == prev.item }.takeIf { it >= 0 }
            if (i != null) {
                find.index = i
                return
            }
        }
        if (hits.isEmpty()) {
            find.index = 0
            return
        }
        if (!queryChanged && prev != null) {
            find.index = minOf(find.index, hits.size - 1)
            return
        }
        find.fromEnd = find.fromEnd || atBottom
        find.index = if (find.fromEnd) hits.size - 1 else 0
        find.reveal += 1
    }
    // Find moved to another match (not more letters typed on the same
    // one): its mark pops once; Reduce Motion keeps it still, marked.
    val findPopKey = if (find.open && find.trimmed.isNotEmpty()) AgentFind.popKey(find.current) else null
    LaunchedEffect(findPopKey) {
        if (findPopKey == null || reduceMotion) return@LaunchedEffect
        find.pop.snapTo(0f)
        find.pop.animateTo(1f, tween(AgentFind.POP_MILLIS, easing = LinearEasing))
        find.pop.snapTo(0f)
    }
    var findSeen by remember { mutableStateOf<Pair<Boolean, String>?>(null) }
    LaunchedEffect(find.open, find.trimmed, model.items) {
        val key = find.open to find.trimmed
        val changed = findSeen != key
        findSeen = key
        refind(changed)
    }
    /** Loads the page before the first row, the row being read staying
     *  where it is, wherever a finger took it while the page was on its way.
     *  False when the page didn't come. */
    suspend fun loadOlderHolding(): Boolean {
        val backend = app.backend(computer) ?: return false
        if (!model.loadOlder(backend)) return false
        // Following, the end is what stays (PinEndOnChange).
        if (following) return true
        // The list as last laid out, the page not in it yet.
        val laid = list.layoutInfo.visibleItemsInfo
        val anchor = laid.firstOrNull { it.key != "older" } ?: return true
        val now = AgentRow.rows(AgentChatGroup.grouping(model.items), model.chatSending, model.sentAs)
        // The list holds its first row by its key, a fling going on. Not when
        // that is the row over the messages, which goes up with the page, nor
        // when the page's last steps and the first ones here are one row now.
        val held = laid.firstOrNull { it.index == list.firstVisibleItemIndex }?.key
        if (held != "older" && now.any { it.key == held }) return true
        val item = listedRows.firstOrNull { it.key == anchor.key }?.group?.id ?: return true
        val i = now.indexOfFirst { r -> r.group.items.any { it.id == item } }
        // Before the next layout, so no frame shows the rows pushed down.
        if (i >= 0) list.requestScrollToItem(i + (if (model.hasOlder) 1 else 0), -anchor.offset)
        return true
    }
    // Earlier messages come as the top draws near, with nothing to tap: a
    // screen or so ahead, again while a page folded to a row or two, and
    // after a while when one didn't come. A page asked for is not given up
    // because the reader scrolled on.
    LaunchedEffect(list, model, computer) {
        while (true) {
            snapshotFlow {
                val laid = list.layoutInfo.visibleItemsInfo
                model.hasOlder && !model.loadingOlder && !find.loading && jumps == 0 && arrival.begun &&
                    laid.isNotEmpty() && listedRows.isNotEmpty() &&
                    (!following || !list.canScrollBackward) &&
                    list.firstVisibleItemIndex <= maxOf(4, laid.size)
            }.first { it }
            delay(if (loadOlderHolding()) 100 else 3000)
        }
    }
    /** Up past the first match: earlier messages, a page at a time, until
     *  one holds a match. */
    fun findOlder() {
        val first = find.hits.firstOrNull()
        find.loading = true
        following = false
        scope.launch {
            try {
                repeat(20) {
                    val before = model.items.size
                    // Or the one the list asked for, if it is on its way already.
                    if (model.loadingOlder) while (model.loadingOlder) delay(50) else loadOlderHolding()
                    // Gone from the page, or the page didn't come.
                    if (!find.open || model.items.size == before) return@launch
                    refind(queryChanged = false)
                    // The matches above the one that was first, if the page had any.
                    val above = first?.let { f -> find.hits.indexOfFirst { it.item == f.item && it.line == f.line && it.occ == f.occ } }
                        ?.takeIf { it >= 0 } ?: find.hits.size
                    if (above > 0) {
                        find.index = above - 1
                        find.reveal += 1
                        return@launch
                    }
                    if (!model.hasOlder) {
                        // Nothing further back: round to the latest, as
                        // stepping up from the first match does.
                        if (find.hits.isNotEmpty()) {
                            find.index = find.hits.size - 1
                            find.reveal += 1
                        }
                        return@launch
                    }
                }
            } finally {
                find.loading = false
            }
        }
    }
    /** Up (-1) or down (1) a match, round the ends; up past the first
     *  match reads earlier messages while there are any. */
    fun findStep(d: Int) {
        if (find.loading) return
        find.fromEnd = false
        if (d < 0 && (find.index == 0 || find.hits.isEmpty()) && model.hasOlder) {
            findOlder()
            return
        }
        val n = find.hits.size
        if (n == 0) return
        find.index = ((find.index + d) % n + n) % n
        find.reveal += 1
    }
    SideEffect { find.stepper = { findStep(it) } }
    DisposableEffect(find) { onDispose { find.stepper = null } }
    // Scrolls the current match into view: the row's point as far down as
    // the match is put as far down the screen, so a long reply shows the
    // match rather than its middle.
    LaunchedEffect(find.reveal) {
        if (find.reveal == 0) return@LaunchedEffect
        val hit = find.current ?: return@LaunchedEffect
        following = false
        val y = hit.depth.toFloat().coerceIn(0.2f, 0.8f)
        val row = rowOf(hit.item) ?: return@LaunchedEffect
        jumping {
            reveal(row, y)
            // Rows the lazy list only estimated are measured on the way: once
            // more, where they really are.
            delay(350)
            if (find.current == hit) rowOf(hit.item)?.let { reveal(it, y) }
        }
    }
    val dark = LocalDark.current
    // A sent widget is a WebView, and the blur source is drawn again into
    // the bars' blur, an offscreen layer: on a Vulkan renderer the WebView's
    // draw there trips Chromium (SIGTRAP in drawVk on the RenderThread) and
    // the app closed as the chat opened (yetone/alma-releases#962). As in
    // ChatView, a chat holding one keeps its bars unblurred.
    val transcript = model.items
    val holdsWidget = remember(transcript) { transcript.any { item -> HerdrSent.sends(item.tool).any { it.widget } } }

    CompositionLocalProvider(
        LocalHerdrPaneID provides model.paneID,
        LocalHerdrCites provides cites,
        LocalHerdrTurnUsers provides turnUsers,
        LocalHerdrQuote provides onQuote,
        LocalCiteJumper provides jumper,
        // The same lambda each time: a new one, through a static local,
        // composed every row again whenever the transcript did.
        me.yetone.alma.chat.LocalListScrolling provides remember(list) { { list.isScrollInProgress } },
        // A picture that takes its real size holds the end in that frame,
        // not a frame later (postmortem/742).
        me.yetone.alma.support.LocalKeepsEnd provides remember(list, glide) {
            {
                val n = list.layoutInfo.totalItemsCount
                if (n > 0 && following && !glide.on && !list.isScrollInProgress) list.requestScrollToItem(n - 1, Int.MAX_VALUE / 2)
            }
        },
    ) {
        LazyColumn(
            state = list,
            modifier = Modifier.fillMaxSize().pinsEndOnInset(list, inset, { glide.rising }) { following }.then(if (holdsWidget) Modifier else Modifier.glassSource()).sendRipple(ripple).touchRipple().rowsGoingOut(model.handover) { glide.toCome() }.interactiveKeyboardDismiss()
                // A mouse wheel or trackpad scroll upward disengages auto-follow
                // on the first notch without emitting DragInteraction.Start.
                .pointerInput(list) {
                    awaitPointerEventScope {
                        while (true) {
                            val event = awaitPointerEvent(PointerEventPass.Initial)
                            if (event.type == PointerEventType.Scroll && event.changes.any { it.scrollDelta.y < 0f }) {
                                following = false
                            }
                        }
                    }
                }
                .pointerInput(Unit) {
                // A tap on the conversation puts the keyboard away, as in Alma's own chats.
                awaitEachGesture {
                    awaitFirstDown(requireUnconsumed = false)
                    if (waitForUpOrCancellation() != null) {
                        focusManager.clearFocus()
                        onBlur()
                    }
                }
            }.arrivesFromEnd(),
            contentPadding = remember(top, inset, glide, density) { InsetPadding(Theme.Spacing.gutter, top + 12.dp) { inset() + 11.dp + with(density) { glide.room.toDp() } } },
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            // The page's first frame is its bars; the rows come with the slide.
            if (!arrival.begun) return@LazyColumn
            if (model.hasOlder) {
                item("older", contentType = "older") {
                    Box(
                        Modifier.fillMaxWidth().padding(vertical = 6.dp).pressable {
                            // It loads by itself; a tap is for a page that
                            // didn't come. The row being read stays where it
                            // is, and rows streaming in at the end don't pull
                            // it away.
                            following = false
                            scope.launch { loadOlderHolding() }
                        },
                        contentAlignment = Alignment.Center,
                    ) {
                        // As tall with either: it changes by itself, and
                        // what is being read under it mustn't move.
                        val loading = model.loadingOlder
                        T("Load earlier messages", IosFont.footnote, Theme.accent, Modifier.heightIn(min = 20.dp).alpha(if (loading) 0f else 1f))
                        if (loading) Spinner()
                    }
                }
            }
            // Tool calls and thinking between two messages fold into one line.
            // Rows of a kind reuse each other's nodes as they scroll in.
            // One sent from here is listed once, before and after the
            // transcript has it: its row stays as it is and nothing moves.
            items(rows, key = { it.key }, contentType = { if (it.group.isSteps) "steps" else it.group.items[0].kind.name }) { row ->
                val group = row.group
                val marked = citeMark?.takeIf { c -> markedRow != null && group.items.any { it.id == markedRow } }
                val citeMarks: TextMarker? = remember(marked, markColor) { marked?.let { c -> citeMarker(c, markColor) { markLevel } } }
                // Only what was said and what the agent answered is searched.
                val findMark = find.mark(group.id)?.takeIf { !group.isSteps && group.items[0].kind.let { it == HerdrChatItem.Kind.User || it == HerdrChatItem.Kind.Assistant } }
                val findMarks: TextMarker? = remember(findMark, dark) { findMark?.let { AgentFind.marker(it, dark) { find.pop.value } } }
                // A passage the cite marks wins over the matches in it.
                val marker: TextMarker? = remember(citeMarks, findMarks) {
                    when {
                        citeMarks == null -> findMarks
                        findMarks == null -> citeMarks
                        else -> TextMarker { t -> citeMarks.marks(t).ifEmpty { findMarks.marks(t) } }
                    }
                }
                // Words flown in land as they stay, and those from the queue
                // come as a bubble: no fade under them. The page's glide moves
                // the rows, never the list itself.
                val brought = !row.sending || model.flight.key == row.key || model.handover.hides(BubbleHandover.Spot(BubbleHandover.Place.Chat, row.key))
                Column(
                    if (row.fromHere) Modifier.animateItem(fadeInSpec = if (brought) null else Motion.snappy(), placementSpec = null, fadeOutSpec = null) else Modifier,
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    CompositionLocalProvider(LocalTextMarker provides marker, LocalAgentRowKey provides row.key) {
                        val hit = flashedRow != null && group.items.any { it.id == flashedRow }
                        Box(Modifier.impactFrame(if (hit) impactToken else null, cornerRadius = 16.dp)) {
                            AgentChatGroupView(
                                group,
                                held = group.isSteps && group.id in held,
                                liveThought = group.isSteps && liveThoughtID != null && group.items.lastOrNull()?.id == liveThoughtID,
                            )
                        }
                    }
                    if (row.sending) return@Column
                    if (group.id == stockingRow) ChristmasGreetingStocking()
                    ends[group.id]?.let { AgentTurnFooter(it) }
                    recapRows[group.id]?.let { AgentChatItemView(it.asItem()) }
                    RestartLine(restart, group)
                }
            }
        }
    }

    // Every message sent in the session, a tick each at the right edge:
    // the computer lists them all, the loaded page holding only the latest.
    // Asked again when the session changes or a message comes in.
    val newestSent = model.items.lastOrNull { it.kind == HerdrChatItem.Kind.User }?.id
    LaunchedEffect(app.connectionGeneration, model.session, newestSent) {
        val backend = app.backend(computer) ?: return@LaunchedEffect
        model.loadTurns(backend)
    }
    val railMarks = remember(model.turns, model.items, sending) { AgentRail.marks(model.turns, model.items, sending) }
    /** The list row of a sent message: its own group, or its row among
     *  those being sent; null while it's on a page not loaded. Read from
     *  the model as it is now, for a jump that loads pages on the way. */
    fun railRow(id: String): Int? = AgentRail.rows(AgentChatGroup.grouping(model.items), model.chatSending, model.hasOlder)[id]
    // The mark being read looks its rows up here, in the rows as they are
    // composed: grouped anew for every mark, on every frame of a scroll, the
    // transcript was a quarter of the main thread (X: @Orz_C, postmortem/411).
    val composedRows = remember(groups, sending, model.hasOlder) { AgentRail.rows(groups, sending, model.hasOlder) }
    val railCurrent = me.yetone.alma.chat.rememberTurnRailCurrent(list, railMarks, rowOf = { composedRows[it] })
    var railJumpJob by remember(model.paneID) { mutableStateOf<kotlinx.coroutines.Job?>(null) }
    me.yetone.alma.chat.TurnRail(
        if (find.open) emptyList() else railMarks,
        railCurrent,
        Modifier.padding(top = top).bottomInset(inset),
    ) { id ->
        railJumpJob?.cancel()
        following = false
        railJumpJob = scope.launch { jumping {
            var row = railRow(id)
            var loaded = false
            if (row == null && model.hasOlder) {
                val backend = app.backend(computer) ?: return@jumping
                if (!model.loadUntil(id, backend)) return@jumping
                loaded = true
                row = railRow(id)
            }
            row ?: return@jumping
            // The rows just loaded are in the list from the next frame.
            if (loaded) withFrameNanos { }
            if (reduceMotion || loaded || model.items.size > 200) list.scrollToItem(row) else list.animateScrollToItem(row)
            // Again, where it really is once the rows on the way measured.
            // A page asked for before may have come in above meanwhile.
            delay(350)
            if (!list.isScrollInProgress) list.scrollToItem(railRow(id) ?: row)
            flashedRow = id
            impactToken += 1
        } }
    }

    // Only the arrow animates. It sits on the reply chips' line when they
    // leave room for it there (the composer draws it then), else above
    // the composer.
    val away = !atBottom && model.items.isNotEmpty()
    SideEffect {
        endArrow.away = away
        endArrow.unseenBelow = unseenBelow
        endArrow.working = working
        endArrow.go = {
            unseenBelow = 0
            following = true
            scrollToEnd()
        }
    }
    DisposableEffect(endArrow) { onDispose { endArrow.away = false } }
    Box(Modifier.fillMaxSize().bottomInset(inset), contentAlignment = Alignment.BottomEnd) {
        AnimatedVisibility(
            away && !endArrow.onChips,
            enter = scaleIn(Motion.snappy(), initialScale = 0.6f) + fadeIn(Motion.snappy()),
            exit = scaleOut(Motion.snappy(), targetScale = 0.6f) + fadeOut(Motion.snappy()),
        ) {
            EndArrowButton(endArrow.unseenBelow, endArrow.working, Modifier.padding(16.dp)) { endArrow.go() }
        }
    }
}

/** Where the transcript's scroll-to-bottom arrow goes: above the composer,
 *  or on the reply chips' line when they leave room at its end, as the
 *  chips are a row of 38dp buttons with nothing beside them. */
@Stable
class AgentEndArrow {
    /** The transcript is away from its end: the arrow shows. */
    var away by mutableStateOf(false)
    /** New non-user messages arrived while scrolled away from bottom. */
    var unseenBelow by mutableIntStateOf(0)
    /** Whether the agent is actively working below. */
    var working by mutableStateOf(false)
    /** The chips are up and leave room at their end. */
    var chipRoom by mutableStateOf(false)
    /** The composer is folded away (finding). */
    var folded by mutableStateOf(false)
    /** Back to the end, following again. */
    var go: () -> Unit = {}
    val onChips: Boolean get() = chipRoom && !folded
}

@Composable
private fun EndArrowButton(unseen: Int = 0, working: Boolean = false, modifier: Modifier = Modifier, onClick: () -> Unit) {
    val pill = unseen > 0 || working
    val label = when {
        unseen > 0 -> L10n.tr("Jump to $unseen new")
        working -> L10n.tr("Follow live reply")
        else -> L10n.tr("Scroll to bottom")
    }
    Row(
        modifier
            .defaultMinSize(minWidth = 38.dp, minHeight = 38.dp)
            .floatingChrome(CircleShape)
            .pressable {
                Haptics.selection()
                onClick()
            }
            .padding(horizontal = if (pill) 11.dp else 0.dp)
            .semantics { contentDescription = label },
        horizontalArrangement = Arrangement.spacedBy(5.dp, Alignment.CenterHorizontally),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Sym("arrow.down", IosFont.body.semibold, Theme.Text.primary)
        if (unseen > 0) {
            T(
                if (unseen > 99) "99+" else "$unseen",
                IosFont.caption.semibold.copy(fontFeatureSettings = "tnum"),
                Theme.Text.primary,
            )
        } else if (working) {
            me.yetone.alma.design.BreathingDot(
                color = Theme.Text.primary.copy(alpha = 0.65f),
                size = 5.dp,
                breathing = true,
            )
        }
    }
}

/** Folded to no height and faded out ([visible] 0), still composed, so
 *  what it holds is there when it unfolds; [folded] takes it out of reach. */
private fun Modifier.foldedAway(folded: Boolean, visible: Float): Modifier =
    this.graphicsLayer { alpha = visible }.then(
        if (!folded) Modifier
        else Modifier.clipToBounds()
            .layout { m, c ->
                val p = m.measure(c.copy(minHeight = 0))
                layout(p.width, 0) { p.place(0, 0) }
            }
            .clearAndSetSemantics { },
    )

/** The row a cite card jumped to, when its passage can't be marked there:
 *  an accent wash, in fast and out fast. A fade only, so Reduce Motion
 *  keeps it. */
@Composable
private fun Modifier.rowFlash(on: Boolean): Modifier {
    val a by animateFloatAsState(
        if (on) 1f else 0f,
        tween(if (on) 160 else 280, easing = CubicBezierEasing(0.23f, 1f, 0.32f, 1f)),
        label = "row-flash",
    )
    val color = Theme.accent
    return drawBehind {
        if (a > 0f) {
            val dx = 4.dp.toPx()
            val dy = 4.dp.toPx()
            drawRoundRect(
                color.copy(alpha = 0.14f * a),
                topLeft = androidx.compose.ui.geometry.Offset(-dx, -dy),
                size = androidx.compose.ui.geometry.Size(size.width + 2 * dx, size.height + 2 * dy),
                cornerRadius = androidx.compose.ui.geometry.CornerRadius(16.dp.toPx()),
            )
        }
    }
}

/** Where the new process starts: "Restarted · 18:32". */
@Composable
private fun RestartLine(restart: AgentRestart?, group: AgentChatGroup) {
    val at = restart?.finished
    if (restart == null || !restart.anchored || at == null || group.items.none { it.id == restart.afterItemID }) return
    val time = remember(at) {
        java.time.format.DateTimeFormatter.ofLocalizedTime(java.time.format.FormatStyle.SHORT)
            .format(at.atZone(java.time.ZoneId.systemDefault()))
    }
    Row(Modifier.fillMaxWidth().padding(vertical = 2.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Hairline(Modifier.weight(1f))
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            Sym("arrow.clockwise", IosFont.caption.medium, Theme.Text.tertiary)
            T("Restarted · $time", IosFont.caption.medium, Theme.Text.tertiary, maxLines = 1)
        }
        Hairline(Modifier.weight(1f))
    }
}

/** Shown while the agent works: Alma at her laptop, what the agent is
 *  doing, how long the turn has run, and a way to stop it. */
@Composable
private fun WorkingBar(
    agents: AgentsModel, pane: HerdrPane, activity: String?, turnStart: java.time.Instant?, stopping: Boolean = false, stop: () -> Unit,
    /** Set a while into the turn: the hint over Alma offers the games. */
    tipDue: (Boolean) -> Unit = {},
    /** Opens the games, given when the turn started. */
    bubbles: (java.time.Instant) -> Unit = {},
) {
    val scope = rememberCoroutineScope()
    val appeared = remember { java.time.Instant.now() }
    var menu by remember { mutableStateOf(false) }
    /** The turn's start, unless the transcript's is missing or implausible
     *  (a clock off between computer and phone, or a turn started by
     *  something other than a message), and then when this bar showed up. */
    val start = turnStart?.takeIf {
        it < appeared.plusSeconds(60) && java.time.Duration.between(it, appeared).seconds < 6 * 3600
    } ?: appeared
    val due by rememberUpdatedState(tipDue)
    DisposableEffect(Unit) { onDispose { due(false) } }
    LaunchedEffect(start) {
        val dev = me.yetone.alma.support.DevFlags.env("ALMA_DEV_BUBBLES")
        if (dev != null) {
            due(true)
            if (dev.contains("open")) { kotlinx.coroutines.delay(1500); bubbles(start) }
            return@LaunchedEffect
        }
        val wait = java.time.Duration.between(java.time.Instant.now(), start.plusSeconds(WORKING_BAR_TIP_AFTER)).toMillis()
        if (wait > 0) kotlinx.coroutines.delay(wait)
        due(true)
    }
    Row(
        Modifier.fillMaxWidth().height(44.dp)
            .floatingChrome(CircleShape)
            .padding(start = 14.dp, end = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        AlmaBusy(modifier = Modifier.pressable(scale = 1f, dim = 1f) { Haptics.selection(); bubbles(start) }.semantics { contentDescription = "Bubble Wrap" })
        // Swapped at once: a crossfade under the shimmer showed both commands.
        T(
            if (stopping) "Stopping…" else activity ?: "Working…", IosFont.footnote, Theme.Text.secondary,
            Modifier.weight(1f).shimmer(true),
            maxLines = 1, overflow = TextOverflow.MiddleEllipsis,
        )
        ElapsedText(start, IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.tertiary)
        val stopAnchor = rememberContextMenuAnchor()
        Box {
            Row(
                Modifier.contextMenuAnchor(stopAnchor).pressable(enabled = !stopping, onLongClick = {
                    // A stuck agent: the hand is already on Stop.
                    Haptics.impact(Haptics.Impact.Medium)
                    menu = true
                }) { stop() }
                    .clip(CircleShape).background(Theme.Text.primary.copy(alpha = 0.08f))
                    .padding(horizontal = 12.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                // Pressed, a spinner stands in its place until the agent stops.
                Box(contentAlignment = Alignment.Center) {
                    Row(
                        Modifier.graphicsLayer { alpha = if (stopping) 0f else 1f },
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Sym("stop.fill", IosFont.footnote.semibold, Theme.Text.primary)
                        T("Stop", IosFont.footnote.semibold, Theme.Text.primary, maxLines = 1)
                    }
                    if (stopping) Spinner(SpinnerSize.small, Sys.secondaryLabel)
                }
            }
            IosContextMenu(
                menu, { menu = false },
                listOf(MenuItem("Stop", symbol = "stop.fill") { stop() }) +
                    (if (pane.canRestart) listOf(MenuItem.Divider) + restartMenuItems(agents, pane) else emptyList()),
                stopAnchor, previewShape = CircleShape, menuCentered = true,
            ) {
                Row(
                    Modifier.fillMaxSize().background(Theme.Text.primary.copy(alpha = 0.08f)),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally),
                ) {
                    Sym("stop.fill", IosFont.footnote.semibold, Theme.Text.primary)
                    T("Stop", IosFont.footnote.semibold, Theme.Text.primary, maxLines = 1)
                }
            }
        }
    }
}

/** How long the agent works before the games' hint shows (seconds). */
private const val WORKING_BAR_TIP_AFTER = 20L
/** Alma's middle, from the working bar's leading edge: the hint's tail points there. */
private val WORKING_BAR_ALMA_X = (14 + 12).dp

/** A restart under way, in three steps, or why it didn't work. */
@Composable
private fun AgentSnoozeRecoveryBar(pane: HerdrPane, agents: AgentsModel, chat: AgentChatModel? = null) {
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    var pickingModel by remember { mutableStateOf(false) }
    var now by remember { mutableStateOf(java.time.Instant.now()) }
    LaunchedEffect(pane.id, pane.scheduledResume?.sendAt) {
        while (true) {
            now = java.time.Instant.now()
            val sr = pane.scheduledResume
            val waitMs = if (sr != null && java.time.Duration.between(now, sr.sendAt).seconds < 120) 1_000L else 15_000L
            kotlinx.coroutines.delay(waitMs)
        }
    }
    val sr = pane.scheduledResume?.takeIf { it.sendAt.isAfter(now) }
    val ul = pane.usageLimit
    val isManual = sr?.isManualWakeOnly == true
    val switchKind = AgentSessionPick.kindFor(pane.agent)?.takeIf { it != AgentKind.OpenCode }
    val switchPick = if (ul != null && switchKind != null && chat != null) {
        val agentName = pane.agent ?: switchKind.raw
        remember(pane.id, chat, agentName) {
            AgentSessionPick({ agents.launchCatalog(switchKind, pane.cwd) }, chat, agy = agentName == "agy", agent = agentName) { cmd, takeBack ->
                if (busy) return@AgentSessionPick
                busy = true
                scope.launch {
                    try {
                        val screen = agents.screenBeforeSwitch(pane, cmd)
                        agents.prompt(pane, cmd)
                        // Refused: on the same model it would only hit the limit again.
                        if (agents.codexRefusal(pane, screen) != null) {
                            takeBack()
                            return@launch
                        }
                        kotlinx.coroutines.delay(600)
                        runCatching { agents.resumeNow(pane, L10n.tr("Continue"), sendPrompt = true) }
                    } catch (_: Throwable) {
                    } finally {
                        busy = false
                    }
                }
            }
        }
    } else null
    LaunchedEffect(switchPick) { switchPick?.load(this) }

    Column(
        Modifier.padding(horizontal = Theme.Spacing.gutter).fillMaxWidth()
            .floatingChrome(RoundedCornerShape(24.dp))
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Sym(if (sr != null) "clock" else "exclamationmark.triangle", IosFont.footnote, Theme.Text.secondary, Modifier.padding(top = 1.dp))
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                if (ul != null) {
                    T(ul.title(now), IosFont.footnote.semibold, Theme.Text.primary, maxLines = 2)
                    T(ul.message, IosFont.caption, Theme.Text.secondary, maxLines = 2)
                }
                if (sr != null) {
                    T(HerdrSnoozeFormat.subtitleWithTarget(sr.sendAt, !isManual, now), IosFont.caption, Theme.Text.secondary, maxLines = 1)
                }
            }
        }
        Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            if (sr != null) {
                RestartChip(if (isManual) "Wake Now" else "Resume Now", "arrow.clockwise") {
                    if (busy) return@RestartChip
                    busy = true
                    Haptics.selection()
                    scope.launch {
                        try {
                            runCatching { agents.resumeNow(pane, sr.text.ifEmpty { null }, sendPrompt = !isManual) }
                        } finally {
                            busy = false
                        }
                    }
                }
                RestartChip("Cancel Snooze", "xmark") {
                    if (busy) return@RestartChip
                    busy = true
                    Haptics.selection()
                    scope.launch {
                        try {
                            runCatching { agents.cancelScheduledResume(pane) }
                        } finally {
                            busy = false
                        }
                    }
                }
            } else if (ul != null) {
                val fallbackSecs = when (ul.windowKind) {
                    "monthly" -> 6L * 3600L
                    "weekly" -> 2L * 3600L
                    "daily" -> 30L * 60L
                    else -> 15L * 60L
                }
                val target = ul.resetAt?.takeIf { it.isAfter(now) }?.plusSeconds(30) ?: now.plusSeconds(fallbackSecs)
                RestartChip(L10n.tr("Resume at ${HerdrSnoozeFormat.target(target, now)}"), "clock") {
                    if (busy) return@RestartChip
                    busy = true
                    Haptics.selection()
                    scope.launch {
                        try {
                            runCatching { agents.scheduleResume(pane, target, L10n.tr("Continue"), "usage_limit") }
                        } finally {
                            busy = false
                        }
                    }
                }
                RestartChip("Resume Now", "arrow.clockwise") {
                    if (busy) return@RestartChip
                    busy = true
                    Haptics.selection()
                    scope.launch {
                        try {
                            runCatching { agents.resumeNow(pane, L10n.tr("Continue"), sendPrompt = true) }
                        } finally {
                            busy = false
                        }
                    }
                }
            }
            if (switchPick != null) {
                RestartChip("Switch Model", "sparkles") {
                    if (busy) return@RestartChip
                    Haptics.selection()
                    switchPick.load(scope)
                    pickingModel = true
                }
            }
        }
    }
    if (pickingModel && switchPick != null) {
        AgentModelSheet(switchPick, onDismiss = { pickingModel = false })
    }
}

@Composable
private fun RestartBar(restart: AgentRestart, showScreen: () -> Unit, dismiss: () -> Unit, retry: () -> Unit) {
    val failed = restart.phase as? AgentRestart.Phase.Failed
    if (failed != null) {
        Column(
            Modifier.padding(horizontal = Theme.Spacing.gutter).fillMaxWidth()
                .floatingChrome(RoundedCornerShape(24.dp))
                .padding(14.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Sym("exclamationmark.triangle.fill", IosFont.footnote, Theme.Text.destructive, Modifier.padding(top = 1.dp))
                T(failed.message, IosFont.footnote, Theme.Text.primary, Modifier.weight(1f))
                Box(
                    Modifier.size(24.dp).pressable { dismiss() }.semantics { contentDescription = "Dismiss" },
                    contentAlignment = Alignment.Center,
                ) { Sym("xmark", IosFont.caption.semibold, Theme.Text.tertiary) }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                RestartChip("Retry", "arrow.clockwise") {
                    Haptics.impact(Haptics.Impact.Medium)
                    retry()
                }
                RestartChip("Show Screen", "terminal") {
                    Haptics.selection()
                    showScreen()
                }
            }
        }
        return
    }
    val step = when (restart.phase) {
        AgentRestart.Phase.Quitting -> 0
        AgentRestart.Phase.Reopening -> 1
        else -> 2
    }
    val title = when (restart.phase) {
        AgentRestart.Phase.Quitting -> "Quitting ${restart.agentName}…"
        AgentRestart.Phase.Reopening -> "Reopening the session…"
        else -> "${restart.agentName} is back"
    }
    Row(
        Modifier.padding(horizontal = Theme.Spacing.gutter).fillMaxWidth()
            .floatingChrome(CircleShape)
            .padding(horizontal = 14.dp, vertical = 6.dp)
            .heightIn(min = 28.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(Modifier.size(24.dp), contentAlignment = Alignment.Center) {
            AnimatedContent(step == 2, transitionSpec = {
                (scaleIn(Motion.snappy()) + fadeIn(Motion.snappy())) togetherWith fadeOut(Motion.snappy())
            }, label = "restartIcon") { done ->
                if (done) Sym("checkmark.circle.fill", IosFont.body, AgentStatus.Done.color)
                else Spinner(SpinnerSize.small)
            }
        }
        AnimatedContent(title, Modifier.weight(1f), transitionSpec = { fadeIn(Motion.snappy()) togetherWith fadeOut(Motion.snappy()) }, label = "restartTitle") {
            T(it, IosFont.footnote, Theme.Text.secondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            repeat(3) { i ->
                val alpha by androidx.compose.animation.core.animateFloatAsState(if (i <= step) 0.75f else 0.15f, Motion.snappy(), label = "dot")
                Box(Modifier.size(6.dp).clip(CircleShape).background(Theme.Text.primary.copy(alpha = alpha)))
            }
        }
        if (step < 2) ElapsedText(restart.started, IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.tertiary)
    }
}

@Composable
private fun RestartChip(title: String, symbol: String, action: () -> Unit) {
    Row(
        Modifier.pressable { action() }
            .clip(CircleShape).background(Theme.Text.primary.copy(alpha = 0.08f))
            .padding(horizontal = 12.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Sym(symbol, IosFont.footnote.semibold, Theme.Text.primary)
        T(title, IosFont.footnote.semibold, Theme.Text.primary, maxLines = 1)
    }
}

/** What a pending question is about: the tool, what it does, the command
 *  and any warning, read off the panel above the question. */
@Composable
internal fun PromptContextView(context: PendingPrompt.Context, showAll: () -> Unit) {
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        val command = context.command
        // A panel whose title is off the top of the screen still says what it holds.
        val title = context.title.ifEmpty { if (command != null) "Command" else "" }
        if (title.isNotEmpty()) T(title, IosFont.caption.semibold, Theme.Text.secondary)
        context.detail.forEach { T(it, IosFont.footnote, Theme.Text.primary) }
        if (command != null) PromptCommand(command, context.clipped && !context.fromCall, showAll)
        // The screen's own rows, when they read as no panel.
        context.raw?.let { raw ->
            val lineHeight = with(LocalDensity.current) { IosFont.footnote.lineHeight.toDp() }
            Box(
                Modifier.fillMaxWidth()
                    .clip(RoundedCornerShape(10.dp))
                    .background(Theme.Text.primary.copy(alpha = 0.06f))
                    .heightIn(max = lineHeight * PROMPT_COMMAND_LINES + 16.dp)
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = 10.dp, vertical = 8.dp),
            ) {
                androidx.compose.material3.Text(raw, style = IosFont.footnote.monospaced, color = Theme.Text.secondary)
            }
        }
        context.notes.forEach { note ->
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Sym("exclamationmark.triangle", IosFont.caption, Theme.Text.secondary)
                T(note, IosFont.caption, Theme.Text.secondary)
            }
        }
    }
}

/** The steps of a few questions, as the row over them in the terminal: the
 *  one up stands out, an answered one carries a tick. A tap goes there. */
@Composable
private fun PromptTabs(tabs: List<PendingPrompt.Tab>, current: Int, go: (Int) -> Unit) {
    Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
        tabs.forEachIndexed { i, tab ->
            val up = i == current
            Row(
                Modifier.clip(CircleShape)
                    .background(Theme.Text.primary.copy(alpha = if (up) 0.1f else 0f))
                    .then(if (up) Modifier else Modifier.pressable { go(i) })
                    .semantics { testTag = "promptTab.$i" }
                    .padding(horizontal = 8.dp, vertical = 3.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(3.dp),
            ) {
                val tint = if (up) Theme.Text.primary else Theme.Text.secondary
                if (tab.done) Sym("checkmark", IosFont.caption2.semibold, tint)
                T(tab.label, if (up) IosFont.caption.semibold else IosFont.caption, tint, maxLines = 1)
            }
        }
    }
}

/** The keys line under a prompt's choices, as the screen says it. */
@Composable
internal fun PromptHints(hints: String) {
    androidx.compose.material3.Text(
        hints, Modifier.padding(horizontal = 4.dp),
        style = IosFont.caption2, color = Theme.Text.secondary, maxLines = 2, overflow = TextOverflow.Ellipsis,
    )
}

/** A command shows this many rows until it is opened up. */
private const val PROMPT_COMMAND_LINES = 12

/** The command a prompt asks about, whole: wrapped, never cut off unseen.
 *  A long one shows its first [PROMPT_COMMAND_LINES] rows and opens up
 *  under "Show all". `cutAbove`: its start is above the top of the screen.
 *  A tap runs [showAll], which goes to the screen; null: there is none here. */
@Composable
internal fun PromptCommand(command: String, cutAbove: Boolean, showAll: (() -> Unit)?) {
    var copyMenu by remember { mutableStateOf(false) }
    var expanded by remember(command) { mutableStateOf(false) }
    /** Rows it takes laid out whole, and where the last row shown closed ends. */
    var rows by remember(command) { mutableStateOf(0) }
    var cut by remember(command) { mutableStateOf<Float?>(null) }
    val style = IosFont.footnote.monospaced
    val density = LocalDensity.current
    val anchor = rememberContextMenuAnchor()
    val longest = (LocalConfiguration.current.screenHeightDp * 0.5f).dp
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Box {
            Column(
                Modifier.fillMaxWidth()
                    .contextMenuAnchor(anchor)
                    .clip(RoundedCornerShape(10.dp))
                    .pressable(scale = 1f, dim = if (showAll == null) 1f else 0.85f, onLongClick = {
                        Haptics.impact(Haptics.Impact.Medium)
                        copyMenu = true
                    }) { showAll?.invoke() }
                    .background(Theme.Text.primary.copy(alpha = 0.06f))
                    .padding(horizontal = 10.dp, vertical = 8.dp)
                    .then(if (showAll == null) Modifier else Modifier.semantics { contentDescription = "Shows the screen" }),
            ) {
                if (cutAbove) androidx.compose.material3.Text("⋯", style = style, color = Theme.Text.secondary)
                val shown = cut
                val box = when {
                    expanded -> Modifier.heightIn(max = longest).verticalScroll(rememberScrollState())
                    shown != null -> Modifier.height(with(density) { shown.toDp() }).clipToBounds()
                    else -> Modifier
                }
                Box(Modifier.fillMaxWidth().then(box)) {
                    androidx.compose.material3.Text(
                        command, Modifier.fillMaxWidth().wrapContentHeight(Alignment.Top, unbounded = true),
                        style = style, color = Theme.Text.primary,
                        onTextLayout = { r ->
                            rows = r.lineCount
                            cut = if (r.lineCount > PROMPT_COMMAND_LINES) r.getLineBottom(PROMPT_COMMAND_LINES - 1) else null
                        },
                    )
                }
            }
            IosContextMenu(
                copyMenu, { copyMenu = false },
                listOf(MenuItem("Copy", symbol = "doc.on.doc") { me.yetone.alma.artifacts.Pasteboard.string = command }),
                anchor, previewShape = RoundedCornerShape(10.dp),
            ) {
                androidx.compose.material3.Text(
                    command,
                    Modifier.fillMaxSize().background(Theme.Text.primary.copy(alpha = 0.06f)).padding(horizontal = 10.dp, vertical = 8.dp),
                    style = style, color = Theme.Text.primary,
                    maxLines = PROMPT_COMMAND_LINES, overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (cut != null) {
            // The command's own lines when it has that many, else the rows it wraps to.
            val lines = command.split("\n").size.takeIf { it > PROMPT_COMMAND_LINES } ?: rows
            T(
                if (expanded) "Show less" else "Show all $lines lines",
                IosFont.caption.semibold, Theme.accent,
                Modifier.pressable { expanded = !expanded }.padding(vertical = 2.dp),
            )
        }
    }
}

// MARK: - Prompt banner

private fun move(steps: Int): List<String> = List(abs(steps)) { if (steps < 0) "up" else "down" }

/** The agent's pending question and its choices, as buttons. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun AgentPromptBanner(
    agents: AgentsModel,
    pane: HerdrPane,
    /** Why the answer before didn't reach the computer. */
    notSent: String? = null,
    /** The agent's tool calls still waiting, from its transcript: what the
     *  question says, word for word (`PendingPrompt.aligned`). */
    pending: List<HerdrToolCall> = emptyList(),
    /** A choice was made: the banner goes at once. */
    onAnswer: (PendingPrompt) -> Unit = {},
    /** The choice didn't go: the banner comes back, saying why if known. */
    onNotSent: (String?) -> Unit = {},
    /** "Chat about this" was chosen: the composer takes over. */
    onChat: () -> Unit = {},
    /** Outlives the banner, which goes as soon as a choice is made. */
    pageScope: kotlinx.coroutines.CoroutineScope = rememberCoroutineScope(),
    /** Set while shown: picks an option by its number (⌘1–⌘3). */
    optionKey: MutableState<((String) -> Boolean)?>? = null,
    /** How far down from the page's top the header reaches: the card stops
     *  short of it, and scrolls. */
    ceiling: androidx.compose.ui.unit.Dp = 0.dp,
) {
    val scope = rememberCoroutineScope()
    /** The question as read off the screen. */
    var parsed by remember { mutableStateOf<PendingPrompt?>(null) }
    var screen by remember { mutableStateOf("") }
    /** `screen` as text, for finding which of a few questions it shows. */
    var plain by remember { mutableStateOf("") }
    /** Reads in a row that failed or timed out. */
    var misses by remember { mutableStateOf(0) }
    /** The question as shown and answered: the screen's, in the transcript's
     *  words; or, while the screen isn't read or makes no sense, the
     *  transcript's question alone. */
    val prompt = parsed?.aligned(pending) ?: PendingPrompt.fromCall(pending, plain)
    var showScreen by remember { mutableStateOf(false) }
    /** The choice just sent, ticked until the agent moves on. */
    var chosen by remember { mutableStateOf<String?>(null) }
    /** The question an answer is going to, and since when: a second tap on
     *  it waits for that one. Only on it: a banner back before it had gone
     *  holds the one before, and the next question in line, though it reads
     *  the same (background agents asking in turn), took no tap at all. */
    var answering by remember { mutableStateOf<Pair<PendingPrompt, Long>?>(null) }
    /** Optimistic checkbox overrides while a toggle keystroke is in flight. */
    var pendingChecks by remember { mutableStateOf<Map<String, Boolean>>(emptyMap()) }
    val reduceMotion = LocalReduceMotion.current || me.yetone.alma.design.plainEffects
    var submitting by remember { mutableStateOf(false) }
    /** Why the last answer didn't reach the computer. */
    var failure by remember { mutableStateOf<String?>(null) }
    /** The "Type something" row being written in, and what is written. */
    var editing by remember { mutableStateOf<String?>(null) }
    var draft by remember { mutableStateOf("") }
    /** The row `draft` was written for: what was written before the
     *  keyboard went comes back on the row's next tap. */
    var draftFor by remember { mutableStateOf<String?>(null) }
    val draftFocus = remember { FocusRequester() }
    val focusManager = LocalFocusManager.current
    /** Leaves the "Type something" row unsent: the keyboard goes and every
     *  choice shows again. */
    fun stopEditing() {
        editing = null
        focusManager.clearFocus()
    }
    // The keyboard gone any other way (Back, the keyboard's own hide key):
    // the choices come back.
    val imeUp = WindowInsets.isImeVisible
    var imeSeen by remember { mutableStateOf(false) }
    LaunchedEffect(imeUp, editing) {
        if (editing == null) imeSeen = false
        else if (imeUp) imeSeen = true
        else if (imeSeen) {
            // The row tapped again while the keyboard was still going: it
            // comes straight back, and this wait ends with it.
            delay(250)
            stopEditing()
        }
    }

    /** The screen, or a failure a few seconds on: a read stuck behind a
     *  dropping link held up every read after it, and the question never
     *  showed. The read runs apart, so one that won't stop doesn't hold
     *  this up either. */
    suspend fun read(): Result<String> {
        val call = pageScope.async { runCatching { agents.screen(pane, ansi = true) } }
        return withTimeoutOrNull(4000) { call.await() } ?: run {
            call.cancel()
            Result.failure(java.util.concurrent.TimeoutException("Timed out"))
        }
    }

    suspend fun reread() {
        val text = read().getOrElse {
            misses += 1
            return
        }
        misses = 0
        screen = text
        plain = ANSIText.strip(text)
        val next = PendingPrompt.parse(plain)
        if (next == parsed) return
        // Another question (the next of a few): nothing on it is chosen yet.
        val old = parsed
        if (old != null && next != null && !next.isSameAsk(old)) {
            chosen = null
            pendingChecks = emptyMap()
        }
        parsed = next
    }

    /** Enter on `row`, or the option's number when the cursor can't be seen;
     *  the option's own keys when it has them (agy's approval panel), a
     *  pause between their groups. */
    suspend fun press(number: String, row: Int, p: PendingPrompt) {
        val keys = p.keys(number)
        if (!keys.isNullOrEmpty()) {
            keys.forEachIndexed { i, group ->
                if (i > 0) delay(700)
                agents.sendKeys(pane, group)
            }
            return
        }
        val steps = p.steps(row)
        if (steps != null) agents.sendKeys(pane, move(steps) + "enter") else agents.sendText(pane, number)
    }

    /** Ticks the box on `row`: Enter, or Space where the keys under the
     *  choices say so (agy, whose Enter answers the question). */
    suspend fun tick(number: String, row: Int, p: PendingPrompt) {
        val steps = p.steps(row)
        if (p.spaceToggles && steps != null) agents.sendKeys(pane, move(steps) + p.toggleKey) else press(number, row, p)
    }

    /** The question on screen now, when it is still `seen`: the same
     *  question with the same options and boxes, wherever the cursor went.
     *  Anything else (answered on the computer, a new question drawn) shows
     *  in the banner instead, and nothing is sent. */
    // `failed` hears why the screen couldn't be read: a choice hides the
    // banner as it goes, so the one that comes back says it.
    suspend fun confirm(seen: PendingPrompt, failed: (String) -> Unit = {}): PendingPrompt? {
        val text = read().getOrElse { e ->
            chosen = null
            failure = if (e is java.util.concurrent.TimeoutException) "Timed out" else me.yetone.alma.support.ErrorText.of(e, "The computer didn't answer.")
            failure?.let(failed)
            Haptics.notify(Haptics.Notify.Error)
            return null
        }
        failure = null
        misses = 0
        screen = text
        plain = ANSIText.strip(text)
        val read = PendingPrompt.parse(plain)
        // A question built from the transcript goes to the screen's when it
        // reads as the same question; when the screen makes no sense but
        // shows the question and its choices, by its numbers.
        if (read == null && seen.fromCall) {
            val built = PendingPrompt.fromCall(pending, plain)
            if (built != null && built.isSameQuestion(seen) && built.shownOn(plain)) return built
        }
        val now = read?.aligned(pending)
        if (now == null || !(if (seen.fromCall) now.question == seen.question else now.isSameAsk(seen))) {
            parsed = read
            chosen = null
            Haptics.notify(Haptics.Notify.Warning)
            return null
        }
        if (read != parsed) parsed = read
        return now
    }

    /** Options go by Enter on their row rather than their number, which
     *  the "Type something" row takes as text while the cursor is on it.
     *  Keys move the cursor relative to where it was read, so each answer
     *  reads the screen again first and goes only to the question it was
     *  meant for. */
    fun choose(index: Int, seen: PendingPrompt) {
        val option = seen.options[index]
        if (seen.isFreeText(index)) {
            if (draftFor != option.number) draft = if (option.hasNoWordsYet) "" else option.label
            draftFor = option.number
            editing = option.number
            scope.launch {
                delay(50)
                runCatching { draftFocus.requestFocus() }
            }
        } else if (option.checked != null) {
            // A box toggles optimistically and rolls back if the computer can't be reached.
            val serverChecked = option.checked
            val prevOverride = pendingChecks[option.number]
            val current = prevOverride ?: serverChecked
            pendingChecks = pendingChecks + (option.number to !current)
            Haptics.impact(Haptics.Impact.Light)
            fun restoreCheck() {
                pendingChecks = if (prevOverride != null) pendingChecks + (option.number to prevOverride) else pendingChecks - option.number
            }
            scope.launch {
                var reason: String? = null
                val now = confirm(seen) { reason = it } ?: run {
                    restoreCheck()
                    if (reason != null) failure = reason
                    return@launch
                }
                try {
                    val i = seen.indexIn(now, index)
                    tick(now.options[i].number, now.row(i), now)
                    delay(300)
                    reread()
                    pendingChecks = pendingChecks - option.number
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    restoreCheck()
                    Haptics.notify(Haptics.Notify.Error)
                    failure = e.message
                }
            }
        } else {
            answering?.let { (p, at) -> if (p.isSameAsk(seen) && System.currentTimeMillis() - at < 8000) return }
            answering = seen to System.currentTimeMillis()
            // Crisp 45ms hitstop so thumb/eye register the chosen option before
            // the banner exits; a failed or dropped press restores it.
            chosen = option.number
            Haptics.impact(Haptics.Impact.Light)
            // The banner leaves composition: the press must outlive it.
            pageScope.launch {
                // However it ends, the banner takes a tap again: still up, it
                // holds a question that wasn't answered.
                try {
                    me.yetone.alma.design.Hitstop.commit(reduceMotion)
                    onAnswer(seen)
                    var reason: String? = null
                    val now = confirm(seen) { reason = it } ?: return@launch onNotSent(reason)
                    try {
                        val i = seen.indexIn(now, index)
                        press(now.options[i].number, now.row(i), now)
                        if (option.label.startsWith("Chat about this")) {
                            onChat()
                            return@launch
                        }
                        // One of a few questions: the agent moves on to the next
                        // with its status unchanged, and a banner back before it
                        // had gone still holds this one.
                        for (d in longArrayOf(300, 700, 1500)) {
                            delay(d)
                            reread()
                        }
                        // Liveness: if the exact same question stayed on screen after
                        // all re-reads (dropped keystroke), restore the banner to retry.
                        val still = read().getOrNull()
                        val stillParsed = still?.let { PendingPrompt.parse(ANSIText.strip(it)) }
                        if (stillParsed != null && stillParsed.aligned(pending).isSameAsk(seen)) {
                            onNotSent(null)
                        }
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: Throwable) {
                        Haptics.notify(Haptics.Notify.Error)
                        onNotSent(e.message)
                    }
                } finally {
                    if (answering?.first?.isSameAsk(seen) == true) {
                        answering = null
                        if (chosen == option.number) chosen = null
                    }
                }
            }
        }
    }

    /** Another of a few questions: Left or Right, a step at a time, as the
     *  terminal goes from one to the next. */
    fun go(to: Int, from: Int, seen: PendingPrompt) {
        if (to == from) return
        Haptics.selection()
        pageScope.launch {
            confirm(seen) ?: return@launch
            runCatching { agents.sendKeys(pane, List(kotlin.math.abs(to - from)) { if (to < from) "left" else "right" }) }
            for (ms in listOf(200L, 500L)) {
                delay(ms)
                reread()
            }
        }
    }

    /** Esc, as the dialog's key hints offer: it goes at once, and comes
     *  back saying why if the key doesn't reach the computer. */
    fun dismiss(seen: PendingPrompt) {
        Haptics.selection()
        onAnswer(seen)
        pageScope.launch {
            var reason: String? = null
            confirm(seen) { reason = it } ?: return@launch onNotSent(reason)
            try {
                agents.sendKeys(pane, listOf("esc"))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                onNotSent(e.message)
            }
        }
    }

    /** Opens agy's write-in field and waits for it: words typed at the
     *  closed row are dropped, and a digit in them picks another row. */
    suspend fun openWriteIn(i: Int, now: PendingPrompt): Boolean {
        val option = now.options[i]
        if (option.writeInIsOpen) return true
        if (runCatching { press(option.number, now.row(i), now) }.isFailure) return false
        repeat(12) {
            delay(150)
            if (read().getOrNull()?.let { ANSIText.strip(it).contains(PendingPrompt.WRITE_IN_OPEN) } == true) return true
        }
        return false
    }

    /** The user's own words on the "Type something" row: Claude Code ticks
     *  the row as text lands on it, and a single choice goes with Enter.
     *  agy's row opens a field first, and Enter sends it in every question. */
    fun type(text: String, index: Int, seen: PendingPrompt) {
        val words = text.trim()
        editing = null
        draftFor = null
        if (words.isEmpty()) return
        scope.launch {
            val now = confirm(seen) ?: return@launch
            val i = seen.indexIn(now, index)
            val option = now.options[i]
            if (option.isWriteIn) {
                if (!openWriteIn(i, now)) {
                    failure = "The write-in field didn't open"
                    // Another tap on the row brings the words back.
                    draft = words
                    draftFor = seen.options[index].number
                    Haptics.notify(Haptics.Notify.Error)
                    reread()
                    return@launch
                }
                runCatching { agents.sendText(pane, words) }
                chosen = option.number
                runCatching { agents.sendKeys(pane, listOf("enter")) }
                delay(300)
                reread()
                return@launch
            }
            val steps = now.steps(now.row(i))
            if (steps != null) {
                val erase = if (option.hasNoWordsYet) 0 else graphemes(option.label).size
                runCatching { agents.sendKeys(pane, move(steps) + List(erase) { "backspace" }) }
            } else if (now.fromCall) {
                // No cursor seen: the row's number takes the cursor to it.
                runCatching { agents.sendText(pane, now.options[i].number) }
            } else {
                return@launch
            }
            runCatching { agents.sendText(pane, words) }
            if (now.submit == null) {
                chosen = now.options[i].number
                runCatching { agents.sendKeys(pane, listOf("enter")) }
            }
            delay(300)
            reread()
        }
    }

    LaunchedEffect(pane.agentStatus) {
        chosen = null
        if (notSent != null && failure == null) failure = notSent
        // The prompt may still be drawing when the status flips; read twice.
        repeat(2) {
            reread()
            delay(700)
        }
    }
    // One of a few questions answered (here, or in the terminal on the
    // computer) moves the agent on to the next with its status unchanged, so
    // nothing above reads the screen again: read it now and then while the
    // question shows. The banner coming back before it had quite gone keeps
    // what it held, the question before and its tick, until this reads.
    // Sooner while no question has been read off the screen.
    LaunchedEffect(pane.id) {
        while (true) {
            delay(if (parsed == null) 800 else 2000)
            reread()
        }
    }
    // `.sensoryFeedback(.warning)` when a question arrives.
    var lastQuestion by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(prompt?.question) {
        val q = prompt?.question
        if (q != lastQuestion && q != null) Haptics.notify(Haptics.Notify.Warning)
        // Words kept for a row belong to its question.
        if (q != lastQuestion) draftFor = null
        lastQuestion = q
    }

    PromptCardLayout(
        spacing = 10.dp,
        ceiling = ceiling,
        Modifier.padding(horizontal = Theme.Spacing.gutter).fillMaxWidth()
            .floatingChrome(RoundedCornerShape(24.dp))
            .padding(14.dp)
            .animateContentSize(Motion.settleSize, alignment = Alignment.BottomCenter),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            AgentStatusDot(AgentStatus.Blocked)
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                val tabbed = prompt
                val tab = tabbed?.tab
                if (tabbed != null && tabbed.tabs.size > 1 && tab != null) {
                    PromptTabs(tabbed.tabs, tab) { go(it, tab, tabbed) }
                } else prompt?.header?.takeIf { it.isNotEmpty() }?.let { header ->
                    T(header, IosFont.caption.semibold, Theme.Text.secondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                T(prompt?.question ?: "Waiting for you", IosFont.subheadline.semibold, Theme.Text.primary, maxLines = 3, overflow = TextOverflow.Ellipsis)
                // The screen hasn't come through for a while: say so, rather
                // than look stuck.
                if (prompt == null && misses >= 2) T("Reconnecting…", IosFont.caption, Theme.Text.secondary)
            }
            val shown = prompt
            AnimatedVisibility(
                shown?.cancel == true,
                enter = fadeIn(tween(200, easing = Motion.enter)) + scaleIn(tween(200, easing = Motion.enter), initialScale = 0.9f),
                exit = fadeOut(tween(150, easing = Motion.enter)) + scaleOut(tween(150, easing = Motion.enter), targetScale = 0.9f),
            ) {
                Box(
                    Modifier.size(30.dp).clip(CircleShape).background(Theme.Text.primary.copy(alpha = 0.08f))
                        .pressable { if (shown != null) dismiss(shown) }
                        .semantics { contentDescription = "Cancel" },
                    contentAlignment = Alignment.Center,
                ) { Sym("xmark", IosFont.footnote.semibold, Theme.Text.secondary) }
            }
            Box(
                Modifier.size(30.dp).clip(CircleShape).background(Theme.Text.primary.copy(alpha = 0.08f))
                    .pressable { showScreen = true }
                    .semantics { contentDescription = "Show screen" },
                contentAlignment = Alignment.Center,
            ) { Sym("rectangle.and.text.magnifyingglass", IosFont.footnote.semibold, Theme.Text.secondary) }
        }
        failure?.let { f ->
            val split = remember(f) { me.yetone.alma.support.ErrorDisclosure.split(f) }
            var showRaw by remember(f) { mutableStateOf(false) }
            val clipboard = LocalClipboardManager.current
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.Top) {
                    Sym("exclamationmark.triangle.fill", IosFont.caption, Theme.Status.failed)
                    T("Not sent: ${split.headline}", IosFont.caption, Theme.Status.failed, maxLines = 2, overflow = TextOverflow.Ellipsis)
                }
                split.detail?.let { raw ->
                    Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                        T(
                            L10n.tr(if (showRaw) "Hide details ▾" else "Details ▸"),
                            IosFont.caption2.semibold,
                            Theme.Text.secondary,
                            Modifier.clickable { showRaw = !showRaw },
                        )
                        if (showRaw) {
                            T(
                                L10n.tr("Copy"),
                                IosFont.caption2.semibold,
                                Theme.Text.secondary,
                                Modifier.clickable {
                                    clipboard.setText(androidx.compose.ui.text.AnnotatedString(raw))
                                    Haptics.impact(Haptics.Impact.Light)
                                },
                            )
                        }
                    }
                    if (showRaw) {
                        T(
                            raw,
                            IosFont.caption2.copy(fontFamily = androidx.compose.ui.text.font.FontFamily.Monospace),
                            Theme.Text.secondary,
                            Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(8.dp))
                                .background(Theme.Text.primary.copy(alpha = 0.04f))
                                .border(0.5.dp, Theme.Text.primary.copy(alpha = 0.1f), RoundedCornerShape(8.dp))
                                .padding(8.dp),
                        )
                    }
                }
            }
        }
        // Writing in the "Type something" row, the card is the question and
        // that row alone: with every choice and the context still there, the
        // keyboard covered the rows below it and the Submit button.
        val edit = PendingEdit.of(pending)
        val context = prompt?.context
        if (editing == null && (edit != null || context != null)) {
            Box(Modifier.layoutId(PromptCardScrolls.About).fillMaxWidth().verticalScroll(remember(prompt?.question) { ScrollState(0) })) {
                if (edit != null) EditPreview(edit)
                else if (context != null) PromptContextView(context) { showScreen = true }
            }
        }
        val p = prompt
        if (optionKey != null) {
            SideEffect {
                optionKey.value = { number ->
                    val index = p?.options?.indexOfFirst { it.number == number } ?: -1
                    if (p != null && index >= 0 && number.length == 1 && number[0].isDigit()) {
                        Haptics.selection()
                        choose(index, p)
                        true
                    } else false
                }
            }
            DisposableEffect(optionKey) { onDispose { optionKey.value = null } }
        }
        if (p != null) {
            Column(
                Modifier.layoutId(PromptCardScrolls.Choices).fillMaxWidth().verticalScroll(remember(p.question) { ScrollState(0) }),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                p.options.forEachIndexed { index, option ->
                    if (editing != null && editing != option.number) return@forEachIndexed
                    key(option.id) {
                        val appear = remember { MutableTransitionState(false) }.apply { targetState = true }
                        val px = with(LocalDensity.current) { 8.dp.roundToPx() }
                        // 25ms a row, capped after a dozen: a long list doesn't keep
                        // its last rows waiting.
                        val wait = 25 * minOf(index, 12)
                        AnimatedVisibility(
                            appear,
                            enter = slideInVertically(tween(260, wait, Motion.enter)) { px } + fadeIn(tween(260, wait, Motion.enter)),
                        ) {
                            val selected = option.selected || chosen == option.number
                            Row(
                                Modifier.fillMaxWidth()
                                    .pressable {
                                        Haptics.selection()
                                        choose(index, p)
                                    }
                                    .clip(RoundedCornerShape(14.dp))
                                    .background(if (selected) Theme.accent.copy(alpha = 0.16f) else Theme.Text.primary.copy(alpha = 0.06f))
                                    .padding(horizontal = 12.dp, vertical = 10.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                            ) {
                                if (!p.bare) T(option.number, IosFont.subheadline.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary)
                                val serverChecked = option.checked
                                if (serverChecked != null) {
                                    val checked = pendingChecks[option.number] ?: serverChecked
                                    Sym(
                                        if (checked) "checkmark.square.fill" else "square",
                                        IosFont.subheadline,
                                        if (checked) Theme.Text.primary else Theme.Text.tertiary,
                                    )
                                }
                                if (editing == option.number) {
                                    val textColor = Theme.Text.primary
                                    BasicTextField(
                                        draft,
                                        { draft = it },
                                        Modifier.weight(1f).focusRequester(draftFocus).semantics { testTag = "promptDraft" },
                                        textStyle = IosFont.subheadline.copy(color = textColor),
                                        cursorBrush = SolidColor(Theme.accent),
                                        keyboardOptions = KeyboardOptions(
                                            capitalization = KeyboardCapitalization.None,
                                            imeAction = if (p.submit == null) ImeAction.Send else ImeAction.Done,
                                        ),
                                        keyboardActions = KeyboardActions(onSend = { type(draft, index, p) }, onDone = { type(draft, index, p) }),
                                        decorationBox = { inner ->
                                            Box {
                                                if (draft.isEmpty()) {
                                                    T(
                                                        if (option.hasNoWordsYet) "Type something" else option.label,
                                                        IosFont.subheadline, Sys.tertiaryLabel, maxLines = 1,
                                                    )
                                                }
                                                inner()
                                            }
                                        },
                                    )
                                } else {
                                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                        T(option.label, IosFont.subheadline, Theme.Text.primary, align = TextAlign.Start)
                                        option.detail?.let { detail ->
                                            T(detail, IosFont.caption, Theme.Text.secondary, maxLines = 4, overflow = TextOverflow.Ellipsis, align = TextAlign.Start)
                                        }
                                    }
                                }
                                if (editing == option.number) {
                                    // The keyboard goes, and the choices come back,
                                    // what was written kept for the row's next tap.
                                    Box(
                                        Modifier.size(30.dp).clip(CircleShape).background(Theme.Text.primary.copy(alpha = 0.08f))
                                            .pressable { stopEditing() }
                                            .semantics { contentDescription = "Hide Keyboard" },
                                        contentAlignment = Alignment.Center,
                                    ) { Sym("keyboard.chevron.compact.down", IosFont.footnote.semibold, Theme.Text.secondary) }
                                }
                                AnimatedVisibility(
                                    chosen == option.number,
                                    enter = scaleIn(Motion.snappy(), initialScale = 0.3f) + fadeIn(Motion.snappy()),
                                    exit = scaleOut(Motion.snappy(), targetScale = 0.3f) + fadeOut(Motion.snappy()),
                                ) { Sym("checkmark", IosFont.footnote.bold, Theme.accent) }
                            }
                        }
                    }
                }
            }
            val submitLabel = p.submit?.takeIf { p.cursor != null }?.first ?: if (p.submitsByEnter) L10n.tr("Submit") else null
            if (submitLabel != null && editing == null) {
                val ready = p.options.any { o ->
                    val sc = o.checked ?: return@any false
                    pendingChecks[o.number] ?: sc
                }
                /** Ticked boxes go in from the question's closing row: walk the
                 *  cursor there and press it. */
                Row(
                    Modifier.padding(top = 2.dp).fillMaxWidth()
                        .pressable(enabled = ready && !submitting) {
                            Haptics.selection()
                            submitting = true
                            scope.launch {
                                val now = confirm(p)
                                // agy's: Enter answers from any row; else Enter on the Submit row.
                                val keys = if (now?.submitsByEnter == true) listOf("enter") else now?.submit?.let { now.steps(it.second) }?.let { move(it) + "enter" }
                                if (keys != null) {
                                    runCatching { agents.sendKeys(pane, keys) }
                                    delay(400)
                                    reread()
                                }
                                submitting = false
                            }
                        }
                        .clip(CircleShape)
                        .background(Theme.Text.primary.copy(alpha = if (ready) 1f else 0.25f))
                        .padding(vertical = 11.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (submitting) Spinner(SpinnerSize.small, Theme.Surface.background)
                    T(submitLabel, IosFont.subheadline.semibold, Theme.Surface.background)
                }
            }
        }
    }

    if (showScreen) {
        IosSheet({ showScreen = false }, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true) {
            NavBar(title = { NavTitle("Screen") })
            val scroll = rememberScrollState()
            // `.defaultScrollAnchor(.bottom)`
            LaunchedEffect(scroll.maxValue) { scroll.scrollTo(scroll.maxValue) }
            Box(Modifier.fillMaxWidth().weight(1f, fill = false).verticalScroll(scroll)) {
                TerminalText(screen, modifier = Modifier.padding(16.dp).iosBottomSafeArea())
            }
        }
    }
}

// MARK: - Composer

/** Sends outlive the composer: leaving the chat mid-send doesn't take the message back. */
private val sendScope = kotlinx.coroutines.CoroutineScope(kotlinx.coroutines.SupervisorJob() + Dispatchers.Main.immediate)

/** Text and photos for the agent. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun AgentComposer(
    agents: AgentsModel,
    pane: HerdrPane,
    /** Where a message shows the moment it's sent. */
    chat: AgentChatModel? = null,
    /** Carries an image annotated in the viewer to this field. */
    lightbox: Lightbox? = null,
    /** Its height in the band it stands in. */
    part: SettledPart? = null,
    /** The computer doesn't answer: a draft can be written, not sent. */
    offline: Boolean = false,
    placeholder: String = "Message",
    /** Replies to send with a tap (AgentReplies): Claude Code's suggestion, then what the agent offered to do. */
    replies: List<String> = emptyList(),
    /** The turn is over and the agent can be asked to ship it. */
    ships: Boolean = false,
    focusRequest: Int = 0,
    /** A rewind's message, or a word under the field. */
    restoredPrompt: RestoredPrompt? = null,
    /** The passages the message quotes; they go on top as blockquotes. */
    quotes: List<AgentQuote> = emptyList(),
    onQuotes: (List<AgentQuote>) -> Unit = {},
    /** A passage of a file in the pane's folder to add as a reference
     *  (AgentFileQuote): a `path:line` tile beside the composer's files;
     *  or a path from the Files list to mention, "@path " in the text. */
    fileReference: AgentFileQuote? = null,
    onFileReference: () -> Unit = {},
    /** /rewind, sent or picked: Alma answers it (AgentRewind.kt), not the
     *  agent. Null where the chat can't rewind. */
    onRewind: (() -> Unit)? = null,
    /** The scroll-to-bottom arrow, which sits on the chips' line when they leave room. */
    endArrow: AgentEndArrow? = null,
    /** Someone in the chat said Merry Christmas: snow settles on the card. */
    greeted: () -> Boolean = { false },
    /** "Goal or loop…" in the "+" menu; null where the agent has neither. */
    onGoalLoop: (() -> Unit)? = null,
    /** The message was refused: the agent waits on a question. */
    onBlocked: () -> Unit = {},
    /** A sent message being rewritten (its menu's Edit, AgentResend.kt):
     *  in the field, with the draft put aside until it's done. */
    editing: HerdrEdit? = null,
    onCancelEdit: () -> Unit = {},
    /** Sends the rewritten message in its place: false when a resend is
     *  already under way, and the field keeps it. */
    onResend: (HerdrEdit) -> Boolean = { false },
    onSent: (String) -> Unit = {},
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    /** The other computer the pane runs on, where what is attached goes. */
    val machine by rememberUpdatedState(LocalHerdrMachine.current)
    var text by remember { mutableStateOf("") }
    val attachments = remember { mutableStateListOf<ComposerAttachment>() }
    var sending by remember { mutableStateOf(false) }
    // Where the field's words are, for a send's flight to leave from.
    val wordsOrigin = remember { SendFlightOrigin() }
    val reduceMotion = LocalReduceMotion.current
    var error by remember { mutableStateOf<String?>(null) }
    // The error that says the agent waits on the person: gone once it
    // doesn't, or it stayed in red until the next send, long after the
    // question was answered (Discord: xiaoyumuxi).
    var blockedError by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(pane.agentStatus) {
        if (pane.agentStatus != AgentStatus.Blocked && blockedError != null) {
            if (error == blockedError) error = null
            blockedError = null
        }
    }
    val promptOptimizer = remember(pane.id) { me.yetone.alma.chat.PromptOptimizer() }
    DisposableEffect(promptOptimizer) {
        onDispose { promptOptimizer.cancel(clearUndo = false) }
    }
    /** A quiet word after a send whose link dropped under it: delivered, or
     *  possibly delivered. Never in red, and the field stays empty. */
    var notice by remember { mutableStateOf<String?>(null) }
    val attachMenu = rememberMenuToggle()
    var takingPhoto by remember { mutableStateOf(false) }
    var draftFocus by remember { mutableIntStateOf(0) }
    // A chat just started: its page's composer had the cursor, and this one has it now.
    LaunchedEffect(Unit) { if (ComposerFocus.take(pane.id)) draftFocus += 1 }
    /** The sheet for a send the chat makes by itself later (the thread's
     *  ScheduledSendSheet): open, and the field's words it was opened with,
     *  null when it edits the one set. */
    var scheduleShown by remember(pane.id) { mutableStateOf(me.yetone.alma.support.DevFlags.env("ALMA_DEV_HERDR_SCHEDSEND") == "sheet") }
    var scheduleWords by remember(pane.id) { mutableStateOf<String?>(null) }
    /** The agent's slash commands, read once "/" is typed. */
    var commands by remember(pane.id) { mutableStateOf<List<AgentCommand>?>(null) }
    /** A long command list can hide every saved prompt below the fold (Discord: IceCodeNew). */
    var prompts by remember(pane.id) { mutableStateOf<List<PromptInfo>?>(null) }
    /** The blank of a prompt just picked, for the field to select. */
    var blankSelection by remember(pane.id) { mutableStateOf<FieldSelection?>(null) }
    // The reader closed the list (Esc, a tap outside, Back): it stays
    // closed until the "/" is deleted and typed again. As on iOS.
    var slashClosed by remember { mutableStateOf(false) }
    /** What the agent takes after "@" or "$" (Claude Code's subagents,
     *  codex's skills), read once it is typed (X: @Michael25651150). */
    var mentions by remember(pane.id) { mutableStateOf<List<AgentCommand>?>(null) }
    val mentionSigil = AgentCommand.mentionSigil(pane.agent)
    LaunchedEffect(text) {
        if (slashClosed && AgentCommand.slashQuery(text) == null && mentionSigil?.let { AgentCommand.mentionQuery(text, it) } == null) slashClosed = false
    }
    val slash = if (slashClosed) null else AgentCommand.slashQuery(text)
    // Read apart from the commands: neither waits for the other. Asked again
    // at the next "/" when the computer didn't answer.
    LaunchedEffect(pane.id, slash != null) {
        if (slash != null && prompts == null) prompts = agents.prompts()
    }
    // The "@name" or "$name" being typed at the end, as on iOS.
    val mention = if (slashClosed || slash != null || mentionSigil == null) null else AgentCommand.mentionQuery(text, mentionSigil)?.first
    val listShown = slash != null || mention != null
    val imeUp = WindowInsets.isImeVisible
    var imeWasUp by remember { mutableStateOf(imeUp) }
    LaunchedEffect(imeUp) {
        if (imeWasUp && !imeUp && listShown) slashClosed = true
        imeWasUp = imeUp
    }
    BackHandler(enabled = listShown) { slashClosed = true }
    fun say(message: AgentUnsent.Message?) {
        val reason = message?.reason ?: return
        notice = null
        error = reason
        if (message.blocked) blockedError = reason
    }
    // What was typed and attached here before, back as it was left.
    LaunchedEffect(pane.id) {
        val draft = AgentComposerDrafts.load(agents.pairingId, pane.id)
        if (text.isEmpty()) text = draft.first
        if (attachments.isEmpty()) attachments.addAll(draft.second)
        blankSelection = AgentComposerDrafts.takeBlank(agents.pairingId, pane.id)
        // What came back while the chat was closed is in the draft; this says why.
        say(AgentUnsent.take(agents.pairingId, pane.id).lastOrNull())
    }
    /** The draft put aside while a sent message is edited: back once the
     *  edit is sent or given up. */
    var stash by remember { mutableStateOf<ComposerStash?>(null) }
    // Text being edited is the old message, not the draft.
    LaunchedEffect(text) {
        promptOptimizer.syncDraft(text)
        if (stash == null) AgentComposerDrafts.saveText(agents.pairingId, pane.id, text)
    }
    LaunchedEffect(fileReference?.token) {
        val r = fileReference ?: return@LaunchedEffect
        onFileReference()
        if (r.kind == AgentFileQuote.Kind.Mention) {
            // After the draft (loaded above, in the effect before this one).
            text = AgentFileQuote.mentioning(r.path, text)
            draftFocus += 1
            return@LaunchedEffect
        }
        if (attachments.none { it.path == r.place }) {
            attachments.add(ComposerAttachment(null, r.tileName).apply { path = r.place })
        }
        notice = "Added to the message as a reference"
        draftFocus += 1
    }
    LaunchedEffect(restoredPrompt) {
        val prompt = restoredPrompt ?: return@LaunchedEffect
        prompt.notice?.let { error = null; notice = it }
        prompt.error?.let { notice = null; error = it; Haptics.notify(Haptics.Notify.Error) }
        // A rewind's message: the field is what the chat went back to.
        if (prompt.text.isNotEmpty()) {
            text = prompt.text
            draftFocus += 1
        }
    }
    var cameBack by remember { mutableStateOf<AgentWordsBack?>(null) }
    val latestText by rememberUpdatedState(text)
    val latestQuotes by rememberUpdatedState(quotes)
    // Words the agent never got, in front of what the field holds now; of
    // the draft put aside, while a sent message is being edited. Those a
    // closed chat missed came with the draft, above.
    val unsent = AgentUnsent.waiting(agents.pairingId, pane.id)
    LaunchedEffect(unsent) {
        val back = AgentUnsent.take(agents.pairingId, pane.id)
        for (message in back) {
            val aside = stash
            if (aside != null) {
                stash = ComposerStash(aside.paneID, AgentUnsent.inFront(message.words, aside.text), message.attachments + aside.attachments)
            } else {
                text = AgentUnsent.inFront(message.text, text)
                attachments.addAll(0, message.attachments)
                val cards = message.quotes.filter { q -> latestQuotes.none { it.id == q.id } }
                if (cards.isNotEmpty()) onQuotes(cards + latestQuotes)
            }
        }
        val last = back.lastOrNull() ?: return@LaunchedEffect
        back.filter { it.text.isNotEmpty() }.takeIf { stash == null && it.isNotEmpty() }?.let {
            cameBack = AgentWordsBack((cameBack?.id ?: 0) + 1, it.last().text)
        }
        say(last)
        if (last.focuses && stash == null) draftFocus += 1
    }
    val latestStash by rememberUpdatedState(stash)
    DisposableEffect(pane.id) {
        onDispose {
            val kept = latestStash
            if (kept != null) AgentComposerDrafts.save(agents.pairingId, kept.paneID, kept.text, kept.attachments)
            else AgentComposerDrafts.save(agents.pairingId, pane.id, latestText, attachments.toList())
        }
    }
    /** The draft back, as it was put aside. */
    fun unstash() {
        val kept = stash ?: return
        stash = null
        // Another chat's now: its own draft, the one put aside kept for its chat.
        val draft = if (kept.paneID == pane.id) kept.text to kept.attachments else AgentComposerDrafts.load(agents.pairingId, pane.id)
        text = draft.first
        attachments.clear()
        attachments.addAll(draft.second)
    }
    // Edit: the message into the field, the draft aside. Done or given up
    // (or another chat), the draft comes back.
    var lastEditing by remember { mutableStateOf<HerdrEdit?>(null) }
    LaunchedEffect(editing) {
        if (editing == lastEditing) return@LaunchedEffect
        val was = lastEditing
        lastEditing = editing
        if (editing == null) {
            unstash()
            return@LaunchedEffect
        }
        if (was == null) stash = ComposerStash(pane.id, text, attachments.toList())
        text = editing.text
        attachments.clear()
        draftFocus += 1
    }
    val dictation = remember { Dictation() }
    val startDictation = rememberDictationStarter(dictation)
    DisposableEffect(dictation) { onDispose { dictation.cancel() } }
    val dictationIdle = dictation.state == Dictation.State.Idle
    // The mic is being held: letting go puts the words in the field. A held
    // mic stays under the finger, or the press is lost.
    var micHeld by remember { mutableStateOf(false) }
    var micCancels by remember { mutableStateOf(false) }
    val micCoyote = remember { me.yetone.alma.chat.HoldToTalk.AimCoyote() }
    val micFocus = androidx.compose.ui.platform.LocalFocusManager.current
    val micCancelPx = with(androidx.compose.ui.platform.LocalDensity.current) { me.yetone.alma.chat.HoldToTalk.CANCEL_DISTANCE_DP.dp.toPx() }
    // An empty composer offers the microphone where Send would be.
    val showsMic = micHeld || (dictationIdle && !sending && attachments.isEmpty() && text.isBlank())

    val canSend = !offline && !sending && attachments.all { it.path != null } &&
        (text.trim().isNotEmpty() || attachments.isNotEmpty())

    fun thumbnail(bitmap: Bitmap): ImageBitmap {
        val scale = minOf(1f, 192f / maxOf(bitmap.width, bitmap.height))
        val small = if (scale < 1f) Bitmap.createScaledBitmap(bitmap, maxOf(1, (bitmap.width * scale).toInt()), maxOf(1, (bitmap.height * scale).toInt()), true) else bitmap
        return small.asImageBitmap()
    }

    /** Gone from the field, and from the kept draft if the chat was left meanwhile.
     *  A path lands in both by itself: they share the attachment. */
    fun dropped(id: String) {
        attachments.removeAll { it.id == id }
        AgentComposerDrafts.drop(agents.pairingId, pane.id, id)
    }

    suspend fun upload(image: Bitmap?, body: ByteArray, mime: String, name: String? = null) {
        val attachment = ComposerAttachment(image?.let { thumbnail(it) }, name)
        attachments.add(attachment)
        Haptics.selection()
        try {
            attachment.path = agents.upload(body, mime, name, machine)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            dropped(attachment.id)
            error = me.yetone.alma.support.ErrorText.of(e, e.toString())
        }
    }

    /** A video goes up as a 720p MP4 under its own name; the chip shows
     *  right away and fills in its still once the conversion is done. */
    suspend fun attachVideo(uri: Uri) {
        val attachment = ComposerAttachment(null, null, isVideo = true)
        attachments.add(attachment)
        Haptics.selection()
        var video: me.yetone.alma.chat.ExportedVideo? = null
        try {
            val v = me.yetone.alma.chat.VideoExport.mp4(context, uri)
            video = v
            if (v.bytes > 200_000_000) throw AgentError("${v.name} is over 200 MB.")
            if (attachments.none { it.id == attachment.id }) return
            attachment.thumbnail = v.thumbnail?.let { thumbnail(it) }
            attachment.name = v.name
            attachment.path = agents.upload(v.file, "video/mp4", v.name, machine)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            dropped(attachment.id)
            error = me.yetone.alma.support.ErrorText.of(e, e.toString())
        } finally {
            video?.let { v -> withContext(kotlinx.coroutines.NonCancellable + Dispatchers.IO) { v.discard() } }
        }
    }

    /** A pasted image goes up as PNG, so a screenshot's text stays sharp;
     *  only one too big for that goes as JPEG. */
    suspend fun attach(image: Bitmap) {
        val png = withContext(Dispatchers.Default) { ByteArrayOutputStream().also { image.compress(Bitmap.CompressFormat.PNG, 100, it) }.toByteArray() }
        if (png.size < 8_000_000) {
            upload(image, png, "image/png")
        } else {
            val jpeg = withContext(Dispatchers.Default) { ByteArrayOutputStream().also { image.compress(Bitmap.CompressFormat.JPEG, 85, it) }.toByteArray() }
            upload(image, jpeg, "image/jpeg")
        }
    }

    /** A photo from the library: PNG stays PNG; anything else (HEIC
     *  included) goes up as JPEG, which every agent can read. */
    suspend fun attachPhoto(uri: Uri) {
        val resolver = context.contentResolver
        val data = withContext(Dispatchers.IO) { runCatching { resolver.openInputStream(uri)?.use { it.readBytes() } }.getOrNull() } ?: return
        val image = withContext(Dispatchers.Default) {
            runCatching { ImageDecoder.decodeBitmap(ImageDecoder.createSource(ByteBuffer.wrap(data))) { d, _, _ -> d.allocator = ImageDecoder.ALLOCATOR_SOFTWARE } }.getOrNull()
        } ?: return
        if (resolver.getType(uri) == "image/png") {
            upload(image, data, "image/png")
        } else {
            val jpeg = withContext(Dispatchers.Default) { ByteArrayOutputStream().also { image.compress(Bitmap.CompressFormat.JPEG, 85, it) }.toByteArray() }
            upload(image, jpeg, "image/jpeg")
        }
    }

    /** A file from Files goes up under its own name, which the agent sees. */
    suspend fun attachFile(uri: Uri) {
        val resolver = context.contentResolver
        val name = withContext(Dispatchers.IO) {
            runCatching {
                resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { c ->
                    if (c.moveToFirst()) c.getString(0) else null
                }
            }.getOrNull()
        } ?: uri.lastPathSegment?.substringAfterLast('/') ?: "file"
        val data = withContext(Dispatchers.IO) { runCatching { resolver.openInputStream(uri)?.use { it.readBytes() } }.getOrNull() }
        if (data == null) {
            error = "Couldn't read $name."
            return
        }
        if (data.size > 30_000_000) {
            error = "$name is over 30 MB."
            return
        }
        val ext = name.substringAfterLast('.', "").lowercase()
        val mime = resolver.getType(uri)
            ?: MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext)
            ?: "application/octet-stream"
        upload(null, data, mime, name)
    }

    // An image annotated in the viewer: its notes join the text, the image goes up.
    val annotated = lightbox?.draft
    LaunchedEffect(annotated?.id) {
        val result = annotated?.result ?: return@LaunchedEffect
        lightbox.draft = null
        val words = me.yetone.alma.chat.ImageEditInstruction.draft(result.marks, result.note)
        text = listOf(text.trim(), words).filter { it.isNotEmpty() }.joinToString("\n\n")
        draftFocus += 1
        // Its own job: clearing the draft restarts this effect.
        scope.launch {
            val image = withContext(Dispatchers.Default) {
                runCatching { android.graphics.BitmapFactory.decodeByteArray(result.data, 0, result.data.size) }.getOrNull()
            }
            upload(image, result.data, result.mediaType)
        }
    }

    val photos = rememberLauncherForActivityResult(ActivityResultContracts.PickMultipleVisualMedia(6)) { uris ->
        for (uri in uris) scope.launch {
            if (context.contentResolver.getType(uri)?.startsWith("video/") == true) attachVideo(uri) else attachPhoto(uri)
        }
    }
    val files = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        for (uri in uris.take(6)) scope.launch { attachFile(uri) }
    }

    /** Sent at once: the field clears and the message shows in the chat
     *  before the computer answers. Only a failure takes it back, into the
     *  field again with the reason. */
    fun send(message: String, quoted: List<AgentQuote> = emptyList()) {
        if (message.isEmpty() || sending) return
        sending = true
        error = null
        notice = null
        val typed = text
        val attached = attachments.toList()
        text = ""
        attachments.clear()
        AgentComposerDrafts.save(agents.pairingId, pane.id, "", emptyList())
        // The session never shows the command, so neither does the chat.
        val shows = !pane.commandShowsOnScreen(message)
        // Plain words fly to their bubble; the row claims the flight in the
        // turn it goes in, so it is never drawn before they hide it.
        if (shows && quoted.isEmpty() && attached.isEmpty() && !reduceMotion && herdrSendFlies(message)) {
            chat?.flight?.start(message, wordsOrigin)
        }
        val shown = if (shows) chat?.send(message) else null
        if (shown != null) chat?.flight?.claim(shown, message)
        Haptics.notify(Haptics.Notify.Success)
        onSent(message)
        val pairingId = agents.pairingId
        sendScope.launch {
            var blocked = false
            try {
                val screen = agents.screenBeforeSwitch(pane, message)
                val outcome = try {
                    HerdrSendOutcome.of(agents.prompt(pane, message))
                } catch (e: CancellationException) {
                    throw e
                } catch (e: AgentError) {
                    if (e.agentBlocked) {
                        // herdr's "t13 is blocked (permission)": who waits,
                        // and where to answer; the question comes up over
                        // the field.
                        onBlocked()
                        blocked = true
                        HerdrSendOutcome.NotSent("${pane.agentName} is waiting for you to confirm an action. Answer it above first.")
                    } else {
                        HerdrSendOutcome.of(e)
                    }
                } catch (e: Throwable) {
                    HerdrSendOutcome.of(e)
                }
                if (outcome is HerdrSendOutcome.NotSent) {
                    if (shown != null) chat?.unsend(shown, back = attached.isEmpty() && quoted.isEmpty())
                    Haptics.notify(Haptics.Notify.Error)
                    AgentUnsent.giveBack(
                        pairingId, pane.id,
                        AgentUnsent.Message(typed.ifEmpty { message }, attached, quoted, outcome.reason, blocked = blocked),
                    )
                } else {
                    // Delivered, or may have been: it stays sent, so it is
                    // never sent, and run, twice.
                    if (shown != null) chat?.sent(shown, sendScope)
                    // A swipe up on the field brings it back (as typed).
                    ComposerHistory.agents.add("${agents.pairingId.orEmpty()}/${pane.id}", typed)
                    notice = outcome.notice
                    // Codex answers a typed `/model <id>` on its terminal only.
                    if (screen != null) sendScope.launch {
                        val refused = agents.codexRefusal(pane, screen) ?: return@launch
                        Haptics.notify(Haptics.Notify.Error)
                        error = refused
                    }
                }
            } finally {
                sending = false
            }
        }
    }

    /** Sends a command without touching what is being typed. [takeBack] is
     *  called when it never got there, or Codex refused it. */
    fun pick(command: String, takeBack: () -> Unit = {}) {
        Haptics.selection()
        error = null
        notice = null
        val shown = if (pane.commandShowsOnScreen(command)) null else chat?.send(command)
        onSent(command)
        sendScope.launch {
            val screen = agents.screenBeforeSwitch(pane, command)
            val outcome = try {
                HerdrSendOutcome.of(agents.prompt(pane, command))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                HerdrSendOutcome.ofPick(e)
            }
            if (outcome is HerdrSendOutcome.NotSent) {
                if (shown != null) chat?.unsend(shown)
                takeBack()
                Haptics.notify(Haptics.Notify.Error)
                error = outcome.reason
            } else {
                if (shown != null) chat?.sent(shown, sendScope)
                notice = outcome.notice
                val refused = agents.codexRefusal(pane, screen) ?: return@launch
                takeBack()
                Haptics.notify(Haptics.Notify.Error)
                error = refused
            }
        }
    }

    // A running chat's model and level for every agent with direct mid-chat
    // switch commands (Claude Code, Codex, agy, pi, omp, grok), and OpenCode
    // where the computer switches it.
    val latestPick = rememberUpdatedState<(String, () -> Unit) -> Unit> { command, takeBack -> pick(command, takeBack) }
    // Bumped to open the model list (a bare `/model` was sent).
    var modelRequest by remember(pane.id) { mutableStateOf(0) }
    val switchKind = AgentSessionPick.kindFor(pane.agent)
    val sessionPick = if (chat != null && switchKind != null) {
        val agentName = pane.agent ?: switchKind.raw
        remember(pane.id, chat, agentName) {
            AgentSessionPick({ agents.launchCatalog(switchKind, pane.cwd) }, chat, agy = agentName == "agy", agent = agentName) { command, takeBack -> latestPick.value(command, takeBack) }
                .also { it.devOpen = me.yetone.alma.support.DevFlags.env("ALMA_DEV_HERDR_PICK") }
        }
    } else null
    LaunchedEffect(sessionPick) { sessionPick?.load(this) }

    val sideChatDoor = LocalSideChatDoor.current
    /** "/side": what follows is asked beside the session, with the passages
     *  quoted here. The agent hears nothing of it. Only this name: Claude
     *  Code and omp have a /btw of their own. */
    fun startSideChat(question: String, door: SideChatDoor) {
        val quoted = quotes
        ComposerHistory.agents.add("${agents.pairingId.orEmpty()}/${pane.id}", text)
        error = null
        notice = null
        onQuotes(emptyList())
        text = ""
        AgentComposerDrafts.save(agents.pairingId, pane.id, "", emptyList())
        if (quoted.size > 1 && question.isNotEmpty()) door.open(question = HerdrQuote.compose(quoted.map { it.text }, question))
        else door.open(ReplyTo.of(quoted, pane.id), question)
    }

    fun submit() {
        promptOptimizer.cancel(clearUndo = true)
        // Alma's own /rewind opens its sheet; it never reaches the agent.
        if (onRewind != null && attachments.isEmpty() && HerdrRewind.isCommand(text)) {
            text = ""
            onRewind()
            return
        }
        if (sideChatDoor != null && attachments.isEmpty() && editing == null) SideChat.command(text, listOf("/side"))?.let { question ->
            startSideChat(question, sideChatDoor)
            return
        }
        // Alma's own list, not the picker on the agent's terminal.
        if (attachments.isEmpty() && quotes.isEmpty() && editing == null && sessionPick?.catalog != null &&
            AgentSessionPick.opensPicker(text, pane.agent)
        ) {
            text = ""
            Haptics.selection()
            modelRequest += 1
            return
        }
        // A path with a space in it is quoted, so it stays one path.
        val paths = attachments.mapNotNull { it.path }.map { if (it.contains(" ")) "\"$it\"" else it }
        var message = text.trim()
        if (paths.isNotEmpty()) message = (paths + message).filter { it.isNotEmpty() }.joinToString(" ")
        // An edit goes in its message's place (AgentResend.kt): the chat
        // goes back to before it, and this is sent from there.
        editing?.let { edit ->
            if (message.isEmpty()) return
            val qs = quotes
            val full = if (qs.isEmpty()) message else HerdrQuote.compose(qs.map { it.text }, message)
            if (!onResend(HerdrEdit(edit.messageID, full))) return
            if (qs.isNotEmpty()) onQuotes(emptyList())
            error = null
            notice = null
            Haptics.notify(Haptics.Notify.Success)
            text = ""
            attachments.clear()
            return
        }
        val qs = quotes
        if (qs.isEmpty() || message.isEmpty()) {
            send(message)
            return
        }
        onQuotes(emptyList())
        send(HerdrQuote.compose(qs.map { it.text }, message), quoted = qs)
    }

    /** Send Now or a cancel from the strip: a refusal shows under it. */
    fun scheduleCall(call: suspend () -> Unit) {
        scope.launch {
            try {
                call()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                notice = null
                error = me.yetone.alma.support.ErrorText.of(e, e.toString())
                Haptics.notify(Haptics.Notify.Error)
            }
        }
    }

    Column(
        Modifier.fillMaxWidth().padding(bottom = 8.dp).settlesHeight(LocalReduceMotion.current, part),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        // A send the chat makes by itself later (HerdrScheduledSend): what
        // goes in and when, a tap edits it. As the Alma chat's.
        val scheduled = pane.scheduledSend
        AnimatedVisibility(scheduled != null, enter = floatUpEnter(), exit = floatUpExit()) {
            var last by remember { mutableStateOf(scheduled) }
            if (scheduled != null) last = scheduled
            last?.let { s ->
                me.yetone.alma.chat.ScheduledSendStrip(
                    s,
                    edit = {
                        scheduleWords = null
                        scheduleShown = true
                    },
                    sendNow = { scheduleCall { agents.setScheduledSend(pane, s.text, java.time.Instant.now()) } },
                    cancel = { scheduleCall { agents.cancelScheduledSend(pane) } },
                    modifier = Modifier.padding(horizontal = Theme.Spacing.gutter),
                )
            }
        }
        if (scheduleShown) {
            me.yetone.alma.chat.ScheduledSendSheet(
                pane.scheduledSend,
                onDismiss = { scheduleShown = false },
                schedule = { words, at ->
                    try {
                        agents.setScheduledSend(pane, words, at)
                        error = null
                        // The field's words are on their way: out of the field.
                        val taken = scheduleWords
                        if (taken != null && text.trim() == taken) text = ""
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: Throwable) {
                        notice = null
                        error = me.yetone.alma.support.ErrorText.of(e, e.toString())
                        Haptics.notify(Haptics.Notify.Error)
                    }
                    // Closed either way: a refusal shows under the field,
                    // whose words stay.
                    true
                },
                cancel = { scheduleCall { agents.cancelScheduledSend(pane) } },
                initialText = scheduleWords,
            )
        }
        AnimatedVisibility(editing != null, enter = floatUpEnter(), exit = floatUpExit()) {
            var last by remember { mutableStateOf(editing) }
            if (editing != null) last = editing
            last?.let { e ->
                AgentEditingStrip(e.text) {
                    Haptics.selection()
                    onCancelEdit()
                }
            }
        }
        // A card a quote, each under the one before (X: @9Xiaorun80689),
        // each with its own ×.
        AnimatedVisibility(quotes.isNotEmpty(), enter = floatUpEnter(), exit = floatUpExit()) {
            var last by remember { mutableStateOf(quotes) }
            if (quotes.isNotEmpty()) last = quotes
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                last.forEach { q ->
                    key(q.id) {
                        val from = if (q.cite.threadId.startsWith(SideAgent.PREFIX)) "Side Chat"
                        else "Replying to ${pane.agent?.let { capitalized(it) } ?: L10n.tr("the agent")}"
                        ReplyStrip(from, cancel = {
                            Haptics.selection()
                            onQuotes(latestQuotes.filter { it.id != q.id })
                        }) { CiteText(q.cite) }
                    }
                }
            }
        }
        // Not for the one frame a message that didn't go takes to come back
        // into the box: they came up and went again, the page with them.
        val chipsUp = (ships || replies.isNotEmpty()) && text.isEmpty() && attachments.isEmpty() && quotes.isEmpty() && unsent == null
        // Whether the chips leave room at their end for the scroll-to-bottom
        // arrow: measured, the chips' width against the row's.
        var chipRoom by remember { mutableStateOf(false) }
        if (endArrow != null) {
            val room = chipsUp && chipRoom
            SideEffect { endArrow.chipRoom = room }
            DisposableEffect(endArrow) { onDispose { endArrow.chipRoom = false } }
        }
        AnimatedVisibility(chipsUp, enter = floatUpEnter(), exit = floatUpExit()) {
            var lastReplies by remember { mutableStateOf(replies) }
            var lastShips by remember { mutableStateOf(ships) }
            if (ships || replies.isNotEmpty()) { lastReplies = replies; lastShips = ships }
            val density = LocalDensity.current
            var rowWidth by remember { mutableIntStateOf(0) }
            var chipsWidth by remember { mutableIntStateOf(0) }
            // Gutters both sides, a gap, the arrow.
            val fits = chipsWidth > 0 && rowWidth > 0 &&
                chipsWidth + with(density) { (Theme.Spacing.gutter * 2 + 12.dp + 38.dp).roundToPx() } <= rowWidth
            SideEffect { chipRoom = fits }
            Box(Modifier.fillMaxWidth().onSizeChanged { rowWidth = it.width }, contentAlignment = Alignment.CenterEnd) {
                ChipRow(lastShips, lastReplies, sending, onEdit = { text = it; draftFocus += 1 }, onSend = { send(it) }, onChipsWidth = { chipsWidth = it })
                if (endArrow != null) {
                    androidx.compose.animation.AnimatedVisibility(
                        fits && chipsUp && endArrow.away && !endArrow.folded,
                        enter = scaleIn(Motion.snappy(), initialScale = 0.6f) + fadeIn(Motion.snappy()),
                        exit = scaleOut(Motion.snappy(), targetScale = 0.6f) + fadeOut(Motion.snappy()),
                    ) {
                        EndArrowButton(endArrow.unseenBelow, endArrow.working, Modifier.padding(end = Theme.Spacing.gutter)) { endArrow.go() }
                    }
                }
            }
        }
        AnimatedVisibility(slash != null, enter = floatUpEnter(), exit = floatUpExit()) {
            var last by remember { mutableStateOf("") }
            if (slash != null) last = slash
            LaunchedEffect(pane.id) {
                if (commands == null) commands = AgentCommand.builtIn(pane.agent) + agents.commands(pane)
            }
            val all = commands ?: AgentCommand.builtIn(pane.agent)
            SlashCommandList(
                AgentCommand.matching(last, HerdrRewind.withSide(if (onRewind != null) HerdrRewind.withCommand(all) else all, sideChatDoor != null)),
                prompts = PromptInfo.matching(last, prompts.orEmpty()),
                // It fills the field, its first {{blank}} selected; Send sends it.
                pickPrompt = { prompt ->
                    Haptics.selection()
                    text = prompt.content
                    // One that is itself a "/name" would hold the list open.
                    slashClosed = true
                    blankSelection = FieldSelection.ofBlank(prompt.content, prompt.content)
                    draftFocus += 1
                },
            ) { command ->
                Haptics.selection()
                if (onRewind != null && command.name == HerdrRewind.command.name) {
                    text = ""
                    onRewind()
                } else {
                    text = "/${command.name} "
                }
            }
        }
        AnimatedVisibility(mention != null && mentionSigil != null, enter = floatUpEnter(), exit = floatUpExit()) {
            var last by remember { mutableStateOf("") }
            if (mention != null) last = mention
            LaunchedEffect(pane.id) {
                if (mentions == null) mentions = agents.mentions(pane)
            }
            val sigil = mentionSigil ?: '@'
            SlashCommandList(AgentCommand.matchingMentions(last, mentions.orEmpty(), sigil), sigil.toString()) { command ->
                Haptics.selection()
                val at = AgentCommand.mentionQuery(text, sigil)?.second ?: return@SlashCommandList
                text = text.substring(0, at) + AgentCommand.mentionText(command.name, sigil) + " "
            }
        }
        val shownError = error
        val shownNotice = notice
        if (shownError != null) {
            T(shownError, IosFont.caption, Theme.Text.destructive, Modifier.fadesIn().fillMaxWidth().padding(horizontal = Theme.Spacing.gutter))
        } else if (shownNotice != null) {
            T(shownNotice, IosFont.caption, Theme.Text.secondary, Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter))
            LaunchedEffect(shownNotice) {
                delay(4_000)
                if (notice == shownNotice) notice = null
            }
        }
        if (attachments.isNotEmpty()) {
            Row(
                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState())
                    .padding(horizontal = Theme.Spacing.gutter, vertical = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                attachments.forEach { a ->
                    key(a.id) {
                        val appear = remember { MutableTransitionState(false) }.apply { targetState = true }
                        AnimatedVisibility(appear, enter = scaleIn(Motion.snappy(), initialScale = 0.7f) + fadeIn(Motion.snappy())) {
                            Box(Modifier.padding(top = 6.dp, end = 6.dp)) {
                                Box(contentAlignment = Alignment.Center) {
                                    AttachmentPreview(a)
                                    if (a.path == null) Spinner()
                                }
                                Box(
                                    Modifier.align(Alignment.TopEnd).offset(6.dp, (-6).dp).size(20.dp)
                                        .clip(CircleShape).background(Color.Black.copy(alpha = 0.6f))
                                        .pressable { dropped(a.id) }
                                        .semantics { contentDescription = if (a.isVideo) "Remove video" else if (a.thumbnail == null) "Remove file" else "Remove photo" },
                                    contentAlignment = Alignment.Center,
                                ) { Sym("xmark", 10.dp, Color.White) }
                            }
                        }
                    }
                }
            }
        }
        val quick = AgentCommand.builtIn(pane.agent).map { it.name }
        val compact: (() -> Unit)? = if ((sessionPick != null && switchKind != AgentKind.OpenCode) || "compact" in quick) ({ pick("/compact") }) else null
        AgentComposerCard(onTap = { if (dictationIdle) draftFocus += 1 }, greeted = greeted) {
            // The field, or what is being said, across the card's top.
            if (!dictationIdle) {
                // Speaking: the words gather here, then go into the field to
                // read over and send. The row under it stays as it was, the
                // microphone under a holding finger with it.
                DictationPill(
                    dictation,
                    onSend = { words ->
                        val typed = text.trim()
                        text = if (typed.isEmpty()) words else "$typed $words"
                    },
                    modifier = Modifier.fillMaxWidth().height(36.dp),
                    sendSymbol = "checkmark",
                    sendLabel = "Use these words",
                    plain = true,
                )
            } else {
                val showOptimize = !offline && dictationIdle && !sending &&
                    (text.isNotBlank() || promptOptimizer.isOptimizing)
                val showOptimizeUndo = dictationIdle && !sending && promptOptimizer.canUndo
                val trailingOptDp = (if (showOptimize) 30.dp else 0.dp) + (if (showOptimizeUndo) 30.dp else 0.dp)
                Box(Modifier.fillMaxWidth().heightIn(min = 36.dp), contentAlignment = Alignment.CenterStart) {
                    CompositionLocalProvider(LocalBubbleHandover provides chat?.handover) { AgentComposerField(
                        text = text,
                        cameBack = cameBack,
                        onTextChange = { text = it },
                        placeholder = if (editing != null) "Edit message" else placeholder,
                        modifier = Modifier.fillMaxWidth()
                            .historySwipe { up ->
                                if (attachments.isNotEmpty()) return@historySwipe
                                val s = ComposerHistory.agents.step("${agents.pairingId.orEmpty()}/${pane.id}", older = up, text = text)
                                    ?: return@historySwipe
                                Haptics.selection()
                                text = s
                            }
                            .agentCardField(end = trailingOptDp)
                            // Inside the padding: the words' own box.
                            .onGloballyPositioned { wordsOrigin.rect = it.windowRect() },
                        focusRequest = focusRequest + draftFocus,
                        select = blankSelection,
                        pieces = { ComposerMarks.agentPieces(it, commands ?: AgentCommand.builtIn(pane.agent), mentionSigil, mentions.orEmpty()) },
                        onReturn = { if (canSend) submit() },
                        onEscape = {
                            if (listShown) {
                                slashClosed = true
                                true
                            } else false
                        },
                        onFocusLost = { if (listShown) slashClosed = true },
                    ) { images ->
                        for (image in images.take(6)) scope.launch { attach(image) }
                    } }
                    if (showOptimize || showOptimizeUndo) {
                        Row(
                            Modifier.align(Alignment.BottomEnd).padding(end = 2.dp, bottom = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            if (showOptimizeUndo) {
                                Box(
                                    Modifier.size(30.dp, 24.dp)
                                        .pressable {
                                            Haptics.selection()
                                            promptOptimizer.popUndo()?.let { (orig, _) -> text = orig }
                                        }
                                        .semantics { contentDescription = L10n.tr("Undo optimization") },
                                    contentAlignment = Alignment.Center,
                                ) { Sym("arrow.uturn.backward", sysFont(15), Theme.Personal.ink.copy(alpha = 0.55f)) }
                            }
                            if (showOptimize) {
                                val running = promptOptimizer.isOptimizing
                                Box(
                                    Modifier.size(30.dp, 24.dp)
                                        .pressable {
                                            Haptics.impact(Haptics.Impact.Light)
                                            error = null
                                            val api = me.yetone.alma.networking.AlmaApi(agents.backend)
                                            promptOptimizer.toggleOptimize(
                                                scope = scope,
                                                draft = text,
                                                run = { prompt -> api.optimizePrompt(prompt, mode = "herdr") },
                                                currentText = { text },
                                                apply = { optimized, _ -> text = optimized },
                                                onError = { msg -> error = msg },
                                            )
                                        }
                                        .semantics {
                                            contentDescription = L10n.tr(if (running) "Optimizing prompt… Tap to cancel" else "Optimize prompt")
                                        },
                                    contentAlignment = Alignment.Center,
                                ) {
                                    if (running) {
                                        me.yetone.alma.design.Spinner(me.yetone.alma.design.SpinnerSize.mini, Theme.Text.secondary)
                                    } else {
                                        Sym("sparkles", sysFont(15), Theme.Personal.ink.copy(alpha = 0.55f))
                                    }
                                }
                            }
                        }
                    }
                }
            }
            Box(Modifier.layoutId(ComposerBarLayout.LEADING)) {
                AgentAttachButton(attachMenu)
                IosMenu(
                    attachMenu.open,
                    attachMenu::dismiss,
                    listOf(
                        MenuItem("Photos & Videos", "photo.on.rectangle") {
                            photos.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageAndVideo))
                        },
                        MenuItem("Take Photo", "camera") {
                            if (context.packageManager.hasSystemFeature(android.content.pm.PackageManager.FEATURE_CAMERA_ANY)) takingPhoto = true
                        },
                        MenuItem("Files", "folder") { files.launch(arrayOf("*/*")) },
                    ),
                    offset = aboveTools, alignment = Alignment.BottomStart, focusable = false,
                )
                BackHandler(enabled = attachMenu.open) { attachMenu.dismiss() }
                // A photo taken here goes up as JPEG, as from the Alma chat's composer (Discord: closedai777).
                FullScreenCover(takingPhoto, onDismiss = { takingPhoto = false }, darkTop = true) {
                    me.yetone.alma.chat.CameraPicker { bmp ->
                        takingPhoto = false
                        if (bmp != null) scope.launch {
                            val jpeg = withContext(Dispatchers.Default) { me.yetone.alma.chat.AttachmentImage.jpeg(bmp) } ?: return@launch
                            upload(bmp, jpeg, "image/jpeg")
                        }
                    }
                }
            }
            // What the chat itself does: goals, a send for later, what the
            // agent may do without asking, compacting.
            val app = LocalApp.current
            ComposerMoreButton(
                {
                    buildList {
                        onGoalLoop?.let { add(MenuItem("Goal or loop…", "target") { it() }) }
                        // The field's words, sent by the chat itself later.
                        if (app?.settings?.shows(Feature.ScheduledSend) != false) add(MenuItem("Schedule a Send…", "clock", enabled = !offline && editing == null && text.isNotBlank()) {
                            scheduleWords = text.trim()
                            scheduleShown = true
                        })
                        if (sideChatDoor != null) add(MenuItem("Side Chat", "plus.bubble", enabled = !offline) { sideChatDoor.open() })
                        compact?.let { add(MenuItem("Compact context", "rectangle.compress.vertical") { it() }) }
                        if (pane.canSetPermission) {
                            add(MenuItem.Divider)
                            addAll(permissionSectionItems(pane, agents.restarts[pane.id]?.running == true) { mode ->
                                Haptics.impact(Haptics.Impact.Medium)
                                agents.setPermissionMode(pane, mode)
                            })
                        }
                    }
                },
                Modifier.layoutId(ComposerBarLayout.LEADING),
            )
            // The model and level the chat runs on, there from the start
            // (Claude's own aliases until the computer lists its models);
            // another agent's own /model shows its picker as its question
            // (Discord: -。-).
            if (sessionPick != null) AgentEffortButton(sessionPick, Modifier.layoutId(ComposerBarLayout.YIELDS))
            AgentChatModelButton(
                sessionPick, chat,
                if ("model" in quick) ({ pick("/model") }) else null,
                Modifier.layoutId(ComposerBarLayout.FLEXIBLE),
                request = modelRequest,
            )
            if (chat != null) AgentContextButton(chat, compact)
            // The microphone and send share one slot, so nothing beside
            // them moves as one gives way to the other.
            Box(Modifier.size(ComposerTools.sendSize)) {
                androidx.compose.animation.AnimatedVisibility(
                    showsMic,
                    enter = fadeIn(Motion.snappy()) + scaleIn(Motion.snappy(), initialScale = 0.6f),
                    exit = fadeOut(Motion.snappy()) + scaleOut(Motion.snappy(), targetScale = 0.6f),
                ) {
                    // Tap: talk until done is pressed. Hold: talk while held,
                    // and letting go puts the words in the field.
                    Box(Modifier.size(ComposerTools.sendSize).semantics { testTag = "agentComposerMic" }) {
                        DictateButton(
                            startDictation,
                            Modifier.size(ComposerTools.sendSize).clip(CircleShape).background(Theme.Personal.primary),
                            Theme.Personal.onPrimary,
                        )
                        Box(
                            Modifier.matchParentSize().holdToTalkZone(
                                onTap = {
                                    Haptics.impact(Haptics.Impact.Light)
                                    micFocus.clearFocus()
                                    startDictation()
                                },
                                onBegin = {
                                    if (dictation.isActive || !Dictation.authorized()) {
                                        // Asks for the microphone; the next hold talks.
                                        if (!dictation.isActive) startDictation()
                                        false
                                    } else {
                                        Haptics.impact(Haptics.Impact.Medium)
                                        micFocus.clearFocus()
                                        micHeld = true
                                        micCancels = false
                                        micCoyote.reset()
                                        dictation.start()
                                        true
                                    }
                                },
                                onMove = { _, dy ->
                                    val nowCancels = dy <= -micCancelPx
                                    micCancels = nowCancels
                                    micCoyote.record(if (nowCancels) me.yetone.alma.chat.HoldToTalk.Aim.CancelButton else me.yetone.alma.chat.HoldToTalk.Aim.None)
                                },
                                onRelease = {
                                    if (micHeld) {
                                        micHeld = false
                                        val resolved = micCoyote.resolve(if (micCancels) me.yetone.alma.chat.HoldToTalk.Aim.CancelButton else me.yetone.alma.chat.HoldToTalk.Aim.None)
                                        micCoyote.reset()
                                        if (resolved == me.yetone.alma.chat.HoldToTalk.Aim.CancelButton) {
                                            dictation.cancel()
                                        } else {
                                            scope.launch {
                                                val words = dictation.finish()
                                                if (words.isNotEmpty()) {
                                                    Haptics.impact(Haptics.Impact.Light)
                                                    val typed = text.trim()
                                                    text = if (typed.isEmpty()) words else "$typed $words"
                                                }
                                            }
                                        }
                                    }
                                },
                                onInterrupted = {
                                    if (micHeld) {
                                        micHeld = false
                                        dictation.cancel()
                                    }
                                },
                            ),
                        )
                    }
                }
                if (dictationIdle && !showsMic) AgentSendButton(canSend, sending) { submit() }
            }
        }
    }
}

/** A rewind's message for the field, in place of what it held, and a quiet
 *  [notice] or an [error] under it (alone, when only the code went back, or
 *  nothing did). Each is its own, so the same words twice still land. */
class RestoredPrompt(val text: String, val notice: String? = null, val error: String? = null)

/** A draft put aside while a sent message is edited, and its chat's. */
private class ComposerStash(val paneID: String, val text: String, val attachments: List<ComposerAttachment>)

/** The agent's slash commands above the field, narrowing as the name is typed.
 *  A hundred skills are common, so only the rows in sight are made; they have
 *  no keys, or a letter that moves a row down would scroll the list after it
 *  (postmortem/571). */
@Composable
internal fun SlashCommandList(
    commands: List<AgentCommand>,
    sigil: String = "/",
    /** The computer's saved prompts, in a section of their own. */
    prompts: List<PromptInfo> = emptyList(),
    pickPrompt: (PromptInfo) -> Unit = {},
    pick: (AgentCommand) -> Unit,
) {
    if (commands.isEmpty() && prompts.isEmpty()) return
    LazyColumn(
        Modifier.padding(horizontal = Theme.Spacing.gutter).fillMaxWidth()
            .heightIn(max = 240.dp)
            .floatingChrome(RoundedCornerShape(22.dp)),
        contentPadding = PaddingValues(vertical = 4.dp),
    ) {
        // First: an agent's own commands alone fill the panel, and prompts
        // after them are out of sight.
        if (prompts.isNotEmpty()) {
            item { PickerSectionHeader("Prompts") }
            items(prompts) { p -> PickerRow("text.quote", p.name, p.content) { pickPrompt(p) } }
            if (commands.isNotEmpty()) item { PickerSectionHeader("Commands") }
        }
        items(commands.size) { i ->
            val command = commands[i]
            Row(
                Modifier.fillMaxWidth().pressable { pick(command) }
                    .semantics(mergeDescendants = true) {}
                    .padding(horizontal = 14.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                T(
                    sigil + command.name,
                    IosFont.subheadline.copy(fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace),
                    Theme.Text.primary, maxLines = 1,
                )
                T(command.description, IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f), maxLines = 1, align = TextAlign.Start)
            }
        }
    }
}

/** Amp's row over the composer once a turn is over: Ship (and, under its
 *  chevron, the rest of what finishing a change takes), then the replies,
 *  each sent with a tap; long-pressed, a reply goes into the field to edit. */
@Composable
private fun ChipRow(ships: Boolean, replies: List<String>, sending: Boolean, onEdit: (String) -> Unit, onSend: (String) -> Unit, onChipsWidth: (Int) -> Unit = {}) {
    Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = Theme.Spacing.gutter, vertical = 4.dp)) {
        // Their own width, not the row's: what's left at the end is where
        // the scroll-to-bottom arrow can sit.
        Row(
            Modifier.onSizeChanged { onChipsWidth(it.width) },
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (ships) ShipButton(sending, onSend)
            replies.forEach { key(it) { ReplyChip(it, sending, onEdit, onSend) } }
        }
    }
}

@Composable
private fun ShipButton(sending: Boolean, onSend: (String) -> Unit) {
    var menu by remember { mutableStateOf(false) }
    Row(
        Modifier.height(38.dp).floatingChrome(CircleShape).semantics { testTag = "agentShip" },
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            Modifier.fillMaxHeight().pressable(enabled = !sending) {
                Haptics.impact(Haptics.Impact.Light)
                onSend(ShipAction.Ship.prompt)
            }.padding(start = 14.dp, end = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Sym(ShipAction.Ship.icon, IosFont.subheadline, Theme.Text.primary)
            T(ShipAction.Ship.label, IosFont.subheadline.semibold, Theme.Text.primary)
        }
        Box(Modifier.size(1.dp, 18.dp).background(Theme.Text.primary.copy(alpha = 0.15f)))
        Box {
            Box(
                Modifier.fillMaxHeight().width(34.dp).pressable(enabled = !sending) { menu = true }
                    .semantics { contentDescription = L10n.tr("More Ways to Ship") },
                contentAlignment = Alignment.Center,
            ) { Sym("chevron.down", IosFont.caption.semibold, Theme.Text.secondary) }
            IosMenu(
                menu, { menu = false },
                ShipAction.more.map { a ->
                    MenuItem(a.label, a.icon) {
                        Haptics.impact(Haptics.Impact.Light)
                        onSend(a.prompt)
                    }
                },
                alignment = Alignment.BottomStart,
                tint = Sys.label,
            )
        }
    }
}

/** One reply: a tap sends it as is; a long press asks whether to send it or
 *  put it in the message field to edit. */
@Composable
private fun ReplyChip(reply: String, sending: Boolean, onEdit: (String) -> Unit, onSend: (String) -> Unit) {
    var menu by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()
    Box {
        Row(
            Modifier.height(38.dp)
                .contextMenuAnchor(anchor)
                .floatingChrome(CircleShape)
                .pressable(enabled = !sending, onLongClick = {
                    Haptics.impact(Haptics.Impact.Medium)
                    menu = true
                }) {
                    Haptics.impact(Haptics.Impact.Light)
                    onSend(reply)
                }
                .semantics(mergeDescendants = true) { contentDescription = "Send suggestion: $reply"; testTag = "agentReply" }
                .padding(start = 9.dp, end = 14.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(7.dp),
        ) { ReplyChipLabel(reply) }
        IosContextMenu(
            menu, { menu = false },
            listOf(
                MenuItem("Send", symbol = "arrow.up") { onSend(reply) },
                MenuItem("Edit", symbol = "pencil") { onEdit(reply) },
            ),
            anchor, previewShape = CircleShape,
        ) {
            Row(
                Modifier.fillMaxSize().padding(start = 9.dp, end = 14.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(7.dp),
            ) { ReplyChipLabel(reply) }
        }
    }
}

@Composable
private fun ReplyChipLabel(reply: String) {
    Box(Modifier.size(20.dp).background(Theme.accent, CircleShape), contentAlignment = Alignment.Center) {
        Sym("arrow.up", 12.dp, Theme.Palette.primaryForeground)
    }
    T(reply, IosFont.subheadline, Theme.Text.primary, Modifier.widthIn(max = 240.dp), maxLines = 1, overflow = TextOverflow.Ellipsis, align = TextAlign.Start)
}

/** What Ship sends, and what its chevron offers besides, asked of the agent
 *  in the person's own language. iOS's ShipAction. */
enum class ShipAction(private val labelKey: String, val icon: String, private val promptKey: String) {
    Ship("Ship", "paperplane", "Commit these changes and push them."),
    Commit("Commit", "checkmark.circle", "Commit these changes."),
    Push("Push", "arrow.up.to.line", "Push the commits."),
    PullRequest("Open a Pull Request", "arrow.triangle.pull", "Open a pull request for these changes."),
    Review("Review the Changes", "eye", "Review these changes for bugs before we ship them."),
    Test("Run the Tests", "checklist", "Run the tests.");

    val label: String get() = L10n.tr(labelKey)
    val prompt: String get() = L10n.tr(promptKey)

    companion object {
        val more = listOf(Commit, Push, PullRequest, Review, Test)
    }
}

@Composable
internal fun AttachmentPreview(a: ComposerAttachment) {
    val thumbnail = a.thumbnail
    if (thumbnail != null) {
        Box(contentAlignment = Alignment.Center) {
            Image(
                thumbnail, null,
                Modifier.size(64.dp).clip(RoundedCornerShape(12.dp)),
                contentScale = ContentScale.Crop,
            )
            if (a.isVideo && a.path != null) {
                // A video's still, marked as one.
                Box(
                    Modifier.size(26.dp).clip(CircleShape).background(Color.Black.copy(alpha = 0.45f)),
                    contentAlignment = Alignment.Center,
                ) { Sym("play.fill", 11.dp, Color.White) }
            }
        }
    } else if (a.isVideo || a.fetches) {
        Box(Modifier.size(64.dp).background(Theme.Text.primary.copy(alpha = 0.06f), RoundedCornerShape(12.dp)))
        val path = a.path
        if (a.fetches && path != null) {
            val api = LocalApp.current?.api(LocalHerdrComputer.current)
            val machine = LocalHerdrMachine.current
            // Without the picture the tile has the file's name.
            LaunchedEffect(a, api) {
                a.thumbnail = (listOf(HerdrMedia.url(path, machine)) + HerdrMedia.fallback(path, machine))
                    .firstNotNullOfOrNull { me.yetone.alma.support.ImageCache.image(it, api) }?.asImageBitmap()
                a.fetches = false
            }
        }
    } else {
        Column(
            Modifier.size(width = 88.dp, height = 64.dp)
                .background(Theme.Text.primary.copy(alpha = 0.06f), RoundedCornerShape(12.dp))
                .padding(6.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(4.dp, Alignment.CenterVertically),
        ) {
            Sym("doc", IosFont.title3, Theme.Text.secondary)
            T(a.name ?: "File", IosFont.caption2, Theme.Text.primary, maxLines = 2, align = TextAlign.Center, overflow = TextOverflow.MiddleEllipsis)
        }
    }
}

/** The digits a hardware keyboard picks a banner option with. */
private val optionDigits: Map<Key, String> = mapOf(
    Key.One to "1", Key.Two to "2", Key.Three to "3", Key.Four to "4", Key.Five to "5",
    Key.Six to "6", Key.Seven to "7", Key.Eight to "8", Key.Nine to "9",
)


/** A file change waiting for approval: the file, then what changes in it. */
private val FOLDER_TAIL_RE = Regex("^.*?/(?=[^/]+/[^/]+$)")

@Composable
internal fun EditPreview(tool: HerdrToolCall) {
    val path = tool.string("file_path") ?: ""
    val name = path.substringAfterLast('/')
    // The folder's last two levels, the rest an ellipsis.
    val folder = path.substringBeforeLast('/', "").replace(FOLDER_TAIL_RE, "…/")
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
            Sym(if (tool.name == "Write") "doc.badge.plus" else "pencil.line", IosFont.caption, Theme.Text.secondary)
            T(name, IosFont.caption.semibold, Theme.Text.secondary, maxLines = 1)
            T(folder, IosFont.caption, Theme.Text.tertiary, Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.StartEllipsis)
        }
        val edits = remember(tool.name, tool.input) {
            when (tool.name) {
                "Write" -> listOf(editPage("", tool.string("content") ?: ""))
                "MultiEdit" -> (tool.input["edits"]?.array ?: emptyList()).map { e ->
                    editPage(e["old_string"]?.string ?: "", e["new_string"]?.string ?: "")
                }
                else -> listOf(editPage(tool.string("old_string") ?: "", tool.string("new_string") ?: ""))
            }
        }
        val look = rememberEditLook()
        val scrolls = edits.indices.map { androidx.compose.runtime.key(it) { rememberScrollState() } }
        LazyColumn(Modifier.fillMaxWidth().heightIn(max = 170.dp)) {
            edits.forEachIndexed { i, page -> editItems(i, page, look, scrolls[i], if (i == 0) 0.dp else 6.dp) }
        }
    }
}

/** Why a pane that has been talking has no chat: which pane, the folder and
 *  session folders the computer looked in, and what stopped it. */
private fun sessionMissText(pane: HerdrPane, miss: AgentChatModel.SessionMiss?): String {
    val why = when {
        miss?.thread != null && miss.rivals.isNotEmpty() ->
            "Another ${pane.agentName} tab in this folder, ${miss.rivals.joinToString(", ")}, could have started the same session " +
                "(${miss.thread.take(8)}), so Alma won't guess which pane it belongs to. " +
                "Send a message in this pane, or close the other tab, and Alma will pick up the session that answers."
        miss != null -> "No ${pane.agentName} session in this folder has started since this pane opened."
        else -> "Alma can't tell which ${pane.agentName} session this pane is in yet."
    }
    val where = buildList {
        add("Pane ${pane.id}")
        if (miss != null) {
            add(miss.cwd)
            if (miss.searched.isNotEmpty()) add("Looked in ${miss.searched.joinToString(", ")}")
        }
    }
    return why + "\n\n" + where.joinToString("\n")
}

/** Padding at the bottom read while laid out ([bottom] reads state), so the
 *  keyboard's frames lay the list out again without composing it. */
@androidx.compose.runtime.Stable
internal class InsetPadding(
    private val sides: androidx.compose.ui.unit.Dp,
    private val top: androidx.compose.ui.unit.Dp,
    private val bottom: () -> androidx.compose.ui.unit.Dp,
) : PaddingValues {
    override fun calculateLeftPadding(layoutDirection: androidx.compose.ui.unit.LayoutDirection) = sides
    override fun calculateRightPadding(layoutDirection: androidx.compose.ui.unit.LayoutDirection) = sides
    override fun calculateTopPadding() = top
    override fun calculateBottomPadding() = bottom()
}

/** `padding(bottom = inset())`, read while laid out. */
internal fun Modifier.bottomInset(inset: () -> androidx.compose.ui.unit.Dp): Modifier = layout { measurable, constraints ->
    val b = inset().roundToPx().coerceAtLeast(0)
    val p = measurable.measure(constraints.offset(vertical = -b))
    layout(p.width, constraints.constrainHeight(p.height + b)) { p.place(0, 0) }
}

/**
 * Keeps the end of [list] in sight in the very frame [keys] change in, at
 * the row [last] names (null: not following). Asked for in an effect once
 * that frame was laid out, the list drew the new row under the composer for
 * a frame and pulled it up in the next, for every line an agent wrote
 * (postmortem 438). requestScrollToItem is applied by the list's next
 * measure, and right after composition that is still to come.
 */
@Composable
internal fun PinEndOnChange(list: androidx.compose.foundation.lazy.LazyListState, vararg keys: Any?, last: () -> Int?) {
    val seen = remember(list) { arrayOf<List<Any?>?>(null) }
    val now = keys.asList()
    SideEffect {
        val before = seen[0]
        // Lists by identity: a new transcript is a new list, and a long one is not read through.
        if (before != null && before.size == now.size && now.indices.all { before[it] === now[it] || (now[it] !is List<*> && before[it] == now[it]) }) return@SideEffect
        seen[0] = now
        last()?.let { list.requestScrollToItem(it, Int.MAX_VALUE / 2) }
    }
}

/**
 * While following, the end stays in sight in the same layout pass that the
 * bottom inset (the composer riding the keyboard) changes. An effect closed
 * the gap a frame later, so every frame of the keyboard drew the end under
 * the composer and then pulled it up — the conversation shook all the way
 * up and down (X: @Orz_C). requestScrollToItem is applied by the list's
 * measure, which comes right after this.
 */
internal fun Modifier.pinsEndOnInset(
    list: androidx.compose.foundation.lazy.LazyListState,
    inset: () -> androidx.compose.ui.unit.Dp,
    /** The page is on its way up to its end: it goes up with the inset and
     *  the rest of its way stays as it is. */
    rising: () -> Boolean = { false },
    following: () -> Boolean,
): Modifier = composed {
    val seen = remember { intArrayOf(Int.MIN_VALUE) }
    layout { measurable, constraints ->
        val b = inset().roundToPx()
        if (b != seen[0]) {
            val first = seen[0] == Int.MIN_VALUE
            val more = b - seen[0]
            seen[0] = b
            androidx.compose.runtime.snapshots.Snapshot.withoutReadObservation {
                val n = list.layoutInfo.totalItemsCount
                if (first || n == 0 || !following() || list.isScrollInProgress) return@withoutReadObservation
                if (!rising()) list.requestScrollToItem(n - 1, Int.MAX_VALUE / 2)
                // Down as well: left to the glide, the page went up all the
                // way first and came down again after the band.
                else list.requestScrollToItem(list.firstVisibleItemIndex, list.firstVisibleItemScrollOffset + more)
            }
        }
        val p = measurable.measure(constraints)
        layout(p.width, p.height) { p.place(0, 0) }
    }
}

/** What the queue's stack held last, for it to go out with. */
private class LastChips {
    var chips: List<QueuedChip> = emptyList(); private set
    var sendNow: List<String>? = null; private set
    var edits = false; private set
    fun keep(chips: List<QueuedChip>, sendNow: List<String>?, edits: Boolean) {
        this.chips = chips
        this.sendNow = sendNow
        this.edits = edits
    }
}
