// The conversation. Assistant text is flat and full-width; user messages
// are accent bubbles. The list is bottom-anchored and follows streaming
// only while the reader is already at the bottom.
// Port of Chat/ChatView.swift.

package me.yetone.alma.chat

import me.yetone.alma.agents.bottomInset
import me.yetone.alma.support.L10n
import me.yetone.alma.threads.NewReplies
import me.yetone.alma.personal.LocalPersonalChat
import me.yetone.alma.personal.PersonalStamp
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.runtime.SideEffect
import androidx.compose.ui.draw.drawBehind
import me.yetone.alma.personal.isPostedWhole
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.draw.clip
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.layout
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onPlaced
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch
import androidx.compose.ui.platform.LocalUriHandler
import me.yetone.alma.support.DevFlags
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.ConnectionStatus
import me.yetone.alma.app.LocalApp
import me.yetone.alma.settings.Feature
import me.yetone.alma.settings.shows
import me.yetone.alma.artifacts.ScreenFullView
import me.yetone.alma.artifacts.WorkspaceSheet
import me.yetone.alma.artifacts.WorkspaceRoute
import me.yetone.alma.artifacts.artifactWorkspace
import me.yetone.alma.design.*
import me.yetone.alma.networking.ApiError
import me.yetone.alma.networking.LeadApi
import me.yetone.alma.lead.HandOffSheet
import me.yetone.alma.lead.LeadBanners
import me.yetone.alma.lead.LeadBar
import me.yetone.alma.lead.LeadL
import me.yetone.alma.lead.LeadLinksModel
import me.yetone.alma.lead.LeadPoll
import me.yetone.alma.lead.leadBannersRoom
import me.yetone.alma.lead.leadOpen
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.ErrorDisclosure
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.ImageCache
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Log
import me.yetone.alma.threads.RenameDraft
import me.yetone.alma.threads.RenameThreadSheet
import java.time.Instant
import kotlin.math.abs
import kotlin.math.max
import kotlin.math.min

/** How close to the end still counts as "at the bottom" (points). */
internal val bottomSlack = 48.dp

internal const val FOOTER_KEY = "footer"
internal const val BOTTOM_KEY = "bottom"

internal object ChatListMath {
    fun bottomIndex(messageCount: Int, hasFooter: Boolean): Int =
        messageCount + if (hasFooter) 1 else 0

    /** Room between two rows of the list. A messenger bubble carries its own
     *  room above it (4dp inside a run, 16dp between), so there it adds none. */
    fun rowGap(imChat: Boolean): Dp = if (imChat) 0.dp else Theme.Spacing.messageGap

    /** What the cards under the last message (a send that failed, the browser
     *  guide) add above themselves: they carry no room of their own, and in a
     *  messenger chat the failed send's card sat right against the bubble. */
    fun footerGap(imChat: Boolean): Dp = Theme.Spacing.messageGap - rowGap(imChat)

    fun pinIndex(
        messageCount: Int,
        hasFooter: Boolean,
        lastUserIdx: Int,
        holdTail: Boolean,
        pinToBubble: Boolean,
        holdHeight: Float,
    ): Int {
        val toBubble = holdTail && pinToBubble && holdHeight > 0f && lastUserIdx >= 0
        return if (toBubble) lastUserIdx else bottomIndex(messageCount, hasFooter)
    }

    fun holdHeight(
        holdTail: Boolean,
        lastUserIdx: Int,
        viewport: Float,
        readingArea: Float,
        imeVisible: Boolean,
        exchangeHeight: Float,
        chromeAllowance: Float,
    ): Float {
        if (!holdTail || lastUserIdx < 0 || viewport <= 0f || exchangeHeight.isInfinite()) return 0f
        val area = if (readingArea > 0f) min(viewport.takeIf { !imeVisible && it > 0f } ?: readingArea, readingArea) else viewport
        return max(0f, area - exchangeHeight - chromeAllowance)
    }

    /** Whether a send's scroll still waits for the room under its message
     *  to be sized, [frames] in. A message that leaves no room never gets
     *  any, so the wait is short. */
    fun awaitsHold(toBubble: Boolean, holdHeight: Float, frames: Int): Boolean =
        toBubble && holdHeight <= 0f && frames < 4
}

/**
 * `ChatView.answerAnchor(_:)`: the marker `AssistantRow` puts where a
 * reply's answer begins (the first text after its last thinking or tool
 * row). The row applies `Modifier.answerAnchor(message.id)`; the page reads
 * where it landed to open at the start of an unread answer.
 */
/** The composer's last measured height with the keyboard down, for the next page's first frame. */
internal object ComposerHeightMemo { var last = 0f }

object ChatAnchors {
    fun answerAnchor(messageId: String) = "answer-$messageId"
}

/** Root-space top edges of the answer markers on this page, by message id. */
class AnswerAnchors {
    /** Read when landing, not written on each frame a row moves. */
    internal val coords = HashMap<String, androidx.compose.ui.layout.LayoutCoordinates>()
    fun top(messageId: String): Float? = coords[messageId]?.takeIf { it.isAttached }?.positionInRoot()?.y
}

val LocalAnswerAnchors = staticCompositionLocalOf<AnswerAnchors?> { null }

/** Marks where a reply's answer begins (see [ChatAnchors.answerAnchor]). */
fun Modifier.answerAnchor(messageId: String): Modifier = composed {
    val anchors = LocalAnswerAnchors.current
    if (anchors == null) this else this.onPlaced { anchors.coords[messageId] = it }
}

/** Mutable scroll bookkeeping that must not invalidate the view. */
class ScrollMemo {
    var minY = 0f
    var maxY = 0f
    var insetTop = 0f
    var insetBottom = 0f
    /** Last frame ended within `bottomSlack` of the end. */
    var near = true
    /**
     * Until then the page moves because the reading area was resized (the
     * keyboard coming or going resizes the hold), not because the reader
     * pulled it.
     */
    var resizedUntil: Instant = Instant.EPOCH
    /** The list is moving on its own account (a finger, a fling, a programmatic scroll). */
    var scrolling = false
    /** A finger is currently dragging the list (kept off composition state). */
    var dragging = false
    /** Whether the reader has touched/scrolled this visit (blocks late auto-landing). */
    var userInteracted = false
    var interactionGen = 0
    var jumpLogs = 0
    var quietSince: Instant = Instant.MAX
    /** Root-space top of the last message row, for the answer marker's offset inside it. */
    var lastRowTop: Float? = null
    /**
     * The list as the latest composition laid it out, for where a follow
     * lands. Read here and not from values the pin's closure caught: a
     * remembered lambda or function reference keeps the first composition's
     * values, so once a send added rows, the stream pinned the old end, the
     * question just sent, and threw a reader who had followed the end back
     * up to it (Discord: tangcuyu).
     */
    var rowCount = 0
    var hasFooter = false
    var lastUserIdx = -1
    var holdHeight = 0f
    /** Each message's item in the list: a long reply's rows after its own
     *  are items of their own (LongReplyRow), so a message's item is not
     *  always its index. */
    var itemOf: IntArray = IntArray(0)
    val bottomIndex: Int get() = ChatListMath.bottomIndex(rowCount, hasFooter)
    /** The animated pin under way, and whether another pin came while it ran. */
    var pinJob: kotlinx.coroutines.Job? = null
    var pinAgain = false
}

/** `onChange(of:)`: runs [action] when [value] changes after the first composition. */
@Composable
internal fun <T> OnChange(value: T, action: suspend CoroutineScope.(old: T, new: T) -> Unit) {
    val holder = remember { arrayOf<Any?>(value) }
    LaunchedEffect(value) {
        @Suppress("UNCHECKED_CAST") val old = holder[0] as T
        if (old == value) return@LaunchedEffect
        holder[0] = value
        action(old, value)
    }
}

/**
 * [OnChange] for a value that moves with the scroll (a drag, following the
 * end): read where it is collected, not in composition, where each change
 * composed the whole page and its composer again (X: @Orz_C).
 */
@Composable
internal fun <T> OnChangeOf(read: () -> T, action: suspend CoroutineScope.(old: T, new: T) -> Unit) {
    val get by rememberUpdatedState(read)
    val act by rememberUpdatedState(action)
    LaunchedEffect(Unit) {
        var old = androidx.compose.runtime.snapshots.Snapshot.withoutReadObservation { get() }
        snapshotFlow { get() }.collectLatest { new ->
            if (new == old) return@collectLatest
            val was = old
            old = new
            kotlinx.coroutines.coroutineScope { act(was, new) }
        }
    }
}

/** Its own recompose scope: what [content] reads recomposes only it. */
@Composable
internal fun Scoped(content: @Composable () -> Unit) = content()

/** Bodies run, for tests that count what a tap redoes (ChatTapCostTest). */
internal object ChatStats { @JvmField var chat = 0; @JvmField var rows = 0; @JvmField var composer = 0 }

@OptIn(ExperimentalLayoutApi::class, ExperimentalFoundationApi::class)
@Composable
fun ChatView(
    app: AppModel,
    model: ThreadModel,
    /** Home's own header (Alma, search, routines) in place of the navigation bar. */
    header: (@Composable () -> Unit)? = null,
    headerHeight: androidx.compose.ui.unit.Dp = 0.dp,
) {
    ChatStats.chat += 1
    val scope = rememberCoroutineScope()
    val density = LocalDensity.current
    val focusManager = LocalFocusManager.current
    val nav = LocalNav.current

    // Within `bottomSlack` of the end of the conversation.
    var atBottom by remember { mutableStateOf(true) }
    // Whether streaming keeps the reader pinned to the bottom. Off the
    // moment a finger takes hold of the list, and on again once the reader
    // is back at the bottom (or sends, or taps the arrow).
    var follow by remember { mutableStateOf(true) }
    val memo = remember { ScrollMemo() }
    var showModelPicker by remember { mutableStateOf(false) }
    var titleMenu by remember { mutableStateOf(false) }
    var rename by remember { mutableStateOf(RenameDraft()) }
    var showWorkspace by remember { mutableStateOf(false) }
    // Leads (docs/lead.md): the threads this chat leads, who led it, where
    // it was handed off. Read while the chat is on screen.
    val leadRef = model.thread?.id?.let { "alma:$it" }
    val lead = remember(leadRef) { leadRef?.let { LeadLinksModel(it) } }
    val leadBackend = app.apiFor(model.pairingId)?.backend
    if (lead != null) LeadPoll(lead, leadBackend)
    // Legion (docs/legion.md): the operation this chat commands or serves in.
    val legion = remember(leadRef) { leadRef?.let { me.yetone.alma.legion.LegionModel(it) } }
    LaunchedEffect(lead?.links) { lead?.links?.let { model.leading = it.lead?.active == true } }
    var handOff by remember { mutableStateOf(false) }
    var scheduleShown by remember { mutableStateOf(false) }
    val export = remember(model) { ThreadExportDoor() }
    val exportContext = androidx.compose.ui.platform.LocalContext.current
    // The side chat over this one (SideChatPage.kt): a quick question beside
    // the chat. Not from Alma's own conversation, a bot's, or a chat that is
    // a side chat itself.
    val sideDoor = rememberSideChatDoor { quote, question -> SideChatAsk.beside(app, model, quote, question) }
    val offersSide = !LocalPersonalChat.current && app.bots.room(model.threadId) == null &&
        app.bots.dmBot(model.threadId) == null && model.side == null && app.settings.shows(Feature.SideChat)
    var roomBannerHeight by remember { mutableFloatStateOf(0f) }
    // The chat's own actions: held on the title, and in the composer's More
    // (which has the model beside it, so not Change Model).
    fun chatMenu(showsModel: Boolean): List<MenuItem> = buildList {
        // A bot's chat goes by the bot's name, changed on the bot's page.
        if (app.bots.dmBot(model.threadId)?.isDefault != false) add(MenuItem("Rename", "pencil", enabled = app.status.isOnline && model.thread != null) {
            rename = RenameDraft.begin(model.threadId, model.title)
        })
        if (showsModel) add(MenuItem("Change Model", "cpu") { showModelPicker = true })
        add(MenuItem(
            "Remove Duplicate Replies",
            "sparkles.rectangle.stack",
            enabled = app.status.isOnline && model.thread != null && !model.isGenerating && model.dedupeNotice != ThreadModel.DedupeNotice.Running,
        ) {
            Haptics.impact(Haptics.Impact.Light)
            scope.launch { model.dedupeReplies() }
        })
        // An empty chat's project, as the Mac's composer picks it; locked
        // once the chat has messages (Discord: xiaoyumuxi).
        if (model.messages.isEmpty()) {
            val projects = me.yetone.alma.threads.ThreadGrouping.ordered(app.projectWorkspaces, app.projectOrder, { it.id }, { it.displayName })
            val current = model.workspaceId?.takeIf { id -> projects.any { it.id == id } }
            val pick: (String?) -> Unit = { id -> scope.launch { app.setThreadProject(model.threadId, id) } }
            add(MenuItem(
                "Project", "folder",
                enabled = app.status.isOnline,
                subtitle = projects.firstOrNull { it.id == current }?.displayName ?: L10n.tr("No project"),
                children = projects.map { w -> MenuItem(w.displayName, checked = w.id == current) { pick(w.id) } } +
                    MenuItem("No project", "tray", checked = current == null) { pick(null) },
            ))
        }
        ToolModes.of(app, model)?.let { mode ->
            add(MenuItem("Permission mode", mode.symbol, enabled = app.status.isOnline, subtitle = mode.label, children = ToolModes.rows(app, model, mode)))
        }
        if (app.settings.shows(Feature.ScheduledSend)) add(MenuItem("Schedule a Send…", "clock", enabled = app.status.isOnline && model.thread != null) { scheduleShown = true })
        val exportChat: (Boolean) -> Unit = { full ->
            Haptics.impact(Haptics.Impact.Light)
            scope.launch { export.open(exportContext, app.api, model.threadId, model.title, full) }
        }
        add(MenuItem(
            "Export", "square.and.arrow.up",
            enabled = app.status.isOnline && model.thread != null && model.messages.isNotEmpty() && !export.busy,
            children = listOf(
                MenuItem("Markdown") { exportChat(false) },
                MenuItem("Markdown with thinking and tools") { exportChat(true) },
            ),
        ))
        val side = model.side
        if (offersSide) {
            add(MenuItem("Side Chat", "plus.bubble", enabled = app.status.isOnline && model.thread != null && model.messages.isNotEmpty()) { sideDoor.open() })
        } else if (side != null && !side.away) {
            // Open here from the chat list, a side chat keeps its limits,
            // and this is where they are lifted.
            add(MenuItem("Can run commands", "terminal", checked = side.canRun) {
                Haptics.selection()
                scope.launch { model.allowCommands(!side.canRun) }
            })
        }
        add(MenuItem.Divider)
        // The chat directs threads instead of doing the work.
        add(MenuItem(LeadL.leadMode, "arrow.triangle.branch", checked = model.leading, enabled = app.status.isOnline && lead != null && leadBackend != null) {
            val l = lead ?: return@MenuItem
            val b = leadBackend ?: return@MenuItem
            val on = !model.leading
            model.leading = on
            scope.launch {
                l.call { if (on) LeadApi(b).start(l.ref) else LeadApi(b).stop(l.ref) }
                if (l.error != null) model.leading = !on
            }
        })
        add(MenuItem(LeadL.handOff, "arrow.uturn.forward", enabled = app.status.isOnline && leadRef != null && leadBackend != null) { handOff = true })
    }
    val openLead: (me.yetone.alma.networking.LeadOpen) -> Unit = { o ->
        if (!leadOpen(app, o, null)) Log.app.info("lead: ${o.threadId ?: o.pane} is on a computer this phone isn't paired with")
    }
    val lightbox = remember { Lightbox() }
    // Headless screenshot runs (iOS parity): ALMA_DEV_SCREEN=models|workspace|lightbox.
    LaunchedEffect(Unit) {
        val screen = DevFlags.env("ALMA_DEV_SCREEN") ?: if (DevFlags.annotate) "annotate" else null
        when (screen) {
            "models" -> showModelPicker = true
            "workspace" -> showWorkspace = true
            "lightbox", "annotate" -> repeat(40) {
                val url = model.messages.flatMap { it.parts }
                    .firstOrNull { it.kind == PartKind.File && (it.mediaType ?: "").startsWith("image/") }?.url
                val image = url?.let { me.yetone.alma.support.ImageCache.image(it, app.api) }
                if (url != null && image != null) { lightbox.show(image, url, annotating = screen == "annotate"); return@LaunchedEffect }
                delay(250)
            }
        }
    }
    val subagentKey = me.yetone.alma.threads.NavRestore.threadRoute(model.threadId)
    val restoredSubagent = remember(subagentKey) { app.consumeSubagentRestore(subagentKey) }
    var showSubagents by rememberSaveable { mutableStateOf(restoredSubagent?.list == true) }
    var subagentListPath by rememberSaveable { mutableStateOf(if (restoredSubagent?.list == true) restoredSubagent.id else null) }
    var openSubagentPartId by rememberSaveable { mutableStateOf(if (restoredSubagent?.list == false) restoredSubagent.id else null) }
    var subagentStateTouched by remember { mutableStateOf(false) }
    LaunchedEffect(showSubagents, subagentListPath, openSubagentPartId, model.threadId) {
        if (DevFlags.isDevLaunch) return@LaunchedEffect
        val active = showSubagents || openSubagentPartId != null
        if (!active && !subagentStateTouched) return@LaunchedEffect
        subagentStateTouched = true
        val route = me.yetone.alma.threads.NavRestore.threadRoute(model.threadId)
        if (active) {
            me.yetone.alma.threads.NavRestore.saveSubagent(
                app.pairing?.id,
                route,
                list = showSubagents,
                id = if (showSubagents) subagentListPath else openSubagentPartId,
            )
        } else {
            me.yetone.alma.threads.NavRestore.clearSubagentIfRoute(app.pairing?.id, route)
        }
    }
    val devTab = WorkspaceSheet.Tab.entries.firstOrNull { it.rawValue == DevFlags.workspaceTab } ?: WorkspaceSheet.Tab.Files
    var workspaceTab by remember { mutableStateOf(devTab) }
    // The floating Mac-screen thumbnail was closed for this turn.
    var screenPIPDismissed by remember { mutableStateOf(false) }
    // The Mac's screen filling the phone.
    var showScreenFull by remember { mutableStateOf(false) }
    // The agent opened a page in the Mac's sidebar browser this turn: keep
    // its thumbnail floating through the end of the turn, until closed or
    // the next turn starts.
    var browserPIPArmed by remember { mutableStateOf(false) }
    var browserPIPDismissed by remember { mutableStateOf(false) }
    val answerAnchors = remember { AnswerAnchors() }
    // After a send, the newest exchange is held at the top of the reading
    // area (ChatGPT-style) instead of sitting at the bottom: the tail is at
    // least the reading area tall, which is used up as the reply grows.
    // Off until the reader sends in this view, so an old thread opens
    // without a gap.
    var holdTail by remember { mutableStateOf(false) }
    // The reply the hold was kept for has finished: the room under a short
    // one is let go as soon as the reader is at the end, so a finished
    // conversation never ends in a screen of blank under its last line
    // (Discord: Been).
    var holdSpent by remember { mutableStateOf(false) }
    /** The wave a send sets off from the composer's top (SendRipple). */
    val ripple = remember { SendRipple() }
    // Whether a follow lands on the sent bubble rather than the end. Only
    // until the reader moves the page themselves.
    var pinToBubble by remember { mutableStateOf(false) }
    var viewport by remember { mutableFloatStateOf(0f) }
    // The reading area without the keyboard: the tallest one measured. The
    // hold is capped by this, so the keyboard coming up does not shrink the
    // page under a held exchange.
    var readingArea by remember { mutableFloatStateOf(0f) }
    var paneWidth by remember { mutableFloatStateOf(0f) }
    // Whether this visit already asked `ReadMarks` about an unread reply.
    var landingChecked by remember { mutableStateOf(false) }
    // Seeded with the last composer measured (keyboard down): a fresh page
    // first drew its rows with no room for the composer, the end under it,
    // then jumped up once the composer measured (Discord: tangcuyu).
    val navBarsBottom = WindowInsets.navigationBars.getBottom(density)
    var composerHeight by remember {
        val guess = ComposerHeightMemo.last.takeIf { it > 0f } ?: (navBarsBottom + with(density) { 80.dp.toPx() })
        mutableFloatStateOf(guess)
    }
    var listHeight by remember { mutableFloatStateOf(0f) }

    val ws = model.workspace
    val workspaceId = model.thread?.artifactWorkspace
    // A widget is a WebView, and the blur source is drawn a second time
    // into the bars' blur, an offscreen layer: on a Vulkan renderer the
    // WebView's draw there trips Chromium (SIGTRAP in drawVk on the
    // RenderThread) and takes the app down as the chat opens (Discord:
    // SeanLiu, WebView 157, Android 17). A chat holding one keeps the bars
    // unblurred; decided from the same messages the rows are, so no frame
    // ever draws a widget into the blur. Its glass then covers what scrolls
    // under it instead (HazeState.hasSource): with no source Haze drew
    // nothing, and the reply read through the composer (Discord: flyingcrp).
    val personalChat = LocalPersonalChat.current
    // A bot room or a bot's DM reads like a messenger: plain bubbles either
    // side, no reasoning, no tool cards — a bot's work stays on the Mac. The
    // speaking capsule over the composer is its one status line.
    val botRoom = app.bots.room(model.threadId)
    val imChat = !personalChat && (botRoom != null || app.bots.dmBot(model.threadId) != null)
    // The bot whose own chat this is: its face and name are the title.
    // The default bot's is Alma's conversation.
    val titleBot = if (personalChat) null else app.bots.dmBot(model.threadId)?.takeIf { !it.isDefault }
    // A messenger's bubbles and her stamps are made from the words; elsewhere
    // the page only follows which rows there are, and the last row reads its
    // own words (postmortem 436).
    val messages = if (imChat || personalChat) model.shown else model.shape.messages
    val imRows = remember(messages, imChat, botRoom != null) { if (imChat) BotIMChat.rows(messages, room = botRoom != null) else emptyList() }
    ToolModeRefresh(app, model)
    // The composer's More menu asks for these when it opens. One lambda for
    // the page's life, reading the latest chatMenu: a list or a fresh lambda
    // passed each time the chat redid itself redid the whole composer too
    // (postmortem/383).
    val chatMenuNow = rememberUpdatedState<() -> List<MenuItem>> { if (personalChat) emptyList() else chatMenu(showsModel = false) }
    val composerMore: () -> List<MenuItem> = remember { { chatMenuNow.value() } }
    // One pass per change of the list, and a stream's flush redoes only
    // the reply being written (ChatDerived, postmortem/373).
    val chatDerived = remember { ChatDerived() }
    val derived = remember(messages, model.isGenerating, personalChat) { chatDerived.update(messages, model.isGenerating, personalChat) }
    val holdsWidget = derived.holdsWidget
    // The personal conversation shows no tool calls or thinking, so it has
    // no fold-all button: one there folded what couldn't be seen and read as
    // broken (Discord: tangcuyu).
    val folds = derived.folds
    val recoveryRepeats = derived.recoveryRepeats
    val compactions = derived.compactions
    val steerStates = derived.steerStates
    val stamps = remember(messages, personalChat) { if (personalChat) PersonalStamp.stamped(messages.filterNot { it.isSilentReply || it.isHiddenRepeat }) else emptySet() }
    val patDates = if (personalChat) me.yetone.alma.personal.PersonalPats.dates(model.threadId) else emptyList()
    val pats = remember(messages, patDates) { if (personalChat) me.yetone.alma.personal.PersonalPats.placed(messages, patDates) else null }
    val imeVisible = WindowInsets.isImeVisible

    // The agent is on the Mac's desktop right now: its newest tool call in
    // this turn drives the computer (the computer-use tools, or the CLI).
    val lastTool = if (model.isGenerating) messages.lastOrNull()?.takeIf { it.role == MessageRole.Assistant }?.parts?.lastOrNull { it.isTool } else null
    val agentOnScreen = lastTool != null && run {
        if (lastTool.toolName?.startsWith("computer-use__") == true) return@run true
        val cmd = lastTool.input["command"]?.string
        if (lastTool.toolName == "Bash" && cmd != null) cmd.contains("alma cu ") || cmd.contains("alma computer-use ") else false
    }
    val showsScreenPIP = DevFlags.screenPIP || (agentOnScreen && !screenPIPDismissed && !showWorkspace)
    // The agent is in the Mac's sidebar browser right now (the Browser
    // tools, or `alma iab` from the CLI). Chrome Relay (`alma browser`) is
    // the user's own Chrome and never shows here.
    val agentInBrowser = lastTool != null && run {
        val name = lastTool.toolName
        if (name != null && name.startsWith("Browser")) return@run name != "BrowserClose"
        val cmd = lastTool.input["command"]?.string
        if (name == "Bash" && cmd != null) cmd.contains("alma iab ") && !cmd.contains("alma iab pip ") else false
    }
    val showsBrowserPIP = DevFlags.browserPIP || (browserPIPArmed && !browserPIPDismissed && !showWorkspace && !showsScreenPIP)
    LaunchedEffect(Unit) { if (DevFlags.screenFull) showScreenFull = true; if (DevFlags.subagents.isNotEmpty()) showSubagents = true }

    // Every message lives in one flat LazyColumn section keyed by RowKeys
    // (postmortem/364) — never split across a lazy head and an eager tail
    // Column — so sends and turns never migrate rows across containers.
    val rowKeys = derived.rowKeys
    // A finished reply too long for one row goes on in items of its own
    // after it, each laid out only on screen; its row ends where the next
    // begins (Discord: Been). Read once per message object: a stream's
    // tick changes only the last.
    val tailMemo = remember(personalChat) { java.util.IdentityHashMap<ChatMessage, String?>() }
    val longRows = remember(messages, model.isGenerating, personalChat, imChat) {
        val seen = java.util.IdentityHashMap<ChatMessage, String?>()
        val out = arrayOfNulls<List<String>>(messages.size)
        messages.forEachIndexed { i, m ->
            // A messenger bubble is never split across rows: it is one bubble.
            if (imChat) return@forEachIndexed
            if (model.isGenerating && (i == messages.lastIndex || (m.metadata.versionCount ?: 1) > 1)) return@forEachIndexed
            val tail = if (tailMemo.containsKey(m)) tailMemo[m] else longReplyTail(m, personalChat)
            seen[m] = tail
            if (tail != null) out[i] = me.yetone.alma.markdown.LongText.rows(tail)
        }
        tailMemo.clear(); tailMemo.putAll(seen)
        out
    }
    val itemOf = remember(longRows) {
        var n = 0
        IntArray(longRows.size) { i -> n.also { n += 1 + ((longRows[i]?.size ?: 1) - 1) } }
    }
    val itemCount = if (itemOf.isEmpty()) 0 else itemOf.last() + (longRows.last()?.size ?: 1)
    val lastUserIdx = messages.indexOfLast { it.role == MessageRole.User }.let { if (it < 0) -1 else itemOf[it] }
    val hasPatTail = !pats?.tail.isNullOrEmpty()
    val liveStep = if (personalChat) personalTailStep(messages, model.isGenerating) else null
    val hasLiveStep = liveStep != null
    val liveStepCloses = hasLiveStep && messages.lastOrNull()?.let { m -> remember(m) { personalShowsNothing(m) } } == true
    // Compacting says so here, where the reply will come. A send's compaction
    // runs before its turn counts as generating (Discord: ɴᴇᴋᴏ).
    val compacting = model.compaction == ThreadModel.Compaction.Running
    // A messenger thread says whose turn it is in the capsule over the composer.
    val hasThinking = !personalChat && !imChat && (compacting || model.isGenerating && (model.retryStatus != null || messages.lastOrNull().let { it == null || it.role != MessageRole.Assistant || it.isPostedWhole }))
    // A reply that lands after "Thinking…" is written out, even when it
    // comes whole (PacedText.kt).
    val awaitId = model.threadId
    val awaiting = hasThinking || ((imChat || personalChat) && model.isGenerating && messages.lastOrNull().let { it == null || it.role != MessageRole.Assistant || it.isPostedWhole })
    DisposableEffect(awaiting, awaitId) {
        if (awaiting) TextPace.await(awaitId)
        onDispose { if (awaiting) TextPace.stopAwaiting(awaitId) }
    }
    val hasError = model.lastError != null
    val hasStoppedSteers = model.stoppedUnprocessedSteerCount > 0 && !model.isGenerating
    // The last turn needed the user's browser, and Alma's extension isn't in it.
    val guideWant = remember(messages) { BrowserGuide.want(messages) }?.takeIf { it.messageId !in BrowserGuide.Closed.ids }
    val browserGuide = remember(model, guideWant) { guideWant?.let(model::guideFor) }
    val hasFooter = hasPatTail || hasLiveStep || hasThinking || hasError || hasStoppedSteers || browserGuide != null
    val bottomIndex = ChatListMath.bottomIndex(itemCount, hasFooter)

    val gapPx = with(density) { Theme.Spacing.messageGap.toPx() }
    val eightPx = with(density) { 8.dp.toPx() }
    val onePx = with(density) { 1.dp.toPx() }
    val slackPx = with(density) { bottomSlack.toPx() }

    val listState = rememberLazyListState(initialFirstVisibleItemIndex = bottomIndex)
    val arrival = LocalArrival.current
    // Measure the newest exchange directly from visible LazyColumn items only
    // while `holdTail` is active (short-circuits without reading layoutInfo
    // at rest so normal scrolling never invalidates ChatView).
    val exchangeHeight by remember(listState, lastUserIdx, holdTail) {
        derivedStateOf {
            if (!holdTail || lastUserIdx < 0) 0f
            else {
                val visible = listState.layoutInfo.visibleItemsInfo.filter { it.index >= lastUserIdx && it.key != BOTTOM_KEY }
                if (visible.isEmpty()) 0f
                else if (visible.first().index > lastUserIdx) Float.POSITIVE_INFINITY
                else ((visible.last().offset + visible.last().size) - visible.first().offset).toFloat()
            }
        }
    }
    // How much of the reading area the newest exchange leaves empty under itself.
    val holdHeight = ChatListMath.holdHeight(
        holdTail = holdTail,
        lastUserIdx = lastUserIdx,
        viewport = viewport,
        readingArea = readingArea,
        imeVisible = imeVisible,
        exchangeHeight = exchangeHeight,
        chromeAllowance = eightPx + gapPx + onePx + eightPx,
    )
    // A long thread holds its latest page: near the top of the list, the
    // page before it. Rows come in above with keys, so the list stays put.
    LaunchedEffect(listState, model) {
        snapshotFlow { listState.firstVisibleItemIndex <= 3 && model.earlierCount > 0 && model.loaded }
            .collectLatest { near -> while (near) { if (model.loadEarlier() > 0) break; delay(3000) } }
    }

    fun short(id: String) = id.takeLast(8)

    fun logLayout(why: String) {
        Log.view.info(
            "$why ${short(model.threadId)} messages=${model.messages.size} loaded=${model.loaded} generating=${model.isGenerating} " +
                "viewport=${viewport.toInt()} insets=${memo.insetTop.toInt()}/${memo.insetBottom.toInt()} content=${memo.minY.toInt()}…${memo.maxY.toInt()} " +
                "hold=${holdHeight.toInt()} holdTail=$holdTail follow=$follow atBottom=$atBottom",
        )
    }

    // Where a follow lands. While the newest exchange is held at the top and
    // still fits under the hold, the pin is the last user message's own top
    // edge; otherwise the end. A reader who has moved the page since the
    // send has picked a place; from then on a follow keeps the end.
    memo.rowCount = itemCount
    memo.itemOf = itemOf
    memo.hasFooter = hasFooter
    memo.lastUserIdx = lastUserIdx
    memo.holdHeight = holdHeight
    fun pinIndex(): Int = ChatListMath.pinIndex(
        messageCount = memo.rowCount,
        hasFooter = memo.hasFooter,
        lastUserIdx = memo.lastUserIdx,
        holdTail = holdTail,
        pinToBubble = pinToBubble,
        holdHeight = memo.holdHeight,
    )
    // An animated pin under way runs to its end and is then aimed again.
    // Cut off by the hold being sized (a snap) or a reply's row arriving (a
    // fresh start), the list jolted halfway after a send, and the sent words
    // flying with their row jolted with it (Discord: fan).
    fun pin(animated: Boolean = false) {
        if (memo.pinJob?.isActive == true) { memo.pinAgain = true; return }
        memo.pinAgain = false
        memo.pinJob = scope.launch {
            // Just sent: the room under the message is sized a frame or two
            // after the row lays out. Aimed before that, the list ran for its
            // end, the room grew under way, and the message shot past the top
            // and out of sight, stopped there, then came back.
            var frames = 0
            while (animated && ChatListMath.awaitsHold(holdTail && pinToBubble, memo.holdHeight, frames++)) withFrameNanos { }
            while (true) {
                val index = pinIndex()
                if (animated) listState.animateScrollToItem(index) else listState.scrollToItem(index)
                if (!memo.pinAgain || memo.dragging || !follow) break
                memo.pinAgain = false
            }
        }
    }

    // A reply quote's or Turn Rail's jump: bring the target message into view
    // and lock the eye onto it with a quiet monochrome impact frame.
    var flash by remember { mutableStateOf<ThreadModel.JumpRequest?>(null) }
    var impact by remember { mutableStateOf<ThreadModel.JumpRequest?>(null) }
    // Information scent: new non-user messages arrived while scrolled away from bottom.
    var unseenBelow by remember(model.threadId) { mutableStateOf(0) }
    var seenMsgCount by remember(model.threadId) { mutableStateOf(messages.size) }
    OnChangeOf({ follow }) { _, now -> if (now) unseenBelow = 0 }
    LaunchedEffect(messages.size) {
        val n = messages.size
        if (n > seenMsgCount && !follow && model.loaded && messages.lastOrNull()?.role != MessageRole.User) {
            unseenBelow += (n - seenMsgCount)
        }
        seenMsgCount = n
    }
    val jumpTopPx = with(density) { (WindowInsets.statusBars.asPaddingValues().calculateTopPadding() + (if (header != null) headerHeight else 54.dp) + 24.dp).roundToPx() }
    LaunchedEffect(model.jumpRequest) {
        val req = model.jumpRequest ?: return@LaunchedEffect
        val targetIndex = messages.indexOfFirst { it.id == req.messageId }
        if (targetIndex < 0) return@LaunchedEffect
        listState.animateScrollToItem(itemOf.getOrElse(targetIndex) { targetIndex }, -jumpTopPx)
        follow = false
        impact = req
        if (req.flash) flash = req
    }

    // The conversation's rows say none can be visible.
    fun rowsOffScreen(): Boolean = listState.layoutInfo.visibleItemsInfo.none { it.key != BOTTOM_KEY }

    // Non-destructive safety nudge if a flat list ever settles off the bottom
    // with no visible message rows (never tears down and recreates the list).
    fun rescueBlankRows() {
        if (!follow || memo.dragging || memo.scrolling || model.shown.isEmpty() || !rowsOffScreen()) return
        Log.view.error("rows not on screen ${short(model.threadId)} messages=${model.messages.size} content=${memo.minY.toInt()}…${memo.maxY.toInt()} viewport=${viewport.toInt()}; nudging")
        scope.launch {
            listState.scrollToItem(memo.bottomIndex)
            delay(300)
            logLayout("after nudge")
        }
    }

    // A tapped notification, or a reply this phone has not shown yet: the
    // page opens at the start of its answer, with the thinking and tool
    // rows above it. A reply still being written keeps the end.
    fun landOnAnswer() {
        if (model.isGenerating) return
        val lastMsg = model.shown.lastIndex
        val last = model.shown.getOrNull(lastMsg) ?: return
        val lastIdx = memo.itemOf.getOrElse(lastMsg) { lastMsg }
        if (last.role != MessageRole.Assistant || memo.dragging) return
        val startInteraction = memo.interactionGen
        Log.view.info("landing on answer ${short(model.threadId)} message=${short(last.id)}")
        pinToBubble = false
        follow = false
        fun offset(): Int {
            val anchor = answerAnchors.top(last.id)
            val rowTop = memo.lastRowTop
            if (anchor != null && rowTop != null) return max(0, (anchor - rowTop).toInt())
            return 0
        }
        scope.launch {
            listState.scrollToItem(lastIdx, offset())
            // Again once the rows above have re-measured.
            delay(250)
            if (memo.dragging || memo.interactionGen != startInteraction) return@launch
            listState.scrollToItem(lastIdx, offset())
            // A short answer lands with the end in view: nothing is below it
            // to jump to, and what grows there next (the browser guide's
            // card) is kept in sight.
            follow = !listState.canScrollForward
            delay(300)
            logLayout("landed")
        }
    }

    // Upload the marked-up image and send the edit instruction as a
    // message, closing whatever presented the annotator once the upload is in.
    suspend fun sendImageEdit(result: ImageAnnotation.Result, close: () -> Unit) {
        val api = app.api ?: throw ApiError(0, "Not connected to the computer.")
        val uploaded = api.uploadImage(result.data, result.mediaType)
        val text = ImageEditInstruction.build(result.marks, result.note, uploaded.filePath)
        Haptics.notify(Haptics.Notify.Success)
        close()
        model.send(text, listOf(FileAttachment(result.mediaType, uploaded.url, result.filename)))
    }

    // MARK: scroll tracking

    // Where the conversation sits in the reading area, on every scroll and growth.
    LaunchedEffect(listState) {
        snapshotFlow {
            val info = listState.layoutInfo
            val bottom = info.visibleItemsInfo.lastOrNull { it.key == BOTTOM_KEY }
            val first = info.visibleItemsInfo.firstOrNull()
            Triple(bottom?.let { (it.offset + it.size - info.viewportEndOffset).toFloat() }, first?.offset?.toFloat(), listState.isScrollInProgress)
        }.collect { (bottomGap, firstTop, scrolling) ->
            memo.scrolling = scrolling
            val near = bottomGap != null && bottomGap <= slackPx
            // A scroll toward older content while the end is out of reach
            // can only be the reader pulling (a fling the drag did not see).
            // Not while the reading area is being resized (the keyboard).
            val farAboveEnd = bottomGap != null && bottomGap > slackPx * 3f
            val pulledUp = scrolling && listState.lastScrolledBackward && (Instant.now() >= memo.resizedUntil || farAboveEnd)
            val settling = model.isGenerating && memo.near && !farAboveEnd
            if (firstTop != null) memo.minY = firstTop
            memo.maxY = (bottomGap ?: Float.MAX_VALUE).let { if (it == Float.MAX_VALUE) memo.maxY else viewport + it }
            memo.near = near
            val atVeryEnd = bottomGap != null && bottomGap <= with(density) { 4.dp.toPx() }
            if (near != atBottom) atBottom = near
            if (!near && pulledUp && !settling && follow) {
                pinToBubble = false
                memo.userInteracted = true
                memo.interactionGen += 1
                follow = false
            }
            // Resume follow only when at rest at the very end (never mid-fling; Discord: jujuxia).
            if (atVeryEnd && !memo.dragging && !scrolling && !follow) follow = true
        }
    }

    // The list's own pan: taking hold stops following, and coming to rest
    // at the very end resumes it. Tracked in memo so touching down/up never
    // recomposes ChatView.
    LaunchedEffect(listState.interactionSource) {
        val active = mutableListOf<androidx.compose.foundation.interaction.DragInteraction.Start>()
        val endSlopPx = with(density) { 4.dp.toPx() }
        listState.interactionSource.interactions.collect { interaction ->
            when (interaction) {
                is androidx.compose.foundation.interaction.DragInteraction.Start -> active.add(interaction)
                is androidx.compose.foundation.interaction.DragInteraction.Stop -> active.remove(interaction.start)
                is androidx.compose.foundation.interaction.DragInteraction.Cancel -> active.remove(interaction.start)
                else -> return@collect
            }
            val held = active.isNotEmpty()
            if (held == memo.dragging) return@collect
            memo.dragging = held
            if (held) {
                memo.userInteracted = true
                memo.interactionGen += 1
                pinToBubble = false
                if (follow) follow = false
            } else if (!memo.scrolling && memo.maxY - viewport <= endSlopPx && !follow) {
                follow = true
            }
        }
    }

    // The reading area changed (the keyboard, the composer growing, rotation).
    val topBarPx = with(density) { (WindowInsets.statusBars.asPaddingValues().calculateTopPadding() + (if (header != null) headerHeight else 54.dp)).toPx() }
    // Read from a flow, not here: the composer rides the keyboard a frame
    // at a time, and reading its height here composed the whole page, every
    // row's state and the composer again on each of those frames (X: @Orz_C).
    // While it moves, the end is kept in sight as the list is laid out
    // ([pinsOnInset]); the reading area is taken once it has come to rest.
    val topBarNow by rememberUpdatedState(topBarPx)
    val imeNow by rememberUpdatedState(imeVisible)
    val pinNow by rememberUpdatedState({ pin() })
    val logNow by rememberUpdatedState({ why: String -> logLayout(why) })
    LaunchedEffect(Unit) {
        snapshotFlow { max(0f, listHeight - topBarNow - composerHeight) }.collectLatest { measured ->
            if (measured <= 0f || measured == viewport) return@collectLatest
            // Covers the keyboard's animation and the rows re-measuring after it.
            if (viewport > 0) {
                memo.resizedUntil = Instant.now().plusMillis(1000)
                delay(80)
            }
            memo.insetTop = topBarNow
            memo.insetBottom = composerHeight
            viewport = measured
            // Never while the keyboard is up.
            if (!imeNow && measured > readingArea) readingArea = measured
            logNow("viewport")
            // A reader at the end stays at the end when the keyboard comes or goes.
            if (follow && !memo.dragging) {
                pinNow()
                scope.launch {
                    delay(350)
                    if (follow && !memo.dragging) pinNow()
                }
            }
        }
    }

    // Never under a finger: a pin mid-drag fights the reader. Neither of
    // these recomposes ChatView as a reply streams.
    val stepPin = remember(model) { StepPin() }
    PinOnTick({ model.streamTick }, listState, { follow && !memo.dragging }, ::pinIndex, stepPin)
    // The words are still being written out after the last of them arrived.
    // A pin gliding there is left to land and is aimed again, not cut off.
    PinOnStep(listState, {
        val gliding = memo.pinJob?.isActive == true
        if (gliding) memo.pinAgain = true
        follow && !memo.dragging && !gliding
    }, ::pinIndex) { stepPin.tick = model.streamTick }
    // Her dots, the step she is on and the bubble after them differ in
    // height: the end is held in the frame that changes them.
    if (personalChat) {
        val foot = liveStep?.let { if (it.kind == PartKind.Reasoning) "dots" else "step" }
        val seen = remember(model) { arrayOf(foot) }
        SideEffect {
            if (seen[0] != foot) {
                seen[0] = foot
                if (follow && !memo.dragging && memo.pinJob?.isActive != true && !listState.isScrollInProgress) listState.requestScrollToItem(pinIndex())
            }
        }
    }

    // Re-runs the landing once the page has a loaded conversation.
    val landingKey = "${app.landOnAnswerThreadId == model.threadId}-${model.loaded}-${messages.isEmpty()}"
    LaunchedEffect(landingKey) {
        if (!model.loaded || model.messages.isEmpty()) return@LaunchedEffect
        val fromNotification = app.landOnAnswerThreadId == model.threadId
        // An unread reply decides once per visit; a notification tap always does.
        if (!fromNotification && landingChecked) return@LaunchedEffect
        landingChecked = true
        if (!fromNotification && !ReadMarks.hasUnreadReply(model)) return@LaunchedEffect
        // After the rows have laid out from the bottom.
        delay(350)
        if (app.landOnAnswerThreadId == model.threadId) app.landOnAnswerThreadId = null
        if (!fromNotification && (memo.userInteracted || memo.dragging || !follow)) return@LaunchedEffect
        landOnAnswer()
    }

    OnChange(messages.size) { old, new ->
        // The first load opens at the end, as iOS does. The list state was
        // made while the thread was still empty (its start index was 1),
        // so without this it rests near the top. An unread answer's landing
        // runs after this and wins.
        if (old == 0 && new > 0 && follow && !memo.dragging) {
            scope.launch {
                listState.scrollToItem(max(0, listState.layoutInfo.totalItemsCount - 1))
                delay(200)
                if (follow && !memo.dragging) listState.scrollToItem(max(0, listState.layoutInfo.totalItemsCount - 1))
            }
        }
        // A new row mid-turn must not yank a reader who has scrolled up.
        scope.launch {
            delay(120)
            logLayout("messages $old→$new")
            delay(400)
            rescueBlankRows()
        }
        if (follow) pin(animated = true)
    }

    OnChange(model.sendTick) { _, _ ->
        ripple.fire()
        // The personal conversation reads like a messenger: the newest
        // message stays on the composer, no hold (iOS 98bdc9f4: the hold
        // sized above the keyboard left a keyboard-high blank once it went down).
        holdTail = !personalChat
        holdSpent = false
        pinToBubble = holdTail
        memo.userInteracted = false
        follow = true
        pin(animated = true)
    }

    // Lets the hold go once its reply has finished and the reader is at the
    // end: the list closes up under the last line, which comes to rest on
    // the composer.
    fun releaseHold() {
        if (!holdSpent || !holdTail || !follow || memo.dragging || model.isGenerating) return
        holdSpent = false
        pinToBubble = false
        holdTail = false
        scope.launch {
            withFrameNanos { }
            listState.animateScrollToItem(memo.bottomIndex)
        }
    }

    // The browser guide comes in under a finished reply, and grows by a step
    // as it is used: a reader at the end keeps all of it in sight.
    val guideHeight = remember(browserGuide?.messageId) { IntArray(1) }
    fun followGuide(height: Int) {
        val old = guideHeight[0]
        guideHeight[0] = height
        if (height <= old || !follow || memo.dragging) return
        if (old == 0 || memo.pinJob?.isActive == true) pin(animated = true)
        else listState.requestScrollToItem(pinIndex())
    }

    // A reader who scrolled away during the reply and comes back to the end
    // finds it closed up, not a screen of blank under the last line.
    OnChangeOf({ follow }) { _, now -> if (now && holdSpent) releaseHold() }

    OnChange(holdHeight) { _, _ ->
        // The hold is sized after the new message lays out; keep the pin
        // so the message lands at the top.
        if (holdTail && follow) pin()
    }

    OnChange(model.turnEndTick) { _, _ ->
        // The finished reply is laid out differently from the streamed one.
        // If the reader was at the bottom, keep them there.
        holdSpent = holdTail
        if (!follow) return@OnChange
        scope.launch {
            for (d in listOf(0L, 250L)) {
                delay(d)
                pin(animated = true)
            }
            releaseHold()
        }
    }

    OnChange(agentInBrowser) { _, now -> if (now && !browserPIPArmed) browserPIPArmed = true }

    // MARK: workspace

    LaunchedEffect(workspaceId) {
        ws.bind(workspaceId)
        // Its root too, so a reply's absolute link to a file inside opens in the panel.
        launch { ws.loadWorkspace() }
        ws.loadChanges()
    }
    // ALMA_DEV_OPEN_FILE=<path>: the file preview, as iOS's dev hook opens it.
    LaunchedEffect(Unit) {
        val file = DevFlags.env("ALMA_DEV_OPEN_FILE")
        if (!file.isNullOrEmpty()) { delay(2000); ws.openRequest = WorkspaceRoute.File(file) }
    }
    LaunchedEffect(ws.openRequest) {
        if (ws.openRequest != null && !showWorkspace) showWorkspace = true
    }
    LaunchedEffect(ws.sheetRequested) {
        if (!ws.sheetRequested) return@LaunchedEffect
        ws.sheetRequested = false
        showWorkspace = true
    }
    OnChange(model.isGenerating) { _, generating ->
        // The turn just ended: pick up whatever it wrote.
        if (!generating) scope.launch { ws.loadChanges() }
        // A closed thumbnail stays closed for the turn, not for good.
        if (generating) {
            screenPIPDismissed = false
            browserPIPDismissed = false
            // The last turn's page is old news; it comes back if this turn opens one.
            browserPIPArmed = false
        }
    }

    // VoiceOut.kt: with Read Alma's replies aloud on, the reply to a
    // message sent here is read out once her turn is over, in any chat.
    run {
        val spokenLastId = messages.lastOrNull()?.id
        LaunchedEffect(model, model.isGenerating, spokenLastId) {
            if (model.isGenerating || !VoiceOut.isAwaitingReply(model.threadId)) return@LaunchedEffect
            // Let the last streamed words land first.
            delay(400)
            if (model.isGenerating) return@LaunchedEffect
            VoiceOut.turnEnded(model.threadId, model.shown, app.api?.let { MacVoice(it.backend) })
        }
        DisposableEffect(model) {
            onDispose { VoiceOut.leave(model.threadId) }
        }
        // A reading that made no sound says why, rather than a speaker that
        // just goes back to idle (Discord: tangcuyu).
        VoiceOut.failure?.let { why ->
            me.yetone.alma.design.IosAlert(
                "Couldn't Read Aloud", why,
                listOf(me.yetone.alma.design.AlertButton("OK", me.yetone.alma.design.AlertButton.Role.Cancel)),
                onDismiss = { VoiceOut.failure = null },
            )
        }
    }

    // MARK: lifecycle

    DisposableEffect(model) {
        Log.chat.info("chat view appear ${model.threadId} messages=${model.messages.size} loaded=${model.loaded}")
        // Held, not just attached: another page on the same thread going
        // away must not release the model this one shows.
        app.holdThreadModel(model)
        app.visibleThread = model
        onDispose {
            Log.chat.info("chat view disappear ${model.threadId} messages=${model.messages.size}")
            ReadMarks.markSeen(model)
            if (app.visibleThread === model) app.visibleThread = null
            app.dropThreadModel(model)
        }
    }
    LaunchedEffect(model) {
        lightbox.gallery = {
            model.shown.flatMap { m -> messagePictures(m.parts.filter { it.kind == PartKind.File }) }
                .flatMap { if (ImageCache.isMissing(it.url, app.api)) it.parts else listOf(it.url) }
                .filter { it.isNotEmpty() }
        }
        delay(400)
        logLayout("settled")
        memo.quietSince = Instant.now().plusMillis(1000)
        delay(400)
        rescueBlankRows()
    }
    OnChange(app.connectionGeneration) { _, _ ->
        // A new link while this page is up: own the registry slot again so
        // events reach it, and fetch what the old link never delivered.
        app.attach(model)
        if (model.needsLoad) model.ensureLoaded()
    }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    DisposableEffect(lifecycle, model) {
        // Leaving the app on this page counts as having seen its reply.
        val observer = LifecycleEventObserver { _, e -> if (e == Lifecycle.Event.ON_STOP) ReadMarks.markSeen(model) }
        lifecycle.addObserver(observer)
        onDispose { lifecycle.removeObserver(observer) }
    }

    // A picture takes its real size when it arrives, and the end is held in
    // that very frame (postmortem/742).
    val holdEnd = rememberUpdatedState {
        val gliding = memo.pinJob?.isActive == true
        if (gliding) memo.pinAgain = true
        if (follow && !memo.dragging && !gliding && !listState.isScrollInProgress) listState.requestScrollToItem(pinIndex())
    }

    // MARK: layout

    val systemUris = LocalUriHandler.current
    val hasTurnRailRef = remember { booleanArrayOf(false) }
    CompositionLocalProvider(
        LocalApp provides app,
        LocalThread provides model,
        me.yetone.alma.design.LocalSendFlight provides model.flight,
        LocalLightbox provides lightbox,
        me.yetone.alma.support.LocalKeepsEnd provides remember { { holdEnd.value() } },
        me.yetone.alma.design.LocalChatCanvas provides true,
        LocalAnswerAnchors provides answerAnchors,
        LocalUriHandler provides remember(ws, systemUris) { WorkspaceUriHandler(ws, systemUris) },
        LocalListScrolling provides remember(listState) { { listState.isScrollInProgress } },
        LocalHasTurnRail provides remember(hasTurnRailRef) { { hasTurnRailRef[0] } },
        LocalOpenSubagentPart provides remember { { id: String -> openSubagentPartId = id } },
        LocalSideChatDoor provides sideDoor.takeIf { offersSide },
    ) {
        Box(
            Modifier.fillMaxSize().background(Theme.Personal.page)
                .onSizeChanged { paneWidth = with(density) { it.width.toDp().value } },
        ) {
            val activeRoom = botRoom
            val barBottom = WindowInsets.statusBars.asPaddingValues().calculateTopPadding() + (if (header != null) headerHeight else 54.dp)
            // Room under the bar for the lead banners, when there are any.
            val leadRoom by animateDpAsState(leadBannersRoom(lead?.links), if (LocalReduceMotion.current) androidx.compose.animation.core.snap() else androidx.compose.animation.core.tween(220, easing = Motion.enter), label = "lead-banners")
            val topPad = barBottom + leadRoom + if (activeRoom != null) with(density) { roomBannerHeight.toDp() } else 0.dp
            // Over the home-indicator strip (or a 3-button bar, under 50dp)
            // the composer's field rests on the safe area itself rather than
            // 8dp above it; on the keyboard it keeps its 8dp.
            val devKeyboard = me.yetone.alma.support.DevFlags.env("ALMA_DEV_KEYBOARD_INSET")?.toFloatOrNull()
            val navBottom = with(density) { WindowInsets.navigationBars.getBottom(density).toDp() }
            // How far it sinks onto the safe area follows the keyboard's own
            // inset, frame by frame: switched on isImeVisible, the composer
            // and the list both dropped 8dp in one step after the keyboard
            // had finished going down (Discord: fan). Read in layout only.
            val imeInsets = WindowInsets.ime
            val canRest = devKeyboard == null && navBottom < 50.dp
            val restPx: () -> Float = remember(density, canRest, navBottom) {
                {
                    if (!canRest) 0f
                    else with(density) { ((navBottom + 8.dp).toPx() - imeInsets.getBottom(density)).coerceIn(0f, 8.dp.toPx()) }
                }
            }
            // Read where it's laid out (see the reading area above).
            val bottomPad = remember(density, restPx) {
                { with(density) { (composerHeight - restPx()).coerceAtLeast(0f).toDp() } }
            }
            val statusReserve by animateDpAsState(if (model.isGenerating && !personalChat) 44.dp else 0.dp, Motion.snappy(), label = "turn-status-room")
            LazyColumn(
                Modifier.fillMaxSize().then(if (holdsWidget) Modifier else Modifier.glassSource()).sendRipple(ripple)
                    // A finger sliding over it leaves a wake through the rows.
                    .touchRipple()
                    .onSizeChanged { listHeight = it.height.toFloat() }
                    // The room for the turn's capsules grows in over a few
                    // frames: not followed, "Thinking…" sat half under
                    // "Working" until the first word came.
                    .pinsOnInset(listState, { composerHeight + with(density) { statusReserve.toPx() }.let { if (memo.holdHeight > it) 0f else it } }) {
                        if (memo.pinJob?.isActive == true) memo.pinAgain = true
                        if (follow && !memo.dragging) pinIndex() else null
                    }
                    .interactiveKeyboardDismiss()
                    // A mouse wheel or trackpad scroll upward lets go of auto-follow
                    // immediately without waiting to leave the bottom slack zone.
                    .pointerInput(listState) {
                        awaitPointerEventScope {
                            while (true) {
                                val event = awaitPointerEvent(PointerEventPass.Initial)
                                if (event.type == PointerEventType.Scroll && event.changes.any { it.scrollDelta.y < 0f }) {
                                    memo.userInteracted = true
                                    memo.interactionGen += 1
                                    pinToBubble = false
                                    if (follow) follow = false
                                }
                            }
                        }
                    }
                    // A tap anywhere in the conversation puts the keyboard away.
                    // Keyed on nothing: keyed on the keyboard, the detector was
                    // torn down and rebuilt as it came up, under a finger already down.
                    .pointerInput(Unit) { detectTapGestures { if (imeNow) focusManager.clearFocus() } }
                    .arrivesFromEnd(),
                state = listState,
                contentPadding = remember(topPad, bottomPad) { me.yetone.alma.agents.InsetPadding(0.dp, topPad + 8.dp) { bottomPad() + 8.dp } },
                verticalArrangement = Arrangement.spacedBy(ChatListMath.rowGap(imChat)),
            ) {
                // The page's first frame is its bars; the rows come with the slide.
                if (!arrival.begun) return@LazyColumn
                val lastIdx = messages.lastIndex
                val messageItem: @Composable androidx.compose.foundation.lazy.LazyItemScope.(Int) -> Unit = { i ->
                    val isLast = i == lastIdx
                    val m = if (isLast) model.asWritten(messages[i]) else messages[i]
                    Box(
                        Modifier
                            .then(if (isLast) Modifier.onGloballyPositioned { memo.lastRowTop = it.positionInRoot().y } else Modifier)
                            .replyFlash(flash?.takeIf { it.messageId == m.id }?.token)
                            .impactFrame(impact?.takeIf { it.messageId == m.id }?.token),
                    ) {
                        val imRow = imRows.getOrNull(i)
                        if (imChat) {
                            // A message with nothing to say in a room (tool
                            // calls only) draws no row at all.
                            val written = m.role == MessageRole.Assistant && !m.isPostedWhole
                            val live = isLast && model.isGenerating && written
                            // Watched as in MessageBody, from before it has
                            // words: a bot often works first and then hands
                            // its whole answer over with the turn's end.
                            remember(m.id) { if (isLast && written && TextPace.awaited(model.threadId)) TextPace.watch(m.id) }
                            LaunchedEffect(m.id, live) { if (live) TextPace.watch(m.id) }
                            if (imRow != null) BotIMRowView(imRow, group = botRoom != null, live = live)
                        } else {
                            val rowGenerating = (isLast || (m.metadata.versionCount ?: 1) > 1) && model.isGenerating
                            androidx.compose.runtime.CompositionLocalProvider(me.yetone.alma.markdown.LocalLongReplyRows provides if (longRows.getOrNull(i) != null) tailMemo[messages[i]] else null) {
                                MessageRow(m, isLast, rowGenerating, stamped = m.id in stamps, pats = pats?.above?.get(m.id).orEmpty(), turnFold = folds[m.id].orEmpty(), recoveryRepeat = m.id in recoveryRepeats, compaction = compactions.byReply[m.id], compactionInlined = m.id in compactions.inlined, steerState = steerStates[m.id])
                            }
                        }
                    }
                }
                // Runs of messages as one interval; a long reply's other
                // rows as items of their own after it (Discord: Been).
                var from = 0
                for (i in messages.indices) {
                    val more = longRows.getOrNull(i) ?: continue
                    val start = from
                    items(i + 1 - start, key = { rowKeys[start + it] }, contentType = { messages[start + it].role }) { messageItem(start + it) }
                    val m = messages[i]
                    items(more.size - 1, key = { "${rowKeys[i]}~row${it + 1}" }, contentType = { "longReplyRow" }) { j ->
                        LongReplyRow(more[j + 1], m, last = j + 1 == more.lastIndex, personal = personalChat)
                    }
                    from = i + 1
                }
                if (from < messages.size) {
                    val start = from
                    items(messages.size - start, key = { rowKeys[start + it] }, contentType = { messages[start + it].role }) { messageItem(start + it) }
                }
                if (hasFooter) {
                    item(FOOTER_KEY) {
                        Column(
                            Modifier.fillMaxWidth()
                                .then(if (liveStepCloses) Modifier.closesUp(Theme.Spacing.messageGap) else Modifier)
                                .padding(top = ChatListMath.footerGap(imChat)),
                            verticalArrangement = Arrangement.spacedBy(Theme.Spacing.messageGap),
                        ) {
                            // A pat with no message after it yet.
                            pats?.tail?.forEach { _ -> me.yetone.alma.personal.PersonalPatLine() }
                            // Alma's conversation: the step her turn is on, under
                            // whatever came last.
                            if (hasLiveStep) PersonalLiveStepRow(messages, model.isGenerating, Modifier.padding(horizontal = Theme.Spacing.gutter))
                            // The personal chat murmurs by her badge instead.
                            if (hasThinking) {
                                ThinkingIndicator(retry = model.retryStatus, compacting = compacting, modifier = Modifier.padding(horizontal = Theme.Spacing.gutter))
                            }
                            model.lastError?.let { err ->
                                // A message that never left: change it or drop it, not only resend.
                                val unsent = model.unsentId != null
                                ErrorRow(
                                    err,
                                    edit = if (unsent) ({ model.editUnsent() }) else null,
                                    delete = if (unsent) ({ model.discardUnsent() }) else null,
                                ) { app.scope.launch { model.retryLast() } }
                            }
                            if (hasStoppedSteers) {
                                StoppedSteersRow(
                                    count = model.stoppedUnprocessedSteerCount,
                                    send = { app.scope.launch { model.regenerateFromEnd() } },
                                    dismiss = { model.dismissStoppedSteerNotice() },
                                )
                            }
                            browserGuide?.let {
                                BrowserGuideCard(
                                    it, model, { showScreenFull = true },
                                    Modifier.onSizeChanged { size -> followGuide(size.height) }.padding(horizontal = Theme.Spacing.gutter),
                                )
                            }
                        }
                    }
                }
                item(BOTTOM_KEY) {
                    val holdDp = with(density) { holdHeight.toDp() }
                    val tailSpace = (if (holdDp > statusReserve) holdDp else statusReserve).coerceAtLeast(1.dp)
                    Spacer(Modifier.fillMaxWidth().height(tailSpace))
                }
            }
            // A page of earlier messages on its way.
            if (model.loadingEarlier) {
                Box(Modifier.fillMaxWidth().padding(top = topPad + 8.dp), contentAlignment = Alignment.TopCenter) {
                    androidx.compose.material3.CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp, color = Theme.Personal.muted)
                }
            }

            // Empty states sit in the middle of the reading area, not at the
            // top of an empty list.
            if (messages.isEmpty()) {
                Box(
                    Modifier.fillMaxSize().padding(top = topPad).bottomInset(bottomPad),
                    contentAlignment = Alignment.Center,
                ) {
                    if (!model.loaded) {
                        val err = model.loadError
                        if (err != null) {
                            ContentUnavailable("Couldn't load", "exclamationmark.triangle", err) {
                                // Measured on iOS: (26,26,26) on (230,237,238), RootView's
                                // foreground over the accent fill.
                                BorderedButton("Try Again", label = Theme.Text.primary, fill = 0.177f) {
                                    app.resume()
                                    model.load()
                                }
                            }
                        } else {
                            LoadingHint(app.status)
                        }
                    } else {
                        EmptyThreadHint()
                    }
                }
            }

            // How the turn is going, on the arrow's line: working for how
            // long, and the subagents still out (they open the list).
            // A bot's own capsule over the composer is the one entry for a
            // running bot turn: the "Working 0:10" capsule beside it would
            // say the same thing a second time.
            if (!personalChat) TurnStatusCapsules(
                model,
                openSubagents = { showSubagents = true },
                Modifier.align(Alignment.BottomStart).bottomInset(bottomPad).padding(start = 16.dp, bottom = 8.dp),
                showsWorking = app.bots.speakingBot(model.threadId) == null && botRoom == null,
            )

            BranchingCapsule(model, Modifier.align(Alignment.BottomCenter).bottomInset(bottomPad).padding(bottom = 8.dp))

            // The messages the reader sent, a tick each at the right edge;
            // not in Alma's own conversation.
            // A long thread is held a page at a time: the rail marks every
            // message sent on its path (ThreadModel.fetchTurns), not only those.
            val allTurns = if (model.earlierCount > 0) model.allTurns else null
            // Keyed on the sent messages alone: a streamed flush only changes
            // the reply, so the marks (and the rail) stay as they were.
            val sentMessages = if (personalChat) emptyList() else messages.filter { it.role == MessageRole.User && it.id.isNotEmpty() }
            val railMarks = remember(sentMessages, personalChat, allTurns) {
                if (personalChat) emptyList()
                else TurnRailMark.merged(sentMessages.map { TurnRailMark.of(it.id, it.plainText) }, allTurns)
            }
            hasTurnRailRef[0] = railMarks.size > 1
            val lastSent = if (personalChat || model.earlierCount <= 0) "" else messages.lastOrNull { it.role == MessageRole.User }?.id ?: "-"
            LaunchedEffect(lastSent) { if (lastSent.isNotEmpty()) model.fetchTurns() }
            // The mark being read changes as the page scrolls: read in its own scope.
            Scoped {
                // A message's row by its id, built once per list: the rail
                // looks one up for each mark on every scroll frame, and a
                // search through the messages for each made that grow with
                // the square of a long chat (agents: railRow).
                val rowsById = remember(messages) { HashMap<String, Int>(messages.size * 2).apply { messages.forEachIndexed { i, m -> putIfAbsent(m.id, i) } } }
                val railCurrent = rememberTurnRailCurrent(listState, railMarks, rowOf = { id -> rowsById[id] })
                TurnRail(railMarks, railCurrent, Modifier.padding(top = topPad).bottomInset(bottomPad)) { id ->
                    if (model.isListed(id)) model.jump(id, flash = false)
                    // Not held yet: earlier pages are read until it is.
                    else scope.launch { model.reveal(id, pages = 40, flash = false) }
                }
            }

            // The jump-to-bottom pill, while the reader is away from the end.
            val reduceMotion = LocalReduceMotion.current || plainEffects
            // Read in its own scope too: following flips as the reader scrolls away and back.
            Scoped {
                // The composer's mic once there are words, left of the pill:
                // away from Send, which a thumb kept missing onto the mic at
                // the field's end (Discord: Been).
                val micEnd by animateDpAsState(if (follow) 16.dp else 16.dp + 36.dp + 8.dp, Motion.snappy(), label = "micEnd")
                AnimatedVisibility(
                    model.composerMicShown,
                    Modifier.align(Alignment.BottomEnd).bottomInset(bottomPad).padding(end = micEnd, bottom = 8.dp),
                    enter = scaleIn(Motion.snappy(), 0.9f) + fadeIn(Motion.snappy()),
                    exit = scaleOut(Motion.snappy(), 0.9f) + fadeOut(Motion.snappy()),
                ) {
                    Box(
                        Modifier.size(36.dp).floatingChrome(CircleShape)
                            .pressable { model.composerMicTap?.invoke() }
                            .semantics { contentDescription = L10n.tr("Dictate") },
                        contentAlignment = Alignment.Center,
                    ) { Sym("mic", IosFont.footnote.semibold, Theme.Text.primary) }
                }
                AnimatedVisibility(
                    !follow,
                    Modifier.align(Alignment.BottomEnd).bottomInset(bottomPad).padding(end = 16.dp, bottom = 8.dp),
                    enter = scaleIn(Motion.snappy(), 0.6f) + fadeIn(Motion.snappy()),
                    exit = scaleOut(Motion.snappy(), 0.6f) + fadeOut(Motion.snappy()),
                ) {
                    val showCount = !model.isGenerating && unseenBelow > 0
                    val widened = showCount || model.isGenerating
                    val desc = when {
                        model.isGenerating -> "Follow live reply"
                        showCount -> "Jump to $unseenBelow new"
                        else -> "Scroll to bottom"
                    }
                    Row(
                        Modifier
                            .defaultMinSize(minWidth = 36.dp, minHeight = 36.dp)
                            .floatingChrome(CircleShape)
                            .pressable {
                                Haptics.selection()
                                pinToBubble = false
                                unseenBelow = 0
                                memo.userInteracted = false
                                follow = true
                                scope.launch {
                                    listState.animateScrollToItem(memo.bottomIndex)
                                }
                                // Again once the rows passed on the way have measured.
                                scope.launch {
                                    delay(400)
                                    if (follow && !memo.dragging) listState.scrollToItem(memo.bottomIndex)
                                }
                            }
                            .padding(horizontal = if (widened) 12.dp else 0.dp)
                            .semantics { contentDescription = desc },
                        horizontalArrangement = Arrangement.spacedBy(5.dp, Alignment.CenterHorizontally),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        if (model.isGenerating) {
                            BreathingDot(Theme.Text.primary.copy(alpha = 0.65f), 6.dp, breathing = !reduceMotion)
                        }
                        Sym("arrow.down", IosFont.footnote.semibold, Theme.Text.primary)
                        if (showCount) {
                            T("$unseenBelow", IosFont.caption.semibold.monospaced, Theme.Text.primary, maxLines = 1)
                        }
                    }
                }
            }

            // The live pictures, over the reading area.
            Box(Modifier.fillMaxSize().padding(top = topPad).bottomInset(bottomPad)) {
                AnimatedVisibility(
                    showsScreenPIP,
                    enter = scaleIn(Motion.snappy(), 0.8f) + fadeIn(Motion.snappy()),
                    exit = scaleOut(Motion.snappy(), 0.8f) + fadeOut(Motion.snappy()),
                ) {
                    ScreenPIP(ws.screen, onOpen = { showScreenFull = true }, onClose = { screenPIPDismissed = true })
                }
                AnimatedVisibility(
                    !showsScreenPIP && showsBrowserPIP,
                    enter = scaleIn(Motion.snappy(), 0.8f) + fadeIn(Motion.snappy()),
                    exit = scaleOut(Motion.snappy(), 0.8f) + fadeOut(Motion.snappy()),
                ) {
                    BrowserPIP(
                        ws.browser, model.threadId,
                        onOpen = {
                            workspaceTab = WorkspaceSheet.Tab.Browser
                            showWorkspace = true
                        },
                        onClose = { browserPIPDismissed = true },
                    )
                }
            }

            LeadBanners(lead?.links, openLead, Modifier.padding(top = barBottom + 4.dp))

            // No fade under the composer: rows run on under its glass, as in
            // Messages, instead of a washed-out band that took the last lines
            // of the conversation.
            // The composer, floating over the end of the conversation.
            Box(
                Modifier.align(Alignment.BottomCenter).fillMaxWidth()
                    .sendRippleSource(ripple)
                    .onSizeChanged {
                        composerHeight = it.height.toFloat()
                        if (!imeVisible) ComposerHeightMemo.last = composerHeight
                    }
                    // ALMA_DEV_KEYBOARD_INSET (dp), as on iOS: this much more
                    // bottom inset over the 34pt home indicator, a keyboard of
                    // that plus 34 for headless shots against iOS's stand-in.
                    .then(
                        devKeyboard?.let { Modifier.windowInsetsPadding(WindowInsets(bottom = (it + 34f).dp)) } ?: Modifier.imePadding(),
                    ).iosBottomSafeArea()
                    .offset { androidx.compose.ui.unit.IntOffset(0, kotlin.math.round(restPx()).toInt()) },
            ) {
                Column {
                    // The Legion operation this chat commands or serves in: the squad bar.
                    if (legion != null) me.yetone.alma.legion.LegionBar(app, legion, leadBackend, onOpen = openLead, modifier = Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, bottom = 8.dp))
                    // The threads this chat leads: a strip that opens the lead's panel.
                    if (lead != null) LeadBar(lead, leadBackend, modeSwitch = true, onOpen = openLead, modifier = Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, bottom = 8.dp))
                    // A send the chat makes by itself later (Discord: xiaoyumuxi).
                    val scheduled = if (personalChat) null else model.thread?.scheduledSend
                    androidx.compose.animation.AnimatedVisibility(
                        scheduled != null,
                        enter = androidx.compose.animation.fadeIn(androidx.compose.animation.core.tween(200, easing = androidx.compose.animation.core.CubicBezierEasing(0.23f, 1f, 0.32f, 1f))),
                        exit = androidx.compose.animation.fadeOut(androidx.compose.animation.core.tween(150, easing = androidx.compose.animation.core.CubicBezierEasing(0.23f, 1f, 0.32f, 1f))),
                    ) {
                        var last by remember { mutableStateOf(scheduled) }
                        if (scheduled != null) last = scheduled
                        last?.let { s ->
                            ScheduledSendStrip(
                                s,
                                edit = { scheduleShown = true },
                                sendNow = { scope.launch { app.setScheduledSend(model.threadId, s.text) } },
                                cancel = { scope.launch { app.setScheduledSend(model.threadId, null) } },
                                modifier = Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, bottom = 8.dp),
                            )
                        }
                    }
                    // One speaking capsule for every bot thread, room or DM:
                    // who is thinking and for how long — in a room every
                    // member thinking now, since they think at once. The
                    // room's member chips keep only the pulse.
                    val speakers = when {
                        !model.isGenerating -> emptyList()
                        botRoom != null -> app.bots.thinkingBots(model.threadId)
                        else -> listOfNotNull(app.bots.speakingBot(model.threadId))
                    }
                    if (speakers.isNotEmpty()) {
                        Box(
                            Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter, vertical = 4.dp),
                            contentAlignment = Alignment.CenterStart,
                        ) {
                            me.yetone.alma.personal.BotSpeakingCapsule(speakers, turnStartedAt(messages))
                        }
                    }
                    // What this chat waits on, to Allow or Deny (Discord: fan).
                    ComposerApprovals(model.threadId, personalChat, Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, bottom = 8.dp))
                    // And what it asks.
                    ComposerQuestions(model.threadId, personalChat, topPad, Modifier.weight(1f, fill = false))
                    ComposerView(model, more = composerMore)
                }
            }

            // A send's words, on their way from the field to their bubble:
            // over the composer too, which they leave from.
            me.yetone.alma.design.SendFlightLayer(
                model.flight,
                // A bot chat's bubbles are its own (BotIMChat).
                if (imChat) imFlight else me.yetone.alma.design.SendFlightBubble(15.dp, 10.dp, 20.dp, Theme.Personal.glassLight),
            ) { words, lineHeight ->
                if (imChat) IMFlyingWords(words, lineHeight)
                else MentionBody(listOf(MessageText.Segment.Text(words)), IosFont.message, Theme.Personal.ink)
            }

            if (header != null) {
                // Rows slide under the header and fade out beneath it, except
                // in the personal conversation, whose controls float over the
                // rows like a messenger's: no band, no fade.
                if (!personalChat) Box(
                    Modifier.fillMaxWidth()
                        .height(WindowInsets.statusBars.asPaddingValues().calculateTopPadding() + headerHeight + 16.dp)
                        .background(
                            androidx.compose.ui.graphics.Brush.verticalGradient(
                                0f to Theme.Personal.page,
                                0.55f to Theme.Personal.page,
                                1f to Theme.Personal.page.copy(alpha = 0f),
                            ),
                        ),
                )
                Box(Modifier.fillMaxWidth().statusBarsPadding()) { header() }
            } else NavBar(
                principal = true,
                title = {
                    // The title alone, running when it doesn't fit (Discord:
                    // Alex); the model is under the field. Hold for the chat.
                    Box {
                        // Amp's capsule: the name, and under it where the chat
                        // lives, what answers, and whether it is pinned.
                        val maxW = if (paneWidth > 0) max(140f, paneWidth - 176f).dp else 240.dp
                        TitleCapsule(
                            titleBot?.name ?: ChatThread.displayTitle(model.title), maxW,
                            Modifier.pointerInput(Unit) {
                                detectTapGestures(onLongPress = {
                                    Haptics.impact(Haptics.Impact.Medium)
                                    titleMenu = true
                                })
                            },
                            marquee = true,
                            face = titleBot?.let { bot ->
                                {
                                    // At rest whatever the bot is doing: the capsule over
                                    // the composer says that, and dots pulsing here would
                                    // redraw the glass for a whole turn.
                                    me.yetone.alma.personal.BotAvatarCircle(
                                        avatar = bot.avatar, colorHex = bot.color, size = me.yetone.alma.design.TITLE_FACE, seed = bot.slug,
                                        mood = if (bot.enabled) me.yetone.alma.personal.BotMood.IDLE else me.yetone.alma.personal.BotMood.SLEEP,
                                    )
                                }
                            },
                        ) {
                            val thread = model.thread
                            val project = thread?.let { me.yetone.alma.threads.ThreadGrouping.project(it, app.workspaces) }
                            if (project != null) TitleToken(project.name, "folder.fill")
                            val modelId = thread?.model ?: app.selectedModel
                            val info = app.models.firstOrNull { it.id == modelId }
                            // A model that thinks shows its level beside its name, as
                            // the picker does (Discord: watsonldac).
                            val effort = if (info?.reasoning == true) thread?.reasoningEffort ?: app.reasoningEffort ?: "medium" else null
                            TitleToken(listOfNotNull(info?.name ?: L10n.tr("Model"), effort?.let(::effortLabel)).joinToString(" · "), firm = true) { ModelMark(modelId) }
                            if (thread != null && (thread.sidebarPinSlot != null || thread.isFavoritePinned)) {
                                Sym("pin.fill", 9.dp, Theme.Text.secondary, contentDescription = "Pinned")
                            }
                        }
                        IosMenu(
                            titleMenu, { titleMenu = false },
                            chatMenu(showsModel = true),
                            // iOS hangs it under the lifted title, from the title's leading edge.
                            alignment = Alignment.TopStart,
                            offset = androidx.compose.ui.unit.DpOffset((-32).dp, 66.dp),
                        )
                    }
                },
                leading = {
                    if (nav?.canPop != false) {
                        NavCircleButton("chevron.left", "Back") { nav?.pop() }
                        ChatUnreadBackBadge(app, model.threadId, nav)
                    }
                    SidebarBackButton()
                },
                trailing = {
                    NavButtonGroup {
                        // Only once the chat has delegated: most never do.
                        if (model.hasSubagents) {
                            NavGroupIcon("person.2", contentDescription = "Subagents") {
                                Haptics.selection()
                                showSubagents = true
                            }
                        }
                        // Always: the panel's Browser and Screen tabs need no project.
                        // A quiet dot once this chat has written files.
                        NavGroupIcon("folder", contentDescription = "Workspace", badge = if (ws.hasChanges) Theme.accent else null) {
                            Haptics.selection()
                            showWorkspace = true
                        }
                    }
                },
                scrollEdge = Theme.Personal.page,
            )
            if (activeRoom != null) {
                Box(
                    Modifier
                        .fillMaxWidth()
                        .padding(top = barBottom + 4.dp)
                        .onSizeChanged { roomBannerHeight = it.height.toFloat() },
                ) {
                    me.yetone.alma.personal.BotRoomBannerView(app, activeRoom)
                }
            }
            ChristmasSnow(model)
        }

        if (showModelPicker) {
            ModelPickerView(model.thread?.id, model.thread?.model, model.thread?.reasoningEffort, model.thread?.speed) { showModelPicker = false }
        }
        RenameThreadSheet(app, rename) { rename = it }
        if (handOff && leadRef != null && leadBackend != null) {
            HandOffSheet(leadBackend, leadRef, onDismiss = { handOff = false }) { target ->
                handOff = false
                lead?.refresh()
                openLead(target.open)
            }
        }
        if (scheduleShown) {
            ScheduledSendSheet(
                model.thread?.scheduledSend,
                onDismiss = { scheduleShown = false },
                schedule = { text, at -> app.setScheduledSend(model.threadId, text, at) },
                cancel = { scope.launch { app.setScheduledSend(model.threadId, null) } },
            )
        }
        ThreadExportFailed(export)
        sideDoor.ask?.let { SideChatSheet(it) { sideDoor.ask = null } }
        if (showSubagents) {
            SubagentListSheet(
                model.threadId,
                initialPath = subagentListPath,
                onPathChange = { subagentListPath = it },
            ) {
                showSubagents = false
                subagentListPath = null
            }
        }
        openSubagentPartId?.let { partId ->
            model.subagentCalls.firstOrNull { it.id == partId }?.let { part ->
                SubagentSheet(part, part.threadIdHint ?: model.threadId) { openSubagentPartId = null }
            }
        }
        if (showWorkspace) {
            val close = {
                showWorkspace = false
                workspaceTab = devTab
            }
            IosSheet(onDismiss = close, grabber = false, page = true) {
                WorkspaceSheet(
                    ws, workspaceTab, { workspaceTab = it },
                    // Same edit from an image opened in the workspace sheet:
                    // the sheet closes so the message is seen going out.
                    onImageEdit = { r -> sendImageEdit(r) { showWorkspace = false } },
                    onDismiss = close,
                )
            }
        }
        FullScreenCover(showScreenFull, onDismiss = { showScreenFull = false }, darkTop = true, darkBottom = false) {
            ScreenFullView(ws.screen) { showScreenFull = false }
        }
        val item = lightbox.item
        FullScreenCover(item != null, onDismiss = { lightbox.item = null }, darkTop = true, inPage = true) {
            if (item != null) {
                // Annotate & Edit from the lightbox: the marked-up image goes
                // into the Mac's gallery cache and a message asks the AI to
                // edit it there, the same message the desktop sends.
                ImageLightboxView(item, dismiss = { lightbox.item = null }, onEdit = { r -> sendImageEdit(r) { lightbox.item = null } })
            }
        }
    }
}

/**
 * The spinner says why it is spinning once the link is the reason: a page
 * that waits on a tunnel still being dialled must not look hung.
 */
@Composable
internal fun LoadingHint(status: ConnectionStatus) {
    Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Spinner()
        when (status) {
            is ConnectionStatus.Connecting -> T("Connecting to your computer…", IosFont.footnote, Sys.secondaryLabel)
            is ConnectionStatus.Offline -> T(status.reason, IosFont.footnote, Sys.secondaryLabel)
            else -> {}
        }
    }
}

@Composable
private fun EmptyThreadHint() {
    Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Sym("bubble.left.and.bubble.right", IosFont.title2, Theme.Text.tertiary)
        T("Ask your computer anything.", IosFont.subheadline, Sys.secondaryLabel)
    }
}

/**
 * While a reply has no parts yet (or while an upstream retry is in progress):
 * the desktop's thinking orb beside either a shimmering "Thinking…" or the
 * live amber retry countdown status. [compacting]: the context is being
 * compacted, which is what the wait is for.
 */
@Composable
fun ThinkingIndicator(modifier: Modifier = Modifier, retry: RetryStatus? = null, compacting: Boolean = false) {
    if (retry != null && !compacting) {
        var nowMs by remember(retry) { mutableLongStateOf(System.currentTimeMillis()) }
        LaunchedEffect(retry) {
            while (nowMs < retry.retryAtMs) {
                val rem = retry.retryAtMs - nowMs
                val step = (rem % 1000L).let { if (it <= 0L) 1000L else it }.coerceAtLeast(100L)
                delay(step)
                nowMs = System.currentTimeMillis()
            }
        }
        val label = retry.formattedLabel(nowMs = nowMs)
        Row(
            modifier.padding(vertical = 4.dp).clearAndSetSemantics { contentDescription = label },
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            ThinkingOrb(16.dp)
            T(label, IosFont.subheadline.medium, Theme.Personal.ochre, maxLines = 1)
        }
    } else {
        val label = if (compacting) "Compacting the conversation…" else "Thinking…"
        val spoken = if (compacting) L10n.tr(label) else "Thinking"
        Row(
            modifier.padding(vertical = 4.dp).clearAndSetSemantics { contentDescription = spoken },
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            ThinkingOrb(16.dp)
            T(label, IosFont.subheadline.medium, Sys.secondaryLabel, Modifier.shimmer(true), maxLines = 1)
        }
    }
}

@Composable
fun StoppedSteersRow(count: Int, send: () -> Unit, dismiss: () -> Unit) {
    Row(
        Modifier.padding(horizontal = Theme.Spacing.gutter).fillMaxWidth()
            .clip(RoundedCornerShape(12.dp)).background(Theme.Surface.code).padding(12.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Sym("exclamationmark.circle", tint = Theme.Personal.ochre)
        val label = if (count == 1) {
            "1 steering message had not reached the model"
        } else {
            "$count steering messages had not reached the model"
        }
        T(label, IosFont.subheadline, Sys.secondaryLabel, Modifier.weight(1f))
        T(
            "Send to model",
            IosFont.subheadline.semibold,
            Theme.accent,
            Modifier.pressable {
                Haptics.impact()
                send()
            },
        )
        Sym(
            "xmark",
            size = 13.dp,
            tint = Theme.Text.secondary,
            contentDescription = "Dismiss",
            modifier = Modifier.pressable {
                Haptics.selection()
                dismiss()
            },
        )
    }
}

@Composable
fun ErrorRow(text: String, edit: (() -> Unit)? = null, delete: (() -> Unit)? = null, retry: () -> Unit) {
    var confirmingDelete by remember { mutableStateOf(false) }
    var detailsOpen by remember(text) { mutableStateOf(false) }
    var copied by remember(text) { mutableStateOf(false) }
    val split = remember(text) { ErrorDisclosure.split(text) }
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()
    Column(
        Modifier.padding(horizontal = Theme.Spacing.gutter).fillMaxWidth()
            .clip(RoundedCornerShape(12.dp)).background(Theme.Surface.code).padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.Top,
        ) {
            Sym("exclamationmark.circle", tint = Theme.Text.destructive)
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                T(split.headline, IosFont.subheadline, Sys.secondaryLabel)
                split.detail?.let { detail ->
                    Row(horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
                        T(
                            if (detailsOpen) "Hide details" else "Details",
                            IosFont.caption.medium,
                            Theme.Text.secondary,
                            Modifier.pressable {
                                Haptics.selection()
                                detailsOpen = !detailsOpen
                            },
                        )
                        if (detailsOpen) {
                            T(
                                if (copied) "Copied" else "Copy",
                                IosFont.caption.medium,
                                Theme.Text.secondary,
                                Modifier.pressable {
                                    clipboard.setText(AnnotatedString(detail))
                                    Haptics.selection()
                                    copied = true
                                    scope.launch {
                                        delay(1500)
                                        copied = false
                                    }
                                },
                            )
                        }
                    }
                }
            }
            // An unsent message: back into the composer, or dropped.
            Row(horizontalArrangement = Arrangement.spacedBy(18.dp), verticalAlignment = Alignment.CenterVertically) {
                if (edit != null) {
                    Sym("pencil", tint = Theme.accent, contentDescription = "Edit",
                        modifier = Modifier.pressable { Haptics.selection(); edit() })
                }
                if (delete != null) {
                    Sym("trash", tint = Theme.Text.destructive, contentDescription = "Delete",
                        modifier = Modifier.pressable { confirmingDelete = true })
                }
                T("Retry", IosFont.subheadline.semibold, Theme.accent, Modifier.pressable { retry() })
            }
        }
        if (detailsOpen && split.detail != null) {
            val detailShape = RoundedCornerShape(8.dp)
            T(
                split.detail,
                IosFont.caption.copy(fontFamily = FontFamily.Monospace),
                Theme.Text.secondary,
                Modifier.fillMaxWidth()
                    .clip(detailShape)
                    .background(Theme.Text.primary.copy(alpha = 0.04f))
                    .border(0.5.dp, Theme.Text.primary.copy(alpha = 0.1f), detailShape)
                    .padding(8.dp),
            )
        }
    }
    if (confirmingDelete && delete != null) {
        me.yetone.alma.design.IosConfirmationDialog(
            title = "Delete this message?",
            buttons = listOf(
                me.yetone.alma.design.AlertButton("Delete", me.yetone.alma.design.AlertButton.Role.Destructive) {
                    Haptics.impact(Haptics.Impact.Medium)
                    delete()
                },
                me.yetone.alma.design.AlertButton("Cancel", me.yetone.alma.design.AlertButton.Role.Cancel),
            ),
            onDismiss = { confirmingDelete = false },
        )
    }
}

/**
 * Which finished reply each conversation last showed on this phone, so a
 * conversation opened from the list can tell a reply the reader has not
 * seen (it finished after they left, or on the Mac) and open at its start.
 * Kept per phone.
 */
object ReadMarks {
    private const val SEEN_KEY = "chat.seenReplies"
    private const val SINCE_KEY = "chat.seenRepliesSince"
    private const val CAP = 800

    private fun seen(): MutableMap<String, String> =
        Defaults.json(SEEN_KEY)?.obj?.mapNotNull { (k, v) -> v.string?.let { k to it } }?.toMap(LinkedHashMap()) ?: LinkedHashMap()

    /**
     * Called as the reader leaves a page. A reply still being written is
     * not seen yet: its end arrives after they have gone.
     */
    fun markSeen(model: ThreadModel) {
        if (!model.loaded || model.isGenerating) return
        val last = model.messages.lastOrNull() ?: return
        if (last.role != MessageRole.Assistant || last.isOptimistic) return
        val seen = seen()
        if (seen[model.threadId] == last.id) return
        seen[model.threadId] = last.id
        // Bounded: a forgotten mark only means that conversation falls back
        // to the `since` rule.
        if (seen.size > CAP) {
            val drop = seen.keys.filter { it != model.threadId }.shuffled().take(seen.size - CAP * 3 / 4)
            drop.forEach { seen.remove(it) }
        }
        Defaults.setJson(SEEN_KEY, JsonValue.Obj(seen.mapValues { JsonValue.Str(it.value) }))
    }

    /**
     * The last message is a finished reply this phone has not shown. In a
     * conversation never opened here, only a reply written after this phone
     * started keeping marks counts.
     */
    fun hasUnreadReply(model: ThreadModel): Boolean {
        if (model.isGenerating) return false
        val last = model.messages.lastOrNull() ?: return false
        if (last.role != MessageRole.Assistant) return false
        val mark = seen()[model.threadId]
        if (mark != null) return mark != last.id
        return last.createdAt > since
    }

    private val since: Instant
        get() {
            Defaults.double(SINCE_KEY)?.let { return Instant.ofEpochMilli(it.toLong()) }
            val now = Instant.now()
            Defaults.set(SINCE_KEY, now.toEpochMilli().toDouble())
            return now
        }
}


/** The row a reply quote jumped to: an accent wash that holds a moment, then fades. */
@Composable
internal fun Modifier.replyFlash(token: Int?): Modifier {
    val a = remember { androidx.compose.animation.core.Animatable(0f) }
    LaunchedEffect(token) {
        if (token == null) { a.snapTo(0f); return@LaunchedEffect }
        a.snapTo(1f)
        kotlinx.coroutines.delay(1100)
        // A colour fading: `ease`, and under 300ms.
        a.animateTo(0f, androidx.compose.animation.core.tween(280, easing = androidx.compose.animation.core.Ease))
    }
    val color = Theme.accent
    return this.drawBehind {
        if (a.value > 0f) drawRoundRect(
            color.copy(alpha = 0.14f * a.value),
            cornerRadius = androidx.compose.ui.geometry.CornerRadius(16.dp.toPx()),
        )
    }
}

/**
 * A link in a reply to one of the workspace's files (the page the agent
 * just generated) opens it in the panel, rendered; anything else goes to
 * the system as before. A relative link handed to the system went nowhere.
 */
internal class WorkspaceUriHandler(
    private val ws: me.yetone.alma.artifacts.WorkspaceModel,
    private val system: androidx.compose.ui.platform.UriHandler,
) : androidx.compose.ui.platform.UriHandler {
    override fun openUri(uri: String) {
        if (ws.workspaceId != null && runCatching { ws.openLink(uri) }.getOrDefault(false)) {
            Haptics.selection()
        } else {
            runCatching { system.openUri(uri) }
        }
    }
}

/**
 * Keeps [state] on [index] in the very frame a reveal writes its next words
 * in. Asked for once that frame was drawn, the list first laid the longer
 * text out from the old offset: the newest line went under the composer for
 * a frame and then snapped back (Discord: tangcuyu), and every step had the
 * whole page drawn twice (postmortem 436). requestScrollToItem is applied by
 * the next measure, and here that is still to come. [pinned] hears of it.
 */
@Composable
internal fun PinOnStep(state: LazyListState, enabled: () -> Boolean, index: () -> Int, pinned: () -> Unit = {}) {
    val enabledNow by rememberUpdatedState(enabled)
    val indexNow by rememberUpdatedState(index)
    val pinnedNow by rememberUpdatedState(pinned)
    DisposableEffect(state) {
        val stop = TextPace.follow {
            if (enabledNow()) {
                state.requestScrollToItem(indexNow())
                pinnedNow()
            }
        }
        onDispose { stop() }
    }
}

/** Takes back the [gap] the list left above it for a row with nothing in it. */
private fun Modifier.closesUp(gap: Dp): Modifier = layout { measurable, constraints ->
    val p = measurable.measure(constraints)
    val up = gap.roundToPx()
    layout(p.width, (p.height - up).coerceAtLeast(0)) { p.place(0, -up) }
}

/** The last tick [PinOnStep] already followed. */
internal class StepPin { var tick = -1 }

/** Keeps [state] on [index] as [tick] moves: what arrives between frames. */
@Composable
internal fun PinOnTick(tick: () -> Int, state: LazyListState, enabled: () -> Boolean, index: () -> Int, step: StepPin? = null) {
    val enabledNow by rememberUpdatedState(enabled)
    val indexNow by rememberUpdatedState(index)
    LaunchedEffect(state) {
        var first = true
        snapshotFlow { tick() }.collect {
            if (first) {
                first = false
                return@collect
            }
            // Moved by a step, and that step's pin did hold the end: another
            // would only have the page drawn once more. Not at the end after
            // all when the step brought a row the list did not have yet.
            if (step?.tick == it && !state.canScrollForward) return@collect
            if (enabledNow()) state.requestScrollToItem(indexNow())
        }
    }
}

/**
 * Isolated unread-count badge for the chat NavBar so ChatView never subscribes
 * to `app.threads` updates while streaming or scrolling.
 */
@Composable
private fun ChatUnreadBackBadge(app: AppModel, threadId: String, nav: NavPath?) {
    // Other chats' replies that ended since they were read (New Replies),
    // as iOS shows them (Discord: Been). With only one, it opens that chat
    // at its answer.
    // Worked out once per change, not on every composition of the chat:
    // asked chat by chat it searched the whole list for each one, millions
    // of state reads with a few thousand chats in the tap frame that opens
    // a chat (postmortem/379).
    val threads = app.threads
    val show = app.showLeadChildrenInUnread
    val kids = app.leadChildIds
    val approvals = app.pendingApprovals
    val questions = app.pendingQuestions
    val unseen = app.newReplies.unseen
    val others = remember(threadId, threads, show, kids, approvals, questions, unseen) {
        // The values read above, not app's getters: asked once per chat
        // they read settings and state thousands of times as a chat opened
        // (postmortem/385).
        val suppressed = if (show) emptySet()
        else threads.mapNotNullTo(HashSet()) { if (it.id in kids || it.leadParentId != null) it.id else null }
        val needsIds = app.needsYouThreads.map { it.id }
        val unreadIds = NewReplies.section(threads, unseen, searching = false, excludeIds = suppressed + needsIds).map { it.id }
        (needsIds + unreadIds).distinct().filter { it != threadId }
    }
    if (others.isNotEmpty()) BackRepliesCount(others.size) {
        if (others.size == 1) app.open(others.first()) else { app.revealReplies = true; nav?.pop() }
    }
}

/**
 * Beside the back button: a dot and how many other chats finished a reply
 * since they were last read, so work done elsewhere shows from inside a
 * chat. Tapping it goes back to the list, where they wait on top; with only
 * one, it opens that chat instead.
 */
@Composable
private fun BackRepliesCount(count: Int, onClick: () -> Unit) {
    Row(
        Modifier.height(44.dp).floatingChrome(CircleShape)
            .pressable { Haptics.selection(); onClick() }
            .padding(horizontal = 14.dp)
            .semantics { contentDescription = "$count new replies" },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Box(Modifier.size(7.dp).clip(CircleShape).background(Theme.accent))
        T(if (count > 99) "99+" else "$count", IosFont.subheadline.semibold, Theme.accent)
    }
}

/**
 * A reader at the end stays there in the same layout pass that the bottom
 * inset (the composer riding the keyboard) changes, at the row [target]
 * names (null: not following). An effect closed the gap a frame later and
 * composed the page on every frame of the keyboard to do it (X: @Orz_C).
 * requestScrollToItem is applied by the list's measure, right after this.
 */
internal fun Modifier.pinsOnInset(
    list: androidx.compose.foundation.lazy.LazyListState,
    inset: () -> Float,
    target: () -> Int?,
): Modifier = composed {
    val seen = remember { floatArrayOf(Float.NaN) }
    layout { measurable, constraints ->
        val b = inset()
        if (b != seen[0]) {
            val first = seen[0].isNaN()
            seen[0] = b
            if (!first) androidx.compose.runtime.snapshots.Snapshot.withoutReadObservation {
                val i = target()
                if (i != null && list.layoutInfo.totalItemsCount > 0 && !list.isScrollInProgress) list.requestScrollToItem(i)
            }
        }
        val p = measurable.measure(constraints)
        layout(p.width, p.height) { p.place(0, 0) }
    }
}
