package me.yetone.alma.support

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.concurrent.atomic.AtomicInteger

/** A picture opened was downloaded twice at once: for its page, and to see whether it moves (#707). */
class SharedFetchTest {
    private val fetches = SharedFetch<String>(CoroutineScope(SupervisorJob() + Dispatchers.Default))
    private val asked = AtomicInteger()

    @Test fun whoAsksMeanwhileGetsTheSameOne() = runBlocking {
        val line = CompletableDeferred<String>()
        val load: suspend () -> String = { asked.incrementAndGet(); line.await() }
        val page = async(start = CoroutineStart.UNDISPATCHED) { fetches.of("a", load) }
        val moves = async(start = CoroutineStart.UNDISPATCHED) { fetches.of("a", load) }
        val other = async(start = CoroutineStart.UNDISPATCHED) { fetches.of("b") { "another" } }
        assertEquals("another", other.await())
        line.complete("picture")
        assertEquals("picture", page.await())
        assertEquals("picture", moves.await())
        assertEquals(1, asked.get())
    }

    @Test fun itGoesOnWhenTheFirstOneLeaves() = runBlocking {
        val line = CompletableDeferred<String>()
        val first = async(start = CoroutineStart.UNDISPATCHED) { fetches.of("a") { asked.incrementAndGet(); line.await() } }
        val second = async(start = CoroutineStart.UNDISPATCHED) { fetches.of("a") { asked.incrementAndGet(); line.await() } }
        first.cancelAndJoin()
        line.complete("picture")
        assertEquals("picture", second.await())
        assertEquals(1, asked.get())
    }

    @Test fun aFailedOneIsNotKept() = runBlocking {
        assertTrue(runCatching { fetches.of("a") { error("no line") } }.isFailure)
        assertEquals("picture", fetches.of("a") { "picture" })
    }
}
