// Where a finished turn ends, and what it changed — iOS's AgentTurnEnd,
// AgentTurnFooter and AgentTurnChanges. Every agent's edits reach the phone
// in Claude Code's shapes (Edit, MultiEdit, Write) or as Codex's
// apply_patch, so the transcript alone says how many lines a turn added and
// removed, from any Mac. The footer shows "+N −M"; a tap lists the files.

package me.yetone.alma.agents

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.background
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import me.yetone.alma.app.LocalApp
import me.yetone.alma.artifacts.DiffCount
import me.yetone.alma.artifacts.DiffSides
import me.yetone.alma.artifacts.diffItems
import me.yetone.alma.artifacts.rememberDiffLook
import me.yetone.alma.artifacts.rememberDiffs
import me.yetone.alma.artifacts.LineDiff
import me.yetone.alma.chat.MacVoice
import me.yetone.alma.chat.SpeechText
import me.yetone.alma.chat.VoiceOut
import me.yetone.alma.chat.copyToClipboard
import me.yetone.alma.design.*
import me.yetone.alma.design.rememberSheetState
import me.yetone.alma.support.Haptics
import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle

/** Where a finished turn ends: all its replies' text, how long it worked,
 *  when it ended, its edit tool calls, and the sent user message that opened it. */
data class AgentTurnEnd(
    val text: String,
    val worked: Duration,
    val at: Instant?,
    val edits: List<HerdrToolCall> = emptyList(),
    val id: String = "",
    val user: HerdrEdit? = null,
) {
    companion object {
        private fun turnUserOf(item: HerdrChatItem): HerdrEdit? =
            if (item.kind == HerdrChatItem.Kind.User && HerdrResend.offered(item.id, item.queued)) {
                HerdrEdit(item.id, AgentQueued.display(item.text ?: ""))
            } else {
                null
            }

        /** Each finished turn, keyed by its last reply. A turn starts at a
         *  message the user sent (not one queued mid-turn); while the agent
         *  works, the last turn isn't finished. */
        fun ends(items: List<HerdrChatItem>, working: Boolean): Map<String, AgentTurnEnd> {
            val out = HashMap<String, AgentTurnEnd>()
            var start: Instant? = null
            val texts = ArrayList<String>()
            var lastID: String? = null
            var lastTime: Instant? = null
            var edits = ArrayList<HerdrToolCall>()
            var turnUser: HerdrEdit? = null
            fun close() {
                val id = lastID
                if (id != null && texts.isNotEmpty()) {
                    val s = start
                    val e = lastTime
                    val worked = if (s != null && e != null && e.isAfter(s)) Duration.between(s, e) else Duration.ZERO
                    out[id] = AgentTurnEnd(texts.joinToString("\n\n"), worked, lastTime, edits, id = id, user = turnUser)
                }
                texts.clear(); lastID = null; lastTime = null; edits = ArrayList()
            }
            for (item in items) {
                if (item.kind == HerdrChatItem.Kind.User && !item.queued) {
                    close()
                    start = item.time
                    turnUser = turnUserOf(item)
                    continue
                }
                item.time?.let { lastTime = it }
                item.tool?.let { if (AgentTurnChanges.counts(it)) edits.add(it) }
                val text = item.text
                if (item.kind == HerdrChatItem.Kind.Assistant && !text.isNullOrEmpty()) {
                    texts.add(text)
                    lastID = item.id
                }
            }
            if (!working) close()
            return out
        }

        /** Maps every assistant item id to the sent user message that opened its turn. */
        fun turnUsers(items: List<HerdrChatItem>): Map<String, HerdrEdit> {
            val out = HashMap<String, HerdrEdit>()
            var current: HerdrEdit? = null
            for (item in items) {
                if (item.kind == HerdrChatItem.Kind.User && !item.queued) {
                    current = turnUserOf(item)
                    continue
                }
                if (item.kind == HerdrChatItem.Kind.Assistant && current != null) {
                    out[item.id] = current
                }
            }
            return out
        }

        fun duration(d: Duration): String {
            val s = d.seconds
            return when {
                s >= 3600 -> "${s / 3600}h ${"%02d".format(s / 60 % 60)}m"
                s >= 60 -> "${s / 60}m ${"%02d".format(s % 60)}s"
                else -> "${s}s"
            }
        }
    }
}

class AgentTurnChanges(tools: List<HerdrToolCall>) {
    class Change(val old: String, val new: String)

    class File(val path: String) {
        val changes = ArrayList<Change>()
        var added = 0
        var removed = 0
        val name: String get() = path.substringAfterLast('/')
        val folder: String get() = if (path.contains('/')) path.substringBeforeLast('/') else ""
    }

    val files = ArrayList<File>()
    val added: Int get() = files.sumOf { it.added }
    val removed: Int get() = files.sumOf { it.removed }
    val isEmpty: Boolean get() = files.isEmpty()

    init {
        for (tool in tools) {
            if (!counts(tool)) continue
            when (tool.name) {
                "Edit" -> record(tool.string("file_path"), tool.string("old_string") ?: "", tool.string("new_string") ?: "")
                "MultiEdit" -> (tool.input["edits"]?.array ?: emptyList()).forEach { e ->
                    record(e["file_path"]?.string ?: tool.string("file_path"), e["old_string"]?.string ?: "", e["new_string"]?.string ?: "")
                }
                "Write" -> record(tool.string("file_path"), "", tool.string("content") ?: "")
                "apply_patch" -> patch(tool.string("patch") ?: "").forEach { record(it.path, it.old, it.new) }
            }
        }
    }

    private fun record(path: String?, old: String, new: String) {
        if (path.isNullOrEmpty() || old == new) return
        val c = LineDiff.counts(old, new)
        val file = files.firstOrNull { it.path == path } ?: File(path).also { files.add(it) }
        file.changes.add(Change(old, new))
        file.added += c.added
        file.removed += c.removed
    }

    class Hunk(val path: String, val old: String, val new: String)

    companion object {
        private val editTools = setOf("Edit", "MultiEdit", "Write", "apply_patch")

        /** The tool calls a turn's changes are read from: done and not failed. */
        fun counts(tool: HerdrToolCall): Boolean = tool.done && !tool.isError && tool.name in editTools

        /** Codex's patch format: `*** Add File: p`, `*** Update File: p` and
         *  `*** Delete File: p` headers, hunks after `@@`, lines marked ` `,
         *  `-` or `+`. Each hunk as the old and new text it swaps. */
        fun patch(text: String): List<Hunk> {
            val out = ArrayList<Hunk>()
            var path: String? = null
            val old = ArrayList<String>()
            val new = ArrayList<String>()
            fun flush() {
                val p = path
                if (p != null && !(old.isEmpty() && new.isEmpty())) out.add(Hunk(p, old.joinToString("\n"), new.joinToString("\n")))
                old.clear(); new.clear()
            }
            for (line in text.split('\n')) {
                if (line.startsWith("*** ")) {
                    flush()
                    for (header in listOf("*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: ")) {
                        if (line.startsWith(header)) path = line.removePrefix(header).trim()
                    }
                    continue
                }
                if (path == null) continue
                when {
                    line.startsWith("@@") -> flush()
                    line.startsWith("+") -> new.add(line.substring(1))
                    line.startsWith("-") -> old.add(line.substring(1))
                    else -> {
                        val context = line.removePrefix(" ")
                        old.add(context); new.add(context)
                    }
                }
            }
            flush()
            return out
        }

        /** Turns already read, by their tool calls: a finished turn never
         *  changes, and the transcript recomposes on every streamed token. */
        private val cache = HashMap<String, AgentTurnChanges>()

        fun of(tools: List<HerdrToolCall>): AgentTurnChanges {
            val key = tools.joinToString("|") { it.id }
            cache[key]?.let { return it }
            if (cache.size > 400) cache.clear()
            return AgentTurnChanges(tools).also { cache[key] = it }
        }
    }
}

private val footerTime = DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT)

/** The quiet line under a finished turn: how long it worked, when it
 *  ended, Copy / Read Aloud / Reply / Retry for the reply, and at the end
 *  what it changed. */
@Composable
fun AgentTurnFooter(end: AgentTurnEnd, modifier: Modifier = Modifier) {
    val context = LocalContext.current
    val app = LocalApp.current
    val quote = LocalHerdrQuote.current
    val paneID = LocalHerdrPaneID.current ?: ""
    val resend = LocalHerdrResend.current
    var copied by remember { mutableStateOf(false) }
    LaunchedEffect(copied) {
        if (copied) { delay(1500); copied = false }
    }
    val speakID = "hdc:${end.id.ifEmpty { end.text.hashCode().toString() }}"
    val speakPhase = VoiceOut.phase(speakID)
    val canSpeak = remember(end.text) { SpeechText.hasContent(end.text) }
    val changes = remember(end.edits) { if (end.edits.isEmpty()) null else AgentTurnChanges.of(end.edits).takeIf { !it.isEmpty } }
    var showing by remember { mutableStateOf(false) }
    Row(modifier.fillMaxWidth().offset(y = (-6).dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        if (end.worked.seconds >= 10) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                Sym("waveform.path.ecg", 12.dp, Theme.Text.tertiary)
                T("Worked for ${AgentTurnEnd.duration(end.worked)}", IosFont.caption, Theme.Text.tertiary, maxLines = 1)
            }
        }
        end.at?.let { T(footerTime.format(it.atZone(ZoneId.systemDefault())), IosFont.caption, Theme.Text.tertiary, maxLines = 1) }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(2.dp)) {
            Box(
                Modifier.size(28.dp)
                    .pressable {
                        copyToClipboard(context, end.text)
                        Haptics.impact(Haptics.Impact.Light)
                        copied = true
                    }
                    .semantics { contentDescription = if (copied) "Copied" else "Copy" },
                contentAlignment = Alignment.Center,
            ) {
                Sym(if (copied) "checkmark" else "doc.on.doc", 12.dp, if (copied) Theme.Status.done else Theme.Text.tertiary)
            }
            if (canSpeak) {
                Box(
                    Modifier.size(28.dp)
                        .pressable {
                            Haptics.selection()
                            VoiceOut.toggle(speakID, end.text, app?.api?.let { MacVoice(it.backend) })
                        }
                        .semantics { contentDescription = if (speakPhase == VoiceOut.Phase.Idle) "Read Aloud" else "Stop Reading" },
                    contentAlignment = Alignment.Center,
                ) {
                    val tint = if (speakPhase == VoiceOut.Phase.Idle) Theme.Text.tertiary else Theme.accent
                    when (speakPhase) {
                        VoiceOut.Phase.Idle -> Sym("speaker.wave.2", 12.dp, tint)
                        VoiceOut.Phase.Loading -> Spinner(size = 12.dp, color = tint)
                        VoiceOut.Phase.Speaking -> Sym("stop.fill", 10.dp, tint)
                    }
                }
            }
            if (quote != null) {
                val reply = remember(end.id, end.text, paneID) { HerdrQuote.replyQuote(end.id, end.text, paneID) }
                if (reply != null) {
                    Box(
                        Modifier.size(28.dp)
                            .pressable {
                                Haptics.selection()
                                quote(reply)
                            }
                            .semantics { contentDescription = "Reply" },
                        contentAlignment = Alignment.Center,
                    ) {
                        Sym("arrowshape.turn.up.left", 12.dp, Theme.Text.tertiary)
                    }
                }
            }
            if (resend != null && end.user != null) {
                Box(
                    Modifier.size(28.dp)
                        .pressable {
                            Haptics.impact(Haptics.Impact.Light)
                            resend.retry(end.user)
                        }
                        .semantics { contentDescription = "Retry" },
                    contentAlignment = Alignment.Center,
                ) {
                    Sym("arrow.clockwise", 12.dp, Theme.Text.tertiary)
                }
            }
        }
        if (changes != null) {
            Spacer(Modifier.weight(1f))
            Row(
                Modifier.heightIn(min = 28.dp)
                    .pressable { showing = true }
                    .semantics { contentDescription = "Changes +${changes.added} −${changes.removed}" },
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                DiffCount(changes.added, changes.removed, IosFont.caption)
                Sym("chevron.right", 9.dp, Theme.Text.tertiary)
            }
        }
    }
    if (showing && changes != null) {
        AgentTurnChangesSheet(changes) { showing = false }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun AgentTurnChangesSheet(changes: AgentTurnChanges, onDismiss: () -> Unit) {
    // Every file starts folded: the list first, a diff a tap away.
    var open by remember { mutableStateOf(emptySet<String>()) }
    IosSheet(onDismiss, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true, page = true) {
        NavBar(
            title = {
                Column(horizontalAlignment = Alignment.CenterHorizontally) {
                    NavTitle("Changes")
                    DiffCount(changes.added, changes.removed, IosFont.caption)
                }
            },
            trailing = { NavTextButton("Done") { onDismiss() } },
            principal = true,
        )
        // Opaque, in the sheet's own fill (the floating medium card is a
        // different colour from the docked one), so a diff passes under it.
        // What is open, worked out here: a list's own block isn't a composable.
        val look = rememberDiffLook()
        val diffs = changes.files.filter { it.path in open }.associate { file ->
            file.path to key(file.path) {
                val sides = remember(file) { file.changes.map { DiffSides(it.old, it.new) } }
                val scrolls = remember(sides) { sides.map { ScrollState(0) } }
                rememberDiffs(file.path, sides) to scrolls
            }
        }
        val headerFill = LocalSheetGlass.current?.background ?: Theme.Surface.background
        LazyColumn(
            Modifier.fillMaxWidth().weight(1f, fill = false),
            contentPadding = PaddingValues(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 4.dp, bottom = 16.dp),
        ) {
            // An open file's name stays pinned at the top while its diff
            // scrolls under it, until the next file's name pushes it off:
            // deep in a long diff, which file it is stays in sight.
            changes.files.forEach { file ->
                val isOpen = file.path in open
                stickyHeader(key = "h:" + file.path) {
                    Box(Modifier.fillMaxWidth().background(headerFill).padding(vertical = 8.dp)) {
                        FileHeader(file, isOpen) { open = if (isOpen) open - file.path else open + file.path }
                    }
                }
                diffs[file.path]?.let { (blocks, scrolls) ->
                    blocks.forEachIndexed { i, diff ->
                        diffItems("d:${file.path}:$i", diff, look, scrolls[i], top = if (i == 0) 0.dp else 8.dp)
                    }
                    item(key = "e:" + file.path) { Spacer(Modifier.height(8.dp)) }
                }
            }
            item("bottom") { Spacer(Modifier.iosBottomSafeArea()) }
        }
    }
}

@Composable
private fun FileHeader(file: AgentTurnChanges.File, open: Boolean, onToggle: () -> Unit) {
    val angle by animateFloatAsState(if (open) 90f else 0f, Motion.snappy(), label = "file-chevron")
    Row(
        Modifier.fillMaxWidth().pressableRow(onClick = onToggle),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Sym("chevron.right", 10.dp, Theme.Text.tertiary, Modifier.rotate(angle))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            T(file.name, IosFont.subheadline.semibold, Theme.Text.primary, maxLines = 1)
            if (file.folder.isNotEmpty()) PathLine(file.folder, IosFont.caption, Theme.Text.secondary)
        }
        DiffCount(file.added, file.removed, IosFont.footnote)
    }
}
