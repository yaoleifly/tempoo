// Quota left: what each subscription's login on the computer still has, as
// the foot of the desktop's sidebar shows it (quota_glance.go; X: @Karmiator,
// #236). The computer keeps the figures (GET /api/quotas) and asks the
// vendors again when told to (POST /api/quotas/refresh, at most every 20 s).
// Port of Settings/QuotaPage.swift.

package me.yetone.alma.settings

import android.text.format.DateFormat
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import java.time.Duration
import java.time.Instant
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import kotlin.math.roundToInt
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import me.yetone.alma.agents.AgentGlyph
import me.yetone.alma.agents.AgentKind
import me.yetone.alma.agents.uiLocale
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.*
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n

/** One login's windows, as the computer lists it. */
internal data class QuotaAccount(
    val id: String,
    val provider: String,
    val name: String,
    /** What the person calls this login, else its account. */
    val login: String = "",
    val plan: String = "",
    val balance: String = "",
    /** When the figures are from, if not from now. */
    val asOf: Instant? = null,
    /** Windows of a group side by side. */
    val windows: List<Window> = emptyList(),
) {
    data class Window(
        val name: String,
        /** Several windows that belong together ("Gemini", "Claude"). */
        val group: String = "",
        /** Percent used, 0 to 100. */
        val used: Double = 0.0,
        /** The vendor's own words in place of a share ("12 left"). */
        val text: String = "",
        /** The vendor's own count beside the share ("7.48 / 50"). */
        val display: String = "",
        val unlimited: Boolean = false,
        val resetsAt: Instant? = null,
    ) {
        /** Percent left; null where the vendor gives no share. */
        val left: Double? get() = if (text.isEmpty() && !unlimited) (100 - used).coerceIn(0.0, 100.0) else null

        /** A window of one model only ("7 days · Fable"). */
        val ofOneModel: Boolean get() = " · " in name

        /** The name in the phone's language: "5 hours", "7 days · Fable". */
        val title: String
            get() {
                val parts = name.split(" · ")
                val head = when (parts[0]) {
                    "5 hours" -> "5-hour"
                    "7 days" -> "7-day"
                    "Weekly" -> "Weekly"
                    "Month", "Monthly" -> "Monthly"
                    else -> null
                }
                return (listOf(head?.let(L10n::tr) ?: parts[0]) + parts.drop(1)).joinToString(" · ")
            }

        val figure: String
            get() = when {
                text.isNotEmpty() -> text
                unlimited -> L10n.tr("Unlimited")
                display.isNotEmpty() -> display
                else -> "${(left ?: 0.0).roundToInt()}%"
            }

        /** The hour within a day from now, else the day. */
        fun reset(now: Instant, clock: DateTimeFormatter, day: DateTimeFormatter): String? {
            val at = resetsAt?.takeIf { it > now } ?: return null
            val f = if (Duration.between(now, at) >= Duration.ofDays(1)) day else clock
            return L10n.tr("resets " + f.format(at.atZone(ZoneId.systemDefault())))
        }

        companion object {
            fun from(j: JsonValue): Window? {
                val name = j["name"]?.string?.takeIf { it.isNotEmpty() } ?: return null
                return Window(
                    name = name,
                    group = j["group"]?.string.orEmpty(),
                    used = j["used"]?.double ?: 0.0,
                    text = j["text"]?.string.orEmpty(),
                    display = j["display"]?.string.orEmpty(),
                    unlimited = j["unlimited"]?.bool ?: false,
                    resetsAt = instant(j["resetsAt"]?.string),
                )
            }
        }
    }

    /**
     * Percent left for work: the tightest window's. One model's own window
     * counts only where there is no other, and of several groups the one with
     * the most left, since work can move there.
     */
    val left: Double?
        get() {
            val shares = windows.filter { it.left != null }
            val count = shares.filter { !it.ofOneModel }.ifEmpty { shares }
            return count.groupBy { it.group }.values.map { g -> g.minOf { it.left ?: 100.0 } }.maxOrNull()
        }

    /** The agent the login is for, whichever way the computer names it. */
    val vendor: String
        get() = when (val p = provider.lowercased()) {
            "claude", "anthropic", "claude-subscription" -> "claude"
            "codex", "openai", "chatgpt" -> "codex"
            "agy", "agy-cli", "agy-tui", "antigravity" -> "agy"
            "grok", "xai" -> "grok"
            "opencode", "opencode-go", "opencode-zen" -> "opencode"
            else -> p
        }

    companion object {
        /** From here down a share stands out. */
        fun isLow(left: Double): Boolean = left.roundToInt() <= 10

        fun from(j: JsonValue): QuotaAccount? {
            val id = j["id"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            val provider = j["provider"]?.string.orEmpty()
            return QuotaAccount(
                id = id,
                provider = provider,
                name = j["name"]?.string ?: provider,
                login = j["label"]?.string?.takeIf { it.isNotEmpty() } ?: j["account"]?.string.orEmpty(),
                plan = j["plan"]?.string.orEmpty(),
                balance = j["balance"]?.string.orEmpty(),
                asOf = instant(j["asOf"]?.string),
                windows = byGroup(j["windows"]?.array.orEmpty().mapNotNull(Window::from)),
            )
        }

        fun byGroup(all: List<Window>): List<Window> = all.groupBy { it.group }.values.flatten()

        /** Claude's logins, Codex's, Antigravity's, then the others as they
         *  come, each vendor's together; an id once. */
        fun sorted(list: List<QuotaAccount>): List<QuotaAccount> {
            val once = list.distinctBy { it.id }
            return (listOf("claude", "codex", "agy") + once.map { it.vendor }).distinct()
                .flatMap { v -> once.filter { it.vendor == v } }
        }

        internal fun instant(iso: String?): Instant? =
            iso?.let { runCatching { OffsetDateTime.parse(it).toInstant() }.getOrNull() }
    }
}

private fun String.lowercased() = lowercase(java.util.Locale.ROOT)

private fun instant(iso: String?) = QuotaAccount.instant(iso)

/**
 * What the computer's logins have left, and whether some are still being
 * asked. [refresh] has it ask the vendors now.
 */
internal suspend fun AlmaApi.quotas(refresh: Boolean = false): Pair<List<QuotaAccount>, Boolean> {
    val r = check(if (refresh) backend.post("/api/quotas/refresh", JsonValue.Obj(emptyMap())) else backend.get("/api/quotas"))
    return QuotaAccount.sorted(r.json?.get("accounts")?.array.orEmpty().mapNotNull(QuotaAccount::from)) to (r.json?.get("pending")?.bool ?: false)
}

/** What a page of the computer's figures shows. */
internal sealed interface FigureState {
    data object Loading : FigureState
    data object Ready : FigureState
    /** Its Alma is from before the page. */
    data object Old : FigureState
    data class Failed(val why: String) : FigureState
}

@Stable
internal class QuotaStore(
    private val every: Long = 2_000,
    /** The figures move slowly: once a minute while the page is open. */
    private val rest: Long = 60_000,
) {
    var state by mutableStateOf<FigureState>(FigureState.Loading)
        private set
    var accounts by mutableStateOf<List<QuotaAccount>>(emptyList())
        private set
    var pending by mutableStateOf(false)
        private set

    suspend fun load(api: AlmaApi?, refresh: Boolean = false) {
        api ?: return
        try {
            val (list, more) = api.quotas(refresh)
            accounts = list
            pending = more
            state = FigureState.Ready
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (e is ApiError && (e.status == 404 || e.status == 400)) state = FigureState.Old
            else if (state != FigureState.Ready) state = FigureState.Failed(ErrorText.of(e, "Failed")) // the figures known stay
        }
    }

    /** Asks again until the page is left: soon while the computer still
     *  waits for a vendor. */
    suspend fun follow(api: () -> AlmaApi?) {
        while (currentCoroutineContext().isActive) {
            delay(if (pending) every else rest)
            if (state != FigureState.Old) load(api())
        }
    }
}

/** Settings → Quota Left, and the agents list's More → Quota Left. */
@Composable
internal fun QuotaPage(
    app: AppModel,
    /** The computer asked, by its scope; null is the one connected to. */
    computer: String? = null,
    /** Given over the agents list, where the page is a sheet by itself. */
    done: (() -> Unit)? = null,
    store: QuotaStore = remember(computer) { QuotaStore() },
) {
    LaunchedEffect(store) {
        store.load(app.api(computer))
        store.follow { app.api(computer) }
    }
    val times = rememberFigureTimes()
    SettingsListScaffold(
        "Quota left",
        trailing = { if (done != null) NavTextButton("Done", weight = FontWeight.SemiBold) { done() } },
        back = done == null,
        onRefresh = { store.load(app.api(computer), refresh = true) },
    ) {
        val list = store.accounts
        if (figureNotes(store.state, waiting = list.isEmpty() && store.pending) { app.scope.launch { store.load(app.api(computer)) } }) return@SettingsListScaffold
        if (list.isEmpty()) item("none") { FigureNote("No subscriptions signed in on your computer") }
        else itemsIndexed(list, key = { _, a -> a.id }) { _, a ->
            IosSection(modifier = Modifier.testTag("quota.${a.id}")) { QuotaAccountRow(a, times) }
        }
    }
}

/** The page by itself, over the agents list. */
@Composable
internal fun QuotaSheet(app: AppModel, computer: String?, onDismiss: () -> Unit) {
    val sheet = rememberSheetState()
    val scope = rememberCoroutineScope()
    IosSheet(onDismiss = onDismiss, state = sheet, background = Theme.Surface.grouped, grabber = false) {
        CompositionLocalProvider(LocalSectionFill provides Sys.tertiarySystemBackground) {
            Box(Modifier.fillMaxSize()) {
                QuotaPage(app, computer, done = { scope.launch { sheet.hide() }.invokeOnCompletion { onDismiss() } })
            }
        }
    }
}

/**
 * The rows that stand in for the figures while there are none: being read,
 * an Alma too old, or why they couldn't be read. False once they are here.
 */
internal fun LazyListScope.figureNotes(state: FigureState, waiting: Boolean = false, retry: () -> Unit): Boolean {
    when {
        state == FigureState.Loading || (state == FigureState.Ready && waiting) -> item("wait") {
            IosSection {
                IosRow(separator = false) {
                    Spinner(SpinnerSize.small)
                    Spacer(Modifier.width(SettingsGrid.inlineGapX))
                    T("Loading…", IosFont.body, Theme.Text.secondary, maxLines = 1)
                }
            }
        }
        state == FigureState.Old -> item("old") { FigureNote("Update Alma on your computer to do this from here.") }
        state is FigureState.Failed -> item("failed") {
            IosSection {
                IosRow { T(state.why, IosFont.body, Theme.Text.secondary) }
                IosRow(onClick = retry, separator = false) { T("Try again", IosFont.body, Theme.accent, maxLines = 1) }
            }
        }
        else -> return false
    }
    return true
}

@Composable
internal fun FigureNote(text: String) {
    IosSection { IosRow(separator = false) { T(text, IosFont.body, Theme.Text.secondary) } }
}

/** How the pages write an hour and a day. */
internal class FigureTimes(val clock: DateTimeFormatter, val day: DateTimeFormatter, val month: DateTimeFormatter)

@Composable
internal fun rememberFigureTimes(): FigureTimes {
    val context = LocalContext.current
    val locale = uiLocale()
    return remember(context, locale) {
        fun of(skeleton: String) = DateTimeFormatter.ofPattern(DateFormat.getBestDateTimePattern(locale, skeleton), locale)
        FigureTimes(of(if (DateFormat.is24HourFormat(context)) "Hm" else "hma"), of("MMMd"), of("yMMM"))
    }
}

/** Every digit as wide as the next, for figures one over the other. */
internal val tabular = "tnum"

/** A login: who it is, then a line for each of its windows. */
@Composable
private fun QuotaAccountRow(account: QuotaAccount, times: FigureTimes) {
    val figures = IosFont.subheadline.copy(fontFeatureSettings = tabular)
    Column(
        Modifier.fillMaxWidth().padding(horizontal = SettingsGrid.cardPadX, vertical = 17.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Row(Modifier.semantics(mergeDescendants = true) {}, verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.width(SettingsGrid.iconWidth), contentAlignment = Alignment.Center) {
                if (AgentKind.of(account.vendor) != null) AgentGlyph(account.vendor, Theme.Text.primary, 20.dp)
                else Sym("sparkle", 17.dp, Theme.Text.primary)
            }
            Spacer(Modifier.width(SettingsGrid.rowGapX))
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(SettingsGrid.subtitleGapY)) {
                T(account.name, IosFont.body, Theme.Text.primary, maxLines = 1)
                val who = listOf(account.login, account.plan).filter { it.isNotEmpty() }.joinToString(" · ")
                if (who.isNotEmpty()) T(who, IosFont.footnote, Theme.Text.secondary, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            }
            if (account.balance.isNotEmpty()) {
                Spacer(Modifier.width(SettingsGrid.trailingMinX))
                T(account.balance, figures, Theme.Text.primary, maxLines = 1)
            }
        }
        account.windows.forEachIndexed { i, w ->
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                if (w.group.isNotEmpty() && (i == 0 || account.windows[i - 1].group != w.group)) {
                    T(w.group, IosFont.footnote, Theme.Text.secondary, maxLines = 1)
                }
                QuotaWindowLine(w, times)
            }
        }
        account.asOf?.let {
            T("as of " + times.clock.format(it.atZone(ZoneId.systemDefault())), IosFont.footnote, Theme.Text.secondary, maxLines = 1)
        }
    }
}

@Composable
private fun QuotaWindowLine(window: QuotaAccount.Window, times: FigureTimes) {
    val left = window.left
    val low = left != null && QuotaAccount.isLow(left)
    Column(Modifier.fillMaxWidth().semantics(mergeDescendants = true) {}, verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Row(Modifier.weight(1f), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                T(window.title, IosFont.subheadline, Theme.Text.primary, Modifier.weight(1f, fill = false), maxLines = 1)
                window.reset(Instant.now(), times.clock, times.day)?.let { T(it, IosFont.footnote, Theme.Text.secondary, maxLines = 1) }
            }
            Spacer(Modifier.width(8.dp))
            if (low) {
                Sym(
                    "exclamationmark.circle", IosFont.footnote, Theme.Status.failed,
                    contentDescription = L10n.tr(if ((left ?: 0.0).roundToInt() <= 0) "Used up" else "Running low"),
                )
                Spacer(Modifier.width(8.dp))
            }
            T(
                window.figure, IosFont.subheadline.copy(fontFeatureSettings = tabular),
                if (low) Theme.Status.failed else Theme.Text.primary, maxLines = 1,
            )
        }
        if (left != null) {
            Box(Modifier.fillMaxWidth().height(4.dp).clip(CircleShape).background(Theme.P.line2.value)) {
                if (left > 0) Box(
                    Modifier.fillMaxHeight().widthIn(min = 4.dp).fillMaxWidth((left / 100).toFloat())
                        .clip(CircleShape).background(if (low) Theme.Status.failed else Theme.Text.primary),
                )
            }
        }
    }
}
