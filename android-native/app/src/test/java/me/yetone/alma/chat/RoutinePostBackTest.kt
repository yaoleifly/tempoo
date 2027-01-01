package me.yetone.alma.chat

import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Send to "…" on a reply in a routine's run (chat/RoutinePostBack.kt). */
class RoutinePostBackTest {
    private fun chat(metadata: String) = ChatThread.from(JsonValue.parse("""{"id":"run","title":"A","metadata":$metadata}"""))!!

    @Test
    fun onlyARoutinesRunHasSomewhereToSend() {
        assertEquals("home", chat("""{"isCron":true,"cronFor":"home"}""").cronFor)
        assertNull(chat("""{"isCron":true}""").cronFor)
        assertNull(chat("""{"cronFor":"home"}""").cronFor)
        assertNull(chat("""{"isCron":true,"cronFor":"run"}""").cronFor)
        assertNull(chat("{}").cronFor)
    }

    @Test
    fun aRunYouWroteInIsListedUnderItsConversation() {
        val quiet = chat("""{"isCron":true,"cronFor":"home"}""")
        assertTrue(quiet.isHidden)
        assertNull(quiet.nestParentId)
        val yours = chat("""{"isCron":true,"cronFor":"home","cronFollowUp":true}""")
        assertFalse(yours.isHidden)
        assertEquals("home", yours.nestParentId)
        assertNull("not a Lead's chat: its replies still count as unread", yours.leadParentId)
    }

    @Test
    fun itAsksForTheMessageAndSaysWhereItWent() = runBlocking {
        val b = PostBackend(200, """{"threadId":"home","messageId":"m2","already":false}""")
        assertEquals("home", AlmaApi(b).postBack("m1"))
        assertEquals(listOf("""POST /api/cron/post-back {"messageId":"m1"}"""), b.asked)
    }

    @Test
    fun eachRefusalSaysWhatToDo() {
        assertEquals("Update Alma on your computer to do this from here.", why(404, "Cannot POST /api/cron/post-back"))
        assertEquals("The conversation was deleted", why(404, """{"error":"The conversation was deleted"}"""))
        assertEquals("The conversation is busy, try again in a moment", why(409, """{"error":"busy"}"""))
        assertEquals("Couldn't send the reply", why(500, """{"error":"database is locked"}"""))
    }

    private fun why(status: Int, body: String): String? = runBlocking {
        try { AlmaApi(PostBackend(status, body)).postBack("m1"); null } catch (e: ApiError) { e.message }
    }
}

private class PostBackend(val status: Int, val answer: String) : Backend {
    val asked = mutableListOf<String>()
    override val displayName = "test"
    override val isEncrypted = false

    override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
        asked += "$method $path ${body?.decodeToString()}"
        return HttpResponse(status, emptyMap(), answer.encodeToByteArray())
    }

    override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = error("no")
    override suspend fun socket(path: String): BackendSocket = error("no")
    override suspend fun shutdown() {}
}
