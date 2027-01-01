// The side chat's page: a sheet over the chat, or over a coding agent's
// session, it is about (SideChat.kt). Asked for from a passage's Ask in Side
// Chat, the chat's own menus and "/side"; the way out is Done, or Bring Back,
// which puts what was said into the main composer.
// Port of Chat/SideChatPage.swift.

package me.yetone.alma.chat

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyItemScope
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch
import me.yetone.alma.agents.AgentQuote
import me.yetone.alma.agents.HerdrPane
import me.yetone.alma.agents.InsetPadding
import me.yetone.alma.agents.LocalHerdrComputer
import me.yetone.alma.agents.agentName
import me.yetone.alma.agents.bottomInset
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.app.appLinks
import me.yetone.alma.artifacts.WorkspaceSheet
import me.yetone.alma.artifacts.artifactWorkspace
import me.yetone.alma.design.*
import me.yetone.alma.markdown.LocalLongReplyRows
import me.yetone.alma.markdown.LocalOpenOnComputer
import me.yetone.alma.markdown.LongText
import me.yetone.alma.personal.LocalPersonalChat
import me.yetone.alma.personal.isPostedWhole
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.ImageCache
import me.yetone.alma.support.L10n
import java.time.Instant
import java.util.IdentityHashMap
import java.util.UUID
import kotlin.math.max
import kotlin.math.round

/** Where side chats beside something are kept: the app they run in, and what
 *  they are about as its computer knows it. */
class SideChatHome(
    val app: AppModel,
    /** The thread's id, or the agent session's key (SideAgent.parent). */
    val parent: String,
    val agent: SideAgent? = null,
)

/** A side chat on its page. */
class SideChatShown(val home: SideChatHome, val model: ThreadModel)

/** A side chat asked for: beside what, and what it opens with. */
class SideChatAsk internal constructor(
    homes: List<SideChatHome>,
    /** The chat it is beside; null for an agent's. */
    val beside: ThreadModel? = null,
    /** Where an agent's side chats are, when that is still to be asked. */
    private var find: (suspend () -> List<SideChatHome>)? = null,
    private var quote: ReplyTo? = null,
    question: String? = null,
    /** Puts what was said where it goes: its words, and the last message's id. */
    val bring: (text: String, lastId: String?) -> Unit = { _, _ -> },
) {
    /** New ones are made in the first. One about an agent on another
     *  computer runs in that computer's Alma; those from before it could
     *  stay on the computer on screen, the second. */
    var homes = homes; private set

    /** Asked as the page opens, once. */
    private var question: String? = question?.ifEmpty { null }

    /** The one that opens: the last one open here, or a blank one. Null
     *  until the agent's computer has said whether it runs side chats. */
    var first: SideChatShown? = if (find == null) opening() else null
        private set

    /** The one that opens, once it is known where. */
    suspend fun settle(): SideChatShown? {
        find?.let {
            val found = it()
            if (find != null) {
                find = null
                if (found.isNotEmpty()) homes = found
                first = opening()
            }
        }
        return first
    }

    private fun opening(): SideChatShown {
        val asks = question != null
        val home = (if (asks) null else homes.firstOrNull { it.app.lastSideChats.containsKey(it.parent) }) ?: homes.first()
        return SideChatShown(home, home.app.sideChat(home.parent, home.agent, beside, blank = asks, asks = asks))
    }

    /** A blank one, where new ones go. */
    fun blank(): SideChatShown {
        val home = homes.first()
        return SideChatShown(home, home.app.sideChat(home.parent, home.agent, beside, blank = true))
    }

    /** The one to open here next time. */
    fun remember(shown: SideChatShown) {
        val side = shown.model.side ?: return
        forget()
        shown.home.app.lastSideChats[shown.home.parent] = shown.model.threadId to side
    }

    fun forget() {
        for (home in homes) home.app.lastSideChats.remove(home.parent)
    }

    /** What it opens with goes in once, however often the page appears. */
    fun begin(shown: SideChatShown) {
        val model = shown.model
        if (model !== first?.model) return
        val reply = quote
        quote = null
        val words = question
        if (words != null) {
            question = null
            val app = shown.home.app
            app.scope.launch {
                app.asideReady()
                model.send(words, emptyList(), replyTo = reply)
            }
        } else if (reply != null) {
            model.beginQuote(reply)
        }
    }

    companion object {
        fun beside(app: AppModel, main: ThreadModel, quote: ReplyTo? = null, question: String? = null) =
            SideChatAsk(listOf(SideChatHome(app, main.threadId)), beside = main, quote = quote, question = question)
    }
}

/**
 * Where a chat's page keeps the side chat asked for. Rows and the composer
 * have it from the composition (null: no side chats here), and as one object
 * for the page's life it never draws them again.
 */
@Stable
class SideChatDoor(private val scope: CoroutineScope) {
    var ask by mutableStateOf<SideChatAsk?>(null)

    /** Makes the ask, from the page as it is now. */
    var make: (quote: ReplyTo?, question: String?) -> SideChatAsk? = { _, _ -> null }

    fun open(quote: ReplyTo? = null, question: String? = null) {
        if (ask != null) return
        val made = make(quote, question) ?: return
        Haptics.selection()
        ask = made
    }

    /** From a sheet on its way out, which hands the keyboard back to the
     *  page as it starts to go: after that, so this one has it. */
    fun openNext(quote: ReplyTo) {
        scope.launch { delay(80); open(quote) }
    }

    /** Ask in Side Chat over a passage of [message]. */
    fun asks(message: ChatMessage): (String) -> Unit = { text ->
        if (text.isNotBlank()) ReplyTo.replyingTo(message, text)?.let(::openNext)
    }

    /** The same over a coding agent's message, [id] in [paneID]'s chat. */
    fun asks(id: String, paneID: String, role: MessageRole): (String) -> Unit = { text ->
        if (text.isNotBlank()) openNext(ReplyTo(id, paneID, role, ReplyTo.excerpt(text)))
    }
}

val LocalSideChatDoor = staticCompositionLocalOf<SideChatDoor?> { null }

/** The page's door, kept for its life: [make] as SideChatDoor's. */
@Composable
fun rememberSideChatDoor(make: (quote: ReplyTo?, question: String?) -> SideChatAsk?): SideChatDoor {
    val scope = rememberCoroutineScope()
    val door = remember { SideChatDoor(scope) }
    SideEffect { door.make = make }
    return door
}

/** The passages an agent's composer held, as the one quote a message has:
 *  the first one's place, everyone's words. */
fun ReplyTo.Companion.of(quotes: List<AgentQuote>, paneID: String): ReplyTo? {
    val first = quotes.firstOrNull() ?: return null
    return ReplyTo(first.cite.messageId, paneID, MessageRole.Assistant, excerpt(quotes.joinToString("\n\n") { it.text }))
}

internal const val SIDE_DRAFT_PREFIX = "draft-side-"

/** The side chat to show beside [parent]: the one last open here, else a
 *  blank one. [blank]: never one with something said in it. [asks]: its
 *  question is on its way, so it doesn't start from the kept draft. */
internal fun AppModel.sideChat(parent: String, agent: SideAgent?, beside: ThreadModel?, blank: Boolean, asks: Boolean = false): ThreadModel {
    if (!blank) lastSideChats[parent]?.let { (id, side) ->
        openThreadModel(id)?.let { return it }
        if (!id.startsWith(SIDE_DRAFT_PREFIX)) return sideChat(id, side)
    }
    val side = SideChat(SideRecord(parent), agent)
    return lazyDraftModel(SIDE_DRAFT_PREFIX + UUID.randomUUID().toString().uppercase(), L10n.tr("Side Chat")) { it.beginSide(side, beside, asks) }
}

/** One there already: told what it is before its messages are here, so its
 *  copies never show. */
internal fun AppModel.sideChat(id: String, side: SideChat): ThreadModel = threadModel(id).also { it.expectSide(side) }

/** The session open in [pane] of [computer] (null: the one in use) as a side
 *  chat knows it; null for one that has none to read. */
internal fun AppModel.sideAgent(pane: HerdrPane, computer: String?, title: String): SideAgent? {
    if (!pane.takesSideChat) return null
    val machine = agents(computer)?.snapshot?.workspace(pane.workspaceID)?.machine.orEmpty()
    return SideAgent(
        host = computer ?: SideAgent.LOCAL_HOST, pane = pane.id, session = pane.sessionID.orEmpty(), agent = pane.agentName,
        cwd = pane.cwd.orEmpty(), title = title, away = computer != null || machine.isNotEmpty(),
    )
}

/** A side chat about that session, wherever they are kept; null when it has
 *  none to read. An agent on another paired computer has them in that
 *  computer's Alma. One whose Alma is older has them here, and so has a
 *  machine Herdr alone is connected to, which has no Alma. */
internal fun AppModel.sideAsk(
    pane: HerdrPane, computer: String?, title: String, quote: ReplyTo? = null, question: String? = null, bring: (String, String?) -> Unit,
): SideChatAsk? {
    val agent = sideAgent(pane, computer, title) ?: return null
    val here = SideChatHome(this, agent.parent, agent)
    val machine = agents(computer)?.snapshot?.workspace(pane.workspaceID)?.machine
    if (computer == null || !machine.isNullOrEmpty()) return SideChatAsk(listOf(here), quote = quote, question = question, bring = bring)
    val homes = homes@{
        val there = (if (runsSideChats(computer) == true) aside(computer) else null) ?: return@homes listOf(here)
        val own = there.sideAgent(pane, null, title) ?: return@homes listOf(here)
        listOf(SideChatHome(there, own.parent, own), here)
    }
    if (runsSideChats(computer) != null) return SideChatAsk(homes(), quote = quote, question = question, bring = bring)
    return SideChatAsk(
        listOf(here),
        find = {
            settleRunsSideChats(computer)
            homes()
        },
        quote = quote, question = question, bring = bring,
    )
}

/** It has a session a side chat can be about. */
val HerdrPane.takesSideChat: Boolean get() = hasChat && !sessionID.isNullOrEmpty() && !cwd.isNullOrEmpty()

/** One of the side chats there are, and where it is. */
class SideChatListed(val home: SideChatHome, val row: SideChatRow)

/** The sheet: one side chat at a time, the others in its menu. */
@Composable
fun SideChatSheet(ask: SideChatAsk, onDismiss: () -> Unit) {
    var shown by remember(ask) { mutableStateOf(ask.first) }
    // The side chats there are beside this, the latest first.
    var others by remember(ask) { mutableStateOf<List<SideChatListed>>(emptyList()) }
    val behind = remember(ask) { PageBehind() }
    LaunchedEffect(ask) { if (shown == null) shown = ask.settle() }
    LaunchedEffect(ask, shown?.model?.threadId, ask.homes.map { it.app.connectionGeneration }) {
        if (shown == null) return@LaunchedEffect
        val found = mutableListOf<SideChatListed>()
        for (home in ask.homes) {
            val rows = try {
                home.app.api?.sideChats(home.parent)
            } catch (e: CancellationException) {
                throw e
            } catch (_: Throwable) {
                // The page works without the list; the next connection asks again.
                null
            }
            // One that can't say keeps what it said.
            found += rows?.map { SideChatListed(home, it) } ?: others.filter { it.home.app === home.app }
        }
        others = found.sortedByDescending { it.row.updatedAt }
    }
    val turn = { to: SideChatListed? ->
        Haptics.selection()
        shown = if (to != null) SideChatShown(to.home, to.home.app.sideChat(to.row.id, to.row.side)) else ask.blank()
    }
    // An agent's side chat is on the computer its app is of, whichever one
    // the agent is on.
    val computer = LocalHerdrComputer.current.takeIf { ask.beside != null }
    val openOnComputer = LocalOpenOnComputer.current.takeIf { shown?.home?.agent?.away != true }
    IosSheet(onDismiss = onDismiss, background = Theme.Personal.page, grabber = false, page = true) {
        CompositionLocalProvider(
            LocalPersonalChat provides false,
            LocalSideChatDoor provides null,
            LocalHerdrComputer provides computer,
            LocalOpenOnComputer provides openOnComputer,
            LocalArrival provides remember { Arrival { 1f } },
        ) {
            Box(Modifier.fillMaxWidth().fillMaxHeight(0.94f)) {
                val at = shown
                if (at == null) SideChatAsking(onDismiss) else key(at.model) {
                    val app = at.home.app
                    val context = LocalContext.current
                    val links = remember(app) { if (app.isAside) appLinks(context, app) else null }
                    CompositionLocalProvider(LocalApp provides app, LocalUriHandler provides (links ?: LocalUriHandler.current)) {
                        SideChatPage(
                            ask, at, others.filter { it.row.id != at.model.threadId }, behind, turn,
                            deleted = { id ->
                                others = others.filter { it.row.id != id }
                                ask.forget()
                                turn(null)
                            },
                            done = onDismiss,
                        )
                    }
                }
            }
        }
    }
}

/** The agent's computer has not said yet whether it runs side chats. */
@Composable
private fun SideChatAsking(done: () -> Unit) {
    Column(Modifier.fillMaxSize().background(Theme.Personal.page).testTag("sideChatAsking")) {
        NavBar(title = { NavTitle(L10n.tr("Side Chat")) }, inSheet = true, trailing = { NavTextButton("Done", onClick = done) })
        Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) { Spinner() }
    }
}

/** The chat under the sheet, on screen again once it closes. */
private class PageBehind {
    var model: ThreadModel? = null
    var known = false
}

/** One side chat: what was said in it, and the composer. */
@Composable
private fun SideChatPage(
    ask: SideChatAsk,
    shown: SideChatShown,
    others: List<SideChatListed>,
    behind: PageBehind,
    turn: (SideChatListed?) -> Unit,
    deleted: (String) -> Unit,
    done: () -> Unit,
) {
    val app = shown.home.app
    val model = shown.model
    var menu by remember { mutableStateOf(false) }
    var deleting by remember { mutableStateOf(false) }
    val sideChat = L10n.tr("Side Chat")
    Column(Modifier.fillMaxSize().background(Theme.Personal.page).testTag("sideChatPage")) {
        NavBar(
            title = { NavTitle(if (model.isSideDraft || model.title.isEmpty()) sideChat else model.title) },
            inSheet = true,
            leading = {
                if (!model.isSideDraft || others.isNotEmpty()) Box(Modifier.testTag("sideChatMenu")) {
                    NavCircleButton("ellipsis", L10n.tr("Side Chats")) { menu = true }
                    IosMenu(
                        menu, { menu = false },
                        buildList {
                            if (!model.isSideDraft) add(MenuItem("New Side Chat", "square.and.pencil") { turn(null) })
                            if (others.isNotEmpty()) {
                                if (isNotEmpty()) add(MenuItem.Divider)
                                add(MenuItem.Header("Earlier Side Chats"))
                                for (row in others.take(12)) add(MenuItem(row.row.title.ifEmpty { sideChat }) { turn(row) })
                            }
                            if (!model.isSideDraft) {
                                add(MenuItem.Divider)
                                add(MenuItem("Delete Side Chat", "trash", destructive = true, enabled = app.status.isOnline) { deleting = true })
                            }
                        },
                        offset = androidx.compose.ui.unit.DpOffset(0.dp, 48.dp),
                    )
                }
            },
            trailing = { NavTextButton("Done", onClick = done) },
        )
        Box(Modifier.weight(1f).fillMaxWidth()) {
            SideChatReading(ask, shown, others, behind, turn, done)
        }
    }
    if (deleting) {
        IosAlert(
            "Delete this side chat?", null,
            listOf(
                AlertButton("Delete", AlertButton.Role.Destructive) {
                    val id = model.threadId
                    app.scope.launch { app.deleteThread(id) }
                    deleted(id)
                },
                AlertButton("Cancel", AlertButton.Role.Cancel),
            ),
            onDismiss = { deleting = false },
        )
    }
}

/** What was said, with the composer floating over its end. The list keeps to
 *  its end as ChatView's does, whose helpers these are; what only a chat's
 *  own page has (leads, live pictures, the turn rail) is not here. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SideChatReading(
    ask: SideChatAsk,
    shown: SideChatShown,
    others: List<SideChatListed>,
    behind: PageBehind,
    turn: (SideChatListed?) -> Unit,
    done: () -> Unit,
) {
    val app = shown.home.app
    // The chat on screen is the root app's to know, whichever computer it is on.
    val front = app.root ?: app
    val model = shown.model
    val scope = rememberCoroutineScope()
    val density = LocalDensity.current
    val focusManager = LocalFocusManager.current
    var follow by remember { mutableStateOf(true) }
    val memo = remember { ScrollMemo() }
    val answerAnchors = remember { AnswerAnchors() }
    // Its own: the chat's would come up behind this sheet.
    val lightbox = remember { Lightbox() }
    val ripple = remember { SendRipple() }
    var showSubagents by remember { mutableStateOf(false) }
    var openSubagentPartId by remember { mutableStateOf<String?>(null) }
    var holdTail by remember { mutableStateOf(false) }
    var holdSpent by remember { mutableStateOf(false) }
    var pinToBubble by remember { mutableStateOf(false) }
    var viewport by remember { mutableFloatStateOf(0f) }
    var readingArea by remember { mutableFloatStateOf(0f) }
    var listHeight by remember { mutableFloatStateOf(0f) }
    var composerHeight by remember { mutableFloatStateOf(ComposerHeightMemo.last.takeIf { it > 0f } ?: with(density) { 120.dp.toPx() }) }
    val imeVisible = WindowInsets.isImeVisible

    // Only what was said here: a branch's first messages are the main chat's.
    val all = model.shape.messages
    val messages = remember(all, model.side, model.earlierCount) { model.sideOwn(all) }
    val chatDerived = remember { ChatDerived() }
    val derived = remember(messages, model.isGenerating) { chatDerived.update(messages, model.isGenerating, false) }
    val rowKeys = derived.rowKeys
    val tailMemo = remember { IdentityHashMap<ChatMessage, String?>() }
    val longRows = remember(messages, model.isGenerating) {
        val seen = IdentityHashMap<ChatMessage, String?>()
        val out = arrayOfNulls<List<String>>(messages.size)
        messages.forEachIndexed { i, m ->
            if (model.isGenerating && (i == messages.lastIndex || (m.metadata.versionCount ?: 1) > 1)) return@forEachIndexed
            val tail = if (tailMemo.containsKey(m)) tailMemo[m] else longReplyTail(m, false)
            seen[m] = tail
            if (tail != null) out[i] = LongText.rows(tail)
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
    val compacting = model.compaction == ThreadModel.Compaction.Running
    val hasThinking = compacting || model.isGenerating && (model.retryStatus != null || messages.lastOrNull().let { it == null || it.role != MessageRole.Assistant || it.isPostedWhole })
    val awaitId = model.threadId
    DisposableEffect(hasThinking, awaitId) {
        if (hasThinking) TextPace.await(awaitId)
        onDispose { if (hasThinking) TextPace.stopAwaiting(awaitId) }
    }
    val hasStoppedSteers = model.stoppedUnprocessedSteerCount > 0 && !model.isGenerating
    val hasFooter = hasThinking || model.lastError != null || hasStoppedSteers

    val gapPx = with(density) { Theme.Spacing.messageGap.toPx() }
    val eightPx = with(density) { 8.dp.toPx() }
    val onePx = with(density) { 1.dp.toPx() }
    val endPx = with(density) { 4.dp.toPx() }
    val slackPx = with(density) { bottomSlack.toPx() }
    val listState = rememberLazyListState(initialFirstVisibleItemIndex = ChatListMath.bottomIndex(itemCount, hasFooter))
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
    val holdHeight = ChatListMath.holdHeight(
        holdTail = holdTail, lastUserIdx = lastUserIdx, viewport = viewport, readingArea = readingArea,
        imeVisible = imeVisible, exchangeHeight = exchangeHeight, chromeAllowance = eightPx + gapPx + onePx + eightPx,
    )
    // The page before the ones held; never into the copies.
    LaunchedEffect(listState, model) {
        snapshotFlow { listState.firstVisibleItemIndex <= 3 && model.sideEarlier > 0 && model.loaded }
            .collectLatest { near -> while (near) { if (model.loadEarlier() > 0) break; delay(3000) } }
    }

    memo.rowCount = itemCount
    memo.itemOf = itemOf
    memo.hasFooter = hasFooter
    memo.lastUserIdx = lastUserIdx
    memo.holdHeight = holdHeight
    fun pinIndex(): Int = ChatListMath.pinIndex(
        messageCount = memo.rowCount, hasFooter = memo.hasFooter, lastUserIdx = memo.lastUserIdx,
        holdTail = holdTail, pinToBubble = pinToBubble, holdHeight = memo.holdHeight,
    )
    fun pin(animated: Boolean = false) {
        if (memo.pinJob?.isActive == true) { memo.pinAgain = true; return }
        memo.pinAgain = false
        memo.pinJob = scope.launch {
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

    var unseenBelow by remember { mutableIntStateOf(0) }
    val seenCount = remember { intArrayOf(messages.size) }
    OnChangeOf({ follow }) { _, now -> if (now) unseenBelow = 0 }
    LaunchedEffect(messages.size) {
        val n = messages.size
        if (n > seenCount[0] && !follow && model.loaded && messages.lastOrNull()?.role != MessageRole.User) unseenBelow += n - seenCount[0]
        seenCount[0] = n
    }
    var flash by remember { mutableStateOf<ThreadModel.JumpRequest?>(null) }
    var impact by remember { mutableStateOf<ThreadModel.JumpRequest?>(null) }
    LaunchedEffect(model.jumpRequest) {
        val req = model.jumpRequest ?: return@LaunchedEffect
        val target = messages.indexOfFirst { it.id == req.messageId }
        if (target < 0) return@LaunchedEffect
        listState.animateScrollToItem(itemOf.getOrElse(target) { target }, -with(density) { 24.dp.roundToPx() })
        follow = false
        impact = req
        if (req.flash) flash = req
    }

    // Where the conversation sits in the reading area, on every scroll and growth.
    LaunchedEffect(listState) {
        snapshotFlow {
            val info = listState.layoutInfo
            val bottom = info.visibleItemsInfo.lastOrNull { it.key == BOTTOM_KEY }
            Triple(bottom?.let { (it.offset + it.size - info.viewportEndOffset).toFloat() }, info.visibleItemsInfo.firstOrNull()?.offset?.toFloat(), listState.isScrollInProgress)
        }.collect { (bottomGap, firstTop, scrolling) ->
            memo.scrolling = scrolling
            val near = bottomGap != null && bottomGap <= slackPx
            val farAboveEnd = bottomGap != null && bottomGap > slackPx * 3f
            val pulledUp = scrolling && listState.lastScrolledBackward && (Instant.now() >= memo.resizedUntil || farAboveEnd)
            val settling = model.isGenerating && memo.near && !farAboveEnd
            if (firstTop != null) memo.minY = firstTop
            if (bottomGap != null) memo.maxY = viewport + bottomGap
            memo.near = near
            if (!near && pulledUp && !settling && follow) {
                pinToBubble = false
                memo.userInteracted = true
                memo.interactionGen += 1
                follow = false
            }
            if (bottomGap != null && bottomGap <= endPx && !memo.dragging && !scrolling && !follow) follow = true
        }
    }
    // The list's own pan: taking hold stops following, and coming to rest at
    // the very end resumes it.
    LaunchedEffect(listState.interactionSource) {
        val active = mutableListOf<androidx.compose.foundation.interaction.DragInteraction.Start>()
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
            } else if (!memo.scrolling && memo.maxY - viewport <= endPx && !follow) {
                follow = true
            }
        }
    }
    // The reading area changed (the keyboard, the composer growing).
    val imeNow by rememberUpdatedState(imeVisible)
    val pinNow by rememberUpdatedState({ pin() })
    LaunchedEffect(Unit) {
        snapshotFlow { max(0f, listHeight - composerHeight) }.collectLatest { measured ->
            if (measured <= 0f || measured == viewport) return@collectLatest
            if (viewport > 0) {
                memo.resizedUntil = Instant.now().plusMillis(1000)
                delay(80)
            }
            memo.insetBottom = composerHeight
            viewport = measured
            if (!imeNow && measured > readingArea) readingArea = measured
            if (follow && !memo.dragging) {
                pinNow()
                scope.launch {
                    delay(350)
                    if (follow && !memo.dragging) pinNow()
                }
            }
        }
    }
    // Never under a finger: a pin mid-drag fights the reader.
    val stepPin = remember(model) { StepPin() }
    PinOnTick({ model.streamTick }, listState, { follow && !memo.dragging }, ::pinIndex, stepPin)
    PinOnStep(listState, {
        val gliding = memo.pinJob?.isActive == true
        if (gliding) memo.pinAgain = true
        follow && !memo.dragging && !gliding
    }, ::pinIndex) { stepPin.tick = model.streamTick }

    OnChange(messages.size) { old, new ->
        if (old == 0 && new > 0 && follow && !memo.dragging) {
            scope.launch {
                listState.scrollToItem(max(0, listState.layoutInfo.totalItemsCount - 1))
                delay(200)
                if (follow && !memo.dragging) listState.scrollToItem(max(0, listState.layoutInfo.totalItemsCount - 1))
            }
        }
        if (follow) pin(animated = true)
    }
    OnChange(model.sendTick) { _, _ ->
        ripple.fire()
        holdTail = true
        holdSpent = false
        pinToBubble = true
        memo.userInteracted = false
        follow = true
        pin(animated = true)
    }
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
    OnChangeOf({ follow }) { _, now -> if (now && holdSpent) releaseHold() }
    OnChange(holdHeight) { _, _ -> if (holdTail && follow) pin() }
    OnChange(model.turnEndTick) { _, _ ->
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

    // MARK: coming and going

    DisposableEffect(model) {
        app.holdThreadModel(model)
        if (!behind.known) {
            behind.known = true
            behind.model = front.visibleThread
        }
        front.visibleThread = model
        lightbox.gallery = {
            model.sideOwn(model.shown)
                .flatMap { m -> messagePictures(m.parts.filter { it.kind == PartKind.File }) }
                .flatMap { if (ImageCache.isMissing(it.url, app.api)) it.parts else listOf(it.url) }
                .filter { it.isNotEmpty() }
        }
        if (model.needsLoad) model.ensureLoaded()
        ask.begin(shown)
        onDispose {
            VoiceOut.leave(model.threadId)
            ReadMarks.markSeen(model)
            // Another side chat of this sheet may have taken its place already.
            if (front.visibleThread === model) front.visibleThread = behind.model
            app.dropThreadModel(model)
        }
    }
    LaunchedEffect(model.threadId, model.side) {
        ask.remember(shown)
    }
    OnChange(app.connectionGeneration) { _, _ ->
        app.attach(model)
        if (model.needsLoad) model.ensureLoaded()
    }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    DisposableEffect(lifecycle, model) {
        val observer = LifecycleEventObserver { _, e -> if (e == Lifecycle.Event.ON_STOP) ReadMarks.markSeen(model) }
        lifecycle.addObserver(observer)
        onDispose { lifecycle.removeObserver(observer) }
    }
    LaunchedEffect(model) {
        // A blank one is to be written in: the field, once it is up.
        if (!model.isSideDraft) return@LaunchedEffect
        delay(350)
        if (model.messages.isEmpty() && !model.composerFocused) model.focusComposer()
    }

    // A file named here opens as it does in the chat.
    val ws = model.workspace
    var showWorkspace by remember { mutableStateOf(false) }
    var workspaceTab by remember { mutableStateOf(WorkspaceSheet.Tab.Files) }
    LaunchedEffect(model.thread?.artifactWorkspace) {
        ws.bind(model.thread?.artifactWorkspace)
        launch { ws.loadWorkspace() }
        ws.loadChanges()
    }
    LaunchedEffect(ws.openRequest) { if (ws.openRequest != null) showWorkspace = true }
    LaunchedEffect(ws.sheetRequested) {
        if (!ws.sheetRequested) return@LaunchedEffect
        ws.sheetRequested = false
        showWorkspace = true
    }
    OnChange(model.isGenerating) { _, generating ->
        if (generating) return@OnChange
        scope.launch { ws.loadChanges() }
        // A question spoken here has its answer read out, once the last
        // words have landed.
        if (!VoiceOut.isAwaitingReply(model.threadId)) return@OnChange
        delay(400)
        if (!model.isGenerating) VoiceOut.turnEnded(model.threadId, model.sideOwn(model.shown), app.api?.let { MacVoice(it.backend) })
    }

    // What was said here, in the main composer: the next message there
    // carries it.
    suspend fun bringBack() {
        while (model.sideEarlier > 0) if (model.loadEarlier() <= 0) break
        if (model.sideEarlier > 0) {
            model.report(L10n.tr("The rest of this side chat couldn't be loaded."))
            return
        }
        val said = SideChat.transcript(model.sideOwn(model.shown))
        if (said.text.isEmpty()) return
        val beside = ask.beside
        if (beside != null) {
            val api = app.api
            if (api == null) {
                model.report(L10n.tr("Not connected to the computer."))
                return
            }
            val short = SideChat.cut(SideChat.name(said.question), 40)
            val label = if (short.isEmpty()) L10n.tr("Side Chat") else L10n.tr("Side chat: %@").replace("%@", short)
            val uri = try {
                api.createSnippet(model.threadId, said.lastId, said.text, label)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                model.report(e.message ?: e.toString())
                return
            }
            beside.bringIn("@[${ComposerReferences.sanitizeLabel(label)}]($uri) ")
        } else {
            ask.bring(SideChat.backed(said.text), said.lastId)
        }
        Haptics.notify(Haptics.Notify.Success)
        done()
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
    CompositionLocalProvider(
        LocalApp provides app,
        LocalThread provides model,
        LocalSendFlight provides model.flight,
        LocalLightbox provides lightbox,
        me.yetone.alma.support.LocalKeepsEnd provides remember { { holdEnd.value() } },
        LocalChatCanvas provides true,
        LocalAnswerAnchors provides answerAnchors,
        LocalUriHandler provides remember(ws, systemUris) { WorkspaceUriHandler(ws, systemUris) },
        LocalListScrolling provides remember(listState) { { listState.isScrollInProgress } },
        LocalHasTurnRail provides remember { { false } },
        LocalOpenSubagentPart provides remember { { id: String -> openSubagentPartId = id } },
    ) {
        Box(Modifier.fillMaxSize()) {
            val navBottom = with(density) { WindowInsets.navigationBars.getBottom(density).toDp() }
            val imeInsets = WindowInsets.ime
            val canRest = navBottom < 50.dp
            val restPx: () -> Float = remember(density, canRest, navBottom) {
                { if (!canRest) 0f else with(density) { ((navBottom + 8.dp).toPx() - imeInsets.getBottom(density)).coerceIn(0f, 8.dp.toPx()) } }
            }
            val bottomPad = remember(density, restPx) { { with(density) { (composerHeight - restPx()).coerceAtLeast(0f).toDp() } } }
            val statusReserve by animateDpAsState(if (model.isGenerating) 44.dp else 0.dp, Motion.snappy(), label = "turn-status-room")
            LazyColumn(
                Modifier.fillMaxSize().sendRipple(ripple).touchRipple()
                    .onSizeChanged { listHeight = it.height.toFloat() }
                    .pinsOnInset(listState, { composerHeight + with(density) { statusReserve.toPx() }.let { if (memo.holdHeight > it) 0f else it } }) {
                        if (memo.pinJob?.isActive == true) memo.pinAgain = true
                        if (follow && !memo.dragging) pinIndex() else null
                    }
                    .interactiveKeyboardDismiss()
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
                    .pointerInput(Unit) { detectTapGestures { if (imeNow) focusManager.clearFocus() } },
                state = listState,
                contentPadding = remember(bottomPad) { InsetPadding(0.dp, 8.dp) { bottomPad() + 8.dp } },
                verticalArrangement = Arrangement.spacedBy(Theme.Spacing.messageGap),
            ) {
                val lastIdx = messages.lastIndex
                val messageItem: @Composable LazyItemScope.(Int) -> Unit = { i ->
                    val isLast = i == lastIdx
                    val m = if (isLast) model.asWritten(messages[i]) else messages[i]
                    Box(
                        Modifier.replyFlash(flash?.takeIf { it.messageId == m.id }?.token)
                            .impactFrame(impact?.takeIf { it.messageId == m.id }?.token),
                    ) {
                        val rowGenerating = (isLast || (m.metadata.versionCount ?: 1) > 1) && model.isGenerating
                        CompositionLocalProvider(LocalLongReplyRows provides if (longRows.getOrNull(i) != null) tailMemo[messages[i]] else null) {
                            MessageRow(
                                m, isLast, rowGenerating, turnFold = derived.folds[m.id].orEmpty(),
                                recoveryRepeat = m.id in derived.recoveryRepeats, compaction = derived.compactions.byReply[m.id],
                                compactionInlined = m.id in derived.compactions.inlined, steerState = derived.steerStates[m.id],
                            )
                        }
                    }
                }
                var from = 0
                for (i in messages.indices) {
                    val more = longRows.getOrNull(i) ?: continue
                    val start = from
                    items(i + 1 - start, key = { rowKeys[start + it] }, contentType = { messages[start + it].role }) { messageItem(start + it) }
                    val m = messages[i]
                    items(more.size - 1, key = { "${rowKeys[i]}~row${it + 1}" }, contentType = { "longReplyRow" }) { j ->
                        LongReplyRow(more[j + 1], m, last = j + 1 == more.lastIndex, personal = false)
                    }
                    from = i + 1
                }
                if (from < messages.size) {
                    val start = from
                    items(messages.size - start, key = { rowKeys[start + it] }, contentType = { messages[start + it].role }) { messageItem(start + it) }
                }
                if (hasFooter) item(FOOTER_KEY) {
                    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(Theme.Spacing.messageGap)) {
                        if (hasThinking) ThinkingIndicator(retry = model.retryStatus, compacting = compacting, modifier = Modifier.padding(horizontal = Theme.Spacing.gutter))
                        model.lastError?.let { err ->
                            val unsent = model.unsentId != null
                            ErrorRow(
                                err,
                                edit = if (unsent) ({ model.editUnsent() }) else null,
                                delete = if (unsent) ({ model.discardUnsent() }) else null,
                            ) { app.scope.launch { model.retryLast() } }
                        }
                        if (hasStoppedSteers) StoppedSteersRow(
                            count = model.stoppedUnprocessedSteerCount,
                            send = { app.scope.launch { model.regenerateFromEnd() } },
                            dismiss = { model.dismissStoppedSteerNotice() },
                        )
                    }
                }
                item(BOTTOM_KEY) {
                    val holdDp = with(density) { holdHeight.toDp() }
                    Spacer(Modifier.fillMaxWidth().height((if (holdDp > statusReserve) holdDp else statusReserve).coerceAtLeast(1.dp)))
                }
            }
            if (model.loadingEarlier && messages.isNotEmpty()) {
                Box(Modifier.fillMaxWidth().padding(top = 8.dp), contentAlignment = Alignment.TopCenter) {
                    androidx.compose.material3.CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp, color = Theme.Personal.muted)
                }
            }
            if (messages.isEmpty()) {
                Box(Modifier.fillMaxSize().bottomInset(bottomPad), contentAlignment = Alignment.Center) { SideChatHint(app, model, shown.home.agent, others, turn) }
            }

            TurnStatusCapsules(
                model,
                openSubagents = { showSubagents = true },
                Modifier.align(Alignment.BottomStart).bottomInset(bottomPad).padding(start = 16.dp, bottom = 8.dp),
                showsWorking = true,
            )
            val reduceMotion = LocalReduceMotion.current || plainEffects
            Scoped {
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
                    enter = scaleIn(Motion.snappy(), 0.9f) + fadeIn(Motion.snappy()),
                    exit = scaleOut(Motion.snappy(), 0.9f) + fadeOut(Motion.snappy()),
                ) {
                    val count = if (model.isGenerating) 0 else unseenBelow
                    val desc = when {
                        model.isGenerating -> "Follow live reply"
                        count > 0 -> "Jump to $count new"
                        else -> "Scroll to bottom"
                    }
                    Row(
                        Modifier.defaultMinSize(minWidth = 36.dp, minHeight = 36.dp).floatingChrome(CircleShape)
                            .pressable {
                                Haptics.selection()
                                pinToBubble = false
                                unseenBelow = 0
                                memo.userInteracted = false
                                follow = true
                                scope.launch { listState.animateScrollToItem(memo.bottomIndex) }
                                scope.launch {
                                    delay(400)
                                    if (follow && !memo.dragging) listState.scrollToItem(memo.bottomIndex)
                                }
                            }
                            .padding(horizontal = if (count > 0 || model.isGenerating) 12.dp else 0.dp)
                            .semantics { contentDescription = desc },
                        horizontalArrangement = Arrangement.spacedBy(5.dp, Alignment.CenterHorizontally),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        if (model.isGenerating) BreathingDot(Theme.Text.primary.copy(alpha = 0.65f), 6.dp, breathing = !reduceMotion)
                        Sym("arrow.down", IosFont.footnote.semibold, Theme.Text.primary)
                        if (count > 0) T("$count", IosFont.caption.semibold.monospaced, Theme.Text.primary, maxLines = 1)
                    }
                }
            }

            Column(
                Modifier.align(Alignment.BottomCenter).fillMaxWidth()
                    .sendRippleSource(ripple)
                    .onSizeChanged { composerHeight = it.height.toFloat() }
                    .imePadding().iosBottomSafeArea()
                    .offset { IntOffset(0, round(restPx()).toInt()) },
            ) {
                ComposerApprovals(model.threadId, false, Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, bottom = 8.dp))
                ComposerQuestions(model.threadId, false, 0.dp, Modifier.weight(1f, fill = false))
                SideChatStrip(app, model, messages, ::bringBack)
                ComposerView(model, placeholder = L10n.tr("Ask a side question…"))
            }

            SendFlightLayer(model.flight, SendFlightBubble(15.dp, 10.dp, 20.dp, Theme.Personal.glassLight)) { words, _ ->
                MentionBody(listOf(MessageText.Segment.Text(words)), IosFont.message, Theme.Personal.ink)
            }
        }

        if (showSubagents) SubagentListSheet(model.threadId) { showSubagents = false }
        openSubagentPartId?.let { partId ->
            model.subagentCalls.firstOrNull { it.id == partId }?.let { part ->
                SubagentSheet(part, part.threadIdHint ?: model.threadId) { openSubagentPartId = null }
            }
        }
        if (showWorkspace) {
            val close = {
                showWorkspace = false
                workspaceTab = WorkspaceSheet.Tab.Files
            }
            IosSheet(onDismiss = close, grabber = false, page = true) { WorkspaceSheet(ws, workspaceTab, { workspaceTab = it }, onDismiss = close) }
        }
        val item = lightbox.item
        FullScreenCover(item != null, onDismiss = { lightbox.item = null }, darkTop = true, inPage = true) {
            if (item != null) ImageLightboxView(item, dismiss = { lightbox.item = null })
        }
    }
}

/** Before the first question: what this is, and the ones asked before. */
@Composable
private fun SideChatHint(app: AppModel, model: ThreadModel, agent: SideAgent?, others: List<SideChatListed>, open: (SideChatListed) -> Unit) {
    if (!model.loaded && model.messages.isEmpty()) {
        val err = model.loadError
        if (err != null) {
            ContentUnavailable("Couldn't load", "exclamationmark.triangle", err) {
                BorderedButton("Try Again", label = Theme.Text.primary, fill = 0.177f) {
                    app.resume()
                    model.load()
                }
            }
        } else {
            LoadingHint(app.status)
        }
        return
    }
    if (model.lastError != null || model.isGenerating) return
    Column(Modifier.widthIn(max = 420.dp).padding(horizontal = 32.dp), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Sym("plus.bubble", IosFont.title2, Theme.Text.tertiary)
        val subtitle = when {
            agent == null -> L10n.tr("Ask follow-up questions here without interrupting the main chat")
            agent.agent.isEmpty() -> L10n.tr("Ask about this session without interrupting the agent")
            else -> L10n.tr("Ask about this session without interrupting %@").replace("%@", agent.agent)
        }
        T(subtitle, IosFont.subheadline, Sys.secondaryLabel, align = TextAlign.Center)
        if (model.isSideDraft && others.isNotEmpty()) {
            Column(Modifier.fillMaxWidth().padding(top = 12.dp)) {
                for (row in others.take(4)) {
                    Box(Modifier.fillMaxWidth().heightIn(min = 44.dp).pressable { open(row) }, contentAlignment = Alignment.Center) {
                        T(row.row.title.ifEmpty { L10n.tr("Side Chat") }, IosFont.subheadline, Theme.Text.primary, maxLines = 1)
                    }
                }
            }
        }
    }
}

/** Over the composer: back to the main chat with it at one end, whether it
 *  may run commands at the other. */
@Composable
private fun SideChatStrip(app: AppModel, model: ThreadModel, own: List<ChatMessage>, bring: suspend () -> Unit) {
    var bringing by remember { mutableStateOf(false) }
    // Something was answered, and no answer is on its way.
    val brings = !model.isGenerating && own.any { it.role == MessageRole.Assistant && !it.isOptimistic }
    val asks = model.side?.away != true
    if (!brings && !asks) return
    val scope = rememberCoroutineScope()
    val flip = { on: Boolean ->
        Haptics.selection()
        app.scope.launch { model.allowCommands(on) }
        Unit
    }
    Row(
        Modifier.fillMaxWidth().padding(start = Theme.Spacing.gutter + 4.dp, end = Theme.Spacing.gutter + 4.dp, bottom = 8.dp).heightIn(min = 36.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
            androidx.compose.animation.AnimatedVisibility(brings, enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
                Row(
                    Modifier.heightIn(min = 36.dp).testTag("sideChatBringBack")
                        .pressable(enabled = !bringing) {
                            bringing = true
                            Haptics.impact(Haptics.Impact.Light)
                            scope.launch { try { bring() } finally { bringing = false } }
                        },
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Sym("arrow.turn.up.left", IosFont.subheadline.medium, Theme.Text.primary)
                    T("Bring Back", IosFont.subheadline.medium, Theme.Text.primary, maxLines = 1)
                }
            }
        }
        if (asks) {
            val on = model.side?.canRun == true
            T("Can run commands", IosFont.subheadline, Theme.Text.secondary, Modifier.pressable(scale = 1f, dim = 1f) { flip(!on) }, maxLines = 1)
            Box(Modifier.testTag("sideChatRuns").semantics { contentDescription = L10n.tr("Can run commands") }) { IosToggle(on, flip) }
        }
    }
}
