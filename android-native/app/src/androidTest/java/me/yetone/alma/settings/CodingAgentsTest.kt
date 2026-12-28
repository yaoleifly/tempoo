package me.yetone.alma.settings

import android.graphics.Bitmap
import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import me.yetone.alma.app.AlmaApplication
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** Settings › Coding Agents (port of CodingAgentsTests.swift). */
@RunWith(AndroidJUnit4::class)
class CodingAgentsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private fun agent(
        kind: String, installed: Boolean = true, version: String = "1.0.0", latest: String = "1.0.0",
        phase: String = "", code: String = "", progress: Double? = null, installable: Boolean = true,
    ): Map<String, Any?> = mapOf(
        "kind" to kind, "name" to kind, "installed" to installed, "installable" to installable,
        "version" to if (installed) version else "", "latest" to latest, "update" to (installed && version != latest),
        "phase" to phase, "progress" to progress, "error" to "", "code" to code, "log" to "",
    )

    /** The lists to answer with, in turn; the last one stays. */
    private class Computer(vararg first: List<Map<String, Any?>>, @Volatile var status: Int = 200) : Backend {
        @Volatile var answers = first.toList()
        @Volatile var slow = 0L
        val asked = java.util.concurrent.CopyOnWriteArrayList<String>()
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (!path.startsWith("/api/herdr/agents/")) return HttpResponse(404, emptyMap(), ByteArray(0))
            asked += "$method $path" + (body?.let { " " + it.decodeToString() } ?: "")
            val a = answers.firstOrNull().orEmpty()
            if (answers.size > 1) answers = answers.drop(1)
            val s = status
            if (slow > 0) delay(slow)
            return HttpResponse(s, emptyMap(), if (s == 200) JsonValue.wrap(mapOf("agents" to a)).encoded() else ByteArray(0))
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = error("no")
        override suspend fun socket(path: String): BackendSocket = error("no")
        override suspend fun shutdown() {}
    }

    @Test fun readsTheList() = runBlocking {
        val list = AlmaApi(Computer(listOf(
            agent("grok"), agent("codex", version = "0.80.0", latest = "0.81.0"),
            agent("devin", installed = false, installable = false), agent("claude"),
        ))).codingAgents()
        assertEquals(listOf("claude", "codex", "grok"), list.map { it.kind })
        assertEquals("1.0.0", list[0].versionText)
        assertEquals("0.80.0 → 0.81.0", list[1].versionText)
        assertEquals("Claude Code", list[0].name)
    }

    /** An answer asked for before the update was sent doesn't put the list back. */
    @Test fun anOlderAnswerIsLeft() = runBlocking {
        val c = Computer(listOf(agent("claude", latest = "1.1.0")))
        val api = AlmaApi(c)
        val s = CodingAgentsStore()
        s.load(api)
        c.slow = 300
        val late = async { s.load(api) }
        delay(50)
        c.slow = 0
        c.answers = listOf(listOf(agent("claude", latest = "1.1.0", phase = "updating")))
        s.update(listOf("claude"), api)
        late.await()
        assertEquals("updating", s.agents!!.first().phase)
        assertEquals("""POST /api/herdr/agents/update {"kinds":["claude"]}""", c.asked.last())
    }

    @Test fun anOlderAlmaAndAFailure() = runBlocking {
        val old = CodingAgentsStore()
        old.load(AlmaApi(Computer(status = 404)))
        assertTrue(old.old)
        val c = Computer(listOf(agent("claude", latest = "1.1.0")))
        val s = CodingAgentsStore()
        s.load(AlmaApi(c))
        c.status = 502
        s.update(listOf("claude"), AlmaApi(c))
        assertEquals(listOf("claude"), s.outdated.map { it.kind })
        assertNotNull(s.failure)
    }

    /** The page: Update All asks for the outdated ones, and the list follows until they are done. */
    @Test fun thePageUpdatesThem() {
        val app = AlmaApplication.app
        val c = Computer(listOf(
            agent("claude", version = "2.1.207", latest = "2.1.211"),
            agent("codex", version = "0.98.0", latest = "0.99.1"),
            agent("opencode", version = "1.3.0", latest = "1.3.4", phase = "failed", code = "network"),
            agent("grok"),
            agent("amp", installed = false),
        ))
        rule.runOnUiThread { app.useBackendForTesting(c) }
        rule.mainClock.autoAdvance = false
        var dark by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app, LocalDark provides dark) { CodingAgentsSettings(app) }
        }
        until { rule.onAllNodesWithText("2.1.207 → 2.1.211").fetchSemanticsNodes().isNotEmpty() }
        rule.mainClock.advanceTimeBy(300)
        shot("list-light")
        c.answers = listOf(
            listOf(
                agent("claude", version = "2.1.207", latest = "2.1.211", phase = "updating"),
                agent("codex", version = "0.98.0", latest = "0.99.1", phase = "queued"),
                agent("grok"), agent("amp", installed = false, phase = "installing", progress = 0.42),
            ),
        )
        rule.onNodeWithText("Update All").performClick()
        until { rule.onAllNodesWithText("Waiting").fetchSemanticsNodes().isNotEmpty() && rule.onAllNodesWithText("42%").fetchSemanticsNodes().isNotEmpty() }
        assertEquals("""POST /api/herdr/agents/update {"kinds":["claude","codex","opencode"]}""", c.asked.last { it.startsWith("POST") })
        dark = true
        rule.mainClock.advanceTimeBy(500)
        shot("busy-dark")
        c.answers = listOf(listOf(agent("claude", version = "2.1.211", latest = "2.1.211"), agent("codex", version = "0.99.1", latest = "0.99.1"), agent("grok")))
        until { rule.onAllNodesWithText("2.1.211").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText("Update All").assertDoesNotExist()
    }

    /** The spinners never rest, so the clock is moved by hand. */
    private fun until(met: () -> Boolean) {
        val end = System.currentTimeMillis() + 10_000
        while (!met()) {
            assertTrue("in time", System.currentTimeMillis() < end)
            rule.mainClock.advanceTimeBy(100)
            Thread.sleep(20)
        }
    }

    private fun shot(name: String) {
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("coding-agents")!!
        val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }
}
