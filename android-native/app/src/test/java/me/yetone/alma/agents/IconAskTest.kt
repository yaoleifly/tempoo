package me.yetone.alma.agents

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runTest
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Test

/** A computer whose Alma was restarting when it was asked for its
 *  workspaces' logos showed letters for five minutes. */
@OptIn(ExperimentalCoroutinesApi::class)
class IconAskTest {
    private fun answer(status: Int, body: String) = HttpResponse(status, emptyMap(), body.toByteArray())

    @Test fun readsTheAnswer() {
        assertEquals(IconAsk.Answered(mapOf("w1" to "data:x")), IconAsk.of(answer(200, """{"icons":{"w1":"data:x"},"custom":[]}""")))
        assertEquals(IconAsk.Answered(emptyMap()), IconAsk.of(answer(200, """{"icons":{}}""")))
        // Restarting, or cut off on the way: asked again.
        assertEquals(IconAsk.Failed, IconAsk.of(null))
        assertEquals(IconAsk.Failed, IconAsk.of(answer(502, "{}")))
        assertEquals(IconAsk.Failed, IconAsk.of(answer(503, "<html></html>")))
        assertEquals(IconAsk.Failed, IconAsk.of(answer(200, """{"icons":{"w1":"da""")))
        assertEquals(IconAsk.Failed, IconAsk.of(answer(200, "")))
        // An older Alma: not asked again.
        assertEquals(IconAsk.NoRoute, IconAsk.of(answer(404, """{"error":"Route not found"}""")))
        assertEquals(IconAsk.NoRoute, IconAsk.of(answer(200, "\n<!doctype html><html></html>")))
    }

    @Test fun asksLessAndLessOften() {
        assertEquals(listOf(150, 1, 2, 4, 8, 16, 30, 30), (0..7).map(IconAsk::steps))
        assertEquals(30, IconAsk.steps(1_000))
    }

    private inner class Computer : Backend {
        var reply: HttpResponse? = answer(200, """{"icons":{}}""")
        var asks = 0
        override val displayName = "fake"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (path != "/api/herdr/workspace-icons") return answer(404, "{}")
            asks++
            return reply ?: throw RelayError.NotConnected()
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
        override suspend fun shutdown() {}
    }

    private fun spaces(vararg folders: String) = HerdrSnapshot.from(JsonValue.of(
        "workspaces" to folders.mapIndexed { i, f -> JsonValue.of("workspace_id" to "w$i", "label" to f, "folder" to f) },
        "tabs" to emptyList<Any>(),
        "panes" to folders.mapIndexed { i, f -> JsonValue.of("pane_id" to "p$i", "tab_id" to "t$i", "workspace_id" to "w$i", "cwd" to f) },
    ))

    @Test fun asksAgainSoonAfterAFailure() = runTest {
        val mac = Computer().apply { reply = null }
        val model = AgentsModel(mac, backgroundScope)
        model.devShow(spaces("/p/magpie"))
        backgroundScope.launch { model.pollIcons() }
        advanceTimeBy(1_000)
        assertEquals(1, mac.asks)
        mac.reply = answer(200, """{"icons":{}}""")
        advanceTimeBy(2_000)
        assertEquals("two seconds after it failed", 2, mac.asks)
        advanceTimeBy(290_000)
        assertEquals("answered: five minutes again", 2, mac.asks)
        advanceTimeBy(20_000)
        assertEquals(3, mac.asks)
    }

    /** Herdr just back: an answer to an empty list took every logo away. */
    @Test fun anEmptyListIsNotAskedAbout() = runTest {
        val mac = Computer()
        val model = AgentsModel(mac, backgroundScope)
        model.devShow(spaces())
        backgroundScope.launch { model.pollIcons() }
        advanceTimeBy(60_000)
        assertEquals(0, mac.asks)
        model.devShow(spaces("/p/magpie"))
        advanceTimeBy(2_100)
        assertEquals("as soon as the list is back", 1, mac.asks)
    }
}
