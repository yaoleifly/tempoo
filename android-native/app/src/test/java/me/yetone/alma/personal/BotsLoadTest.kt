package me.yetone.alma.personal

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import me.yetone.alma.chat.ThreadCache
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import me.yetone.alma.threads.BotsSidebar
import org.junit.Assert.*
import org.junit.Test
import java.nio.file.Files
import java.util.concurrent.ConcurrentHashMap

/**
 * The bots' and rooms' chats are left out of the projects only once the
 * phone knows whose they are: a slow, busy or half-answering computer left
 * them all in "Default" (Discord: Elon#24). Same cases as iOS's
 * BotsLoadTests.
 */
class BotsLoadTest {
    private val bots = """{"bots":[{"id":"mia","slug":"mia","name":"Mia","enabled":true,"dmThreadId":"dm1"}],"templates":[{"id":"t","name":"T"}]}"""
    private val rooms = """{"rooms":[{"threadId":"r1","title":"War room","members":[{"botId":"mia","name":"Mia"}],"runtime":{"thinkingBotIds":["mia"]}}]}"""
    private val groups = """{"targets":[],"memberships":[],"bindings":[]}"""

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default.limitedParallelism(1))
    private fun model() = BotsModel(scope).apply { note = {} }
    private fun computer() = Computer(mapOf("/api/bots?all=1" to bots, "/api/rooms" to rooms, "/api/groups/targets" to groups))

    private suspend fun until(what: String, ok: () -> Boolean) {
        repeat(400) {
            if (ok()) return
            delay(10)
        }
        fail(what)
    }

    private fun inCards(m: BotsModel): Set<String> =
        if (BotsSidebar.shows(m.supported, m.loaded, m.bots)) BotsSidebar.cardThreadIds(m.bots, m.rooms) else emptySet()

    /** Alma's own picture stands where her face does (X: @LockUrLep, #387). */
    @Test fun almasOwnPictureIsKnown() = runBlocking {
        val id = "0123456789abcdef0123456789abcdef"
        val mia = """{"id":"mia","slug":"mia","name":"Mia","enabled":true,"avatar":"f:cloud:happy:$id"}"""
        fun alma(avatar: String, enabled: Boolean = true) =
            """{"bots":[$mia,{"id":"alma","slug":"alma","name":"Alma","isDefault":true,"enabled":$enabled,"avatar":$avatar}],"templates":[]}"""
        for ((answer, want) in listOf(
            alma("null") to null,
            alma("\"f:pebble:calm\"") to null,
            alma("\"f:pebble:calm:$id\"") to id,
            alma("\"f:pebble:calm:$id\"", enabled = false) to null,
            """{"bots":[$mia],"templates":[]}""" to null,
        )) {
            val c = computer()
            c.answers["/api/bots?all=1"] = answer
            val m = model()
            m.refresh(AlmaApi(c))
            assertEquals(answer, want, m.defaultPicture)
        }
    }

    @Test fun aFailedListOfGroupsKeepsNoBotFromItsPlace() = runBlocking {
        val c = computer()
        val m = model().apply { retryDelaysMs = listOf(20L, 20L) }
        c.answers.remove("/api/groups/targets")
        val api = AlmaApi(c)
        assertFalse(m.refresh(api))
        assertEquals(setOf("dm1", "r1"), inCards(m))
        assertNotNull(m.lastError)

        m.scheduleRefresh(api)
        until("tried again") { c.asked("/api/groups/targets") >= 3 }
        c.answers["/api/groups/targets"] = groups
        m.scheduleRefresh(api)
        until("whole") { m.lastError == null }
    }

    @Test fun aFailedListOfRoomsLeavesTheLastOne() = runBlocking {
        val c = computer()
        val m = model()
        val api = AlmaApi(c)
        assertTrue(m.refresh(api))
        c.answers.remove("/api/rooms")
        assertFalse(m.refresh(api))
        assertEquals(listOf("r1"), m.rooms.map { it.threadId })
        assertEquals(setOf("dm1", "r1"), inCards(m))
    }

    @Test fun aFirstReadThatFailsIsTriedAgain() = runBlocking {
        val c = computer()
        val m = model().apply { retryDelaysMs = listOf(20L, 20L, 20L) }
        c.answers.remove("/api/bots?all=1")
        m.scheduleRefresh(AlmaApi(c))
        until("asked") { c.asked("/api/bots?all=1") >= 1 }
        assertFalse(m.loaded)
        c.answers["/api/bots?all=1"] = bots
        until("loaded") { m.loaded }
        assertEquals(setOf("dm1", "r1"), inCards(m))
    }

    /** A room at work sends an event every few hundred milliseconds; the
     *  read under way is let finish. */
    @Test fun aRoomThatTalksDoesNotHoldTheListsBack() = runBlocking {
        val c = computer().apply { wait = 200 }
        val m = model()
        val api = AlmaApi(c)
        repeat(20) {
            m.scheduleRefresh(api)
            delay(50)
        }
        assertEquals(setOf("dm1", "r1"), inCards(m))
        // And what the events were about is read after them.
        val before = c.asked("/api/rooms")
        assertTrue("$before reads", before < 12)
        m.scheduleRefresh(api)
        until("one more") { c.asked("/api/rooms") > before }
    }

    @Test fun theChatsAreInTheirPlaceBeforeTheComputerAnswers() = runBlocking {
        val dir = Files.createTempDirectory("bots-load").toFile()
        val cache = ThreadCache(dir)
        val m = model().apply { this.cache = cache }
        assertTrue(m.refresh(AlmaApi(computer())))
        cache.flush()

        val next = model()
        next.restore(ThreadCache(dir).bots())
        assertEquals(setOf("dm1", "r1"), inCards(next))
        assertEquals(m.bots, next.bots)
        assertNull("who was thinking then says nothing about now", next.rooms.first().thinkingBotIds)

        // A computer whose server for bots isn't running answers 404: the
        // lists stay, here and in the phone's copy, and the page says why.
        next.cache = cache
        next.refresh(AlmaApi(Computer(emptyMap()).apply { missing = true }))
        assertTrue(next.supported)
        assertEquals(setOf("dm1", "r1"), inCards(next))
        assertNotNull(next.listError)
        cache.flush()
        assertNotNull(cache.bots())

        next.refresh(AlmaApi(computer()))
        assertNull(next.listError)
    }

    @Test fun aComputerWithoutBotsSaysSo() = runBlocking {
        val m = model()
        m.refresh(AlmaApi(Computer(emptyMap()).apply { missing = true }))
        assertFalse(m.supported)
        assertTrue(m.loaded)
        assertNotNull(m.listError)
    }

    /** An answer that isn't the list is a failed read, not an empty list. */
    @Test fun anAnswerWithoutTheListEmptiesNothing() = runBlocking {
        val c = computer()
        val m = model()
        val api = AlmaApi(c)
        assertTrue(m.refresh(api))
        c.answers["/api/bots?all=1"] = "{\"ok\":true}"
        c.answers["/api/rooms"] = "{\"ok\":true}"
        assertFalse(m.refresh(api))
        assertEquals(setOf("dm1", "r1"), inCards(m))
        assertNotNull(m.listError)
    }

    @Test fun roomsThatTakeLongDoNotHoldTheBotsBack() = runBlocking {
        val c = computer().apply { slow["/api/rooms"] = 600 }
        val m = model()
        val read = async { m.refresh(AlmaApi(c)) }
        until("the bots") { m.bots.isNotEmpty() }
        assertTrue(m.rooms.isEmpty())
        assertFalse("the chat list waits for whose chats are a room's", m.loaded)
        assertTrue(read.await())
        assertEquals(setOf("dm1", "r1"), inCards(m))
    }

    @Test fun anotherComputersAnswerIsNotTaken() = runBlocking {
        val c = computer().apply { wait = 150 }
        val m = model()
        val late = async { m.refresh(AlmaApi(c)) }
        until("asked") { c.asked("/api/bots?all=1") == 1 }
        m.clear()
        assertFalse(late.await())
        assertFalse(m.loaded)
        assertTrue(m.bots.isEmpty())
        assertTrue(m.rooms.isEmpty())
    }

    private fun bots(vararg ids: String, arranged: Boolean? = false) =
        """{"bots":[${ids.joinToString(",") { """{"id":"$it","slug":"$it","name":"$it","enabled":true}""" }}],"templates":[{"id":"t","name":"T"}]${arranged?.let { ",\"arranged\":$it" } ?: ""}}"""

    /** Dragged into place, the bots stand there at once, through a read that
     *  began before the computer had the order, and after it. */
    @Test fun anOrderStandsAtOnceAndThroughAnOlderRead() = runBlocking {
        val c = computer().apply { answers["/api/bots?all=1"] = bots("a", "b", "c") }
        val m = model()
        val api = AlmaApi(c)
        assertTrue(m.refresh(api))
        assertEquals(false, m.arranged)

        c.slow["/api/bots/order"] = 300
        c.answers["/api/bots/order"] = "{\"ok\":true}"
        m.order(listOf("c", "a", "b"), api) { fail(it) }
        assertEquals(listOf("c", "a", "b"), m.bots.map { it.id })
        assertEquals(true, m.arranged)
        assertTrue(m.refresh(api))
        assertEquals(listOf("c", "a", "b"), m.bots.map { it.id })
        assertEquals(true, m.arranged)

        val read = c.asked("/api/bots?all=1")
        c.answers["/api/bots?all=1"] = bots("c", "a", "b", arranged = true)
        until("read again") { c.asked("/api/bots?all=1") > read && m.loaded }
        assertEquals("""{"ids":["c","a","b"]}""", c.sent["/api/bots/order"])
        assertEquals(listOf("c", "a", "b"), m.bots.map { it.id })
    }

    @Test fun anOrderTheComputerWontTakeIsPutBack() = runBlocking {
        val c = computer().apply { answers["/api/bots?all=1"] = bots("a", "b") }
        val m = model()
        val api = AlmaApi(c)
        assertTrue(m.refresh(api))
        var why: String? = null
        m.order(listOf("b", "a"), api) { why = it }
        assertEquals(listOf("b", "a"), m.bots.map { it.id })
        until("told") { why != null }
        assertEquals(listOf("a", "b"), m.bots.map { it.id })
        assertEquals(false, m.arranged)
    }

    /** An Alma from before the order has none to change, nor does the
     *  phone's copy make one up. */
    @Test fun aComputerWithoutAnOrderSaysNothingOfOne() = runBlocking {
        val dir = Files.createTempDirectory("bots-order").toFile()
        val cache = ThreadCache(dir)
        val c = computer().apply { answers["/api/bots?all=1"] = bots("a", "b", arranged = null) }
        val m = model().apply { this.cache = cache }
        assertTrue(m.refresh(AlmaApi(c)))
        assertNull(m.arranged)
        cache.flush()
        assertNull(model().apply { restore(ThreadCache(dir).bots()) }.arranged)

        c.answers["/api/bots?all=1"] = bots("b", "a", arranged = true)
        assertTrue(m.refresh(AlmaApi(c)))
        cache.flush()
        val next = model().apply { restore(ThreadCache(dir).bots()) }
        assertEquals(true, next.arranged)
        assertEquals(listOf("b", "a"), next.bots.map { it.id })
        next.clear()
        assertNull(next.arranged)
    }

    private class Computer(first: Map<String, String>) : Backend {
        val answers = ConcurrentHashMap(first)
        private val counts = ConcurrentHashMap<String, Int>()
        @Volatile var wait = 0L
        val slow = ConcurrentHashMap<String, Long>()
        /** An Alma without bots. */
        @Volatile var missing = false
        override val displayName = "fake"
        override val isEncrypted = false
        val sent = ConcurrentHashMap<String, String>()
        fun asked(path: String) = counts[path] ?: 0
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            counts.merge(path, 1, Int::plus)
            if (body != null) sent[path] = String(body)
            val j = answers[path]
            delay(slow[path] ?: wait)
            return if (j != null) HttpResponse(200, emptyMap(), JsonValue.parse(j.toByteArray())!!.encoded())
            else HttpResponse(if (missing) 404 else 500, emptyMap(), ByteArray(0))
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
        override suspend fun shutdown() {}
    }
}
