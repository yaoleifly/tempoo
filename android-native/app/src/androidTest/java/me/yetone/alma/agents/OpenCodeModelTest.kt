package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.activity.compose.setContent
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.hasAnyDescendant
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.onLast
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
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
import java.time.Instant

/** The model and level of a running OpenCode chat (X: @elespitter): picked
 *  in the chat when the computer can switch them, as before when it can't.
 *  Shots in opencode-model-shots/. */
@RunWith(AndroidJUnit4::class)
class OpenCodeModelTest {
    @get:Rule val rule = createEmptyComposeRule()

    private val refusal = "This OpenCode runs on another machine, so its model can't be changed from here."

    private inner class Mac(val switches: Boolean) : Backend {
        val prompts = mutableListOf<String>()
        @Volatile private var provider = "anthropic"
        @Volatile private var model = "claude-sonnet-5-6"
        @Volatile private var effort: String? = null
        override val displayName = "Mac mini"
        override val isEncrypted = true
        private fun json(v: JsonValue) = HttpResponse(200, mapOf("content-type" to "application/json"), v.encoded())
        private fun iso(secondsAgo: Long) = Instant.now().minusSeconds(secondsAgo).toString()

        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse = when {
            path.startsWith("/api/herdr/info") -> json(JsonValue.of("online" to true))
            path.startsWith("/api/herdr/mutes") -> json(JsonValue.parse("""{"workspaces":[],"tabs":[]}""")!!)
            path.startsWith("/api/herdr/models") -> json(JsonValue.parse("""{"models":[
                {"id":"anthropic/claude-sonnet-5-6","label":"Claude Sonnet 5.6","group":"Anthropic","efforts":["high","max"]},
                {"id":"gateway/claude-sonnet-5-6","label":"Sonnet by gateway","group":"Gateway","efforts":[]},
                {"id":"openai/gpt-6-sol","label":"GPT-6 Sol","group":"OpenAI","efforts":["low","high"]}],
                "efforts":[],"launch":{"model":["--model","{model}"]}${if (switches) ",\"switch\":true" else ""},
                "current":{"model":"anthropic/claude-sonnet-5-6","effort":"max"}}""")!!)
            path.startsWith("/api/herdr/chat") -> json(JsonValue.parse("""{"session_id":"s-p3",
                "settings":{"model":"$model","modelProvider":"$provider"${effort?.let { ",\"effort\":\"$it\"" }.orEmpty()}},
                "page":{"start":0,"end":2000,"items":[
                {"id":"c1","kind":"user","time":"${iso(300)}","text":"Index the docs for search."},
                {"id":"c2","kind":"assistant","time":"${iso(240)}","text":"Done: every page is in the index."}]}}""")!!)
            path.startsWith("/api/herdr/rpc") -> {
                val j = body?.let { JsonValue.parse(it) }
                val text = j?.get("params")?.get("text")?.string.orEmpty()
                if (j?.get("method")?.string == "agent.prompt") {
                    synchronized(prompts) { prompts += text }
                    when {
                        text.startsWith("/model gateway/") -> json(JsonValue.of("error" to JsonValue.of("code" to "opencode_model", "message" to refusal)))
                        else -> {
                            if (text.startsWith("/model ")) text.removePrefix("/model ").split("/", limit = 2).let { provider = it[0]; model = it[1]; effort = null }
                            if (text.startsWith("/effort ")) effort = text.removePrefix("/effort ").takeIf { it != "default" }
                            json(JsonValue.parse("""{"result":{"typed":true}}""")!!)
                        }
                    }
                } else json(JsonValue.parse("""{"result":{"ok":true}}""")!!)
            }
            else -> HttpResponse(404, mapOf("content-type" to "application/json"), """{"error":"Route not found"}""".toByteArray())
        }

        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")

        override suspend fun socket(path: String): BackendSocket {
            if (!path.startsWith("/ws/herdr?")) throw IllegalStateException("offline")
            val snapshot = JsonValue.parse("""{"type":"snapshot","seq":1,"snapshot":{"version":"0.9.0",
                "workspaces":[{"workspace_id":"w1","label":"alma","tab_count":1}],
                "tabs":[{"tab_id":"t3","workspace_id":"w1","number":1,"label":"Docs index","agent_status":"done"}],
                "panes":[{"pane_id":"p3","tab_id":"t3","workspace_id":"w1","agent":"opencode","agent_status":"done","cwd":"/Users/me/alma",
                "turn_title":"Index the docs for search","agent_session":{"agent":"opencode","kind":"id","value":"s-p3"}}]}}""")!!
            val ch = Channel<SocketMessage>(Channel.UNLIMITED)
            ch.trySend(SocketMessage.Text(snapshot.encoded().toString(Charsets.UTF_8)))
            return object : BackendSocket {
                override val messages = ch
                override suspend fun send(text: String) {}
                override suspend fun close() { ch.close() }
            }
        }

        override suspend fun shutdown() {}
    }

    private fun save(name: String) {
        rule.waitForIdle()
        Thread.sleep(700)
        val i = InstrumentationRegistry.getInstrumentation()
        val bmp = i.uiAutomation.takeScreenshot()
        File(i.targetContext.getExternalFilesDir("opencode-model-shots")!!, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun count(text: String) = rule.onAllNodes(hasText(text, substring = true)).fetchSemanticsNodes().size
    private fun waitText(text: String, ms: Long = 15_000) = rule.waitUntil(ms) { count(text) > 0 }
    private fun sent(mac: Mac) = synchronized(mac.prompts) { mac.prompts.toList() }

    private val button = hasTestTag("agentPicker")
    private val effort = hasContentDescription("Reasoning effort", substring = true)

    private fun chip(model: String) {
        val says = hasText(model, substring = true) or hasContentDescription(model, substring = true)
        rule.waitUntil(8_000) { rule.onAllNodes(button and (says or hasAnyDescendant(says)), useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty() }
        assertEquals("the chat gave way to the terminal", 1, rule.onAllNodes(hasSetTextAction()).fetchSemanticsNodes().size)
    }

    private fun level(name: String) =
        rule.waitUntil(8_000) { rule.onAllNodes(hasContentDescription("Reasoning effort, $name")).fetchSemanticsNodes().isNotEmpty() }

    private fun chat(mac: Mac, body: () -> Unit) {
        val app = AppModel()
        app.useBackendForTesting(mac, asBackend = true)
        val agents = AgentsModel(mac, CoroutineScope(SupervisorJob() + Dispatchers.Main))
        app.useAgentsForTesting(agents)
        agents.start()
        ActivityScenario.launch(AlmaActivity::class.java).use { scenario ->
            scenario.onActivity { a -> a.setContent { CompositionLocalProvider(LocalApp provides app) { AgentPaneView("p3") } } }
            waitText("Index the docs for search.")
            body()
        }
        agents.stop()
    }

    @Test fun theModelAndLevelArePickedInTheChat() {
        val mac = Mac(switches = true)
        chat(mac) {
            rule.waitUntil(15_000) { rule.onAllNodes(button).fetchSemanticsNodes().isNotEmpty() }
            chip("Claude Sonnet 5.6")
            // No effort in the session: Default, not the config's "max".
            level("Default")
            save("1-chat")
            rule.onNode(effort).performClick()
            waitText("Max", 5_000)
            save("2-levels")
            rule.onAllNodes(hasText("High")).onLast().performClick()
            level("High")
            rule.onNode(effort).performClick()
            waitText("Default", 5_000)
            rule.onAllNodes(hasText("Default")).onLast().performClick()
            level("Default")
            assertEquals(listOf("/effort high", "/effort default"), sent(mac))

            rule.onNode(button).performClick()
            waitText("GPT-6 Sol", 5_000)
            save("3-models")
            rule.onAllNodes(hasText("GPT-6 Sol")).onLast().performClick()
            chip("GPT-6 Sol")
            assertEquals("/model openai/gpt-6-sol", sent(mac).last())

            // Refused: the computer's own words, and the model it stays on.
            rule.onNode(button).performClick()
            waitText("Sonnet by gateway", 5_000)
            rule.onAllNodes(hasText("Sonnet by gateway")).onLast().performClick()
            waitText(refusal, 8_000)
            save("4-refused")
            chip("GPT-6 Sol")
        }
    }

    @Test fun aComputerThatCantSwitchLooksAsBefore() {
        val mac = Mac(switches = false)
        chat(mac) {
            Thread.sleep(3_000)
            save("5-no-switch")
            assertEquals(0, rule.onAllNodes(button).fetchSemanticsNodes().size)
            assertEquals(0, rule.onAllNodes(effort).fetchSemanticsNodes().size)
            assertTrue(sent(mac).isEmpty())
        }
    }
}
