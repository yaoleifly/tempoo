package me.yetone.alma.markdown

// A table in a chat was a composable a cell: a box, a text and the dozen
// things a text of a reply remembers, times rows times columns, all in the
// frame the table came on the page in. Most cells are a word or a number.
// Their words are laid out once here, off the main thread when the reply is
// read ahead, and drawn by the table's rows, links and their sites' icons with
// them; a cell that holds a formula is still a text of its own (postmortem/579, 601).

import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.waitForUpOrCancellation
import androidx.compose.foundation.layout.Spacer
import androidx.compose.runtime.Composable
import androidx.compose.runtime.IntState
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.painter.Painter
import androidx.compose.ui.graphics.vector.rememberVectorPainter
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.text
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.Placeholder
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.unit.toOffset
import androidx.compose.ui.unit.toSize
import me.yetone.alma.design.SYM_CANVAS
import me.yetone.alma.design.Sys
import me.yetone.alma.design.symbol
import me.yetone.alma.design.sysFont
import org.commonmark.ext.gfm.tables.TableBlock
import org.commonmark.ext.gfm.tables.TableCell
import kotlin.math.ceil
import kotlin.math.roundToInt

/** The words of one cell. Laid out on one line first, which is all that most
 *  cells ever need: their column is as wide as its widest cell. */
internal class CellWords(private val said: InlineWords, private val style: TextStyle, private val align: TextAlign, private val measurer: TextMeasurer, icon: Placeholder) {
    val text get() = said.text
    val icons get() = said.icons
    val links get() = said.links
    val waits get() = said.waits
    /** A site it waited for has its icon now: its words are to be made again. */
    val stale get() = waits.any { Favicons.cached(it) != null }

    private val places = said.icons.map { AnnotatedString.Range(icon, it.start, it.end) }
    private var line: TextLayoutResult? = null
    private var laid: TextLayoutResult? = null
    private var width = -1
    /** How far into its column a line laid out without one starts. */
    private var side = 0

    /** On one line, as wide as the words are; again once a font it waited for has come. */
    private fun unset() = line?.multiParagraph?.intrinsics?.hasStaleResolvedFonts != false

    private fun free(): TextLayoutResult = line?.takeIf { !unset() }
        ?: measurer.measure(text, style, placeholders = places, skipCache = true).also { line = it; width = -1 }

    /** What a Text of them asks for when nothing limits it. */
    val natural: Int get() = ceil(free().multiParagraph.maxIntrinsicWidth).toInt()

    /** Lays them out in a column [w] wide and says how high they are. */
    fun fit(w: Int): Int {
        laid?.let { if (w == width && !unset()) return it.size.height }
        val l = within(w)
        width = w
        side = side(l, w)
        laid = l
        return l.size.height
    }

    /** The words in a column [w] wide. One line that fits is the one laid out
     *  free, and only has to be moved to its [side] when drawn. */
    fun within(w: Int): TextLayoutResult = free().takeIf { it.lineCount == 1 && natural <= w }
        ?: measurer.measure(text, style.copy(textAlign = align), placeholders = places, constraints = Constraints.fixedWidth(w), skipCache = true)

    /** How far into a column [w] wide the words of [l] start. */
    fun side(l: TextLayoutResult, w: Int): Int = if (l === line) side(w, l.multiParagraph.getLineWidth(0).toInt()) else 0

    /** Where the platform would start the line had it aligned it itself: on whole pixels. */
    private fun side(w: Int, line: Int): Int = when (align) {
        TextAlign.End -> w - line
        TextAlign.Center -> (w - (line and 1.inv())) shr 1
        else -> 0
    }

    fun draw(scope: DrawScope, color: Color, globe: Globe?, x: Int, y: Int) {
        val l = laid ?: return
        with(scope) {
            drawText(l, color, Offset((x + side).toFloat(), y.toFloat()))
            drawIcons(l, icons, globe, x + side, y)
        }
    }

    /** The link nearest [at] (from the words' start) and how far off it is, squared.
     *  As a Text's links do, a small one hears a finger [least] across. */
    fun link(at: Offset, least: Size): Pair<LinkAnnotation, Float>? {
        val l = laid ?: return null
        var found: Pair<LinkAnnotation, Float>? = null
        for (link in links) for (n in l.getLineForOffset(link.start)..l.getLineForOffset(link.end - 1)) {
            val from = if (link.start > l.getLineStart(n)) l.getHorizontalPosition(link.start, true) else l.getLineLeft(n)
            val to = if (link.end < l.getLineEnd(n)) l.getHorizontalPosition(link.end, true) else l.getLineRight(n)
            val box = Rect(minOf(from, to), l.getLineTop(n), maxOf(from, to), l.getLineBottom(n)).translate(side.toFloat(), 0f)
            if (!box.inflate(maxOf(0f, least.width - box.width) / 2, maxOf(0f, least.height - box.height) / 2).contains(at)) continue
            val dx = maxOf(box.left - at.x, 0f, at.x - box.right)
            val dy = maxOf(box.top - at.y, 0f, at.y - box.bottom)
            val off = dx * dx + dy * dy
            if (off < (found?.second ?: Float.MAX_VALUE)) found = link.item to off
        }
        return found
    }
}

private fun Rect.inflate(x: Float, y: Float) = Rect(left - x, top - y, right + x, bottom + y)

/** What stands for a site without an icon, as [FaviconGlyph] draws it. */
internal class Globe(val painter: Painter, val tint: ColorFilter)

@Composable
internal fun globe(needed: Boolean): Globe? {
    if (!needed) return null
    val painter = rememberVectorPainter(symbol("globe"))
    val color = Sys.secondaryLabel
    return remember(painter, color) { Globe(painter, ColorFilter.tint(color)) }
}

internal val List<AnnotatedString.Range<String>>.needGlobe get() = any { Favicons.cached(it.item)?.image == null }

private fun middle(size: IntSize, of: IntSize) = Alignment.Center.align(size, of, LayoutDirection.Ltr)

/** The sites' [icons] in the words [l], which start at [x], [y]: each where [FaviconGlyph] would be. */
internal fun DrawScope.drawIcons(l: TextLayoutResult, icons: List<AnnotatedString.Range<String>>, globe: Globe?, x: Int, y: Int) {
    if (icons.isEmpty()) return
    val side = Favicons.side.dp.roundToPx()
    val gap = Favicons.gap.dp.roundToPx()
    val round = CornerRadius(3.dp.toPx())
    icons.forEachIndexed { i, icon ->
        val at = l.placeholderRects.getOrNull(i) ?: return@forEachIndexed
        val w = at.width.toInt() - gap
        val h = at.height.toInt()
        val left = x + at.left.roundToInt()
        val top = y + at.top.roundToInt()
        val image = Favicons.cached(icon.item)?.image
        if (image != null) {
            // At some text sizes its room is a pixel narrower than high: fitted as an Image fits it.
            val room = IntSize(minOf(side, w), minOf(side, h))
            val scale = minOf(room.width.toFloat() / image.width, room.height.toFloat() / image.height)
            val size = IntSize((image.width * scale).roundToInt(), (image.height * scale).roundToInt())
            val corner = IntOffset(left, top) + middle(size = room, of = IntSize(w, h))
            val shape = Path().apply { addRoundRect(RoundRect(Rect(corner.toOffset(), room.toSize()), round)) }
            clipPath(shape) { drawImage(image, dstOffset = corner + middle(size, room), dstSize = size) }
        } else if (globe != null) {
            val s = (Favicons.side.dp * SYM_CANVAS).roundToPx()
            translate((left + (w - s) / 2).toFloat(), (top + (h - s) / 2).toFloat()) {
                with(globe.painter) { draw(Size(s.toFloat(), s.toFloat()), colorFilter = globe.tint) }
            }
        }
    }
}

/** One row's plain cells (null where a cell is a text of its own, or missing). */
internal class RowWords(val cells: Array<CellWords?>) {
    /** Read aloud as a row: what each cell says, in order. */
    val spoken = buildAnnotatedString {
        for (cell in cells) if (cell != null && cell.text.isNotBlank()) {
            if (length > 0) append(", ")
            // With its links, for the ones who open them by voice.
            append(cell.text)
        }
    }
    val linked = cells.any { it?.links?.isNotEmpty() == true }

    private val starts = IntArray(cells.size)

    /** Column [c]'s words start [x] pixels into the row; true when they did not before. */
    fun start(c: Int, x: Int): Boolean = (starts[c] != x).also { starts[c] = x }

    fun draw(scope: DrawScope, color: Color, globe: Globe?, top: Int) {
        for (c in cells.indices) cells[c]?.draw(scope, color, globe, starts[c], top)
    }

    /** The link a finger at [at] is on, the words being [top] under the row's upper edge. */
    fun link(at: Offset, top: Int, least: Size): LinkAnnotation? =
        cells.indices.mapNotNull { c -> cells[c]?.link(at - Offset(starts[c].toFloat(), top.toFloat()), least) }.minByOrNull { it.second }?.first
}

/** The words [row] draws, [top] under its upper edge. [moved] counts the times
 *  a column changed places, which a row that keeps its size does not notice. */
@Composable
internal fun RowWordsView(row: RowWords, color: Color, globe: Globe?, top: Int, moved: IntState) = Spacer(
    Modifier
        .semantics { if (row.spoken.isNotEmpty()) text = row.spoken }
        .then(if (row.linked) Modifier.opensLinks(row, top) else Modifier)
        .drawBehind {
            moved.intValue
            row.draw(this, color, globe, top)
        },
)

/** A tap on one of [row]'s links opens it, heard as a Text hears one on its own. */
@Composable
private fun Modifier.opensLinks(row: RowWords, top: Int): Modifier {
    val uris = LocalUriHandler.current
    return pointerInput(row, top, uris) {
        val least = viewConfiguration.minimumTouchTargetSize.toSize()
        awaitEachGesture {
            val down = awaitFirstDown()
            val link = row.link(down.position, top, least) as? LinkAnnotation.Url ?: return@awaitEachGesture
            down.consume()
            val up = waitForUpOrCancellation() ?: return@awaitEachGesture
            up.consume()
            // An address nothing opens throws; a Text lets that pass too.
            try { uris.openUri(link.url) } catch (_: IllegalArgumentException) { }
        }
    }
}

/** All of a table's plain cells, in one place on the page at a time. */
internal class TableWords private constructor(val rows: List<RowWords>, private val cols: Int, private val density: Density, private val fonts: FontFamily.Resolver, private val look: Look) {
    /** The colours in the words: a link's, and the ground of code. */
    data class Look(val accent: Color, val code: Color)

    private fun suits(density: Density, fonts: FontFamily.Resolver, look: Look) = density == this.density && fonts === this.fonts && look == this.look

    /** Sites whose icon was not there when the words were made. */
    val waits: Set<String> = rows.flatMapTo(HashSet()) { row -> row.cells.flatMap { it?.waits.orEmpty() } }
    val needGlobe = rows.any { row -> row.cells.any { it?.icons?.needGlobe == true } }

    /** With the icons that have come since; only the cells they are in are made again. */
    fun arrived(table: List<List<TableCell>>): TableWords {
        if (waits.none { Favicons.cached(it) != null }) return this
        val make = maker(density, fonts, look)
        return TableWords(rows.mapIndexed { r, row ->
            if (row.cells.none { it?.stale == true }) row
            else RowWords(Array(cols) { c -> row.cells[c]?.let { if (it.stale) make(table[r][c], r) else it } })
        }, cols, density, fonts, look)
    }

    /** Widens [widths] to what the plain cells ask for, [pad] on either side. */
    fun widen(widths: IntArray, pad: Int) {
        for (row in rows) row.cells.forEachIndexed { c, w -> if (w != null) widths[c] = maxOf(widths[c], w.natural + 2 * pad) }
    }

    companion object {
        /** Cells kept for tables that are not on the page: read ahead, or
         *  scrolled away and likely to come back. A cell takes about 4 KB. */
        private const val KEPT = 240

        private val kept = LinkedHashMap<TableBlock, TableWords>()
        private var held = 0

        /** How wide the last table on a page could be: the next one will be there too. */
        @Volatile var room = 0

        val TableWords.size get() = rows.size * cols

        fun take(table: TableBlock, rows: List<List<TableCell>>, cols: Int, density: Density, fonts: FontFamily.Resolver, look: Look): TableWords =
            synchronized(kept) { kept.remove(table)?.also { held -= it.size } }?.takeIf { it.suits(density, fonts, look) }
                ?: make(rows, cols, density, fonts, look)

        fun keep(table: TableBlock, words: TableWords) = synchronized(kept) {
            kept.remove(table)?.let { held -= it.size }
            if (words.size > KEPT) return@synchronized
            kept[table] = words
            held += words.size
            val oldest = kept.entries.iterator()
            while (held > KEPT) {
                held -= oldest.next().value.size
                oldest.remove()
            }
        }

        /** Off the main thread: lays out [table]'s words for the page it will be on. */
        fun ahead(table: TableBlock, density: Density, fonts: FontFamily.Resolver, look: Look) {
            if (synchronized(kept) { kept[table]?.suits(density, fonts, look) == true }) return
            val rows = extractTableRows(table)
            val cols = rows.maxOfOrNull { it.size } ?: return
            if (rows.size * cols > KEPT) return
            val words = make(rows, cols, density, fonts, look)
            with(density) {
                val pad = PAD_X.roundToPx()
                val widths = IntArray(cols) { MIN_COLUMN.roundToPx() }
                words.widen(widths, pad)
                // Where a cell is a text of its own the columns are not known yet.
                if (room > 0 && rows.indices.all { r -> rows[r].indices.all { words.rows[r].cells[it] != null } }) {
                    tableColumns(widths, room, LEAST_WRAPPED.roundToPx())
                    for (row in words.rows) row.cells.forEachIndexed { c, w -> w?.fit(widths[c] - 2 * pad) }
                }
            }
            keep(table, words)
        }

        private fun make(rows: List<List<TableCell>>, cols: Int, density: Density, fonts: FontFamily.Resolver, look: Look): TableWords {
            val make = maker(density, fonts, look)
            return TableWords(rows.mapIndexed { r, row -> RowWords(Array(cols) { c -> row.getOrNull(c)?.let { make(it, r) } }) }, cols, density, fonts, look)
        }

        /** Makes a cell's words, given its row. */
        private fun maker(density: Density, fonts: FontFamily.Resolver, look: Look): (TableCell, Int) -> CellWords? {
            val measurer = TextMeasurer(fonts, density, LayoutDirection.Ltr, cacheSize = 0)
            val icon = WebLinks.placeholder(density)
            val head = tableCellStyle(header = true)
            val body = tableCellStyle(header = false)
            return { cell, r -> inlineWords(cell, look.accent, look.code)?.let { CellWords(it, if (r == 0) head else body, cell.textAlign, measurer, icon) } }
        }
    }
}

internal val PAD_X = 12.dp
internal val PAD_Y = 8.dp
internal val MIN_COLUMN = 72.dp
internal val LEAST_WRAPPED = 180.dp

internal val TableCell.textAlign: TextAlign get() = when (alignment) {
    TableCell.Alignment.CENTER -> TextAlign.Center
    TableCell.Alignment.RIGHT -> TextAlign.End
    else -> TextAlign.Start
}

internal fun tableCellStyle(header: Boolean) =
    sysFont(17).copy(fontSize = 15.sp, lineHeight = 20.sp, fontWeight = if (header) FontWeight.SemiBold else FontWeight.Normal)

/** Columns that ask for [widths], in a [room] to fill: narrower where they
 *  need more ([fitTableColumns]), each a share wider where they need less. */
internal fun tableColumns(widths: IntArray, room: Int, least: Int) {
    fitTableColumns(widths, room, least)
    val natural = widths.sum()
    if (natural !in 1 until room) return
    val extra = room - natural
    for (c in widths.indices) widths[c] += extra / widths.size + if (c < extra % widths.size) 1 else 0
}
