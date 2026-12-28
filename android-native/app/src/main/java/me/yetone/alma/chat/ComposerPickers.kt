// The composer's two triggers. `/` opens skills, saved prompts and
// `/compact`; `@` opens the object search. Mentions stay `@label` in the
// field with a side table, and become `@[label](alma://…)` only when the
// message is sent (the desktop's materializeDraft does the same).
// Port of Chat/ComposerPickers.swift.

package me.yetone.alma.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalWindowInfo
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.SpinnerSize
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.bold
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import me.yetone.alma.design.pressableRow
import me.yetone.alma.design.semibold
import java.text.NumberFormat

// MARK: - Trigger detection

sealed class ComposerTrigger {
    abstract val start: Int

    /** `/query` up to the caret (no whitespace inside). */
    data class Slash(val query: String, override val start: Int) : ComposerTrigger()

    /**
     * `@query` up to the caret; single spaces are allowed so a
     * two-word title can be typed, a double space or a newline ends it.
     */
    data class At(val query: String, override val start: Int) : ComposerTrigger()

    /** [text] without the run: what is before it, and what follows it. A
     *  blank filled in with a mention has the rest of its prompt after it. */
    fun around(text: String): Pair<String, String> {
        val count = when (this) {
            is Slash -> query.length + 1
            is At -> query.length + 1
        }
        val from = minOf(start, text.length)
        return text.substring(0, from) to text.substring(minOf(from + count, text.length))
    }

    companion object {
        /** Puts what followed the run back after a pick, a space between them
         *  unless one is there. The desktop's rule (cmpSlashJoinTail), but the
         *  pick's own space stays at the end of a line: the caret goes after
         *  it, and without it that is the next line. */
        fun join(head: String, tail: String): String = when {
            head.isEmpty() || tail.isEmpty() -> head + tail
            head.last() == ' ' && tail.first().isWhitespace() && !isNewline(tail.first()) -> head.dropLast(1) + tail
            head.last().isWhitespace() || tail.first().isWhitespace() -> head + tail
            else -> "$head $tail"
        }

        private fun isNewline(c: Char) = c == '\n' || c == '\r' || c == ' ' || c == ' ' || c == '\u0085' || c == '\u000B' || c == '\u000C'

        /**
         * The trigger the caret sits in, if any: `text` is what is before it.
         */
        fun detect(text: String): ComposerTrigger? {
            val last = text.lastOrNull() ?: return null
            if (isNewline(last)) return null
            // Slash: the last whitespace-delimited word starts with `/`.
            var i = text.length - 1
            while (i >= 0 && !text[i].isWhitespace()) i -= 1
            val wordStart = i + 1
            if (wordStart < text.length && text[wordStart] == '/') {
                return Slash(text.substring(wordStart + 1), wordStart)
            }
            // At: the last `@` that begins a word; the run must hold no newline,
            // no double space, and be short enough to still be a search.
            val atIndex = text.lastIndexOf('@')
            if (atIndex < 0) return null
            if (!(atIndex == 0 || text[atIndex - 1].isWhitespace())) return null
            val run = text.substring(atIndex + 1)
            if (run.length > 60 || run.any { isNewline(it) }) return null
            if (run.contains("  ")) return null
            return At(run, atIndex)
        }

        /**
         * The trigger to show for `text`, given the `/` the reader closed (Esc,
         * a tap outside, Back), and what to remember as closed from now on. A
         * closed `/` stays closed while it begins the word being typed; it
         * opens again only for a fresh `/` — the old one deleted, or a new
         * word. Read from the text alone, the list came back on the next
         * letter and went away only once the `/` was deleted (Discord:
         * flyingcrp). As on iOS.
         */
        fun open(text: String, closedSlash: Int?): Pair<ComposerTrigger?, Int?> {
            val found = detect(text)
            if (found !is Slash) return found to null
            if (found.start == closedSlash) return null to closedSlash
            return found to null
        }

        /** The same for the `@` that [open] found. A run that begins with a
         *  picked reference's label is that reference (plus whatever follows
         *  it), not a new search, so text restored for editing, or typed after
         *  a pick, opens no list. Nor is it a closed one: with the label cut
         *  short, the list is back. */
        fun openAt(found: ComposerTrigger?, closedAt: Int?, labels: List<String>): Pair<ComposerTrigger?, Int?> {
            if (found !is At) return found to null
            if (labels.any { found.query == it || found.query.startsWith("$it ") }) return null to null
            return if (found.start == closedAt) null to closedAt else found to null
        }
    }
}

// MARK: - Mention tokens

/** A mention living in the draft as `@label`. */
data class ComposerReferenceToken(val label: String, val uri: String, val kind: String)

// MARK: - Skill tokens

object ComposerSkills {
    /** `<name>` as the desktop shows a selected skill in the draft. */
    fun token(skill: SkillInfo): String = "<${skill.name}>"

    fun contains(text: String, skill: SkillInfo): Boolean {
        val tok = token(skill)
        var from = 0
        while (true) {
            val i = text.indexOf(tok, from)
            if (i < 0) return false
            val end = i + tok.length
            val leftOk = i == 0 || text[i - 1].isWhitespace()
            val rightOk = end == text.length || text[end].isWhitespace()
            if (leftOk && rightOk) return true
            from = end
        }
    }

    /** One space goes with the token. Line breaks and indents stay: the
     *  text after the caret can be code. */
    fun remove(text: String, skill: SkillInfo): String {
        val tok = token(skill)
        fun isSpace(i: Int) = text[i] == ' ' || text[i] == '\t'
        val out = StringBuilder(text.length)
        var cursor = 0
        var search = 0
        while (true) {
            var from = text.indexOf(tok, search)
            if (from < 0) break
            search = from + tok.length
            val leftOk = from == 0 || text[from - 1].isWhitespace()
            val rightOk = search == text.length || text[search].isWhitespace()
            if (!leftOk || !rightOk) continue
            if (search < text.length && isSpace(search)) search++ else if (from > cursor && isSpace(from - 1)) from--
            out.append(text, cursor, from)
            cursor = search
        }
        return out.append(text, cursor, text.length).toString()
    }

    /** The draft on both sides of the caret after a skill is picked: its
     *  token goes from wherever it stands, or is added at the caret. */
    fun toggle(skill: SkillInfo, head: String, tail: String): Pair<String, String> {
        val before = contains(head, skill)
        val after = contains(tail, skill)
        if (before || after) {
            // What follows the caret starts mid-line: `join` puts a space there.
            val rest = if (after) remove(tail, skill).trimStart(' ', '\t') else tail
            return (if (before) remove(head, skill) else head) to rest
        }
        val sep = if (head.isEmpty() || head.last().isWhitespace()) "" else " "
        return head + sep + token(skill) + " " to tail
    }
}

// MARK: - Panel chrome

/**
 * The floating panel both pickers sit in: the composer's own material,
 * a soft rounded shape, capped so the conversation keeps most of the screen.
 */
@Composable
private fun PickerPanel(maxHeight: Dp, content: @Composable ColumnScope.() -> Unit) {
    val shape = RoundedCornerShape(18.dp)
    Column(
        Modifier.padding(horizontal = Theme.Spacing.gutter)
            .fillMaxWidth()
            .heightIn(max = pickerRoom(maxHeight))
            .clip(shape)
            .floatingChrome(shape),
        content = content,
    )
}

/**
 * The panel's height cap with the keyboard up (Discord: TheSiren): the
 * window less the keyboard, the status bar, the page's top bar and the
 * composer under the panel. With a keyboard over half a landscape phone a
 * 300dp list ran off the top of the screen, its first rows out of reach;
 * now it shrinks and scrolls inside. Never under two rows.
 */
@Composable
private fun pickerRoom(maxHeight: Dp): Dp {
    val density = LocalDensity.current
    val window = with(density) { LocalWindowInfo.current.containerSize.height.toDp() }
    val ime = with(density) { WindowInsets.ime.getBottom(this).toDp() }
    val top = with(density) { WindowInsets.statusBars.getTop(this).toDp() }
    return pickerRoom(maxHeight, window, ime, top)
}

/** [pickerRoom]'s arithmetic, for tests: what is left above the composer. */
internal fun pickerRoom(maxHeight: Dp, window: Dp, ime: Dp, statusBar: Dp): Dp {
    val room = window - ime - statusBar - PICKER_RESERVE
    return minOf(maxHeight, maxOf(room, PICKER_MIN))
}

/** The page's top bar plus the composer and its margins, under and over the panel. */
internal val PICKER_RESERVE = 190.dp
internal val PICKER_MIN = 88.dp

@Composable
internal fun PickerSectionHeader(title: String, detail: String? = null) {
    Row(
        Modifier.fillMaxWidth().padding(start = 14.dp, end = 14.dp, top = 10.dp, bottom = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        T(title.uppercase(), IosFont.caption2.semibold.copy(letterSpacing = 0.055.em), Theme.Text.secondary, maxLines = 1)
        if (detail != null) {
            T(
                detail, IosFont.caption2, Theme.Text.tertiary,
                Modifier.clip(CircleShape).background(Theme.Surface.code).padding(horizontal = 5.dp, vertical = 1.dp),
                maxLines = 1,
            )
        }
        Spacer(Modifier.weight(1f))
    }
}

@Composable
internal fun PickerRow(symbol: String, title: String, subtitle: String? = null, selected: Boolean = false, action: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().pressableRow { action() }.padding(horizontal = 14.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(Modifier.width(22.dp), contentAlignment = Alignment.Center) {
            Sym(symbol, IosFont.subheadline.medium, if (selected) Theme.accent else Theme.Text.secondary)
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            T(title, IosFont.subheadline.medium, Theme.Text.primary, maxLines = 1, align = TextAlign.Start)
            if (subtitle != null) T(subtitle, IosFont.caption, Theme.Text.secondary, maxLines = 1, align = TextAlign.Start)
        }
        if (selected) Sym("checkmark", IosFont.caption.semibold, Theme.accent)
    }
}

@Composable
private fun PickerEmpty(text: String) {
    T(text, IosFont.caption, Theme.Text.secondary, Modifier.fillMaxWidth().padding(vertical = 18.dp), align = TextAlign.Center)
}

@Composable
private fun PickerLoading(text: String) {
    Row(
        Modifier.fillMaxWidth().padding(vertical = 18.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Spinner(SpinnerSize.small)
        T(text, IosFont.caption, Theme.Text.secondary)
    }
}

// MARK: - Slash menu

@Composable
fun SlashMenu(
    query: String,
    skills: List<SkillInfo>?,
    prompts: List<PromptInfo>?,
    plugins: List<PluginCommandInfo>?,
    selectedSkillIds: Set<String>,
    canCompact: Boolean,
    /** In a bot's 1:1 chat: /new starts it over (BotNewChat). */
    canNew: Boolean,
    onSkill: (SkillInfo) -> Unit,
    onPrompt: (PromptInfo) -> Unit,
    onPlugin: (PluginCommandInfo) -> Unit,
    onCompact: () -> Unit,
    onNew: () -> Unit,
    /** /side: a question beside this chat (SideChatPage). */
    canSide: Boolean = false,
    onSide: () -> Unit = {},
) {
    val q = query.lowercase()
    fun score(name: String, body: String): Int = slashScore(q, name, body)
    val matchedSkills = (skills ?: emptyList()).map { it to score(it.name, it.description) }.filter { it.second < 3 }.sortedBy { it.second }.map { it.first }
    val matchedPrompts = PromptInfo.matching(query, prompts ?: emptyList())
    val matchedPlugins = (plugins ?: emptyList()).map { it to score(it.id, it.title + "\n" + it.description) }.filter { it.second < 3 }.sortedBy { it.second }.map { it.first }
    val showCompact = canCompact && "compact".startsWith(q)
    val showNew = canNew && "new".startsWith(q)
    val showSide = canSide && ("side".startsWith(q) || "btw".startsWith(q))
    val loading = skills == null || prompts == null || plugins == null
    val isEmpty = !showCompact && !showNew && !showSide && matchedSkills.isEmpty() && matchedPrompts.isEmpty() && matchedPlugins.isEmpty()

    PickerPanel(300.dp) {
        // Rows without keys: see SlashCommandList.
        LazyColumn(Modifier.fillMaxWidth(), contentPadding = PaddingValues(bottom = 6.dp)) {
            if (showNew || showCompact || showSide) item { PickerSectionHeader("Commands") }
            if (showNew) item {
                PickerRow("square.and.pencil", "/new", "Start over with this bot in a new chat; this one is archived", action = onNew)
            }
            if (showCompact) item {
                PickerRow("rectangle.compress.vertical", "/compact", "Fold older turns into a summary", action = onCompact)
            }
            if (showSide) item {
                PickerRow("plus.bubble", "/side", "Ask a side question with this chat's context, apart from it", action = onSide)
            }
            if (matchedPrompts.isNotEmpty()) {
                item { PickerSectionHeader("Prompts") }
                items(matchedPrompts) { p -> PickerRow("text.quote", p.name, p.content) { onPrompt(p) } }
            }
            if (matchedPlugins.isNotEmpty()) {
                item { PickerSectionHeader("Plugins") }
                items(matchedPlugins) { c -> PickerRow("puzzlepiece.extension", "/${c.id}", c.subtitle) { onPlugin(c) } }
            }
            if (matchedSkills.isNotEmpty()) {
                item { PickerSectionHeader("Skills") }
                items(matchedSkills) { s ->
                    PickerRow("wand.and.rays", s.name, s.description.ifEmpty { null }, s.id in selectedSkillIds) { onSkill(s) }
                }
            }
            if (isEmpty) item {
                if (loading) PickerLoading("Loading…") else PickerEmpty("No matches for /$query")
            }
        }
    }
}

// MARK: - Reference picker

@Composable
fun ReferencePanel(
    query: String,
    kinds: List<ReferenceKindInfo>,
    activeKind: ReferenceKindInfo?,
    results: List<ReferenceCandidate>,
    searching: Boolean,
    matchingKinds: List<ReferenceKindInfo> = emptyList(),
    onKind: (ReferenceKindInfo) -> Unit,
    onClearKind: () -> Unit,
    onPick: (ReferenceCandidate) -> Unit,
) {
    val grouped = activeKind != null || query.trim(' ').isEmpty()
    val byKind = results.groupBy { it.kind }
    val groups = kinds.mapNotNull { k -> byKind[k.kind]?.let { k to it } }
    val visibleKindPills = if (activeKind != null) emptyList() else if (query.isEmpty()) kinds.filter { it.available } else matchingKinds

    PickerPanel(320.dp) {
        if (activeKind != null) {
            Row(
                Modifier.fillMaxWidth().padding(start = 14.dp, end = 6.dp, top = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Sym(activeKind.symbol, IosFont.caption.medium, Theme.Text.secondary)
                T(activeKind.label, IosFont.caption.semibold, Theme.Text.secondary, maxLines = 1)
                T(
                    activeKind.scopeLabel, IosFont.caption2, Theme.Text.tertiary,
                    Modifier.clip(CircleShape).background(Theme.Surface.code).padding(horizontal = 5.dp, vertical = 1.dp),
                    maxLines = 1,
                )
                Spacer(Modifier.weight(1f))
                if (searching) Spinner(SpinnerSize.mini)
                Box(
                    Modifier.size(24.dp).pressable { onClearKind() }.semantics { contentDescription = "All kinds" },
                    contentAlignment = Alignment.Center,
                ) { Sym("xmark", IosFont.caption2.bold, Theme.Text.secondary) }
            }
        } else if (visibleKindPills.isNotEmpty()) {
            Row(
                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(start = 12.dp, end = 12.dp, top = 10.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                visibleKindPills.forEach { k ->
                    Row(
                        Modifier.pressable { onKind(k) }.clip(CircleShape).background(Theme.Surface.code)
                            .padding(horizontal = 9.dp, vertical = 5.dp),
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Sym(k.symbol, IosFont.caption2.medium, Theme.Text.primary)
                        T(k.label, IosFont.caption.medium, Theme.Text.primary, maxLines = 1)
                    }
                }
            }
        }
        LazyColumn(Modifier.fillMaxWidth(), contentPadding = PaddingValues(top = if (grouped) 0.dp else 6.dp, bottom = 6.dp)) {
            if (grouped) {
                groups.forEach { (kind, found) ->
                    // The active kind already names itself in the panel's header.
                    if (activeKind == null) item { PickerSectionHeader(kind.label, kind.scopeLabel) }
                    items(found) { c -> PickerRow(kind.symbol, c.title, c.subtitle) { onPick(c) } }
                }
            } else items(results) { c -> PickerRow(ReferenceKindInfo.symbol(c.kind), c.title, c.subtitle) { onPick(c) } }
            if (results.isEmpty() && visibleKindPills.isEmpty()) item {
                if (searching) PickerLoading("Searching…")
                else PickerEmpty(if (query.isEmpty()) "Type to search, or pick a kind" else "Nothing matches “$query”")
            }
        }
    }
}

// MARK: - Compaction status

@Composable
fun CompactionStrip(state: ThreadModel.Compaction) {
    val symbol = when (state) {
        ThreadModel.Compaction.Running -> "rectangle.compress.vertical"
        is ThreadModel.Compaction.Done -> "checkmark"
        ThreadModel.Compaction.Nothing -> "minus"
        is ThreadModel.Compaction.Failed -> "exclamationmark.triangle"
    }
    val text = when (state) {
        ThreadModel.Compaction.Running -> "Compacting the conversation…"
        is ThreadModel.Compaction.Done ->
            if (state.savedTokens > 0) "Compacted, about ${NumberFormat.getIntegerInstance().format(state.savedTokens)} tokens saved" else "Compacted"
        ThreadModel.Compaction.Nothing -> "Nothing to compact yet"
        is ThreadModel.Compaction.Failed -> state.message
    }
    Row(
        Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 6.dp)
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(Theme.Surface.code)
            .padding(horizontal = 12.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (state == ThreadModel.Compaction.Running) {
            Spinner(SpinnerSize.small)
        } else {
            Sym(symbol, IosFont.caption.semibold, if (state is ThreadModel.Compaction.Failed) Theme.Text.destructive else Theme.accent)
        }
        T(text, IosFont.caption, Theme.Text.secondary, Modifier.weight(1f), maxLines = 1)
    }
}

@Composable
fun PluginStrip(state: ThreadModel.PluginNotice) {
    val failed = state is ThreadModel.PluginNotice.Failed
    val text = when (state) {
        is ThreadModel.PluginNotice.Running -> "Running ${state.name} on your computer…"
        is ThreadModel.PluginNotice.Done -> "Ran ${state.name} on your computer"
        is ThreadModel.PluginNotice.Failed -> state.message
    }
    Row(
        Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 6.dp)
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(Theme.Surface.code)
            .padding(horizontal = 12.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (state is ThreadModel.PluginNotice.Running) {
            Spinner(SpinnerSize.small)
        } else {
            Sym(if (failed) "exclamationmark.triangle" else "checkmark", IosFont.caption.semibold, if (failed) Theme.Text.destructive else Theme.accent)
        }
        T(text, IosFont.caption, Theme.Text.secondary, Modifier.weight(1f), maxLines = if (failed) 3 else 1)
    }
}

@Composable
fun DedupeStrip(state: ThreadModel.DedupeNotice) {
    val symbol = when (state) {
        ThreadModel.DedupeNotice.Running -> "sparkles.rectangle.stack"
        is ThreadModel.DedupeNotice.Removed -> "checkmark"
        ThreadModel.DedupeNotice.None -> "minus"
        is ThreadModel.DedupeNotice.Failed -> "exclamationmark.triangle"
    }
    val text = when (state) {
        ThreadModel.DedupeNotice.Running -> "Removing duplicate replies…"
        is ThreadModel.DedupeNotice.Removed ->
            if (state.count == 1) "Removed 1 duplicate reply" else "Removed ${state.count} duplicate replies"
        ThreadModel.DedupeNotice.None -> "No duplicate replies found"
        is ThreadModel.DedupeNotice.Failed -> state.message
    }
    Row(
        Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 6.dp)
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(Theme.Surface.code)
            .padding(horizontal = 12.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (state == ThreadModel.DedupeNotice.Running) {
            Spinner(SpinnerSize.small)
        } else {
            Sym(symbol, IosFont.caption.semibold, if (state is ThreadModel.DedupeNotice.Failed) Theme.Text.destructive else Theme.accent)
        }
        T(text, IosFont.caption, Theme.Text.secondary, Modifier.weight(1f), maxLines = 1)
    }
}
