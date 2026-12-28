package me.yetone.alma.chat

// The desktop's ActivitySegment (activity-segment.tsx, desktop-native
// messages_activity.go), as on iOS (ActivitySegment.swift): a run of
// thinking and plain tool calls is one unit. Its header stacks one avatar
// per phase — chronological, never deduped, so the stack is the execution
// order — beside "N tools used"; it opens on a rail, the timeline of every
// step. Loud while live (the rail stays open, the header names what is
// happening now), folded to the one header row once the turn ends.

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.snap
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import me.yetone.alma.artifacts.WorkspaceRoute
import me.yetone.alma.design.Ambient
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.ambientSwing
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import me.yetone.alma.design.pressableRow
import me.yetone.alma.design.rememberAmbient
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics

data class ActivityPhase(val kind: Kind, val parts: List<Part>) {
    enum class Kind(val icon: String) {
        Thinking("brain"), Exploring("magnifyingglass"), Making("pencil"), Running("terminal"), Generic("wrench"),
    }

    val id: Int get() = parts.firstOrNull()?.index ?: 0

    val settled: Boolean
        get() = parts.isNotEmpty() && parts.all { p ->
            if (p.kind == PartKind.Reasoning) p.state != "streaming"
            else p.state in setOf("output-available", "output-error", "output-denied")
        }

    /** Seconds spent in this thinking phase, from the server's per-part stamps. */
    val thinkingSeconds: Double?
        get() = parts.mapNotNull { it.reasoningDuration }.takeIf { it.isNotEmpty() }?.sum()

    /** Present progressive while live, past tense in history. */
    fun label(live: Boolean, seconds: Double?): Pair<String, String> {
        val n = parts.size
        fun plural(n: Int, one: String, many: String) = "$n ${if (n == 1) one else many}"
        return when (kind) {
            Kind.Thinking -> when {
                live -> "Thinking" to ""
                seconds != null && seconds > 0 -> "Thought" to "for ${ReasoningText.format(seconds)}"
                else -> "Thought" to ""
            }
            Kind.Exploring -> {
                val reads = parts.count { it.toolName == "Read" }
                (if (live) "Exploring" else "Explored") to (if (reads == n) plural(n, "file", "files") else plural(n, "place", "places"))
            }
            Kind.Making -> {
                val creates = parts.count { it.toolName == "Write" }
                val edits = n - creates
                val pieces = buildList {
                    if (creates > 0) add(plural(creates, "create", "creates"))
                    if (edits > 0) add(plural(edits, "edit", "edits"))
                }
                (if (live) "Making" else "Made") to pieces.joinToString(", ")
            }
            Kind.Running -> (if (live) "Running" else "Ran") to plural(n, "command", "commands")
            Kind.Generic -> {
                val name = parts.firstOrNull()?.toolName
                if (name != null && parts.all { it.toolName == name }) {
                    val nm = ToolRowLabel.spoken(name)
                    (if (live) "Using" else "Used") to (if (n == 1) nm else "$nm ×$n")
                } else {
                    (if (live) "Working" else "Worked") to plural(n, "step", "steps")
                }
            }
        }
    }

    companion object {
        private val exploring = setOf("Read", "Glob", "Grep", "LS", "ToolSearch", "WebSearch", "WebFetch", "SearchThread", "ReadThread", "TaskList", "TaskGet")
        private val making = setOf("Edit", "Write", "MultiEdit", "NotebookEdit")
        private val running = setOf("Bash", "BashOutput", "KillShell", "run_script")

        fun kindOf(p: Part): Kind {
            if (p.kind == PartKind.Reasoning) return Kind.Thinking
            val name = p.toolName ?: ""
            return when (name) {
                in exploring -> Kind.Exploring
                in making -> Kind.Making
                in running -> Kind.Running
                else -> Kind.Generic
            }
        }

        /** Consecutive same-kind activity merges; a kind switch opens a new phase. */
        fun build(parts: List<Part>): List<ActivityPhase> {
            val out = mutableListOf<ActivityPhase>()
            for (p in parts) {
                val k = kindOf(p)
                val last = out.lastOrNull()
                if (last != null && last.kind == k) out[out.size - 1] = last.copy(parts = last.parts + p)
                else out.add(ActivityPhase(k, listOf(p)))
            }
            return out
        }

        /** The counting rule: a thinking phase is one unit, every tool call one. */
        fun units(phases: List<ActivityPhase>): Int = phases.sumOf { if (it.kind == Kind.Thinking) 1 else it.parts.size }
    }
}

/**
 * Whether a streaming message keeps its settled activity laid out until
 * the turn ends. A subagent's page turns it off: its transcript is one
 * long message, so every step it took stayed open while it ran — a wall
 * of thinking with the newest step at the bottom (Discord: tangcuyu).
 */
val LocalHoldSettledActivity = staticCompositionLocalOf { true }

private const val MAX_AVATARS = 8
/** The avatars' centre, where the rail's line runs. */
private val RAIL_X = 12.dp

/**
 * [live]: this segment is the edge of the reply still being written.
 * [holdOpen]: the message is still streaming, so the rail stays laid out
 * until the turn ends and the fold lands under a reply already being read.
 * [messageDuration]: the message-level thinking time, for a lone thinking
 * phase whose parts predate the per-part stamps.
 * [foldedWhileLive]: a bot's message in a room; its thinking stays folded
 * until tapped, even while it streams. A relay where each bot thinks in turn
 * laid every bot's thinking out one after another (yetone, room "all").
 */
@Composable
fun ActivitySegment(
    parts: List<Part>,
    live: Boolean,
    holdOpen: Boolean,
    messageDuration: Double?,
    fold: Pair<TurnFoldState, String>? = null,
    turnFold: TurnFold.Control? = null,
    foldedWhileLive: Boolean = false,
) {
    val phases = remember(parts) { ActivityPhase.build(parts) }
    // The reader's fold, null until one is made. A turn that keeps it
    // ([fold]: its state and this segment's id) can set every segment's at
    // once with its fold-all button (TurnFold).
    var ownOpen by remember { mutableStateOf<Boolean?>(null) }
    val userOpen = if (fold != null) fold.first.choices[fold.second] else ownOpen
    val instant = fold?.first?.instant == true
    var selected by remember { mutableStateOf<Part?>(null) }
    val thread = LocalThread.current
    val workspace = thread?.workspace
    val openSubagentPart = LocalOpenSubagentPart.current
    val waitsOnApproval = parts.any { it.state == "approval-requested" }
    val allThinking = phases.isNotEmpty() && phases.all { it.kind == ActivityPhase.Kind.Thinking }
    // Settings → Fold thinking keeps the running turn's activity folded
    // until it is opened, tools and all, as on desktop
    // (messages_activity.go): gated on thinking alone, the first tool call
    // laid the whole thinking out until the turn ended (Discord: Freedom, #869).
    // Settings → Tool calls has its say over a segment that called one.
    val defaults = foldDefaults().let { if (foldedWhileLive) it.copy(foldThinking = true) else it }
    // A tap folds it even live: a long run's thinking must not fill the
    // screen with no way to close it (X feedback).
    val railOpen = waitsOnApproval || (userOpen ?: defaults.opens(allThinking, live = live || (holdOpen && LocalHoldSettledActivity.current)))
    // Open for its tool calls while thinking is to stay folded: each thought
    // is its own line, and a tap has its words.
    val foldThoughts = defaults.foldThinking && defaults.tools == ToolExpand.Always && !allThinking
    var thoughts by remember { mutableStateOf(emptyMap<Int, Boolean>()) }
    fun seconds(phase: ActivityPhase): Double? =
        phase.thinkingSeconds ?: if (phases.count { it.kind == ActivityPhase.Kind.Thinking } == 1) messageDuration else null

    /** A finished Write/Edit whose file the panel knows about opens its diff there. */
    fun open(p: Part) {
        Haptics.selection()
        val path = p.input["file_path"]?.string ?: p.input["path"]?.string
        val route = if ((p.toolName ?: "") in listOf("Write", "Edit", "MultiEdit") && p.state == "output-available" && path != null) {
            workspace?.routeForWrite(path)
        } else null
        if (route != null && workspace != null) {
            workspace.openRequest = route
        } else if (SubagentCall.isSubagent(p) && openSubagentPart != null) {
            openSubagentPart(p.id)
        } else {
            selected = p
        }
    }

    Column(Modifier.fillMaxWidth()) {
        // Header: the avatar stack and what the run did (or is doing).
        val chevron by animateFloatAsState(if (railOpen) 180f else 0f, if (instant) snap() else Motion.spring(0.22, 1.0), label = "activity-chevron")
        Row(Modifier.fillMaxWidth().height(32.dp), verticalAlignment = Alignment.CenterVertically) {
            Row(
                Modifier.weight(1f).fillMaxHeight().pressable(scale = 1f, dim = 0.6f) {
                    Haptics.selection()
                    if (fold != null) {
                        fold.first.set(fold.second, !railOpen)
                    } else {
                        ownOpen = !railOpen
                    }
                },
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                ActivityAvatars(phases, live)
                val last = phases.lastOrNull()
                when {
                    live && last != null -> {
                        val (verb, rest) = last.label(live = last.kind == ActivityPhase.Kind.Thinking || !last.settled, seconds = seconds(last))
                        ActivityLabel(verb, rest, Modifier.shimmer(true))
                    }
                    allThinking && phases.isNotEmpty() -> {
                        val (verb, rest) = phases.first().label(live = false, seconds = seconds(phases.first()))
                        ActivityLabel(verb, rest)
                    }
                    else -> {
                        val aiSummary = ToolGroupSummaryStore.summary(ToolGroupSummaries.almaKey(parts))
                        if (!aiSummary.isNullOrEmpty()) {
                            ActivityLabel(aiSummary, "", Modifier.weight(1f, fill = false))
                        } else {
                            val n = ActivityPhase.units(phases)
                            ActivityLabel(if (n == 1) "1 tool used" else "$n tools used", "", Modifier.weight(1f, fill = false))
                        }
                    }
                }
                Sym("chevron.down", IosFont.caption2.semibold, Sys.tertiaryLabel, Modifier.rotate(chevron))
            }
            // The turn's fold-all button: its own tap, outside the header's.
            if (turnFold != null) TurnFoldButton(turnFold, Modifier.offset(x = 8.dp))
        }
        AnimatedVisibility(
            railOpen,
            enter = if (instant) EnterTransition.None else fadeIn(Motion.spring(0.22, 1.0)) + expandVertically(Motion.spring(0.22, 1.0)),
            exit = if (instant) ExitTransition.None else fadeOut(Motion.spring(0.22, 1.0)) + shrinkVertically(Motion.spring(0.22, 1.0)),
        ) {
            val line = Theme.Personal.hairline
            // A stacked avatar carries its 2dp ring inside its layout, so its centre sits 2dp further in.
            val lineX = RAIL_X + if (phases.size > 1) 2.dp else 0.dp
            Column(
                Modifier.fillMaxWidth()
                    .drawBehind {
                        val x = lineX.toPx()
                        drawLine(line, Offset(x, 0f), Offset(x, size.height), strokeWidth = 1.dp.toPx())
                    }
                    .padding(start = RAIL_X + 16.dp, top = 6.dp, bottom = 4.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                phases.forEachIndexed { i, phase ->
                    androidx.compose.runtime.key(phase.id) {
                        if (phase.kind == ActivityPhase.Kind.Thinking) {
                            val liveEdge = live && i == phases.size - 1
                            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                val open = !foldThoughts || thoughts[phase.id] == true
                                if (foldThoughts) {
                                    val (verb, rest) = phase.label(live = liveEdge, seconds = seconds(phase))
                                    Row(
                                        Modifier.pressable(scale = 1f, dim = 0.6f) {
                                            Haptics.selection()
                                            thoughts = thoughts + (phase.id to !open)
                                        }.padding(vertical = 4.dp),
                                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        ActivityLabel(verb, rest, emphasis = 0.85f)
                                        Sym("chevron.down", IosFont.caption2.semibold, Sys.tertiaryLabel, Modifier.rotate(if (open) 180f else 0f))
                                    }
                                } else if (!allThinking && !liveEdge) {
                                    val (verb, rest) = phase.label(live = false, seconds = seconds(phase))
                                    ActivityLabel(verb, rest, emphasis = 0.85f)
                                }
                                val text = if (open) ReasoningText.joined(phase.parts.map { it.text }) else ""
                                if (text.isNotEmpty()) {
                                    LiveThinking(text, liveEdge && phase.parts.any { it.state == "streaming" }, IosFont.subheadline, Theme.Text.secondary)
                                }
                            }
                        } else {
                            Column {
                                phase.parts.forEach { p ->
                                    androidx.compose.runtime.key(p.id) {
                                        Box(Modifier.pressableRow { open(p) }) { ActivityToolRow(p) }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
    selected?.let { p ->
        // A delegated agent opens on its own work, not the Task call's JSON.
        val threadId = p.threadIdHint ?: thread?.threadId
        if (SubagentCall.isSubagent(p) && threadId != null) {
            SubagentSheet(p, threadId) { selected = null }
        } else {
            ToolDetailSheet(p) { selected = null }
        }
    }
}

@Composable
private fun ActivityLabel(verb: String, rest: String, modifier: Modifier = Modifier, emphasis: Float = 1f) {
    Row(modifier, horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
        T(verb, IosFont.subheadline.medium, Theme.Text.primary.copy(alpha = emphasis), maxLines = 1, overflow = TextOverflow.Ellipsis)
        if (rest.isNotEmpty()) T(rest, IosFont.subheadline, Theme.Text.secondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

/**
 * One avatar per phase, overlapping; a long run keeps the newest few and
 * folds the rest into a "+N" chip, so the header stays one line.
 */
@Composable
private fun ActivityAvatars(phases: List<ActivityPhase>, live: Boolean) {
    val hidden = maxOf(0, phases.size - MAX_AVATARS)
    val shown = phases.drop(hidden)
    val stacked = phases.size > 1
    val page = Theme.Personal.page
    val bg = Theme.Personal.chip
    val border = Theme.Personal.hairline
    Row(horizontalArrangement = Arrangement.spacedBy(if (stacked) (-7).dp else 4.dp), verticalAlignment = Alignment.CenterVertically) {
        if (hidden > 0) {
            Box(
                Modifier.background(page, CircleShape).padding(2.dp)
                    .height(24.dp).background(bg, CircleShape).border(1.dp, border, CircleShape).padding(start = 7.dp, end = 14.dp),
                contentAlignment = Alignment.Center,
            ) { T("+$hidden", IosFont.caption2.semibold, Theme.Text.secondary, maxLines = 1) }
        }
        shown.forEachIndexed { i, phase ->
            val alive = live && i == shown.size - 1
            Box(
                Modifier
                    // The ring that cuts each avatar out of the one beneath it.
                    .background(page, CircleShape).padding(if (stacked) 2.dp else 0.dp)
                    .size(24.dp)
                    .background(if (alive) Theme.Personal.mascotDisc else bg, CircleShape)
                    .border(1.dp, if (alive) Theme.Text.secondary.copy(alpha = 0.6f) else border, CircleShape),
                contentAlignment = Alignment.Center,
            ) {
                Sym(phase.kind.icon, 12.dp, if (alive) Theme.Text.primary else Theme.Text.secondary)
            }
        }
    }
}

/**
 * One terse rail row per tool call (the desktop's rowForToolPart): a verb,
 * what it acted on, and for edits the diffstat. A dot while it runs, a mark
 * when it failed or waits on the user's OK.
 */
@Composable
fun ActivityToolRow(part: Part) {
    val failed = part.state == "output-error" || part.state == "output-denied"
    val running = part.state == null || part.state == "input-streaming" || part.state == "input-available"
    val label = ToolRowLabel.from(part)
    Row(
        Modifier.fillMaxWidth().padding(vertical = 5.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        when {
            part.state == "approval-requested" -> Sym("hand.raised.fill", IosFont.caption2, Theme.Status.waiting)
            failed -> Sym("xmark.circle", IosFont.caption2, Theme.Text.destructive)
            running -> {
                // Visual effects off (or Remove animations): the dot holds still.
                val plain = me.yetone.alma.design.plainEffects
                val at = rememberAmbient(Ambient.Fade, running = !plain)
                // Read where it is drawn: read here, it recomposed the row
                // every frame for as long as the tool ran.
                Box(Modifier.size(6.dp).graphicsLayer { alpha = 1f - 0.65f * ambientSwing(at.longValue, 900) }.background(Theme.Status.waiting.copy(alpha = 0.8f), CircleShape))
            }
        }
        T(if (running) liveVerb(label.verb) else label.verb, IosFont.subheadline.medium, if (failed) Theme.Text.destructive else Theme.Text.primary.copy(alpha = 0.85f), maxLines = 1)
        if (label.`object`.isNotEmpty()) {
            T(
                label.`object`, IosFont.subheadline, Theme.Text.secondary, Modifier.weight(1f, fill = false), maxLines = 1,
                overflow = if (label.mono) TextOverflow.MiddleEllipsis else TextOverflow.Ellipsis,
            )
        }
        if (label.plus != null || label.minus != null) {
            Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                label.plus?.takeIf { it > 0 }?.let { T("+$it", IosFont.caption, Theme.accent) }
                label.minus?.takeIf { it > 0 }?.let { T("-$it", IosFont.caption, Theme.Text.destructive) }
            }
        }
    }
}

/**
 * The one step a running turn is on, as its segment's live edge names it:
 * "Thinking", or the rail row of the call under way. For a conversation
 * that keeps its work out of view (Alma's own), so a long turn still says
 * what it is doing.
 */
@Composable
fun ActivityLiveStep(part: Part, modifier: Modifier = Modifier) {
    if (part.kind == PartKind.Reasoning) {
        Row(
            modifier.fillMaxWidth().padding(vertical = 5.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Sym(ActivityPhase.Kind.Thinking.icon, 12.dp, Theme.Text.secondary)
            ActivityLabel("Thinking", "", Modifier.shimmer(true))
        }
    } else {
        Box(modifier) { ActivityToolRow(part) }
    }
}

/** A call still under way reads in the present: "Running", not "Ran". */
internal fun liveVerb(verb: String): String = when (verb) {
    "Read" -> "Reading"
    "Globbed" -> "Globbing"
    "Searched" -> "Searching"
    "Searched web" -> "Searching web"
    "Fetched" -> "Fetching"
    "Edited" -> "Editing"
    "Wrote" -> "Writing"
    "Ran" -> "Running"
    "Checked" -> "Checking"
    "Killed" -> "Killing"
    "Used skill" -> "Using skill"
    "Updated" -> "Updating"
    else -> verb
}
