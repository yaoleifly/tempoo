// The Swarm panel of a herdr chat: the strip above the composer while the
// chat's pane is in a swarm, and the sheet it opens (Overview, Board,
// Members, Graph). Monochrome; the accent only for what is about the person,
// and the waiting tone for a member that waits on them. Port of the desktop's
// hdc_swarm.go, in step with iOS's AgentSwarmSheet.swift; the model and words are in AgentSwarmModels.kt.

package me.yetone.alma.agents

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.HourglassEmpty
import androidx.compose.material3.Icon
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.repeatOnLifecycle
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import kotlin.math.roundToInt
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.BreathingDot
import me.yetone.alma.design.IosAlert
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosSheet
import me.yetone.alma.design.LocalNav
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.Motion
import me.yetone.alma.design.SegmentedPicker
import me.yetone.alma.design.SwipeAction
import me.yetone.alma.design.SwipeRow
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.medium
import me.yetone.alma.design.plainEffects
import me.yetone.alma.design.pressable
import me.yetone.alma.design.pressableRow
import me.yetone.alma.design.semibold
import me.yetone.alma.design.sysFont
import me.yetone.alma.networking.Backend
import me.yetone.alma.support.JsonValue

/** What the panel asks the computer to do; each is followed by a fresh read. */
class SwarmActions(
    val post: (String) -> Unit = {},
    val kill: (String) -> Unit = {},
    val end: () -> Unit = {},
    val openPane: (String) -> Unit = {},
)

/** The strip and its sheet for a herdr chat, following the pane's swarm
 *  while the chat is on screen. */
@Composable
fun AgentSwarmBar(
    backend: Backend, model: AgentSwarmModel, modifier: Modifier = Modifier,
    /** Folded away for now (a phone's keyboard is up); the panel stays. */
    hidden: Boolean = false,
) {
    val computer = LocalHerdrComputer.current
    val lifecycle = androidx.lifecycle.compose.LocalLifecycleOwner.current.lifecycle
    LaunchedEffect(model, backend) {
        lifecycle.repeatOnLifecycle(androidx.lifecycle.Lifecycle.State.STARTED) { model.run(backend) }
    }
    var open by remember { mutableStateOf(false) }
    // The last swarm shown, so the strip can leave as it was.
    var last by remember { mutableStateOf(model.snap) }
    model.snap?.let { last = it }
    androidx.compose.animation.AnimatedVisibility(model.snap != null && !hidden, enter = floatUpEnter(), exit = floatUpExit()) {
        val snap = last ?: return@AnimatedVisibility
        Box(modifier) {
            AgentSwarmStrip(snap) {
                model.tab = if (snap.mentions > 0) "board" else "overview"
                model.jump++
                open = true
            }
        }
    }
    if (model.snap == null) open = false
    if (open) {
        val scope = rememberCoroutineScope()
        val nav = LocalNav.current
        val actions = remember(model, backend) {
            SwarmActions(
                post = { text ->
                    val body = model.postBody(text) ?: return@SwarmActions
                    model.draft = ""
                    model.jump++
                    scope.launch { model.call(backend, "/api/herdr/swarm/post", body) }
                },
                kill = { name ->
                    val id = model.snap?.swarm?.id ?: return@SwarmActions
                    scope.launch { model.call(backend, "/api/herdr/swarm/kill", JsonValue.of("as" to Swarm.YOU, "id" to id, "name" to name)) }
                },
                end = {
                    val id = model.snap?.swarm?.id ?: return@SwarmActions
                    scope.launch { model.call(backend, "/api/herdr/swarm/end", JsonValue.of("id" to id)) }
                },
                openPane = { pane -> open = false; nav?.push(AgentRoute.pane(HerdrScope.scoped(pane, computer))) },
            )
        }
        IosSheet(onDismiss = { open = false }, page = true) {
            AgentSwarmPanel(model, actions, Modifier.fillMaxWidth().fillMaxHeight(0.94f))
        }
    }
}

// ---- Colours ----

/** A state's dot. Monochrome, but for what waits on the person: the accent
 *  is graphite, too near the working ones' ink to tell apart. */
@Composable
internal fun swarmStateColor(state: String): Color = when (state) {
    "working" -> Theme.Palette.foreground
    "blocked" -> Theme.Status.waiting
    "starting" -> Theme.Palette.mutedForeground
    "stopped", "killed" -> Theme.Palette.mutedForeground.copy(alpha = 0.35f)
    else -> Theme.Palette.mutedForeground.copy(alpha = 0.55f)
}

/** The panel's greys: the text's own colour, thinned. */
private val swarmFill: Color @Composable get() = Theme.Palette.foreground.copy(alpha = 0.06f)
private val swarmPicked: Color @Composable get() = Theme.Palette.foreground.copy(alpha = 0.09f)
private val swarmLine: Color @Composable get() = Theme.Palette.foreground.copy(alpha = 0.08f)

/** A piece of the progress bar, and its dot in the key. */
@Composable
private fun swarmStandingColor(standing: String): Color = when (standing) {
    "done" -> Theme.Palette.foreground
    "working" -> Theme.Palette.foreground.copy(alpha = 0.45f)
    "blocked" -> Theme.Status.waiting
    "waiting" -> Theme.Palette.foreground.copy(alpha = 0.16f)
    else -> Theme.Palette.foreground.copy(alpha = 0.07f)
}

private val hhmm = DateTimeFormatter.ofPattern("HH:mm")
internal fun swarmClock(t: Instant?): String = t?.atZone(ZoneId.systemDefault())?.format(hhmm) ?: ""

private val ease = Motion.enter

// ---- The strip ----

@Composable
fun AgentSwarmStrip(snap: SwarmSnap, onOpen: () -> Unit) {
    val s = snap.swarm
    val done = s.done != null
    val needs = !done && snap.mentions + snap.blocked > 0
    val workers = snap.workers.size
    val fg = Theme.Palette.foreground
    val muted = Theme.Palette.mutedForeground
    Row(
        Modifier.fillMaxWidth().height(44.dp)
            .floatingChrome(CircleShape)
            .pressable(scale = 0.98f, onClick = onOpen)
            .semantics { contentDescription = SwarmL.open }
            .padding(start = 16.dp, end = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        val live = snap.members.filter { !it.killed }
        Row(horizontalArrangement = Arrangement.spacedBy(3.dp), verticalAlignment = Alignment.CenterVertically) {
            live.take(8).forEach { m ->
                SwarmDot(m.state, 7.dp)
            }
            if (live.size > 8) T("+${live.size - 8}", sysFont(11, FontWeight.Medium), muted)
        }
        // Title over its counts: a phone's strip has no room for both in a line.
        Column(Modifier.weight(1f)) {
            T(snap.title, sysFont(13, FontWeight.SemiBold), fg, maxLines = 1)
            val meta = if (done) SwarmL.done
            else SwarmL.working(s.count("working") + s.count("starting")) + " · " + SwarmL.waiting(s.count("waiting"))
            T(meta, sysFont(11), muted, maxLines = 1)
        }
        if (needs) {
            Row(
                Modifier.clip(CircleShape).background(Theme.Status.waiting.copy(alpha = 0.12f)).padding(horizontal = 8.dp, vertical = 3.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Box(Modifier.size(5.dp).background(Theme.Status.waiting, CircleShape))
                T(SwarmL.needsYou, sysFont(12, FontWeight.SemiBold), Theme.Status.waiting, maxLines = 1)
            }
        }
        SwarmRing(snap.doneWorkers, workers, 16.dp)
        T("${snap.doneWorkers}/$workers", sysFont(12, FontWeight.Medium).copy(fontFeatureSettings = "tnum"), muted)
        Sym("chevron.right", 13.dp, muted)
    }
}

@Composable
private fun SwarmRing(done: Int, total: Int, size: Dp) {
    val target = if (total > 0) done.toFloat() / total else 0f
    val f by animateFloatAsState(target, tween(280, easing = ease), label = "swarm-ring")
    val track = Theme.Palette.muted
    val fg = Theme.Palette.foreground
    Canvas(Modifier.size(size)) {
        val w = 2.2.dp.toPx()
        drawCircle(track, radius = (this.size.minDimension - w) / 2, style = Stroke(w))
        if (f > 0f) drawArc(fg, -90f, 360f * f, false, topLeft = Offset(w / 2, w / 2), size = androidx.compose.ui.geometry.Size(this.size.width - w, this.size.height - w), style = Stroke(w, cap = StrokeCap.Round))
    }
}

// ---- The sheet ----

private val tabs = listOf("overview", "board", "members", "graph")

@Composable
fun AgentSwarmPanel(model: AgentSwarmModel, actions: SwarmActions, modifier: Modifier = Modifier) {
    val snap = model.snap ?: return
    Column(modifier) {
        SwarmHeader(model, snap)
        Box(Modifier.weight(1f).fillMaxWidth()) {
            when (model.tab) {
                "board" -> SwarmBoard(model, snap, actions)
                "members" -> SwarmMembers(model, snap, actions)
                "graph" -> AgentSwarmGraph(model, snap, Modifier.fillMaxSize())
                else -> SwarmOverview(model, snap, actions)
            }
        }
    }
}

@Composable
private fun SwarmHeader(model: AgentSwarmModel, snap: SwarmSnap) {
    Column(Modifier.fillMaxWidth().padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 8.dp)) {
        T(snap.title, IosFont.headline, Theme.Palette.foreground, maxLines = 1)
        val meta = buildList {
            add(SwarmL.workers(snap.workers.size))
            add(SwarmL.posts(snap.total))
            snap.swarm.createdAt?.let { add(SwarmL.since(swarmClock(it))) }
        }.joinToString(" · ")
        T(meta, IosFont.caption, Theme.Palette.mutedForeground, maxLines = 1, modifier = Modifier.padding(top = 2.dp))
        model.error?.let { T(it, IosFont.footnote, Theme.Palette.destructive, modifier = Modifier.padding(top = 4.dp)) }
        Spacer(Modifier.height(12.dp))
        SegmentedPicker(
            tabs, model.tab,
            label = { id -> SwarmL.tab(id) + if (id == "board" && snap.mentions > 0) " · ${snap.mentions}" else "" },
            onSelect = { id ->
                if (id == "board") model.jump++
                model.tab = id
            },
        )
    }
}

// ---- Overview ----

@Composable
private fun SwarmOverview(model: AgentSwarmModel, snap: SwarmSnap, actions: SwarmActions) {
    val fg = Theme.Palette.foreground
    val muted = Theme.Palette.mutedForeground
    Column(
        Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp).padding(top = 10.dp, bottom = 32.dp),
        verticalArrangement = Arrangement.spacedBy(24.dp),
    ) {
        // What it is for. The header says its name: only a goal by another
        // name is said again.
        val title = snap.plan?.goalTitle?.takeIf { it.isNotEmpty() && it != snap.title }
        val line = snap.plan?.goalLine?.takeIf { it.isNotEmpty() }
        if (title != null || line != null) {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                title?.let { T(it, IosFont.headline, fg) }
                line?.let { T(it, IosFont.subheadline, if (title != null) muted else fg.copy(alpha = 0.88f)) }
            }
        }
        snap.swarm.done?.let { d ->
            Row(
                Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(swarmFill).padding(horizontal = 14.dp, vertical = 12.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                SwarmTick(16.dp, Modifier.padding(top = 1.dp))
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                    T(SwarmL.finished, IosFont.subheadline.semibold, fg)
                    if (d.summary.isNotEmpty()) T(d.summary, IosFont.subheadline, muted)
                }
            }
        }
        if (snap.workers.isNotEmpty()) SwarmProgress(snap)
        Column {
            Swarm.sections(snap).forEachIndexed { i, sec ->
                if (i > 0) Box(Modifier.padding(top = 10.dp, bottom = 16.dp).fillMaxWidth().height(1.dp).background(swarmLine))
                Row(Modifier.padding(bottom = 4.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    T(sec.title, IosFont.footnote.medium, muted, maxLines = 1)
                    if (sec.goal.isNotEmpty()) T(sec.goal, IosFont.footnote, Theme.Text.tertiary, maxLines = 1, modifier = Modifier.weight(1f))
                }
                sec.members.forEach { m -> SwarmTaskRow(snap, m, actions) }
            }
        }
        if (snap.swarm.done == null) SwarmEndButton(model, actions, Modifier.align(Alignment.End))
    }
}

/** How far the swarm is: a bar with a piece for every worker, and beneath it
 *  how many stand where. Nobody waiting on the person or stopped is not said. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SwarmProgress(snap: SwarmSnap) {
    val fg = Theme.Palette.foreground
    val muted = Theme.Palette.mutedForeground
    val total = snap.workers.size
    val pieces = remember(snap) { snap.workers.map(Swarm::standing).sortedBy(Swarm.standings::indexOf) }
    Column(
        Modifier.clearAndSetSemantics { contentDescription = SwarmL.progress + ", " + SwarmL.ofDone(snap.doneWorkers, total) },
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(Modifier.fillMaxWidth().height(4.dp), horizontalArrangement = Arrangement.spacedBy(if (total > 24) 1.dp else 3.dp)) {
            pieces.forEach { k ->
                val c by animateColorAsState(swarmStandingColor(k), tween(280, easing = Motion.move), label = "swarm-piece")
                Box(Modifier.weight(1f).fillMaxHeight().clip(CircleShape).background(c))
            }
        }
        Row(horizontalArrangement = Arrangement.spacedBy(14.dp)) {
            FlowRow(Modifier.weight(1f), horizontalArrangement = Arrangement.spacedBy(14.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                for (k in Swarm.standings.drop(1)) {
                    val n = pieces.count { it == k }
                    if (n > 0) Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        Box(Modifier.size(6.dp).background(swarmStandingColor(k), CircleShape))
                        T(SwarmL.state(k), IosFont.footnote, muted, maxLines = 1)
                        T("$n", IosFont.footnote.medium.copy(fontFeatureSettings = "tnum"), fg, maxLines = 1)
                    }
                }
            }
            T(SwarmL.ofDone(snap.doneWorkers, total), IosFont.footnote.copy(fontFeatureSettings = "tnum"), muted, maxLines = 1)
        }
    }
}

/** A worker and what it has to do; while it works, what it does now. */
@Composable
private fun SwarmTaskRow(snap: SwarmSnap, m: SwarmMember, actions: SwarmActions) {
    val task = if (m.state == "working" && m.activity != null) m.activity else snap.plan?.tasks?.get(m.name) ?: m.brief
    Row(
        Modifier.fillMaxWidth()
            .then(if (m.pane != null) Modifier.pressableRow { actions.openPane(m.pane) } else Modifier)
            .semantics { contentDescription = SwarmL.openChat(m.name) }
            .padding(vertical = 9.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Box(Modifier.width(14.dp).height(18.dp), contentAlignment = Alignment.Center) {
            if (m.done) SwarmTick(14.dp) else SwarmDot(m.state, 7.dp)
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                T(m.name, IosFont.subheadline.semibold, Theme.Palette.foreground, maxLines = 1, modifier = Modifier.weight(1f))
                SwarmStateNote(m)
            }
            task?.let { T(it, IosFont.footnote, if (m.done) Theme.Text.tertiary else Theme.Palette.mutedForeground, maxLines = 2) }
        }
    }
}

/** A member's state in a word, when it is news: one at work shows its
 *  breathing dot and what it does, one done its tick. */
@Composable
private fun SwarmStateNote(m: SwarmMember) {
    if (m.done || m.state == "working") return
    T(SwarmL.state(m.state), IosFont.caption, if (m.state == "blocked") Theme.Status.waiting else Theme.Palette.mutedForeground, maxLines = 1)
}

@Composable
private fun SwarmEndButton(model: AgentSwarmModel, actions: SwarmActions, modifier: Modifier) {
    val armed = model.armed == "end"
    LaunchedEffect(armed) { if (armed) { delay(3_000); if (model.armed == "end") model.armed = null } }
    val d = Theme.Palette.destructive
    Box(
        modifier.height(34.dp).clip(CircleShape)
            .background(if (armed) d.copy(alpha = 0.1f) else swarmFill)
            .pressable(enabled = !model.sending) {
                if (armed) { model.armed = null; actions.end() } else model.armed = "end"
            }
            .padding(horizontal = 16.dp),
        contentAlignment = Alignment.Center,
    ) {
        T(if (armed) SwarmL.endConfirm else SwarmL.end, IosFont.footnote.semibold, if (armed) d else Theme.Palette.foreground, maxLines = 1)
    }
}

// ---- Avatars and marks ----

/** A state's dot, breathing while it works: never down to the grey of one
 *  that waits. */
@Composable
private fun SwarmDot(state: String, size: Dp) {
    BreathingDot(swarmStateColor(state), size, breathing = state == "working" && !plainEffects, low = 0.6f)
}

/** Done: a tick cut out of a solid disc. */
@Composable
private fun SwarmTick(size: Dp, modifier: Modifier = Modifier) {
    val fg = Theme.Palette.foreground
    val bg = Theme.Palette.background
    Canvas(modifier.size(size)) { swarmTick(center, this.size.minDimension / 2, fg, bg) }
}

internal fun DrawScope.swarmTick(at: Offset, r: Float, fill: Color, ink: Color) {
    drawCircle(fill, r, at)
    val check = Path().apply {
        moveTo(at.x - r * 0.42f, at.y + r * 0.03f)
        lineTo(at.x - r * 0.10f, at.y + r * 0.35f)
        lineTo(at.x + r * 0.43f, at.y - r * 0.28f)
    }
    drawPath(check, ink, style = Stroke(r * 0.23f, cap = StrokeCap.Round, join = StrokeJoin.Round))
}

/** A member's monogram: the coordinator solid, the person in the accent, the
 *  monitor an hourglass, every worker the same quiet disc. With [member], its
 *  state on the disc's shoulder, cut out of the page. */
@Composable
internal fun SwarmAvatar(
    name: String, size: Dp, coordinator: Boolean = name == Swarm.COORD, member: SwarmMember? = null,
    // On a filled row, whose fill is the plain disc's own colour: the disc
    // takes the page's instead.
    onFill: Boolean = false,
) {
    val fg = Theme.Palette.foreground
    val bg = Theme.Palette.background
    val (fill, ink) = when {
        name == Swarm.YOU -> Theme.Palette.primary to Theme.Palette.primaryForeground
        coordinator -> fg to bg
        else -> (if (onFill) bg else Theme.Palette.muted) to fg.copy(alpha = 0.85f)
    }
    Box(Modifier.size(size)) {
        Box(Modifier.fillMaxSize().background(fill, CircleShape), contentAlignment = Alignment.Center) {
            if (name == Swarm.MONITOR) Icon(Icons.Outlined.HourglassEmpty, null, Modifier.size(size * 0.5f), tint = Theme.Palette.mutedForeground)
            else T(Swarm.initial(name), sysFont((size.value * 0.42f).roundToInt(), FontWeight.SemiBold), ink)
        }
        if (member != null && !member.killed) {
            val cut = if (member.done) 17.dp else 12.dp
            Box(
                Modifier.offset(size * 0.85f - cut / 2, size * 0.85f - cut / 2).size(cut).background(bg, CircleShape),
                contentAlignment = Alignment.Center,
            ) { if (member.done) SwarmTick(13.dp) else SwarmDot(member.state, 8.dp) }
        }
    }
}

// ---- Board ----

@Composable
private fun SwarmBoard(model: AgentSwarmModel, snap: SwarmSnap, actions: SwarmActions) {
    val muted = Theme.Palette.mutedForeground
    val chans = snap.channels.filter { !it.archived && it.name != "main" }
    val channel = model.channel
    val posts = remember(snap, channel) { if (channel.isEmpty()) snap.posts else snap.posts.filter { it.channelName == channel } }
    // The long posts opened up, by seq: one scrolled away and back stays open.
    val opened = remember(snap.swarm.id) { mutableStateMapOf<Int, Boolean>() }
    val list = rememberLazyListState()
    val atEnd by remember { derivedStateOf { val l = list.layoutInfo; val last = l.visibleItemsInfo.lastOrNull(); last == null || last.index >= l.totalItemsCount - 2 } }
    // Follow new posts when already at the end; jump there when asked.
    var wasAtEnd by remember { mutableStateOf(true) }
    LaunchedEffect(list) { snapshotFlow { atEnd }.distinctUntilChanged().collect { wasAtEnd = it } }
    LaunchedEffect(posts.lastOrNull()?.seq) {
        if (posts.isNotEmpty() && wasAtEnd) list.animateScrollToItem(posts.size)
    }
    LaunchedEffect(model.jump, channel) { if (posts.isNotEmpty()) list.scrollToItem(posts.size) }
    Column(Modifier.fillMaxSize()) {
        if (chans.isNotEmpty()) {
            Row(
                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(start = 8.dp, end = 8.dp, top = 4.dp, bottom = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                SwarmChip(SwarmL.allChannels, channel.isEmpty()) { model.channel = "" }
                SwarmChip("#main", channel == "main") { model.channel = "main" }
                chans.forEach { c -> SwarmChip("#${c.name}", channel == c.name) { model.channel = c.name } }
            }
        }
        BoxWithConstraints(Modifier.weight(1f).fillMaxWidth()) {
        val textWidth = maxWidth.value - PostInset
        LazyColumn(Modifier.fillMaxSize(), state = list) {
            if (posts.isEmpty()) {
                item { T(SwarmL.noPosts, IosFont.subheadline, muted, modifier = Modifier.fillMaxWidth().padding(40.dp), align = androidx.compose.ui.text.style.TextAlign.Center) }
            } else if (posts.first().seq > 1 && snap.total > snap.posts.size) {
                item { T(SwarmL.older, IosFont.caption2, muted, modifier = Modifier.padding(horizontal = 20.dp, vertical = 8.dp)) }
            }
            items(posts.size, key = { posts[it].seq }) { i ->
                val p = posts[i]
                SwarmPostRow(p, i > 0 && Swarm.grouped(posts[i - 1], p), textWidth, model.arrived[p.seq], opened[p.seq] == true) {
                    opened[p.seq] = opened[p.seq] != true
                }
            }
            item { Spacer(Modifier.height(14.dp)) }
        }
        }
        SwarmComposer(model, snap, channel, actions)
    }
}

@Composable
private fun SwarmChip(label: String, on: Boolean, onClick: () -> Unit) {
    Box(
        Modifier.height(28.dp).clip(CircleShape)
            .background(if (on) swarmPicked else Color.Transparent)
            .pressable(onClick = onClick)
            .padding(horizontal = 12.dp),
        contentAlignment = Alignment.Center,
    ) {
        T(label, IosFont.footnote.medium, if (on) Theme.Palette.foreground else Theme.Palette.mutedForeground, maxLines = 1)
    }
}

private val PostAvatar = 28.dp

/** What a post's row takes beside its text, in dp: the page's edges and its
 *  own, the avatar and its gap. */
private const val PostInset = 2 * (12 + 8) + 28 + 10

@Composable
private fun SwarmPostRow(p: SwarmPost, grouped: Boolean, width: Float, arrivedAt: Long?, open: Boolean, toggle: () -> Unit) {
    val fg = Theme.Palette.foreground
    val muted = Theme.Palette.mutedForeground
    val reduce = LocalReduceMotion.current
    // A post that just came in rises into place.
    val fresh = arrivedAt != null && System.currentTimeMillis() - arrivedAt < 1_500
    val rise = remember(p.seq) { Animatable(if (fresh) 0f else 1f) }
    LaunchedEffect(p.seq) { if (rise.value < 1f) rise.animateTo(1f, tween(260, easing = ease)) }
    val px = with(LocalDensity.current) { 10.dp.toPx() }
    val quiet = p.kind == "stall" || p.kind == "nudge" || p.kind == "system"
    val text = remember(p.text) { p.text.trim() }
    val scale = LocalDensity.current.fontScale
    val long = remember(text, width, scale) { Swarm.isLong(text, width, 15f * scale) }
    Row(
        Modifier.fillMaxWidth()
            .graphicsLayer {
                alpha = rise.value
                if (!reduce) translationY = (1f - rise.value) * px
            }
            .padding(start = 12.dp, end = 12.dp, top = if (grouped) 2.dp else 12.dp)
            .clip(RoundedCornerShape(12.dp))
            .background(if (p.names(Swarm.YOU)) swarmFill else Color.Transparent)
            .padding(horizontal = 8.dp, vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        // Under the same author's last one: headed once, its number in the
        // avatar's place.
        if (grouped) Box(Modifier.width(PostAvatar).height(18.dp), contentAlignment = Alignment.Center) { SwarmNumber(p.seq) }
        else SwarmAvatar(p.agent, PostAvatar, onFill = p.names(Swarm.YOU))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            if (!grouped) Row(verticalAlignment = Alignment.CenterVertically) {
                Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                    T(if (p.agent == Swarm.YOU) SwarmL.you else p.agent, IosFont.subheadline.semibold, fg, maxLines = 1, modifier = Modifier.weight(1f, fill = false))
                    SwarmL.badge(p.kind)?.let { SwarmBadge(it, done = p.kind == "done") }
                    if (p.channelName != "main") T("#${p.channelName}", IosFont.caption, muted, maxLines = 1)
                    T(swarmClock(p.time), IosFont.caption.copy(fontFeatureSettings = "tnum"), Theme.Text.tertiary, maxLines = 1)
                }
                SwarmNumber(p.seq)
            }
            BasicText(
                swarmAnnotated(text),
                style = IosFont.subheadline.copy(color = if (quiet) muted else fg.copy(alpha = 0.9f), lineHeight = 21.sp),
                maxLines = if (long && !open) Swarm.CLAMP else Int.MAX_VALUE,
                overflow = TextOverflow.Ellipsis,
            )
            if (long) T(
                if (open) SwarmL.less else SwarmL.more, IosFont.footnote.medium, muted,
                modifier = Modifier.pressable(onClick = toggle).padding(top = 4.dp, bottom = 4.dp, end = 24.dp),
            )
        }
    }
}

/** What a #ref in another post means. */
@Composable
private fun SwarmNumber(seq: Int) {
    T("#$seq", IosFont.caption2.copy(fontFeatureSettings = "tnum"), Theme.Palette.mutedForeground.copy(alpha = 0.6f), maxLines = 1)
}

@Composable
private fun SwarmBadge(text: String, done: Boolean) {
    val ink = if (done) Theme.Palette.foreground else Theme.Palette.mutedForeground
    Row(
        Modifier.clip(RoundedCornerShape(5.dp)).background(swarmFill).padding(horizontal = 6.dp, vertical = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        if (done) Sym("checkmark", 8.dp, ink)
        T(text, IosFont.caption2.medium, ink, maxLines = 1)
    }
}

@Composable
internal fun swarmAnnotated(text: String): AnnotatedString {
    val fg = Theme.Palette.foreground
    val muted = Theme.Palette.mutedForeground
    val primary = Theme.Palette.primary
    return remember(text, fg, muted, primary) {
        buildAnnotatedString {
            for ((tok, s) in Swarm.runs(text)) when (tok) {
                Swarm.Tok.Text -> append(s)
                Swarm.Tok.Mention -> withStyle(SpanStyle(fontWeight = FontWeight.SemiBold, color = fg)) { append(s) }
                Swarm.Tok.You -> withStyle(SpanStyle(fontWeight = FontWeight.SemiBold, color = primary)) { append(s) }
                Swarm.Tok.Ref -> withStyle(SpanStyle(color = muted, textDecoration = TextDecoration.Underline)) { append(s) }
            }
        }
    }
}

@Composable
private fun SwarmComposer(model: AgentSwarmModel, snap: SwarmSnap, channel: String, actions: SwarmActions) {
    if (snap.swarm.done != null) return
    val fg = Theme.Palette.foreground
    val muted = Theme.Palette.mutedForeground
    val can = model.draft.isNotBlank() && !model.sending
    val send = { if (can) actions.post(model.draft.trim()) }
    Box(Modifier.fillMaxWidth().height(1.dp).background(swarmLine))
    Row(
        Modifier.fillMaxWidth().imePadding().padding(horizontal = 16.dp, vertical = 10.dp),
        verticalAlignment = Alignment.Bottom,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Box(
            Modifier.weight(1f).heightIn(min = 40.dp).clip(RoundedCornerShape(20.dp))
                .background(Theme.Surface.composer).padding(horizontal = 16.dp, vertical = 10.dp),
            contentAlignment = Alignment.CenterStart,
        ) {
            if (model.draft.isEmpty()) {
                T(if (channel.isEmpty() || channel == "main") SwarmL.placeholder else SwarmL.placeholderIn(channel), IosFont.subheadline, muted, maxLines = 1)
            }
            BasicTextField(
                model.draft, { model.draft = it },
                Modifier.fillMaxWidth(),
                textStyle = IosFont.subheadline.copy(color = fg),
                cursorBrush = SolidColor(Theme.Palette.primary),
                maxLines = 5,
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                keyboardActions = KeyboardActions(onSend = { send() }),
            )
        }
        Box(
            Modifier.size(40.dp).clip(CircleShape)
                .background(if (can) fg else swarmFill)
                .pressable(enabled = can) { send() }
                .semantics { contentDescription = SwarmL.send },
            contentAlignment = Alignment.Center,
        ) {
            Sym("arrow.up", 18.dp, if (can) Theme.Palette.background else muted)
        }
    }
}

// ---- Members ----

@Composable
private fun SwarmMembers(model: AgentSwarmModel, snap: SwarmSnap, actions: SwarmActions) {
    val rows = remember(snap) { Swarm.tree(snap) }
    var killing by remember { mutableStateOf<String?>(null) }
    LazyColumn(Modifier.fillMaxSize()) {
        items(rows, key = { it.first.name }) { (m, depth) ->
            val canKill = !m.isCoordinator && !m.killed && snap.swarm.done == null
            val ask = { killing = m.name }
            if (canKill) SwipeRow(
                trailing = listOf(SwipeAction(SwarmL.killConfirm, "xmark", Theme.Swipe.destructive, stays = true, action = ask)),
                fullSwipe = false, always = true,
            ) { SwarmMemberRow(m, depth, actions, ask) }
            else SwarmMemberRow(m, depth, actions, null)
        }
        item { Spacer(Modifier.height(24.dp)) }
    }
    killing?.let { name ->
        IosAlert(
            SwarmL.killAsk(name), SwarmL.killMessage,
            listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton(SwarmL.killConfirm, AlertButton.Role.Destructive) { if (!model.sending) actions.kill(name) },
            ),
            onDismiss = { killing = null },
        )
    }
}

private val MemberAvatar = 34.dp

@Composable
private fun SwarmMemberRow(m: SwarmMember, depth: Int, actions: SwarmActions, kill: (() -> Unit)?) {
    val fg = Theme.Palette.foreground
    val muted = Theme.Palette.mutedForeground
    val reads = SwarmL.openChat(m.name)
    Row(
        Modifier.fillMaxWidth()
            .background(Theme.Palette.background)
            .graphicsLayer { alpha = if (m.killed) 0.45f else 1f }
            .then(if (m.pane != null && !m.killed) Modifier.pressableRow(onLongClick = kill) { actions.openPane(m.pane) }.semantics { onClick(reads, null) } else Modifier)
            // A helper's disc under its worker's name.
            .padding(start = 20.dp + (MemberAvatar + 12.dp) * depth.coerceAtMost(3), end = 20.dp, top = 9.dp, bottom = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        SwarmAvatar(m.name, MemberAvatar, m.isCoordinator, m)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                BasicText(
                    m.name,
                    style = IosFont.subheadline.semibold.copy(color = fg, textDecoration = if (m.killed) TextDecoration.LineThrough else null),
                    maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
                if (m.isCoordinator && m.name != Swarm.COORD) T(SwarmL.coordinator, IosFont.caption, muted, maxLines = 1)
                SwarmStateNote(m)
                if (m.unread > 0 && !m.killed) Box(
                    Modifier.widthIn(min = 17.dp).height(17.dp).clip(CircleShape).background(swarmPicked).padding(horizontal = 5.dp),
                    contentAlignment = Alignment.Center,
                ) { T("${m.unread}", IosFont.caption2.semibold.copy(fontFeatureSettings = "tnum"), fg, maxLines = 1) }
                val runs = listOfNotNull(m.agent, m.model?.let { HerdrAgentSettings.displayName(it) }).joinToString(" · ")
                T(runs, IosFont.caption, Theme.Text.tertiary, maxLines = 1, align = TextAlign.End, modifier = Modifier.weight(1f))
            }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                val line = if (m.state == "working" && m.activity != null) m.activity else m.brief ?: ""
                T(line, IosFont.footnote, muted, maxLines = 1, modifier = Modifier.weight(1f))
                if (m.posts > 0) Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(3.dp)) {
                    Sym("bubble.left", 11.dp, Theme.Text.tertiary)
                    T("${m.posts}", IosFont.caption.copy(fontFeatureSettings = "tnum"), Theme.Text.tertiary, maxLines = 1)
                }
            }
        }
    }
}
