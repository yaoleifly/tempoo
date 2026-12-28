// A pane's screen, or its history, laid out in rows, and the view that draws
// the rows near the screen.
// Port of Agents/AgentScreenPage.swift.

package me.yetone.alma.agents

import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.text.selection.LocalTextSelectionColors
import androidx.compose.foundation.text.selection.TextSelectionColors
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.movableContentOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.FirstBaseline
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import me.yetone.alma.artifacts.CodeSelection
import me.yetone.alma.artifacts.SourceBlock
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt

/** The rows of a pane's text as the page shows them. Each knows the style it
 *  begins in, so any one can be drawn alone. Made without the font or the
 *  colours, off the main thread when it is long. */
@Immutable
class TerminalPage private constructor(
    val rows: List<Row>,
    /** The widest row, in cells. */
    val widest: Int,
    /** The first row's number. A row keeps its number while the page moves: a
     *  line printed below, a history read back above. */
    val first: Int,
) {
    @Immutable
    data class Row(
        /** Its characters and escapes. */
        val text: String,
        /** What the rows above left off in. */
        val style: ANSIText.Style,
    )

    constructor() : this(emptyList(), 0, 0)

    /** The number past the last row's. */
    val end: Int get() = first + rows.size

    /** What it says, without the escapes. */
    val text: String get() = rows.joinToString("\n") { ANSIText.strip(it.text) }

    /** Numbered so that the rows it has in common with [old], the page it
     *  takes the place of, keep theirs: they stay as drawn and only move. */
    fun numbered(old: TerminalPage): TerminalPage {
        if (old.rows.isEmpty() || rows.isEmpty()) return this
        val n = rows.size
        val m = old.rows.size
        // The end is what the two share, a history read above the screen.
        if (n > SHORT || m > SHORT) return at(old.end - n)
        /** How many rows are where they were, the page moved up by [k]. */
        fun kept(k: Int): Int {
            var same = 0
            for (i in max(0, -k) until min(n, m - k)) if (rows[i] == old.rows[i + k]) same += 1
            return same
        }
        var by = 0
        var most = kept(0)
        if (most < n * 3 / 4) for (k in 1 until m) {
            val same = kept(k)
            if (same > most) { by = k; most = same }
        }
        return at(if (most > 0) old.first + by else old.end - n)
    }

    private fun at(number: Int) = if (number == first) this else TerminalPage(rows, widest, number)

    companion object {
        /** As many rows as are made where they are shown, and compared one by one. */
        const val SHORT = 300

        /** [text] as the pane drew it at [paneColumns], laid out again at
         *  [phoneColumns] when given. */
        fun of(text: String, paneColumns: Int, phoneColumns: Int?): TerminalPage {
            val texts = if (phoneColumns != null) TerminalReflow.rows(text, paneColumns, phoneColumns) else TerminalReflow.rows(text)
            var style = ANSIText.Style.plain
            val rows = ArrayList<Row>(texts.size)
            for (row in texts) {
                rows.add(Row(row, style))
                style = ANSIText.carry(row, style)
            }
            return TerminalPage(rows, TerminalReflow.width(texts), 0)
        }

        /** The same for a live screen, whose rows [kept] remembers. */
        fun of(text: String, paneColumns: Int, phoneColumns: Int?, kept: TerminalReflow.Reflower): TerminalPage {
            var style = ANSIText.Style.plain
            var widest = 0
            val rows = ArrayList<Row>()
            kept.lay(text, paneColumns, phoneColumns) { row ->
                rows.add(Row(row.text, style))
                widest = max(widest, row.width)
                style = row.carry(style)
            }
            return TerminalPage(rows, widest, 0)
        }
    }
}

/** What a row is drawn with. */
internal class TerminalRowFace(
    val style: TextStyle,
    val colors: AnsiColors,
    private val family: FontFamily,
    private val measurer: TextMeasurer,
) {
    /** A row's height, and where its letters stand from its top, in pixels. */
    val height: Int
    val baseline: Int
    /** One cell's width as it is drawn, in pixels. */
    val cell: Float

    init {
        val m = measurer.measure("M", style)
        height = max(1, m.size.height)
        baseline = m.firstBaseline.roundToInt()
        cell = measurer.measure("0".repeat(50), style, softWrap = false).size.width / 50f
    }

    fun text(row: TerminalPage.Row, behind: (Int, Int, Color) -> Unit): AnnotatedString =
        TerminalCells.aligned(row.text, measurer, family, colors, row.style, behind)
}

/** Terminal output on a fixed grid: lines never wrap, and every character
 *  keeps its column, so boxes and TUIs look as they do on the Mac.
 *
 *  All rows are one height, so where each belongs is known without making it,
 *  and only those near the screen are made. Each line of a history was a Text
 *  of its own: 2,000 of them held the page up for a third of a second when
 *  they came, and reading on ran the app out of memory (postmortem/557). */
@Composable
fun TerminalGrid(page: TerminalPage, fontSize: Float, columns: Int, scroll: ScrollState, inset: Dp, selectable: Boolean = true) {
    val measurer = rememberTextMeasurer()
    val style = terminalFace(fontSize)
    val colors = screenColors()
    val density = LocalDensity.current
    val face = remember(style, colors, measurer, density) { TerminalRowFace(style, colors, style.fontFamily!!, measurer) }
    val held = remember { HeldRows() }
    val window = LocalWindowInfo.current.containerSize.height
    val insetPx = with(density) { inset.roundToPx() }
    val marginPx = with(density) { MARGIN.roundToPx() }
    // How far the page's end is below the screen, in steps. From the end and
    // not from the top: a history lands above the reader, who stays as far
    // from the end as they were (keepsBottomOnResize).
    val below by remember(scroll, face, insetPx) {
        val step = face.height * STEP
        derivedStateOf {
            val max = scroll.maxValue
            // Not laid out yet: a page opens at its end.
            Math.floorDiv((if (max == Int.MAX_VALUE) 0 else max - scroll.value) - insetPx, step)
        }
    }
    val bottom = below * STEP
    val seen = TerminalRows.near(page, bottom, window, marginPx, face.height)
    val shown = held.with(seen, page)
    // Moved, not made again, in and out of the selection: the keyboard going
    // up or down turns selection off and on (X: @Orz_C).
    val rows = remember {
        movableContentOf { page: TerminalPage, shown: IntRange, columns: Int, face: TerminalRowFace ->
            Rows(page, shown, columns, face)
        }
    }
    // While typing, a long press is the arrow keys' (AgentScreenView), not a selection's.
    if (selectable) {
        val selHex = remember(colors) { colors.scheme!!.selectionColors().first }
        val selColor = Color(0xFF000000.toInt() or (selHex and 0xFFFFFF))
        CompositionLocalProvider(
            LocalTextSelectionColors provides TextSelectionColors(handleColor = selColor, backgroundColor = selColor.copy(alpha = 0.4f)),
        ) {
            // Select All reaches only the rows that are made: the whole page is copied then.
            CodeSelection({ page.text }, Modifier.keepsHeldRows(held)) { rows(page, shown, columns, face) }
        }
    } else {
        held.letGo()
        rows(page, shown, columns, face)
    }
}

/** Rows are made this far before they are seen. */
private val MARGIN = 160.dp
/** The rows made change this many at a time, not at every one scrolled by. */
private const val STEP = 2

internal object TerminalRows {
    /** The numbers of the rows to have: those from [bottom] rows above the
     *  page's end, [margin] pixels before and after what a window [window]
     *  pixels high shows. */
    fun near(page: TerminalPage, bottom: Int, window: Int, margin: Int, height: Int): IntRange {
        val more = (margin + height - 1) / height + STEP
        val last = page.end - bottom + more
        val first = page.end - bottom - (window + height - 1) / height - more
        return max(first, page.first)..min(last, page.end) - 1
    }
}

/** The rows a selection was begun on stay while the page scrolls, or it would
 *  lose its ends; until a tap lets go of it. */
private class HeldRows {
    private var holding by mutableStateOf(false)
    private var rows = IntRange.EMPTY

    fun hold() { if (!holding) holding = true }
    fun letGo() { if (holding) holding = false }

    /** [seen], and with it what is held. */
    fun with(seen: IntRange, page: TerminalPage): IntRange {
        var r = seen
        if (holding && !rows.isEmpty() && !seen.isEmpty()) r = min(rows.first, seen.first)..max(rows.last, seen.last)
        r = max(r.first, page.first)..min(r.last, page.end - 1)
        rows = r
        return r
    }
}

private fun Modifier.keepsHeldRows(held: HeldRows): Modifier = pointerInput(held) {
    awaitEachGesture {
        val down = awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
        var moved = false
        val lifted = withTimeoutOrNull(viewConfiguration.longPressTimeoutMillis) {
            while (true) {
                val e = awaitPointerEvent(PointerEventPass.Initial)
                val c = e.changes.firstOrNull { it.id == down.id } ?: break
                if ((c.position - down.position).getDistance() > viewConfiguration.touchSlop) moved = true
                if (!c.pressed) break
            }
            true
        }
        if (!moved) { if (lifted == null) held.hold() else held.letGo() }
    }
}

/** The rows [shown] of [page], each at its place in the whole of it. */
@Composable
private fun Rows(page: TerminalPage, shown: IntRange, columns: Int, face: TerminalRowFace) {
    Layout(
        content = { for (n in shown) key(n) { TerminalRow(page.rows[n - page.first], face) } },
    ) { measurables, constraints ->
        val rows = measurables.map { it.measure(Constraints()) }
        val width = max((max(columns, page.widest) * face.cell).roundToInt(), constraints.minWidth)
        layout(width, page.rows.size * face.height) {
            rows.forEachIndexed { i, row ->
                // Letters on the grid's own line: a row with Chinese in it is
                // a little taller, and pushed the rest of the screen down.
                row.placeWithLayer(0, (shown.first + i - page.first) * face.height + face.baseline - row[FirstBaseline])
            }
        }
    }
}

/** One row, drawn again only when it or what it is drawn with changes: a
 *  frame usually changes a line or two. */
@Composable
private fun TerminalRow(row: TerminalPage.Row, face: TerminalRowFace) {
    val drawn = remember(row, face) { DrawnRow(row, face) }
    val cells = drawn.cells
    if (cells == null) Text(drawn.text, style = face.style, color = face.colors.primary, softWrap = false, maxLines = 1)
    else Text(
        drawn.text, Modifier.drawBehind { with(drawn) { draw(face) } },
        style = face.style, color = face.colors.primary, softWrap = false, maxLines = 1, onTextLayout = { drawn.layout = it },
    )
}

/** A row's styled text and the cells painted behind it. */
private class DrawnRow(row: TerminalPage.Row, face: TerminalRowFace) {
    class Cells(val start: Int, val end: Int, val color: Color)

    val text: AnnotatedString
    val cells: List<Cells>?
    var layout: TextLayoutResult? = null

    init {
        var found: ArrayList<Cells>? = null
        val t = face.text(row) { start, end, color -> (found ?: ArrayList<Cells>().also { found = it }).add(Cells(start, end, color)) }
        // A selection joins the rows with nothing between: each says where it ends.
        text = buildAnnotatedString {
            append(t)
            append(SourceBlock.LINE)
        }
        cells = found
    }

    /** Exactly a row high, whatever fonts are in it: the colours of rows on
     *  top of each other meet without a seam. */
    fun DrawScope.draw(face: TerminalRowFace) {
        val laid = layout ?: return
        val top = laid.firstBaseline.roundToInt() - face.baseline
        for (c in cells ?: return) {
            val from = laid.getHorizontalPosition(c.start, true)
            val to = laid.getHorizontalPosition(c.end, true)
            drawRect(c.color, Offset(from, top.toFloat()), Size(to - from, face.height.toFloat()))
        }
    }
}
