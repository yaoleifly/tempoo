// Full-screen landscape viewer for Markdown tables in Alma Chat and Herdr
// Agent chats. Port of ios-native's Markdown/MarkdownTableFullscreen.swift.
//
// Each inline table wears a compact header bar with a top-right maximize
// button; tapping it opens the table full screen and turns a phone sideways
// (even when Portrait Rotation Lock is on), then restores the previous
// orientation cleanly on dismissal (Close button, system Back, or dispose).
//
// Hosted at RootView rather than inside an inline LazyColumn row: rotating to
// landscape halves the chat viewport height and can recycle the row beneath,
// which would otherwise dispose a row-owned Dialog and snap back to portrait.

package me.yetone.alma.markdown

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandHorizontally
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.shrinkHorizontally
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.DisableSelection
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.platform.LocalFontFamilyResolver
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.material3.LocalContentColor
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.agents.LocalHerdrComputer
import me.yetone.alma.design.FullScreenCover
import me.yetone.alma.design.Hairline
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosMenu
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n
import me.yetone.alma.support.OrientationLock
import me.yetone.alma.support.sharedStateOf
import org.commonmark.ext.gfm.strikethrough.Strikethrough
import org.commonmark.ext.gfm.tables.TableBlock
import org.commonmark.ext.gfm.tables.TableCell
import org.commonmark.ext.gfm.tables.TableRow
import org.commonmark.node.Code
import org.commonmark.node.Emphasis
import org.commonmark.node.HardLineBreak
import org.commonmark.node.HtmlInline
import org.commonmark.node.Image
import org.commonmark.node.Link
import org.commonmark.node.Node
import org.commonmark.node.SoftLineBreak
import org.commonmark.node.StrongEmphasis
import org.commonmark.node.Text
import java.util.UUID

// MARK: - Table Extraction & Export Helpers

/**
 * Columns whose words need more than there is [room] for: the widest give way
 * first, down to one width they share, until the table fits. None gets
 * narrower than [least]; a table that needs more even then scrolls sideways.
 * Cells had one line each before, so a sentence in a cell made the table many
 * screens wide (Discord: 许浩然).
 */
internal fun fitTableColumns(widths: IntArray, room: Int, least: Int) {
    if (room <= 0 || widths.sum() <= room) return
    val sorted = widths.sorted()
    var left = room
    var cap = least
    for (i in sorted.indices) {
        val share = left / (sorted.size - i)
        if (sorted[i] > share) {
            cap = maxOf(least, share)
            break
        }
        left -= sorted[i]
    }
    for (c in widths.indices) widths[c] = minOf(widths[c], cap)
}

internal fun extractTableRows(table: TableBlock): List<List<TableCell>> {
    val rows = mutableListOf<List<TableCell>>()
    fun collect(n: Node) {
        var c = n.firstChild
        while (c != null) {
            if (c is TableRow) {
                val cells = mutableListOf<TableCell>()
                var cell = c.firstChild
                while (cell != null) {
                    if (cell is TableCell) cells.add(cell)
                    cell = cell.next
                }
                rows.add(cells)
            } else {
                collect(c)
            }
            c = c.next
        }
    }
    collect(table)
    return rows
}

/** Reconstructs a clean GFM pipe table from parsed commonmark [rows]. */
internal fun tableToMarkdown(rows: List<List<TableCell>>): String {
    val cols = rows.maxOfOrNull { it.size } ?: 0
    if (cols == 0 || rows.isEmpty()) return ""
    val sb = StringBuilder()

    fun appendRow(cells: List<String>) {
        sb.append("| ")
        sb.append(cells.joinToString(" | "))
        sb.append(" |")
    }

    val header = List(cols) { c -> rows[0].getOrNull(c)?.let { cellToMarkdown(it) } ?: "" }
    appendRow(header)
    sb.append('\n')

    val alignments = List(cols) { c ->
        val align = rows.firstNotNullOfOrNull { it.getOrNull(c)?.alignment }
        when (align) {
            TableCell.Alignment.LEFT -> ":---"
            TableCell.Alignment.CENTER -> ":---:"
            TableCell.Alignment.RIGHT -> "---:"
            null -> "---"
        }
    }
    appendRow(alignments)

    for (r in 1 until rows.size) {
        sb.append('\n')
        val body = List(cols) { c -> rows[r].getOrNull(c)?.let { cellToMarkdown(it) } ?: "" }
        appendRow(body)
    }
    return sb.toString()
}

/** Tab-separated plain text export suitable for pasting into spreadsheets. */
internal fun tableToTsv(rows: List<List<TableCell>>): String {
    val cols = rows.maxOfOrNull { it.size } ?: 0
    if (cols == 0 || rows.isEmpty()) return ""
    return rows.joinToString("\n") { row ->
        (0 until cols).joinToString("\t") { c ->
            val plain = row.getOrNull(c)?.let { cellToPlainText(it) } ?: ""
            plain.replace('\t', ' ').replace("\r\n", " ").replace('\n', ' ').trim()
        }
    }
}

private fun cellToMarkdown(node: Node): String {
    val sb = StringBuilder()
    fun walk(n: Node) {
        var c = n.firstChild
        while (c != null) {
            when (c) {
                is Text -> sb.append(c.literal.replace("|", "\\|"))
                is Code -> {
                    val lit = c.literal.replace("|", "\\|")
                    val fence = if ('`' in lit) "``" else "`"
                    val pad = if (fence.length > 1 && (lit.startsWith("`") || lit.endsWith("`"))) " " else ""
                    sb.append(fence).append(pad).append(lit).append(pad).append(fence)
                }
                is StrongEmphasis -> { sb.append("**"); walk(c); sb.append("**") }
                is Emphasis -> { sb.append("*"); walk(c); sb.append("*") }
                is Strikethrough -> { sb.append("~~"); walk(c); sb.append("~~") }
                is Link -> {
                    sb.append('[')
                    walk(c)
                    sb.append("](").append(c.destination ?: "").append(')')
                }
                is Image -> {
                    sb.append("![")
                    walk(c)
                    sb.append("](").append(c.destination ?: "").append(')')
                }
                is SoftLineBreak, is HardLineBreak -> sb.append(' ')
                is HtmlInline -> sb.append(c.literal)
                else -> walk(c)
            }
            c = c.next
        }
    }
    walk(node)
    return sb.toString().trim()
}

private fun cellToPlainText(node: Node): String {
    val sb = StringBuilder()
    fun walk(n: Node) {
        var c = n.firstChild
        while (c != null) {
            when (c) {
                is Text -> sb.append(c.literal)
                is Code -> sb.append(c.literal)
                is SoftLineBreak, is HardLineBreak -> sb.append(' ')
                else -> walk(c)
            }
            c = c.next
        }
    }
    walk(node)
    return sb.toString()
}

// MARK: - Orientation Lifecycle Controller

internal interface TableOrientationDriver {
    val currentMask: OrientationLock.Mask
    val turnsFreely: Boolean
    val isSideways: Boolean
    fun allow(mask: OrientationLock.Mask)
    fun pin(mask: OrientationLock.Mask, toward: OrientationLock.Mask)
}

internal object LiveTableOrientationDriver : TableOrientationDriver {
    override val currentMask: OrientationLock.Mask get() = OrientationLock.mask
    override val turnsFreely: Boolean get() = OrientationLock.turnsFreely
    override val isSideways: Boolean get() = OrientationLock.isSideways
    override fun allow(mask: OrientationLock.Mask) = OrientationLock.allow(mask)
    override fun pin(mask: OrientationLock.Mask, toward: OrientationLock.Mask) = OrientationLock.pin(mask, toward)
}

/**
 * Manages entering landscape when a Markdown table opens full screen and
 * cleanly restoring the pre-fullscreen orientation on dismissal.
 *
 * - On phones (`turnsFreely == false`): sets [OrientationLock.Mask.Landscape]
 *   (`SCREEN_ORIENTATION_SENSOR_LANDSCAPE`), rotating immediately even under
 *   Portrait Rotation Lock while still allowing either landscape side.
 * - On exit: restores the previous mask, actively rotating back to portrait
 *   via [OrientationLock.pin] if the user entered from portrait and the window
 *   is still sideways (then `MainActivity.onConfigurationChanged` hands back
 *   `SCREEN_ORIENTATION_USER` once portrait settles).
 * - On tablets and foldables (`turnsFreely == true`): never forces rotation.
 */
internal class TableFullscreenOrientationController(
    private val driver: TableOrientationDriver = LiveTableOrientationDriver,
) {
    data class SavedState(val mask: OrientationLock.Mask, val wasSideways: Boolean)

    var saved: SavedState? = null
        private set

    val isActive: Boolean get() = saved != null

    fun enter() {
        if (saved != null) return
        val snapshot = SavedState(mask = driver.currentMask, wasSideways = driver.isSideways)
        saved = snapshot
        if (driver.turnsFreely) return
        driver.allow(OrientationLock.Mask.Landscape)
    }

    fun exit() {
        val previous = saved ?: return
        saved = null
        if (driver.turnsFreely) return
        val priorWasLandscapeLock = previous.mask == OrientationLock.Mask.Landscape ||
            previous.mask == OrientationLock.Mask.LandscapeLeft ||
            previous.mask == OrientationLock.Mask.LandscapeRight
        val shouldReturnPortrait = previous.mask == OrientationLock.Mask.Portrait ||
            (!previous.wasSideways && !priorWasLandscapeLock)
        if (shouldReturnPortrait && previous.mask != OrientationLock.Mask.Portrait && driver.isSideways) {
            driver.pin(previous.mask, OrientationLock.Mask.Portrait)
        } else {
            driver.allow(previous.mask)
        }
    }
}

// MARK: - Presenter

/**
 * Global presenter for fullscreen Markdown tables, owned above LazyColumn so
 * orientation changes never dispose the fullscreen overlay.
 */
object MarkdownTablePresenter {
    data class Item(
        val id: String = UUID.randomUUID().toString(),
        val table: TableBlock,
        val rows: List<List<TableCell>>,
        val columnCount: Int,
        val herdrComputer: String? = null,
        val openOnComputer: ((String) -> Unit)? = null,
        /** Opens its links, where that isn't as everywhere else: a side chat
         *  on another computer. */
        val links: androidx.compose.ui.platform.UriHandler? = null,
    ) {
        val totalRowCount: Int get() = rows.size
    }

    var active by sharedStateOf<Item?>(null)
        private set

    internal val orientation = TableFullscreenOrientationController()

    fun present(
        table: TableBlock,
        herdrComputer: String? = null,
        openOnComputer: ((String) -> Unit)? = null,
        links: androidx.compose.ui.platform.UriHandler? = null,
    ) {
        val rows = extractTableRows(table)
        val cols = rows.maxOfOrNull { it.size } ?: 0
        if (cols == 0) return
        active = Item(
            table = table,
            rows = rows,
            columnCount = cols,
            herdrComputer = herdrComputer,
            openOnComputer = openOnComputer,
            links = links,
        )
    }

    fun dismiss() {
        active = null
        orientation.exit()
    }
}

// MARK: - Inline Table Card (Top-Right Maximize Button)

@Composable
internal fun MarkdownTableCard(table: TableBlock) {
    val rows = remember(table) { extractTableRows(table) }
    val cols = rows.maxOfOrNull { it.size } ?: 0
    if (cols == 0) return
    val sep = Theme.Surface.separator
    val shape = RoundedCornerShape(Theme.Radius.code)
    val herdrComputer = LocalHerdrComputer.current
    val openOnComputer = LocalOpenOnComputer.current
    // A side chat on another computer opens links there.
    val app = me.yetone.alma.app.LocalApp.current
    val context = androidx.compose.ui.platform.LocalContext.current
    val links = remember(app) { if (app?.isAside == true) me.yetone.alma.app.appLinks(context, app) else null }
    val expandDesc = L10n.tr("Expand table")

    Column(
        Modifier
            .fillMaxWidth()
            .clip(shape)
            .border(1.dp, sep, shape),
    ) {
        // Compact top bar with a top-right maximize button; sits cleanly above
        // header cells and stays pinned while wide tables scroll horizontally.
        DisableSelection {
            Row(
                Modifier
                    .fillMaxWidth()
                    .height(32.dp)
                    .background(Theme.Surface.codeBlock)
                    .padding(horizontal = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                T("Table", IosFont.caption.medium, Sys.secondaryLabel, maxLines = 1)
                Spacer(Modifier.weight(1f))
                Box(
                    Modifier
                        .size(28.dp, 24.dp)
                        .semantics {
                            contentDescription = expandDesc
                            testTag = "markdown.table.expand"
                        }
                        .pressable(scale = 0.92f, dim = 0.75f) {
                            Haptics.selection()
                            MarkdownTablePresenter.present(table, herdrComputer, openOnComputer, links)
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    Sym("arrow.up.left.and.arrow.down.right", IosFont.caption.semibold, Sys.secondaryLabel)
                }
            }
        }
        Hairline()
        val rowEdges = remember(rows.size) { IntArray(rows.size) }
        val table = tableWords(table, rows, cols)
        val words = table?.rows
        val globe = globe(table?.needGlobe == true)
        val moved = remember { mutableIntStateOf(0) }
        val color = LocalContentColor.current
        val padX = with(LocalDensity.current) { PAD_X.roundToPx() }
        val padY = with(LocalDensity.current) { PAD_Y.roundToPx() }
        // Which cell each text of its own is (row * cols + column).
        val own = remember(words, rows) {
            buildList { for (r in rows.indices) for (c in 0 until cols) if (rows[r].getOrNull(c) != null && words?.get(r)?.cells?.get(c) == null) add(r * cols + c) }
        }
        Layout(
            content = {
                words?.forEach { RowWordsView(it, color, globe, padY, moved) }
                for (i in own) {
                    val cell = rows[i / cols][i % cols]
                    Box(Modifier.padding(horizontal = PAD_X, vertical = PAD_Y)) {
                        MdInlineText(cell, tableCellStyle(header = i < cols), Modifier.fillMaxWidth(), cell.textAlign)
                    }
                }
            },
            modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).drawWithContent {
                drawContent()
                // `.insideHorizontalBorders`
                for (i in 0 until rows.size - 1) {
                    val y = rowEdges[i].toFloat()
                    drawLine(sep, Offset(0f, y), Offset(size.width, y), 1.dp.toPx())
                }
            },
        ) { measurables, constraints ->
            // The width in sight: the scroll leaves it as the least the table may be.
            // A BoxWithConstraints read it before, a composition of its own for
            // every table in every row laid out (postmortem/422).
            val minTotalW = constraints.minWidth
            if (minTotalW > 0) TableWords.room = minTotalW
            val widths = IntArray(cols) { MIN_COLUMN.roundToPx() }
            val drawn = words?.size ?: 0
            words?.forEach { row -> row.cells.forEachIndexed { c, w -> if (w != null) widths[c] = maxOf(widths[c], w.natural + 2 * padX) } }
            own.forEachIndexed { i, at ->
                val c = at % cols
                widths[c] = maxOf(widths[c], measurables[drawn + i].maxIntrinsicWidth(Constraints.Infinity))
            }
            tableColumns(widths, minTotalW, LEAST_WRAPPED.roundToPx())
            val heights = IntArray(rows.size)
            val texts = own.mapIndexed { i, at ->
                measurables[drawn + i].measure(Constraints.fixedWidth(widths[at % cols])).also { heights[at / cols] = maxOf(heights[at / cols], it.height) }
            }
            var shifted = false
            words?.forEachIndexed { r, row ->
                var x = padX
                row.cells.forEachIndexed { c, w ->
                    if (row.start(c, x)) shifted = true
                    x += widths[c]
                    if (w != null) heights[r] = maxOf(heights[r], w.fit(widths[c] - 2 * padX) + 2 * padY)
                }
            }
            if (shifted) moved.intValue = androidx.compose.runtime.snapshots.Snapshot.withoutReadObservation { moved.intValue } + 1
            val totalW = maxOf(minTotalW, widths.sum())
            val totalH = heights.sum()
            var acc = 0
            heights.forEachIndexed { r, h ->
                acc += h
                rowEdges[r] = acc
            }
            val backs = List(drawn) { measurables[it].measure(Constraints.fixed(totalW, heights[it])) }
            layout(totalW, totalH) {
                backs.forEachIndexed { r, p -> p.placeRelative(0, if (r == 0) 0 else rowEdges[r - 1]) }
                own.forEachIndexed { i, at ->
                    var x = 0
                    for (c in 0 until at % cols) x += widths[c]
                    texts[i].placeRelative(x, if (at < cols) 0 else rowEdges[at / cols - 1])
                }
            }
        }
    }
}

/** The table's plain cells, or null where each cell has to be a text: words that
 *  can be selected in place, are marked by a search, or are still coming up. */
@Composable
private fun tableWords(table: TableBlock, rows: List<List<TableCell>>, cols: Int): TableWords? {
    if (LocalMarkdownSelectable.current || LocalTextMarker.current != null || LocalWritingClock.current != null) return null
    if (LocalLayoutDirection.current != LayoutDirection.Ltr) return null
    val density = LocalDensity.current
    val fonts = LocalFontFamilyResolver.current
    val look = TableWords.Look(Theme.accent, Theme.Surface.inlineCode)
    val held = remember(rows, density, fonts, look) { arrayOf(TableWords.take(table, rows, cols, density, fonts, look)) }
    DisposableEffect(held) { onDispose { TableWords.keep(table, held[0]) } }
    // Only a table that waits for a site's icon hears of the ones that come.
    val come = if (held[0].waits.isEmpty()) 0 else Favicons.version.intValue
    val words = remember(held, come) { held[0].arrived(rows).also { held[0] = it } }
    LoadFavicons(words.waits)
    return words
}

// MARK: - Fullscreen Host & Viewer

@Composable
fun MarkdownTableFullscreenHost() {
    val item = MarkdownTablePresenter.active
    // Beside the cover, not in it: given back as it starts to go.
    if (item != null) DisposableEffect(Unit) {
        MarkdownTablePresenter.orientation.enter()
        onDispose { MarkdownTablePresenter.orientation.exit() }
    }
    FullScreenCover(visible = item != null, onDismiss = { MarkdownTablePresenter.dismiss() }, inPage = true) {
        if (item != null) {
            CompositionLocalProvider(
                LocalHerdrComputer provides item.herdrComputer,
                LocalOpenOnComputer provides item.openOnComputer,
                LocalUriHandler provides (item.links ?: LocalUriHandler.current),
            ) {
                me.yetone.alma.design.HidesWhatItCovers()
                MarkdownTableFullscreenView(item) {
                    Haptics.selection()
                    MarkdownTablePresenter.dismiss()
                }
            }
        }
    }
}

@Composable
private fun MarkdownTableFullscreenView(
    item: MarkdownTablePresenter.Item,
    onClose: () -> Unit,
) {
    val dark = LocalDark.current
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()
    var copyMenuOpen by remember { mutableStateOf(false) }
    var copied by remember { mutableStateOf(false) }
    var copyJob by remember { mutableStateOf<Job?>(null) }

    DisposableEffect(Unit) {
        onDispose { copyJob?.cancel() }
    }

    fun copyText(text: String) {
        clipboard.setText(AnnotatedString(text))
        Haptics.impact(Haptics.Impact.Light)
        copyJob?.cancel()
        copied = true
        copyJob = scope.launch {
            delay(1500)
            copied = false
        }
    }

    val copyDesc = L10n.tr("Copy")
    val closeDesc = L10n.tr("Close")

    Column(
        Modifier
            .fillMaxSize()
            .background(Theme.Surface.background)
            .semantics { testTag = "markdown.table.fullscreen" },
    ) {
        // Toolbar respecting notch / Dynamic Island / status bar safe area.
        Row(
            Modifier
                .fillMaxWidth()
                .background(Theme.Surface.background)
                .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal))
                .padding(horizontal = 16.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                modifier = Modifier.weight(1f),
            ) {
                T("Table", IosFont.subheadline.semibold, Theme.Text.primary, maxLines = 1)
                T("${item.columnCount} × ${item.totalRowCount}", IosFont.caption, Sys.secondaryLabel, maxLines = 1)
            }

            // Copy Markdown / Copy TSV menu button.
            Box {
                val tint = if (copied) Motion.copiedTint(dark) else Theme.Text.primary
                Row(
                    Modifier
                        .height(32.dp)
                        .clip(CircleShape)
                        .background(Theme.Surface.code)
                        .padding(horizontal = if (copied) 10.dp else 8.dp)
                        .semantics {
                            contentDescription = copyDesc
                            testTag = "markdown.table.copy"
                        }
                        .pressable(scale = 0.92f, dim = 0.75f) { copyMenuOpen = true },
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    AnimatedVisibility(
                        visible = copied,
                        enter = fadeIn(tween(150, easing = Motion.enter)) + expandHorizontally(Motion.snappySize),
                        exit = fadeOut(tween(110, easing = Motion.enter)) + shrinkHorizontally(Motion.snappySize),
                    ) {
                        T("Copied", IosFont.caption.medium, tint, maxLines = 1)
                    }
                    AnimatedContent(
                        targetState = copied,
                        transitionSpec = {
                            (scaleIn(initialScale = 0.9f, animationSpec = Motion.pop()) + fadeIn(tween(150, easing = Motion.enter)))
                                .togetherWith(scaleOut(targetScale = 0.9f, animationSpec = tween(110, easing = Motion.enter)) + fadeOut(tween(110, easing = Motion.enter)))
                        },
                        label = "table-copy-ic",
                    ) { isCopied ->
                        Sym(if (isCopied) "checkmark" else "doc.on.doc", IosFont.subheadline.semibold, tint)
                    }
                }
                IosMenu(
                    expanded = copyMenuOpen,
                    onDismiss = { copyMenuOpen = false },
                    alignment = Alignment.TopEnd,
                    offset = DpOffset(0.dp, 36.dp),
                    width = 210.dp,
                    items = listOf(
                        MenuItem("Copy Markdown", symbol = "doc.on.doc") {
                            copyText(tableToMarkdown(item.rows))
                        },
                        MenuItem("Copy TSV", symbol = "doc.text") {
                            copyText(tableToTsv(item.rows))
                        },
                    ),
                )
            }

            // Close button.
            Box(
                Modifier
                    .size(32.dp)
                    .clip(CircleShape)
                    .background(Theme.Surface.code)
                    .semantics {
                        contentDescription = closeDesc
                        testTag = "markdown.table.close"
                    }
                    .pressable(scale = 0.92f, dim = 0.75f, onClick = onClose),
                contentAlignment = Alignment.Center,
            ) {
                Sym("xmark", IosFont.subheadline.semibold, Theme.Text.primary)
            }
        }

        Hairline()

        // Bidirectional scrollable viewport with sticky header row.
        BoxWithConstraints(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal + WindowInsetsSides.Bottom)),
        ) {
            val room = constraints.maxWidth
            val high = constraints.maxHeight
            val hScroll = rememberScrollState()
            val vScroll = rememberScrollState()
            Box(
                Modifier
                    .fillMaxSize()
                    .verticalScroll(vScroll)
                    .horizontalScroll(hScroll),
            ) {
                FullTableGrid(item.rows, item.columnCount, room, high, down = vScroll, across = hScroll)
            }
        }
    }
}
