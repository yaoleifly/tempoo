package me.yetone.alma.settings

import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import java.util.concurrent.CopyOnWriteArrayList
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Settings › Quota Left and Usage (port of QuotaUsageTests.swift). */
class QuotaUsageTest {
    private fun account(id: String, provider: String, vararg windows: Map<String, Any?>, more: Map<String, Any?> = emptyMap()) =
        mapOf("id" to id, "provider" to provider, "name" to provider, "windows" to windows.toList()) + more

    private fun window(name: String, used: Number, vararg more: Pair<String, Any?>) = mapOf("name" to name, "used" to used) + more

    private fun read(j: Map<String, Any?>): QuotaAccount = QuotaAccount.from(JsonValue.wrap(j))!!

    // Quota

    @Test fun loginsStandTogether() {
        val list = QuotaAccount.sorted(
            listOf(
                account("m1", "minimax"), account("x1", "openai"), account("c1", "claude"), account("a1", "agy-cli"),
                account("m2", "minimax"), account("c2", "claude-subscription"), account("c1", "claude"), mapOf("provider" to "no id"),
            ).mapNotNull { QuotaAccount.from(JsonValue.wrap(it)) },
        )
        assertEquals(listOf("c1", "c2", "x1", "a1", "m1", "m2"), list.map { it.id })
        assertEquals(listOf("claude", "claude", "codex", "agy", "minimax", "minimax"), list.map { it.vendor })
    }

    /** The desktop's own cases (quotaLeft in quota_glance.go). */
    @Test fun whatIsLeft() {
        // The tightest window counts, one model's own only by itself.
        assertEquals(36.0, read(account("a", "claude", window("5 hours", 20), window("7 days", 64), window("7 days · Fable", 97))).left!!, 1e-9)
        assertEquals(3.0, read(account("a", "claude", window("7 days · Fable", 97))).left!!, 1e-9)
        // Of groups, the one with the most left.
        assertEquals(
            70.0,
            read(account("a", "agy", window("5 hours", 100, "group" to "Gemini"), window("Weekly", 10, "group" to "Claude"), window("5 hours", 30, "group" to "Claude"))).left!!,
            1e-9,
        )
        // Words and no limit aren't shares; more than all used is none left.
        assertNull(read(account("a", "grok", window("Credits", 0, "text" to "12 left"), window("On-demand", 0, "unlimited" to true))).left)
        assertEquals(0.0, read(account("a", "grok", window("Month", 104))).left!!, 1e-9)
        assertTrue(QuotaAccount.isLow(10.4))
        assertFalse(QuotaAccount.isLow(10.6))
    }

    @Test fun windowsReadTheirNamesAndFigures() {
        val a = read(
            account(
                "a", "agy",
                window("5 hours", 12.6, "group" to "Gemini", "resetsAt" to "2026-12-28T09:30:00Z"),
                window("Weekly", 0, "group" to "Claude", "resetsAt" to "2027-01-02T09:30:00.250Z"),
                window("7 days · Fable", 50, "group" to "Gemini", "display" to "7.48 / 50"),
                window("Credits", 0, "text" to "12 left"),
                more = mapOf("account" to "me@example.com", "label" to "Work", "plan" to "Pro"),
            ),
        )
        assertEquals("Work", a.login)
        assertEquals(listOf("Gemini", "Gemini", "Claude", ""), a.windows.map { it.group }) // a group's side by side
        assertEquals(listOf("87%", "7.48 / 50", "100%", "12 left"), a.windows.map { it.figure })
        assertEquals(listOf("5-hour", "7-day · Fable", "Weekly", "Credits"), a.windows.map { it.title })
        val now = Instant.parse("2026-12-28T08:00:00Z")
        val clock = DateTimeFormatter.ofPattern("H:mm", Locale.US)
        val day = DateTimeFormatter.ofPattern("MMM d", Locale.US)
        val at = clock.format(Instant.parse("2026-12-28T09:30:00Z").atZone(ZoneId.systemDefault()))
        assertEquals("resets $at", a.windows[0].reset(now, clock, day))
        assertTrue(a.windows[2].reset(now, clock, day)!!.startsWith("resets Jan "))
        assertNull(a.windows[0].reset(now.plusSeconds(7200), clock, day)) // over already
        assertNull(a.windows[1].reset(now, clock, day))
    }

    @Test fun quotaAsksAgainWhilePendingAndKeepsWhatItKnows() = runBlocking {
        val one = account("c1", "claude", window("5 hours", 20))
        val two = account("x1", "codex", window("7 days", 20))
        val b = StatsBackend(mapOf("accounts" to listOf(one), "pending" to true), mapOf("accounts" to listOf(one, two)))
        val api = AlmaApi(b)
        val s = QuotaStore(every = 10)
        s.load(api)
        assertEquals(listOf("c1"), s.accounts.map { it.id })
        assertTrue(s.pending)
        val follow = launch { s.follow { api } }
        repeat(200) { if (s.pending) delay(10) }
        follow.cancel()
        assertEquals(listOf("c1", "x1"), s.accounts.map { it.id })

        s.load(api, refresh = true)
        assertEquals("POST /api/quotas/refresh", b.asked.last())
        b.status = 500
        s.load(api)
        assertEquals(FigureState.Ready, s.state)
        assertEquals(2, s.accounts.size)

        val old = QuotaStore()
        b.status = 404
        old.load(api)
        assertEquals(FigureState.Old, old.state)
    }

    // Usage

    private fun stats(days: List<Triple<String, Number, Number>> = emptyList(), cost: Double = 0.0, tokens: Double = 0.0, more: Map<String, Any?> = emptyMap()) =
        mapOf(
            "summary" to mapOf("totalCost" to cost, "totalTokens" to tokens, "messageCount" to if (tokens > 0) 128 else 0),
            "byDate" to days.map { (d, t, c) -> mapOf("date" to d, "totalTokens" to t, "cost" to c) },
        ) + more

    private fun usage(vararg days: Triple<String, Number, Number>) = UsageStats.from(JsonValue.wrap(stats(days.toList())))!!

    @Test fun barsHaveNoHoles() {
        val s = usage(Triple("2026-12-24", 10, 1), Triple("2026-12-27", 30, 2))
        val today = LocalDate.parse("2026-12-28")
        val week = s.bars(UsagePeriod.Week, today)
        assertEquals((21..28).map { "2026-12-$it" }, week.map { it.id })
        assertEquals(listOf(0.0, 0.0, 0.0, 10.0, 0.0, 0.0, 30.0, 0.0), week.map { it.tokens })
        assertEquals(28, s.bars(UsagePeriod.Month, today).size)
        assertEquals(27, s.bars(UsagePeriod.Month, LocalDate.parse("2026-12-26")).size) // the computer is a day ahead
        assertTrue(s.bars(UsagePeriod.Day, today).isEmpty())
    }

    @Test fun longPeriodsCountMonths() {
        val s = usage(Triple("2025-11-30", 5, 1), Triple("2026-02-01", 10, 1), Triple("2026-02-28", 20, 2), Triple("2026-03-08", 1, 0))
        val today = LocalDate.parse("2026-04-02")
        val all = s.bars(UsagePeriod.All, today)
        assertEquals(listOf("2025-11", "2025-12", "2026-01", "2026-02", "2026-03", "2026-04"), all.map { it.id })
        assertEquals(UsageStats.Bar("2026-02", tokens = 30.0, cost = 3.0), all[3])
        val year = usage(Triple("2026-02-01", 10, 1)).bars(UsagePeriod.Year, today)
        assertEquals(listOf("2026-01", "2026-02", "2026-03", "2026-04"), year.map { it.id })
    }

    @Test fun figuresAreShort() {
        assertEquals(listOf("0", "999", "1.5K", "2.35M", "3.21B"), listOf(0.0, 999.0, 1500.0, 2_345_678.0, 3_210_000_000.0).map(UsageStats::tokens))
        assertEquals(listOf("$0", "<$0.01", "$0.50", "$12.35", "$1,234.50"), listOf(0.0, 0.004, 0.5, 12.346, 1234.5).map(UsageStats::money))
    }

    @Test fun aFingerReadsTheBarUnderIt() {
        assertEquals(listOf(0, 0, 4, 9, 9), listOf(-20f, 5f, 49f, 99f, 140f).map { barAt(it, 100, 10) })
        assertEquals(0, barAt(5f, 0, 10))
    }

    @Test fun usageWaitsForThePrices() = runBlocking {
        val b = StatsBackend(stats(tokens = 10.0, more = mapOf("pricingReady" to false)), stats(cost = 2.0, tokens = 10.0))
        val s = UsageStore(every = 5)
        s.load(UsagePeriod.Month, AlmaApi(b))
        assertEquals(List(2) { "GET /api/usage/stats?period=month" }, b.asked)
        assertEquals(2.0, s.stats!!.cost, 1e-9)
        assertFalse(s.stats!!.pricesPending)
        // Known figures stay when the computer can't be asked; another
        // period's aren't shown in place of the one picked.
        b.status = 500
        s.load(UsagePeriod.Month, AlmaApi(b))
        assertEquals(FigureState.Ready, s.state)
        s.load(UsagePeriod.Year, AlmaApi(b))
        assertNotEquals(FigureState.Ready, s.state)
    }
}

/** Hands its answers out in turn; the last one stays. */
private class StatsBackend(vararg answers: Map<String, Any?>) : Backend {
    private var left = answers.toList()
    val asked = CopyOnWriteArrayList<String>()
    @Volatile var status = 200
    override val displayName = "test"
    override val isEncrypted = false

    override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
        asked += "$method $path"
        val a = left.first()
        if (left.size > 1) left = left.drop(1)
        return HttpResponse(status, emptyMap(), JsonValue.wrap(if (status == 200) a else mapOf("error" to "no")).encoded())
    }

    override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = error("no")
    override suspend fun socket(path: String): BackendSocket = error("no")
    override suspend fun shutdown() {}
}
