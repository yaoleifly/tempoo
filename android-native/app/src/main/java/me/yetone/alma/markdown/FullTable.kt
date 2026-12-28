package me.yetone.alma.markdown

import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.State
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.Placeable
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFontFamilyResolver
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.artifacts.CodeSelection
import me.yetone.alma.artifacts.SourceBlock
import me.yetone.alma.design.Theme
import me.yetone.alma.support.readableEverywhere
import org.commonmark.ext.gfm.tables.TableCell

private val WIDE = 14.dp
private val HIGH = 10.dp
private val LEAST = 88.dp
private val MOST = 360.dp

private fun fullCellStyle(header: Boolean) = tableCellStyle(header).copy(lineHeight = 21.sp)

/** A table's words for the full screen. Made away from the main thread: laid
 *  out in the page, forty rows held its first frame up for five (postmortem/595). */
internal class FullTable(val rows: List<List<TableCell>>, val cols: Int, private val density: Density, fonts: FontFamily.Resolver, look: TableWords.Look, plain: Boolean = true) {
    private val measurer = TextMeasurer(fonts, density, LayoutDirection.Ltr, cacheSize = 0)
    private val words: Array<CellWords?> = arrayOfNulls(rows.size * cols)

    /** The cells that are texts of their own (row * cols + column): they hold a formula. */
    val own: List<Int>

    init {
        val texts = ArrayList<Int>()
        val icon = WebLinks.placeholder(density)
        rows.forEachIndexed { r, row ->
            val style = fullCellStyle(header = r == 0)
            row.forEachIndexed { c, cell ->
                val at = r * cols + c
                val said = if (plain) inlineWords(cell, look.accent, look.code) else null
                if (said == null) texts += at else words[at] = CellWords(said, style, cell.textAlign, measurer, icon).also { it.natural }
            }
        }
        own = texts
    }

    /** Sites whose icon was not there when the words were made. */
    val waits: Set<String> = words.flatMapTo(HashSet()) { it?.waits.orEmpty() }
    val late get() = waits.any { Favicons.cached(it) != null }
    val needGlobe = words.any { it?.icons?.needGlobe == true }

    fun plain(at: Int) = words[at] != null

    /** The columns in a page [room] wide; [asked] is what each of [own] asks for, padding included. */
    fun columns(room: Int, asked: IntArray? = null): IntArray = with(density) {
        val least = LEAST.roundToPx()
        val most = MOST.roundToPx()
        val pad = 2 * WIDE.roundToPx()
        val widths = IntArray(cols) { least }
        words.forEachIndexed { at, w -> if (w != null) widths[at % cols] = maxOf(widths[at % cols], (w.natural + pad).coerceIn(least, most)) }
        asked?.forEachIndexed { i, w -> widths[own[i] % cols] = maxOf(widths[own[i] % cols], w.coerceIn(least, most)) }
        val spare = room - widths.sum()
        if (spare > 0) for (c in 0 until cols) widths[c] += spare / cols + if (c < spare % cols) 1 else 0
        widths
    }

    /** How many cells need their words laid out again for these columns. */
    fun wrapped(widths: IntArray): Int {
        val pad = with(density) { 2 * WIDE.roundToPx() }
        return words.indices.count { at -> words[at]?.let { it.natural > widths[at % cols] - pad } == true }
    }

    /** Every cell in its place; [tall] is how high each of [own] came out, padding included. */
    fun lay(room: Int, widths: IntArray, tall: IntArray? = null): Laid = with(density) {
        val padX = WIDE.roundToPx()
        val padY = HIGH.roundToPx()
        val texts = arrayOfNulls<TextLayoutResult>(words.size)
        val sides = IntArray(words.size)
        val heights = IntArray(words.size)
        words.forEachIndexed { at, w ->
            if (w == null) return@forEachIndexed
            val l = w.within(widths[at % cols] - 2 * padX)
            texts[at] = l
            sides[at] = w.side(l, widths[at % cols] - 2 * padX)
            heights[at] = l.size.height + 2 * padY
        }
        tall?.forEachIndexed { i, h -> heights[own[i]] = h }
        val tops = IntArray(rows.size + 1)
        for (r in rows.indices) {
            var h = (if (r == 0) 40.dp else 38.dp).roundToPx()
            for (c in 0 until cols) h = maxOf(h, heights[r * cols + c])
            tops[r + 1] = tops[r] + h
        }
        Laid(room, widths, tops, heights, words, texts, sides, padX, padY, tall)
    }

    /** Where everything is, once laid out. Never changed after: drawn while the next one is being made. */
    class Laid(
        val room: Int, val widths: IntArray, private val tops: IntArray, private val heights: IntArray,
        private val words: Array<CellWords?>, private val texts: Array<TextLayoutResult?>, private val sides: IntArray, private val padX: Int, private val padY: Int, private val own: IntArray?,
    ) {
        private val cols = widths.size
        private val starts = IntArray(cols).also { for (c in 1 until cols) it[c] = it[c - 1] + widths[c - 1] }
        val rows get() = tops.size - 1
        val width = maxOf(room, widths.sum())
        val height get() = tops.last()

        fun fits(room: Int, widths: IntArray, tall: IntArray) = room == this.room && widths.contentEquals(this.widths) && tall.contentEquals(own)

        fun top(r: Int) = tops[r]
        fun left(at: Int) = starts[at % cols]
        /** A row's cells lie in its middle. */
        fun top(at: Int, within: Int) = within + (tops[at / cols + 1] - tops[at / cols] - heights[at]) / 2

        /** The row [y] pixels down. */
        fun rowAt(y: Int): Int = tops.binarySearch(y).let { if (it >= 0) it else -it - 2 }.coerceIn(0, rows - 1)

        /** Row [r]'s ground, [y] pixels down: its colour, the rule under it, the lines between columns. */
        fun drawGround(scope: DrawScope, r: Int, y: Int, back: Color, line: Color) = with(scope) {
            val h = tops[r + 1] - tops[r]
            val rule = (if (r == 0) 1.dp else 0.5.dp).roundToPx()
            drawRect(back, Offset(0f, y.toFloat()), Size(width.toFloat(), (h - rule).toFloat()))
            drawRect(line.copy(alpha = if (r == 0) 1f else 0.7f), Offset(0f, (y + h - rule).toFloat()), Size(width.toFloat(), rule.toFloat()))
            for (c in 1 until cols) drawLine(line.copy(alpha = 0.35f), Offset(starts[c].toFloat(), y.toFloat()), Offset(starts[c].toFloat(), (y + h).toFloat()), 0.5.dp.toPx())
        }

        fun drawWords(scope: DrawScope, r: Int, y: Int, color: Color, globe: Globe?) = with(scope) {
            for (at in r * cols until (r + 1) * cols) texts[at]?.let {
                val left = starts[at % cols] + padX + sides[at]
                val top = top(at, y) + padY
                drawText(it, color, Offset(left.toFloat(), top.toFloat()))
                drawIcons(it, words[at]?.icons.orEmpty(), globe, left, top)
            }
        }
    }

    companion object {
        /** Rows drawn together: scrolling draws nothing anew until one of these comes in. */
        const val ROWS = 8

        /** Wrapped cells the main thread lays out itself when the page turns. */
        const val AT_ONCE = 16
    }
}

/** What the page of a table shows: [room] and [high] are its size, [down] and [across] how far it is scrolled. */
@Composable
internal fun FullTableGrid(
    rows: List<List<TableCell>>, cols: Int, room: Int, high: Int, down: ScrollState, across: ScrollState,
    // Off, every cell is a text of its own: right to left, and what the tests compare with.
    plain: Boolean = LocalLayoutDirection.current == LayoutDirection.Ltr,
) {
    val density = LocalDensity.current
    val fonts = LocalFontFamilyResolver.current
    val look = TableWords.Look(Theme.accent, Theme.Surface.inlineCode)
    var full by remember(rows, density, fonts, look, plain) { mutableStateOf<FullTable?>(null) }
    var kept by remember(rows, density, fonts, look, plain) { mutableStateOf<FullTable.Laid?>(null) }
    // Icons that come while the page is open are put in; it shows the words without them until then.
    val waits = full?.waits.orEmpty()
    val come = if (waits.isEmpty()) 0 else Favicons.version.intValue
    LoadFavicons(waits)
    LaunchedEffect(rows, density, fonts, look, plain, room, come) {
        val late = full?.late == true
        if (full != null && !late && (kept?.room == room || full?.own?.isEmpty() == false)) return@LaunchedEffect
        val (table, laid) = withContext(Dispatchers.Default) {
            readableEverywhere {
                val t = full?.takeIf { !late } ?: FullTable(rows, cols, density, fonts, look, plain)
                t to if (t.own.isEmpty()) t.lay(room, t.columns(room)) else null
            }
        }
        full = table
        kept = laid
    }
    val table = full ?: return
    // A page that turned is right in its first frame, unless many cells wrap.
    val turned = remember(table, room) {
        if (table.own.isNotEmpty() || kept?.room == room) null
        else table.columns(room).let { if (table.wrapped(it) <= FullTable.AT_ONCE) table.lay(room, it) else null }
    }
    // With texts of their own in it, how wide they are is only known as they are laid out.
    val measured = remember(table) { mutableStateOf<FullTable.Laid?>(null) }
    val laid = if (table.own.isEmpty()) turned ?: kept ?: return else null

    val near = remember(table, laid, high) {
        derivedStateOf {
            val l = laid ?: measured.value
            if (l == null) IntRange.EMPTY
            else (l.rowAt(down.value) / FullTable.ROWS * FullTable.ROWS).coerceAtLeast(1)..
                (l.rowAt(down.value + high) / FullTable.ROWS * FullTable.ROWS + FullTable.ROWS - 1).coerceAtMost(l.rows - 1)
        }
    }
    val hold = remember { Hold() }
    val live = selectableRows(table, near, hold) { down.isScrollInProgress || across.isScrollInProgress }
    val sep = Theme.Surface.separator
    val head = Theme.Surface.codeBlock
    val other = head.copy(alpha = 0.45f)
    val page = Theme.Surface.background
    val color = LocalContentColor.current
    val globe = globe(table.needGlobe)
    val sticky = Modifier.graphicsLayer { translationY = down.value.toFloat() }
    // The cells that are texts: those of their own, and the ones that can be selected now.
    // The first row stays on the page, so it always can.
    val texts = remember(table, live) {
        val rowsNow = if (live.isEmpty() || live.first == 0) live.toList() else listOf(0) + live
        table.own + rowsNow.flatMap { r -> (r * cols until (r + 1) * cols).filter(table::plain) }
    }

    CodeSelection(all = { tableToTsv(rows) }, Modifier.semantics { testTag = "markdown.table.grid" }.noting(hold)) {
        Layout(
            content = {
                Spacer(Modifier.drawBehind {
                    val l = laid ?: measured.value ?: return@drawBehind
                    for (r in near.value) l.drawGround(this, r, l.top(r), if (r % 2 == 0) other else page, sep)
                })
                Spacer(Modifier.drawBehind {
                    val l = laid ?: measured.value ?: return@drawBehind
                    for (r in near.value) l.drawWords(this, r, l.top(r), color, globe)
                })
                Spacer(sticky.drawBehind { (laid ?: measured.value)?.drawGround(this, 0, 0, head, sep) })
                Spacer(sticky.drawBehind { (laid ?: measured.value)?.drawWords(this, 0, 0, color, globe) })
                for (at in texts) key(at) {
                    val cell = rows[at / cols][at % cols]
                    Box((if (at < cols) sticky else Modifier).padding(horizontal = WIDE, vertical = HIGH)) {
                        if (table.plain(at)) Selectable(table, cell, at / cols == 0, ended(at, cols))
                        // With every cell a text of its own (tests compare to that) they are bare: a mark behind a link moves it a pixel.
                        else MdInlineText(cell, fullCellStyle(header = at < cols), Modifier.fillMaxWidth(), cell.textAlign, end = if (plain) ended(at, cols) else "")
                    }
                }
            },
        ) { parts, _ ->
            val cells = parts.subList(4, parts.size)
            val own = table.own.size
            val l: FullTable.Laid
            val placed: List<Placeable>
            if (laid != null) {
                l = laid
                placed = cells.mapIndexed { i, m -> m.measure(Constraints.fixedWidth(l.widths[texts[i] % cols])) }
            } else {
                val widths = table.columns(room, IntArray(own) { cells[it].maxIntrinsicWidth(Constraints.Infinity) })
                placed = cells.mapIndexed { i, m -> m.measure(Constraints.fixedWidth(widths[texts[i] % cols])) }
                val tall = IntArray(own) { placed[it].height }
                val was = Snapshot.withoutReadObservation { measured.value }
                l = was?.takeIf { it.fits(room, widths, tall) } ?: table.lay(room, widths, tall).also { measured.value = it }
            }
            val nothing = Constraints.fixed(0, 0)
            val header = Constraints.fixed(l.width, l.top(1))
            val ground = parts[0].measure(nothing)
            val words = parts[1].measure(nothing)
            val headGround = parts[2].measure(header)
            val headWords = parts[3].measure(header)
            layout(l.width, l.height) {
                ground.place(0, 0)
                placed.forEachIndexed { i, p ->
                    val at = texts[i]
                    p.placeRelative(l.left(at), l.top(at, l.top(at / cols)), zIndex = if (at < cols) 11f else 1f)
                }
                words.place(0, 0, zIndex = 2f)
                headGround.place(0, 0, zIndex = 10f)
                headWords.place(0, 0, zIndex = 12f)
            }
        }
    }
}

/** What a finger picks words from, and taps a link on: the same text in the
 *  same place, unseen under the one [table] drew. */
@Composable
private fun Selectable(table: FullTable, cell: TableCell, header: Boolean, end: String) {
    val words = remember(table, cell) { inlineWords(cell, Color.Transparent, Color.Transparent) }
    val said = remember(words, end) { (words?.text ?: AnnotatedString("")).endedBy(end) }
    val density = LocalDensity.current
    val icons = remember(words, density) { WebLinks.inlineContent(words?.icons.orEmpty().map { it.item }, density, drawn = false) }
    Text(said, Modifier.fillMaxWidth(), color = Color.Transparent, style = fullCellStyle(header), textAlign = cell.textAlign, inlineContent = icons)
}

/** With [mark] after it in the look of its last letter, so the line is as high as without. */
internal fun AnnotatedString.endedBy(mark: String): AnnotatedString {
    if (mark.isEmpty()) return this
    val at = length
    return buildAnnotatedString {
        append(this@endedBy)
        append(mark)
        for (s in spanStyles) if (s.end == at && s.start < at) addStyle(s.item, at, at + mark.length)
    }
}

/** A copy joins the cells it holds with nothing between: this says where one ends. */
private fun ended(at: Int, cols: Int) = "${if (at % cols == cols - 1) SourceBlock.LINE else SourceBlock.CELL}"

/** Whether a finger has been held on the table: its selection may span rows out of sight, so they stay. */
private class Hold {
    var on = false
}

private fun Modifier.noting(hold: Hold) = pointerInput(hold) {
    awaitEachGesture {
        val down = awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
        if (down.type != PointerType.Touch) {
            hold.on = true
            return@awaitEachGesture
        }
        var moved = false
        val ended = withTimeoutOrNull(viewConfiguration.longPressTimeoutMillis) {
            do {
                val e = awaitPointerEvent(PointerEventPass.Initial)
                if (e.changes.any { (it.position - down.position).getDistance() > viewConfiguration.touchSlop }) moved = true
            } while (!moved && e.changes.any { it.pressed })
        }
        // A tap lets go of what was selected; a drag only scrolls.
        if (ended == null) hold.on = true else if (!moved) hold.on = false
    }
}

/** The rows whose words can be selected: the ones near the page once it rests,
 *  a row a frame. While it moves nothing is composed for them. */
@Composable
private fun selectableRows(table: FullTable, near: State<IntRange>, hold: Hold, moving: () -> Boolean): IntRange {
    var live by remember(table) { mutableStateOf(IntRange.EMPTY) }
    LaunchedEffect(table, near) {
        // The cover is still coming up.
        if (live.isEmpty()) delay(450)
        snapshotFlow { if (moving()) null else near.value.let { if (it.first == 1) 0..it.last else it } }.collectLatest { want ->
            if (want == null || want.isEmpty()) return@collectLatest
            var now = live
            val all = if (hold.on && !now.isEmpty()) minOf(now.first, want.first)..maxOf(now.last, want.last) else want
            now = maxOf(now.first, all.first)..minOf(now.last, all.last)
            while (now != all) {
                withFrameNanos { }
                now = when {
                    now.isEmpty() -> all.first..all.first
                    now.last < all.last -> now.first..now.last + 1
                    else -> now.first - 1..now.last
                }
                live = now
            }
            live = now
        }
    }
    return live
}
