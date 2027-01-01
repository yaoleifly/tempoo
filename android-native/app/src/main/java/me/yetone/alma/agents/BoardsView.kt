// Boards (docs/board.md): the list of boards, a board's four columns, and the
// sheets that add, edit and set them. A phone shows one column at a time
// with a switcher; a wide window puts the columns side by side. A card is
// moved from its long-press menu or by holding and dragging it: onto
// another column (or its tab, on a phone), or up and down its own.

package me.yetone.alma.agents

import me.yetone.alma.design.lift
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectDragGesturesAfterLongPress
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.boundsInRoot
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.ImageLightboxView
import me.yetone.alma.chat.Lightbox
import me.yetone.alma.chat.effortLabel
import me.yetone.alma.design.*
import me.yetone.alma.design.rememberSheetState
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.ImageCache
import me.yetone.alma.support.L10n
import kotlin.math.roundToInt

// MARK: - The list of boards

@Composable
fun BoardsView() {
    val app = LocalApp.current ?: return
    val nav = LocalNav.current
    val store = app.boards
    var creating by remember { mutableStateOf(false) }
    val api = app.boardsApi
    LaunchedEffect(api, store.computer) {
        store.refresh(api)
        // Another paired computer's `board_changed` reaches only its own
        // link, which carries no chat events here: it is asked now and then.
        val computer = store.computer ?: return@LaunchedEffect
        while (true) {
            kotlinx.coroutines.delay(15_000)
            store.changed(null, app.boardsApi, computer)
        }
    }
    BoardsList(
        store.boards, store.supported,
        refresh = { store.refresh(app.boardsApi) },
        open = { nav?.push(AgentRoute.board(it.id)) },
        create = { creating = true },
    )
    if (creating) {
        BoardSettingsSheet(
            board = null, snapshot = app.agents(store.computer)?.snapshot ?: HerdrSnapshot.empty,
            onDismiss = { creating = false },
            save = { fields ->
                val api = app.boardsApi ?: throw me.yetone.alma.relay.RelayError.NotConnected()
                val b = api.createBoard(fields)
                store.added(b)
                nav?.push(AgentRoute.board(b.id))
            },
            store = store,
            api = api,
        )
    }
}

@Composable
internal fun BoardsList(boards: List<Board>, supported: Boolean?, refresh: () -> Unit, open: (Board) -> Unit, create: () -> Unit) {
    AgentListPage(
        title = "Boards",
        onRefresh = refresh,
        trailing = { NavCircleButton("plus", "New Board", tint = Theme.accent) { create() } },
        overlay = {
            if (supported == true && boards.isEmpty()) {
                ContentUnavailable("No Boards", "checklist") { BorderedButton("New Board") { create() } }
            }
        },
    ) {
        if (boards.isNotEmpty()) {
            item("boards") {
                IosSection(modifier = Modifier.padding(top = 27.dp)) {
                    boards.forEachIndexed { i, b ->
                        key(b.id) {
                            IosRow(onClick = { open(b) }, separator = i < boards.lastIndex) {
                                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                    Raw(b.name, IosFont.body, Theme.Text.primary, maxLines = 1)
                                    Raw(countsLine(b.counts), IosFont.footnote, Theme.Text.secondary, maxLines = 1)
                                }
                                if (b.counts.needsYou > 0) {
                                    Spacer(Modifier.width(8.dp))
                                    NeedsYouBadge(b.counts.needsYou)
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

/** "2 in progress · 1 to review · 3 to do", the columns that hold cards. */
private fun countsLine(c: BoardCounts): String {
    val parts = buildList {
        if (c.doing > 0) add(me.yetone.alma.support.L10n.tr("${c.doing} in progress"))
        if (c.review > 0) add(me.yetone.alma.support.L10n.tr("${c.review} to review"))
        if (c.todo > 0) add(me.yetone.alma.support.L10n.tr("${c.todo} to do"))
        if (c.done > 0) add(me.yetone.alma.support.L10n.tr("${c.done} done"))
    }
    return if (parts.isEmpty()) me.yetone.alma.support.L10n.tr("No cards") else parts.joinToString(" · ")
}

// MARK: - A board

/** What a board screen has open. Hoisted so a test can open its sheets. */
class BoardUi(column: BoardColumn = BoardColumn.Todo) {
    var column by mutableStateOf(column)
    /** The card whose sheet is open. */
    var open by mutableStateOf<String?>(null)
    /** The card whose long-press menu is open. */
    var menu by mutableStateOf<String?>(null)
    var adding by mutableStateOf(false)
    var settings by mutableStateOf(false)
    var creating by mutableStateOf(false)
    var switcher by mutableStateOf(false)
    /** The board's More menu. */
    var more by mutableStateOf(false)
    /** Sync from Agents is under way. */
    var gathering by mutableStateOf(false)
    var deleting by mutableStateOf<String?>(null)
    /** Why the last action failed: a title and the computer's words. */
    var alert by mutableStateOf<Pair<String, String>?>(null)
    /** Board | Runs toggle. */
    var showRuns by mutableStateOf(false)
    var selectedRunCardId by mutableStateOf<String?>(null)
}

@Composable
fun BoardView(boardId: String) {
    val app = LocalApp.current ?: return
    val nav = LocalNav.current
    BoardScreen(
        app.boardsApi, app.boards, boardId, app.agents(app.boards.computer)?.snapshot ?: HerdrSnapshot.empty,
        // The chat is on the boards' own computer.
        openPane = { nav?.push(AgentRoute.pane(HerdrScope.scoped(it, app.boards.computer))) },
        openBoard = { id -> nav?.let { n -> n.set(n.ids.dropLast(1) + AgentRoute.board(id)) } },
        closed = { nav?.pop() },
    )
}

/** A card being held and dragged: where the finger is, in root coordinates,
 *  and where each drop target and row is. */
private class BoardDrag {
    var card by mutableStateOf<BoardCard?>(null)
    var pointer by mutableStateOf(Offset.Zero)
    var start = Offset.Zero
    /** The finger's spot inside the card, so the card hangs where it was held. */
    var grab = Offset.Zero
    var width = 0
    var moved by mutableStateOf(false)
    var hover by mutableStateOf<BoardColumn?>(null)
    /** Columns (wide) or their tabs (phone). */
    val targets = HashMap<BoardColumn, Rect>()
    /** The phone's list: dropping here keeps the column on screen. */
    var list: Rect = Rect.Zero
    val rows = HashMap<String, Rect>()

    fun target(p: Offset, shown: BoardColumn?): BoardColumn? =
        targets.entries.firstOrNull { it.value.contains(p) }?.key ?: if (shown != null && list.contains(p)) shown else null
}

@Composable
internal fun BoardScreen(
    api: AlmaApi?,
    store: BoardStore,
    boardId: String,
    snapshot: HerdrSnapshot,
    openPane: (String) -> Unit,
    openBoard: (String) -> Unit,
    closed: () -> Unit,
    ui: BoardUi = remember(boardId) { BoardUi() },
) {
    val scope = rememberCoroutineScope()
    val nav = LocalNav.current
    val detail = store.details[boardId]
    var loadError by remember(boardId) { mutableStateOf<String?>(null) }
    var reload by remember { mutableIntStateOf(0) }
    LaunchedEffect(boardId, store.revision(boardId), api, reload) {
        val a = api ?: return@LaunchedEffect
        try {
            store.load(a, boardId)
            loadError = null
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Throwable) {
            loadError = ErrorText.of(e, e.toString())
        }
    }

    // Board issue sync (X: @JonahFu): opening a board that syncs issues pulls
    // them now (the computer also does every few minutes); a failure lands in
    // the board's issuesError.
    val syncs = detail?.board?.issues != null
    LaunchedEffect(boardId, api, syncs) {
        val a = api ?: return@LaunchedEffect
        if (!syncs) return@LaunchedEffect
        try {
            a.syncIssues(boardId)
            store.load(a, boardId)
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Throwable) {
        }
    }

    // Board project sync (X: @JonahFu): so does opening a board linked to a
    // project; a failure lands in its projectSyncError.
    val syncsProject = detail?.board?.projectSync != null
    LaunchedEffect(boardId, api, syncsProject) {
        val a = api ?: return@LaunchedEffect
        if (!syncsProject) return@LaunchedEffect
        try {
            a.syncProject(boardId)
            store.load(a, boardId)
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Throwable) {
        }
    }

    fun fail(title: String, e: Throwable) {
        Haptics.notify(Haptics.Notify.Error)
        ui.alert = title to ErrorText.of(e, e.toString())
        reload++
    }

    fun landed(r: CardResult) {
        store.details[boardId]?.let { store.put(boardId, it.replacing(r.card)) }
        r.error?.let {
            Haptics.notify(Haptics.Notify.Error)
            ui.alert = "Couldn't start the card" to it
        }
    }

    fun call(failTitle: String, block: suspend (AlmaApi) -> Unit) {
        val a = api ?: return
        scope.launch {
            try {
                block(a)
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                fail(failTitle, e)
            }
        }
    }

    // Sync from Agents (X: @Orz_C): every agent chat no card holds comes
    // onto the board; the chat sent to word them may fail, the cards still came.
    fun gather() {
        val a = api ?: return
        Haptics.impact(Haptics.Impact.Light)
        ui.gathering = true
        scope.launch {
            try {
                val r = a.gather(boardId)
                store.load(a, boardId)
                val why = r.error
                if (why != null) {
                    Haptics.notify(Haptics.Notify.Error)
                    ui.alert = "Couldn't sync from agents" to why
                } else {
                    Haptics.notify(Haptics.Notify.Success)
                }
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                fail("Couldn't sync from agents", e)
            } finally {
                ui.gathering = false
            }
        }
    }

    fun move(card: BoardCard, to: BoardColumn, index: Int? = null) {
        val d = store.details[boardId] ?: return
        val now = d.cards(card.column).indexOfFirst { it.id == card.id }
        if (to == card.column && (index == null || index == now)) return
        Haptics.impact(Haptics.Impact.Light)
        store.put(boardId, d.moving(card, to, index))
        call("Couldn't move the card") { a ->
            landed(a.updateCard(card.id, buildMap<String, Any?> { put("column", to.raw); if (index != null) put("index", index) }))
        }
    }

    fun delete(card: BoardCard) {
        store.details[boardId]?.let { store.put(boardId, it.removing(card.id)) }
        if (ui.open == card.id) ui.open = null
        call("Couldn't delete the card") { a -> a.deleteCard(card.id) }
    }

    fun menuItems(card: BoardCard): List<MenuItem> = buildList {
        add(MenuItem.Header("Move to"))
        for (c in BoardColumn.entries) if (c != card.column) add(MenuItem(c.title, columnSymbol(c)) { move(card, c) })
        add(MenuItem.Divider)
        card.openPane?.let { pane -> add(MenuItem("Open Chat", "bubble.left") { openPane(pane) }) }
        add(MenuItem("Edit", "pencil") { ui.open = card.id })
        add(MenuItem("Delete", "trash", destructive = true) { ui.deleting = card.id })
    }

    val drag = remember { BoardDrag() }
    fun drop(card: BoardCard) {
        val moved = drag.moved
        val p = drag.pointer
        val shown = if (drag.list == Rect.Zero) null else ui.column
        drag.card = null
        drag.moved = false
        drag.hover = null
        if (!moved) {
            ui.menu = card.id
            return
        }
        val d = store.details[boardId] ?: return
        val to = drag.target(p, shown) ?: return
        val inList = drag.targets[to]?.let { r -> drag.list == Rect.Zero || !r.contains(p) } ?: true
        // Dropped on a phone's tab: the bottom of that column.
        val index = if (!inList) null else {
            val others = d.cards(to).filter { it.id != card.id }
            val seen = others.withIndex().mapNotNull { (i, c) -> drag.rows[c.id]?.takeIf { p.x in it.left..it.right }?.let { i to it } }
            seen.firstOrNull { it.second.center.y > p.y }?.first ?: seen.lastOrNull()?.let { it.first + 1 } ?: others.size
        }
        move(card, to, index)
    }

    val top = navBarHeight()
    var origin by remember { mutableStateOf(Offset.Zero) }
    BoxWithConstraints(Modifier.fillMaxSize().background(Theme.Surface.background).onGloballyPositioned { origin = it.positionInRoot() }) {
        val wide = maxWidth >= 760.dp
        val tile: @Composable (BoardCard, Modifier) -> Unit = { card, m ->
            CardTile(
                card, m,
                dimmed = drag.moved && drag.card?.id == card.id,
                drag = drag,
                onTap = { ui.open = card.id },
                onDrop = { drop(card) },
                menu = ui.menu == card.id,
                menuItems = { menuItems(card) },
                dismissMenu = { ui.menu = null },
                lifted = wide,
            )
        }
        when {
            detail == null -> Box(Modifier.fillMaxSize().padding(top = top), contentAlignment = Alignment.Center) {
                val e = loadError
                if (e != null) ContentUnavailable("Couldn't load the board", "exclamationmark.triangle.fill", e) { BorderedButton("Retry") { reload++ } }
                else Spinner()
            }
            ui.showRuns -> BoardRunsContent(
                boardId = boardId,
                api = api,
                store = store,
                topPadding = top,
                selectedCardId = ui.selectedRunCardId,
                onSelectCard = { ui.selectedRunCardId = it },
                openPane = openPane,
                openSettings = { ui.settings = true },
                onAlert = { t, m -> ui.alert = t to m },
            )
            wide -> WideBoard(detail, top, drag, add = { ui.adding = true }, tile = tile)
            else -> PhoneBoard(detail, top, ui, drag, add = { ui.adding = true }, tile = tile)
        }
        // The held card, under the finger.
        val held = drag.card
        if (held != null && drag.moved) {
            val density = LocalDensity.current
            Box(
                Modifier
                    .offset { (drag.pointer - drag.grab - origin).let { IntOffset(it.x.roundToInt(), it.y.roundToInt()) } }
                    .width(with(density) { drag.width.toDp() })
                    .graphicsLayer { scaleX = 1.03f; scaleY = 1.03f; rotationZ = -1.2f }
                    .lift(14.dp, RoundedCornerShape(CardRadius), ambientColor = Color.Black.copy(alpha = 0.25f), spotColor = Color.Black.copy(alpha = 0.25f)),
            ) { CardFace(held, Modifier, lifted = true) }
        }
        NavBar(
            title = {
                Box {
                    Row(
                        Modifier.pressable { ui.switcher = true },
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                    ) {
                        Raw(detail?.board?.name ?: store.boards.firstOrNull { it.id == boardId }?.name ?: "", IosFont.headline, Sys.label, maxLines = 1)
                        Sym("chevron.down", 9.dp, Sys.secondaryLabel)
                    }
                    IosMenu(
                        ui.switcher, { ui.switcher = false },
                        buildList {
                            for (b in store.boards) add(MenuItem(b.name, checked = b.id == detail?.board?.id) { if (b.id != detail?.board?.id) openBoard(b.id) })
                            if (store.boards.isNotEmpty()) add(MenuItem.Divider)
                            add(MenuItem("New Board", "plus") { ui.creating = true })
                        },
                        offset = DpOffset(0.dp, 1.dp),
                        alignment = Alignment.TopCenter,
                    )
                }
            },
            leading = {
                if (nav != null && nav.canPop) NavCircleButton("chevron.left", "Back") { nav.pop() }
                SidebarBackButton()
            },
            trailing = {
                NavButtonGroup {
                    NavGroupIcon(
                        if (ui.showRuns) "rectangle.split.3x1" else "waveform.path.ecg",
                        enabled = detail != null,
                        contentDescription = if (ui.showRuns) "Board" else "Runs",
                        tint = Theme.accent,
                    ) {
                        Haptics.selection()
                        ui.showRuns = !ui.showRuns
                    }
                    NavGroupIcon("plus", enabled = detail != null, contentDescription = "Add Card", tint = Theme.accent) { ui.adding = true }
                    // More, as iOS's ellipsis menu: Board Settings, Sync from
                    // Agents (X: @Orz_C), New Board.
                    Box {
                        NavGroupIcon("ellipsis", contentDescription = "More", tint = Theme.accent) { ui.more = true }
                        IosMenu(
                            ui.more, { ui.more = false },
                            listOf(
                                MenuItem("Board Settings", "gearshape", enabled = detail != null) { ui.settings = true },
                                MenuItem("Sync from Agents", "arrow.triangle.2.circlepath", enabled = detail != null && !ui.gathering) { gather() },
                                MenuItem("New Board", "plus.square") { ui.creating = true },
                            ),
                            offset = DpOffset(0.dp, 1.dp),
                            alignment = Alignment.TopEnd,
                        )
                    }
                }
            },
            scrollEdge = Theme.Surface.background,
        )
    }

    // Sheets and alerts.
    val d = detail
    if (d != null && ui.adding) {
        AddCardSheet(
            d.board, snapshot, store, api,
            onDismiss = { ui.adding = false },
            add = { fields ->
                val a = api ?: throw me.yetone.alma.relay.RelayError.NotConnected()
                val r = a.addCard(boardId, fields)
                landed(r)
                ui.column = r.card.column
            },
        )
    }
    val openCard = d?.cards?.firstOrNull { it.id == ui.open }
    if (openCard != null) {
        CardSheet(
            openCard, d.board, snapshot, store, api,
            onDismiss = { ui.open = null },
            save = { fields -> call("Couldn't save the card") { a -> landed(a.updateCard(openCard.id, fields)) } },
            saveNow = { fields ->
                val a = api ?: throw me.yetone.alma.relay.RelayError.NotConnected()
                landed(a.updateCard(openCard.id, fields))
            },
            move = { to -> move(openCard, to) },
            start = { call("Couldn't start the card") { a -> landed(a.runCard(openCard.id)) } },
            send = { text ->
                val a = api ?: throw me.yetone.alma.relay.RelayError.NotConnected()
                landed(a.sendCard(openCard.id, text))
            },
            openChat = { pane -> ui.open = null; openPane(pane) },
            delete = { ui.deleting = openCard.id },
            createIssue = if (d.board.issueRemote == null) null else suspend {
                val a = api ?: throw me.yetone.alma.relay.RelayError.NotConnected()
                val c = a.createIssue(openCard.id)
                store.details[boardId]?.let { store.put(boardId, it.replacing(c)) }
                Unit
            },
            addToProject = if (!openCard.canAddToProject(d.board)) null else suspend {
                val a = api ?: throw me.yetone.alma.relay.RelayError.NotConnected()
                val c = a.addToProject(openCard.id)
                store.details[boardId]?.let { store.put(boardId, it.replacing(c)) }
                Unit
            },
        )
    }
    if (d != null && ui.settings) {
        BoardSettingsSheet(
            d.board, snapshot,
            onDismiss = { ui.settings = false },
            save = { fields ->
                val a = api ?: throw me.yetone.alma.relay.RelayError.NotConnected()
                val b = a.updateBoard(d.board.id, fields)
                store.details[boardId]?.let { store.put(boardId, it.copy(board = b.copy(counts = it.board.counts))) }
            },
            projects = {
                val a = api ?: throw me.yetone.alma.relay.RelayError.NotConnected()
                a.boardProjects(d.board.id)
            },
            delete = {
                val a = api ?: throw me.yetone.alma.relay.RelayError.NotConnected()
                a.deleteBoard(d.board.id)
                store.forget(d.board.id)
                closed()
            },
            store = store,
            api = api,
        )
    }
    if (ui.creating) {
        BoardSettingsSheet(
            board = null, snapshot = snapshot,
            onDismiss = { ui.creating = false },
            save = { fields ->
                val a = api ?: throw me.yetone.alma.relay.RelayError.NotConnected()
                val b = a.createBoard(fields)
                store.added(b)
                openBoard(b.id)
            },
            store = store,
            api = api,
        )
    }
    ui.deleting?.let { id ->
        val card = d?.cards?.firstOrNull { it.id == id }
        if (card != null) {
            IosAlert(
                "Delete this card?", if (card.chat != null) "Its chat stays open." else null,
                listOf(
                    AlertButton("Cancel", AlertButton.Role.Cancel),
                    AlertButton("Delete", AlertButton.Role.Destructive) { delete(card) },
                ),
                onDismiss = { ui.deleting = null },
            )
        }
    }
    ui.alert?.let { (title, message) ->
        IosAlert(title, message, listOf(AlertButton("OK")), onDismiss = { ui.alert = null })
    }
}

private fun columnSymbol(c: BoardColumn) = when (c) {
    BoardColumn.Todo -> "circle"
    BoardColumn.Doing -> "arrow.right"
    BoardColumn.Review -> "checklist"
    BoardColumn.Done -> "checkmark.circle"
}

// MARK: Phone: one column at a time

private val TabsHeight = 48.dp

@Composable
private fun PhoneBoard(
    detail: BoardDetail,
    top: androidx.compose.ui.unit.Dp,
    ui: BoardUi,
    drag: BoardDrag,
    add: () -> Unit,
    tile: @Composable (BoardCard, Modifier) -> Unit,
) {
    val scope = rememberCoroutineScope()
    val pager = rememberPagerState(initialPage = ui.column.ordinal) { BoardColumn.entries.size }
    LaunchedEffect(pager.currentPage) { ui.column = BoardColumn.entries[pager.currentPage] }
    LaunchedEffect(ui.column) { if (pager.currentPage != ui.column.ordinal && !pager.isScrollInProgress) pager.animateScrollToPage(ui.column.ordinal) }
    DisposableEffect(Unit) { onDispose { drag.targets.clear(); drag.list = Rect.Zero } }
    Box(Modifier.fillMaxSize()) {
        HorizontalPager(
            pager,
            Modifier.fillMaxSize().onGloballyPositioned { drag.list = it.boundsInRoot() },
            userScrollEnabled = drag.card == null,
            beyondViewportPageCount = 1,
            key = { BoardColumn.entries[it].raw },
        ) { page ->
            val column = BoardColumn.entries[page]
            CardColumn(
                detail.cards(column), column,
                PaddingValues(start = 16.dp, end = 16.dp, top = top + TabsHeight + 6.dp, bottom = 24.dp + iosBottomInset),
                add, tile,
                notes = if (column == BoardColumn.Todo) detail.board.syncErrors else emptyList(),
            )
        }
        Box(Modifier.fillMaxWidth().padding(top = top).background(Theme.Surface.background).padding(horizontal = 16.dp, vertical = 6.dp)) {
            ColumnTabs(ui.column, detail.board.counts, drag) { c ->
                Haptics.selection()
                ui.column = c
                scope.launch { pager.animateScrollToPage(c.ordinal) }
            }
        }
    }
}

/** The column switcher: a segmented control whose segments carry their
 *  counts and take a dragged card. */
@Composable
private fun ColumnTabs(selected: BoardColumn, counts: BoardCounts, drag: BoardDrag, onSelect: (BoardColumn) -> Unit) {
    val dark = LocalDark.current
    var width by remember { mutableIntStateOf(0) }
    val density = LocalDensity.current
    // Each segment as wide as what it says ("In progress 2" outgrows "Done 1"),
    // so no label is cut on a phone.
    val weights = BoardColumn.entries.map { c ->
        val count = counts[c]
        me.yetone.alma.support.L10n.tr(c.title).length + 3f +
            (if (count > 0) "$count".length + 0.6f else 0f) + (if (c == BoardColumn.Doing && counts.needsYou > 0) 1f else 0f)
    }
    val total = weights.sum()
    val inner = with(density) { (width - 4.dp.roundToPx()).coerceAtLeast(0).toDp() }
    val i = selected.ordinal
    val x by androidx.compose.animation.core.animateDpAsState(inner * (weights.take(i).sum() / total), Motion.snappy(), label = "tab-x")
    val w by androidx.compose.animation.core.animateDpAsState(inner * (weights[i] / total), Motion.snappy(), label = "tab-w")
    Box(
        Modifier.fillMaxWidth().height(36.dp).clip(CircleShape).background(Theme.Palette.secondary)
            .onGloballyPositioned { width = it.size.width }.padding(2.dp),
    ) {
        Box(
            Modifier.offset(x = x).width(w).fillMaxHeight()
                .lift(if (dark) 0.dp else 3.dp, CircleShape)
                .clip(CircleShape).background(if (dark) Theme.P.pillHover.dark else Color.White),
        )
        Row(Modifier.fillMaxSize()) {
            BoardColumn.entries.forEachIndexed { at, c ->
                val hover = drag.hover == c && drag.moved
                val fill by animateColorAsState(if (hover) Theme.accent.copy(alpha = 0.28f) else Color.Transparent, tween(120), label = "drop")
                Row(
                    Modifier.weight(weights[at]).fillMaxHeight().clip(CircleShape).background(fill)
                        .onGloballyPositioned { drag.targets[c] = it.boundsInRoot() }
                        .clickable(remember { MutableInteractionSource() }, null) { if (c != selected) onSelect(c) }
                        .padding(horizontal = 3.dp),
                    horizontalArrangement = Arrangement.Center,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    T(c.title, IosFont.footnote.copy(fontWeight = if (c == selected) FontWeight.SemiBold else FontWeight.Medium), Sys.label, Modifier.weight(1f, fill = false), maxLines = 1)
                    val count = counts[c]
                    if (count > 0) {
                        Spacer(Modifier.width(4.dp))
                        Text("$count", color = Sys.secondaryLabel, style = IosFont.footnote.medium, maxLines = 1)
                    }
                    if (c == BoardColumn.Doing && counts.needsYou > 0) {
                        Spacer(Modifier.width(4.dp))
                        Box(Modifier.size(6.dp).clip(CircleShape).background(Theme.Status.waiting))
                    }
                }
            }
        }
    }
}

// MARK: Wide: the columns side by side

@Composable
private fun WideBoard(
    detail: BoardDetail,
    top: androidx.compose.ui.unit.Dp,
    drag: BoardDrag,
    add: () -> Unit,
    tile: @Composable (BoardCard, Modifier) -> Unit,
) {
    DisposableEffect(Unit) { onDispose { drag.targets.clear() } }
    Row(
        Modifier.fillMaxSize().padding(top = top + 6.dp, start = 12.dp, end = 12.dp, bottom = 12.dp + iosBottomInset),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        for (column in BoardColumn.entries) {
            val hover = drag.hover == column && drag.moved
            val fill by animateColorAsState(if (hover) Theme.accent.copy(alpha = 0.16f) else Sys.quaternaryFill, tween(120), label = "column")
            Column(
                Modifier.weight(1f).fillMaxHeight().clip(RoundedCornerShape(22.dp)).background(fill)
                    .onGloballyPositioned { drag.targets[column] = it.boundsInRoot() },
            ) {
                Row(Modifier.fillMaxWidth().height(48.dp).padding(start = 16.dp, end = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                    Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically) {
                        T(column.title, IosFont.subheadline.semibold, Theme.Text.primary, Modifier.weight(1f, fill = false), maxLines = 1)
                        Spacer(Modifier.width(6.dp))
                        Text("${detail.board.counts[column]}", color = Theme.Text.secondary, style = IosFont.subheadline, maxLines = 1)
                        if (column == BoardColumn.Doing && detail.board.counts.needsYou > 0) {
                            Spacer(Modifier.width(8.dp))
                            NeedsYouBadge(detail.board.counts.needsYou)
                        }
                    }
                    if (column == BoardColumn.Todo) {
                        Box(Modifier.size(36.dp).pressable { add() }, contentAlignment = Alignment.Center) {
                            Sym("plus", 15.dp, Theme.accent, contentDescription = "Add Card")
                        }
                    }
                }
                CardColumn(
                    detail.cards(column), column, PaddingValues(start = 10.dp, end = 10.dp, top = 0.dp, bottom = 12.dp), add, tile, quiet = true,
                    notes = if (column == BoardColumn.Todo) detail.board.syncErrors else emptyList(),
                )
            }
        }
    }
}

@Composable
private fun CardColumn(
    cards: List<BoardCard>,
    column: BoardColumn,
    padding: PaddingValues,
    add: () -> Unit,
    tile: @Composable (BoardCard, Modifier) -> Unit,
    /** Inside a wide column, whose header already says what it is. */
    quiet: Boolean = false,
    /** Why the board's issues or project didn't sync, above its To do cards. */
    notes: List<String> = emptyList(),
) {
    Box(Modifier.fillMaxSize()) {
        LazyColumn(
            Modifier.fillMaxSize(),
            contentPadding = padding,
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            notes.forEachIndexed { i, note -> item(key = "syncError$i") { IssuesErrorLine(note, Modifier.padding(horizontal = 4.dp)) } }
            items(cards, key = { it.id }) { card -> tile(card, Modifier.animateItem()) }
        }
        if (cards.isEmpty() && !quiet) {
            Column(
                Modifier.fillMaxSize().padding(padding),
                verticalArrangement = Arrangement.Center,
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                T(
                    when (column) {
                        BoardColumn.Todo -> "Nothing to do"
                        BoardColumn.Doing -> "Nothing in progress"
                        BoardColumn.Review -> "Nothing to review"
                        BoardColumn.Done -> "Nothing done yet"
                    },
                    IosFont.subheadline, Theme.Text.secondary,
                )
                if (column == BoardColumn.Todo) {
                    Spacer(Modifier.height(12.dp))
                    BorderedButton("Add Card") { add() }
                }
            }
        }
    }
}

// MARK: A card

private val CardRadius = 16.dp

@Composable
private fun CardTile(
    card: BoardCard,
    modifier: Modifier,
    dimmed: Boolean,
    drag: BoardDrag,
    onTap: () -> Unit,
    onDrop: () -> Unit,
    menu: Boolean,
    menuItems: () -> List<MenuItem>,
    dismissMenu: () -> Unit,
    lifted: Boolean,
) {
    val current by rememberUpdatedState(card)
    val drop by rememberUpdatedState(onDrop)
    val anchor = rememberContextMenuAnchor()
    val alpha by animateFloatAsState(if (dimmed) 0.35f else 1f, tween(150), label = "held")
    var bounds by remember { mutableStateOf(Rect.Zero) }
    val slop = with(LocalDensity.current) { 10.dp.toPx() }
    DisposableEffect(card.id) { onDispose { drag.rows.remove(card.id) } }
    Box(modifier) {
        CardFace(
            card,
            Modifier
                .contextMenuAnchor(anchor)
                .onGloballyPositioned { bounds = it.boundsInRoot(); drag.rows[card.id] = bounds }
                .graphicsLayer { this.alpha = alpha }
                .pointerInput(card.id) {
                    detectDragGesturesAfterLongPress(
                        onDragStart = { at ->
                            Haptics.impact(Haptics.Impact.Light)
                            drag.card = current
                            drag.grab = at
                            drag.start = bounds.topLeft + at
                            drag.pointer = drag.start
                            drag.width = bounds.width.roundToInt()
                            drag.moved = false
                        },
                        onDrag = { change, amount ->
                            change.consume()
                            drag.pointer += amount
                            if (!drag.moved && (drag.pointer - drag.start).getDistance() > slop) drag.moved = true
                            if (drag.moved) drag.hover = drag.targets.entries.firstOrNull { it.value.contains(drag.pointer) }?.key
                        },
                        onDragEnd = { drop() },
                        onDragCancel = { drag.card = null; drag.moved = false; drag.hover = null },
                    )
                }
                .pressable(scale = 0.98f, dim = 0.9f) { onTap() },
            lifted = lifted,
        )
    }
    IosContextMenu(
        menu, dismissMenu, menuItems(), anchor,
        inset = 0.dp, previewBackground = Color.Transparent, previewShape = RoundedCornerShape(CardRadius),
    ) { CardFace(card, Modifier.fillMaxSize(), lifted = lifted) }
}

@Composable
private fun cardFill(lifted: Boolean): Color =
    if (lifted && !LocalDark.current) Color.White else Theme.Surface.card

/** What a card shows: its title, the needs-you badge, its chat's state and
 *  turn, the reply it stopped on (Review), its task (not started), and the
 *  error that sent it back. */
@Composable
private fun CardFace(card: BoardCard, modifier: Modifier, lifted: Boolean) {
    val dark = LocalDark.current
    Column(
        modifier.fillMaxWidth().clip(RoundedCornerShape(CardRadius)).background(cardFill(lifted))
            .then(if (lifted && !dark) Modifier.border(0.5.dp, Sys.separator, RoundedCornerShape(CardRadius)) else Modifier)
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Raw(card.title.ifBlank { "Untitled" }, IosFont.callout.medium, Theme.Text.primary, Modifier.weight(1f), maxLines = 3)
            if (card.attachments.isNotEmpty()) FileCount(card.attachments.size)
            card.issue?.let { IssueLink(it, Modifier.padding(top = 2.dp)) }
        }
        val chat = card.chat
        if (chat != null) ChatLine(chat, card.needsYou) else if (card.needsYou) NeedsYouBadge(null)
        card.runSummary?.let { rs ->
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                val dotCol = when (rs.status) {
                    "running", "completed" -> if (LocalDark.current) Color(0xFF8DB19A) else Color(0xFF62846D)
                    "needs_you" -> Theme.Status.waiting
                    else -> Theme.Text.tertiary
                }
                Box(Modifier.size(6.dp).clip(CircleShape).background(dotCol))
                val metricPart = if (rs.metricName != null && rs.bestMetric != null) " · ${rs.metricName} ${rs.bestMetric}${rs.metricUnit.orEmpty()}" else ""
                Raw("${rs.keptCount}/${rs.totalAttempts} kept$metricPart", IosFont.caption, Theme.Text.secondary, maxLines = 1)
            }
        }
        val preview = when {
            card.column == BoardColumn.Review && card.lastReply != null -> card.lastReply
            chat == null && card.body.isNotBlank() -> card.body
            else -> null
        }
        // Markdown, kept to its words in a column (BoardText.kt, X: @JonahFu).
        if (preview != null) Raw(BoardText.plain(preview), IosFont.subheadline, Theme.Text.secondary, maxLines = 3)
        card.error?.let { e ->
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Sym("exclamationmark.triangle.fill", 12.dp, Sys.red, Modifier.padding(top = 3.dp))
                Raw(e, IosFont.footnote, Sys.red, maxLines = 3)
            }
        }
    }
}

/** "#123": the card's issue, opened in the browser. */
@Composable
private fun IssueLink(issue: CardIssue, modifier: Modifier = Modifier) {
    val uri = androidx.compose.ui.platform.LocalUriHandler.current
    Text(
        "#${issue.number}",
        modifier.then(if (issue.url.isBlank()) Modifier else Modifier.clickable { runCatching { uri.openUri(issue.url) } }),
        color = if (issue.closed) Theme.Text.tertiary else Theme.Text.secondary,
        style = IosFont.footnote.copy(fontFeatureSettings = "tnum"),
        maxLines = 1,
    )
}

/** Why the board's issues didn't sync: one quiet line, the fix in it. */
@Composable
private fun IssuesErrorLine(text: String, modifier: Modifier = Modifier) {
    Row(modifier, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        Sym("exclamationmark.triangle.fill", 11.dp, Theme.Text.tertiary, Modifier.padding(top = 3.dp))
        SelectionContainer(Modifier.weight(1f)) { Text(text, color = Theme.Text.secondary, style = IosFont.footnote, maxLines = 4, overflow = TextOverflow.Ellipsis) }
    }
}

/** A card sheet row that asks the computer for something ("Create Issue",
 *  "Add to Project"): a spinner while it works, the error under it. */
@Composable
private fun CardAction(title: String, symbol: String, cardId: String, last: Boolean, run: suspend () -> Unit) {
    val scope = rememberCoroutineScope()
    var busy by remember(cardId) { mutableStateOf(false) }
    var error by remember(cardId) { mutableStateOf<String?>(null) }
    IosRow(
        onClick = if (busy) null else ({
            busy = true
            error = null
            scope.launch {
                try {
                    run()
                    Haptics.notify(Haptics.Notify.Success)
                } catch (e: kotlinx.coroutines.CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    Haptics.notify(Haptics.Notify.Error)
                    error = ErrorText.of(e, e.toString())
                } finally {
                    busy = false
                }
            }
        }),
        separator = !last || error != null,
    ) {
        ActionLabel(title, symbol, Theme.accent)
        if (busy) Spinner(16.dp)
    }
    error?.let { e -> IosRow(separator = !last) { Raw(e, IosFont.footnote, Sys.red, Modifier.weight(1f)) } }
}

/** A paperclip and how many files the card holds. */
@Composable
private fun FileCount(n: Int) {
    val label = me.yetone.alma.support.L10n.tr("$n files")
    Row(
        Modifier.padding(top = 2.dp).semantics(mergeDescendants = true) { contentDescription = label },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        Sym("paperclip", 12.dp, Theme.Text.tertiary)
        Text("$n", color = Theme.Text.tertiary, style = IosFont.footnote, maxLines = 1)
    }
}

/** The chat's live state, then its current turn's title. */
@Composable
private fun ChatLine(chat: BoardChat, needsYou: Boolean) {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        AgentGlyph(chat.agent?.raw, Theme.Text.secondary, 12.dp)
        // Waiting on the user: the orange badge stands in for the dot.
        if (needsYou) NeedsYouBadge(null) else ChatStatusMark(chat.status)
        val label = chatLabel(chat.status, needsYou)
        if (label != null) T(label, IosFont.footnote.medium, chatColor(chat.status), maxLines = 1)
        val liveText = if (chat.status == BoardChatStatus.Working && chat.progress != null) chat.progress.line else chat.title
        liveText?.let { t ->
            if (label != null) T("·", IosFont.footnote, Theme.Text.tertiary)
            Raw(t, IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f, fill = false), maxLines = 1)
        }
    }
}

private fun chatLabel(s: BoardChatStatus, needsYou: Boolean): String? = when (s) {
    BoardChatStatus.Working -> "Working"
    // The badge already says it.
    BoardChatStatus.Blocked -> if (needsYou) null else "Waiting on you"
    BoardChatStatus.Done, BoardChatStatus.Idle -> "Stopped"
    BoardChatStatus.Gone -> "Chat closed"
    BoardChatStatus.Unknown -> null
}

@Composable
private fun chatColor(s: BoardChatStatus): Color = when (s) {
    BoardChatStatus.Blocked -> Theme.Status.waiting
    BoardChatStatus.Gone -> Theme.Text.tertiary
    else -> Theme.Text.secondary
}

@Composable
private fun ChatStatusMark(s: BoardChatStatus) {
    when (s) {
        BoardChatStatus.Working -> AgentWorkingIndicator(12.dp)
        BoardChatStatus.Blocked -> AgentStatusDot(AgentStatus.Blocked)
        BoardChatStatus.Done, BoardChatStatus.Idle -> AgentStatusDot(AgentStatus.Done)
        BoardChatStatus.Gone -> Box(Modifier.size(7.dp).border(1.dp, Theme.Text.tertiary, CircleShape))
        BoardChatStatus.Unknown -> {}
    }
}

/** Orange, filled: a chat on the board waits on the user. */
@Composable
private fun NeedsYouBadge(count: Int?) {
    Row(
        Modifier.clip(CircleShape).background(Theme.Status.waiting).padding(horizontal = 8.dp, vertical = 3.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Sym("hand.raised.fill", 10.dp, Color.White)
        T(if (count == null) "Needs you" else "$count", IosFont.caption.semibold, Color.White, maxLines = 1)
    }
}

/** User text, drawn as is: never looked up in the UI language's table. */
@Composable
private fun Raw(text: String, style: TextStyle, color: Color, modifier: Modifier = Modifier, maxLines: Int = Int.MAX_VALUE) =
    Text(text, modifier, color = color, style = style, maxLines = maxLines, overflow = TextOverflow.Ellipsis)

// MARK: - Sheets

/** The card sheet: edit its title and task, see its chat, and act on it —
 *  start it, open its chat, send it back with a note, accept it. */
@Composable
private fun CardSheet(
    card: BoardCard,
    board: Board?,
    snapshot: HerdrSnapshot,
    store: BoardStore,
    api: AlmaApi?,
    onDismiss: () -> Unit,
    save: (Map<String, Any?>) -> Unit,
    saveNow: suspend (Map<String, Any?>) -> Unit,
    move: (BoardColumn) -> Unit,
    start: () -> Unit,
    send: suspend (String) -> Unit,
    openChat: (String) -> Unit,
    delete: () -> Unit,
    /** Opens an issue from the card; null when the board's folder has no repo. */
    createIssue: (suspend () -> Unit)? = null,
    /** Puts the card in the board's project; null when there's none or it's in. */
    addToProject: (suspend () -> Unit)? = null,
) {
    val scope = rememberCoroutineScope()
    val uri = androidx.compose.ui.platform.LocalUriHandler.current
    var title by remember(card.id) { mutableStateOf(card.title) }
    var body by remember(card.id) { mutableStateOf(card.body) }
    var editingBody by remember(card.id) { mutableStateOf(card.body.isBlank()) }
    var focusBody by remember(card.id) { mutableStateOf(false) }
    var workspace by remember(card.id) { mutableStateOf(BoardModelRules.place(card.workspace, card.workspaceFolder)) }
    var cwd by remember(card.id) { mutableStateOf(card.cwd ?: "") }
    var agent by remember(card.id) { mutableStateOf(card.agent) }
    var model by remember(card.id) { mutableStateOf(card.model ?: "") }
    var effort by remember(card.id) { mutableStateOf(card.reasoningEffort ?: "") }
    var advanced by remember(card.id) { mutableStateOf(false) }
    var note by remember(card.id) { mutableStateOf("") }
    var sending by remember { mutableStateOf(false) }
    var sendError by remember { mutableStateOf<String?>(null) }
    val lightbox = remember { Lightbox() }
    lightbox.gallery = { card.attachments.filter { it.isImage }.map { BoardAttachment.route(card.id, it.id) } }

    // Where its agent would start: whose models to offer.
    val folder = BoardModelRules.folder(workspace, cwd, board, snapshot)

    fun changes(): Map<String, Any?> = buildMap<String, Any?> {
        if (title.trim() != card.title && title.isNotBlank()) put("title", title.trim())
        if (body != card.body) put("body", body)
        if (workspace != BoardModelRules.place(card.workspace, card.workspaceFolder)) putAll(BoardModelRules.fields(workspace))
        if (cwd.trim() != (card.cwd ?: "")) put("cwd", cwd.trim().ifEmpty { null })
        if (agent != card.agent) put("agent", agent?.raw)
        if (model.trim() != (card.model ?: "")) put("model", model.trim().ifEmpty { null })
        val ag = BoardModelRules.effectiveAgent(agent, board?.agent)
        val lv = keptEffort(effort, store?.launch(ag, folder), BoardModelRules.normalize(model) ?: BoardModelRules.inheritedModel(agent, board))
        if (lv != (card.reasoningEffort ?: "")) put("reasoningEffort", lv.ifEmpty { null })
    }

    suspend fun saveChanges() {
        changes().takeIf { it.isNotEmpty() }?.let { saveNow(it) }
    }

    fun close() {
        changes().takeIf { it.isNotEmpty() }?.let(save)
        onDismiss()
    }

    IosSheet({ close() }, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true, background = Theme.Surface.grouped) {
        NavBar(
            title = { NavTitle(card.column.title) },
            trailing = { NavTextButton("Done", weight = FontWeight.SemiBold) { close() } },
        )
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(top = 8.dp).iosBottomSafeArea().imePadding()) {
            IosSection {
                IosRow { FormField(title, { title = it }, "Title") }
                // Markdown, as the chat draws it; its source behind a pencil
                // (BoardText.kt, X: @JonahFu). No text opens on the field.
                IosRow(separator = false) {
                    if (editingBody) {
                        val focus = remember { FocusRequester() }
                        var had by remember { mutableStateOf(false) }
                        FormArea(
                            body, { body = it }, "What should the agent do?", minHeight = 88.dp,
                            Modifier.focusRequester(focus).onFocusChanged { f ->
                                // The field let go: back to the drawn text.
                                if (had && !f.isFocused && body.isNotBlank()) editingBody = false
                                had = f.isFocused
                            },
                        )
                        LaunchedEffect(focusBody) {
                            if (focusBody) { runCatching { focus.requestFocus() }; focusBody = false }
                        }
                    } else {
                        BoardCardText(body, Modifier.weight(1f)) { editingBody = true; focusBody = true }
                    }
                }
            }
            if (card.attachments.isNotEmpty()) CardFiles(card, api, lightbox)
            val chat = card.chat
            if (chat != null) {
                IosSection(header = "Chat") {
                    IosRow(separator = chat.title != null || card.openPane != null) {
                        Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            ChatStatusMark(chat.status)
                            T(
                                chatLabel(chat.status, false) ?: "Unknown", IosFont.body,
                                if (chat.status == BoardChatStatus.Blocked) Theme.Status.waiting else Theme.Text.primary, maxLines = 1,
                            )
                        }
                        chat.agent?.let { a ->
                            AgentGlyph(a.raw, Theme.Text.secondary, 14.dp)
                            Spacer(Modifier.width(6.dp))
                            T(a.title, IosFont.body, Theme.Text.secondary, maxLines = 1)
                        }
                    }
                    chat.title?.let { t ->
                        IosRow(separator = card.openPane != null) { Raw(t, IosFont.body, Theme.Text.secondary, Modifier.weight(1f), maxLines = 3) }
                    }
                    card.openPane?.let { pane ->
                        IosRow(onClick = { openChat(pane) }, separator = false) {
                            ActionLabel("Open Chat", "bubble.left", Theme.accent)
                            Disclosure()
                        }
                    }
                }
            }
            card.lastReply?.let { reply ->
                IosSection(header = "Last Reply") {
                    IosRow(separator = false) {
                        Box(Modifier.weight(1f)) { me.yetone.alma.markdown.MarkdownText(reply.trim()) }
                    }
                }
            }
            card.error?.let { e ->
                IosSection {
                    IosRow(separator = false) {
                        Sym("exclamationmark.triangle.fill", IosFont.body, Sys.red)
                        Spacer(Modifier.width(8.dp))
                        Raw(e, IosFont.body, Sys.red, Modifier.weight(1f))
                    }
                }
            }
            // What can happen next, by column.
            val canStart = card.column != BoardColumn.Done && (card.chat == null || card.chat.status == BoardChatStatus.Gone)
            if (card.column == BoardColumn.Review) {
                IosSection {
                    IosRow { FormArea(note, { note = it }, "Not yet: what's still missing?", minHeight = 44.dp) }
                    IosRow(
                        onClick = if (note.isBlank() || sending) null else ({
                            sending = true
                            sendError = null
                            scope.launch {
                                try {
                                    send(note.trim())
                                    note = ""
                                    Haptics.notify(Haptics.Notify.Success)
                                } catch (e: kotlinx.coroutines.CancellationException) {
                                    throw e
                                } catch (e: Throwable) {
                                    Haptics.notify(Haptics.Notify.Error)
                                    sendError = ErrorText.of(e, e.toString())
                                } finally {
                                    sending = false
                                }
                            }
                        }),
                        separator = sendError != null,
                    ) {
                        ActionLabel("Send Back", "arrow.uturn.backward", if (note.isBlank()) Sys.tertiaryLabel else Theme.accent)
                        if (sending) Spinner(16.dp)
                    }
                    sendError?.let { e -> IosRow(separator = false) { Raw(e, IosFont.footnote, Sys.red, Modifier.weight(1f)) } }
                }
                IosSection {
                    IosRow(onClick = { move(BoardColumn.Done); close() }, separator = false) {
                        ActionLabel("Accept", "checkmark.circle", Theme.Status.done)
                    }
                }
            }
            val issue = card.issue
            if (issue != null) {
                IosSection {
                    IosRow(onClick = if (issue.url.isBlank()) null else ({ runCatching { uri.openUri(issue.url) } }), separator = false) {
                        Raw("#${issue.number}", IosFont.body, if (issue.closed) Theme.Text.secondary else Theme.Text.primary)
                        Spacer(Modifier.width(10.dp))
                        Raw(issue.remote.repo, IosFont.body, Sys.secondaryLabel, Modifier.weight(1f), maxLines = 1)
                        Sym("arrow.up.right", IosFont.footnote, Sys.secondaryLabel)
                    }
                }
            }
            val canCreateIssue = issue == null && createIssue != null
            if (canCreateIssue || addToProject != null) {
                IosSection {
                    if (canCreateIssue) CardAction("Create Issue", "plus", card.id, last = addToProject == null) { saveChanges(); createIssue?.invoke() }
                    if (addToProject != null) CardAction("Add to Project", "plus.square", card.id, last = true) { saveChanges(); addToProject() }
                }
            }
            IosSection {
                if (canStart) {
                    IosRow(onClick = { start() }) { ActionLabel("Start", "arrow.right", Theme.accent) }
                }
                var picker by remember { mutableStateOf(false) }
                Box {
                    IosRow(onClick = { picker = true }, separator = false) {
                        T("Column", IosFont.body, Theme.Text.primary, Modifier.weight(1f))
                        T(card.column.title, IosFont.body, Sys.secondaryLabel, maxLines = 1)
                        Spacer(Modifier.width(6.dp))
                        Sym("chevron.up.chevron.down", IosFont.footnote, Sys.secondaryLabel)
                    }
                    IosMenu(
                        picker, { picker = false },
                        BoardColumn.entries.map { c -> MenuItem(c.title, columnSymbol(c), checked = c == card.column) { if (c != card.column) move(c) } },
                        offset = DpOffset((-12).dp, 48.dp),
                        alignment = Alignment.TopEnd,
                    )
                }
            }
            AdvancedSection(advanced, { advanced = !advanced }) {
                PlaceRows(workspace, { workspace = it }, cwd, { cwd = it }, snapshot)
                AgentPicker(agent, { next ->
                    val was = BoardModelRules.effectiveAgent(agent, board?.agent)
                    val now = BoardModelRules.effectiveAgent(next, board?.agent)
                    agent = next
                    if (was != now) { model = ""; effort = "" }
                })
                ModelRow(
                    agent = BoardModelRules.effectiveAgent(agent, board?.agent),
                    cwd = folder,
                    model = model,
                    onModel = { model = it },
                    inheritedModel = BoardModelRules.inheritedModel(agent, board),
                    store = store,
                    api = api,
                    last = store?.launch(BoardModelRules.effectiveAgent(agent, board?.agent), folder)
                        ?.canPickEffort(BoardModelRules.normalize(model) ?: BoardModelRules.inheritedModel(agent, board)) != true,
                )
                EffortRow(
                    catalog = store?.launch(BoardModelRules.effectiveAgent(agent, board?.agent), folder),
                    model = BoardModelRules.normalize(model) ?: BoardModelRules.inheritedModel(agent, board),
                    effort = effort,
                    onEffort = { effort = it },
                )
            }
            IosSection {
                IosRow(onClick = delete, separator = false) { ActionLabel("Delete Card", "trash", Theme.Text.destructive) }
            }
        }
    }
    val shown = lightbox.item
    FullScreenCover(shown != null, onDismiss = { lightbox.item = null }, darkTop = true, inPage = true) {
        if (shown != null) ImageLightboxView(shown, dismiss = { lightbox.item = null }, api = api)
    }
}

// MARK: A card's files

/** The card's files, read-only (they are added on the computer): images as
 *  thumbnails a tap opens full screen, other files as rows a tap downloads
 *  and opens in the app that views them. */
@Composable
private fun CardFiles(card: BoardCard, api: AlmaApi?, lightbox: Lightbox) {
    val images = card.attachments.filter { it.isImage }
    val files = card.attachments.filter { !it.isImage }
    IosSection(header = "Files") {
        if (images.isNotEmpty()) {
            Row(
                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(12.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                images.forEach { a -> key(a.id) { AttachmentThumb(card.id, a, api, lightbox) } }
            }
            if (files.isNotEmpty()) Box(Modifier.fillMaxWidth().padding(start = 16.dp).height(0.5.dp).background(Sys.separator))
        }
        files.forEachIndexed { i, a -> key(a.id) { AttachmentRow(card.id, a, api, separator = i < files.lastIndex) } }
    }
}

private val ThumbHeight = 104.dp

/** An image on the card at `?thumb=512`; the viewer then loads the file itself. */
@Composable
private fun AttachmentThumb(cardId: String, a: BoardAttachment, api: AlmaApi?, lightbox: Lightbox) {
    val url = BoardAttachment.route(cardId, a.id, thumb = 512)
    var image by remember(url) { mutableStateOf(ImageCache.cached(url)) }
    var failed by remember(url) { mutableStateOf(false) }
    LaunchedEffect(url, api) {
        if (image != null || api == null) return@LaunchedEffect
        image = ImageCache.image(url, api)
        failed = image == null
    }
    val img = image
    val aspect = img?.let { (it.width.toFloat() / it.height.coerceAtLeast(1)).coerceIn(0.6f, 1.8f) } ?: 1f
    Box(
        Modifier.height(ThumbHeight).aspectRatio(aspect)
            .clip(RoundedCornerShape(12.dp)).background(Theme.Surface.code)
            .semantics { contentDescription = a.name }
            .pressable(enabled = img != null) { img?.let { lightbox.show(it, BoardAttachment.route(cardId, a.id)) } },
        contentAlignment = Alignment.Center,
    ) {
        when {
            img != null -> Image(img.asImageBitmap(), null, Modifier.fillMaxSize(), contentScale = ContentScale.Crop)
            failed -> Sym("photo", 17.dp, Sys.tertiaryLabel)
            else -> Spinner()
        }
    }
}

/** A file that isn't an image: its kind's icon, name and size. A tap fetches
 *  it into the cache and hands it to the app that views it. */
@Composable
private fun AttachmentRow(cardId: String, a: BoardAttachment, api: AlmaApi?, separator: Boolean) {
    val name = a.name.ifBlank { "file" }
    val computer = LocalApp.current?.boards?.computer
    val file = rememberSentFile(BoardAttachment.route(cardId, a.id), "boards/$cardId/${a.id}/$name", computer) { api?.backend }
    IosRow(
        Modifier.semantics { contentDescription = name },
        onClick = file.tap,
        separator = separator,
        contentPadding = PaddingValues(horizontal = 16.dp, vertical = 10.dp),
    ) {
        Sym(me.yetone.alma.artifacts.FileKind.of(name, isDirectory = false).symbol, IosFont.title3, Theme.accent)
        Spacer(Modifier.width(12.dp))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            Text(name, color = Theme.Text.primary, style = IosFont.body, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            val note = file.note
            if (note != null && file.failed) T(note, IosFont.footnote, Sys.red, maxLines = 2)
            else Text(note ?: a.size, color = Theme.Text.secondary, style = IosFont.footnote, maxLines = 1)
        }
        if (file.busy) {
            Spacer(Modifier.width(8.dp))
            Spinner(16.dp)
        }
    }
}

@Composable
private fun RowScope.ActionLabel(title: String, symbol: String, tint: Color) {
    Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Sym(symbol, IosFont.body, tint)
        T(title, IosFont.body, tint, maxLines = 1)
    }
}

/** A new card: its title and task; where and with what it runs fold under
 *  Advanced (the board's own place, agent and model, unless set here). */
@Composable
private fun AddCardSheet(
    board: Board,
    snapshot: HerdrSnapshot,
    store: BoardStore,
    api: AlmaApi?,
    onDismiss: () -> Unit,
    add: suspend (Map<String, Any?>) -> Unit,
) {
    val scope = rememberCoroutineScope()
    var title by remember { mutableStateOf("") }
    var body by remember { mutableStateOf("") }
    var workspace by remember { mutableStateOf("") }
    var cwd by remember { mutableStateOf("") }
    var agent by remember { mutableStateOf<AgentKind?>(null) }
    var model by remember { mutableStateOf("") }
    var effort by remember { mutableStateOf("") }
    var advanced by remember { mutableStateOf(false) }
    var adding by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val focus = remember { FocusRequester() }
    LaunchedEffect(Unit) { runCatching { focus.requestFocus() } }

    // Where its agent would start: whose models to offer.
    val folder = BoardModelRules.folder(workspace, cwd, board, snapshot)

    fun submit() {
        if (title.isBlank() || adding) return
        adding = true
        error = null
        scope.launch {
            try {
                add(
                    buildMap<String, Any?> {
                        put("title", title.trim())
                        if (body.isNotBlank()) put("body", body.trim())
                        if (workspace.isNotBlank()) putAll(BoardModelRules.fields(workspace))
                        cwd.trim().takeIf { it.isNotEmpty() }?.let { put("cwd", it) }
                        agent?.let { put("agent", it.raw) }
                        BoardModelRules.normalize(model)?.let { put("model", it) }
                        val ag = BoardModelRules.effectiveAgent(agent, board.agent)
                        keptEffort(effort, store?.launch(ag, folder), BoardModelRules.normalize(model) ?: BoardModelRules.inheritedModel(agent, board))
                            .takeIf { it.isNotEmpty() }?.let { put("reasoningEffort", it) }
                    },
                )
                Haptics.notify(Haptics.Notify.Success)
                onDismiss()
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                error = ErrorText.of(e, e.toString())
            } finally {
                adding = false
            }
        }
    }

    IosSheet({ if (!adding) onDismiss() }, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true, background = Theme.Surface.grouped) {
        NavBar(
            title = { NavTitle("New Card") },
            leading = { NavTextButton("Cancel", enabled = !adding) { onDismiss() } },
            trailing = {
                if (adding) Box(Modifier.size(44.dp), contentAlignment = Alignment.Center) { Spinner() }
                else NavTextButton("Add", enabled = title.isNotBlank(), weight = FontWeight.SemiBold) { submit() }
            },
        )
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(top = 8.dp).iosBottomSafeArea().imePadding()) {
            IosSection {
                IosRow { FormField(title, { title = it }, "Title", Modifier.focusRequester(focus), ImeAction.Next) }
                IosRow(separator = false) { FormArea(body, { body = it }, "What should the agent do?", minHeight = 110.dp) }
            }
            AdvancedSection(advanced, { advanced = !advanced }) {
                PlaceRows(workspace, { workspace = it }, cwd, { cwd = it }, snapshot)
                AgentPicker(agent, { next ->
                    val was = BoardModelRules.effectiveAgent(agent, board.agent)
                    val now = BoardModelRules.effectiveAgent(next, board.agent)
                    agent = next
                    if (was != now) { model = ""; effort = "" }
                })
                ModelRow(
                    agent = BoardModelRules.effectiveAgent(agent, board.agent),
                    cwd = folder,
                    model = model,
                    onModel = { model = it },
                    inheritedModel = BoardModelRules.inheritedModel(agent, board),
                    store = store,
                    api = api,
                    last = store?.launch(BoardModelRules.effectiveAgent(agent, board.agent), folder)
                        ?.canPickEffort(BoardModelRules.normalize(model) ?: BoardModelRules.inheritedModel(agent, board)) != true,
                )
                EffortRow(
                    catalog = store?.launch(BoardModelRules.effectiveAgent(agent, board.agent), folder),
                    model = BoardModelRules.normalize(model) ?: BoardModelRules.inheritedModel(agent, board),
                    effort = effort,
                    onEffort = { effort = it },
                )
            }
            error?.let { e -> IosSection { IosRow(separator = false) { Raw(e, IosFont.body, Theme.Text.destructive, Modifier.weight(1f)) } } }
        }
    }
}

/** A board's settings, or a new board ([board] null): its name and where
 *  its chats open; the agent, auto-run and the personal agent fold under
 *  Advanced. */
@Composable
internal fun BoardSettingsSheet(
    board: Board?,
    snapshot: HerdrSnapshot,
    onDismiss: () -> Unit,
    save: suspend (Map<String, Any?>) -> Unit,
    delete: (suspend () -> Unit)? = null,
    advancedOpen: Boolean = false,
    /** The projects the board can sync with; null for a new board. */
    projects: (suspend () -> List<BoardProject>)? = null,
    store: BoardStore? = null,
    api: AlmaApi? = null,
) {
    val scope = rememberCoroutineScope()
    var name by remember { mutableStateOf(board?.name ?: "") }
    var workspace by remember { mutableStateOf(BoardModelRules.place(board?.workspace, board?.workspaceFolder)) }
    var cwd by remember { mutableStateOf(board?.cwd ?: "") }
    var agent by remember { mutableStateOf(board?.agent) }
    var model by remember { mutableStateOf(board?.model ?: "") }
    // Auto-run is a switch: on keeps the board's own count (5 unless it had
    // another), off is 0. A new board starts on, as the computer makes it.
    var autoRun by remember { mutableStateOf(board == null || board.parallel > 0) }
    // How many cards it keeps in progress at once, 1–20 (the computer's
    // range). With only the switch it was always five (Discord: lwaay).
    var parallel by remember { mutableIntStateOf(board?.parallel?.takeIf { it > 0 } ?: AutoRunCount) }
    var follow by remember { mutableStateOf(board?.follow ?: false) }
    // Keep the board in its project's .alma/boards.json (shared through git).
    var project by remember { mutableStateOf(board?.projectDir != null) }
    // Board issue sync (X: @JonahFu): only a board whose folder has a GitHub
    // or Gitea remote can sync; the label filter and closing on Done follow it.
    var issues by remember { mutableStateOf(board?.issues != null) }
    var issueLabel by remember { mutableStateOf(board?.issues?.label ?: "") }
    var closeIssues by remember { mutableStateOf(board?.issues?.close ?: true) }
    // Board project sync (X: @JonahFu): the project picked, saved with the rest.
    var projectLink by remember { mutableStateOf(board?.projectSync?.project) }
    var pickingProject by remember { mutableStateOf(false) }
    // Board Autopilot & deterministic verification
    var worktrees by remember { mutableStateOf(board?.worktrees ?: false) }
    var worktreeBase by remember { mutableStateOf(board?.worktreeBase ?: "") }
    var verifyGoal by remember { mutableStateOf(board?.verify?.goal ?: "") }
    var verifyCmd by remember { mutableStateOf(board?.verify?.command ?: "") }
    var autopilotOn by remember { mutableStateOf(board?.autopilot?.enabled ?: false) }
    var metricName by remember { mutableStateOf(board?.verify?.metric?.name ?: "") }
    var metricTarget by remember { mutableStateOf(board?.verify?.metric?.target?.toString() ?: "") }
    var keepOrRevert by remember { mutableStateOf(board?.autopilot?.keepOrRevert ?: false) }
    var reviewGate by remember { mutableStateOf(board?.verify?.reviewGateEnabled ?: false) }
    var tracksCount by remember { mutableIntStateOf((board?.autopilot?.tracksCount ?: 1).coerceIn(1, 8)) }
    var advanced by remember { mutableStateOf(advancedOpen) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    var confirmDelete by remember { mutableStateOf(false) }
    val focus = remember { FocusRequester() }
    LaunchedEffect(Unit) { if (board == null) runCatching { focus.requestFocus() } }

    fun work(block: suspend () -> Unit) {
        busy = true
        error = null
        scope.launch {
            try {
                block()
                Haptics.notify(Haptics.Notify.Success)
                onDismiss()
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                error = ErrorText.of(e, e.toString())
            } finally {
                busy = false
            }
        }
    }

    val hasPlace = workspace.isNotBlank() || cwd.isNotBlank()

    fun submit() {
        if (name.isBlank() || busy) return
        val fields = buildMap<String, Any?> {
            put("name", name.trim())
            putAll(BoardModelRules.fields(workspace))
            put("cwd", cwd.trim().ifEmpty { null })
            put("agent", agent?.raw)
            put("model", model.trim().ifEmpty { null })
            put("parallel", if (!autoRun) 0 else parallel.coerceIn(1, MaxParallel))
            put("follow", follow)
            put("worktrees", worktrees)
            if (worktreeBase.isNotBlank() || board != null) put("worktreeBase", worktreeBase.trim())
            val vGoal = verifyGoal.trim()
            val vCmd = verifyCmd.trim()
            val mName = metricName.trim()
            val mSpec = if (mName.isNotEmpty()) BoardMetricSpec(name = mName, target = metricTarget.trim().toDoubleOrNull()) else null
            if (vGoal.isNotEmpty() || vCmd.isNotEmpty() || reviewGate || mSpec != null) {
                put("verify", BoardVerifySpec(goal = vGoal, command = vCmd, metric = mSpec, reviewGateEnabled = reviewGate).toMap())
            } else if (board?.verify != null) {
                put("verify", null)
            }
            if (autopilotOn || board?.autopilot != null) {
                put("autopilot", BoardAutopilotPolicy(enabled = autopilotOn, keepOrRevert = if (keepOrRevert) true else null, tracksCount = tracksCount).toMap())
            }
            // The server finds the folder; send it only when it means something:
            // on for a new board, changed for an existing one.
            if (hasPlace && (if (board == null) project else project != (board.projectDir != null))) put("project", project)
            issuesChange(board, issues, issueLabel, closeIssues)?.let { put("issues", it) }
            projectSyncChange(board, projectLink)?.let { put("projectSync", it) }
        }
        work { save(if (board == null) fields.filterValues { it != null } else fields) }
    }

    IosSheet({ if (!busy) onDismiss() }, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true, background = Theme.Surface.grouped) {
        NavBar(
            title = { NavTitle(if (board == null) "New Board" else "Board Settings") },
            leading = { NavTextButton("Cancel", enabled = !busy) { onDismiss() } },
            trailing = {
                if (busy) Box(Modifier.size(44.dp), contentAlignment = Alignment.Center) { Spinner() }
                else NavTextButton(if (board == null) "Create" else "Save", enabled = name.isNotBlank(), weight = FontWeight.SemiBold) { submit() }
            },
        )
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(top = 8.dp).iosBottomSafeArea().imePadding()) {
            IosSection {
                IosRow(separator = false) { FormField(name, { name = it }, "Name", Modifier.focusRequester(focus), ImeAction.Done) }
            }
            IosSection {
                PlaceRows(workspace, { workspace = it }, cwd, { cwd = it }, snapshot, last = true)
            }
            AdvancedSection(advanced, { advanced = !advanced }) {
                AgentPicker(agent, { next ->
                    if (next != agent) model = ""
                    agent = next
                })
                ModelRow(
                    agent = agent?.raw ?: "",
                    cwd = BoardModelRules.folder(workspace, cwd, null, snapshot),
                    model = model,
                    onModel = { model = it },
                    store = store,
                    api = api,
                )
                IosRow {
                    T("Auto-run To do", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                    Spacer(Modifier.width(10.dp))
                    IosToggle(autoRun, { autoRun = it })
                }
                if (autoRun) {
                    IosRow {
                        T("At once", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                        Raw("$parallel", IosFont.body.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary)
                        Spacer(Modifier.width(10.dp))
                        CountStepper(parallel, 1, MaxParallel) { parallel = it }
                    }
                }
                val remote = board?.issueRemote
                val issuesError = board?.issuesError
                val projectRow = board?.canSyncProject == true
                IosRow(separator = true) {
                    T("Personal agent follows", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                    Spacer(Modifier.width(10.dp))
                    IosToggle(follow, { follow = it })
                }
                IosRow(separator = true) {
                    T("A Git worktree for each card", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                    Spacer(Modifier.width(10.dp))
                    IosToggle(worktrees, { worktrees = it })
                }
                if (worktrees) {
                    IosRow(separator = true) {
                        T("Base ref", IosFont.body, Theme.Text.primary)
                        Spacer(Modifier.width(16.dp))
                        FormField(worktreeBase, { worktreeBase = it }, "origin/main", monospaced = true)
                    }
                }
                IosRow(separator = autopilotOn || hasPlace || remote != null || projectRow) {
                    T("Autopilot (AI auto-verifies)", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                    Spacer(Modifier.width(10.dp))
                    IosToggle(autopilotOn, { autopilotOn = it })
                }
                if (autopilotOn) {
                    IosRow(separator = true) {
                        T("Keep improvements, undo regressions", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                        Spacer(Modifier.width(10.dp))
                        IosToggle(keepOrRevert, { keepOrRevert = it })
                    }
                    IosRow(separator = true) {
                        T("Independent code review", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                        Spacer(Modifier.width(10.dp))
                        IosToggle(reviewGate, { reviewGate = it })
                    }
                    IosRow(separator = true) {
                        T("Parallel branches", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                        Raw("$tracksCount", IosFont.body.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary)
                        Spacer(Modifier.width(10.dp))
                        CountStepper(tracksCount, 1, 8) { tracksCount = it }
                    }
                    IosRow(separator = true) {
                        T("Criteria", IosFont.body, Theme.Text.primary)
                        Spacer(Modifier.width(16.dp))
                        FormField(verifyGoal, { verifyGoal = it }, "Describe what counts as passing")
                    }
                    IosRow(separator = verifyCmd.isNotBlank() || hasPlace || remote != null || projectRow) {
                        T("Verify", IosFont.body, Theme.Text.primary)
                        Spacer(Modifier.width(16.dp))
                        FormField(verifyCmd, { verifyCmd = it }, "Auto (AI)", monospaced = true)
                    }
                    if (verifyCmd.isNotBlank()) {
                        IosRow(separator = metricName.isNotBlank() || hasPlace || remote != null || projectRow) {
                            T("Metric", IosFont.body, Theme.Text.primary)
                            Spacer(Modifier.width(16.dp))
                            FormField(metricName, { metricName = it }, "p99_ms / ns/op", monospaced = true)
                        }
                        if (metricName.isNotBlank()) {
                            IosRow(separator = hasPlace || remote != null || projectRow) {
                                T("Target", IosFont.body, Theme.Text.primary)
                                Spacer(Modifier.width(16.dp))
                                FormField(metricTarget, { metricTarget = it }, "40", monospaced = true)
                            }
                        }
                    }
                }
                if (hasPlace) {
                    IosRow(separator = remote != null || projectRow) {
                        T("Store in project", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                        Spacer(Modifier.width(10.dp))
                        IosToggle(project, { project = it })
                    }
                }
                if (remote != null) {
                    IosRow(separator = issues || issuesError != null || projectRow) {
                        T("Sync issues", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                        Spacer(Modifier.width(10.dp))
                        IosToggle(issues, { issues = it })
                    }
                    if (issues) {
                        IosRow {
                            T("Label", IosFont.body, Theme.Text.primary)
                            Spacer(Modifier.width(16.dp))
                            FormField(issueLabel, { issueLabel = it }, "All", monospaced = true)
                        }
                        IosRow(separator = issuesError != null || projectRow) {
                            T("Close issues when done", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                            Spacer(Modifier.width(10.dp))
                            IosToggle(closeIssues, { closeIssues = it })
                        }
                    }
                    issuesError?.let { e -> IosRow(separator = projectRow) { IssuesErrorLine(e, Modifier.weight(1f)) } }
                }
                if (projectRow) {
                    val projectError = board?.projectSyncError
                    IosRow(onClick = if (projects == null) null else ({ pickingProject = true }), separator = projectError != null) {
                        T("Sync with Project", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                        Spacer(Modifier.width(10.dp))
                        val link = projectLink
                        if (link == null) T("Off", IosFont.body, Sys.secondaryLabel, maxLines = 1)
                        else Raw(link.title.ifBlank { link.ref }, IosFont.body, Sys.secondaryLabel, Modifier.widthIn(max = 180.dp), maxLines = 1)
                        Spacer(Modifier.width(6.dp))
                        Sym("chevron.right", IosFont.footnote, Sys.tertiaryLabel)
                    }
                    projectError?.let { e -> IosRow(separator = false) { IssuesErrorLine(e, Modifier.weight(1f)) } }
                }
            }
            error?.let { e -> IosSection { IosRow(separator = false) { Raw(e, IosFont.body, Theme.Text.destructive, Modifier.weight(1f)) } } }
            if (board != null && delete != null) {
                IosSection {
                    IosRow(onClick = { confirmDelete = true }, separator = false) { ActionLabel("Delete Board", "trash", Theme.Text.destructive) }
                }
            }
        }
    }
    if (pickingProject && projects != null) {
        ProjectPickerSheet(projectLink, projects, onDismiss = { pickingProject = false }) { projectLink = it }
    }
    if (confirmDelete && delete != null) {
        IosAlert(
            "Delete this board?", "Its cards go too. Their chats stay open.",
            listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton("Delete", AlertButton.Role.Destructive) { work { delete() } },
            ),
            onDismiss = { confirmDelete = false },
        )
    }
}

/** The `issues` value a board's PATCH carries for the switch, label and
 *  close-on-Done as set, or null when they're as the board has them. */
internal fun issuesChange(board: Board?, on: Boolean, label: String, close: Boolean): Any? {
    if (board?.issueRemote == null) return null
    val was = board.issues
    if (!on) return if (was != null) false else null
    if (was != null && (was.label ?: "") == label.trim() && was.close == close) return null
    return BoardIssues.patch(label, close)
}

/** The `projectSync` value a board's PATCH carries for the project picked:
 *  its link, false to unlink, or null when it's the one the board has. */
internal fun projectSyncChange(board: Board?, pick: BoardProject?): Any? {
    if (board?.canSyncProject != true) return null
    val was = board.projectSync
    if (pick == null) return if (was != null) false else null
    if (pick.isLinked(was)) return null
    return pick.patch
}

/** Board project sync (X: @JonahFu): the projects the board's owner has,
 *  Off first, a check on the one picked. Picking closes it; Save links it. */
@Composable
private fun ProjectPickerSheet(
    linked: BoardProject?,
    load: suspend () -> List<BoardProject>,
    onDismiss: () -> Unit,
    pick: (BoardProject?) -> Unit,
) {
    var list by remember { mutableStateOf<List<BoardProject>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(Unit) {
        try {
            list = load()
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Throwable) {
            error = ErrorText.of(e, e.toString())
        }
    }
    // The linked one stays listed even when the owner's list leaves it out.
    val loaded = list.orEmpty()
    val shown = if (linked != null && loaded.none { it.ref.equals(linked.ref, ignoreCase = true) }) listOf(linked) + loaded else loaded
    // What follows the projects: a spinner, the error, or "No projects".
    val loading = list == null && error == null
    val empty = list != null && shown.isEmpty()
    val tail = loading || error != null || empty

    @Composable
    fun Choice(p: BoardProject?, last: Boolean) {
        val checked = if (p == null) linked == null else linked?.ref.equals(p.ref, ignoreCase = true)
        IosRow(onClick = { Haptics.selection(); pick(p); onDismiss() }, separator = !last) {
            if (p == null) T("Off", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
            else Column(Modifier.weight(1f)) {
                Raw(p.title.ifBlank { p.ref }, IosFont.body, if (p.closed) Theme.Text.secondary else Theme.Text.primary, maxLines = 2)
                Raw(p.ref, IosFont.footnote, Sys.secondaryLabel, maxLines = 1)
            }
            Spacer(Modifier.width(SettingsGrid.checkGapX))
            Sym("checkmark", IosFont.body.semibold, Theme.accent, Modifier.alpha(if (checked) 1f else 0f))
        }
    }

    IosSheet(onDismiss, background = Theme.Surface.grouped, medium = true) {
        NavBar(
            title = { NavTitle("Sync with Project") },
            leading = { NavTextButton("Cancel") { onDismiss() } },
        )
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(top = 8.dp).iosBottomSafeArea()) {
            IosSection {
                Choice(null, last = shown.isEmpty() && !tail)
                shown.forEachIndexed { i, p -> Choice(p, last = i == shown.lastIndex && !tail) }
                val e = error
                when {
                    loading -> IosRow(separator = false) { Box(Modifier.weight(1f), contentAlignment = Alignment.Center) { Spinner() } }
                    e != null -> IosRow(separator = false) { IssuesErrorLine(e, Modifier.weight(1f)) }
                    empty -> IosRow(separator = false) { T("No projects", IosFont.body, Sys.secondaryLabel, Modifier.weight(1f), maxLines = 1) }
                }
            }
        }
    }
}

/** How many cards auto-run keeps in progress when it is switched on: the
 *  computer's own default for a new board. */
private const val AutoRunCount = 5

/** The most cards auto-run may keep in progress (the computer's cap). */
private const val MaxParallel = 20

/** UIStepper: a grey capsule, − and + split by a hairline. */
@Composable
private fun CountStepper(value: Int, min: Int, max: Int, set: (Int) -> Unit) {
    Row(
        Modifier.height(32.dp).clip(RoundedCornerShape(9.dp)).background(Sys.tertiaryFill),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        @Composable
        fun Half(sym: String, label: String, enabled: Boolean, onClick: () -> Unit) {
            Box(
                Modifier.width(46.dp).fillMaxHeight().pressable(enabled = enabled) { Haptics.selection(); onClick() }
                    .semantics { contentDescription = label },
                contentAlignment = Alignment.Center,
            ) { Sym(sym, 15.dp, if (enabled) Theme.Text.primary else Sys.tertiaryLabel) }
        }
        Half("minus", "Fewer", value > min) { set(value - 1) }
        Box(Modifier.width(1.dp).height(18.dp).background(Sys.secondaryFill))
        Half("plus", "More", value < max) { set(value + 1) }
    }
}

/** A collapsed "Advanced" row that opens onto the rarely changed fields. */
@Composable
internal fun AdvancedSection(open: Boolean, toggle: () -> Unit, title: String = "Advanced", content: @Composable ColumnScope.() -> Unit) {
    val turn by animateFloatAsState(if (open) 90f else 0f, tween(200, easing = Motion.move), label = "chevron")
    IosSection {
        IosRow(onClick = toggle, separator = open) {
            T(title, IosFont.body, Theme.Text.primary, Modifier.weight(1f))
            Sym("chevron.right", IosFont.footnote.semibold, Sys.tertiaryLabel, Modifier.graphicsLayer { rotationZ = turn })
        }
        AnimatedVisibility(
            open,
            enter = expandVertically(tween(220, easing = Motion.enter)) + fadeIn(tween(180)),
            exit = shrinkVertically(tween(160, easing = Motion.enter)) + fadeOut(tween(100)),
        ) { Column { content() } }
    }
}

/** Where chats open: a herdr workspace (picked from the computer's, as
 *  [BoardModelRules.place]) and a folder. Either may be left empty. */
@Composable
private fun PlaceRows(
    workspace: String,
    onWorkspace: (String) -> Unit,
    cwd: String,
    onCwd: (String) -> Unit,
    snapshot: HerdrSnapshot,
    last: Boolean = false,
) {
    var picker by remember { mutableStateOf(false) }
    val places = remember(snapshot) { BoardModelRules.places(snapshot) }
    val now = BoardModelRules.placeNow(workspace, snapshot)
    Box {
        IosRow(onClick = { picker = true }) {
            T("Workspace", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
            if (now.isEmpty()) T("Default", IosFont.body, Sys.secondaryLabel, maxLines = 1)
            else Raw(places.firstOrNull { it.first == now }?.second ?: BoardModelRules.split(now).first, IosFont.body, Sys.secondaryLabel, maxLines = 1)
            Spacer(Modifier.width(6.dp))
            Sym("chevron.up.chevron.down", IosFont.footnote, Sys.secondaryLabel)
        }
        IosMenu(
            picker, { picker = false },
            buildList {
                add(MenuItem("Default", checked = now.isEmpty()) { onWorkspace("") })
                for ((id, title) in places) add(MenuItem(title, checked = id == now) { onWorkspace(id) })
                if (now.isNotEmpty() && places.none { it.first == now }) add(MenuItem(BoardModelRules.split(now).first, checked = true) {})
            },
            offset = DpOffset((-12).dp, 48.dp),
            alignment = Alignment.TopEnd,
        )
    }
    IosRow(separator = !last) {
        T("Folder", IosFont.body, Theme.Text.primary)
        Spacer(Modifier.width(16.dp))
        FormField(cwd, onCwd, "~/code/app", monospaced = true)
    }
}

@Composable
private fun AgentPicker(agent: AgentKind?, onChange: (AgentKind?) -> Unit, last: Boolean = false) {
    var picker by remember { mutableStateOf(false) }
    Box {
        IosRow(onClick = { picker = true }, separator = !last) {
            T("Agent", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
            T(agent?.title ?: "Default", IosFont.body, Sys.secondaryLabel, maxLines = 1)
            Spacer(Modifier.width(6.dp))
            Sym("chevron.up.chevron.down", IosFont.footnote, Sys.secondaryLabel)
        }
        IosMenu(
            picker, { picker = false },
            listOf(MenuItem("Default", checked = agent == null) { onChange(null) }) +
                BoardAgents.map { k -> MenuItem(k.title, checked = agent == k, icon = { AgentMenuMark(k) }) { onChange(k) } },
            offset = DpOffset((-12).dp, 48.dp),
            alignment = Alignment.TopEnd,
        )
    }
}

/** [effort] while the agent and [model] take it; "" once [catalog] says
 *  they don't (it stays while the catalog is unknown). */
internal fun keptEffort(effort: String, catalog: AgentLaunchCatalog?, model: String?): String =
    if (effort.isEmpty() || catalog == null || catalog.canPickEffort(model) && effort in catalog.efforts(model)) effort else ""

/** The thinking level a card's agent starts on: Default is the agent's or
 *  model's own. Offers the levels the effective model takes and hides while
 *  it takes none (desktop: bdEffortField; Discord: Taichi94). Always the
 *  section's last row. */
@Composable
private fun EffortRow(catalog: AgentLaunchCatalog?, model: String?, effort: String, onEffort: (String) -> Unit) {
    LaunchedEffect(catalog, model) {
        val kept = keptEffort(effort, catalog, model)
        if (kept != effort) onEffort(kept)
    }
    if (catalog == null || !catalog.canPickEffort(model)) return
    val levels = catalog.efforts(model).let { if (effort.isNotEmpty() && effort !in it) it + effort else it }
    var picker by remember { mutableStateOf(false) }
    Box {
        IosRow(onClick = { picker = true }, separator = false) {
            T("Thinking effort", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
            Raw(if (effort.isEmpty()) L10n.tr("Default") else effortLabel(effort), IosFont.body, Sys.secondaryLabel, maxLines = 1)
            Spacer(Modifier.width(6.dp))
            Sym("chevron.up.chevron.down", IosFont.footnote, Sys.secondaryLabel)
        }
        IosMenu(
            picker, { picker = false },
            listOf(MenuItem("Default", checked = effort.isEmpty()) { onEffort("") }) +
                levels.map { lv -> MenuItem(effortLabel(lv), checked = effort == lv) { onEffort(lv) } },
            offset = DpOffset((-12).dp, 48.dp),
            alignment = Alignment.TopEnd,
        )
    }
}

/** The model a board or card starts its agent on (`--model`): empty uses the
 *  board's model (on a card running the board's agent) or the agent's own
 *  default. Prefetches `GET /api/herdr/models?agent=` so the row resolves
 *  labels and the picker opens immediately. */
@Composable
private fun ModelRow(
    agent: String,
    /** The folder it would start in, "" when unknown. */
    cwd: String,
    model: String,
    onModel: (String) -> Unit,
    inheritedModel: String? = null,
    inheritLabel: String = "Default",
    store: BoardStore? = null,
    api: AlmaApi? = null,
    last: Boolean = false,
) {
    var picking by remember { mutableStateOf(false) }
    val catalog = store?.launch(agent, cwd)
    LaunchedEffect(agent, cwd, store, api) {
        // A folder being typed: ask for the one it settles on.
        if (cwd.isNotEmpty() && store?.launch(agent, cwd) == null) delay(350)
        store?.loadModels(agent, api, cwd)
    }
    val summary = BoardModelRules.displayName(model, inheritedModel, L10n.tr(inheritLabel), catalog)
    IosRow(onClick = { picking = true }, separator = !last) {
        T("Model", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
        Spacer(Modifier.width(10.dp))
        Raw(summary, IosFont.body, Sys.secondaryLabel, Modifier.widthIn(max = 200.dp), maxLines = 1)
        Spacer(Modifier.width(6.dp))
        Sym("chevron.right", IosFont.footnote, Sys.tertiaryLabel)
    }
    if (picking) {
        BoardModelPickerSheet(
            agent = agent,
            cwd = cwd,
            selection = model,
            inheritedModel = inheritedModel,
            inheritLabel = inheritLabel,
            store = store,
            api = api,
            onDismiss = { picking = false },
            onSelect = { onModel(it) },
        )
    }
}

/** Searchable list of models returned by `GET /api/herdr/models?agent=`, plus
 *  a default option and custom model ID entry (for unlisted models or hosts
 *  without a model catalog). */
@Composable
private fun BoardModelPickerSheet(
    agent: String,
    cwd: String,
    selection: String,
    inheritedModel: String?,
    inheritLabel: String,
    store: BoardStore?,
    api: AlmaApi?,
    onDismiss: () -> Unit,
    onSelect: (String) -> Unit,
) {
    var loading by remember(agent, cwd) { mutableStateOf(store != null && api != null && store.launch(agent, cwd) == null) }
    var query by remember { mutableStateOf("") }
    var typing by remember { mutableStateOf(false) }
    var typed by remember { mutableStateOf("") }
    LaunchedEffect(agent, cwd, store, api) {
        if (store == null || api == null || store.launch(agent, cwd) != null) {
            loading = false
            return@LaunchedEffect
        }
        loading = true
        try {
            store.loadModels(agent, api, cwd)
        } finally {
            loading = false
        }
    }
    val catalog = store?.launch(agent, cwd)
    val searchable = catalog != null && (catalog.models.size > 12 || catalog.sections().size > 1)
    val sections = remember(catalog, query) { catalog?.sections(query) ?: emptyList() }
    val picked = BoardModelRules.normalize(selection)
    val checkedId = picked?.let { catalog?.listed(it)?.id }
    val q = query.trim()
    val typedId = q.takeIf { it.isNotEmpty() && catalog?.model(it) == null && BoardModelRules.validModel(it) }
    val choose: (String) -> Unit = { value ->
        Haptics.selection()
        onSelect(value)
        onDismiss()
    }

    IosSheet(onDismiss = onDismiss, background = Theme.Surface.background, medium = !searchable) {
        Box(Modifier.fillMaxWidth().padding(top = 2.dp).height(44.dp).padding(horizontal = 16.dp)) {
            Box(Modifier.align(Alignment.Center).padding(horizontal = 48.dp)) { NavTitle("Model") }
            Box(Modifier.align(Alignment.CenterStart)) { NavCircleButton("xmark", "Close") { onDismiss() } }
        }
        if (searchable) {
            SearchField(query, { query = it }, "Search models", Modifier.padding(horizontal = 16.dp, vertical = 6.dp))
        }
        val navBottom = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
        LazyColumn(Modifier.fillMaxWidth().weight(1f, fill = false), contentPadding = PaddingValues(top = 4.dp, bottom = navBottom + 16.dp)) {
            if (q.isEmpty()) {
                item("default") {
                    BoardModelRow(
                        title = BoardModelRules.defaultRowLabel(inheritedModel, L10n.tr(inheritLabel), catalog),
                        id = null,
                        description = null,
                        checked = picked == null,
                    ) { choose("") }
                }
                if (picked != null && checkedId == null) {
                    val name = HerdrAgentSettings.displayName(picked)
                    item("picked") {
                        BoardModelRow(
                            title = name,
                            id = picked.takeIf { it != name },
                            description = null,
                            checked = true,
                            mono = name == picked,
                        ) { onDismiss() }
                    }
                }
            }
            if (loading && (catalog == null || catalog.models.isEmpty())) {
                item("loading") {
                    Box(Modifier.fillMaxWidth().padding(vertical = 20.dp), contentAlignment = Alignment.Center) { Spinner() }
                }
            }
            if (q.isNotEmpty() && sections.isEmpty() && typedId == null) {
                item("empty") {
                    T("No results", IosFont.subheadline, Theme.Text.secondary, Modifier.fillMaxWidth().padding(24.dp), align = TextAlign.Center)
                }
            }
            sections.forEach { (group, models) ->
                if (group != null) {
                    item("h:$group") {
                        Raw(
                            group, IosFont.footnote.weight(FontWeight.Medium), Theme.Text.secondary,
                            Modifier.padding(start = 22.dp, end = 22.dp, top = 14.dp, bottom = 6.dp), maxLines = 1,
                        )
                    }
                }
                items(models, key = { (group ?: "") + "/" + it.id }) { m ->
                    BoardModelRow(
                        title = m.title,
                        id = m.id.takeIf { it != m.title },
                        description = m.description,
                        checked = m.id == checkedId || m.id == picked,
                    ) { choose(m.id) }
                }
            }
            if (typedId != null) {
                item("typed") {
                    BoardModelRow("${L10n.tr("Use")} “$typedId”", null, null, checked = false) { choose(typedId) }
                }
            } else if (!searchable) {
                item("custom") {
                    BoardModelRow(L10n.tr("Custom model…"), null, null, checked = false) {
                        typed = if (checkedId == null) picked ?: "" else ""
                        typing = true
                    }
                }
            }
        }
    }
    if (typing) {
        val id = BoardModelRules.normalize(typed)?.takeIf { BoardModelRules.validModel(it) }
        IosAlert(
            title = "Custom model",
            buttons = listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton("Use") { if (id != null) choose(id) },
            ),
            onDismiss = { typing = false },
            field = AlertField("Model ID", typed, { typed = it }, autocap = false),
        )
    }
}

@Composable
private fun BoardModelRow(title: String, id: String?, description: String?, checked: Boolean, mono: Boolean = false, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().pressableRow(onClick = onClick).heightIn(min = 48.dp).padding(horizontal = 22.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Raw(title, if (mono) IosFont.body.monospaced else IosFont.body, Theme.Text.primary, maxLines = 1)
            if (id != null) Raw(id, IosFont.caption.monospaced, Theme.Text.tertiary, maxLines = 1)
            if (description != null) Raw(description, IosFont.footnote, Theme.Text.secondary, maxLines = 2)
        }
        Sym("checkmark", IosFont.body.semibold, Theme.accent, Modifier.alpha(if (checked) 1f else 0f))
    }
}

/** A `TextField(axis: .vertical)`: grows with its text, a grey prompt. */
@Composable
private fun RowScope.FormArea(
    value: String, onChange: (String) -> Unit, prompt: String, minHeight: androidx.compose.ui.unit.Dp, modifier: Modifier = Modifier,
) {
    val style = IosFont.body.copy(color = Theme.Text.primary)
    BasicTextField(
        value, onChange, Modifier.weight(1f).heightIn(min = minHeight).then(modifier),
        textStyle = style,
        cursorBrush = SolidColor(Theme.accent),
        keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
        decorationBox = { inner ->
            Box {
                if (value.isEmpty()) T(prompt, style, Sys.tertiaryLabel)
                inner()
            }
        },
    )
}
