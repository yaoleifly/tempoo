// A Legion operation in a chat (docs/legion.md, "The battle"): the squad bar
// over the composer while the conversation commands an operation or serves
// in one, and the battle sheet it opens — the board, the members, their
// questions, Pause and, at the briefing, Go. Shared by Alma chats
// (ChatView) and herdr chats (AgentPaneView). Monochrome and hairlines; the
// primary colour only for what waits on the person.

package me.yetone.alma.legion

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Fill
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isAltPressed
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isMetaPressed
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.IosAlert
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosSheet
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.iosBottomSafeArea
import me.yetone.alma.design.isFromHardwareKeyboard
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import me.yetone.alma.design.semibold
import me.yetone.alma.design.sysFont
import me.yetone.alma.lead.LeadDot
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.LeadOpen
import me.yetone.alma.networking.LegionApi
import me.yetone.alma.networking.LegionAsk
import me.yetone.alma.networking.LegionCell
import me.yetone.alma.networking.LegionMember
import me.yetone.alma.networking.LegionRegion
import me.yetone.alma.networking.LegionView
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import kotlin.math.sqrt

// ---- Motion: short, ease-out, no movement under Reduce Motion ----

@Composable
private fun barEnter(): EnterTransition {
    val px = with(LocalDensity.current) { 8.dp.roundToPx() }
    val fade = fadeIn(tween(220, easing = Motion.enter))
    return if (LocalReduceMotion.current) fade else fade + slideInVertically(tween(220, easing = Motion.enter)) { px }
}

@Composable
private fun barExit(): ExitTransition {
    val px = with(LocalDensity.current) { 6.dp.roundToPx() }
    val fade = fadeOut(tween(150, easing = Motion.enter))
    return if (LocalReduceMotion.current) fade else fade + slideOutVertically(tween(150, easing = Motion.enter)) { px }
}

// ---- The bar ----

/**
 * The squad bar over a chat's composer, while the conversation ([model]'s
 * ref) commands an active operation or serves in one; a tap opens the
 * battle sheet. Reads the operation from [backend] while the chat is on
 * screen, again on each `legion_changed`. Nothing shows from a computer
 * whose Alma has no legions.
 */
@Composable
fun LegionBar(
    app: AppModel,
    model: LegionModel,
    backend: Backend?,
    onOpen: (LeadOpen) -> Unit,
    modifier: Modifier = Modifier,
    /** Folded away for now (a phone's keyboard is up); the sheet stays. */
    hidden: Boolean = false,
) {
    backend ?: return
    val lifecycle = androidx.lifecycle.compose.LocalLifecycleOwner.current.lifecycle
    LaunchedEffect(model, backend) {
        lifecycle.repeatOnLifecycle(androidx.lifecycle.Lifecycle.State.STARTED) {
            coroutineScope {
                launch { snapshotFlow { app.legionTick }.drop(1).collect { model.refresh() } }
                model.run(LegionApi(backend))
            }
        }
    }
    var open by remember { mutableStateOf(false) }
    // A tapped question for this operation: its sheet opens once the
    // operation has loaded here.
    LaunchedEffect(model) {
        snapshotFlow {
            val r = app.legionOpen
            val v = model.view
            if (r != null && v != null && r.op == v.op.id && r.fresh()) r else null
        }.filterNotNull().collect {
            app.legionOpen = null
            open = true
        }
    }
    // Screenshot runs: ALMA_DEV_LEGION=sheet opens it when it loads.
    LaunchedEffect(model) {
        if (DevFlags.env("ALMA_DEV_LEGION") != "sheet") return@LaunchedEffect
        snapshotFlow { model.view }.filterNotNull().first()
        open = true
    }
    val view = model.view
    // The last operation shown, so the bar leaves as it was.
    var last by remember { mutableStateOf(view) }
    if (view != null) last = view
    AnimatedVisibility(view != null && !hidden, enter = barEnter(), exit = barExit()) {
        val v = last ?: return@AnimatedVisibility
        Box(modifier) { LegionStrip(v) { Haptics.selection(); open = true } }
    }
    // The operation ended (or the chat left it): its sheet goes with it.
    LaunchedEffect(view == null) { if (view == null) open = false }
    if (open && view != null) {
        IosSheet(onDismiss = { open = false }, medium = true) {
            LegionSheet(model, LegionApi(backend), onOpen = { o -> open = false; onOpen(o) })
        }
    }
    val error = model.error
    if (error != null) {
        IosAlert(LegionL.failed, error, listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { model.error = null })
    }
}

/** `⬡ Payments · Round 2 · $1.24 / $5      ● 1  ● 2  ›`. */
@Composable
fun LegionStrip(v: LegionView, onOpen: () -> Unit) {
    val s = Legion.summary(v)
    val muted = Theme.Palette.mutedForeground
    val paused = s.stage == LegionSummary.Stage.Paused
    Row(
        Modifier.fillMaxWidth().height(40.dp)
            .floatingChrome(CircleShape)
            .pressable(scale = 0.98f, onClick = onOpen)
            .semantics { contentDescription = LegionL.openSquad }
            .padding(start = 14.dp, end = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        HexMark(if (paused) muted else Theme.Palette.foreground, 11.dp)
        val text = buildAnnotatedString {
            withStyle(SpanStyle(color = Theme.Palette.foreground)) { append(s.name) }
            withStyle(SpanStyle(color = muted)) { append(" · ") }
            // The plan waits for the user's Go: that stands out.
            withStyle(SpanStyle(color = if (s.stage == LegionSummary.Stage.ToConfirm) Theme.Palette.foreground else muted)) { append(Legion.stage(s)) }
            withStyle(SpanStyle(color = muted)) { append(" · ") }
            withStyle(SpanStyle(color = muted, fontFeatureSettings = "tnum")) { append(Legion.spend(s)) }
        }
        BasicText(text, Modifier.weight(1f), style = sysFont(13, FontWeight.Medium), maxLines = 1, overflow = TextOverflow.Ellipsis)
        if (s.needsYou > 0) Count("needs_you", s.needsYou, LegionL.needsYou(s.needsYou), Theme.Palette.primary)
        if (s.working > 0) Count("working", s.working, LegionL.working(s.working), muted)
        Sym("chevron.right", 12.dp, muted)
    }
}

@Composable
private fun Count(state: String, n: Int, words: String, tint: Color) {
    Row(
        Modifier.semantics { contentDescription = words },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        LeadDot(state, 6.dp)
        T("$n", sysFont(12, FontWeight.Medium).copy(fontFeatureSettings = "tnum"), tint, maxLines = 1)
    }
}

/** A small pointy-top hexagon: the bar's mark, a member's swatch. */
@Composable
private fun HexMark(color: Color, size: Dp, filled: Boolean = false) {
    Canvas(Modifier.size(size)) {
        val r = this.size.minDimension / 2f
        val p = hexPath(center, r * 0.98f)
        if (filled) drawPath(p, color, style = Fill) else drawPath(p, color, style = Stroke(width = 1.2.dp.toPx()))
    }
}

// ---- The sheet ----

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun LegionSheet(model: LegionModel, api: LegionApi, onOpen: (LeadOpen) -> Unit) {
    val v = model.view ?: return
    val op = v.op
    val s = Legion.summary(v)
    val scope = rememberCoroutineScope()
    val shades = ownerShades(op.members.map { it.callsign })
    Column(
        Modifier.fillMaxWidth().verticalScroll(rememberScrollState())
            .padding(horizontal = 20.dp).padding(top = 10.dp).iosBottomSafeArea(),
    ) {
        // The squad, where it stands, and the hold.
        Row(verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                T(s.name, IosFont.headline, Theme.Text.primary, maxLines = 1)
                T(
                    Legion.stage(s) + " · " + Legion.spend(s),
                    IosFont.footnote.copy(fontFeatureSettings = "tnum"),
                    if (s.stage == LegionSummary.Stage.Paused || s.stage == LegionSummary.Stage.ToConfirm) Theme.Text.primary else Theme.Text.secondary,
                    maxLines = 1,
                )
            }
            OutlineButton(if (op.paused) LegionL.resume else LegionL.pause, if (op.paused) "play.fill" else "pause.fill", enabled = !model.busy) {
                scope.launch { model.call { api.pause(op.id, !op.paused) } }
            }
        }
        if (op.task.isNotBlank()) {
            Spacer(Modifier.height(8.dp))
            Text(op.task.trim(), color = Theme.Text.secondary, style = IosFont.subheadline, maxLines = 3, overflow = TextOverflow.Ellipsis)
        }
        // What waits for an answer comes first, whoever asks.
        for (ask in op.openAsks) {
            androidx.compose.runtime.key(ask.id) {
                Spacer(Modifier.height(12.dp))
                AskBlock(
                    ask, model.busy, Legion.asker(v, ask),
                    answer = { o -> scope.launch { model.call { api.answer(op.id, ask.id, o) } } },
                    close = { scope.launch { model.call { api.closeAsk(op.id, ask.id) } } },
                ) { Legion.openOf(op.members.firstOrNull { it.callsign == ask.from }?.ref ?: op.lead)?.let(onOpen) }
            }
        }
        if (op.regions.any { it.cells.isNotEmpty() }) {
            Spacer(Modifier.height(14.dp))
            HexBoard(op.regions, shades, Modifier.fillMaxWidth().height(172.dp))
        }
        if (op.briefing) {
            Divider()
            Briefing(v)
            Spacer(Modifier.height(12.dp))
            PrimaryButton(LegionL.go, enabled = !model.busy) {
                Haptics.selection()
                scope.launch { model.call { api.confirm(op.id) } }
            }
        }
        if (op.members.isNotEmpty()) Divider()
        op.members.forEachIndexed { i, m ->
            if (i > 0) me.yetone.alma.design.Hairline(Modifier.padding(vertical = 2.dp), Theme.Surface.separator)
            MemberRow(
                m, v.progressOf(m.callsign), shades[m.callsign] ?: Theme.Palette.mutedForeground,
                asks = op.openAsks.any { it.from == m.callsign },
                open = Legion.openOf(m.ref)?.let { o -> { onOpen(o) } },
            )
        }
        Spacer(Modifier.height(16.dp))
    }
}

@Composable
private fun Divider() {
    Spacer(Modifier.height(14.dp))
    me.yetone.alma.design.Hairline(color = Theme.Surface.separator)
    Spacer(Modifier.height(10.dp))
}

/** The plan's rounds, each with its tasks: `Iron-Wolf  Move the ledger`. */
@Composable
private fun Briefing(v: LegionView) {
    v.op.rounds.forEachIndexed { i, r ->
        if (i > 0) Spacer(Modifier.height(10.dp))
        T(
            LegionL.round(i + 1) + (r.title.trim().takeIf { it.isNotEmpty() }?.let { " · $it" } ?: ""),
            IosFont.subheadline.semibold, Theme.Text.primary, maxLines = 2,
        )
        for (t in r.tasks) {
            Row(Modifier.padding(top = 4.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                T(Legion.titleCase(t.callsign), IosFont.footnote.medium, Theme.Text.primary, Modifier.width(92.dp), maxLines = 1)
                Text(t.what, Modifier.weight(1f), color = Theme.Text.secondary, style = IosFont.footnote)
            }
        }
    }
}

/** A member: `⬢ Iron-Wolf  Engineer        Working`, its agent and spend,
 *  and how much of its ground is taken. A tap opens its conversation. */
@Composable
private fun MemberRow(
    m: LegionMember,
    progress: Double,
    shade: Color,
    asks: Boolean,
    open: (() -> Unit)?,
) {
    val gone = m.state == "withdrawn" || m.state == "missing" || m.state == "stopped"
    val needs = m.state == "needs_you" || asks
    Column(Modifier.fillMaxWidth().pressable(open != null) { Haptics.selection(); open?.invoke() }.padding(vertical = 10.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            HexMark(shade, 10.dp, filled = true)
            T(Legion.titleCase(m.callsign), IosFont.subheadline.semibold, if (gone) Theme.Text.secondary else Theme.Text.primary, maxLines = 1)
            T(LegionL.role(m.role), IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f), maxLines = 1)
            LeadDot(m.state, 6.dp)
            T(LegionL.state(m.state), IosFont.footnote.medium, if (needs) Theme.Palette.primary else Theme.Text.secondary, maxLines = 1)
        }
        Row(Modifier.padding(start = 18.dp, top = 2.dp), verticalAlignment = Alignment.CenterVertically) {
            T(Legion.meta(m), IosFont.footnote, Theme.Text.secondary, Modifier.weight(1f), maxLines = 1)
            T(Legion.money(m.cost), IosFont.footnote.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1)
        }
        ProgressLine(progress.toFloat(), Modifier.padding(start = 18.dp, top = 7.dp))
    }
}

/** A thin line of a member's ground taken; it eases to a new length. */
@Composable
private fun ProgressLine(f: Float, modifier: Modifier = Modifier) {
    val reduce = LocalReduceMotion.current
    val shown by animateFloatAsState(f.coerceIn(0f, 1f), if (reduce) tween(0) else tween(240, easing = Motion.enter), label = "legion-progress")
    Box(modifier.fillMaxWidth().height(2.dp).clip(CircleShape).background(Theme.Surface.separator)) {
        if (shown > 0f) Box(Modifier.fillMaxWidth(shown).height(2.dp).clip(CircleShape).background(Theme.Palette.foreground))
    }
}

/** A question: who asks ([name]), its words,
 *  then its answers as buttons and in the user's own words. One the agent
 *  itself waits with is answered in its conversation: the way there. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun AskBlock(
    ask: LegionAsk, busy: Boolean, name: String, answer: (String) -> Unit, close: () -> Unit, openConversation: () -> Unit,
) {
    val inWords = Legion.inWords(ask)
    var writing by remember { mutableStateOf(false) }
    val shape = RoundedCornerShape(12.dp)
    Column(
        Modifier.fillMaxWidth().clip(shape).border(1.dp, Theme.Surface.separator, shape).padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        T(name, IosFont.subheadline.semibold, Theme.Text.primary, maxLines = 1)
        Text(ask.text.trim().ifEmpty { LegionL.state("needs_you") }, color = Theme.Text.primary, style = IosFont.footnote)
        if (ask.options.isNotEmpty() || !inWords) {
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                for (o in ask.options) OutlineButton(Legion.option(ask, o), null, enabled = !busy) { answer(o) }
                if (ask.options.isEmpty()) OutlineButton(LegionL.openConversation, "arrow.up.right", enabled = true) { openConversation() }
                else if (inWords && !writing) OutlineButton(LegionL.other, null, enabled = !busy) { writing = true }
            }
        }
        if (inWords) {
            if (ask.options.isEmpty() || writing) OwnWords(busy, focus = writing, answer)
            T(
                LegionL.answeredInChat, IosFont.footnote, Theme.Text.secondary,
                Modifier.pressable(!busy) { Haptics.selection(); close() }.testTag("legionAskClose").padding(vertical = 2.dp), maxLines = 1,
            )
        }
    }
}

/** The answer in the user's own words. Return on a hardware keyboard sends
 *  it; the on-screen keyboard's breaks the line, as in the composer. */
@Composable
private fun OwnWords(busy: Boolean, focus: Boolean, answer: (String) -> Unit) {
    var words by remember { mutableStateOf("") }
    val field = remember { FocusRequester() }
    val said = words.trim()
    val ready = said.isNotEmpty() && !busy
    val send = { if (ready) answer(said) }
    if (focus) LaunchedEffect(field) { field.requestFocus() }
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(Theme.Text.primary.copy(alpha = 0.06f)).padding(start = 12.dp, end = 4.dp),
        verticalAlignment = Alignment.Bottom,
    ) {
        Box(Modifier.weight(1f).padding(vertical = 10.dp)) {
            if (words.isEmpty()) T(LegionL.ownWords, IosFont.subheadline, Theme.Text.tertiary, maxLines = 1)
            BasicTextField(
                words, { words = it },
                Modifier.fillMaxWidth().testTag("legionAskOwn").focusRequester(field).onPreviewKeyEvent { e ->
                    if (e.key != Key.Enter && e.key != Key.NumPadEnter) return@onPreviewKeyEvent false
                    if (!e.isFromHardwareKeyboard || e.isCtrlPressed || e.isAltPressed || e.isMetaPressed || e.isShiftPressed) return@onPreviewKeyEvent false
                    if (e.type == KeyEventType.KeyDown) send()
                    true
                },
                textStyle = IosFont.subheadline.copy(color = Theme.Text.primary),
                cursorBrush = SolidColor(Theme.accent),
                maxLines = 6,
                keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
            )
        }
        Box(
            Modifier.pressable(ready) { Haptics.selection(); send() }.testTag("legionAskSend")
                .semantics { contentDescription = LegionL.send }.width(36.dp).height(40.dp),
            contentAlignment = Alignment.Center,
        ) {
            Box(
                Modifier.size(24.dp).clip(CircleShape).background(Theme.Text.primary.copy(alpha = if (ready) 1f else 0.3f)),
                contentAlignment = Alignment.Center,
            ) { Sym("arrow.up", 13.dp, Theme.Surface.background) }
        }
    }
}

@Composable
private fun OutlineButton(title: String, symbol: String?, enabled: Boolean, onClick: () -> Unit) {
    val ink = if (enabled) Theme.Text.primary else Theme.Text.tertiary
    Row(
        Modifier.height(34.dp).clip(RoundedCornerShape(9.dp)).border(1.dp, Theme.Surface.separator, RoundedCornerShape(9.dp))
            .pressable(enabled, scale = 0.97f) { Haptics.selection(); onClick() }
            .padding(horizontal = 12.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (symbol != null) Sym(symbol, 11.dp, ink)
        Text(title, color = ink, style = IosFont.subheadline.medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

@Composable
private fun PrimaryButton(title: String, enabled: Boolean, onClick: () -> Unit) {
    Box(
        Modifier.fillMaxWidth().height(44.dp).clip(RoundedCornerShape(12.dp))
            .background(if (enabled) Theme.Palette.foreground else Theme.Palette.foreground.copy(alpha = 0.4f))
            .pressable(enabled, scale = 0.97f, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) { T(title, IosFont.headline, Theme.Palette.background, maxLines = 1) }
}

// ---- The board ----

/** Owners' greys, in the members' order: the board and the swatches agree. */
@Composable
private fun ownerShades(callsigns: List<String>): Map<String, Color> {
    val ink = Theme.Palette.foreground
    val steps = listOf(0.82f, 0.5f, 0.66f, 0.34f, 0.74f, 0.42f, 0.58f, 0.26f)
    return callsigns.withIndex().associate { (i, c) -> c to ink.copy(alpha = steps[i % steps.size]) }
}

private val SQRT3 = sqrt(3f)

/** A cell's centre, for a hexagon of radius 1 (pointy top). */
internal fun hexCenter(c: LegionCell): Offset = Offset(SQRT3 * (c.q + c.r / 2f), 1.5f * c.r)

private fun hexPath(center: Offset, r: Float): Path = Path().apply {
    for (i in 0 until 6) {
        val a = Math.toRadians((60.0 * i) - 30.0)
        val x = center.x + r * Math.cos(a).toFloat()
        val y = center.y + r * Math.sin(a).toFloat()
        if (i == 0) moveTo(x, y) else lineTo(x, y)
    }
    close()
}

/**
 * The project's folders as hex regions: a taken region filled in its
 * owner's grey (an active one as far as its progress, dashed round), an
 * untouched one a hairline, an unscouted one barely there, a conflict in
 * the primary colour.
 */
@Composable
fun HexBoard(regions: List<LegionRegion>, shades: Map<String, Color>, modifier: Modifier = Modifier) {
    val ink = Theme.Palette.foreground
    val primary = Theme.Palette.primary
    val muted = Theme.Palette.mutedForeground
    val label = remember(regions) { regions.joinToString(", ") { it.dir.ifEmpty { "/" } + " " + it.state } }
    Canvas(modifier.semantics { contentDescription = label }) {
        val all = regions.flatMap { it.cells }
        if (all.isEmpty()) return@Canvas
        val centers = all.map { hexCenter(it) }
        val minX = centers.minOf { it.x } - SQRT3 / 2f
        val maxX = centers.maxOf { it.x } + SQRT3 / 2f
        val minY = centers.minOf { it.y } - 1f
        val maxY = centers.maxOf { it.y } + 1f
        val r = minOf(size.width / (maxX - minX), size.height / (maxY - minY)).coerceAtMost(26.dp.toPx())
        val ox = (size.width - (maxX - minX) * r) / 2f - minX * r
        val oy = (size.height - (maxY - minY) * r) / 2f - minY * r
        val hair = 1.dp.toPx()
        val dash = PathEffect.dashPathEffect(floatArrayOf(4.dp.toPx(), 3.dp.toPx()))
        for (region in regions) {
            val owner = region.owner?.let { shades[it] } ?: muted
            val filled = when (region.state) {
                "taken" -> region.cells.size
                else -> Math.round(region.progress * region.cells.size).toInt()
            }
            region.cells.forEachIndexed { i, c ->
                val ctr = hexCenter(c).let { Offset(it.x * r + ox, it.y * r + oy) }
                val p = hexPath(ctr, r * 0.9f)
                drawCell(p, region, i < filled, owner, ink, primary, hair, dash)
            }
        }
    }
}

private fun DrawScope.drawCell(
    p: Path, region: LegionRegion, filled: Boolean, owner: Color, ink: Color, primary: Color, hair: Float, dash: PathEffect,
) {
    when {
        !region.scouted -> drawPath(p, ink.copy(alpha = 0.05f), style = Fill)
        region.state == "conflict" -> {
            if (filled) drawPath(p, owner, style = Fill)
            drawPath(p, primary, style = Stroke(width = hair * 1.4f))
        }
        region.state == "taken" -> drawPath(p, owner, style = Fill)
        region.state == "active" -> {
            drawPath(p, if (filled) owner else owner.copy(alpha = owner.alpha * 0.18f), style = Fill)
            drawPath(p, ink.copy(alpha = 0.8f), style = Stroke(width = hair * 1.2f, pathEffect = dash))
        }
        else -> {
            if (filled) drawPath(p, owner, style = Fill)
            drawPath(p, ink.copy(alpha = 0.22f), style = Stroke(width = hair))
        }
    }
}
