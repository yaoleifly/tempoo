package me.yetone.alma.networking

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.yield
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class OwnTrafficTest {
    @Test fun busyWhileARequestIsOutAndALittleLonger() = runBlocking {
        Thread.sleep(300)
        assertFalse(OwnTraffic.busy())
        val answer = CompletableDeferred<Int>()
        val request = async { OwnTraffic.on { answer.await() } }
        yield()
        assertTrue(OwnTraffic.busy())
        answer.complete(7)
        assertEquals(7, request.await())
        assertTrue("a page asks for one thing after another", OwnTraffic.busy())
        Thread.sleep(300)
        assertFalse(OwnTraffic.busy())
    }

    @Test fun aFileComingInIsTheAppsOwn() {
        Thread.sleep(300)
        assertFalse(OwnTraffic.busy())
        OwnTraffic.heard()
        assertTrue(OwnTraffic.busy())
    }

    @Test fun aFailedRequestIsOver() = runBlocking {
        runCatching { OwnTraffic.on { error("no answer") } }
        Thread.sleep(300)
        assertFalse(OwnTraffic.busy())
    }
}
