package me.yetone.alma.agents

import java.util.Collections
import java.util.Random
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** The pushed screen as the rows that changed (GitHub #51). */
class ScreenPatchTest {
    private fun patch(json: String) = JsonValue.parse(json)!!.array!!

    @Test fun rowsAreTakenOverOrNew() {
        assertEquals("a\nX\nc", screenPatched("a\nb\nc", patch("""[[0,1],"X",[2,1]]""")))
        assertEquals("b\nc\nd", screenPatched("a\nb\nc", patch("""[[1,2],"d"]""")))
        assertEquals("a\r\nb\r\n", screenPatched("a\r\nx\r\n", patch("[[0,1],\"b\\r\",[2,1]]")))
        assertEquals("", screenPatched("a\nb", patch("""[""]""")))
        assertEquals("a", screenPatched("a", patch("[[0,1],[1,0]]")))
    }

    @Test fun onePatchThatDoesNotFitIsRefused() {
        for (p in listOf("[[0,4]]", "[[3,1]]", "[[-1,1]]", "[[0,-1]]", "[[0]]", "[[0,1,2]]", "[null]", "[1]"))
            assertNull(p, screenPatched("a\nb\nc", patch(p)))
    }

    @Test fun anyTwoScreensComeOutAsSent() {
        val r = Random(51)
        repeat(2_000) {
            val before = List(1 + r.nextInt(12)) { "r${r.nextInt(6)}" }
            val p = mutableListOf<JsonValue>()
            val want = mutableListOf<String>()
            repeat(1 + r.nextInt(6)) {
                if (r.nextBoolean()) {
                    val row = "n${r.nextInt(100)}"
                    p += JsonValue.Str(row)
                    want += row
                } else {
                    val start = r.nextInt(before.size)
                    val n = r.nextInt(before.size - start + 1)
                    p += JsonValue.Arr(listOf(JsonValue.Num(start.toDouble()), JsonValue.Num(n.toDouble())))
                    want += before.subList(start, start + n)
                }
            }
            assertEquals(want.joinToString("\n"), screenPatched(before.joinToString("\n"), p))
        }
    }

    /** A Mac whose sockets each send what the test puts in. */
    private class Mac : Backend {
        val paths: MutableList<String> = Collections.synchronizedList(mutableListOf())
        val sockets: MutableList<Channel<SocketMessage>> = Collections.synchronizedList(mutableListOf())
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?) =
            HttpResponse(200, mapOf("content-type" to "application/json"), "{\"result\":null}".toByteArray())
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket {
            if (!path.startsWith("/ws/herdr/screen")) throw IllegalStateException("offline")
            val ch = Channel<SocketMessage>(Channel.UNLIMITED)
            paths += path
            sockets += ch
            return object : BackendSocket {
                override val messages: ReceiveChannel<SocketMessage> get() = ch
                override suspend fun send(text: String) {}
                override suspend fun close() { ch.close() }
            }
        }
        override suspend fun shutdown() {}
    }

    @Test fun theScreenFollowsPatchesAndStartsOverAfterALostOne() = runBlocking {
        val mac = Mac()
        val agents = AgentsModel(mac, CoroutineScope(Dispatchers.Unconfined))
        val feed = AgentScreenFeed()
        suspend fun until(what: String, ok: () -> Boolean) = withTimeout(8_000) { while (!ok()) delay(5) }.also { assertTrue(what, ok()) }
        val job = launch(Dispatchers.Default) { feed.run(agents, "p1") }
        until("a socket") { mac.sockets.size == 1 }
        assertTrue(mac.paths[0], "patch=1" in mac.paths[0] && "pane=p1" in mac.paths[0])
        fun say(i: Int, json: String) { mac.sockets[i].trySend(SocketMessage.Text(json)) }
        // Blank rows at the end are not drawn, and still count for the patches.
        say(0, """{"type":"screen","seq":1,"cols":20,"rows":4,"read":{"text":"one\ntwo\n\n"}}""")
        until("the first screen") { feed.shown == "one\ntwo" }
        say(0, """{"type":"screen","seq":2,"base":1,"patch":[[0,1],"TWO",[2,1],"four"],"read":{},"cols":20,"rows":4}""")
        until("the patched screen") { feed.shown == "one\nTWO\n\nfour" }
        say(0, """{"type":"screen","seq":4,"base":3,"patch":[[0,4]],"read":{},"cols":20,"rows":4}""")
        until("a new socket") { mac.sockets.size == 2 }
        assertEquals("what is on screen stays meanwhile", "one\nTWO\n\nfour", feed.shown)
        say(1, """{"type":"screen","seq":1,"cols":20,"rows":4,"read":{"text":"again"}}""")
        until("the whole screen again") { feed.shown == "again" }
        job.cancel()
    }
}
