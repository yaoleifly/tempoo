// A Claude Code subagent (an Agent/Task tool call) in an agent pane: its own
// transcript, read from the file Claude Code writes beside the session,
// followed while it runs.
// Port of Agents/AgentSubagentSheet.swift.

package me.yetone.alma.agents

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.MutableTransitionState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.slideInVertically
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.runtime.derivedStateOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.scale
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.ui.text.style.TextOverflow
import me.yetone.alma.R
import me.yetone.alma.design.Ambient
import me.yetone.alma.design.ambientFrames
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import java.time.Instant
import kotlin.math.PI
import kotlin.math.max
import kotlin.math.sin
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.*
import me.yetone.alma.design.rememberSheetState
import me.yetone.alma.markdown.MarkdownText
import me.yetone.alma.networking.Backend
import kotlin.coroutines.coroutineContext

/** The herdr pane whose chat is on screen, so a subagent's card can ask for its transcript. */
val LocalHerdrPaneID = staticCompositionLocalOf<String?> { null }

/** Opens a subagent tool call's transcript sheet at the enclosing AgentPaneView
 *  level so it survives LazyColumn recycling and activity recreation. */
val LocalOpenHerdrSubagent = staticCompositionLocalOf<((String) -> Unit)?> { null }

/** Sends text to the pane's agent as the user's message: a widget's
 *  `sendPrompt` (AgentSentWidget). */
val LocalHerdrSendPrompt = staticCompositionLocalOf<((String) -> Unit)?> { null }

class AgentSubagentModel(val paneID: String, val toolID: String) {
    sealed class Phase {
        data object Loading : Phase()
        data object Ready : Phase()
        data object Missing : Phase()
        /** The Mac's Alma predates subagent transcripts. */
        data object Outdated : Phase()
        data class Failed(val message: String) : Phase()
    }

    var items by mutableStateOf<List<HerdrChatItem>>(emptyList()); private set
    var phase by mutableStateOf<Phase>(Phase.Loading); private set
    var agentType by mutableStateOf<String?>(null); private set
    var finished by mutableStateOf(false); private set

    /** Reloads the transcript every two seconds until the subagent finishes. */
    suspend fun run(backend: Backend) {
        while (coroutineContext.isActive) {
            load(backend)
            if (finished || phase == Phase.Missing || phase == Phase.Outdated) return
            delay(2_000)
        }
    }

    private suspend fun load(backend: Backend) {
        val path = "/api/herdr/subagent?pane=${queryEncode(paneID)}&tool=${queryEncode(toolID)}&limit=400"
        try {
            val r = backend.get(path)
            val json = r.json
            val code = json?.get("error")?.get("code")?.string
            if (code != null) {
                // An older Claude Code keeps no file per subagent; a closed
                // pane has no session to look in. Its result still shows.
                if (items.isEmpty()) phase = if (code == "subagent_not_found" || code == "pane_not_found") Phase.Missing else Phase.Failed(code)
                return
            }
            val page = HerdrChatPage.from(json?.get("page"))
            if (page == null) {
                if (items.isEmpty()) phase = if (r.status == 404) Phase.Outdated else Phase.Failed("The computer answered with HTTP ${r.status}.")
                return
            }
            if (page.items != items) items = page.items
            agentType = json?.get("agent")?.get("type")?.string
            finished = json?.get("agent")?.get("finished")?.bool ?: false
            phase = Phase.Ready
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (items.isEmpty()) phase = Phase.Failed(me.yetone.alma.support.ErrorText.of(e, e.toString()))
        }
    }
}

@Composable
fun AgentSubagentSheet(paneID: String, tool: HerdrToolCall, onDismiss: () -> Unit) {
    val app = LocalApp.current
    // The computer the pane is on, as on iOS: the one on screen was asked,
    // and an agent on another computer said pane_not_found (Discord: deepdream).
    val computer = LocalHerdrComputer.current
    val model = remember(paneID, tool.id, computer) { AgentSubagentModel(paneID, tool.id) }
    val running = !tool.done && !model.finished

    LaunchedEffect(model) {
        val backend = app?.backend(computer) ?: return@LaunchedEffect
        model.run(backend)
    }

    // `.presentationDetents([.medium, .large])`
    IosSheet(onDismiss, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true, page = true) {
        NavBar(
            title = { NavTitle(model.agentType ?: tool.string("subagent_type") ?: "Subagent") },
            trailing = { NavTextButton("Done") { onDismiss() } },
        )
        Box(Modifier.fillMaxWidth().weight(1f, fill = false)) {
            when (val phase = model.phase) {
                AgentSubagentModel.Phase.Loading ->
                    Box(Modifier.fillMaxWidth().padding(vertical = 80.dp), contentAlignment = Alignment.Center) { Spinner() }
                AgentSubagentModel.Phase.Missing, AgentSubagentModel.Phase.Outdated ->
                    Column(
                        Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(Theme.Spacing.gutter).iosBottomSafeArea(),
                        verticalArrangement = Arrangement.spacedBy(16.dp),
                    ) {
                        SubagentHeader(tool, model, running)
                        T(
                            if (phase == AgentSubagentModel.Phase.Outdated)
                                "Update Alma on your computer to follow the subagent's own steps. Its result is below."
                            else "No transcript was found for this subagent.",
                            IosFont.footnote,
                            Theme.Text.secondary,
                        )
                        val result = tool.result
                        if (!result.isNullOrEmpty()) MarkdownText(result)
                    }
                is AgentSubagentModel.Phase.Failed ->
                    Box(Modifier.fillMaxWidth().padding(vertical = 60.dp), contentAlignment = Alignment.Center) {
                        ContentUnavailable("Couldn't load the subagent", "exclamationmark.triangle", phase.message)
                    }
                AgentSubagentModel.Phase.Ready -> {
                    val list = rememberLazyListState()
                    // Tool calls and thinking between two messages fold into
                    // one line, as in the pane: drawn one by one, a long
                    // subagent was a wall of cards to scroll through
                    // (Discord: tangcuyu).
                    val groups = remember(model.items) { AgentChatGroup.grouping(model.items) }
                    val held = remember(model.items, running) { AgentChatGroup.held(model.items, running) }
                    val liveThoughtID = remember(model.items, running) { if (running && model.items.lastOrNull()?.kind == HerdrChatItem.Kind.Thinking) model.items.lastOrNull()?.id else null }
                    val subagentScope = rememberCoroutineScope()
                    LaunchedEffect(groups.size, running, paneID, tool.id) {
                        val backend = app?.backend(computer) ?: return@LaunchedEffect
                        me.yetone.alma.chat.ToolGroupSummaryStore.resolveHerdr(
                            backend = backend,
                            paneId = paneID,
                            sessionId = "subagent:${tool.id}",
                            groups = groups,
                            working = running,
                            pollScope = subagentScope,
                        )
                    }
                    // Header, the groups, the spinner while it runs, the inset.
                    val last = groups.size + (if (running) 2 else 1)
                    // `.defaultScrollAnchor(.bottom)`: it opens at its tail,
                    // where the latest steps and its answer are, and follows
                    // new steps while it is read there.
                    PinEndOnChange(list, model.items, last) {
                        // As last laid out: before the rows just come.
                        val info = list.layoutInfo
                        val atEnd = info.visibleItemsInfo.lastOrNull()?.let { it.index >= info.totalItemsCount - 2 } ?: true
                        if (atEnd && !list.isScrollInProgress) last else null
                    }
                    CompositionLocalProvider(LocalHerdrPaneID provides paneID, LocalOpenHerdrSubagent provides null) {
                        LazyColumn(
                            state = list,
                            modifier = Modifier.fillMaxWidth().interactiveKeyboardDismiss(),
                            contentPadding = PaddingValues(horizontal = Theme.Spacing.gutter, vertical = 12.dp),
                            verticalArrangement = Arrangement.spacedBy(14.dp),
                        ) {
                            item("header") { SubagentHeader(tool, model, running) }
                            items(groups, key = { it.id }) {
                                AgentChatGroupView(
                                    it,
                                    held = it.isSteps && it.id in held,
                                    liveThought = it.isSteps && liveThoughtID != null && it.items.lastOrNull()?.id == liveThoughtID,
                                )
                            }
                            if (running) {
                                item("progress") {
                                    Box(Modifier.fillMaxWidth().padding(vertical = 8.dp), contentAlignment = Alignment.Center) { Spinner() }
                                }
                            }
                            item("inset") { Spacer(Modifier.iosBottomSafeArea()) }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun SubagentHeader(tool: HerdrToolCall, model: AgentSubagentModel, running: Boolean) {
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        tool.string("description")?.let { T(it, IosFont.title3.semibold, Theme.Text.primary) }
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            T(
                when {
                    running -> "Working"
                    tool.isError -> "Failed"
                    else -> "Done"
                },
                IosFont.footnote,
                Theme.Text.secondary,
            )
            val calls = model.items.count { it.kind == HerdrChatItem.Kind.Tool }
            if (calls > 0) T("· $calls tool call${if (calls == 1) "" else "s"}", IosFont.footnote, Theme.Text.secondary)
        }
    }
}

// MARK: - The subagents at work, over the working bar

/** A subagent (an Agent/Task tool call) that hasn't returned yet. */
val HerdrChatItem.isRunningSubagent: Boolean
    get() {
        if (kind != HerdrChatItem.Kind.Tool) return false
        val tool = tool ?: return false
        if (tool.done) return false
        return tool.name == "Agent" || tool.name == "Task"
    }

/** ALMA_DEV_SUBAGENTS=n: that many made-up subagents at work. */
fun devSubagents(n: Int): List<HerdrChatItem> {
    val samples = listOf(
        "Explore" to "Find where the working bar is drawn",
        "general-purpose" to "Reproduce the duplicate screenshot",
        "Plan" to "Design the subagent tray",
        "Explore" to "Read the transcript parser",
        "general-purpose" to "Run the iPad UI tests on mac1",
    )
    return (0 until n).mapNotNull { i ->
        val (type, description) = samples[i % samples.size]
        val started = Instant.now().minusSeconds((40 + i * 95).toLong()).toString()
        HerdrChatItem.from(
            JsonValue.of(
                "id" to "dev-sub-$i", "kind" to "tool", "time" to started,
                "tool" to JsonValue.of(
                    "id" to "toolu_dev$i", "name" to "Agent", "done" to false,
                    "input" to JsonValue.of("subagent_type" to type, "description" to description),
                ),
            ),
        )
    }
}

/** A small glass pill beside the working bar: a face and how many
 *  subagents are at work. A tap opens the list. */
@Composable
fun SubagentPill(count: Int, expanded: Boolean, onToggle: () -> Unit) {
    Row(
        Modifier.height(44.dp)
            .floatingChrome(CircleShape)
            .pressable {
                Haptics.selection()
                onToggle()
            }
            .semantics { contentDescription = if (count == 1) "1 subagent working" else "$count subagents working" }
            // The glass style pads it out to 44 high, 10 and 13 at the ends.
            .padding(start = 10.dp, end = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        SubagentFace(24.dp, 0.0)
        T("$count", IosFont.footnote.semibold.copy(fontFeatureSettings = "tnum"), Theme.Text.primary)
    }
}

/** The subagents at work, in glass over the working bar. A row opens that
 *  subagent's own transcript, followed while it runs. */
@Composable
fun SubagentList(subagents: List<HerdrChatItem>, open: (HerdrToolCall) -> Unit) {
    val rows: @Composable () -> Unit = {
        Column(Modifier.padding(6.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            subagents.forEachIndexed { index, item ->
                val tool = item.tool ?: return@forEachIndexed
                key(item.id) {
                    val appear = remember { MutableTransitionState(false) }.apply { targetState = true }
                    val delay = 50 + 25 * minOf(index, 12)
                    val curve = me.yetone.alma.design.Motion.enter
                    AnimatedVisibility(
                        appear,
                        enter = fadeIn(tween(260, delay, curve)) + slideInVertically(tween(260, delay, curve)) { 8 * it / 52 } +
                            scaleIn(tween(260, delay, curve), initialScale = 0.97f, transformOrigin = TransformOrigin(0.5f, 1f)),
                        exit = fadeOut(tween(160, easing = curve)) + scaleOut(tween(160, easing = curve), targetScale = 0.97f),
                    ) {
                        SubagentRow(tool, item.time, index) { open(tool) }
                    }
                }
            }
        }
    }
    Box(Modifier.fillMaxWidth().floatingChrome(RoundedCornerShape(26.dp))) {
        // A long list scrolls inside the glass rather than filling the screen.
        if (subagents.size > 4) {
            Box(Modifier.heightIn(max = (4 * 56 + 12).dp).verticalScroll(rememberScrollState())) { rows() }
        } else {
            rows()
        }
    }
}

/** One subagent at work: what it was asked, its kind, how long it has run. */
@Composable
private fun SubagentRow(tool: HerdrToolCall, started: Instant?, index: Int, action: () -> Unit) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val pressScale by androidx.compose.animation.core.animateFloatAsState(if (pressed) 0.985f else 1f, Motion.snappy(), label = "press")
    Row(
        Modifier.fillMaxWidth()
            .scale(pressScale)
            .clip(RoundedCornerShape(20.dp))
            .background(Theme.Text.primary.copy(alpha = if (pressed) 0.08f else 0f))
            .clickable(interaction, null, onClick = action)
            .heightIn(min = 52.dp)
            .padding(horizontal = 8.dp, vertical = 7.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(Modifier.size(38.dp), contentAlignment = Alignment.Center) { SubagentFace(34.dp, index * 0.9) }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            T(tool.string("description") ?: tool.summary ?: "Subagent", IosFont.subheadline.medium, Theme.Text.primary, maxLines = 1, overflow = TextOverflow.Ellipsis)
            T(
                tool.string("subagent_type") ?: "general-purpose", IosFont.caption, Theme.Text.secondary, maxLines = 1,
            )
        }
        if (started != null && started < Instant.now().plusSeconds(60)) {
            ElapsedText(started, IosFont.caption, Theme.Text.tertiary)
        }
        Sym("chevron.right", IosFont.caption2.bold, Theme.Text.tertiary)
    }
}

/** The little subagent face, bobbing gently while it works. */
@Composable
internal fun SubagentFace(side: Dp, phase: Double = 0.0) {
    // Visual effects off (or Remove animations): her resting face, no nod.
    val still = me.yetone.alma.design.plainEffects
    val now = remember { mutableLongStateOf(System.currentTimeMillis()) }
    val shown = me.yetone.alma.design.rememberOnScreen()
    LaunchedEffect(still) {
        if (!still) ambientFrames(shown, Ambient.Move) { now.longValue = System.currentTimeMillis() }
    }
    // Only a change of face recomposes; the nod is read in the layer.
    val face by remember(still, phase) { derivedStateOf { if (still) 1 else subagentFace(now.longValue / 1000.0 + phase * 4.3) } }
    val res = when (face) {
        2 -> R.drawable.subagent_face2
        3 -> R.drawable.subagent_face3
        4 -> R.drawable.subagent_face4
        5 -> R.drawable.subagent_face5
        6 -> R.drawable.subagent_face6
        7 -> R.drawable.subagent_face7
        8 -> R.drawable.subagent_face8
        9 -> R.drawable.subagent_face9
        else -> R.drawable.subagent_face1
    }
    val dark = me.yetone.alma.design.LocalDark.current
    Image(
        painterResource(res), null,
        Modifier.size(side).graphicsLayer {
            // A soft nod: settle in, rise, overshoot a hair, come to rest; the
            // head follows the body a beat late.
            val rest = 0.9 + phase * 0.35
            val cycle = 1.36 + rest
            val t = if (still) 0.0 else ((now.longValue / 1000.0) % cycle)
            val nod = if (t < 1.36) t / 1.36 else 1.0
            val lift = if (still || nod >= 1.0) 0.0 else when {
                t < 0.32 -> 0.025 * sin(t / 0.32 * PI / 2)
                t < 0.66 -> 0.025 + (-0.08 - 0.025) * sin((t - 0.32) / 0.34 * PI / 2)
                else -> -0.08 * (1 - (t - 0.66) / 0.7) * kotlin.math.cos((t - 0.66) / 0.7 * PI * 1.5).let { max(it, -0.3) }
            }
            val stretch = if (still) 1.0 else when {
                t < 0.32 -> 1 - 0.035 * sin(t / 0.32 * PI / 2)
                t < 0.62 -> 0.965 + 0.06 * sin((t - 0.32) / 0.3 * PI / 2)
                t < 1.36 -> 1.025 - 0.025 * sin((t - 0.62) / 0.74 * PI / 2)
                else -> 1.0
            }
            val tilt = if (still) 0.0 else when {
                t < 0.2 -> 0.0
                t < 0.62 -> -3.5 * sin((t - 0.2) / 0.42 * PI / 2)
                t < 1.12 -> -3.5 + 5.5 * sin((t - 0.62) / 0.5 * PI / 2)
                else -> 2.0 * max(0.0, 1 - (t - 1.12) / (0.24 + rest))
            }
            transformOrigin = TransformOrigin(0.5f, 1f)
            scaleX = (2 - stretch).toFloat()
            scaleY = stretch.toFloat()
            rotationZ = tilt.toFloat()
            translationY = (lift * side.toPx()).toFloat()
            shadowElevation = if (dark) 1.5.dp.toPx() else 0f // Magpie's light look casts none
            ambientShadowColor = androidx.compose.ui.graphics.Color.Black.copy(alpha = 0.16f)
            spotShadowColor = androidx.compose.ui.graphics.Color.Black.copy(alpha = 0.16f)
        },
    )
}

/** Her face while she works, cut like anime keyframes: she blinks, looks up
 *  to think, frowns in focus, brightens when it clicks, now and then winks. */
private val subagentBeats = listOf(
    1 to 1.6, 2 to 0.11, 1 to 0.9, 3 to 1.0, 1 to 0.35, 4 to 1.3,
    2 to 0.11, 1 to 0.6, 5 to 0.85, 8 to 0.55, 1 to 1.2, 2 to 0.11,
    1 to 0.7, 9 to 0.6, 1 to 0.9, 6 to 0.75,
)
private val subagentLoop = subagentBeats.sumOf { it.second }

private fun subagentFace(time: Double): Int {
    var t = ((time % subagentLoop) + subagentLoop) % subagentLoop
    for ((face, hold) in subagentBeats) {
        if (t < hold) return face
        t -= hold
    }
    return 1
}

/** `Text(timerInterval:)`: how long since `start`, "m:ss" or "h:mm:ss", ticking. */
@Composable
fun ElapsedText(start: Instant, font: androidx.compose.ui.text.TextStyle, color: androidx.compose.ui.graphics.Color, modifier: Modifier = Modifier) {
    var now by remember { mutableStateOf(Instant.now()) }
    LaunchedEffect(start) {
        while (true) {
            now = Instant.now()
            delay(1_000 - (System.currentTimeMillis() % 1_000))
        }
    }
    val secs = max(0L, now.epochSecond - start.epochSecond)
    val text = if (secs >= 3600) "%d:%02d:%02d".format(secs / 3600, secs / 60 % 60, secs % 60) else "%d:%02d".format(secs / 60, secs % 60)
    T(text, font.copy(fontFeatureSettings = "tnum"), color, modifier, maxLines = 1)
}
