// Quoting in an agent's chat. The agent takes only text, so a quote goes
// as a markdown blockquote on top of the message ("> …" lines, a blank
// line, then what was typed), the same as the desktop sends. The chat
// reads it back from that text alone: a quote whose passage is in an
// earlier agent message shows as that message's cite card, and the card
// jumps there; any other shows as a card with no source. A message may
// quote several passages (X: @9Xiaorun80689): consecutive blockquotes, a
// blank line between, in the order they were added, a card each.
// Port of Agents/AgentQuote.swift and the cite parts of Chat/CiteCard.swift.

package me.yetone.alma.agents

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.layout
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import me.yetone.alma.chat.SelectableTextStyle
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.design.dyn
import me.yetone.alma.design.hex
import me.yetone.alma.design.pressable
import me.yetone.alma.markdown.MarkText
import me.yetone.alma.markdown.TextMark
import me.yetone.alma.markdown.TextMarker
import me.yetone.alma.markdown.textMarks
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n

/**
 * A quoted passage, field for field the desktop's `msgCite`: the message
 * it is from ([messageId], empty when no message holds it), the passage,
 * and the text before and after it in its paragraph, whitespace collapsed,
 * with "…" where it was cut.
 */
data class Cite(
    val messageId: String,
    val threadId: String,
    val text: String,
    val prefix: String = "",
    val suffix: String = "",
) {
    /** The passage on one line, as the card shows it. */
    val shownText: String get() = flat(text.trim())

    /** The passage's lines, as the paragraphs it spans read. */
    val markLines: List<String>
        get() = text.split("\n").mapNotNull { l ->
            var f = flat(l).trim(' ', '\t')
            if (f.endsWith("…")) f = f.dropLast(1)
            f = f.trim(' ', '\t')
            f.ifEmpty { null }
        }

    /**
     * Where (UTF-16, start until end) in [paragraph] the passage is: the
     * first of its lines found there, at the place its context says when
     * the line shows more than once (the text before it, else the text
     * after it).
     */
    fun markRange(paragraph: String): IntRange? {
        val flat = ArrayList<Int>()
        val starts = ArrayList<Int>()
        val ends = ArrayList<Int>()
        var u = 0
        var space = false
        var i = 0
        while (i < paragraph.length) {
            val c = paragraph.codePointAt(i)
            val n = Character.charCount(c)
            if (isSpace(c)) {
                if (space) ends[ends.size - 1] = u + n else { flat.add(' '.code); starts.add(u); ends.add(u + n) }
                space = true
            } else {
                space = false
                flat.add(c); starts.add(u); ends.add(u + n)
            }
            u += n
            i += n
        }
        val pre = codes(flat(prefix.removePrefix("…")))
        val suf = codes(flat(suffix.removeSuffix("…")))
        for (line in markLines) {
            val l = codes(line)
            if (l.isEmpty() || l.size > flat.size) continue
            var at: Int? = null
            for (k in 0..(flat.size - l.size)) {
                if (!matches(flat, k, l)) continue
                if (at == null) at = k
                if (pre.isNotEmpty()) {
                    if (k >= pre.size && matches(flat, k - pre.size, pre)) { at = k; break }
                } else if (suf.isNotEmpty()) {
                    val e = k + l.size
                    if (e + suf.size <= flat.size && matches(flat, e, suf)) { at = k; break }
                }
            }
            if (at != null) return starts[at] until ends[at + l.size - 1]
        }
        return null
    }

    /** Whether the passage can be marked in a message whose text reads
     *  [shown] (a paragraph a line); else the jump lights the whole row. */
    fun isMarkable(shown: String): Boolean =
        shown.split(*NEWLINES).any { it.isNotEmpty() && markRange(it) != null }

    companion object {
        /** Characters of context kept either side of the passage. */
        const val CONTEXT_CHARS = 40
        /** Characters of the passage kept. */
        const val TEXT_MAX = 2000

        private val NEWLINES = arrayOf("\r\n", "\n", "\r", "\u000B", "\u000C", "\u0085", " ", " ")
        private fun isNewline(c: Char) = c == '\n' || c == '\r' || c == '\u000B' || c == '\u000C' || c == '\u0085' || c == ' ' || c == ' '
        private fun isSpace(cp: Int) = Character.isWhitespace(cp) || Character.isSpaceChar(cp)
        private fun codes(s: String): IntArray = s.codePoints().toArray()
        private fun matches(hay: List<Int>, at: Int, needle: IntArray): Boolean {
            for (j in needle.indices) if (hay[at + j] != needle[j]) return false
            return true
        }
        private fun str(cps: IntArray, from: Int = 0, to: Int = cps.size): String = String(cps, from, to - from)

        /** [s] cut to [TEXT_MAX] characters, "…" where it was cut. */
        internal fun kept(s: String): String {
            val n = s.codePointCount(0, s.length)
            return if (n > TEXT_MAX) s.substring(0, s.offsetByCodePoints(0, TEXT_MAX - 1)) + "…" else s
        }

        /**
         * The cite a Quote of [passage], selected in [shown] (the message's
         * text as the reader saw it), makes: its context is the text before
         * it in its first paragraph and after it in its last. [selStart]
         * until [selEnd] is where in [shown] (UTF-16) the selection was, so
         * a passage that shows more than once takes the context of the one
         * the reader picked; without it (-1), the first. A passage that
         * can't be found again keeps no context.
         */
        fun quoting(passage: String, shown: String, selStart: Int = -1, selEnd: Int = -1, messageId: String, threadId: String): Cite? {
            val text = passage.trim()
            if (text.isEmpty()) return null
            var pre = ""
            var suf = ""
            locate(text, shown, selStart, selEnd)?.let { at ->
                val before = shown.substring(0, at)
                val after = shown.substring(at + text.length)
                val paraStart = before.indexOfLast { isNewline(it) } + 1
                val paraEnd = after.indexOfFirst { isNewline(it) }.let { if (it < 0) after.length else it }
                pre = prefix(before.substring(paraStart))
                suf = suffix(after.substring(0, paraEnd))
            }
            return Cite(messageId, threadId, kept(text), pre, suf)
        }

        /** Where [text] is in [shown]: inside the selection when one is
         *  given (the selection may carry the whitespace [text] was trimmed
         *  of), else its first occurrence. */
        fun locate(text: String, shown: String, selStart: Int, selEnd: Int): Int? {
            if (selStart in 0..selEnd && selEnd <= shown.length) {
                val inside = shown.indexOf(text, selStart)
                if (inside >= 0 && inside + text.length <= selEnd) return inside
                // A selection a little off what was trimmed: the occurrence
                // nearest to it.
                var best = -1
                var from = 0
                while (true) {
                    val r = shown.indexOf(text, from)
                    if (r < 0) break
                    if (best < 0 || Math.abs(best - selStart) > Math.abs(r - selStart)) best = r
                    from = r + 1
                }
                if (best >= 0) return best
            }
            return shown.indexOf(text).takeIf { it >= 0 }
        }

        /** [s] on one line, runs of whitespace as one space. */
        fun flat(s: String): String {
            val out = StringBuilder(s.length)
            var space = false
            var i = 0
            while (i < s.length) {
                val c = s.codePointAt(i)
                if (isSpace(c)) {
                    if (!space) out.append(' ')
                    space = true
                } else {
                    space = false
                    out.appendCodePoint(c)
                }
                i += Character.charCount(c)
            }
            return out.toString()
        }

        /** A character a cut must not split: letters and digits of the
         *  scripts that space their words (CJK text breaks anywhere). */
        fun isWordChar(c: Int): Boolean = when (c) {
            in 0x1100..0x11FF, in 0x2E80..0x2FFF, in 0x3040..0x30FF, in 0x3130..0x318F, in 0x31F0..0x31FF,
            in 0x3400..0x4DBF, in 0x4E00..0x9FFF, in 0xAC00..0xD7AF, in 0xF900..0xFAFF, in 0xFF66..0xFF9F,
            in 0x20000..0x3FFFF -> false
            else -> Character.isLetter(c) || Character.isDigit(c) ||
                Character.getType(c).let { it == Character.LETTER_NUMBER.toInt() || it == Character.OTHER_NUMBER.toInt() } ||
                c == '_'.code
        }

        /** The last [n] characters or so of [before], from a word's start,
         *  led by "…" when cut. */
        fun prefix(before: String, n: Int = CONTEXT_CHARS): String {
            val r = codes(flat(before))
            if (r.size <= n) return str(r).trimStart(' ')
            var cut = r.size - n
            if (isWordChar(r[cut - 1]) && isWordChar(r[cut])) {
                val space = (cut until r.size).firstOrNull { r[it] == ' '.code }
                if (space != null) cut = space + 1
            }
            var s = str(r, cut).trimStart(' ')
            if (s.isEmpty()) s = str(r, r.size - n).trimStart(' ') // one long word
            return if (s.isEmpty()) "" else "…$s"
        }

        /** The first [n] characters or so of [after], to a word's end, ended
         *  by "…" when cut. */
        fun suffix(after: String, n: Int = CONTEXT_CHARS): String {
            val r = codes(flat(after))
            if (r.size <= n) return str(r).trimEnd(' ')
            var cut = n
            if (isWordChar(r[cut - 1]) && isWordChar(r[cut])) {
                val space = (cut - 1 downTo 1).firstOrNull { r[it] == ' '.code }
                if (space != null) cut = space
            }
            var s = str(r, 0, cut).trimEnd(' ')
            if (s.isEmpty()) s = str(r, 0, n).trimEnd(' ') // one long word
            return if (s.isEmpty()) "" else "$s…"
        }
    }
}

/** The passage a message being written quotes, over the composer: the
 *  cite, and the whole passage as it goes in the blockquote (the cite
 *  keeps at most [Cite.TEXT_MAX]). */
data class AgentQuote(val cite: Cite, val text: String) {
    /** The same passage of the same message is one card. */
    val id: String get() = cite.messageId + "\u0000" + text
}

object HerdrQuote {
    private fun isNewline(c: Char) = c == '\n' || c == '\r' || c == '\u000B' || c == '\u000C' || c == '\u0085' || c == ' ' || c == ' '

    private val quoteLineSplit = Regex("[\n\r\u000B\u000C\u0085\u2028\u2029]")

    /** The message sent: the passage as a blockquote, a blank line, then
     *  what was typed. */
    fun compose(quote: String, message: String): String = compose(listOf(quote), message)

    /** The message sent with several quotes: each passage as a blockquote,
     *  in order, a blank line between, then what was typed. */
    fun compose(quotes: List<String>, message: String): String {
        val parts = quotes.map(::block).filter { it.isNotEmpty() }.toMutableList()
        val m = message.trim()
        if (m.isNotEmpty()) parts.add(m)
        return parts.joinToString("\n\n")
    }

    private fun block(quote: String): String {
        val q = quote.trim()
        if (q.isEmpty()) return ""
        return q.split(quoteLineSplit).joinToString("\n") { l ->
            val t = l.trim(' ', '\t')
            if (t.isEmpty()) ">" else "> $t"
        }
    }

    /** [q] under the composer's other quotes, unless the same passage of
     *  the same message is there already. */
    fun add(q: AgentQuote, to: List<AgentQuote>): List<AgentQuote> =
        if (to.any { it.id == q.id }) to else to + q

    /** A message that opens with blockquotes: each passage, and the rest. */
    fun splitAll(text: String): Pair<List<String>, String>? {
        val quotes = ArrayList<String>()
        var rest = text
        while (true) {
            val s = split(rest) ?: break
            quotes.add(s.first)
            rest = s.second
        }
        return if (quotes.isEmpty()) null else quotes to rest
    }

    /** The composer's quotes for a message being edited or taken back. */
    fun agentQuotes(quotes: List<String>, earlier: List<HerdrChatItem>, paneID: String): List<AgentQuote> =
        quotes.map { AgentQuote(cite(it, earlier, paneID), it) }

    /** A message that opens with a blockquote: its passage, and the rest. */
    fun split(text: String): Pair<String, String>? {
        val lines = text.trim { isNewline(it) }.replace("\r\n", "\n").split("\n")
        var i = 0
        val quoted = ArrayList<String>()
        while (i < lines.size && lines[i].startsWith(">")) {
            var s = lines[i].substring(1)
            if (s.startsWith(" ")) s = s.substring(1)
            quoted.add(s)
            i++
        }
        val quote = quoted.joinToString("\n").trim()
        if (quote.isEmpty()) return null
        return quote to lines.drop(i).joinToString("\n").trim()
    }

    private val fenceOpenRe = Regex("```[A-Za-z0-9_+.-]*\\n?")
    private val inlineCodeRe = Regex("`([^`]+)`")
    private val imgRe = Regex("!\\[[^\\]]*\\]\\([^)]*\\)")
    private val linkRe = Regex("\\[([^\\]]+)\\]\\(([^)]+)\\)")
    private val blockquoteRe = Regex("(?m)^>\\s?")
    private val headingRe = Regex("(?m)^#{1,6}\\s*")
    private val emphasisRe = Regex("[*_]{1,3}([^*_]+)[*_]{1,3}")
    private val bulletRe = Regex("(?m)^-\\s+")
    private val orderedRe = Regex("(?m)^(\\d+)\\.\\s+")

    /** Strips common Markdown syntax for "Copy as Plain Text" (mirrors desktop markdownToPlain). */
    fun plainText(markdown: String): String {
        var s = markdown.replace("\r\n", "\n").replace("\r", "")
        s = fenceOpenRe.replace(s, "").replace("```", "")
        s = inlineCodeRe.replace(s, "$1")
        s = imgRe.replace(s, "")
        s = linkRe.replace(s, "$1")
        s = blockquoteRe.replace(s, "")
        s = headingRe.replace(s, "")
        s = emphasisRe.replace(s, "$1")
        s = bulletRe.replace(s, "• ")
        s = orderedRe.replace(s, "$1) ")
        return s.trim()
    }

    /** Whole-message Reply excerpt for the composer's cite card (as Alma's Reply does). */
    fun replyQuote(id: String, text: String, paneID: String): AgentQuote? {
        val compact = Cite.flat(plainText(text)).trim()
        if (compact.isEmpty()) return null
        val excerpt = Cite.kept(compact)
        return AgentQuote(Cite(id, paneID, excerpt), excerpt)
    }

    /** The citable body of an assistant reply or sent user message (stripping board context and leading cites). */
    fun citableText(item: HerdrChatItem): String? {
        val raw = item.text?.takeIf { it.isNotEmpty() } ?: return null
        return when (item.kind) {
            HerdrChatItem.Kind.Assistant -> raw
            HerdrChatItem.Kind.User -> {
                if (item.queued) return null
                val said = BoardContext.split(AgentQueued.display(raw)).first
                if (me.yetone.alma.chat.RelayNote.of(said) != null) return null
                val body = splitAll(said)?.second ?: said
                body.ifEmpty { null }
            }
            else -> null
        }
    }

    /** The cites of each message that quotes, by its id, one a quote: from
     *  the latest earlier agent or user message holding the whole passage, with its
     *  context there; with no such message, a cite with no source (no jump). */
    fun cites(items: List<HerdrChatItem>, paneID: String): Map<String, List<Cite>> {
        val out = HashMap<String, List<Cite>>()
        var sourceCount = 0
        var lastSourceId = ""
        var lastSourceHash = 0
        items.forEachIndexed { i, item ->
            if (item.kind == HerdrChatItem.Kind.User) {
                val text = item.text
                if (text != null && mayStartWithQuote(text)) {
                    splitAll(text)?.first?.let { qs ->
                        out[item.id] = qs.map { q ->
                            val cacheKey = CiteCacheKey(paneID, item.id, q, sourceCount, lastSourceId, lastSourceHash)
                            synchronized(citeCache) { citeCache[cacheKey] } ?: run {
                                val c = cite(q, items.subList(0, i), paneID)
                                synchronized(citeCache) { citeCache[cacheKey] = c }
                                c
                            }
                        }
                    }
                }
            }
            citableText(item)?.let { body ->
                sourceCount++
                lastSourceId = item.id
                lastSourceHash = body.hashCode()
            }
        }
        return out
    }

    private fun mayStartWithQuote(text: String): Boolean {
        var i = 0
        val n = text.length
        while (i < n && isNewline(text[i])) i++
        return i < n && text[i] == '>'
    }

    private data class CiteCacheKey(
        val paneID: String,
        val itemId: String,
        val quote: String,
        val assistantCount: Int,
        val lastAssistantId: String,
        val lastAssistantHash: Int,
    )

    private val citeCache = object : LinkedHashMap<CiteCacheKey, Cite>(128, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<CiteCacheKey, Cite>?) = size > 512
    }

    fun cite(quote: String, earlier: List<HerdrChatItem>, paneID: String): Cite {
        val want = Cite.flat(quote)
        for (item in earlier.asReversed()) {
            val text = citableText(item) ?: continue
            val (shown, flat) = shownAndFlat(text)
            if (!flat.contains(want)) continue
            Cite.quoting(quote, shown, messageId = item.id, threadId = paneID)?.let { return it }
        }
        return Cite("", paneID, Cite.kept(quote))
    }

    private val shownCache = object : LinkedHashMap<String, Pair<String, String>>(128, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, Pair<String, String>>?) = size > 512
    }

    private fun shownAndFlat(markdown: String): Pair<String, String> = synchronized(shownCache) {
        shownCache.getOrPut(markdown) {
            val s = SelectableTextStyle.plain(markdown)
            s to Cite.flat(s)
        }
    }

    /** An agent message as the reader saw it (and selected from it). */
    fun shown(markdown: String): String = shownAndFlat(markdown).first
}

/** A cite's jump in an agent's chat: the cite, and a token so the same
 *  card tapped twice jumps again. */
class AgentCiteJump(val cite: Cite)

/** Whether a cite's source is in the list, and the jump to it. */
class CiteJumper(val isListed: (String) -> Boolean, val jump: (Cite) -> Unit)

/** Quote a passage of an agent message (from Select Text). */
val LocalHerdrQuote = compositionLocalOf<((AgentQuote) -> Unit)?> { null }
/** The cites of each message in the chat that quotes, by its id. */
val LocalHerdrCites = compositionLocalOf<Map<String, List<Cite>>> { emptyMap() }
/** Where a cite card in an agent's chat jumps. */
val LocalCiteJumper = compositionLocalOf<CiteJumper?> { null }

/** The cite's words: context muted, the passage at full contrast on a
 *  soft highlight. */
@Composable
fun CiteText(cite: Cite, maxLines: Int = 2, modifier: Modifier = Modifier) {
    val dark = LocalDark.current
    val ink = Theme.Personal.ink
    val muted = Theme.Personal.muted
    val chip = ink.copy(alpha = if (dark) 0.13f else 0.09f)
    val shown = cite.shownText
    val s: AnnotatedString = remember(cite, ink, muted) {
        buildAnnotatedString {
            withStyle(SpanStyle(color = muted)) { append(cite.prefix) }
            withStyle(SpanStyle(color = ink)) { append(shown) }
            withStyle(SpanStyle(color = muted)) { append(cite.suffix) }
        }
    }
    val start = cite.prefix.length
    val marks = remember(start, shown, chip) {
        if (shown.isEmpty()) emptyList() else listOf(TextMark(start, start + shown.length, chip, 4.dp, 2.dp, 1.dp))
    }
    val layout = remember { mutableStateOf<TextLayoutResult?>(null) }
    Text(
        s,
        modifier.textMarks(marks, IosFont.footnote.fontSize) { layout.value },
        style = IosFont.footnote,
        maxLines = maxLines,
        overflow = TextOverflow.Ellipsis,
        onTextLayout = { layout.value = it },
    )
}

/** A shade darker than the bubble it sits in: a plain fill, not glass. */
private val citeCardFill = dyn(hex(0x000000, 0.055f), hex(0x000000, 0.22f))

/** The inset card a cite makes in the bubble. Tapping it goes to the
 *  source while it is in the list; otherwise it is just the quote. */
@Composable
fun CiteCard(cite: Cite, modifier: Modifier = Modifier) {
    val jumper = LocalCiteJumper.current
    val listed = cite.messageId.isNotEmpty() && jumper?.isListed?.invoke(cite.messageId) == true
    val label = L10n.tr("Quote: ${cite.shownText}")
    val hint = L10n.tr("Shows the original message")
    Box(
        modifier
            .pressable(enabled = listed, scale = 0.97f, dim = 0.8f) {
                Haptics.selection()
                jumper?.jump?.invoke(cite)
            }
            .clip(RoundedCornerShape(10.dp))
            .background(citeCardFill.value)
            .padding(horizontal = 10.dp, vertical = 6.dp)
            .semantics(mergeDescendants = true) {
                contentDescription = label
                if (listed) onClick(label = hint) { jumper?.jump?.invoke(cite); true }
            },
    ) {
        CiteText(cite, modifier = Modifier.fillMaxWidth())
    }
}

/** Grows past the padding it sits in: [horizontal] either side, [top]
 *  above (SwiftUI's negative padding), taking no more room than before. */
fun Modifier.outset(horizontal: Dp, top: Dp): Modifier = layout { m, c ->
    val dx = horizontal.roundToPx()
    val dy = top.roundToPx()
    val inner = if (c.hasBoundedWidth) {
        c.copy(minWidth = c.minWidth + 2 * dx, maxWidth = c.maxWidth + 2 * dx)
    } else c.copy(minWidth = c.minWidth + 2 * dx, maxWidth = Constraints.Infinity)
    val p = m.measure(inner)
    layout((p.width - 2 * dx).coerceAtLeast(0), (p.height - dy).coerceAtLeast(0)) { p.place(-dx, -dy) }
}

/** The marks of a cite's passage in its source message, for a row the
 *  jump went to: [level] fades it (read while drawing). */
fun citeMarker(cite: Cite, color: Color, level: () -> Float): TextMarker = TextMarker { t ->
    val r = cite.markRange(t.plain) ?: return@TextMarker emptyList()
    listOfNotNull(t.mark(r.first, r.last + 1, color, 4.dp, 2.dp, 1.dp, level))
}

/**
 * A passage picked in the pane's Files preview ([AgentFileQuoteSheet]), on
 * its way to the pane's composer, as the desktop's dock sends it: Quote
 * goes over the composer and on top of the message as a blockquote ending
 * with where it is from; Add as Reference is a `path:line` file tile, sent
 * in front of the message like the composer's other files (the agent
 * works in that folder and reads the lines itself).
 * Port of AgentFileQuote in Agents/AgentQuote.swift.
 */
data class AgentFileQuote(
    val kind: Kind,
    /** The file, relative to the pane's folder. */
    val path: String,
    /** 1-based, inclusive. */
    val start: Int,
    val end: Int,
    val text: String,
    val token: String = java.util.UUID.randomUUID().toString(),
) {
    /** Mention: the Files list's Add to Chat, "@path " at the end of
     *  the draft, as the desktop dock's Mention in chat. */
    enum class Kind { Quote, Reference, Mention }

    private fun lines() = if (end > start) "$start-$end" else "$start"

    /** "NOTES.md:3", "NOTES.md:3-5". */
    val place: String get() = if (start > 0) "$path:${lines()}" else path

    /** A reference tile's name: "NOTES.md L5", "SKILL.md L158-160". */
    val tileName: String
        get() {
            val n = path.substringAfterLast('/')
            return if (start > 0) "$n L${lines()}" else n
        }

    /** The quote over the composer. Its text ends with where it is from,
     *  so the message reads "> passage", ">", "> — NOTES.md:3", then what
     *  was typed: the desktop's hdQuoteSend. */
    fun agentQuote(paneID: String): AgentQuote {
        val passage = text.trim()
        return AgentQuote(Cite("", paneID, Cite.kept(passage)), "$passage\n\n— $place")
    }

    companion object {
        /** Add to Chat from the Files list: a file, or a folder ("src/"). */
        fun mention(path: String, isDirectory: Boolean): AgentFileQuote =
            AgentFileQuote(Kind.Mention, if (isDirectory && !path.endsWith("/")) "$path/" else path, 0, 0, "")

        /** The desktop's outMention: "@path " after what is typed, quoted
         *  when the path has a space, so it stays one path. */
        fun mentioning(path: String, after: String): String {
            val p = if (path.contains(' ') || path.contains('\t')) "\"$path\"" else path
            var m = "@$p "
            if (after.isNotEmpty() && !after.endsWith(" ") && !after.endsWith("\n")) m = " $m"
            return after + m
        }

        /** The lines a selection [from] until [to] (UTF-16, in [text])
         *  covers: 1-based, a trailing line break not counted as the next
         *  line. */
        fun lines(text: String, from: Int, to: Int): Pair<Int, Int> {
            val a = from.coerceIn(0, text.length)
            var b = to.coerceIn(a, text.length)
            while (b > a && text[b - 1] == '\n') b--
            fun line(at: Int): Int {
                var n = 1
                for (i in 0 until at) if (text[i] == '\n') n++
                return n
            }
            val start = line(a)
            return start to (if (b > a) line(b - 1) else start)
        }
    }
}

/** Quote a passage of a file in the pane's folder, or add it as a
 *  reference (the Files sheet's preview); null where there is no pane
 *  composer, and the preview offers neither. */
val LocalHerdrFileQuote = compositionLocalOf<((AgentFileQuote) -> Unit)?> { null }

/** Only plain words fly: a card's board context, an image path or a quote
 *  draws the bubble as more than its text. */
internal fun herdrSendFlies(message: String): Boolean {
    if (!me.yetone.alma.design.SendFlight.flies(message)) return false
    val (said, context) = BoardContext.split(message)
    return context == null && said == message && HerdrMedia.imagePaths(message).isEmpty() && HerdrQuote.split(message) == null
}
