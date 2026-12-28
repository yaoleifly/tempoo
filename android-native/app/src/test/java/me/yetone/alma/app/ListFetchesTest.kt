package me.yetone.alma.app

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.currentTime
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Test

/**
 * Discord (pseudoyu): GET /api/threads 150-600 times a minute through the
 * relay. Thread-list fetches are coalesced: one at a time, and the triggers
 * that arrive while one runs share a single trailing run.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class ListFetchesTest {
    @Test fun triggersDuringAFetchShareOneTrailingRun() = runTest {
        val f = ListFetches<ListFetch>(backgroundScope)
        val ran = mutableListOf<ListFetch>()
        val gate = CompletableDeferred<Unit>()
        val op: suspend (ListFetch) -> Unit = { k -> ran += k; if (ran.size == 1) gate.await() }
        val first = launch { f.run(ListFetch.Bootstrap, op) }
        advanceUntilIdle()
        // A reconnect and a few more while the bootstrap is still out.
        val others = List(5) { launch { f.run(ListFetch.Refresh, op) } }
        advanceUntilIdle()
        gate.complete(Unit)
        first.join(); others.forEach { it.join() }
        assertEquals("six triggers, two fetches", listOf(ListFetch.Bootstrap, ListFetch.Refresh), ran)
        assertEquals(2, f.runs)
    }

    @Test fun theTrailingRunIsTheLargestKindAskedFor() = runTest {
        val f = ListFetches<ListFetch>(backgroundScope)
        val ran = mutableListOf<ListFetch>()
        val gate = CompletableDeferred<Unit>()
        val op: suspend (ListFetch) -> Unit = { k -> ran += k; if (ran.size == 1) gate.await() }
        val first = launch { f.run(ListFetch.Refresh, op) }
        advanceUntilIdle()
        val a = launch { f.run(ListFetch.Refresh, op) }
        val b = launch { f.run(ListFetch.Bootstrap, op) }
        advanceUntilIdle()
        gate.complete(Unit)
        first.join(); a.join(); b.join()
        assertEquals(listOf(ListFetch.Refresh, ListFetch.Bootstrap), ran)
    }

    @Test fun sequentialTriggersEachFetch() = runTest {
        val f = ListFetches<ListFetch>(backgroundScope)
        var n = 0
        f.run(ListFetch.Refresh) { n += 1 }
        f.run(ListFetch.Refresh) { n += 1 }
        assertEquals("nothing is skipped once a fetch is done", 2, n)
    }

    @Test fun aFailedFetchIsAskedAgainLessAndLessOften() = runTest {
        val f = RetriedFetch(backgroundScope)
        val at = mutableListOf<Long>()
        var works = false
        val op: suspend () -> Boolean = { at += currentTime; works }
        f.run(op)
        advanceTimeBy(12_000)
        // Another trigger, before the wait is over: no second wait beside it.
        f.run(op)
        advanceTimeBy(7_000)
        assertEquals(listOf(0L, 2_000L, 4_000L, 7_000L, 11_500L, 12_000L, 18_250L), at)
        advanceTimeBy(600_000)
        assertEquals("the longest wait", 30_000L, at[at.size - 1] - at[at.size - 2])

        at.clear(); works = true
        f.run(op)
        advanceTimeBy(600_000)
        assertEquals("asked again after it worked", 1, at.size)

        at.clear(); works = false
        f.run(op)
        advanceTimeBy(2_001)
        assertEquals("a failure after that waits from the start", listOf(0L, 2_000L), at.map { it - at[0] })
        f.stop()
        advanceTimeBy(600_000)
        assertEquals("asked again after the computer was left", 2, at.size)
    }
}
