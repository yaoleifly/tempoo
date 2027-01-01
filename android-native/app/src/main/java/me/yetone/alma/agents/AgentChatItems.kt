// One entry of an agent's transcript: the user's message, the agent's
// reply, its thinking, a tool call, or a notice such as a slash command.
// Port of Agents/AgentChatItems.swift.

package me.yetone.alma.agents

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.MutableTransitionState
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleOut
import androidx.compose.animation.slideInVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.ui.text.style.TextAlign
import me.yetone.alma.design.*
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.LiveThinking
import me.yetone.alma.chat.LocalSideChatDoor
import me.yetone.alma.chat.MacVoice
import me.yetone.alma.chat.MessageContextMenu
import me.yetone.alma.chat.MessageMenu
import me.yetone.alma.chat.MessagePreview
import me.yetone.alma.chat.MessageRole
import me.yetone.alma.chat.SelectTextSheet
import me.yetone.alma.chat.SpeechText
import kotlinx.coroutines.launch
import me.yetone.alma.chat.VoiceOut
import me.yetone.alma.chat.copyToClipboard
import me.yetone.alma.chat.longPressMenu
import me.yetone.alma.markdown.CodeBlockView
import me.yetone.alma.markdown.LinkedText
import me.yetone.alma.markdown.LocalMarkdownSelectable
import me.yetone.alma.markdown.MarkdownText
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.RemoteImage

@Composable
fun AgentChatItemView(item: HerdrChatItem, run: Int = 1) {
    when (item.kind) {
        HerdrChatItem.Kind.User -> {
            // A lead's report or an operation's words: Alma's, not the user's (RelayNote.kt).
            val note = remember(item.text) { me.yetone.alma.chat.RelayNote.of(AgentQueued.display(item.text ?: "")) }
            if (note != null) me.yetone.alma.chat.RelayNoteRow(note) else UserBubble(item)
        }
        HerdrChatItem.Kind.Assistant -> AssistantText(item.text ?: "", item.id)
        HerdrChatItem.Kind.Thinking -> ThinkingView(item.text ?: "")
        HerdrChatItem.Kind.Tool -> item.tool?.let { tool ->
            val ask = tool.askPart
            if (ask != null) me.yetone.alma.chat.AnsweredQuestionCard(ask) else AgentToolCard(tool)
        }
        HerdrChatItem.Kind.Notice -> NoticeView(item, run)
        HerdrChatItem.Kind.Recap -> RecapView(item.text ?: "", item.ask)
        HerdrChatItem.Kind.Teammate -> TeammateView(item)
    }
}

/** One row of the transcript: a message, or the run of tool calls and
 *  thinking between two messages. `run`: which time this row's slash
 *  command came round (iOS keeps CommandRuns in the environment; the pane
 *  groups every item it has loaded in one pass, so it is counted here). */
@androidx.compose.runtime.Immutable
class AgentChatGroup(
    val items: List<HerdrChatItem>,
    val run: Int = 1,
    /** Timestamp of the item immediately before this group, so a leading
     *  thinking item inside an expanded steps group can show "Thought for Ns". */
    val prevTime: java.time.Instant? = null,
    /** When the agent's next words came after this run, the run's end. */
    val nextTime: java.time.Instant? = null,
) {
    val id: String get() = items[0].id

    /** How long a run of steps took: from the item before it (the person's
     *  message, or the agent's words before the calls) to the agent's next
     *  words — or, with none after it, to the run's last call. Unknown, or
     *  longer than a working day (a call left open overnight): null. The
     *  desktop's hdcStepsSpan, iOS AgentChatGroup.span. */
    val span: java.time.Duration?
        get() {
            val start = prevTime ?: return null
            val end = nextTime ?: items.last().time ?: return null
            val ms = java.time.Duration.between(start, end).toMillis()
            val s = (ms + 500) / 1000
            if (s < 1 || s > 12 * 3600) return null
            return java.time.Duration.ofSeconds(s)
        }
    /** A group is a steps run when it contains at least one non-question tool
     *  call. Pure-thinking runs stay standalone thinking rows. */
    val isSteps: Boolean get() = items.any { it.isStep }

    // Grouped again on every transcript update: a group with the same items
    // is the same group, so its row is skipped instead of composed again —
    // every row on screen was, for each word streamed (X: @Orz_C).
    override fun equals(other: Any?): Boolean =
        this === other || other is AgentChatGroup && run == other.run && prevTime == other.prevTime && nextTime == other.nextTime && items == other.items
    override fun hashCode(): Int = ((items.hashCode() * 31 + run) * 31 + (prevTime?.hashCode() ?: 0)) * 31 + (nextTime?.hashCode() ?: 0)

    companion object {
        /** Merge contiguous thinking and tool items between messages into one
         *  collapsed work unit so long multi-step turns fold into a single
         *  human-readable summary instead of stacked "Thought · 1 other step" rows. */
        fun grouping(items: Iterable<HerdrChatItem>): List<AgentChatGroup> {
            val out = ArrayList<MutableList<HerdrChatItem>>()
            val prevTimes = ArrayList<java.time.Instant?>()
            val nextTimes = ArrayList<java.time.Instant?>()
            var prevTime: java.time.Instant? = null
            // The run waiting for the item after it, which may end it.
            var openRun: Int? = null
            // A subagent looked in on again is drawn once, at its newest notice.
            val list = items as? List<HerdrChatItem> ?: items.toList()
            val superseded = BackgroundEvent.superseded(list)
            for (item in list) {
                if (item.id in superseded) continue
                val last = out.lastOrNull()
                if (item.isStepOrThinking && last != null && last[0].isStepOrThinking) {
                    last.add(item)
                } else {
                    if (item.kind != HerdrChatItem.Kind.Recap && openRun != null) {
                        if (item.kind == HerdrChatItem.Kind.Assistant) nextTimes[openRun] = item.time
                        openRun = null
                    }
                    out.add(mutableListOf(item))
                    prevTimes.add(prevTime)
                    nextTimes.add(null)
                    if (item.isStepOrThinking) openRun = out.lastIndex
                }
                if (item.kind != HerdrChatItem.Kind.Recap) {
                    prevTime = item.time
                }
            }
            val runs = CommandRuns.of(out.flatten())
            return out.mapIndexed { idx, group -> AgentChatGroup(group, runs[group[0].id] ?: 1, prevTimes[idx], nextTimes[idx]) }
        }

        /** The items a turn is read from: the transcript, then each message
         *  sent while the agent was idle that the transcript doesn't show
         *  yet. Such a message starts the next turn, so the one before stays
         *  finished while the agent picks it up. Read from the transcript
         *  alone, the pane turning working a moment before the message
         *  reached the transcript reopened the last turn — its footer went
         *  and its steps unfolded — and closed it again once the message
         *  landed, so everything above the message just sent was drawn twice. */
        fun turn(items: List<HerdrChatItem>, sending: List<HerdrChatItem>, opening: Set<String>): List<HerdrChatItem> {
            val opened = sending.filter { it.id in opening }
            return if (opened.isEmpty()) items else items + opened
        }

        /** The steps group (by id) that keeps its latest steps in view: the
         *  last one of the turn still going, until the turn ends or the next
         *  group of calls starts — not just while a call runs. Folding as
         *  each call finished and unfolding as the next one started grew and
         *  shrank the end of the chat every few seconds (with Codex, whose
         *  every call sits between two messages, the whole conversation
         *  bounced). The turn's earlier groups fold to their line: held open
         *  too, a long turn stacked the tails of every group and the chat
         *  read as a wall of calls. */
        fun held(items: List<HerdrChatItem>, working: Boolean): Set<String> {
            if (!working) return emptySet()
            val start = items.indexOfLast { it.kind == HerdrChatItem.Kind.User && !it.queued }
            var last: String? = null
            var runStart: String? = null
            var runHasTool = false
            for (i in (start + 1) until items.size) {
                val it = items[i]
                if (it.isStepOrThinking) {
                    if (runStart == null) {
                        runStart = it.id
                        runHasTool = false
                    }
                    if (it.isStep) runHasTool = true
                    if (runHasTool) last = runStart
                } else {
                    runStart = null
                    runHasTool = false
                }
            }
            return if (last == null) emptySet() else setOf(last)
        }
    }
}

@Composable
fun AgentChatGroupView(group: AgentChatGroup, held: Boolean = false, liveThought: Boolean = false) {
    if (!group.isSteps) {
        if (group.items.size == 1) {
            AgentChatItemView(group.items[0], group.run)
        } else {
            Column(verticalArrangement = Arrangement.spacedBy(14.dp)) {
                group.items.forEach { key(it.id) { AgentChatItemView(it) } }
            }
        }
        return
    }
    // What its calls sent with `alma send` shows under the group, folded or not.
    val sent = remember(group.items) { HerdrSent.once(group.items.flatMap { HerdrSent.sends(it.tool) }) }
    if (sent.isEmpty()) {
        AgentStepsGroup(group.items, group.prevTime, group.span, held, liveThought)
        return
    }
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        AgentStepsGroup(group.items, group.prevTime, group.span, held, liveThought)
        AgentSentFiles(sent)
    }
}

/** The disclosure chevron: turns a quarter when open. */
@Composable
private fun Chevron(open: Boolean, tint: Color) {
    val angle by animateFloatAsState(if (open) 90f else 0f, Motion.snappy(), label = "chevron")
    Sym("chevron.right", IosFont.caption2.semibold, tint, Modifier.rotate(angle))
}

/** A run of tool calls and thinking, folded to one quiet line — showing the
 *  persisted tool-model summary when settled, or a crisp deterministic
 *  fallback while loading / offline. The desktop's StepsGroup. */
@Composable
private fun AgentStepsGroup(
    items: List<HerdrChatItem>,
    prevTime: java.time.Instant? = null,
    span: java.time.Duration? = null,
    held: Boolean = false,
    liveThought: Boolean = false,
) {
    // The reader's fold, null until one is made; kept while the row is
    // scrolled away, or a run folded as it went on would be open again.
    var choice by rememberSaveable { mutableStateOf<Boolean?>(null) }
    // Each thought's own, by id.
    var thoughts by remember { mutableStateOf(emptyMap<String, Boolean>()) }
    val defaults = me.yetone.alma.chat.foldDefaults()
    val tools = items.mapNotNull { it.tool }
    if (tools.isEmpty()) {
        Column(verticalArrangement = Arrangement.spacedBy(14.dp)) {
            items.forEach { key(it.id) { AgentChatItemView(it) } }
        }
        return
    }
    val running = tools.firstOrNull { !it.done }
    val images = tools.flatMap { it.resultImages }
    // Live: the steps stay in view while they run, the last few under the
    // count so far, and fold to the line once the turn is done.
    val live = running != null || held
    val shown = StepsShown.of(choice, live, defaults.tools)
    val aiSummary = if (live) null else me.yetone.alma.chat.ToolGroupSummaryStore.summary(me.yetone.alma.chat.ToolGroupSummaries.herdrKey(items))
    val hasThinking = items.any { it.kind == HerdrChatItem.Kind.Thinking }
    val headerText = when {
        live -> if (tools.any { it.done }) StepsSummary.summary(tools.filter { it.done }) else "Working…"
        !aiSummary.isNullOrEmpty() -> aiSummary
        hasThinking -> "${me.yetone.alma.support.L10n.tr("Thought")} · ${StepsSummary.summary(tools)}"
        else -> StepsSummary.summary(tools)
    }
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Row(
            Modifier.clickable(remember { MutableInteractionSource() }, null) { choice = shown.tapped },
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            if (live) Spinner(SpinnerSize.mini, Sys.secondaryLabel)
            T(
                headerText,
                IosFont.footnote,
                Theme.Text.secondary,
                Modifier.weight(1f, fill = false), // no shimmer: the spinner says a step runs; the working bar is the page's one shimmer
                maxLines = 1,
                overflow = if (!aiSummary.isNullOrEmpty()) TextOverflow.Ellipsis else TextOverflow.MiddleEllipsis,
            )
            // How long the run took, beside its line and never cut by it.
            if (!live && span != null) {
                T(AgentTurnEnd.duration(span), IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.tertiary, maxLines = 1)
            }
            if (running == null && tools.any { it.isError }) Sym("exclamationmark.circle", IosFont.caption, Theme.Text.secondary)
            Chevron(shown != StepsShown.Line, Theme.Text.secondary)
        }
        AnimatedVisibility(shown == StepsShown.All, enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
            val rule = Theme.Text.primary.copy(alpha = 0.1f)
            Column(
                Modifier.padding(bottom = 4.dp)
                    .drawBehind { drawRoundRect(rule, size = androidx.compose.ui.geometry.Size(2.dp.toPx(), size.height), cornerRadius = androidx.compose.ui.geometry.CornerRadius(1.dp.toPx())) }
                    .padding(start = 10.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                items.forEachIndexed { index, it ->
                    key(it.id) {
                        if (it.kind == HerdrChatItem.Kind.Thinking) {
                            val itemPrevTime = if (index > 0) items[index - 1].time else prevTime
                            val isLiveThought = liveThought && index == items.lastIndex
                            val thinkOpen = thoughts[it.id] ?: !defaults.foldThinking
                            InlineStepThinkingView(
                                text = it.text ?: "",
                                label = StepsSummary.thoughtLabel(it, itemPrevTime, isLiveThought),
                                live = isLiveThought,
                                open = thinkOpen,
                                onToggle = { thoughts = thoughts + (it.id to !thinkOpen) },
                            )
                        } else {
                            AgentChatItemView(it)
                        }
                    }
                }
            }
        }
        AnimatedVisibility(shown == StepsShown.Tail, enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
            val rule = Theme.Text.primary.copy(alpha = 0.1f)
            Column(
                Modifier.padding(bottom = 4.dp)
                    .drawBehind { drawRoundRect(rule, size = androidx.compose.ui.geometry.Size(2.dp.toPx(), size.height), cornerRadius = androidx.compose.ui.geometry.CornerRadius(1.dp.toPx())) }
                    .padding(start = 10.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                val tailStart = maxOf(0, items.size - LIVE_TAIL)
                for (index in tailStart until items.size) {
                    val it = items[index]
                    key(it.id) {
                        if (it.kind == HerdrChatItem.Kind.Thinking && liveThought && index == items.lastIndex) {
                            val itemPrevTime = if (index > 0) items[index - 1].time else prevTime
                            val thinkOpen = thoughts[it.id] ?: !defaults.foldThinking
                            InlineStepThinkingView(
                                text = it.text ?: "",
                                label = StepsSummary.thoughtLabel(it, itemPrevTime, true),
                                live = true,
                                open = thinkOpen,
                                onToggle = { thoughts = thoughts + (it.id to !thinkOpen) },
                            )
                        } else {
                            AgentChatItemView(it)
                        }
                    }
                }
            }
        }
        if (shown == StepsShown.Line && !live && images.isNotEmpty()) {
            Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                images.forEach { key(it.url) { HerdrPicture(it.url, 200.dp) } }
            }
        }
    }
}

@Composable
private fun InlineStepThinkingView(
    text: String,
    label: String,
    live: Boolean,
    open: Boolean,
    onToggle: () -> Unit,
) {
    val trimmed = text.trim()
    if (trimmed.isNotEmpty()) {
        Column(Modifier.fillMaxWidth()) {
            val headerTint = Theme.Text.secondary.copy(alpha = 0.85f)
            Row(
                Modifier.fillMaxWidth()
                    .clickable(remember { MutableInteractionSource() }, null, onClick = onToggle)
                    .padding(vertical = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                T(label, IosFont.caption, headerTint)
                Chevron(open, headerTint)
            }
            AnimatedVisibility(open, enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
                SelectionContainer {
                    LiveThinking(trimmed, live, IosFont.footnote.italic, Theme.Text.secondary)
                }
            }
        }
    }
}

/** How many of the latest steps show while they run. */
private const val LIVE_TAIL = 4

internal object StepsSummary {
    enum class Kind { Command, Edit, Read, Search, Web, Agent, Other }

    fun normalizeName(raw: String): String {
        val s = raw.trim()
        val lower = s.lowercase()
        for (prefix in listOf("default_api:", "functions.", "mcp_tools_")) {
            if (lower.startsWith(prefix)) return s.substring(prefix.length)
        }
        return s
    }

    fun prettyName(raw: String): String {
        var s = normalizeName(raw)
        if (s.startsWith("mcp__")) {
            val parts = s.split("__")
            if (parts.size >= 3 && parts.last().isNotEmpty()) s = parts.last()
        }
        val words = s.replace('_', ' ').replace('-', ' ').trim().split(Regex("\\s+")).filter { it.isNotEmpty() }.joinToString(" ")
        if (words.isEmpty()) return ""
        return words.take(1).uppercase() + words.drop(1)
    }

    fun kind(name: String): Kind {
        val n = normalizeName(name).lowercase()
        return when (n) {
            "bash", "bashoutput", "killshell", "shell", "exec_command", "local_shell", "run_command", "run_script", "command_status", "send_command_input", "read_terminal", "terminal" -> Kind.Command
            "edit", "multiedit", "write", "notebookedit", "apply_patch", "edit_file", "write_file", "write_to_file", "replace_file_content", "multi_replace_file_content" -> Kind.Edit
            "read", "view", "read_file", "view_file", "view_file_outline", "view_code_item", "read_thread", "read_resource", "list_dir" -> Kind.Read
            "grep", "glob", "ls", "find", "search", "grep_search", "find_by_name", "search_files", "ripgrep", "list_resources", "search_thread", "toolsearch" -> Kind.Search
            "webfetch", "websearch", "web_search", "search_web", "read_url_content", "fetch_url" -> Kind.Web
            "task", "agent", "invoke_subagent", "subagent" -> Kind.Agent
            else -> Kind.Other
        }
    }

    fun phrase(kind: Kind, n: Int): String {
        val s = if (n == 1) "" else "s"
        return when (kind) {
            Kind.Command -> "ran $n command$s"
            Kind.Edit -> "edited $n file$s"
            Kind.Read -> "read $n file$s"
            Kind.Search -> if (n == 1) "searched once" else "searched $n times"
            Kind.Web -> "looked up $n page$s"
            Kind.Agent -> "ran $n subagent$s"
            Kind.Other -> "$n other step$s"
        }
    }

    private fun otherLabel(others: List<HerdrToolCall>): String? {
        if (others.isEmpty()) return null
        if (others.size == 1) {
            val sum = others[0].summary?.trim()
            if (!sum.isNullOrEmpty()) {
                val compact = sum.split(Regex("\\s+")).joinToString(" ")
                return if (compact.length > 56) compact.take(56) + "…" else compact
            }
            return prettyName(others[0].name).ifEmpty { null }
        }
        val first = prettyName(others[0].name)
        if (first.isEmpty()) return null
        if (others.drop(1).all { prettyName(it.name) == first }) {
            return "$first ×${others.size}"
        }
        return null
    }

    /** What a run of tool calls did, in a line; a file edited twice counts once. */
    fun summary(tools: List<HerdrToolCall>): String {
        val counts = HashMap<Kind, Int>()
        val files = HashSet<String>()
        val others = ArrayList<HerdrToolCall>()
        for (tool in tools) {
            val k = kind(tool.name)
            if (k == Kind.Edit) {
                val path = tool.string("file_path") ?: tool.string("path") ?: tool.string("TargetFile")
                if (path != null && !files.add(path)) continue
            }
            if (k == Kind.Other) others.add(tool)
            counts[k] = (counts[k] ?: 0) + 1
        }
        val line = Kind.entries.mapNotNull { k ->
            val n = counts[k] ?: return@mapNotNull null
            if (k == Kind.Other) otherLabel(others) ?: phrase(k, n) else phrase(k, n)
        }.joinToString(", ")
        return line.take(1).uppercase() + line.drop(1)
    }

    /** Duration in whole seconds for a thinking item relative to the previous
     *  item, matching desktop `hdcThinkLive` (positive deltas under 1 hour). */
    fun thoughtSeconds(item: HerdrChatItem, previousTime: java.time.Instant?): Int? {
        val prev = previousTime ?: return null
        val cur = item.time ?: return null
        val ms = java.time.Duration.between(prev, cur).toMillis()
        if (ms <= 0L || ms >= 3_600_000L) return null
        return maxOf(1, Math.round(ms / 1000.0).toInt())
    }

    /** Header label for an inline thinking segment inside an expanded steps group. */
    fun thoughtLabel(item: HerdrChatItem, previousTime: java.time.Instant?, live: Boolean): String {
        if (live) return "Thinking"
        val secs = thoughtSeconds(item, previousTime)
        if (secs != null) return "Thought for ${me.yetone.alma.chat.ReasoningText.format(secs.toDouble())}"
        return "Thought"
    }
}

/** A question to the person stands on its own, as in Alma's chat. */
val HerdrChatItem.isStep: Boolean
    get() = kind == HerdrChatItem.Kind.Tool && tool?.askPart == null

/** Thinking and non-question tool calls between two messages fold together
 *  into one work unit when the run contains at least one tool call. */
val HerdrChatItem.isStepOrThinking: Boolean
    get() = isStep || kind == HerdrChatItem.Kind.Thinking

/** The row's images in the order it shows them, for paging in the lightbox;
 *  [machine] as the rows have it ([LocalHerdrMachine]). */
fun HerdrChatItem.imageURLs(machine: String?): List<String> {
    val paths: List<String> = when (kind) {
        HerdrChatItem.Kind.User -> images.map { it.url } + HerdrMedia.imagePaths(text ?: "")
        HerdrChatItem.Kind.Assistant -> HerdrMedia.imagePaths(text ?: "")
        HerdrChatItem.Kind.Tool, HerdrChatItem.Kind.Notice -> tool?.resultImages?.map { it.url } ?: emptyList()
        HerdrChatItem.Kind.Thinking,
        HerdrChatItem.Kind.Recap, HerdrChatItem.Kind.Teammate -> emptyList()
    }
    return paths.map { HerdrMedia.url(it, machine) }
}

/** A picture an agent chat names, read from the computer the chat runs on. */
@Composable
private fun HerdrPicture(ref: String, maxHeight: Dp = 260.dp) {
    val machine = LocalHerdrMachine.current
    RemoteImage(HerdrMedia.url(ref, machine), maxHeight, HerdrMedia.fallback(ref, machine))
}

/** [id]: the chat item it shows; none (a subagent's report) has nothing to quote. */
@Composable
private fun AssistantText(text: String, id: String = "") {
    var menu by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()
    var selecting by remember { mutableStateOf(false) }
    val context = LocalContext.current
    val app = LocalApp.current
    val quote = LocalHerdrQuote.current?.takeIf { id.isNotEmpty() }
    val paneID = LocalHerdrPaneID.current
    val resend = LocalHerdrResend.current
    val rewind = LocalHerdrRewind.current
    val branch = LocalHerdrBranch.current
    val turnUser = if (id.isNotEmpty()) LocalHerdrTurnUsers.current[id] else null
    // A long press is the message's menu (Reply, Quote, Read Aloud, Retry,
    // Branch, Copy, Select Text, Share), so the markdown hosts no selection
    // of its own; Select Text picks any part.
    // chat/LiveTranslate.kt: an agent's reply may show its translation.
    CompositionLocalProvider(LocalMarkdownSelectable provides false, me.yetone.alma.chat.LocalLiveTranslatable provides true) {
        Column(Modifier.fillMaxWidth().contextMenuAnchor(anchor).longPressMenu { menu = true }, verticalArrangement = Arrangement.spacedBy(8.dp)) {
            MarkdownText(text)
            HerdrMedia.imagePaths(text).forEach { key(it) { HerdrPicture(it) } }
        }
    }
    if (anchor.nearing || menu) {
        val speakID = "hdc:${id.ifEmpty { text.hashCode().toString() }}"
        val speaking = VoiceOut.phase(speakID) != VoiceOut.Phase.Idle
        val plain = HerdrQuote.plainText(text)
        val items = buildList {
            if (quote != null) {
                HerdrQuote.replyQuote(id, text, paneID ?: "")?.let { reply ->
                    add(MenuItem("Reply", "arrowshape.turn.up.left") {
                        Haptics.selection()
                        quote(reply)
                    })
                }
                if (text.isNotEmpty()) {
                    add(MenuItem("Quote…", "text.quote") { selecting = true })
                }
            }
            if (SpeechText.hasContent(text)) {
                add(MenuItem(if (speaking) "Stop Reading" else "Read Aloud", if (speaking) "stop.fill" else "speaker.wave.2") {
                    Haptics.selection()
                    VoiceOut.toggle(speakID, text, app?.api?.let { MacVoice(it.backend) })
                })
            }
            val hasTurnActions = (resend != null && turnUser != null) || (branch != null && id.isNotEmpty()) || (rewind != null && turnUser != null)
            if (hasTurnActions) {
                if (isNotEmpty()) add(MenuItem.Divider)
                if (resend != null && turnUser != null) {
                    add(MenuItem("Retry", "arrow.clockwise") {
                        Haptics.impact(Haptics.Impact.Light)
                        resend.retry(turnUser)
                    })
                }
                if (branch != null && id.isNotEmpty()) {
                    add(MenuItem(if (branch.branching) "Branching…" else "Branch", "arrow.triangle.branch", enabled = !branch.branching) {
                        Haptics.selection()
                        branch.branch(id, "after")
                    })
                }
                if (rewind != null && turnUser != null) {
                    add(MenuItem("Rewind to here", "arrow.uturn.backward") { rewind(turnUser.messageID) })
                }
            }
            if (isNotEmpty()) add(MenuItem.Divider)
            addAll(MessageMenu(text) { selecting = true })
            if (plain.isNotEmpty() && plain != text.trim()) {
                add(MenuItem("Copy as Plain Text", "doc.text") {
                    copyToClipboard(context, plain)
                    Haptics.impact(Haptics.Impact.Light)
                })
            }
        }
        MessageContextMenu({ menu }, items, alignEnd = false, anchor = anchor, onDismiss = { menu = false }) { MessagePreview(text, user = false) }
    }
    if (selecting) SelectTextSheet(
        text,
        onQuoteSelection = quote?.let { q ->
            { s: me.yetone.alma.chat.QuotedSelection ->
                // The context from the occurrence selected, in the text as the sheet showed it.
                val shown = HerdrQuote.shown(text)
                Cite.quoting(s.text, shown, s.start, s.end, messageId = id, threadId = paneID ?: "")?.let { cite ->
                    q(AgentQuote(cite, s.text.trim()))
                }
            }
        },
        onAskSide = if (id.isEmpty()) null else LocalSideChatDoor.current?.asks(id, paneID ?: "", MessageRole.Assistant),
    ) { selecting = false }
}

@Composable
private fun UserBubble(item: HerdrChatItem) {
    Row(Modifier.fillMaxWidth().goesOut(LocalAgentRowKey.current ?: item.id, on = item.id.startsWith("sending-")), horizontalArrangement = Arrangement.End) {
        // At most the width left after 48pt (a weighted Spacer is measured
        // last and would get nothing).
        Spacer(Modifier.width(48.dp))
        Column(Modifier.weight(1f, fill = false), horizontalAlignment = Alignment.End, verticalArrangement = Arrangement.spacedBy(6.dp)) {
            val unwrapped = remember(item.text) { AgentQueued.display(item.text ?: "") }
            item.images.forEach { key(it.url) { HerdrPicture(it.url, 220.dp) } }
            HerdrMedia.imagePaths(unwrapped).forEach { key(it) { HerdrPicture(it, 220.dp) } }
            // What Alma added under a card's task folds under the bubble.
            val (text, boardContext) = remember(unwrapped) { BoardContext.split(unwrapped) }
            if (text.isNotEmpty()) {
                var menu by remember { mutableStateOf(false) }
                val anchor = rememberContextMenuAnchor()
                var selecting by remember { mutableStateOf(false) }
                val context = LocalContext.current
                val quote = LocalHerdrQuote.current?.takeIf { !item.id.startsWith("sending-") }
                val paneID = LocalHerdrPaneID.current
                // A sent message the chat can go back to before (AgentRewind.kt);
                // not one still on its way.
                val rewind = LocalHerdrRewind.current?.takeIf { !item.id.startsWith("sending-") }
                // Edit and Retry go back to before it as well, and send it
                // again (AgentResend.kt); not one waiting behind a turn.
                val resend = LocalHerdrResend.current?.takeIf { HerdrResend.offered(item.id, item.queued) }
                val branch = LocalHerdrBranch.current?.takeIf { HerdrResend.offered(item.id, item.queued) }
                // The quotes on top read as their cards, one a quote, the
                // rest below them.
                val cites = LocalHerdrCites.current[item.id].orEmpty()
                val rest = if (cites.isEmpty()) text else HerdrQuote.splitAll(text)?.second ?: text
                val bodyText = rest.ifEmpty { text }
                // Measured before its fill and padding: the flight lands on
                // the whole pill (design/SendFlight.kt).
                val row = LocalAgentRowKey.current ?: item.id
                val bubble = Modifier.sendFlightTarget(row)
                    .bubbleSpot(BubbleHandover.Place.Chat, row, leaves = item.id.startsWith("sending-"))
                    .contextMenuAnchor(anchor).longPressMenu { menu = true }
                    .background(Theme.Bubble.user, RoundedCornerShape(Theme.Radius.bubble))
                    .padding(horizontal = 14.dp, vertical = 10.dp)
                if (cites.isEmpty()) {
                    // Links drawn in the bubble's own colour, underlined, behind
                    // their site's favicon: the accent is lost on the bubble.
                    LinkedText(text, IosFont.message, Theme.Bubble.userText, bubble)
                } else {
                    // As wide as the wider of the card's words and the
                    // message, the card filling it.
                    Column(bubble.width(IntrinsicSize.Max), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        cites.forEachIndexed { i, cite ->
                            CiteCard(cite, Modifier.fillMaxWidth().outset(7.dp, if (i == 0) 4.dp else 0.dp))
                        }
                        if (rest.isNotEmpty()) LinkedText(rest, IosFont.message, Theme.Bubble.userText, Modifier.fillMaxWidth())
                    }
                }
                if (anchor.nearing || menu) {
                    val sent = unwrapped.ifEmpty { text }
                    val plain = HerdrQuote.plainText(text)
                    val items = buildList {
                        if (quote != null) {
                            HerdrQuote.replyQuote(item.id, bodyText, paneID ?: "")?.let { reply ->
                                add(MenuItem("Reply", "arrowshape.turn.up.left") {
                                    Haptics.selection()
                                    quote(reply)
                                })
                            }
                            add(MenuItem("Quote…", "text.quote") { selecting = true })
                        }
                        if (resend != null || branch != null || rewind != null) {
                            if (isNotEmpty()) add(MenuItem.Divider)
                            if (resend != null) {
                                add(MenuItem("Edit", "pencil") {
                                    Haptics.selection()
                                    resend.edit(HerdrEdit(item.id, text))
                                })
                                add(MenuItem("Retry", "arrow.clockwise") {
                                    Haptics.impact(Haptics.Impact.Light)
                                    resend.retry(HerdrEdit(item.id, sent))
                                })
                            }
                            if (branch != null) {
                                add(MenuItem(if (branch.branching) "Branching…" else "Branch", "arrow.triangle.branch", enabled = !branch.branching) {
                                    Haptics.selection()
                                    branch.branch(item.id, "before")
                                })
                            }
                            if (rewind != null) {
                                add(MenuItem("Rewind to here", "arrow.uturn.backward") { rewind(item.id) })
                            }
                        }
                        if (isNotEmpty()) add(MenuItem.Divider)
                        addAll(MessageMenu(text) { selecting = true })
                        if (plain.isNotEmpty() && plain != text.trim()) {
                            add(MenuItem("Copy as Plain Text", "doc.text") {
                                copyToClipboard(context, plain)
                                Haptics.impact(Haptics.Impact.Light)
                            })
                        }
                    }
                    MessageContextMenu({ menu }, items, alignEnd = true, anchor = anchor, onDismiss = { menu = false }) { MessagePreview(text, user = true) }
                }
                if (selecting) SelectTextSheet(
                    bodyText,
                    onQuoteSelection = quote?.let { q ->
                        { s: me.yetone.alma.chat.QuotedSelection ->
                            val shown = HerdrQuote.shown(bodyText)
                            Cite.quoting(s.text, shown, s.start, s.end, messageId = item.id, threadId = paneID ?: "")?.let { cite ->
                                q(AgentQuote(cite, s.text.trim()))
                            }
                        }
                    },
                    onAskSide = if (item.id.startsWith("sending-")) null else LocalSideChatDoor.current?.asks(item.id, paneID ?: "", MessageRole.User),
                ) { selecting = false }
            }
            if (boardContext != null) BoardContextFold(boardContext)
            if (item.queued) {
                Row(
                    Modifier.semantics(mergeDescendants = true) { contentDescription = "Sent while the agent was working" },
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Sym("text.line.first.and.arrowtriangle.forward", IosFont.caption2, Theme.Text.tertiary)
                    T("Sent while working", IosFont.caption2, Theme.Text.tertiary)
                }
            }
        }
    }
}

/** The board context Alma put under a card's task: folded to one quiet
 *  line under the bubble, the whole of it a tap away. */
@Composable
internal fun BoardContextFold(context: String, initiallyOpen: Boolean = false) {
    var open by remember { mutableStateOf(initiallyOpen) }
    val angle by animateFloatAsState(if (open) 180f else 0f, Motion.snappy(), label = "board-context-chevron")
    Column(
        Modifier.animateContentSize(Motion.settleSize),
        horizontalAlignment = Alignment.End,
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            Modifier.clip(CircleShape)
                .clickable(remember { MutableInteractionSource() }, null) { open = !open }
                .semantics(mergeDescendants = true) { contentDescription = if (open) "Board context, shown" else "Board context, hidden" }
                .padding(horizontal = 2.dp, vertical = 2.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            Sym("checklist", IosFont.caption2, Theme.Text.tertiary)
            T("Board context", IosFont.caption2, Theme.Text.tertiary, maxLines = 1)
            Sym("chevron.down", sysFont(8, androidx.compose.ui.text.font.FontWeight.Bold), Theme.Text.tertiary, Modifier.rotate(angle))
        }
        AnimatedVisibility(
            open,
            enter = fadeIn(Motion.snappy()) + androidx.compose.animation.scaleIn(Motion.snappy(), 0.96f, TransformOrigin(1f, 0f)),
            exit = fadeOut(Motion.snappy()) + scaleOut(Motion.snappy(), 0.96f, TransformOrigin(1f, 0f)),
        ) {
            SelectionContainer {
                // The Mac's words as sent, not looked up in the UI language.
                androidx.compose.material3.Text(
                    context,
                    Modifier.fillMaxWidth()
                        .background(Theme.Text.primary.copy(alpha = 0.05f), RoundedCornerShape(14.dp))
                        .padding(horizontal = 12.dp, vertical = 9.dp),
                    color = Theme.Text.secondary, style = IosFont.footnote,
                )
            }
        }
    }
}

object AgentQueued {
    /** Claude Code's send-now key (ctrl+x ctrl+s): the queued messages go in
     *  at the agent's next step instead of after its turn. Not a stop. */
    val claudeKeys = listOf("ctrl+x", "ctrl+s")

    /** The keys that have the agent take the queued messages now, null when it
     *  has none (Discord: xiaoyumuxi, for agy). */
    fun sendNowKeys(agent: String?, queued: List<HerdrQueuedMessage>): List<String>? =
        if (agent == "claude") claudeKeys else queued.firstOrNull { it.sendKeys.isNotEmpty() }?.sendKeys

    private val pasted = Regex("</?pasted_content[^>]*>")

    /** Bracketed-paste prompts come back from Claude Code wrapped in
     *  `<pasted_content ...>` tags (including attributes on the closing tag);
     *  strip them for display, matching desktop's `hdcDisplayQueued` (Discord: Ian). */
    fun display(text: String): String = (if ("pasted_content" in text) text.replace(pasted, "") else text).trim()
}

@Composable
private fun ThinkingView(text: String) {
    var open by remember { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Row(
            Modifier.clickable(remember { MutableInteractionSource() }, null) { open = !open },
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            T("Thinking", IosFont.footnote, Theme.Text.secondary)
            Chevron(open, Theme.Text.secondary)
        }
        if (open) {
            val bar = Theme.Surface.separator
            SelectionContainer {
                Box(
                    Modifier.drawBehind { drawRect(bar, Offset.Zero, androidx.compose.ui.geometry.Size(2.dp.toPx(), size.height)) }
                        .padding(start = 10.dp)
                        .onShortTap { open = false },
                ) { LiveThinking(text, live = false, IosFont.footnote.italic, Theme.Text.secondary) }
            }
        }
    }
}

/**
 * A quick tap, watched without taking it: the long press that selects text
 * and the drag that scrolls the list go on to their own handlers.
 */
private fun Modifier.onShortTap(action: () -> Unit): Modifier = pointerInput(Unit) {
    awaitEachGesture {
        val down = awaitFirstDown(requireUnconsumed = false)
        while (true) {
            val change = awaitPointerEvent().changes.firstOrNull { it.id == down.id } ?: break
            if ((change.position - down.position).getDistance() > viewConfiguration.touchSlop) break
            if (!change.pressed) {
                if (change.uptimeMillis - down.uptimeMillis < viewConfiguration.longPressTimeoutMillis) action()
                break
            }
        }
    }
}

@Composable
private fun NoticeView(item: HerdrChatItem, run: Int) {
    val text = (item.text ?: "").trim()
    // Codex wrote pages for itself when it compacted the context
    // (X: elespitter): shown when asked for, as in Alma's own chats.
    item.summary?.trim()?.takeIf { it.isNotEmpty() }?.let { me.yetone.alma.chat.CompactionMark(it); return }
    val command = SlashCommand.parse(text)
    if (command != null) {
        if (run > 1) CommandRerunLine(command, run, item.time) else CommandCard(command, item.time)
        return
    }
    BackgroundEvent.parse(text)?.let { BackgroundEventCard(it, item.time, item.tool); return }
    // A capsule only suits one line: a wrapped notice in one turns into a
    // lozenge with a huge radius.
    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
        T(
            text,
            IosFont.caption,
            Theme.Text.secondary,
            Modifier.background(Theme.Surface.code, RoundedCornerShape(10.dp)).padding(horizontal = 10.dp, vertical = 6.dp),
            maxLines = 4,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/** A slash command the user ran: `/loop every 10m check Slack`. */
class SlashCommand private constructor(val text: String, val name: String, val args: String) {
    val symbol: String get() = if (name == "/loop") "infinity" else "command"
    val kind: String? get() = if (name == "/loop") "Recurring" else null

    /** What a loop does each time, to run once now: its prompt without the
     *  interval (`/loop 5m /babysit` → `/babysit`). Never `/loop …` again,
     *  which would set up a second schedule beside the one already running. */
    val runNow: String? get() {
        if (name != "/loop") return null
        val task = args.replaceFirst(loopIntervalPattern, "").trim()
        return task.ifEmpty { null }
    }

    companion object {
        private val loopIntervalPattern = Regex("""^\d+\s*[smhd](?:\s+|$)""")
        private val pattern = Regex("""^(/[A-Za-z][\w:.\-]*)(?:\s+([\s\S]*))?$""")

        fun parse(text: String): SlashCommand? {
            val m = pattern.matchEntire(text) ?: return null
            return SlashCommand(text, m.groupValues[1], m.groupValues[2].trim())
        }
    }
}

/** How many times each slash command had run, by item id. A command that
 *  comes back word for word (a /loop firing every ten minutes) is shown
 *  whole the first time and as one line after that. */
object CommandRuns {
    fun of(items: Iterable<HerdrChatItem>): Map<String, Int> {
        val seen = HashMap<String, Int>()
        val run = HashMap<String, Int>()
        for (item in items) {
            if (item.kind != HerdrChatItem.Kind.Notice) continue
            val text = item.text?.trim() ?: continue
            if (SlashCommand.parse(text) == null) continue
            val n = (seen[text] ?: 0) + 1
            seen[text] = n
            run[item.id] = n
        }
        return run
    }
}

private val shortTime = java.time.format.DateTimeFormatter.ofLocalizedTime(java.time.format.FormatStyle.SHORT)

private fun java.time.Instant.shortTime(): String = shortTime.format(atZone(java.time.ZoneId.systemDefault()))

/** The first run of a command: its name and time over the first two lines
 *  of what it asked; tap for the rest. */
@Composable
private fun CommandCard(command: SlashCommand, time: java.time.Instant?, initiallyOpen: Boolean = false) {
    var open by remember { mutableStateOf(initiallyOpen) }
    var menu by remember { mutableStateOf(false) }
    val context = androidx.compose.ui.platform.LocalContext.current
    val shape = RoundedCornerShape(16.dp)
    val hasArgs = command.args.isNotEmpty()
    val sendPrompt = LocalHerdrSendPrompt.current
    var sent by remember { mutableStateOf(false) }
    val angle by animateFloatAsState(if (open) 180f else 0f, Motion.snappy(), label = "command-chevron")
    val card: @Composable (Modifier) -> Unit = { m ->
        Column(
            m.fillMaxWidth()
                // Light: no shadow, the --line hairline (Magpie).
                .softShadow(shape, if (me.yetone.alma.design.LocalDark.current) 0.18f else 0f, 8.dp, 4.dp)
                .background(Theme.Surface.card, shape)
                .border(0.5.dp, if (me.yetone.alma.design.LocalDark.current) Color.White.copy(alpha = 0.07f) else Theme.Palette.border, shape)
                .padding(start = 14.dp, end = 14.dp, top = 12.dp, bottom = 13.dp)
                .animateContentSize(Motion.settleSize),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                // A bare glyph in the card's own grey: a coloured tile here
                // read as a badge that belonged to something else.
                Sym(command.symbol, sysFont(13, androidx.compose.ui.text.font.FontWeight.Medium), Theme.Text.secondary)
                T(command.name, IosFont.subheadline.monospaced.semibold, Theme.Text.primary, maxLines = 1)
                command.kind?.let { T(it, IosFont.caption, Theme.Text.secondary, maxLines = 1) }
                Spacer(Modifier.weight(1f).widthIn(min = 4.dp))
                time?.let { T(it.shortTime(), IosFont.caption, Theme.Text.secondary, maxLines = 1) }
                if (hasArgs) Sym("chevron.down", IosFont.caption2.semibold, Theme.Text.secondary, Modifier.rotate(angle))
            }
            if (hasArgs) {
                T(
                    command.args,
                    IosFont.subheadline,
                    Theme.Text.secondary,
                    Modifier.fillMaxWidth(),
                    maxLines = if (open) Int.MAX_VALUE else 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            // An open /loop card runs the loop's task once, now.
            val task = command.runNow
            if (open && task != null && sendPrompt != null) {
                Row(
                    Modifier.padding(top = 2.dp).clip(CircleShape).background(Theme.Text.primary.copy(alpha = 0.08f))
                        .pressable(!sent) { sendPrompt(task); sent = true }
                        .padding(horizontal = 12.dp, vertical = 6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    val fg = if (sent) Theme.Text.secondary else Theme.Text.primary
                    Sym(if (sent) "checkmark" else "play.fill", IosFont.caption2.semibold, fg)
                    T(if (sent) "Sent" else "Run now", IosFont.footnote.semibold, fg, maxLines = 1)
                }
            }
        }
    }
    val anchor = rememberContextMenuAnchor()
    card(
        Modifier.contextMenuAnchor(anchor).longPressMenu { menu = true }
            .clickable(remember { MutableInteractionSource() }, null, enabled = hasArgs) { open = !open },
    )
    IosContextMenu(
        menu, { menu = false },
        listOf(MenuItem("Copy", "doc.on.doc") { copyToClipboard(context, command.text) }),
        anchor, previewBackground = Color.Transparent, previewShape = shape,
    ) { card(Modifier.fillMaxSize()) }
}

/** Claude Code's word that something it left running is done:
 *  `Background command "Run the tests" completed (exit code 0)`. */
internal class BackgroundEvent(
    val source: Source,
    val title: String,
    val outcome: Outcome,
    val exitCode: Int?,
    val detail: String? = null,
) {
    enum class Source { Command, Monitor, Agent, Workflow, Task }
    enum class Outcome { Done, Failed, Stopped, Ended }

    val sourceName: String get() = when (source) {
        Source.Command -> "Background command"
        Source.Monitor -> "Monitor"
        Source.Agent -> "Subagent"
        Source.Workflow -> "Workflow"
        Source.Task -> "Background task"
    }

    val symbol: String get() = when (source) {
        Source.Command -> "terminal"
        Source.Monitor -> "waveform.path.ecg"
        Source.Agent -> "person.2"
        Source.Workflow -> "point.3.connected.trianglepath.dotted"
        Source.Task -> "gearshape.2"
    }

    /** The job is still going and the agent is waiting on it:
     *  `Agent "x" is waiting on its own background work`. */
    val waiting: Boolean get() = outcome == Outcome.Ended && detail != null && waitingWord.containsMatchIn(detail)

    companion object {
        private val waitingWord = Regex("\\bwaiting\\b", RegexOption.IGNORE_CASE)

        /** The ids of the waiting notices a later notice of the same job
         *  makes stale. Claude Code writes one each time it looks in on a job
         *  that is still going, so one subagent stood in the chat as a card
         *  per look, all saying the same. Only the newest word on a job is
         *  drawn; its finish or failure is never hidden. iOS's
         *  BackgroundEvent.superseded, the desktop's SupersededNotices. */
        fun superseded(items: List<HerdrChatItem>): Set<String> {
            var seen: HashSet<String>? = null
            var out: HashSet<String>? = null
            for (i in items.indices.reversed()) {
                val item = items[i]
                if (item.kind != HerdrChatItem.Kind.Notice) continue
                val event = parse((item.text ?: "").trim()) ?: continue
                val key = "${event.source}\u0000${event.title}"
                if (seen?.contains(key) == true) {
                    if (event.waiting) (out ?: HashSet<String>().also { out = it }).add(item.id)
                } else {
                    (seen ?: HashSet<String>().also { seen = it }).add(key)
                }
            }
            return out ?: emptySet()
        }

        private val pattern = Regex("^(Background command|Monitor|Agent|Subagent|Workflow|Task|Background task)\\s+\"([\\s\\S]+)\"\\s+([^\"]+)$")
        private val exit = Regex("exit code (-?\\d+)")

        fun parse(text: String): BackgroundEvent? {
            val m = pattern.find(text) ?: return null
            val source = when (m.groupValues[1]) {
                "Background command" -> Source.Command
                "Monitor" -> Source.Monitor
                "Agent", "Subagent" -> Source.Agent
                "Workflow" -> Source.Workflow
                else -> Source.Task
            }
            // Older desktops pass the summary on still XML-escaped.
            val title = m.groupValues[2]
                .replace("&lt;", "<").replace("&gt;", ">").replace("&quot;", "\"").replace("&apos;", "'").replace("&amp;", "&")
                .trim()
            val rawRest = m.groupValues[3].trim().removeSuffix(".")
            val rest = rawRest.lowercase()
            val code = exit.find(rest)?.groupValues?.get(1)?.toIntOrNull()
            val outcome = when {
                "fail" in rest || "error" in rest || (code ?: 0) != 0 -> Outcome.Failed
                "stop" in rest || "kill" in rest || "cancel" in rest || "timed out" in rest -> Outcome.Stopped
                "complete" in rest || "finish" in rest || "succeed" in rest -> Outcome.Done
                else -> Outcome.Ended
            }
            val detail = if (outcome == Outcome.Ended) rawRest.ifEmpty { null } else null
            return BackgroundEvent(source, title, outcome, code?.takeIf { it != 0 }, detail)
        }
    }
}

/** A background job's end, as a card of its own: what it was, and how it
 *  went in a word and a colour, rather than the harness's sentence. */
@Composable
private fun BackgroundEventCard(event: BackgroundEvent, time: java.time.Instant?, job: HerdrToolCall?) {
    var open by remember { mutableStateOf(false) }
    var menu by remember { mutableStateOf(false) }
    val context = androidx.compose.ui.platform.LocalContext.current
    val shape = RoundedCornerShape(16.dp)
    val isAgentDetail = job != null && job.string("command") == null && (job.string("prompt") != null || event.source == BackgroundEvent.Source.Agent)
    val hasDetail = job != null && if (isAgentDetail) {
        !job.string("prompt").isNullOrBlank() || !job.result.isNullOrBlank() || job.resultImages.isNotEmpty()
    } else {
        job.string("command") != null || !job.result.isNullOrBlank() || job.resultImages.isNotEmpty()
    }
    // Something to open to: the job's command and output, or a name two
    // lines may cut short.
    val long = hasDetail || event.title.length > 70 || '\n' in event.title
    val (label, statusSymbol, tint) = when (event.outcome) {
        BackgroundEvent.Outcome.Done -> Triple("Completed", "checkmark.circle.fill", Theme.Status.done)
        BackgroundEvent.Outcome.Failed -> Triple(event.exitCode?.let { "Failed · exit $it" } ?: "Failed", "xmark.circle.fill", Theme.Text.destructive)
        BackgroundEvent.Outcome.Stopped -> Triple("Stopped", "stop.circle.fill", Theme.Text.secondary)
        BackgroundEvent.Outcome.Ended -> Triple(event.detail ?: "Ended", "checkmark.circle", Theme.Text.secondary)
    }
    // From the call that started the job to its notice: "4m 32s".
    val ran = job?.startedAt?.let { start ->
        if (time == null || !time.isAfter(start)) null else {
            // Two units at most, the last one rounded, as Duration's
            // `.units(maximumUnitCount: 2)` does: 2h 8m 40s is "2h 9m".
            val sec = (java.time.Duration.between(start, time).toMillis() + 500) / 1000
            if (sec >= 3600) {
                val m = (sec + 30) / 60
                listOfNotNull("${m / 60}h", (m % 60).takeIf { it > 0 }?.let { "${it}m" }).joinToString(" ")
            } else {
                listOfNotNull((sec / 60).takeIf { it > 0 }?.let { "${it}m" }, (sec % 60).takeIf { it > 0 || sec == 0L }?.let { "${it}s" }).joinToString(" ")
            }
        }
    }
    val angle by animateFloatAsState(if (open) 180f else 0f, Motion.snappy(), label = "event-chevron")
    val card: @Composable (Modifier) -> Unit = { m ->
        Column(
            m.fillMaxWidth()
                // Light: no shadow, the --line hairline (Magpie).
                .softShadow(shape, if (me.yetone.alma.design.LocalDark.current) 0.14f else 0f, 6.dp, 3.dp)
                .background(Theme.Surface.card, shape)
                .border(0.5.dp, if (me.yetone.alma.design.LocalDark.current) Color.White.copy(alpha = 0.07f) else Theme.Palette.border, shape)
                .padding(start = 12.dp, end = 14.dp, top = 11.dp, bottom = 11.dp)
                .animateContentSize(Motion.settleSize),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                Modifier.fillMaxWidth().clickable(remember { MutableInteractionSource() }, null, enabled = long) { open = !open },
                verticalAlignment = if (open) Alignment.Top else Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                // The job's kind in a quiet tile; how it went rides on its
                // corner, as a badge does on an app icon.
                Box(Modifier.size(34.dp)) {
                    Box(
                        Modifier.fillMaxSize().background(Theme.Palette.background.copy(alpha = 0.55f), RoundedCornerShape(10.dp)),
                        contentAlignment = Alignment.Center,
                    ) { Sym(event.symbol, sysFont(14, androidx.compose.ui.text.font.FontWeight.Medium), Theme.Text.secondary) }
                    Box(
                        Modifier.align(Alignment.BottomEnd).offset(6.dp, 6.dp)
                            .background(Theme.Surface.card, CircleShape).padding(2.dp),
                    ) {
                        // SF's palette rendering: the mark white on the tinted disc.
                        Box(Modifier.size(15.dp), contentAlignment = Alignment.Center) {
                            if (statusSymbol.endsWith(".fill")) Box(Modifier.size(9.dp).background(Color.White, CircleShape))
                            Sym(statusSymbol, 13.dp, tint)
                        }
                    }
                }
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                    T(
                        event.title, IosFont.subheadline.medium, Theme.Text.primary, Modifier.fillMaxWidth(),
                        maxLines = if (open) Int.MAX_VALUE else 2, overflow = TextOverflow.Ellipsis, align = TextAlign.Start,
                    )
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                        T(label, IosFont.caption, if (event.outcome == BackgroundEvent.Outcome.Failed) tint else Theme.Text.secondary, maxLines = 1)
                        T("·", IosFont.caption, Theme.Text.secondary, maxLines = 1)
                        T(event.sourceName, IosFont.caption, Theme.Text.secondary, maxLines = 1)
                        // An icon says which a bare "4:32" is: how long the
                        // job ran (timer) or when it ended (clock).
                        val meta = ran?.let { "timer" to it } ?: time?.let { "clock" to it.shortTime() }
                        meta?.let { (icon, text) ->
                            T("·", IosFont.caption, Theme.Text.secondary, maxLines = 1)
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(3.dp)) {
                                Sym(icon, IosFont.caption2, Theme.Text.secondary)
                                T(text, IosFont.caption, Theme.Text.secondary, maxLines = 1)
                            }
                        }
                    }
                }
                if (long) Sym(
                    "chevron.down", IosFont.caption2.semibold, Theme.Text.secondary,
                    Modifier.padding(top = if (open) 4.dp else 0.dp).rotate(angle),
                )
            }
            if (open && job != null && hasDetail) {
                Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    if (isAgentDetail) {
                        AgentJobDetail(job)
                    } else {
                        ToolDetail(job)
                    }
                    if (job.resultImages.isNotEmpty()) {
                        Row(
                            Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            job.resultImages.forEach { key(it.url) { HerdrPicture(it.url, 200.dp) } }
                        }
                    }
                }
            }
        }
    }
    val anchor = rememberContextMenuAnchor()
    card(Modifier.contextMenuAnchor(anchor).longPressMenu { menu = true })
    IosContextMenu(
        menu, { menu = false },
        listOfNotNull(
            MenuItem("Copy", "doc.on.doc") { copyToClipboard(context, event.title) },
            job?.string("command")?.let { c -> MenuItem("Copy Command", "terminal") { copyToClipboard(context, c) } },
            job?.result?.takeIf { it.isNotEmpty() }?.let { r -> MenuItem("Copy Output", "text.alignleft") { copyToClipboard(context, r) } },
        ),
        anchor, previewBackground = Color.Transparent, previewShape = shape,
    ) { card(Modifier.fillMaxSize()) }
}

/** A subagent's card, opened: what it was asked, then its report as the
 *  message it is — rendered Markdown, not JSON and a monospaced dump. */
@Composable
private fun AgentJobDetail(job: HerdrToolCall) {
    val metaLine = remember(job.input) {
        buildList {
            job.string("agent")?.trim()?.takeIf { it.isNotEmpty() }?.let(::add)
            job.string("model")?.trim()?.takeIf { it.isNotEmpty() }?.let { m -> add(m.substringAfterLast('/')) }
        }.joinToString(" · ").takeIf { it.isNotEmpty() }
    }
    Column(Modifier.fillMaxWidth().padding(top = 2.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        metaLine?.let { meta ->
            T(meta, IosFont.caption.monospaced, Theme.Text.secondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        job.string("prompt")?.takeIf { it.isNotEmpty() }?.let { prompt ->
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                T("Task", IosFont.caption.semibold, Theme.Text.secondary)
                Row(Modifier.height(IntrinsicSize.Min)) {
                    Box(Modifier.width(3.dp).fillMaxHeight().background(Theme.Text.secondary.copy(alpha = 0.35f), CircleShape))
                    T(
                        prompt, IosFont.subheadline, Theme.Text.secondary, Modifier.padding(start = 7.dp).fillMaxWidth(),
                        maxLines = 8, overflow = TextOverflow.Ellipsis, align = TextAlign.Start,
                    )
                }
            }
        }
        job.result?.trim()?.takeIf { it.isNotEmpty() }?.let { report ->
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                T("Report", IosFont.caption.semibold, Theme.Text.secondary)
                AssistantText(report)
            }
        }
    }
}

/** A later run of the same command: one quiet line; tap it for the
 *  command in full. */
@Composable
private fun CommandRerunLine(command: SlashCommand, run: Int, time: java.time.Instant?) {
    var open by remember { mutableStateOf(false) }
    val angle by animateFloatAsState(if (open) 180f else 0f, Motion.snappy(), label = "rerun-chevron")
    Column(
        Modifier.fillMaxWidth().animateContentSize(Motion.settleSize),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            Modifier.clip(androidx.compose.foundation.shape.CircleShape)
                .clickable(remember { MutableInteractionSource() }, null) { open = !open }
                .semantics(mergeDescendants = true) {}
                .padding(horizontal = 10.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Sym(command.symbol, IosFont.caption2.semibold, Theme.Text.secondary)
            T(command.name, IosFont.caption.monospaced.semibold, Theme.Text.primary.copy(alpha = 0.75f), maxLines = 1)
            T(time?.let { "run $run · ${it.shortTime()}" } ?: "run $run", IosFont.caption, Theme.Text.secondary, maxLines = 1)
            Sym("chevron.down", sysFont(8, androidx.compose.ui.text.font.FontWeight.Bold), Theme.Text.secondary, Modifier.rotate(angle))
        }
        AnimatedVisibility(
            open,
            enter = fadeIn(Motion.snappy()) + androidx.compose.animation.scaleIn(Motion.snappy(), 0.97f, TransformOrigin(0.5f, 0f)),
            exit = fadeOut(Motion.snappy()) + scaleOut(Motion.snappy(), 0.97f, TransformOrigin(0.5f, 0f)),
        ) {
            CommandCard(command, time, initiallyOpen = true)
        }
    }
}

/** A recap of an idle session: what the user first asked (when Alma made it;
 *  someone back after days may not remember), where things stand and what's next. */
@Composable
private fun RecapView(text: String, ask: String?) {
    Column(
        Modifier.fillMaxWidth()
            .background(Theme.Surface.code, RoundedCornerShape(14.dp))
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            Sym("clock.arrow.circlepath", IosFont.caption.medium, Theme.Text.secondary)
            T("Recap", IosFont.caption.medium, Theme.Text.secondary)
        }
        if (ask != null) T("Original request: $ask", IosFont.subheadline, Theme.Text.secondary, Modifier.padding(bottom = 2.dp))
        MarkdownText(text.trim())
    }
}

/** A message an agent-teams teammate sent to this session: one line until
 *  tapped, as Claude Code's own view shows it. */
@Composable
private fun TeammateView(item: HerdrChatItem) {
    var open by remember { mutableStateOf(false) }
    val text = (item.text ?: "").trim()
    val preview = item.summary?.trim()?.takeIf { it.isNotEmpty() } ?: text.lineSequence().firstOrNull().orEmpty()
    Column(
        Modifier.fillMaxWidth().background(Theme.Surface.code, RoundedCornerShape(12.dp)).animateContentSize(Motion.settleSize),
    ) {
        Row(
            Modifier.fillMaxWidth()
                .clickable(remember { MutableInteractionSource() }, null) { open = !open }
                .padding(horizontal = 12.dp, vertical = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Sym("bubble.left", IosFont.caption, Theme.Text.secondary)
            T("Message from @${item.from ?: "?"}", IosFont.footnote.semibold, Theme.Text.primary, maxLines = 1)
            T(if (open) "" else preview, IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
            Chevron(open, Theme.Text.secondary)
        }
        if (open) {
            Box(Modifier.fillMaxWidth().padding(start = 12.dp, end = 12.dp, bottom = 10.dp)) { MarkdownText(text) }
        }
    }
}

/** A tool call and its result, folded to one line until tapped. */
@Composable
fun AgentToolCard(tool: HerdrToolCall) {
    val paneID = LocalHerdrPaneID.current
    val openSubagent = LocalOpenHerdrSubagent.current
    var open by remember { mutableStateOf(false) }
    var showSubagent by remember { mutableStateOf(false) }
    /** A subagent opens its own transcript rather than unfolding its prompt. */
    val subagentPane = if (tool.name == "Agent" || tool.name == "Task") paneID else null
    /** The icon's column and its gap: details line up under the name. */
    val indent = 26.dp

    // A plain line, no card: what it opens to sits under the name, its code
    // in blocks of their own.
    Column(Modifier.fillMaxWidth()) {
        Row(
            Modifier.fillMaxWidth()
                .clickable(remember { MutableInteractionSource() }, null) {
                    if (subagentPane != null) {
                        if (openSubagent != null) openSubagent(tool.id) else showSubagent = true
                    } else {
                        open = !open
                    }
                }
                .padding(vertical = 5.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Box(Modifier.width(18.dp), contentAlignment = Alignment.Center) {
                Sym(toolIcon(tool.name), IosFont.footnote.medium, Theme.Text.secondary)
            }
            T(tool.name, IosFont.footnote.semibold, Theme.Text.primary, maxLines = 1)
            T(tool.summary ?: "", IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            when {
                !tool.done -> Spinner(SpinnerSize.mini, Sys.secondaryLabel)
                tool.isError -> Sym("exclamationmark.circle", IosFont.footnote, Theme.Text.destructive)
                else -> Sym("checkmark", IosFont.caption.semibold, Theme.Text.tertiary)
            }
        }
        AnimatedVisibility(open, enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
            ToolDetail(tool, Modifier.padding(start = indent, top = 4.dp, bottom = 4.dp))
        }
        if (tool.resultImages.isNotEmpty()) {
            Row(
                Modifier.padding(start = indent, top = 4.dp, bottom = 4.dp).horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                tool.resultImages.forEach { key(it.url) { HerdrPicture(it.url, 200.dp) } }
            }
        }
    }
    if (showSubagent && subagentPane != null) {
        AgentSubagentSheet(subagentPane, tool) { showSubagent = false }
    }
}

private fun toolIcon(name: String): String = when (name) {
    "Bash", "BashOutput", "eval" -> "terminal"
    "Read" -> "doc.text"
    "Write" -> "square.and.pencil"
    "Edit", "MultiEdit", "NotebookEdit" -> "pencil.line"
    "Grep", "Glob" -> "magnifyingglass"
    "WebFetch", "WebSearch" -> "globe"
    "Task", "Agent" -> "person.2"
    "TodoWrite", "todo_write", "todowrite", "update_plan", "update_steps" -> "checklist"
    else -> if (name.startsWith("mcp__")) "puzzlepiece.extension" else "wrench.and.screwdriver"
}

@Composable
private fun ToolDetail(tool: HerdrToolCall, modifier: Modifier = Modifier) {
    Column(modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        when (tool.name) {
            "Bash" -> tool.string("command")?.let { CodeBlockView("```sh\n$it\n```") }
            "Edit" -> EditDiff(tool.string("old_string") ?: "", tool.string("new_string") ?: "")
            "MultiEdit" -> (tool.input["edits"]?.array ?: emptyList()).forEach { e ->
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    e["file_path"]?.string?.takeIf { it.isNotEmpty() }?.let { ep ->
                        SelectionContainer { T(ep, IosFont.caption.monospaced, Theme.Text.secondary) }
                    }
                    EditDiff(e["old_string"]?.string ?: "", e["new_string"]?.string ?: "")
                }
            }
            "Write" -> tool.string("content")?.let { content ->
                val ext = (tool.string("file_path") ?: "").let { p ->
                    val last = lastPathComponent(p)
                    val dot = last.lastIndexOf('.')
                    if (dot > 0) last.substring(dot + 1) else ""
                }
                CodeBlockView("```$ext\n$content\n```")
            }
            "TodoWrite", "todo_write", "todowrite" -> TodoList(AgentPlan.parse(tool.input["todos"], "content") ?: emptyList())
            "update_plan" -> TodoList(AgentPlan.parse(tool.input["plan"], "step") ?: emptyList())
            "update_steps" -> TodoList(AgentPlan.parse(tool.input["steps"], "title") ?: emptyList())
            "eval" -> {
                val code = tool.string("code")
                if (!code.isNullOrEmpty()) {
                    val lang = when (val raw = tool.string("language") ?: "") {
                        "py" -> "python"
                        "js" -> "javascript"
                        else -> raw
                    }
                    CodeBlockView("```$lang\n$code\n```")
                } else if (tool.input.isNotEmpty()) {
                    CodeBlockView("```json\n${JsonValue.Obj(tool.input).prettyText}\n```")
                }
            }
            else -> if (tool.input.isNotEmpty()) CodeBlockView("```json\n${JsonValue.Obj(tool.input).prettyText}\n```")
        }
        tool.string("file_path")?.let { path ->
            SelectionContainer { T(path, IosFont.caption.monospaced, Theme.Text.secondary) }
        }
        val result = tool.result
        val isTodoTool = tool.name == "TodoWrite" || tool.name == "todo_write" || tool.name == "todowrite" || tool.name == "update_plan" || tool.name == "update_steps"
        if (!result.isNullOrEmpty() && (!isTodoTool || tool.isError)) {
            Box(Modifier.fillMaxWidth().heightIn(max = 260.dp).verticalScroll(rememberScrollState())) {
                SelectionContainer {
                    val linked = remember(result) { me.yetone.alma.markdown.CodeUrl.linked(result) }
                    androidx.compose.material3.Text(linked, Modifier.fillMaxWidth(), color = if (tool.isError) Theme.Text.destructive else Theme.Text.secondary, style = terminalFace(12f))
                }
            }
        }
    }
}

@Composable
private fun TodoList(steps: List<AgentPlan.Step>) {
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        steps.forEach { step ->
            val completed = step.status == "completed"
            val active = step.status == "in_progress"
            Row(verticalAlignment = Alignment.Top, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Sym(
                    when {
                        completed -> "checkmark.circle.fill"
                        active -> "circle.dotted.circle"
                        else -> "circle"
                    },
                    IosFont.body,
                    if (completed) AgentStatus.Done.color else if (active) Theme.Text.primary else Theme.Text.secondary,
                )
                T(
                    step.text,
                    IosFont.footnote.copy(textDecoration = if (completed) TextDecoration.LineThrough else null),
                    if (completed) Theme.Text.secondary else Theme.Text.primary,
                )
            }
        }
    }
}

/** The file change the agent asks to make, from its transcript. */
internal object PendingEdit {
    fun of(pending: List<HerdrToolCall>): HerdrToolCall? =
        pending.lastOrNull { it.name in setOf("Edit", "MultiEdit", "Write") }
}

/** The agent's plan/todo list as it last wrote it across Claude Code (`TodoWrite`),
 *  Codex (`update_plan`), Agy (`update_steps`), OpenCode (`todowrite`), Grok (`todo_write`),
 *  and omp (`todo` -> `TodoWrite`). */
data class AgentPlan(val steps: List<Step>) {
    data class Step(val text: String, val status: String, val activeForm: String? = null)

    val done: Int get() = steps.count { it.status == "completed" }
    val current: Step? get() = steps.firstOrNull { it.status == "in_progress" }
    val nextStep: Step? get() = current ?: steps.firstOrNull { it.status != "completed" }
    val allDone: Boolean get() = steps.isNotEmpty() && done == steps.size
    val signature: String
        get() = steps.joinToString("\u001F") { "${it.status}\u001E${it.text}\u001E${it.activeForm.orEmpty()}" }

    companion object {
        fun normalizeStatus(raw: String?): String = when (raw?.trim()?.lowercase()) {
            "completed", "done" -> "completed"
            "in_progress", "in-progress" -> "in_progress"
            else -> "pending"
        }

        fun parse(json: JsonValue?, primaryKey: String = "content"): List<Step>? {
            val arr = json?.array ?: return null
            val out = ArrayList<Step>(arr.size)
            for (raw in arr) {
                fun str(k: String): String = raw[k]?.string?.trim().orEmpty()
                val text = str(primaryKey).ifEmpty {
                    str("content").ifEmpty { str("step").ifEmpty { str("title") } }
                }
                if (text.isEmpty()) continue
                val af = str("activeForm").takeIf { it.isNotEmpty() }
                out.add(Step(text = text, status = normalizeStatus(raw["status"]?.string), activeForm = af))
            }
            return out
        }

        fun fromTodos(steps: List<Step>): AgentPlan? = if (steps.isEmpty()) null else AgentPlan(steps)

        fun extract(items: List<HerdrChatItem>): List<Step>? {
            for (item in items.asReversed()) {
                val tool = item.tool ?: continue
                if (tool.isError) continue
                val parsed = when (tool.name) {
                    "TodoWrite", "todo_write", "todowrite" -> parse(tool.input["todos"], "content")
                    "update_plan" -> parse(tool.input["plan"], "step")
                    "update_steps" -> parse(tool.input["steps"], "title")
                    else -> null
                } ?: continue
                if (parsed.isEmpty() && !tool.done) continue
                return parsed
            }
            return null
        }

        fun latest(items: List<HerdrChatItem>): AgentPlan? = extract(items)?.let(::fromTodos)
    }
}

/** The plan's progress beside the working bar; a tap unfolds the steps. */
@Composable
fun AgentPlanPill(plan: AgentPlan, expanded: Boolean, onToggle: () -> Unit) {
    val label = me.yetone.alma.support.L10n.tr("Plan, ${plan.done} of ${plan.steps.size} done")
    Row(
        Modifier.height(44.dp)
            .floatingChrome(CircleShape)
            .pressable {
                Haptics.selection()
                onToggle()
            }
            .semantics { contentDescription = label }
            .padding(horizontal = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Sym("checklist", IosFont.footnote.semibold, Theme.Text.primary)
        T("${plan.done}/${plan.steps.size}", IosFont.footnote.semibold.copy(fontFeatureSettings = "tnum"), Theme.Text.primary)
    }
}

@Composable
private fun AgentPlanStepsList(plan: AgentPlan, working: Boolean, maxHeightDp: Int, modifier: Modifier = Modifier) {
    Column(
        modifier.fillMaxWidth().heightIn(max = maxHeightDp.dp).verticalScroll(rememberScrollState()),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        plan.steps.forEach { step ->
            Row(verticalAlignment = Alignment.Top, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                val completed = step.status == "completed"
                val now = step.status == "in_progress"
                val label = if (now && working && !step.activeForm.isNullOrEmpty()) step.activeForm else step.text
                if (now && working) {
                    Box(Modifier.padding(top = 2.dp).size(14.dp), contentAlignment = Alignment.Center) {
                        Spinner(SpinnerSize.mini, Theme.Text.primary)
                    }
                } else {
                    Sym(
                        if (completed) "checkmark.circle.fill" else if (now) "circle.dotted.circle" else "circle",
                        IosFont.footnote,
                        if (completed) AgentStatus.Done.color else if (now) Theme.Text.primary else Theme.Text.tertiary,
                    )
                }
                T(
                    label,
                    (if (now) IosFont.footnote.semibold else IosFont.footnote).copy(
                        textDecoration = if (completed) TextDecoration.LineThrough else null,
                    ),
                    if (completed) Theme.Text.secondary else Theme.Text.primary,
                    Modifier.weight(1f),
                    align = TextAlign.Start,
                )
            }
        }
    }
}

/** The plan's steps, unfolded from its pill. */
@Composable
fun AgentPlanCard(plan: AgentPlan, working: Boolean = false) {
    Box(Modifier.fillMaxWidth().floatingChrome(RoundedCornerShape(22.dp)).padding(14.dp)) {
        AgentPlanStepsList(plan, working = working, maxHeightDp = 240)
    }
}

/** Global collapsible todo bar pinned in the Herdr chat bottom band. */
@Composable
fun AgentTodoBar(
    plan: AgentPlan,
    working: Boolean,
    expanded: Boolean,
    onToggle: () -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val headerText = when {
        plan.allDone -> me.yetone.alma.support.L10n.tr("All tasks completed")
        expanded -> me.yetone.alma.support.L10n.tr("Tasks")
        working && plan.current != null && !plan.current!!.activeForm.isNullOrEmpty() -> plan.current!!.activeForm!!
        else -> plan.nextStep?.text ?: me.yetone.alma.support.L10n.tr("Tasks")
    }
    val toggleLabel = me.yetone.alma.support.L10n.tr("Tasks, ${plan.done} of ${plan.steps.size} done")
    val hideLabel = me.yetone.alma.support.L10n.tr("Hide task list")
    val angle by animateFloatAsState(if (expanded) 180f else 0f, Motion.snappy(), label = "todo-chevron")
    Column(
        modifier
            .fillMaxWidth()
            .floatingChrome(RoundedCornerShape(18.dp))
            .animateContentSize(Motion.settleSize),
    ) {
        Row(
            Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Row(
                Modifier
                    .weight(1f)
                    .clickable(remember { MutableInteractionSource() }, null) {
                        Haptics.selection()
                        onToggle()
                    }
                    .semantics { contentDescription = toggleLabel },
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                when {
                    plan.allDone -> Sym("checkmark.circle.fill", IosFont.footnote.semibold, AgentStatus.Done.color)
                    !expanded && working && plan.current != null -> Spinner(SpinnerSize.mini, Theme.Text.primary)
                    else -> Sym("checklist", IosFont.footnote.semibold, Theme.Text.secondary)
                }
                T(
                    headerText,
                    if (plan.allDone) IosFont.footnote else IosFont.footnote.medium,
                    if (plan.allDone) Theme.Text.secondary else Theme.Text.primary,
                    Modifier.weight(1f),
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    align = TextAlign.Start,
                )
                Box(
                    Modifier
                        .background(
                            if (plan.allDone) AgentStatus.Done.color.copy(alpha = 0.14f) else Theme.Text.secondary.copy(alpha = 0.12f),
                            CircleShape,
                        )
                        .padding(horizontal = 7.dp, vertical = 2.dp),
                ) {
                    T(
                        "${plan.done}/${plan.steps.size}",
                        IosFont.caption.semibold.copy(fontFeatureSettings = "tnum"),
                        if (plan.allDone) AgentStatus.Done.color else Theme.Text.secondary,
                        maxLines = 1,
                    )
                }
                Sym("chevron.down", IosFont.caption2.semibold, Theme.Text.secondary, Modifier.rotate(angle))
            }
            Box(
                Modifier
                    .size(24.dp)
                    .clip(CircleShape)
                    .clickable(remember { MutableInteractionSource() }, null) {
                        Haptics.selection()
                        onDismiss()
                    }
                    .semantics { contentDescription = hideLabel },
                contentAlignment = Alignment.Center,
            ) {
                Sym("xmark", IosFont.caption2.semibold, Theme.Text.tertiary)
            }
        }
        if (expanded) {
            Box(Modifier.fillMaxWidth().height(0.5.dp).background(Sys.separator.copy(alpha = 0.5f)))
            AgentPlanStepsList(
                plan = plan,
                working = working,
                maxHeightDp = 220,
                modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
            )
        }
    }
}
