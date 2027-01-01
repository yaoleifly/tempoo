package me.yetone.alma.chat

import androidx.test.ext.junit.runners.AndroidJUnit4
import java.time.Instant
import java.util.UUID
import java.util.concurrent.CopyOnWriteArrayList
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import me.yetone.alma.app.AppModel
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.networking.ThreadEvent
import me.yetone.alma.networking.ThreadSocket
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith

/** Retry and Edit in a chat: the reply being replaced, and what followed it,
 *  is off the screen from the press on, not when the new one is written
 *  seconds later (postmortem/803). Same cases as the desktop's
 *  y2_retry_test.go and iOS's RedoTests. */
@RunWith(AndroidJUnit4::class)
class RedoFlowTest {
    /** A computer whose thread socket takes what is asked, or refuses it. */
    private class Computer : Backend {
        val frames = CopyOnWriteArrayList<JsonValue>()
        @Volatile var refuses = false
        override val displayName = "redo"
        override val isEncrypted = true
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?) =
            HttpResponse(404, emptyMap(), ByteArray(0))
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket {
            if (!path.startsWith("/ws/threads")) throw RelayError.NotConnected()
            return object : BackendSocket {
                override val messages = Channel<SocketMessage>(Channel.UNLIMITED)
                override suspend fun send(text: String) {
                    if (refuses) throw RelayError.NotConnected()
                    JsonValue.parse(text.toByteArray())?.let { frames += it }
                }
                override suspend fun close() { messages.close() }
            }
        }
        override suspend fun shutdown() {}

        /** The replies asked for again. */
        val retries get() = frames.filter { it["type"]?.string == "generate_response" }.map { it["data"]?.get("retryOfMessageId")?.string }
    }

    private val computer = Computer()
    private val threadId = "redo-${UUID.randomUUID()}"

    private fun payload(id: String, role: String, text: String, slot: String? = null) = mapOf(
        "id" to id, "threadId" to threadId, "createdAt" to Instant.now().toString(),
        "metadata" to (slot?.let { mapOf("slotId" to it) } ?: emptyMap<String, Any>()),
        "message" to mapOf("role" to role, "parts" to listOf(mapOf("type" to "text", "text" to text))),
    )
    private fun rows() = listOf(
        "u1" to "one?", "a1" to "one.", "u2" to "two?", "a2" to "two.", "u3" to "three?", "a3" to "three.",
    ).map { (id, text) -> ChatMessage.from(JsonValue.wrap(payload(id, if (id.startsWith("u")) "user" else "assistant", text)))!! }

    private fun seed(model: ThreadModel) = model.devSeed(
        ChatThread.from(JsonValue.of("id" to threadId, "title" to "Redo", "createdAt" to "2026-12-30T00:00:00Z", "updatedAt" to "2026-12-30T00:00:00Z"))!!,
        rows(), null,
    )

    /** All of it on the main thread, as in the app. */
    private fun chat(connected: Boolean = true, seeded: Boolean = true, body: suspend (ThreadModel) -> Unit) = runBlocking {
        val live = if (connected) ThreadSocket(computer).also { it.start() } else null
        try {
            withContext(Dispatchers.Main) {
                val app = AppModel()
                if (live != null) {
                    app.useBackendForTesting(computer, live = live)
                    val end = System.currentTimeMillis() + 8_000
                    while (!live.isConnected && System.currentTimeMillis() < end) delay(20)
                    assertTrue(live.isConnected)
                }
                val model = ThreadModel(threadId, app)
                if (seeded) seed(model)
                body(model)
            }
        } finally {
            live?.stop()
        }
    }

    private val ThreadModel.ids get() = shown.joinToString(" ") { it.id }

    private fun generating(on: Boolean, replaces: String? = null) = ThreadEvent.local(
        "thread_generating",
        JsonValue.wrap(mapOf("id" to threadId, "isGenerating" to on) + (replaces?.let { mapOf("replacesMessageId" to it) } ?: emptyMap())),
    )
    private fun added(id: String, text: String, slot: String? = null) =
        ThreadEvent.local("message_added", JsonValue.wrap(payload(id, "assistant", text, slot)))

    @Test fun theOldReplyIsGoneAtThePress() = chat { model ->
        val press = CoroutineScope(Dispatchers.Main.immediate).launch { model.retry("a2") }
        assertEquals("before the computer has said anything", "u1 a1 u2", model.ids)
        assertEquals("the page's end is the question", "u2", model.shape.messages.last().id)
        assertTrue(model.isGenerating)
        press.join()
        assertEquals(listOf("a2"), computer.retries)
        model.handle(generating(true, "a2"))
        assertEquals("u1 a1 u2", model.ids)
        model.handle(added("a9", "two, again", slot = "a2"))
        assertEquals("u1 a1 u2 a9", model.ids)
        model.handle(generating(false))
        assertNull(model.redo)
        assertEquals("and it stays gone", "u1 a1 u2 a9", model.ids)
    }

    /** Pressed again while the first one runs: the new reply so far goes too. */
    @Test fun pressedAgainWhileItRuns() = chat { model ->
        model.retry("a3")
        model.handle(generating(true, "a3"))
        model.handle(added("a9", "three, ag", slot = "a3"))
        assertEquals("u1 a1 u2 a2 u3 a9", model.ids)
        model.retry("a9")
        assertEquals("u1 a1 u2 a2 u3", model.ids)
        assertEquals(listOf("a3", "a9"), computer.retries)
    }

    /** A press that never reached the computer said nothing and left the
     *  chat "thinking" for good. */
    @Test fun aFailedPressPutsItBackAndSaysSo() = chat { model ->
        computer.refuses = true
        model.retry("a2")
        assertEquals("u1 a1 u2 a2 u3 a3", model.ids)
        assertFalse(model.isGenerating)
        assertNotNull(model.lastError)
        // The error row's Retry means that reply, not the chat's last.
        computer.refuses = false
        model.retryLast()
        assertEquals(listOf("a2"), computer.retries)
        assertEquals("u1 a1 u2", model.ids)
        assertNull(model.lastError)
    }

    @Test fun noLinkAtAll() = chat(connected = false) { model ->
        model.retry("a3")
        assertEquals("u1 a1 u2 a2 u3 a3", model.ids)
        assertFalse(model.isGenerating)
        assertNotNull(model.lastError)
    }

    /** Pressed on the desktop, this phone looking on. */
    @Test fun aRetryPressedElsewhere() = chat { model ->
        model.handle(generating(true, "a2"))
        assertEquals("u1 a1 u2", model.ids)
        model.handle(generating(true))
        assertEquals("said again without it: nothing new", "u1 a1 u2", model.ids)
        model.handle(generating(false))
        assertEquals("stopped before a new reply: the old is still there", "u1 a1 u2 a2 u3 a3", model.ids)
        model.handle(generating(true))
        assertEquals("a plain turn replaces nothing", "u1 a1 u2 a2 u3 a3", model.ids)
    }

    private val snapshot get() = JsonValue.wrap(mapOf("ids" to listOf(threadId), "replacing" to mapOf(threadId to "a2")))

    /** Opened, or connected again, in the middle of one: the snapshot says
     *  what it replaces, before or after the messages are read. */
    @Test fun enteredWhileItRuns() = chat { model ->
        model.applyGeneratingSnapshot(snapshot)
        assertEquals("u1 a1 u2", model.ids)
    }

    @Test fun enteredBeforeTheMessagesAreRead() = chat(seeded = false) { model ->
        model.applyGeneratingSnapshot(snapshot)
        assertEquals("", model.ids)
        seed(model)
        assertEquals("u1 a1 u2", model.ids)
    }

    /** A reply that comes without the slot of the one it replaces lands at
     *  the end, after what is hidden: it shows all the same. */
    @Test fun aNewReplyWithoutItsSlotShows() = chat { model ->
        model.retry("a2")
        model.handle(added("a9", "two, again"))
        assertEquals("u1 a1 u2 a9", model.ids)
    }

    /** An edit keeps the message it changes; what followed goes at Send. */
    @Test fun anEditTakesWhatFollows() = chat { model ->
        model.beginEdit(model.messages[2])
        model.send("two, then?", emptyList())
        assertEquals("u1 a1 u2", model.ids)
        assertTrue(model.isGenerating)
    }

    @Test fun aFailedEditPutsItAllBack() = chat { model ->
        computer.refuses = true
        model.beginEdit(model.messages[2])
        model.send("two, then?", emptyList())
        assertEquals("u1 a1 u2 a2 u3 a3", model.ids)
        assertEquals("its words wait in the field, still the edit", "u2", model.editing?.id)
        assertEquals("two, then?", model.editing?.text)
    }
}
