package me.yetone.alma.personal

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

/** The running tasks as the lines their list draws (postmortem/729). */
class RunLinesTest {
    private val noon = Instant.parse("2026-12-20T12:00:00Z")

    private fun run(id: String, status: BackgroundRun.Status = BackgroundRun.Status.Done) = PersonalTask.Run(
        BackgroundRun(id, "routine", id, status, threadId = null, startedAt = noon, summary = null, error = null, costUsd = 0.0),
    )

    /** Every card opens once and closes once, and a name is never inside one. */
    private fun assertCardsClosed(lines: List<RunLine>) {
        var open = false
        for (l in lines) {
            if (l.kind != RunLine.Kind.Task) {
                assertFalse("a name inside a card: ${l.key}", open)
                continue
            }
            assertEquals("first strip of ${l.key}", !open, l.first)
            open = !l.last
        }
        assertFalse("the last card is closed", open)
    }

    @Test fun theTwoSectionsAreCardsUnderTheirNames() {
        val lines = RunLine.lines(listOf(run("a", BackgroundRun.Status.Running), run("b"), run("c", BackgroundRun.Status.Waiting), run("d")))
        assertCardsClosed(lines)
        assertEquals(
            listOf(RunLine.Kind.Title, RunLine.Kind.Task, RunLine.Kind.Task, RunLine.Kind.Title, RunLine.Kind.Task, RunLine.Kind.Task),
            lines.map { it.kind },
        )
        assertEquals(listOf("In progress", "Recent"), lines.filter { it.kind == RunLine.Kind.Title }.map { it.title })
        assertEquals(listOf(true, false), lines.filter { it.kind == RunLine.Kind.Title }.map { it.first })
    }

    @Test fun nothingRunningSaysSoAndKeepsTheRecentOnes() {
        assertEquals(listOf(RunLine.Kind.Empty), RunLine.lines(emptyList()).map { it.kind })
        val lines = RunLine.lines(listOf(run("a")))
        assertCardsClosed(lines)
        assertEquals(listOf(RunLine.Kind.Empty, RunLine.Kind.Title, RunLine.Kind.Task), lines.map { it.kind })
        assertFalse(lines[1].first)
    }

    @Test fun thirtyFinishedOnesShowAndEveryRunningOne() {
        val lines = RunLine.lines((0 until 40).map { run("on$it", BackgroundRun.Status.Running) } + (0 until 50).map { run("off$it") })
        assertCardsClosed(lines)
        assertEquals(40 + 30, lines.count { it.kind == RunLine.Kind.Task })
        assertEquals("off29", (lines.last().task as PersonalTask.Run).run.id)
        assertTrue(lines.last().last)
    }

    /** A list crashes on a key it already has. */
    @Test fun aTaskListedTwiceHasTwoKeys() {
        val lines = RunLine.lines(listOf(run("a", BackgroundRun.Status.Running), run("a"), run("a"), run("b")))
        assertCardsClosed(lines)
        assertEquals(lines.size, lines.map { it.key }.toSet().size)
    }
}
