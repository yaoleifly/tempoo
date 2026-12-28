// What Alma is working on right now: the personal agent's background runs
// (routines, work dispatched from the chat) and the herdr chats it handed
// coding work to, opened from the header's running-tasks button. The list
// is the computer's /api/personal/runs (`runs` + `herdrChats`); it is
// reloaded when the computer says the personal agent's state changed
// (`personal_state_changed`, sent whenever a run starts, waits or ends, and
// when a followed chat is taken on, let go or changes state), so nothing
// here polls. A herdr chat's status between those comes from the phone's
// own herdr snapshot, live. Port of Personal/PersonalRunsView.swift.

package me.yetone.alma.personal

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import me.yetone.alma.agents.AgentKind
import me.yetone.alma.agents.AgentRoute
import me.yetone.alma.agents.AgentStatus
import me.yetone.alma.agents.AgentsModel
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.*
import me.yetone.alma.design.rememberSheetState
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.support.Haptics
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle

/**
 * One row of the running-tasks list: a background run, or a herdr chat
 * Alma follows. Both read in the run's terms: running, waiting, done, failed.
 */
sealed interface PersonalTask {
    data class Run(val run: BackgroundRun) : PersonalTask
    data class Herdr(val chat: FollowedHerdrChat) : PersonalTask

    val id: String
        get() = when (this) {
            is Run -> "run:" + run.id
            is Herdr -> "herdr:" + chat.paneId
        }

    val status: BackgroundRun.Status
        get() = when (this) {
            is Run -> run.status
            is Herdr -> status(chat)
        }

    /** When it last moved: a run's start, a chat's latest stretch of work. */
    val date: Instant?
        get() = when (this) {
            is Run -> run.startedAt
            is Herdr -> chat.activeAt ?: chat.startedAt
        }

    val isActive: Boolean get() = status == BackgroundRun.Status.Running || status == BackgroundRun.Status.Waiting

    companion object {
        /**
         * herdr's states in the run's terms. A chat that stopped is not
         * finished (Alma decides that, and lets it go when it is): it sits
         * under Recent. One whose agent herdr can't read yet was just
         * started, unless it has been like that a while.
         */
        fun status(c: FollowedHerdrChat, now: Instant = Instant.now()): BackgroundRun.Status = when (c.status) {
            AgentStatus.Working -> BackgroundRun.Status.Running
            AgentStatus.Blocked -> BackgroundRun.Status.Waiting
            AgentStatus.Done, AgentStatus.Idle -> BackgroundRun.Status.Done
            AgentStatus.Unknown -> {
                val since = c.activeAt ?: c.startedAt ?: Instant.EPOCH
                if (java.time.Duration.between(since, now).seconds < 120) BackgroundRun.Status.Running else BackgroundRun.Status.Done
            }
        }
    }
}

class PersonalRunsModel {
    var runs by mutableStateOf<List<BackgroundRun>>(emptyList()); private set
    /** The herdr chats Alma follows, as the computer last listed them. */
    var herdrChats by mutableStateOf<List<FollowedHerdrChat>>(emptyList()); private set
    /** The first answer is in (an empty list then means nothing ran). */
    var loaded by mutableStateOf(false); private set
    /** The computer's Alma predates the personal agent. */
    var needsMacUpdate by mutableStateOf(false); private set

    /**
     * Runs and followed chats, newest first. A chat the phone's herdr
     * snapshot has takes its status and title from it, live; one herdr no
     * longer has (while it answers) was closed and is left out.
     */
    fun tasks(agents: AgentsModel?): List<PersonalTask> {
        val snapshot = agents?.takeIf { it.connected && it.herdrOnline && it.snapshot.panes.isNotEmpty() }?.snapshot
        val out = runs.map<BackgroundRun, PersonalTask> { PersonalTask.Run(it) }.toMutableList()
        for (c0 in herdrChats) {
            var c = c0
            if (snapshot != null) {
                val pane = snapshot.pane(c.paneId) ?: continue
                val t = pane.turnTitle ?: pane.title
                c = c.copy(
                    status = pane.agentStatus,
                    title = if (!t.isNullOrEmpty()) t else c.title,
                    cwd = pane.cwd ?: c.cwd,
                )
            }
            out += PersonalTask.Herdr(c)
        }
        return out.sortedByDescending { it.date ?: Instant.EPOCH }
    }

    suspend fun load(api: AlmaApi?) {
        api ?: return
        try {
            val a = api.personalActivity(limit = 50)
            runs = a.runs
            herdrChats = a.herdrChats
            needsMacUpdate = false
            loaded = true
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: ApiError) {
            if (e.status == 404) {
                runs = emptyList()
                herdrChats = emptyList()
                needsMacUpdate = true
                loaded = true
            }
            // Otherwise keep what is shown; the next state change tries again.
        } catch (_: Throwable) {
            // Keep what is shown; the next state change tries again.
        }
    }
}

@Composable
private fun tint(s: BackgroundRun.Status): Color = when (s) {
    BackgroundRun.Status.Running -> Theme.Personal.teal
    BackgroundRun.Status.Waiting -> Theme.Status.waiting
    BackgroundRun.Status.Failed -> Theme.Text.destructive
    BackgroundRun.Status.Done, BackgroundRun.Status.Skipped -> Theme.Personal.muted
}

/**
 * The header's entry: a frosted circle with the running-tasks symbol, and a
 * dot while something is in progress (teal, amber when one waits for you).
 * It reads the runs and herdr's live snapshot here, in a composable of its
 * own: herdr sends a new snapshot every couple of seconds while an agent
 * works, and read in the header that would rebuild Alma's face with it.
 */
@Composable
fun PersonalRunsButton(app: AppModel, model: PersonalRunsModel, onClick: () -> Unit) {
    val tasks = model.tasks(app.agents)
    val active = tasks.filter { it.isActive }
    val waiting = active.any { it.status == BackgroundRun.Status.Waiting }
    // Matches GlassCircleButton (44dp circle + top-end 8dp badge) so the
    // trailing header controls share one uniform glass surface (Discord: QC).
    Box(
        Modifier.size(44.dp)
            .pressable {
                Haptics.selection()
                onClick()
            }
            .semantics {
                contentDescription = "Running tasks"
                stateDescription = if (active.isEmpty()) "None" else "${active.size} in progress"
            },
    ) {
        Box(Modifier.size(44.dp).personalGlass(CircleShape), contentAlignment = Alignment.Center) {
            Sym("timer", 17.dp, Theme.Personal.ink)
        }
        if (active.isNotEmpty()) {
            Box(
                Modifier.align(Alignment.TopEnd).offset(x = (-6).dp, y = 6.dp).size(8.dp).clip(CircleShape)
                    .background(if (waiting) Theme.Status.waiting else Theme.Personal.teal),
            )
        }
    }
}

/**
 * Loads [model] while the personal page shows: on the computer coming
 * online and on each `personal_state_changed` (the run store's tick).
 */
@Composable
fun PersonalRunsLoader(app: AppModel, model: PersonalRunsModel) {
    val online = app.status.isOnline
    val tick = app.personalRuns.tick
    LaunchedEffect(online, tick, app.pairing?.id) {
        if (!online) return@LaunchedEffect
        model.load(app.api)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PersonalRunsSheet(app: AppModel, model: PersonalRunsModel, onDismiss: () -> Unit) {
    val scope = rememberCoroutineScope()
    var refreshing by remember { mutableStateOf(false) }
    // `.presentationDetents([.medium, .large])`
    IosSheet(onDismiss, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true, background = Theme.Personal.page) {
        NavBar(
            title = { NavTitle("Running Tasks") },
            trailing = { NavTextButton("Done") { onDismiss() } },
        )
        PullToRefreshBox(
            isRefreshing = refreshing,
            onRefresh = {
                refreshing = true
                scope.launch {
                    model.load(app.api)
                    refreshing = false
                }
            },
            modifier = Modifier.fillMaxWidth().weight(1f, fill = false),
        ) {
            val tasks = if (model.loaded && !model.needsMacUpdate) model.tasks(app.agents) else emptyList()
            val lines = remember(tasks) { RunLine.lines(tasks) }
            val paint = rememberCardPaint(22.dp)
            // Lazy, and each row an item of its own: thirty of them were
            // built in the frame that brings the sheet in (postmortem/729).
            LazyColumn(Modifier.fillMaxWidth(), contentPadding = PaddingValues(horizontal = Theme.Spacing.gutter)) {
                if (!model.loaded) {
                    item("loading", "loading") {
                        Box(Modifier.fillMaxWidth().padding(top = 60.dp, bottom = 60.dp), contentAlignment = Alignment.Center) {
                            Spinner(20.dp, Theme.Personal.muted)
                        }
                    }
                } else if (model.needsMacUpdate) {
                    item("old", "empty") {
                        Empty(
                            "arrow.down.circle.fill", "Update Alma on your computer",
                            "Background runs show here with Alma v0.4.408 or later on your computer.",
                        )
                    }
                } else {
                    items(lines, { it.key }, { it.kind }) { Line(app, it, paint, onDismiss) }
                }
                item("foot", "foot") { Spacer(Modifier.padding(bottom = 24.dp).iosBottomSafeArea()) }
            }
        }
    }
}

/** The list as it is drawn, one line an item: a section's name, a task (a strip of its card), nothing running. */
internal data class RunLine(
    val key: String,
    val kind: Kind,
    val title: String = "",
    val task: PersonalTask? = null,
    /** A card's first and last strip have its corners; the list's first name has nothing above it to stand off from. */
    val first: Boolean = false,
    val last: Boolean = false,
) {
    enum class Kind { Empty, Title, Task }

    companion object {
        /** How many of the finished ones show. */
        private const val RECENT = 30

        fun lines(tasks: List<PersonalTask>): List<RunLine> {
            val (active, over) = tasks.partition { it.isActive }
            val out = ArrayList<RunLine>(active.size + RECENT + 2)
            // A list takes a key only once, and a chat can be followed twice.
            val seen = HashSet<String>()
            fun section(title: String, list: List<PersonalTask>) {
                out += RunLine(title, Kind.Title, title = title, first = out.isEmpty())
                list.forEachIndexed { i, task ->
                    var key = task.id
                    var n = 2
                    while (!seen.add(key)) key = "${task.id}#${n++}"
                    out += RunLine(key, Kind.Task, task = task, first = i == 0, last = i == list.size - 1)
                }
            }
            if (active.isEmpty()) out += RunLine("nothing", Kind.Empty) else section("In progress", active)
            if (over.isNotEmpty()) section("Recent", over.take(RECENT))
            return out
        }
    }
}

@Composable
private fun Line(app: AppModel, line: RunLine, paint: CardPaint, dismiss: () -> Unit) {
    when (line.kind) {
        RunLine.Kind.Empty -> Empty("checkmark.circle", "Nothing running", "Routines, work you hand to Alma and its herdr chats show here while they run.")
        RunLine.Kind.Title -> T(
            line.title, sysFont(13, FontWeight.Medium), Theme.Personal.mutedOnPage,
            Modifier.padding(start = 4.dp, top = if (line.first) 0.dp else 18.dp, bottom = 8.dp),
        )
        RunLine.Kind.Task -> CardStrip(paint, first = line.first, last = line.last) {
            when (val task = line.task) {
                is PersonalTask.Run -> RunRow(app, task.run, dismiss)
                is PersonalTask.Herdr -> ChatRow(app, task.chat, dismiss)
                null -> {}
            }
            if (!line.last) Hairline0()
        }
    }
}

@Composable
private fun Empty(symbol: String, title: String, text: String) {
    Column(
        Modifier.fillMaxWidth().padding(vertical = 28.dp, horizontal = 16.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Sym(symbol, 28.dp, Theme.Personal.muted)
        T(title, sysFont(16, FontWeight.SemiBold), Theme.Personal.ink)
        T(text, sysFont(13), Theme.Personal.muted, align = TextAlign.Center)
    }
}

@Composable
private fun RunRow(app: AppModel, run: BackgroundRun, dismiss: () -> Unit) {
    val id = run.threadId
    TaskRow(run.status, run.statusLabel, run.title, detail(run), opens = id != null) {
        if (id == null) return@TaskRow
        dismiss()
        // Over the Alma page, so Back returns to it.
        app.open(id, push = true)
    }
}

@Composable
private fun ChatRow(app: AppModel, chat: FollowedHerdrChat, dismiss: () -> Unit) {
    val status = PersonalTask.status(chat)
    val label = when (status) {
        BackgroundRun.Status.Running -> "Working"
        BackgroundRun.Status.Waiting -> "Needs input"
        else -> "Stopped"
    }
    val kind = AgentKind.entries.firstOrNull { it.raw == chat.agent }
    val title = chat.title?.takeIf { it.isNotEmpty() }
        ?: chat.task.ifEmpty { "${kind?.title ?: chat.agent} is on it" }
    TaskRow(status, label, title, detail(chat, title), opens = true) {
        dismiss()
        // The chat itself, over the Alma page.
        app.open(AgentRoute.pane(chat.paneId), push = true)
    }
}

@Composable
private fun TaskRow(
    status: BackgroundRun.Status, statusLabel: String, title: String, detail: String,
    opens: Boolean, open: () -> Unit,
) {
    Row(
        Modifier.fillMaxWidth()
            .pressableRow(enabled = opens) {
                Haptics.selection()
                open()
            }
            .padding(vertical = 11.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        BreathingDot(
            tint(status), 8.dp,
            breathing = status == BackgroundRun.Status.Running && !LocalReduceMotion.current,
            modifier = Modifier.padding(top = 6.dp),
        )
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                T(title, sysFont(15, FontWeight.Medium), Theme.Personal.ink, Modifier.weight(1f), maxLines = 2)
                T(statusLabel, sysFont(13, FontWeight.Medium), tint(status), maxLines = 1)
            }
            T(detail, sysFont(13), Theme.Personal.muted, Modifier.fillMaxWidth(), maxLines = 2)
        }
        if (opens) Box(Modifier.padding(top = 4.dp)) { Sym("chevron.right", 12.dp, Theme.Personal.muted) }
    }
}

private fun whenText(d: Instant): String {
    val zone = ZoneId.systemDefault()
    val local = d.atZone(zone)
    return if (local.toLocalDate() == LocalDate.now(zone)) {
        local.format(DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT))
    } else {
        local.format(DateTimeFormatter.ofLocalizedDateTime(FormatStyle.MEDIUM, FormatStyle.SHORT))
    }
}

/** "Herdr chat · <workspace> · <when> — <what it was asked>", the ask left
 *  out when it is already the title. */
private fun detail(chat: FollowedHerdrChat, shown: String): String {
    val bits = mutableListOf("Herdr chat")
    if (chat.workspace.isNotEmpty()) bits += chat.workspace
    chat.startedAt?.let { bits += whenText(it) }
    val head = bits.joinToString(" · ")
    return if (chat.task.isNotEmpty() && chat.task != shown) "$head — ${chat.task}" else head
}

private fun detail(run: BackgroundRun): String {
    val bits = mutableListOf(run.kindLabel)
    run.startedAt?.let { bits += whenText(it) }
    val head = bits.joinToString(" · ")
    val live = if (run.status == BackgroundRun.Status.Running || run.status == BackgroundRun.Status.Waiting) run.progress else null
    val text = run.error ?: run.summary ?: live
    return if (!text.isNullOrEmpty()) "$head — $text" else head
}
