// A box of code that a list builds a few lines at a time: what a command
// printed, a file's changes. Eight lines are one text, and only the ones near
// the screen exist, so a long output opens as fast as a short one.

package me.yetone.alma.artifacts

import android.content.ClipData
import android.os.Handler
import android.os.Looper
import android.util.LruCache
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.State
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.platform.ClipEntry
import androidx.compose.ui.platform.Clipboard
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalTextToolbar
import androidx.compose.ui.platform.TextToolbar
import androidx.compose.ui.platform.TextToolbarStatus
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextDirection
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.conflate
import kotlinx.coroutines.withContext
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.pitch
import me.yetone.alma.design.semibold
import me.yetone.alma.markdown.CodeUrl
import me.yetone.alma.markdown.expandTabs
import kotlin.math.ceil
import kotlin.math.max
import kotlin.math.min

/** Text up to this long is worked out where it is shown, in time for the first
 *  frame; anything longer off the main thread. */
internal const val CODE_AT_ONCE = 8_000

/** A text of more characters than this ends early: a clipboard, and a reader, take no more. */
internal const val CODE_MOST = 200_000

// MARK: - How a row looks

/** How wide a box of code has to be: its longest row of plain characters, and
 *  its longest row with others (Chinese, emoji), which only measuring can tell. */
internal class RowsWidth {
    var columns = 1; private set
    var mixed = ""; private set
    private var weight = 0f

    fun add(row: String) {
        var other = 0
        for (c in row) if (c.code >= 0x300) other++
        if (other == 0) { columns = max(columns, row.length); return }
        val w = row.length + other * 0.7f
        if (w > weight) { weight = w; mixed = row }
    }
}

/** The font of a box's rows and how far apart they are, in whole pixels: the
 *  text, its line numbers and the colour behind a line all count in [row]s. */
@Immutable
internal class RowLook(val font: TextStyle, val row: Int, private val cell: Float, private val measurer: TextMeasurer) {
    private val widths = LruCache<RowsWidth, Int>(16)

    /** The widest row's pixels. Compose can't hold a box much wider than this cap. */
    fun width(rows: RowsWidth): Int = widths[rows] ?: run {
        val plain = rows.columns * cell
        val mixed = if (rows.mixed.isEmpty()) 0f else measurer.measure(rows.mixed, font, softWrap = false).size.width + cell * 2
        min(ceil(max(plain, mixed)).toInt() + 1, 200_000).also { widths.put(rows, it) }
    }
}

/** Rows of [style], each as tall as one line of it alone plus [pad] over and under. */
@Composable
internal fun rememberRowLook(style: TextStyle, pad: Dp = 0.dp): RowLook {
    val measurer = rememberTextMeasurer()
    val density = LocalDensity.current
    return remember(style, pad, density) {
        val line = measurer.measure("0", style).size.height
        val row = line + pad.roundPx(density) * 2
        val font = with(density) { style.pitch((row - 0.01f).toSp()) }.copy(textDirection = TextDirection.Ltr)
        RowLook(font, row, measurer.measure("0".repeat(50), style).size.width / 50f, measurer)
    }
}

private fun Dp.roundPx(density: Density) = with(density) { roundToPx() }

/** One piece of a box that several rows of a list make up: the corners are the
 *  [first] and [last] piece's, the hairline runs on through all of them. */
internal fun Modifier.boxPiece(first: Boolean, last: Boolean, fill: Color, line: Color? = null): Modifier {
    val top = if (first) Theme.Radius.code else 0.dp
    val bottom = if (last) Theme.Radius.code else 0.dp
    val box = if (first || last) clip(RoundedCornerShape(top, top, bottom, bottom)) else this
    if (line == null) return box.background(fill)
    return box.drawWithContent {
        drawRect(fill)
        drawContent()
        val s = ceil(1.dp.toPx())
        if (!first && !last) {
            drawRect(line, Offset.Zero, Size(s, size.height))
            drawRect(line, Offset(size.width - s, 0f), Size(s, size.height))
        } else {
            val r = Theme.Radius.code.toPx()
            // The part of the outline that belongs to the next piece falls outside this one.
            val over = if (first) 0f else r + s
            val under = if (last) 0f else r + s
            clipRect {
                drawRoundRect(
                    line, Offset(s / 2, s / 2 - over), Size(size.width - s, size.height - s + over + under),
                    CornerRadius(r - s / 2), Stroke(s),
                )
            }
        }
    }
}

/** The box while its text is being worked out. */
@Composable
internal fun BoxPending(modifier: Modifier = Modifier) {
    Box(
        modifier.fillMaxWidth().clip(RoundedCornerShape(Theme.Radius.code)).background(Theme.Surface.code).padding(16.dp),
        contentAlignment = Alignment.Center,
    ) {
        CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp, color = Sys.secondaryLabel)
    }
}

// MARK: - A command's output

internal class CodeBlock(val rows: Int, val text: AnnotatedString)

/** [of], cut into texts of a few rows each. */
@Immutable
internal class CodeBlocks(val of: String, val blocks: List<CodeBlock>, val width: RowsWidth)

/** A line longer than this goes on on the next row. */
private const val CODE_COLUMNS = 160

/**
 * One row per line, long lines continued on further rows. A single text
 * holding a long output grew past what the renderer will draw and the box
 * came up empty (same failure as `SourceView`).
 */
internal fun codeBlocks(text: String): CodeBlocks {
    val blocks = ArrayList<CodeBlock>()
    val width = RowsWidth()
    var body = AnnotatedString.Builder()
    var rows = 0
    fun close(mark: Char) {
        body.append(mark)
        blocks.add(CodeBlock(rows, body.toAnnotatedString()))
        body = AnnotatedString.Builder(); rows = 0
    }
    val cut = if (text.length > CODE_MOST) text.take(CODE_MOST) + "\n…" else text
    for (raw in cut.splitToSequence('\n')) {
        val line = expandTabs(raw.removeSuffix("\r"))
        // Its addresses open (CodeUrl), in the output's colour, a long one from any of its rows.
        val linked = CodeUrl.linked(line)
        var s = 0
        do {
            var e = min(line.length, s + CODE_COLUMNS)
            if (e < line.length && line[e - 1].isHighSurrogate()) e--
            if (rows > 0) body.append('\n')
            body.append(linked, s, e)
            width.add(line.substring(s, e))
            s = e
            val mark = if (e < line.length) SourceBlock.WRAP else SourceBlock.LINE
            if (++rows == SourceBlock.ROWS) close(mark) else if (e < line.length) body.append(mark)
        } while (s < line.length)
    }
    if (rows > 0) close(SourceBlock.LINE)
    return CodeBlocks(text, blocks, width)
}

/** [text]'s blocks: null while a long one is being worked out, the last ones while it grows. */
@Composable
internal fun rememberCode(text: String): State<CodeBlocks?> {
    val now = rememberUpdatedState(text)
    val made = remember { mutableStateOf(if (text.length <= CODE_AT_ONCE) codeBlocks(text) else null) }
    LaunchedEffect(made) {
        snapshotFlow { now.value }.conflate().collect { t ->
            if (made.value?.of != t) made.value = withContext(Dispatchers.Default) { codeBlocks(t) }
        }
    }
    return made
}

/** A titled box of [code]; its long lines scroll sideways together. */
internal fun LazyListScope.codeItems(key: String, title: String, code: CodeBlocks?, look: RowLook, scroll: ScrollState, top: Dp, tint: Color? = null) {
    item(key = "$key-title") { T(title, IosFont.caption.semibold, Sys.secondaryLabel, Modifier.padding(top = top, bottom = 6.dp)) }
    if (code == null) {
        item(key = "$key-pending") { BoxPending() }
        return
    }
    val last = code.blocks.size - 1
    val width = look.width(code.width)
    itemsIndexed(code.blocks, key = { i, _ -> "$key-$i" }, contentType = { _, _ -> "code" }) { i, block ->
        Box(Modifier.fillMaxWidth().boxPiece(i == 0, i == last, Theme.Surface.code).horizontalScroll(scroll)) {
            Text(
                block.text,
                Modifier
                    .padding(start = 12.dp, end = 12.dp, top = if (i == 0) 12.dp else 0.dp, bottom = if (i == last) 12.dp else 0.dp)
                    .width(with(LocalDensity.current) { width.toDp() })
                    .fitRows(look.font.lineHeight, block.rows),
                color = tint ?: Sys.label, style = look.font, softWrap = false,
            )
        }
    }
}

// MARK: - Copying

/**
 * What a selection copies out of a sheet whose code is built as it scrolls:
 * the code's own lines. "Select all" reaches only the rows on screen, so once
 * it is tapped the sheet's whole text ([all]) is what gets copied, until the
 * selection is changed by hand.
 */
private class SheetCopy(private val bar: TextToolbar, private val system: Clipboard, private val all: () -> String) :
    TextToolbar, Clipboard by system {
    private var whole = false
    private var taking = false

    // Said to be shown while everything is selected: then the selection's end always reaches hide().
    override val status: TextToolbarStatus get() = if (whole) TextToolbarStatus.Shown else bar.status

    override fun hide() {
        whole = false
        bar.hide()
    }

    override fun showMenu(
        rect: Rect, onCopyRequested: (() -> Unit)?, onPasteRequested: (() -> Unit)?, onCutRequested: (() -> Unit)?,
        onSelectAllRequested: (() -> Unit)?,
    ) = showMenu(rect, onCopyRequested, onPasteRequested, onCutRequested, onSelectAllRequested, null)

    override fun showMenu(
        rect: Rect, onCopyRequested: (() -> Unit)?, onPasteRequested: (() -> Unit)?, onCutRequested: (() -> Unit)?,
        onSelectAllRequested: (() -> Unit)?, onAutofillRequested: (() -> Unit)?,
    ) {
        val copy = onCopyRequested?.let { { taking = whole; it() } }
        // Rows that came on screen since aren't selected yet.
        if (whole) onSelectAllRequested?.invoke()
        val selectAll = if (whole) null else onSelectAllRequested?.let {
            {
                whole = true
                it()
                // The menu goes away with the tap; Copy is what it was for.
                Handler(Looper.getMainLooper()).post { if (whole && copy != null) bar.showMenu(rect, copy, null, null, null, null) }
                Unit
            }
        }
        bar.showMenu(rect, copy, onPasteRequested, onCutRequested, selectAll, onAutofillRequested)
    }

    override suspend fun setClipEntry(clipEntry: ClipEntry?) {
        val everything = whole || taking
        taking = false
        val text = clipEntry?.clipData?.takeIf { it.itemCount > 0 }?.getItemAt(0)?.text ?: return system.setClipEntry(clipEntry)
        system.setClipEntry(ClipEntry(ClipData.newPlainText("text", if (everything) all().take(CODE_MOST) else SourceBlock.copied(text.toString()))))
    }
}

/** Selectable content whose code comes from [codeItems] or [diffItems]; [all] is everything it says. */
@Composable
internal fun CodeSelection(all: () -> String, modifier: Modifier = Modifier, content: @Composable () -> Unit) {
    val bar = LocalTextToolbar.current
    val system = LocalClipboard.current
    val text = rememberUpdatedState(all)
    val copy = remember(bar, system) { SheetCopy(bar, system) { text.value() } }
    CompositionLocalProvider(LocalTextToolbar provides copy, LocalClipboard provides copy) { SelectionContainer(modifier, content) }
}
