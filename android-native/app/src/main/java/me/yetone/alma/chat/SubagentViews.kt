// A thread's subagents: what each one was asked, what it is doing or did
// (its own transcript, tool by tool), and a way to start an interrupted one
// again. Mirrors the desktop's Task card (task-tool.tsx) and its "Resume as
// new run". Port of Chat/SubagentViews.swift.
//
// `SubagentTaskStatus` lives in ComposerModels.kt and `SubagentCall` (with its
// input fields) in ThreadModel.kt; the rest of the Swift struct is below.

package me.yetone.alma.chat

import me.yetone.alma.design.iosBottomSafeArea
import me.yetone.alma.design.iosBottomInset
import me.yetone.alma.support.JsonValue
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.SizeTransform
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.State
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.layout.layout
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.ContentUnavailable
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosRow
import me.yetone.alma.design.IosSection
import me.yetone.alma.design.IosSheet
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.LocalSheetGlass
import me.yetone.alma.design.Motion
import me.yetone.alma.design.NavBar
import me.yetone.alma.design.NavCircleButton
import me.yetone.alma.design.NavTextButton
import me.yetone.alma.design.NavTitle
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.SpinnerSize
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.iosSection
import me.yetone.alma.design.groupedBackground
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import me.yetone.alma.design.rememberSheetState
import me.yetone.alma.design.semibold
import me.yetone.alma.markdown.MarkdownText
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.support.Haptics

// MARK: - SubagentCall (the rest of the Swift struct)

/** The task's status when the call returned: a background agent returns at once, still running. */
val SubagentCall.snapshotStatus: String? get() = part.output["status"]?.string
val SubagentCall.finished: Boolean get() = part.state == "output-available" || part.state == "output-error"

/**
 * The call itself, or the agent it ran: such a call answers fine, with a
 * "failed" status, and read as done (Discord: watsonldac).
 */
val SubagentCall.failed: Boolean get() = part.state == "output-error" || snapshotStatus == "failed"

val SubagentCall.result: String?
    get() {
        val r: String? = part.output.string
            ?: part.output.array?.let { blocks ->
                // ACP (Claude Code) results are content blocks.
                blocks.mapNotNull { it["text"]?.string ?: it["content"]?.get("text")?.string }.joinToString("\n")
            }
            ?: part.output["result"]?.string ?: part.output["output"]?.string
        if (r == null || r.trim().isEmpty() || r == "Task is still running..." ||
            r == "Agent started in background. Use TaskOutput to check results."
        ) return null
        return r
    }

val SubagentCall.error: String? get() = part.output["error"]?.string ?: part.errorText

/** Killed with the app: the desktop's isTaskInterruptedByAppRestart. */
val SubagentCall.interrupted: Boolean
    get() = (part.state == "output-error" && part.errorText == "Interrupted (app restarted)") ||
        part.output["error"]?.string == "Process terminated on app restart"

/** Stopped before finishing: its record and transcript are kept so it can resume. */
val SubagentCall.stopped: Boolean
    get() = (part.state == "output-error" && part.errorText == "Generation stopped") ||
        part.output["error"]?.string == "Generation stopped"

val SubagentCall.canResume: Boolean
    get() = interrupted || stopped

private fun hasAsyncLaunchText(s: String?): Boolean =
    s?.trim()?.startsWith("Async agent launched") == true

private fun blocksHaveAsyncLaunch(blocks: List<JsonValue>?): Boolean =
    blocks?.any { hasAsyncLaunchText(it["text"]?.string ?: it["content"]?.get("text")?.string) } == true

/** Returned at once and still non-terminal in its own output. */
val SubagentCall.isBackground: Boolean
    get() = snapshotStatus?.let { it in SubagentTaskStatus.RUNNING } == true

/** ACP async background launch (Claude Code Task/Agent): returns immediately
 *  with output-available while the subagent keeps running in the background. */
val SubagentCall.isAsyncLaunch: Boolean
    get() {
        if (part.raw["asyncAgentLaunched"]?.bool == true) return true
        val s = snapshotStatus
        if (s != null) {
            if (s in SubagentTaskStatus.TERMINAL) return false
            if (s == "async_launched") return true
        }
        if (part.output["isAsync"]?.bool == true) return true
        if (hasAsyncLaunchText(part.output.string)) return true
        if (blocksHaveAsyncLaunch(part.output.array)) return true
        for (key in arrayOf("message", "result", "output", "content")) {
            if (hasAsyncLaunchText(part.output[key]?.string)) return true
        }
        return blocksHaveAsyncLaunch(part.output["content"]?.array)
    }

/** Whether this call is still active while its parent turn is generating. */
val SubagentCall.isActiveInTurn: Boolean
    get() = (part.state == null || part.state == "input-streaming" || part.state == "input-available") || isBackground || isAsyncLaunch

/** Initial running status before live transcript/task polling settles,
 *  avoiding a first-frame Done -> Running flash on background subagents
 *  (Discord: tangcuyu). */
fun SubagentCall.initialRunning(generating: Boolean): Boolean {
    if (isBackground && taskId != null) return true
    if ((isBackground || isAsyncLaunch) && generating) return true
    return !finished && generating
}

/** What a subagent list row shows. */
enum class SubagentRowState { Running, Interrupted, Failed, Done, Stopped }

/**
 * The list row's state. A background agent's call returns at once with
 * status "running" and the call keeps saying so after the agent is done, so
 * such a row asks the Mac's task registry (task); one the registry no longer
 * knows (gone, e.g. after the Mac restarted) is not running any more.
 * Before, every background agent in the list spun forever (Discord:
 * tangcuyu).
 */
fun subagentRowState(call: SubagentCall, generating: Boolean, task: SubagentTaskStatus?, gone: Boolean): SubagentRowState {
    val background = call.isBackground
    if (background && task != null) return when {
        task.isRunning -> SubagentRowState.Running
        task.status == "failed" || task.status == "error" -> SubagentRowState.Failed
        task.status == "cancelled" || task.status == "killed" || task.status == "interrupted" -> SubagentRowState.Stopped
        else -> SubagentRowState.Done
    }
    if (!call.finished && generating) return SubagentRowState.Running
    if (background && call.taskId != null) return if (gone) SubagentRowState.Stopped else SubagentRowState.Running
    if ((background || call.isAsyncLaunch) && generating) return SubagentRowState.Running
    return when {
        call.interrupted -> SubagentRowState.Interrupted
        call.stopped -> SubagentRowState.Stopped
        call.failed -> SubagentRowState.Failed
        call.finished -> SubagentRowState.Done
        else -> SubagentRowState.Stopped
    }
}

/** The background agents a list still has to ask the registry about. */
fun subagentTasksToPoll(calls: List<SubagentCall>, tasks: Map<String, SubagentTaskStatus>, gone: Set<String>): List<String> =
    calls.mapNotNull { c ->
        val id = c.taskId ?: return@mapNotNull null
        if (c.snapshotStatus?.let { it in SubagentTaskStatus.RUNNING } != true) return@mapNotNull null
        if (id in gone || tasks[id]?.isRunning == false) null else id
    }.distinct()

// MARK: - Model

class SubagentModel(val threadId: String, val toolCallId: String) {
    var transcript by mutableStateOf<ChatMessage?>(null); private set
    /** A live snapshot is current: the agent is streaming now. */
    var live by mutableStateOf(false); private set
    var liveTaskId by mutableStateOf<String?>(null); private set
    var task by mutableStateOf<SubagentTaskStatus?>(null); private set
    var loaded by mutableStateOf(false); private set
    var resuming by mutableStateOf(false); private set
    var resumeError by mutableStateOf<String?>(null); private set

    fun running(call: SubagentCall, generating: Boolean): Boolean {
        task?.let { return it.isRunning }
        if (live) return true
        return call.initialRunning(generating)
    }

    /**
     * Keep the transcript current while the agent runs; one read once it
     * has finished. `current` gives the Task call as the thread has it now.
     */
    suspend fun run(api: AlmaApi, current: () -> Pair<SubagentCall, Boolean>) {
        while (kotlinx.coroutines.currentCoroutineContext().isActive) {
            val (call, generating) = current()
            val snapshot = try { api.liveSubagents(threadId).firstOrNull { it.toolCallId == toolCallId } } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (_: Throwable) { null }
            if (snapshot != null) {
                transcript = snapshot.message
                liveTaskId = snapshot.taskId ?: liveTaskId
            } else if (live || !loaded || !running(call, generating)) {
                // Just finished, first look, or the last read: the stored row.
                val stored = try { api.subagentMessages(threadId).lastOrNull { it.toolCallId == toolCallId } } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (_: Throwable) { null }
                if (stored != null) {
                    transcript = stored.message
                    liveTaskId = stored.taskId ?: liveTaskId
                }
            }
            live = snapshot != null
            val id = liveTaskId ?: call.taskId
            if (id != null && (!call.finished || call.snapshotStatus?.let { it in SubagentTaskStatus.RUNNING } == true || task?.isRunning == true)) {
                task = try { api.agentTask(id) } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (_: Throwable) { null }
            }
            loaded = true
            if (!(running(call, generating) || resuming)) return
            delay(1500)
        }
    }

    suspend fun resume(api: AlmaApi, taskId: String) {
        resuming = true
        resumeError = null
        try {
            val resumed = api.resumeAgentTask(taskId)
            resumed.id?.takeIf { it.isNotEmpty() }?.let { liveTaskId = it }
            resumed.status?.let { task = it }
            Haptics.notify(Haptics.Notify.Success)
            if (resumed.status?.isRunning != true) {
                // Older servers may omit the running task payload; give the poll a beat to catch up.
                delay(2000)
            }
        } catch (e: kotlinx.coroutines.CancellationException) {
            resuming = false
            throw e
        } catch (e: Throwable) {
            resumeError = me.yetone.alma.support.ErrorText.of(e, e.toString())
            Haptics.notify(Haptics.Notify.Error)
        }
        resuming = false
    }
}

/** `.padding(.horizontal, -x)`: widen the child past its parent's insets. */
internal fun Modifier.outsetHorizontal(x: Dp): Modifier = layout { measurable, constraints ->
    val extra = (x * 2).roundToPx()
    val c = if (constraints.hasBoundedWidth) constraints.copy(minWidth = constraints.minWidth + extra, maxWidth = constraints.maxWidth + extra) else constraints
    val p = measurable.measure(c)
    val w = (p.width - extra).coerceAtLeast(0)
    layout(w, p.height) { p.placeRelative(-x.roundToPx(), 0) }
}

// MARK: - Detail

/** The navigation title of a subagent's page. */
internal fun subagentTitle(part: Part): String = SubagentCall(part).agentType ?: "Subagent"

@Composable
fun SubagentDetailView(part: Part, threadId: String) {
    val app = LocalApp.current
    val thread = LocalThread.current
    var model by remember { mutableStateOf<SubagentModel?>(null) }
    var showPrompt by remember { mutableStateOf(false) }
    var runToken by remember { mutableIntStateOf(0) }
    val scope = rememberCoroutineScope()

    // The call as the thread has it now (the sheet opened on a copy).
    val call = SubagentCall(part.toolCallId?.let { thread?.part(it) } ?: part)
    val generating = thread?.isGenerating ?: false
    val running = model?.running(call, generating) ?: call.initialRunning(generating)
    val currentState: State<Pair<SubagentCall, Boolean>> = rememberUpdatedState(call to generating)

    // The page opens on its tail — the newest step and its answer — and
    // follows new steps while the reader stays there (Discord: tangcuyu).
    val scroll = rememberScrollState()
    var followedMax by remember { mutableIntStateOf(-1) }
    LaunchedEffect(scroll.maxValue) {
        val max = scroll.maxValue
        if (max == Int.MAX_VALUE) return@LaunchedEffect
        if (followedMax < 0 || scroll.value >= followedMax - 48) scroll.scrollTo(max)
        followedMax = max
    }
    Column(
        Modifier.fillMaxSize().verticalScroll(scroll).padding(Theme.Spacing.gutter).iosBottomSafeArea(),
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            SelectionContainer { T(call.description, IosFont.title3.semibold, Theme.Text.primary) }
            SubagentStatusLine(call, running, model)
        }
        val resumeId = model?.liveTaskId ?: call.taskId
        if (call.canResume && !running && resumeId != null) {
            ResumeCard(resumeId, model, stopped = call.stopped && !call.interrupted, onResume = {
                Haptics.impact(Haptics.Impact.Light)
                val api = app?.api
                val m = model
                if (api != null && m != null) scope.launch {
                    m.resume(api, resumeId)
                    runToken += 1
                }
            })
        }
        val prompt = call.prompt
        if (!prompt.isNullOrEmpty()) {
            Column {
                val rot by animateFloatAsState(if (showPrompt) 90f else 0f, Motion.snappy(), label = "disclosure")
                Row(
                    Modifier.fillMaxWidth().pressable(scale = 1f, dim = 0.7f) { showPrompt = !showPrompt },
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    T("Prompt", IosFont.subheadline.medium, Theme.Text.primary, Modifier.weight(1f))
                    Sym("chevron.right", IosFont.subheadline.semibold, Theme.Text.secondary, Modifier.rotate(rot))
                }
                if (showPrompt) {
                    SelectionContainer {
                        T(prompt, IosFont.callout, Theme.Text.primary, Modifier.fillMaxWidth().padding(top = 6.dp))
                    }
                }
            }
        }
        SubagentTranscript(call, running, model)
        val e = model?.task?.error ?: call.error
        if (e != null && !running && !call.interrupted) {
            SelectionContainer { T(e, IosFont.callout, Theme.Text.destructive) }
        }
    }

    LaunchedEffect(runToken) {
        val api = app?.api ?: return@LaunchedEffect
        val id = part.toolCallId ?: return@LaunchedEffect
        val m = model ?: SubagentModel(threadId, id)
        model = m
        m.run(api) { currentState.value }
    }
    // The parent turn picked the agent up again (a resume, a steer): start polling once more.
    var wasRunning by remember { mutableStateOf(running) }
    LaunchedEffect(running) {
        if (running && !wasRunning) runToken += 1
        wasRunning = running
    }
}

@Composable
private fun SubagentStatusLine(call: SubagentCall, running: Boolean, model: SubagentModel?) {
    val style = IosFont.subheadline
    val color = Theme.Text.secondary
    Row(Modifier.animateContentSize(Motion.snappy()), horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
        when {
            running -> {
                Spinner(SpinnerSize.mini)
                T(if (model?.live == true) "Working" else "Running", style, color)
            }
            call.interrupted -> {
                Sym("pause.circle.fill", style, color)
                T("Interrupted", style, color)
            }
            call.stopped && (model?.task?.status ?: "failed") == "failed" -> {
                Sym("stop.circle", style, color)
                T("Stopped", style, color)
            }
            call.part.state == "output-error" || (model?.task?.status ?: call.snapshotStatus) == "failed" -> {
                Sym("xmark.circle.fill", style, Theme.Text.destructive)
                T("Failed", style, color)
            }
            call.finished -> {
                Sym("checkmark.circle.fill", style, color)
                T("Done", style, color)
            }
            else -> {
                Sym("stop.circle", style, color)
                T("Stopped", style, color)
            }
        }
        val n = model?.transcript?.parts?.count { it.isTool }
        if (n != null && n > 0) {
            T("·", style, Sys.tertiaryLabel)
            T(if (n == 1) "1 tool call" else "$n tool calls", style, color)
        }
        call.model?.let { m ->
            T("·", style, Sys.tertiaryLabel)
            T(m, style, color, maxLines = 1)
        }
    }
}

@Composable
private fun ResumeCard(taskId: String, model: SubagentModel?, stopped: Boolean, onResume: () -> Unit) {
    val app = LocalApp.current
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        T(
            if (stopped) "This agent stopped before it finished. Resume it from where it stopped; its answer goes back to the chat."
            else "The computer quit while this agent was working. Resume it from where it stopped; its answer goes back to the chat.",
            IosFont.callout, Theme.Text.secondary,
        )
        val resuming = model?.resuming == true
        val enabled = !resuming && app?.status?.isOnline == true
        Row(
            Modifier.alpha(if (enabled) 1f else 0.5f)
                .floatingChrome(CircleShape)
                .pressable(enabled) { onResume() }
                .padding(horizontal = 16.dp, vertical = 9.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (resuming) Spinner(SpinnerSize.mini) else Sym("arrow.clockwise", IosFont.subheadline.semibold, Theme.Text.primary)
            T(if (resuming) "Resuming…" else "Resume", IosFont.subheadline.semibold, Theme.Text.primary)
        }
        model?.resumeError?.let { T(it, IosFont.footnote, Theme.Text.destructive) }
    }
}

@Composable
private fun SubagentTranscript(call: SubagentCall, running: Boolean, model: SubagentModel?) {
    val t = model?.transcript
    if (t != null && t.parts.isNotEmpty()) {
        // The agent's own turn, drawn like any reply. Not the thread's
        // message: no retry, and its tool rows open their own sheets.
        CompositionLocalProvider(
            LocalThread provides null,
            LocalHoldSettledActivity provides false,
            LocalOpenSubagentPart provides null,
        ) {
            Box(Modifier.outsetHorizontal(Theme.Spacing.gutter)) {
                MessageRow(t, isLast = true, generating = running && model.live)
            }
        }
        val r = model.task?.result ?: call.result
        if (!running && r != null && !t.plainText.contains(r.take(200))) SubagentResultSection(r)
    } else if (model?.loaded != true || running) {
        Row(Modifier.padding(vertical = 8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
            Spinner(SpinnerSize.small)
            T(if (model?.loaded == true) "Starting…" else "Loading…", IosFont.callout, Theme.Text.secondary)
        }
    } else {
        val r = model.task?.result ?: call.result
        if (r != null) SubagentResultSection(r)
        else if (call.error == null) T("No transcript", IosFont.callout, Sys.tertiaryLabel)
    }
}

@Composable
private fun SubagentResultSection(text: String) {
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        T("Result", IosFont.caption.semibold, Theme.Text.secondary)
        MarkdownText(text)
    }
}

// MARK: - Sheets

/** One subagent, from tapping its Task row. */
@Composable
fun SubagentSheet(part: Part, threadId: String, onDismiss: () -> Unit) {
    IosSheet(onDismiss, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true, clearGlass = true) {
        NavBar(
            title = { NavTitle(subagentTitle(part)) },
            trailing = { NavTextButton("Done") { onDismiss() } },
        )
        SubagentDetailView(part, threadId)
    }
}

/** Opens a subagent call's sheet at the enclosing ChatView level so it survives
 *  LazyColumn recycling and activity recreation. */
val LocalOpenSubagentPart = staticCompositionLocalOf<((String) -> Unit)?> { null }

/** Every subagent the chat has started, newest first. */
@Composable
fun SubagentListSheet(
    threadId: String,
    initialPath: String? = null,
    onPathChange: (String?) -> Unit = {},
    onDismiss: () -> Unit,
) {
    val thread = LocalThread.current
    var path by rememberSaveable { mutableStateOf(initialPath) }
    LaunchedEffect(path) { onPathChange(path) }
    val calls = (thread?.subagentCalls ?: emptyList()).reversed()
    val app = LocalApp.current
    val tasks = remember { androidx.compose.runtime.mutableStateMapOf<String, SubagentTaskStatus>() }
    val gone = remember { androidx.compose.runtime.mutableStateMapOf<String, Boolean>() }
    val pollKey = subagentTasksToPoll(calls.map { SubagentCall(it) }, tasks, gone.keys).joinToString(",")
    LaunchedEffect(pollKey) {
        val api = app?.api ?: return@LaunchedEffect
        while (kotlinx.coroutines.currentCoroutineContext().isActive) {
            val ids = subagentTasksToPoll(calls.map { SubagentCall(it) }, tasks, gone.keys)
            if (ids.isEmpty()) return@LaunchedEffect
            for (id in ids) {
                try {
                    val t = api.agentTask(id)
                    if (t == null) gone[id] = true else tasks[id] = t
                } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (_: Throwable) {}
            }
            delay(3000)
        }
    }

    if (me.yetone.alma.BuildConfig.DEBUG) LaunchedEffect(Unit) {
        // After the chat has loaded its messages.
        kotlinx.coroutines.delay(2000)
        if (me.yetone.alma.support.DevFlags.subagents == "detail" && path == null) path = (thread?.subagentCalls ?: emptyList()).lastOrNull()?.id
    }
    IosSheet(onDismiss, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true, background = groupedBackground, clearGlass = path != null) {
        androidx.activity.compose.BackHandler(enabled = path != null) { path = null }
        val reduceMotion = LocalReduceMotion.current
        // A NavigationStack push. Both pages were see-through and the list
        // only wrapped its rows, so the push drew the detail's text over the
        // list's still showing under it, and the sheet's height animated from
        // the list's to the page's mid-slide, moving its large detent with it
        // (Discord: tangcuyu). Now each page fills the sheet with its card's
        // colour, the pushed page slides in over the list and the popped one
        // slides off over it, and the size never changes.
        AnimatedContent(
            path,
            Modifier.fillMaxSize(),
            transitionSpec = {
                if (reduceMotion) (fadeIn(tween(150)) togetherWith fadeOut(tween(150))).using(SizeTransform(clip = false))
                else if (targetState != null) (slideInHorizontally(Motion.settle()) { it } togetherWith slideOutHorizontally(Motion.settle()) { -it / 3 })
                    .using(SizeTransform(clip = false))
                else (slideInHorizontally(Motion.settle()) { -it / 3 } togetherWith slideOutHorizontally(Motion.settle()) { it })
                    .using(SizeTransform(clip = false))
                    .apply { targetContentZIndex = -1f }
            },
            label = "subagents-nav",
        ) { id ->
            val p = id?.let { i -> calls.firstOrNull { it.id == i } }
            val fill = LocalSheetGlass.current?.background ?: groupedBackground
            Column(Modifier.fillMaxSize().background(fill)) {
                if (p != null) {
                    NavBar(
                        title = { NavTitle(subagentTitle(p)) },
                        // iOS: the list's Done belongs to the list; a pushed page has only Back.
                        leading = { NavCircleButton("chevron.left", "Back") { path = null } },
                    )
                    SubagentDetailView(p, threadId)
                } else {
                    NavBar(
                        title = { NavTitle("Subagents") },
                        trailing = { NavTextButton("Done") { onDismiss() } },
                    )
                    if (calls.isEmpty()) {
                        Box(Modifier.fillMaxWidth().padding(vertical = 80.dp), contentAlignment = Alignment.Center) {
                            ContentUnavailable("No Subagents", "person.2", "Agents this chat delegates to show up here.")
                        }
                    } else {
                        // A header-less insetGrouped List leaves ~35pt above its first
                        // section (measured: the card's top 96pt under the grabber), and a
                        // two-line row is 67.7pt, its title 19.7pt under the top.
                        LazyColumn(contentPadding = PaddingValues(top = 33.dp, bottom = iosBottomInset)) {
                            iosSection(calls, { it.id }) { i, c ->
                                IosRow(onClick = { path = c.id }, separator = i < calls.size - 1, separatorInset = 54.dp, contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 14.3.dp, bottom = 14.2.dp)) {
                                    Box(Modifier.weight(1f)) { SubagentCall(c).let { sc -> SubagentRow(sc, subagentRowState(sc, thread?.isGenerating ?: false, sc.taskId?.let { tasks[it] }, sc.taskId?.let { gone[it] } == true)) } }
                                    me.yetone.alma.design.Disclosure()
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun SubagentRow(call: SubagentCall, state: SubagentRowState) {
    Row(Modifier.padding(vertical = 2.dp), horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.width(22.dp), contentAlignment = Alignment.Center) {
            val style = IosFont.body
            val color = Theme.Text.secondary
            when (state) {
                SubagentRowState.Running -> Spinner(SpinnerSize.small)
                SubagentRowState.Interrupted -> Sym("pause.circle", style, color)
                SubagentRowState.Failed -> Sym("xmark.circle", style, Theme.Text.destructive)
                SubagentRowState.Done -> Sym("checkmark.circle", style, color)
                SubagentRowState.Stopped -> Sym("stop.circle", style, color)
            }
        }
        // Title to caption measured 20pt top-to-top on iOS.
        Column(verticalArrangement = Arrangement.spacedBy(0.3.dp)) {
            T(call.description, IosFont.body, maxLines = 2)
            val sub = listOfNotNull(call.agentType, if (call.interrupted) "Interrupted" else null).firstOrNull()
            if (sub != null) T(sub, IosFont.caption, Theme.Text.secondary, maxLines = 1)
        }
    }
}
