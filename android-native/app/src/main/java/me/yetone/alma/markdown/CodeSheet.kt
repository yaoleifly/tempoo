package me.yetone.alma.markdown

import androidx.compose.foundation.layout.Spacer
import androidx.compose.material3.LocalContentColor
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Paint
import androidx.compose.ui.graphics.drawscope.ContentDrawScope
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.graphics.drawscope.drawIntoCanvas
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.layer.GraphicsLayer
import androidx.compose.ui.graphics.layer.drawLayer
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.layout.Measurable
import androidx.compose.ui.layout.MeasureResult
import androidx.compose.ui.layout.MeasureScope
import androidx.compose.ui.layout.findRootCoordinates
import androidx.compose.ui.node.DrawModifierNode
import androidx.compose.ui.node.GlobalPositionAwareModifierNode
import androidx.compose.ui.node.LayoutModifierNode
import androidx.compose.ui.node.ModifierNodeElement
import androidx.compose.ui.node.invalidateDraw
import androidx.compose.ui.node.invalidateMeasurement
import androidx.compose.ui.node.requireGraphicsContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFontFamilyResolver
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.text
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextDirection
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.constrainHeight
import androidx.compose.ui.unit.constrainWidth
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.LayoutDirection
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.support.Lru
import kotlin.math.abs
import kotlin.math.ceil
import kotlin.math.floor
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt

/** Rows laid out and recorded together: a few at a time in a long code, all of them at once in a short one. */
private const val ROWS = 4
private const val SHORT = 24

/** Rows beyond the screen. */
private const val AHEAD = 4

/** Characters of one row laid out together; a longer row (a file in one line) is cut into such parts. */
private const val PART = 256

/** The most characters that get colours. */
private const val COLOURED = 200_000

/** Compose keeps a size in 24 bits; this leaves room for what is around the code. */
private const val MOST_PX = 16_000_000

/**
 * The code of a block: only the rows on the screen, and a few beyond, are laid
 * out and drawn. As one [androidx.compose.material3.Text] an opened file was
 * laid out whole in the frame that showed it, and code being written was laid
 * out again from its first line at every step (postmortem 567).
 *
 * Every row is as high as a plain one, as on iOS: Chinese no longer pushes the
 * rows below it down.
 */
@Composable
internal fun CodeSheet(code: String, language: String, streaming: Boolean, modifier: Modifier = Modifier) {
    val dark = LocalDark.current
    val pages = remember { CodePages() }
    val page = pages.of(code)
    val paint = codePaint(page, code, language, dark, streaming)
    val clock = if (streaming) LocalWritingClock.current else null
    val growth = remember(clock) { clock?.let { Growth() } }
    growth?.grew(page.text.length, clock!!.peek)
    val drawn = CodeSheetElement(page, paint, codeLook(), LocalContentColor.current, growth, clock)
    Spacer(modifier.semantics { text = AnnotatedString(code) }.then(drawn))
}

/** The colours of [page]; those of an earlier state of it until its own are made. */
@Composable
private fun codePaint(page: CodePage, code: String, language: String, dark: Boolean, streaming: Boolean): CodePaint? {
    if (streaming || code.length > COLOURED) return null
    val at = remember(code, language, dark) {
        val key = Triple(code, language, dark)
        CodePaint.kept(code, language, dark) ?: if (code.length <= 256) CodePaint.make(key, page) else null
    }
    if (at != null) return at
    val made by produceState<CodePaint?>(null, code, language, dark) {
        value = withContext(Dispatchers.Default) { CodePaint.make(Triple(code, language, dark), page) }
    }
    return made?.takeIf { it.dark == dark && it.language == language && page.text.startsWith(it.text) }
}

// MARK: - The rows

/** A code cut into its lines, tabs spelled out. */
internal class CodePage(val text: String, private val starts: IntArray, val count: Int, val columns: Int, val mixed: IntRange) {
    fun start(row: Int) = starts[row]

    /** Where [row] ends, without its line break. */
    fun end(row: Int) = if (row + 1 < count) starts[row + 1] - 1 else text.length

    /** The row that holds the character at [offset]. */
    fun row(offset: Int): Int {
        val at = java.util.Arrays.binarySearch(starts, 0, count, offset)
        return if (at >= 0) at else -at - 2
    }

    companion object {
        /** [code]'s rows. [before] is an earlier state of it that [code] goes on from: only its last row is cut again. */
        fun of(code: String, before: CodePage? = null, beforeCode: String = ""): CodePage {
            var columns = 1
            var mixed = IntRange.EMPTY
            var weight = 0f
            fun widest(text: String, from: Int, to: Int) {
                var other = 0
                for (i in from until to) if (text[i].code >= 0x300) other++
                if (other == 0) { columns = max(columns, to - from); return }
                val w = to - from + other * 0.7f
                if (w > weight) { weight = w; mixed = from until to }
            }

            var starts: IntArray
            var count: Int
            val text: String
            if (before != null) {
                val kept = before.starts[before.count - 1]
                val last = beforeCode.lastIndexOf('\n') + 1
                val more = expandTabs(code.substring(last))
                text = if (kept == 0) more else buildString(kept + more.length) { append(before.text, 0, kept).append(more) }
                starts = before.starts
                count = before.count
                columns = before.columns
                if (!before.mixed.isEmpty()) widest(text, before.mixed.first, before.mixed.last + 1)
            } else {
                text = expandTabs(code)
                starts = IntArray(max(8, min(text.length / 24 + 1, 1 shl 16)))
                count = 1
            }
            var from = starts[count - 1]
            while (true) {
                val at = text.indexOf('\n', from)
                widest(text, from, if (at < 0) text.length else at)
                if (at < 0) break
                from = at + 1
                if (count == starts.size) starts = starts.copyOf(count * 2)
                starts[count++] = from
            }
            return CodePage(text, starts, count, columns, mixed)
        }
    }
}

/** The page of a code that may still be growing. */
internal class CodePages {
    private var code = ""
    private var page: CodePage? = null

    fun of(code: String): CodePage {
        val last = page
        if (last != null && last.count > 0 && (code === this.code || code == this.code)) return last
        val goesOn = last != null && code.length > this.code.length && code.startsWith(this.code)
        return CodePage.of(code, last.takeIf { goesOn }, this.code).also { page = it; this.code = code }
    }
}

// MARK: - The colours

/** The colours of a text, found by where they are: a piece of it takes its own
 *  without going through all the others. */
internal class CodePaint(val text: String, val language: String, val dark: Boolean, private val spans: List<AnnotatedString.Range<SpanStyle>>) {
    /** The spans that touch each [SPAN] characters, in their order; the later one wins where two meet. */
    private val near: Array<IntArray>
    /** The ones over a lot of text (the text's own colour), which would be in every list. */
    private val wide: IntArray

    init {
        val lists = arrayOfNulls<IntArray>(text.length / SPAN + 1)
        val sizes = IntArray(lists.size)
        val over = ArrayList<Int>()
        for ((n, s) in spans.withIndex()) {
            if (s.start >= s.end) continue
            val a = s.start / SPAN
            val b = (s.end - 1) / SPAN
            if (b - a > 32) { over.add(n); continue }
            for (k in a..min(b, lists.size - 1)) {
                var l = lists[k] ?: IntArray(16).also { lists[k] = it }
                if (sizes[k] == l.size) l = l.copyOf(l.size * 2).also { lists[k] = it }
                l[sizes[k]++] = n
            }
        }
        near = Array(lists.size) { lists[it]?.copyOf(sizes[it]) ?: NONE }
        wide = over.toIntArray()
    }

    /** [from] until [to] of [page], which this text or the start of it is, in its colours. */
    fun cut(page: CodePage, from: Int, to: Int): AnnotatedString {
        val plain = page.text.substring(from, to)
        val end = min(to, text.length)
        if (from >= end) return AnnotatedString(plain)
        val found = java.util.TreeSet<Int>()
        for (n in wide) found.add(n)
        for (k in from / SPAN..(end - 1) / SPAN) for (n in near[k]) found.add(n)
        val own = ArrayList<AnnotatedString.Range<SpanStyle>>(found.size)
        for (n in found) {
            val s = spans[n]
            val a = max(s.start, from)
            val b = min(s.end, end)
            if (a < b) own.add(AnnotatedString.Range(s.item, a - from, b - from))
        }
        return AnnotatedString(plain, own)
    }

    companion object {
        private const val SPAN = 512
        private val NONE = IntArray(0)

        /** By how much text they hold: a few files, or a lot of short code. */
        private val kept = Lru<Triple<String, String, Boolean>, CodePaint>(1_000_000) { it.text.length + 500 }

        fun kept(code: String, language: String, dark: Boolean) = kept.get(Triple(code, language, dark))

        /** Those of a block that is about to be shown. */
        fun ahead(code: String, language: String, dark: Boolean) {
            val key = Triple(code, language, dark)
            if (code.length <= COLOURED && kept.get(key) == null) make(key, CodePage.of(code))
        }

        fun make(key: Triple<String, String, Boolean>, page: CodePage): CodePaint = kept.get(key) ?: run {
            val (_, language, dark) = key
            CodePaint(page.text, language, dark, Highlighter.styled(page.text, language, dark).spanStyles).also { kept.put(key, it) }
        }
    }
}

// MARK: - How a row looks

/** The font of the code, and where its rows are: [pitch] apart, their letters [baseline] below the top of their text,
 *  which begins [lift] above its row, as [fitLines] has it. */
internal class CodeLook(
    val font: TextStyle, val pitch: Int, val baseline: Float, val lift: Int, val cell: Float, val measurer: TextMeasurer,
    val density: Density, val fonts: FontFamily.Resolver,
) {
    fun of(text: AnnotatedString): TextLayoutResult = measurer.measure(text, font, softWrap = false)

    companion object {
        private var last: CodeLook? = null

        /** The same for every block; made on the main thread. */
        fun of(density: Density, fonts: FontFamily.Resolver): CodeLook {
            last?.let { if (it.density == density && it.fonts === fonts) return it }
            // One paragraph per row, each from the left whatever is written in it.
            val font = IosFont.code.copy(textDirection = TextDirection.Ltr)
            val measurer = TextMeasurer(fonts, density, LayoutDirection.Ltr, cacheSize = 0)
            val two = measurer.measure("0".repeat(50) + "\n0", font, softWrap = false)
            val pitch = (two.getLineBaseline(1) - two.getLineBaseline(0)).roundToInt()
            return CodeLook(font, pitch, two.getLineBaseline(0), max(0, two.size.height - 2 * pitch) / 2, two.multiParagraph.maxIntrinsicWidth / 50, measurer, density, fonts).also { last = it }
        }
    }
}

@Composable
private fun codeLook(): CodeLook {
    val density = LocalDensity.current
    val fonts = LocalFontFamilyResolver.current
    return remember(density, fonts) { CodeLook.of(density, fonts) }
}

// MARK: - Drawing

private data class CodeSheetElement(
    val page: CodePage, val paint: CodePaint?, val look: CodeLook, val color: Color, val growth: Growth?, val clock: WritingClock?,
) : ModifierNodeElement<CodeSheetNode>() {
    override fun create() = CodeSheetNode(page, paint, look, color, growth, clock)
    override fun update(node: CodeSheetNode) = node.set(this.page, paint, look, color, growth, clock)
}

/** A few rows in a layer of their own: a list that scrolls records only the rows that come in. */
private class CodeRows(val parts: List<CodePart>, val y: Int) {
    var layer: GraphicsLayer? = null
    var stale = true
}

/** Characters [from] until [to] at ([x], [y]) of their [CodeRows]; laid out when first drawn. */
private class CodePart(val from: Int, val to: Int, val x: Float, val y: Float, val width: Float, var layout: TextLayoutResult?)

private class CodeSheetNode(
    private var page: CodePage, private var paint: CodePaint?, private var look: CodeLook,
    private var color: Color, private var growth: Growth?, private var clock: WritingClock?,
) : Modifier.Node(), LayoutModifierNode, DrawModifierNode, GlobalPositionAwareModifierNode {
    /** What is laid out, by its place in the rows. */
    private val made = HashMap<Int, CodeRows>()
    private var blocks = IntRange.EMPTY
    /** Rows to a layer. */
    private var step = stepOf(page, growth)
    /** The window, seen from here. */
    private var window: Rect? = null
    private var ahead = 0
    private var left = 0f
    private var right = 0f
    private var size = sizeOf(page, look)

    override val shouldAutoInvalidate get() = false

    fun set(page: CodePage, paint: CodePaint?, look: CodeLook, color: Color, growth: Growth?, clock: WritingClock?) {
        val old = this.page
        val step = stepOf(page, growth)
        if (look !== this.look || paint !== this.paint || step != this.step) drop { true }
        else if (page !== old) {
            // What was there before stands; from the first letter that changed on it is laid out again.
            val same = if (page.text.startsWith(old.text)) old.count - 1 else 0
            if (same == 0) drop { true } else drop { (it + 1) * step > same }
        }
        val redraw = page !== old || look !== this.look || paint !== this.paint || color != this.color || growth !== this.growth
        if (color != this.color) made.values.forEach { it.stale = true }
        this.step = step
        this.page = page; this.paint = paint; this.look = look; this.color = color; this.growth = growth; this.clock = clock
        val now = sizeOf(page, look)
        if (now != size) { size = now; invalidateMeasurement() }
        if (redraw) { cover(); invalidateDraw() }
    }

    private fun sizeOf(page: CodePage, look: CodeLook): Long {
        var wide = page.columns * look.cell
        if (!page.mixed.isEmpty()) wide = max(wide, widthOf(page, look, page.mixed.first, page.mixed.last + 1))
        val w = min(ceil(wide).toInt(), MOST_PX)
        val h = min(page.count.toLong() * look.pitch, MOST_PX.toLong())
        return (w.toLong() shl 32) or h
    }

    private inline fun drop(which: (Int) -> Boolean) {
        val all = made.entries.iterator()
        while (all.hasNext()) {
            val (n, rows) = all.next()
            if (!which(n)) continue
            rows.layer?.let { requireGraphicsContext().releaseGraphicsLayer(it) }
            all.remove()
        }
    }

    override fun onDetach() {
        drop { true }
        blocks = IntRange.EMPTY
        window = null
    }

    private fun stepOf(page: CodePage, growth: Growth?) = if (growth == null && page.count <= SHORT) SHORT else ROWS

    private var measured: Pair<String, Float>? = null

    private fun widthOf(page: CodePage, look: CodeLook, from: Int, to: Int): Float {
        val row = page.text.substring(from, to)
        measured?.let { if (it.first == row) return it.second }
        var x = 0f
        var a = 0
        while (a < row.length) {
            val b = partEnd(row, a, row.length)
            x += look.of(AnnotatedString(row.substring(a, b))).multiParagraph.maxIntrinsicWidth
            a = b
        }
        measured = row to x
        return x
    }

    override fun MeasureScope.measure(measurable: Measurable, constraints: Constraints): MeasureResult {
        val p = measurable.measure(Constraints.fixed(0, 0))
        return layout(constraints.constrainWidth((size shr 32).toInt()), constraints.constrainHeight((size and 0xffffffffL).toInt())) { p.place(0, 0) }
    }

    /** Runs before the frame is drawn, whenever a list moves the block: rows that come in are there in the same frame. */
    override fun onGloballyPositioned(coordinates: LayoutCoordinates) {
        // The whole window, not the part a list or a page shows: a page that slides in has its code from the start.
        val root = coordinates.findRootCoordinates()
        val top = coordinates.localPositionOf(root, Offset.Zero)
        val foot = coordinates.localPositionOf(root, Offset(root.size.width.toFloat(), root.size.height.toFloat()))
        // The first frame takes what it shows; the ones after it a few rows more each way.
        ahead = if (window == null) 0 else AHEAD
        window = Rect(top, foot)
        if (cover()) invalidateDraw()
    }

    /** Sets which rows are drawn; whether they are others than before. */
    private fun cover(): Boolean {
        val window = window ?: return false
        val high = (look.pitch * step).toFloat()
        val more = ahead * look.pitch
        val last = (page.count - 1) / step
        val from = floor((window.top - more) / high).toInt()
        val to = floor((window.bottom + more) / high).toInt()
        val now = if (to < 0 || from > last) IntRange.EMPTY else max(from, 0)..min(to, last)
        // Sideways only rows longer than a part have pieces to leave out.
        val wide = PART * look.cell / 2
        val a = floor(window.left / wide) * wide - wide
        val b = ceil(window.right / wide) * wide + wide
        val sideways = (a != left || b != right) && (page.columns > PART || !page.mixed.isEmpty())
        if (now == blocks && !sideways) return false
        if (sideways) made.values.forEach { it.stale = true }
        blocks = now; left = a; right = b
        drop { it < now.first - 2 || it > now.last + 2 }
        return true
    }

    override fun ContentDrawScope.draw() {
        val growth = growth
        val clock = clock
        if (growth == null || clock == null || growth.count == 0) return rows()
        val now = clock.now
        growth.settle(now)
        if (growth.count == 0 || growth.from(0) >= page.text.length) return rows()
        // The newest letters fade in ([comingUp]): what they are on is drawn apart, and taken back by as much as they still lack.
        val top = page.row(growth.from(0)) * look.pitch.toFloat() - look.lift
        val beside = size.width
        if (top > 0f) clipRect(-beside, -beside, size.width + beside, top) { rows() }
        val coming = Rect(-beside, top, size.width + beside, size.height + look.pitch)
        drawIntoCanvas { canvas ->
            canvas.saveLayer(coming, Paint())
            clipRect(coming.left, coming.top, coming.right, coming.bottom) { rows() }
            for (k in 0 until growth.count) fade(growth.from(k), min(growth.until(k), page.text.length), 1f - growth.level(k, now))
            canvas.restore()
        }
    }

    private fun DrawScope.rows() {
        for (b in blocks) {
            val rows = block(b)
            val layer = rows.layer ?: requireGraphicsContext().createGraphicsLayer().also { rows.layer = it }
            if (rows.stale || layer.isReleased) {
                rows.stale = false
                layer.topLeft = IntOffset(0, rows.y)
                layer.record(size = IntSize(min(size.width.toInt(), 4096).coerceAtLeast(1), look.pitch * step)) {
                    for (part in rows.parts) if (shows(part)) drawText(laid(part), color, Offset(part.x, part.y))
                }
            }
            drawLayer(layer)
        }
    }

    private fun shows(part: CodePart) = part.x <= right && part.x + part.width >= left

    private fun DrawScope.fade(from: Int, to: Int, alpha: Float) {
        if (from >= to) return
        for (b in max(blocks.first, page.row(from) / step)..min(blocks.last, page.row(to - 1) / step)) block(b).let { rows -> for (part in rows.parts) {
            val a = max(from, part.from)
            val z = min(to, part.to)
            if (a >= z || !shows(part)) continue
            translate(part.x, rows.y + part.y) {
                drawPath(laid(part).getPathForRange(a - part.from, z - part.from), Color.Black, alpha = alpha, blendMode = BlendMode.DstOut)
            }
        } }
    }

    private fun laid(part: CodePart) = part.layout ?: look.of(cut(part.from, part.to)).also { part.layout = it }

    private fun cut(from: Int, to: Int) = paint?.cut(page, from, to) ?: AnnotatedString(page.text.substring(from, to))

    private fun block(b: Int): CodeRows = made.getOrPut(b) {
        val first = b * step
        val end = min(page.count, first + step)
        val parts = ArrayList<CodePart>(end - first)
        var r = first
        while (r < end) {
            var next = r
            while (next < end && plain(next)) next++
            val l = if (next > r) together(r, next) else null
            if (l != null) {
                parts.add(CodePart(page.start(r), page.end(next - 1), 0f, (r - first) * look.pitch.toFloat(), l.size.width.toFloat(), l))
                r = next
            } else {
                do row(r, (r - first) * look.pitch, parts) while (++r < next)
            }
        }
        CodeRows(parts, first * look.pitch - look.lift)
    }

    /** Nothing in the row is from a font with higher letters, and it is no longer than a part. */
    private fun plain(r: Int): Boolean {
        val end = page.end(r)
        if (end - page.start(r) > PART) return false
        for (i in page.start(r) until end) if (page.text[i].code >= 0x2e80) return false
        return true
    }

    /** The rows [first] until [end] as one text, unless one of them came out higher than a plain row. */
    private fun together(first: Int, end: Int): TextLayoutResult? {
        val l = look.of(cut(page.start(first), page.end(end - 1)))
        for (i in 0 until l.lineCount) if (abs(l.getLineBaseline(i) - look.baseline - i * look.pitch) > 0.6f) return null
        return l
    }

    /** A row by itself, its letters on the line they'd be on in a plain one. */
    private fun row(r: Int, y: Int, into: MutableList<CodePart>) {
        var a = page.start(r)
        val end = page.end(r)
        var x = 0f
        while (a < end) {
            val b = partEnd(page.text, a, end)
            var plain = true
            for (i in a until b) if (page.text[i].code >= 0x300) { plain = false; break }
            val l = if (plain && end - page.start(r) > PART) null else look.of(cut(a, b))
            val width = l?.multiParagraph?.maxIntrinsicWidth ?: ((b - a) * look.cell)
            val up = if (l == null) 0f else (look.baseline - l.firstBaseline).roundToInt().toFloat()
            into.add(CodePart(a, b, x, y + up, width, l))
            x += width
            a = b
        }
    }

    /** Where the part of a row that starts at [from] ends: after a space if there is one near, never inside a character. */
    private fun partEnd(text: String, from: Int, end: Int): Int {
        if (end - from <= PART) return end
        val most = from + PART
        for (i in most downTo most - 32) if (text[i - 1] == ' ' && text[i] != ' ') return i
        var e = most
        while (e > most - 32 && (text[e].isLowSurrogate() || text[e - 1] == '\u200d' || text[e] == '\u200d' || text[e] in '\ufe00'..'\ufe0f' ||
                Character.getType(text[e]).let { it == Character.NON_SPACING_MARK.toInt() || it == Character.COMBINING_SPACING_MARK.toInt() })
        ) e--
        return e
    }
}
