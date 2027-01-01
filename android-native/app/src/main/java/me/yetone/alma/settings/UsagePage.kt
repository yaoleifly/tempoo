// Usage: the tokens Alma's own turns took and what they cost at list prices,
// as desktop's Settings → Usage shows them (GET /api/usage/stats; X:
// @Karmiator). Coding agents' own sessions aren't in it.
// Port of Settings/UsagePage.swift.

package me.yetone.alma.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectDragGesturesAfterLongPress
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import java.text.NumberFormat
import java.time.LocalDate
import java.time.YearMonth
import java.util.Locale
import kotlin.math.max
import kotlin.math.min
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.*
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n

internal enum class UsagePeriod(val raw: String, val title: String) {
    Day("day", "Today"), Week("week", "7 Days"), Month("month", "Month"), Year("year", "Year"), All("all", "All")
}

internal enum class UsageMetric { Cost, Tokens }

internal data class UsageStats(
    val cost: Double = 0.0,
    val tokens: Double = 0.0,
    val input: Double = 0.0,
    val output: Double = 0.0,
    val cacheRead: Double = 0.0,
    val cacheWrite: Double = 0.0,
    val messages: Double = 0.0,
    /** The computer hasn't read the prices yet: every cost is 0 till then. */
    val pricesPending: Boolean = false,
    val providers: List<Share> = emptyList(),
    val models: List<Share> = emptyList(),
    val days: List<Bar> = emptyList(),
) {
    enum class Pricing { Priced, Included, Unknown }

    /** A provider's or a model's part. */
    data class Share(
        val id: String, val name: String, val from: String = "",
        val tokens: Double = 0.0, val cost: Double = 0.0, val pricing: Pricing = Pricing.Priced,
    )

    /** A day ("2026-12-14") or a month ("2026-12"). */
    data class Bar(val id: String, val tokens: Double = 0.0, val cost: Double = 0.0)

    val isEmpty: Boolean get() = tokens == 0.0 && messages == 0.0

    /**
     * The chart's bars, one with nothing for a day without use: days for a
     * week and a month, months for longer. None for a single day. [today] is
     * the day on the phone.
     */
    fun bars(period: UsagePeriod, today: LocalDate): List<Bar> {
        if (period == UsagePeriod.Day) return emptyList()
        val monthly = period == UsagePeriod.Year || period == UsagePeriod.All
        val sums = LinkedHashMap<LocalDate, Bar>()
        for (d in days) {
            val at = date(d.id)?.let { if (monthly) it.withDayOfMonth(1) else it } ?: continue
            val s = sums[at] ?: Bar(name(at, monthly))
            sums[at] = s.copy(tokens = s.tokens + d.tokens, cost = s.cost + d.cost)
        }
        val now = if (monthly) today.withDayOfMonth(1) else today
        val first = sums.keys.minOrNull()
        val start = when (period) {
            UsagePeriod.Week -> today.minusDays(7)
            UsagePeriod.Month -> today.withDayOfMonth(1)
            UsagePeriod.Year -> today.withDayOfYear(1)
            else -> first ?: now
        }
        // The computer may be a day ahead of the phone, or behind it.
        var at = if (first != null && first < start) first else start
        val to = sums.keys.maxOrNull()?.takeIf { it > now } ?: now
        val out = ArrayList<Bar>()
        while (at <= to && out.size < 1200) {
            out += sums[at] ?: Bar(name(at, monthly))
            at = if (monthly) at.plusMonths(1) else at.plusDays(1)
        }
        return out
    }

    companion object {
        fun from(j: JsonValue?): UsageStats? {
            val s = j?.get("summary")?.takeIf { it["totalTokens"] != null || it["messageCount"] != null || it["totalCost"] != null } ?: return null
            fun n(v: JsonValue, k: String) = v[k]?.double ?: 0.0
            fun pricing(v: JsonValue) = when (v["pricingStatus"]?.string) {
                "included" -> Pricing.Included
                "unknown" -> Pricing.Unknown
                else -> Pricing.Priced
            }
            return UsageStats(
                cost = n(s, "totalCost"),
                tokens = n(s, "totalTokens"),
                input = n(s, "totalInputTokens"),
                output = n(s, "totalOutputTokens"),
                cacheRead = n(s, "totalCachedTokens"),
                cacheWrite = n(s, "totalCacheWriteTokens"),
                messages = n(s, "messageCount"),
                pricesPending = j["pricingReady"]?.bool == false,
                providers = j["byProvider"]?.array.orEmpty().map { v ->
                    val id = v["providerId"]?.string.orEmpty()
                    Share(id, v["providerName"]?.string ?: id, "", n(v, "totalTokens"), n(v, "cost"), pricing(v))
                },
                models = j["byModel"]?.array.orEmpty().map { v ->
                    val id = v["modelId"]?.string.orEmpty()
                    val from = v["providerId"]?.string.orEmpty()
                    Share("$from:$id", id, v["providerName"]?.string ?: from, n(v, "totalTokens"), n(v, "cost"), pricing(v))
                },
                days = j["byDate"]?.array.orEmpty().mapNotNull { v ->
                    v["date"]?.string?.let { Bar(it.take(10), n(v, "totalTokens"), n(v, "cost")) }
                },
            )
        }

        /** The day of a bar; a month's is its first. */
        fun date(id: String): LocalDate? = runCatching {
            if (id.length > 7) LocalDate.parse(id) else YearMonth.parse(id).atDay(1)
        }.getOrNull()

        private fun name(d: LocalDate, month: Boolean) = d.toString().let { if (month) it.take(7) else it }

        fun sorted(list: List<Share>, metric: UsageMetric): List<Share> {
            val main: (Share) -> Double = if (metric == UsageMetric.Cost) ({ it.cost }) else ({ it.tokens })
            val other: (Share) -> Double = if (metric == UsageMetric.Cost) ({ it.tokens }) else ({ it.cost })
            return list.sortedWith(compareByDescending(main).thenByDescending(other).thenBy { it.id })
        }

        fun tokens(n: Double): String = when {
            n >= 1e9 -> String.format(Locale.US, "%.2fB", n / 1e9)
            n >= 1e6 -> String.format(Locale.US, "%.2fM", n / 1e6)
            n >= 1e3 -> String.format(Locale.US, "%.1fK", n / 1e3)
            else -> n.toLong().toString()
        }

        fun money(n: Double): String = when {
            n <= 0 -> "$0"
            n < 0.01 -> "<$0.01"
            else -> "$" + String.format(Locale.US, "%,.2f", n)
        }
    }
}

internal suspend fun AlmaApi.usage(period: UsagePeriod): UsageStats =
    UsageStats.from(check(backend.get("/api/usage/stats?period=" + period.raw)).json) ?: throw ApiError(404, "")

@Stable
internal class UsageStore(private val every: Long = 2_000) {
    var state by mutableStateOf<FigureState>(FigureState.Loading)
        private set
    /** The figures shown: the last ones read, until the period's are here. */
    var stats by mutableStateOf<UsageStats?>(null)
        private set
    /** Whose figures [stats] are. */
    var shown by mutableStateOf<UsagePeriod?>(null)
        private set
    private val known = HashMap<UsagePeriod, UsageStats>()
    private var asked = 0

    /** Reads a period, again while the computer's prices aren't there yet. */
    suspend fun load(period: UsagePeriod, api: AlmaApi?) {
        api ?: return
        val n = ++asked
        known[period]?.let { take(it, period) }
        repeat(10) {
            try {
                val s = api.usage(period)
                if (n != asked) return
                known[period] = s
                take(s, period)
                if (!s.pricesPending) return
                delay(every)
                if (n != asked) return
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (n != asked) return
                if (e is ApiError && (e.status == 404 || e.status == 400)) state = FigureState.Old
                else if (shown != period) state = FigureState.Failed(ErrorText.of(e, "Failed"))
                return
            }
        }
    }

    private fun take(s: UsageStats, period: UsagePeriod) {
        stats = s
        shown = period
        state = FigureState.Ready
    }
}

/** Rows of the models' list before Show All. */
private const val FEW = 8

/** Settings → Usage. */
@Composable
internal fun UsagePage(app: AppModel, store: UsageStore = remember { UsageStore() }) {
    var period by remember { mutableStateOf(UsagePeriod.Month) }
    var chosen by remember { mutableStateOf<UsageMetric?>(null) }
    var picked by remember { mutableStateOf<String?>(null) }
    var allModels by remember { mutableStateOf(false) }
    val times = rememberFigureTimes()
    LaunchedEffect(period) {
        picked = null
        store.load(period, app.api)
    }
    val s = store.stats
    // Someone on subscriptions alone has no cost to look at.
    val metric = chosen ?: if (s != null && (s.cost > 0 || s.pricesPending)) UsageMetric.Cost else UsageMetric.Tokens
    val providers = remember(s, metric) { UsageStats.sorted(s?.providers.orEmpty(), metric) }
    val models = remember(s, metric) { UsageStats.sorted(s?.models.orEmpty(), metric) }
    val shown = store.shown ?: period
    val bars = remember(s, shown) { s?.bars(shown, LocalDate.now()).orEmpty() }
    SettingsListScaffold("Usage", onRefresh = { store.load(period, app.api) }) {
        item("period") {
            SegmentedPicker(
                UsagePeriod.entries, period, { it.title },
                { Haptics.selection(); period = it },
                Modifier.padding(horizontal = SettingsGrid.pagePadX).padding(bottom = SettingsGrid.sectionGap).testTag("usage.period"),
            )
        }
        if (figureNotes(store.state) { app.scope.launch { store.load(period, app.api) } } || s == null) return@SettingsListScaffold
        if (s.isEmpty) {
            item("none") { FigureNote("No usage yet") }
            return@SettingsListScaffold
        }
        item("figures") {
            Box(Modifier.alpha(if (shown == period) 1f else 0.5f)) {
                Figures(s, bars, metric, picked, times, choose = { chosen = it }, pick = { picked = it })
            }
        }
        if (providers.isNotEmpty()) item("providers") {
            IosSection(header = "By provider") {
                providers.forEachIndexed { i, p -> ShareRow(p, metric, s.pricesPending, separator = i < providers.size - 1) }
            }
        }
        if (models.isNotEmpty()) item("models") {
            val more = !allModels && models.size > FEW
            val rows = if (more) models.take(FEW) else models
            IosSection(header = "By model", footer = "Costs are estimated from list prices. Coding agents' own sessions aren't included.") {
                rows.forEachIndexed { i, m -> ShareRow(m, metric, s.pricesPending, separator = more || i < rows.size - 1) }
                if (more) IosRow(onClick = { allModels = true }, separator = false) {
                    T("Show all ${models.size}", IosFont.body, Theme.accent, maxLines = 1)
                }
            }
        }
    }
}

@Composable
private fun Figures(
    s: UsageStats, bars: List<UsageStats.Bar>, metric: UsageMetric, picked: String?, times: FigureTimes,
    choose: (UsageMetric) -> Unit, pick: (String?) -> Unit,
) {
    val bar = bars.firstOrNull { it.id == picked }
    IosSection {
        Column(
            Modifier.fillMaxWidth().padding(horizontal = SettingsGrid.cardPadX, vertical = 17.dp),
            verticalArrangement = Arrangement.spacedBy(18.dp),
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(SettingsGrid.rowGapX)) {
                Total(
                    if (bar == null) "Estimated cost" else "Cost", bar?.let { barLabel(it.id, times) },
                    if (s.pricesPending) "–" else UsageStats.money(bar?.cost ?: s.cost),
                    metric == UsageMetric.Cost, Modifier.weight(1f).testTag("usage.cost"),
                ) { choose(UsageMetric.Cost) }
                Total(
                    "Tokens", bar?.let { barLabel(it.id, times) }, UsageStats.tokens(bar?.tokens ?: s.tokens),
                    metric == UsageMetric.Tokens, Modifier.weight(1f).testTag("usage.tokens"),
                ) { choose(UsageMetric.Tokens) }
            }
            if (bars.size > 1) UsageBars(bars, metric, picked, times, pick)
        }
        ListSeparator(Modifier.padding(start = SettingsGrid.cardPadX))
        Column(
            Modifier.fillMaxWidth().padding(horizontal = SettingsGrid.cardPadX, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Line("Input", UsageStats.tokens(s.input))
            Line("Output", UsageStats.tokens(s.output))
            if (s.cacheRead > 0) Line("Cache read", UsageStats.tokens(s.cacheRead))
            if (s.cacheWrite > 0) Line("Cache write", UsageStats.tokens(s.cacheWrite))
            Line("Messages", NumberFormat.getIntegerInstance(Locale.US).format(s.messages.toLong()))
        }
    }
}

/** A headline figure; tapping it puts it in the chart. */
@Composable
private fun Total(title: String, day: String?, value: String, on: Boolean, modifier: Modifier, choose: () -> Unit) {
    Column(
        modifier.clickable(remember { MutableInteractionSource() }, null) {
            if (!on) {
                Haptics.selection()
                choose()
            }
        }.semantics(mergeDescendants = true) { selected = on },
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        T(L10n.tr(title) + day?.let { " · $it" }.orEmpty(), IosFont.footnote, Theme.Text.secondary, maxLines = 1)
        T(
            value, sysFont(26, FontWeight.Medium).copy(fontFeatureSettings = tabular),
            if (on) Theme.Text.primary else Theme.Text.secondary, maxLines = 1,
        )
    }
}

@Composable
private fun Line(title: String, value: String) {
    Row(Modifier.fillMaxWidth().semantics(mergeDescendants = true) {}) {
        T(title, IosFont.subheadline, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
        T(value, IosFont.subheadline.copy(fontFeatureSettings = tabular), Theme.Text.secondary, maxLines = 1)
    }
}

/** A provider or a model: its name, and both figures with the chosen one first. */
@Composable
private fun ShareRow(share: UsageStats.Share, metric: UsageMetric, pending: Boolean, separator: Boolean) {
    val cost = when {
        pending -> "–"
        share.cost > 0 || share.pricing == UsageStats.Pricing.Priced -> UsageStats.money(share.cost)
        share.pricing == UsageStats.Pricing.Included -> "Included"
        else -> "No price"
    }
    val tokens = UsageStats.tokens(share.tokens)
    val first = metric == UsageMetric.Cost
    IosRow(Modifier.semantics(mergeDescendants = true) {}, separator = separator) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(SettingsGrid.subtitleGapY)) {
            T(share.name, IosFont.body, Theme.Text.primary, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            if (share.from.isNotEmpty()) T(share.from, IosFont.footnote, Theme.Text.secondary, maxLines = 1)
        }
        Spacer(Modifier.width(SettingsGrid.valueGapX))
        Column(horizontalAlignment = Alignment.End, verticalArrangement = Arrangement.spacedBy(SettingsGrid.subtitleGapY)) {
            T(if (first) cost else tokens, IosFont.body.copy(fontFeatureSettings = tabular), Theme.Text.primary, maxLines = 1)
            T(if (first) tokens else cost, IosFont.footnote.copy(fontFeatureSettings = tabular), Theme.Text.secondary, maxLines = 1)
        }
    }
}

/** "Dec 14", or "Dec 2026" for a month. */
private fun barLabel(id: String, times: FigureTimes): String =
    UsageStats.date(id)?.let { (if (id.length > 7) times.day else times.month).format(it) } ?: id

/**
 * One bar a day (or a month) in one ink. A tap picks a bar and lets it go; a
 * held finger reads along them.
 */
@Composable
private fun UsageBars(
    bars: List<UsageStats.Bar>, metric: UsageMetric, picked: String?, times: FigureTimes, pick: (String?) -> Unit,
) {
    fun value(b: UsageStats.Bar) = if (metric == UsageMetric.Cost) b.cost else b.tokens
    fun text(n: Double) = if (metric == UsageMetric.Cost) UsageStats.money(n) else UsageStats.tokens(n)
    val top = bars.maxOf(::value)
    val small = IosFont.caption2.copy(fontFeatureSettings = tabular)
    val ink = Theme.P.ctlFg.value
    val on = Theme.Text.primary
    val above = Theme.P.line2.value
    val below = Theme.P.border.value
    val now by rememberUpdatedState(picked)
    val report by rememberUpdatedState(pick)
    fun set(id: String?) {
        if (id == now) return
        Haptics.selection()
        report(id)
    }
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        T(text(top), small, Theme.Text.secondary, Modifier.align(Alignment.End), maxLines = 1)
        Box(
            Modifier.fillMaxWidth().height(112.dp).testTag("usage.bars")
                .semantics { contentDescription = "${barLabel(bars.first().id, times)} – ${barLabel(bars.last().id, times)}" }
                .pointerInput(bars) {
                    detectTapGestures { p -> bars[barAt(p.x, size.width, bars.size)].id.let { set(if (it == now) null else it) } }
                }
                .pointerInput(bars) {
                    detectDragGesturesAfterLongPress(onDragStart = { p -> set(bars[barAt(p.x, size.width, bars.size)].id) }) { change, _ ->
                        change.consume()
                        set(bars[barAt(change.position.x, size.width, bars.size)].id)
                    }
                }
                .drawBehind {
                    val slot = size.width / bars.size
                    val gap = min(2.dp.toPx(), slot * 0.3f)
                    val w = min(24.dp.toPx(), slot - gap)
                    val r = CornerRadius(min(4.dp.toPx(), w / 2))
                    val hair = max(1f, 0.5.dp.toPx())
                    drawRect(above, Offset.Zero, Size(size.width, hair))
                    bars.forEachIndexed { i, b ->
                        val v = value(b)
                        if (v <= 0 || top <= 0) return@forEachIndexed
                        val h = max(2.dp.toPx(), (size.height * v / top).toFloat())
                        val x = slot * i + (slot - w) / 2
                        val shape = Path().apply {
                            addRoundRect(RoundRect(Rect(x, size.height - h, x + w, size.height), topLeft = r, topRight = r))
                        }
                        drawPath(shape, if (b.id == picked) on else ink, if (picked == null || b.id == picked) 1f else 0.4f)
                    }
                    drawRect(below, Offset(0f, size.height - hair), Size(size.width, hair))
                },
        )
        Row(Modifier.fillMaxWidth()) {
            T(barLabel(bars.first().id, times), small, Theme.Text.secondary, Modifier.weight(1f), maxLines = 1)
            T(barLabel(bars.last().id, times), small, Theme.Text.secondary, maxLines = 1)
        }
    }
}

/** The bar under a finger at [x], the ends' past the edges. */
internal fun barAt(x: Float, width: Int, count: Int): Int =
    if (width <= 0) 0 else (x / width * count).toInt().coerceIn(0, count - 1)
