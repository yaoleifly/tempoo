// Find in an agent's chat, after iOS's AgentFind.swift (and the desktop's
// hdc_find.go): the bar takes the composer's place at the foot of the
// chat, counts the matches in what was said and what the agent answered,
// marks every one in the text and the current one stronger, and the
// chevrons step through them, scrolling each into view. Past the first
// loaded match it reads further back, a page at a time.

package me.yetone.alma.agents

import androidx.compose.animation.core.Animatable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.unit.dp
import me.yetone.alma.support.Haptics
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.medium
import me.yetone.alma.design.semibold
import me.yetone.alma.design.Theme
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.pressable
import me.yetone.alma.markdown.TextMarker
import me.yetone.alma.support.L10n
import java.text.Normalizer
import java.util.Locale

/** A match: the item (and so its row), the paragraph it is in as the row
 *  shows it, and which of that paragraph's matches it is. [depth]: how far
 *  down the item's text the match is (0..1), so a reply taller than the
 *  screen scrolls the match, not its middle, into view. */
data class AgentFindHit(val item: String, val line: String, val occ: Int, val depth: Double)

/** Set on a row while the bar is open; on the current match's row it
 *  carries that match. */
data class AgentFindMark(val query: String, val current: AgentFindHit?)

object AgentFind {
    private val quotes = mapOf(
        '‘' to '\'', '’' to '\'', '‚' to '\'', '‛' to '\'', '′' to '\'',
        '“' to '"', '”' to '"', '„' to '"', '‟' to '"', '″' to '"',
    )

    /** The text as find compares it: a curly quote as the straight one
     *  typed for it, so "don't" finds a reply's "don’t". One UTF-16 unit
     *  for one, so ranges stay put. */
    fun fold(s: String): String {
        if (s.none { it in quotes }) return s
        val out = CharArray(s.length) { quotes[s[it]] ?: s[it] }
        return String(out)
    }

    private fun isMark(cp: Int): Boolean = when (Character.getType(cp).toByte()) {
        Character.NON_SPACING_MARK, Character.ENCLOSING_MARK, Character.COMBINING_SPACING_MARK -> true
        else -> false
    }

    /** A text as compared: each character with its accents dropped and
     *  lowercased, and for each compared unit where it came from. */
    private class Keyed(val key: String, val start: IntArray, val end: IntArray)

    private fun keyed(s: String): Keyed {
        val key = StringBuilder(s.length)
        var start = IntArray(s.length + 4)
        var end = IntArray(s.length + 4)
        var n = 0
        var i = 0
        while (i < s.length) {
            var j = i + Character.charCount(s.codePointAt(i))
            // The accents on a character go with it, so a match ends past them.
            while (j < s.length && isMark(s.codePointAt(j))) j += Character.charCount(s.codePointAt(j))
            val nfd = Normalizer.normalize(s.substring(i, j), Normalizer.Form.NFD)
            val bare = StringBuilder()
            var k = 0
            while (k < nfd.length) {
                val cp = nfd.codePointAt(k)
                if (!isMark(cp)) bare.appendCodePoint(cp)
                k += Character.charCount(cp)
            }
            for (c in bare.toString().lowercase(Locale.ROOT)) {
                if (n == start.size) {
                    start = start.copyOf(n * 2)
                    end = end.copyOf(n * 2)
                }
                key.append(c)
                start[n] = i
                end[n] = j
                n++
            }
            i = j
        }
        return Keyed(key.toString(), start, end)
    }

    /** Where [query] is in [text] (UTF-16, `start until end`), ignoring
     *  case, accents and quote style. Matches don't overlap. */
    fun ranges(query: String, text: String): List<IntRange> {
        val q = fold(query)
        if (q.isEmpty() || text.isEmpty()) return emptyList()
        val needle = keyed(q).key
        if (needle.isEmpty()) return emptyList()
        val t = keyed(fold(text))
        val out = ArrayList<IntRange>()
        var from = 0
        while (from < t.key.length) {
            val at = t.key.indexOf(needle, from)
            if (at < 0) break
            val last = at + needle.length - 1
            out.add(t.start[at] until t.end[last])
            from = last + 1
        }
        return out
    }

    private fun trimSpaces(s: String) = s.trim { it == ' ' || it == '\t' || Character.isSpaceChar(it) && it != '\n' }

    /** Whether a paragraph as drawn is the line a match was counted in: the
     *  same words, give or take a list marker or the spaces around. */
    fun isLine(line: String, paragraph: String): Boolean {
        val a = trimSpaces(line)
        val b = paragraph.trim()
        if (a.isEmpty() || b.isEmpty()) return false
        return a == b || a.endsWith(b) || b.endsWith(a)
    }

    /** The text of an item the bar searches: what its bubble or reply
     *  shows, a paragraph a line; nothing for steps, notices and the like. */
    fun shown(item: HerdrChatItem, cites: Map<String, List<Cite>>): String? {
        val text = item.text?.takeIf { it.isNotEmpty() } ?: return null
        return when (item.kind) {
            // A quote on top shows as its card; the bubble is the rest.
            // Board context folds away under the bubble: not searched.
            // A note shows its chip alone until it is opened.
            HerdrChatItem.Kind.User -> BoardContext.split(AgentQueued.display(text)).first.let { said ->
                me.yetone.alma.chat.RelayNote.of(said)?.title ?: if (cites[item.id] == null) said else HerdrQuote.splitAll(said)?.second ?: said
            }
            HerdrChatItem.Kind.Assistant -> HerdrQuote.shown(text)
            else -> null
        }
    }

    /** Every match in the items, oldest first. [cache] keeps each item's
     *  text as shown. */
    fun hits(query: String, items: Iterable<HerdrChatItem>, cites: Map<String, List<Cite>>, cache: ShownCache): List<AgentFindHit> {
        val q = query.trim()
        if (q.isEmpty()) return emptyList()
        val out = ArrayList<AgentFindHit>()
        for (item in items) {
            val shown = cache.shown(item, cites) ?: continue
            val total = maxOf(1, shown.length).toDouble()
            var at = 0
            for (line in shown.split("\n")) {
                ranges(q, line).forEachIndexed { k, r ->
                    out += AgentFindHit(item.id, line, k, (at + r.first) / total)
                }
                at += line.length + 1
            }
        }
        return out
    }

    /** Each item's text as shown, read once per text: parsing every reply's
     *  markdown again on each letter typed would be most of the work. */
    class ShownCache {
        private class Entry(val text: String, val cited: Boolean, val shown: String?)
        private val map = HashMap<String, Entry>()

        fun shown(item: HerdrChatItem, cites: Map<String, List<Cite>>): String? {
            val text = item.text ?: ""
            val cited = cites[item.id] != null
            map[item.id]?.let { if (it.text == text && it.cited == cited) return it.shown }
            val s = AgentFind.shown(item, cites)
            map[item.id] = Entry(text, cited, s)
            return s
        }
    }

    /** The marks, as iOS's and the desktop's: every match a clear yellow,
     *  the current one orange, bright in a dark theme so each shows at a
     *  glance (X: @JonahFu) and softer in a light one; the words on them
     *  are dark in both. */
    fun allColor(dark: Boolean) = if (dark) Color(0xFFFACC15) else Color(0xFFFEF08A)
    fun currentColor(dark: Boolean) = if (dark) Color(0xFFFB923C) else Color(0xFFFDBA74)
    val ink = Color(0xFF1C1917)

    /** The current match's pop, 230ms: up 8% in the first 80ms, back over
     *  the rest, both on a strong ease-out (quint, near cubic-bezier(.23,
     *  1, .32, 1)). [t] is its progress, 0..1; at either end it is at rest. */
    const val POP_MILLIS = 230

    fun popScale(t: Float): Float {
        if (t <= 0f || t >= 1f) return 1f
        val up = 80f / 230f
        fun out(x: Float): Float {
            val y = 1f - x.coerceIn(0f, 1f)
            return 1f - y * y * y * y * y
        }
        val k = if (t < up) out(t / up) else 1f - out((t - up) / (1f - up))
        return 1f + 0.08f * k
    }

    /** Which match is current: its item, paragraph and place there, which
     *  more letters typed on it keep. */
    fun popKey(hit: AgentFindHit?): String? = hit?.let { "${it.item}\u0000${it.line}\u0000${it.occ}" }

    /** Marks every match of a row's texts, the current one stronger and
     *  growing by its pop ([pop], its progress, read while drawing). */
    fun marker(mark: AgentFindMark, dark: Boolean, pop: () -> Float = { 0f }): TextMarker {
        val all = allColor(dark)
        val strong = currentColor(dark)
        val grow = { popScale(pop()) }
        return TextMarker { t ->
            val ranges = ranges(mark.query, t.plain)
            if (ranges.isEmpty()) return@TextMarker emptyList()
            val current = mark.current?.let { if (isLine(it.line, t.plain)) minOf(it.occ, ranges.size - 1) else null }
            ranges.mapIndexedNotNull { i, r ->
                if (i == current) t.mark(r.first, r.last + 1, strong, ink = ink, scale = grow)
                else t.mark(r.first, r.last + 1, all, ink = ink)
            }
        }
    }
}

/** The bar's state, shared by the chat (the bar, the keys) and its
 *  transcript (the matches, the scrolling). */
@Stable
class AgentFindState {
    var open by mutableStateOf(false)
    var query by mutableStateOf("")
    var hits by mutableStateOf<List<AgentFindHit>>(emptyList())
    var index by mutableIntStateOf(0)
    /** Bumped to put the caret back in the field. */
    var focus by mutableIntStateOf(0)
    /** Bumped to scroll the current match into view. */
    var reveal by mutableIntStateOf(0)
    var loading by mutableStateOf(false)
    /** The query was started with the chat read at its end. Its first
     *  letters scroll to a match further up; the reader didn't, so the next
     *  letter still starts at the latest one. */
    var fromEnd = false
    val cache = AgentFind.ShownCache()
    /** The current match's pop, its progress 0..1 (AgentFind.popScale):
     *  run once each time find moves to another match. */
    val pop = Animatable(0f)
    /** Up (-1) or down (1) a match; the transcript sets it, as going up past
     *  the first match reads earlier messages there. */
    var stepper: ((Int) -> Unit)? = null

    val trimmed: String get() = query.trim()
    val searching: Boolean get() = query.trim { it == ' ' || it == '\t' }.isNotEmpty()
    val current: AgentFindHit? get() = hits.getOrNull(index)

    fun open() {
        // Asked again: back to the field.
        if (open) focus += 1 else open = true
    }

    fun close() {
        open = false
        hits = emptyList()
        loading = false
        fromEnd = false
    }

    fun step(d: Int) = stepper?.invoke(d)

    /** The row's marks: every match while the bar has a query, and the
     *  current match on its row. */
    fun mark(row: String): AgentFindMark? {
        if (!open) return null
        val q = trimmed
        if (q.isEmpty()) return null
        val c = current
        return AgentFindMark(q, if (c?.item == row) c else null)
    }
}

/** The bar at the foot of the chat while finding. [hasOlder]: earlier
 *  messages not loaded yet, which going up reads. */
@Composable
fun AgentFindBar(find: AgentFindState, hasOlder: Boolean) {
    val field = remember { FocusRequester() }
    LaunchedEffect(find.focus) { runCatching { field.requestFocus() } }
    val count = find.hits.size
    val dark = LocalDark.current
    Row(
        Modifier.fillMaxWidth().padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, bottom = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            Modifier.weight(1f).height(44.dp).floatingChrome(CircleShape).padding(horizontal = 14.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Sym("magnifyingglass", IosFont.subheadline.medium, Theme.Text.tertiary)
            Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
                // The glass shifts the placeholder, as in the search field.
                if (find.query.isEmpty()) T("Find in Chat", IosFont.body, if (dark) Color(0xFFAAACB0) else Color(0xFF727272), maxLines = 1)
                BasicTextField(
                    find.query, { find.query = it },
                    Modifier.fillMaxWidth().focusRequester(field).semantics { contentDescription = L10n.tr("Find in Chat") },
                    singleLine = true,
                    textStyle = IosFont.body.copy(color = Theme.Text.primary),
                    cursorBrush = SolidColor(Theme.accent),
                    keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.None, autoCorrectEnabled = false, imeAction = ImeAction.Search),
                    // Return walks back through the chat, the way it is read
                    // from its end; the field keeps the keyboard.
                    keyboardActions = KeyboardActions(onSearch = { find.step(-1) }),
                )
            }
            if (find.searching) {
                val style = IosFont.footnote.copy(fontFeatureSettings = "tnum")
                when {
                    find.loading -> Spinner(12.dp)
                    count > 0 -> T("${find.index + 1}/$count", style, Theme.Text.secondary, maxLines = 1)
                    else -> T("No matches", style, Theme.Text.destructive, maxLines = 1)
                }
            }
        }
        Row(Modifier.height(44.dp).floatingChrome(CircleShape), verticalAlignment = Alignment.CenterVertically) {
            FindStepButton("chevron.up", "Previous Match", find.searching && (count > 0 || hasOlder)) { find.step(-1) }
            FindStepButton("chevron.down", "Next Match", find.searching && count > 0) { find.step(1) }
        }
        Box(
            Modifier.size(44.dp).floatingChrome(CircleShape)
                .pressable {
                    Haptics.selection()
                    find.close()
                }
                .semantics { contentDescription = L10n.tr("Done") },
            contentAlignment = Alignment.Center,
        ) { Sym("xmark", IosFont.body.semibold, Theme.Text.primary) }
    }
}

@Composable
private fun FindStepButton(symbol: String, label: String, enabled: Boolean, step: () -> Unit) {
    Box(
        Modifier.size(width = 40.dp, height = 44.dp)
            .pressable(enabled) {
                Haptics.selection()
                step()
            }
            .semantics { contentDescription = L10n.tr(label) },
        contentAlignment = Alignment.Center,
    ) { Sym(symbol, IosFont.body.semibold, if (enabled) Theme.Text.primary else Theme.Text.tertiary) }
}
