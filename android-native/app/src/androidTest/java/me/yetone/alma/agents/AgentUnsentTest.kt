package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.activity.compose.setContent
import androidx.compose.foundation.layout.Box
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** A message the agent never got goes back to its chat's field, also when
 *  the next one was already being typed, or the chat was left before the
 *  answer came (postmortem 559). Mirrors iOS's AgentUnsentTests; shots in
 *  unsent-shots/. */
@RunWith(AndroidJUnit4::class)
class AgentUnsentTest {
    @get:Rule val rule = createEmptyComposeRule()

    /** Refuses every prompt, once [gate] opens. */
    internal class Mac(val pane: String) : Backend {
        val gate = CompletableDeferred<Unit>()
        /** Waits in the agent's queue until it is taken back. */
        @Volatile var queued: String? = null
        private var chat: Channel<SocketMessage>? = null
        fun queue(text: String?) {
            queued = text
            val list = listOfNotNull(text).map { JsonValue.of("id" to "q1", "text" to it, "editable" to true) }
            chat?.trySend(SocketMessage.Text(JsonValue.of("type" to "queued", "queued" to list).encoded().toString(Charsets.UTF_8)))
        }
        val prompts = mutableListOf<String>()
        override val displayName = "Mac mini"
        override val isEncrypted = true
        private fun json(v: JsonValue) = HttpResponse(200, mapOf("content-type" to "application/json"), v.encoded())

        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse = when {
            path.startsWith("/api/herdr/info") -> json(JsonValue.of("online" to true))
            path.startsWith("/api/herdr/chat") -> json(JsonValue.of(
                "session_id" to "s-$pane",
                "page" to JsonValue.of(
                    "start" to 0, "end" to 2000,
                    "items" to JsonValue.Arr(listOf(
                        JsonValue.of("id" to "c1", "kind" to "user", "text" to "Look over the release notes."),
                        JsonValue.of("id" to "c2", "kind" to "assistant", "text" to "Done, they read fine."),
                    )),
                ),
            ))
            path.startsWith("/api/herdr/rpc") -> {
                val j = body?.let { JsonValue.parse(it) }
                if (j?.get("method")?.string == "agent.prompt") {
                    synchronized(prompts) { prompts += j["params"]?.get("text")?.string.orEmpty() }
                    gate.await()
                    json(JsonValue.of("error" to JsonValue.of("message" to "no such pane", "code" to "gone")))
                } else {
                    json(JsonValue.of("result" to JsonValue.of("ok" to true)))
                }
            }
            path == "/api/herdr/queue/take" -> {
                gate.await()
                val text = queued
                if (text == null) json(JsonValue.of("error" to JsonValue.of("code" to "queue_empty", "message" to "taken")))
                else {
                    queue(null)
                    json(JsonValue.of("ok" to true, "text" to text, "attachments" to listOf("/d/uploads/9/list.pdf")))
                }
            }
            else -> HttpResponse(404, mapOf("content-type" to "application/json"), """{"error":"Route not found"}""".toByteArray())
        }

        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")

        override suspend fun socket(path: String): BackendSocket {
            if (path.startsWith("/ws/herdr/chat")) {
                val ch = Channel<SocketMessage>(Channel.UNLIMITED)
                chat = ch
                queued?.let { queue(it) }
                return object : BackendSocket {
                    override val messages = ch
                    override suspend fun send(text: String) {}
                    override suspend fun close() { ch.close() }
                }
            }
            if (!path.startsWith("/ws/herdr?")) throw IllegalStateException("offline")
            val snapshot = JsonValue.of(
                "version" to "0.9.0",
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma", "tab_count" to 1))),
                "tabs" to JsonValue.Arr(listOf(JsonValue.of("tab_id" to "t1", "workspace_id" to "w1", "number" to 1, "label" to "Release notes", "agent_status" to "done"))),
                "panes" to JsonValue.Arr(listOf(JsonValue.of(
                    "pane_id" to pane, "tab_id" to "t1", "workspace_id" to "w1", "agent" to "claude", "agent_status" to "done",
                    "cwd" to "/Users/me/alma", "turn_title" to "Look over the release notes",
                    "agent_session" to JsonValue.of("agent" to "claude", "kind" to "id", "value" to "s-$pane"),
                ))),
            )
            val ch = Channel<SocketMessage>(Channel.UNLIMITED)
            ch.trySend(SocketMessage.Text(JsonValue.of("type" to "snapshot", "seq" to 1, "snapshot" to snapshot).encoded().toString(Charsets.UTF_8)))
            return object : BackendSocket {
                override val messages = ch
                override suspend fun send(text: String) {}
                override suspend fun close() { ch.close() }
            }
        }

        override suspend fun shutdown() {}
    }

    private var shown by mutableStateOf(true)

    private fun save(name: String) {
        rule.waitForIdle()
        Thread.sleep(600)
        val i = InstrumentationRegistry.getInstrumentation()
        val dir = i.targetContext.getExternalFilesDir("unsent-shots")!!
        File(dir, "$name.png").outputStream().use { i.uiAutomation.takeScreenshot().compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun waitText(text: String) =
        rule.waitUntil(15_000) { rule.onAllNodes(hasText(text, substring = true)).fetchSemanticsNodes().isNotEmpty() }

    private fun field(): String =
        rule.onNode(hasSetTextAction()).fetchSemanticsNode().config.getOrNull(SemanticsProperties.EditableText)?.text.orEmpty()

    private fun waitField(want: String) {
        try {
            rule.waitUntil(8_000) { rule.onAllNodes(hasSetTextAction()).fetchSemanticsNodes().isNotEmpty() && field() == want }
        } catch (e: Throwable) {
            throw AssertionError("the field holds \"${field()}\", want \"$want\"", e)
        }
    }

    private fun type(words: String) {
        rule.onNode(hasSetTextAction()).performTextInput(words)
        rule.waitForIdle()
    }

    private fun send(mac: Mac, words: String) {
        type(words)
        rule.onNode(hasContentDescription("Send")).performClick()
        rule.waitUntil(10_000) { synchronized(mac.prompts) { mac.prompts.lastOrNull() == words } }
        waitField("")
    }

    private fun page(pane: String, body: (Mac) -> Unit) {
        val mac = Mac(pane)
        val app = AppModel()
        app.useBackendForTesting(mac, asBackend = true)
        val agents = AgentsModel(mac, CoroutineScope(SupervisorJob() + Dispatchers.Main))
        app.useAgentsForTesting(agents)
        agents.start()
        try {
            ActivityScenario.launch(AlmaActivity::class.java).use { scenario ->
                scenario.onActivity { a ->
                    a.setContent { CompositionLocalProvider(LocalApp provides app) { Box { if (shown) AgentPaneView(pane) } } }
                }
                waitText("Look over the release notes.")
                body(mac)
            }
        } finally {
            agents.stop()
            AgentComposerDrafts.save(null, pane, "", emptyList())
        }
    }

    @Test fun intoAnEmptyField() = page("unsent1") { mac ->
        send(mac, "first message")
        mac.gate.complete(Unit)
        waitField("first message")
        waitText("no such pane")
    }

    @Test fun inFrontOfWhatWasTypedSince() = page("unsent2") { mac ->
        send(mac, "first message")
        type("and the next")
        save("1-typed")
        mac.gate.complete(Unit)
        waitField("first message\nand the next")
        waitText("no such pane")
        save("2-back")
        assertEquals("first message\nand the next", AgentComposerDrafts.load(null, "unsent2").first)
    }

    /** Edit on the queue: the words and the file are the field's, ahead of
     *  what was typed, and nothing waits any more. */
    @Test fun whatWaitsComesBackToBeChanged() = page("unsent4") { mac ->
        mac.queue("Then the release notes")
        waitText("Then the release notes")
        type("and tell me")
        save("3-queued")
        rule.onNode(hasText("Edit")).performClick()
        Thread.sleep(300)
        assertEquals("and tell me", field())
        mac.gate.complete(Unit)
        waitField("Then the release notes\nand tell me")
        waitText("list.pdf")
        rule.waitUntil(8_000) { rule.onAllNodes(hasText("Edit")).fetchSemanticsNodes().isEmpty() }
        assertEquals(1, rule.onAllNodes(hasText("Then the release notes", substring = true)).fetchSemanticsNodes().size)
        save("4-back")
    }

    /** The agent took it in first: only a word on it, and the field is as it was. */
    @Test fun oneTheAgentHasIsNotChanged() = page("unsent5") { mac ->
        mac.queue("Then the release notes")
        waitText("Then the release notes")
        rule.onNode(hasText("Edit")).performClick()
        mac.queue(null)
        mac.gate.complete(Unit)
        waitText("already has this message")
        assertEquals("", field())
        save("5-taken")
    }

    @Test fun aChatLeftBeforeTheAnswerFindsItOnComingBack() = page("unsent3") { mac ->
        send(mac, "first message")
        type("and the next")
        shown = false
        rule.waitForIdle()
        assertEquals("and the next", AgentComposerDrafts.load(null, "unsent3").first)
        mac.gate.complete(Unit)
        rule.waitUntil(8_000) { AgentComposerDrafts.load(null, "unsent3").first == "first message\nand the next" }
        assertTrue("its row shows the pen", AgentComposerDrafts.hasDraft("unsent3", null))
        shown = true
        waitField("first message\nand the next")
        waitText("no such pane")
        Thread.sleep(500)
        assertEquals("once", "first message\nand the next", field())
    }
}
