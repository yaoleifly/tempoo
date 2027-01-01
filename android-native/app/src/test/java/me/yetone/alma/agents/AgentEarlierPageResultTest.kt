package me.yetone.alma.agents

import java.nio.file.Files
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** A chat asks for its earlier messages by itself as its top comes near, and
 *  goes by what loadOlder says: straight on after a page, a while later after
 *  one that didn't come. */
class AgentEarlierPageResultTest {
    private class Mac : Backend {
        override val displayName = "Mac"
        override val isEncrypted = true
        val asked = ArrayList<String>()
        var gate: CompletableDeferred<Unit>? = null
        var answer: (Int) -> HttpResponse = { HttpResponse(502, emptyMap(), "{}".toByteArray()) }

        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            asked += path
            gate?.await()
            return answer(Regex("before=(\\d+)").find(path)!!.groupValues[1].toInt())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw UnsupportedOperationException()
        override suspend fun socket(path: String): BackendSocket = throw UnsupportedOperationException()
        override suspend fun shutdown() {}
    }

    private fun page(start: Int, vararg ids: String) = HttpResponse(
        200, emptyMap(),
        """{"session_id":"s","page":{"start":$start,"end":900,"items":[${ids.joinToString(",") { """{"id":"$it","kind":"assistant","text":"$it"}""" }}]}}""".toByteArray(),
    )

    private fun chat(body: suspend (AgentChatModel, Mac) -> Unit) {
        val dir = Files.createTempDirectory("agent-cache").toFile()
        try {
            java.io.File(dir, AgentCache.chatFile("p3")).writeText(
                """{"start": 40, "end": 900, "items": [{"id": "u1", "kind": "user", "text": "Hello"}, {"id": "a1", "kind": "assistant", "text": "Hi"}]}""",
            )
            runBlocking {
                val model = AgentChatModel("p3", AgentCache(dir))
                model.restore()
                body(model, Mac())
            }
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test fun aPageThatCameSaysSo() = chat { model, mac ->
        mac.answer = { before -> if (before == 40) page(20, "m1", "m2") else page(0, "m0") }
        assertTrue(model.loadOlder(mac))
        assertEquals(listOf("m1", "m2", "u1", "a1"), model.items.map { it.id })
        assertTrue(model.loadOlder(mac))
        assertFalse("the beginning was reached", model.hasOlder)
        assertFalse(model.loadOlder(mac))
        assertEquals(2, mac.asked.size)
    }

    @Test fun aPageThatDidNotComeSaysSo() = chat { model, mac ->
        assertFalse(model.loadOlder(mac))
        assertFalse(model.loadingOlder)
        assertTrue(model.hasOlder)
        assertEquals(2, model.items.size)
    }

    /** Nothing new on a page, and less before it: on to the next. The same
     *  page over again would be asked for without an end. */
    @Test fun aPageWithNothingNewGoesOnOnlyIfItIsFurtherBack() = chat { model, mac ->
        mac.answer = { page(30, "u1") }
        assertTrue(model.loadOlder(mac))
        assertFalse(model.loadOlder(mac))
        assertEquals(2, model.items.size)
    }

    @Test fun oneAtATime() = chat { model, mac ->
        runBlocking {
            mac.answer = { page(20, "m1") }
            val gate = CompletableDeferred<Unit>()
            mac.gate = gate
            val first = async(start = CoroutineStart.UNDISPATCHED) { model.loadOlder(mac) }
            assertTrue(model.loadingOlder)
            assertFalse(model.loadOlder(mac))
            gate.complete(Unit)
            assertTrue(first.await())
            assertEquals(1, mac.asked.size)
        }
    }
}
