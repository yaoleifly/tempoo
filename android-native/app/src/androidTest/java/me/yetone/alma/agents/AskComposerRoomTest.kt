package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.activity.compose.setContent
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.DpRect
import androidx.compose.ui.unit.dp
import androidx.compose.ui.test.getBoundsInRoot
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
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** A question with many answers over the composer, in the little height a
 *  keyboard leaves: the composer keeps the height it has alone, and the
 *  answers scroll in what remains (Discord: denia37). The page is put in a
 *  low box instead of behind a real keyboard, so the height is exact. Shots
 *  in ask-room-shots/. */
@RunWith(AndroidJUnit4::class)
class AskComposerRoomTest {
    @get:Rule val rule = createEmptyComposeRule()

    private val question = """
         ←  ☐ Pages  ✔ Submit  →

        Which pages should list sponsors?

        ❯ 1. [ ] Home
             The first thing a visitor sees
          2. [✔] In-app
             Shown once, on the About page
          3. [✔] README
             Under the install steps
          4. [ ] Plugins page
             Above the list of plugins
          5. [ ] Docs
             At the foot of every page
          6. [ ] Type something
             Submit

        Enter to select · Tab/Arrow keys to navigate · Esc to cancel
    """.trimIndent()

    private inner class Mac(val asks: Boolean) : Backend {
        override val displayName = "Mac mini"
        override val isEncrypted = true
        private fun json(v: JsonValue) = HttpResponse(200, mapOf("content-type" to "application/json"), v.encoded())

        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse = when {
            path.startsWith("/api/herdr/info") -> json(JsonValue.of("online" to true))
            path.startsWith("/api/herdr/chat") -> json(JsonValue.of(
                "session_id" to "s-room",
                "page" to JsonValue.of(
                    "start" to 0, "end" to 2000,
                    "items" to JsonValue.Arr(listOf(
                        JsonValue.of("id" to "c1", "kind" to "user", "text" to "Add the sponsors."),
                        JsonValue.of("id" to "c2", "kind" to "assistant", "text" to "Before I start I need to know where they go."),
                    )),
                ),
            ))
            path.startsWith("/api/herdr/rpc") -> {
                val call = body?.let { JsonValue.parse(it) }
                if (asks && call?.get("method")?.string == "pane.read") {
                    val row = question.lines().indexOfFirst { "❯" in it }
                    json(JsonValue.of("result" to JsonValue.of("read" to JsonValue.of(
                        "text" to question,
                        "cursor" to JsonValue.of("row" to row, "col" to 2, "visible" to true),
                    ))))
                } else {
                    json(JsonValue.of("result" to JsonValue.of("ok" to true)))
                }
            }
            else -> HttpResponse(404, mapOf("content-type" to "application/json"), """{"error":"Route not found"}""".toByteArray())
        }

        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")

        override suspend fun socket(path: String): BackendSocket {
            if (!path.startsWith("/ws/herdr?")) throw IllegalStateException("offline")
            val status = if (asks) "blocked" else "done"
            val snapshot = JsonValue.of(
                "version" to "0.9.0",
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "site", "tab_count" to 1))),
                "tabs" to JsonValue.Arr(listOf(JsonValue.of("tab_id" to "t1", "workspace_id" to "w1", "number" to 1, "label" to "Sponsors", "agent_status" to status))),
                "panes" to JsonValue.Arr(listOf(JsonValue.of(
                    "pane_id" to "room", "tab_id" to "t1", "workspace_id" to "w1", "agent" to "claude", "agent_status" to status,
                    "blocked_kind" to if (asks) "ask" else "", "cwd" to "/tmp/site", "turn_title" to "Add the sponsors",
                    "agent_session" to JsonValue.of("agent" to "claude", "kind" to "id", "value" to "s-room"),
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

    private var room by mutableStateOf(800.dp)
    private var density: Density? = null
    private var dark by mutableStateOf(false)

    private fun save(name: String) {
        rule.waitForIdle()
        Thread.sleep(600)
        val i = InstrumentationRegistry.getInstrumentation()
        val dir = i.targetContext.getExternalFilesDir("ask-room-shots")!!
        File(dir, "$name.png").outputStream().use { i.uiAutomation.takeScreenshot().compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun wait(m: SemanticsMatcher) =
        rule.waitUntil(15_000) { rule.onAllNodes(m).fetchSemanticsNodes().isNotEmpty() }

    private fun box(m: SemanticsMatcher): DpRect = rule.onNode(m).getBoundsInRoot()

    private fun page(asks: Boolean, body: () -> Unit) {
        val mac = Mac(asks)
        val app = AppModel()
        app.useBackendForTesting(mac, asBackend = true)
        val agents = AgentsModel(mac, CoroutineScope(SupervisorJob() + Dispatchers.Main))
        app.useAgentsForTesting(agents)
        agents.start()
        try {
            ActivityScenario.launch(AlmaActivity::class.java).use { scenario ->
                scenario.onActivity { a ->
                    a.setContent {
                        CompositionLocalProvider(LocalApp provides app, LocalDark provides dark, LocalDensity provides (density ?: LocalDensity.current)) {
                            ProvideGlass {
                                Box(Modifier.fillMaxSize().background(if (dark) Color.Black else Color.White)) {
                                    Box(if (room == 0.dp) Modifier.fillMaxSize() else Modifier.fillMaxWidth().height(room)) { AgentPaneView("room") }
                                }
                            }
                        }
                    }
                }
                wait(hasText("Before I start", substring = true))
                body()
            }
        } finally {
            agents.stop()
            AgentComposerDrafts.save(null, "room", "", emptyList())
        }
    }

    private val field = hasSetTextAction()
    private val tools = hasContentDescription("Attach")

    /** From the field's top to the foot of the tools: what the composer takes. */
    private fun composer(): Pair<DpRect, DpRect> = box(field) to box(tools)

    private fun close(want: Dp, got: Dp) = kotlin.math.abs((want - got).value) < 1.5f

    private fun fits(height: Dp, alone: Dp) {
        room = height
        rule.waitForIdle()
        Thread.sleep(700)
        rule.waitForIdle()
        val (words, tools) = composer()
        save("${if (dark) "dark" else "light"}-${height.value.toInt()}")
        assertTrue("at $height the words end at ${words.bottom}, under the tools at ${tools.top}", words.bottom <= tools.top + 1.dp)
        assertTrue("at $height the composer is ${tools.bottom - words.top} high, alone it is $alone", close(alone, tools.bottom - words.top))
        assertTrue("at $height the tools end at ${tools.bottom}", tools.bottom <= height)
        reachesAll("at $height")
    }

    /** Every answer is still there to reach, and Submit is above the field. */
    private fun reachesAll(where: String) {
        val words = box(field)
        rule.onNode(hasText("Docs")).performScrollTo().assertIsDisplayed()
        rule.onNode(hasText("Home")).performScrollTo().assertIsDisplayed()
        // The step row up top says Submit too; the button is the lower one.
        val submits = rule.onAllNodes(hasText("Submit"))
        val submit = submits.fetchSemanticsNodes().indices.map { submits[it].getBoundsInRoot() }.maxBy { it.bottom }
        assertTrue("$where Submit ends at ${submit.bottom}, the field starts at ${words.top}", submit.bottom <= words.top)
    }

    @Test fun theComposerKeepsItsHeight() {
        var alone = 0.dp
        page(asks = false) {
            wait(field); wait(tools)
            val (words, tools) = composer()
            alone = tools.bottom - words.top
        }
        page(asks = true) {
            wait(hasText("Docs")); wait(field); wait(tools)
            fits(460.dp, alone)
            fits(560.dp, alone)
            dark = true
            fits(460.dp, alone)
        }
        assertTrue("the composer alone is only $alone high", alone > 40.dp)
    }

    /** The same with the phone's own keyboard up, as it was reported. */
    @Test fun underTheKeyboard() {
        room = 0.dp
        // An everyday phone, 360 by 808, with its text one step up; the
        // emulator's own page is taller than any.
        density = Density(3f, 1.15f)
        page(asks = true) {
            wait(hasText("Docs")); wait(field); wait(tools)
            save("keyboard-0")
            rule.onNode(field).performClick()
            Thread.sleep(1500)
            save("keyboard-1")
            val (words, tools) = composer()
            assertTrue("the words end at ${words.bottom}, under the tools at ${tools.top}", words.bottom <= tools.top + 1.dp)
            reachesAll("with the keyboard")
            save("keyboard-2")
        }
    }
}
