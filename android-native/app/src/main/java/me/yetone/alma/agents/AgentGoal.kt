// A herdr chat's goal (`/goal`) and loop (`/loop`), as its agent keeps them
// (GET /api/herdr/ongoing): the chip under the chat's title, the sheet it
// opens, the editor that sends the agent's own commands, and the small mark
// on the chat's row in the agents list. Alma keeps no state of its own here:
// what shows is what the agent wrote down, so a `/goal` typed in the terminal
// lights the chip the same way.

package me.yetone.alma.agents

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.Ambient
import me.yetone.alma.design.IosAlert
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosSheet
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.NavBar
import me.yetone.alma.design.NavTextButton
import me.yetone.alma.design.NavTitle
import me.yetone.alma.design.SegmentedPicker
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.ambientSwing
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.iosBottomSafeArea
import me.yetone.alma.design.medium
import me.yetone.alma.design.monospaced
import me.yetone.alma.design.pressable
import me.yetone.alma.design.rememberAmbient
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter

// MARK: - What the computer says

/** One of the agent's checks of a goal: whether it was met, and why. */
data class HerdrGoalCheck(val at: Long, val met: Boolean, val reason: String) {
    companion object {
        fun from(j: JsonValue?): HerdrGoalCheck? {
            if (j == null || j.obj == null) return null
            return HerdrGoalCheck(j["at"]?.long ?: 0L, j["met"]?.bool ?: false, j["reason"]?.string ?: "")
        }
    }
}

/** A chat's goal: Claude Code's (`active`, `met`, `failed`, with its checks)
 *  or Codex's (six states, with a token budget). */
data class HerdrGoal(
    val objective: String,
    val status: String,
    val since: Long,
    val at: Long,
    val checks: Int = 0,
    val last: HerdrGoalCheck? = null,
    val earlier: List<HerdrGoalCheck> = emptyList(),
    val tokenBudget: Long? = null,
    val tokensUsed: Long? = null,
    val timeUsedSeconds: Long? = null,
) {
    /** Reached: Claude's `met`, Codex's `complete`. */
    val met: Boolean get() = status == "met" || status == "complete"
    val failed: Boolean get() = status == "failed"
    val done: Boolean get() = met || failed
    /** Stopped short and waiting on someone: the one amber state. */
    val held: Boolean get() = status in HELD
    val active: Boolean get() = status == "active"

    companion object {
        val HELD = setOf("paused", "blocked", "usage_limited", "budget_limited")

        fun from(j: JsonValue?): HerdrGoal? {
            if (j == null || j.obj == null) return null
            val objective = j["objective"]?.string ?: return null
            return HerdrGoal(
                objective = objective,
                status = j["status"]?.string ?: "active",
                since = j["since"]?.long ?: 0L,
                at = j["at"]?.long ?: 0L,
                checks = j["checks"]?.int ?: 0,
                last = HerdrGoalCheck.from(j["last"]),
                earlier = j["earlier"]?.array.orEmpty().mapNotNull { HerdrGoalCheck.from(it) },
                tokenBudget = j["tokenBudget"]?.long,
                tokensUsed = j["tokensUsed"]?.long,
                timeUsedSeconds = j["timeUsedSeconds"]?.long,
            )
        }
    }
}

/** A chat's `/loop`: a wakeup every so often, or a cron schedule. */
data class HerdrLoop(
    val prompt: String,
    val every: Long? = null,
    val cron: String? = null,
    val next: Long? = null,
    val runs: Int = 0,
    val since: Long = 0L,
    val last: Long? = null,
) {
    companion object {
        fun from(j: JsonValue?): HerdrLoop? {
            if (j == null || j.obj == null) return null
            return HerdrLoop(
                prompt = j["prompt"]?.string ?: "",
                every = j["every"]?.long,
                cron = j["cron"]?.string?.takeIf { it.isNotBlank() },
                next = j["next"]?.long,
                runs = j["runs"]?.int ?: 0,
                since = j["since"]?.long ?: 0L,
                last = j["last"]?.long,
            )
        }
    }
}

/** What a chat keeps going on: its goal, its loop, or both. */
data class HerdrGoalLoop(val goal: HerdrGoal? = null, val loop: HerdrLoop? = null) {
    companion object {
        /** Null when neither is there: nothing to show. */
        fun from(j: JsonValue?): HerdrGoalLoop? {
            val d = HerdrGoalLoop(HerdrGoal.from(j?.get("goal")), HerdrLoop.from(j?.get("loop")))
            return if (d.goal == null && d.loop == null) null else d
        }

        /** The answer's `ongoing` map, by pane id; null when it isn't one. */
        fun map(json: JsonValue?): Map<String, HerdrGoalLoop>? {
            val m = json?.get("ongoing")?.obj ?: return null
            return m.mapNotNull { (k, v) -> from(v)?.let { k to it } }.toMap()
        }
    }
}

// MARK: - What the actions send

/** The lines a chat's agent takes for its goal and loop, typed for it as
 *  the composer sends a prompt. Claude Code has goals and loops but no
 *  pause; Codex has goals it can pause, and no loop. */
object GoalLoopCommands {
    enum class Agent(val raw: String, val title: String) { Claude("claude", "Claude"), Codex("codex", "Codex") }

    /** The agents with a goal (and for Claude, a loop) to set; null for the rest. */
    fun agent(raw: String?): Agent? = Agent.entries.firstOrNull { it.raw == raw }

    fun setGoal(condition: String) = "/goal ${condition.trim()}"
    const val CLEAR_GOAL = "/goal clear"
    const val PAUSE_GOAL = "/goal pause"
    const val RESUME_GOAL = "/goal resume"
    const val STOP_LOOP = "Stop the loop: don't schedule another wakeup, and delete the cron jobs you created for it."

    fun startLoop(prompt: String, pace: LoopPace) =
        pace.arg?.let { "/loop $it ${prompt.trim()}" } ?: "/loop ${prompt.trim()}"
}

/** A new loop's rhythm: three intervals, or the agent's own pace. */
enum class LoopPace(val arg: String?, val title: String) {
    TenMinutes("10m", "10m"), HalfHour("30m", "30m"), Hour("1h", "1h"), SelfPaced(null, "Self-paced");
}

// MARK: - Words

/** The chip's and the sheet's words: pure, so tests can read them. */
object GoalLoopText {
    /** "32m", "1h 12m", "3d": how long, to the minute. */
    fun span(ms: Long): String {
        val m = (ms.coerceAtLeast(0) / 60_000)
        if (m < 60) return "${m}m"
        val h = m / 60
        if (h < 24) return if (m % 60 == 0L) "${h}h" else "${h}h ${m % 60}m"
        return "${h / 24}d"
    }

    /** A loop's interval: "30m", "1h", "45s". */
    fun interval(seconds: Long): String = when {
        seconds < 60 -> "${seconds}s"
        seconds % 3600 == 0L -> "${seconds / 3600}h"
        seconds >= 3600 -> "${seconds / 3600}h ${(seconds % 3600) / 60}m"
        else -> "${seconds / 60}m"
    }

    /** The goal's word on the chip, English (`T` translates it). */
    fun goalWord(goal: HerdrGoal): String = when {
        goal.met -> "Goal met"
        goal.failed -> "Goal failed"
        goal.status == "paused" -> "Paused"
        goal.status == "budget_limited" -> "Budget used up"
        goal.status == "usage_limited" -> "Usage limit"
        goal.status == "blocked" -> "Blocked"
        else -> "Goal"
    }

    /** The elapsed time beside an active goal's word; none once it's settled. */
    fun goalElapsed(goal: HerdrGoal, now: Long): String? =
        if (goal.active && goal.since > 0) span(now - goal.since) else null

    /** A loop on the chip: its next run's time, else its interval. */
    fun loopWord(loop: HerdrLoop, clock: (Long) -> String): String = when {
        loop.next != null -> clock(loop.next)
        loop.every != null -> "Every ${interval(loop.every)}"
        else -> "Loop"
    }

    // The sheet's lines are lists of parts, each its own English phrase:
    // [line] translates each and joins them with " · ", so a phrase's
    // translation never swallows the next one's.

    /** The sheet's goal header: "Working · 32m", "Met · took 47m", "Paused". */
    fun goalState(goal: HerdrGoal, now: Long): List<String> = when {
        goal.active -> listOf("Working", span(now - goal.since))
        goal.met -> if (goal.at > goal.since && goal.since > 0) listOf("Met", "took " + span(goal.at - goal.since)) else listOf("Met")
        goal.failed -> listOf("Failed")
        else -> listOf(goalWord(goal))
    }

    /** "Set 14:02 · 3 checks". */
    fun goalSet(goal: HerdrGoal, clock: (Long) -> String, lang: String = L10n.lang): List<String> {
        val t = clock(goal.since)
        val set = when (lang) { "zh" -> L10n.zh("$t 设定"); "ko" -> "$t 설정"; else -> "Set $t" }
        return when (goal.checks) {
            0 -> listOf(set)
            1 -> listOf(set, "1 check")
            else -> listOf(set, "${goal.checks} checks")
        }
    }

    /** "182k of 500k tokens", for a Codex goal with a budget. */
    fun tokens(used: Long, budget: Long?): String =
        if (budget != null && budget > 0) "${count(used)} of ${count(budget)} tokens" else "${count(used)} tokens"

    fun count(n: Long): String = when {
        n >= 1_000_000 -> String.format(java.util.Locale.ROOT, "%.1fM", n / 1_000_000.0).replace(".0M", "M")
        n >= 1_000 -> "${n / 1_000}k"
        else -> "$n"
    }

    /** "Every 30m · next in 9m", or the cron line. */
    fun loopRhythm(loop: HerdrLoop, now: Long): List<String> {
        val rhythm = when {
            loop.every != null -> "Every ${interval(loop.every)}"
            loop.cron != null -> loop.cron
            else -> "Self-paced"
        }
        val next = loop.next ?: return listOf(rhythm)
        val left = next - now
        return listOf(rhythm, if (left <= 60_000) "next soon" else "next in ${span(left)}")
    }

    /** "Run 4 · since 13:10". */
    fun loopRuns(loop: HerdrLoop, clock: (Long) -> String, lang: String = L10n.lang): List<String> {
        val since = if (loop.since > 0) "since " + clock(loop.since) else null
        if (loop.runs <= 0) return listOfNotNull(since?.replaceFirstChar { it.uppercase() })
        return listOfNotNull(when (lang) { "zh" -> "第 ${loop.runs} 次"; "ko" -> "${loop.runs}번째 실행"; else -> "Run ${loop.runs}" }, since)
    }

    /** Parts, each translated, joined with " · ". */
    fun line(parts: List<String>): String = parts.joinToString(" · ") { L10n.tr(it) }
}

/** A time of day the way the phone tells it: 14:40, or 2:40 PM. */
@Composable
private fun rememberClock(): (Long) -> String {
    val hour24 = android.text.format.DateFormat.is24HourFormat(LocalContext.current)
    val locale = uiLocale()
    return remember(hour24, locale) {
        val f = DateTimeFormatter.ofPattern(if (hour24) "H:mm" else "h:mm a", locale)
        val zone = ZoneId.systemDefault();
        { ms: Long -> f.format(Instant.ofEpochMilli(ms).atZone(zone)) }
    }
}

/** The computer's clock, ticking every 30 seconds: elapsed times and
 *  countdowns move by the minute, never by the second. */
@Composable
private fun rememberComputerNow(skew: Long): Long {
    val now by produceState(System.currentTimeMillis()) {
        while (true) {
            delay(30_000)
            value = System.currentTimeMillis()
        }
    }
    return now + skew
}

/** Paused, out of budget, blocked: the one amber. */
@Composable
private fun heldTint(): Color = Theme.Personal.ochre

// MARK: - The chip

/**
 * Under the chat's title, only while there's something: `◎ Goal · 32m`,
 * `◎ Goal met`, `⏸ Paused` (amber), `↻ 14:40`, or a goal and a loop
 * together, a hairline between them. A tap opens the sheet.
 */
@Composable
fun GoalLoopChip(detail: HerdrGoalLoop, skew: Long = 0L, modifier: Modifier = Modifier, onClick: () -> Unit) {
    val now = rememberComputerNow(skew)
    val clock = rememberClock()
    // The computer's times, on the phone's clock.
    val local: (Long) -> String = { clock(it - skew) }
    val label = buildList {
        detail.goal?.let { g -> add(L10n.tr(GoalLoopText.goalWord(g)) + (GoalLoopText.goalElapsed(g, now)?.let { " $it" } ?: "")) }
        detail.loop?.let { add(L10n.tr(GoalLoopText.loopWord(it, local))) }
    }.joinToString(", ")
    Row(
        modifier
            .height(28.dp)
            .floatingChrome(CircleShape)
            .pressable { Haptics.selection(); onClick() }
            .semantics { contentDescription = label; role = Role.Button }
            .padding(horizontal = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        val goal = detail.goal
        if (goal != null) {
            val tint = if (goal.held) heldTint() else Theme.Text.primary
            Sym(if (goal.held) "pause.fill" else "target", 10.dp, tint)
            T(GoalLoopText.goalWord(goal), IosFont.caption.medium, tint, maxLines = 1)
            GoalLoopText.goalElapsed(goal, now)?.let { elapsed ->
                BreathingDot()
                T(elapsed, IosFont.caption.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1)
            }
        }
        val loop = detail.loop
        if (loop != null) {
            if (goal != null) Box(Modifier.padding(horizontal = 2.dp).width(1.dp).height(12.dp).background(Theme.Surface.separator))
            Sym("arrow.triangle.2.circlepath", 10.dp, Theme.Text.secondary)
            T(GoalLoopText.loopWord(loop, local), IosFont.caption.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1)
        }
    }
}

/** A goal at work: its dot breathes, once every 2.4 s. Still with Remove
 *  animations on. */
@Composable
private fun BreathingDot() {
    val reduce = LocalReduceMotion.current
    val at = rememberAmbient(Ambient.Fade, running = !reduce)
    Box(Modifier.size(5.dp).graphicsLayer { alpha = if (reduce) 0.6f else 0.35f + 0.4f * ambientSwing(at.longValue, 1200) }.clip(CircleShape).background(Theme.Text.primary))
}

/** The small mark on a chat's row in the agents list: `◎` for a goal,
 *  `↻ 14:40` for a loop waiting on its next run, an amber `⏸` for one held. */
@Composable
fun GoalLoopRowMark(detail: HerdrGoalLoop, skew: Long = 0L) {
    val clock = rememberClock()
    val goal = detail.goal
    val loop = detail.loop
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
        when {
            goal?.held == true -> Sym("pause.fill", IosFont.caption2, heldTint(), contentDescription = L10n.tr(GoalLoopText.goalWord(goal)))
            goal != null && !goal.done -> Sym("target", IosFont.caption2, Theme.Text.secondary, contentDescription = L10n.tr("Goal"))
        }
        if (loop != null) {
            Row(
                Modifier.semantics { contentDescription = L10n.tr("Loop") },
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Sym("arrow.triangle.2.circlepath", IosFont.caption2, Theme.Text.secondary)
                loop.next?.let { T(clock(it - skew), IosFont.caption2.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1) }
            }
        }
    }
}

/** Whether a row has anything to mark: a settled goal alone shows nothing. */
fun HerdrGoalLoop.marksRow(): Boolean = loop != null || (goal != null && !goal.done)

// MARK: - The sheet

/**
 * The chip's sheet: the goal (its words, when it was set, the latest check
 * and why, the ones before) and the loop (what it runs, how often, how many
 * times), each with its actions. Where there's none, a quiet row starts one.
 */
@Composable
fun GoalLoopSheet(
    detail: HerdrGoalLoop?,
    agent: String?,
    /** The agent is at work: Run now waits for it. */
    working: Boolean,
    skew: Long = 0L,
    onDismiss: () -> Unit,
    /** Sends a line to the chat's agent. */
    send: (String) -> Unit,
    /** Opens the editor: the goal's words to start from, or the loop tab. */
    edit: (GoalEditorMode, String) -> Unit,
) {
    IosSheet(onDismiss, background = Theme.Surface.grouped, medium = true) {
        GoalLoopSheetBody(detail, agent, working, skew, send, edit)
    }
}

@Composable
internal fun GoalLoopSheetBody(
    detail: HerdrGoalLoop?,
    agent: String?,
    working: Boolean,
    skew: Long,
    send: (String) -> Unit,
    edit: (GoalEditorMode, String) -> Unit,
) {
    val kind = GoalLoopCommands.agent(agent)
    val now = rememberComputerNow(skew)
    val clock = rememberClock()
    val local: (Long) -> String = { clock(it - skew) }
    Column(
        Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp).padding(top = 14.dp).iosBottomSafeArea(),
    ) {
        val goal = detail?.goal
        if (goal != null) {
            GoalSection(goal, kind, now, local, send, edit)
        } else if (kind != null) {
            StartRow("target", "Set a goal…") { edit(GoalEditorMode.Goal, "") }
        }
        val loop = detail?.loop
        if ((goal != null || kind != null) && (loop != null || kind == GoalLoopCommands.Agent.Claude)) {
            Box(Modifier.padding(vertical = 14.dp).fillMaxWidth().height(1.dp).background(Theme.Surface.separator))
        }
        if (loop != null) {
            LoopSection(loop, working, now, local, send)
        } else if (kind == GoalLoopCommands.Agent.Claude) {
            StartRow("arrow.triangle.2.circlepath", "Start a loop…") { edit(GoalEditorMode.Loop, "") }
        }
        Spacer(Modifier.height(12.dp))
    }
}

@Composable
private fun SectionHead(symbol: String, title: String, tint: Color = Theme.Text.primary, trailing: @Composable () -> Unit = {}) {
    Row(Modifier.fillMaxWidth().padding(bottom = 10.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
        Sym(symbol, 15.dp, tint)
        T(title, IosFont.headline, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
        trailing()
    }
}

@Composable
private fun GoalSection(
    goal: HerdrGoal,
    kind: GoalLoopCommands.Agent?,
    now: Long,
    clock: (Long) -> String,
    send: (String) -> Unit,
    edit: (GoalEditorMode, String) -> Unit,
) {
    val held = goal.held
    SectionHead(
        if (held) "pause.fill" else "target",
        if (kind == GoalLoopCommands.Agent.Codex) L10n.tr("Goal") + " · Codex" else "Goal",
        if (held) heldTint() else Theme.Text.primary,
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
            if (goal.active) BreathingDot()
            T(GoalLoopText.line(GoalLoopText.goalState(goal, now)), IosFont.footnote.copy(fontFeatureSettings = "tnum"), if (held) heldTint() else Theme.Text.secondary, maxLines = 1)
        }
    }
    // The goal's own words, whole.
    androidx.compose.material3.Text(goal.objective, color = Theme.Text.primary, style = IosFont.body)
    Spacer(Modifier.height(6.dp))
    if (goal.tokensUsed != null) {
        TokenMeter(goal)
    } else if (goal.since > 0) {
        T(GoalLoopText.line(GoalLoopText.goalSet(goal, clock)), IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1)
    }
    goal.last?.let { last ->
        Spacer(Modifier.height(10.dp))
        CheckCard(last, if (goal.done) "Final check" else "Last check", clock)
    }
    if (goal.earlier.isNotEmpty()) EarlierChecks(goal.earlier, clock)
    Spacer(Modifier.height(12.dp))
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        if (kind != null) OutlineButton("Edit", "pencil") { edit(GoalEditorMode.Goal, goal.objective) }
        if (kind == GoalLoopCommands.Agent.Codex && !goal.done) {
            if (held) OutlineButton("Resume", "play.fill") { send(GoalLoopCommands.RESUME_GOAL) }
            else OutlineButton("Pause", "pause.fill") { send(GoalLoopCommands.PAUSE_GOAL) }
        }
        Spacer(Modifier.weight(1f))
        QuietButton("Clear goal") { send(GoalLoopCommands.CLEAR_GOAL) }
    }
}

/** Codex's budget: a thin bar of the tokens used, and the time taken. */
@Composable
private fun TokenMeter(goal: HerdrGoal) {
    val used = goal.tokensUsed ?: return
    val budget = goal.tokenBudget
    if (budget != null && budget > 0) {
        val f = (used.toFloat() / budget).coerceIn(0f, 1f)
        Box(Modifier.padding(vertical = 4.dp).fillMaxWidth().height(3.dp).clip(CircleShape).background(Theme.Surface.separator)) {
            Box(Modifier.fillMaxWidth(f).height(3.dp).clip(CircleShape).background(if (goal.held) heldTint() else Theme.Text.secondary))
        }
    }
    val parts = listOfNotNull(
        L10n.tr(GoalLoopText.tokens(used, budget)),
        goal.timeUsedSeconds?.takeIf { it > 0 }?.let { GoalLoopText.span(it * 1000) },
    )
    T(parts.joinToString(" · "), IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1)
}

/** The latest check: met or not, when, and the agent's reason, three
 *  lines of it until tapped. */
@Composable
private fun CheckCard(check: HerdrGoalCheck, title: String, clock: (Long) -> String) {
    var open by remember(check) { mutableStateOf(false) }
    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(Theme.Surface.cell)
            .then(if (check.reason.isNotEmpty()) Modifier.pressable(scale = 1f) { open = !open } else Modifier)
            .padding(horizontal = 12.dp, vertical = 10.dp)
            .animateContentSize(),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
            Sym(if (check.met) "checkmark" else "xmark", 10.dp, Theme.Text.secondary)
            T(L10n.tr(title) + (if (check.at > 0) " · " + clock(check.at) else ""), IosFont.footnote, Theme.Text.secondary, maxLines = 1)
        }
        if (check.reason.isNotEmpty()) {
            androidx.compose.material3.Text(
                check.reason, color = Theme.Text.primary, style = IosFont.subheadline,
                maxLines = if (open) Int.MAX_VALUE else 3, overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

/** The checks before the latest, folded; one line each once opened. */
@Composable
private fun EarlierChecks(checks: List<HerdrGoalCheck>, clock: (Long) -> String) {
    var open by remember { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().animateContentSize()) {
        Row(
            Modifier.fillMaxWidth().pressable(scale = 1f) { open = !open }.padding(top = 10.dp, bottom = 4.dp),
            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            T(if (checks.size == 1) "1 earlier check" else "${checks.size} earlier checks", IosFont.footnote, Theme.Text.secondary, maxLines = 1)
            Sym(if (open) "chevron.up" else "chevron.down", 8.dp, Theme.Text.tertiary)
        }
        if (open) {
            for (c in checks) {
                Row(Modifier.fillMaxWidth().padding(vertical = 3.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    Sym(if (c.met) "checkmark" else "xmark", 9.dp, Theme.Text.tertiary)
                    if (c.at > 0) T(clock(c.at), IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.tertiary, maxLines = 1)
                    androidx.compose.material3.Text(
                        c.reason.lineSequence().firstOrNull { it.isNotBlank() } ?: "",
                        Modifier.weight(1f), color = Theme.Text.secondary, style = IosFont.footnote, maxLines = 1, overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
    }
}

@Composable
private fun LoopSection(loop: HerdrLoop, working: Boolean, now: Long, clock: (Long) -> String, send: (String) -> Unit) {
    SectionHead("arrow.triangle.2.circlepath", "Loop") {
        T(GoalLoopText.line(GoalLoopText.loopRhythm(loop, now)), IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1)
    }
    if (loop.prompt.isNotEmpty()) {
        androidx.compose.material3.Text(
            loop.prompt,
            Modifier.fillMaxWidth().clip(RoundedCornerShape(10.dp)).background(Theme.Surface.cell).padding(horizontal = 12.dp, vertical = 9.dp),
            color = Theme.Text.primary, style = IosFont.subheadline.monospaced, maxLines = 6, overflow = TextOverflow.Ellipsis,
        )
    }
    GoalLoopText.loopRuns(loop, clock).takeIf { it.isNotEmpty() }?.let { GoalLoopText.line(it) }?.let {
        Spacer(Modifier.height(6.dp))
        T(it, IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1)
    }
    Spacer(Modifier.height(12.dp))
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        // The loop's own task, once: never `/loop …` again.
        val task = loop.prompt.takeIf { it.isNotBlank() }
        if (task != null) OutlineButton("Run now", "play.fill", enabled = !working) { send(task) }
        Spacer(Modifier.weight(1f))
        QuietButton("Stop loop") { send(GoalLoopCommands.STOP_LOOP) }
    }
}

/** "Set a goal…", "Start a loop…": a quiet row where there's none. */
@Composable
private fun StartRow(symbol: String, title: String, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().heightIn(min = 44.dp).pressable(scale = 1f) { Haptics.selection(); onClick() },
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Sym(symbol, 14.dp, Theme.Text.secondary)
        T(title, IosFont.body, Theme.Text.secondary, maxLines = 1)
    }
}

@Composable
private fun OutlineButton(title: String, symbol: String, enabled: Boolean = true, onClick: () -> Unit) {
    val ink = if (enabled) Theme.Text.primary else Sys.tertiaryLabel
    Row(
        Modifier.height(34.dp).clip(RoundedCornerShape(9.dp)).border(1.dp, Theme.Surface.separator, RoundedCornerShape(9.dp))
            .pressable(enabled, scale = 0.97f) { Haptics.selection(); onClick() }
            .padding(horizontal = 12.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Sym(symbol, 11.dp, ink)
        T(title, IosFont.subheadline.medium, ink, maxLines = 1)
    }
}

@Composable
private fun QuietButton(title: String, onClick: () -> Unit) {
    Box(
        Modifier.height(34.dp).pressable(scale = 0.97f) { Haptics.selection(); onClick() }.padding(horizontal = 6.dp),
        contentAlignment = Alignment.Center,
    ) { T(title, IosFont.subheadline, Theme.Text.secondary, maxLines = 1) }
}

// MARK: - The editor

enum class GoalEditorMode(val title: String) { Goal("Goal"), Loop("Loop") }

/**
 * "Goal or loop…": a goal's condition, or a loop's task and rhythm, sent as
 * the agent's own `/goal` or `/loop`. The line it sends shows under the
 * field. Loop is Claude Code's only.
 */
@Composable
fun GoalLoopEditor(
    agent: String?,
    mode: GoalEditorMode,
    text: String,
    onDismiss: () -> Unit,
    send: (String) -> Unit,
) {
    IosSheet(onDismiss, background = Theme.Surface.grouped, medium = true) {
        val kind = GoalLoopCommands.agent(agent)
        var tab by remember { mutableStateOf(if (kind == GoalLoopCommands.Agent.Claude) mode else GoalEditorMode.Goal) }
        var goalText by remember { mutableStateOf(if (mode == GoalEditorMode.Goal) text else "") }
        var loopText by remember { mutableStateOf(if (mode == GoalEditorMode.Loop) text else "") }
        var pace by remember { mutableStateOf(LoopPace.HalfHour) }
        val body = if (tab == GoalEditorMode.Goal) goalText else loopText
        val line = if (tab == GoalEditorMode.Goal) GoalLoopCommands.setGoal(body) else GoalLoopCommands.startLoop(body, pace)
        val ready = body.isNotBlank()
        NavBar(
            title = { NavTitle(if (kind == GoalLoopCommands.Agent.Claude) "Goal or Loop" else "Goal") },
            leading = { NavTextButton("Cancel") { onDismiss() } },
            trailing = { NavTextButton("Send", prominent = true, enabled = ready) { Haptics.selection(); send(line); onDismiss() } },
        )
        Column(
            Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp).padding(top = 8.dp).iosBottomSafeArea().imePadding(),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (kind == GoalLoopCommands.Agent.Claude) {
                SegmentedPicker(GoalEditorMode.entries, tab, { L10n.tr(it.title) }, { tab = it })
            }
            val focus = remember { FocusRequester() }
            LaunchedEffect(tab) { runCatching { focus.requestFocus() } }
            val style = IosFont.body.copy(color = Theme.Text.primary)
            BasicTextField(
                body, { if (tab == GoalEditorMode.Goal) goalText = it else loopText = it },
                Modifier.fillMaxWidth().heightIn(min = 88.dp).clip(RoundedCornerShape(12.dp)).background(Theme.Surface.cell)
                    .padding(horizontal = 14.dp, vertical = 12.dp).focusRequester(focus),
                textStyle = style,
                cursorBrush = SolidColor(Theme.accent),
                keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
                decorationBox = { inner ->
                    Box {
                        if (body.isEmpty()) T(
                            if (tab == GoalEditorMode.Goal) "Keep going until…" else "What to run each time, e.g. /babysit-prs",
                            style, Sys.tertiaryLabel,
                        )
                        inner()
                    }
                },
            )
            if (tab == GoalEditorMode.Loop) {
                SegmentedPicker(LoopPace.entries, pace, { L10n.tr(it.title) }, { pace = it })
            }
            // The exact line the agent gets.
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                T("Sends", IosFont.footnote, Theme.Text.secondary, maxLines = 1)
                androidx.compose.material3.Text(
                    if (ready) line.replace('\n', ' ') else if (tab == GoalEditorMode.Goal) "/goal …" else listOfNotNull("/loop", pace.arg, "…").joinToString(" "),
                    Modifier.weight(1f, fill = false).clip(RoundedCornerShape(5.dp)).background(Theme.Surface.cell).padding(horizontal = 5.dp, vertical = 1.dp),
                    color = Theme.Text.primary, style = IosFont.footnote.monospaced, maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
                T(if (kind == GoalLoopCommands.Agent.Codex) "to Codex" else "to Claude", IosFont.footnote, Theme.Text.secondary, maxLines = 1)
            }
        }
    }
}

// MARK: - On a chat's page

/** The editor's state while it's up: which tab, and the words it starts with. */
data class GoalEditorRequest(val mode: GoalEditorMode, val text: String)

/**
 * The chip under a chat's title, its sheet and its editor, for a page that
 * holds them. `editor` is shared with the composer's "Goal or loop…".
 */
@Composable
fun GoalLoopOverlay(
    agents: AgentsModel,
    pane: HerdrPane,
    sheetShown: Boolean,
    setSheetShown: (Boolean) -> Unit,
    editor: GoalEditorRequest?,
    setEditor: (GoalEditorRequest?) -> Unit,
) {
    val scope = rememberCoroutineScope()
    var failure by remember { mutableStateOf<String?>(null) }
    val detail = agents.goalLoops[pane.id]
    fun send(text: String) {
        scope.launch {
            try {
                agents.sendGoalLoop(pane, text)
                Haptics.notify(Haptics.Notify.Success)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                failure = e.message ?: e.toString()
            }
        }
    }
    if (sheetShown) {
        GoalLoopSheet(
            detail, pane.agent, pane.agentStatus == AgentStatus.Working, agents.goalLoopSkew,
            onDismiss = { setSheetShown(false) },
            send = { send(it); setSheetShown(false) },
            edit = { mode, text -> setSheetShown(false); setEditor(GoalEditorRequest(mode, text)) },
        )
    }
    editor?.let { r ->
        GoalLoopEditor(pane.agent, r.mode, r.text, onDismiss = { setEditor(null) }) { send(it) }
    }
    failure?.let { msg ->
        IosAlert("Couldn't send", msg, listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { failure = null })
    }
}

/** The chip, fading in when a goal or loop turns up. */
@Composable
fun GoalLoopChipSlot(detail: HerdrGoalLoop?, skew: Long, modifier: Modifier = Modifier, onClick: () -> Unit) {
    var last by remember { mutableStateOf(detail) }
    if (detail != null) last = detail
    AnimatedVisibility(
        detail != null, modifier,
        enter = fadeIn(tween(160, easing = me.yetone.alma.design.Motion.enter)) + scaleIn(tween(160, easing = me.yetone.alma.design.Motion.enter), initialScale = 0.95f),
        exit = fadeOut(tween(120, easing = me.yetone.alma.design.Motion.enter)),
    ) {
        last?.let { GoalLoopChip(it, skew, onClick = onClick) }
    }
}
