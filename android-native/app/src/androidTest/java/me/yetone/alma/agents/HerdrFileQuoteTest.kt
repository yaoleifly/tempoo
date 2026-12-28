package me.yetone.alma.agents

import android.accessibilityservice.AccessibilityServiceInfo
import android.content.Intent
import android.graphics.Bitmap
import android.view.accessibility.AccessibilityNodeInfo
import androidx.activity.compose.setContent
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.time.Instant

/** Quote and Add as Reference from an agent's Files: a passage of NOTES.md
 *  picked in its preview lands in the pane's own composer, a quote over it
 *  or a `path:line` tile beside it, and goes to the agent with the message.
 *  The stand-in Mac keeps what each agent.prompt sent. Mirrors iOS's
 *  HerdrFileQuoteUITests; shots in file-quote-shots/. */
@RunWith(AndroidJUnit4::class)
class HerdrFileQuoteTest {
    @get:Rule val rule = createEmptyComposeRule()

    private val notes = "# Release notes\n\nRun the hard labor skill before shipping a build.\n\nKeep the changelog short.\n\n这一段是中文说明，发布之前请先跑一遍测试。\n"

    private inner class Mac : Backend {
        val prompts = mutableListOf<String>()
        override val displayName = "Mac mini"
        override val isEncrypted = true
        private fun json(v: JsonValue) = HttpResponse(200, mapOf("content-type" to "application/json"), v.encoded())
        private fun iso(secondsAgo: Long) = Instant.now().minusSeconds(secondsAgo).toString()

        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse = when {
            path.startsWith("/api/herdr/info") -> json(JsonValue.of("online" to true))
            path.startsWith("/api/herdr/mutes") -> json(JsonValue.of("workspaces" to JsonValue.Arr(emptyList()), "tabs" to JsonValue.Arr(emptyList())))
            path.startsWith("/api/herdr/chat") -> json(JsonValue.of(
                "session_id" to "s-p3",
                "page" to JsonValue.of(
                    "start" to 0, "end" to 2000,
                    "items" to JsonValue.Arr(listOf(
                        JsonValue.of("id" to "c1", "kind" to "user", "time" to iso(300), "text" to "Look over the release notes."),
                        JsonValue.of("id" to "c2", "kind" to "assistant", "time" to iso(240), "text" to "Done — `NOTES.md` reads fine."),
                    )),
                ),
            ))
            path.startsWith("/api/herdr/files/content") -> json(JsonValue.of("content" to notes, "language" to "markdown", "size" to notes.toByteArray().size))
            path.startsWith("/api/herdr/files/binary") -> HttpResponse(200, mapOf("content-type" to "text/markdown"), notes.toByteArray())
            path.startsWith("/api/herdr/files") -> json(JsonValue.of("files" to JsonValue.Arr(listOf(
                JsonValue.of("name" to "NOTES.md", "path" to "NOTES.md", "type" to "file", "size" to notes.toByteArray().size),
            ))))
            path.startsWith("/api/herdr/rpc") -> {
                val j = body?.let { JsonValue.parse(it) }
                if (j?.get("method")?.string == "agent.prompt") {
                    synchronized(prompts) { prompts += j["params"]?.get("text")?.string.orEmpty() }
                }
                json(JsonValue.of("result" to JsonValue.of("ok" to true)))
            }
            else -> HttpResponse(404, mapOf("content-type" to "application/json"), """{"error":"Route not found"}""".toByteArray())
        }

        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")

        override suspend fun socket(path: String): BackendSocket {
            if (!path.startsWith("/ws/herdr?")) throw IllegalStateException("offline")
            val snapshot = JsonValue.of(
                "version" to "0.9.0",
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma", "tab_count" to 1))),
                "tabs" to JsonValue.Arr(listOf(JsonValue.of("tab_id" to "t3", "workspace_id" to "w1", "number" to 1, "label" to "Release notes", "agent_status" to "done"))),
                "panes" to JsonValue.Arr(listOf(JsonValue.of(
                    "pane_id" to "p3", "tab_id" to "t3", "workspace_id" to "w1", "agent" to "claude", "agent_status" to "done",
                    "cwd" to "/Users/me/alma", "turn_title" to "Look over the release notes",
                    "agent_session" to JsonValue.of("agent" to "claude", "kind" to "id", "value" to "s-p3"),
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

    private val instrumentation get() = InstrumentationRegistry.getInstrumentation()

    private fun save(name: String) {
        rule.waitForIdle()
        Thread.sleep(700)
        val dir = instrumentation.targetContext.getExternalFilesDir("file-quote-shots")!!
        val bmp = instrumentation.uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun waitText(text: String, ms: Long = 15_000) =
        rule.waitUntil(ms) { rule.onAllNodes(hasText(text, substring = true)).fetchSemanticsNodes().isNotEmpty() }

    /** An item of the selection's floating menu: a window of its own, not
     *  the page's (whose bottom bar says Quote too). */
    private fun windowNode(text: String): AccessibilityNodeInfo? {
        val ua = instrumentation.uiAutomation
        return ua.windows.asSequence()
            .mapNotNull { it.root }
            .filter { it.findAccessibilityNodeInfosByText("Run the hard labor skill").isEmpty() && it.findAccessibilityNodeInfosByText("Select a passage").isEmpty() }
            .flatMap { it.findAccessibilityNodeInfosByText(text).asSequence() }
            .firstOrNull { it.text?.toString() == text || it.contentDescription?.toString() == text }
            ?.let { n -> generateSequence(n) { it.parent }.firstOrNull { it.isClickable } ?: n }
    }

    private fun windowsDump(): String {
        val out = StringBuilder()
        fun walk(n: AccessibilityNodeInfo?, depth: Int) {
            if (n == null || depth > 12) return
            val t = n.text?.toString()?.take(30) ?: n.contentDescription?.toString()?.take(30)
            if (t != null) out.append("  ".repeat(depth)).append(n.className).append(" '").append(t).append("'\n")
            for (i in 0 until n.childCount) walk(n.getChild(i), depth + 1)
        }
        for (w in instrumentation.uiAutomation.windows) {
            out.append("window type=").append(w.type).append(" ").append(w.title).append("\n")
            walk(w.root, 1)
        }
        return out.toString()
    }

    private fun waitWindowNode(text: String, ms: Long = 8_000): AccessibilityNodeInfo? {
        val until = System.currentTimeMillis() + ms
        while (System.currentTimeMillis() < until) {
            windowNode(text)?.let { return it }
            Thread.sleep(200)
        }
        return null
    }

    /** Files → NOTES.md → the passage page, with [select] held. */
    private fun pick(name: String, select: String) {
        DevFlags.load(Intent().putExtra("ALMA_DEV_FILE_QUOTE_SELECT", select))
        rule.onNode(hasContentDescription("Apps")).performClick()
        waitText("Files", 5_000)
        rule.onNode(hasText("Files")).performClick()
        waitText("NOTES.md")
        rule.onNode(hasText("NOTES.md")).performClick()
        rule.waitUntil(15_000) { rule.onAllNodes(hasContentDescription("Quote selection")).fetchSemanticsNodes().isNotEmpty() }
        waitText("Run the hard labor skill")
        save("$name-0-preview")
        rule.onNode(hasContentDescription("Quote selection")).performClick()
        // The long press, then the passage widened.
        rule.waitUntil(10_000) { rule.onAllNodes(hasTestTag("fileQuote.quote")).fetchSemanticsNodes().isNotEmpty() }
    }

    private fun waitPrompt(mac: Mac, want: String) {
        try {
            rule.waitUntil(15_000) { synchronized(mac.prompts) { mac.prompts.lastOrNull() == want } }
        } catch (e: Throwable) {
            throw AssertionError("the agent got ${synchronized(mac.prompts) { mac.prompts.toList() }}, want \"$want\"", e)
        }
    }

    @Test fun quoteAndReference() {
        val ua = instrumentation.uiAutomation
        ua.serviceInfo = ua.serviceInfo.apply { flags = flags or AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS }
        val mac = Mac()
        val app = AppModel()
        app.useBackendForTesting(mac, asBackend = true)
        val agents = AgentsModel(mac, CoroutineScope(SupervisorJob() + Dispatchers.Main))
        app.useAgentsForTesting(agents)
        agents.start()
        ActivityScenario.launch(AlmaActivity::class.java).use { scenario ->
            scenario.onActivity { a ->
                a.setContent { CompositionLocalProvider(LocalApp provides app) { AgentPaneView("p3") } }
            }
            waitText("Look over the release notes.")

            // Quote: the menu over the selection offers it first; the quote
            // waits over the pane's composer, which takes the keyboard.
            pick("quote", "Run the hard labor skill before shipping a build.")
            val menuQuote = waitWindowNode("Quote")
            if (menuQuote == null) save("quote-1-no-menu")
            assertTrue("the selection's menu offers Quote:\n${if (menuQuote == null) windowsDump() else ""}", menuQuote != null)
            assertTrue("and Add as Reference", windowNode("Add as Reference") != null)
            save("quote-1-selected")
            assertTrue("Quote in the menu", menuQuote!!.performAction(AccessibilityNodeInfo.ACTION_CLICK))
            waitText("Replying to Claude")
            assertEquals("the sheet went away", 0, rule.onAllNodes(hasTestTag("fileQuote.quote")).fetchSemanticsNodes().size)
            save("quote-2-composer")
            rule.onNode(hasSetTextAction()).performTextInput("Why before shipping?")
            rule.waitForIdle()
            rule.onNode(hasContentDescription("Send")).performClick()
            waitPrompt(mac, "> Run the hard labor skill before shipping a build.\n>\n> — NOTES.md:3\n\nWhy before shipping?")
            Thread.sleep(800)
            save("quote-3-sent")

            // Add as Reference, from the menu too: NOTES.md:5 as a tile,
            // with a word to say so, sent in front of the message.
            pick("reference", "Keep the changelog short.")
            val menuRef = waitWindowNode("Add as Reference")
            assertTrue("the selection's menu offers Add as Reference", menuRef != null)
            save("reference-4-selected")
            assertTrue(menuRef!!.performAction(AccessibilityNodeInfo.ACTION_CLICK))
            waitText("NOTES.md L5")
            waitText("Added to the message as a reference", 3_000)
            save("reference-5-composer")
            rule.onNode(hasSetTextAction()).performTextInput("Tighten this.")
            rule.waitForIdle()
            rule.onNode(hasContentDescription("Send")).performClick()
            waitPrompt(mac, "NOTES.md:5 Tighten this.")
            Thread.sleep(800)
            save("reference-6-sent")
        }
        agents.stop()
    }
}
