// The pieces of a draft drawn as one thing, as on the desktop
// (desktop-native/internal/app/cmp_marks.go; Discord: lxcontract, ɴᴇᴋᴏ): a
// web link, a link icon in the place of its "https://" and a line under the
// rest; and, on a quiet badge, the command a message starts with, a picked
// skill and a picked mention.
//
// The draft keeps every character: only how it is shown changes.
package me.yetone.alma.chat

import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.input.OutputTransformation
import androidx.compose.foundation.text.input.TextFieldDecorator
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.layout.Box
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.vector.VectorPainter
import androidx.compose.ui.graphics.vector.rememberVectorPainter
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import me.yetone.alma.agents.AgentCommand
import me.yetone.alma.design.SymIcons
import me.yetone.alma.markdown.WebLinks

object ComposerMarks {
    /** A piece of the draft. A link's scheme with its "://" is start..<host;
     *  the others have no such part (host == start). */
    data class Mark(val start: Int, val host: Int, val end: Int) {
        val isLink: Boolean get() = host > start
    }

    /** The field's text as it is shown, and the marks' places in it. */
    class Shown(val text: String, val edits: List<Edit>, val marks: List<Mark>)

    /** Characters start..<end of the draft shown as `with`. */
    data class Edit(val start: Int, val end: Int, val with: String)

    /** What stands in a link's scheme's place: room for the icon, about an em
     *  wide, which no line breaks after (one does after an em space). */
    const val ICON_ROOM = "\u00A0\u00A0\u00A0\u00A0"
    private const val MAX = 40

    /** The web links of a draft. One in the middle of a word, in a code block
     *  or in a Markdown link's parentheses is left as it was typed, and so is
     *  one whose host is still being typed. */
    fun links(text: String): List<Mark> {
        if (!text.contains("://")) return emptyList()
        val out = ArrayList<Mark>()
        for (m in WebLinks.matches(text)) {
            val st = m.range.first
            if (fences(text, st) % 2 == 1) continue
            if (st > 0) {
                val prev = text[st - 1]
                if (prev.code < 128 && !prev.isWhitespace() && (prev != '(' || text.startsWith("](", st - 2))) continue
            }
            if (!wholeHost(m.host)) continue
            out.add(Mark(st, st + m.url.indexOf("://") + 3, m.range.last + 1))
            if (out.size == MAX) break
        }
        return out
    }

    private fun fences(text: String, before: Int): Int {
        var n = 0
        var i = text.indexOf("```")
        while (i in 0 until before) {
            n += 1
            i = text.indexOf("```", i + 3)
        }
        return n
    }

    private fun wholeHost(host: String): Boolean {
        val name = host.substringBefore(':')
        if (name == "localhost") return true
        val last = name.substringAfterLast('.', "")
        return last.length >= 2 || (last.isNotEmpty() && last.all { it.isDigit() })
    }

    /** The command an agent's message starts with and the names of its mention
     *  list: only ones the agent has, so a path or a price stays text. */
    fun agentPieces(text: String, commands: List<AgentCommand>, sigil: Char?, mentions: List<AgentCommand>): List<Mark> {
        val out = ArrayList<Mark>()
        if (text.startsWith("/")) {
            val end = text.indexOfFirst { it.isWhitespace() }.let { if (it < 0) text.length else it }
            val name = text.substring(1, end)
            if (name.isNotEmpty() && commands.any { it.name == name }) out.add(Mark(0, 0, end))
        }
        if (sigil == null || mentions.isEmpty()) return out
        var i = text.indexOf(sigil)
        while (i >= 0) {
            var end = i + 1
            while (end < text.length && nameChar(text[end])) end += 1
            if (i == 0 || text[i - 1].isWhitespace()) {
                // A sentence's own full stop or colon is none of the name's.
                var last = end
                while (last > i + 1 && text[last - 1] in ".:") last -= 1
                val shown = text.substring(i, last)
                if (mentions.any { AgentCommand.mentionText(it.name, sigil) == shown }) out.add(Mark(i, i, last))
            }
            i = text.indexOf(sigil, end)
        }
        return out
    }

    private fun nameChar(c: Char) = c.code < 128 && (c.isLetterOrDigit() || c in "_:.-")

    /** Alma's own composer: the picked `@label` references and `<skill>` tokens. */
    fun chatPieces(text: String, tokens: List<ComposerReferenceToken>, skills: Set<String>): List<Mark> {
        val out = ArrayList<Mark>()
        if (tokens.isNotEmpty() && text.contains('@')) {
            val labels = tokens.map { it.label }.sortedByDescending { it.length }
            var i = text.indexOf('@')
            while (i >= 0) {
                val label = labels.firstOrNull { ComposerReferences.labelAt(text, i, it) }
                if (label != null) out.add(Mark(i, i, i + 1 + label.length))
                i = text.indexOf('@', i + 1 + (label?.length ?: 0))
            }
        }
        if (skills.isNotEmpty() && text.contains('<')) {
            var at = 0
            for (seg in MessageText.segments(text, skills)) {
                val n = when (seg) {
                    is MessageText.Segment.Text -> seg.text.length
                    is MessageText.Segment.Skill -> seg.name.length + 2
                    // Written out only in a sent message; a draft has none.
                    is MessageText.Segment.Ref -> return out
                }
                if (seg is MessageText.Segment.Skill) out.add(Mark(at, at, at + n))
                at += n
            }
        }
        return out
    }

    /** The text to show for `text`, with the links in it and `pieces`. */
    fun shown(text: String, pieces: List<Mark>): Shown {
        val marks = (links(text).filter { l -> pieces.none { it.start < l.end && l.start < it.end } } + pieces).sortedBy { it.start }
        if (marks.isEmpty()) return Shown(text, emptyList(), emptyList())
        val out = StringBuilder(text.length)
        val edits = ArrayList<Edit>()
        val at = ArrayList<Mark>()
        var done = 0
        fun put(start: Int, end: Int, with: String) {
            edits.add(Edit(start, end, with))
            out.append(with)
            done = end
        }
        for (m in marks) {
            out.append(text, done, m.start)
            done = m.start
            val st = out.length
            var host = st
            if (m.isLink) {
                put(m.start, m.host, ICON_ROOM)
                host = out.length
                out.append(text, done, m.end)
            } else if (text[m.start] == '<') {
                // A skill's own token, "<pdf>", reads "/pdf", as it was picked.
                put(m.start, m.start + 1, "/")
                out.append(text, done, m.end - 1)
                put(m.end - 1, m.end, "")
            } else {
                out.append(text, done, m.end)
            }
            done = m.end
            at.add(Mark(st, host, out.length))
        }
        out.append(text, done, text.length)
        return Shown(out.toString(), edits, at)
    }
}

/** One field's marks: `transformation`, `scroll`, `onLayout` and `decorator`
 *  all go to its BasicTextField. */
@Stable
class ComposerMarksField internal constructor(
    private val state: TextFieldState,
    val scroll: ScrollState,
    private val pieces: () -> (String) -> List<ComposerMarks.Mark>,
) {
    private var result by mutableStateOf<(() -> TextLayoutResult?)?>(null)
    private var lastText: String? = null
    private var lastPieces: List<ComposerMarks.Mark> = emptyList()
    private var last = ComposerMarks.Shown("", emptyList(), emptyList())

    // The same draft is asked for by the text and by the drawing behind it.
    private fun shown(text: String): ComposerMarks.Shown {
        val p = pieces()(text)
        if (text != lastText || p != lastPieces) {
            last = ComposerMarks.shown(text, p)
            lastText = text
            lastPieces = p
        }
        return last
    }

    val transformation = OutputTransformation {
        val edits = shown(asCharSequence().toString()).edits
        for (e in edits.asReversed()) replace(e.start, e.end, e.with)
    }

    val onLayout: Density.(() -> TextLayoutResult?) -> Unit = { result = it }

    /** The lines the words take that the text starts with (after nothing but
     *  blanks), top and bottom, scrolled as the field is; null while it isn't
     *  laid out with them. */
    internal fun lines(words: String): Pair<Float, Float>? {
        val text = state.text.toString()
        val at = text.indexOf(words)
        if (words.isEmpty() || at < 0 || text.substring(0, at).isNotBlank()) return null
        val edits = shown(text).edits
        // As the badges have it.
        fun drawn(offset: Int) = offset + edits.sumOf { if (it.end <= offset) it.with.length - (it.end - it.start) else 0 }
        val layout = result?.invoke() ?: return null
        val end = drawn(at + words.length)
        if (end > layout.layoutInput.text.length) return null
        return layout.getLineTop(layout.getLineForOffset(drawn(at))) - scroll.value to
            layout.getLineBottom(layout.getLineForOffset(end - 1)) - scroll.value
    }

    internal fun DrawScope.draw(fill: Color, line: Color, icon: VectorPainter, tint: Color) {
        val s = shown(state.text.toString())
        if (s.marks.isEmpty()) return
        val layout = result?.invoke() ?: return
        val length = layout.layoutInput.text.length
        val out = 3.dp.toPx()
        clipRect(left = -out, right = size.width + out) {
            translate(top = -scroll.value.toFloat()) {
                for (m in s.marks) {
                    if (m.end > length || m.start >= m.end) continue
                    if (m.isLink) {
                        val at = layout.getBoundingBox(m.start)
                        val room = layout.getBoundingBox(m.host - 1).right - at.left
                        val side = minOf(at.height * 0.62f, room * 0.9f)
                        translate(at.left + (room - side) / 2, at.top + (at.height - side) / 2) {
                            with(icon) { draw(Size(side, side), colorFilter = ColorFilter.tint(tint)) }
                        }
                    }
                    for (l in layout.getLineForOffset(m.start)..layout.getLineForOffset(m.end - 1)) {
                        val from = maxOf(if (m.isLink) m.host else m.start, layout.getLineStart(l))
                        val to = minOf(m.end, layout.getLineEnd(l, visibleEnd = true))
                        if (from >= to) continue
                        val a = layout.getBoundingBox(from)
                        val b = layout.getBoundingBox(to - 1)
                        if (m.isLink) {
                            val y = layout.getLineBaseline(l) + 3.dp.toPx()
                            drawLine(line, Offset(a.left, y), Offset(b.right, y), 1.dp.toPx())
                        } else {
                            drawRoundRect(
                                fill,
                                Offset(a.left - out, layout.getLineTop(l) + 1.dp.toPx()),
                                Size(b.right - a.left + 2 * out, layout.getLineBottom(l) - layout.getLineTop(l) - 2.dp.toPx()),
                                CornerRadius(5.dp.toPx()),
                            )
                        }
                    }
                }
            }
        }
    }
}

/** The marks of the field over `state`; `pieces` finds the badges of a text. */
@Composable
fun rememberComposerMarks(state: TextFieldState, pieces: (String) -> List<ComposerMarks.Mark>): ComposerMarksField {
    val current = rememberUpdatedState(pieces)
    val scroll = rememberScrollState()
    return remember(state, scroll) { ComposerMarksField(state, scroll) { current.value } }
}

/** The field's words over their marks, `ink` the words' colour. */
@Composable
fun ComposerMarksField.decorator(ink: Color, around: @Composable (inner: @Composable () -> Unit) -> Unit = { it() }): TextFieldDecorator {
    val icon = rememberVectorPainter(SymIcons.Link)
    val currentAround by rememberUpdatedState(around)
    return remember(this, icon, ink) {
        val marks = this
        TextFieldDecorator { inner ->
            currentAround {
                Box(
                    Modifier.drawBehind {
                        with(marks) { draw(fill = ink.copy(alpha = 0.08f), line = ink.copy(alpha = 0.35f), icon = icon, tint = ink.copy(alpha = 0.6f)) }
                    },
                    propagateMinConstraints = true,
                ) { inner() }
            }
        }
    }
}
