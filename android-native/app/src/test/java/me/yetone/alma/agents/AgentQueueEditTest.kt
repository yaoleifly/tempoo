package me.yetone.alma.agents

import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.networking.Idempotency
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.net.SocketTimeoutException

/** Edit on the queued messages (AgentQueueEdit.kt). (iOS: SendMotionTests,
 *  testWhatTheComputerAnswersToEdit.) */
class AgentQueueEditTest {
    private class Mac(val answer: () -> String) : Backend {
        val keys = ArrayList<String?>()
        override val displayName = "Mac"
        override val isEncrypted = true
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            assertEquals("POST /api/herdr/queue/take", "$method $path")
            assertEquals("p3", JsonValue.parse(body!!)?.get("pane_id")?.string)
            keys += headers[Idempotency.HEADER]
            return HttpResponse(200, emptyMap(), answer().toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw UnsupportedOperationException()
        override suspend fun socket(path: String): BackendSocket = throw UnsupportedOperationException()
        override suspend fun shutdown() {}
    }

    private fun failure(json: String?, status: Int = 200) =
        runCatching { HerdrQueue.back(status, json?.let { JsonValue.parse(it) }) }.exceptionOrNull()!!

    @Test fun theyComeBackTogether() {
        val q = HerdrQueuedMessage.list(JsonValue.parse("""[{"id":"a","text":"a","editable":true},{"id":"b","text":"b"}]"""))
        assertEquals("an older computer never says so", listOf(true, false), q.map { it.editable })
        assertTrue(HerdrQueue.canEdit(q.take(1)))
        assertFalse(HerdrQueue.canEdit(q))
        assertFalse(HerdrQueue.canEdit(emptyList()))
    }

    @Test fun whatTheComputerAnswers() {
        assertEquals(
            HerdrQueue.Back("a\nb", listOf("/d/uploads/1.png")),
            HerdrQueue.back(200, JsonValue.parse("""{"ok":true,"text":"a\nb","attachments":["/d/uploads/1.png"]}""")),
        )
        assertTrue(failure("""{"error":{"code":"queue_empty","message":"x"}}""") is HerdrQueue.Taken)
        assertEquals("The agent is waiting for your answer. Answer it first.", failure("""{"error":{"code":"agent_blocked","message":"x"}}""").message)
        assertEquals("it kept it", failure("""{"error":{"code":"queue_kept","message":"it kept it"}}""").message)
        assertEquals("The computer answered with HTTP 404.", failure("""{"error":"Route not found"}""", 404).message)
    }

    /** The link drops with the words on their way: asked again, not lost. */
    @Test fun aLostAnswerIsAskedForAgain() = runBlocking {
        var tries = 0
        val mac = Mac { if (++tries == 1) throw SocketTimeoutException("timeout"); """{"ok":true,"text":"One","attachments":[]}""" }
        assertEquals("One", mac.takeQueue("p3", backoffMs = 1).text)
        assertEquals(2, mac.keys.size)
        assertNotNull(mac.keys[0])
        assertEquals(mac.keys[0], mac.keys[1])
    }

    @Test fun aFileIsBackAsItsTile() {
        val a = listOf("/d/uploads/1.PNG", "/d/uploads/9/a b.pdf", "C:\\d\\uploads\\2.jpg").map(ComposerAttachment::sent)
        assertEquals(listOf("1.PNG", "a b.pdf", "2.jpg"), a.map { it.name })
        assertEquals(listOf(true, false, true), a.map { it.fetches })
        assertEquals("/d/uploads/1.PNG", a[0].path)
    }
}
