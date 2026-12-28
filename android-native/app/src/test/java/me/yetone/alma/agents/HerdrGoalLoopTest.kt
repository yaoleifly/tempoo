package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** A chat's goal and loop (AgentGoal.kt): what GET /api/herdr/ongoing says,
 *  the words the chip and sheet show, and the lines the actions send. */
class HerdrGoalLoopTest {
    private val min = 60_000L
    private val clock: (Long) -> String = { "@${it / min}" }

    private val answer = """
        {"ongoing": {
          "p1": {"goal": {"objective": "All tests pass", "status": "active", "since": 0, "at": 600000, "checks": 3,
                          "last": {"at": 600000, "met": false, "reason": "Two failing"},
                          "earlier": [{"at": 300000, "met": false, "reason": "Five failing"}]},
                 "loop": {"prompt": "/babysit-prs", "every": 1800, "cron": null, "next": 2400000, "runs": 4, "since": 60000, "last": 600000}},
          "p2": {"goal": {"objective": "Ship", "status": "budget_limited", "since": 0, "at": 0, "checks": 0, "last": null, "earlier": [],
                          "tokenBudget": 500000, "tokensUsed": 182000, "timeUsedSeconds": 4320}, "loop": null},
          "p3": {"goal": null, "loop": null}
        }, "now": 1920000}
    """.trimIndent()

    @Test fun parsesTheAnswer() {
        val map = HerdrGoalLoop.map(JsonValue.parse(answer))!!
        assertEquals(setOf("p1", "p2"), map.keys) // nothing going on: nothing to show
        val g = map.getValue("p1").goal!!
        assertEquals("All tests pass", g.objective)
        assertTrue(g.active)
        assertEquals(3, g.checks)
        assertEquals("Two failing", g.last?.reason)
        assertEquals(1, g.earlier.size)
        val loop = map.getValue("p1").loop!!
        assertEquals(1800L, loop.every)
        assertNull(loop.cron)
        assertEquals(4, loop.runs)
        val codex = map.getValue("p2").goal!!
        assertTrue(codex.held)
        assertEquals(500000L, codex.tokenBudget)
        assertEquals(182000L, codex.tokensUsed)
        assertNull(map.getValue("p2").loop)
    }

    @Test fun notAnAnswerFromAnOlderAlma() {
        assertNull(HerdrGoalLoop.map(JsonValue.parse("""{"prs": {}}""")))
        assertNull(HerdrGoalLoop.map(null))
    }

    @Test fun chipWords() {
        val active = HerdrGoal("x", "active", since = min, at = 0)
        assertEquals("Goal", GoalLoopText.goalWord(active))
        assertEquals("32m", GoalLoopText.goalElapsed(active, 33 * min))
        assertEquals("Goal met", GoalLoopText.goalWord(active.copy(status = "met")))
        assertEquals("Goal met", GoalLoopText.goalWord(active.copy(status = "complete")))
        assertNull(GoalLoopText.goalElapsed(active.copy(status = "met"), 33 * min))
        assertEquals("Goal failed", GoalLoopText.goalWord(active.copy(status = "failed")))
        assertEquals("Paused", GoalLoopText.goalWord(active.copy(status = "paused")))
        assertEquals("Budget used up", GoalLoopText.goalWord(active.copy(status = "budget_limited")))
        assertEquals("Usage limit", GoalLoopText.goalWord(active.copy(status = "usage_limited")))
        assertEquals("Blocked", GoalLoopText.goalWord(active.copy(status = "blocked")))
        assertTrue(active.copy(status = "usage_limited").held)
        assertFalse(active.held)

        assertEquals("@40", GoalLoopText.loopWord(HerdrLoop("x", every = 1800, next = 40 * min), clock))
        assertEquals("Every 30m", GoalLoopText.loopWord(HerdrLoop("x", every = 1800), clock))
        assertEquals("Loop", GoalLoopText.loopWord(HerdrLoop("x"), clock))
    }

    @Test fun spans() {
        assertEquals("0m", GoalLoopText.span(-5))
        assertEquals("59m", GoalLoopText.span(59 * min + 59_000))
        assertEquals("1h", GoalLoopText.span(60 * min))
        assertEquals("1h 12m", GoalLoopText.span(72 * min))
        assertEquals("2d", GoalLoopText.span(49 * 60 * min))
        assertEquals("30m", GoalLoopText.interval(1800))
        assertEquals("1h", GoalLoopText.interval(3600))
        assertEquals("45s", GoalLoopText.interval(45))
    }

    @Test fun sheetLines() {
        val g = HerdrGoal("x", "active", since = 0, at = 0, checks = 3)
        assertEquals(listOf("Working", "32m"), GoalLoopText.goalState(g, 32 * min))
        assertEquals(listOf("Met", "took 47m"), GoalLoopText.goalState(g.copy(status = "met", since = min, at = 48 * min), 0))
        assertEquals(listOf("Set @0", "3 checks"), GoalLoopText.goalSet(g, clock, lang = "en"))
        assertEquals(listOf("Set @0", "1 check"), GoalLoopText.goalSet(g.copy(checks = 1), clock, lang = "en"))
        assertEquals(listOf("Set @0"), GoalLoopText.goalSet(g.copy(checks = 0), clock, lang = "en"))
        assertEquals("182k of 500k tokens", GoalLoopText.tokens(182_000, 500_000))
        assertEquals("1.2M tokens", GoalLoopText.tokens(1_200_000, null))

        val loop = HerdrLoop("/babysit-prs", every = 1800, next = 40 * min, runs = 4, since = 10 * min)
        assertEquals(listOf("Every 30m", "next in 9m"), GoalLoopText.loopRhythm(loop, 31 * min))
        assertEquals(listOf("Every 30m", "next soon"), GoalLoopText.loopRhythm(loop, 39 * min + 30_000))
        assertEquals(listOf("0 */2 * * *"), GoalLoopText.loopRhythm(HerdrLoop("x", cron = "0 */2 * * *"), 0))
        assertEquals(listOf("Self-paced"), GoalLoopText.loopRhythm(HerdrLoop("x"), 0))
        assertEquals(listOf("Run 4", "since @10"), GoalLoopText.loopRuns(loop, clock, lang = "en"))
        assertEquals(listOf("Since @10"), GoalLoopText.loopRuns(loop.copy(runs = 0), clock, lang = "en"))
    }

    @Test fun commands() {
        assertEquals(GoalLoopCommands.Agent.Claude, GoalLoopCommands.agent("claude"))
        assertEquals(GoalLoopCommands.Agent.Codex, GoalLoopCommands.agent("codex"))
        assertNull(GoalLoopCommands.agent("pi"))
        assertNull(GoalLoopCommands.agent(null))
        assertEquals("/goal all tests pass", GoalLoopCommands.setGoal("  all tests pass \n"))
        assertEquals("/goal clear", GoalLoopCommands.CLEAR_GOAL)
        assertEquals("/goal pause", GoalLoopCommands.PAUSE_GOAL)
        assertEquals("/goal resume", GoalLoopCommands.RESUME_GOAL)
        assertEquals("/loop 30m /babysit-prs", GoalLoopCommands.startLoop("/babysit-prs", LoopPace.HalfHour))
        assertEquals("/loop 10m check CI", GoalLoopCommands.startLoop("check CI", LoopPace.TenMinutes))
        assertEquals("/loop 1h check CI", GoalLoopCommands.startLoop("check CI", LoopPace.Hour))
        assertEquals("/loop check CI", GoalLoopCommands.startLoop("check CI", LoopPace.SelfPaced))
        assertTrue(GoalLoopCommands.STOP_LOOP.startsWith("Stop the loop"))
    }

    @Test fun rowMark() {
        assertTrue(HerdrGoalLoop(HerdrGoal("x", "active", 0, 0)).marksRow())
        assertTrue(HerdrGoalLoop(HerdrGoal("x", "paused", 0, 0)).marksRow())
        assertFalse(HerdrGoalLoop(HerdrGoal("x", "met", 0, 0)).marksRow())
        assertTrue(HerdrGoalLoop(HerdrGoal("x", "met", 0, 0), HerdrLoop("y")).marksRow())
    }
}
