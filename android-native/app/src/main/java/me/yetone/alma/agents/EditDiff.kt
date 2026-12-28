// What an edit changes, as an agent's chat and its approval card show it.

package me.yetone.alma.agents

import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import me.yetone.alma.artifacts.RowLook
import me.yetone.alma.artifacts.RowsWidth
import me.yetone.alma.artifacts.SourceBlock
import me.yetone.alma.artifacts.fitRows
import me.yetone.alma.artifacts.rememberRowLook
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Theme
import me.yetone.alma.design.monospaced
import me.yetone.alma.markdown.expandTabs

/** Up to eight lines of a change that are all kept, all removed or all added,
 *  as one text, each with its sign. */
@Immutable
internal class EditBlock(val kind: Kind, val rows: Int, val text: String) {
    enum class Kind(val sign: Char) { Kept(' '), Removed('-'), Added('+') }
}

/** The lines an edit changes, with two more on either side. */
@Immutable
internal class EditPage(val blocks: List<EditBlock>, val width: RowsWidth)

/** A line is shown only this far. */
private const val EDIT_COLUMNS = 4_000

/** A line diff with the common head and tail kept as context. */
internal fun editPage(old: String, new: String): EditPage {
    // A new file has no old line, and an emptied one no new one.
    val a = if (old.isEmpty()) emptyList() else old.split('\n')
    val b = if (new.isEmpty()) emptyList() else new.split('\n')
    var head = 0
    while (head < a.size && head < b.size && a[head] == b[head]) head += 1
    var tail = 0
    while (tail < a.size - head && tail < b.size - head && a[a.size - 1 - tail] == b[b.size - 1 - tail]) tail += 1
    val blocks = ArrayList<EditBlock>()
    val width = RowsWidth()
    fun add(lines: List<String>, kind: EditBlock.Kind) {
        for (from in lines.indices step SourceBlock.ROWS) {
            val text = StringBuilder()
            val rows = minOf(SourceBlock.ROWS, lines.size - from)
            for (i in from until from + rows) {
                val line = kind.sign + editLine(lines[i])
                width.add(line)
                if (i > from) text.append('\n')
                text.append(line)
            }
            blocks.add(EditBlock(kind, rows, text.toString()))
        }
    }
    add(a.subList(maxOf(0, head - 2), head), EditBlock.Kind.Kept)
    add(a.subList(head, a.size - tail), EditBlock.Kind.Removed)
    add(b.subList(head, b.size - tail), EditBlock.Kind.Added)
    add(a.subList(a.size - tail, minOf(a.size, a.size - tail + 2)), EditBlock.Kind.Kept)
    return EditPage(blocks, width)
}

/** [raw] as one row: nothing in it may begin another inside a block. */
private fun editLine(raw: String): String {
    var line = raw.removeSuffix("\r")
    if (line.length > EDIT_COLUMNS) line = line.take(if (line[EDIT_COLUMNS - 1].isHighSurrogate()) EDIT_COLUMNS - 1 else EDIT_COLUMNS) + " …"
    line = expandTabs(line)
    if (line.any(::breaks)) line = String(CharArray(line.length) { if (breaks(line[it])) ' ' else line[it] })
    return line
}

private fun breaks(c: Char) = c in '\u000A'..'\u000D' || c == '\u0085' || c == '\u2028' || c == '\u2029'

@Composable
internal fun rememberEditLook(): RowLook = rememberRowLook(IosFont.caption.monospaced)

/** Removed lines in red, added lines in green, trimmed to what changed. */
@Composable
internal fun EditDiff(old: String, new: String) {
    val page = remember(old, new) { editPage(old, new) }
    val look = rememberEditLook()
    val scroll = rememberScrollState()
    Column(Modifier.fillMaxWidth()) {
        for (i in page.blocks.indices) EditLines(page, i, look, scroll)
    }
}

/**
 * The same as rows of a list, of which only those near the screen exist. Every
 * line was a text of its own, made as the card came up: an agent asking to
 * write a file of 2,000 lines held the page up for as many (postmortem/559).
 */
internal fun LazyListScope.editItems(key: Int, page: EditPage, look: RowLook, scroll: ScrollState, top: Dp) {
    items(page.blocks.size, key = { "$key-$it" }, contentType = { "edit" }) { i ->
        EditLines(page, i, look, scroll, if (i == 0) Modifier.padding(top = top) else Modifier)
    }
}

@Composable
private fun EditLines(page: EditPage, i: Int, look: RowLook, scroll: ScrollState, modifier: Modifier = Modifier) {
    val block = page.blocks[i]
    val top = if (i == 0) 8.dp else 0.dp
    val bottom = if (i == page.blocks.size - 1) 8.dp else 0.dp
    val fill = when (block.kind) {
        EditBlock.Kind.Kept -> Color.Transparent
        EditBlock.Kind.Removed -> Color.Red.copy(alpha = 0.08f)
        EditBlock.Kind.Added -> Color.Green.copy(alpha = 0.09f)
    }
    Box(
        modifier
            .fillMaxWidth()
            .then(if (top + bottom > 0.dp) Modifier.clip(RoundedCornerShape(top, top, bottom, bottom)) else Modifier)
            .background(Theme.Surface.code)
            .padding(top = if (i == 0) 6.dp else 0.dp, bottom = if (i == page.blocks.size - 1) 6.dp else 0.dp)
            .background(fill)
            .horizontalScroll(scroll),
    ) {
        Text(
            block.text,
            Modifier
                .padding(horizontal = 8.dp)
                .width(with(LocalDensity.current) { look.width(page.width).toDp() })
                .fitRows(look.font.lineHeight, block.rows),
            color = if (block.kind == EditBlock.Kind.Kept) Theme.Text.secondary else Theme.Text.primary,
            style = look.font, softWrap = false,
        )
    }
}
