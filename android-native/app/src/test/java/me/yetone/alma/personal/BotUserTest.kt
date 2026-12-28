package me.yetone.alma.personal

import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** Who a bot talks with: its own USER.md (port of BotUserTests.swift). */
class BotUserTest {
    private class Bots(private val detail: String) : Backend {
        val sent = mutableListOf<String>()
        override val displayName = "Test"
        override val isEncrypted = true
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (method == "PUT") sent += "$path ${JsonValue.parse(body!!.decodeToString())?.get("content")?.string}"
            return HttpResponse(200, mapOf("content-type" to "application/json"), (if (method == "PUT") "{}" else detail).encodeToByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = throw UnsupportedOperationException()
        override suspend fun socket(path: String): BackendSocket = throw UnsupportedOperationException()
        override suspend fun shutdown() {}
    }

    private fun read(user: String) = runBlocking {
        AlmaApi(Bots("""{"id":"mia","slug":"mia","name":"Mia","soul":"# Mia"$user}""")).botDetail("mia").user
    }

    @Test fun offeredOnlyWhereTheServerHasOne() {
        assertEquals("Sam, my partner", read(""","user":"Sam, my partner""""))
        assertEquals("", read(""","user":"""""))
        assertNull(read("")) // the default bot, or an older server
    }

    @Test fun saved() = runBlocking {
        val b = Bots("{}")
        AlmaApi(b).updateBotUser("mia", "Sam")
        assertEquals(listOf("/api/bots/mia/user Sam"), b.sent)
    }
}
