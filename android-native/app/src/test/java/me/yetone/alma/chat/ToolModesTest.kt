package me.yetone.alma.chat

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.yield
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.fail
import org.junit.Test

/** The permission mode of one of Alma's own chats: read from the computer,
 *  set here, and followed when it changes there. */
class ToolModesTest {
    private class Mac(var answer: String = """{"threadIds":[],"modes":{},"asks":true}""", var putStatus: Int = 200) : Backend {
        val calls = mutableListOf<String>()
        /** What the last change of the settings said of "Auto-approve all". */
        var approvesAll: Boolean? = null
        var getGate: CompletableDeferred<Unit>? = null
        var putGate: CompletableDeferred<Unit>? = null
        override val displayName = "fake"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val json = body?.let { JsonValue.parse(it) }
            calls += if (method == "PUT") "PUT ${json?.get("security")?.get("defaultToolMode")?.string ?: "${json?.get("threadId")?.string} ${json?.get("mode")?.string}"}" else "$method $path"
            if (path == "/api/settings") approvesAll = json?.get("security")?.get("autoApproveToolRequests")?.bool
            val now = answer
            (if (method == "PUT") putGate else getGate)?.await()
            if (method == "PUT" && putStatus != 200) return HttpResponse(putStatus, emptyMap(), """{"error":"no"}""".encodeToByteArray())
            return HttpResponse(200, emptyMap(), now.encodeToByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
        override suspend fun shutdown() {}
    }

    @Test
    fun readsAChatsMode() = runBlocking {
        val mac = Mac("""{"threadIds":["t 1"],"modes":{"t 1":"bypass"},"asks":true}""")
        val modes = ToolModes()
        modes.refresh("t 1", AlmaApi(mac))
        modes.refresh("t2", AlmaApi(mac))
        modes.refresh(ToolModes.NEW_CHAT, AlmaApi(mac))
        assertEquals(ToolModes.Chat(ToolMode.Bypass, true), modes.chats["t 1"])
        assertEquals("a chat with none set asks", ToolModes.Chat(ToolMode.Ask, true), modes.chats["t2"])
        assertEquals("GET /api/handoff/tool-approvals/grants?threadId=t%201", mac.calls.first())
        assertEquals("GET /api/handoff/tool-approvals/grants", mac.calls.last())
    }

    @Test
    fun anOlderAlmaHasNone() = runBlocking {
        val modes = ToolModes()
        modes.refresh("t1", AlmaApi(Mac("""{"threadIds":["t1"]}""")))
        assertNull(modes.chats["t1"])
    }

    @Test
    fun setShowsAtOnceAndGoesBackWhenRefused() = runBlocking {
        val mac = Mac()
        val api = AlmaApi(mac)
        val modes = ToolModes()
        modes.refresh("t1", api)
        val gate = CompletableDeferred<Unit>()
        mac.putGate = gate
        val set = async { modes.set("t1", ToolMode.Auto, api) }
        while (mac.calls.size < 2) yield()
        assertEquals(ToolMode.Auto, modes.chats["t1"]?.mode)
        gate.complete(Unit)
        set.await()
        assertEquals("PUT t1 auto", mac.calls.last())

        mac.putStatus = 500
        try {
            modes.set("t1", ToolMode.Bypass, api)
            fail("a refused change throws")
        } catch (_: ApiError) {}
        assertEquals(ToolMode.Auto, modes.chats["t1"]?.mode)
    }

    /** The answer was on its way when the mode was changed: asked again. */
    @Test
    fun anOldAnswerDoesNotUndoAChange() = runBlocking {
        val mac = Mac()
        val api = AlmaApi(mac)
        val modes = ToolModes()
        val gate = CompletableDeferred<Unit>()
        mac.getGate = gate
        val read = async { modes.refresh("t1", api) }
        while (mac.calls.isEmpty()) yield()
        modes.set("t1", ToolMode.Bypass, api)
        mac.answer = """{"threadIds":["t1"],"modes":{"t1":"bypass"},"asks":true}"""
        gate.complete(Unit)
        read.await()
        assertEquals(ToolMode.Bypass, modes.chats["t1"]?.mode)
    }

    @Test
    fun followsTheComputer() = runBlocking {
        val modes = ToolModes()
        modes.refresh("t1", AlmaApi(Mac()))
        modes.heard("t1", ToolMode.Auto)
        modes.heard("t2", ToolMode.Bypass)
        assertEquals(ToolMode.Auto, modes.chats["t1"]?.mode)
        assertNull("a chat not asked about is asked when shown", modes.chats["t2"])
        assertNull(ToolMode.of("later-mode"))
    }

    /** "Default permission mode" on the computer: what a chat with none
     *  picked shows, a new one too. */
    @Test
    fun followsTheDefault() = runBlocking {
        val mac = Mac("""{"threadIds":["t1"],"modes":{"t1":"ask"},"defaultMode":"bypass","asks":true}""")
        val api = AlmaApi(mac)
        val modes = ToolModes()
        for (id in listOf("t1", "t2", ToolModes.NEW_CHAT)) modes.refresh(id, api)
        assertEquals(ToolMode.Bypass, modes.base)
        assertEquals("picked by hand", ToolMode.Ask, modes.chats["t1"]?.mode)
        assertEquals(ToolMode.Bypass, modes.chats["t2"]?.mode)
        modes.created("t3")
        assertEquals(ToolMode.Bypass, modes.chats["t3"]?.mode)

        val before = modes.connects
        modes.heardDefault(ToolMode.Auto)
        assertEquals(ToolMode.Auto, modes.base)
        assertEquals(ToolMode.Auto, modes.chats[ToolModes.NEW_CHAT]?.mode)
        assertEquals("the chat on screen asks again", before + 1, modes.connects)

        modes.refresh("t1", AlmaApi(Mac()))
        assertNull("a server without the setting", modes.base)
    }

    @Test
    fun setsTheDefault() = runBlocking {
        val mac = Mac("""{"threadIds":[],"modes":{},"defaultMode":"ask","asks":true}""")
        val api = AlmaApi(mac)
        val modes = ToolModes()
        modes.refresh(ToolModes.NEW_CHAT, api)
        val gate = CompletableDeferred<Unit>()
        mac.putGate = gate
        val set = async { modes.setDefault(ToolMode.Bypass, api) }
        while (mac.calls.size < 2) yield()
        assertEquals(ToolMode.Bypass, modes.base)
        // An answer from before it, and the computer's word on the way.
        modes.refresh(ToolModes.NEW_CHAT, api)
        assertEquals(ToolMode.Bypass, modes.base)
        val before = modes.connects
        mac.answer = """{"threadIds":[],"modes":{},"defaultMode":"bypass","asks":true}"""
        gate.complete(Unit)
        set.await()
        assertEquals(listOf("PUT bypass"), mac.calls.filter { it.startsWith("PUT") })
        assertEquals(before + 1, modes.connects)
        modes.refresh(ToolModes.NEW_CHAT, api)
        assertEquals(ToolMode.Bypass, modes.chats[ToolModes.NEW_CHAT]?.mode)

        mac.putStatus = 500
        try {
            modes.setDefault(ToolMode.Auto, api)
            fail("a refused change throws")
        } catch (_: ApiError) {}
        assertEquals(ToolMode.Bypass, modes.base)
        assertEquals(ToolMode.Bypass, modes.chats[ToolModes.NEW_CHAT]?.mode)
    }

    /** "Auto-approve all tool requests" is on over there: Settings shows it
     *  as full access, and a mode picked there turns it off. */
    @Test
    fun everythingApproved() = runBlocking {
        val mac = Mac("""{"threadIds":[],"modes":{},"defaultMode":"ask","asks":false,"autoApprove":true}""")
        val api = AlmaApi(mac)
        val modes = ToolModes()
        modes.refresh(ToolModes.NEW_CHAT, api)
        assertEquals(ToolMode.Bypass, modes.shownDefault)
        mac.putStatus = 500
        try {
            modes.setDefault(ToolMode.Auto, api)
            fail("a refused change throws")
        } catch (_: ApiError) {}
        assertEquals("put back", ToolMode.Bypass, modes.shownDefault)
        mac.putStatus = 200
        modes.setDefault(ToolMode.Auto, api)
        assertEquals("stays while the computer is asked again", ToolMode.Auto, modes.shownDefault)
        assertEquals(false, mac.approvesAll)
        modes.setDefault(ToolMode.Ask, api)
        assertNull("off already: not written again", mac.approvesAll)

        mac.answer = """{"threadIds":[],"modes":{},"defaultMode":"ask","asks":false}"""
        modes.refresh(ToolModes.NEW_CHAT, api)
        assertNull("a server that decides by itself", modes.shownDefault)
    }

    @Test
    fun aNewChatsRowKeepsTheControl() = runBlocking {
        val modes = ToolModes()
        modes.created("t1")
        assertNull("nothing known yet", modes.chats["t1"])
        modes.refresh(ToolModes.NEW_CHAT, AlmaApi(Mac()))
        modes.created("t1")
        assertEquals(ToolModes.Chat(ToolMode.Ask, true), modes.chats["t1"])
        modes.clear()
        assertEquals(emptyMap<String, ToolModes.Chat>(), modes.chats)
    }
}
