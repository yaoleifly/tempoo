// A file's changes as a list builds them: eight lines to a text with their
// numbers beside it, the colour behind each line drawn, not laid out. Read and
// coloured off the main thread, so a long change opens as fast as a short one.

package me.yetone.alma.artifacts

import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.text.selection.DisableSelection
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.snapshots.SnapshotStateList
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.bold
import me.yetone.alma.design.monospaced
import me.yetone.alma.markdown.Highlighter
import me.yetone.alma.markdown.expandTabs
import kotlin.math.max

/** More rows of one change than anyone reads on a phone. */
internal const val DIFF_ROWS = 10_000

/** A longer line ends in "…": Compose can't lay out a row of any width. */
private const val DIFF_COLUMNS = 4_000

/** Longer sides stay in one colour. */
private const val HIGHLIGHT_CAP = 40_000

// MARK: - Model

/** What a change replaced, by what; [firstLine] is where the file has it. */
internal data class DiffSides(val old: String, val new: String, val firstLine: Int = 1) {
    val rows by lazy { LineDiff.rows(LineDiff.diff(old, new)) }

    /** Its lines as one text, for a copy of everything. */
    fun text() = rows.mapNotNull { (it as? LineDiff.Row.LineRow)?.line?.text?.removeSuffix("\r") }.joinToString("\n")

    fun plain(cap: Int) = diffBlocks(rows, firstLine, cap, of = this)

    fun colored(language: String, dark: Boolean, cap: Int): DiffBlocks? {
        val o = Shown.of(old, language, dark)
        val n = Shown.of(new, language, dark)
        return if (o == null && n == null) null else diffBlocks(rows, firstLine, cap, o, n, this)
    }
}

internal sealed class DiffBlock {
    /** Up to eight lines one after another. A column with no number in it is null. */
    class Lines(val ops: List<LineDiff.Op>, val oldNumbers: String?, val newNumbers: String?, val code: AnnotatedString) : DiffBlock() {
        val signs = if (ops.all { it == LineDiff.Op.Equal }) null else ops
    }

    class Gap(val count: Int) : DiffBlock()
}

/** [digits] is the longest line number's, [more] how many rows were left out, [of] what they show. */
@Immutable
internal class DiffBlocks(val blocks: List<DiffBlock>, val digits: Int, val width: RowsWidth, val more: Int, val of: DiffSides? = null)

/** A line as the row shows it. */
private fun shown(line: String): String {
    val s = expandTabs(line.removeSuffix("\r"))
    if (s.length <= DIFF_COLUMNS) return s
    val end = if (s[DIFF_COLUMNS - 1].isHighSurrogate()) DIFF_COLUMNS - 1 else DIFF_COLUMNS
    return s.substring(0, end) + "…"
}

/** One side of a change, coloured as a whole: line n runs from `starts[n]` to before `starts[n + 1]`. */
internal class Shown private constructor(val text: AnnotatedString, val starts: IntArray) {
    companion object {
        fun of(side: String, language: String, dark: Boolean): Shown? {
            if (language.isEmpty() || side.isEmpty() || side.length > HIGHLIGHT_CAP) return null
            val lines = LineDiff.lines(side)
            val starts = IntArray(lines.size + 1)
            val all = buildString {
                lines.forEachIndexed { i, line ->
                    starts[i] = length
                    append(shown(line)).append('\n')
                }
                starts[lines.size] = length
            }
            val colored = Highlighter.attributed(all, language, dark)
            return if (colored.length == all.length) Shown(colored, starts) else null
        }
    }
}

/** [rows] as a list shows them, in the colours of the sides they come from. */
internal fun diffBlocks(
    rows: List<LineDiff.Row>, firstLine: Int = 1, cap: Int = DIFF_ROWS, old: Shown? = null, new: Shown? = null,
    of: DiffSides? = null,
): DiffBlocks {
    val blocks = ArrayList<DiffBlock>()
    val width = RowsWidth()
    var highest = 1
    val run = ArrayList<LineDiff.Line>(SourceBlock.ROWS)

    fun numbers(of: (LineDiff.Line) -> Int?): String? {
        if (run.all { of(it) == null }) return null
        return run.joinToString("\n") { l -> of(l)?.let { (it + firstLine - 1).toString() } ?: "" }
    }

    fun close() {
        if (run.isEmpty()) return
        val code = AnnotatedString.Builder()
        var i = 0
        while (i < run.size) {
            val line = run[i]
            if (i > 0) code.append('\n')
            val removed = line.op == LineDiff.Op.Delete
            val side = if (removed) old else new
            val at = (if (removed) line.oldNumber else line.newNumber)?.minus(1)
            if (side == null || at == null || at !in 0 until side.starts.size - 1) {
                code.append(shown(line.text)); i++; continue
            }
            // Lines that follow each other on their side go in as one piece, their colours whole.
            var n = 1
            while (i + n < run.size) {
                val next = run[i + n]
                if ((next.op == LineDiff.Op.Delete) != removed) break
                if ((if (removed) next.oldNumber else next.newNumber) != at + n + 1) break
                n++
            }
            n = n.coerceAtMost(side.starts.size - 1 - at)
            code.append(side.text, side.starts[at], side.starts[at + n] - 1)
            i += n
        }
        // Compose puts the texts of a selection together with nothing between: this mark is the line break.
        code.append(SourceBlock.LINE)
        blocks.add(DiffBlock.Lines(run.map { it.op }, numbers { it.oldNumber }, numbers { it.newNumber }, code.toAnnotatedString()))
        run.clear()
    }

    for (row in if (rows.size > cap) rows.subList(0, cap) else rows) {
        when (row) {
            is LineDiff.Row.Gap -> { close(); blocks.add(DiffBlock.Gap(row.count)) }
            is LineDiff.Row.LineRow -> {
                run.add(row.line)
                highest = max(highest, max(row.line.oldNumber ?: 0, row.line.newNumber ?: 0))
                width.add(shown(row.line.text))
                if (run.size == SourceBlock.ROWS) close()
            }
        }
    }
    close()
    return DiffBlocks(blocks, max(2, (highest + firstLine - 1).toString().length), width, max(0, rows.size - cap), of)
}

private class MadeDiffs(val of: List<DiffSides>, val list: SnapshotStateList<DiffBlocks?>)

/** The blocks of [changes] to the file at [path], a long one null until it is
 *  worked out; while they grow, the last ones. The colours come a moment later. */
@Composable
internal fun rememberDiffs(path: String, changes: List<DiffSides>, cap: Int = DIFF_ROWS): List<DiffBlocks?> {
    val dark = LocalDark.current
    val language = remember(path) { Highlighter.language(path) }
    val before = remember { arrayOfNulls<MadeDiffs>(1) }
    val made = remember(changes, cap) {
        val short = changes.sumOf { it.old.length + it.new.length } <= CODE_AT_ONCE
        val was = before[0]
        val list = mutableStateListOf<DiffBlocks?>()
        changes.forEachIndexed { i, c ->
            val same = was?.of?.indexOf(c) ?: -1
            list.add(
                when {
                    same >= 0 -> was?.list?.getOrNull(same)
                    short -> c.plain(cap)
                    was?.of?.size == changes.size -> was.list[i]
                    else -> null
                },
            )
        }
        MadeDiffs(changes, list).also { before[0] = it }
    }
    LaunchedEffect(made, language, dark) {
        changes.forEachIndexed { i, c ->
            if (made.list[i]?.of != c) made.list[i] = withContext(Dispatchers.Default) { c.plain(cap) }
            if (language.isEmpty()) return@forEachIndexed
            withContext(Dispatchers.Default) { c.colored(language, dark, cap) }?.let { made.list[i] = it }
        }
    }
    return made.list
}

// MARK: - Rows

/** The rows' font and height: one line of it, a little air over and under. */
@Composable
internal fun rememberDiffLook(): RowLook = rememberRowLook(remember { IosFont.footnote.monospaced }, 1.5.dp)

private val SIGN = 18.dp
private val END = 12.dp

/** One change as rows of a list, [top] under what comes before it; its long
 *  lines scroll sideways together. */
internal fun LazyListScope.diffItems(
    key: String, diff: DiffBlocks?, look: RowLook, scroll: ScrollState, top: Dp = 0.dp, outlined: Boolean = true,
) {
    if (diff == null) {
        item(key = "$key-pending") { BoxPending(Modifier.padding(top = top)) }
        return
    }
    val gutter = (diff.digits * 8 + 10).dp
    val code = look.width(diff.width)
    val last = diff.blocks.size - 1
    itemsIndexed(diff.blocks, key = { i, _ -> "$key-$i" }, contentType = { _, b -> if (b is DiffBlock.Gap) "gap" else "diff" }) { i, block ->
        val line = if (outlined) Theme.Surface.separator.copy(alpha = 0.5f) else null
        val piece = Modifier.padding(top = if (i == 0) top else 0.dp).fillMaxWidth().boxPiece(i == 0, i == last, Theme.Surface.code, line)
        when (block) {
            is DiffBlock.Gap -> DiffGap(block.count, gutter, piece)
            is DiffBlock.Lines -> DiffLines(block, gutter, code, look, scroll, piece)
        }
    }
    if (diff.more > 0) item(key = "$key-more") {
        T("${diff.more} more lines", IosFont.caption, Sys.tertiaryLabel, Modifier.padding(top = 8.dp))
    }
}

@Composable
private fun DiffLines(block: DiffBlock.Lines, gutter: Dp, code: Int, look: RowLook, scroll: ScrollState, modifier: Modifier) {
    val added = Diff.addedFill.value.copy(alpha = Diff.fillAlpha)
    val removed = Diff.removedFill.value.copy(alpha = Diff.fillAlpha)
    val rows = block.ops.size
    val fit = Modifier.fitRows(look.font.lineHeight, rows)
    val width = gutter * 2 + SIGN + END + with(LocalDensity.current) { code.toDp() }
    val fills = if (block.signs == null) modifier else modifier.drawBehind {
        var from = 0
        while (from < rows) {
            val op = block.ops[from]
            var to = from + 1
            while (to < rows && block.ops[to] == op) to++
            if (op != LineDiff.Op.Equal) {
                val h = look.row.toFloat()
                drawRect(if (op == LineDiff.Op.Insert) added else removed, Offset(0f, from * h), Size(size.width, (to - from) * h))
            }
            from = to
        }
    }
    Box(fills.horizontalScroll(scroll)) {
        Row(Modifier.width(width)) {
            DisableSelection {
                Numbers(block.oldNumbers, gutter, fit, look.font)
                Numbers(block.newNumbers, gutter, fit, look.font)
                Signs(block.signs, fit, look.font)
            }
            Text(block.code, fit, color = Sys.label, style = look.font, softWrap = false)
        }
    }
}

@Composable
private fun Numbers(numbers: String?, gutter: Dp, fit: Modifier, font: TextStyle) {
    if (numbers == null) Spacer(Modifier.width(gutter))
    else Text(numbers, Modifier.width(gutter).then(fit), color = Sys.tertiaryLabel, style = font, textAlign = TextAlign.End, softWrap = false)
}

@Composable
private fun Signs(ops: List<LineDiff.Op>?, fit: Modifier, font: TextStyle) {
    if (ops == null) return Spacer(Modifier.width(SIGN))
    val added = Diff.addedText.value
    val removed = Diff.removedText.value
    val signs = remember(ops, added, removed) { signs(ops, added, removed) }
    Text(signs, Modifier.width(SIGN).then(fit), style = font, textAlign = TextAlign.Center, softWrap = false)
}

private fun signs(ops: List<LineDiff.Op>, added: Color, removed: Color) = buildAnnotatedString {
    ops.forEachIndexed { i, op ->
        if (i > 0) append('\n')
        when (op) {
            LineDiff.Op.Insert -> withStyle(SpanStyle(added)) { append('+') }
            LineDiff.Op.Delete -> withStyle(SpanStyle(removed)) { append('−') }
            LineDiff.Op.Equal -> {}
        }
    }
}

@Composable
private fun DiffGap(count: Int, gutter: Dp, modifier: Modifier) {
    DisableSelection {
        Row(
            modifier.background(Theme.Surface.separator.copy(alpha = 0.25f)).padding(vertical = 5.dp).padding(start = gutter * 2 + SIGN),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Sym("ellipsis", IosFont.caption2.bold, Sys.tertiaryLabel)
            T("$count unchanged line${if (count == 1) "" else "s"}", IosFont.caption, Sys.tertiaryLabel)
        }
    }
}
