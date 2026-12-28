package me.yetone.alma.relay

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeoutOrNull
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Coming back to the app on a relay link that may be dead (X: ZhiLinBu). */
class ResumeRaceTest {
    private fun ms(since: Long) = (System.nanoTime() - since) / 1_000_000

    @Test
    fun aLivingLinkIsKeptWithoutADial() = runBlocking {
        var dials = 0
        val out = ResumeRace.run<String>(400, prove = { delay(50); null }, dial = { dials += 1; CompletableDeferred("new") })
        assertEquals(ResumeOutcome.Alive, out)
        assertEquals(0, dials)
    }

    @Test
    fun aSocketKnownToBeClosedIsNotWaitedFor() = runBlocking {
        val began = System.nanoTime()
        val out = ResumeRace.run<String>(2_000, prove = { "closed" }, dial = { CompletableDeferred("new") })
        assertEquals(ResumeOutcome.Dead("closed"), out)
        assertTrue("took ${ms(began)}ms", ms(began) < 1_000)
    }

    /** The report: 5 s of silence, and only then a dial. */
    @Test
    fun theNewLinkDoesNotWaitForTheSilenceToEnd() = runBlocking {
        val began = System.nanoTime()
        val out = ResumeRace.run(100, prove = { delay(5_000); "silent" }, dial = { async { delay(200); "new" } })
        assertEquals(ResumeOutcome.Fresh("new"), out)
        assertTrue("took ${ms(began)}ms", ms(began) < 2_500)
    }

    @Test
    fun theOldLinkWinsWhenItAnswersFirst() = runBlocking {
        val dial = CompletableDeferred<String>()
        val out = ResumeRace.run<String>(20, prove = { delay(150); null }, dial = { dial })
        assertEquals(ResumeOutcome.Alive, out)
        assertFalse("the dial is the caller's to give up", dial.isCancelled)
    }

    @Test
    fun aDialStillOnItsWayOutlivesTheDeadLink() = runBlocking {
        val dial: Deferred<String> = async { delay(400); "new" }
        val out = ResumeRace.run<String>(20, prove = { delay(100); "silent" }, dial = { dial })
        assertEquals(ResumeOutcome.Dead("silent"), out)
        assertTrue(dial.isActive)
        assertNull(ResumeRace.up(dial))
        assertEquals("new", dial.await())
        assertEquals("new", ResumeRace.up(dial))
    }

    @Test
    fun aFailedDialLeavesTheVerdictToTheOldLink() = runBlocking {
        val failed = CompletableDeferred<String>().apply { completeExceptionally(IllegalStateException("no route")) }
        assertEquals(ResumeOutcome.Alive, ResumeRace.run<String>(20, prove = { delay(150); null }, dial = { failed }))
        assertEquals(ResumeOutcome.Dead("silent"), ResumeRace.run<String>(20, prove = { delay(150); "silent" }, dial = { failed }))
        assertNull(ResumeRace.up(failed))
    }

    @Test
    fun aCancelledCheckStopsAtOnce() = runBlocking {
        val began = System.nanoTime()
        val out = withTimeoutOrNull(150) {
            ResumeRace.run<String>(20, prove = { delay(5_000); null }, dial = { CompletableDeferred() })
        }
        assertNull(out)
        assertTrue("took ${ms(began)}ms", ms(began) < 2_000)
    }

    @Test
    fun aLongAbsenceDialsAtOnce() {
        assertEquals(ResumeRace.HEAD_START, ResumeRace.headStart(0))
        assertEquals(ResumeRace.HEAD_START, ResumeRace.headStart(ResumeRace.LONG_AWAY - 1))
        assertEquals(0L, ResumeRace.headStart(ResumeRace.LONG_AWAY))
    }

    @Test
    fun theTimeAwayIsMeasured() {
        AppPresence.wentToBackground()
        Thread.sleep(60)
        AppPresence.becameActive()
        val away = AppPresence.lastAway
        assertTrue("away ${away}ms", away in 50..5_000)
        // Becoming active again without having left doesn't start over.
        AppPresence.becameActive()
        assertEquals(away, AppPresence.lastAway)
    }
}
