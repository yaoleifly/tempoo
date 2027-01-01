// A lead in a chat (docs/lead.md, Clients): the strip over the composer while
// the chat leads threads, the panel it opens, the banners at the top of a
// conversation that was led or handed off, and the Hand off dialog. Shared
// by Alma chats (ChatView) and herdr chats (AgentPaneView). Monochrome and
// hairlines; the primary colour only for a thread that needs the person.

package me.yetone.alma.lead

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import me.yetone.alma.agents.AgentGlyph
import me.yetone.alma.agents.PRBadge
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.BreathingDot
import me.yetone.alma.design.Hairline
import me.yetone.alma.design.IosAlert
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosMenu
import me.yetone.alma.design.IosRow
import me.yetone.alma.design.IosSection
import me.yetone.alma.design.IosSheet
import me.yetone.alma.design.IosToggle
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.Motion
import me.yetone.alma.design.NavPath
import me.yetone.alma.design.NavStack
import me.yetone.alma.design.NavTextButton
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.pressable
import me.yetone.alma.design.pressableRow
import me.yetone.alma.design.semibold
import me.yetone.alma.design.sysFont
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.LeadApi
import me.yetone.alma.networking.LeadAsk
import me.yetone.alma.networking.LeadChild
import me.yetone.alma.networking.LeadHandoffTo
import me.yetone.alma.networking.LeadLinkRef
import me.yetone.alma.networking.LeadLinks
import me.yetone.alma.networking.LeadOpen
import me.yetone.alma.networking.LeadTargets
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics

// ---- Following a chat's links ----

/** Reads [model]'s links from [backend] while the chat is on screen (the
 *  lifecycle STARTED); nothing while it is in the background. */
@Composable
fun LeadPoll(model: LeadLinksModel, backend: Backend?) {
    backend ?: return
    val lifecycle = androidx.lifecycle.compose.LocalLifecycleOwner.current.lifecycle
    LaunchedEffect(model, backend) {
        lifecycle.repeatOnLifecycle(androidx.lifecycle.Lifecycle.State.STARTED) { model.run(LeadApi(backend)) }
    }
}

/** Opens what a card or banner points at, from a chat on the computer
 *  [served] (a pairing id; null for the one on screen). False when that is
 *  on a computer this phone can't reach. */
fun leadOpen(app: AppModel, open: LeadOpen, served: String?): Boolean {
    val servedKey = if (served == null) app.pairing?.pushKey else app.pairings.firstOrNull { it.id == served }?.pushKey
    val known = (app.pairings.mapNotNull { it.pushKey } + listOfNotNull(app.pairing?.pushKey)).toSet()
    val t = Lead.target(open, servedKey, known) ?: return false
    app.open(t.id, t.mac, push = true)
    return true
}

// ---- Motion: short, ease-out, no movement under Reduce Motion ----

@Composable
private fun leadEnter(): EnterTransition {
    val reduce = LocalReduceMotion.current
    val px = with(LocalDensity.current) { 8.dp.roundToPx() }
    val fade = fadeIn(tween(220, easing = Motion.enter))
    return if (reduce) fade else fade + slideInVertically(tween(220, easing = Motion.enter)) { px }
}

@Composable
private fun leadExit(): ExitTransition {
    val reduce = LocalReduceMotion.current
    val px = with(LocalDensity.current) { 6.dp.roundToPx() }
    val fade = fadeOut(tween(150, easing = Motion.enter))
    return if (reduce) fade else fade + slideOutVertically(tween(150, easing = Motion.enter)) { px }
}

// ---- Marks ----

/** The agent's mark: herdr's agents their own, Alma a speech bubble. */
@Composable
fun LeadAgentMark(agent: String, tint: Color, size: Dp = 14.dp) {
    if (agent == "alma") Sym("bubble.left", size - 2.dp, tint)
    else AgentGlyph(agent, tint, size)
}

/** A thread's state as a dot: working breathes, needs-you in the primary
 *  colour, done a small check, a fainter one once its work is in, the rest
 *  quiet. */
@Composable
fun LeadDot(state: String, size: Dp = 7.dp) {
    // Visual effects off (or Remove animations): no breathing.
    val reduce = me.yetone.alma.design.plainEffects
    val muted = Theme.Palette.mutedForeground
    when (Lead.tone(state)) {
        LeadTone.NeedsYou -> BreathingDot(Theme.Palette.primary, size, breathing = false)
        LeadTone.Working -> BreathingDot(Theme.Palette.foreground, size, breathing = !reduce)
        LeadTone.Starting -> BreathingDot(muted, size, breathing = !reduce)
        LeadTone.Review -> BreathingDot(muted, size, breathing = false)
        LeadTone.Merging -> BreathingDot(Theme.Status.merged, size, breathing = false)
        LeadTone.Done, LeadTone.Settled -> Box(Modifier.size(size + 4.dp), contentAlignment = Alignment.Center) {
            Sym("checkmark", size + 1.dp, if (Lead.tone(state) == LeadTone.Done) muted else muted.copy(alpha = 0.35f))
        }
        LeadTone.Quiet -> BreathingDot(muted.copy(alpha = 0.55f), size, breathing = false)
        LeadTone.Gone -> BreathingDot(muted.copy(alpha = 0.3f), size, breathing = false)
    }
}

// ---- The strip ----

/** The strip and its panel, over a chat's composer, while the chat leads a
 *  thread that isn't archived. [modeSwitch]: the panel has the Lead mode
 *  switch (Alma chats, herdr chats). */
@Composable
fun LeadBar(
    model: LeadLinksModel,
    backend: Backend?,
    modeSwitch: Boolean,
    onOpen: (LeadOpen) -> Unit,
    modifier: Modifier = Modifier,
    /** The strip folds away for now (a phone's keyboard is up); the panel stays. */
    hidden: Boolean = false,
) {
    var open by remember { mutableStateOf(false) }
    val shows = Lead.showsStrip(model.links) && !hidden
    // The last links shown, so the strip leaves as it was.
    var last by remember { mutableStateOf(model.links) }
    if (shows) last = model.links
    AnimatedVisibility(shows, enter = leadEnter(), exit = leadExit()) {
        val l = last ?: return@AnimatedVisibility
        Box(modifier) { LeadStrip(l) { Haptics.selection(); open = true } }
    }
    // Lead mode switched from a menu: the panel shows its own errors, and
    // without this one a failure there was silent.
    val error = model.error
    if (error != null && !open) {
        me.yetone.alma.design.IosAlert(
            LeadL.failed, error,
            listOf(me.yetone.alma.design.AlertButton("OK", me.yetone.alma.design.AlertButton.Role.Cancel)),
            onDismiss = { model.error = null },
        )
    }
    if (open && backend != null) {
        IosSheet(onDismiss = { open = false }, page = true) {
            LeadPanel(model, LeadApi(backend), modeSwitch, onOpen = { o -> open = false; onOpen(o) }, Modifier.fillMaxWidth().fillMaxHeight(0.94f))
        }
    }
}

@Composable
fun LeadStrip(links: LeadLinks, onOpen: () -> Unit) {
    val sort = LeadPrefs.sort
    val shown = remember(links.children, sort) { links.shown(sort) }
    val waits = Lead.waits(shown)
    val muted = Theme.Palette.mutedForeground
    Row(
        Modifier.fillMaxWidth().height(44.dp)
            .floatingChrome(CircleShape)
            .pressable(scale = 0.98f, onClick = onOpen)
            .semantics { contentDescription = LeadL.openLead }
            .padding(start = 16.dp, end = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
            shown.take(8).forEach { LeadDot(it.stands) }
            if (shown.size > 8) T("+${shown.size - 8}", sysFont(11, FontWeight.Medium), muted)
            // Lead mode on, no thread started yet.
            if (shown.isEmpty()) Sym("arrow.triangle.branch", 13.dp, muted)
        }
        val text = buildAnnotatedString {
            withStyle(SpanStyle(color = Theme.Palette.foreground)) { append(if (shown.isEmpty()) LeadL.leadMode else LeadL.threads(shown.size)) }
            if (waits != null) {
                withStyle(SpanStyle(color = muted)) { append(" · ") }
                withStyle(if (waits.onPerson) SpanStyle(color = Theme.Palette.primary, fontWeight = FontWeight.SemiBold) else SpanStyle(color = muted)) { append(waits.words) }
            }
        }
        BasicText(text, Modifier.weight(1f), style = sysFont(13, FontWeight.Medium), maxLines = 1, overflow = TextOverflow.Ellipsis)
        Sym("chevron.right", 13.dp, muted)
    }
}

// ---- The panel ----

@Composable
fun LeadPanel(model: LeadLinksModel, api: LeadApi, modeSwitch: Boolean, onOpen: (LeadOpen) -> Unit, modifier: Modifier = Modifier) {
    val path = remember { NavPath() }
    NavStack(
        path, modifier,
        root = { LeadThreads(model, api, modeSwitch, onOpen, onPick = { c -> if (model.noDetail) onOpen(c.open) else path.push(c.ref) }) },
        page = { ref -> LeadDetailPage(model, api, ref, onOpen) },
    )
}

/** The lead's own fields and its threads; a tap on one opens it in place. */
@Composable
private fun LeadThreads(model: LeadLinksModel, api: LeadApi, modeSwitch: Boolean, onOpen: (LeadOpen) -> Unit, onPick: (LeadChild) -> Unit) {
    val l = model.links ?: return
    val scope = rememberCoroutineScope()
    val leadRef = model.leadRef
    val sort = LeadPrefs.sort
    val shown = remember(l.children, sort) { l.shown(sort) }
    val archived = remember(l.children, sort) { l.archived(sort) }
    var showArchived by remember { mutableStateOf(false) }
    val archive = { c: LeadChild ->
        scope.launch { model.call { api.archive(leadRef, c.ref, !c.archived) } }
        Unit
    }
    var deleting by remember { mutableStateOf<LeadChild?>(null) }
    deleting?.let { c ->
        IosAlert(
            LeadL.deleteTitle(Lead.titleOf(c.title)), if (c.kind == "alma") LeadL.deleteAlma else LeadL.deleteAgent,
            listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton("Delete", AlertButton.Role.Destructive) { scope.launch { model.call { api.delete(leadRef, c.ref) } } },
            ),
            onDismiss = { deleting = null },
        )
    }
    LazyColumn(Modifier.fillMaxSize().imePadding()) {
        item("head") { LeadPanelHead(model, l, api, modeSwitch) }
        if (l.children.isNotEmpty()) {
            item("threads-header") {
                LeadThreadsHeader(sort) { next ->
                    if (next != sort) LeadPrefs.updateSort(next)
                }
            }
        }
        items(shown, key = { it.ref }) { c ->
            Box(Modifier.animateItem()) {
                LeadCard(c, model.ask(c), onPick = { onPick(c) }, onOpen = { onOpen(c.open) }, onArchive = { archive(c) }, onDelete = { deleting = c })
            }
        }
        if (archived.isNotEmpty()) {
            item("archived") {
                val turn by animateFloatAsState(if (showArchived) 90f else 0f, tween(200, easing = Motion.enter), label = "lead-fold")
                Row(
                    Modifier.fillMaxWidth().pressableRow { showArchived = !showArchived }.padding(horizontal = 20.dp, vertical = 14.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    T(LeadL.archived(archived.size), sysFont(13, FontWeight.Medium), Theme.Palette.mutedForeground)
                    Sym("chevron.right", 11.dp, Theme.Palette.mutedForeground, Modifier.rotate(turn))
                }
            }
            item("archived-list") {
                AnimatedVisibility(
                    showArchived,
                    enter = expandVertically(tween(220, easing = Motion.enter)) + fadeIn(tween(220, easing = Motion.enter)),
                    exit = shrinkVertically(tween(160, easing = Motion.enter)) + fadeOut(tween(160, easing = Motion.enter)),
                ) {
                    Column(Modifier.alpha(0.6f)) {
                        archived.forEach { c -> LeadCard(c, model.ask(c), onPick = { onPick(c) }, onOpen = { onOpen(c.open) }, onArchive = { archive(c) }, onDelete = { deleting = c }) }
                    }
                }
            }
        }
        item("end") { Spacer(Modifier.height(32.dp)) }
    }
}

@Composable
private fun LeadThreadsHeader(sort: LeadThreadSort, onSelect: (LeadThreadSort) -> Unit) {
    var menu by remember { mutableStateOf(false) }
    Row(
        Modifier.fillMaxWidth().padding(start = 20.dp, end = 20.dp, top = 12.dp, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        T(
            LeadL.threadsHeader,
            IosFont.footnote.semibold,
            Theme.Palette.mutedForeground,
            maxLines = 1,
            modifier = Modifier.weight(1f),
        )
        Box {
            Row(
                Modifier
                    .height(26.dp)
                    .clip(CircleShape)
                    .background(Theme.Palette.muted)
                    .border(0.5.dp, Theme.Palette.border, CircleShape)
                    .pressable(scale = 0.97f) { Haptics.selection(); menu = true }
                    .semantics { contentDescription = "${LeadL.sort}: ${sort.title}" }
                    .padding(horizontal = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                Sym("arrow.up.arrow.down", 11.dp, Theme.Palette.mutedForeground)
                T(sort.title, sysFont(12, FontWeight.Medium), Theme.Palette.foreground, maxLines = 1)
            }
            IosMenu(
                menu, { menu = false },
                LeadThreadSort.entries.map { mode ->
                    MenuItem(mode.title, mode.symbol, checked = sort == mode) {
                        Haptics.selection()
                        onSelect(mode)
                    }
                },
                alignment = Alignment.TopEnd,
                offset = DpOffset(0.dp, 30.dp),
                width = 228.dp,
                tint = Sys.label,
            )
        }
    }
}

@Composable
private fun LeadPanelHead(model: LeadLinksModel, l: LeadLinks, api: LeadApi, modeSwitch: Boolean) {
    val scope = rememberCoroutineScope()
    val lead = l.lead
    val muted = Theme.Palette.mutedForeground
    Column(Modifier.fillMaxWidth().padding(start = 20.dp, end = 20.dp, top = 6.dp, bottom = 8.dp)) {
        T(lead?.title?.trim()?.ifEmpty { null } ?: LeadL.lead, IosFont.title3.semibold, Theme.Palette.foreground, maxLines = 2)
        T(Lead.counts(l.children), IosFont.footnote, muted, maxLines = 1, modifier = Modifier.padding(top = 2.dp))
        model.error?.let { T(it, IosFont.footnote, Theme.Palette.destructive, modifier = Modifier.padding(top = 4.dp)) }
        if (lead != null) {
            // The goal, edited in place; Save shows once it differs.
            var draft by remember(lead.ref, lead.goal) { mutableStateOf(lead.goal) }
            Box(
                Modifier.padding(top = 14.dp).fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(Theme.Palette.muted)
                    .padding(horizontal = 12.dp, vertical = 10.dp),
            ) {
                if (draft.isEmpty()) T(LeadL.goal, sysFont(15), Sys.tertiaryLabel)
                BasicTextField(
                    draft, { draft = it },
                    Modifier.fillMaxWidth().heightIn(min = 20.dp),
                    textStyle = sysFont(15).copy(color = Theme.Palette.foreground),
                    cursorBrush = SolidColor(Theme.Palette.foreground),
                    maxLines = 6,
                    keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
                )
            }
            AnimatedVisibility(draft.trim() != lead.goal.trim(), enter = fadeIn(tween(150, easing = Motion.enter)), exit = fadeOut(tween(120, easing = Motion.enter))) {
                Row(Modifier.fillMaxWidth().padding(top = 8.dp), horizontalArrangement = Arrangement.End) {
                    T(
                        LeadL.save, sysFont(15, FontWeight.SemiBold), Theme.Palette.foreground,
                        modifier = Modifier.pressable(enabled = !model.busy) {
                            val g = draft.trim()
                            scope.launch { model.call { api.goal(lead.ref, g) } }
                        }.padding(horizontal = 4.dp, vertical = 2.dp),
                    )
                }
            }
        }
        if (modeSwitch) {
            Row(Modifier.fillMaxWidth().padding(top = 12.dp).height(44.dp), verticalAlignment = Alignment.CenterVertically) {
                T(LeadL.leadMode, sysFont(15), Theme.Palette.foreground, modifier = Modifier.weight(1f))
                val on = lead?.active == true
                IosToggle(on, { v ->
                    Haptics.selection()
                    scope.launch { model.call { if (v) api.start(model.ref) else api.stop(model.ref) } }
                }, enabled = !model.busy)
            }
        }
    }
    Hairline(Modifier.padding(horizontal = 20.dp))
}

private val leadWsRe = Regex("\\s+")

/** `Claude Code · Mac mini · Needs you · 3m`, the state standing out when
 *  the thread waits on the person. */
@Composable
internal fun LeadMeta(c: LeadChild, modifier: Modifier = Modifier) {
    val meta = Lead.meta(c)
    val state = LeadL.state(c.stands)
    val text = buildAnnotatedString {
        val i = meta.indexOf(state)
        if (c.stands == "needs_you" && i >= 0) {
            append(meta.substring(0, i))
            withStyle(SpanStyle(color = Theme.Palette.primary, fontWeight = FontWeight.SemiBold)) { append(state) }
            append(meta.substring(i + state.length))
        } else append(meta)
    }
    BasicText(text, modifier, style = sysFont(12).copy(color = Theme.Palette.mutedForeground), maxLines = 1, overflow = TextOverflow.Ellipsis)
}

/** One thread, with its pull request. [ask]: what it waits on the person
 *  for, shown in place of the last thing it said, as a CI that still fails is. */
@Composable
fun LeadCard(c: LeadChild, ask: LeadAsk?, onPick: () -> Unit, onOpen: () -> Unit, onArchive: () -> Unit, onDelete: () -> Unit) {
    var menu by remember { mutableStateOf(false) }
    val fg = Theme.Palette.foreground
    val muted = Theme.Palette.mutedForeground
    Box {
        Column(
            Modifier.fillMaxWidth()
                .pressableRow(onLongClick = { Haptics.impact(Haptics.Impact.Medium); menu = true }, onClick = onPick)
                .padding(horizontal = 20.dp, vertical = 12.dp),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                LeadAgentMark(c.agent, fg)
                T(Lead.titleOf(c.title), sysFont(15, FontWeight.SemiBold), fg, maxLines = 1, modifier = Modifier.weight(1f))
                LeadDot(c.stands)
            }
            Row(Modifier.padding(top = 3.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                LeadMeta(c, Modifier.weight(1f, fill = false))
                c.pr?.let { PRBadge(it) }
            }
            val why = ask?.line ?: LeadL.ciFailed.takeIf { c.ciFailed }
            val line = why ?: c.lastReply?.replace(leadWsRe, " ")?.trim()
            if (!line.isNullOrEmpty()) {
                BasicText(
                    line, Modifier.padding(top = 4.dp),
                    style = sysFont(13).copy(color = if (why != null) fg.copy(alpha = 0.82f) else muted),
                    maxLines = 2, overflow = TextOverflow.Ellipsis,
                )
            }
        }
        Hairline(Modifier.align(Alignment.BottomStart).padding(horizontal = 20.dp))
        IosMenu(
            menu, { menu = false },
            listOfNotNull(
                MenuItem(LeadL.open, "arrow.up.right") { onOpen() },
                MenuItem(if (c.archived) LeadL.unarchive else LeadL.archive, "archivebox.fill") { onArchive() },
                if (c.deletable) MenuItem(LeadL.delete, "trash", destructive = true) { onDelete() } else null,
            ),
            alignment = Alignment.TopEnd,
            offset = DpOffset((-16).dp, 40.dp),
            width = 200.dp,
            tint = Sys.label,
        )
    }
}

// ---- Banners ----

/** The banners' height, for the room a transcript leaves at its top. */
fun leadBannersRoom(links: LeadLinks?): Dp {
    val n = Lead.banners(links).size
    return if (n == 0) 0.dp else (30 * n + 6 * (n - 1) + 8).dp
}

/** One muted line per link, centred under the bar; each opens where it points. */
@Composable
fun LeadBanners(links: LeadLinks?, onOpen: (LeadOpen) -> Unit, modifier: Modifier = Modifier) {
    val banners = Lead.banners(links)
    AnimatedVisibility(banners.isNotEmpty(), modifier, enter = leadEnter(), exit = leadExit()) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(6.dp)) {
            banners.forEach { b ->
                val muted = Theme.Palette.mutedForeground
                Row(
                    Modifier.height(30.dp).widthIn(max = 520.dp)
                        .floatingChrome(CircleShape)
                        .pressable(scale = 0.98f) { onOpen(b.open) }
                        .padding(horizontal = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    val glyph = when (b) {
                        is Lead.Banner.LedBy -> "arrow.triangle.branch"
                        is Lead.Banner.From -> "arrow.uturn.backward"
                        is Lead.Banner.To -> "arrow.uturn.forward"
                    }
                    Sym(glyph, 11.dp, muted)
                    T(b.text, sysFont(12, FontWeight.Medium), muted, maxLines = 1, modifier = Modifier.weight(1f, fill = false))
                    Sym("chevron.right", 9.dp, muted)
                }
            }
        }
    }
}

// ---- Hand off ----

/** Hand the conversation [from] (`alma:<id>` / `herdr:<pane>`) off to another
 *  agent or computer: a real modal. [onDone] gets where it went. */
@Composable
fun HandOffSheet(backend: Backend, from: String, onDismiss: () -> Unit, onDone: (LeadLinkRef) -> Unit) {
    val api = remember(backend) { LeadApi(backend) }
    val scope = rememberCoroutineScope()
    var targets by remember { mutableStateOf<LeadTargets?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var agent by remember { mutableStateOf<String?>(null) }
    var computer by remember { mutableStateOf<String?>(null) }
    var folder by remember { mutableStateOf("") }
    var note by remember { mutableStateOf("") }
    var advanced by remember { mutableStateOf(false) }
    var sending by remember { mutableStateOf(false) }
    val probed = remember(from, backend) { mutableSetOf<String>() }
    LaunchedEffect(from, backend) {
        try {
            val t = api.targets(from)
            targets = t
            val installed = HandOff.installed(t, computer)
            agent = HandOff.defaultAgent(t, computer)
            folder = t.cwd ?: ""
            if (installed.isEmpty()) error = LeadL.noAgents
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            error = ErrorText.of(e, e.message ?: e.toString())
        }
    }
    fun selectComputer(next: String?) {
        computer = next
        val cur = targets ?: return
        agent = HandOff.reconcileAgent(cur, agent, next)
        if (next != null && cur.computers.firstOrNull { it.id == next }?.agents == null && probed.add(next)) {
            scope.launch {
                val fresh = try {
                    api.targets(from, next)
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Throwable) {
                    null
                } ?: return@launch
                val latest = targets ?: return@launch
                val merged = HandOff.mergeComputerAgents(latest, fresh, next)
                targets = merged
                if (computer == next) agent = HandOff.reconcileAgent(merged, agent, next)
            }
        }
    }
    val t = targets
    val chosen = agent
    fun submit() {
        val t = targets ?: return
        val a = agent ?: return
        if (sending) return
        sending = true
        error = null
        scope.launch {
            try {
                val to = HandOff.to(t, a, computer, folder)
                val r = api.handoff(from, to, note)
                Haptics.notify(Haptics.Notify.Success)
                onDone(r.target)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                error = ErrorText.of(e, e.message ?: e.toString())
            }
            sending = false
        }
    }
    IosSheet(onDismiss = onDismiss, background = Theme.Surface.grouped) {
        Box(Modifier.fillMaxWidth().height(46.dp).padding(horizontal = 16.dp)) {
            Box(Modifier.align(Alignment.CenterStart)) { NavTextButton(LeadL.cancel) { onDismiss() } }
            Box(Modifier.align(Alignment.CenterEnd)) {
                if (sending) Box(Modifier.width(64.dp), contentAlignment = Alignment.Center) { Spinner(18.dp) }
                else NavTextButton(LeadL.handOffAction, prominent = true, enabled = t != null && chosen != null, weight = FontWeight.SemiBold) { submit() }
            }
        }
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).imePadding().padding(top = 12.dp)) {
            if (t == null) {
                Box(Modifier.fillMaxWidth().height(160.dp), contentAlignment = Alignment.Center) {
                    if (error == null) Spinner() else T(error ?: "", IosFont.footnote, Theme.Palette.destructive, modifier = Modifier.padding(horizontal = 32.dp))
                }
                return@Column
            }
            val installed = HandOff.installed(t, computer)
            if (installed.isNotEmpty()) IosSection(header = LeadL.agentHeader) {
                installed.forEachIndexed { i, a ->
                    IosRow(onClick = { agent = a.id }, separator = i < installed.lastIndex) {
                        Box(Modifier.width(28.dp)) { LeadAgentMark(a.id, Sys.label, 16.dp) }
                        T(a.label, IosFont.body, Sys.label, maxLines = 1, modifier = Modifier.weight(1f))
                        if (chosen == a.id) Sym("checkmark", 15.dp, Sys.label)
                    }
                }
            }
            val hasCoding = installed.any { Lead.takesFolder(it.id) }
            // The paired computers (targets lists only the others); null is the one that answered.
            // Another computer runs coding agents; an Alma chat runs on the chat's own (Discord: jym).
            if (t.computers.isNotEmpty() && (chosen != "alma" || !hasCoding)) IosSection(header = LeadL.computerHeader) {
                val choices = listOf<Pair<String?, String>>(null to LeadL.thisComputer) + t.computers.map { it.id to it.label }
                choices.forEachIndexed { i, (id, label) ->
                    IosRow(onClick = { selectComputer(id) }, separator = i < choices.lastIndex) {
                        T(label, IosFont.body, Sys.label, maxLines = 1, modifier = Modifier.weight(1f))
                        if (computer == id) Sym("checkmark", 15.dp, Sys.label)
                    }
                }
            }
            IosSection(header = LeadL.note) {
                IosRow(separator = false) {
                    Box(Modifier.weight(1f)) {
                        if (note.isEmpty()) T(LeadL.notePlaceholder, IosFont.body, Sys.tertiaryLabel)
                        BasicTextField(
                            note, { note = it },
                            Modifier.fillMaxWidth().heightIn(min = 66.dp),
                            textStyle = IosFont.body.copy(color = Theme.Text.primary),
                            cursorBrush = SolidColor(Theme.Text.primary),
                            keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
                        )
                    }
                }
            }
            if (chosen != null && Lead.takesFolder(chosen)) {
                val turn by animateFloatAsState(if (advanced) 90f else 0f, tween(200, easing = Motion.enter), label = "handoff-adv")
                Row(
                    Modifier.fillMaxWidth().pressableRow { advanced = !advanced }.padding(horizontal = 36.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    T(LeadL.advanced, IosFont.footnote, Theme.Palette.mutedForeground)
                    Sym("chevron.right", 10.dp, Theme.Palette.mutedForeground, Modifier.rotate(turn))
                }
                AnimatedVisibility(
                    advanced,
                    enter = expandVertically(tween(220, easing = Motion.enter)) + fadeIn(tween(220, easing = Motion.enter)),
                    exit = shrinkVertically(tween(160, easing = Motion.enter)) + fadeOut(tween(160, easing = Motion.enter)),
                ) {
                    IosSection(header = LeadL.folder) {
                        IosRow(separator = false) {
                            BasicTextField(
                                folder, { folder = it },
                                Modifier.weight(1f),
                                singleLine = true,
                                textStyle = IosFont.body.copy(color = Theme.Text.primary),
                                cursorBrush = SolidColor(Theme.Text.primary),
                            )
                        }
                    }
                }
            }
            error?.let { T(it, IosFont.footnote, Theme.Palette.destructive, modifier = Modifier.padding(horizontal = 36.dp, vertical = 4.dp)) }
            Spacer(Modifier.height(24.dp))
        }
    }
}

/** The Hand off dialog's choices, apart from its views. */
object HandOff {
    /** Installed agents on [computer] (`null` = this computer), in the
     *  contract's order (unknown ones after). Keeps Alma available alongside
     *  the selected computer's installed coding agents. */
    fun installed(t: LeadTargets, computer: String? = null) = run {
        val remote = computer?.let { id -> t.computers.firstOrNull { it.id == id }?.agents }
        val base = if (remote != null) {
            buildList {
                t.agents.firstOrNull { it.id == "alma" && it.installed }?.let { add(it) }
                addAll(remote.filter { it.installed && it.id != "alma" })
            }
        } else {
            t.agents.filter { it.installed }
        }
        base.sortedBy { a -> Lead.agents.indexOf(a.id).let { if (it < 0) Int.MAX_VALUE else it } }
    }

    fun defaultAgent(t: LeadTargets, computer: String? = null): String? {
        val installed = installed(t, computer)
        return installed.firstOrNull { it.id == t.defaultAgent }?.id ?: installed.firstOrNull()?.id
    }

    /** Keeps [current] if available on [computer], else picks a coding agent
     *  available there when switching computers so the Computer section stays visible. */
    fun reconcileAgent(t: LeadTargets, current: String?, computer: String?): String? {
        val list = installed(t, computer)
        val coding = current != null && Lead.takesFolder(current)
        if ((computer == null || coding) && current != null && list.any { it.id == current }) return current
        if (computer != null || coding) {
            if (Lead.takesFolder(t.defaultAgent) && list.any { it.id == t.defaultAgent }) return t.defaultAgent
            list.firstOrNull { Lead.takesFolder(it.id) }?.let { return it.id }
        }
        return defaultAgent(t, computer)
    }


    /** Merges a probed computer's agents from a follow-up `/api/lead/targets?computer=...` reply. */
    fun mergeComputerAgents(current: LeadTargets, fresh: LeadTargets, computerId: String): LeadTargets {
        val probed = fresh.computers.firstOrNull { it.id == computerId }?.agents ?: return current
        return current.copy(
            computers = current.computers.map { c -> if (c.id == computerId) c.copy(agents = probed) else c },
        )
    }

    /** The request: a folder only for coding agents (when it says one), the
     *  source's project for Alma. */
    fun to(t: LeadTargets, agent: String, computer: String?, folder: String): LeadHandoffTo =
        if (Lead.takesFolder(agent)) LeadHandoffTo(agent, computer, cwd = folder.trim().ifEmpty { null })
        else LeadHandoffTo(agent, null, projectId = t.projectId)
}
