// The Today page beside Chat and Routines, read as the day's letterbox, not
// a log: the date and what came of it, with Today / Yesterday / Earlier
// beside it; what waits for the user first (the one thing marked, with its
// count), then the day's output by the part of the day it came in, and the
// runs with nothing to say folded into a card of their own. Every card is
// the same glass, corner and inset; rows are one height and their
// hairlines start under the text. A row opens the message it was reported
// in. See PersonalToday.kt; the same page as iOS's TodayView.swift.

package me.yetone.alma.personal

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.onPlaced
import androidx.compose.ui.layout.positionInParent
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.semantics.heading
import androidx.compose.material3.Text
import kotlinx.coroutines.launch
import me.yetone.alma.agents.HerdrSent
import me.yetone.alma.app.AppModel
import me.yetone.alma.artifacts.FileKind
import me.yetone.alma.design.*
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import kotlin.math.roundToInt
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.ui.platform.LocalConfiguration
import kotlinx.coroutines.delay

/**
 * The page, loaded as it shows, on the computer coming back, on each
 * personal state change (a run ended, an approval came in) and on a pull.
 * [open] takes a tapped row.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun TodayView(app: AppModel, model: TodayModel, top: Dp, open: (TodayRow) -> Unit) {
    val scope = rememberCoroutineScope()
    var refreshing by remember { mutableStateOf(false) }
    val seeded = remember { DevFlags.env("ALMA_DEV_TODAY") }
    LaunchedEffect(seeded) {
        if (seeded == null) return@LaunchedEffect
        model.seed(TodaySpan.Today, TodaySamples.page(seeded))
        model.seed(TodaySpan.Earlier, TodaySamples.earlier)
    }
    val online = app.status.isOnline
    val tick = app.personalRuns.tick
    LaunchedEffect(model.span, online, tick, app.pairing?.id, app.connectionGeneration) {
        if (!online || seeded != null) return@LaunchedEffect
        model.load(app.api)
    }
    PullToRefreshBox(
        isRefreshing = refreshing,
        onRefresh = {
            refreshing = true
            scope.launch {
                if (seeded == null) model.load(app.api)
                refreshing = false
            }
        },
        modifier = Modifier.fillMaxSize(),
    ) {
        TodayContent(model, top, open)
    }
}

/** One measure for every card and row on the page (iOS's TodayMetrics). */
private object TodayMetrics {
    val radius = 20.dp
    /** A card's side inset, and the section headers' indent to match it. */
    val inset = 14.dp
    val icon = 30.dp
    val iconGap = 12.dp
    val rowPad = 12.dp
    val sectionGap = 22.dp
    /** How long the quiet ones take to open. */
    const val QUIET_MS = 240
}

@Composable
fun TodayContent(model: TodayModel, top: Dp, open: (TodayRow) -> Unit) {
    val page = model.page
    val quiet = page?.quiet?.size ?: 0
    var quietOpen by rememberSaveable(model.span, quiet) { mutableStateOf(false) }
    // The rows that fill the screen under the fold open with it; the rest
    // of a week's worth joins once it stands open, out of sight.
    val fold = LocalConfiguration.current.screenHeightDp / 60 + 2
    var rest by remember(model.span, quiet) { mutableStateOf(quietOpen) }
    LaunchedEffect(model.span, quiet, quietOpen) {
        if (quietOpen) delay(TodayMetrics.QUIET_MS + 40L)
        rest = quietOpen
    }
    val lines = remember(page, model.span, fold, rest && quietOpen) {
        page?.let { TodayLine.lines(it, model.span, if (rest && quietOpen) fold else null) }.orEmpty()
    }
    val paint = rememberCardPaint(TodayMetrics.radius)
    // Lazy, and each row an item of its own: Earlier is a week of runs, all
    // of them built before the page could answer the tap (postmortem/703).
    LazyColumn(
        Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.navigationBars.only(WindowInsetsSides.Horizontal)),
        contentPadding = PaddingValues(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = top + 14.dp, bottom = 40.dp),
    ) {
        item("head", "head") { Head(model) }
        when {
            model.needsMacUpdate -> item("old", "empty") { Empty("arrow.down.circle.fill", "Update Alma on your computer", paint) }
            page != null -> items(lines, { it.key }, { it.kind::class }) { line ->
                Line(line, page, model.span, fold, quietOpen, { quietOpen = !quietOpen }, paint, open)
            }
            model.error != null -> item("error", "empty") { Empty("wifi.exclamationmark", model.error ?: "Couldn't load", paint) }
            else -> item("loading", "loading") { Skeleton(paint) }
        }
        item("foot", "foot") { Spacer(Modifier.navigationBarsPadding()) }
    }
}

/**
 * The page as the list draws it, one line an item: a section's name, a run
 * (a strip of its card), the fold of the quiet ones, nothing at all.
 */
internal data class TodayLine(
    val key: String,
    val kind: Kind,
    /** The card's first and last strip have its corners. */
    val first: Boolean = false,
    val last: Boolean = false,
) {
    sealed interface Kind {
        data class NeedsYou(val count: Int) : Kind
        data class Day(val day: LocalDate?) : Kind
        data class Part(val part: PartOfDay) : Kind
        data class Row(val row: TodayRow, val dim: Boolean) : Kind
        data object Quiet : Kind
        data object Empty : Kind
    }

    companion object {
        /** [quietFrom]: the quiet rows from there on are lines too; before it they belong to the fold. */
        fun lines(page: TodayPage, span: TodaySpan, quietFrom: Int?, zone: ZoneId = ZoneId.systemDefault()): List<TodayLine> {
            val out = ArrayList<TodayLine>(page.attention.size + page.items.size + (if (quietFrom != null) page.quiet.size else 0) + 10)
            // The place is in the key too: a run that waits on the user may
            // be among the day's as well. A list takes a key only once.
            val seen = HashSet<String>()
            fun rows(rows: List<TodayRow>, place: String, dim: Boolean = false, under: Boolean = false) {
                rows.forEachIndexed { i, r ->
                    var key = place + r.id
                    var n = 2
                    while (!seen.add(key)) key = "$place${r.id}#${n++}"
                    out += TodayLine(key, Kind.Row(r, dim), first = i == 0 && !under, last = i == rows.size - 1)
                }
            }
            if (page.attention.isNotEmpty()) {
                out += TodayLine("needs", Kind.NeedsYou(page.attention.size))
                rows(page.attention, "needs/")
            }
            if (page.isEmpty) {
                out += TodayLine("empty", Kind.Empty, first = true, last = true)
            } else if (span == TodaySpan.Earlier) {
                for ((day, list) in TodayModel.byDay(page.items, zone)) {
                    out += TodayLine("day $day", Kind.Day(day))
                    rows(list, "$day/")
                }
            } else {
                for ((part, list) in PartOfDay.group(page.items, zone)) {
                    out += TodayLine("part $part", Kind.Part(part))
                    rows(list, "$part/")
                }
            }
            if (page.quiet.isNotEmpty()) {
                val more = if (quietFrom == null) emptyList() else page.quiet.drop(quietFrom)
                out += TodayLine("quiet", Kind.Quiet, first = true, last = more.isEmpty())
                rows(more, "quiet/", dim = true, under = true)
            }
            return out
        }
    }
}

@Composable
private fun Line(line: TodayLine, page: TodayPage, span: TodaySpan, fold: Int, quietOpen: Boolean, toggle: () -> Unit, paint: CardPaint, open: (TodayRow) -> Unit) {
    when (val k = line.kind) {
        is TodayLine.Kind.NeedsYou -> SectionTitle(if (L10n.chinese) L10n.tr("Needs you (Today)") else "Needs you", k.count)
        is TodayLine.Kind.Day -> SectionTitle(dayTitle(k.day))
        is TodayLine.Kind.Part -> SectionTitle(k.part.title)
        is TodayLine.Kind.Row -> CardStrip(paint, first = line.first, last = line.last) {
            RowView(k.row, k.dim, open)
            if (!line.last) Hairline()
        }
        TodayLine.Kind.Quiet -> Quiet(page.quiet.size, page.quiet.take(fold), line.last, quietOpen, toggle, paint, open)
        TodayLine.Kind.Empty -> Empty("tray", span.emptyText, paint)
    }
}

/** The parts of a day the output is grouped by, newest first as the rows come. */
enum class PartOfDay(val title: String) {
    Night("Late night"), Morning("Morning"), Afternoon("Afternoon"), Evening("Evening");

    companion object {
        fun of(r: TodayRow, zone: ZoneId = ZoneId.systemDefault()): PartOfDay {
            val h = (r.at ?: java.time.Instant.now()).atZone(zone).hour
            return when {
                h < 6 -> Night
                h < 12 -> Morning
                h < 18 -> Afternoon
                else -> Evening
            }
        }

        fun group(rows: List<TodayRow>, zone: ZoneId = ZoneId.systemDefault()): List<Pair<PartOfDay, List<TodayRow>>> {
            val out = LinkedHashMap<PartOfDay, MutableList<TodayRow>>()
            for (r in rows) out.getOrPut(of(r, zone)) { mutableListOf() } += r
            return out.map { it.key to it.value }
        }
    }
}

/** A section's name over its card, set in from the card's edge like the rows under it; Needs you carries its count. */
@Composable
private fun SectionTitle(title: String, count: Int? = null) {
    Row(
        Modifier.padding(start = TodayMetrics.inset, top = TodayMetrics.sectionGap, bottom = 8.dp).semantics(mergeDescendants = true) { heading() },
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        T(title, sysFont(13, FontWeight.SemiBold).copy(letterSpacing = 0.2.sp), if (count == null) Theme.Personal.mutedOnPage else Theme.Personal.ink, maxLines = 1)
        if (count != null) {
            Box(
                Modifier.defaultMinSize(18.dp, 18.dp).clip(CircleShape).background(Theme.Personal.ochre).padding(horizontal = 6.dp),
                contentAlignment = Alignment.Center,
            ) {
                T("$count", sysFont(11, FontWeight.Bold), Theme.Personal.onPrimary, maxLines = 1)
            }
        }
    }
}

/** A rule between rows: from under the text to the card's inset. */
@Composable
private fun Hairline() {
    Box(Modifier.fillMaxWidth().padding(start = TodayMetrics.icon + TodayMetrics.iconGap).height(0.5.dp).background(Theme.Personal.hairline))
}

@Composable
private fun Tile(symbol: String, tint: Color?) {
    Box(
        Modifier.size(TodayMetrics.icon).clip(RoundedCornerShape(9.dp)).background(tint?.copy(alpha = 0.14f) ?: Theme.Personal.well),
        contentAlignment = Alignment.Center,
    ) {
        Sym(symbol, 13.dp, tint ?: Theme.Personal.muted)
    }
}

/** Where a row came from, as a glyph. */
private fun symbol(r: TodayRow): String = when (r.kind) {
    "approval" -> "hand.raised.fill"
    "herdr" -> "terminal"
    "dispatch" -> "paperplane.fill"
    "inbound" -> "envelope"
    else -> if (r.herdrPaneId != null) "terminal" else "clock"
}

/** Muted, never alarm red: the mark says it, the colour only hints. */
@Composable
private fun tint(r: TodayRow): Color = when (r.status) {
    "failed" -> Theme.Personal.rust
    "pending", "blocked", "waiting" -> Theme.Personal.ochre
    else -> Theme.Personal.muted
}

private val timeFormat = DateTimeFormatter.ofPattern("HH:mm")

/**
 * One run: what it was and when, then one line of what came of it (or,
 * when it waits on the user, a small mark and a word saying so), and the
 * files it sent.
 */
@Composable
private fun RowView(r: TodayRow, dim: Boolean, open: (TodayRow) -> Unit) {
    val opens = r.messageId != null || r.herdrPaneId != null || r.runThreadId != null
    val tint = tint(r)
    val label = r.statusLabel
    Column(Modifier.fillMaxWidth().alpha(if (dim) 0.62f else 1f)) {
        Row(
            Modifier.fillMaxWidth()
                .pressableRow(enabled = opens) {
                    Haptics.selection()
                    open(r)
                }
                .padding(vertical = TodayMetrics.rowPad),
            horizontalArrangement = Arrangement.spacedBy(TodayMetrics.iconGap),
        ) {
            Tile(symbol(r), if (label != null) tint else null)
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                    T(r.title.ifEmpty { r.kindLabel }, sysFont(15, FontWeight.Medium), Theme.Personal.ink, Modifier.weight(1f), maxLines = 1)
                    r.at?.let {
                        T(
                            it.atZone(ZoneId.systemDefault()).format(timeFormat),
                            sysFont(12, FontWeight.Medium).copy(fontFeatureSettings = "tnum"),
                            Theme.Personal.muted.copy(alpha = 0.85f), maxLines = 1,
                        )
                    }
                }
                Detail(r, label, tint)
            }
        }
        if (r.files.isNotEmpty()) {
            Box(Modifier.padding(start = TodayMetrics.icon + TodayMetrics.iconGap, bottom = TodayMetrics.rowPad)) { Files(r.files) }
        }
    }
}

/** "⚠︎ Failed · Rate limited": the mark in the row's colour, the words grey, one line cut at the end. */
@Composable
private fun Detail(r: TodayRow, label: String?, tint: Color) {
    val style = sysFont(14)
    Row(verticalAlignment = Alignment.CenterVertically) {
        if (label != null) {
            Sym(r.statusSymbol, 11.dp, tint)
            Spacer(Modifier.width(4.dp))
        }
        val text = buildAnnotatedString {
            if (label != null) {
                withStyle(SpanStyle(fontWeight = FontWeight.Medium)) { append(L10n.tr(label)) }
                append("  ·  ")
            }
            append(L10n.tr(r.detail))
        }
        val lh = with(LocalDensity.current) { style.lineHeight.toDp() }
        Text(
            text, Modifier.weight(1f).heightIn(max = lh).wrapContentHeight(Alignment.CenterVertically, unbounded = true),
            color = Theme.Personal.muted, style = style, maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
    }
}

/** Up to three files, then "+N"; one shrinks before the next is dropped. */
@Composable
private fun Files(files: List<TodayFile>) {
    val shown = files.take(3)
    Row(Modifier.fillMaxWidth().padding(top = 4.dp), horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
        shown.forEach { f -> key(f.path) { FileChip(f, Modifier.weight(1f, fill = false)) } }
        if (files.size > shown.size) T("+${files.size - shown.size}", sysFont(12, FontWeight.Medium), Theme.Personal.muted, maxLines = 1)
    }
}

/** A file the run handed over: tapping fetches it from the computer and opens it, as in the chat. */
@Composable
private fun FileChip(f: TodayFile, modifier: Modifier) {
    val app = me.yetone.alma.app.LocalApp.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var busy by remember(f.path) { mutableStateOf(false) }
    val route = AlmaApi.backendImagePath(f.path)
    Row(
        modifier.widthIn(max = 160.dp).height(26.dp).clip(RoundedCornerShape(9.dp)).background(Theme.Personal.well)
            .semantics { contentDescription = f.name }
            .pressable(enabled = !busy && route != null) {
                val backend = app?.backend ?: return@pressable
                busy = true
                scope.launch {
                    try {
                        HerdrSent.open(context, HerdrSent.downloadFrom(context, backend, route!!, f.path))
                    } catch (e: kotlinx.coroutines.CancellationException) {
                        throw e
                    } catch (_: Throwable) {
                        Haptics.notify(Haptics.Notify.Error)
                    }
                    busy = false
                }
            }
            .padding(horizontal = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(5.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (busy) Spinner(11.dp, Theme.Personal.muted) else Sym(FileKind.of(f.name, isDirectory = false).symbol, 11.dp, Theme.Personal.muted)
        // The end of a name goes, never its middle.
        T(f.name, sysFont(12, FontWeight.Medium), Theme.Personal.ink, Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

/** "2 more with nothing to report": its own card, the rows opening inside it under a hairline, dimmed. */
@Composable
private fun Quiet(count: Int, rows: List<TodayRow>, last: Boolean, shown: Boolean, toggle: () -> Unit, paint: CardPaint, open: (TodayRow) -> Unit) {
    val reduce = LocalReduceMotion.current
    val turn by animateFloatAsState(if (shown) 180f else 0f, tween(if (reduce) 0 else 200, easing = Motion.move), label = "quiet-chevron")
    CardStrip(paint, Modifier.padding(top = TodayMetrics.sectionGap), last = last) {
        Row(
            Modifier.fillMaxWidth()
                .pressableRow {
                    Haptics.selection()
                    toggle()
                }
                .semantics { selected = shown }
                .padding(vertical = TodayMetrics.rowPad),
            horizontalArrangement = Arrangement.spacedBy(TodayMetrics.iconGap),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Tile("moon", null)
            T("$count more with nothing to report", sysFont(15, FontWeight.Medium), Theme.Personal.muted, Modifier.weight(1f), maxLines = 1)
            Box(Modifier.graphicsLayer { rotationZ = turn }) { Sym("chevron.down", 12.dp, Theme.Personal.muted) }
        }
        AnimatedVisibility(
            shown,
            enter = if (reduce) fadeIn(tween(150)) else fadeIn(tween(220, easing = Motion.enter)) + expandVertically(tween(TodayMetrics.QUIET_MS, easing = Motion.enter)),
            exit = if (reduce) fadeOut(tween(120)) else fadeOut(tween(150, easing = Motion.enter)) + shrinkVertically(tween(180, easing = Motion.enter)),
        ) {
            Column {
                Hairline()
                rows.forEachIndexed { i, r ->
                    key(r.id) { RowView(r, dim = true, open) }
                    if (i < rows.size - 1 || !last) Hairline()
                }
            }
        }
    }
}

/** Empty, loading failed, or the computer too old: still a card, never bare text. */
@Composable
private fun Empty(symbol: String, text: String, paint: CardPaint) {
    CardStrip(paint, Modifier.padding(top = TodayMetrics.sectionGap)) {
        Column(
            Modifier.fillMaxWidth().padding(vertical = 32.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Sym(symbol, 24.dp, Theme.Personal.muted.copy(alpha = 0.8f))
            T(text, sysFont(15, FontWeight.Medium), Theme.Personal.muted, maxLines = 2, align = TextAlign.Center)
        }
    }
}

/** Loading: a header and a card of three rows, in the page's own measures. */
@Composable
private fun Skeleton(paint: CardPaint) {
    Column(Modifier.padding(top = TodayMetrics.sectionGap), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Box(Modifier.padding(start = TodayMetrics.inset).size(64.dp, 10.dp).clip(RoundedCornerShape(4.dp)).background(Theme.Personal.glassLight))
        CardStrip(paint) {
            repeat(3) { i ->
                Row(Modifier.padding(vertical = TodayMetrics.rowPad), horizontalArrangement = Arrangement.spacedBy(TodayMetrics.iconGap), verticalAlignment = Alignment.CenterVertically) {
                    Box(Modifier.size(TodayMetrics.icon).clip(RoundedCornerShape(9.dp)).background(Theme.Personal.well))
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(7.dp)) {
                        Box(Modifier.size(120.dp, 10.dp).clip(CircleShape).background(Theme.Personal.well))
                        Box(Modifier.fillMaxWidth().height(9.dp).clip(CircleShape).background(Theme.Personal.well))
                    }
                }
                if (i < 2) Hairline()
            }
        }
    }
}

/** "Mon, Nov 23" / "11月23日 周一" / "11월 23일 (월)". */
private fun dayTitle(day: LocalDate?): String {
    day ?: return ""
    return day.format(when (L10n.lang) {
        "zh" -> DateTimeFormatter.ofPattern("M月d日 EEE", L10n.chineseLocale)
        "ko" -> DateTimeFormatter.ofPattern("M월 d일 (EEE)", Locale.KOREA)
        else -> DateTimeFormatter.ofPattern("EEE, MMM d", Locale.US)
    })
}

/** The date the page is about ("Thu, Nov 26"; under Earlier, its week "Nov 17 – 23"). */
private fun headTitle(span: TodaySpan, today: LocalDate = LocalDate.now()): String {
    val (date, days) = span.window(today)
    if (span != TodaySpan.Earlier) return dayTitle(date)
    val from = date.minusDays(days - 1L)
    val same = from.month == date.month
    if (L10n.korean) return "${from.monthValue}월 ${from.dayOfMonth}일 – " + (if (same) "${date.dayOfMonth}일" else "${date.monthValue}월 ${date.dayOfMonth}일")
    return if (L10n.chinese) "${from.monthValue}月${from.dayOfMonth}日 – " + (if (same) "${date.dayOfMonth}日" else "${date.monthValue}月${date.dayOfMonth}日")
    else from.format(DateTimeFormatter.ofPattern("MMM d", Locale.US)) + " – " + (if (same) "${date.dayOfMonth}" else date.format(DateTimeFormatter.ofPattern("MMM d", Locale.US)))
}

/** "1 waiting on you · 4 done · 1 in progress"; blank while loading. */
private fun tally(page: TodayPage?): String {
    page ?: return " "
    val parts = ArrayList<String>()
    if (page.attention.isNotEmpty()) parts += L10n.tr("${page.attention.size} waiting on you")
    parts += L10n.tr("${page.items.size} done")
    if (page.running > 0) parts += L10n.tr("${page.running} in progress")
    return parts.joinToString(" · ")
}

/** The date and the tally, the span switch beside them, or under them when the row is too narrow. */
@Composable
private fun Head(model: TodayModel) {
    Layout(
        content = {
            Column(Modifier.semantics(mergeDescendants = true) {}, verticalArrangement = Arrangement.spacedBy(2.dp)) {
                T(headTitle(model.span), sysFont(22, FontWeight.SemiBold).copy(letterSpacing = (-0.4).sp), Theme.Personal.ink, maxLines = 1)
                T(tally(model.page), sysFont(13, FontWeight.Medium), Theme.Personal.mutedOnPage, maxLines = 1)
            }
            SpanSwitch(model.span) { model.span = it }
        },
        modifier = Modifier.fillMaxWidth().padding(horizontal = 4.dp),
    ) { ms, c ->
        val loose = c.copy(minWidth = 0, minHeight = 0)
        val gap = 12.dp.roundToPx()
        val switch = ms[1].measure(loose)
        // The headline's own width decides; a measurable is measured once.
        if (ms[0].maxIntrinsicWidth(Constraints.Infinity) + gap + switch.width <= c.maxWidth) {
            val head = ms[0].measure(loose.copy(maxWidth = c.maxWidth - gap - switch.width))
            val h = maxOf(head.height, switch.height)
            layout(c.maxWidth, h) {
                head.place(0, (h - head.height) / 2)
                switch.place(c.maxWidth - switch.width, (h - switch.height) / 2)
            }
        } else {
            val head = ms[0].measure(loose)
            layout(c.maxWidth, head.height + gap + switch.height) {
                head.place(0, 0)
                switch.place(0, head.height + gap)
            }
        }
    }
}

/** Today | Yesterday | Earlier: a slim glass segmented control, as wide as its words. */
@Composable
private fun SpanSwitch(span: TodaySpan, set: (TodaySpan) -> Unit) {
    val density = LocalDensity.current
    val bounds = remember { mutableStateMapOf<TodaySpan, Pair<Float, Float>>() }
    val b = bounds[span]
    val x by animateFloatAsState(b?.first ?: 0f, Motion.snappy(), label = "span-chip-x")
    val w by animateFloatAsState(b?.second ?: 0f, Motion.snappy(), label = "span-chip-w")
    Box(Modifier.personalGlass(CircleShape, GlassWeight.Light).padding(2.dp)) {
        if (b != null) {
            Box(Modifier.offset { IntOffset(x.roundToInt(), 0) }.width(with(density) { w.toDp() }).height(28.dp).personalChip(CircleShape))
        }
        Row {
            for (s in TodaySpan.entries) {
                val on = s == span
                Box(
                    Modifier.height(28.dp)
                        .onPlaced { c -> bounds[s] = c.positionInParent().x to c.size.width.toFloat() }
                        .clip(CircleShape)
                        .pressable(scale = 1f, dim = 1f) {
                            if (s == span) return@pressable
                            Haptics.selection()
                            set(s)
                        }
                        .padding(horizontal = 12.dp)
                        .semantics { selected = on },
                    contentAlignment = Alignment.Center,
                ) {
                    T(s.label, sysFont(13, if (on) FontWeight.SemiBold else FontWeight.Medium), if (on) Theme.Personal.ink else Theme.Personal.muted, maxLines = 1)
                }
            }
        }
    }
}
