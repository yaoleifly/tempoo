package me.yetone.alma.agents

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.cancelChildren
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Retry and Edit on an agent's message: the old turn is gone from the press
 *  on, not when the computer has taken the conversation back and the new one
 *  is written, up to two minutes later (postmortem/803). As the desktop's
 *  herdr/chat_redo_test.go and iOS's AgentRedoTests.swift. */
class AgentRedoTest {
    /** A Mac with a transcript that can be written over. */
    private class Mac(@Volatile var items: List<String>) : Backend {
        @Volatile var session = 1
        override val displayName = "redo"
        override val isEncrypted = true
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val json = when {
                path.startsWith("/api/herdr/chat/turns") -> JsonValue.of("turns" to items.filter { it.startsWith("u") }.map(::item))
                path.startsWith("/api/herdr/chat") -> JsonValue.of(
                    "session_id" to "s$session",
                    "page" to JsonValue.of("items" to items.map(::item), "start" to 0, "end" to 100),
                )
                else -> return HttpResponse(404, emptyMap(), ByteArray(0))
            }
            return HttpResponse(200, emptyMap(), json.encoded())
        }
        /** "u1=words": what the user said is u…, the agent's a…. */
        private fun item(s: String) =
            JsonValue.of("id" to s.substringBefore('='), "kind" to if (s.startsWith("u")) "user" else "assistant", "text" to s.substringAfter('='))
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
        override suspend fun shutdown() {}
    }

    private suspend fun wait(ms: Long = 5_000, done: () -> Boolean) {
        val limit = System.currentTimeMillis() + ms
        while (!done() && System.currentTimeMillis() < limit) delay(5)
    }

    private class Chat(val model: AgentChatModel, val mac: Mac, val scope: CoroutineScope)

    private fun chat(items: List<String> = old, body: suspend Chat.() -> Unit) = runBlocking {
        val mac = Mac(items)
        val model = AgentChatModel("p1").apply { retryBaseMs = 10; retryMaxMs = 20; fastRetryBaseMs = 10 }
        val run = launch { model.run(mac) }
        wait { model.phase == AgentChatModel.Phase.Ready }
        assertEquals(AgentChatModel.Phase.Ready, model.phase)
        model.loadTurns(mac) // as the pane does for its rail
        try { Chat(model, mac, this).body() } finally {
            run.cancelAndJoin()
            coroutineContext.cancelChildren()
        }
    }

    /** The transcript read anew, as after a rewind: another session's. */
    private suspend fun Chat.page(vararg items: String) {
        mac.items = items.toList()
        mac.session += 1
        val before = model.generation
        model.nudge()
        wait { model.generation > before }
        assertTrue("read again", model.generation > before)
    }

    /** What the chat draws: the rows' ids, and the words shown as sent. */
    private val Chat.shows get() = (model.items.map { it.id } + model.chatSending.map { "(${it.text ?: ""})" }).joinToString(" ")
    private val Chat.turns get() = model.turns?.joinToString(" ") { it.id }

    private val old = listOf("u1=go on", "a1=one", "u2=go on", "a2=two", "u3=and?", "a3=three")
    private val stopped = "u4=[Request interrupted by user]"

    @Test fun theOldTurnIsGoneAtThePress() = chat {
        val id = model.redo("u2", "go on")
        assertEquals("at the press", "u1 a1 (go on)", shows)
        assertEquals("the rail has no mark for what is gone", "u1", turns)
        assertEquals(id, model.redoing)
        // The agent stops: what it says of that is the old turn's, and the
        // page read meanwhile has the old message, not the new one.
        page(*old.toTypedArray(), stopped)
        assertEquals("read again before the computer went back", "u1 a1 (go on)", shows)
        model.wentBack(id, "go on", scope)
        assertEquals("the computer went back", "u1 a1 (go on)", shows)
        page(*old.toTypedArray(), stopped)
        assertEquals("the old transcript once more", "u1 a1 (go on)", shows)
        page("u1=go on", "a1=one")
        assertEquals("the cut one", "u1 a1 (go on)", shows)
        page("u1=go on", "a1=one", "u9=go on", "a9=new")
        assertEquals("the new turn", "u1 a1 u9 a9", shows)
        assertEquals("the same bubble going on", id, model.sentAs["u9"])
        assertNull(model.redoing)
    }

    @Test fun aRefusalPutsItAllBack() = chat {
        model.send("later")
        val id = model.redo("u1", "changed")
        assertEquals("(changed)", shows)
        model.unsend(id)
        assertEquals("u1 a1 u2 a2 u3 a3 (later)", shows)
        assertEquals("u1 u2 u3", turns)
        assertNull(model.redoing)
    }

    @Test fun whatIsSentMeanwhileStays() = chat {
        model.send("before")
        val id = model.redo("u2", "go on")
        model.send("since")
        assertEquals("u1 a1 (go on) (since)", shows)
        model.wentBack(id, "go on, in full", scope)
        assertEquals("what was sent before it went with the rest", "u1 a1 (go on, in full) (since)", shows)
    }

    /** A message with no words of its own here (a picture): the bubble comes
     *  once the computer says what it was. */
    @Test fun noWordsUntilTheComputerSaysThem() = chat {
        val id = model.redo("u2", "")
        assertEquals("u1 a1", shows)
        model.wentBack(id, "[Image #1]", scope)
        assertEquals("u1 a1 ([Image #1])", shows)
    }

    /** A transcript that keeps the old turn shows what is new at once, and
     *  the old again only when it is there for good. */
    @Test fun whatIsNewShowsThoughTheOldStays() = chat(listOf("u1=a", "a1=one")) {
        model.redoForMs = 2_000
        val id = model.redo("u1", "a")
        model.wentBack(id, "a", scope)
        page("u1=a", "a1=one", "u2=a", "a2=two")
        assertEquals("u2 a2", shows)
        wait { model.redoing == null }
        assertEquals("u1 a1 u2 a2", shows)
    }

    /** The cut transcript can be here before the computer's answer is, and
     *  what was read of a long old one can start past the message. */
    @Test fun theTranscriptChangesFirst() = chat {
        var id = model.redo("u2", "go on")
        page("u1=go on", "a1=one")
        model.wentBack(id, "go on", scope)
        assertNull(model.redoing)
        page("u1=go on", "a1=one", "u9=go on", "a9=new")
        assertEquals("u1 a1 u9 a9", shows)

        id = model.redo("u9", "go on")
        model.wentBack(id, "go on", scope)
        page("a9=new")
        assertEquals("only the old one's end read", "(go on)", shows)
        page("u9=go on", "a10=newer")
        assertEquals("cut after the message", "u9 a10", shows)
    }
}
