package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant
import java.time.ZoneId
import java.time.ZonedDateTime
import java.util.Locale

/** What Needs You holds beyond herdr's status: what a blocked agent waits
 *  for, an agent that quit mid-turn, and what the user swiped away
 *  (iOS: HerdrNeedsYouTests.swift). */
class HerdrNeedsYouTest {
    private fun snapshot(vararg panes: JsonValue): HerdrSnapshot = HerdrSnapshot.from(
        JsonValue.of(
            "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"))),
            "tabs" to JsonValue.Arr(listOf("t1", "t2", "t3").map { JsonValue.of("tab_id" to it, "workspace_id" to "w1") }),
            "panes" to JsonValue.Arr(panes.toList()),
        ),
    )

    private val asking = JsonValue.of("pane_id" to "a", "workspace_id" to "w1", "tab_id" to "t1", "agent" to "claude", "agent_status" to "blocked", "blocked_kind" to "ask")
    private val finished = JsonValue.of("pane_id" to "b", "workspace_id" to "w1", "tab_id" to "t2", "agent" to "codex", "agent_status" to "done")
    private val quit = JsonValue.of(
        "pane_id" to "c", "workspace_id" to "w1", "tab_id" to "t3", "agent_status" to "unknown",
        "agent_exited" to JsonValue.of("agent" to "claude", "at" to 1_700_000_000_000L),
    )

    @Test fun readsWhatAnAgentWaitsForAndOneThatQuit() {
        val snap = snapshot(asking, finished, quit)
        assertEquals("ask", snap.pane("a")?.blockedKind)
        assertEquals(true, snap.pane("c")?.exited)
        assertEquals("claude", snap.pane("c")?.exitedAgent)
        assertFalse(snap.pane("b")!!.exited)
        // Questions, then agents that quit, then finished ones.
        assertEquals(listOf("a", "c", "b"), snap.needsYou.map { it.id })
    }

    @Test fun handledLeavesNeedsYouUntilThePaneWaitsAgain() {
        val snap = snapshot(asking, finished, quit)
        // A finished agent is news, not a request: it waits in Settled.
        assertEquals(listOf("a", "c"), AgentsModel.waitingOnYou(snap, emptySet()).map { it.id })

        val a = snap.pane("a")!!.attentionKey!!
        val c = snap.pane("c")!!.attentionKey!!
        assertEquals(emptyList<String>(), AgentsModel.waitingOnYou(snap, setOf(a, c)).map { it.id })
        assertEquals(listOf("a"), AgentsModel.waitingOnYou(snap, setOf(c)).map { it.id })

        // Back at work, then asking again: it is news again.
        val working = JsonValue.of("pane_id" to "a", "workspace_id" to "w1", "tab_id" to "t1", "agent" to "claude", "agent_status" to "working")
        var handled = AgentsModel.stillHandled(setOf(a, c), snapshot(working, finished, quit))
        assertEquals(setOf(c), handled)
        handled = AgentsModel.stillHandled(handled, snap)
        assertEquals(listOf("a"), AgentsModel.waitingOnYou(snap, handled).map { it.id })
    }

    @Test fun aChatMarkedDoneIsNoNews() {
        val snap = snapshot(asking, finished, quit)
        val away = setOf("t2", "t3")
        assertEquals(listOf("a"), AgentsModel.waitingOnYou(snap, emptySet(), away).map { it.id })
        assertEquals(listOf("b"), AgentsModel.doneUnread(snap, emptySet()).map { it.id })
        assertEquals(emptyList<String>(), AgentsModel.doneUnread(snap, emptySet(), away).map { it.id })
    }

    @Test fun doneTakesTheChatsListedUnderItAlong() {
        val at = Instant.ofEpochSecond(1_700_000_000)
        val under = mapOf("worker" to "lead", "other" to "busy")
        assertEquals(emptySet<String>(), AgentAttention.away(emptyMap(), under))
        assertEquals(setOf("lead", "worker", "alone"), AgentAttention.away(mapOf("lead" to at, "alone" to at), under))
        // A worker goes where its lead is, whatever its own mark.
        assertEquals(emptySet<String>(), AgentAttention.away(mapOf("other" to at), under))
        assertEquals(listOf("b", "a", "c"), AgentAttention.newestFirst(mapOf("c" to at, "a" to at, "b" to at.plusSeconds(1))))
    }

    @Test fun onlyAChatThatHasStoppedCanBeMarkedDone() {
        fun pane(id: String, tab: String, status: String, vararg more: Pair<String, Any?>) = JsonValue.of(
            "pane_id" to id, "workspace_id" to "w1", "tab_id" to tab, "agent" to "claude", "agent_status" to status, *more,
        )
        fun can(tab: String, vararg panes: JsonValue, under: Map<String, String> = emptyMap(), leads: Set<String> = emptySet()) =
            AgentAttention.canSettle(tab, snapshot(*panes), under, leads)
        assertTrue(can("t1", pane("a", "t1", "idle")))
        assertTrue(can("t1", pane("a", "t1", "done")))
        assertFalse(can("t1", pane("a", "t1", "working")))
        assertFalse(can("t1", pane("a", "t1", "blocked")))
        assertFalse("another agent of the tab works", can("t1", pane("a", "t1", "idle"), pane("b", "t1", "working")))
        assertFalse("one listed under it works", can("t1", pane("a", "t1", "idle"), pane("b", "t2", "working"), under = mapOf("t2" to "t1")))
        assertFalse("it goes with its lead", can("t2", pane("a", "t1", "idle"), pane("b", "t2", "idle"), under = mapOf("t2" to "t1")))
        assertFalse("its lead chat is running", can("t1", pane("a", "t1", "idle"), leads = setOf("a")))
        assertTrue("out of quota, it has stopped", can("t1", pane("a", "t1", "blocked", "usage_limit" to JsonValue.of("message" to "Limit reached"))))
    }

    @Test fun laterOffersAnHourTonightAndTomorrowMorning() {
        val zone = ZoneId.of("Asia/Shanghai")
        val morning = ZonedDateTime.of(2026, 11, 15, 10, 0, 0, 0, zone).toInstant()
        val id: (String) -> String = { it }
        val choices = LaterChoice.all(morning, zone, Locale.US, id)
        assertEquals(3, choices.size)
        assertEquals(morning.plusSeconds(3600), choices[0].date)
        assertEquals(20, choices[1].date.atZone(zone).hour)
        assertEquals(16, choices[2].date.atZone(zone).dayOfMonth)
        assertEquals(9, choices[2].date.atZone(zone).hour)
        assertEquals("In 1 Hour", choices[0].title)
        assertTrue(choices[1].title, choices[1].title.startsWith("This Evening · 8:00"))
        assertTrue(choices[2].title, choices[2].title.startsWith("Tomorrow Morning · 9:00"))
        // Late in the evening, this evening is gone.
        val late = ZonedDateTime.of(2026, 11, 15, 19, 0, 0, 0, zone).toInstant()
        assertEquals(2, LaterChoice.all(late, zone, Locale.US, id).size)
    }

    @Test fun laterSaysWhenAChatComesBack() {
        val zone = ZoneId.of("Asia/Shanghai")
        val now = ZonedDateTime.of(2026, 11, 15, 10, 0, 0, 0, zone).toInstant()
        val id: (String) -> String = { it }
        fun at(day: Int, hour: Int): Instant = ZonedDateTime.of(2026, 11, day, hour, 0, 0, 0, zone).toInstant()
        assertTrue(LaterChoice.`when`(at(15, 20), now, zone, Locale.US, id).startsWith("8:00"))
        assertTrue(LaterChoice.`when`(at(16, 9), now, zone, Locale.US, id).startsWith("Tomorrow 9:00"))
        assertTrue(LaterChoice.`when`(at(18, 9), now, zone, Locale.US, id).startsWith("Wed 9:00"))
    }

    @Test fun laterKeepsOneLinePerChat() {
        val m = mapOf("t2" to Instant.ofEpochSecond(200), "t1" to Instant.ofEpochSecond(100))
        assertEquals("t1\t100\nt2\t200", laterFormat(m))
        assertEquals(m, laterParse(laterFormat(m)))
        assertEquals(emptyMap<String, Instant>(), laterParse(""))
        assertEquals(mapOf("t1" to Instant.ofEpochSecond(5)), laterParse("t1\t5\nbad\n\tx"))
    }

    @Test fun readsAPullRequest() {
        val pr = HerdrPR.from(
            JsonValue.of(
                "number" to 42, "url" to "https://github.com/o/r/pull/42", "title" to "Fix", "state" to "OPEN",
                "branch" to "fix", "base" to "main", "checks" to "success", "mergeable" to "MERGEABLE",
            ),
        )
        assertNotNull(pr)
        assertEquals(42, pr!!.number)
        assertEquals(HerdrPR.Checks.Success, pr.checks)
        assertTrue(pr.canMerge)
        assertFalse(pr.failing)
        assertTrue(pr.copy(checks = HerdrPR.Checks.Failure).failing)
        assertFalse(pr.copy(checks = HerdrPR.Checks.Failure).canMerge)
        assertFalse(pr.copy(mergeable = "CONFLICTING").canMerge)
        assertFalse(pr.copy(draft = true).canMerge)
        assertFalse(pr.copy(state = HerdrPR.State.Merged).canMerge)
        assertTrue(pr.copy(checks = null).canMerge)
        assertEquals(HerdrPR.State.Merged, HerdrPR.from(JsonValue.of("number" to 1, "url" to "u", "state" to "MERGED"))!!.state)
        assertNull(HerdrPR.from(JsonValue.of("number" to 1)))
        assertNull(HerdrPR.from(JsonValue.of("url" to "u")))
    }

    @Test fun fixCIPromptNamesThePullRequest() {
        val p = AgentsModel.fixCIPrompt(HerdrPR(7, "https://x/7", branch = "feat"))
        assertTrue(p, p.contains("#7"))
    }

    @Test fun snoozedPaneParsedAndExcludedFromNeedsYou() {
        val futureMs = Instant.now().plusSeconds(2 * 3600 + 15 * 60).toEpochMilli()
        val snoozed = JsonValue.of(
            "pane_id" to "s1",
            "workspace_id" to "w1",
            "tab_id" to "t2",
            "agent" to "codex",
            "agent_status" to "blocked",
            "blocked_kind" to "usage_limit",
            "usage_limit" to JsonValue.of("message" to "You've hit your usage limit", "reset_text" to "3:06 PM", "reset_at" to futureMs - 30_000L),
            "scheduled_resume" to JsonValue.of("send_at" to futureMs, "text" to "Continue", "auto" to true, "reason" to "usage_limit"),
        )
        val snap = snapshot(asking, snoozed)
        val p = snap.pane("s1")
        assertNotNull(p)
        assertEquals("usage_limit", p!!.blockedKind)
        assertEquals("3:06 PM", p.usageLimit?.resetText)
        assertEquals(true, p.scheduledResume?.auto)
        assertEquals("usage_limit", p.scheduledResume?.reason)
        assertTrue(p.isSnoozed())
        // Snoozed pane is excluded from Needs You, leaving only `asking`.
        assertEquals(listOf("a"), snap.needsYou.map { it.id })

        val now = Instant.parse("2026-12-15T13:00:00Z")
        assertEquals("2h 15m", HerdrSnoozeFormat.countdown(now.plusSeconds(2 * 3600 + 15 * 60), now))
        assertEquals("45m", HerdrSnoozeFormat.countdown(now.plusSeconds(45 * 60), now))
        assertEquals("30s", HerdrSnoozeFormat.countdown(now.plusSeconds(30), now))
        assertEquals("1d 3h", HerdrSnoozeFormat.countdown(now.plusSeconds(27 * 3600), now))
    }

    @Test
    fun unifiedRunningModelSwitchAndPiProxyEfforts() {
        val catalog = AgentLaunchCatalog(
            models = listOf(
                AgentModelOption(
                    id = "magpie/workbuddy-ai/deepseek-v4.1-flash",
                    label = "workbuddy-ai/deepseek-v4.1-flash",
                    group = "magpie",
                    efforts = listOf("off", "low", "high", "max"),
                ),
            ),
            efforts = AgentUnifiedModels.PI_EFFORTS,
        )
        assertEquals(
            "magpie/workbuddy-ai/deepseek-v4.1-flash",
            AgentUnifiedModels.matchInCatalog("workbuddy-ai/deepseek-v4.1-flash", catalog),
        )
        val running = AgentUnifiedModels(catalog, HerdrAgentSettings(model = "workbuddy-ai/deepseek-v4.1-flash", effort = "high"), AgentUnifiedModels.PI_EFFORTS)
        assertEquals("magpie/workbuddy-ai/deepseek-v4.1-flash", running.checkedModel)
        assertEquals(listOf("off", "low", "high", "max"), running.efforts)

        assertEquals("/model magpie/workbuddy-ai/deepseek-v4.1-flash", AgentSessionPick.modelCommand("pi", "magpie/workbuddy-ai/deepseek-v4.1-flash", false))
        assertEquals("/thinking high", AgentSessionPick.effortCommand("pi", "high", null))
        assertEquals("/switch magpie/workbuddy-ai/deepseek-v4.1-flash", AgentSessionPick.modelCommand("omp", "magpie/workbuddy-ai/deepseek-v4.1-flash", false))
        assertEquals("/effort xhigh", AgentSessionPick.effortCommand("omp", "xhigh", null))
        assertEquals("/model gpt-6.2-sol --reasoning=high", AgentSessionPick.effortCommand("codex", "high", "gpt-6.2-sol"))
        assertTrue(AgentSessionPick.supportsMidChatSwitch("pi"))
        assertTrue(AgentSessionPick.supportsMidChatSwitch("omp"))
        assertTrue(AgentSessionPick.supportsMidChatSwitch("codex"))
        assertTrue(AgentSessionPick.supportsMidChatSwitch("grok"))
        assertTrue(AgentSessionPick.supportsMidChatSwitch("codebuddy"))
    }
}
