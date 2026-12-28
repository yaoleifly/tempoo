// Today: what came of everything that ran on the user's behalf on one day
// (routines, work handed to Alma, routed messages, herdr follow-ups), one
// row a run, read in one request from the computer's
// /api/personal/today. What waits for the user is pinned on top; the runs
// that had nothing to say are folded away. The same page as on iOS and the
// desktop.

package me.yetone.alma.personal

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Iso
import me.yetone.alma.support.JsonValue
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.ZonedDateTime

data class TodayFile(val path: String, val title: String?, val description: String?) {
    val name: String get() = title ?: me.yetone.alma.agents.HerdrSent.name(path)

    companion object {
        fun from(j: JsonValue): TodayFile? {
            val p = j["path"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return TodayFile(p, j["title"]?.string?.takeIf { it.isNotEmpty() }, j["description"]?.string?.takeIf { it.isNotEmpty() })
        }
    }
}

/** One run (or an approval, or a herdr chat that needs input). */
data class TodayRow(
    val id: String,
    /** routine, dispatch, inbound, approval or herdr. */
    val kind: String,
    val title: String,
    /** done, failed, waiting, skipped, pending (an approval) or blocked (herdr). */
    val status: String,
    val summary: String,
    val at: Instant?,
    /** The message to jump to, in [threadId] (the main conversation) when the computer found it there. */
    val messageId: String? = null,
    val threadId: String? = null,
    /** The conversation the run itself went on in. */
    val runThreadId: String? = null,
    val herdrPaneId: String? = null,
    val files: List<TodayFile> = emptyList(),
    /** A failed run: quota, rateLimit, auth, network or overloaded (null when the computer can't tell). */
    val failure: String? = null,
    val retries: Int = 0,
) {
    val isFailure: Boolean get() = status == "failed"

    /** What the run was, when it has no title of its own. */
    val kindLabel: String
        get() = when (kind) {
            "dispatch" -> "Dispatched"
            "inbound" -> "Message"
            "approval" -> "Needs your OK"
            "herdr" -> "Needs input"
            else -> "Routine"
        }

    /** What waits on the user says so, in a word beside a small mark; a finished run says nothing about itself. */
    val statusLabel: String?
        get() = when (status) {
            "failed" -> "Failed"
            "pending" -> "Needs your OK"
            "blocked" -> "Needs input"
            "waiting" -> "Waiting for you"
            else -> null
        }

    val statusSymbol: String
        get() = when (status) {
            "failed" -> "exclamationmark.circle.fill"
            "pending" -> "hand.raised.fill"
            "blocked" -> "ellipsis.bubble"
            else -> "clock.fill"
        }

    /**
     * The row's second line (English; the view translates it). A failure is
     * said in the reader's words, never the raw "[Failed after 3 retries]
     * AI_APICallError…", unless the run wrote its reason in a sentence of
     * its own.
     */
    val detail: String
        get() {
            if (status != "failed") return summary.ifEmpty { kindLabel }
            when (failure) {
                "quota" -> return "Out of quota"
                "rateLimit" -> return "Rate limited"
                "auth" -> return "Key rejected or expired"
                "network" -> return "Couldn't connect"
                "overloaded" -> return "Service busy"
            }
            if (summary.any { it in '\u3040'..'\u30FF' || it in '\u4E00'..'\u9FFF' }) return summary
            if (retries > 0) return "Still failing after $retries retries"
            return "Didn't finish"
        }

    companion object {
        fun from(j: JsonValue): TodayRow? {
            val id = j["id"]?.string ?: return null
            fun s(k: String) = j[k]?.string?.takeIf { it.isNotEmpty() }
            return TodayRow(
                id = id,
                kind = s("kind") ?: "routine",
                title = s("title") ?: "Background run",
                status = s("status") ?: "done",
                summary = j["summary"]?.string ?: "",
                at = Iso.parse(s("at")),
                messageId = s("messageId"),
                threadId = s("threadId"),
                runThreadId = s("runThreadId"),
                herdrPaneId = s("herdrPaneId"),
                files = j["files"]?.array.orEmpty().mapNotNull { TodayFile.from(it) },
                failure = s("failure"),
                retries = j["retries"]?.int ?: 0,
            )
        }
    }
}

data class TodayPage(
    val attention: List<TodayRow>,
    val items: List<TodayRow>,
    val quiet: List<TodayRow>,
    /** Runs still going (today only): they show up here once they end. */
    val running: Int,
) {
    val isEmpty: Boolean get() = attention.isEmpty() && items.isEmpty()

    companion object {
        fun from(j: JsonValue?) = TodayPage(
            attention = j?.get("attention")?.array.orEmpty().mapNotNull { TodayRow.from(it) },
            items = j?.get("items")?.array.orEmpty().mapNotNull { TodayRow.from(it) },
            quiet = j?.get("quiet")?.array.orEmpty().mapNotNull { TodayRow.from(it) },
            running = j?.get("running")?.int ?: 0,
        )
    }
}

/** Today, yesterday, or the week before that. */
enum class TodaySpan(val label: String) {
    Today("Today"), Yesterday("Yesterday"), Earlier("Earlier");

    /** `?date=` and `?days=`: the last day of the window and how many days it spans. */
    fun window(today: LocalDate): Pair<LocalDate, Int> = when (this) {
        Today -> today to 1
        Yesterday -> today.minusDays(1) to 1
        Earlier -> today.minusDays(2) to 7
    }

    val emptyText: String
        get() = when (this) {
            Today -> "Nothing yet today"
            Yesterday -> "Nothing yesterday"
            Earlier -> "Nothing in these days"
        }
}

/** `GET /api/personal/today?date=…&days=…&tz=…`; tz is the phone's offset east of UTC, in minutes. */
suspend fun AlmaApi.personalToday(date: LocalDate, days: Int, zone: ZoneId = ZoneId.systemDefault()): TodayPage {
    val tz = ZonedDateTime.now(zone).offset.totalSeconds / 60
    val q = AlmaApi.query("date" to date.toString(), "days" to days.toString(), "tz" to tz.toString())
    return TodayPage.from(check(backend.get("/api/personal/today$q")).json)
}

class TodayModel {
    var span by mutableStateOf(TodaySpan.Today)
    /** Each span's last answer, so switching back shows it at once. */
    val pages = mutableStateMapOf<TodaySpan, TodayPage>()
    var error by mutableStateOf<String?>(null); private set
    /** The computer's Alma predates the page (404). */
    var needsMacUpdate by mutableStateOf(false); private set
    /** Which day the pages were read for: past midnight they are stale. */
    private var day: LocalDate? = null

    val page: TodayPage? get() = pages[span]

    suspend fun load(api: AlmaApi?, span: TodaySpan = this.span, today: LocalDate = LocalDate.now()) {
        api ?: return
        if (day != today) {
            pages.clear()
            day = today
        }
        val (date, days) = span.window(today)
        try {
            // Every run that starts, waits or ends asks again, and most
            // answers are the page already up.
            val page = api.personalToday(date, days)
            if (pages[span] != page) pages[span] = page
            error = null
            needsMacUpdate = false
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: ApiError) {
            if (e.status == 404) needsMacUpdate = true
            else if (pages[span] == null) error = ErrorText.of(e, "Couldn't load")
        } catch (e: Throwable) {
            if (pages[span] == null) error = ErrorText.of(e, "Couldn't load")
        }
    }

    /** A canned page (debug launches and screenshot tests). */
    fun seed(span: TodaySpan, page: TodayPage) {
        day = LocalDate.now()
        pages[span] = page
    }

    companion object {
        /**
         * The days of [rows], newest first, each with its rows (for the
         * week under Earlier).
         */
        fun byDay(rows: List<TodayRow>, zone: ZoneId = ZoneId.systemDefault()): List<Pair<LocalDate?, List<TodayRow>>> =
            rows.groupBy { it.at?.atZone(zone)?.toLocalDate() }.entries
                .sortedByDescending { it.key ?: LocalDate.MIN }
                .map { it.key to it.value }
    }
}

/** Canned pages for `ALMA_DEV_TODAY=full|empty|attention` and the screenshot tests. */
object TodaySamples {
    private fun at(h: Int, m: Int, daysAgo: Long = 0): Instant =
        LocalDate.now().minusDays(daysAgo).atTime(h, m).atZone(ZoneId.systemDefault()).toInstant()

    private val quiet = listOf(
        TodayRow("hb3", "routine", "Heartbeat", "done", "HEARTBEAT_OK", at(10, 30)),
        TodayRow("hb2", "routine", "Heartbeat", "done", "Nothing to report", at(9, 30)),
        TodayRow("mail", "inbound", "Mail: Weekly deals from a store you once bought socks from", "done", "Ignored", at(9, 12)),
    )

    private val items = listOf(
        TodayRow(
            "clips", "dispatch", "herdr · hunch", "done",
            "Re-recorded the three onboarding clips at 60 fps and pushed them to the review branch", at(11, 31),
            messageId = "m1", threadId = "main", herdrPaneId = "p1",
            files = listOf(
                TodayFile("/Users/me/hunch/clips/01-welcome-and-sign-in.mp4", null, null),
                TodayFile("/Users/me/hunch/clips/02-first-chat.mp4", null, null),
                TodayFile("/Users/me/hunch/clips/03-routines.mp4", null, null),
                TodayFile("/Users/me/hunch/clips/notes.md", null, null),
            ),
        ),
        TodayRow("brief", "routine", "Morning brief", "done", "Three PRs wait for your review, and the deploy from last night went through", at(8, 2), messageId = "r1", threadId = "main"),
        TodayRow("tg", "inbound", "Telegram: Mia", "done", "Mia asked whether Friday still works; I said yes and put it on your calendar", at(7, 48), messageId = "r2", threadId = "main"),
        TodayRow(
            "report", "routine", "Weekly spending", "done", "Spent \$412 this week, \$80 under budget", at(7, 0), messageId = "r3", threadId = "main",
            files = listOf(TodayFile("/Users/me/Reports/spending-week-47.pdf", null, null)),
        ),
    )

    private val attention = listOf(
        TodayRow("approval:a1", "approval", "Pay invoice", "pending", "Pay \$40 to Acme Hosting for the December plan", at(10, 31), messageId = "m9", threadId = "main"),
        TodayRow("herdr:p2", "herdr", "herdr · alma", "blocked", "Which branch should the release go out from?", at(10, 20), herdrPaneId = "p2"),
        TodayRow("fail", "dispatch", "Deploy the docs site", "failed", "wrangler: 401 Unauthorized — the API token expired", at(10, 12), messageId = "m8", threadId = "main", failure = "auth"),
    )

    private fun mail(id: String, title: String, summary: String, h: Int, m: Int) =
        TodayRow(id, "routine", title, "done", summary, at(h, m), messageId = "m-$id", threadId = "main")

    /** The day the page was first shot on (2026-11-26), as the computer now writes it: one run failed, four mail digests, two quiet. */
    private val inbox = TodayPage(
        attention = listOf(
            TodayRow("f1", "routine", "邮件重要事项巡检", "failed", "Too Many Requests", at(3, 17), failure = "rateLimit", retries = 3),
        ),
        items = listOf(
            mail("i1", "邮件重要事项巡检", "Tutti 今天 09:50 发来合同修改意见，需要你周五前回复", 12, 10),
            mail("i2", "AI 每日新闻", "OpenAI 发布新的推理模型，API 价格降了一半", 10, 1),
            mail("i3", "邮件重要事项巡检", "报销单被财务退回，缺 11 月的发票", 9, 11),
            mail("i4", "邮件重要事项巡检", "Stripe 周四打款 \$1,240.18，不用处理", 6, 8),
        ),
        quiet = listOf(mail("q1", "邮件重要事项巡检", "HEARTBEAT_OK", 8, 0), mail("q2", "邮件重要事项巡检", "HEARTBEAT_OK", 7, 0)),
        running = 0,
    )

    /** `full`: output, nothing waiting; `attention`: output and three that wait; `inbox`: a day of mail digests; `empty`: only quiet runs. */
    fun page(kind: String): TodayPage = when (kind) {
        "inbox" -> inbox
        "empty" -> TodayPage(emptyList(), emptyList(), quiet.take(2), running = 0)
        "attention" -> TodayPage(attention, items.take(2), quiet, running = 1)
        else -> TodayPage(emptyList(), items, quiet, running = 0)
    }

    /** Under Earlier: a few days of rows. */
    val earlier = TodayPage(
        attention = emptyList(),
        items = listOf(
            TodayRow("e1", "routine", "Morning brief", "done", "Two PRs merged overnight; nothing waits", at(8, 1, 2), messageId = "x1", threadId = "main"),
            TodayRow("e2", "dispatch", "Book the dentist", "done", "Booked Thursday 10:00 with Dr. Lin", at(15, 20, 3), messageId = "x2", threadId = "main"),
            TodayRow("e3", "routine", "Morning brief", "done", "Quiet night: no new issues, one PR approved", at(8, 0, 3), messageId = "x3", threadId = "main"),
        ),
        quiet = emptyList(),
        running = 0,
    )
}
