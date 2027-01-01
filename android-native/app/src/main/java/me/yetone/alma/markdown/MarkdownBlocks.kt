// Markdown rendering tuned for streaming: the text is split into top-level
// blocks (paragraphs, fences, lists) and each block is its own view, so a
// delta only re-lays-out the last block instead of the whole message.
// Port of Markdown/MarkdownBlocks.swift. MarkdownUI → commonmark-java AST
// rendered with Compose blocks in the same `.alma` theme; Highlightr →
// `Highlighter` below (hljs xcode / atom-one-dark palettes).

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
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.appendInlineContent
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.BaselineShift
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.layout.layout
import androidx.compose.ui.layout.layoutId
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.constrainHeight
import androidx.compose.ui.unit.constrainWidth
import androidx.compose.ui.unit.dp
import kotlin.math.roundToInt
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.design.Hairline
import me.yetone.alma.design.hairlineWidth
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.sysFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Mono
import me.yetone.alma.design.MonoTracking
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.untrackedCjk
import me.yetone.alma.design.Theme
import me.yetone.alma.design.copySweep
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.RemoteImage
import org.commonmark.ext.gfm.strikethrough.Strikethrough
import org.commonmark.ext.gfm.tables.TableBlock
import org.commonmark.ext.gfm.tables.TableCell
import org.commonmark.ext.gfm.tables.TableRow
import org.commonmark.ext.task.list.items.TaskListItemMarker
import org.commonmark.node.BlockQuote
import org.commonmark.node.BulletList
import org.commonmark.node.Code
import org.commonmark.node.Document
import org.commonmark.node.Emphasis
import org.commonmark.node.FencedCodeBlock
import org.commonmark.node.HardLineBreak
import org.commonmark.node.Heading
import org.commonmark.node.HtmlBlock
import org.commonmark.node.HtmlInline
import org.commonmark.node.Image
import org.commonmark.node.IndentedCodeBlock
import org.commonmark.node.Link
import org.commonmark.node.ListItem
import org.commonmark.node.Node
import org.commonmark.node.OrderedList
import org.commonmark.node.Paragraph
import org.commonmark.node.SoftLineBreak
import org.commonmark.node.StrongEmphasis
import org.commonmark.node.ThematicBreak

sealed interface MdKind {
    data object Prose : MdKind
    data object Code : MdKind
    /** `$$…$$` or `\[…\]`; the text is the LaTeX. */
    data object Math : MdKind
    /** `> [!NOTE]`…; the text is the quote's body. */
    data class Alert(val kind: String) : MdKind
    /** `<details>`; the text is what it folds. */
    data class Details(val summary: String) : MdKind
    /** The footnotes, as a markdown ordered list. */
    data object Footnotes : MdKind
}

data class MarkdownBlock(val id: Int, val text: String, val kind: MdKind) {
    val isCode: Boolean get() = kind == MdKind.Code
}

object MarkdownSplitter {
    private val alertHead = Regex("""^ {0,3}> ?\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\][ \t]*(.*)$""", RegexOption.IGNORE_CASE)
    private val listItem = Regex("""^ {0,3}([-*+]|\d{1,9}[.)])[ \t]""")
    private val summaryTag = Regex("""<summary[^>]*>(.*?)</summary>""", setOf(RegexOption.IGNORE_CASE, RegexOption.DOT_MATCHES_ALL))
    private val detailsTag = Regex("""</?details[^>]*>""", RegexOption.IGNORE_CASE)
    private val anyTag = Regex("""<[^>]+>""")

    private sealed interface Mode {
        data object Prose : Mode
        data class Fence(val marker: String) : Mode
        data class Math(val close: String) : Mode
        data class Details(val depth: Int) : Mode
    }

    /**
     * Split on blank lines outside fenced code. Fences stay intact even
     * while the closing ``` has not streamed in yet; so do `$$` math and
     * `<details>`, which may hold blank lines. A list's indented
     * continuation after a blank line stays with its list.
     */
    fun split(raw: String): List<MarkdownBlock> {
        // Windows line ends as "\n" first: split on "\n" alone, a fence's closing line kept its "\r",
        // never closed, and the rest of the reply became code (Discord: Taichi94).
        val (text, notes) = Footnotes.extract(UserCode.lf(raw))
        val definitions = LinkDefinitions.collect(text)
        val blocks = mutableListOf<MarkdownBlock>()
        val current = mutableListOf<String>()
        var mode: Mode = Mode.Prose

        fun add(kind: MdKind, body: String) { blocks.add(MarkdownBlock(blocks.size, body, kind)) }
        /** The block's text with the link definitions it may need. */
        fun linked(body: String): String =
            if (definitions.isEmpty() || !body.contains(']')) body else body + "\n\n" + definitions.joinToString("\n")
        // The last prose block's text before `linked` appended definitions,
        // so a merged continuation lands above them, inside the list.
        var lastProse = ""
        fun flushProse() {
            val joined = current.joinToString("\n").trim { it == '\n' || it == '\r' }
            current.clear()
            if (joined.isEmpty()) return
            val lines = joined.split("\n")
            if (lines.all { LinkDefinitions.isDefinition(it) }) return
            alertHead.matchEntire(lines.first())?.let { head ->
                val inline = head.groupValues[2].trim()
                val rest = lines.drop(1).map { l ->
                    val t = l.trimStart(' ')
                    if (!t.startsWith(">")) l else t.substring(1).let { if (it.startsWith(" ")) it.substring(1) else it }
                }
                add(MdKind.Alert(head.groupValues[1].uppercase()), linked(((if (inline.isEmpty()) emptyList() else listOf(inline)) + rest).joinToString("\n")))
                return
            }
            // An indented paragraph after a blank line, under a list, is that
            // list item's next paragraph (commonmark would read it as an
            // indented code block if it stood alone).
            val last = blocks.lastOrNull()
            if ((lines.first().startsWith("  ") || lines.first().startsWith("\t")) && last != null && last.kind == MdKind.Prose &&
                last.text.split("\n").any { listItem.containsMatchIn(it) }
            ) {
                lastProse += "\n\n" + joined
                blocks[blocks.size - 1] = MarkdownBlock(last.id, linked(lastProse), MdKind.Prose)
                return
            }
            lastProse = joined
            add(MdKind.Prose, linked(joined))
        }
        fun flushCode() {
            val joined = current.joinToString("\n").trim { it == '\n' || it == '\r' }
            current.clear()
            if (joined.isNotEmpty()) add(MdKind.Code, joined)
        }
        fun flushMath() {
            var latex = current.joinToString("\n").trim()
            current.clear()
            for ((open, close) in listOf("$$" to "$$", "\\[" to "\\]")) {
                if (!latex.startsWith(open)) continue
                latex = latex.substring(open.length)
                if (latex.endsWith(close)) latex = latex.dropLast(close.length)
                break
            }
            add(MdKind.Math, latex.trim())
        }
        fun flushDetails() {
            var joined = current.joinToString("\n")
            current.clear()
            var title = ""
            summaryTag.find(joined)?.let { m ->
                title = m.groupValues[1].replace(anyTag, "").trim()
                joined = joined.removeRange(m.range)
            }
            joined = joined.replace(detailsTag, "")
            add(MdKind.Details(title), linked(joined.trim()))
        }
        fun detailsDepth(line: String): Int = detailsTag.findAll(line).sumOf { if (it.value.startsWith("</")) -1 else 1 }.toInt()

        for (line in text.split("\n")) {
            val trimmed = line.trimStart(' ')
            when (val m = mode) {
                is Mode.Fence -> {
                    current.add(line)
                    val ch = m.marker[0]
                    if (trimmed.startsWith(m.marker) && trimmed.length >= m.marker.length &&
                        trimmed.drop(m.marker.length).all { it == ' ' || it == ch } && current.size > 1
                    ) {
                        mode = Mode.Prose
                        flushCode()
                    }
                    continue
                }
                is Mode.Math -> {
                    current.add(line)
                    if (trimmed.trim().endsWith(m.close)) { mode = Mode.Prose; flushMath() }
                    continue
                }
                is Mode.Details -> {
                    current.add(line)
                    val d = m.depth + detailsDepth(line)
                    if (d <= 0) { mode = Mode.Prose; flushDetails() } else mode = Mode.Details(d)
                    continue
                }
                Mode.Prose -> {}
            }
            if (trimmed.startsWith("```") || trimmed.startsWith("~~~")) {
                flushProse()
                val ch = trimmed[0]
                mode = Mode.Fence(trimmed.takeWhile { it == ch })
                current.add(line)
                continue
            }
            val bare = trimmed.trim { it == ' ' || it == '\t' }
            if (bare.startsWith("$$") || TeXProse.opensBracketMath(bare)) {
                val close = if (bare.startsWith("$$")) "$$" else "\\]"
                flushProse()
                current.add(line)
                if (bare.length >= 4 && bare.substring(2).endsWith(close)) flushMath() else mode = Mode.Math(close)
                continue
            }
            if (trimmed.lowercase().startsWith("<details")) {
                flushProse()
                current.add(line)
                val d = detailsDepth(line)
                if (d <= 0) flushDetails() else mode = Mode.Details(d)
                continue
            }
            if (bare.isEmpty()) flushProse() else current.add(line)
        }
        when (mode) {
            Mode.Prose -> flushProse()
            is Mode.Fence -> flushCode()
            is Mode.Math -> flushMath()
            is Mode.Details -> flushDetails()
        }
        if (notes.isNotEmpty()) add(MdKind.Footnotes, notes)
        return blocks
    }

    /**
     * Incremental streaming split: caches the finalized prefix of top-level
     * blocks (leaving the last 2 blocks unfrozen so list continuations and
     * open fences stay exact) and only re-splits the small tail when a new
     * delta appends to the same reply without footnotes or reference links.
     */
    private class StreamState(
        val prefix: String,
        val safeBlocks: List<MarkdownBlock>,
    )

    @Volatile
    private var lastStream: StreamState? = null

    fun splitStreaming(raw: String): List<MarkdownBlock> {
        if (raw.length < 512 || raw.indexOf('\r') >= 0 || raw.contains("[^") || raw.contains("]:")) {
            lastStream = null
            return split(raw)
        }
        val prev = lastStream
        if (prev != null && raw.length >= prev.prefix.length && raw.startsWith(prev.prefix)) {
            val tail = raw.substring(prev.prefix.length)
            val tailBlocks = split(tail)
            val offset = prev.safeBlocks.size
            val merged = ArrayList<MarkdownBlock>(offset + tailBlocks.size)
            merged.addAll(prev.safeBlocks)
            for (b in tailBlocks) merged.add(MarkdownBlock(offset + b.id, b.text, b.kind))
            // Advance frozen boundary once the tail accumulates >= 4 blocks
            if (tailBlocks.size >= 4) {
                val cut = findSafeCutOffset(raw, prev.prefix.length)
                if (cut > prev.prefix.length) {
                    val frozen = split(raw.substring(0, cut))
                    lastStream = StreamState(raw.substring(0, cut), frozen)
                }
            }
            return merged
        }
        val full = split(raw)
        val cut = findSafeCutOffset(raw, 0)
        if (cut > 0) {
            lastStream = StreamState(raw.substring(0, cut), split(raw.substring(0, cut)))
        } else {
            lastStream = null
        }
        return full
    }

    /** Find the byte offset right after a top-level blank line with at least 2
     *  blocks remaining after it, outside any fence/math/details block. */
    private fun findSafeCutOffset(text: String, from: Int): Int {
        var mode: Mode = Mode.Prose
        var pos = from
        val cuts = ArrayList<Int>()
        val n = text.length
        while (pos < n) {
            val nl = text.indexOf('\n', pos)
            val end = if (nl < 0) n else nl
            val line = text.substring(pos, end)
            val trimmed = line.trimStart(' ')
            when (val m = mode) {
                is Mode.Fence -> {
                    val ch = m.marker[0]
                    if (trimmed.startsWith(m.marker) && trimmed.length >= m.marker.length &&
                        trimmed.drop(m.marker.length).all { it == ' ' || it == ch }
                    ) {
                        mode = Mode.Prose
                    }
                }
                is Mode.Math -> {
                    if (trimmed.trim().endsWith(m.close)) mode = Mode.Prose
                }
                is Mode.Details -> {
                    val d = m.depth + detailsTag.findAll(line).sumOf { if (it.value.startsWith("</")) -1 else 1 }.toInt()
                    mode = if (d <= 0) Mode.Prose else Mode.Details(d)
                }
                Mode.Prose -> {
                    val bare = trimmed.trim { it == ' ' || it == '\t' }
                    when {
                        trimmed.startsWith("```") || trimmed.startsWith("~~~") -> {
                            val ch = trimmed[0]
                            mode = Mode.Fence(trimmed.takeWhile { it == ch })
                        }
                        bare.startsWith("$$") || TeXProse.opensBracketMath(bare) -> {
                            val close = if (bare.startsWith("$$")) "$$" else "\\]"
                            if (!(bare.length >= 4 && bare.substring(2).endsWith(close))) mode = Mode.Math(close)
                        }
                        trimmed.lowercase().startsWith("<details") -> {
                            val d = detailsTag.findAll(line).sumOf { if (it.value.startsWith("</")) -1 else 1 }.toInt()
                            if (d > 0) mode = Mode.Details(d)
                        }
                        bare.isEmpty() && nl >= 0 -> {
                            // Only cut before a non-indented top-level line so list continuations stay intact
                            val nextStart = nl + 1
                            if (nextStart < n && text[nextStart] != ' ' && text[nextStart] != '\t' && text[nextStart] != '\n') {
                                cuts.add(nextStart)
                            }
                        }
                    }
                }
            }
            pos = if (nl < 0) n else nl + 1
        }
        return if (cuts.size >= 3) cuts[cuts.size - 3] else 0
    }
}

/**
 * CommonMark refuses to close a `**` run whose inner edge is punctuation
 * and whose outer neighbour is a letter — the shape of most CJK sentences:
 * `**…下注。**这是` renders with literal asterisks. The desktop re-emphasizes
 * the leftovers after parsing (cjkStrongFallback.ts); before parsing the edge
 * punctuation steps outside the markers, which makes the run flank legally.
 * Code spans are left alone.
 */
object CJKStrong {
    /** Single-pass scanner equivalent to regex `\*\*([^\n*`]+?)\*\*` over even
     *  backtick segments; returns `text` untouched with zero allocations when
     *  no flanking punctuation needs adjustment. */
    fun rescue(text: String): String {
        val len = text.length
        if (len < 5 || text.indexOf("**") < 0) return text
        var out: StringBuilder? = null
        var emitCursor = 0
        var inCode = false
        var segStart = 0
        var i = 0
        while (i < len) {
            val ch = text[i]
            if (ch == '`') {
                inCode = !inCode
                i += 1
                if (!inCode) segStart = i
                continue
            }
            if (!inCode && ch == '*' && i + 1 < len && text[i + 1] == '*') {
                val openStart = i
                val innerStart = i + 2
                var j = innerStart
                var closed = false
                while (j < len) {
                    val cj = text[j]
                    if (cj == '\n' || cj == '`') {
                        i = j
                        break
                    }
                    if (cj == '*') {
                        if (j > innerStart && j + 1 < len && text[j + 1] == '*') {
                            closed = true
                            val closeEnd = j + 2
                            val f = text[innerStart]
                            val l = text[j - 1]
                            if (!f.isWhitespace() && !l.isWhitespace()) {
                                val before = if (openStart > segStart) text[openStart - 1] else null
                                val after = if (closeEnd < len && text[closeEnd] != '`') text[closeEnd] else null
                                var inStart = innerStart
                                var inEnd = j
                                if (isPunct(text[inEnd - 1]) && isLetter(after)) {
                                    var cut = inEnd
                                    while (cut > inStart && isPunct(text[cut - 1])) {
                                        if (text[cut - 1] == ')' && markdownSpanEnding(cut, text, inStart) != null) break
                                        cut -= 1
                                    }
                                    inEnd = cut
                                }
                                if (inStart < inEnd && isPunct(text[inStart]) && isLetter(before)) {
                                    var cut = inStart
                                    while (cut < inEnd && isPunct(text[cut])) {
                                        if ((text[cut] == '!' || text[cut] == '[') && markdownSpanStarting(cut, text, inEnd) != null) break
                                        cut += 1
                                    }
                                    inStart = cut
                                }
                                if ((inStart > innerStart || inEnd < j) && inStart < inEnd &&
                                    !text[inStart].isWhitespace() && !text[inEnd - 1].isWhitespace()
                                ) {
                                    val sb = out ?: StringBuilder(len).also { out = it }
                                    sb.append(text, emitCursor, openStart)
                                    if (inStart > innerStart) sb.append(text, innerStart, inStart)
                                    sb.append("**")
                                    sb.append(text, inStart, inEnd)
                                    sb.append("**")
                                    if (inEnd < j) sb.append(text, inEnd, j)
                                    emitCursor = closeEnd
                                }
                            }
                            i = closeEnd
                        } else if (j == innerStart) {
                            i = openStart + 1
                        } else {
                            i = j + 1
                        }
                        break
                    }
                    j += 1
                }
                if (!closed && j >= len) break
                continue
            }
            i += 1
        }
        val sb = out ?: return text
        sb.append(text, emitCursor, len)
        return sb.toString()
    }

    private fun isPunct(c: Char?): Boolean {
        if (c == null) return false
        return when (Character.getType(c).toByte()) {
            Character.CONNECTOR_PUNCTUATION, Character.DASH_PUNCTUATION, Character.START_PUNCTUATION,
            Character.END_PUNCTUATION, Character.INITIAL_QUOTE_PUNCTUATION, Character.FINAL_QUOTE_PUNCTUATION,
            Character.OTHER_PUNCTUATION, Character.MATH_SYMBOL, Character.CURRENCY_SYMBOL,
            Character.MODIFIER_SYMBOL, Character.OTHER_SYMBOL -> true
            else -> false
        }
    }

    private fun isLetter(c: Char?): Boolean = c != null && !c.isWhitespace() && !isPunct(c)

    /** Matches a Markdown inline image `![alt](url)` or link `[label](url)` ending at [end] inside [inStart, end). */
    private fun markdownSpanEnding(end: Int, s: String, inStart: Int): Int? {
        if (end <= inStart || s[end - 1] != ')') return null
        var p = end - 1
        var depth = 1
        while (p > inStart && depth > 0) {
            p -= 1
            val c = s[p]
            if (c == '\n') return null
            if (c == ')') depth += 1 else if (c == '(') depth -= 1
        }
        if (depth != 0 || p <= inStart) return null
        var b = p - 1
        if (s[b] != ']') return null
        while (b > inStart) {
            b -= 1
            val c = s[b]
            if (c == '\n' || c == ']') return null
            if (c == '[') {
                return if (b > inStart && s[b - 1] == '!') b - 1 else b
            }
        }
        return null
    }

    /** Matches a Markdown inline image `![alt](url)` or link `[label](url)` starting at [start] inside [start, inEnd). */
    private fun markdownSpanStarting(start: Int, s: String, inEnd: Int): Int? {
        if (start >= inEnd) return null
        val bracket = when {
            s[start] == '!' && start + 1 < inEnd && s[start + 1] == '[' -> start + 1
            s[start] == '[' -> start
            else -> return null
        }
        var p = bracket + 1
        while (p < inEnd) {
            val c = s[p]
            if (c == '\n' || c == '[') return null
            if (c == ']') break
            p += 1
        }
        if (p >= inEnd || s[p] != ']' || p + 1 >= inEnd || s[p + 1] != '(') return null
        var depth = 1
        var q = p + 2
        while (q < inEnd && depth > 0) {
            val c = s[q]
            if (c == '\n') return null
            if (c == '(') depth += 1 else if (c == ')') depth -= 1
            q += 1
        }
        return if (depth == 0) q else null
    }
}

/** Parses shared by every row that shows the same text (see support/Lru.kt). */
internal object MdCache {
    private val split = me.yetone.alma.support.Lru<String, List<MarkdownBlock>>(400)
    private val docs = me.yetone.alma.support.Lru<String, org.commonmark.node.Node>(1500)
    private val code = me.yetone.alma.support.Lru<Triple<String, String, Boolean>, androidx.compose.ui.text.AnnotatedString>(200)

    fun blocks(text: String) = split.getOrPut(text) { MarkdownSplitter.split(text) }
    fun doc(text: String) = docs.getOrPut(text) { MarkdownParse.parse(text) }
    fun peekDoc(text: String): Node? = docs.get(text)
    /** The parse a reply ended with as it was written, for the rows that
     *  show it from now on; [doc] when there is none. */
    fun written(text: String, last: org.commonmark.node.Node?) = if (last == null) doc(text) else docs.getOrPut(text) { last }
    fun peekHighlighted(text: String, language: String, dark: Boolean) =
        code.get(Triple(text, language, dark))
    fun highlighted(text: String, language: String, dark: Boolean) =
        code.getOrPut(Triple(text, language, dark)) { Highlighter.attributed(expandTabs(text), language, dark) }
}

/**
 * Whether markdown hosts its own text selection. A message row turns it off:
 * on iOS a long press there opens the row's context menu, and selecting goes
 * through its Select Text sheet; Compose selection would swallow that press.
 */
val LocalMarkdownSelectable = androidx.compose.runtime.staticCompositionLocalOf { true }

/**
 * Set where only the top of a message shows (the preview a long press lifts):
 * [MarkdownText] then composes and lays out its blocks one after another only
 * until this much is filled, instead of a whole long reply for the 380 dp
 * that can be seen of it (postmortem 440).
 */
val LocalMarkdownHead = androidx.compose.runtime.staticCompositionLocalOf<Dp?> { null }

/** The most list items a head can show: each is over 13 dp
 *  tall at the smallest text size. */
private const val HEAD_LINES = 60

@Composable
fun MarkdownText(text: String, streaming: Boolean = false) {
    // A reply of tens of thousands of characters shows its head here and
    // the rest in a sheet (LongText.kt).
    if (!streaming) {
        val head = remember(text) { LongText.head(text) }
        val first = if (head != null && LocalLongReplyRows.current == text) remember(text) { LongText.rows(text)?.firstOrNull() } else null
        if (first != null) {
            // The chat list shows the rest in items after this one.
            MarkdownText(first)
            return
        }
        if (head != null) {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                MarkdownText(head)
                LongTextNote(text, head)
            }
            return
        }
    }
    val selectable = LocalMarkdownSelectable.current
    val head = if (streaming) null else LocalMarkdownHead.current
    // A finished reply's split and parses outlive its row (a long chat's rows
    // are dropped and rebuilt as they scroll); a streaming one changes on
    // every delta and is only remembered.
    val blocks = if (streaming) remember(text) { MarkdownSplitter.splitStreaming(text) } else MdCache.blocks(text)
    // MarkdownUI draws with its own default `.primary` (UIKit label: pure black /
    // white), not the app's foregroundStyle — measured (0,0,0) light, (255,255,255) dark.
    CompositionLocalProvider(LocalContentColor provides Sys.label, LocalBeingWritten provides streaming) {
    if (head != null) {
        // What is inside a block is laid out whole: some of it is measured
        // by its intrinsic size, which a [HeadColumn] has none of.
        CompositionLocalProvider(LocalMarkdownHead provides null) {
            HeadColumn(blocks.size, head, { if (it == 0) 0.dp else 10.dp }) { TopBlock(blocks[it], false, false, false, head) }
        }
    } else BlockColumn(layered = true, spacing = 10.dp) {
        blocks.forEach { block ->
            androidx.compose.runtime.key(block.id) { TopBlock(block, streaming, streaming && block.id == blocks.size - 1, selectable, null) }
        }
    }
    }
}

/** One block of a [MarkdownText]; [live] while it is the one being written,
 *  [head] when only the top of the message shows. */
@Composable
private fun TopBlock(block: MarkdownBlock, streaming: Boolean, live: Boolean, selectable: Boolean, head: Dp?) {
    when (val kind = block.kind) {
        MdKind.Code -> CodeBlockView(block.text, live)
        MdKind.Math -> MathBlockView(block.text)
        is MdKind.Alert -> AlertBlockView(kind.kind, block.text, live)
        is MdKind.Details -> DetailsBlockView(kind.summary, block.text, live)
        MdKind.Footnotes -> FootnotesView(block.text)
        MdKind.Prose -> {
            // chat/LiveTranslate.kt: its translation under it or
            // in its place, in the chats that ask for it.
            me.yetone.alma.chat.LiveProse(block.text, live, render = { md, muted -> LiveTranslationText(md, muted, selectable) }) {
                // While it is written, what stands keeps its nodes from step to
                // step, and the last step's parse is the finished block's too:
                // the end of a reply lays nothing out again.
                val written = remember { StreamedDoc() }
                val doc = if (streaming) written.next(block.text) else MdCache.written(block.text, written.finish(block.text))
                // Per block, not on the stack: one selection host per block keeps long replies cheap.
                if (head != null) MdHead(doc, head)
                else if (selectable) SelectionContainer { MdChildren(doc, MdCtx(depth = 0)) } else MdChildren(doc, MdCtx(depth = 0))
            }
        }
    }
}

/** [MdChildren] of a whole prose block, as far down as [room] shows. */
@Composable
private fun MdHead(doc: Node, room: Dp) {
    val rows = remember(doc) { topRows(doc, 0.dp) }
    HeadColumn(rows.size, room, { rows[it].gap }) { MdBlock(rows[it].node, MdCtx(depth = 0, head = true)) }
}

/** A Column of [count] items, each composed only once those above it are laid
 *  out and leave some of [room] over. It has no intrinsic size. */
@Composable
private fun HeadColumn(count: Int, room: Dp, gap: (Int) -> Dp, item: @Composable (Int) -> Unit) {
    androidx.compose.ui.layout.SubcomposeLayout { c ->
        val full = room.roundToPx()
        val inner = androidx.compose.ui.unit.Constraints(maxWidth = c.maxWidth)
        val placed = ArrayList<Pair<Int, androidx.compose.ui.layout.Placeable>>()
        var width = 0
        var y = 0
        var i = 0
        while (i < count && y <= full) {
            y += gap(i).roundToPx()
            val at = i
            subcompose(at) { item(at) }.forEach { m ->
                val p = m.measure(inner)
                placed += y to p
                width = maxOf(width, p.width)
                y += p.height
            }
            i++
        }
        layout(c.constrainWidth(width), c.constrainHeight(y)) { placed.forEach { (top, p) -> p.placeRelative(0, top) } }
    }
}

/** A live translation (chat/LiveTranslate.kt); muted: under its original, quieter. */
@Composable
private fun LiveTranslationText(text: String, muted: Boolean, selectable: Boolean) {
    val doc = MdCache.doc(text)
    CompositionLocalProvider(LocalContentColor provides if (muted) Sys.secondaryLabel else Sys.label) {
        if (selectable) SelectionContainer { MdChildren(doc, MdCtx(depth = 0)) } else MdChildren(doc, MdCtx(depth = 0))
    }
}

/** One row of a [MarkdownDocument]: a fenced block, or one top-level node of
 *  a prose block, with the gap above it. */
private sealed interface MdRow {
    val gap: Dp
    class Block(val block: MarkdownBlock, override val gap: Dp) : MdRow
    class Top(val node: Node, override val gap: Dp) : MdRow
}

private fun mdRows(text: String): List<MdRow> {
    val rows = ArrayList<MdRow>()
    MarkdownSplitter.split(text).forEachIndexed { i, block ->
        val between = if (i == 0) 0.dp else 10.dp
        if (block.kind != MdKind.Prose) { rows += MdRow.Block(block, between); return@forEachIndexed }
        rows += topRows(MarkdownParse.parse(block.text), between)
    }
    return rows
}

/** The top-level nodes of [doc] with the gap above each; [first] stands over the first. */
private fun topRows(doc: Node, first: Dp): List<MdRow.Top> {
    val rows = ArrayList<MdRow.Top>()
    var prev: Node? = null
    var n = doc.firstChild
    while (n != null) {
        if (n !is TaskListItemMarker) {
            val gap = if (prev != null) blockGap(prev, n)
                else first + if (n is Heading) when (n.level) { 1 -> 4.dp; 2 -> 2.dp; else -> 0.dp } else 0.dp
            rows += MdRow.Top(n, gap)
            prev = n
        }
        n = n.next
    }
    return rows
}

/**
 * A whole Markdown file, as a page: [MarkdownText]'s look, but split into
 * top-level blocks (parsed off the main thread) in a LazyColumn, so only
 * what is on screen is laid out. A file preview put [MarkdownText] in a
 * scrolling Column; a 400 KB README composed every block at once, froze the
 * page and then ran the app out of memory (Discord: tangcuyu).
 */
@Composable
fun MarkdownDocument(text: String, modifier: Modifier = Modifier, contentPadding: PaddingValues = PaddingValues()) {
    val rows by androidx.compose.runtime.produceState<List<MdRow>?>(null, text) {
        value = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.Default) { mdRows(text) }
    }
    val list = rows
    if (list == null) {
        Box(modifier.fillMaxSize(), contentAlignment = Alignment.Center) { me.yetone.alma.design.Spinner() }
        return
    }
    val selectable = LocalMarkdownSelectable.current
    CompositionLocalProvider(LocalContentColor provides Sys.label) {
        LazyColumn(modifier.fillMaxSize(), contentPadding = contentPadding) {
            items(list.size) { i ->
                val row = list[i]
                Column(Modifier.fillMaxWidth()) {
                    if (row.gap > 0.dp) Spacer(Modifier.height(row.gap))
                    when (row) {
                        is MdRow.Block -> when (val kind = row.block.kind) {
                            MdKind.Code -> CodeBlockView(row.block.text, false)
                            MdKind.Math -> MathBlockView(row.block.text)
                            is MdKind.Alert -> AlertBlockView(kind.kind, row.block.text, false)
                            is MdKind.Details -> DetailsBlockView(kind.summary, row.block.text, false)
                            MdKind.Footnotes -> FootnotesView(row.block.text)
                            MdKind.Prose -> {}
                        }
                        is MdRow.Top -> if (selectable) SelectionContainer { MdBlock(row.node, MdCtx(depth = 0)) } else MdBlock(row.node, MdCtx(depth = 0))
                    }
                }
            }
        }
    }
}

// MARK: - The `.alma` theme

private val textBase = 17f
/** `.paragraph { … .lineSpacing(3) }` over `FontSize(17)`; see [trimLineSpacing]. */
internal val paragraphStyle: TextStyle get() = sysFont(17).copy(lineHeight = (textBase * 1.193f + 3f).sp)

/**
 * SwiftUI's `lineSpacing(3)` goes only between lines; a Compose line height
 * also pads 1.5 above the first line and below the last, so every paragraph
 * box came out 3pt taller than iOS. Take exactly that off the box (not
 * `LineHeightStyle.Trim`, which trims to the line's font metrics: CJK
 * fallback lines are taller than Inter's and kept most of it).
 */
private fun Modifier.trimLineSpacing(text: FitText? = null): Modifier = fitLines(paragraphStyle.lineHeight, 1.5.dp, text)

/** The text inside a [fitLines] box as it was last laid out (set from the
 *  Text's `onTextLayout`, which runs inside its measure): its own lines. */
internal class FitText {
    var layout: androidx.compose.ui.text.TextLayoutResult? = null
}

/**
 * Android grows the first and last line to fit a fallback font's extents
 * (a CJK heading came out ~2.5pt taller than its fixed line height), while
 * SwiftUI keeps SF's line height for every script. Clamp the box to whole
 * lines less [trim] at each end, centred, never growing it.
 *
 * The lines are the text's own ([text]), at the pitch they're drawn at.
 * Counted from the box's height at [lineHeight], they came out one short or
 * one over whenever the drawn pitch wasn't [lineHeight]: CJK lines grow to
 * their fallback font, and with a larger font size Compose scales a line
 * height with its font size, not as its own sp. A paragraph of 7 lines
 * counted as 6 was clamped a line short and centred, so it ran half a line
 * into the list item above and below (X: @Oxidane1).
 */
internal fun Modifier.fitLines(lineHeight: TextUnit, trim: Dp = 0.dp, text: FitText? = null): Modifier = this.layout { measurable, constraints ->
    val p = measurable.measure(constraints)
    val lh = lineHeight.toPx()
    val t = text?.layout?.takeIf { it.lineCount > 0 && it.size.height == p.height }
    val lines = t?.lineCount ?: kotlin.math.floor(p.height / lh + 0.3f).toInt().coerceAtLeast(1)
    val pitch = if (t != null && lines > 1) (t.getLineBaseline(lines - 1) - t.getLineBaseline(0)) / (lines - 1) else lh
    val target = (lines * pitch - 2 * trim.toPx()).roundToInt().coerceAtMost(p.height).coerceAtLeast(0)
    layout(p.width, target) { p.place(0, -(p.height - target) / 2) }
}

internal fun headingStyle(level: Int): TextStyle = when (level) {
    1 -> sizeStyle(textBase * 1.35f).copy(fontWeight = FontWeight.SemiBold)
    2 -> sizeStyle(textBase * 1.2f).copy(fontWeight = FontWeight.SemiBold)
    3 -> sizeStyle(textBase * 1.05f).copy(fontWeight = FontWeight.SemiBold)
    4 -> sizeStyle(textBase).copy(fontWeight = FontWeight.SemiBold)
    else -> sizeStyle(textBase)
}
private fun sizeStyle(size: Float) = sysFont(17).copy(fontSize = size.sp, lineHeight = (size * 1.193f).sp)

/** [head]: only the top of the message shows ([LocalMarkdownHead]). */
private data class MdCtx(val depth: Int, val head: Boolean = false)

/**
 * Gap between two sibling blocks as MarkdownUI lays out the `.alma` theme on
 * iOS 26. It is not one constant: measured top-to-top against the simulator
 * with the same text, a heading sits ~16pt above a paragraph but only ~4pt
 * above a list, and a paragraph hugs a list that follows it. Paragraph boxes
 * are trimmed to SwiftUI's (see [trimLineSpacing]), so these are the gaps
 * MarkdownUI itself leaves between the boxes, heading top padding included.
 */
private fun blockGap(prev: Node, next: Node): androidx.compose.ui.unit.Dp {
    val list = next is BulletList || next is OrderedList
    return when {
        prev is ThematicBreak -> 15.7.dp
        next is ThematicBreak -> 13.dp
        prev is Heading -> when {
            next is Heading -> 17.7.dp
            // The list item's `.em(0.25)` top margin is all that's left.
            list -> 4.2.dp
            prev.level >= 3 -> 17.4.dp
            else -> 16.dp
        }
        next is Heading -> when (next.level) { 1 -> 18.9.dp; 2 -> 17.4.dp; else -> 15.dp }
        list -> 3.6.dp
        else -> 8.dp
    }
}

/** Set over the blocks of a reply still being written out ([BlockColumn]). */
private val LocalBeingWritten = androidx.compose.runtime.compositionLocalOf { false }

/** Marks a gap, which has nothing to draw and so takes no layer. */
private val MdGap = Any()

/**
 * A Column of blocks. A reply is one row with one layer, so each step of
 * writing it out drew every paragraph of it again for the few letters at its
 * end. While it is being written each child of a [layered] column has a
 * layer of its own, and only the one that grew is drawn again; a finished
 * reply is back to one.
 */
@Composable
private fun BlockColumn(layered: Boolean, spacing: Dp = 0.dp, content: @Composable () -> Unit) {
    val layers = layered && LocalBeingWritten.current
    androidx.compose.ui.layout.Layout(content, measurePolicy = remember(layers, spacing) { BlockColumnPolicy(layers, spacing) })
}

private class BlockColumnPolicy(private val layers: Boolean, private val spacing: Dp) : androidx.compose.ui.layout.MeasurePolicy {
    override fun androidx.compose.ui.layout.MeasureScope.measure(
        measurables: List<androidx.compose.ui.layout.Measurable>,
        constraints: androidx.compose.ui.unit.Constraints,
    ): androidx.compose.ui.layout.MeasureResult {
        val gap = spacing.roundToPx()
        var width = 0
        var height = 0
        val placeables = measurables.map { m ->
            val left = if (constraints.hasBoundedHeight) (constraints.maxHeight - height).coerceAtLeast(0) else androidx.compose.ui.unit.Constraints.Infinity
            m.measure(androidx.compose.ui.unit.Constraints(maxWidth = constraints.maxWidth, maxHeight = left)).also {
                width = maxOf(width, it.width)
                height += it.height + gap
            }
        }
        if (placeables.isNotEmpty()) height -= gap
        return layout(constraints.constrainWidth(width), constraints.constrainHeight(height)) {
            var y = 0
            placeables.forEachIndexed { i, p ->
                if (layers && measurables[i].layoutId !== MdGap) p.placeRelativeWithLayer(0, y) else p.placeRelative(0, y)
                y += p.height + gap
            }
        }
    }
}

/** Block children with MarkdownUI's block spacing. */
@Composable
private fun MdChildren(parent: Node, ctx: MdCtx) {
    BlockColumn(layered = ctx.depth == 0) {
        var prev: Node? = null
        var n = parent.firstChild
        while (n != null) {
            if (n !is TaskListItemMarker) {
                val gap = if (prev != null) blockGap(prev, n)
                    // First block: only the heading's own top padding.
                    else if (n is Heading) when (n.level) { 1 -> 4.dp; 2 -> 2.dp; else -> 0.dp } else 0.dp
                if (gap > 0.dp) Spacer(Modifier.layoutId(MdGap).height(gap))
                MdBlock(n, ctx)
                prev = n
            }
            n = n.next
        }
    }
}

@Composable
private fun MdBlock(node: Node, ctx: MdCtx) {
    when (node) {
        is Paragraph -> MdParagraph(node)
        is Heading -> {
            // The theme's `.padding(.top, 4/2)` is folded into [blockGap].
            headingStyle(node.level).let { style ->
                val fit = remember { FitText() }
                MdInlineText(node, style, Modifier.fitLines(style.lineHeight, text = fit), fit = fit)
            }
        }
        is BlockQuote -> {
            // The text colour, faint: the separator grey is the grey of the
            // personal page and vanished on it.
            val bar = Theme.Text.primary.copy(alpha = 0.22f)
            Box(
                Modifier.drawWithContent {
                    drawContent()
                    drawRect(bar, Offset.Zero, androidx.compose.ui.geometry.Size(2.dp.toPx(), size.height))
                }.padding(start = 12.dp),
            ) {
                CompositionLocalProvider(LocalContentColor provides Sys.secondaryLabel) { MdChildren(node, ctx) }
            }
        }
        is BulletList -> MdList(node, ordered = false, start = 1, ctx)
        is OrderedList -> MdList(node, ordered = true, start = node.markerStartNumber ?: 1, ctx)
        is FencedCodeBlock -> CodeBlockView(fenceText(node), selectable = LocalMarkdownSelectable.current)
        is IndentedCodeBlock -> CodeBlockView("```\n${node.literal.removeSuffix("\n")}\n```", selectable = LocalMarkdownSelectable.current)
        is ThematicBreak -> Hairline(Modifier.padding(vertical = 6.dp))
        is HtmlBlock -> MdHtmlBlock(node, ctx)
        is TableBlock -> MdTable(node)
        is Document -> MdChildren(node, ctx)
        else -> if (node.firstChild != null) MdChildren(node, ctx)
    }
}

/**
 * An HTML block (`<p align="center">…`, `<div>…`, a comment): its wrapper
 * tags and comments dropped and the rest read as markdown, whose inline
 * tags `inlines` styles. What is still all HTML shows its text.
 */
@Composable
private fun MdHtmlBlock(node: HtmlBlock, ctx: MdCtx) {
    val inner = remember(node.literal) {
        node.literal.replace(htmlComment, "").replace(htmlWrapper, "\n").trim()
    }
    if (inner.isEmpty()) return
    val doc = remember(inner) { MarkdownParse.parse(inner) }
    if (inner != node.literal.trim() && doc.firstChild !is HtmlBlock) {
        MdChildren(doc, ctx)
    } else {
        val plain = remember(inner) { android.text.Html.fromHtml(inner, android.text.Html.FROM_HTML_MODE_COMPACT).toString().trim() }
        val fit = remember { FitText() }
        if (plain.isNotEmpty()) Text(AnnotatedString(plain).untrackedCjk(), Modifier.trimLineSpacing(fit), style = paragraphStyle, color = LocalContentColor.current, onTextLayout = { fit.layout = it })
    }
}

private val htmlComment = Regex("""<!--.*?-->""", RegexOption.DOT_MATCHES_ALL)
private val htmlWrapper = Regex("""</?(p|div|center|section|article|header|footer|figure|figcaption|span|font)(\s[^>]*)?>""", RegexOption.IGNORE_CASE)

@Composable
private fun MdParagraph(p: Paragraph) {
    // A paragraph of only images renders the images (MarkdownUI's image flow).
    val images = mutableListOf<Image>()
    var onlyImages = true
    var c = p.firstChild
    while (c != null) {
        when {
            c is Image && MathText.latex(c.destination ?: "") != null -> onlyImages = false
            c is Image -> images.add(c)
            c is SoftLineBreak || c is HardLineBreak -> {}
            c is org.commonmark.node.Text && c.literal.isBlank() -> {}
            else -> onlyImages = false
        }
        c = c.next
    }
    if (onlyImages && images.isNotEmpty()) {
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) { images.forEach { RemoteImage(it.destination ?: "") } }
        return
    }
    val fit = remember { FitText() }
    MdInlineText(p, paragraphStyle, Modifier.trimLineSpacing(fit), fit = fit)
}

/** A fence inside a list or a quote, as [CodeBlockView] takes one. */
internal fun fenceText(node: FencedCodeBlock): String {
    val fence = (node.fenceCharacter ?: "`").repeat(3)
    return "$fence${node.info ?: ""}\n${node.literal.removeSuffix("\n")}\n$fence"
}

/** A node's words in the faces they're drawn in, to be measured ahead of
 *  time (MarkdownAhead): no colours of the page, no icons, no math. */
internal fun measuredText(node: Node): AnnotatedString =
    buildAnnotatedString { inlines(node, Color.Unspecified, Color.Unspecified) }.untrackedCjk()

/** What `inlines` found that needs inline content: favicons and math. */
private class InlineNeeds {
    val hosts = mutableSetOf<String>()
    /** The ones whose icon is not in the text yet. */
    val waits = mutableSetOf<String>()
    val math = mutableSetOf<String>()
}

@Composable
internal fun MdInlineText(node: Node, style: TextStyle, modifier: Modifier = Modifier, align: TextAlign? = null, fit: FitText? = null, end: String = "") {
    val accent = Theme.accent
    val code = Theme.Surface.inlineCode
    // Each web link gets its site's favicon in front (WebLinks), once fetched.
    val version = Favicons.version.intValue
    val needs = remember(node, version) { InlineNeeds() }
    val s = remember(node, accent, code, version, end) {
        needs.hosts.clear()
        needs.math.clear()
        buildAnnotatedString { inlines(node, accent, code, needs) }.endedBy(end).untrackedCjk()
    }
    LoadFavicons(needs.hosts)
    val density = LocalDensity.current
    val mathSet = remember(s) { if (needs.math.isEmpty()) emptySet() else needs.math.toSet() }
    val webContent = WebLinks.inlineContent(needs.hosts, density)
    val mathContent = MathImages.inlineContent(mathSet, density, with(density) { style.fontSize.toPx() })
    val content = remember(webContent, mathContent) {
        when {
            webContent.isEmpty() -> mathContent
            mathContent.isEmpty() -> webContent
            else -> webContent + mathContent
        }
    }
    // A find match or a quoted passage marked behind the words.
    val marker = LocalTextMarker.current
    val marks = remember(marker, s) { marker?.marks(MarkText(s.text)).orEmpty() }
    val layout = remember { mutableStateOf<androidx.compose.ui.text.TextLayoutResult?>(null) }
    Text(
        s, modifier.comingUp(s.length) { layout.value }.textMarks(marks, style.fontSize) { layout.value },
        color = LocalContentColor.current, style = style, textAlign = align, inlineContent = content,
        onTextLayout = {
            fit?.layout = it
            layout.value = it
        },
    )
}

/** What a table draws of a cell: its [text], and the sites whose icon was not there yet ([waits]). */
internal class InlineWords(val text: AnnotatedString, val waits: Set<String>) {
    /** Each link, and each site's icon, where it is in the text. */
    val links = text.getLinkAnnotations(0, text.length)
    val icons = with(WebLinks) { text.favicons() }
}

/** [node]'s words for a table to draw. Null when it holds a formula, which
 *  needs a text of its own ([MdInlineText]). */
internal fun inlineWords(node: Node, accent: Color, code: Color): InlineWords? {
    val needs = InlineNeeds()
    val s = buildAnnotatedString { inlines(node, accent, code, needs) }
    if (needs.math.isNotEmpty()) return null
    val links = s.getLinkAnnotations(0, s.length)
    // A Text gives its links their look as it is composed; drawn words need it in them.
    val said = if (links.isEmpty()) s else AnnotatedString.Builder(s).apply {
        for (l in links) l.item.styles?.style?.let { addStyle(it, l.start, l.end) }
    }.toAnnotatedString()
    return InlineWords(said.untrackedCjk(), needs.waits)
}

/** A link's site, for its favicon: web links only, and not one wrapped
 *  round an image (a badge), which shows its own picture. */
private fun Link.faviconHost(): String? {
    var c = firstChild
    while (c != null) {
        if (c is Image) return null
        c = c.next
    }
    return WebLinks.host(destination ?: return null)
}

private fun Node.insideLink(): Boolean {
    var p = parent
    while (p != null) {
        if (p is Link) return true
        p = p.parent
    }
    return false
}

private val htmlTag = Regex("""^<(/?)([a-zA-Z][a-zA-Z0-9-]*)([^>]*?)(/?)>$""")
private val hrefAttr = Regex("""href\s*=\s*["']([^"']+)["']""", RegexOption.IGNORE_CASE)

/** The look of an inline HTML tag models write, or null for one with no look
 *  of its own (<abbr>, <span>…), which keeps its text. */
private fun htmlTagStyle(name: String, codeBg: Color): SpanStyle? = when (name) {
    "b", "strong" -> SpanStyle(fontWeight = FontWeight.SemiBold)
    "i", "em", "cite", "dfn", "var" -> SpanStyle(fontStyle = FontStyle.Italic)
    "s", "del", "strike" -> SpanStyle(textDecoration = TextDecoration.LineThrough)
    "u", "ins" -> SpanStyle(textDecoration = TextDecoration.Underline)
    "kbd", "code", "tt", "samp" -> SpanStyle(fontFamily = Mono, letterSpacing = MonoTracking, fontSize = 0.9.em, background = codeBg)
    "mark" -> SpanStyle(background = Color(0x66FFD54F))
    "sup" -> SpanStyle(baselineShift = BaselineShift(0.4f), fontSize = 0.75.em)
    "sub" -> SpanStyle(baselineShift = BaselineShift(-0.2f), fontSize = 0.75.em)
    "small" -> SpanStyle(fontSize = 0.85.em)
    "big" -> SpanStyle(fontSize = 1.15.em)
    else -> null
}

private fun AnnotatedString.Builder.inlines(parent: Node, accent: Color, codeBg: Color, needs: InlineNeeds? = null) {
    // Inline HTML tags this run opened: name and style index, closed by
    // their end tag or at the run's end.
    val open = ArrayList<Pair<String, Int>>(0)
    // Text right after a <br> drops its leading spaces (`a <br> b`).
    var afterBr = false
    var n = parent.firstChild
    while (n != null) {
        val wasAfterBr = afterBr
        afterBr = false
        when (n) {
            is org.commonmark.node.Text -> append(breakAfterHyphens(if (wasAfterBr) n.literal.trimStart(' ') else n.literal))
            // `.code { FontFamilyVariant(.monospaced); FontSize(.em(0.9)); BackgroundColor(inlineCode) }`
            is Code -> {
                val style = SpanStyle(fontFamily = Mono, letterSpacing = MonoTracking, fontSize = 0.9.em, background = codeBg)
                // Code that is wholly an address opens, still code (CodeUrl).
                val url = if (n.insideLink()) null else CodeUrl.url(n.literal)
                if (url != null) withLink(LinkAnnotation.Url(url, CodeUrl.linkStyles)) { withStyle(style) { append(n.literal) } }
                else withStyle(style) { append(n.literal) }
            }
            is Emphasis -> withStyle(SpanStyle(fontStyle = FontStyle.Italic)) { inlines(n, accent, codeBg, needs) }
            is StrongEmphasis -> withStyle(SpanStyle(fontWeight = FontWeight.SemiBold)) { inlines(n, accent, codeBg, needs) }
            is Strikethrough -> withStyle(SpanStyle(textDecoration = TextDecoration.LineThrough)) { inlines(n, accent, codeBg, needs) }
            is Link -> {
                n.faviconHost()?.let { host ->
                    needs?.hosts?.add(host)
                    if (!with(WebLinks) { appendFavicon(host) }) needs?.waits?.add(host)
                }
                withLink(LinkAnnotation.Url(n.destination ?: "", TextLinkStyles(SpanStyle(color = accent)))) { inlines(n, accent, codeBg, needs) }
            }
            is Image -> {
                val latex = MathText.latex(n.destination ?: "")
                if (latex != null && needs != null) {
                    needs.math.add(latex)
                    appendInlineContent(MathImages.inlineId(latex), latex)
                } else if (latex != null) append(latex)
                else inlines(n, accent, codeBg, needs)
            }
            is SoftLineBreak -> append(" ")
            is HardLineBreak -> append("\n")
            is HtmlInline -> {
                val lit = n.literal
                val m = htmlTag.matchEntire(lit)
                when {
                    lit.startsWith("<!--") -> afterBr = wasAfterBr
                    m == null -> append(lit)
                    else -> {
                        val closing = m.groupValues[1] == "/"
                        val name = m.groupValues[2].lowercase()
                        when {
                            name == "br" -> { append("\n"); afterBr = true }
                            closing -> {
                                val i = open.indexOfLast { it.first == name }
                                if (i >= 0) {
                                    pop(open[i].second)
                                    while (open.size > i) open.removeAt(open.size - 1)
                                }
                            }
                            m.groupValues[4] == "/" -> {}
                            name == "a" -> hrefAttr.find(m.groupValues[3])?.let { h ->
                                open.add(name to pushLink(LinkAnnotation.Url(h.groupValues[1], TextLinkStyles(SpanStyle(color = accent)))))
                            }
                            else -> htmlTagStyle(name, codeBg)?.let { open.add(name to pushStyle(it)) }
                        }
                    }
                }
            }
            else -> inlines(n, accent, codeBg, needs)
        }
        n = n.next
    }
    if (open.isNotEmpty()) pop(open[0].second)
}

@Composable
private fun MdList(list: Node, ordered: Boolean, start: Int, ctx: MdCtx) {
    BlockColumn(layered = ctx.depth == 0) {
        var item = list.firstChild
        var i = 0
        while (item != null && !(ctx.head && i >= HEAD_LINES)) {
            if (item is ListItem) {
                // `.listItem { $0.label.markdownMargin(top: .em(0.25)) }`
                // `.markdownMargin(top: .em(0.25))`; measured 4.1pt top-to-top.
                if (i > 0) Spacer(Modifier.layoutId(MdGap).height(4.1.dp))
                MdListItem(item, ordered, start + i, ctx)
                i++
            }
            item = item.next
        }
    }
}

@Composable
private fun MdListItem(item: ListItem, ordered: Boolean, number: Int, ctx: MdCtx) {
    val task = item.firstChild as? TaskListItemMarker
    Row {
        // MarkdownUI's marker column: 1.5em wide, trailing-aligned, on the
        // first baseline, then 0.5em to the text (measured: bullet ends 25pt
        // in, text starts 35pt in). The width includes the gap.
        Box(Modifier.widthIn(min = 34.dp).padding(end = 8.5.dp), contentAlignment = Alignment.TopEnd) {
            when {
                task != null -> Box(Modifier.padding(top = 1.5.dp)) {
                    Sym(if (task.isChecked) "checkmark.square.fill" else "square", 17.dp, if (task.isChecked) Theme.accent else Sys.secondaryLabel)
                }
                ordered -> Text("$number.", Modifier.trimLineSpacing(), style = paragraphStyle.copy(fontFeatureSettings = "tnum"), color = LocalContentColor.current)
                else -> Text(
                    when (ctx.depth % 3) { 0 -> "•"; 1 -> "◦"; else -> "▪" },
                    Modifier.trimLineSpacing(), style = paragraphStyle, color = LocalContentColor.current,
                )
            }
        }
        Box(Modifier.weight(1f)) { MdChildren(item, ctx.copy(depth = ctx.depth + 1)) }
    }
}

@Composable
private fun MdTable(table: TableBlock) = MarkdownTableCard(table)

// MARK: - Code

@Composable
fun CodeBlockView(source: String, streaming: Boolean = false, diagram: Boolean = true, selectable: Boolean = false) {
    // A finished mermaid fence is drawn as its diagram (MermaidBlock.kt).
    if (diagram && !streaming && isMermaidFence(source)) {
        MermaidBlockView(source, remember(source) { parseFence(source) }.second)
        return
    }
    var copied by remember { mutableStateOf(false) }
    var copySeq by remember { mutableIntStateOf(0) }
    var copyJob by remember { mutableStateOf<Job?>(null) }
    val dark = LocalDark.current
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()
    val p = remember(source) { parseFence(source) }
    val shape = RoundedCornerShape(Theme.Radius.code)
    val copyTint = if (copied) Motion.copiedTint(dark) else Sys.secondaryLabel
    Column(
        Modifier.fillMaxWidth()
            .clip(shape)
            .background(Theme.Surface.codeBlock)
            .border(hairlineWidth, Theme.Surface.codeEdge, shape),
    ) {
        Row(
            Modifier.fillMaxWidth()
                .padding(horizontal = 12.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            T(p.first.ifEmpty { "code" }, IosFont.caption.medium, Sys.secondaryLabel)
            Spacer(Modifier.weight(1f))
            Row(
                Modifier.height(24.dp)
                    .padding(horizontal = 4.dp)
                    .pressable(scale = 0.92f, dim = 0.75f) {
                        clipboard.setText(AnnotatedString(p.second))
                        Haptics.impact(Haptics.Impact.Light)
                        copyJob?.cancel()
                        copySeq += 1
                        copied = true
                        copyJob = scope.launch { delay(1500); copied = false }
                    },
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                AnimatedVisibility(
                    visible = copied,
                    enter = fadeIn(tween(150, easing = Motion.enter)) + expandHorizontally(Motion.snappySize),
                    exit = fadeOut(tween(110, easing = Motion.enter)) + shrinkHorizontally(Motion.snappySize),
                ) {
                    T("Copied", IosFont.caption.medium, copyTint)
                }
                Box(Modifier.size(18.dp, 24.dp), contentAlignment = Alignment.Center) {
                    AnimatedContent(
                        targetState = copied,
                        transitionSpec = {
                            (scaleIn(initialScale = 0.9f, animationSpec = Motion.pop()) + fadeIn(tween(150, easing = Motion.enter)))
                                .togetherWith(scaleOut(targetScale = 0.9f, animationSpec = tween(110, easing = Motion.enter)) + fadeOut(tween(110, easing = Motion.enter)))
                        },
                        label = "code-copy-ic",
                    ) { isCopied ->
                        Sym(if (isCopied) "checkmark" else "doc.on.doc", IosFont.caption.semibold, copyTint)
                    }
                }
            }
        }
        Hairline()
        Box(Modifier.fillMaxWidth().copySweep(copySeq, dark).horizontalScroll(rememberScrollState())) {
            // A selection needs the whole text.
            if (selectable) Box(Modifier.padding(12.dp)) { HighlightedCode(p.second, p.first, streaming) }
            else CodeSheet(p.second, p.first, streaming, Modifier.padding(12.dp))
        }
    }
}

/** The language and the code of a fenced block. */
internal fun parseFence(source: String): Pair<String, String> {
    val head = source.indexOf('\n')
    val lang = (if (head < 0) source else source.substring(0, head)).dropWhile { it == '`' || it == '~' || it == ' ' }.trim { it == ' ' || it == '\t' }
    if (head < 0) return lang to ""
    val last = source.lastIndexOf('\n') + 1
    val closed = last < source.length && source.substring(last).trim { it == ' ' || it == '\t' }.all { it == '`' || it == '~' }
    return lang to if (!closed) source.substring(head + 1) else if (last == head + 1) "" else source.substring(head + 1, last - 1)
}

@Composable
fun HighlightedCode(code: String, language: String, streaming: Boolean) {
    val lines = remember { FitText() }
    val fit = Modifier.fitLines(IosFont.code.lineHeight, text = lines)
    val laidOut = { l: androidx.compose.ui.text.TextLayoutResult -> lines.layout = l }
    if (streaming || code.length > 20_000) {
        val plain = expandTabs(code)
        Text(plain, fit.comingUp(plain.length) { lines.layout }, style = IosFont.code, color = LocalContentColor.current, softWrap = false, onTextLayout = laidOut)
    } else {
        val dark = LocalDark.current
        val cached = remember(code, language, dark) { MdCache.peekHighlighted(code, language, dark) }
        if (cached != null) {
            Text(cached, fit, style = IosFont.code, softWrap = false, onTextLayout = laidOut)
        } else if (code.length <= 256) {
            val s = remember(code, language, dark) { MdCache.highlighted(code, language, dark) }
            Text(s, fit, style = IosFont.code, softWrap = false, onTextLayout = laidOut)
        } else {
            val asyncStyled by androidx.compose.runtime.produceState<androidx.compose.ui.text.AnnotatedString?>(null, code, language, dark) {
                value = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.Default) {
                    MdCache.highlighted(code, language, dark)
                }
            }
            val s = asyncStyled
            if (s != null) {
                Text(s, fit, style = IosFont.code, softWrap = false, onTextLayout = laidOut)
            } else {
                val plain = remember(code) { expandTabs(code) }
                Text(plain, fit, style = IosFont.code, color = LocalContentColor.current, softWrap = false, onTextLayout = laidOut)
            }
        }
    }
}

/**
 * UIKit text puts a tab stop every 28pt; Android's layout steps tabs by 20px,
 * so an indented line barely moved. Spell each tab as the spaces that reach
 * the same 28pt stop at the 9.89pt advance of 16pt SF Mono (JetBrains Mono + MonoTracking).
 */
fun expandTabs(text: String): String {
    if ('\t' !in text) return text
    val sb = StringBuilder(text.length + 16)
    var col = 0
    for (ch in text) {
        when (ch) {
            '\t' -> {
                val x = col * 9.89f
                val stop = (kotlin.math.floor(x / 28f) + 1) * 28f
                val n = kotlin.math.round((stop - x) / 9.89f).toInt().coerceAtLeast(1)
                repeat(n) { sb.append(' ') }
                col += n
            }
            '\n' -> { sb.append(ch); col = 0 }
            else -> { sb.append(ch); col++ }
        }
    }
    return sb.toString()
}

/**
 * Highlightr (highlight.js) in Kotlin: a tokenizer per language family that
 * tags hljs scopes, painted with the same two hljs themes the iOS app uses
 * (`xcode` light, `atom-one-dark` dark). Results are cached like the Swift.
 */
object Highlighter {
    private val cache = me.yetone.alma.support.Lru<Triple<String, String, Boolean>, AnnotatedString>(256)
    private val genericRegexCache = java.util.concurrent.ConcurrentHashMap<Pair<Family, String>, Regex>()

    private fun nextNonSpaceChar(s: String, from: Int): Char? {
        var i = from
        val n = s.length
        while (i < n) {
            val c = s[i]
            if (c != ' ' && c != '\t') return c
            i++
        }
        return null
    }

    private enum class Scope { Comment, Quote, Keyword, Literal, BuiltIn, Type, Title, String, Number, Attr, Variable, Name, Meta, Section, Bullet, Link, Addition, Deletion, Strong, Emphasis, Code }

    private class Palette(val base: Color, val styles: Map<Scope, SpanStyle>)

    private val xcode = Palette(
        Color(0xFF000000),
        mapOf(
            Scope.Comment to SpanStyle(color = Color(0xFF006A00)),
            Scope.Quote to SpanStyle(color = Color(0xFF006A00)),
            Scope.Keyword to SpanStyle(color = Color(0xFFAA0D91)),
            Scope.Literal to SpanStyle(color = Color(0xFFAA0D91)),
            Scope.Name to SpanStyle(color = Color(0xFF000088)),
            Scope.Variable to SpanStyle(color = Color(0xFF3F6E74)),
            Scope.String to SpanStyle(color = Color(0xFFC41A16)),
            Scope.Code to SpanStyle(color = Color(0xFFC41A16)),
            Scope.Link to SpanStyle(color = Color(0xFF0E0EFF)),
            Scope.Title to SpanStyle(color = Color(0xFF1C00CF)),
            Scope.Bullet to SpanStyle(color = Color(0xFF1C00CF)),
            Scope.Number to SpanStyle(color = Color(0xFF1C00CF)),
            Scope.Section to SpanStyle(color = Color(0xFF643820)),
            Scope.Meta to SpanStyle(color = Color(0xFF643820)),
            Scope.Type to SpanStyle(color = Color(0xFF5C2699)),
            Scope.BuiltIn to SpanStyle(color = Color(0xFF5C2699)),
            Scope.Attr to SpanStyle(color = Color(0xFF836C28)),
            Scope.Strong to SpanStyle(fontWeight = FontWeight.Bold),
            Scope.Emphasis to SpanStyle(fontStyle = FontStyle.Italic),
        ),
    )

    private val atomOneDark = Palette(
        Color(0xFFABB2BF),
        mapOf(
            // atom-one-dark italicises these, but iOS draws them upright (its monospaced face has no italic).
            Scope.Comment to SpanStyle(color = Color(0xFF5C6370)),
            Scope.Quote to SpanStyle(color = Color(0xFF5C6370)),
            Scope.Keyword to SpanStyle(color = Color(0xFFC678DD)),
            Scope.Section to SpanStyle(color = Color(0xFFE06C75)),
            Scope.Name to SpanStyle(color = Color(0xFFE06C75)),
            Scope.Deletion to SpanStyle(color = Color(0xFFE06C75)),
            Scope.Literal to SpanStyle(color = Color(0xFF56B6C2)),
            Scope.String to SpanStyle(color = Color(0xFF98C379)),
            Scope.Addition to SpanStyle(color = Color(0xFF98C379)),
            Scope.Attr to SpanStyle(color = Color(0xFFD19A66)),
            Scope.Variable to SpanStyle(color = Color(0xFFD19A66)),
            Scope.Number to SpanStyle(color = Color(0xFFD19A66)),
            Scope.Type to SpanStyle(color = Color(0xFFD19A66)),
            Scope.Bullet to SpanStyle(color = Color(0xFF61AEEE)),
            Scope.Link to SpanStyle(color = Color(0xFF61AEEE), textDecoration = TextDecoration.Underline),
            Scope.Meta to SpanStyle(color = Color(0xFF61AEEE)),
            Scope.Title to SpanStyle(color = Color(0xFF61AEEE)),
            Scope.BuiltIn to SpanStyle(color = Color(0xFFE6C07B)),
            Scope.Strong to SpanStyle(fontWeight = FontWeight.Bold),
            Scope.Emphasis to SpanStyle(fontStyle = FontStyle.Italic),
        ),
    )

    fun attributed(code: String, language: String, dark: Boolean): AnnotatedString =
        cache.getOrPut(Triple(code, language, dark)) { styled(code, language, dark) }

    /** [attributed], not kept here. Off the main thread for anything long. */
    fun styled(code: String, language: String, dark: Boolean): AnnotatedString {
        val pal = if (dark) atomOneDark else xcode
        val lang = language.lowercase().substringBefore(' ').trim()
        val spans = tokenize(code, lang)
        return buildAnnotatedString {
            withStyle(SpanStyle(color = pal.base)) {
                append(code)
            }
            for ((range, scope) in spans) {
                // A quote in a markdown sample is body text, not a comment (the Swift `liftQuotes`).
                if (scope == Scope.Quote && isMarkdown(lang)) continue
                val st = pal.styles[scope] ?: continue
                addStyle(st, range.first, range.last + 1)
            }
        }
    }

    private fun isMarkdown(l: String) = l == "markdown" || l == "md" || l == "mdx"

    /** The language for a file, by its name (the Swift `language(forPath:)`); "" (plain) when there is none. */
    fun language(path: String): String {
        val name = path.substringAfterLast('/')
        when (name.lowercase()) {
            "dockerfile", "containerfile" -> return "dockerfile"
            "makefile", "gnumakefile" -> return "makefile"
        }
        val ext = if ('.' in name) name.substringAfterLast('.').lowercase() else ""
        return when (ext) {
            "swift" -> "swift"
            "ts", "tsx", "mts", "cts" -> "typescript"
            "js", "jsx", "mjs", "cjs" -> "javascript"
            "py" -> "python"
            "rb" -> "ruby"
            "go" -> "go"
            "rs" -> "rust"
            "java" -> "java"
            "kt", "kts" -> "kotlin"
            "c", "h" -> "c"
            "cc", "cpp", "cxx", "hpp", "hh" -> "cpp"
            "m", "mm" -> "objectivec"
            "cs" -> "csharp"
            "php" -> "php"
            "sh", "zsh", "bash", "fish" -> "bash"
            "lua" -> "lua"
            "sql" -> "sql"
            "html", "htm", "xml", "svg", "plist", "vue", "svelte" -> "xml"
            "css" -> "css"
            "scss" -> "scss"
            "less" -> "less"
            "json", "jsonc" -> "json"
            "yaml", "yml" -> "yaml"
            "toml", "ini", "cfg" -> "ini"
            "md", "markdown", "mdx" -> "markdown"
            "dart" -> "dart"
            "scala" -> "scala"
            "ex", "exs" -> "elixir"
            "diff", "patch" -> "diff"
            else -> ""
        }
    }

    // MARK: Languages

    private enum class Family { CLike, Python, Shell, Ruby, Sql, Json, Yaml, Markup, Css, Markdown, Diff, Toml, Plain }

    private fun family(l: String): Family = when (l) {
        "" -> Family.CLike
        "py", "python", "python3", "gyp" -> Family.Python
        "sh", "bash", "shell", "zsh", "console", "shellsession", "fish", "dockerfile", "docker", "makefile", "make", "powershell", "ps1" -> Family.Shell
        "rb", "ruby", "gemspec", "podspec", "rake" -> Family.Ruby
        "sql", "pgsql", "postgres", "mysql", "sqlite" -> Family.Sql
        "json", "jsonc", "json5" -> Family.Json
        "yaml", "yml" -> Family.Yaml
        "html", "xml", "svg", "xhtml", "plist", "vue", "svelte", "jsx-html", "xaml" -> Family.Markup
        "css", "scss", "sass", "less" -> Family.Css
        "markdown", "md", "mdx" -> Family.Markdown
        "diff", "patch" -> Family.Diff
        "toml", "ini", "cfg", "conf", "properties", "editorconfig" -> Family.Toml
        "text", "txt", "plaintext", "plain", "log" -> Family.Plain
        else -> Family.CLike
    }

    private val keywords: Map<String, Set<String>> = mapOf(
        "js" to setOf("var", "let", "const", "function", "return", "if", "else", "for", "while", "do", "switch", "case", "default", "break", "continue", "new", "delete", "typeof", "instanceof", "in", "of", "class", "extends", "super", "this", "import", "export", "from", "as", "async", "await", "yield", "try", "catch", "finally", "throw", "static", "get", "set", "void", "with", "debugger", "interface", "type", "enum", "implements", "private", "protected", "public", "readonly", "declare", "namespace", "abstract", "keyof", "satisfies", "module"),
        "swift" to setOf("func", "let", "var", "if", "else", "guard", "return", "for", "in", "while", "repeat", "switch", "case", "default", "break", "continue", "fallthrough", "struct", "class", "enum", "protocol", "extension", "import", "init", "deinit", "self", "Self", "super", "static", "private", "fileprivate", "public", "internal", "open", "final", "override", "mutating", "throws", "throw", "rethrows", "try", "catch", "do", "defer", "async", "await", "actor", "some", "any", "where", "as", "is", "typealias", "associatedtype", "inout", "lazy", "weak", "unowned", "convenience", "required", "subscript", "operator", "nonisolated", "isolated", "sending", "consuming", "borrowing"),
        "kotlin" to setOf("fun", "val", "var", "if", "else", "when", "return", "for", "in", "while", "do", "class", "object", "interface", "enum", "sealed", "data", "inline", "value", "import", "package", "private", "public", "internal", "protected", "override", "open", "abstract", "final", "companion", "this", "super", "is", "as", "try", "catch", "finally", "throw", "suspend", "by", "get", "set", "init", "constructor", "typealias", "lateinit", "const", "operator", "infix", "reified", "out", "where", "break", "continue", "annotation", "vararg", "crossinline", "noinline"),
        "java" to setOf("public", "private", "protected", "static", "final", "class", "interface", "enum", "extends", "implements", "new", "return", "if", "else", "for", "while", "do", "switch", "case", "default", "break", "continue", "try", "catch", "finally", "throw", "throws", "import", "package", "this", "super", "void", "int", "long", "short", "byte", "char", "boolean", "float", "double", "abstract", "synchronized", "volatile", "transient", "native", "instanceof", "var", "record", "sealed", "permits", "yield"),
        "go" to setOf("func", "var", "const", "type", "struct", "interface", "map", "chan", "package", "import", "return", "if", "else", "for", "range", "switch", "case", "default", "break", "continue", "go", "defer", "select", "fallthrough", "goto"),
        "rust" to setOf("fn", "let", "mut", "const", "static", "struct", "enum", "trait", "impl", "for", "in", "while", "loop", "if", "else", "match", "return", "break", "continue", "use", "mod", "pub", "crate", "self", "Self", "super", "as", "where", "move", "ref", "type", "unsafe", "async", "await", "dyn", "extern"),
        "c" to setOf("auto", "break", "case", "char", "const", "continue", "default", "do", "double", "else", "enum", "extern", "float", "for", "goto", "if", "inline", "int", "long", "register", "return", "short", "signed", "sizeof", "static", "struct", "switch", "typedef", "union", "unsigned", "void", "volatile", "while", "class", "namespace", "template", "typename", "public", "private", "protected", "virtual", "override", "new", "delete", "this", "using", "try", "catch", "throw", "constexpr", "auto", "bool", "nullptr", "operator", "friend", "explicit", "noexcept", "static_cast", "dynamic_cast", "reinterpret_cast", "const_cast", "@interface", "@implementation", "@end", "@property", "self", "id"),
        "cs" to setOf("using", "namespace", "class", "struct", "interface", "enum", "public", "private", "protected", "internal", "static", "readonly", "const", "void", "int", "string", "bool", "var", "new", "return", "if", "else", "for", "foreach", "in", "while", "do", "switch", "case", "default", "break", "continue", "try", "catch", "finally", "throw", "async", "await", "override", "virtual", "abstract", "sealed", "this", "base", "get", "set", "record", "is", "as", "out", "ref"),
        "php" to setOf("function", "return", "if", "else", "elseif", "foreach", "for", "while", "do", "switch", "case", "default", "break", "continue", "class", "interface", "trait", "extends", "implements", "new", "public", "private", "protected", "static", "echo", "use", "namespace", "try", "catch", "finally", "throw", "fn", "match", "as", "require", "include", "const"),
        "dart" to setOf("void", "var", "final", "const", "class", "extends", "implements", "with", "mixin", "import", "return", "if", "else", "for", "in", "while", "do", "switch", "case", "default", "break", "continue", "new", "this", "super", "async", "await", "yield", "try", "catch", "finally", "throw", "late", "required", "static", "enum", "typedef", "get", "set"),
        "python" to setOf("def", "class", "return", "if", "elif", "else", "for", "in", "while", "break", "continue", "pass", "import", "from", "as", "with", "try", "except", "finally", "raise", "lambda", "yield", "global", "nonlocal", "assert", "del", "not", "and", "or", "is", "async", "await", "match", "case"),
        "shell" to setOf("if", "then", "else", "elif", "fi", "for", "in", "do", "done", "while", "until", "case", "esac", "function", "return", "select", "time", "local", "export", "readonly", "declare", "unset", "FROM", "RUN", "CMD", "COPY", "ADD", "ENV", "ARG", "WORKDIR", "EXPOSE", "ENTRYPOINT", "USER", "VOLUME", "LABEL"),
        "ruby" to setOf("def", "class", "module", "end", "if", "elsif", "else", "unless", "case", "when", "while", "until", "for", "in", "do", "begin", "rescue", "ensure", "raise", "return", "yield", "self", "super", "require", "require_relative", "include", "extend", "attr_accessor", "attr_reader", "attr_writer", "then", "and", "or", "not", "lambda", "proc"),
        "sql" to setOf("select", "from", "where", "insert", "into", "values", "update", "set", "delete", "create", "table", "drop", "alter", "add", "column", "index", "primary", "key", "foreign", "references", "join", "inner", "left", "right", "outer", "on", "as", "and", "or", "not", "null", "is", "in", "like", "group", "by", "order", "having", "limit", "offset", "distinct", "union", "all", "case", "when", "then", "else", "end", "default", "unique", "exists", "with", "returning", "begin", "commit", "rollback", "transaction", "view", "trigger", "if", "asc", "desc", "integer", "text", "real", "blob", "varchar", "int", "boolean"),
    )

    private val literals = setOf("true", "false", "null", "nil", "None", "True", "False", "undefined", "NaN", "Infinity", "NULL", "YES", "NO", "iota")
    private val builtIns = setOf(
        "console", "window", "document", "Math", "JSON", "Promise", "Object", "Array", "String", "Number", "Boolean", "Error", "Map", "Set", "require", "module", "process",
        "print", "len", "range", "str", "int", "float", "list", "dict", "set", "tuple", "open", "super", "isinstance", "enumerate", "zip", "map", "filter", "sorted", "type", "object",
        "println", "printf", "fmt", "make", "append", "cap", "panic", "recover", "copy", "close", "new",
        "echo", "cd", "ls", "cat", "grep", "sed", "awk", "rm", "mkdir", "cp", "mv", "curl", "git", "npm", "pnpm", "yarn", "node", "sudo", "source", "exit", "set", "read", "test", "chmod", "brew", "pip", "python", "go", "cargo", "docker", "kubectl", "ssh",
        "Int", "Double", "Float", "Bool", "Character", "Any", "Unit", "Long", "Void", "Optional", "Result", "Vec", "Option", "Box", "Some", "Ok", "Err", "usize", "isize", "u8", "u16", "u32", "u64", "i8", "i16", "i32", "i64", "f32", "f64", "str", "char", "byte", "rune", "error", "uint", "int64", "int32", "float64", "string", "bool", "number", "boolean", "unknown", "never",
    )

    private fun keywordSet(l: String, fam: Family): Set<String> = when (fam) {
        Family.Python -> keywords.getValue("python")
        Family.Shell -> keywords.getValue("shell")
        Family.Ruby -> keywords.getValue("ruby")
        Family.Sql -> keywords.getValue("sql")
        else -> when (l) {
            "js", "javascript", "jsx", "ts", "typescript", "tsx", "mjs", "cjs", "node" -> keywords.getValue("js")
            "swift" -> keywords.getValue("swift")
            "kotlin", "kt", "kts" -> keywords.getValue("kotlin")
            "java", "groovy", "scala" -> keywords.getValue("java")
            "go", "golang" -> keywords.getValue("go")
            "rust", "rs" -> keywords.getValue("rust")
            "c", "h", "cpp", "c++", "cc", "hpp", "cxx", "objc", "objective-c", "objectivec", "m", "mm", "zig" -> keywords.getValue("c")
            "cs", "csharp", "c#" -> keywords.getValue("cs")
            "php" -> keywords.getValue("php")
            "dart" -> keywords.getValue("dart")
            // Auto-detect stand-in: the union of the common C-family keywords.
            else -> keywords.getValue("js") + keywords.getValue("swift") + keywords.getValue("kotlin") + keywords.getValue("go") + keywords.getValue("rust") + keywords.getValue("java")
        }
    }

    private val defKeywords = setOf("func", "fun", "fn", "def", "function", "class", "struct", "enum", "interface", "protocol", "trait", "type", "object", "extension", "impl", "module")

    private fun tokenize(code: String, l: String): List<Pair<IntRange, Scope>> {
        val fam = family(l)
        val out = mutableListOf<Pair<IntRange, Scope>>()
        when (fam) {
            Family.Plain -> {}
            Family.Markdown -> markdown(code, out)
            Family.Diff -> diff(code, out)
            Family.Markup -> markup(code, out)
            else -> generic(code, l, fam, out)
        }
        return out
    }

    private fun lineRegex(p: String) = Regex(p, RegexOption.MULTILINE)

    private val mdRules: List<Pair<Regex, Scope>> = listOf(
        lineRegex("""^```[\s\S]*?^```""") to Scope.Code,
        lineRegex("""^#{1,6}[ \t].*$""") to Scope.Section,
        lineRegex("""^.+\n(=+|-+)[ \t]*$""") to Scope.Section,
        lineRegex("""^[ \t]*>.*$""") to Scope.Quote,
        lineRegex("""^[ \t]*([-*+]|\d+\.)(?=[ \t])""") to Scope.Bullet,
        Regex("""`[^`\n]+`""") to Scope.Code,
        Regex("""\*\*[^*\n]+\*\*|__[^_\n]+__""") to Scope.Strong,
        Regex("""(?<![*\w])\*[^*\n]+\*(?!\*)|(?<![_\w])_[^_\n]+_(?!_)""") to Scope.Emphasis,
        Regex("""!?\[[^\]\n]*\]\([^)\n]*\)""") to Scope.Link,
    )

    private fun markdown(code: String, out: MutableList<Pair<IntRange, Scope>>) {
        val taken = BooleanArray(code.length)
        for ((re, scope) in mdRules) {
            for (m in re.findAll(code)) {
                val r = m.range
                if (r.isEmpty() || (r.first until r.last + 1).any { taken[it] }) continue
                for (i in r) taken[i] = true
                out.add(r to scope)
            }
        }
    }

    private fun diff(code: String, out: MutableList<Pair<IntRange, Scope>>) {
        var start = 0
        for (line in code.split("\n")) {
            val r = start until start + line.length
            when {
                line.startsWith("+++") || line.startsWith("---") || line.startsWith("diff ") || line.startsWith("index ") -> out.add(r to Scope.Meta)
                line.startsWith("@@") -> out.add(r to Scope.Meta)
                line.startsWith("+") || line.startsWith(">") -> out.add(r to Scope.Addition)
                line.startsWith("-") || line.startsWith("<") -> out.add(r to Scope.Deletion)
            }
            start += line.length + 1
        }
    }

    private val markupRe = Regex("""(<!--[\s\S]*?-->)|(<!\w[^>]*>)|(</?)([\w:.-]+)((?:\s+[\w:.@-]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+))?)*)\s*(/?>)?""")
    private val attrRe = Regex("""([\w:.@-]+)(?:\s*=\s*("[^"]*"|'[^']*'|[^\s>]+))?""")

    private fun markup(code: String, out: MutableList<Pair<IntRange, Scope>>) {
        for (m in markupRe.findAll(code)) {
            val g = m.groups
            when {
                g[1] != null -> out.add(g[1]!!.range to Scope.Comment)
                g[2] != null -> out.add(g[2]!!.range to Scope.Meta)
                else -> {
                    g[4]?.let { out.add(it.range to Scope.Name) }
                    g[5]?.let { attrs ->
                        for (a in attrRe.findAll(attrs.value)) {
                            val base = attrs.range.first
                            a.groups[1]?.let { out.add((it.range.first + base..it.range.last + base) to Scope.Attr) }
                            a.groups[2]?.let { out.add((it.range.first + base..it.range.last + base) to Scope.String) }
                        }
                    }
                }
            }
        }
    }

    private fun generic(code: String, l: String, fam: Family, out: MutableList<Pair<IntRange, Scope>>) {
        val re = genericRegexCache.getOrPut(fam to l) {
            val parts = mutableListOf<String>()
            // 1 comment
            val comment = when (fam) {
                Family.Python, Family.Shell, Family.Ruby, Family.Yaml -> """#[^\n]*"""
                // hljs `ini` (which also covers toml): `;` and `#` both start a comment.
                Family.Toml -> """[;#][^\n]*"""
                Family.Sql -> """--[^\n]*|/\*[\s\S]*?\*/"""
                Family.Json -> """//[^\n]*|/\*[\s\S]*?\*/"""
                Family.Css -> """/\*[\s\S]*?\*/"""
                else -> if (l == "php") """//[^\n]*|#[^\n]*|/\*[\s\S]*?\*/""" else """//[^\n]*|/\*[\s\S]*?\*/"""
            }
            parts.add("($comment)")
            // 2 string
            val string = when (fam) {
                Family.Python -> "\"\"\"[\\s\\S]*?\"\"\"|'''[\\s\\S]*?'''|[rbfuRBFU]{0,2}\"(?:\\\\.|[^\"\\\\\\n])*\"|[rbfuRBFU]{0,2}'(?:\\\\.|[^'\\\\\\n])*'"
                Family.Shell, Family.Ruby -> "\"(?:\\\\.|[^\"\\\\])*\"|'[^']*'|`[^`]*`"
                Family.Sql, Family.Css, Family.Yaml, Family.Toml, Family.Json -> "\"(?:\\\\.|[^\"\\\\\\n])*\"|'(?:\\\\.|[^'\\\\\\n])*'"
                else -> when (l) {
                    "rust", "rs" -> "\"(?:\\\\.|[^\"\\\\])*\"|'(?:\\\\.|[^'\\\\\\n])'"
                    "go", "golang", "js", "javascript", "jsx", "ts", "typescript", "tsx", "mjs", "cjs", "node", "" -> "\"(?:\\\\.|[^\"\\\\\\n])*\"|'(?:\\\\.|[^'\\\\\\n])*'|`(?:\\\\.|[^`\\\\])*`"
                    "swift", "kotlin", "kt", "kts" -> "\"\"\"[\\s\\S]*?\"\"\"|\"(?:\\\\.|[^\"\\\\\\n])*\"|'(?:\\\\.|[^'\\\\\\n])*'"
                    else -> "\"(?:\\\\.|[^\"\\\\\\n])*\"|'(?:\\\\.|[^'\\\\\\n])*'"
                }
            }
            parts.add("($string)")
            // 3 number
            parts.add("""(#[0-9a-fA-F]{3,8}\b|\b0[xX][0-9a-fA-F_]+\b|\b0[bB][01_]+\b|\b\d[\d_]*(?:\.\d+)?(?:[eE][+-]?\d+)?[a-zA-Z%]*\b)""")
            // 4 variable / meta
            parts.add(
                when (fam) {
                    Family.Shell, Family.Ruby -> """(\$\{[^}\n]*\}|\$[\w@#?*!$-]+|@{1,2}\w+)"""
                    Family.Python -> """(@[\w.]+)"""
                    Family.Css -> """(@[\w-]+|![\w]+|\$[\w-]+)"""
                    Family.Toml -> """(^\s*\[[^\]\n]*\])"""
                    else -> if (l == "php") """(\$\w+)""" else """(@\w+|#\s*(?:include|define|import|if|ifdef|ifndef|endif|else|pragma|elif|undef)\b[^\n]*)"""
                },
            )
            // 5 identifier
            parts.add("""([A-Za-z_][\w$]*)""")
            Regex(parts.joinToString("|"), RegexOption.MULTILINE)
        }
        val kw = when (fam) { Family.Json, Family.Yaml, Family.Toml, Family.Css -> emptySet(); else -> keywordSet(l, fam) }
        val caseInsensitive = fam == Family.Sql
        var lastWord = ""
        for (m in re.findAll(code)) {
            val g = m.groups
            when {
                g[1] != null -> out.add(m.range to Scope.Comment)
                g[2] != null -> {
                    // A JSON/YAML key: a string followed by a colon.
                    val isKey = (fam == Family.Json || fam == Family.Yaml) && nextNonSpaceChar(code, m.range.last + 1) == ':'
                    out.add(m.range to if (isKey) Scope.Attr else Scope.String)
                }
                g[3] != null -> out.add(m.range to Scope.Number)
                g[4] != null -> out.add(m.range to if (fam == Family.Toml) Scope.Section else if (fam == Family.Shell || fam == Family.Ruby || l == "php") Scope.Variable else Scope.Meta)
                g[5] != null -> {
                    val w = m.value
                    val next = code.getOrNull(m.range.last + 1)
                    val nextNonSpace = if (fam == Family.Yaml || fam == Family.Toml || fam == Family.Css) nextNonSpaceChar(code, m.range.last + 1) else null
                    val scope = when {
                        fam == Family.Yaml && (nextNonSpace == ':' || nextNonSpace == '=') -> Scope.Attr
                        // hljs `ini`: a key is what precedes `=`; a value only colours
                        // literals, numbers and strings (`url = git@github.com:…` stays plain).
                        fam == Family.Toml -> if (nextNonSpace == '=') Scope.Attr else if (w in literals) Scope.Literal else null
                        fam == Family.Css && nextNonSpace == ':' -> Scope.Attr
                        fam == Family.Css -> null
                        w in literals -> Scope.Literal
                        (if (caseInsensitive) w.lowercase() in kw else w in kw) -> Scope.Keyword
                        lastWord in defKeywords -> Scope.Title
                        w in builtIns -> Scope.BuiltIn
                        fam == Family.Shell -> null
                        next == '(' -> null
                        w.first().isUpperCase() && w.length > 1 && w.any { it.isLowerCase() } -> Scope.Type
                        else -> null
                    }
                    if (scope != null) out.add(m.range to scope)
                    lastWord = w
                    continue
                }
            }
            lastWord = ""
        }
    }
}

/**
 * UAX #14 lets a line break after a hyphen ("magpie-" / "releases"), and
 * TextKit does; Android's line breaker only breaks there when it hyphenates,
 * and turning hyphenation on would also split plain English words, which
 * iOS never does. A zero-width space after a hyphen between letters gives
 * the same break. Display only: copying uses the message's own text.
 */
private val hyphenInWord = Regex("(?<=\\p{L})-(?=\\p{L})")
internal fun breakAfterHyphens(s: String): String =
    if ('-' in s) s.replace(hyphenInWord, "-\u200B") else s
